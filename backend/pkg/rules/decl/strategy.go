// strategy.go 是解释器求值侧与 rules.Strategy 适配。
// 严格缺失传播：任一取数环节拿不到（快照无当日、历史窗不足、昨收缺失、
// 指标窗非正价等）即 ok=false 上浮，绝不 0 冒充；Filter 缺失即不通过。
package decl

import (
	"context"
	"fmt"
	"math"

	"server/pkg/rules"
)

// Strategy 把定义按 refstrat 同观的三元组（Name/Params/构造）落成 rules.Strategy。
// 可选传入一组运行时参数覆盖 overrides（键名必须已在 Definition.Params 中声明，
// 且取值必须为有限数并落在 [Min, Max] 区间内）；不传时使用各参数的 Default。
// 每次调用产出独立的参数副本，保持 *Definition 不可变且并发安全。
func (d *Definition) Strategy(price rules.PriceParams, overrides ...map[string]float64) (rules.Strategy, error) {
	if d == nil || d.Filter == nil || d.params == nil {
		return nil, fmt.Errorf("decl: strategy from unparsed definition")
	}
	values := make(map[string]float64, len(d.params))
	for name, p := range d.params {
		values[name] = p.Default
	}
	for _, ov := range overrides {
		for name, v := range ov {
			spec, ok := d.params[name]
			if !ok {
				return nil, fmt.Errorf("decl: unknown param override %q", name)
			}
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, fmt.Errorf("decl: param %q override must be finite", name)
			}
			if v < spec.Min || v > spec.Max {
				return nil, fmt.Errorf("decl: param %q override %v outside [%v, %v]", name, v, spec.Min, spec.Max)
			}
			values[name] = v
		}
	}
	return &strategy{def: d, price: price, values: values}, nil
}

// Spec 复用注册表三元组形式导出（M07 回测/进化通道取用）。扫描热路径不入
// 全局注册表：策略行可热装卸，全局 Register 重名即 panic，与重载语义相冲。
func (d *Definition) Spec() rules.Spec {
	params := make([]rules.ParamSpec, 0, len(d.Params))
	for _, p := range d.Params {
		params = append(params, rules.ParamSpec{
			Name: p.Name, Title: p.Name, Default: p.Default, Min: p.Min, Max: p.Max,
		})
	}
	return rules.Spec{Name: d.Name, Title: d.Title, Params: params, New: func(values map[string]float64) (rules.Strategy, error) {
		return d.Strategy(rules.DefaultPrice(), values)
	}}
}

type strategy struct {
	def    *Definition
	price  rules.PriceParams
	values map[string]float64
}

func (st *strategy) Name() string { return st.def.Name }

func (st *strategy) Filter(ctx context.Context, s rules.Snapshot) bool {
	ok, known := st.def.evalBool(st.def.Filter, s, st.values)
	return known && ok
}

func (st *strategy) Score(ctx context.Context, s rules.Snapshot) float64 {
	score := st.def.Score.Base
	for _, a := range st.def.Score.Adds {
		if a.When != nil {
			when, known := st.def.evalBool(a.When, s, st.values)
			if !known || !when {
				continue
			}
		}
		v, known := st.def.evalNum(a.Num, s, st.values)
		if !known {
			continue // 满足条件但取值缺失 → 该加分项按 0 计（包注释口径）
		}
		if a.Cap > 0 && v > a.Cap {
			v = a.Cap
		}
		score += v
	}
	if math.IsNaN(score) || math.IsInf(score, 0) || score < 0 {
		return 0
	}
	if score > 100 {
		return 100
	}
	return score
}

func (st *strategy) EntryPlan(ctx context.Context, s rules.Snapshot) (rules.Plan, bool) {
	px := s.Last()
	if ref := st.def.Entry.Price; ref != nil {
		v, known := st.def.evalNum(ref, s, st.values)
		if !known {
			return rules.Plan{}, false
		}
		px = v
	}
	if !(px > 0) { // 含 NaN：参考价取不到显式不出计划，不向价格层递伪值
		return rules.Plan{}, false
	}
	reason := st.def.Title
	if reason == "" {
		reason = st.def.Name
	}
	return rules.Plan{Side: rules.SideBuy, Price: px, HoldDays: st.def.HoldDays, Reason: reason}, true
}

// BuyLevels 实现 backtest.Pricer，与内置模板同口径给出入场上限/止损/止盈。
// 缺了它回测会把声明式策略当成没有止损的策略跑，结果与实盘不是一回事。
func (st *strategy) BuyLevels(s rules.Snapshot, ref float64) (limit, stop, take float64, err error) {
	lv, err := st.price.Buy(s, ref)
	return lv.EntryHigh, lv.StopLoss, lv.TakeProfit, err
}

