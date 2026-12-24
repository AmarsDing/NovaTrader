package data

import (
	"context"
	"testing"
	"time"

	"server/pkg/tradecal"
)

func TestCalibrationRepoFiltersNonAIScores(t *testing.T) {
	c := openTestDB(t)
	ctx := context.Background()
	const sym = "600123.SH"
	c.StockBasic.Create().SetStockCode(sym).SetStockName("*ST样例").SetMarket("SH").ExecX(ctx)
	put := func(kind string, score *float64, degraded, discarded bool) {
		c.AgentDecision.Create().SetAgentName(agentName).SetDecisionType(kind).SetSymbol(sym).SetTraceID("t").
			SetNillableConfidence(score).SetAiDegraded(degraded).SetDiscarded(discarded).SetModel("m").SetPromptVersion("technical@v2").ExecX(ctx)
	}
	v := func(x float64) *float64 { return &x }
	put("analyze", v(61), false, false)
	put("analyze", v(88), true, false)
	put("analyze", v(10), false, true)
	put("analyze_replay", v(90), false, false)
	put("analyze", nil, false, false)
	put("analyze", v(72), false, false)
	repo := NewCalibrationRepo(c)
	rows, err := repo.ScoredDecisions(ctx, time.Now().Add(-time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Score != 61 || rows[1].Score != 72 || rows[0].Name != "*ST样例" || rows[0].Model != "m" {
		t.Fatalf("只取未降级、未丢弃、非回放的 AI 分: %+v", rows)
	}

	sh := tradecal.Shanghai()
	now := time.Now().In(sh)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, sh)
	for i, d := range []time.Time{today.AddDate(0, 0, -2), today.AddDate(0, 0, -1), today.AddDate(0, 0, 1)} {
		px := 10 + float64(i)
		c.MarketData.Create().SetSymbol(sym).SetFreq("1d").SetBarTime(d).SetOpen(px).SetHigh(px).SetLow(px).SetClose(px).SetPreClose(9.5).ExecX(ctx)
	}
	bars, err := repo.PriceBars(ctx, []string{sym}, today.AddDate(0, 0, -5))
	if err != nil {
		t.Fatal(err)
	}
	if b := bars[sym]; len(b) != 2 || b[0].Open != 10 || b[1].Close != 11 || b[0].PreClose != 9.5 {
		t.Fatalf("未收盘的日线不能进样本: %+v", bars)
	}
}
