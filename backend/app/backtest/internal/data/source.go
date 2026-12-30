package data

import (
	"context"
	"fmt"
	"sort"
	"time"

	"server/ent"
	"server/ent/limitpool"
	"server/ent/marketdata"
	"server/ent/marketsentiment"
	"server/ent/stockbasic"
	"server/ent/stockdailybasic"
	"server/ent/tradecalendar"
	"server/pkg/ashare"
	"server/pkg/backtest"
	"server/pkg/market"
	"server/pkg/tradecal"
)

// Source 从 market_data、trade_calendar、stock_name_history、stock_basic、market_sentiment 读回测数据。
type Source struct{ client *ent.Client }

func NewSource(client *ent.Client) *Source { return &Source{client: client} }

var _ backtest.Source = (*Source)(nil)

// TradingDays 优先用 trade_calendar；表里缺的日子用内置日历补。两者都没有的年份报错，不按周末推断。
func (s *Source) TradingDays(ctx context.Context, from, to time.Time) ([]time.Time, error) {
	from, to = backtest.Day(from), backtest.Day(to)
	rows, err := s.client.TradeCalendar.Query().
		Where(tradecalendar.DayGTE(from), tradecalendar.DayLTE(to)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(rows))
	for _, r := range rows {
		known[backtest.Day(r.Day).Format("2006-01-02")] = r.IsOpen
	}
	var out []time.Time
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		open, ok := known[d.Format("2006-01-02")]
		if !ok {
			if open, err = tradecal.Default.Open(d); err != nil {
				return nil, fmt.Errorf("缺 %d 年交易日历：先同步 trade_calendar（%w）", d.Year(), err)
			}
		}
		if open {
			out = append(out, d)
		}
	}
	return out, nil
}

type barRow struct {
	Source   string    `json:"source"`
	Symbol   string    `json:"symbol"`
	BarTime  time.Time `json:"bar_time"`
	Open     *float64  `json:"open"`
	High     *float64  `json:"high"`
	Low      *float64  `json:"low"`
	Close    *float64  `json:"close"`
	Volume   *int64    `json:"volume"`
	Amount   *float64  `json:"amount"`
	Adj      float64   `json:"adj_factor"`
	PreClose *float64  `json:"pre_close"`
}

// 只有完整序列经日量验证后产生的无成交记录才能用于检查时间连续性。
// 禁止将无成交分钟转换成可供策略观察的零价或上一笔价格。
func (r barRow) nonTrade() bool {
	return (r.Source == "sina_zero" || r.Source == "tape_zero" || r.Source == "dw_zero") && r.Volume != nil && *r.Volume == 0 && r.Amount != nil && *r.Amount == 0 && r.Open == nil && r.High == nil && r.Low == nil && r.Close == nil
}
func stripNonTrades(out map[string][]backtest.MinBar) {
	for symbol, bars := range out {
		n := 0
		for _, b := range bars {
			if b.Open > 0 && b.Volume > 0 && b.Amount > 0 {
				bars[n] = b
				n++
			}
		}
		if n == 0 {
			delete(out, symbol)
		} else {
			out[symbol] = bars[:n:n]
		}
	}
}
func (r barRow) ok() bool {
	return r.Open != nil && r.High != nil && r.Low != nil && r.Close != nil && *r.Open > 0 && *r.Close > 0
}

func val[T int64 | float64](p *T) T {
	if p == nil {
		return 0
	}
	return *p
}

var barFields = []string{
	marketdata.FieldSource, marketdata.FieldSymbol, marketdata.FieldBarTime, marketdata.FieldOpen, marketdata.FieldHigh, marketdata.FieldLow,
	marketdata.FieldClose, marketdata.FieldVolume, marketdata.FieldAmount, marketdata.FieldAdjFactor, marketdata.FieldPreClose,
}

// DailyBars 按月分批读全市场日线，减少单次结果集。
func (s *Source) DailyBars(ctx context.Context, from, to time.Time) (map[string][]backtest.DayBar, error) {
	out := map[string][]backtest.DayBar{}
	end := backtest.Day(to).AddDate(0, 0, 1)
	for lo := backtest.Day(from); lo.Before(end); {
		hi := lo.AddDate(0, 1, 0)
		if hi.After(end) {
			hi = end
		}
		var rows []barRow
		if err := s.client.MarketData.Query().
			Where(marketdata.Freq(backtest.Freq1d), marketdata.BarTimeGTE(lo), marketdata.BarTimeLT(hi)).
			Order(marketdata.BySymbol(), marketdata.ByBarTime()).
			Select(barFields...).
			Scan(ctx, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if !r.ok() {
				continue
			}
			out[r.Symbol] = append(out[r.Symbol], backtest.DayBar{
				Day: backtest.Day(r.BarTime), Open: *r.Open, High: *r.High, Low: *r.Low, Close: *r.Close,
				Volume: val(r.Volume), Amount: val(r.Amount), Adj: r.Adj, PreClose: val(r.PreClose),
			})
		}
		lo = hi
	}
	if err := s.addBenchmark(ctx, backtest.Day(from), end, out); err != nil {
		return nil, err
	}
	for sym, bars := range out {
		sort.SliceStable(bars, func(i, j int) bool { return bars[i].Day.Before(bars[j].Day) })
		out[sym] = bars
	}
	return out, nil
}

