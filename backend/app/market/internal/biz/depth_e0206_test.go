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

// 业务深度方案 E-06：量比。
func TestVolumeRatioOf(t *testing.T) {
	sh := tradecal.Shanghai()
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, sh) }
	bars := func(vols ...int64) []BarRow {
		out := make([]BarRow, 0, len(vols))
		for i, v := range vols {
			out = append(out, BarRow{Bar: market.Bar{Time: day(i + 1), Volume: v}})
		}
		return out
	}
	// 12-01..12-05 每天 240 万股，12-07 盘中 60 分钟成交 120 万股：每分钟 2 万 / 1 万 = 2 倍
	r := volumeRatioOf(1_200_000, 60, day(7), bars(2_400_000, 2_400_000, 2_400_000, 2_400_000, 2_400_000))
	if r == nil || math.Abs(*r-2) > 1e-9 {
		t.Fatalf("量比应为 2，得到 %v", r)
	}
	// 当天的日线不算进基准
	withToday := append(bars(2_400_000, 2_400_000, 2_400_000, 2_400_000, 2_400_000), BarRow{Bar: market.Bar{Time: day(7), Volume: 9_000_000}})
	if r := volumeRatioOf(1_200_000, 60, day(7), withToday); r == nil || math.Abs(*r-2) > 1e-9 {
		t.Fatalf("当天日线不应进基准，得到 %v", r)
	}
	if volumeRatioOf(1_200_000, 60, day(7), bars(2_400_000, 2_400_000, 2_400_000, 2_400_000)) != nil {
		t.Fatal("前 5 日不全时应缺失")
	}
	if volumeRatioOf(1_200_000, 60, day(7), bars(2_400_000, 0, 2_400_000, 2_400_000, 2_400_000)) != nil {
		t.Fatal("基准里有成交量为 0 的日线时应缺失")
	}
}

func TestElapsedMinutes(t *testing.T) {
	sh := tradecal.Shanghai()
	at := func(h, m int) time.Time { return time.Date(2026, 12, 7, h, m, 0, 0, sh) }
	cases := map[time.Time]int{at(9, 25): 0, at(9, 30): 1, at(10, 30): 61, at(12, 0): 120, at(13, 0): 121, at(14, 59): 240, at(15, 30): 240}
	for tm, want := range cases {
		if got := elapsedMinutes(tm); got != want {
			t.Fatalf("%s 已开盘分钟数 %d，期望 %d", tm.Format("15:04"), got, want)
		}
	}
}

type fakeTopSource struct {
	*fakeRepo
	tops map[string][]string
}

func (f *fakeTopSource) SectorTopOn(_ context.Context, day time.Time, _ int) ([]string, bool, error) {
	codes, ok := f.tops[day.Format("2006-01-02")]
	return codes, ok, nil
}

// 业务深度方案 E-02：板块持续天数。
func TestSectorStreaks(t *testing.T) {
	sectorTopCache.Range(func(k, _ any) bool { sectorTopCache.Delete(k); return true })
	src := &fakeTopSource{fakeRepo: &fakeRepo{}, tops: map[string][]string{
		"2026-12-04": {"AI", "BANK"},
		"2026-12-03": {"AI"},
		// 12-02 没有截面：AI 的历史读到头
	}}
	uc := NewUsecase(src, &fakeSnaps{}, &fakePub{}, Config{StaleAfter: 10 * time.Second}, log.DefaultLogger)
	today := time.Date(2026, 12, 7, 0, 0, 0, 0, tradecal.Shanghai())
	got := uc.SectorStreaks(context.Background(), today, []market.SectorHeat{
		{SectorCode: "AI", Rank: 1}, {SectorCode: "BANK", Rank: 2}, {SectorCode: "CHIP", Rank: 3}, {SectorCode: "OIL", Rank: 12},
	})
	want := map[string]SectorStreak{
		"AI":   {Days: 3, Capped: true},
		"BANK": {Days: 2},
		"CHIP": {Days: 1},
		"OIL":  {},
	}
	for code, w := range want {
		if got[code] != w {
			t.Fatalf("%s 持续天数 %+v，期望 %+v", code, got[code], w)
		}
	}
}
