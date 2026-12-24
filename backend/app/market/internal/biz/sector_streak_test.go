package biz

import (
	"context"
	"math"
	"testing"
	"time"

	"server/pkg/market"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

func clearSectorTopCaches() {
	sectorTopCache.Range(func(k, _ any) bool { sectorTopCache.Delete(k); return true })
	sectorTopOrderCache.Range(func(k, _ any) bool { sectorTopOrderCache.Delete(k); return true })
}

func TestSectorRotationStats_RankDeltaAndJaccardChurn(t *testing.T) {
	clearSectorTopCaches()
	// 1. 持续主线情景（persistent_theme）：连续多日 Top 板块高度稳定
	srcStable := &fakeTopSource{fakeRepo: &fakeRepo{}, tops: map[string][]string{
		"2026-12-04": {"BANK", "AI", "CHIP", "OIL"},
		"2026-12-03": {"AI", "BANK", "CHIP", "OIL"},
	}}
	uc := NewUsecase(srcStable, &fakeSnaps{}, &fakePub{}, Config{}, log.DefaultLogger)
	today := time.Date(2026, 12, 7, 0, 0, 0, 0, tradecal.Shanghai())
	rows := []market.SectorHeat{
		{SectorCode: "AI", Rank: 1},
		{SectorCode: "CHIP", Rank: 2},
		{SectorCode: "BANK", Rank: 3},
		{SectorCode: "NEW", Rank: 4},
	}
	rep := uc.SectorRotationStats(context.Background(), today, rows)
	if rep == nil {
		t.Fatal("expected non-nil SectorRotationReport")
	}
	// AI 昨日第 2 名 -> 今日第 1 名 => RankDelta = +1
	ai := rep.Streaks["AI"]
	if ai.Days != 3 || !ai.Capped || ai.PrevRank == nil || *ai.PrevRank != 2 || ai.RankDelta == nil || *ai.RankDelta != 1 {
		t.Fatalf("AI streak detail wrong: %+v", ai)
	}
	// BANK 昨日第 1 名 -> 今日第 3 名 => RankDelta = -2
	bank := rep.Streaks["BANK"]
	if bank.RankDelta == nil || *bank.RankDelta != -2 {
		t.Fatalf("BANK RankDelta = %v, want -2", bank.RankDelta)
	}
	// NEW 昨日未进 Top-10 => PrevRank / RankDelta 必须保持 nil（「没取到 ≠ 0」）
	nw := rep.Streaks["NEW"]
	if nw.PrevRank != nil || nw.RankDelta != nil {
		t.Fatalf("NEW sector without prior rank must have nil RankDelta: %+v", nw)
	}
	// 当日 {AI,CHIP,BANK,NEW} vs 前日 {BANK,AI,CHIP,OIL}: inter=3, union=5 -> churn = 1 - 3/5 = 0.40
	if rep.JaccardChurnRate == nil || math.Abs(*rep.JaccardChurnRate-0.40) > 1e-4 {
		t.Fatalf("JaccardChurnRate = %v, want 0.40", rep.JaccardChurnRate)
	}
	// 昨日 vs 前日完全相同（churn=0.0），两日均值 = 0.20 <= 0.30 -> persistent_theme
	if rep.AvgJaccardChurn5d == nil || math.Abs(*rep.AvgJaccardChurn5d-0.20) > 1e-4 || rep.RotationRegime != "persistent_theme" {
		t.Fatalf("AvgJaccardChurn5d=%v regime=%s, want 0.20 persistent_theme", rep.AvgJaccardChurn5d, rep.RotationRegime)
	}

	// 2. 电风扇轮动情景（electric_fan）：连续两日 Top-10 几乎全换
	clearSectorTopCaches()
	srcFan := &fakeTopSource{fakeRepo: &fakeRepo{}, tops: map[string][]string{
		"2026-12-04": {"S1", "S2", "S3", "S4"},
		"2026-12-03": {"S5", "S6", "S7", "S8"},
	}}
	ucFan := NewUsecase(srcFan, &fakeSnaps{}, &fakePub{}, Config{}, log.DefaultLogger)
	repFan := ucFan.SectorRotationStats(context.Background(), today, []market.SectorHeat{
		{SectorCode: "S9", Rank: 1}, {SectorCode: "S10", Rank: 2}, {SectorCode: "S11", Rank: 3}, {SectorCode: "S12", Rank: 4},
	})
	if repFan == nil || repFan.JaccardChurnRate == nil || *repFan.JaccardChurnRate != 1.0 || repFan.RotationRegime != "electric_fan" {
		t.Fatalf("expected electric_fan churn=1.0, got %+v", repFan)
	}
}
