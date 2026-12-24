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

// baselineSeries 构造长度为 n、均值 0、标准差约 1 的基线序列，末尾追加 latest 以得到精确 Z-Score。
func baselineSeries(latest float64) []float64 {
	// 20 个交替 ±1.0（均值=0，标准差=1.0），加上 latest 后 Z-Score 精确等于 latest。
	seq := make([]float64, 0, 21)
	for i := 0; i < 10; i++ {
		seq = append(seq, -1.0, 1.0)
	}
	seq = append(seq, latest)
	return seq
}

func TestComputeInnerRegime5StatesAndHMMSmoothing(t *testing.T) {
	// 1. 强热潮特征 -> hot
	stageHot, probsHot := ComputeInnerRegime(InnerRegimeInput{
		LimitUpCnt:       ptrInt(110),
		LimitDownCnt:     ptrInt(2),
		BrokenRate:       ptrFloat(0.15),
		PrevLimitPremium: ptrFloat(0.048),
		MaxStreak:        ptrInt(8),
		AdvanceRatio:     ptrFloat(0.80),
	}, nil)
	if stageHot != RegimeStageHot {
		t.Fatalf("hot input got stage=%q probs=%v", stageHot, probsHot)
	}
	var sum float64
	for _, p := range probsHot {
		sum += p
	}
	if math.Abs(sum-1.0) > 1e-2 {
		t.Fatalf("hmm_probs must sum to 1, got %v (%v)", sum, probsHot)
	}

	// 2. 强冰点特征 -> ice
	stageIce, probsIce := ComputeInnerRegime(InnerRegimeInput{
		LimitUpCnt:       ptrInt(12),
		LimitDownCnt:     ptrInt(55),
		BrokenRate:       ptrFloat(0.50),
		PrevLimitPremium: ptrFloat(-0.04),
		MaxStreak:        ptrInt(2),
		AdvanceRatio:     ptrFloat(0.18),
	}, nil)
	if stageIce != RegimeStageIce {
		t.Fatalf("ice input got stage=%q probs=%v", stageIce, probsIce)
	}

	// 3. 退潮特征 -> fade
	stageFade, _ := ComputeInnerRegime(InnerRegimeInput{
		LimitUpCnt:       ptrInt(34),
		LimitDownCnt:     ptrInt(24),
		BrokenRate:       ptrFloat(0.52),
		PrevLimitPremium: ptrFloat(-0.018),
		MaxStreak:        ptrInt(3),
		TurnoverCrowdP90: ptrFloat(0.90),
		AdvanceRatio:     ptrFloat(0.30),
	}, probsHot)
	if stageFade != RegimeStageFade {
		t.Fatalf("fade input after hot got stage=%q", stageFade)
	}

	// 4. HMM 平滑：在强 warm 先验下，单指标轻微抖动（其他指标缺失）不会剧烈跳变到 ice
	warmPrior := map[string]float64{
		RegimeStageIce: 0.02, RegimeStageRecover: 0.10, RegimeStageWarm: 0.78, RegimeStageHot: 0.06, RegimeStageFade: 0.04,
	}
	stageSmooth, _ := ComputeInnerRegime(InnerRegimeInput{
		LimitUpCnt: ptrInt(52),
	}, warmPrior)
	if stageSmooth != RegimeStageWarm {
		t.Fatalf("HMM smoothing should keep warm on mild single-metric wobble, got %q", stageSmooth)
	}

	// 5. 全缺数时概率分布合法且不崩溃
	stageEmpty, probsEmpty := ComputeInnerRegime(InnerRegimeInput{}, nil)
	if stageEmpty == "" || len(probsEmpty) != 5 {
		t.Fatalf("empty input stage=%q probs=%v", stageEmpty, probsEmpty)
	}
}