func (s *Source) MinuteBars(ctx context.Context, day time.Time, symbols []string) (map[string][]backtest.MinBar, error) {
	out := map[string][]backtest.MinBar{}
	lo := backtest.Day(day)
	hi := lo.AddDate(0, 0, 1)
	for i := 0; i < len(symbols); i += 500 {
		j := i + 500
		if j > len(symbols) {
			j = len(symbols)
		}
		var rows []barRow
		if err := s.client.MarketData.Query().
			Where(marketdata.Freq(backtest.Freq1m), marketdata.SymbolIn(symbols[i:j]...), marketdata.BarTimeGTE(lo), marketdata.BarTimeLT(hi)).
			Order(marketdata.BySymbol(), marketdata.ByBarTime()).
			Select(barFields...).
			Scan(ctx, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.nonTrade() {
				out[r.Symbol] = append(out[r.Symbol], backtest.MinBar{Time: r.BarTime.In(tradecal.Shanghai())})
				continue
			}
			if !r.ok() || !validBar(*r.Open, *r.High, *r.Low, *r.Close) || r.Volume == nil || r.Amount == nil || *r.Volume < 0 || *r.Amount < 0 {
				continue
			}
			out[r.Symbol] = append(out[r.Symbol], backtest.MinBar{
				Time: r.BarTime.In(tradecal.Shanghai()), Open: *r.Open, High: *r.High, Low: *r.Low, Close: *r.Close,
				Volume: val(r.Volume), Amount: val(r.Amount),
			})
		}
	}
	for _, sym := range symbols {
		if bars := out[sym]; len(bars) > 0 && !continuousBars(lo, bars, hi) {
			return nil, fmt.Errorf("%s %s 分钟不完整，不能用于撮合", sym, lo.Format("2006-01-02"))
		}
	}
	if len(symbols) > 0 {
		if err := s.checkMinuteTotals(ctx, lo, symbols, out); err != nil {
			return nil, err
		}
	}
	stripNonTrades(out)
	return out, nil
}

// 分钟序列一个时点都没有时，不能直接认作停牌。只用日线做数据校验，绝不把收盘值传给盘中决策。
func (s *Source) checkMinuteTotals(ctx context.Context, day time.Time, symbols []string, bySymbol map[string][]backtest.MinBar) error {
	q := s.client.MarketData.Query().Where(marketdata.FreqEQ("1d"), marketdata.BarTimeEQ(backtest.Day(day)), marketdata.VolumeGT(0))
	if len(symbols) > 0 {
		q = q.Where(marketdata.SymbolIn(symbols...))
	}
	var rows []barRow
	if err := q.Select(barFields...).Scan(ctx, &rows); err != nil {
		return err
	}
	return validateMinuteTotals(day, rows, bySymbol)
}

// 除成交明细外，旧档案还含有带参考价的零量格。它们只能用于判定网格连续性，
// 不参与 OHLC、成交均价和回测撮合。没有日线却出现成交时也必须拒绝。
func validateMinuteTotals(day time.Time, rows []barRow, bySymbol map[string][]backtest.MinBar) error {
	seen := make(map[string]bool, len(rows))
	for _, d := range rows {
		if !ashare.IsAStock(d.Symbol) {
			continue
		}
		bars := bySymbol[d.Symbol]
		if seen[d.Symbol] || len(bars) != 240 || !d.ok() || d.Volume == nil || d.Amount == nil || d.Source == "market_partial" || d.Source == "tdx_bj_total" {
			return fmt.Errorf("%s %s 缺少可核验的日线或分钟，禁止用于回测", d.Symbol, day.Format("2006-01-02"))
		}
		seen[d.Symbol] = true
		p := []float64{*d.Open, *d.High, *d.Low, *d.Close, float64(*d.Volume), *d.Amount}
		active := make([][]float64, 0, len(bars))
		for i, b := range bars {
			if b.Volume == 0 && b.Amount == 0 {
				continue
			}
			active = append(active, []float64{float64(i), b.Open, b.High, b.Low, b.Close, float64(b.Volume), b.Amount})
		}
		// 有独立收盘加权凭据时，收盘价可以与最后成交不同。日线仍需满足自身价域。
		if (d.Source == "l2_close_vwap" || d.Source == "l2_tdx_vwap") && len(active) > 0 && market.ValidTradedBar(p) && active[len(active)-1][0] < 237 {
			p[3] = active[len(active)-1][4]
		}
		if err := market.CheckSession(p, active); err != nil {
			return fmt.Errorf("%s %s 分钟与日线无法核平，禁止用于回测: %w", d.Symbol, day.Format("2006-01-02"), err)
		}
	}
	for sym, bars := range bySymbol {
		if seen[sym] || !ashare.IsAStock(sym) {
			continue
		}
		for _, b := range bars {
			if b.Volume != 0 || b.Amount != 0 {
				return fmt.Errorf("%s %s 有分钟成交但缺少日线，禁止用于回测", sym, day.Format("2006-01-02"))
			}
		}
	}
	return nil
}

