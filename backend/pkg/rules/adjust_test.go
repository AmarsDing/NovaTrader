package rules

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"server/pkg/ashare"
)

func tradeAt(h, m int) time.Time { return time.Date(2026, 10, 9, h, m, 0, 0, shanghaiLoc) }

func flatBars(n int, c float64) []Bar {
	out := make([]Bar, n)
	for i := range out {
		out[i] = Bar{Open: c, High: c + .1, Low: c - .1, Close: c, Volume: 1e7, Amount: 1e8, Time: tradeAt(0, 0).AddDate(0, 0, i-n)}
	}
	return out
}

// 复权后的浮点价不能直接和取整后的涨停价比：带上系数还原原始价，真涨停一个不漏，差一分的一个不误报。
func TestLimitStreakSurvivesAdjustment(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 20000; i++ {
		prev := math.Round((3+r.Float64()*47)*100) / 100
		up, _ := ashare.Limit(prev, 0.1)
		k := 1 - r.Float64()*0.5
		snap := func(close float64) Snapshot {
			return Snapshot{Symbol: "600000.SH", AsOf: tradeAt(10, 0), Bars: []Bar{
				{Close: prev * k, High: prev * k, Low: prev * k, Open: prev * k, Adj: k, Time: tradeAt(0, 0).AddDate(0, 0, -5)},
				{Close: close * k, High: close * k, Low: prev * k, Open: prev * k, Adj: k, Time: tradeAt(0, 0).AddDate(0, 0, -4)},
			}}
		}
		if c, _ := LimitStreak(snap(up)); c != 1 {
			t.Fatalf("prev=%.2f k=%.6f: sealed limit-up missed", prev, k)
		}
		if c, _ := LimitStreak(snap(up - 0.01)); c != 0 {
			t.Fatalf("prev=%.2f k=%.6f: one tick below counted as sealed", prev, k)
		}
	}
}

// 除权日当天涨停：基准是除权参考价，不是前一日原始收盘。
func TestLimitStreakOnExRightsDay(t *testing.T) {
	// 前收 14.00，10 送 4 后参考价 10.00，当日收 11.00 涨停；现以当日为基准。
	s := Snapshot{Symbol: "600000.SH", AsOf: tradeAt(10, 0), Bars: []Bar{
		{Close: 14 / 1.4, High: 14 / 1.4, Low: 10, Open: 10, Adj: 1 / 1.4, Volume: 1000, Time: tradeAt(0, 0).AddDate(0, 0, -2)},
		{Close: 11, High: 11, Low: 10, Open: 10, Adj: 1, Volume: 1400, Time: tradeAt(0, 0).AddDate(0, 0, -1)},
	}}
	if c, ok := LimitStreak(s); !ok || c != 1 {
		t.Fatalf("streak=%d ok=%v", c, ok)
	}
	if a, b := volumeOf(s.Bars[0]), volumeOf(s.Bars[1]); math.Abs(a-b) > 1 {
		t.Fatalf("送转前后的量应折算到同一股本：%v vs %v", a, b)
	}
}

func TestPreCloseDrivesTodayLimits(t *testing.T) {
	s := Snapshot{Symbol: "600000.SH", AsOf: tradeAt(10, 0), Bars: flatBars(30, 14), PreClose: 10}
	up, down, err := todayLimits(s)
	if err != nil || up != 11 || down != 9 {
		t.Fatalf("up=%v down=%v err=%v", up, down, err)
	}
}

func TestAdjSince(t *testing.T) {
	bars := flatBars(3, 10)
	bars[0].Adj, bars[1].Adj, bars[2].Adj = 0.5, 0.5, 1
	s := Snapshot{AsOf: tradeAt(10, 0), Bars: bars}
	for _, c := range []struct {
		day  time.Time
		want float64
		ok   bool
	}{{bars[1].Time, 0.5, true}, {bars[2].Time, 1, true}, {tradeAt(0, 0), 1, true}, {tradeAt(0, 0).AddDate(0, 0, -30), 1, false}} {
		if k, ok := s.AdjSince(c.day); k != c.want || ok != c.ok {
			t.Fatalf("%s: k=%v ok=%v", c.day, k, ok)
		}
	}
}

// 炸板地板按涨停幅度折算：10cm 票 +5%，20cm 票 +10%。
func TestBrokenBoardFloorScalesWithBoard(t *testing.T) {
	for _, c := range []struct {
		sym      string
		up, last float64
		want     bool
	}{
		{"600000.SH", 11, 10.6, false}, {"600000.SH", 11, 10.45, true},
		{"300750.SZ", 12, 11.05, false}, {"300750.SZ", 12, 10.95, true}, {"300750.SZ", 12, 10.6, true},
	} {
		s := Snapshot{Symbol: c.sym, AsOf: tradeAt(10, 0), Bars: flatBars(30, 10), Today: &Bar{Open: 10.1, High: c.up, Low: 10.05, Close: c.last}}
		d := ExitV2(s, Position{Symbol: c.sym, Quantity: 1000, Available: 1000, AvgCost: 9, StopLoss: 8.4, HoldDays: 1}, ExitContext{HoldMax: 5}, DefaultPrice())
		if got := d.Plan.ExitKind == ExitBrokenBoardFull; got != c.want {
			t.Fatalf("%s 炸板后 %.2f: exit=%v want %v", c.sym, c.last, got, c.want)
		}
	}
}

// 满分都过不了线的状态必须显式报闸门，而不是以「分数不够」静默落选；闸门口径与真实可达性一致。
func TestEntryGateMatchesReachability(t *testing.T) {
	p := DefaultFuse()
	ai := 100.0
	for _, st := range AllTemplates(nil) {
		for _, sg := range []Stage{"", StageIce, StageRecover, StageWarm, StageHot, StageFade} {
			for _, ov := range []OverlayState{OverlayNormal, OverlayRiskOff, OverlayCrisisShock} {
				r := p.FuseV2(FuseInput{Snapshot: Snapshot{Symbol: "600000.SH", Stage: sg}, Strategy: st.Name(), RuleScore: 100, AIScore: &ai, Overlay: ov})
				if blocked := r.OverlayBlocked || r.StageBlocked; blocked == r.Selected || blocked != (r.GateReason != "") {
					t.Fatalf("%s/%s/%s: selected=%v blocked=%v reason=%q", st.Name(), sg, ov, r.Selected, blocked, r.GateReason)
				}
				if ov == OverlayRiskOff && sg == StageWarm && !r.OverlayBlocked {
					t.Fatalf("%s: RISK_OFF 应归因到 overlay", st.Name())
				}
			}
		}
	}
	// 放宽系数后同一状态可以重新开仓。
	p.OverlayCoefs = map[OverlayState]float64{OverlayRiskOff: 0.9}
	if ovb, stb, _ := p.EntryGate(NameLeaderRelay, StageWarm, OverlayRiskOff); ovb || stb {
		t.Fatal("系数 0.9 时应放行")
	}
}
