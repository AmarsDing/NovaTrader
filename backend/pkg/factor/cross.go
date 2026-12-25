package factor

import (
	"math"
	"sort"
)

// ranks 是平均秩（从 1 起），NaN 不参与；返回有效个数。
func ranks(x []float64) ([]float64, int) {
	idx := make([]int, 0, len(x))
	for i, v := range x {
		if ok(v) {
			idx = append(idx, i)
		}
	}
	sort.Slice(idx, func(i, j int) bool { return x[idx[i]] < x[idx[j]] })
	out := nans(len(x))
	for i := 0; i < len(idx); {
		j := i + 1
		for j < len(idx) && x[idx[j]] == x[idx[i]] {
			j++
		}
		for k := i; k < j; k++ {
			out[idx[k]] = float64(i+1+j) / 2
		}
		i = j
	}
	return out, len(idx)
}

// RankZ 把一个截面转成秩再标准化（均值 0、标准差 1）。用秩是为了不受极值影响。
// 有效值不足 2 个或全部相同时整列缺失。
func RankZ(x []float64) []float64 {
	r, n := ranks(x)
	if n < 2 {
		return nans(len(x))
	}
	m, s := 0.0, 0.0
	for _, v := range r {
		if ok(v) {
			m += v
		}
	}
	m /= float64(n)
	for _, v := range r {
		if ok(v) {
			s += (v - m) * (v - m)
		}
	}
	if s <= 0 {
		return nans(len(x))
	}
	s = math.Sqrt(s / float64(n-1))
	for i := range r {
		r[i] = (r[i] - m) / s
	}
	return r
}

// MinCross 是一个截面至少要有的股票数，再少秩相关和回归都不稳。
const MinCross = 50

// Neutralize 返回 y 对分组哑变量和连续变量 xs 的截面回归残差。group 和 xs 都可为空。
// y 或任一自变量缺失、分组为空的股票输出缺失；有效股票少于 MinCross 时整列缺失。
func Neutralize(y []float64, group []string, xs ...[]float64) []float64 {
	out := nans(len(y))
	idx := make([]int, 0, len(y))
next:
	for i, v := range y {
		if !ok(v) || (group != nil && group[i] == "") {
			continue
		}
		for _, x := range xs {
			if !ok(x[i]) {
				continue next
			}
		}
		idx = append(idx, i)
	}
	if len(idx) < MinCross {
		return out
	}
	// 先在组内去均值，再对连续变量回归，等价于带全部哑变量的 OLS（FWL 定理）。
	within := func(x []float64) []float64 {
		sum, cnt := map[string]float64{}, map[string]float64{}
		key := func(i int) string {
			if group == nil {
				return ""
			}
			return group[i]
		}
		for _, i := range idx {
			sum[key(i)] += x[i]
			cnt[key(i)]++
		}
		r := make([]float64, len(idx))
		for k, i := range idx {
			r[k] = x[i] - sum[key(i)]/cnt[key(i)]
		}
		return r
	}
	e := within(y)
	// 自变量之间逐个正交化，共线的自动跳过。
	var basis [][]float64
	for _, x := range xs {
		c := within(x)
		scale := dot(c, c)
		for _, b := range basis {
			project(c, b)
		}
		if dot(c, c) > 1e-12*(scale+1e-300) {
			basis = append(basis, c)
		}
	}
	for _, b := range basis {
		project(e, b)
	}
	for k, i := range idx {
		out[i] = e[k]
	}
	return out
}

func dot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

// project 从 a 中去掉沿 b 的分量。
func project(a, b []float64) {
	k := dot(a, b) / dot(b, b)
	for i := range a {
		a[i] -= k * b[i]
	}
}

// column 取某天的截面，mask 非空时只保留可选股票。
func (m Matrix) column(t int, mask [][]bool) []float64 {
	out := make([]float64, len(m))
	for n := range m {
		out[n] = m[n][t]
		if mask != nil && !mask[n][t] {
			out[n] = math.NaN()
		}
	}
	return out
}
