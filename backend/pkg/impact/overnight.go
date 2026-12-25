package impact

import (
	"math"
	"sort"
)

// 外围隔夜的滚动本地估计：用最近 500 个交易日「外盘涨跌 → 沪深 300 某一段收益」做岭回归，
// 每 20 日重估一次并只用当时之前的数据预测，区间直接取这些样本外误差的分位数。

// OvernightRow 是一个 A 股交易日：X 为上次收盘之后各外盘资产的新涨跌（小数），NaN 表示这段时间没有新收盘。
type OvernightRow struct {
	Date string
	X    []float64
	Y    float64 // 沪深 300 对应时段的收益，小数
}

// OvernightModel 是拟合结果。资产之间高度相关，单个系数没有独立含义，只看合计预测。
type OvernightModel struct {
	Assets  []string  `json:"assets"`
	Beta    []float64 `json:"beta"`
	Center  float64   `json:"center"`
	N       int       `json:"n"`      // 参与拟合的交易日
	NOOS    int       `json:"n_oos"`  // 样本外预测的天数
	R2OOS   float64   `json:"r2_oos"` // 样本外 R²，相对「永远猜历史平均」；≤0 表示没有预测力
	HitRate float64   `json:"hit_rate"`
	Grade   Grade     `json:"grade"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	mean    []float64
	errs    []float64 // 升序的样本外误差（实际 − 预测）
}

const (
	overnightWindow = 500
	overnightRefit  = 20
	// 少于 60 个样本时样本外误差的分位数不可靠，只标先验。
	OvernightMinDays = 60
	overnightMinFit  = 40
	overnightRidge   = 0.05
)

// FitOvernight 拟合模型。样本不足时返回 Grade D，此时不能给幅度。
func FitOvernight(rows []OvernightRow, assets []string) OvernightModel {
	m := OvernightModel{Assets: append([]string(nil), assets...), Grade: GradeD}
	clean := make([]OvernightRow, 0, len(rows))
	for _, r := range rows {
		if len(r.X) != len(assets) || !finite(r.Y) || !allFinite(r.X) {
			continue
		}
		clean = append(clean, r)
	}
	sort.SliceStable(clean, func(i, j int) bool { return clean[i].Date < clean[j].Date })
	m.N = min(len(clean), overnightWindow)
	if m.N > 0 {
		m.From, m.To = clean[len(clean)-m.N].Date, clean[len(clean)-1].Date
	}
	if len(assets) == 0 || len(clean) < OvernightMinDays {
		return m
	}
	var sse, sst float64
	hits, dirs := 0, 0
	for start := overnightMinFit; start < len(clean); start += overnightRefit {
		mean, beta, center, ok := ridge(clean[max(0, start-overnightWindow):start])
		if !ok {
			continue
		}
		for _, r := range clean[start:min(start+overnightRefit, len(clean))] {
			p := center
			for j, x := range r.X {
				p += beta[j] * (x - mean[j])
			}
			e := r.Y - p
			m.errs = append(m.errs, e)
			sse += e * e
			sst += (r.Y - center) * (r.Y - center)
			if p != 0 && r.Y != 0 {
				dirs++
				if p*r.Y > 0 {
					hits++
				}
			}
		}
	}
	var ok bool
	m.mean, m.Beta, m.Center, ok = ridge(clean[len(clean)-m.N:])
	m.NOOS = len(m.errs)
	if !ok || m.NOOS < 20 {
		m.Beta = nil
		return m
	}
	sort.Float64s(m.errs)
	if sst > 0 {
		m.R2OOS = 1 - sse/sst
	}
	if dirs > 0 {
		m.HitRate = float64(hits) / float64(dirs)
	}
	switch {
	case m.N >= 250 && m.R2OOS > 0.02:
		m.Grade = GradeA
	case m.N >= 120 && m.R2OOS > 0:
		m.Grade = GradeB
	default:
		m.Grade = GradeC
	}
	return m
}

// Predict 给出当日的点预测、80% 区间（bp）与上涨概率。模型不可用或输入不全时 ok 为 false，不拿 0 顶替。
func (m OvernightModel) Predict(x []float64) (est Estimate, ok bool) {
	if m.Grade == GradeD || len(m.Beta) == 0 || len(x) != len(m.Beta) || !allFinite(x) || len(m.errs) == 0 {
		return Estimate{}, false
	}
	p := m.Center
	for j, v := range x {
		p += m.Beta[j] * (v - m.mean[j])
	}
	up := 0
	ss := 0.0
	for _, e := range m.errs {
		if p+e > 0 {
			up++
		}
		ss += e * e
	}
	n := float64(len(m.errs))
	lo, hi := Quantile(m.errs, 0.1), Quantile(m.errs, 0.9)
	est.MeanBP = round1(p * 1e4)
	est.PredLo80, est.PredHi80 = round1((p+math.Min(lo, 0))*1e4), round1((p+math.Max(hi, 0))*1e4)
	est.Lo80, est.Hi80 = est.PredLo80, est.PredHi80
	est.SEBP = round1(math.Sqrt(ss/n) * 1e4)
	est.ProbPositive = (float64(up) + 1) / (n + 2)
	est.Parts = []Part{}
	return est, true
}

// ridge 在标准化后的自变量上做岭回归，返回原单位的系数。常数资产（标准差为 0）系数记 0。
func ridge(rows []OvernightRow) (mean, beta []float64, center float64, ok bool) {
	n := len(rows)
	if n < 2 {
		return nil, nil, 0, false
	}
	k := len(rows[0].X)
	mean = make([]float64, k)
	sd := make([]float64, k)
	for _, r := range rows {
		center += r.Y / float64(n)
		for j, v := range r.X {
			mean[j] += v / float64(n)
		}
	}
	for _, r := range rows {
		for j, v := range r.X {
			sd[j] += (v - mean[j]) * (v - mean[j]) / float64(n)
		}
	}
	x, y := make([][]float64, 0, n+k), make([]float64, 0, n+k)
	for _, r := range rows {
		z := make([]float64, k)
		for j, v := range r.X {
			if sd[j] > 1e-16 {
				z[j] = (v - mean[j]) / math.Sqrt(sd[j])
			}
		}
		x, y = append(x, z), append(y, r.Y-center)
	}
	// 岭惩罚写成附加样本，复用普通最小二乘。
	for j := 0; j < k; j++ {
		z := make([]float64, k)
		z[j] = math.Sqrt(overnightRidge * float64(n))
		x, y = append(x, z), append(y, 0)
	}
	c, _, ok := ols(x, y, false)
	if !ok {
		return nil, nil, 0, false
	}
	beta = make([]float64, k)
	for j := range beta {
		if sd[j] > 1e-16 {
			beta[j] = c[j] / math.Sqrt(sd[j])
		}
	}
	return mean, beta, center, true
}

func allFinite(x []float64) bool {
	for _, v := range x {
		if !finite(v) {
			return false
		}
	}
	return true
}
