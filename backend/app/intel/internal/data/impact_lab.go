package data

import (
	"context"
	"sort"
	"strings"
	"time"

	"server/app/intel/internal/biz"
	"server/ent"
	"server/ent/causalgraphnode"
	"server/ent/companyexposure"
	"server/ent/eventabnormalreturn"
	"server/ent/eventimpactcoef"
	"server/ent/eventimpactforecast"
	"server/ent/eventimpactprofile"
	"server/ent/eventimpactsettlement"
	"server/ent/eventpropagationhit"
	"server/ent/intelcluster"
	"server/ent/marginmarket"
	"server/ent/marketsentiment"
	"server/ent/newssentiment"
	"server/ent/overseasquote"
	"server/ent/sector"
	"server/ent/sectorheat"
	"server/ent/stockbasic"
	"server/pkg/impact"
	"server/pkg/tradecal"

	"entgo.io/ent/dialect/sql"
)

var _ biz.ImpactLabStore = (*repo)(nil)

const labBatch = 500

// pgDay 把上海日期写成 date 列要的 UTC 零点；fromPgDay 读回上海零点。直接写上海零点会差一天。
func pgDay(t time.Time) time.Time {
	d := t.In(tradecal.Shanghai())
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
}

func fromPgDay(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, tradecal.Shanghai())
}

func batches(n int, fn func(lo, hi int) error) error {
	for lo := 0; lo < n; lo += labBatch {
		if err := fn(lo, min(lo+labBatch, n)); err != nil {
			return err
		}
	}
	return nil
}

// availableTimes 返回画像 → 市场最早能知道的时刻，规则与公司事件相同；时刻是猜的不返回。
func (r *repo) availableTimes(ctx context.Context, rows []*ent.EventImpactProfile) (map[int]time.Time, error) {
	ids := make([]int, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ClusterID)
	}
	clusters, err := r.client.IntelCluster.Query().Where(intelcluster.IDIn(ids...)).
		Select(intelcluster.FieldID, intelcluster.FieldHeadNewsID).All(ctx)
	if err != nil {
		return nil, err
	}
	head := map[int]int{}
	newsIDs := make([]int, 0, len(clusters))
	for _, c := range clusters {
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
	byNews := map[int]time.Time{}
	for _, n := range news {
		if n.PublishTimeGuessed || n.PublishTime == nil {
			continue
		}
		at := *n.PublishTime
		if lag := n.ReceivedAt.Sub(at); lag > 0 && lag <= backfillLag {
			at = n.ReceivedAt
		}
		byNews[n.ID] = at
	}
	out := map[int]time.Time{}
	for _, row := range rows {
		if at, ok := byNews[head[row.ClusterID]]; ok {
			out[row.ID] = at
		}
	}
	return out, nil
}

