package main

import (
	"fmt"
	"math"
	"time"

	"server/pkg/backtest"
	"server/pkg/factor"
)

// lab 是一份面板及其派生量，配置之间共用。
type lab struct {
	p     *factor.Panel
	in    [][]bool
	adv   factor.Matrix
	vals  *factor.Values
	lab5  *factor.Label
	z     map[bool]map[string]factor.Matrix // 中性化与否 → 因子
	ics   map[bool]map[string][]float64
	mkt   factor.Market
	from  int // 第一个可出信号的下标
	bench *factor.Sim
	mem   *backtest.Memory
}

func newLab(p *factor.Panel, start time.Time) (*lab, error) {
	l := &lab{p: p, z: map[bool]map[string]factor.Matrix{}, ics: map[bool]map[string][]float64{}}
	l.in, l.adv = factor.Universe(p, universe)
	var err error
	if l.vals, err = factor.Compute(p, nil); err != nil {
		return nil, err
	}
	l.lab5 = factor.OpenToOpen(p, labelDays, labelRoll)
	l.mkt = factor.MarketState(p, l.in)
	l.from = -1
	for t := range p.Days {
		n := 0
		for i := range l.in {
			if l.in[i][t] {
				n++
			}
		}
		if n >= 200 && !p.Days[t].Before(start) {
			l.from = t
			break
		}
	}
	if l.from < 0 {
		return nil, fmt.Errorf("no day with 200 eligible stocks")
	}
	logAdv := factor.NewMatrix(len(p.Symbols), len(p.Days))
	for n := range l.adv {
		for t, v := range l.adv[n] {
			if v > 0 {
				logAdv[n][t] = math.Log(v)
			}
		}
	}
	for _, neutral := range []bool{false, true} {
		l.z[neutral], l.ics[neutral] = map[string]factor.Matrix{}, map[string][]float64{}
		for k, m := range l.vals.M {
			if neutral {
				l.z[neutral][k] = factor.Standardize(m, l.in, p.Group, logAdv)
			} else {
				l.z[neutral][k] = factor.Standardize(m, l.in, nil)
			}
			l.ics[neutral][k] = factor.IC(l.z[neutral][k], l.lab5.Y, nil, factor.MinCross)
		}
	}
	ones := factor.NewMatrix(len(p.Symbols), len(p.Days))
	for n := range ones {
		for t := range ones[n] {
			ones[n][t] = 0
		}
	}
	l.bench, err = factor.Simulate(p, ones, l.in, l.adv, nil, l.from, len(p.Days)-1, benchRule())
	return l, err
}

func (l *lab) score(c config) (factor.Matrix, []map[string]float64, error) {
	if !c.ICIR {
		w, err := factor.GroupEqual(c.Keys)
		if err != nil {
			return nil, nil, err
		}
		return factor.Composite(l.z[c.Neutral], c.Keys, factor.Fixed(w)), nil, nil
	}
	ws, err := factor.ICIRWeights(c.Keys, l.ics[c.Neutral], l.lab5.Mature, factor.DefaultICIR())
	if err != nil {
		return nil, nil, err
	}
	return factor.Composite(l.z[c.Neutral], c.Keys, func(t int) map[string]float64 { return ws[t] }), ws, nil
}

func (l *lab) sim(score factor.Matrix, r factor.PortfolioRule, gate []float64) (*factor.Sim, error) {
	return factor.Simulate(l.p, score, l.in, l.adv, gate, l.from, len(l.p.Days)-1, r)
}

// window 是 [from, to] 日期区间在收益序列里的下标范围。
func (l *lab) window(from, to time.Time) (int, int) {
	base := l.from + 1
	a, b := len(l.p.Days), base
	for t := base; t < len(l.p.Days); t++ {
		if d := l.p.Days[t]; !d.Before(from) && !d.After(to) {
			a, b = min(a, t), t+1
		}
	}
	return a - base, max(b-base, a-base)
}

