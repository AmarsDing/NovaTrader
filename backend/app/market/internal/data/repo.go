package data

import (
	"context"
	"math"
	"sort"
	"time"

	"server/app/market/internal/biz"
	"server/ent"
	"server/ent/financereport"
	"server/ent/intradayalert"
	"server/ent/lhbseat"
	"server/ent/limitboard"
	"server/ent/limitpool"
	"server/ent/marketdata"
	"server/ent/marketsentiment"
	"server/ent/moneyflow"
	"server/ent/overseasquote"
	"server/ent/sector"
	"server/ent/sectorheat"
	"server/ent/sectormember"
	"server/ent/stockbasic"
	"server/ent/stockfactor"
	"server/ent/strategyconfig"
	"server/pkg/market"
	"server/pkg/tradecal"

	entsql "entgo.io/ent/dialect/sql"
)

// batchSize 控制每条 INSERT 的行数，避免超过 PostgreSQL 65535 个参数上限。
const batchSize = 240

// SourceAgg 是本服务由分钟线合成的日线来源名。
const SourceAgg = "market_agg"

const sourcePartial = "market_partial"

// Repo 实现 biz.Repo。
type Repo struct {
	db *ent.Client
}

func NewRepo(db *ent.Client) *Repo { return &Repo{db: db} }

// pgDay 把上海日期转成 UTC 零点。date 列按日期部分存储，与连接时区无关。
func pgDay(t time.Time) time.Time {
	d := market.DateOf(t)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
}

// fromPgDay 把 date 列读回上海日期零点。
func fromPgDay(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, tradecal.Shanghai())
}

func chunks(n int, fn func(lo, hi int) error) error {
	for lo := 0; lo < n; lo += batchSize {
		hi := lo + batchSize
		if hi > n {
			hi = n
		}
		if err := fn(lo, hi); err != nil {
			return err
		}
	}
	return nil
}

// f64 ← 哨兵转换：库 NULL → 0。「没取到≠0」纪律（doc/开发文档/0.数据纪律.md §3）：
// 只允许用在消费方已把 0 当缺失处理的字段——PreClose（pkg/market indicator「0 时用上一根收盘」）、
// Volume/Amount/股本/估值类（biz 消费侧均先判 >0）。OHLC 四价严禁走这里：0 价会污染指标序列，必须整行跳过（barOK）。
func f64(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

// i64 同 f64：仅容许 0=缺失语义的字段（股本类消费侧先判 >0）。
func i64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// barOK 报告一行是不是完整 K 线：OHLC 缺一即不完整。
// 无成交分钟（含旧档案中带参考价的零成交格）只供完整性质检，不能向行情和指标提供虚拟价格。
func barOK(row *ent.MarketData) bool {
	if row.Freq == "1m" && (row.Volume == nil || *row.Volume <= 0 || row.Amount == nil || *row.Amount <= 0) {
		return false
	}
	return row.Open != nil && row.High != nil && row.Low != nil && row.Close != nil
}

// clean 去掉 NaN 和无穷大，JSON 无法编码它们。
func clean(v market.Values) map[string]float64 {
	out := make(map[string]float64, len(v))
	for k, x := range v {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			continue
		}
		out[k] = x
	}
	return out
}

func (r *Repo) LoadStocks(ctx context.Context) ([]market.StockInfo, error) {
	rows, err := r.db.StockBasic.Query().Where(stockbasic.DelistDateIsNil()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]market.StockInfo, 0, len(rows))
	for _, row := range rows {
		info := market.StockInfo{
			Symbol: row.StockCode, Name: row.StockName, ST: row.StFlag, Suspended: row.SuspendFlag,
			FloatShare: i64(row.FloatShare),
		}
		if row.ListDate != nil {
			info.ListDate = fromPgDay(*row.ListDate)
		}
		out = append(out, info)
	}
	return out, nil
}

// StockBasic 读单券静态（报价侧）。无行返回 Found=false，不是错误。
func (r *Repo) StockBasic(ctx context.Context, symbol string) (biz.StockBasicRow, error) {
	row, err := r.db.StockBasic.Query().Where(stockbasic.StockCodeEQ(symbol)).Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return biz.StockBasicRow{}, nil
		}
		return biz.StockBasicRow{}, err
	}
	out := biz.StockBasicRow{
		Found: true, Name: row.StockName, Market: row.Market,
		TotalShare: i64(row.TotalShare), FloatShare: i64(row.FloatShare),
		CircMv: f64(row.CircMv), PeTtm: f64(row.PeTtm), Pb: f64(row.Pb),
		ST: row.StFlag, Suspended: row.SuspendFlag,
	}
	if row.ListDate != nil {
		out.ListDate = fromPgDay(*row.ListDate)
	}
	return out, nil
}