// ListHistoricalTopicEvents 返回某大类下有明确方向的历史事件及其一跳受影响行业。
func (r *repo) ListHistoricalTopicEvents(ctx context.Context, category string, since, until time.Time, limit int) ([]biz.TopicEvent, error) {
	rows, err := r.client.EventImpactProfile.Query().
		Where(
			eventimpactprofile.TaxonomyCodeHasPrefix(category+"_"),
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
	available, err := r.availableTimes(ctx, rows)
	if err != nil {
		return nil, err
	}
	ids := make([]int, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	hits, err := r.client.EventPropagationHit.Query().
		Where(eventpropagationhit.ProfileIDIn(ids...), eventpropagationhit.HopCountEQ(1), eventpropagationhit.DirectionNEQ(0)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	nodes, err := r.client.CausalGraphNode.Query().Where(causalgraphnode.NodeTypeEQ("sector")).
		Select(causalgraphnode.FieldID, causalgraphnode.FieldNodeKey).All(ctx)
	if err != nil {
		return nil, err
	}
	keyOf := map[int]string{}
	for _, n := range nodes {
		keyOf[n.ID] = n.NodeKey
	}
	sectors := map[int]map[string]int8{}
	for _, h := range hits {
		key := keyOf[h.TargetNodeID]
		if key == "" {
			continue
		}
		if sectors[h.ProfileID] == nil {
			sectors[h.ProfileID] = map[string]int8{}
		}
		sectors[h.ProfileID][key] = h.Direction
	}
	out := make([]biz.TopicEvent, 0, len(rows))
	for _, row := range rows {
		at, ok := available[row.ID]
		if !ok || !at.Before(until) {
			continue
		}
		dir := int8(1)
		if *row.InitialMagnitude < 0 {
			dir = -1
		}
		out = append(out, biz.TopicEvent{
			HistoricalEvent: biz.HistoricalEvent{ProfileID: row.ID, TaxonomyCode: row.TaxonomyCode, Direction: dir, AvailableAt: at},
			Sectors:         sectors[row.ID],
		})
	}
	return out, nil
}

// sectorCodes 返回 行业名 → 代码，行业优先于概念。
func (r *repo) sectorCodes(ctx context.Context, names []string) (map[string]string, error) {
	rows, err := r.client.Sector.Query().Where(sector.NameIn(names...)).All(ctx)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if (rows[i].Kind == "industry") != (rows[j].Kind == "industry") {
			return rows[i].Kind == "industry"
		}
		return rows[i].Code < rows[j].Code
	})
	out := map[string]string{}
	for _, s := range rows {
		if _, ok := out[s.Name]; !ok {
			out[s.Name] = s.Code
		}
	}
	return out, nil
}

// LoadSectorBars 用每日最后一次板块快照的成分股平均涨跌合成日线。当天未收盘的不返回。
func (r *repo) LoadSectorBars(ctx context.Context, names []string, from, until time.Time) (map[string][]impact.Bar, error) {
	out := map[string][]impact.Bar{}
	if len(names) == 0 {
		return out, nil
	}
	codes, err := r.sectorCodes(ctx, names)
	if err != nil || len(codes) == 0 {
		return out, err
	}
	list := make([]string, 0, len(codes))
	for _, c := range codes {
		list = append(list, c)
	}
	rows, err := r.client.SectorHeat.Query().
		Where(sectorheat.SectorCodeIn(list...), sectorheat.TradeDateGTE(pgDay(from)), sectorheat.TradeDateLT(pgDay(closedBefore(until)))).
		Order(sectorheat.ByTradeDate(), sectorheat.ByAsOf()).
		Select(sectorheat.FieldSectorCode, sectorheat.FieldTradeDate, sectorheat.FieldAsOf, sectorheat.FieldAvgPct, sectorheat.FieldMemberCount).All(ctx)
	if err != nil {
		return nil, err
	}
	byCode := map[string][]impact.Bar{}
	for _, h := range rows {
		day := fromPgDay(h.TradeDate)
		// 只认收盘后的快照：盘中均值不是当日涨跌。
		if h.MemberCount <= 0 || h.AsOf.Before(day.Add(15*time.Hour)) {
			continue
		}
		b := impact.Bar{Date: day, PreClose: 100, Close: 100 + h.AvgPct, Volume: 1}
		b.High, b.Low = max(b.PreClose, b.Close), min(b.PreClose, b.Close)
		list := byCode[h.SectorCode]
		if n := len(list); n > 0 && list[n-1].Date.Equal(day) {
			list[n-1] = b
		} else {
			list = append(list, b)
		}
		byCode[h.SectorCode] = list
	}
	for name, code := range codes {
		if b := byCode[code]; len(b) > 0 {
			out[name] = b
		}
	}
	return out, nil
}

// LoadOverseasCloses 读外盘收盘，按日期升序。收盘缺失的不返回。
func (r *repo) LoadOverseasCloses(ctx context.Context, codes []string, from, until time.Time) (map[string][]biz.OverseasClose, error) {
	rows, err := r.client.OverseasQuote.Query().
		Where(overseasquote.CodeIn(codes...), overseasquote.TradeDateGTE(pgDay(from)), overseasquote.TradeDateLTE(pgDay(until)), overseasquote.CloseNotNil()).
		Order(overseasquote.ByTradeDate()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]biz.OverseasClose{}
	for _, q := range rows {
		if *q.Close > 0 {
			out[q.Code] = append(out[q.Code], biz.OverseasClose{Day: fromPgDay(q.TradeDate), Close: *q.Close})
		}
	}
	return out, nil
}

// LoadPulseDays 读每日资金与情绪。涨跌家数全为 0 说明当天没取到，不当成真实的 0。
func (r *repo) LoadPulseDays(ctx context.Context, since, until time.Time) ([]biz.PulseDay, error) {
	days := map[time.Time]*biz.PulseDay{}
	at := func(t time.Time) *biz.PulseDay {
		d := fromPgDay(t)
		if days[d] == nil {
			days[d] = &biz.PulseDay{Date: d}
		}
		return days[d]
	}
	mood, err := r.client.MarketSentiment.Query().
		Where(marketsentiment.TradeDateGTE(pgDay(since)), marketsentiment.TradeDateLTE(pgDay(until)), marketsentiment.AsOfLTE(until)).
		Order(marketsentiment.ByAsOf()).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range mood {
		if m.Stale || m.Advance+m.Decline == 0 {
			continue
		}
		d := at(m.TradeDate)
		up, down, lu, ld, br := m.Advance, m.Decline, m.UpCount, m.DownCount, m.BrokenRate
		d.Advance, d.Decline, d.LimitUp, d.LimitDown, d.Phase = &up, &down, &lu, &ld, m.Phase
		if lu+m.BrokenCount > 0 {
			d.BrokenRate = &br
		}
		if m.Amount > 0 && !m.AsOf.Before(d.Date.Add(15*time.Hour)) { // 盘中成交额不能和全天比
			amt := m.Amount
			d.Amount = &amt
		}
	}
	margin, err := r.client.MarginMarket.Query().
		Where(marginmarket.TradeDateGTE(pgDay(since)), marginmarket.TradeDateLTE(pgDay(until)), marginmarket.ExchangeIn("SSE", "SZSE")).All(ctx)
	if err != nil {
		return nil, err
	}
	type pair struct {
		net float64
		n   int
	}
	sum := map[time.Time]pair{}
	for _, m := range margin {
		if m.Rzmre == nil || m.Rzche == nil {
			continue
		}
		d := fromPgDay(m.TradeDate)
		p := sum[d]
		sum[d] = pair{p.net + *m.Rzmre - *m.Rzche, p.n + 1}
	}
	for d, p := range sum {
		// 融资数据次日早上公布；两所缺一就不是全市场。
		if p.n == 2 && !d.AddDate(0, 0, 1).Add(8*time.Hour).After(until) {
			net := p.net
			at(pgDay(d)).MarginNetBuy = &net
		}
	}
	out := make([]biz.PulseDay, 0, len(days))
	for _, d := range days {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date.Before(out[j].Date) })
	return out, nil
}

