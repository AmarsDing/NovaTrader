package biz

import (
	"context"
	"strings"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }

func TestDailyBasicUnitCheckCatchesMissingConversion(t *testing.T) {
	good := DailyBasic{Symbol: "600001.SH", Close: ptr(20.0), TotalShare: ptr(int64(100_000_000)), TotalMv: ptr(2e9), Turnover: ptr(0.015)}
	if err := checkDailyBasicUnits([]DailyBasic{good}); err != nil {
		t.Fatal(err)
	}
	wan := good
	wan.TotalMv = ptr(2e5) // 万元没换成元
	if err := checkDailyBasicUnits([]DailyBasic{wan}); err == nil || !strings.Contains(err.Error(), "单位对不上") {
		t.Fatalf("%v", err)
	}
	pct := good
	pct.Turnover = ptr(1.5) // % 没换成小数
	if err := checkDailyBasicUnits([]DailyBasic{pct}); err == nil {
		t.Fatal("percent turnover must be rejected")
	}
	if err := checkDailyBasicUnits(nil); err == nil {
		t.Fatal("empty must be rejected")
	}
}

type basicRepo struct {
	batchRepo
	missing map[string]bool
}

func (r *basicRepo) DomainRows(_ context.Context, domain string, day, _ time.Time) (int, error) {
	if domain == DomainDailyBasic && r.missing[day.Format("2006-01-02")] {
		return 0, nil
	}
	return 1, nil
}

type basicSource struct{ name string }

func (s basicSource) Name() string { return s.name }
func (basicSource) DailyBasics(context.Context, time.Time) ([]DailyBasic, error) {
	return nil, ErrUnsupported
}

// 只有东财时历史市值补不回来，登记补数只会天天失败。
func TestScanGapsDailyBasicNeedsHistorySource(t *testing.T) {
	for name, want := range map[string]int{SourceTushare: 1, SourceEastmoney: 0} {
		all := []string{"600001.SH"}
		repo := &basicRepo{batchRepo: batchRepo{active: all, have: map[string][]string{}}, missing: map[string]bool{"2026-12-22": true}}
		c := historyCollector(t, repo, basicSource{name}, DomainDailyBasic)
		now := time.Date(2026, 12, 24, 18, 30, 0, 0, shanghai())
		c.now = func() time.Time { return now }
		if r, err := c.ScanGaps(context.Background()); err != nil || r.Rows != want {
			t.Fatalf("%s: %+v %v want %d", name, r, err, want)
		}
	}
}