// ExitPlan 与内置模板同道：止损→利空→止盈→情绪退潮→时间到，全走 rules.Exit。
func (st *strategy) ExitPlan(ctx context.Context, s rules.Snapshot, pos rules.Position) (rules.Plan, bool) {
	return rules.Exit(s, pos, st.def.HoldDays, st.price)
}

// evalNum 求数值。ok=false = 取数缺失（不区分是哪种缺），调用方按缺失语义裁决。
func (d *Definition) evalNum(e *Expr, s rules.Snapshot, values map[string]float64) (float64, bool) {
	switch e.Op {
	case "num":
		return *e.Num, true
	case "field":
		return evalField(e.Name, s)
	case "param":
		if values != nil {
			if v, ok := values[e.Name]; ok {
				return v, true
			}
		}
		return d.params[e.Name].Default, true
	case "add", "sub", "mul", "div", "min", "max":
		a, ok := d.evalNum(e.Args[0], s, values)
		if !ok {
			return 0, false
		}
		b, ok := d.evalNum(e.Args[1], s, values)
		if !ok {
			return 0, false
		}
		var res float64
		switch e.Op {
		case "add":
			res = a + b
		case "sub":
			res = a - b
		case "mul":
			res = a * b
		case "div":
			if b == 0 {
				return 0, false // 除零=该路径取不出数，缺失而非 0
			}
			res = a / b
		case "min":
			res = math.Min(a, b)
		default:
			res = math.Max(a, b)
		}
		if math.IsNaN(res) || math.IsInf(res, 0) {
			return 0, false
		}
		return res, true
	case "clamp":
		x, ok := d.evalNum(e.Args[0], s, values)
		if !ok {
			return 0, false
		}
		lo, ok := d.evalNum(e.Args[1], s, values)
		if !ok {
			return 0, false
		}
		hi, ok := d.evalNum(e.Args[2], s, values)
		if !ok {
			return 0, false
		}
		return math.Min(math.Max(x, lo), hi), true
	case "abs":
		x, ok := d.evalNum(e.Args[0], s, values)
		if !ok {
			return 0, false
		}
		return math.Abs(x), true
	case "ma_close":
		return maOf(s.Bars, int(*e.Args[0].Num))
	case "ma_amount":
		return maAmountOf(s.Bars, int(*e.Args[0].Num))
	case "high_n":
		return highOf(s.Bars, int(*e.Args[0].Num))
	case "low_n":
		return lowOf(s.Bars, int(*e.Args[0].Num))
	case "ema_close":
		return rules.EMA(s.Bars, int(*e.Args[0].Num))
	case "rsi_n":
		return rules.RSI(s.Bars, int(*e.Args[0].Num))
	case "atr_n":
		return rules.ATR(s.Bars, int(*e.Args[0].Num))
	case "limit_up_count_n":
		cnt, ok := rules.LimitUpCount(s, int(*e.Args[0].Num))
		if !ok {
			return 0, false
		}
		return float64(cnt), true
	}
	return 0, false
}

// evalBool 按 Kleene 三值逻辑求布尔（第二个返回值为假 = 未知）：
// and 有一个确定为假就是假，or 有一个确定为真就是真，此时其余操作数缺失不影响结论；
// 否则只要有缺失就是未知。比较运算一方缺即未知。
func (d *Definition) evalBool(e *Expr, s rules.Snapshot, values map[string]float64) (bool, bool) {
	switch e.Op {
	case "bool":
		return *e.Bool, true
	case "gt", "gte", "lt", "lte", "eq", "neq":
		a, ok := d.evalNum(e.Args[0], s, values)
		if !ok {
			return false, false
		}
		b, ok := d.evalNum(e.Args[1], s, values)
		if !ok {
			return false, false
		}
		switch e.Op {
		case "gt":
			return a > b, true
		case "gte":
			return a >= b, true
		case "lt":
			return a < b, true
		case "lte":
			return a <= b, true
		case "eq":
			return a == b, true
		default:
			return a != b, true
		}
	case "and":
		known := true
		for _, a := range e.Args {
			v, ok := d.evalBool(a, s, values)
			if ok && !v {
				return false, true
			}
			known = known && ok
		}
		return known, known
	case "or":
		known := true
		for _, a := range e.Args {
			v, ok := d.evalBool(a, s, values)
			if ok && v {
				return true, true
			}
			known = known && ok
		}
		return false, known
	case "not":
		v, ok := d.evalBool(e.Args[0], s, values)
		if !ok {
			return false, false
		}
		return !v, true
	}
	return false, false
}

