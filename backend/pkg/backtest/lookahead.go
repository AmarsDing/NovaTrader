package backtest

import (
	"context"
	"fmt"
	"hash/fnv"
	"time"

	"server/pkg/rules"
)

// LookaheadResult 是截断自检的结论：切点日之前做出的委托决策、成交和权益必须与打乱后的运行完全相同。
type LookaheadResult struct {
	Cut            string `json:"cut"`
	OrdersCompared int    `json:"orders_compared"`
	TradesCompared int    `json:"trades_compared"`
	DaysCompared   int    `json:"days_compared"`
	Pass           bool   `json:"pass"`
	FirstDiff      string `json:"first_diff,omitempty"`
}

// LookaheadCheck 以 base 的区间中点为切点，打乱切点之后的全部输入重跑，比对切点之前的结果。
// 打乱的输入包括价格、成交量、复权因子、情绪阶段和名称（ST）。
// 分钟回测的切点放在切点日 13:00，这样上午的决策偷看当天下午或当日日线也会暴露；日线回测的切点是切点日零点。
//
// 只能发现引擎和策略对切点之后数据的依赖。输入本身在生成时就用了未来数据（例如用全天行情算出的阶段标成早盘时刻）查不出来，
// 这类问题靠数据清单的可得时间约束。
func LookaheadCheck(ctx context.Context, cfg Config, src Source, base *Result) (*LookaheadResult, error) {
	if len(base.Equity) < 2 {
		return &LookaheadResult{Pass: true, FirstDiff: "交易日不足 2 天，跳过"}, nil
	}
	cut := base.Equity[len(base.Equity)/2].Day
	moment := cut
	if cfg.Freq == Freq1m {
		moment = at(cut, 13, 0)
	}
	alt, err := Run(ctx, cfg, &perturbed{Source: src, cut: cut, moment: moment, seed: cfg.Seed}, nil)
	if err != nil {
		return nil, fmt.Errorf("backtest: lookahead rerun: %w", err)
	}
	out := &LookaheadResult{Cut: dayKey(cut), Pass: true}
	decided := func(os []OrderLog) []OrderLog {
		var o []OrderLog
		for _, x := range os {
			if !x.Time.After(moment) && (x.Time.Before(cut) || cfg.Freq == Freq1m) {
				o = append(o, x)
			}
		}
		return o
	}
	oa, ob := decided(base.Orders), decided(alt.Orders)
	out.OrdersCompared = len(oa)
	for i := 0; i < len(oa) || i < len(ob); i++ {
		if i >= len(oa) || i >= len(ob) || oa[i] != ob[i] {
			var x OrderLog
			if i < len(oa) {
				x = oa[i]
			} else {
				x = ob[i]
			}
			return out.fail(fmt.Sprintf("第 %d 个委托决策不同（%s %s %s）：切点日前的决策用到了切点日及之后的数据", i+1,
				x.Symbol, x.Side, x.Time.Format("2006-01-02 15:04"))), nil
		}
	}
	before := func(ts []Trade) []Trade {
		var o []Trade
		for _, t := range ts {
			if t.Time.Before(moment) {
				o = append(o, t)
			}
		}
		return o
	}
	a, b := before(base.Trades), before(alt.Trades)
	out.TradesCompared = len(a)
	for i := 0; i < len(a) || i < len(b); i++ {
		switch {
		case i >= len(a):
			return out.fail(fmt.Sprintf("打乱后多出成交 %s %s %s", b[i].Symbol, b[i].Side, b[i].Time.Format("2006-01-02 15:04"))), nil
		case i >= len(b):
			return out.fail(fmt.Sprintf("打乱后少了成交 %s %s %s", a[i].Symbol, a[i].Side, a[i].Time.Format("2006-01-02 15:04"))), nil
		case !sameTrade(a[i], b[i]):
			return out.fail(fmt.Sprintf("第 %d 笔成交不同：%s %s %.2f×%d vs %s %s %.2f×%d", i+1,
				a[i].Symbol, a[i].Time.Format("01-02 15:04"), a[i].Price, a[i].Qty,
				b[i].Symbol, b[i].Time.Format("01-02 15:04"), b[i].Price, b[i].Qty)), nil
		}
	}
	for i := range base.Equity {
		if !base.Equity[i].Day.Before(cut) {
			break
		}
		out.DaysCompared++
		if i >= len(alt.Equity) || alt.Equity[i].Equity != base.Equity[i].Equity {
			return out.fail("权益在 " + dayKey(base.Equity[i].Day) + " 不同"), nil
		}
	}
	return out, nil
}

func (r *LookaheadResult) fail(msg string) *LookaheadResult {
	r.Pass, r.FirstDiff = false, msg
	return r
}

func sameTrade(a, b Trade) bool {
	return a.Symbol == b.Symbol && a.Side == b.Side && a.Time.Equal(b.Time) && a.Price == b.Price && a.Qty == b.Qty && a.Fee == b.Fee
}