// SectorStocks 返回行业最近一次快照里的领涨股与中军。
func (r *repo) SectorStocks(ctx context.Context, names []string, asOf time.Time) (map[string][]biz.SectorStock, error) {
	out := map[string][]biz.SectorStock{}
	codes, err := r.sectorCodes(ctx, names)
	if err != nil || len(codes) == 0 {
		return out, err
	}
	var symbols []string
	raw := map[string][]biz.SectorStock{}
	for name, code := range codes {
		h, err := r.client.SectorHeat.Query().
			Where(sectorheat.SectorCodeEQ(code), sectorheat.AsOfLTE(asOf), sectorheat.TradeDateGTE(pgDay(asOf.AddDate(0, 0, -15)))).
			Order(sectorheat.ByAsOf(sql.OrderDesc())).First(ctx)
		if ent.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if h.LeaderSymbol != "" {
			raw[name] = append(raw[name], biz.SectorStock{Symbol: h.LeaderSymbol, Role: "leader"})
			symbols = append(symbols, h.LeaderSymbol)
		}
		if h.CoreSymbol != "" && h.CoreSymbol != h.LeaderSymbol {
			raw[name] = append(raw[name], biz.SectorStock{Symbol: h.CoreSymbol, Role: "core"})
			symbols = append(symbols, h.CoreSymbol)
		}
	}
	stockNames, err := r.StockNames(ctx, symbols)
	if err != nil {
		return nil, err
	}
	for name, list := range raw {
		for _, s := range list {
			if s.Name = stockNames[s.Symbol]; s.Name == "" {
				s.Name = s.Symbol
			}
			out[name] = append(out[name], s)
		}
	}
	return out, nil
}