func TestComputeStructuralScissors(t *testing.T) {
	sc := ComputeStructuralScissors(ScissorsInput{
		CSI300Pct:      ptrFloat(0.015),
		CSI2000Pct:     ptrFloat(-0.025),
		DividendPct:    ptrFloat(0.010),
		Star50Pct:      ptrFloat(-0.020),
		SectorAmounts:  []float64{500, 300, 200, 100, 100}, // total=1200, top3 shares: 5/12, 3/12, 2/12
		BroadETFVolRat: []float64{2.2, 1.8},
	})
	if sc.CSI300VsCSI2000 == nil || math.Abs(*sc.CSI300VsCSI2000-0.04) > 1e-4 {
		t.Fatalf("csi300_vs_csi2000=%v", sc.CSI300VsCSI2000)
	}
	if sc.DividendVsStar == nil || math.Abs(*sc.DividendVsStar-0.03) > 1e-4 {
		t.Fatalf("dividend_vs_star=%v", sc.DividendVsStar)
	}
	wantHHI := math.Pow(500.0/1200.0, 2) + math.Pow(300.0/1200.0, 2) + math.Pow(200.0/1200.0, 2)
	if sc.Top3SectorHHI == nil || math.Abs(*sc.Top3SectorHHI-wantHHI) > 1e-3 {
		t.Fatalf("top3_sector_hhi=%v want=%v", sc.Top3SectorHHI, wantHHI)
	}
	if sc.BroadETFVolSupport == nil || math.Abs(*sc.BroadETFVolSupport-2.0) > 1e-4 {
		t.Fatalf("broad_etf_vol_support=%v", sc.BroadETFVolSupport)
	}

	// 缺失输入保持 nil（没取到 != 0）
	empty := ComputeStructuralScissors(ScissorsInput{CSI300Pct: ptrFloat(0.01)})
	if empty.CSI300VsCSI2000 != nil || empty.DividendVsStar != nil || empty.Top3SectorHHI != nil || empty.BroadETFVolSupport != nil {
		t.Fatalf("missing inputs must yield nil scissors, got %+v", empty)
	}
}

func TestComputeGRAI4BucketsAndMissingDiscipline(t *testing.T) {
	// 全风险厌恶场景：VIX/MOVE 飙升、US10Y/DXY 飙升、USDCNH 贬值 + A50/HXC/HSTECH 大跌、油金运价飙升 + 铜跌
	riskOff := ComputeGRAI(map[string][]float64{
		"VIX":    baselineSeries(2.5),
		"MOVE":   baselineSeries(2.0),
		"US10Y":  baselineSeries(2.0),
		"DXY":    baselineSeries(1.8),
		"USDCNH": baselineSeries(2.2),
		"A50":    baselineSeries(-2.4),
		"HXC":    baselineSeries(-2.0),
		"HSTECH": baselineSeries(-2.2),
		"CL":     baselineSeries(2.0),
		"XAU":    baselineSeries(1.8),
		"HG":     baselineSeries(-1.8),
		"SCFI":   baselineSeries(2.0),
	})
	if riskOff.GRAIZScore == nil || *riskOff.GRAIZScore >= -1.8 {
		t.Fatalf("expected strongly negative GRAI Z-Score, got %v (buckets=%v)", riskOff.GRAIZScore, riskOff.Buckets)
	}
	if riskOff.CNOffshoreZScore == nil || *riskOff.CNOffshoreZScore >= -2.0 {
		t.Fatalf("expected strongly negative CN offshore Z-Score, got %v", riskOff.CNOffshoreZScore)
	}
	if len(riskOff.Buckets) != 4 {
		t.Fatalf("expected all 4 buckets populated, got %v", riskOff.Buckets)
	}
	// 铜金比应由 COPPER 与 GOLD 自动派生
	if _, ok := riskOff.AssetZScores["COPPER_GOLD"]; !ok {
		t.Fatalf("expected derived COPPER_GOLD z-score")
	}

	// 没取到 != 0：空序列或样本不足 5 个时返回 nil，绝不编造 0
	missing := ComputeGRAI(map[string][]float64{
		"VIX": {1.0, 2.0, 3.0}, // 样本不足
	})
	if missing.GRAIZScore != nil || missing.CNOffshoreZScore != nil || len(missing.Alerts) != 0 {
		t.Fatalf("insufficient data must stay nil, got %+v", missing)
	}
}