func continuousBars(day time.Time, bars []backtest.MinBar, cutoff time.Time) bool {
	i := 0
	for slot := market.DateOf(day).Add(570 * time.Minute); !slot.Add(time.Minute).After(cutoff); {
		if i >= len(bars) || !bars[i].Time.Equal(slot) {
			return false
		}
		i++
		next, ok := market.NextSlot(slot)
		if !ok {
			break
		}
		slot = next
	}
	return len(bars) == i
}

func (s *Source) Names(ctx context.Context) (map[string][]backtest.NameSpan, error) {
	rows, err := s.client.StockNameHistory.Query().All(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]backtest.NameSpan{}
	for _, r := range rows {
		sp := backtest.NameSpan{Name: r.Name, Start: backtest.Day(r.StartDate)}
		if r.EndDate != nil {
			sp.End = backtest.Day(*r.EndDate)
		}
		out[r.Symbol] = append(out[r.Symbol], sp)
	}
	if err := s.addObservedNames(ctx, out); err != nil {
		return nil, err
	}
	for sym, spans := range out {
		sort.Slice(spans, func(i, j int) bool { return spans[i].Start.Before(spans[j].Start) })
		out[sym] = spans
	}
	return out, nil
}

func (s *Source) ListDates(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.client.StockBasic.Query().Where(stockbasic.ListDateNotNil()).
		Select(stockbasic.FieldStockCode, stockbasic.FieldListDate).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]time.Time, len(rows))
	for _, r := range rows {
		out[r.StockCode] = backtest.Day(*r.ListDate)
	}
	return out, nil
}

var _ backtest.DelistSource = (*Source)(nil)
var _ backtest.SealSource = (*Source)(nil)

// DelistDates 返回已知的摘牌日。
func (s *Source) DelistDates(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.client.StockBasic.Query().Where(stockbasic.DelistDateNotNil()).
		Select(stockbasic.FieldStockCode, stockbasic.FieldDelistDate).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]time.Time, len(rows))
	for _, r := range rows {
		out[r.StockCode] = backtest.Day(*r.DelistDate)
	}
	return out, nil
}

// SealRatios 读收盘涨停池的封单额，除以当日流通市值。封单额为 0（列缺省值）或流通市值缺失都按没取到处理，不返回。
func (s *Source) SealRatios(ctx context.Context, from, to time.Time) ([]backtest.SealPoint, error) {
	pools, err := s.client.LimitPool.Query().
		Where(limitpool.Pool("up"), limitpool.SealAmountGT(0), limitpool.TradeDateGTE(backtest.Day(from)), limitpool.TradeDateLTE(backtest.Day(to))).
		Order(limitpool.ByTradeDate(), limitpool.BySymbol()).
		Select(limitpool.FieldTradeDate, limitpool.FieldSymbol, limitpool.FieldSealAmount).All(ctx)
	if err != nil {
		return nil, err
	}
	byDay := map[time.Time][]*ent.LimitPool{}
	var days []time.Time
	for _, p := range pools {
		if len(byDay[p.TradeDate]) == 0 {
			days = append(days, p.TradeDate)
		}
		byDay[p.TradeDate] = append(byDay[p.TradeDate], p)
	}
	var out []backtest.SealPoint
	for _, d := range days {
		syms := make([]string, len(byDay[d]))
		for i, p := range byDay[d] {
			syms[i] = p.Symbol
		}
		basics, err := s.client.StockDailyBasic.Query().
			Where(stockdailybasic.TradeDate(d), stockdailybasic.SymbolIn(syms...), stockdailybasic.CircMvGT(0)).
			Order(stockdailybasic.ByAvailableAt(), stockdailybasic.BySource()).
			Select(stockdailybasic.FieldSymbol, stockdailybasic.FieldCircMv).All(ctx)
		if err != nil {
			return nil, err
		}
		mv := map[string]float64{}
		for _, b := range basics {
			mv[b.Symbol] = *b.CircMv
		}
		for _, p := range byDay[d] {
			if mv[p.Symbol] > 0 {
				out = append(out, backtest.SealPoint{Day: backtest.Day(d), Symbol: p.Symbol, Ratio: p.SealAmount / mv[p.Symbol]})
			}
		}
	}
	return out, nil
}

func (s *Source) Phases(ctx context.Context, from, to time.Time) ([]backtest.PhasePoint, error) {
	rows, err := s.client.MarketSentiment.Query().
		Where(marketsentiment.AsOfGTE(from), marketsentiment.AsOfLTE(to), marketsentiment.Stale(false)).
		Order(marketsentiment.ByAsOf()).
		Select(marketsentiment.FieldAsOf, marketsentiment.FieldPhase).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]backtest.PhasePoint, len(rows))
	for i, r := range rows {
		out[i] = backtest.PhasePoint{AsOf: r.AsOf, Phase: r.Phase}
	}
	return out, nil
}
