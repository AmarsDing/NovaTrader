package rules

import (
	"errors"
	"fmt"
	"math"

	"server/pkg/ashare"
)

var (
	ErrNoATR  = errors.New("rules: not enough bars for ATR")
	ErrLevels = errors.New("rules: price levels collapsed")
)

const (
	// nearLimitUpPct 定义距当日涨停价的「近涨停」判定阈值（3% 以内）。
	nearLimitUpPct = 0.03
	// nearLimitUpMinTakeMult 近涨停入场时跨日止盈目标的最低倍数（>= entry * 1.15）。
	nearLimitUpMinTakeMult = 1.15

	// FactorBid1 / FactorAsk1 是可选盘口买一/卖一价键名，供价格笼子基准 ashare.CageBenchmark 使用。
	FactorBid1 = "bid1"
	FactorAsk1 = "ask1"
)

// PriceParams 是入场区间、止损、止盈、卖出限价和仓位建议的参数。
type PriceParams struct {
	ATRPeriod        int
	StopATR          float64
	TakeATR          float64
	MaxStopPct       float64
	EntryBandATR     float64
	SellSlipPct      float64
	PositionPerStock float64
	NormalFactor     float64
	// TargetDailyVol 可选波动率目标化单票日波动预算（如 0.0015 表示单票目标日波动 15bps）。
	// <= 0 表示关闭波动率缩放，保持传统固定仓位上限 PositionPct。
	TargetDailyVol float64
}

func DefaultPrice() PriceParams {
	return PriceParams{
		ATRPeriod:        14,
		StopATR:          2,
		TakeATR:          3,
		MaxStopPct:       0.07,
		EntryBandATR:     0.25,
		SellSlipPct:      0.005,
		PositionPerStock: 0.05,
		NormalFactor:     0.6,
	}
}

func LoadPrice(get Lookup) PriceParams {
	d := DefaultPrice()
	return PriceParams{
		ATRPeriod:        int(pick(get, "m06.atr_period", float64(d.ATRPeriod))),
		StopATR:          pick(get, "m06.stop_atr", d.StopATR),
		TakeATR:          pick(get, "m06.take_atr", d.TakeATR),
		MaxStopPct:       pick(get, "m06.max_stop_pct", d.MaxStopPct),
		EntryBandATR:     pick(get, "m06.entry_band_atr", d.EntryBandATR),
		SellSlipPct:      pick(get, "m06.sell_slip_pct", d.SellSlipPct),
		PositionPerStock: pick(get, "m06.position_per_stock", d.PositionPerStock),
		NormalFactor:     pick(get, "m06.normal_position_factor", d.NormalFactor),
		TargetDailyVol:   pick(get, "m06.target_daily_vol", d.TargetDailyVol),
	}
}

// Levels 是一条买入信号的价格。全部已取整到分：
// Entry/EntryLow/EntryHigh/StopLoss 受买入当日涨跌停 [LimitDown, LimitUp] 钳位；
// TakeProfit 为跨日止盈目标价，严禁截断到买入当日涨停价 LimitUp。
type Levels struct {
	Entry      float64
	EntryLow   float64
	EntryHigh  float64
	StopLoss   float64
	TakeProfit float64
	ATR        float64
	LimitUp    float64
	LimitDown  float64
}

// Buy 以 ref 为参考价计算买入价位，并按连续竞价价格笼子 ashare.Cage 对当日委托价位做合规钳位。
// 仅对当日可执行的 Entry/EntryLow/EntryHigh/StopLoss 做涨跌停与价格笼子钳位；
// TakeProfit 是跨日目标，绝不截断至买入当日涨停价 up。
// 当入场价接近当日涨停价时允许 EntryHigh 触及 min(up, buyCage)，并保证 TakeProfit = max(entry + TakeATR*atr, entry * 1.15)。
// 结果不满足 止损 < 下沿 ≤ 入场 ≤ 上沿 < 止盈 时返回 ErrLevels。
func (p PriceParams) Buy(s Snapshot, ref float64) (Levels, error) {
	bid1, _ := s.Factor(FactorBid1)
	ask1, _ := s.Factor(FactorAsk1)
	return p.BuyWithCage(s, ref, bid1, ask1)
}

