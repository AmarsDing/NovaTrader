// Package calib 把模型给的 0–100 分换成有样本依据的胜率：保序回归与 Platt 两种校准，
// 按时间切分做样本外检验，给出可靠性曲线。
//
// 口径：
//   - 分数本身不是概率。校准前「80 分」没有任何胜率含义。
//   - 样本不足、样本外没有比「一律报基准胜率」更准、或分数落在没见过的区间时，不输出概率。
//   - 同一天的股票同涨同跌，不能当独立样本：显著性按交易日重抽样，区间按有效样本数收宽。
//
// 纯函数，无存储依赖。
package calib

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
)

// Sample 是一次打分与之后的结果。Day 用于按时间切分和按日聚类，须能按字典序比较（2006-01-02）。
type Sample struct {
	Score float64
	Win   bool
	Ret   float64 // 扣成本后的收益，只用于报告
	Day   string
}

const (
	StatusInsufficient = "insufficient" // 样本不足
	StatusNoSkill      = "no_skill"     // 样本够，但样本外没有区分度
	StatusOK           = "ok"

	MethodPlatt    = "platt"
	MethodIsotonic = "isotonic"
)

type Params struct {
	MinSamples   int     // 总样本下限
	MinDays      int     // 不同交易日下限
	MinClass     int     // 赢、输各自的下限
	IsotonicFrom int     // 训练样本达到此数才考虑保序回归，样本少时阶梯函数会过拟合
	TestFrac     float64 // 末尾留作样本外的交易日占比
	EmbargoDays  int     // 训练与检验之间空出的交易日数，不小于标签跨度
	Bins         int
	Bootstrap    int
	Confidence   float64 // 样本外优于基准的单侧置信度
}

func DefaultParams() Params {
	return Params{MinSamples: 200, MinDays: 40, MinClass: 40, IsotonicFrom: 1000, TestFrac: 0.3, EmbargoDays: 2, Bins: 10, Bootstrap: 1000, Confidence: 0.95}
}

// Knot 是保序回归的一个台阶：分数在 [Lo, Hi] 内的胜率为 P。
type Knot struct {
	Lo float64 `json:"lo"`
	Hi float64 `json:"hi"`
	P  float64 `json:"p"`
	N  int     `json:"n"`
}

// Model 是拟合好的校准映射。
type Model struct {
	Method string  `json:"method"`
	A      float64 `json:"a,omitempty"` // Platt：P = 1/(1+exp(A·x+B))，x = 分数/100；A<0 表示分越高胜率越高
	B      float64 `json:"b,omitempty"`
	Knots  []Knot  `json:"knots,omitempty"`
}

// Prob 返回分数对应的胜率。保序回归在台阶之间线性插值。
func (m Model) Prob(score float64) float64 {
	if m.Method == MethodPlatt {
		return sigmoid(m.A*score/100 + m.B)
	}
	k := m.Knots
	if len(k) == 0 {
		return math.NaN()
	}
	if score <= k[0].Hi {
		return k[0].P
	}
	for i := 1; i < len(k); i++ {
		if score < k[i].Lo {
			span := k[i].Lo - k[i-1].Hi
			if span <= 0 {
				return k[i].P
			}
			return k[i-1].P + (k[i].P-k[i-1].P)*(score-k[i-1].Hi)/span
		}
		if score <= k[i].Hi {
			return k[i].P
		}
	}
	return k[len(k)-1].P
}

func sigmoid(f float64) float64 {
	if f >= 0 {
		e := math.Exp(-f)
		return e / (1 + e)
	}
	return 1 / (1 + math.Exp(f))
}