func toDayBar(row *ent.MarketData) market.DayBar {
	return market.DayBar{
		Symbol: row.Symbol, Time: row.BarTime.In(tradecal.Shanghai()),
		Incomplete: row.Source == sourcePartial || row.Source == "tdx_bj_total",
		Open:       f64(row.Open), High: f64(row.High), Low: f64(row.Low), Close: f64(row.Close),
		PreClose: f64(row.PreClose), Volume: i64(row.Volume), Amount: f64(row.Amount), Adj: row.AdjFactor,
	}
}

// DailyHistory 按 500 只一批读，避免一次把百万行读进内存。
func (r *Repo) DailyHistory(ctx context.Context, before time.Time, n int) (map[string][]market.DayBar, error) {
	syms, err := r.db.StockBasic.Query().Where(stockbasic.DelistDateIsNil()).Select(stockbasic.FieldStockCode).Strings(ctx)
	if err != nil {
		return nil, err
	}
	from := before.AddDate(0, 0, -(n*7/5 + 30))
	out := make(map[string][]market.DayBar, len(syms))
	const per = 500
	for lo := 0; lo < len(syms); lo += per {
		hi := lo + per
		if hi > len(syms) {
			hi = len(syms)
		}
		rows, err := r.db.MarketData.Query().Where(
			marketdata.SymbolIn(syms[lo:hi]...),
			marketdata.FreqEQ("1d"),
			marketdata.BarTimeGTE(from),
			marketdata.BarTimeLT(market.DateOf(before)),
		).Order(marketdata.ByBarTime()).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if !barOK(row) {
				continue
			}
			out[row.Symbol] = append(out[row.Symbol], toDayBar(row))
		}
	}
	for sym, bars := range out {
		if len(bars) > n {
			out[sym] = bars[len(bars)-n:]
		}
	}
	return out, nil
}

// SealedOn 优先用本服务的 limit_board；当天没有记录（本服务未运行）时用 M01 的 limit_pool。
func (r *Repo) SealedOn(ctx context.Context, day time.Time) (map[string]int, error) {
	rows, err := r.db.LimitBoard.Query().Where(
		limitboard.TradeDateEQ(pgDay(day)),
		limitboard.DirectionEQ(market.DirUp),
		limitboard.StatusEQ(market.StatusSealed),
	).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, row := range rows {
		out[row.Symbol] = row.Consecutive
	}
	if len(out) > 0 {
		return out, nil
	}
	pool, err := r.db.LimitPool.Query().Where(
		limitpool.TradeDateEQ(pgDay(day)),
		limitpool.PoolEQ("up"),
	).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range pool {
		c := row.Consecutive
		if c <= 0 {
			c = 1
		}
		out[row.Symbol] = c
	}
	return out, nil
}

func (r *Repo) ClosePhase(ctx context.Context, day time.Time) (market.Phase, error) {
	row, err := r.db.MarketSentiment.Query().
		Where(marketsentiment.TradeDateEQ(pgDay(day))).
		Order(marketsentiment.ByAsOf(entsql.OrderDesc())).
		First(ctx)
	if ent.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return market.Phase(row.Phase), nil
}

func (r *Repo) Config(ctx context.Context, key string) (string, error) {
	row, err := r.db.StrategyConfig.Query().Where(strategyconfig.ConfigKeyEQ(key)).Only(ctx)
	if ent.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.ConfigValue, nil
}

func (r *Repo) SaveMinuteBars(ctx context.Context, bars []market.Bar, adj map[string]float64) error {
	return chunks(len(bars), func(lo, hi int) error {
		creates := make([]*ent.MarketDataCreate, 0, hi-lo)
		for _, b := range bars[lo:hi] {
			a := adj[b.Symbol]
			if a <= 0 {
				a = 1
			}
			creates = append(creates, r.db.MarketData.Create().
				SetSymbol(b.Symbol).SetBarTime(b.Time).SetFreq("1m").
				SetOpen(b.Open).SetHigh(b.High).SetLow(b.Low).SetClose(b.Close).
				SetVolume(b.Volume).SetAmount(b.Amount).SetAdjFactor(a).SetSource(SourceAgg))
		}
		return r.db.MarketData.CreateBulk(creates...).
			OnConflict(entsql.ConflictColumns(marketdata.FieldSymbol, marketdata.FieldBarTime, marketdata.FieldFreq),
				entsql.UpdateWhere(entsql.And(entsql.ExprP("market_data.source = excluded.source"), entsql.ExprP("(market_data.open,market_data.high,market_data.low,market_data.close,market_data.volume,market_data.amount,market_data.adj_factor) IS DISTINCT FROM (excluded.open,excluded.high,excluded.low,excluded.close,excluded.volume,excluded.amount,excluded.adj_factor)")))).
			UpdateNewValues().Exec(ctx)
	})
}