func TestCrossAssetSixBreakdownAlerts(t *testing.T) {
	hasAlert := func(alerts []CrossAssetAlert, code string) bool {
		for _, a := range alerts {
			if a.Code == code {
				return true
			}
		}
		return false
	}

	// 1. 黄金 + 实际利率同涨
	r1 := ComputeGRAI(map[string][]float64{
		"XAU":   baselineSeries(1.6),
		"US10Y": baselineSeries(1.5),
	})
	if !hasAlert(r1.Alerts, "gold_real_rate_co_surge") {
		t.Fatalf("missing gold_real_rate_co_surge: %+v", r1.Alerts)
	}

	// 2. 原油涨 + 铜跌
	r2 := ComputeGRAI(map[string][]float64{
		"OIL":    baselineSeries(1.8),
		"COPPER": baselineSeries(-1.5),
	})
	if !hasAlert(r2.Alerts, "oil_up_copper_down") {
		t.Fatalf("missing oil_up_copper_down: %+v", r2.Alerts)
	}

	// 3. 美股科技涨 + A50/CNH 跌
	r3 := ComputeGRAI(map[string][]float64{
		"NDX":    baselineSeries(1.4),
		"A50":    baselineSeries(-1.6),
		"USDCNH": baselineSeries(1.3),
	})
	if !hasAlert(r3.Alerts, "us_tech_up_cn_offshore_down") {
		t.Fatalf("missing us_tech_up_cn_offshore_down: %+v", r3.Alerts)
	}

	// 4. 美元走弱 + 离岸人民币逆势贬值
	r4 := ComputeGRAI(map[string][]float64{
		"DXY":    baselineSeries(-1.2),
		"USDCNH": baselineSeries(1.4),
	})
	if !hasAlert(r4.Alerts, "dxy_down_cnh_weak") {
		t.Fatalf("missing dxy_down_cnh_weak: %+v", r4.Alerts)
	}

	// 5. 债市 MOVE 飙升 + 股市 VIX 钝化
	r5 := ComputeGRAI(map[string][]float64{
		"MOVE": baselineSeries(2.1),
		"VIX":  baselineSeries(-0.1),
	})
	if !hasAlert(r5.Alerts, "bond_vol_equity_calm_divergence") {
		t.Fatalf("missing bond_vol_equity_calm_divergence: %+v", r5.Alerts)
	}

	// 6. 航运运价 SCFI + 原油同步飙升
	r6 := ComputeGRAI(map[string][]float64{
		"SCFI": baselineSeries(2.0),
		"WTI":  baselineSeries(1.7),
	})
	if !hasAlert(r6.Alerts, "freight_oil_spike_risk_off") {
		t.Fatalf("missing freight_oil_spike_risk_off: %+v", r6.Alerts)
	}

	// 正常温和行情：6 大告警均不误报
	calm := ComputeGRAI(map[string][]float64{
		"VIX":    baselineSeries(-0.2),
		"MOVE":   baselineSeries(0.1),
		"US10Y":  baselineSeries(0.2),
		"DXY":    baselineSeries(0.1),
		"USDCNH": baselineSeries(-0.1),
		"A50":    baselineSeries(0.4),
		"NDX":    baselineSeries(0.5),
		"OIL":    baselineSeries(0.2),
		"GOLD":   baselineSeries(0.1),
		"COPPER": baselineSeries(0.3),
		"SCFI":   baselineSeries(0.1),
	})
	if len(calm.Alerts) != 0 {
		t.Fatalf("calm market must trigger 0 alerts, got %+v", calm.Alerts)
	}
}

func TestOverlayStateAndSuggestedMaxPos(t *testing.T) {
	// Normal
	ovN, posN := ClassifyOverlayAndMaxPos(RegimeStageWarm, ptrInt(3), ptrFloat(0.005), nil, GRAIResult{GRAIZScore: ptrFloat(0.4)})
	if ovN != OverlayNormal || posN == nil || *posN != 0.90 {
		t.Fatalf("normal overlay=(%q, %v)", ovN, posN)
	}

	// Risk-Off (GRAI <= -1.5)
	ovR, posR := ClassifyOverlayAndMaxPos(RegimeStageWarm, ptrInt(8), ptrFloat(0.01), nil, GRAIResult{GRAIZScore: ptrFloat(-1.7)})
	if ovR != OverlayRiskOff || posR == nil || *posR > 0.50 {
		t.Fatalf("risk_off overlay=(%q, %v) want <=0.50", ovR, posR)
	}

	// Crisis Shock via limit-down stampede >= 50
	ovC1, posC1 := ClassifyOverlayAndMaxPos(RegimeStageHot, ptrInt(55), ptrFloat(0.03), nil, GRAIResult{})
	if ovC1 != OverlayCrisisShock || posC1 == nil || *posC1 > 0.20 {
		t.Fatalf("crisis_shock limit-down overlay=(%q, %v) want <=0.20", ovC1, posC1)
	}

	// Crisis Shock via geopolitical ACT score >= 85
	ovC2, posC2 := ClassifyOverlayAndMaxPos(RegimeStageWarm, ptrInt(5), nil, ptrFloat(88), GRAIResult{})
	if ovC2 != OverlayCrisisShock || posC2 == nil || *posC2 > 0.20 {
		t.Fatalf("crisis_shock geo overlay=(%q, %v) want <=0.20", ovC2, posC2)
	}

	// Crisis Shock via >= 2 critical cross-asset alerts
	ovC3, posC3 := ClassifyOverlayAndMaxPos(RegimeStageWarm, nil, nil, nil, GRAIResult{
		Alerts: []CrossAssetAlert{
			{Code: "gold_real_rate_co_surge", Severity: "critical"},
			{Code: "freight_oil_spike_risk_off", Severity: "critical"},
		},
	})
	if ovC3 != OverlayCrisisShock || posC3 == nil || *posC3 > 0.20 {
		t.Fatalf("crisis_shock critical alerts overlay=(%q, %v) want <=0.20", ovC3, posC3)
	}
}

