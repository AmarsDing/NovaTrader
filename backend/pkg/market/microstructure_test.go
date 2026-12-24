package market

import (
	"math"
	"testing"
	"time"

	"server/pkg/tradecal"
)

func TestComputeWOBIAndMultiLevelOFI_Exact(t *testing.T) {
	sh := tradecal.Shanghai()
	t0 := time.Date(2026, 9, 15, 9, 35, 0, 0, sh)
	prev := Snapshot{
		Symbol: "600519.SH",
		Time:   t0,
		Bid: [][2]float64{
			{10.00, 1000},
			{9.99, 800},
			{9.98, 600},
			{9.97, 500},
			{9.96, 400},
		},
		Ask: [][2]float64{
			{10.01, 200},
			{10.02, 200},
			{10.03, 200},
			{10.04, 200},
			{10.05, 200},
		},
	}
	// Verify WOBI exact weights alpha = [0.40, 0.25, 0.15, 0.12, 0.08]
	wobi, top5, lvls := ComputeWOBI(prev.Bid, prev.Ask)
	if wobi == nil || top5 == nil || lvls != 5 {
		t.Fatalf("expected valid 5-level WOBI, got wobi=%v top5=%v lvls=%d", wobi, top5, lvls)
	}
	wantWOBI := 0.40*(800.0/1200.0) + 0.25*(600.0/1000.0) + 0.15*(400.0/800.0) + 0.12*(300.0/700.0) + 0.08*(200.0/600.0)
	if math.Abs(*wobi-wantWOBI) > 1e-3 {
		t.Fatalf("WOBI = %.4f, want %.4f", *wobi, wantWOBI)
	}
	wantTop5 := (3300.0 - 1000.0) / (3300.0 + 1000.0)
	if math.Abs(*top5-wantTop5) > 1e-3 {
		t.Fatalf("Top5OBI = %.4f, want %.4f", *top5, wantTop5)
	}

	// Next snapshot: bid1 steps up to 10.01 (+1200), ask1 steps up to 10.02 (-200 -> e_a = -200, so OFI_1 = +1400)
	curr := Snapshot{
		Symbol: "600519.SH",
		Time:   t0.Add(3 * time.Second),
		Bid: [][2]float64{
			{10.01, 1200},
			{10.00, 900},
			{9.99, 700},
			{9.98, 500},
			{9.97, 400},
		},
		Ask: [][2]float64{
			{10.02, 300},
			{10.03, 300},
			{10.04, 300},
			{10.05, 300},
			{10.06, 300},
		},
	}
	norm, raw, l1, used := ComputeMultiLevelOFI(prev, curr)
	if norm == nil || raw == nil || l1 == nil || used != 5 {
		t.Fatalf("expected valid multi-level OFI, got norm=%v raw=%v l1=%v used=%d", norm, raw, l1, used)
	}
	if math.Abs(*l1-1400.0) > 1e-2 {
		t.Fatalf("L1 OFI = %.2f, want 1400.00", *l1)
	}
	if *norm <= 0 || *raw <= 0 {
		t.Fatalf("expected strongly positive OFI on upward book sweep, got norm=%v raw=%v", *norm, *raw)
	}

	// ComputeOFIWOBI with L2 snapshots must NOT be degraded
	res := ComputeOFIWOBI([]Snapshot{prev, curr}, nil)
	if !res.Available || res.Degraded || res.Source != "orderbook_5l" {
		t.Fatalf("expected non-degraded orderbook_5l result, got %+v", res)
	}
	if res.OFI == nil || res.WOBI == nil || res.Top5OBI == nil {
		t.Fatalf("expected non-nil OFI/WOBI/Top5OBI, got %+v", res)
	}
}

func TestComputeOFIWOBI_DegradedAndMissing(t *testing.T) {
	sh := tradecal.Shanghai()
	base := time.Date(2026, 9, 15, 9, 30, 0, 0, sh)

	// No snapshots, no bars -> nil (missing != 0)
	empty := ComputeOFIWOBI(nil, nil)
	if empty.Available || !empty.Degraded || empty.OFI != nil || empty.WOBI != nil || empty.Top5OBI != nil {
		t.Fatalf("missing inputs must yield nil pointers and Available=false, got %+v", empty)
	}

	// No orderbook snapshots, strong buying 1m bars -> Degraded=true with positive approx OFI/WOBI
	var bars []Bar
	for i := 0; i < 10; i++ {
		px := 10.0 + float64(i)*0.05
		bars = append(bars, Bar{
			Symbol: "000001.SZ",
			Time:   base.Add(time.Duration(i) * time.Minute),
			Open:   px,
			High:   px + 0.08,
			Low:    px - 0.01,
			Close:  px + 0.075, // near high -> CLV near +1
			Volume: 50000,
			Amount: 50000 * px,
		})
	}
	deg := ComputeOFIWOBI(nil, bars)
	if !deg.Available || !deg.Degraded || deg.Source != "1m_bar_approx" {
		t.Fatalf("expected degraded 1m_bar_approx, got %+v", deg)
	}
	if deg.OFI == nil || *deg.OFI <= 0.5 || deg.WOBI == nil || *deg.WOBI <= 0.5 {
		t.Fatalf("expected positive degraded OFI/WOBI for strong buying bars, got ofi=%v wobi=%v", deg.OFI, deg.WOBI)
	}
}

