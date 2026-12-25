package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"time"

	"server/pkg/backtest"
	"server/pkg/factor"
	_ "server/pkg/rules/refstrat"
)

type gridRow struct {
	Config config `json:"config"`
	Select stat   `json:"select"`
	Valid  *stat  `json:"validate,omitempty"`
}

type selection struct {
	Data    meta      `json:"data"`
	Bench   stat      `json:"bench"`
	Grid    []gridRow `json:"grid"`
	Top     []string  `json:"top"`
	Picked  *config   `json:"picked,omitempty"`
	Gates   []gateRow `json:"gates,omitempty"`
	Gate    string    `json:"gate,omitempty"`
	ValidOK bool      `json:"valid_positive"`
	// SharpeStd 是全部试验年化 Sharpe 的标准差，给 DSR 用。
	SharpeStd num `json:"trial_sharpe_std"`
}

type gateRow struct {
	Name string `json:"name"`
	Stat stat   `json:"stat"`
	// Score 是 回撤降低 − 年化损失，相对不加闸门。
	Score num `json:"score"`
}

func open(data string, to time.Time) (*lab, meta, error) {
	p, m, err := load(loadOpt{dir: data, to: to, primary: true})
	if err != nil {
		return nil, m, err
	}
	l, err := newLab(p, time.Time{})
	if err == nil {
		log.Printf("panel %d symbols × %d days, first signal %s", m.Symbols, m.Days, p.Days[l.from].Format("2006-01-02"))
	}
	return l, m, err
}

func runSelect(data, out string) error {
	l, m, err := open(data, selectEnd)
	if err != nil {
		return err
	}
	a, b := l.window(time.Time{}, selectEnd)
	res := selection{Data: m, Bench: describe(l.p.Days[l.from+1+a:l.from+1+b], l.bench.Ret[a:b], l.bench.Ret[a:b], false)}
	for _, c := range grid() {
		sc, _, err := l.score(c)
		if err != nil {
			return err
		}
		s, err := l.sim(sc, c.rule(mainCost), nil)
		if err != nil {
			return err
		}
		res.Grid = append(res.Grid, gridRow{Config: c, Select: l.describeSim(s, a, b, false)})
	}
	sort.SliceStable(res.Grid, func(i, j int) bool { return res.Grid[i].Select.IR > res.Grid[j].Select.IR })
	for _, g := range res.Grid[:topK] {
		res.Top = append(res.Top, g.Config.Name)
	}
	for _, g := range res.Grid {
		log.Printf("%-22s excess %+.3f IR %+.2f Sharpe %+.2f DD %.2f TO %.1f", g.Config.Name, g.Select.Excess, g.Select.IR, g.Select.Sharpe, g.Select.MaxDD, g.Select.AnnTurnover)
	}
	log.Printf("bench annual %+.3f Sharpe %+.2f DD %.2f", res.Bench.Annual, res.Bench.Sharpe, res.Bench.MaxDD)
	return writeJSON(out, "1-select.json", res)
}