// SaveDailyIfAbsent 写合成日线。M01 已写入的同日日线不覆盖。
func (r *Repo) SaveDailyIfAbsent(ctx context.Context, bars []market.DayBar) error {
	return chunks(len(bars), func(lo, hi int) error {
		creates := make([]*ent.MarketDataCreate, 0, hi-lo)
		for _, b := range bars[lo:hi] {
			a := b.Adj
			if a <= 0 {
				a = 1
			}
			source := SourceAgg
			if b.Incomplete {
				source = sourcePartial
			}
			c := r.db.MarketData.Create().
				SetSymbol(b.Symbol).SetBarTime(market.DateOf(b.Time)).SetFreq("1d").
				SetOpen(b.Open).SetHigh(b.High).SetLow(b.Low).SetClose(b.Close).
				SetVolume(b.Volume).SetAmount(b.Amount).SetAdjFactor(a).SetSource(source)
			if b.PreClose > 0 {
				c.SetPreClose(b.PreClose)
			}
			creates = append(creates, c)
		}
		return r.db.MarketData.CreateBulk(creates...).
			OnConflict(entsql.ConflictColumns(marketdata.FieldSymbol, marketdata.FieldBarTime, marketdata.FieldFreq),
				entsql.UpdateWhere(entsql.And(
					entsql.ExprP("market_data.source = '"+sourcePartial+"'"),
					entsql.ExprP("excluded.source = '"+SourceAgg+"'")))).
			UpdateNewValues().Exec(ctx)
	})
}

func (r *Repo) SaveFactors(ctx context.Context, day time.Time, kind string, rows []market.FactorRow) error {
	d := pgDay(day)
	return chunks(len(rows), func(lo, hi int) error {
		creates := make([]*ent.StockFactorCreate, 0, hi-lo)
		for _, row := range rows[lo:hi] {
			creates = append(creates, r.db.StockFactor.Create().
				SetSymbol(row.Symbol).SetTradeDate(d).SetKind(kind).SetAsOf(row.AsOf).
				SetFactors(clean(row.Values)).SetStale(row.Stale))
		}
		return r.db.StockFactor.CreateBulk(creates...).
			OnConflictColumns(stockfactor.FieldSymbol, stockfactor.FieldTradeDate, stockfactor.FieldKind, stockfactor.FieldAsOf).
			UpdateNewValues().Exec(ctx)
	})
}

func nilTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (r *Repo) SaveBoards(ctx context.Context, boards []market.LimitBoard) error {
	return chunks(len(boards), func(lo, hi int) error {
		creates := make([]*ent.LimitBoardCreate, 0, hi-lo)
		for _, b := range boards[lo:hi] {
			creates = append(creates, r.db.LimitBoard.Create().
				SetSymbol(b.Symbol).SetTradeDate(pgDay(b.TradeDate)).SetDirection(b.Direction).
				SetStatus(b.Status).SetLimitPrice(b.LimitPrice).
				SetNillableFirstSealAt(nilTime(b.FirstSealAt)).SetNillableLastSealAt(nilTime(b.LastSealAt)).
				SetNillableLastBreakAt(nilTime(b.LastBreakAt)).
				SetOpenCount(b.OpenCount).SetSealAmount(b.SealAmount).SetConsecutive(b.Consecutive).
				SetAsOf(b.AsOf))
		}
		return r.db.LimitBoard.CreateBulk(creates...).
			OnConflictColumns(limitboard.FieldSymbol, limitboard.FieldTradeDate, limitboard.FieldDirection).
			UpdateNewValues().Exec(ctx)
	})
}

func (r *Repo) SaveSentiment(ctx context.Context, s market.Sentiment) error {
	return r.db.MarketSentiment.Create().
		SetTradeDate(pgDay(s.TradeDate)).SetAsOf(s.AsOf).
		SetUpCount(s.UpCount).SetDownCount(s.DownCount).SetBrokenCount(s.BrokenCount).
		SetBrokenRate(s.BrokenRate).SetMaxHeight(s.MaxHeight).SetProfitEffect(s.ProfitEffect).
		SetAdvance(s.Advance).SetDecline(s.Decline).SetFlat(s.Flat).SetAmount(s.Amount).
		SetPhase(string(s.Phase)).SetScoreCoef(s.ScoreCoef).SetPositionScale(s.PositionScale).
		SetStale(s.Stale).
		OnConflictColumns(marketsentiment.FieldTradeDate, marketsentiment.FieldAsOf).
		UpdateNewValues().Exec(ctx)
}

// SentimentTrail 返回某日全部情绪截面（as_of 升序），盘中情绪路径数据源。
func (r *Repo) SentimentTrail(ctx context.Context, day time.Time) ([]market.Sentiment, error) {
	rows, err := r.db.MarketSentiment.Query().
		Where(marketsentiment.TradeDateEQ(pgDay(day))).
		Order(marketsentiment.ByAsOf(entsql.OrderAsc())).
		All(ctx)
	return sentimentsFromEnt(rows), err
}