// FitIsotonic 用 PAV（相邻违序合并）拟合单调不减的胜率曲线。同分样本先合并。
func FitIsotonic(s []Sample) Model {
	xs := sortedByScore(s)
	type block struct {
		lo, hi, sum float64
		n           int
	}
	var st []block
	for i := 0; i < len(xs); {
		b := block{lo: xs[i].Score, hi: xs[i].Score}
		for ; i < len(xs) && xs[i].Score == b.lo; i++ {
			b.n++
			b.sum += win(xs[i])
		}
		st = append(st, b)
		for len(st) > 1 {
			p, q := st[len(st)-2], st[len(st)-1]
			if p.sum/float64(p.n) < q.sum/float64(q.n) {
				break
			}
			st = append(st[:len(st)-2], block{lo: p.lo, hi: q.hi, sum: p.sum + q.sum, n: p.n + q.n})
		}
	}
	m := Model{Method: MethodIsotonic, Knots: make([]Knot, len(st))}
	for i, b := range st {
		// 端点台阶常是全赢或全输的几个样本，加一次成功一次失败的平滑，避免报出 0% 和 100%。
		m.Knots[i] = Knot{Lo: b.lo, Hi: b.hi, P: (b.sum + 1) / float64(b.n+2), N: b.n}
	}
	// 平滑后可能出现轻微违序，再压一遍。
	for i := 1; i < len(m.Knots); i++ {
		if m.Knots[i].P < m.Knots[i-1].P {
			m.Knots[i].P = m.Knots[i-1].P
		}
	}
	return m
}

// FitPlatt 用带目标平滑的牛顿法拟合 P = 1/(1+exp(A·x+B))（Lin、Lin、Weng 2007 对 Platt 缩放的数值修正）。
func FitPlatt(s []Sample) Model {
	var pos, neg float64
	for _, x := range s {
		if x.Win {
			pos++
		} else {
			neg++
		}
	}
	hi, lo := (pos+1)/(pos+2), 1/(neg+2)
	target := func(x Sample) float64 {
		if x.Win {
			return hi
		}
		return lo
	}
	loss := func(a, b float64) float64 {
		var f float64
		for _, x := range s {
			v, t := a*x.Score/100+b, target(x)
			if v >= 0 {
				f += t*v + math.Log1p(math.Exp(-v))
			} else {
				f += (t-1)*v + math.Log1p(math.Exp(v))
			}
		}
		return f
	}
	a, b := 0.0, math.Log((neg+1)/(pos+1))
	cur := loss(a, b)
	const ridge, minStep, eps = 1e-12, 1e-10, 1e-6
	for iter := 0; iter < 100; iter++ {
		h11, h22, h21, g1, g2 := ridge, ridge, 0.0, 0.0, 0.0
		for _, x := range s {
			v := x.Score / 100
			p := sigmoid(a*v + b)
			d2 := p * (1 - p)
			d1 := target(x) - p
			h11 += v * v * d2
			h22 += d2
			h21 += v * d2
			g1 += v * d1
			g2 += d1
		}
		if math.Abs(g1) < eps && math.Abs(g2) < eps {
			break
		}
		det := h11*h22 - h21*h21
		if det <= 0 {
			break
		}
		da, db := -(h22*g1-h21*g2)/det, -(-h21*g1+h11*g2)/det
		gd := g1*da + g2*db
		step := 1.0
		for ; step >= minStep; step /= 2 {
			if next := loss(a+step*da, b+step*db); next < cur+1e-4*step*gd {
				a, b, cur = a+step*da, b+step*db, next
				break
			}
		}
		if step < minStep {
			break
		}
	}
	return Model{Method: MethodPlatt, A: a, B: b}
}

// Bin 是可靠性曲线上的一格：预测胜率均值与实际胜率。Lo/Hi 是分数范围，CILow/CIHigh 是实际胜率的 95% 区间。
type Bin struct {
	Lo      float64 `json:"lo"`
	Hi      float64 `json:"hi"`
	N       int     `json:"n"`
	Pred    float64 `json:"pred"`
	WinRate float64 `json:"win_rate"`
	CILow   float64 `json:"ci_low"`
	CIHigh  float64 `json:"ci_high"`
	AvgRet  float64 `json:"avg_ret"`
}