type stat struct {
	Annual      num            `json:"annual"`
	Vol         num            `json:"vol"`
	Sharpe      num            `json:"sharpe"`
	MaxDD       num            `json:"max_dd"`
	Total       num            `json:"total"`
	Excess      num            `json:"excess_annual"` // 年化算术超额
	IR          num            `json:"ir"`
	ExcessLo    num            `json:"excess_lo95"`
	ExcessHi    num            `json:"excess_hi95"`
	AnnTurnover num            `json:"ann_turnover"`
	Exposure    num            `json:"avg_exposure"`
	Days        int            `json:"days"`
	DSR         num            `json:"dsr"`
	Yearly      map[string]num `json:"yearly,omitempty"`
}

func meanOf(x []float64) float64 {
	s := 0.0
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}

func excessAnnual(cols [][]float64) float64 {
	return (meanOf(cols[0]) - meanOf(cols[1])) * factor.AnnualDays
}

// describe 统计一段日收益。boot 为假时不做自助（网格阶段用）。
func describe(days []time.Time, r, bench []float64, boot bool) stat {
	pf := factor.Performance(r)
	s := stat{Annual: num(pf.Annual), Vol: num(pf.Vol), Sharpe: num(pf.Sharpe), MaxDD: num(pf.MaxDD), Total: num(pf.Total), Days: pf.Days,
		ExcessLo: num(math.NaN()), ExcessHi: num(math.NaN()), IR: num(math.NaN()), DSR: num(math.NaN()), AnnTurnover: num(math.NaN()), Exposure: num(math.NaN())}
	d := make([]float64, len(r))
	for i := range r {
		d[i] = r[i] - bench[i]
	}
	s.Excess = num(meanOf(d) * factor.AnnualDays)
	if e := factor.Performance(d); e.Vol > 0 {
		s.IR = num(float64(s.Excess) / e.Vol)
	}
	if boot {
		iv := factor.BlockBootstrap([][]float64{r, bench}, bootBlock, bootRuns, 1, excessAnnual)
		s.ExcessLo, s.ExcessHi = num(iv.Lo), num(iv.Hi)
		s.Yearly = map[string]num{}
		for y, v := range factor.Yearly(days, r) {
			s.Yearly[fmt.Sprint(y)] = num(v)
		}
	}
	return s
}

func (l *lab) describeSim(s *factor.Sim, a, b int, boot bool) stat {
	st := describe(l.p.Days[l.from+1+a:l.from+1+b], s.Ret[a:b], l.bench.Ret[a:b], boot)
	st.AnnTurnover = num(meanOf(s.Turnover[a:b]) * factor.AnnualDays)
	st.Exposure = num(meanOf(s.Exposure[a:b]))
	return st
}

// memory 把面板转成回测引擎的数据源。
func (l *lab) memory() *backtest.Memory {
	m := &backtest.Memory{Days: l.p.Days, Daily: map[string][]backtest.DayBar{}, Delists: map[string]time.Time{}}
	for n, code := range l.p.Symbols {
		sym := code + ".SZ"
		if code[0] == '6' {
			sym = code + ".SH"
		}
		f, last := 1.0, 0.0
		for t, d := range l.p.Days {
			c := l.p.Close[n][t]
			if !(c > 0) {
				continue
			}
			pc := l.p.PreClose[n][t]
			if !(pc > 0) {
				pc = 0
			}
			if last > 0 && pc > 0 {
				f *= last / pc
			}
			last = c
			amt := l.p.Amount[n][t]
			m.Daily[sym] = append(m.Daily[sym], backtest.DayBar{Day: d, Open: l.p.Open[n][t], High: l.p.High[n][t], Low: l.p.Low[n][t], Close: c,
				Volume: int64(math.Round(amt / c)), Amount: amt, Adj: f, PreClose: pc})
		}
		if e := l.p.EndIdx[n]; e >= 0 && e+1 < len(l.p.Days) {
			m.Delists[sym] = l.p.Days[e+1]
		}
	}
	return m
}