func TestComputeVPIN_ToxicityAndMissing(t *testing.T) {
	// Too few bars -> nil
	miss := ComputeVPIN([]Bar{{Close: 10, Volume: 100}}, VPINConfig{})
	if miss.Available || miss.VPIN != nil || miss.PercentileRank != nil {
		t.Fatalf("expected nil VPIN for insufficient bars, got %+v", miss)
	}

	// Build 60 bars: first 45 balanced oscillation (low toxicity), last 15 sharp one-sided selloff (high toxicity)
	sh := tradecal.Shanghai()
	t0 := time.Date(2026, 9, 15, 9, 30, 0, 0, sh)
	var bars []Bar
	px := 20.0
	for i := 0; i < 45; i++ {
		delta := 0.02
		if i%2 == 1 {
			delta = -0.02
		}
		open := px
		px += delta
		bars = append(bars, Bar{
			Symbol: "300750.SZ",
			Time:   t0.Add(time.Duration(i) * time.Minute),
			Open:   open,
			High:   math.Max(open, px) + 0.01,
			Low:    math.Min(open, px) - 0.01,
			Close:  px,
			Volume: 10000,
		})
	}
	for i := 45; i < 65; i++ {
		open := px
		px -= 0.12 // steep one-sided toxic dumping
		bars = append(bars, Bar{
			Symbol: "300750.SZ",
			Time:   t0.Add(time.Duration(i) * time.Minute),
			Open:   open,
			High:   open,
			Low:    px,
			Close:  px,
			Volume: 25000,
		})
	}
	res := ComputeVPIN(bars, VPINConfig{WindowBuckets: 10, MinBuckets: 5})
	if !res.Available || res.VPIN == nil || res.PercentileRank == nil {
		t.Fatalf("expected valid VPIN result, got %+v", res)
	}
	if *res.VPIN <= 0.45 {
		t.Fatalf("expected elevated VPIN during one-sided selloff, got %.4f", *res.VPIN)
	}
	if *res.PercentileRank < 85.0 {
		t.Fatalf("expected high VPIN percentile rank (>85), got %.2f", *res.PercentileRank)
	}
}

func TestDetectFakeBreakout(t *testing.T) {
	sh := tradecal.Shanghai()
	t0 := time.Date(2026, 9, 15, 10, 0, 0, 0, sh)
	var bars []Bar
	for i := 0; i < 20; i++ {
		bars = append(bars, Bar{
			Time:   t0.Add(time.Duration(i) * time.Minute),
			Open:   10.0,
			High:   10.30,
			Low:    9.95,
			Close:  10.15,
			Volume: 10000,
		})
	}
	// Latest bar pierces new 20-bar high at 10.55 then fades to 10.22
	bars = append(bars, Bar{
		Time:   t0.Add(20 * time.Minute),
		Open:   10.20,
		High:   10.55,
		Low:    10.18,
		Close:  10.22,
		Volume: 35000,
	})

	obi := -0.48
	cancel := 4.2
	vpinPct := 95.5
	ofi := -0.35
	sig := DetectFakeBreakout(FakeBreakoutInput{
		Bars:               bars,
		LookbackN:          20,
		Top5OBI:            &obi,
		OFI:                &ofi,
		CancelToTradeRatio: &cancel,
		VPINPercentile:     &vpinPct,
	})
	if !sig.Detected || !sig.NewHigh {
		t.Fatalf("expected fake breakout to be detected, got %+v", sig)
	}
	if sig.Confidence < 0.80 || len(sig.Reasons) < 3 {
		t.Fatalf("expected high confidence and >=3 reasons, got %+v", sig)
	}

	// Genuine breakout: positive OBI, low cancel, moderate VPIN -> NOT detected
	posOBI := 0.55
	lowCancel := 0.8
	modVPIN := 55.0
	genuine := DetectFakeBreakout(FakeBreakoutInput{
		Bars:               bars,
		LookbackN:          20,
		Top5OBI:            &posOBI,
		CancelToTradeRatio: &lowCancel,
		VPINPercentile:     &modVPIN,
	})
	if genuine.Detected {
		t.Fatalf("genuine breakout should not trigger fake breakout: %+v", genuine)
	}
}

func TestEWMACUSUMAndBOCPD_RegimeShift(t *testing.T) {
	// Stationary low-noise regime followed by sharp downward regime shift
	series := make([]float64, 0, 50)
	for i := 0; i < 35; i++ {
		v := 0.0005
		if i%2 == 0 {
			v = -0.0005
		}
		series = append(series, v)
	}
	// Check stationary baseline before shift
	cusumQuiet := ComputeEWMACUSUM(series, EWMACUSUMConfig{})
	bocpdQuiet := ComputeBOCPD(series, BOCPDConfig{HazardLambda: 30})
	if !cusumQuiet.Available || cusumQuiet.DriftDetected {
		t.Fatalf("quiet series should not detect drift: %+v", cusumQuiet)
	}
	if !bocpdQuiet.Available || bocpdQuiet.ChangePointProb == nil || *bocpdQuiet.ChangePointProb > 0.30 {
		t.Fatalf("quiet series BOCPD P_cp should be low, got %+v", bocpdQuiet)
	}

	// Inject abrupt structural shift (sharp negative drift)
	shifted := append([]float64(nil), series...)
	shifted = append(shifted, -0.025, -0.032)

	cusumShift := ComputeEWMACUSUM(shifted, EWMACUSUMConfig{})
	bocpdShift := ComputeBOCPD(shifted, BOCPDConfig{HazardLambda: 30})
	if !cusumShift.DriftDetected || cusumShift.Direction != "down" {
		t.Fatalf("expected downward EWMA-CUSUM drift detection, got %+v", cusumShift)
	}
	if !bocpdShift.Available || bocpdShift.ChangePointProb == nil {
		t.Fatalf("expected valid BOCPD after shift, got %+v", bocpdShift)
	}
	if *bocpdShift.ChangePointProb <= *bocpdQuiet.ChangePointProb+0.30 || *bocpdShift.ChangePointProb < 0.50 {
		t.Fatalf("BOCPD P_cp should spike on regime break: quiet=%.4f shifted=%.4f", *bocpdQuiet.ChangePointProb, *bocpdShift.ChangePointProb)
	}
	if *bocpdShift.ChangePointProb < 0 || *bocpdShift.ChangePointProb > 1 {
		t.Fatalf("BOCPD P_cp out of [0,1]: %.4f", *bocpdShift.ChangePointProb)
	}

	// Insufficient samples -> nil
	shortC := ComputeEWMACUSUM([]float64{0.01, -0.01}, EWMACUSUMConfig{})
	shortB := ComputeBOCPD([]float64{0.01, -0.01}, BOCPDConfig{})
	if shortC.Available || shortC.MaxCUSUM != nil || shortB.Available || shortB.ChangePointProb != nil {
		t.Fatalf("short series must return nil metrics")
	}
}