// SentimentHistory 返回 as_of 在 [from, to] 内的情绪截面（升序），温度算法的历史窗口。
func (r *Repo) SentimentHistory(ctx context.Context, from, to time.Time) ([]market.Sentiment, error) {
	rows, err := r.db.MarketSentiment.Query().
		Where(marketsentiment.AsOfGTE(from), marketsentiment.AsOfLTE(to)).
		Order(marketsentiment.ByAsOf(entsql.OrderAsc())).
		All(ctx)
	return sentimentsFromEnt(rows), err
}

func sentimentsFromEnt(rows []*ent.MarketSentiment) []market.Sentiment {
	out := make([]market.Sentiment, 0, len(rows))
	for _, row := range rows {
		out = append(out, market.Sentiment{
			TradeDate: row.TradeDate, AsOf: row.AsOf,
			UpCount: row.UpCount, DownCount: row.DownCount, BrokenCount: row.BrokenCount,
			BrokenRate: row.BrokenRate, MaxHeight: row.MaxHeight, ProfitEffect: row.ProfitEffect,
			Advance: row.Advance, Decline: row.Decline, Flat: row.Flat, Amount: row.Amount,
			Phase: market.Phase(row.Phase), ScoreCoef: row.ScoreCoef, PositionScale: row.PositionScale,
			Stale: row.Stale,
		})
	}
	return out
}

// SaveIntradayAlerts 落盘中异动流水。幂等键 (symbol,kind,fired_at) 冲突静默忽略（DoNothing），
// 重放快照批次、refresh 重启不会重复落行；引擎侧 pct/price 恒为取到的真值（封/开板基准为锁定当日昨收
// limBase、急拉基准 ref>0，基准缺失不发警——0.数据纪律 §6），故直写；列保持 NULLable 以备将来真缺失写入方。
func (r *Repo) SaveIntradayAlerts(ctx context.Context, day time.Time, alerts []market.Alert) error {
	d := pgDay(day)
	creates := make([]*ent.IntradayAlertCreate, 0, len(alerts))
	for _, a := range alerts {
		creates = append(creates, r.db.IntradayAlert.Create().
			SetTradeDate(d).SetSymbol(a.Symbol).SetKind(a.Kind).
			SetPct(a.Pct).SetPrice(a.Price).SetName(a.Name).SetFiredAt(a.Time))
	}
	return r.db.IntradayAlert.CreateBulk(creates...).
		OnConflictColumns(intradayalert.FieldSymbol, intradayalert.FieldKind, intradayalert.FieldFiredAt).
		DoNothing().Exec(ctx)
}

// IntradayAlertsOn 读某日异动流水（fired_at 倒序，上限 200）；minPct>0 只留 pct ≥ minPct。
func (r *Repo) IntradayAlertsOn(ctx context.Context, day time.Time, minPct float64, symbols []string) ([]biz.IntradayAlertRow, error) {
	q := r.db.IntradayAlert.Query().Where(intradayalert.TradeDateEQ(pgDay(day)))
	if minPct > 0 {
		q = q.Where(intradayalert.PctGTE(minPct))
	}
	if len(symbols) > 0 {
		q = q.Where(intradayalert.SymbolIn(symbols...))
	}
	rows, err := q.Order(ent.Desc(intradayalert.FieldFiredAt)).Limit(200).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.IntradayAlertRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, biz.IntradayAlertRow{
			Symbol: row.Symbol, Name: row.Name, Kind: row.Kind,
			Time: row.FiredAt, Pct: row.Pct, Price: row.Price,
		})
	}
	return out, nil
}

func (r *Repo) SaveSectorHeat(ctx context.Context, day, asOf time.Time, rows []market.SectorHeat) error {
	d := pgDay(day)
	return chunks(len(rows), func(lo, hi int) error {
		creates := make([]*ent.SectorHeatCreate, 0, hi-lo)
		for _, h := range rows[lo:hi] {
			creates = append(creates, r.db.SectorHeat.Create().
				SetSectorCode(h.SectorCode).SetTradeDate(d).SetAsOf(asOf).
				SetRank(h.Rank).SetHeat(h.Heat).SetAvgPct(h.AvgPct).SetUpLimitCount(h.UpLimitCount).
				SetAdvanceRatio(h.AdvanceRatio).SetAmount(h.Amount).SetMemberCount(h.MemberCount).
				SetLeaderSymbol(h.LeaderSymbol).SetLeaderReason(h.LeaderReason).SetCoreSymbol(h.CoreSymbol).
				SetOverseasImpulse(h.OverseasImpulse))
		}
		return r.db.SectorHeat.CreateBulk(creates...).
			OnConflictColumns(sectorheat.FieldSectorCode, sectorheat.FieldTradeDate, sectorheat.FieldAsOf).
			UpdateNewValues().Exec(ctx)
	})
}

