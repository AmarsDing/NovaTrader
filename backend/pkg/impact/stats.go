package impact

import (
	"math"
	"sort"
)

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

func sign(v float64) float64 {
	switch {
	case v > 0:
		return 1
	case v < 0:
		return -1
	}
	return 0
}

func ptr(v float64) *float64 { return &v }

// Median 返回中位数；空切片返回 NaN。
func Median(x []float64) float64 { return Quantile(x, 0.5) }

// Quantile 返回线性插值分位数；空切片返回 NaN。
func Quantile(x []float64, q float64) float64 {
	if len(x) == 0 {
		return math.NaN()
	}
	s := append([]float64(nil), x...)
	sort.Float64s(s)
	pos := clamp(q, 0, 1) * float64(len(s)-1)
	lo := int(pos)
	if lo+1 >= len(s) {
		return s[len(s)-1]
	}
	return s[lo] + (pos-float64(lo))*(s[lo+1]-s[lo])
}

// tCDF 是自由度 df 的 t 分布函数。df ≥ 1e5 时按正态处理。
func tCDF(t, df float64) float64 {
	if df >= 1e5 {
		return 0.5 * math.Erfc(-t/math.Sqrt2)
	}
	if df < 1 {
		df = 1
	}
	tail := 0.5 * incBeta(df/(df+t*t), df/2, 0.5)
	if t > 0 {
		return 1 - tail
	}
	return tail
}

// tQuantile 是 t 分布分位数，二分求解。
func tQuantile(p, df float64) float64 {
	if p <= 0 {
		return math.Inf(-1)
	}
	if p >= 1 {
		return math.Inf(1)
	}
	lo, hi := -1.0, 1.0
	for tCDF(lo, df) > p {
		lo *= 2
	}
	for tCDF(hi, df) < p {
		hi *= 2
	}
	for i := 0; i < 80; i++ {
		mid := (lo + hi) / 2
		if tCDF(mid, df) < p {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}

// incBeta 是正则化不完全贝塔函数 I_x(a, b)，用连分式（Lentz）计算。
func incBeta(x, a, b float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	if x > (a+1)/(a+b+2) {
		return 1 - incBeta(1-x, b, a)
	}
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	front := math.Exp(lab-la-lb+a*math.Log(x)+b*math.Log(1-x)) / a
	const tiny = 1e-300
	f, c, d := 1.0, 1.0, 0.0
	for i := 0; i <= 400; i++ {
		m := float64(i / 2)
		var num float64
		switch {
		case i == 0:
			num = 1
		case i%2 == 0:
			num = m * (b - m) * x / ((a + 2*m - 1) * (a + 2*m))
		default:
			num = -(a + m) * (a + b + m) * x / ((a + 2*m) * (a + 2*m + 1))
		}
		d = 1 + num*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		d = 1 / d
		c = 1 + num/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		f *= c * d
		if math.Abs(1-c*d) < 1e-12 {
			break
		}
	}
	return front * (f - 1)
}

// ols 做最小二乘，x 每行一条观测（不含截距，intercept 为真时自动加在最前）。
// 返回系数和残差标准差；矩阵奇异或观测不够时 ok 为假。
func ols(x [][]float64, y []float64, intercept bool) (coef []float64, resid float64, ok bool) {
	n := len(y)
	if n == 0 || len(x) != n {
		return nil, 0, false
	}
	k := len(x[0])
	off := 0
	if intercept {
		off = 1
	}
	p := k + off
	if n <= p {
		return nil, 0, false
	}
	a := make([][]float64, p)
	for i := range a {
		a[i] = make([]float64, p+1)
	}
	row := make([]float64, p)
	for i := 0; i < n; i++ {
		if intercept {
			row[0] = 1
		}
		copy(row[off:], x[i])
		for r := 0; r < p; r++ {
			for c := 0; c < p; c++ {
				a[r][c] += row[r] * row[c]
			}
			a[r][p] += row[r] * y[i]
		}
	}
	for c := 0; c < p; c++ {
		piv := c
		for r := c + 1; r < p; r++ {
			if math.Abs(a[r][c]) > math.Abs(a[piv][c]) {
				piv = r
			}
		}
		if math.Abs(a[piv][c]) < 1e-14 {
			return nil, 0, false
		}
		a[c], a[piv] = a[piv], a[c]
		for r := 0; r < p; r++ {
			if r == c {
				continue
			}
			f := a[r][c] / a[c][c]
			for j := c; j <= p; j++ {
				a[r][j] -= f * a[c][j]
			}
		}
	}
	coef = make([]float64, p)
	for i := range coef {
		coef[i] = a[i][p] / a[i][i]
	}
	sse := 0.0
	for i := 0; i < n; i++ {
		e := y[i]
		if intercept {
			e -= coef[0]
		}
		for j, v := range x[i] {
			e -= coef[off+j] * v
		}
		sse += e * e
	}
	return coef, math.Sqrt(sse / float64(n-p)), true
}
