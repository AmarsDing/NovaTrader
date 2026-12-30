package biz

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"server/pkg/market"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

// microTestRepo 扩展 fakeRepo，支持按 freq 区分 Bars / BarsMulti 与返回自定义 FactorsAt / Boards / DailyBarsOn。
type microTestRepo struct {
	fakeRepo
	barsByFreq      map[string]map[string][]BarRow
	barsMultiByFreq map[string]map[string][]BarRow
	factorsAtRows   []FactorRecord
	boardsByDay     map[string][]market.LimitBoard
	dailyBarsByDay  map[string]map[string]market.DayBar
	sectorHeatRows  []market.SectorHeat
}

func (r *microTestRepo) Bars(_ context.Context, symbol, freq string, _, _ time.Time, limit int) ([]BarRow, error) {
	if bySym, ok := r.barsByFreq[freq]; ok {
		rows := bySym[symbol]
		if limit > 0 && len(rows) > limit {
			return rows[len(rows)-limit:], nil
		}
		return rows, nil
	}
	return r.fakeRepo.Bars(context.Background(), symbol, freq, time.Time{}, time.Time{}, limit)
}

func (r *microTestRepo) BarsMulti(_ context.Context, syms []string, freq string, _, _ time.Time) (map[string][]BarRow, error) {
	if bySym, ok := r.barsMultiByFreq[freq]; ok {
		out := make(map[string][]BarRow, len(syms))
		for _, s := range syms {
			if rows, exists := bySym[s]; exists {
				out[s] = rows
			}
		}
		return out, nil
	}
	return r.fakeRepo.BarsMulti(context.Background(), syms, freq, time.Time{}, time.Time{})
}

func (r *microTestRepo) FactorsAt(_ context.Context, _ time.Time, kind string, _ time.Time, _ []string) ([]FactorRecord, error) {
	if kind == KindAuction {
		return r.factorsAtRows, nil
	}
	return nil, nil
}

func (r *microTestRepo) Boards(_ context.Context, day time.Time, _ string, _ string) ([]market.LimitBoard, error) {
	if r.boardsByDay != nil {
		return r.boardsByDay[day.Format("2006-01-02")], nil
	}
	return nil, nil
}

func (r *microTestRepo) DailyBarsOn(_ context.Context, day time.Time) (map[string]market.DayBar, error) {
	if r.dailyBarsByDay != nil {
		return r.dailyBarsByDay[day.Format("2006-01-02")], nil
	}
	return r.fakeRepo.DailyBarsOn(context.Background(), day)
}

func (r *microTestRepo) SectorHeatAt(_ context.Context, _ time.Time, _ time.Time, top int) ([]market.SectorHeat, error) {
	if len(r.sectorHeatRows) > top && top > 0 {
		return r.sectorHeatRows[:top], nil
	}
	return r.sectorHeatRows, nil
}

// syncTestSnaps 是并发安全的 SnapshotSource 测试桩，供 -race 并发测试使用。
type syncTestSnaps struct {
	mu    sync.RWMutex
	snaps []market.Snapshot
}

func (s *syncTestSnaps) All(context.Context) ([]market.Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]market.Snapshot, len(s.snaps))
	copy(out, s.snaps)
	return out, nil
}

func (s *syncTestSnaps) GetOne(_ context.Context, symbol string) (*market.Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := range s.snaps {
		if s.snaps[i].Symbol == symbol {
			cp := s.snaps[i]
			return &cp, nil
		}
	}
	return nil, nil
}

func (s *syncTestSnaps) GetMany(_ context.Context, symbols []string) ([]market.Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	want := make(map[string]struct{}, len(symbols))
	for _, sym := range symbols {
		want[sym] = struct{}{}
	}
	var out []market.Snapshot
	for i := range s.snaps {
		if _, ok := want[s.snaps[i].Symbol]; ok {
			out = append(out, s.snaps[i])
		}
	}
	return out, nil
}