// SectorMembers 返回 day 当天有效的成分：in_date ≤ day，且 out_date 为空或晚于 day。
func (r *Repo) SectorMembers(ctx context.Context, day time.Time) (map[string][]string, map[string]string, error) {
	d := pgDay(day)
	rows, err := r.db.SectorMember.Query().Where(
		sectormember.InDateLTE(d),
		sectormember.Or(sectormember.OutDateIsNil(), sectormember.OutDateGT(d)),
	).All(ctx)
	if err != nil {
		return nil, nil, err
	}
	members := map[string][]string{}
	for _, row := range rows {
		members[row.SectorCode] = append(members[row.SectorCode], row.Symbol)
	}
	secs, err := r.db.Sector.Query().Select(sector.FieldCode, sector.FieldName).All(ctx)
	if err != nil {
		return nil, nil, err
	}
	names := make(map[string]string, len(secs))
	for _, s := range secs {
		names[s.Code] = s.Name
	}
	return members, names, nil
}

// SectorMembership 返回 symbols 在 day 当天有效的板块归属行（BE-05 反向查询）：
// in_date ≤ day，且 out_date 为空或晚于 day；板块名缺失时 Name 为空串。
func (r *Repo) SectorMembership(ctx context.Context, symbols []string, day time.Time) ([]biz.SectorMembershipRow, error) {
	d := pgDay(day)
	rows, err := r.db.SectorMember.Query().Where(
		sectormember.SymbolIn(symbols...),
		sectormember.InDateLTE(d),
		sectormember.Or(sectormember.OutDateIsNil(), sectormember.OutDateGT(d)),
	).All(ctx)
	if err != nil {
		return nil, err
	}
	codes := make([]string, 0, len(rows))
	seen := map[string]bool{}
	for _, row := range rows {
		if !seen[row.SectorCode] {
			seen[row.SectorCode] = true
			codes = append(codes, row.SectorCode)
		}
	}
	names := map[string]string{}
	if len(codes) > 0 {
		secs, err := r.db.Sector.Query().Where(sector.CodeIn(codes...)).
			Select(sector.FieldCode, sector.FieldName).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range secs {
			names[s.Code] = s.Name
		}
	}
	out := make([]biz.SectorMembershipRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, biz.SectorMembershipRow{
			Symbol: row.Symbol, SectorCode: row.SectorCode, SectorName: names[row.SectorCode],
		})
	}
	return out, nil
}

// flowOf 转换一行资金流。列改为可空之前，源缺分档时四档都写了 0；主力不为 0 而四档全 0 不可能成立，按没取到处理。
func flowOf(row *ent.MoneyFlow) market.Flow {
	f := market.Flow{MainNet: row.MainNet, SuperNet: row.SuperNet, BigNet: row.BigNet, MidNet: row.MidNet, SmallNet: row.SmallNet, Source: row.Source}
	zero := func(v *float64) bool { return v != nil && *v == 0 }
	if f.MainNet != nil && *f.MainNet != 0 && zero(f.SuperNet) && zero(f.BigNet) && zero(f.MidNet) && zero(f.SmallNet) {
		f.SuperNet, f.BigNet, f.MidNet, f.SmallNet = nil, nil, nil, nil
	}
	return f
}

// MoneyFlows 只返回当天有资金流记录的股票，每只取截至当天最近 n 天，升序。
func (r *Repo) MoneyFlows(ctx context.Context, day time.Time, n int) (map[string][]market.Flow, error) {
	d := pgDay(day)
	rows, err := r.db.MoneyFlow.Query().Where(
		moneyflow.TradeDateGTE(d.AddDate(0, 0, -(n*7/5+14))),
		moneyflow.TradeDateLTE(d),
	).Order(moneyflow.ByTradeDate()).All(ctx)
	if err != nil {
		return nil, err
	}
	type item struct {
		day  time.Time
		flow market.Flow
	}
	by := map[string][]item{}
	for _, row := range rows {
		by[row.Symbol] = append(by[row.Symbol], item{
			day:  row.TradeDate,
			flow: flowOf(row),
		})
	}
	out := make(map[string][]market.Flow, len(by))
	for sym, items := range by {
		if !items[len(items)-1].day.UTC().Equal(d) {
			continue
		}
		if len(items) > n {
			items = items[len(items)-n:]
		}
		flows := make([]market.Flow, len(items))
		for i, it := range items {
			flows[i] = it.flow
		}
		out[sym] = flows
	}
	return out, nil
}

func (r *Repo) DayAmounts(ctx context.Context, day time.Time) (map[string]float64, error) {
	start := market.DateOf(day)
	rows, err := r.db.MarketData.Query().Where(
		marketdata.FreqEQ("1d"),
		marketdata.BarTimeGTE(start),
		marketdata.BarTimeLT(start.Add(24*time.Hour)),
	).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(rows))
	for _, row := range rows {
		// 「没取到≠0」：Amount 缺失不产键（查询方按缺键=没取到处理），不落 0 冒充真无成交。
		if row.Amount != nil {
			out[row.Symbol] = f64(row.Amount)
		}
	}
	return out, nil
}

