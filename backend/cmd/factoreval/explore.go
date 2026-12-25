package main

import (
	"fmt"
	"log"
	"math"
	"sort"

	"server/pkg/factor"
)

// decile 是按合成分分档的结果，第 1 档分数最低。
type decile struct {
	Decile int `json:"decile"`
	// Excess 是 5 日可成交收益减当日全池均值，折成年化，未扣费。
	Excess num `json:"excess_annual"`
	T      num `json:"nw_t"`
	Night  num `json:"night_excess_annual"` // 只看次夜隔夜
}

// runExplore 看信息集中在哪一端。这是看过测试段之后的事后分析，不能当样本外证据，所以只用选择段和验证段。
func runExplore(data, out string) error {
	var sel selection
	if err := readJSON(out, "2-validate.json", &sel); err != nil {
		return err
	}
	l, _, err := open(data, validateEnd)
	if err != nil {
		return err
	}
	sc, _, err := l.score(*sel.Picked)
	if err != nil {
		return err
	}
	_, night := factor.Segments(l.p)
	const bins = 10
	split := func(y factor.Matrix) [bins][]float64 {
		var out [bins][]float64
		for t := l.from; t < len(l.p.Days); t++ {
			type cell struct{ s, y float64 }
			var xs []cell
			mu := 0.0
			for n := range sc {
				if l.in[n][t] && !math.IsNaN(sc[n][t]) && !math.IsNaN(y[n][t]) {
					xs = append(xs, cell{sc[n][t], y[n][t]})
					mu += y[n][t]
				}
			}
			if len(xs) < factor.MinCross*bins/5 {
				continue
			}
			mu /= float64(len(xs))
			sort.SliceStable(xs, func(i, j int) bool { return xs[i].s < xs[j].s })
			for b := range bins {
				part := xs[b*len(xs)/bins : (b+1)*len(xs)/bins]
				s := 0.0
				for _, c := range part {
					s += c.y - mu
				}
				out[b] = append(out[b], s/float64(len(part)))
			}
		}
		return out
	}
	hold, nights := split(l.lab5.Y), split(night)
	var rows []decile
	for b := range bins {
		r := decile{Decile: b + 1, Excess: num(meanOf(hold[b]) / labelDays * factor.AnnualDays), T: num(factor.NeweyWestT(hold[b], 2*labelDays)), Night: num(meanOf(nights[b]) * factor.AnnualDays)}
		log.Print(fmt.Sprintf("decile %2d  excess %+.1f%%  t %+.1f  night %+.1f%%", r.Decile, 100*float64(r.Excess), float64(r.T), 100*float64(r.Night)))
		rows = append(rows, r)
	}
	return writeJSON(out, "4-explore-deciles.json", rows)
}