func TestSyncLhbSeatProfilesClassificationAndMinSample(t *testing.T) {
	repo := &fakeRepo{}
	uc := NewUsecase(repo, &fakeSnaps{}, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)
	wHigh, aHigh := 0.72, 0.031
	wLow, aLow := 0.50, 0.010

	err := uc.SyncLhbSeatProfiles(context.Background(), time.Now(), []SeatStatRow{
		{Seat: "机构专用", Sample: 12, WinRateT1: &wHigh, AvgRetT1: &aHigh},
		{Seat: "东方财富证券股份有限公司拉萨团结路第二证券营业部", Sample: 20, WinRateT1: &wLow, AvgRetT1: &aLow},
		{Seat: "中国国际金融股份有限公司上海分公司", Sample: 15, WinRateT1: &wLow, AvgRetT1: &aLow},
		{Seat: "国泰君安证券股份有限公司南京太平南路证券营业部", Sample: 2, WinRateT1: &wHigh, AvgRetT1: &aHigh}, // 样本 < 3
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(repo.seatProfiles) != 4 {
		t.Fatalf("got %d profiles", len(repo.seatProfiles))
	}
	byName := map[string]LhbSeatProfile{}
	for _, p := range repo.seatProfiles {
		byName[p.SeatName] = p
	}
	if byName["机构专用"].SeatTag != SeatProfileInstitution || byName["机构专用"].WinRateT1 == nil {
		t.Fatalf("inst profile=%+v", byName["机构专用"])
	}
	if byName["东方财富证券股份有限公司拉萨团结路第二证券营业部"].SeatTag != SeatProfileLasa {
		t.Fatalf("lasa profile=%+v", byName["东方财富证券股份有限公司拉萨团结路第二证券营业部"])
	}
	if byName["中国国际金融股份有限公司上海分公司"].SeatTag != SeatProfileQuant {
		t.Fatalf("quant profile=%+v", byName["中国国际金融股份有限公司上海分公司"])
	}
	hm := byName["国泰君安证券股份有限公司南京太平南路证券营业部"]
	if hm.SeatTag != SeatProfileHotMoney || hm.WinRateT1 != nil || hm.AvgPremiumT1 != nil {
		t.Fatalf("sample < 3 must keep win_rate_t1/avg_premium_t1 nil, got %+v", hm)
	}
}

func TestBuildRegimeSnapshotOpenPremiumFlatVsMissing(t *testing.T) {
	now := time.Date(2026, 12, 24, 9, 30, 0, 0, time.UTC)
	repo := &fakeRepo{
		premiumRows: []PremiumRow{
			// 真实平开 0%（Open > 0 && BaseClose > 0）：必须计入均价分母
			{Symbol: "600001.SH", BaseClose: 10.0, Open: 10.0, OpenPremium: 0.0, HasClose: false},
			// 高开 +6%：计入分子分母
			{Symbol: "600002.SH", BaseClose: 10.0, Open: 10.6, OpenPremium: 0.06, HasClose: false},
			// 开盘价缺失（Open == 0）：严守「没取到 != 0」，不计入分母
			{Symbol: "600003.SH", BaseClose: 10.0, Open: 0.0, OpenPremium: 0.0, HasClose: false},
		},
	}
	uc := NewUsecase(repo, &fakeSnaps{}, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)
	snap, hasInput, err := uc.buildRegimeSnapshot(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if !hasInput {
		t.Fatal("expected hasInput=true")
	}
	// (0.0 + 0.06) / 2 = 0.03（若错误跳过平开则变成 0.06；若错误把缺失当 0 则变成 0.02）
	if snap.PrevLimitPremium == nil || math.Abs(*snap.PrevLimitPremium-0.03) > 1e-6 {
		t.Fatalf("PrevLimitPremium=%v want 0.03", snap.PrevLimitPremium)
	}

	// 仅存在缺失开盘价的行时，PrevLimitPremium 必须保持 nil（没取到 != 0）
	repoOnlyMissing := &fakeRepo{
		premiumRows: []PremiumRow{
			{Symbol: "600003.SH", BaseClose: 10.0, Open: 0.0, OpenPremium: 0.0, HasClose: false},
		},
	}
	ucMiss := NewUsecase(repoOnlyMissing, &fakeSnaps{}, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)
	snapMiss, _, err := ucMiss.buildRegimeSnapshot(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if snapMiss.PrevLimitPremium != nil {
		t.Fatalf("all-missing open rows must keep PrevLimitPremium nil, got %v", *snapMiss.PrevLimitPremium)
	}
}

func TestBuildRegimeSnapshot_UsesLiveSnapshotsForIntradayScissors(t *testing.T) {
	sh := tradecal.Shanghai()
	now := time.Date(2026, 9, 15, 10, 30, 0, 0, sh) // 开盘后 61 分钟
	day := market.DateOf(now)

	// 历史 1d 日线为旧 T-1 数值（CSI300 -1%, CSI2000 +1%, 510300.SH 前 5 日日均量 1_000_000）
	histBars := make([]BarRow, 5)
	for i := 0; i < 5; i++ {
		histBars[i] = BarRow{Bar: market.Bar{Symbol: "510300.SH", Time: day.AddDate(0, 0, -(5 - i)), Close: 4.0, Volume: 1_000_000}, PreClose: 4.0}
	}
	repo := &fakeRepo{
		barsMulti: map[string][]BarRow{
			"000300.SH":  {{Bar: market.Bar{Time: day.AddDate(0, 0, -1), Close: 3960}, PreClose: 4000}}, // -1%
			"932000.CSI": {{Bar: market.Bar{Time: day.AddDate(0, 0, -1), Close: 2020}, PreClose: 2000}}, // +1%
			"510300.SH":  histBars,
		},
	}
	// 当日实时快照：CSI300 +2.0%、CSI2000 -1.0% -> 大小盘剪刀差应为 +0.03（而非旧日线 -0.02）
	// 510300.SH 开盘 61 分钟成交 508_333 股，期望量比 ≈ 508333 / (1e6 * 61/240) ≈ 2.0
	snaps := &fakeSnaps{
		snaps: []market.Snapshot{
			{Symbol: "000300.SH", Time: now, AsOf: now, PreClose: 4000, Last: 4080, Volume: 100},
			{Symbol: "932000.CSI", Time: now, AsOf: now, PreClose: 2000, Last: 1980, Volume: 100},
			{Symbol: "510300.SH", Time: now, AsOf: now, PreClose: 4.0, Last: 4.05, Volume: 508_333},
		},
	}
	uc := NewUsecase(repo, snaps, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)
	snap, _, err := uc.buildRegimeSnapshot(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if snaps.getManyCalls == 0 {
		t.Fatal("expected buildRegimeSnapshot to query snaps.GetMany during intraday")
	}
	if snap.StructuralScissors.CSI300VsCSI2000 == nil || math.Abs(*snap.StructuralScissors.CSI300VsCSI2000-0.03) > 1e-4 {
		t.Fatalf("expected live CSI300VsCSI2000=+0.03, got %v", snap.StructuralScissors.CSI300VsCSI2000)
	}
	if snap.StructuralScissors.BroadETFVolSupport == nil || *snap.StructuralScissors.BroadETFVolSupport < 1.9 || *snap.StructuralScissors.BroadETFVolSupport > 2.1 {
		t.Fatalf("expected live intraday BroadETFVolSupport ~2.0, got %v", snap.StructuralScissors.BroadETFVolSupport)
	}
}