func (r *Repo) LhbSeats(ctx context.Context, day time.Time) (map[string][]market.Seat, error) {
	rows, err := r.db.LhbSeat.Query().Where(lhbseat.TradeDateEQ(pgDay(day))).All(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]market.Seat{}
	for _, row := range rows {
		out[row.Symbol] = append(out[row.Symbol], market.Seat{Name: row.SeatName, Buy: row.BuyAmount, Sell: row.SellAmount})
	}
	return out, nil
}

func (r *Repo) SeatTags(ctx context.Context) (map[string]string, error) {
	rows, err := r.db.SeatTag.Query().All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[row.SeatName] = row.Tag
	}
	return out, nil
}

func (r *Repo) OverseasQuotes(ctx context.Context, since time.Time) ([]market.Quote, error) {
	rows, err := r.db.OverseasQuote.Query().Where(overseasquote.TradeDateGTE(pgDay(since))).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]market.Quote, 0, len(rows))
	for _, row := range rows {
		out = append(out, market.Quote{Code: row.Code, TradeDate: fromPgDay(row.TradeDate), Close: row.Close, PctChg: row.PctChg, AsOf: row.AsOf})
	}
	return out, nil
}

func (r *Repo) OverseasMappings(ctx context.Context) ([]market.Mapping, error) {
	rows, err := r.db.OverseasMapping.Query().All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]market.Mapping, 0, len(rows))
	for _, row := range rows {
		out = append(out, market.Mapping{Asset: row.AssetCode, Sector: row.SectorCode, Weight: row.Weight})
	}
	return out, nil
}

// Bars 从 end 往前取 limit 根，按时间升序返回。
func (r *Repo) Bars(ctx context.Context, symbol, freq string, start, end time.Time, limit int) ([]biz.BarRow, error) {
	q := r.db.MarketData.Query().Where(marketdata.SymbolEQ(symbol), marketdata.FreqEQ(freq))
	if freq == "1m" {
		q = q.Where(marketdata.VolumeGT(0), marketdata.AmountGT(0), marketdata.OpenNotNil(), marketdata.HighNotNil(), marketdata.LowNotNil(), marketdata.CloseNotNil())
	}
	if !start.IsZero() {
		q = q.Where(marketdata.BarTimeGTE(start))
	}
	if !end.IsZero() {
		q = q.Where(marketdata.BarTimeLTE(end))
	}
	rows, err := q.Order(marketdata.ByBarTime(entsql.OrderDesc())).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.BarRow, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		if !barOK(row) {
			continue
		}
		out = append(out, biz.BarRow{
			Bar: market.Bar{
				Symbol: row.Symbol, Time: row.BarTime.In(tradecal.Shanghai()),
				Open: f64(row.Open), High: f64(row.High), Low: f64(row.Low), Close: f64(row.Close),
				Volume: i64(row.Volume), Amount: f64(row.Amount),
			},
			Adj: row.AdjFactor, PreClose: f64(row.PreClose),
		})
	}
	return out, nil
}

// FactorsAt 按时点读截面：每只股票、每个类别取 as_of ≤ asOf 的最新一行。
func (r *Repo) FactorsAt(ctx context.Context, day time.Time, kind string, asOf time.Time, symbols []string) ([]biz.FactorRecord, error) {
	q := r.db.StockFactor.Query().Where(
		stockfactor.TradeDateEQ(pgDay(day)),
		stockfactor.AsOfLTE(asOf),
	)
	if kind != "" {
		q = q.Where(stockfactor.KindEQ(kind))
	}
	if len(symbols) > 0 {
		q = q.Where(stockfactor.SymbolIn(symbols...))
	}
	rows, err := q.Order(stockfactor.ByAsOf(entsql.OrderDesc())).All(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	var out []biz.FactorRecord
	for _, row := range rows {
		key := row.Symbol + "|" + row.Kind
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, biz.FactorRecord{
			FactorRow: market.FactorRow{Symbol: row.Symbol, AsOf: row.AsOf, Values: row.Factors, Stale: row.Stale},
			Kind:      row.Kind,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Symbol != out[j].Symbol {
			return out[i].Symbol < out[j].Symbol
		}
		return out[i].Kind < out[j].Kind
	})
	return out, nil
}

func (r *Repo) SentimentAt(ctx context.Context, day, asOf time.Time) (market.Sentiment, bool, error) {
	row, err := r.db.MarketSentiment.Query().Where(
		marketsentiment.TradeDateEQ(pgDay(day)),
		marketsentiment.AsOfLTE(asOf),
	).Order(marketsentiment.ByAsOf(entsql.OrderDesc())).First(ctx)
	if ent.IsNotFound(err) {
		return market.Sentiment{}, false, nil
	}
	if err != nil {
		return market.Sentiment{}, false, err
	}
	return market.Sentiment{
		TradeDate: fromPgDay(row.TradeDate), AsOf: row.AsOf,
		UpCount: row.UpCount, DownCount: row.DownCount, BrokenCount: row.BrokenCount,
		BrokenRate: row.BrokenRate, MaxHeight: row.MaxHeight, ProfitEffect: row.ProfitEffect,
		Advance: row.Advance, Decline: row.Decline, Flat: row.Flat, Amount: row.Amount,
		Phase: market.Phase(row.Phase), ScoreCoef: row.ScoreCoef, PositionScale: row.PositionScale,
		Stale: row.Stale,
	}, true, nil
}

func (r *Repo) Boards(ctx context.Context, day time.Time, direction, status string) ([]market.LimitBoard, error) {
	q := r.db.LimitBoard.Query().Where(limitboard.TradeDateEQ(pgDay(day)))
	if direction != "" {
		q = q.Where(limitboard.DirectionEQ(direction))
	}
	if status != "" {
		q = q.Where(limitboard.StatusEQ(status))
	}
	rows, err := q.Order(limitboard.BySymbol()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]market.LimitBoard, 0, len(rows))
	for _, row := range rows {
		b := market.LimitBoard{
			Symbol: row.Symbol, TradeDate: fromPgDay(row.TradeDate), Direction: row.Direction, Status: row.Status,
			LimitPrice: row.LimitPrice, OpenCount: row.OpenCount, SealAmount: row.SealAmount,
			Consecutive: row.Consecutive, AsOf: row.AsOf,
		}
		if row.FirstSealAt != nil {
			b.FirstSealAt = *row.FirstSealAt
		}
		if row.LastSealAt != nil {
			b.LastSealAt = *row.LastSealAt
		}
		if row.LastBreakAt != nil {
			b.LastBreakAt = *row.LastBreakAt
		}
		out = append(out, b)
	}
	if len(out) > 0 {
		return out, nil
	}
	return r.boardsFromPool(ctx, day, direction, status)
}