func TestAnalyzeCallAuction_Classifications(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	at := func(hh, mm, ss int) time.Time {
		return day.Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute + time.Duration(ss)*time.Second)
	}

	// Case 1: FakeSpoofTrap (9:15-9:20 huge fake bid pulled at 9:20:05)
	spoofSnaps := []Snapshot{
		{Symbol: "000001.SZ", Time: at(9, 18, 0), PreClose: 10.0, Last: 11.0, Bid: [][2]float64{{11.0, 2_000_000}}},
		{Symbol: "000001.SZ", Time: at(9, 20, 5), PreClose: 10.0, Last: 10.3, Bid: [][2]float64{{10.3, 300_000}}},
		{Symbol: "000001.SZ", Time: at(9, 24, 55), PreClose: 10.0, Last: 10.1, Bid: [][2]float64{{10.1, 200_000}}},
		{Symbol: "000001.SZ", Time: at(9, 25, 0), PreClose: 10.0, Open: 10.05, Last: 10.05, Amount: 2e7},
	}
	spoof := AnalyzeCallAuction(CallAuctionMicroInput{
		Symbol:       "000001.SZ",
		PreClose:     10.0,
		PrevAmount:   5e8,
		PrevSealType: SealTypeRotationalSeal,
		Snapshots:    spoofSnaps,
		OpenSnapshot: &spoofSnaps[3],
	})
	if spoof.Classification != AuctionFakeSpoofTrap {
		t.Fatalf("expected FakeSpoofTrap, got %+v", spoof)
	}
	if spoof.WithdrawTrapRatio == nil || *spoof.WithdrawTrapRatio < 0.80 {
		t.Fatalf("expected high WithdrawTrapRatio (>0.80), got %v", spoof.WithdrawTrapRatio)
	}
	if spoof.RampSlope == nil || *spoof.RampSlope >= 0 {
		t.Fatalf("expected negative RampSlope, got %v", spoof.RampSlope)
	}

	// Case 2: SuperExpectedWeakToStrong (yesterday broken board, today opens +4.5% with strong ramp & explosion)
	prevTR := 28.0
	w2sSnaps := []Snapshot{
		{Symbol: "002230.SZ", Time: at(9, 19, 0), PreClose: 20.0, Last: 20.3, Bid: [][2]float64{{20.3, 500_000}}},
		{Symbol: "002230.SZ", Time: at(9, 20, 5), PreClose: 20.0, Last: 20.4, Bid: [][2]float64{{20.4, 480_000}}},
		{Symbol: "002230.SZ", Time: at(9, 22, 30), PreClose: 20.0, Last: 20.7, Bid: [][2]float64{{20.7, 600_000}}},
		{Symbol: "002230.SZ", Time: at(9, 24, 55), PreClose: 20.0, Last: 20.9, Bid: [][2]float64{{20.9, 900_000}}},
		{Symbol: "002230.SZ", Time: at(9, 25, 0), PreClose: 20.0, Open: 20.9, Last: 20.9, Amount: 1.5e8},
	}
	w2s := AnalyzeCallAuction(CallAuctionMicroInput{
		Symbol:       "002230.SZ",
		PreClose:     20.0,
		PrevAmount:   1.0e9,
		PrevSealType: SealTypeBrokenSeal,
		PrevTurnover: &prevTR,
		Snapshots:    w2sSnaps,
		OpenSnapshot: &w2sSnaps[4],
	})
	if w2s.Classification != AuctionSuperExpectedWeakToStrong {
		t.Fatalf("expected SuperExpectedWeakToStrong, got %+v", w2s)
	}
	if w2s.GapSurprise == nil || *w2s.GapSurprise < 6.0 {
		t.Fatalf("expected large positive GapSurprise (>6%%), got %v", w2s.GapSurprise)
	}
	if w2s.ExplosionRatio == nil || math.Abs(*w2s.ExplosionRatio-0.15) > 1e-3 {
		t.Fatalf("expected ExplosionRatio 0.15, got %v", w2s.ExplosionRatio)
	}
	if w2s.RampSlope == nil || *w2s.RampSlope <= 0.3 {
		t.Fatalf("expected positive RampSlope, got %v", w2s.RampSlope)
	}

	// Case 3: UnderperformingTrap (yesterday one-word limit-up, today opens only +2.0%)
	owTR := 1.2
	pct := 2.0
	amt := 3e7
	under := AnalyzeCallAuction(CallAuctionMicroInput{
		Symbol:          "600000.SH",
		PreClose:        10.0,
		PrevAmount:      2e8,
		PrevSealType:    SealTypeOneWord,
		PrevTurnover:    &owTR,
		PrevConsecutive: 3,
		AuctionPct:      &pct,
		AuctionAmount:   &amt,
	})
	if under.Classification != AuctionUnderperformingTrap {
		t.Fatalf("expected UnderperformingTrap, got %+v", under)
	}
	if under.GapSurprise == nil || *under.GapSurprise > -5.0 {
		t.Fatalf("expected deep negative GapSurprise, got %v", under.GapSurprise)
	}
	if under.WithdrawTrapRatio != nil || under.RampSlope != nil || !under.Degraded {
		t.Fatalf("without 09:15-09:25 snapshots, WithdrawTrapRatio & RampSlope must be nil and Degraded=true: %+v", under)
	}
}