func TestUsecase_CallAuctionBoard_RankedByGapSurpriseAndTraps(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	prevDay, err := tradecal.Default.PrevOpen(day)
	if err != nil {
		t.Fatal(err)
	}
	at := func(hh, mm, ss int) time.Time {
		return day.Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute + time.Duration(ss)*time.Second)
	}

	repo := &microTestRepo{
		fakeRepo: fakeRepo{
			stocks: []market.StockInfo{
				{Symbol: "002230.SZ", Name: "弱转强龙", FloatShare: 1e8},
				{Symbol: "600000.SH", Name: "一字不及预期", FloatShare: 2e8},
				{Symbol: "000001.SZ", Name: "撤单诱多", FloatShare: 1e8},
			},
			secBasics: []SecurityBasicRow{
				{Code: "002230.SZ", Name: "弱转强龙", CircMv: 2e9},
				{Code: "600000.SH", Name: "一字不及预期", CircMv: 3e9},
				{Code: "000001.SZ", Name: "撤单诱多", CircMv: 2e9},
			},
			sealed: map[string]int{"600000.SH": 3, "000001.SZ": 1},
		},
		boardsByDay: map[string][]market.LimitBoard{
			prevDay.Format("2006-01-02"): {
				{Symbol: "002230.SZ", Direction: market.DirUp, Status: market.StatusBroken, LimitPrice: 20.0},
				{Symbol: "600000.SH", Direction: market.DirUp, Status: market.StatusSealed, LimitPrice: 10.0, Consecutive: 3, OpenCount: 0},
				{Symbol: "000001.SZ", Direction: market.DirUp, Status: market.StatusSealed, LimitPrice: 15.0, Consecutive: 1, OpenCount: 2},
			},
		},
		dailyBarsByDay: map[string]map[string]market.DayBar{
			prevDay.Format("2006-01-02"): {
				"002230.SZ": {Symbol: "002230.SZ", Open: 19.0, High: 20.0, Low: 18.8, Close: 19.2, Volume: 2.6e7, Amount: 5e8},
				"600000.SH": {Symbol: "600000.SH", Open: 10.0, High: 10.0, Low: 10.0, Close: 10.0, Volume: 2e6, Amount: 2e7},
				"000001.SZ": {Symbol: "000001.SZ", Open: 14.2, High: 15.0, Low: 14.0, Close: 15.0, Volume: 1.5e7, Amount: 2.2e8},
			},
		},
		factorsAtRows: []FactorRecord{
			{
				FactorRow: market.FactorRow{
					Symbol: "002230.SZ", AsOf: at(9, 25, 0),
					Values: market.Values{"auction_pct": 4.8, "auction_amount": 6e7, "auction_turnover": 3.0},
				},
				Kind: KindAuction,
			},
			{
				FactorRow: market.FactorRow{
					Symbol: "600000.SH", AsOf: at(9, 25, 0),
					Values: market.Values{"auction_pct": 1.5, "auction_amount": 3e7, "auction_turnover": 1.0},
				},
				Kind: KindAuction,
			},
			{
				FactorRow: market.FactorRow{
					Symbol: "000001.SZ", AsOf: at(9, 25, 0),
					Values: market.Values{"auction_pct": 0.5, "auction_amount": 1.5e7, "auction_turnover": 0.8},
				},
				Kind: KindAuction,
			},
		},
	}

	uc := NewUsecase(repo, &fakeSnaps{}, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)

	// Record 09:15-09:20 fake bid pull for 000001.SZ
	uc.RecordMicroSnapshot(market.Snapshot{
		Symbol: "000001.SZ", Time: at(9, 18, 0), PreClose: 15.0, Last: 16.5,
		Bid: [][2]float64{{16.5, 3_000_000}},
	})
	uc.RecordMicroSnapshot(market.Snapshot{
		Symbol: "000001.SZ", Time: at(9, 20, 5), PreClose: 15.0, Last: 15.3,
		Bid: [][2]float64{{15.3, 400_000}},
	})
	uc.RecordMicroSnapshot(market.Snapshot{
		Symbol: "000001.SZ", Time: at(9, 24, 55), PreClose: 15.0, Last: 15.08,
		Bid: [][2]float64{{15.08, 300_000}},
	})

	rep, err := uc.CallAuctionBoard(context.Background(), day, 20, at(9, 26, 0))
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Found || rep.TotalCount != 3 || len(rep.Items) != 3 {
		t.Fatalf("unexpected board summary: %+v", rep)
	}
	if rep.Window.Code != "auction_lock" {
		t.Fatalf("expected auction_lock window at 09:26, got %+v", rep.Window)
	}
	// Ranked by GapSurprise descending: 002230.SZ (+7.8%) must be #1
	if rep.Items[0].Symbol != "002230.SZ" || rep.Items[0].Classification != market.AuctionSuperExpectedWeakToStrong {
		t.Fatalf("item[0] = %+v, want 002230.SZ SuperExpectedWeakToStrong", rep.Items[0])
	}
	if rep.SuperExpectedCount != 1 || rep.UnderperformingTrapCount != 1 || rep.FakeSpoofTrapCount != 1 {
		t.Fatalf("counts: super=%d under=%d spoof=%d, want 1/1/1",
			rep.SuperExpectedCount, rep.UnderperformingTrapCount, rep.FakeSpoofTrapCount)
	}
	// Verify missing-not-zero on 600000.SH (no 09:15-09:20 ticks -> WithdrawTrapRatio == nil)
	var foundUnder bool
	for _, it := range rep.Items {
		if it.Symbol == "600000.SH" {
			foundUnder = true
			if it.WithdrawTrapRatio != nil || it.RampSlope != nil {
				t.Fatalf("600000.SH without raw auction ticks must have nil WithdrawTrapRatio/RampSlope: %+v", it)
			}
			if it.Classification != market.AuctionUnderperformingTrap {
				t.Fatalf("600000.SH classification = %s, want UnderperformingTrap", it.Classification)
			}
		}
	}
	if !foundUnder {
		t.Fatal("missing 600000.SH in board")
	}
}