// Reliability 按分数等频分箱，同分不拆到两箱。deff 是设计效应（≥1），用来把有效样本数折小。
func Reliability(s []Sample, m Model, bins int, deff float64) []Bin {
	if len(s) == 0 || bins <= 0 {
		return nil
	}
	if deff < 1 || math.IsNaN(deff) {
		deff = 1
	}
	xs := sortedByScore(s)
	size := int(math.Ceil(float64(len(xs)) / float64(bins)))
	var out []Bin
	for i := 0; i < len(xs); {
		j := min(i+size, len(xs))
		for j < len(xs) && xs[j].Score == xs[j-1].Score {
			j++
		}
		if rest := len(xs) - j; rest > 0 && rest < size/2 {
			j = len(xs)
		}
		b := Bin{Lo: xs[i].Score, Hi: xs[j-1].Score, N: j - i}
		var wins float64
		for _, x := range xs[i:j] {
			wins += win(x)
			b.Pred += m.Prob(x.Score)
			b.AvgRet += x.Ret
		}
		n := float64(b.N)
		b.Pred, b.WinRate, b.AvgRet = b.Pred/n, wins/n, b.AvgRet/n
		b.CILow, b.CIHigh = Wilson(b.WinRate, n/deff)
		out = append(out, b)
		i = j
	}
	return out
}

// Wilson 返回比例 p 在有效样本 n 下的 95% 区间。
func Wilson(p, n float64) (lo, hi float64) {
	if n <= 0 {
		return 0, 1
	}
	const z = 1.959964
	d := 1 + z*z/n
	c := p + z*z/(2*n)
	h := z * math.Sqrt(p*(1-p)/n+z*z/(4*n*n))
	return math.Max(0, (c-h)/d), math.Min(1, (c+h)/d)
}

// Report 是一次校准的完整结论。指标全部来自末尾留出的样本外区间。
type Report struct {
	Status    string  `json:"status"`
	Reason    string  `json:"reason"`
	N         int     `json:"n"`
	Days      int     `json:"days"`
	Wins      int     `json:"wins"`
	BaseRate  float64 `json:"base_rate"`
	AvgRet    float64 `json:"avg_ret"`
	From      string  `json:"from,omitempty"`
	To        string  `json:"to,omitempty"`
	TestFrom  string  `json:"test_from,omitempty"`
	TestN     int     `json:"test_n,omitempty"`
	Method    string  `json:"method,omitempty"`
	Brier     float64 `json:"brier,omitempty"`
	BrierBase float64 `json:"brier_base,omitempty"`
	Skill     float64 `json:"skill,omitempty"`     // 1 − Brier/BrierBase
	SkillLow  float64 `json:"skill_low,omitempty"` // 按日重抽样的单侧下界
	LogLoss   float64 `json:"log_loss,omitempty"`
	ECE       float64 `json:"ece,omitempty"`
	Deff      float64 `json:"deff,omitempty"`
	Bins      []Bin   `json:"bins,omitempty"` // 样本外可靠性曲线

	model   *Model
	all     []Bin
	deffAll float64
	lo, hi  float64
}

// Estimate 是单个分数的胜率估计。
type Estimate struct {
	Prob   float64 `json:"prob"`
	Low    float64 `json:"low"`
	High   float64 `json:"high"`
	N      int     `json:"n"` // 同一分数段的历史样本数
	AvgRet float64 `json:"avg_ret"`
}

// Estimate 返回分数对应的胜率。报告状态不是 ok、或分数超出样本范围时 ok=false，调用方不得自行编数。
func (r Report) Estimate(score float64) (Estimate, bool) {
	if r.Status != StatusOK || r.model == nil || math.IsNaN(score) || score < r.lo || score > r.hi || len(r.all) == 0 {
		return Estimate{}, false
	}
	b := r.all[len(r.all)-1]
	for _, x := range r.all {
		if score <= x.Hi {
			b = x
			break
		}
	}
	p := r.model.Prob(score)
	lo, hi := Wilson(p, float64(b.N)/math.Max(1, r.deffAll))
	return Estimate{Prob: p, Low: lo, High: hi, N: b.N, AvgRet: b.AvgRet}, true
}