func (r *repo) StockNames(ctx context.Context, symbols []string) (map[string]string, error) {
	out := map[string]string{}
	if len(symbols) == 0 {
		return out, nil
	}
	rows, err := r.client.StockBasic.Query().Where(stockbasic.StockCodeIn(symbols...)).
		Select(stockbasic.FieldStockCode, stockbasic.FieldStockName).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range rows {
		out[s.StockCode] = s.StockName
	}
	return out, nil
}

// SaveAbnormalReturns 按（事件，标的，窗口）覆盖写入。
func (r *repo) SaveAbnormalReturns(ctx context.Context, rows []biz.AbnormalReturn) error {
	// 同一批里键重复会让 ON CONFLICT 报错，保留最后一条。
	type key struct {
		id  int
		sym string
		h   int
	}
	at := map[key]int{}
	uniq := make([]biz.AbnormalReturn, 0, len(rows))
	for _, x := range rows {
		k := key{x.ProfileID, x.Symbol, x.Horizon}
		if i, ok := at[k]; ok {
			uniq[i] = x
			continue
		}
		at[k] = len(uniq)
		uniq = append(uniq, x)
	}
	return batches(len(uniq), func(lo, hi int) error {
		bulk := make([]*ent.EventAbnormalReturnCreate, 0, hi-lo)
		for _, x := range uniq[lo:hi] {
			c := r.client.EventAbnormalReturn.Create().
				SetProfileID(x.ProfileID).SetSymbol(x.Symbol).SetHorizon(x.Horizon).SetTaxonomyCode(x.TaxonomyCode).SetEventType(x.EventType).
				SetDirection(x.Direction).SetAvailableAt(x.AvailableAt).SetDay0(pgDay(x.Day0)).
				SetNillableCarEvent(x.CarEvent).SetNillableCarTradable(x.CarTradable).SetEventStatus(x.EventStatus).SetTradableStatus(x.TradableStatus).
				SetBenchmark(x.Benchmark).SetDegraded(x.Degraded).SetBeta(x.Beta).SetSigma(x.Sigma).SetEstDays(x.EstDays)
			if x.EntryDate != nil {
				c.SetEntryDate(pgDay(*x.EntryDate))
			}
			bulk = append(bulk, c)
		}
		return r.client.EventAbnormalReturn.CreateBulk(bulk...).
			OnConflictColumns(eventabnormalreturn.FieldProfileID, eventabnormalreturn.FieldSymbol, eventabnormalreturn.FieldHorizon).
			UpdateNewValues().Exec(ctx)
	})
}

// SaveCoefs 写一版系数。同一版本重跑时覆盖，旧版本保留。
func (r *repo) SaveCoefs(ctx context.Context, rows []biz.CoefRow) error {
	return batches(len(rows), func(lo, hi int) error {
		bulk := make([]*ent.EventImpactCoefCreate, 0, hi-lo)
		for _, x := range rows[lo:hi] {
			bulk = append(bulk, r.client.EventImpactCoef.Create().
				SetVersion(x.Version).SetCategory(x.Category).SetPath(strings.Join(x.Path, "|")).SetHorizon(x.Horizon).SetKind(x.Kind).
				SetNEvents(x.N).SetNDates(x.Dates).SetNEff(x.NEff).SetThetaRaw(x.Raw).SetRawSe(x.RawSE).SetThetaPost(x.Post).SetSePost(x.PostSE).
				SetShrinkW(x.Weight).SetEventSd(x.EventSD).SetUpRatio(x.UpRatio).SetMedian(x.Median).SetPValue(x.PValue).SetDiscovered(x.Discovered).
				SetGrade(string(x.Grade)).SetNillableHalfLife(x.HalfLife).SetNillableHalfLifeLo(x.HalfLifeLo).SetNillableHalfLifeHi(x.HalfLifeHi).
				SetTrainTo(x.TrainTo))
		}
		return r.client.EventImpactCoef.CreateBulk(bulk...).
			OnConflictColumns(eventimpactcoef.FieldVersion, eventimpactcoef.FieldCategory, eventimpactcoef.FieldPath, eventimpactcoef.FieldHorizon, eventimpactcoef.FieldKind).
			UpdateNewValues().Exec(ctx)
	})
}