func runValidate(data, out string) error {
	var res selection
	if err := readJSON(out, "1-select.json", &res); err != nil {
		return fmt.Errorf("run select first: %w", err)
	}
	if _, err := os.Stat(filepath.Join(out, "3-test.json")); err == nil {
		return errors.New("the test segment is already open; the plan can no longer change")
	}
	l, m, err := open(data, validateEnd)
	if err != nil {
		return err
	}
	res.Data = m
	a, b := l.window(selectEnd.AddDate(0, 0, 1), validateEnd)
	best := math.Inf(-1)
	var sharpes []float64
	var bestScore factor.Matrix
	for i := range res.Grid {
		g := &res.Grid[i]
		sharpes = append(sharpes, float64(g.Select.Sharpe))
		if i >= topK {
			continue
		}
		sc, _, err := l.score(g.Config)
		if err != nil {
			return err
		}
		s, err := l.sim(sc, g.Config.rule(mainCost), nil)
		if err != nil {
			return err
		}
		st := l.describeSim(s, a, b, true)
		g.Valid = &st
		log.Printf("%-22s validate excess %+.3f IR %+.2f Sharpe %+.2f DD %.2f", g.Config.Name, st.Excess, st.IR, st.Sharpe, st.MaxDD)
		if float64(st.IR) > best {
			best = float64(st.IR)
			c := g.Config
			res.Picked, bestScore = &c, sc
		}
	}
	res.ValidOK = best > 0
	// 闸门在选择段 + 验证段上挑。
	base, err := l.sim(bestScore, res.Picked.rule(mainCost), nil)
	if err != nil {
		return err
	}
	n := len(base.Ret)
	b0 := l.describeSim(base, 0, n, false)
	res.Gates = append(res.Gates, gateRow{Name: "无闸门", Stat: b0})
	all := gates(l.mkt)
	top := math.Inf(-1)
	for _, name := range gateNames {
		s, err := l.sim(bestScore, res.Picked.rule(mainCost), all[name])
		if err != nil {
			return err
		}
		st := l.describeSim(s, 0, n, false)
		sharpes = append(sharpes, float64(st.Sharpe))
		score := float64(b0.MaxDD-st.MaxDD) - float64(b0.Annual-st.Annual)
		res.Gates = append(res.Gates, gateRow{Name: name, Stat: st, Score: num(score)})
		log.Printf("gate %s annual %+.3f (base %+.3f) DD %.3f (base %.3f) exposure %.2f", name, st.Annual, b0.Annual, st.MaxDD, b0.MaxDD, st.Exposure)
		if score > top {
			top, res.Gate = score, name
		}
	}
	runs, err := l.rules(ruleBaselines(mainCost))
	if err != nil {
		return err
	}
	for _, run := range runs {
		sharpes = append(sharpes, float64(describe(nil, run.ret, l.bench.Ret, false).Sharpe))
	}
	mu, sum := meanOf(sharpes), 0.0
	for _, v := range sharpes {
		sum += (v - mu) * (v - mu)
	}
	res.SharpeStd = num(math.Sqrt(sum / float64(len(sharpes)-1)))
	log.Printf("picked %s, gate %s, validation positive: %v, trials %d sharpe std %.2f", res.Picked.Name, res.Gate, res.ValidOK, len(sharpes), res.SharpeStd)
	return writeJSON(out, "2-validate.json", res)
}

type ruleCfg struct {
	name     string
	strategy string
	slots    int
	cost     float64
}

func ruleBaselines(cost float64) []ruleCfg {
	var out []ruleCfg
	for _, s := range []struct{ key, title string }{{"breakout_ref", "突破新高"}, {"volume_breakout", "放量突破平台"}, {"pullback_dip", "强势回踩"}} {
		for _, n := range []int{5, 30} {
			out = append(out, ruleCfg{fmt.Sprintf("%s-%d只", s.title, n), s.key, n, cost})
		}
	}
	return out
}

type ruleRun struct {
	ret     []float64
	rounds  int
	winRate float64
	rejects map[string]int
	orders  int
}

// rules 并发跑一批规则回测。数据源只读，结果与并发数无关。
func (l *lab) rules(jobs []ruleCfg) ([]*ruleRun, error) {
	if l.mem == nil {
		l.mem = l.memory()
	}
	out, errs := make([]*ruleRun, len(jobs)), make([]error, len(jobs))
	next := make(chan int)
	var wg sync.WaitGroup
	for range max(1, factor.Workers) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				out[i], errs[i] = l.rule(jobs[i])
			}
		}()
	}
	for i := range jobs {
		next <- i
	}
	close(next)
	wg.Wait()
	return out, errors.Join(errs...)
}