func TestTransferEntropy_DirectionalLeadLag(t *testing.T) {
	// Leader drives Follower with 1-bar lag: follower[t+1] = 0.85*leader[t] + small noise
	n := 80
	leader := make([]float64, n)
	follower := make([]float64, n)
	for i := 0; i < n; i++ {
		// Deterministic pseudo-random multi-frequency return sequence
		leader[i] = math.Sin(float64(i)*0.9) + 0.7*math.Cos(float64(i)*2.3)
		if i > 0 {
			follower[i] = 0.9*leader[i-1] + 0.05*math.Sin(float64(i)*3.7)
		}
	}
	te := ComputeTransferEntropy(leader, follower, 3)
	if !te.Available || te.TE == nil || te.ReverseTE == nil || te.NetTE == nil || te.NormalizedTE == nil {
		t.Fatalf("expected valid TransferEntropy, got %+v", te)
	}
	if *te.TE <= 0.30 {
		t.Fatalf("expected strong Leader->Follower TE (>0.30 bits), got %.4f", *te.TE)
	}
	if *te.NetTE <= 0 {
		t.Fatalf("expected positive NetTE confirming Leader leads Follower, got TE=%.4f RevTE=%.4f NetTE=%.4f", *te.TE, *te.ReverseTE, *te.NetTE)
	}

	// Short series -> nil
	short := ComputeTransferEntropy([]float64{1, 2, 3}, []float64{1, 2, 3}, 3)
	if short.Available || short.TE != nil {
		t.Fatalf("expected nil TE for short series, got %+v", short)
	}
}

func TestClassifySectorRoles_FourRolesAndWarnings(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	p := func(v float64) *float64 { return &v }

	// Construct leader-driven return series for contagion TE
	n := 40
	leaderRet := make([]float64, n)
	followRet := make([]float64, n)
	for i := 0; i < n; i++ {
		leaderRet[i] = math.Sin(float64(i)*1.1) + 0.6*math.Cos(float64(i)*2.1)
		if i > 0 {
			followRet[i] = 0.85*leaderRet[i-1] + 0.05*math.Sin(float64(i)*4.3)
		}
	}

	inputs := []SectorRoleInput{
		{
			Symbol: "000001.SZ", Name: "空间龙头",
			PctChg: p(10.0), Amount: p(6e8), FloatMV: p(4e9), TurnoverRate: p(1.8),
			Consecutive: 5, UpStatus: StatusSealed, OneWord: true, FirstSealAt: day.Add(9*time.Hour + 30*time.Minute),
			Returns: leaderRet,
		},
		{
			Symbol: "000002.SZ", Name: "换手人气龙",
			PctChg: p(10.0), Amount: p(1.8e9), FloatMV: p(8e9), TurnoverRate: p(22.5),
			Consecutive: 3, UpStatus: StatusSealed, OneWord: false, FirstSealAt: day.Add(10*time.Hour + 5*time.Minute),
			Returns: followRet,
		},
		{
			Symbol: "600030.SH", Name: "趋势中军",
			PctChg: p(6.2), Amount: p(4.5e9), FloatMV: p(28e9), TurnoverRate: p(12.0),
			Consecutive: 0, UpStatus: "",
			Returns: followRet,
		},
		{
			Symbol: "300100.SZ", Name: "跟风小票",
			PctChg: p(1.8), Amount: p(2.5e8), FloatMV: p(3e9), TurnoverRate: p(6.0),
			Consecutive: 0, UpStatus: "",
			Returns: followRet,
		},
	}

	out := ClassifySectorRoles("BK001", "人工智能", inputs)
	if out.SpaceLeaderSymbol != "000001.SZ" {
		t.Fatalf("SpaceLeaderSymbol = %q, want 000001.SZ", out.SpaceLeaderSymbol)
	}
	if len(out.SpaceLeaders) != 1 || out.SpaceLeaders[0].Role != RoleSpaceLeader {
		t.Fatalf("unexpected SpaceLeaders: %+v", out.SpaceLeaders)
	}
	if len(out.TurnoverLeaders) != 1 || out.TurnoverLeaders[0].Symbol != "000002.SZ" {
		t.Fatalf("expected 000002.SZ as TurnoverLeader, got %+v", out.TurnoverLeaders)
	}
	if len(out.CapacityCores) != 1 || out.CapacityCores[0].Symbol != "600030.SH" {
		t.Fatalf("expected 600030.SH as CapacityCore, got %+v", out.CapacityCores)
	}
	if len(out.Followers) != 1 || out.Followers[0].Symbol != "300100.SZ" {
		t.Fatalf("expected 300100.SZ as Follower, got %+v", out.Followers)
	}
	// Follower MUST carry explicit "退潮期禁入" warning
	hasFadeWarn := false
	for _, w := range out.Followers[0].Warnings {
		if w == "退潮期禁入" {
			hasFadeWarn = true
		}
	}
	if !hasFadeWarn {
		t.Fatalf("Follower must carry 退潮期禁入 warning, got %+v", out.Followers[0].Warnings)
	}
	if out.AvgContagionTE == nil || *out.AvgContagionTE <= 0.2 {
		t.Fatalf("expected positive sector AvgContagionTE, got %v", out.AvgContagionTE)
	}
	if out.Followers[0].ContagionTE == nil || *out.Followers[0].ContagionTE <= 0.2 {
		t.Fatalf("expected positive follower ContagionTE, got %v", out.Followers[0].ContagionTE)
	}
}

func TestIntradayWindowTag_SevenWindows(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	cases := []struct {
		hh, mm int
		code   string
		idx    int
	}{
		{9, 18, "call_auction", 1},
		{9, 27, "auction_lock", 2},
		{9, 45, "open_rush", 3},
		{10, 30, "morning_relay", 4},
		{13, 25, "afternoon_reopen", 5},
		{14, 15, "tail_divergence", 6},
		{14, 50, "closing_game", 7},
		{12, 0, "midday_break", 0},
		{8, 45, "pre_market", 0},
		{16, 0, "after_hours", 0},
	}
	for _, tc := range cases {
		w := IntradayWindowTag(day.Add(time.Duration(tc.hh)*time.Hour + time.Duration(tc.mm)*time.Minute))
		if w.Code != tc.code || w.WindowIndex != tc.idx {
			t.Fatalf("at %02d:%02d got %+v, want code=%s idx=%d", tc.hh, tc.mm, w, tc.code, tc.idx)
		}
	}
}