// boardsFromPool 用 M01 的 limit_pool 顶一下空的 limit_board（开发态或引擎未跑时）。
func (r *Repo) boardsFromPool(ctx context.Context, day time.Time, direction, status string) ([]market.LimitBoard, error) {
	q := r.db.LimitPool.Query().Where(limitpool.TradeDateEQ(pgDay(day)))
	switch direction {
	case market.DirUp:
		if status == market.StatusBroken {
			q = q.Where(limitpool.PoolEQ("broken"))
		} else if status == market.StatusSealed {
			q = q.Where(limitpool.PoolEQ("up"))
		} else {
			q = q.Where(limitpool.PoolIn("up", "broken"))
		}
	case market.DirDown:
		q = q.Where(limitpool.PoolEQ("down"))
	}
	rows, err := q.Order(limitpool.BySymbol()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]market.LimitBoard, 0, len(rows))
	for _, row := range rows {
		dir := market.DirUp
		st := market.StatusSealed
		switch row.Pool {
		case "down":
			dir = market.DirDown
		case "broken":
			st = market.StatusBroken
		}
		if direction != "" && dir != direction {
			continue
		}
		if status != "" && st != status {
			continue
		}
		b := market.LimitBoard{
			Symbol: row.Symbol, TradeDate: fromPgDay(row.TradeDate), Direction: dir, Status: st,
			OpenCount: row.OpenCount, SealAmount: row.SealAmount, Consecutive: row.Consecutive, AsOf: row.AsOf,
		}
		if row.Close != nil {
			b.LimitPrice = *row.Close
		}
		if row.FirstSealAt != nil {
			b.FirstSealAt = *row.FirstSealAt
		}
		if row.LastSealAt != nil {
			b.LastSealAt = *row.LastSealAt
		}
		out = append(out, b)
	}
	return out, nil
}

// SectorHeatAt 取 as_of ≤ asOf 的最近一次排名。
func (r *Repo) SectorHeatAt(ctx context.Context, day, asOf time.Time, top int) ([]market.SectorHeat, error) {
	d := pgDay(day)
	latest, err := r.db.SectorHeat.Query().Where(
		sectorheat.TradeDateEQ(d), sectorheat.AsOfLTE(asOf),
	).Order(sectorheat.ByAsOf(entsql.OrderDesc())).First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := r.db.SectorHeat.Query().Where(
		sectorheat.TradeDateEQ(d), sectorheat.AsOfEQ(latest.AsOf),
	).Order(sectorheat.ByRank()).Limit(top).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]market.SectorHeat, 0, len(rows))
	for _, h := range rows {
		out = append(out, market.SectorHeat{
			SectorCode: h.SectorCode, Rank: h.Rank, Heat: h.Heat, AvgPct: h.AvgPct,
			UpLimitCount: h.UpLimitCount, AdvanceRatio: h.AdvanceRatio, Amount: h.Amount,
			MemberCount: h.MemberCount, LeaderSymbol: h.LeaderSymbol, LeaderReason: h.LeaderReason,
			CoreSymbol: h.CoreSymbol, OverseasImpulse: h.OverseasImpulse,
		})
	}
	return out, nil
}