// Evaluate 按时间切分训练与检验，选方法、验区分度，再用全部样本重拟合供查询。
func Evaluate(in []Sample, p Params) Report {
	s := make([]Sample, 0, len(in))
	for _, x := range in {
		if !math.IsNaN(x.Score) && !math.IsInf(x.Score, 0) && x.Day != "" {
			s = append(s, x)
		}
	}
	sort.SliceStable(s, func(i, j int) bool { return s[i].Day < s[j].Day })
	days := distinctDays(s)
	r := Report{Status: StatusInsufficient, N: len(s), Days: len(days)}
	for _, x := range s {
		if x.Win {
			r.Wins++
		}
		r.AvgRet += x.Ret
	}
	if r.N > 0 {
		r.BaseRate = float64(r.Wins) / float64(r.N)
		r.AvgRet /= float64(r.N)
		r.From, r.To = days[0], days[len(days)-1]
	}
	if r.N < p.MinSamples || r.Days < p.MinDays {
		r.Reason = fmt.Sprintf("样本不足：已有 %d/%d 个到期样本、%d/%d 个交易日，暂不给出胜率", r.N, p.MinSamples, r.Days, p.MinDays)
		return r
	}
	if r.Wins < p.MinClass || r.N-r.Wins < p.MinClass {
		r.Reason = fmt.Sprintf("样本不足：盈利 %d 个、亏损 %d 个，各需至少 %d 个", r.Wins, r.N-r.Wins, p.MinClass)
		return r
	}

	cut := len(days) - int(math.Round(float64(len(days))*p.TestFrac))
	train, test := splitByDay(s, days, cut, p.EmbargoDays)
	if len(train) < p.MinSamples/2 || len(test) < p.MinSamples/5 {
		r.Reason = fmt.Sprintf("样本不足：切分后训练 %d 个、检验 %d 个", len(train), len(test))
		return r
	}
	method := chooseMethod(train, p)
	m := fit(method, train)
	r.Method, r.TestFrom, r.TestN = method, test[0].Day, len(test)
	base := rate(train)

	var lossDiff []dayLoss
	idx := map[string]int{}
	for _, x := range test {
		q, y := m.Prob(x.Score), win(x)
		r.Brier += (q - y) * (q - y)
		r.BrierBase += (base - y) * (base - y)
		r.LogLoss += logLoss(q, y)
		i, ok := idx[x.Day]
		if !ok {
			i = len(lossDiff)
			idx[x.Day] = i
			lossDiff = append(lossDiff, dayLoss{})
		}
		lossDiff[i].model += (q - y) * (q - y)
		lossDiff[i].base += (base - y) * (base - y)
	}
	n := float64(len(test))
	r.Brier, r.BrierBase, r.LogLoss = r.Brier/n, r.BrierBase/n, r.LogLoss/n
	if r.BrierBase > 0 {
		r.Skill = 1 - r.Brier/r.BrierBase
	}
	r.SkillLow = bootstrapSkill(lossDiff, p)
	r.Deff = designEffect(test, m)
	r.Bins = Reliability(test, m, p.Bins, r.Deff)
	for _, b := range r.Bins {
		r.ECE += float64(b.N) / n * math.Abs(b.Pred-b.WinRate)
	}

	switch {
	case m.Method == MethodPlatt && m.A >= 0:
		r.Status, r.Reason = StatusNoSkill, "分数越高胜率没有越高，分数没有区分度，不给出胜率"
		return r
	case r.SkillLow <= 0:
		r.Status = StatusNoSkill
		r.Reason = fmt.Sprintf("样本外没有显著优于一律报基准胜率 %.1f%%（提升 %.2f%%，下界 %.2f%%），不给出胜率", base*100, r.Skill*100, r.SkillLow*100)
		return r
	}
	full := fit(method, s)
	r.model, r.lo, r.hi = &full, s[0].Score, s[0].Score
	for _, x := range s {
		r.lo, r.hi = math.Min(r.lo, x.Score), math.Max(r.hi, x.Score)
	}
	r.deffAll = designEffect(s, full)
	r.all = Reliability(s, full, p.Bins, r.deffAll)
	r.Status = StatusOK
	r.Reason = fmt.Sprintf("%d 个到期样本、%d 个交易日；%s 起为样本外检验，Brier %.4f，基准 %.4f", r.N, r.Days, r.TestFrom, r.Brier, r.BrierBase)
	return r
}