// evalField 今日/昨日截面字段。open/high/low/close/amount/volume 指当日——
// 盘前（Today==nil）一律缺失；与策略「盘前不出信号」合同一致。
func evalField(name string, s rules.Snapshot) (float64, bool) {
	switch name {
	case "last":
		if v := s.Last(); v > 0 {
			return v, true
		}
		return 0, false
	case "prev_close":
		if v := s.PrevClose(); v > 0 {
			return v, true
		}
		return 0, false
	case "dev_ma10":
		ma, ok := maOf(s.Bars, 10)
		if !ok || ma <= 0 {
			return 0, false
		}
		if v := s.Last(); v > 0 {
			return v/ma - 1, true
		}
		return 0, false
	case "stage_num":
		return s.StageNum()
	case "limit_streak":
		st, ok := rules.LimitStreak(s)
		if !ok {
			return 0, false
		}
		return float64(st), true
	case "prev_pct_chg":
		n := len(s.Bars)
		if n < 2 || s.Bars[n-2].Close <= 0 || s.Bars[n-1].Close <= 0 {
			return 0, false
		}
		return s.Bars[n-1].Close/s.Bars[n-2].Close - 1, true
	case "prev_amount":
		if n := len(s.Bars); n > 0 {
			return positive(s.Bars[n-1].Amount)
		}
		return 0, false
	case "prev_volume":
		if n := len(s.Bars); n > 0 && s.Bars[n-1].Volume > 0 {
			return float64(s.Bars[n-1].Volume), true
		}
		return 0, false
	case "open", "high", "low", "close", "amount", "volume",
		"pct_chg", "gap_pct", "amp_pct", "intraday_gain":
		if s.Today == nil {
			return 0, false
		}
		switch name {
		case "open":
			return positive(s.Today.Open)
		case "high":
			return positive(s.Today.High)
		case "low":
			return positive(s.Today.Low)
		case "close":
			return positive(s.Today.Close)
		case "amount":
			return positive(s.Today.Amount)
		case "volume":
			if s.Today.Volume > 0 {
				return float64(s.Today.Volume), true
			}
			return 0, false
		case "pct_chg":
			prev := s.PrevClose()
			if prev <= 0 || s.Today.Close <= 0 {
				return 0, false
			}
			return s.Today.Close/prev - 1, true
		case "gap_pct":
			prev := s.PrevClose()
			if prev <= 0 || s.Today.Open <= 0 {
				return 0, false
			}
			return s.Today.Open/prev - 1, true
		case "amp_pct":
			prev := s.PrevClose()
			if prev <= 0 || s.Today.High <= 0 || s.Today.Low <= 0 {
				return 0, false
			}
			return (s.Today.High - s.Today.Low) / prev, true
		case "intraday_gain":
			prev := s.PrevClose()
			if prev <= 0 || s.Today.Open <= 0 || s.Today.Close <= 0 {
				return 0, false
			}
			return (s.Today.Close - s.Today.Open) / prev, true
		}
	default:
		// 其余白名单字段统一经 Snapshot.Factor 读取（含 Factors 字典与 Shortline 强类型指针），
		// 缺失/nil/NaN/Inf 一律返回 ok=false（「没取到 ≠ 0」）。
		return s.Factor(name)
	}
	return 0, false
}

func positive(v float64) (float64, bool) {
	if v > 0 {
		return v, true
	}
	return 0, false
}

// maOf 是近 n 根已收盘日线均值（与 rules.MA 同口径：不足 n 根取不出）。
func maOf(bars []rules.Bar, n int) (float64, bool) {
	return rules.MA(bars, n)
}

func maAmountOf(bars []rules.Bar, n int) (float64, bool) {
	if n > len(bars) {
		return 0, false
	}
	sum := 0.0
	for _, b := range bars[len(bars)-n:] {
		sum += b.Amount
	}
	return sum / float64(n), true
}

func highOf(bars []rules.Bar, n int) (float64, bool) {
	if n > len(bars) {
		return 0, false
	}
	hi := bars[len(bars)-1].High
	for _, b := range bars[len(bars)-n:] {
		if b.High > hi {
			hi = b.High
		}
	}
	return positive(hi)
}

func lowOf(bars []rules.Bar, n int) (float64, bool) {
	if n > len(bars) {
		return 0, false
	}
	lo := bars[len(bars)-1].Low
	for _, b := range bars[len(bars)-n:] {
		if b.Low < lo {
			lo = b.Low
		}
	}
	return positive(lo)
}