// BuyWithCage 在显式提供买一/卖一盘口价时计算买入价位并钳位至 ashare.Cage 买入上限。
func (p PriceParams) BuyWithCage(s Snapshot, ref, bid1, ask1 float64) (Levels, error) {
	atr, ok := ATR(s.Bars, p.ATRPeriod)
	if !ok || atr <= 0 {
		return Levels{}, ErrNoATR
	}
	up, down, err := todayLimits(s)
	if err != nil {
		return Levels{}, err
	}
	effUp := up
	bench := ashare.CageBenchmark(false, bid1, ask1, ref, s.PrevClose())
	if bench > 0 {
		if cageCap, cerr := ashare.Cage(s.Symbol, false, bench); cerr == nil && cageCap > 0 {
			if effUp <= 0 || cageCap < effUp {
				effUp = cageCap
			}
		}
	}
	if effUp < down {
		effUp = down
	}

	entry := ashare.Clamp(ref, effUp, down)
	band := p.EntryBandATR * atr
	stop := entry - p.StopATR*atr
	if floor := entry * (1 - p.MaxStopPct); p.MaxStopPct > 0 && stop < floor {
		stop = floor
	}
	entryLow := ashare.Clamp(entry-band, effUp, down)
	entryHigh := ashare.Clamp(entry+band, effUp, down)
	stopLoss := ashare.Clamp(stop, up, down)
	if p.MaxStopPct > 0 && stopLoss < entry*(1-p.MaxStopPct)-eps {
		stopLoss = ashare.Clamp(stopLoss+ashare.Tick, up, down)
	}

	rawTake := entry + p.TakeATR*atr
	nearLimitUp := up > 0 && (entryHigh >= up-eps || (up-entry)/up <= nearLimitUpPct+eps)
	if nearLimitUp {
		entryHigh = effUp
		rawTake = math.Max(rawTake, entry*nearLimitUpMinTakeMult)
	}
	// TakeProfit 为跨日目标价：up 传 0 禁用上界钳位，仅取整到分并保底跌停价。
	takeProfit := ashare.Clamp(rawTake, 0, down)

	lv := Levels{
		Entry:      entry,
		EntryLow:   entryLow,
		EntryHigh:  entryHigh,
		StopLoss:   stopLoss,
		TakeProfit: takeProfit,
		ATR:        atr,
		LimitUp:    up,
		LimitDown:  down,
	}
	if !(lv.StopLoss < lv.EntryLow-eps && lv.EntryLow <= lv.Entry && lv.Entry <= lv.EntryHigh && lv.EntryHigh < lv.TakeProfit-eps) {
		return lv, fmt.Errorf("%w: stop=%.2f low=%.2f entry=%.2f high=%.2f take=%.2f",
			ErrLevels, lv.StopLoss, lv.EntryLow, lv.Entry, lv.EntryHigh, lv.TakeProfit)
	}
	return lv, nil
}

// SellPrice 是卖出限价：当前价下浮 SellSlipPct，钳位至 max(跌停价, ashare.Cage 卖出下限)，
// 避免下游风控 R04 价格笼子直接拒单。
func (p PriceParams) SellPrice(s Snapshot) (float64, error) {
	bid1, _ := s.Factor(FactorBid1)
	ask1, _ := s.Factor(FactorAsk1)
	return p.SellPriceWithCage(s, bid1, ask1)
}

// SellPriceWithCage 在显式提供买一/卖一盘口价时计算合规卖出限价（钳位至价格笼子下限与涨跌停）。
func (p PriceParams) SellPriceWithCage(s Snapshot, bid1, ask1 float64) (float64, error) {
	up, down, err := todayLimits(s)
	if err != nil {
		return 0, err
	}
	effDown := down
	bench := ashare.CageBenchmark(true, bid1, ask1, s.Last(), s.PrevClose())
	if bench > 0 {
		if cageFloor, cerr := ashare.Cage(s.Symbol, true, bench); cerr == nil && cageFloor > 0 {
			if cageFloor > effDown {
				effDown = cageFloor
			}
		}
	}
	if up > 0 && effDown > up {
		effDown = up
	}
	return ashare.Clamp(s.Last()*(1-p.SellSlipPct), up, effDown), nil
}

// PositionPct 是建议仓位占总权益的比例。上限和情绪缩放由 M08 处理。
func (p PriceParams) PositionPct(high bool) float64 {
	if high {
		return p.PositionPerStock
	}
	return p.PositionPerStock * p.NormalFactor
}

// PositionPctVolTarget 按波动率目标化（Volatility Targeting）缩放单票仓位比例：
//
//	PositionPct = min(BaseCap, targetDailyVol / (atr / price))
//
// 当 targetDailyVol <= 0 或 atr/price 缺失/非正时，安全回退为固定上限 PositionPct(high)。
func (p PriceParams) PositionPctVolTarget(high bool, atr, price, targetDailyVol float64) float64 {
	baseCap := p.PositionPct(high)
	if baseCap <= 0 || !isFinite(baseCap) {
		return 0
	}
	if !isFinite(targetDailyVol) || targetDailyVol <= 0 || !isFinite(atr) || atr <= 0 || !isFinite(price) || price <= 0 {
		return baseCap
	}
	stockATRVol := atr / price
	if stockATRVol <= eps || !isFinite(stockATRVol) {
		return baseCap
	}
	volSized := targetDailyVol / stockATRVol
	if !isFinite(volSized) || volSized <= 0 {
		return baseCap
	}
	return clamp(math.Min(baseCap, volSized), 0, baseCap)
}
