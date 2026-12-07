package rules

import (
	"context"
	"testing"
	"time"
)

func makeSeqBars(closes []float64, amt float64) []Bar {
	day := time.Date(2026, 8, 1, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
	out := make([]Bar, len(closes))
	for i, c := range closes {
		out[i] = Bar{
			Time:   day.AddDate(0, 0, i),
			Open:   c * 0.99,
			High:   c * 1.01,
			Low:    c * 0.98,
			Close:  c,
			Amount: amt,
			Volume: 1_000_000,
		}
	}
	return out
}

func TestLeaderRelayTemplate(t *testing.T) {
	// 连续两日 10% 涨停（10.00 -> 11.00 -> 12.10）且昨日放量
	bars := makeSeqBars([]float64{10, 10, 10, 10, 10, 10, 11.00, 12.10}, 1e8)
	bars[len(bars)-1].High = 12.10
	bars[len(bars)-2].High = 11.00
	bars[len(bars)-1].Amount = 2e8
	snap := Snapshot{
		Symbol: "600001.SH",
		Bars:   bars,
		Today:  &Bar{Open: 12.40, High: 12.80, Low: 12.30, Close: 12.75, Amount: 2.5e8, Volume: 2_000_000},
		Stage:  StageWarm,
	}
	lr := NewLeaderRelay(DefaultLeaderRelay(), DefaultPrice())
	if !lr.Filter(context.Background(), snap) {
		t.Fatalf("expected leader relay to match 2-board strong leader")
	}
	if sc := lr.Score(context.Background(), snap); sc < 60 {
		t.Fatalf("expected high score, got %v", sc)
	}
	if plan, ok := lr.EntryPlan(context.Background(), snap); !ok || plan.Price != 12.75 {
		t.Fatalf("unexpected entry plan: %+v ok=%v", plan, ok)
	}
	// 冰点阶段拒绝接力
	snap.Stage = StageIce
	if lr.Filter(context.Background(), snap) {
		t.Fatal("leader relay must reject ICE stage")
	}
}

func TestAuctionStrongAndVolumeBreakoutTemplates(t *testing.T) {
	bars := makeSeqBars([]float64{10, 10, 10, 10, 10, 10, 10, 10.60}, 1e8)
	bars[len(bars)-1].Amount = 2.2e8
	snap := Snapshot{
		Symbol: "000001.SZ",
		Bars:   bars,
		Today:  &Bar{Open: 10.92, High: 11.15, Low: 10.88, Close: 11.10, Amount: 2.5e8, Volume: 2_000_000},
		Stage:  StageWarm,
	}
	as := NewAuctionStrong(DefaultAuctionStrong(), DefaultPrice())
	if !as.Filter(context.Background(), snap) {
		t.Fatal("expected auction_strong to pass")
	}
	if _, ok := as.EntryPlan(context.Background(), snap); !ok {
		t.Fatal("expected auction_strong entry plan")
	}

	// 放量突破 20 日平台
	closes := make([]float64, 22)
	for i := range closes {
		closes[i] = 10.0 + float64(i)*0.02
	}
	vbBars := makeSeqBars(closes, 1e8)
	vbSnap := Snapshot{
		Symbol: "300001.SZ",
		Bars:   vbBars,
		Today:  &Bar{Open: 10.50, High: 11.00, Low: 10.48, Close: 10.95, Amount: 2.4e8, Volume: 2_200_000},
		Stage:  StageWarm,
	}
	vb := NewVolumeBreakout(DefaultVolumeBreakout(), DefaultPrice())
	if !vb.Filter(context.Background(), vbSnap) {
		t.Fatal("expected volume_breakout to pass")
	}
	if _, ok := vb.EntryPlan(context.Background(), vbSnap); !ok {
		t.Fatal("expected volume_breakout entry plan")
	}
	// 五大内置模板均已注册
	if got := len(AllTemplates(nil)); got != 5 {
		t.Fatalf("expected 5 built-in templates, got %d", got)
	}
	if _, ok := Find(NameLeaderRelay); !ok {
		t.Fatal("leader_relay not registered")
	}
	if _, ok := Find(NameAuctionStrong); !ok {
		t.Fatal("auction_strong not registered")
	}
	if _, ok := Find(NameVolumeBreakout); !ok {
		t.Fatal("volume_breakout not registered")
	}
}
