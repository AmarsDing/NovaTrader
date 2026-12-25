package data

import (
	"context"
	"sort"
	"strconv"
	"time"

	"server/app/brain/internal/biz"
	"server/ent"
	"server/ent/intellink"
	"server/ent/marketdata"
	"server/ent/marketsentiment"
	"server/ent/newssentiment"
	"server/ent/position"
	"server/ent/stockbasic"
	"server/ent/stockfactor"
	"server/pkg/tradecal"

	entsql "entgo.io/ent/dialect/sql"
)

type marketRepo struct {
	db *ent.Client
}

func NewMarketRepo(db *ent.Client) biz.MarketRepo {
	return &marketRepo{db: db}
}

func (r *marketRepo) Stock(ctx context.Context, symbol string) (*biz.StockInfo, error) {
	row, err := r.db.StockBasic.Query().Where(stockbasic.StockCodeEQ(symbol)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	info := &biz.StockInfo{Symbol: row.StockCode, Name: row.StockName, CircMV: row.CircMv, PE: row.PeTtm}
	if row.Industry != nil {
		info.Industry = *row.Industry
	}
	if row.Concept != nil {
		info.Concept = *row.Concept
	}
	return info, nil
}

func (r *marketRepo) DailyBars(ctx context.Context, symbol string, asOf time.Time, n int) ([]biz.Bar, error) {
	rows, err := r.db.MarketData.Query().
		Where(
			marketdata.SymbolEQ(symbol),
			marketdata.FreqEQ("1d"),
			marketdata.BarTimeLT(dailyBarCutoff(asOf)),
			// 「没取到≠0」：OHLC 缺一即不完整（写入侧已拦非正价，NULL 价=写入不完整），
			// SQL 层挡掉，不完整行不进指标序列，禁止 deref 成 0 价。
			marketdata.OpenNotNil(),
			marketdata.HighNotNil(),
			marketdata.LowNotNil(),
			marketdata.CloseNotNil(),
		).
		Order(marketdata.ByBarTime(entsql.OrderDesc())).
		Limit(n).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.Bar, len(rows))
	for i, row := range rows {
		out[len(rows)-1-i] = biz.Bar{
			Time:      row.BarTime,
			Open:      deref(row.Open),
			High:      deref(row.High),
			Low:       deref(row.Low),
			Close:     deref(row.Close),
			Volume:    derefInt(row.Volume),
			Amount:    deref(row.Amount),
			AdjFactor: row.AdjFactor,
		}
	}
	return out, nil
}

// dailyBarCutoff 是 asOf 时刻可见日线的开区间上界。日线 bar_time 记当日零点（有的源记 15:00），
// 直接用 bar_time <= asOf 会让「当日 10:05」读到当日收盘价：历史回放就是前视，
// 盘中则把未走完的临时日线当成最新收盘价。15:00 封盘前只给到上一日。
func dailyBarCutoff(asOf time.Time) time.Time {
	t := asOf.In(tradecal.Shanghai())
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, tradecal.Shanghai())
	if t.Hour() < 15 {
		return d
	}
	return d.AddDate(0, 0, 1)
}

// linkLead 是情报入库可以早于其发布时间的最大跨度：公告常在前一晚或周五收到，发布日写的是下一个公告日。
const linkLead = 7 * 24 * time.Hour