func chooseMethod(train []Sample, p Params) string {
	if len(train) < p.IsotonicFrom {
		return MethodPlatt
	}
	days := distinctDays(train)
	cut := len(days) - int(math.Round(float64(len(days))*p.TestFrac))
	a, b := splitByDay(train, days, cut, p.EmbargoDays)
	if len(a) == 0 || len(b) == 0 {
		return MethodPlatt
	}
	best, bestLoss := MethodPlatt, math.Inf(1)
	for _, name := range []string{MethodPlatt, MethodIsotonic} {
		m := fit(name, a)
		var l float64
		for _, x := range b {
			l += logLoss(m.Prob(x.Score), win(x))
		}
		if l < bestLoss {
			best, bestLoss = name, l
		}
	}
	return best
}

func fit(method string, s []Sample) Model {
	if method == MethodIsotonic {
		return FitIsotonic(s)
	}
	return FitPlatt(s)
}

// splitByDay 前 cut 个交易日里去掉末尾 embargo 天作训练，其余作检验：标签跨日，紧挨着切会互相看见。
func splitByDay(s []Sample, days []string, cut, embargo int) (train, test []Sample) {
	if cut <= 0 || cut >= len(days) {
		return nil, nil
	}
	trainEnd := days[max(0, cut-embargo)]
	testFrom := days[cut]
	for _, x := range s {
		switch {
		case x.Day < trainEnd:
			train = append(train, x)
		case x.Day >= testFrom:
			test = append(test, x)
		}
	}
	return train, test
}

type dayLoss struct{ model, base float64 }

// bootstrapSkill 按交易日有放回重抽样，返回技巧分的单侧下界。随机种子固定，同样的样本结论不变。
func bootstrapSkill(days []dayLoss, p Params) float64 {
	if len(days) == 0 || p.Bootstrap <= 0 {
		return math.Inf(-1)
	}
	r := rand.New(rand.NewSource(20260101))
	out := make([]float64, p.Bootstrap)
	for b := range out {
		var m, z float64
		for range days {
			d := days[r.Intn(len(days))]
			m += d.model
			z += d.base
		}
		if z > 0 {
			out[b] = 1 - m/z
		}
	}
	sort.Float64s(out)
	return out[int(float64(len(out))*(1-p.Confidence))]
}

// designEffect 估计同日样本相关带来的方差膨胀：按日残差和的平方 ÷ 残差平方和，至少为 1。
func designEffect(s []Sample, m Model) float64 {
	sum := map[string]float64{}
	var sq float64
	for _, x := range s {
		e := win(x) - m.Prob(x.Score)
		sum[x.Day] += e
		sq += e * e
	}
	if sq == 0 {
		return 1
	}
	var c float64
	for _, v := range sum {
		c += v * v
	}
	return math.Max(1, c/sq)
}

func logLoss(p, y float64) float64 {
	p = math.Min(1-1e-9, math.Max(1e-9, p))
	return -(y*math.Log(p) + (1-y)*math.Log(1-p))
}

func win(x Sample) float64 {
	if x.Win {
		return 1
	}
	return 0
}

func rate(s []Sample) float64 {
	var w float64
	for _, x := range s {
		w += win(x)
	}
	return w / float64(len(s))
}

func sortedByScore(s []Sample) []Sample {
	xs := append([]Sample(nil), s...)
	sort.SliceStable(xs, func(i, j int) bool { return xs[i].Score < xs[j].Score })
	return xs
}

// distinctDays 要求 s 已按 Day 升序。
func distinctDays(s []Sample) []string {
	var out []string
	for _, x := range s {
		if len(out) == 0 || out[len(out)-1] != x.Day {
			out = append(out, x.Day)
		}
	}
	return out
}
