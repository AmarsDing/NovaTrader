package biz

import (
	"strings"
	"testing"
	"time"
)

func caseFacts() SignalCaseFacts {
	broken, premium, ai := 0.45, -0.018, 42.0
	return SignalCaseFacts{
		SignalID: 7, Symbol: "600519.SH", Side: "buy", Entry: 10, EntryHigh: 10.2, Stop: 9.5, Take: 11.2, RuleScore: 86, AIScore: &ai,
		Dims:   map[string]float64{"technical": 85, "capital": 30, "news": 55},
		Regime: &CaseRegime{AsOf: time.Now(), Stage: "fade", BrokenRate: &broken, PrevLimitPremium: &premium},
		Forecasts: []CaseForecast{
			{ID: "f1", Title: "大股东减持", Grade: "B", Action: "notify", Horizon: 5, PointBp: -180, LowBp: -900, HighBp: 500, ProbUp: 0.34},
			{ID: "f2", Title: "地缘消息", Grade: "D", Action: "notify", Horizon: 5, PointBp: 300, LowBp: 100, HighBp: 500, ProbUp: 0.9},
		},
		HoldDaysMax: 3, ValidUntil: time.Now(),
	}
}

func TestSignalCaseShowsBothSides(t *testing.T) {
	c := BuildSignalCase(caseFacts())
	if len(c.Oppose) != 3 || len(c.Support) == 0 || len(c.Support) > 3 || c.OpposeNote != "" {
		t.Fatalf("%+v", c)
	}
	if c.Oppose[0].Source != "forecast:f1" || !strings.Contains(c.Oppose[0].Text, "跑赢概率 34%") {
		t.Fatalf("最强反方应是 B 级减持证据: %+v", c.Oppose[0])
	}
	for _, it := range append(c.Support, c.Oppose...) {
		if it.Source == "" || strings.Contains(it.Text, "地缘") {
			t.Fatalf("D 级先验不能当证据，且每条必须有来源: %+v", it)
		}
	}
	if len(c.WrongIf) != 3 || !strings.Contains(c.WrongIf[0], "9.50") {
		t.Fatalf("%v", c.WrongIf)
	}
}

func TestSignalCaseHardRiskComesFirst(t *testing.T) {
	f := caseFacts()
	f.Forecasts = append(f.Forecasts, CaseForecast{ID: "f3", Title: "立案调查", Grade: "D", Action: "block_open"})
	if c := BuildSignalCase(f); c.Oppose[0].Source != "forecast:f3" || !strings.Contains(c.Oppose[0].Text, "不要新开仓") {
		t.Fatalf("%+v", c.Oppose)
	}
}

func TestSignalCaseSaysNotFoundInsteadOfInventing(t *testing.T) {
	c := BuildSignalCase(SignalCaseFacts{SignalID: 1, Side: "buy", Entry: 10, Stop: 9.5, Take: 11.5, RuleScore: 90})
	if len(c.Oppose) != 0 || c.OpposeNote != NoOpposeText {
		t.Fatalf("%+v", c)
	}
	c = BuildSignalCase(SignalCaseFacts{SignalID: 1, Side: "sell"})
	if c.SupportNote == "" || c.OpposeNote == "" || c.WinRate.WinRate != nil {
		t.Fatalf("%+v", c)
	}
}

func TestSignalCaseWinRateNeedsBaselineAndSamples(t *testing.T) {
	base := 0.52
	rows := func(n, win int, withBase bool) (out []CaseOutcome) {
		for i := 0; i < n; i++ {
			o := CaseOutcome{Win: i < win}
			if withBase {
				o.Base = &base
			}
			out = append(out, o)
		}
		return
	}
	hasWin := func(items []CaseItem) bool {
		for _, it := range items {
			if it.Source == "signals.closed" {
				return true
			}
		}
		return false
	}
	f := SignalCaseFacts{Side: "buy", Outcomes: rows(40, 19, true)} // 47.5% < 52%
	c := BuildSignalCase(f)
	if !hasWin(c.Oppose) || !strings.Contains(c.WinRate.Text, "52%") || !strings.Contains(c.WinRate.Text, "40 笔") {
		t.Fatalf("%+v", c)
	}
	f.Outcomes = rows(10, 9, true) // 90% 但只有 10 笔
	if c = BuildSignalCase(f); hasWin(c.Support) || !strings.Contains(c.WinRate.Text, "样本不足") {
		t.Fatalf("%+v", c)
	}
	f.Outcomes = rows(40, 36, false) // 没有基准就不能当证据
	if c = BuildSignalCase(f); hasWin(c.Support) || c.WinRate.Baseline != nil || !strings.Contains(c.WinRate.Text, "算不出来") {
		t.Fatalf("%+v", c)
	}
}