func TestBOCPD_NoPhantomSpikeAtMaxRunLength_CausalPrior_InformativeInstantCP(t *testing.T) {
	// 1. 260-bar stationary series exceeding MaxRunLength=50 and 200 must have ZERO phantom spike at boundary.
	stat := make([]float64, 260)
	for i := range stat {
		stat[i] = 0.0005 * math.Sin(float64(i)*1.3)
	}
	res50 := ComputeBOCPD(stat, BOCPDConfig{HazardLambda: 30, MaxRunLength: 50})
	if !res50.Available || len(res50.ProbSeries) != len(stat) {
		t.Fatalf("unexpected BOCPD output: %+v", res50)
	}
	for i := 45; i < len(res50.ProbSeries); i++ {
		if res50.ProbSeries[i] > 0.35 {
			t.Fatalf("phantom changepoint spike at bar %d (MaxRunLength=50): P_cp=%.4f", i, res50.ProbSeries[i])
		}
	}
	res200 := ComputeBOCPD(stat, BOCPDConfig{HazardLambda: 30, MaxRunLength: 200})
	for i := 195; i < len(res200.ProbSeries); i++ {
		if res200.ProbSeries[i] > 0.35 {
			t.Fatalf("phantom changepoint spike at bar %d (MaxRunLength=200): P_cp=%.4f", i, res200.ProbSeries[i])
		}
	}

	// 2. InstantCPProb = P(r_t = 1 | x_{1:t}) must be data-driven (not constant H=1/30=0.0333).
	quiet := make([]float64, 30)
	for i := range quiet {
		if i%2 == 0 {
			quiet[i] = 0.0004
		} else {
			quiet[i] = -0.0004
		}
	}
	resQuiet := ComputeBOCPD(quiet, BOCPDConfig{HazardLambda: 30})
	shifted := append(append([]float64(nil), quiet...), -0.030)
	resShift := ComputeBOCPD(shifted, BOCPDConfig{HazardLambda: 30})
	if resQuiet.InstantCPProb == nil || resShift.InstantCPProb == nil {
		t.Fatalf("expected non-nil InstantCPProb")
	}
	if *resShift.InstantCPProb <= *resQuiet.InstantCPProb+0.25 || *resShift.InstantCPProb < 0.35 {
		t.Fatalf("InstantCPProb should spike on shift bar: quiet=%.4f shift=%.4f", *resQuiet.InstantCPProb, *resShift.InstantCPProb)
	}

	// 3. Strict causality: zero-variance prefix must NOT peek at future outliers.
	flatPrefix := make([]float64, 20) // all 0.0
	withFutureShock := append(append([]float64(nil), flatPrefix...), 0.25, -0.30, 0.40, -0.35)
	rA := ComputeBOCPD(flatPrefix, BOCPDConfig{HazardLambda: 30, AutoPrior: true})
	rB := ComputeBOCPD(withFutureShock, BOCPDConfig{HazardLambda: 30, AutoPrior: true})
	for i := 0; i < len(flatPrefix); i++ {
		if math.Abs(rA.ProbSeries[i]-rB.ProbSeries[i]) > 1e-9 {
			t.Fatalf("lookahead bias detected at bar %d: prefix-only=%.6f vs with-future=%.6f", i, rA.ProbSeries[i], rB.ProbSeries[i])
		}
	}
}

func TestVPIN_FlatSeriesNilRank_AndOvernightGapContinuity(t *testing.T) {
	sh := tradecal.Shanghai()
	t0 := time.Date(2026, 9, 15, 9, 30, 0, 0, sh)

	// 1. Completely flat bars (zero toxicity, VPIN=0.0000) -> PercentileRank MUST be nil (never 100.0!)
	flatBars := make([]Bar, 40)
	for i := range flatBars {
		flatBars[i] = Bar{
			Symbol: "600000.SH",
			Time:   t0.Add(time.Duration(i) * time.Minute),
			Open:   10.0, High: 10.0, Low: 10.0, Close: 10.0,
			Volume: 10000,
		}
	}
	flatVPIN := ComputeVPIN(flatBars, VPINConfig{WindowBuckets: 10, MinBuckets: 5})
	if !flatVPIN.Available || flatVPIN.VPIN == nil || *flatVPIN.VPIN != 0 {
		t.Fatalf("expected Available=true VPIN=0 on flat bars, got %+v", flatVPIN)
	}
	if flatVPIN.PercentileRank != nil {
		t.Fatalf("degenerate zero-spread flat VPIN must have PercentileRank=nil, got %.2f", *flatVPIN.PercentileRank)
	}

	// FakeBreakout with low absolute VPIN (0.05) must NOT trigger even if PercentileRank is artificially high
	obi := -0.50
	cancel := 4.5
	lowAbsVPIN := 0.05
	highPct := 99.0
	breakBars := make([]Bar, 21)
	for i := 0; i < 20; i++ {
		breakBars[i] = Bar{Time: t0.Add(time.Duration(i) * time.Minute), Open: 10, High: 10.1, Low: 9.9, Close: 10, Volume: 1000}
	}
	breakBars[20] = Bar{Time: t0.Add(20 * time.Minute), Open: 10, High: 10.5, Low: 9.9, Close: 10.05, Volume: 2000}
	fb := DetectFakeBreakout(FakeBreakoutInput{
		Bars: breakBars, LookbackN: 20, Top5OBI: &obi, CancelToTradeRatio: &cancel,
		VPIN: &lowAbsVPIN, VPINPercentile: &highPct,
	})
	if fb.Detected {
		t.Fatalf("low absolute VPIN (0.05) should not trip fake-breakout toxicity gate: %+v", fb)
	}

	// 2. Multi-day 1m bars with huge +10% overnight gap: LogReturnsFromBars & VPIN must use Close-Open on day boundary
	day1 := time.Date(2026, 9, 15, 14, 40, 0, 0, sh)
	day2 := time.Date(2026, 9, 16, 9, 30, 0, 0, sh)
	var multiDay []Bar
	for i := 0; i < 20; i++ {
		px := 10.0 + float64(i%2)*0.02
		multiDay = append(multiDay, Bar{
			Time: day1.Add(time.Duration(i) * time.Minute),
			Open: px, High: px + 0.02, Low: px - 0.02, Close: px, Volume: 10000,
		})
	}
	// Overnight +10% gap to 11.00, then flat intraday trading on day 2
	for i := 0; i < 20; i++ {
		px := 11.0 + float64(i%2)*0.02
		multiDay = append(multiDay, Bar{
			Time: day2.Add(time.Duration(i) * time.Minute),
			Open: px, High: px + 0.02, Low: px - 0.02, Close: px, Volume: 10000,
		})
	}
	rets := LogReturnsFromBars(multiDay)
	for i, r := range rets {
		if math.Abs(r) > 0.01 {
			t.Fatalf("overnight gap leaked into intraday LogReturnsFromBars[%d] = %.4f", i, r)
		}
	}
}

