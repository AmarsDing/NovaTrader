package main

import (
	"fmt"
	"math"
	"time"

	"server/pkg/factor"
	"server/pkg/tradecal"
)

// 以下常量是看结果之前写定的方案，改动等于换方案，必须在 PLAN.md 的变更记录里登记。
var (
	selectEnd   = day("2024-06-30")
	validateEnd = day("2025-06-30")
	testEnd     = day("2026-11-12")
	fullStart   = day("2022-09-01") // 稳健性样本的信号起点

	universe = factor.UniverseRule{MinBars: 60, MinAmount: 5e7, MinPrice: 2}
	costs    = []float64{0.0020, 0.0040, 0.0060}
)

const (
	mainCost   = 0.0040
	topK       = 4
	labelDays  = 5
	labelRoll  = 10
	bootBlock  = 20
	bootRuns   = 2000
	ruleTrials = 6
	gateTrials = 3
)

var setA = []string{factor.TwRev20, factor.Rev20, factor.AbAmt, factor.AmtCV, factor.Vol20, factor.Max5, factor.PvCorr}

type config struct {
	Name    string   `json:"name"`
	Keys    []string `json:"keys"`
	ICIR    bool     `json:"icir"`
	Neutral bool     `json:"neutral"`
	N       int      `json:"n"`
	Every   int      `json:"every"`
}

func grid() []config {
	var out []config
	for _, illiq := range []bool{false, true} {
		for _, icir := range []bool{false, true} {
			for _, neutral := range []bool{false, true} {
				for _, pf := range [][2]int{{30, 5}, {50, 10}} {
					c := config{Keys: append([]string(nil), setA...), ICIR: icir, Neutral: neutral, N: pf[0], Every: pf[1]}
					set, w, nt := "A", "ew", "raw"
					if illiq {
						c.Keys = append(c.Keys, factor.Illiq)
						set = "B"
					}
					if icir {
						w = "icir"
					}
					if neutral {
						nt = "neut"
					}
					c.Name = fmt.Sprintf("%s-%s-%s-%dx%d", set, w, nt, c.N, c.Every)
					out = append(out, c)
				}
			}
		}
	}
	return out
}

func (c config) rule(cost float64) factor.PortfolioRule {
	r := factor.DefaultPortfolio()
	r.N, r.Every, r.CostRound = c.N, c.Every, cost
	return r
}

func benchRule() factor.PortfolioRule {
	return factor.PortfolioRule{N: 0, Buffer: 1, Every: 20, Band: 0.4, Capital: 1e10}
}

func gates(m factor.Market) map[string][]float64 {
	return map[string][]float64{
		"G1-波动目标20%":     m.GateVol(0.20),
		"G2-60日线宽度25/40": m.GateBreadth(0.25, 0.40, 0.5),
		"G3-波动250日80分位":  m.GateVolRank(250, 0.8, 0.5),
	}
}

var gateNames = []string{"G1-波动目标20%", "G2-60日线宽度25/40", "G3-波动250日80分位"}

func day(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02", s, tradecal.Shanghai())
	if err != nil {
		panic(err)
	}
	return t
}

// num 让 NaN 以 null 写进 JSON。
type num float64

func (n num) MarshalJSON() ([]byte, error) {
	if math.IsNaN(float64(n)) || math.IsInf(float64(n), 0) {
		return []byte("null"), nil
	}
	return []byte(fmt.Sprintf("%.6g", float64(n))), nil
}

func (n *num) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*n = num(math.NaN())
		return nil
	}
	_, err := fmt.Sscan(string(b), (*float64)(n))
	return err
}