func (r *repo) LatestCoefs(ctx context.Context, category string) ([]biz.CoefRow, error) {
	var cats []string
	q := r.client.EventImpactCoef.Query()
	if category != "" {
		q.Where(eventimpactcoef.CategoryIn(category, category+"/SECTOR"))
	}
	if err := q.Unique(true).Select(eventimpactcoef.FieldCategory).Scan(ctx, &cats); err != nil {
		return nil, err
	}
	var out []biz.CoefRow
	for _, c := range cats {
		last, err := r.client.EventImpactCoef.Query().Where(eventimpactcoef.CategoryEQ(c)).
			Order(eventimpactcoef.ByTrainTo(sql.OrderDesc()), eventimpactcoef.ByID(sql.OrderDesc())).First(ctx)
		if err != nil {
			return nil, err
		}
		rows, err := r.client.EventImpactCoef.Query().Where(eventimpactcoef.CategoryEQ(c), eventimpactcoef.VersionEQ(last.Version)).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, x := range rows {
			out = append(out, biz.CoefRow{
				Coef: impact.Coef{
					Key: x.Path, Path: strings.Split(x.Path, "|"), N: x.NEvents, Dates: x.NDates, NEff: x.NEff, Raw: x.ThetaRaw, RawSE: x.RawSe,
					Post: x.ThetaPost, PostSE: x.SePost, Weight: x.ShrinkW, EventSD: x.EventSd, UpRatio: x.UpRatio, Median: x.Median, PValue: x.PValue,
					Discovered: x.Discovered, Grade: impact.Grade(x.Grade),
				},
				Version: x.Version, Category: x.Category, Horizon: x.Horizon, Kind: x.Kind,
				HalfLife: x.HalfLife, HalfLifeLo: x.HalfLifeLo, HalfLifeHi: x.HalfLifeHi, TrainTo: x.TrainTo,
			})
		}
	}
	return out, nil
}

// InsertForecasts 只插不改。已存在的编号直接跳过，后来的重跑改不了已经发出的预测。
func (r *repo) InsertForecasts(ctx context.Context, rows []biz.ForecastRow) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	ids := make([]string, 0, len(rows))
	for _, x := range rows {
		ids = append(ids, x.ID)
	}
	var have []string
	if err := r.client.EventImpactForecast.Query().Where(eventimpactforecast.ForecastIDIn(ids...)).
		Select(eventimpactforecast.FieldForecastID).Scan(ctx, &have); err != nil {
		return 0, err
	}
	old := map[string]bool{}
	for _, id := range have {
		old[id] = true
	}
	var bulk []*ent.EventImpactForecastCreate
	for _, x := range rows {
		if old[x.ID] {
			continue
		}
		old[x.ID] = true
		bulk = append(bulk, r.client.EventImpactForecast.Create().
			SetForecastID(x.ID).SetEventID(x.EventID).SetSymbol(x.Symbol).SetTypePath(x.Type).SetCoefVersion(x.CoefVersion).
			SetIssuedAt(x.IssuedAt).SetHorizon(x.Horizon).SetDueAt(x.DueAt).SetSide(x.Side).SetPointBp(x.PointBP).SetLo80Bp(x.Lo80).SetHi80Bp(x.Hi80).
			SetProbPositive(x.ProbPositive).SetAction(string(x.Action)).SetGrade(x.Grade).SetTitle(cutRunes(x.Title, 80)).SetDigest(x.Digest))
	}
	if len(bulk) == 0 {
		return 0, nil
	}
	err := r.client.EventImpactForecast.CreateBulk(bulk...).
		OnConflictColumns(eventimpactforecast.FieldForecastID).Ignore().Exec(ctx)
	return len(bulk), err
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func toForecast(x *ent.EventImpactForecast) biz.ForecastRow {
	return biz.ForecastRow{
		Forecast: impact.Forecast{
			ID: x.ForecastID, EventID: x.EventID, Symbol: x.Symbol, Type: x.TypePath, CoefVersion: x.CoefVersion, IssuedAt: x.IssuedAt, Horizon: x.Horizon,
			DueAt: x.DueAt, PointBP: x.PointBp, Lo80: x.Lo80Bp, Hi80: x.Hi80Bp, ProbPositive: x.ProbPositive, Action: impact.Action(x.Action), Digest: x.Digest,
		},
		Side: x.Side, Grade: x.Grade, Title: x.Title,
	}
}