func TestTransferEntropy_TimestampAlignmentWithSuspensionGap(t *testing.T) {
	sh := tradecal.Shanghai()
	base := time.Date(2026, 8, 1, 0, 0, 0, 0, sh)
	n := 60
	leader := make([]TimedReturn, 0, n)
	follower := make([]TimedReturn, 0, n)
	leadVals := make([]float64, n)
	for i := 0; i < n; i++ {
		ts := base.AddDate(0, 0, i)
		v := math.Sin(float64(i)*0.9) + 0.7*math.Cos(float64(i)*2.3)
		leadVals[i] = v
		leader = append(leader, TimedReturn{Time: ts, Value: v})
		// Simulate 4 suspension days missing from follower
		if i == 10 || i == 11 || i == 25 || i == 26 {
			continue
		}
		fv := 0.0
		if i > 0 {
			fv = 0.9*leadVals[i-1] + 0.04*math.Sin(float64(i)*3.7)
		}
		follower = append(follower, TimedReturn{Time: ts, Value: fv})
	}
	aligned := ComputeAlignedTransferEntropy(leader, follower, 3)
	if !aligned.Available || aligned.TE == nil || aligned.NetTE == nil {
		t.Fatalf("expected valid aligned TE, got %+v", aligned)
	}
	if aligned.Samples != n-4 {
		t.Fatalf("aligned samples = %d, want %d", aligned.Samples, n-4)
	}
	if *aligned.TE <= 0.25 || *aligned.NetTE <= 0 {
		t.Fatalf("expected strong positive aligned TE & NetTE despite suspension gaps, got %+v", aligned)
	}
}

func TestOFIWOBI_MissingLevel1IsNil_AndCallAuctionMissingRampIsDegraded(t *testing.T) {
	sh := tradecal.Shanghai()
	t0 := time.Date(2026, 9, 15, 9, 35, 0, 0, sh)
	// Level 0 empty ({0,0}), levels 1..2 populated -> Level1OFI MUST be nil (missing != 0)
	s1 := Snapshot{
		Symbol: "600519.SH", Time: t0,
		Bid: [][2]float64{{0, 0}, {9.99, 500}, {9.98, 400}},
		Ask: [][2]float64{{0, 0}, {10.02, 300}, {10.03, 300}},
	}
	s2 := Snapshot{
		Symbol: "600519.SH", Time: t0.Add(3 * time.Second),
		Bid: [][2]float64{{0, 0}, {9.99, 800}, {9.98, 500}},
		Ask: [][2]float64{{0, 0}, {10.02, 200}, {10.03, 200}},
	}
	res := ComputeOFIWOBI([]Snapshot{s1, s2}, nil)
	if !res.Available || res.OFI == nil {
		t.Fatalf("expected valid OFI from deeper levels, got %+v", res)
	}
	if res.Level1OFI != nil {
		t.Fatalf("Level1OFI must be nil when level-0 is absent, got %.4f", *res.Level1OFI)
	}

	// AnalyzeCallAuction with 09:18 and 09:20:05 only (1 point in 09:20-09:25 -> RampSlope==nil) -> Degraded MUST be true
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	at := func(hh, mm, ss int) time.Time {
		return day.Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute + time.Duration(ss)*time.Second)
	}
	a := AnalyzeCallAuction(CallAuctionMicroInput{
		Symbol:   "000001.SZ",
		PreClose: 10.0,
		Snapshots: []Snapshot{
			{Symbol: "000001.SZ", Time: at(9, 18, 0), PreClose: 10.0, Last: 10.5, Bid: [][2]float64{{10.5, 500_000}}},
			{Symbol: "000001.SZ", Time: at(9, 20, 5), PreClose: 10.0, Last: 10.5, Bid: [][2]float64{{10.5, 480_000}}},
		},
	})
	if a.RampSlope != nil || !a.Degraded {
		t.Fatalf("missing RampSlope must mark Degraded=true, got %+v", a)
	}
}