func (l *lab) rule(r ruleCfg) (*ruleRun, error) {
	cfg := backtest.DefaultConfig()
	cfg.Strategy, cfg.Freq = r.strategy, backtest.Freq1d
	cfg.Start, cfg.End = l.p.Days[l.from].Format("2006-01-02"), l.p.Days[len(l.p.Days)-1].Format("2006-01-02")
	cfg.InitialCash = 1e7
	cfg.SlippageTicks = 0
	cfg.Fee = backtest.FeeConfig{CommissionRate: r.cost / 2}
	cfg.MaxPositions, cfg.PositionPct = r.slots, 1/float64(r.slots)
	res, err := backtest.Run(context.Background(), cfg, l.mem, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", r.name, err)
	}
	if len(res.Equity) != len(l.bench.Ret)+1 {
		return nil, fmt.Errorf("%s: %d equity points, want %d", r.name, len(res.Equity), len(l.bench.Ret)+1)
	}
	out := &ruleRun{rounds: len(res.Rounds), rejects: res.RejectWhy, orders: len(res.Orders)}
	for i := 1; i < len(res.Equity); i++ {
		out.ret = append(out.ret, res.Equity[i].Equity/res.Equity[i-1].Equity-1)
	}
	for _, x := range res.Rounds {
		if x.PnL > 0 {
			out.winRate += 1 / float64(len(res.Rounds))
		}
	}
	return out, nil
}

type segStats struct {
	Name     string          `json:"name"`
	Cost     float64         `json:"cost"`
	Segments map[string]stat `json:"segments"`
	Special  map[string]num  `json:"special,omitempty"`
	Fill     map[string]num  `json:"fill,omitempty"`
	Rounds   int             `json:"rounds,omitempty"`
	WinRate  num             `json:"win_rate,omitempty"`
	Rejects  map[string]int  `json:"rejects,omitempty"`
}

type icRow struct {
	Factor  string                              `json:"factor"`
	Label   string                              `json:"label"`
	Proxy   string                              `json:"proxy,omitempty"`
	ByLabel map[string]map[string]factor.ICStat `json:"ic"` // 标签 → 区段 → 统计
}

type testResult struct {
	OpenedAt  string              `json:"opened_at"`
	Data      meta                `json:"data"`
	Picked    config              `json:"picked"`
	Gate      string              `json:"gate"`
	Trials    int                 `json:"trials"`
	Portfolio []segStats          `json:"portfolio"`
	Rules     []segStats          `json:"rules"`
	VsRules   map[string]stat     `json:"new_minus_rule_test"`
	Offsets   []stat              `json:"offsets_test"`
	Robust    map[string]segStats `json:"robust"`
	IC        []icRow             `json:"ic"`
	Weights   map[string]float64  `json:"last_weights"`
	Verdict   string              `json:"verdict"`
}

var segNames = []string{"选择段", "验证段", "测试段", "全程"}

func (l *lab) segments() map[string][2]int {
	out := map[string][2]int{}
	put := func(name string, from, to time.Time) {
		a, b := l.window(from, to)
		out[name] = [2]int{a, b}
	}
	put("选择段", time.Time{}, selectEnd)
	put("验证段", selectEnd.AddDate(0, 0, 1), validateEnd)
	put("测试段", validateEnd.AddDate(0, 0, 1), testEnd)
	put("全程", time.Time{}, testEnd)
	return out
}

var special = [][3]string{{"2024-01-01~02-08", "2024-01-01", "2024-02-08"}, {"2024-02", "2024-02-01", "2024-02-29"}, {"2024-09-24~10-08", "2024-09-24", "2024-10-08"}, {"2025-04-03~04-08", "2025-04-03", "2025-04-08"}}

func (l *lab) specials(r []float64) map[string]num {
	out := map[string]num{}
	for _, s := range special {
		if a, b := l.window(day(s[1]), day(s[2])); b > a {
			out[s[0]] = num(factor.Performance(r[a:b]).Total)
		}
	}
	return out
}

func (l *lab) pack(name string, cost float64, s *factor.Sim, dsr func([]float64) num) segStats {
	o := segStats{Name: name, Cost: cost, Segments: map[string]stat{}, Special: l.specials(s.Ret), Fill: map[string]num{}}
	for seg, w := range l.segments() {
		if w[1]-w[0] < 2 {
			continue
		}
		st := l.describeSim(s, w[0], w[1], true)
		st.DSR = dsr(s.Ret[w[0]:w[1]])
		o.Segments[seg] = st
		o.Fill[seg+"·买不进"] = ratio(s.BuyBlocked[w[0]:w[1]], s.BuyPlanned[w[0]:w[1]])
		o.Fill[seg+"·卖不出"] = ratio(s.SellBlocked[w[0]:w[1]], s.SellPlanned[w[0]:w[1]])
	}
	o.Fill["限额削减笔数"], o.Fill["持有到退市"] = num(s.Capped), num(s.Delisted)
	return o
}