// perturbed 把切点之后的输入换掉：价格乘 0.8–1.2 的系数，成交量、复权因子各乘另一个系数，系数按股票和日期固定；
// 情绪阶段轮换到另一档，切点之后开始的名称翻转 ST。
type perturbed struct {
	Source
	cut    time.Time // 切点日零点
	moment time.Time // 切点时刻，不早于 cut
	seed   int64
}

func (p *perturbed) DelistDates(ctx context.Context) (map[string]time.Time, error) {
	if ds, ok := p.Source.(DelistSource); ok {
		return ds.DelistDates(ctx)
	}
	return nil, nil
}

func (p *perturbed) SealRatios(ctx context.Context, from, to time.Time) ([]SealPoint, error) {
	ss, ok := p.Source.(SealSource)
	if !ok {
		return nil, nil
	}
	in, err := ss.SealRatios(ctx, from, to)
	if err != nil {
		return nil, err
	}
	out := append([]SealPoint(nil), in...)
	for i := range out {
		if !Day(out[i].Day).Before(p.cut) { // 收盘封单当日 15:00 才知道，盘中切点也要打乱
			out[i].Ratio *= 0.1
		}
	}
	return out, nil
}

func (p *perturbed) Phases(ctx context.Context, from, to time.Time) ([]PhasePoint, error) {
	in, err := p.Source.Phases(ctx, from, to)
	if err != nil {
		return nil, err
	}
	stages := []rules.Stage{rules.StageIce, rules.StageRecover, rules.StageWarm, rules.StageHot, rules.StageFade}
	out := make([]PhasePoint, len(in))
	for i, x := range in {
		// 只有日期的阶段在当日收盘才可见（见 visiblePhases），切点日当天的也要打乱。
		if vis := visiblePhases([]PhasePoint{x})[0].AsOf; vis.After(p.moment) {
			for k, s := range stages {
				if string(s) == x.Phase {
					x.Phase = string(stages[(k+2)%len(stages)])
					break
				}
			}
		}
		out[i] = x
	}
	return out, nil
}

func (p *perturbed) Names(ctx context.Context) (map[string][]NameSpan, error) {
	in, err := p.Source.Names(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]NameSpan, len(in))
	for sym, spans := range in {
		cp := append([]NameSpan(nil), spans...)
		for i := range cp {
			if !cp[i].Start.After(p.cut) {
				continue // 切点日当天的名称开盘前已公布
			}
			if _, st := nameOn(cp[i:i+1], cp[i].Start); st {
				cp[i].Name = "扰动"
			} else {
				cp[i].Name = "ST扰动"
			}
		}
		out[sym] = cp
	}
	return out, nil
}

func (p *perturbed) factor(sym string, day time.Time, salt string) float64 {
	h := fnv.New64a()
	fmt.Fprintf(h, "%d|%s|%s|%s", p.seed, sym, dayKey(day), salt)
	return 0.8 + 0.4*float64(h.Sum64()%1_000_000)/1_000_000
}

func (p *perturbed) DailyBars(ctx context.Context, from, to time.Time) (map[string][]DayBar, error) {
	in, err := p.Source.DailyBars(ctx, from, to)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]DayBar, len(in))
	for sym, bars := range in {
		cp := make([]DayBar, len(bars))
		for i, b := range bars {
			if !b.Day.Before(p.cut) {
				k, kv := p.factor(sym, b.Day, "p"), p.factor(sym, b.Day, "v")
				if b.Day.Equal(p.cut) && p.moment.After(p.cut) {
					// 盘中切点：开盘价、前收、复权因子上午已知，只打乱要到收盘才知道的部分。
					b.High, b.Low, b.Close = b.High*k, b.Low*k, b.Close*k
				} else {
					b.Open, b.High, b.Low, b.Close, b.PreClose = b.Open*k, b.High*k, b.Low*k, b.Close*k, b.PreClose*k
					b.Adj = adj(b.Adj) * p.factor(sym, b.Day, "a")
				}
				b.Volume = int64(float64(b.Volume) * kv)
				b.Amount *= k * kv
			}
			cp[i] = b
		}
		out[sym] = cp
	}
	return out, nil
}

func (p *perturbed) MinuteBars(ctx context.Context, day time.Time, symbols []string) (map[string][]MinBar, error) {
	in, err := p.Source.MinuteBars(ctx, day, symbols)
	if err != nil || day.Before(p.cut) {
		return in, err
	}
	out := make(map[string][]MinBar, len(in))
	for sym, bars := range in {
		k, kv := p.factor(sym, day, "p"), p.factor(sym, day, "v")
		cp := make([]MinBar, len(bars))
		for i, b := range bars {
			if b.Time.Before(p.moment) {
				cp[i] = b
				continue
			}
			b.Open, b.High, b.Low, b.Close = b.Open*k, b.High*k, b.Low*k, b.Close*k
			b.Volume = int64(float64(b.Volume) * kv)
			b.Amount *= k * kv
			cp[i] = b
		}
		out[sym] = cp
	}
	return out, nil
}
