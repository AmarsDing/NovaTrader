package data

import (
	"context"
	"math"
	"sort"
	"time"

	"server/app/intel/internal/biz"
	"server/ent/equityunlock"
	"server/ent/eventimpactprofile"
	"server/ent/intelcluster"
	"server/ent/intellink"
	"server/ent/marketdata"
	"server/ent/newssentiment"
	"server/pkg/ashare"
	"server/pkg/impact"
	"server/pkg/tradecal"

	"entgo.io/ent/dialect/sql"
)

var _ biz.EventHistoryStore = (*repo)(nil)

const (
	impactBenchmark = "000300.SH"
	// 晚于发布时间一天以上才收到的，视为历史回补，用发布时间；否则以收到时间为准，回测不能用到收到之前的消息。
	backfillLag = 24 * time.Hour
	// 主体股票的关联置信度下限。
	subjectConfidence = 0.8
)

// ListHistoricalEvents 返回某大类下、有明确方向和唯一主体的历史事件。
// 不用的：没有方向、来源为 T4、发布时间是猜的、同时点名多只股票。
func (r *repo) ListHistoricalEvents(ctx context.Context, prefix string, since, until time.Time, limit int) ([]biz.HistoricalEvent, error) {
	rows, err := r.client.EventImpactProfile.Query().
		Where(
			eventimpactprofile.TaxonomyCodeHasPrefix(prefix),
			eventimpactprofile.CreatedAtGTE(since),
			eventimpactprofile.CreatedAtLT(until),
			eventimpactprofile.InitialMagnitudeNotNil(),
			eventimpactprofile.InitialMagnitudeNEQ(0),
			eventimpactprofile.CredibilityTierNEQ(biz.CredibilityT4),
		).
		Order(eventimpactprofile.ByCreatedAt(sql.OrderDesc())).
		Limit(limit).
		All(ctx)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	ids := make([]int, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ClusterID)
	}
	links, err := r.client.IntelLink.Query().
		Where(intellink.ClusterIDIn(ids...), intellink.TargetTypeEQ(biz.TargetStock), intellink.ConfidenceGTE(subjectConfidence)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	subject := map[int]string{}
	many := map[int]bool{}
	for _, l := range links {
		if s, ok := subject[l.ClusterID]; ok && s != l.Target {
			many[l.ClusterID] = true
		}
		subject[l.ClusterID] = l.Target
	}
	clusters, err := r.client.IntelCluster.Query().Where(intelcluster.IDIn(ids...)).
		Select(intelcluster.FieldID, intelcluster.FieldEventType, intelcluster.FieldHeadNewsID).All(ctx)
	if err != nil {
		return nil, err
	}
	eventType, head := map[int]string{}, map[int]int{}
	newsIDs := make([]int, 0, len(clusters))
	for _, c := range clusters {
		eventType[c.ID] = c.EventType
		if c.HeadNewsID != nil {
			head[c.ID] = *c.HeadNewsID
			newsIDs = append(newsIDs, *c.HeadNewsID)
		}
	}
	news, err := r.client.NewsSentiment.Query().Where(newssentiment.IDIn(newsIDs...)).
		Select(newssentiment.FieldID, newssentiment.FieldPublishTime, newssentiment.FieldReceivedAt, newssentiment.FieldPublishTimeGuessed).All(ctx)
	if err != nil {
		return nil, err
	}
	available := map[int]time.Time{}
	for _, n := range news {
		if n.PublishTimeGuessed || n.PublishTime == nil {
			continue
		}
		at := *n.PublishTime
		if lag := n.ReceivedAt.Sub(at); lag > 0 && lag <= backfillLag {
			at = n.ReceivedAt
		}
		available[n.ID] = at
	}
	out := make([]biz.HistoricalEvent, 0, len(rows))
	for _, row := range rows {
		at, ok := available[head[row.ClusterID]]
		sym := subject[row.ClusterID]
		if !ok || sym == "" || many[row.ClusterID] || !at.Before(until) {
			continue
		}
		dir := int8(1)
		if *row.InitialMagnitude < 0 {
			dir = -1
		}
		out = append(out, biz.HistoricalEvent{
			ProfileID: row.ID, TaxonomyCode: row.TaxonomyCode, EventType: eventType[row.ClusterID], Symbol: sym, Direction: dir, AvailableAt: at,
		})
	}
	return out, nil
}