func TestExpectedCallAuctionGapBoardAndPhaseScaling(t *testing.T) {
	// 20cm 创业板昨日一字板：预期应缩放为 16.0%（而非 10cm 硬编码 8.0%）
	exp20, ok := ExpectedCallAuctionGapBoard(SealTypeOneWord, nil, 1, 0.20, "")
	if !ok || math.Abs(exp20-16.0) > 1e-6 {
		t.Fatalf("20cm one-word expected gap = %.2f, want 16.0", exp20)
	}
	// 30cm 北交所昨日早盘强封：4.5 * 3 = 13.5%
	exp30, ok := ExpectedCallAuctionGapBoard(SealTypeEarlySeal, nil, 1, 0.30, "")
	if !ok || math.Abs(exp30-13.5) > 1e-6 {
		t.Fatalf("30cm early-seal expected gap = %.2f, want 13.5", exp30)
	}
	// 前日 ICE 冰点折价 vs HOT 高潮溢价
	expIce, _ := ExpectedCallAuctionGapBoard(SealTypeEarlySeal, nil, 1, 0.10, PhaseIce)
	expHot, _ := ExpectedCallAuctionGapBoard(SealTypeEarlySeal, nil, 1, 0.10, PhaseHot)
	if !(expIce < 4.5 && expHot > 4.5) {
		t.Fatalf("phase adjustment wrong: ice=%.2f hot=%.2f", expIce, expHot)
	}
	// 尾盘偷袭板预期应低于换手板
	expTail, ok := ExpectedCallAuctionGapBoard(SealTypeTailSeal, nil, 1, 0.10, "")
	expRot, _ := ExpectedCallAuctionGapBoard(SealTypeRotationalSeal, nil, 1, 0.10, "")
	if !ok || expTail >= expRot {
		t.Fatalf("tail_seal expected gap (%.2f) should be < rotational_seal (%.2f)", expTail, expRot)
	}

	// 关键回归验证：20cm 一字板今日仅高开 +10.5%，绝不能误判为 SuperExpectedWeakToStrong，必须是 UnderperformingTrap！
	pct := 10.5
	res := AnalyzeCallAuction(CallAuctionMicroInput{
		Symbol:       "300750.SZ",
		PreClose:     10.0,
		UpLimit:      12.0, // 自动推断 20cm
		PrevSealType: SealTypeOneWord,
		AuctionPct:   &pct,
	})
	if res.LimitRatio != 0.20 {
		t.Fatalf("expected inferred LimitRatio=0.20, got %v", res.LimitRatio)
	}
	if res.Classification != AuctionUnderperformingTrap {
		t.Fatalf("20cm one-word opening +10.5%% must be UnderperformingTrap, got %+v", res)
	}
	if res.GapSurprise == nil || *res.GapSurprise >= -4.0 {
		t.Fatalf("expected deep negative GapSurprise on 20cm one-word +10.5%%, got %v", res.GapSurprise)
	}
}

func TestAnalyzeCallAuction_StrictAnchor_MultiLevelWithdraw_AskWall_AndWeakToStrongScore(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	at := func(hh, mm, ss int) time.Time {
		return day.Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute + time.Duration(ss)*time.Second)
	}

	// 1. 严格 09:20:01+ 锚点选择：存在 09:20:00（未撤完的旧高买单）与 09:20:11（真实撤单后低买单），
	// 旧逻辑按 abs(sec-09:20:05) 会误选 09:20:00（dist=5 < dist=6），新逻辑必须选 09:20:11！
	snapsAnchor := []Snapshot{
		{
			Symbol: "000001.SZ", Time: at(9, 18, 0), PreClose: 10.0, Last: 10.9,
			Bid: [][2]float64{{10.9, 1_000_000}, {10.89, 800_000}, {10.88, 600_000}},
		},
		{
			Symbol: "000001.SZ", Time: at(9, 20, 0), PreClose: 10.0, Last: 10.9,
			Bid: [][2]float64{{10.9, 980_000}, {10.89, 780_000}, {10.88, 580_000}}, // 09:20:00 滞留旧帧
		},
		{
			Symbol: "000001.SZ", Time: at(9, 20, 11), PreClose: 10.0, Last: 10.2,
			Bid: [][2]float64{{10.2, 150_000}, {10.19, 80_000}, {10.18, 50_000}}, // 真实撤单后留存帧
		},
		{
			Symbol: "000001.SZ", Time: at(9, 24, 55), PreClose: 10.0, Last: 10.1,
			Bid: [][2]float64{{10.1, 120_000}},
		},
		{
			Symbol: "000001.SZ", Time: at(9, 25, 0), PreClose: 10.0, Open: 10.1, Last: 10.1, Amount: 2e7,
		},
	}
	spoof := AnalyzeCallAuction(CallAuctionMicroInput{
		Symbol: "000001.SZ", PreClose: 10.0, PrevAmount: 5e8, PrevSealType: SealTypeRotationalSeal,
		Snapshots: snapsAnchor, OpenSnapshot: &snapsAnchor[4],
	})
	if spoof.Classification != AuctionFakeSpoofTrap {
		t.Fatalf("expected FakeSpoofTrap via 09:20:11 anchor, got %+v", spoof)
	}
	if spoof.WithdrawTrapRatio == nil || *spoof.WithdrawTrapRatio < 0.80 {
		t.Fatalf("expected WithdrawTrapRatio > 0.80 (must not pick 09:20:00 frame), got %v", spoof.WithdrawTrapRatio)
	}
	if spoof.BidDepthWithdrawRatio == nil || *spoof.BidDepthWithdrawRatio < 0.80 {
		t.Fatalf("expected BidDepthWithdrawRatio > 0.80, got %v", spoof.BidDepthWithdrawRatio)
	}
	if spoof.IndicativeGapDrop == nil || math.Abs(*spoof.IndicativeGapDrop-7.0) > 0.1 {
		t.Fatalf("expected IndicativeGapDrop ~7.0%%, got %v", spoof.IndicativeGapDrop)
	}

	// 2. 弱转强综合评分 + 卖一压单撤离（AskWithdrawRatio）：昨日炸板 + 今日高开 +4.5% + 爆量 + 卖一压单撤离 85%
	prevTR := 26.0
	volRatio := 10.0
	w2sSnaps := []Snapshot{
		{
			Symbol: "002230.SZ", Time: at(9, 18, 30), PreClose: 20.0, Last: 20.2,
			Bid: [][2]float64{{20.2, 400_000}}, Ask: [][2]float64{{20.2, 2_000_000}}, // 假压单
		},
		{
			Symbol: "002230.SZ", Time: at(9, 20, 5), PreClose: 20.0, Last: 20.4,
			Bid: [][2]float64{{20.4, 380_000}}, Ask: [][2]float64{{20.4, 250_000}}, // 压单撤离
		},
		{
			Symbol: "002230.SZ", Time: at(9, 24, 55), PreClose: 20.0, Last: 20.9,
			Bid: [][2]float64{{20.9, 800_000}}, Ask: [][2]float64{{20.9, 100_000}},
		},
		{
			Symbol: "002230.SZ", Time: at(9, 25, 0), PreClose: 20.0, Open: 20.9, Last: 20.9, Amount: 1.5e8,
		},
	}
	w2s := AnalyzeCallAuction(CallAuctionMicroInput{
		Symbol: "002230.SZ", PreClose: 20.0, PrevAmount: 1e9, PrevSealType: SealTypeBrokenSeal,
		PrevTurnover: &prevTR, AuctionVolRatio: &volRatio,
		Snapshots: w2sSnaps, OpenSnapshot: &w2sSnaps[3],
	})
	if w2s.AskWithdrawRatio == nil || *w2s.AskWithdrawRatio < 0.80 {
		t.Fatalf("expected high AskWithdrawRatio (>0.80), got %v", w2s.AskWithdrawRatio)
	}
	if w2s.WeakToStrongScore == nil || *w2s.WeakToStrongScore < 80 || *w2s.WeakToStrongScore > 100 {
		t.Fatalf("expected high WeakToStrongScore in [80,100], got %v", w2s.WeakToStrongScore)
	}
	if spoof.WeakToStrongScore == nil || *spoof.WeakToStrongScore >= 30 {
		t.Fatalf("spoof WeakToStrongScore should be penalized (<30), got %v", spoof.WeakToStrongScore)
	}

	// 3. AuctionMicroFactors 遵循「没取到 ≠ 0」：nil 字段不落键
	mf := AuctionMicroFactors(w2s)
	for _, key := range []string{"withdraw_trap_ratio", "ask_withdraw_ratio", "ramp_slope", "gap_surprise", "weak_to_strong_score"} {
		if _, ok := mf[key]; !ok {
			t.Fatalf("AuctionMicroFactors missing %s: %v", key, mf)
		}
	}
	emptyMF := AuctionMicroFactors(CallAuctionAnalysis{Symbol: "600000.SH"})
	if len(emptyMF) != 0 {
		t.Fatalf("empty CallAuctionAnalysis must produce empty micro factors, got %v", emptyMF)
	}
}