func ratio(a, b []int) num {
	x, y := 0, 0
	for i := range a {
		x, y = x+a[i], y+b[i]
	}
	return num(float64(x) / float64(y))
}

func runTest(data, out string, repeat bool) error {
	var sel selection
	if err := readJSON(out, "2-validate.json", &sel); err != nil {
		return fmt.Errorf("run validate first: %w", err)
	}
	if sel.Picked == nil {
		return errors.New("no configuration was picked")
	}
	var old testResult
	oldErr := readJSON(out, "3-test.json", &old)
	if !repeat && oldErr == nil {
		return fmt.Errorf("the test segment was opened at %s; use -stage repeat to recheck the locked plan", old.OpenedAt)
	}
	if repeat && oldErr != nil {
		return fmt.Errorf("nothing to repeat: %w", oldErr)
	}
	l, m, err := open(data, testEnd)
	if err != nil {
		return err
	}
	c := *sel.Picked
	trials := len(sel.Grid) + gateTrials + ruleTrials
	dsr := func(r []float64) num {
		d := backtest.ComputeDSR(backtest.DSRInput{Returns: r, Trials: trials, TrialSRStd: float64(sel.SharpeStd)})
		if d.DSR == nil {
			return num(math.NaN())
		}
		return num(*d.DSR)
	}
	res := testResult{OpenedAt: time.Now().Format(time.RFC3339), Data: m, Picked: c, Gate: sel.Gate, Trials: trials, VsRules: map[string]stat{}, Robust: map[string]segStats{}}

	res.Portfolio = append(res.Portfolio, l.pack("B0 等权市场（不扣费）", 0, l.bench, dsr))
	sc, ws, err := l.score(c)
	if err != nil {
		return err
	}
	if ws != nil {
		res.Weights = ws[len(ws)-1]
	} else if res.Weights, err = factor.GroupEqual(c.Keys); err != nil {
		return err
	}
	var main *factor.Sim
	for _, cost := range costs {
		s, err := l.sim(sc, c.rule(cost), nil)
		if err != nil {
			return err
		}
		if cost == mainCost {
			main = s
		}
		res.Portfolio = append(res.Portfolio, l.pack("新算法 "+c.Name, cost, s, dsr))
	}
	all := gates(l.mkt)
	for _, name := range gateNames {
		s, err := l.sim(sc, c.rule(mainCost), all[name])
		if err != nil {
			return err
		}
		res.Portfolio = append(res.Portfolio, l.pack("新算法+"+name, mainCost, s, dsr))
	}
	seg := l.segments()
	tw := seg["测试段"]
	var jobs []ruleCfg
	for _, cost := range costs {
		jobs = append(jobs, ruleBaselines(cost)...)
	}
	runs, err := l.rules(jobs)
	if err != nil {
		return err
	}
	for i, r := range jobs {
		run := runs[i]
		o := segStats{Name: r.name, Cost: r.cost, Segments: map[string]stat{}, Special: l.specials(run.ret), Rounds: run.rounds, WinRate: num(run.winRate), Rejects: run.rejects}
		for name, w := range seg {
			st := describe(l.p.Days[l.from+1+w[0]:l.from+1+w[1]], run.ret[w[0]:w[1]], l.bench.Ret[w[0]:w[1]], true)
			st.DSR = dsr(run.ret[w[0]:w[1]])
			o.Segments[name] = st
		}
		res.Rules = append(res.Rules, o)
		if r.cost == mainCost {
			res.VsRules[r.name] = describe(nil, main.Ret[tw[0]:tw[1]], run.ret[tw[0]:tw[1]], true)
		}
	}
	for off := 0; off < c.Every; off++ {
		r := c.rule(mainCost)
		r.Offset = off
		s, err := l.sim(sc, r, nil)
		if err != nil {
			return err
		}
		res.Offsets = append(res.Offsets, l.describeSim(s, tw[0], tw[1], false))
	}
	big := c.rule(mainCost)
	big.Capital = 1e8
	if s, err := l.sim(sc, big, nil); err != nil {
		return err
	} else {
		res.Robust["主样本·资金 1 亿"] = l.pack("资金 1 亿", mainCost, s, dsr)
	}
	res.IC = l.icTable(sc)
	res.Verdict = verdict(res, sel)
	l = nil

	for _, drop := range []bool{true, false} {
		p, _, err := load(loadOpt{dir: data, to: testEnd, dropEx: drop})
		if err != nil {
			return err
		}
		f, err := newLab(p, fullStart)
		if err != nil {
			return err
		}
		fsc, _, err := f.score(c)
		if err != nil {
			return err
		}
		s, err := f.sim(fsc, c.rule(mainCost), nil)
		if err != nil {
			return err
		}
		name := "全市场·疑似送转日按未知处理"
		if !drop {
			name = "全市场·不处理"
		}
		res.Robust[name] = f.pack(name, mainCost, s, dsr)
		res.Robust[name+"·等权市场"] = f.pack(name+"·等权市场", 0, f.bench, dsr)
	}
	if repeat {
		return compare(out, old, res)
	}
	if err := writeJSON(out, "3-test.json", res); err != nil {
		return err
	}
	return writeReport(out, sel, res)
}