func (r *marketRepo) StockNews(ctx context.Context, symbol string, from, to time.Time, limit int) ([]biz.Intel, error) {
	links, err := r.db.IntelLink.Query().
		// 关联表只增不删；不限时间的话热门股几年下来有上万个编号，全部塞进下面的 IN。
		Where(intellink.TargetTypeEQ("stock"), intellink.TargetEQ(symbol), intellink.CreatedAtGTE(from.Add(-linkLead))).
		Select(intellink.FieldNewsID).
		All(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int, 0, len(links))
	for _, l := range links {
		ids = append(ids, l.NewsID)
	}
	match := newssentiment.StockCodeEQ(symbol)
	if len(ids) > 0 {
		match = newssentiment.Or(match, newssentiment.IDIn(ids...))
	}
	rows, err := r.db.NewsSentiment.Query().
		Where(
			newssentiment.StatusEQ("scored"),
			match,
			newssentiment.PublishTimeGTE(from),
			newssentiment.PublishTimeLTE(to),
		).
		Order(newssentiment.ByImportance(entsql.OrderDesc()), newssentiment.ByPublishTime(entsql.OrderDesc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return toIntel(rows), nil
}

func (r *marketRepo) MarketNews(ctx context.Context, from, to time.Time, minImportance, limit int) ([]biz.Intel, error) {
	rows, err := r.db.NewsSentiment.Query().
		Where(
			newssentiment.StatusEQ("scored"),
			newssentiment.ImportanceGTE(minImportance),
			newssentiment.PublishTimeGTE(from),
			newssentiment.PublishTimeLTE(to),
		).
		Order(newssentiment.ByImportance(entsql.OrderDesc()), newssentiment.ByPublishTime(entsql.OrderDesc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return toIntel(rows), nil
}

func (r *marketRepo) Holdings(ctx context.Context) ([]biz.Holding, error) {
	rows, err := r.db.Position.Query().
		Where(position.QuantityGT(0)).
		Order(position.ByBook(), position.BySymbol()).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.Holding, 0, len(rows))
	for _, row := range rows {
		out = append(out, biz.Holding{
			Book: row.Book, Symbol: row.Symbol, Quantity: row.Quantity, Available: row.Available,
			AvgCost: row.AvgCost, Price: row.CurrentPrice, PnL: row.Pnl,
		})
	}
	return out, nil
}

// kindOrder 决定同一交易日内同名因子以哪个截面为准：收盘覆盖盘中，盘中覆盖竞价，资金截面只补自己的键。
// 跨日一律以较新的交易日为准，否则昨日收盘会盖掉今日盘中（今日 -6.5% 被读成昨日的 +9.98%）。
var kindOrder = []string{"capital", "auction", "intraday", "close"}

// factorMaxAge 早于此的因子行不再进事实包：长期停牌股的旧读数不能冒充当前读数。取 15 天以覆盖春节、国庆长假。
const factorMaxAge = 15 * 24 * time.Hour

func (r *marketRepo) Factors(ctx context.Context, symbol string, asOf time.Time) (map[string]float64, error) {
	rows, err := r.db.StockFactor.Query().
		Where(stockfactor.SymbolEQ(symbol), stockfactor.AsOfLTE(asOf), stockfactor.AsOfGTE(asOf.Add(-factorMaxAge)), stockfactor.StaleEQ(false)).
		Order(stockfactor.ByAsOf(entsql.OrderDesc())).
		Limit(40).
		All(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	rank := map[string]int{}
	for i, k := range kindOrder {
		rank[k] = i + 1
	}
	newest := rows[0].TradeDate
	for _, row := range rows {
		if row.TradeDate.After(newest) {
			newest = row.TradeDate
		}
	}
	// 按（交易日，截面优先级，时刻）升序叠加，后写的覆盖先写的。
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if !a.TradeDate.Equal(b.TradeDate) {
			return a.TradeDate.Before(b.TradeDate)
		}
		if rank[a.Kind] != rank[b.Kind] {
			return rank[a.Kind] < rank[b.Kind]
		}
		return a.AsOf.Before(b.AsOf)
	})
	out := map[string]float64{}
	for _, row := range rows {
		// 竞价读数只在当天有意义，前一日的竞价涨幅不能标成「竞价涨幅」给今天用。
		if rank[row.Kind] == 0 || (row.Kind == "auction" && !row.TradeDate.Equal(newest)) {
			continue
		}
		for k, v := range row.Factors {
			out[k] = v
		}
	}
	return out, nil
}

func (r *marketRepo) Phase(ctx context.Context, asOf time.Time) (string, error) {
	row, err := r.db.MarketSentiment.Query().
		Where(marketsentiment.AsOfLTE(asOf), marketsentiment.StaleEQ(false)).
		Order(marketsentiment.ByAsOf(entsql.OrderDesc())).
		First(ctx)
	if ent.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.Phase, nil
}

func toIntel(rows []*ent.NewsSentiment) []biz.Intel {
	out := make([]biz.Intel, 0, len(rows))
	for _, row := range rows {
		n := biz.Intel{
			ID:          "N:" + strconv.Itoa(row.ID),
			Title:       derefStr(row.NewsTitle),
			Body:        derefStr(row.Content),
			Source:      derefStr(row.Source),
			SentimentOK: row.SentimentScore != nil,
			Sentiment:   deref(row.SentimentScore),
			Importance:  row.Importance,
			Symbol:      derefStr(row.StockCode),
		}
		if row.PublishTime != nil {
			n.Time = *row.PublishTime
		}
		out = append(out, n)
	}
	return out
}

// deref 哨兵转换：NULL → 0，仅容许在字段语义上 0=缺失的消费方使用（见 dataformat 纪律）。
// 情感分不在此列——0 是「中性」，不是「没取到」，请用 SentimentOK（toIntel 已迁）。
func deref(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func derefInt(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