// LoadDailyBars 读日线。缺开高低收或前收的行不返回，由调用方按停牌处理，不补 0。
func (r *repo) LoadDailyBars(ctx context.Context, symbols []string, from, until time.Time) (map[string][]impact.Bar, error) {
	out := make(map[string][]impact.Bar, len(symbols))
	if len(symbols) == 0 {
		return out, nil
	}
	rows, err := r.client.MarketData.Query().
		Where(marketdata.SymbolIn(symbols...), marketdata.FreqEQ("1d"), marketdata.BarTimeGTE(from), marketdata.BarTimeLT(closedBefore(until))).
		Order(marketdata.ByBarTime()).
		All(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range rows {
		if m.Open == nil || m.High == nil || m.Low == nil || m.Close == nil || m.PreClose == nil || m.Volume == nil {
			continue
		}
		b := impact.Bar{Date: m.BarTime.In(tradecal.Shanghai()), Open: *m.Open, High: *m.High, Low: *m.Low, Close: *m.Close, PreClose: *m.PreClose, Volume: *m.Volume}
		if ratio, rerr := ashare.RatioOn(m.Symbol, false, b.Date); rerr == nil && b.PreClose > 0 {
			b.LimitUp, b.LimitDown = ashare.Limit(b.PreClose, ratio)
		}
		// 历史 ST 状态不在日线里：全天一个价且涨跌超过 4.5%，就是 5% 档的一字板。
		if b.High == b.Low && b.PreClose > 0 && math.Abs(b.Close/b.PreClose-1) > 0.045 {
			if b.Close > b.PreClose {
				b.LimitUp = b.Close
			} else {
				b.LimitDown = b.Close
			}
		}
		out[m.Symbol] = append(out[m.Symbol], b)
	}
	return out, nil
}

// closedBefore 排除当天还没收盘的日线：盘中合成的日线不是收盘价。
func closedBefore(until time.Time) time.Time {
	d := until.In(tradecal.Shanghai())
	start := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, d.Location())
	if d.Hour() >= 15 {
		return start.AddDate(0, 0, 1)
	}
	return start
}

// LoadMarketDays 读沪深 300 日线，作为市场收益与交易日历。
func (r *repo) LoadMarketDays(ctx context.Context, from, until time.Time) ([]impact.MarketDay, error) {
	rows, err := r.client.MarketData.Query().
		Where(marketdata.SymbolEQ(impactBenchmark), marketdata.FreqEQ("1d"), marketdata.BarTimeGTE(from), marketdata.BarTimeLT(closedBefore(until))).
		Order(marketdata.ByBarTime()).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]impact.MarketDay, 0, len(rows))
	var prev *float64
	for _, m := range rows {
		if m.Close == nil {
			continue
		}
		base := prev
		if m.PreClose != nil && *m.PreClose > 0 {
			base = m.PreClose
		}
		prev = m.Close
		if base == nil {
			continue
		}
		d := impact.MarketDay{Date: m.BarTime.In(tradecal.Shanghai()), Return: *m.Close / *base - 1}
		if m.Open != nil && *m.Open > 0 {
			o := *m.Open / *base - 1
			d.Open = &o
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date.Before(out[j].Date) })
	return out, nil
}

func (r *repo) ClusterEventTypes(ctx context.Context, clusterIDs []int) (map[int]string, error) {
	out := make(map[int]string, len(clusterIDs))
	if len(clusterIDs) == 0 {
		return out, nil
	}
	rows, err := r.client.IntelCluster.Query().Where(intelcluster.IDIn(clusterIDs...)).
		Select(intelcluster.FieldID, intelcluster.FieldEventType).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range rows {
		out[c.ID] = c.EventType
	}
	return out, nil
}

// UpcomingUnlockRatio 汇总窗口内的解禁占流通比例。没有任何一行带比例时返回 nil，不返回 0。
func (r *repo) UpcomingUnlockRatio(ctx context.Context, symbol string, from, until time.Time) (*float64, error) {
	rows, err := r.client.EquityUnlock.Query().
		Where(equityunlock.SymbolEQ(symbol), equityunlock.FreeDateGT(from), equityunlock.FreeDateLTE(until)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	sum, any := 0.0, false
	for _, row := range rows {
		if row.RatioPct != nil {
			sum, any = sum+*row.RatioPct/100, true
		}
	}
	if !any {
		return nil, nil
	}
	return &sum, nil
}