// compare 核对重算结果。时间戳不参与比较。
func compare(out string, old, now testResult) error {
	now.OpenedAt = old.OpenedAt
	const tmp = "3-test.repeat.json"
	if err := writeJSON(out, tmp, now); err != nil {
		return err
	}
	a, err := os.ReadFile(filepath.Join(out, "3-test.json"))
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(out, tmp))
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(a, b) {
		return fmt.Errorf("repeat differs from 3-test.json, see %s", tmp)
	}
	log.Print("repeat matches 3-test.json byte for byte")
	return os.Remove(filepath.Join(out, tmp))
}

func (l *lab) icTable(score factor.Matrix) []icRow {
	one := factor.OpenToOpen(l.p, 1, labelRoll)
	dayY, nightY := factor.Segments(l.p)
	labels := []struct {
		name string
		y    factor.Matrix
		lag  int
	}{{"5日开到开", l.lab5.Y, 2 * labelDays}, {"1日开到开", one.Y, 2}, {"次日日内", dayY, 2}, {"次夜隔夜", nightY, 2}}
	seg := l.segments()
	row := func(key, label string, m factor.Matrix) icRow {
		r := icRow{Factor: key, Label: label, Proxy: l.vals.Proxy[key], ByLabel: map[string]map[string]factor.ICStat{}}
		for _, lb := range labels {
			ic := factor.IC(m, lb.y, l.in, factor.MinCross)[l.from+1:]
			r.ByLabel[lb.name] = map[string]factor.ICStat{}
			for _, s := range segNames {
				w := seg[s]
				r.ByLabel[lb.name][s] = clean(factor.Summarize(ic[w[0]:w[1]], lb.lag))
			}
		}
		return r
	}
	out := []icRow{row("composite", "合成分", score)}
	for _, d := range factor.Defs() {
		if m := l.vals.M[d.Key]; m != nil {
			out = append(out, row(d.Key, d.Label, m))
		}
	}
	return out
}

// clean 把 NaN 换成 0，仅在没有任何有效日时发生（Days 为 0，可据此识别）。
func clean(s factor.ICStat) factor.ICStat {
	for _, v := range []*float64{&s.Mean, &s.Std, &s.IR, &s.T, &s.Positive} {
		if math.IsNaN(*v) {
			*v = 0
		}
	}
	return s
}

func verdict(r testResult, sel selection) string {
	var st stat
	for _, p := range r.Portfolio {
		if p.Cost == mainCost && p.Name == "新算法 "+r.Picked.Name {
			st = p.Segments["测试段"]
		}
	}
	v := "无改善：测试段扣 40bp 后相对等权市场的年化超额 ≤ 0"
	switch {
	case st.ExcessLo > 0:
		v = "有统计证据：测试段扣 40bp 后年化超额的 95% 下限大于 0"
	case st.Excess > 0:
		v = "点估计为正、不显著：测试段扣 40bp 后年化超额大于 0，但 95% 区间包含 0"
	}
	if !sel.ValidOK {
		v += "；验证段未通过"
	}
	return v
}
