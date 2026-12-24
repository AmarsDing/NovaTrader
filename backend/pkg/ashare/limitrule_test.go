package ashare

import (
	"testing"
	"time"
)

func TestRatioFollowsEffectiveDates(t *testing.T) {
	cases := []struct {
		code string
		st   bool
		day  time.Time
		want float64
	}{
		{"300001.SZ", false, cstDay(2019, 7, 17), 0.10},
		{"300001.SZ", false, cstDay(2020, 8, 21), 0.10},
		{"300001.SZ", false, cstDay(2020, 8, 24), 0.20},
		{"300001.SZ", true, cstDay(2021, 1, 4), 0.20},
		{"688001.SH", false, cstDay(2019, 7, 29), 0.20},
		{"920001.BJ", true, cstDay(2026, 4, 1), 0.30},
		{"600001.SH", true, cstDay(2026, 7, 3), 0.05},
		{"600001.SH", true, cstDay(2026, 7, 6), 0.10},
		{"600001.SH", false, cstDay(2015, 1, 5), 0.10},
	}
	for _, c := range cases {
		if got, err := RatioOn(c.code, c.st, c.day); err != nil || got != c.want {
			t.Errorf("%s st=%v %s: got %v want %v (%v)", c.code, c.st, c.day.Format("2006-01-02"), got, c.want, err)
		}
	}
}

func TestNoLimitDaysByBoardAndListingRegime(t *testing.T) {
	cases := []struct {
		code   string
		listed time.Time
		want   int
	}{
		{"600001.SH", cstDay(2021, 7, 1), 0},
		{"600001.SH", cstDay(2023, 4, 7), 0},
		{"001300.SZ", cstDay(2023, 4, 10), 5},
		{"300800.SZ", cstDay(2020, 8, 21), 0},
		{"300860.SZ", cstDay(2020, 8, 24), 5},
		{"688001.SH", cstDay(2019, 7, 22), 5},
		{"920001.BJ", cstDay(2026, 4, 13), 1},
	}
	for _, c := range cases {
		if got, err := NoLimitDaysOn(c.code, c.listed); err != nil || got != c.want {
			t.Errorf("%s listed %s: got %d want %d (%v)", c.code, c.listed.Format("2006-01-02"), got, c.want, err)
		}
	}
	up, down, ok := FirstDayBand("600001.SH", 10, cstDay(2021, 7, 1))
	if !ok || up != 14.40 || down != 6.40 {
		t.Fatalf("核准制首日 up=%v down=%v ok=%v", up, down, ok)
	}
	if _, _, ok = FirstDayBand("920001.BJ", 10, cstDay(2026, 4, 13)); ok {
		t.Fatal("北交所首日不设限")
	}
}

// 前收 0.04 元的退市股：10% 四舍五入后仍是 0.04，规则要求至少让出一个价位。
func TestLimitAtLeastOneTick(t *testing.T) {
	if up, down := Limit(0.04, 0.10); up != 0.05 || down != 0.03 {
		t.Fatalf("up=%v down=%v", up, down)
	}
	if up, down := Limit(0.01, 0.10); up != 0.02 || down != 0.01 {
		t.Fatalf("up=%v down=%v", up, down)
	}
}

func TestFeeFollowsStatutoryHistory(t *testing.T) {
	f := DefaultFee()
	if got := f.On(cstDay(2023, 8, 25)).Cost(100000, true); got != 126 { // 25 + 100 + 1
		t.Fatal(got)
	}
	if got := f.On(cstDay(2023, 8, 28)).Cost(100000, true); got != 76 {
		t.Fatal(got)
	}
	if got := f.On(cstDay(2022, 4, 28)).Cost(100000, false); got != 27 {
		t.Fatal(got)
	}
	f.StampTaxRate = 0 // 调用方有意关掉印花税时不改
	if got := f.On(cstDay(2020, 1, 2)).StampTaxRate; got != 0 {
		t.Fatal(got)
	}
}