// SectorTopOn 取 day 当天最后一个截面里排名前 top 的板块代码。当天没有截面时 found 为 false。
// 08:50 那行只有外围冲击、没有排名，排除 rank=0 的行。
func (r *Repo) SectorTopOn(ctx context.Context, day time.Time, top int) (codes []string, found bool, err error) {
	d := pgDay(day)
	latest, err := r.db.SectorHeat.Query().Where(
		sectorheat.TradeDateEQ(d), sectorheat.RankGT(0),
	).Order(sectorheat.ByAsOf(entsql.OrderDesc())).First(ctx)
	if ent.IsNotFound(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	codes, err = r.db.SectorHeat.Query().Where(
		sectorheat.TradeDateEQ(d), sectorheat.AsOfEQ(latest.AsOf), sectorheat.RankGT(0), sectorheat.RankLTE(top),
	).Order(sectorheat.ByRank()).Select(sectorheat.FieldSectorCode).Strings(ctx)
	return codes, true, err
}

// BarsMulti 一次读多码 [start,end] 全部 K 线：symbol 分组、各自时间升序。
// 窗口内无行的码在 map 中缺席——缺席即缺数，调用方不得补 0 行（M13 W2 批量日线收敛）。
func (r *Repo) BarsMulti(ctx context.Context, symbols []string, freq string, start, end time.Time) (map[string][]biz.BarRow, error) {
	if len(symbols) == 0 {
		return nil, nil
	}
	q := r.db.MarketData.Query().Where(marketdata.SymbolIn(symbols...), marketdata.FreqEQ(freq))
	if freq == "1m" {
		q = q.Where(marketdata.VolumeGT(0), marketdata.AmountGT(0), marketdata.OpenNotNil(), marketdata.HighNotNil(), marketdata.LowNotNil(), marketdata.CloseNotNil())
	}
	if !start.IsZero() {
		q = q.Where(marketdata.BarTimeGTE(start))
	}
	if !end.IsZero() {
		q = q.Where(marketdata.BarTimeLTE(end))
	}
	rows, err := q.Order(marketdata.BySymbol(), marketdata.ByBarTime()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]biz.BarRow, len(symbols))
	for _, row := range rows {
		if !barOK(row) {
			continue
		}
		out[row.Symbol] = append(out[row.Symbol], biz.BarRow{
			Bar: market.Bar{
				Symbol: row.Symbol, Time: row.BarTime.In(tradecal.Shanghai()),
				Open: f64(row.Open), High: f64(row.High), Low: f64(row.Low), Close: f64(row.Close),
				Volume: i64(row.Volume), Amount: f64(row.Amount),
			},
			Adj: row.AdjFactor, PreClose: f64(row.PreClose),
		})
	}
	return out, nil
}

// FinanceBriefRows 读 symbol 最近 periods 个报告期的披露行（end_date 倒序、ann_date 次之）。
// 同报告期多公告全列；披露列保持 nil（缺披露不落 0）。
func (r *Repo) FinanceBriefRows(ctx context.Context, symbol string, periods int) ([]biz.FinanceBriefRow, error) {
	if periods <= 0 {
		periods = 4
	}
	rows, err := r.db.FinanceReport.Query().
		Where(financereport.SymbolEQ(symbol)).
		Order(financereport.ByEndDate(entsql.OrderDesc()), financereport.ByAnnDate(entsql.OrderDesc())).
		Limit(periods * 3).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.FinanceBriefRow, 0, len(rows))
	for _, row := range rows {
		item := biz.FinanceBriefRow{
			EndDate: row.EndDate, Kind: row.Kind, AnnDate: row.AnnDate,
			ForecastType: row.ForecastType, Summary: row.Summary, Source: row.Source,
		}
		if row.NetProfit != nil {
			v := f64(row.NetProfit)
			item.NetProfit = &v
		}
		if row.NetProfitYoy != nil {
			v := f64(row.NetProfitYoy)
			item.NetProfitYoY = &v
		}
		out = append(out, item)
	}
	return out, nil
}

// DailyPctCross 取某个交易日全部股票的日涨跌幅（百分点），给监管风险的板块等权基准用（N-06）。
// 只用带昨收的行；缺昨收或价格无效的股票不进结果。
func (r *Repo) DailyPctCross(ctx context.Context, day time.Time) (map[string]float64, error) {
	start := market.DateOf(day)
	rows, err := r.db.MarketData.Query().Where(
		marketdata.FreqEQ("1d"), marketdata.BarTimeGTE(start), marketdata.BarTimeLT(start.Add(24*time.Hour)),
	).Select(marketdata.FieldSymbol, marketdata.FieldClose, marketdata.FieldPreClose).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(rows))
	for _, row := range rows {
		c, p := f64(row.Close), f64(row.PreClose)
		if c <= 0 || p <= 0 {
			continue
		}
		out[row.Symbol] = (c/p - 1) * 100
	}
	return out, nil
}
