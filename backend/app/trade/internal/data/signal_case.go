package data

import (
	"context"
	"fmt"
	"sync"
	"time"

	"server/app/trade/internal/biz"
	"server/ent"
	"server/ent/eventimpactforecast"
	"server/ent/marketdata"
	"server/ent/marketregimesnapshot"
	"server/ent/tradesignal"
	"server/pkg/tradecal"
)

var _ biz.SignalCaseSource = (*Repo)(nil)

// caseBase 缓存「某日收盘买入、某日收盘卖出，全市场上涨占比」。两端都是历史收盘，算一次就不变。
var caseBase sync.Map

func (r *Repo) SignalCaseFacts(ctx context.Context, id int, now time.Time) (biz.SignalCaseFacts, error) {
	c := r.clientFor(ctx)
	s, err := c.TradeSignal.Get(ctx, id)
	if ent.IsNotFound(err) {
		return biz.SignalCaseFacts{}, biz.ErrNotFound
	}
	if err != nil {
		return biz.SignalCaseFacts{}, err
	}
	f := biz.SignalCaseFacts{
		SignalID: s.ID, Symbol: s.StockCode, Side: string(s.SignalType), Strategy: s.Strategy, Entry: s.EntryPrice, Stop: s.StopLoss, Take: s.TakeProfit,
		RuleScore: s.RuleScore, AIScore: s.AiScore, AIDegraded: s.AiDegraded, Dims: s.Dims, HoldDaysMax: s.HoldDaysMax,
	}
	if s.EntryHigh != nil {
		f.EntryHigh = *s.EntryHigh
	}
	if s.ValidUntil != nil {
		f.ValidUntil = *s.ValidUntil
	}
	if len(s.Dims) == 0 {
		f.Missing = append(f.Missing, "四维评分")
	}
	// 只用出信号之前或当下仍有效的预测；同一事件取最短周期的一条，避免一件事占满三行。
	fcs, err := c.EventImpactForecast.Query().
		Where(eventimpactforecast.SymbolEQ(s.StockCode), eventimpactforecast.DueAtGT(now), eventimpactforecast.IssuedAtLTE(now)).
		Order(ent.Desc(eventimpactforecast.FieldIssuedAt), ent.Asc(eventimpactforecast.FieldHorizon)).Limit(50).All(ctx)
	if err != nil {
		return f, err
	}
	seen := map[string]bool{}
	for _, x := range fcs {
		if seen[x.EventID] {
			continue
		}
		seen[x.EventID] = true
		f.Forecasts = append(f.Forecasts, biz.CaseForecast{ID: x.ForecastID, Title: x.Title, Grade: x.Grade, Action: x.Action, Horizon: x.Horizon, PointBp: x.PointBp, LowBp: x.Lo80Bp, HighBp: x.Hi80Bp, ProbUp: x.ProbPositive})
	}
	if len(fcs) == 0 {
		f.Missing = append(f.Missing, "这只股票的消息影响预测")
	}
	reg, err := c.MarketRegimeSnapshot.Query().Where(marketregimesnapshot.AsOfGTE(now.AddDate(0, 0, -1)), marketregimesnapshot.AsOfLTE(now)).
		Order(ent.Desc(marketregimesnapshot.FieldAsOf)).First(ctx)
	switch {
	case ent.IsNotFound(err):
		f.Missing = append(f.Missing, "最近一天的市场状态")
	case err != nil:
		return f, err
	default:
		f.Regime = &biz.CaseRegime{AsOf: reg.AsOf, Stage: reg.Stage, Overlay: reg.OverlayState, BrokenRate: reg.BrokenRate, PrevLimitPremium: reg.PrevLimitPremium}
	}
	if q, err := r.planQuote(ctx, s.StockCode); err == nil && !q.Expired(now, time.Minute) && q.Last > 0 {
		f.LastPrice = &q.Last
	} else {
		f.Missing = append(f.Missing, "实时行情")
	}
	if s.Strategy != "" && f.Side == "buy" {
		if f.Outcomes, err = r.caseOutcomes(ctx, s); err != nil {
			return f, err
		}
	}
	return f, nil
}

// caseOutcomes 取同策略、本信号之前已平仓的最近若干笔，并逐笔配上同期基准。
func (r *Repo) caseOutcomes(ctx context.Context, s *ent.TradeSignal) ([]biz.CaseOutcome, error) {
	rows, err := r.clientFor(ctx).TradeSignal.Query().
		Where(tradesignal.StrategyEQ(s.Strategy), tradesignal.BookEQ(s.Book), tradesignal.SignalTypeEQ(tradesignal.SignalTypeBuy),
			tradesignal.PnlPctNotNil(), tradesignal.ClosedAtNotNil(), tradesignal.ClosedAtLT(s.SignalTime)).
		Order(ent.Desc(tradesignal.FieldClosedAt)).Limit(biz.CaseWinSample).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.CaseOutcome, 0, len(rows))
	for _, x := range rows {
		o := biz.CaseOutcome{Win: *x.PnlPct > 0}
		if o.Base, err = r.marketUpShare(ctx, x.SignalTime, *x.ClosedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

func (r *Repo) marketUpShare(ctx context.Context, from, to time.Time) (*float64, error) {
	loc := tradecal.Shanghai()
	a, b := from.In(loc).Format("2006-01-02"), to.In(loc).Format("2006-01-02")
	if a >= b {
		return nil, nil // 当日买当日卖在 A 股不成立，多半是记录有问题
	}
	key := a + "|" + b
	if v, ok := caseBase.Load(key); ok {
		x := v.(float64)
		return &x, nil
	}
	closes := func(day string) (map[string]float64, error) {
		start, err := time.ParseInLocation("2006-01-02", day, loc)
		if err != nil {
			return nil, err
		}
		var rows []struct {
			Symbol    string   `json:"symbol"`
			Close     *float64 `json:"close"`
			AdjFactor float64  `json:"adj_factor"`
		}
		err = r.clientFor(ctx).MarketData.Query().
			Where(marketdata.FreqEQ("1d"), marketdata.BarTimeGTE(start), marketdata.BarTimeLT(start.AddDate(0, 0, 1)), marketdata.CloseNotNil()).
			Select(marketdata.FieldSymbol, marketdata.FieldClose, marketdata.FieldAdjFactor).Scan(ctx, &rows)
		if err != nil {
			return nil, fmt.Errorf("同期基准行情: %w", err)
		}
		out := make(map[string]float64, len(rows))
		for _, x := range rows {
			if x.Close != nil && *x.Close > 0 {
				out[x.Symbol] = *x.Close * x.AdjFactor
			}
		}
		return out, nil
	}
	first, err := closes(a)
	if err != nil {
		return nil, err
	}
	last, err := closes(b)
	if err != nil {
		return nil, err
	}
	n, up := 0, 0
	for sym, p := range first {
		if q, ok := last[sym]; ok && p > 0 {
			n++
			if q > p {
				up++
			}
		}
	}
	if n < 1000 { // 只有自选股行情时算出来的不是「随便买」
		return nil, nil
	}
	share := float64(up) / float64(n)
	caseBase.Store(key, share)
	return &share, nil
}
