package factor

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"path"
	"sort"
)

// 影子评分：每天收盘后按已评测的方案给全市场打分并冻结，到期用可成交收益结算，积累真正的样本外证据。
// 口径与 cmd/factoreval 的方案一致，改动任何一项都等于换了方案，历史成绩不能再接着算。
const (
	ShadowHold    = 5  // 次日开盘买，第 6 个交易日开盘卖
	ShadowRoll    = 10 // 卖不出最多顺延的天数
	ShadowBuckets = 10
	// ShadowMinDays 是给出任何判断之前至少要有的已结算交易日数。
	ShadowMinDays = 60
	// shadowLag 是 t 值的自相关修正阶数，与历史评测一致。
	shadowLag = 2 * ShadowHold
)

// ShadowUniverse 是评测方案用的选股池规则。
func ShadowUniverse() UniverseRule { return UniverseRule{MinBars: 60, MinAmount: 5e7, MinPrice: 2} }

// WeightHash 是权重表文件内容的 SHA-256。
func WeightHash(id string) (string, error) {
	b, err := weightFiles.ReadFile(path.Join("weights", id+".json"))
	if err != nil {
		return "", fmt.Errorf("factor: weight table %q: %w", id, err)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

// ShadowRow 是一只股票某日的影子分。
type ShadowRow struct {
	Symbol string
	Score  float64
	Pct    float64 // 0 最低，1 最高
	Bucket int     // 1..ShadowBuckets，1 为最低一档
	// Contrib 是各因子对 Score 的贡献，相加等于 Score；缺失的因子不在其中。
	Contrib map[string]float64
}

// ShadowDay 是面板最后一天的打分结果，按代码排序。
type ShadowDay struct {
	Universe int
	Rows     []ShadowRow
	Notes    []string
}

// ShadowScore 用面板最后一天的截面打分。group 与 size 都给出时先做分组和规模中性化，
// 两者缺失的股票没有分；都为 nil 时与历史评测同口径。
func ShadowScore(p *Panel, table *WeightTable, group []string, size []float64) (*ShadowDay, error) {
	w := table.Map()
	var keys []string
	for _, f := range table.Factors {
		if f.Weight > 0 {
			keys = append(keys, f.Key)
		}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("factor: weight table %s has no weighted factor", table.Name)
	}
	v, err := Compute(p, keys)
	if err != nil {
		return nil, err
	}
	N, last := len(p.Symbols), len(p.Days)-1
	if group != nil && len(group) != N || size != nil && len(size) != N {
		return nil, errShape
	}
	in, _ := Universe(p, ShadowUniverse())
	one := func(get func(n int) float64) Matrix {
		m := NewMatrix(N, 1)
		for n := range m {
			m[n][0] = get(n)
		}
		return m
	}
	out := &ShadowDay{}
	mask := make([][]bool, N)
	for n := range mask {
		mask[n] = []bool{in[n][last]}
		if in[n][last] {
			out.Universe++
		}
	}
	var xs []Matrix
	if size != nil {
		xs = append(xs, one(func(n int) float64 { return size[n] }))
	}
	z := map[string]Matrix{}
	for _, k := range keys {
		m := v.M[k]
		if m == nil {
			return nil, fmt.Errorf("factor: %s: %s", k, v.Missing[k])
		}
		z[k] = Standardize(one(func(n int) float64 { return m[n][last] }), mask, group, xs...)
		if why := v.Proxy[k]; why != "" {
			d, _ := Lookup(k)
			out.Notes = append(out.Notes, d.Label+"："+why)
		}
	}
	score := Composite(z, keys, Fixed(w))
	for n, s := range p.Symbols {
		if !ok(score[n][0]) {
			continue
		}
		den := 0.0
		for _, k := range keys {
			if ok(z[k][n][0]) {
				den += w[k]
			}
		}
		r := ShadowRow{Symbol: s, Score: score[n][0], Contrib: map[string]float64{}}
		for _, k := range keys {
			if x := z[k][n][0]; ok(x) {
				r.Contrib[k] = w[k] * x / den
			}
		}
		out.Rows = append(out.Rows, r)
	}
	if len(out.Rows) < MinCross {
		return nil, fmt.Errorf("factor: 只有 %d 只股票有分，少于 %d，不打分", len(out.Rows), MinCross)
	}
	rankShadow(out.Rows)
	return out, nil
}

// rankShadow 填位置和档位。同分按代码排序，结果与输入顺序无关。
func rankShadow(rows []ShadowRow) {
	idx := make([]int, len(rows))
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(a, b int) bool {
		x, y := rows[idx[a]], rows[idx[b]]
		if x.Score != y.Score {
			return x.Score < y.Score
		}
		return x.Symbol < y.Symbol
	})
	for r, i := range idx {
		rows[i].Pct = float64(r) / float64(len(rows)-1)
		rows[i].Bucket = r*ShadowBuckets/len(rows) + 1
	}
	sort.Slice(rows, func(a, b int) bool { return rows[a].Symbol < rows[b].Symbol })
}

// ShadowOutcome 是一个信号日的结算结果。收益是每股等权、扣费前。取不到的为 NaN。
type ShadowOutcome struct {
	Samples, Blocked       int
	IC                     float64
	PoolRet, LowRet, HiRet float64
}

// ShadowSettle 用面板第 t 天的标签结算冻结的分数。标签还可能变化时返回 false。
// 买不进和卖不出的股票不参与平均，只计数：开盘涨停买不进是事实，不能算成 0 收益。
func ShadowSettle(p *Panel, l *Label, t int, rows []ShadowRow) (ShadowOutcome, bool) {
	out := ShadowOutcome{IC: math.NaN(), PoolRet: math.NaN(), LowRet: math.NaN(), HiRet: math.NaN()}
	if t < 0 || t >= len(l.Mature) || l.Mature[t] > len(p.Days)-1 {
		return out, false
	}
	at := make(map[string]int, len(p.Symbols))
	for n, s := range p.Symbols {
		at[s] = n
	}
	var s, y, low, high []float64
	for _, r := range rows {
		n, found := at[r.Symbol]
		if !found || !ok(l.Y[n][t]) {
			out.Blocked++
			continue
		}
		v := l.Y[n][t]
		s, y = append(s, r.Score), append(y, v)
		switch r.Bucket {
		case 1:
			low = append(low, v)
		case ShadowBuckets:
			high = append(high, v)
		}
	}
	out.Samples = len(y)
	if len(y) < MinCross {
		return out, true
	}
	rs, _ := ranks(s)
	ry, _ := ranks(y)
	out.IC = corr(rs, ry)
	out.PoolRet = mean(y)
	if len(low) > 0 {
		out.LowRet = mean(low)
	}
	if len(high) > 0 {
		out.HiRet = mean(high)
	}
	return out, true
}

// ShadowTrack 是滚动成绩。
type ShadowTrack struct {
	Days       int // 参与统计的已结算交易日数，最多 ShadowMinDays
	IC         ICStat
	LowExcess  float64 // 最低一档 5 日收益减全池，日均
	LowT       float64
	AvgSamples float64
	Enough     bool
}

// ShadowRolling 汇总最近 ShadowMinDays 个已结算日，outs 按日期升序。截面不足、没有 IC 的日子不算数。
func ShadowRolling(outs []ShadowOutcome) ShadowTrack {
	var ic, low []float64
	n := 0.0
	for i := len(outs) - 1; i >= 0 && len(ic) < ShadowMinDays; i-- {
		if o := outs[i]; ok(o.IC) {
			ic = append(ic, o.IC)
			low = append(low, o.LowRet-o.PoolRet)
			n += float64(o.Samples)
		}
	}
	t := ShadowTrack{Days: len(ic), IC: Summarize(ic, shadowLag), LowExcess: math.NaN(), LowT: NeweyWestT(low, shadowLag),
		AvgSamples: math.NaN(), Enough: len(ic) >= ShadowMinDays}
	if v := finite(low); len(v) > 0 {
		t.LowExcess = mean(v)
	}
	if len(ic) > 0 {
		t.AvgSamples = n / float64(len(ic))
	}
	return t
}