func TestUsecase_SymbolMicrostructure_LiveAndDegradedAndRace(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	t0 := day.Add(9*time.Hour + 30*time.Minute)

	// Construct 50 1m bars with rising quiet phase then sudden breakout + toxic reversal
	bars := make([]BarRow, 0, 50)
	px := 10.0
	for i := 0; i < 45; i++ {
		delta := 0.01
		if i%2 == 1 {
			delta = -0.01
		}
		o := px
		px += delta
		bars = append(bars, BarRow{
			Bar: market.Bar{
				Symbol: "600519.SH",
				Time:   t0.Add(time.Duration(i) * time.Minute),
				Open:   o, High: math.Max(o, px) + 0.02, Low: math.Min(o, px) - 0.02, Close: px,
				Volume: 10000, Amount: 10000 * px,
			},
			Adj: 1, PreClose: 10.0,
		})
	}
	for i := 45; i < 50; i++ {
		o := px
		px -= 0.08
		hi := o + 0.05
		if i == 49 {
			hi = 10.60 // new N-bar high spike with long upper wick
		}
		bars = append(bars, BarRow{
			Bar: market.Bar{
				Symbol: "600519.SH",
				Time:   t0.Add(time.Duration(i) * time.Minute),
				Open:   o, High: hi, Low: px, Close: px,
				Volume: 30000, Amount: 30000 * px,
			},
			Adj: 1, PreClose: 10.0,
		})
	}

	repo := &microTestRepo{
		fakeRepo: fakeRepo{
			basic: StockBasicRow{Name: "贵州茅台", Market: "SH", FloatShare: 1e9, Found: true},
		},
		barsByFreq: map[string]map[string][]BarRow{
			"1m": {"600519.SH": bars},
		},
	}

	snaps := &syncTestSnaps{
		snaps: []market.Snapshot{
			{
				Symbol: "600519.SH", Time: t0.Add(49 * time.Minute), AsOf: t0.Add(49 * time.Minute),
				PreClose: 10.0, Open: 10.0, High: 10.60, Low: 9.60, Last: px,
				Volume: 600000, Amount: 6e6,
				Bid: [][2]float64{{9.60, 100}, {9.59, 100}, {9.58, 100}, {9.57, 100}, {9.56, 100}},
				Ask: [][2]float64{{9.61, 1500}, {9.62, 1200}, {9.63, 1000}, {9.64, 900}, {9.65, 800}},
			},
		},
	}

	uc := NewUsecase(repo, snaps, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)

	// Record both historical L2 snapshots (so historical asOf query stays isolated from wall-clock live Redis)
	uc.RecordMicroSnapshot(market.Snapshot{
		Symbol: "600519.SH", Time: t0.Add(48 * time.Minute), AsOf: t0.Add(48 * time.Minute),
		PreClose: 10.0, Last: 9.75, Volume: 590000,
		Bid: [][2]float64{{9.74, 20000}, {9.73, 15000}, {9.72, 12000}, {9.71, 10000}, {9.70, 8000}},
		Ask: [][2]float64{{9.75, 500}, {9.76, 500}, {9.77, 500}, {9.78, 500}, {9.79, 500}},
	})
	uc.RecordMicroSnapshot(snaps.snaps[0])

	rep, err := uc.SymbolMicrostructure(context.Background(), "600519.SH", t0.Add(49*time.Minute+5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Found || rep.BarFreq != "1m" || rep.Degraded {
		t.Fatalf("expected non-degraded 1m+L2 report, got found=%v freq=%s degraded=%v reasons=%v",
			rep.Found, rep.BarFreq, rep.Degraded, rep.DegradeReasons)
	}
	if rep.OFIWOBI.OFI == nil || rep.OFIWOBI.WOBI == nil || *rep.OFIWOBI.Top5OBI >= -0.25 {
		t.Fatalf("expected strongly negative L2 OFI/WOBI/Top5OBI, got %+v", rep.OFIWOBI)
	}
	// 只有 50 分钟样本：给出 VPIN 本身，但不足以谈历史分位。
	if !rep.VPIN.Available || rep.VPIN.VPIN == nil || rep.VPIN.PercentileRank != nil || rep.BarCount != 49 {
		t.Fatalf("expected valid VPIN, got %+v", rep.VPIN)
	}
	if !rep.BOCPD.Available || rep.BOCPD.ChangePointProb == nil {
		t.Fatalf("expected valid BOCPD, got %+v", rep.BOCPD)
	}
	if rep.Window.Code != "morning_relay" {
		t.Fatalf("expected morning_relay at 10:19, got %+v", rep.Window)
	}

	// Concurrent -race stress test on RecordMicroSnapshot + SymbolMicrostructure
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for k := 0; k < 10; k++ {
				uc.RecordMicroSnapshot(market.Snapshot{
					Symbol: "600519.SH",
					Time:   t0.Add(time.Duration(50+id*10+k) * time.Second),
					Last:   9.65,
					Volume: int64(600000 + id*1000 + k*100),
					Bid:    [][2]float64{{9.64, 500}},
					Ask:    [][2]float64{{9.65, 500}},
				})
				_, _ = uc.SymbolMicrostructure(context.Background(), "600519.SH", t0.Add(49*time.Minute+5*time.Second))
			}
		}(g)
	}
	wg.Wait()

	// Degraded path (no snapshots, only 1m bars)
	ucDeg := NewUsecase(repo, &fakeSnaps{}, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)
	repDeg, err := ucDeg.SymbolMicrostructure(context.Background(), "600519.SH", t0.Add(49*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !repDeg.Degraded || !repDeg.OFIWOBI.Degraded || repDeg.OFIWOBI.Source != "1m_bar_approx" {
		t.Fatalf("expected degraded 1m_bar_approx when no L2 snapshots exist, got %+v", repDeg.OFIWOBI)
	}
}

func TestUsecase_SectorRoles_HierarchyAndTransferEntropy(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)

	// Build 30-day return series where SpaceLeader drives Follower with 1-bar lag
	makeBars := func(sym string, rets []float64) []BarRow {
		out := make([]BarRow, 0, len(rets)+1)
		px := 10.0
		out = append(out, BarRow{Bar: market.Bar{Symbol: sym, Time: day.AddDate(0, 0, -len(rets)), Close: px}, Adj: 1})
		for i, r := range rets {
			px = px * math.Exp(r)
			out = append(out, BarRow{Bar: market.Bar{Symbol: sym, Time: day.AddDate(0, 0, -len(rets)+i+1), Close: px}, Adj: 1})
		}
		return out
	}
	n := 35
	leadR := make([]float64, n)
	folR := make([]float64, n)
	for i := 0; i < n; i++ {
		leadR[i] = 0.03*math.Sin(float64(i)*0.95) + 0.02*math.Cos(float64(i)*2.1)
		if i > 0 {
			folR[i] = 0.85*leadR[i-1] + 0.002*math.Sin(float64(i)*3.3)
		}
	}

	repo := &microTestRepo{
		fakeRepo: fakeRepo{
			members: map[string][]string{
				"BK01": {"000001.SZ", "000002.SZ", "600030.SH", "300100.SZ"},
			},
			names: map[string]string{"BK01": "算力芯片"},
			secBasics: []SecurityBasicRow{
				{Code: "000001.SZ", Name: "空间龙A", CircMv: 5e9},
				{Code: "000002.SZ", Name: "换手龙B", CircMv: 8e9},
				{Code: "600030.SH", Name: "趋势中军C", CircMv: 30e9},
				{Code: "300100.SZ", Name: "跟风D", CircMv: 3e9},
			},
		},
		sectorHeatRows: []market.SectorHeat{
			{SectorCode: "BK01", Rank: 1, Heat: 88.5},
		},
		dailyBarsByDay: map[string]map[string]market.DayBar{
			day.Format("2006-01-02"): {
				"000001.SZ": {Symbol: "000001.SZ", Open: 11.0, High: 11.0, Low: 11.0, Close: 11.0, PreClose: 10.0, Volume: 1e7, Amount: 5e8},
				"000002.SZ": {Symbol: "000002.SZ", Open: 10.2, High: 11.0, Low: 10.1, Close: 11.0, PreClose: 10.0, Volume: 1.5e8, Amount: 1.8e9},
				"600030.SH": {Symbol: "600030.SH", Open: 20.1, High: 21.5, Low: 20.0, Close: 21.2, PreClose: 20.0, Volume: 2e8, Amount: 4.2e9},
				"300100.SZ": {Symbol: "300100.SZ", Open: 10.0, High: 10.3, Low: 9.9, Close: 10.15, PreClose: 10.0, Volume: 2e7, Amount: 2e8},
			},
		},
		boardsByDay: map[string][]market.LimitBoard{
			day.Format("2006-01-02"): {
				{Symbol: "000001.SZ", Direction: market.DirUp, Status: market.StatusSealed, LimitPrice: 11.0, Consecutive: 4, OpenCount: 0},
				{Symbol: "000002.SZ", Direction: market.DirUp, Status: market.StatusSealed, LimitPrice: 11.0, Consecutive: 2, OpenCount: 1},
			},
		},
		barsMultiByFreq: map[string]map[string][]BarRow{
			"1d": {
				"000001.SZ": makeBars("000001.SZ", leadR),
				"000002.SZ": makeBars("000002.SZ", folR),
				"600030.SH": makeBars("600030.SH", folR),
				"300100.SZ": makeBars("300100.SZ", folR),
			},
		},
	}

	uc := NewUsecase(repo, &fakeSnaps{}, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)
	rep, err := uc.SectorRoles(context.Background(), day, "", 10, day.Add(15*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Found || rep.Count != 1 {
		t.Fatalf("expected 1 sector classification, got %+v", rep)
	}
	sec := rep.Sectors[0]
	brief, err := uc.ScreenerRoles(context.Background(), day, "", 10, day.Add(15*time.Hour))
	if err != nil || len(brief.Sectors) != 1 || len(brief.Sectors[0].Members) != len(sec.Members) {
		t.Fatalf("screener lost members: %+v, %v", brief, err)
	}
	for i, full := range sec.Members {
		short := brief.Sectors[0].Members[i]
		if short.Symbol != full.Symbol || short.Role != full.Role || short.Score != full.Score ||
			short.ContagionTE != nil || len(short.Warnings) != len(full.Warnings) {
			t.Fatalf("different screener role: %+v vs %+v", short, full)
		}
	}
	if sec.SectorCode != "BK01" || sec.SectorName != "算力芯片" {
		t.Fatalf("unexpected sector metadata: %+v", sec)
	}
	if sec.SpaceLeaderSymbol != "000001.SZ" {
		t.Fatalf("SpaceLeader = %s, want 000001.SZ", sec.SpaceLeaderSymbol)
	}
	if len(sec.TurnoverLeaders) != 1 || sec.TurnoverLeaders[0].Symbol != "000002.SZ" {
		t.Fatalf("TurnoverLeaders = %+v, want 000002.SZ", sec.TurnoverLeaders)
	}
	if len(sec.CapacityCores) != 1 || sec.CapacityCores[0].Symbol != "600030.SH" {
		t.Fatalf("CapacityCores = %+v, want 600030.SH", sec.CapacityCores)
	}
	if len(sec.Followers) != 1 || sec.Followers[0].Symbol != "300100.SZ" {
		t.Fatalf("Followers = %+v, want 300100.SZ", sec.Followers)
	}
	if sec.AvgContagionTE == nil || *sec.AvgContagionTE <= 0.15 {
		t.Fatalf("expected positive AvgContagionTE from BarsMulti, got %v", sec.AvgContagionTE)
	}
}

func TestUsecase_CallAuctionCache_Preserves0915PeakOver200Ticks_AndNoDuplicate(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	at := func(hh, mm, ss int) time.Time {
		return day.Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute + time.Duration(ss)*time.Second)
	}

	repo := &microTestRepo{
		fakeRepo: fakeRepo{
			secBasics: []SecurityBasicRow{{Code: "000001.SZ", Name: "平安银行", CircMv: 2e10}},
		},
	}
	liveTick := market.Snapshot{
		Symbol: "000001.SZ", Time: at(9, 25, 0), PreClose: 10.0, Open: 10.05, Last: 10.05, Amount: 2e7,
		Bid: [][2]float64{{10.05, 100_000}},
	}
	snaps := &syncTestSnaps{snaps: []market.Snapshot{liveTick}}
	uc := NewUsecase(repo, snaps, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)

	// Feed 200 snapshots at 3s intervals across 09:15:00..09:24:57 (far exceeding old cap=40)
	for i := 0; i < 200; i++ {
		ts := at(9, 15, 0).Add(time.Duration(i*3) * time.Second)
		bidPx := 10.10
		bidVol := 150_000.0
		if ts.Before(at(9, 20, 0)) {
			// Huge spoof bid at 09:16:30
			bidPx = 10.90
			bidVol = 2_000_000.0
		} else {
			// Pulled at 09:20:00+, drifting gently down from 10.20 to 10.05
			frac := float64(ts.Sub(at(9, 20, 0))) / float64(5*time.Minute)
			bidPx = 10.20 - 0.15*frac
			bidVol = 200_000.0
		}
		uc.RecordMicroSnapshot(market.Snapshot{
			Symbol: "000001.SZ", Time: ts, PreClose: 10.0, Last: bidPx,
			Bid: [][2]float64{{bidPx, bidVol}},
		})
	}

	// Call twice to verify repeated queries do NOT duplicate snapshots or skew RampSlope
	rep1, err := uc.CallAuctionBoard(context.Background(), day, 10, at(9, 25, 10))
	if err != nil {
		t.Fatal(err)
	}
	rep2, err := uc.CallAuctionBoard(context.Background(), day, 10, at(9, 25, 10))
	if err != nil {
		t.Fatal(err)
	}
	if !rep1.Found || len(rep1.Items) != 1 {
		t.Fatalf("expected 1 auction item, got %+v", rep1)
	}
	it1, it2 := rep1.Items[0], rep2.Items[0]
	if it1.WithdrawTrapRatio == nil || *it1.WithdrawTrapRatio < 0.85 {
		t.Fatalf("09:15-09:20 peak was evicted or lost: WithdrawTrapRatio=%v", it1.WithdrawTrapRatio)
	}
	if it1.Classification != market.AuctionFakeSpoofTrap {
		t.Fatalf("expected FakeSpoofTrap, got %s", it1.Classification)
	}
	if it1.RampSlope == nil || it2.RampSlope == nil || math.Abs(*it1.RampSlope-*it2.RampSlope) > 1e-6 {
		t.Fatalf("repeated CallAuctionBoard skewed RampSlope: first=%v second=%v", it1.RampSlope, it2.RampSlope)
	}
}

func TestUsecase_SymbolMicrostructure_HistoricalTimeTravelNoLeak(t *testing.T) {
	sh := tradecal.Shanghai()
	histDay := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	histAsOf := histDay.Add(10*time.Hour + 5*time.Minute) // 10:05 -> morning_relay
	today := time.Now().In(sh)

	// Repo has 1d bars (including a newer 1d bar at 00:00:00) and live Redis has today's snapshot
	repo := &microTestRepo{
		fakeRepo: fakeRepo{
			basic: StockBasicRow{Name: "贵州茅台", Market: "SH", Found: true},
		},
		barsByFreq: map[string]map[string][]BarRow{
			"1d": {
				"600519.SH": {
					{Bar: market.Bar{Symbol: "600519.SH", Time: histDay.AddDate(0, 0, -2), Open: 1500, High: 1510, Low: 1495, Close: 1505, Volume: 1e6}, Adj: 1},
					{Bar: market.Bar{Symbol: "600519.SH", Time: histDay.AddDate(0, 0, -1), Open: 1505, High: 1520, Low: 1500, Close: 1515, Volume: 1e6}, Adj: 1},
					{Bar: market.Bar{Symbol: "600519.SH", Time: histDay, Open: 1515, High: 1530, Low: 1510, Close: 1525, Volume: 1e6}, Adj: 1},
					// Future bar relative to histAsOf must be filtered out
					{Bar: market.Bar{Symbol: "600519.SH", Time: today.Truncate(24 * time.Hour), Open: 1900, High: 1910, Low: 1890, Close: 1905, Volume: 1e6}, Adj: 1},
				},
			},
		},
	}
	liveSnaps := &syncTestSnaps{
		snaps: []market.Snapshot{
			{
				Symbol: "600519.SH", Time: today, AsOf: today, PreClose: 1900, Last: 1950, Volume: 5e6,
				Bid: [][2]float64{{1949, 1000}}, Ask: [][2]float64{{1950, 1000}},
			},
		},
	}
	uc := NewUsecase(repo, liveSnaps, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)

	rep, err := uc.SymbolMicrostructure(context.Background(), "600519.SH", histAsOf)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.AsOf.Equal(histAsOf) {
		t.Fatalf("historical AsOf clobbered: got %v, want %v", rep.AsOf, histAsOf)
	}
	if rep.Window.Code != "morning_relay" {
		t.Fatalf("historical Window clobbered: got %+v, want morning_relay", rep.Window)
	}
	if rep.SnapshotCount != 0 {
		t.Fatalf("live Redis snapshot leaked into historical query: SnapshotCount=%d", rep.SnapshotCount)
	}
	if rep.BarCount != 3 {
		t.Fatalf("future 1d bar leaked into historical query: BarCount=%d, want 3", rep.BarCount)
	}
}

func TestUsecase_SectorRoles_NoCrossFrequencyMixing(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)

	// SpaceLeader has BOTH 1m (today) and 1d (35 days); Follower ONLY has 1d (35 days, NO 1m).
	// SectorRoles MUST use uniform 1d for BOTH (never pair Leader's 1m with Follower's 1d!).
	makeDaily := func(sym string, rets []float64) []BarRow {
		out := make([]BarRow, 0, len(rets)+1)
		px := 10.0
		out = append(out, BarRow{Bar: market.Bar{Symbol: sym, Time: day.AddDate(0, 0, -len(rets)), Close: px}, Adj: 1})
		for i, r := range rets {
			px *= math.Exp(r)
			out = append(out, BarRow{Bar: market.Bar{Symbol: sym, Time: day.AddDate(0, 0, -len(rets)+i+1), Close: px}, Adj: 1})
		}
		return out
	}
	n := 35
	leadR := make([]float64, n)
	folR := make([]float64, n)
	for i := 0; i < n; i++ {
		leadR[i] = 0.03*math.Sin(float64(i)*0.95) + 0.02*math.Cos(float64(i)*2.1)
		if i > 0 {
			folR[i] = 0.85*leadR[i-1] + 0.002*math.Sin(float64(i)*3.3)
		}
	}
	// Leader 1m bars on today (completely unrelated frequency/timestamps to 1d)
	lead1m := make([]BarRow, 30)
	for i := 0; i < 30; i++ {
		lead1m[i] = BarRow{
			Bar: market.Bar{
				Symbol: "000001.SZ",
				Time:   day.Add(9*time.Hour + time.Duration(30+i)*time.Minute),
				Open:   10.5, High: 11.0, Low: 10.4, Close: 10.5 + float64(i)*0.01, Volume: 10000,
			},
			Adj: 1,
		}
	}

	repo := &microTestRepo{
		fakeRepo: fakeRepo{
			members: map[string][]string{"BK02": {"000001.SZ", "300100.SZ"}},
			names:   map[string]string{"BK02": "半导体"},
			secBasics: []SecurityBasicRow{
				{Code: "000001.SZ", Name: "龙头", CircMv: 6e9},
				{Code: "300100.SZ", Name: "跟风", CircMv: 3e9},
			},
		},
		dailyBarsByDay: map[string]map[string]market.DayBar{
			day.Format("2006-01-02"): {
				"000001.SZ": {Symbol: "000001.SZ", Close: 11.0, PreClose: 10.0, Amount: 6e8},
				"300100.SZ": {Symbol: "300100.SZ", Close: 10.2, PreClose: 10.0, Amount: 2e8},
			},
		},
		boardsByDay: map[string][]market.LimitBoard{
			day.Format("2006-01-02"): {
				{Symbol: "000001.SZ", Direction: market.DirUp, Status: market.StatusSealed, LimitPrice: 11.0, Consecutive: 3},
			},
		},
		barsMultiByFreq: map[string]map[string][]BarRow{
			"1m": {"000001.SZ": lead1m}, // only leader has 1m!
			"1d": {
				"000001.SZ": makeDaily("000001.SZ", leadR),
				"300100.SZ": makeDaily("300100.SZ", folR),
			},
		},
	}

	uc := NewUsecase(repo, &syncTestSnaps{}, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)
	rep, err := uc.SectorRoles(context.Background(), day, "BK02", 5, day.Add(15*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Found || len(rep.Sectors) != 1 || len(rep.Sectors[0].Followers) != 1 {
		t.Fatalf("unexpected sector roles: %+v", rep)
	}
	f := rep.Sectors[0].Followers[0]
	if f.ContagionTE == nil || *f.ContagionTE <= 0.15 {
		t.Fatalf("expected valid uniform-1d ContagionTE (no 1m/1d cross-frequency mixing), got %+v", f)
	}
}

func TestTimedReturnsFromRows_ForwardAdjustedEliminatesExDividendShock(t *testing.T) {
	sh := tradecal.Shanghai()
	base := time.Date(2026, 8, 1, 0, 0, 0, 0, sh)
	// 模拟 10 送 10 除权：第 3 天收盘由 20 骤降至 10，同时后复权因子由 1.0 翻倍至 2.0，真实对数收益应恒为 0
	rows := []BarRow{
		{Bar: market.Bar{Time: base, Open: 20, High: 20, Low: 20, Close: 20}, Adj: 1.0},
		{Bar: market.Bar{Time: base.AddDate(0, 0, 1), Open: 20, High: 20, Low: 20, Close: 20}, Adj: 1.0},
		{Bar: market.Bar{Time: base.AddDate(0, 0, 2), Open: 10, High: 10, Low: 10, Close: 10}, Adj: 2.0},
		{Bar: market.Bar{Time: base.AddDate(0, 0, 3), Open: 10.5, High: 10.5, Low: 10.5, Close: 10.5}, Adj: 2.0},
	}
	trs := timedReturnsFromRows(rows, false)
	if len(trs) != 3 {
		t.Fatalf("expected 3 returns, got %d", len(trs))
	}
	if math.Abs(trs[1].Value) > 1e-9 {
		t.Fatalf("ex-dividend split leaked fake return shock into Transfer Entropy: %.6f", trs[1].Value)
	}
	if math.Abs(trs[2].Value-math.Log(10.5/10.0)) > 1e-6 {
		t.Fatalf("post-split normal return distorted: %.6f", trs[2].Value)
	}
}

func TestInferPrevSealType_TailSeal(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 14, 0, 0, 0, 0, sh)
	tailBoard := market.LimitBoard{
		Symbol: "000001.SZ", Status: market.StatusSealed, LimitPrice: 11.0,
		FirstSealAt: day.Add(14*time.Hour + 25*time.Minute), OpenCount: 0,
	}
	bar := market.DayBar{Open: 10.2, High: 11.0, Low: 10.1, Close: 11.0}
	if got := inferPrevSealType(tailBoard, true, bar, true, 1); got != market.SealTypeTailSeal {
		t.Fatalf("14:25 seal must classify as tail_seal, got %q", got)
	}
}

func TestSymbolMicrostructure_ADVVPINBucketAndCapitalDivergence(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	t0 := day.Add(9*time.Hour + 30*time.Minute)

	bars := make([]BarRow, 0, 30)
	px := 10.0
	for i := 0; i < 30; i++ {
		o := px
		px += 0.02
		bars = append(bars, BarRow{
			Bar: market.Bar{
				Symbol: "000001.SZ", Time: t0.Add(time.Duration(i) * time.Minute),
				Open: o, High: px + 0.05, Low: o - 0.01, Close: px,
				Volume: 20_000, Amount: 20_000 * px,
			},
			Adj: 1, PreClose: 10.0,
		})
	}
	repo := &microTestRepo{
		fakeRepo:   fakeRepo{basic: StockBasicRow{Found: true, Name: "平安银行"}},
		barsByFreq: map[string]map[string][]BarRow{"1m": {"000001.SZ": bars}},
	}
	uc := NewUsecase(repo, &syncTestSnaps{}, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)
	// 注入带 MA5Volume=500_000 的引擎，期望 VPIN 桶容校准为 MA5Volume/50 = 10_000
	eng := market.NewEngine(day, market.EngineConfig{})
	eng.Load(market.StockInfo{Symbol: "000001.SZ", Adj: 1, MA5Volume: 500_000}, nil)
	uc.mu.Lock()
	uc.engine = eng
	uc.mu.Unlock()

	rep, err := uc.SymbolMicrostructure(context.Background(), "000001.SZ", t0.Add(30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !rep.VPIN.Available || rep.VPIN.BucketVolume == nil || math.Abs(*rep.VPIN.BucketVolume-10_000) > 1e-6 {
		t.Fatalf("expected ADV-derived VPIN BucketVolume=10000 (MA5/50), got %+v", rep.VPIN)
	}
	if !rep.CapitalDivergence.Available || rep.CapitalDivergence.VWAP == nil || rep.CapitalDivergence.DivergenceScore == nil {
		t.Fatalf("expected CapitalDivergence populated in SymbolMicrostructureReport, got %+v", rep.CapitalDivergence)
	}
}