// DueForecasts 返回已到期、还没有对账行的预测，最早到期的在前。
func (r *repo) DueForecasts(ctx context.Context, now time.Time, limit int) ([]biz.ForecastRow, error) {
	rows, err := r.client.EventImpactForecast.Query().
		Where(eventimpactforecast.DueAtLTE(now), func(s *sql.Selector) {
			t := sql.Table(eventimpactsettlement.Table)
			s.Where(sql.NotIn(s.C(eventimpactforecast.FieldForecastID), sql.Select(t.C(eventimpactsettlement.FieldForecastID)).From(t)))
		}).
		Order(eventimpactforecast.ByDueAt()).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.ForecastRow, 0, len(rows))
	for _, x := range rows {
		out = append(out, toForecast(x))
	}
	return out, nil
}

func (r *repo) InsertSettlement(ctx context.Context, id, status string, realizedBP *float64, at time.Time) error {
	return r.client.EventImpactSettlement.Create().
		SetForecastID(id).SetStatus(status).SetNillableRealizedBp(realizedBP).SetSettledAt(at).
		OnConflictColumns(eventimpactsettlement.FieldForecastID).Ignore().Exec(ctx)
}

func (r *repo) ListForecasts(ctx context.Context, since time.Time, limit int) ([]biz.ForecastRow, error) {
	q := r.client.EventImpactForecast.Query().Where(eventimpactforecast.IssuedAtGTE(since)).
		Order(eventimpactforecast.ByIssuedAt(sql.OrderDesc()), eventimpactforecast.ByID(sql.OrderDesc()))
	if limit > 0 {
		q.Limit(limit)
	}
	rows, err := q.All(ctx)
	if err != nil {
		return nil, err
	}
	settled, err := r.client.EventImpactSettlement.Query().Where(eventimpactsettlement.SettledAtGTE(since)).All(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*ent.EventImpactSettlement, len(settled))
	for _, s := range settled {
		byID[s.ForecastID] = s
	}
	out := make([]biz.ForecastRow, 0, len(rows))
	for _, x := range rows {
		f := toForecast(x)
		if s := byID[x.ForecastID]; s != nil {
			at := s.SettledAt
			f.Status, f.RealizedBP, f.SettledAt = s.Status, s.RealizedBp, &at
		}
		out = append(out, f)
	}
	return out, nil
}

// ListExposures 返回 asOf 时已经公布的最新一期暴露。
func (r *repo) ListExposures(ctx context.Context, symbols []string, asOf time.Time) ([]biz.CompanyExposure, error) {
	rows, err := r.client.CompanyExposure.Query().
		Where(companyexposure.SymbolIn(symbols...), companyexposure.AvailableAtLTE(asOf)).
		Order(companyexposure.ByPeriod(sql.OrderDesc())).All(ctx)
	if err != nil {
		return nil, err
	}
	out, seen := []biz.CompanyExposure{}, map[string]bool{}
	for _, x := range rows {
		k := x.Symbol + "|" + x.ExposureType
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, biz.CompanyExposure{Symbol: x.Symbol, Type: x.ExposureType, Value: x.Value, Period: fromPgDay(x.Period), Source: x.Source, AvailableAt: x.AvailableAt})
	}
	return out, nil
}

func (r *repo) SaveExposure(ctx context.Context, e biz.CompanyExposure) error {
	return r.client.CompanyExposure.Create().
		SetSymbol(e.Symbol).SetExposureType(e.Type).SetValue(e.Value).SetPeriod(pgDay(e.Period)).SetSource(cutRunes(e.Source, 60)).SetAvailableAt(e.AvailableAt).
		OnConflictColumns(companyexposure.FieldSymbol, companyexposure.FieldExposureType, companyexposure.FieldPeriod).
		UpdateNewValues().Exec(ctx)
}