func TestComputeIntradayCapitalDivergence_BearishBlockSpreadAndSealDecay(t *testing.T) {
	sh := tradecal.Shanghai()
	t0 := time.Date(2026, 9, 15, 9, 30, 0, 0, sh)

	// 构造 16 根 1m K 线：价格整体拉升站上 VWAP，但后半段大单放量柱（>=2x 中位数）全部冲高回落收在低位（CLV 极负）
	var bars []Bar
	px := 10.0
	for i := 0; i < 8; i++ {
		o := px
		px += 0.04
		bars = append(bars, Bar{
			Time: t0.Add(time.Duration(i) * time.Minute),
			Open: o, High: px + 0.01, Low: o, Close: px,
			Volume: 10_000, Amount: 10_000 * px,
		})
	}
	for i := 8; i < 16; i++ {
		o := px
		px += 0.01
		// 脉冲放量柱收在全柱下沿（拉高派发指纹：High 冲高，Close 贴近 Low，且成交额 >= 3x 常态柱）
		bars = append(bars, Bar{
			Time: t0.Add(time.Duration(i) * time.Minute),
			Open: o, High: px + 0.12, Low: px - 0.01, Close: px,
			Volume: 40_000, Amount: 40_000 * px,
		})
	}

	// 涨停封单连续快照：10:00 封单 2200 万 -> 10:02 骤降至 660 万（累计衰减 70%，35%/分 -> 触发炸板预警）
	snaps := []Snapshot{
		{Symbol: "000001.SZ", Time: t0.Add(30 * time.Minute), Last: 11.0, Bid: [][2]float64{{11.0, 2_000_000}}, Ask: nil},
		{Symbol: "000001.SZ", Time: t0.Add(31 * time.Minute), Last: 11.0, Bid: [][2]float64{{11.0, 1_200_000}}, Ask: nil},
		{Symbol: "000001.SZ", Time: t0.Add(32 * time.Minute), Last: 11.0, Bid: [][2]float64{{11.0, 600_000}}, Ask: nil},
	}

	res := ComputeIntradayCapitalDivergence(IntradayCapitalDivergenceInput{
		Bars:      bars,
		Snapshots: snaps,
		UpLimit:   11.0,
		LookbackN: 20,
	})
	if !res.Available || !res.BearishDivergence {
		t.Fatalf("expected BearishDivergence on rally with heavy negative-CLV block bars, got %+v", res)
	}
	if res.BlockImpulseFlow == nil || *res.BlockImpulseFlow >= -0.3 || res.BlockRetailSpread == nil || *res.BlockRetailSpread >= -0.5 {
		t.Fatalf("expected strongly negative BlockImpulseFlow & BlockRetailSpread, got blk=%v ret=%v spread=%v",
			res.BlockImpulseFlow, res.RetailBaselineFlow, res.BlockRetailSpread)
	}
	if !res.AtLimitUp || !res.ImminentBreakWarn || res.SealDecayRate == nil || *res.SealDecayRate < 30.0 {
		t.Fatalf("expected AtLimitUp + ImminentBreakWarn + SealDecayRate>=30%%/min, got %+v", res)
	}

	// 样本不足保持 nil（没取到 != 0）
	empty := ComputeIntradayCapitalDivergence(IntradayCapitalDivergenceInput{})
	if empty.Available || empty.DivergenceScore != nil || empty.SealDecayRate != nil {
		t.Fatalf("empty input must yield nil pointers, got %+v", empty)
	}
}
