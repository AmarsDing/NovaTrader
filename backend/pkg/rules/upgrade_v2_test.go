package rules

import (
	"math"
	"testing"
	"time"
)

// ==================== 1. PriceParams 跨日止盈与近涨停逻辑 ====================

func TestPriceCrossDayTakeProfitAndNearLimitUp(t *testing.T) {
	p := DefaultPrice()
	s := firstBoardSnap() // prev=11.00, up=12.10, down=9.90, ATR≈0.2571

	// Case 1: 常规入场 11.45，止盈 11.45 + 3*ATR = 12.22 > up(12.10)，严禁截断到 12.10
	lv, err := p.Buy(s, 11.45)
	if err != nil {
		t.Fatalf("buy 11.45: %v", err)
	}
	if lv.TakeProfit != 12.22 || lv.EntryHigh != 11.51 {
		t.Fatalf("unexpected normal levels: %+v", lv)
	}

	// Case 2: 近涨停入场 11.95（距 12.10 为 1.24% <= 3%），允许 EntryHigh=up=12.10，
	// TakeProfit = max(11.95+3*0.2571=12.72, 11.95*1.15=13.7425) = 13.74
	lv, err = p.Buy(s, 11.95)
	if err != nil {
		t.Fatalf("buy 11.95: %v", err)
	}
	if lv.EntryHigh != 12.10 || lv.TakeProfit != 13.74 {
		t.Fatalf("near limit-up levels=%+v, want high=12.10 take=13.74", lv)
	}
	if !(lv.StopLoss < lv.EntryLow && lv.EntryLow <= lv.Entry && lv.Entry <= lv.EntryHigh && lv.EntryHigh < lv.TakeProfit) {
		t.Fatalf("level invariant broken: %+v", lv)
	}

	// Case 3: 高波动创业板近涨停，TakeATR*atr > entry*0.15 时取前者
	highVol := firstBoardSnap()
	highVol.Symbol = "300750.SZ" // 20% limit: prev=11.00, up=13.20
	for i := range highVol.Bars {
		highVol.Bars[i].High += 1.2
		highVol.Bars[i].Low -= 1.2
	}
	lv, err = p.Buy(highVol, 13.00)
	if err != nil {
		t.Fatalf("buy high vol 300750: %v", err)
	}
	wantMin := math.Round(13.00*1.15*100) / 100
	if lv.EntryHigh != 13.20 || lv.TakeProfit < wantMin || lv.TakeProfit <= lv.LimitUp {
		t.Fatalf("high vol near limit-up levels=%+v", lv)
	}
}

// ==================== 2. 14 组短线因子缺失不为零纪律 ====================

func TestShortlineFactorsMissingNotZero(t *testing.T) {
	allKeys := []string{
		FactorPromo12, FactorPromo23, FactorPromoHigh,
		FactorPrevTierRedRate, FactorPrevTierAvgRet, FactorLadderHasGap,
		FactorSectorLimitCount, FactorIsSectorLeader,
		FactorFirstSealMinute, FactorPrevOpenCount, FactorSealToFloatMV,
		FactorChipProfitRatio, FactorChipResistanceDist,
		FactorLHBQuantRatio, FactorLHBLasaRatio,
		FactorRegNextUpHeadroom,
		FactorAuctionWithdrawRatio, FactorAuctionToPrevAmt, FactorAuctionUnmatchedBuyMV,
		FactorGapSurprise,
		FactorKronosUpProb, FactorKronosVolAmp,
		FactorOFIZ, FactorVPINPct, FactorSectorCrowdingPct,
	}

	empty := Snapshot{}
	for _, k := range allKeys {
		if v, ok := empty.Factor(k); ok || v != 0 {
			t.Fatalf("empty snapshot factor %s returned (%v, %v), want (0, false)", k, v, ok)
		}
	}

	// NaN/Inf 必须按缺失处理，绝不透传
	bad := Snapshot{
		Factors: map[string]float64{
			FactorKronosUpProb: math.NaN(),
			FactorOFIZ:         math.Inf(1),
		},
	}
	if _, ok := bad.Factor(FactorKronosUpProb); ok {
		t.Fatal("NaN must be treated as missing")
	}
	if _, ok := bad.Factor(FactorOFIZ); ok {
		t.Fatal("Inf must be treated as missing")
	}

	// 强类型 Shortline 指针正确透出（含显式 0 值与 false 值）
	s := Snapshot{
		Shortline: &ShortlineFactors{
			Promo12:               Float64Ptr(0.32),
			Promo23:               Float64Ptr(0.45),
			PromoHigh:             Float64Ptr(0.25),
			PrevTierRedRate:       Float64Ptr(0.72),
			PrevTierAvgRet:        Float64Ptr(0.031),
			LadderHasGap:          BoolPtr(false),
			SectorLimitCount:      Float64Ptr(6),
			IsSectorLeader:        BoolPtr(true),
			FirstSealMinute:       Float64Ptr(12),
			PrevOpenCount:         Float64Ptr(0),
			SealToFloatMV:         Float64Ptr(0.025),
			ChipProfitRatio:       Float64Ptr(0.91),
			ChipResistanceDist:    Float64Ptr(0.12),
			LHBQuantRatio:         Float64Ptr(0.18),
			LHBLasaRatio:          Float64Ptr(0.05),
			RegNextUpHeadroom:     Float64Ptr(0.09),
			AuctionWithdrawRatio:  Float64Ptr(0.12),
			AuctionToPrevAmt:      Float64Ptr(0.08),
			AuctionUnmatchedBuyMV: Float64Ptr(0.006),
			GapSurprise:           Float64Ptr(0.025),
			KronosUpProb:          Float64Ptr(0.74),
			KronosVolAmp:          Float64Ptr(1.35),
			OFIZ:                  Float64Ptr(1.8),
			VPINPct:               Float64Ptr(0.42),
			SectorCrowdingPct:     Float64Ptr(0.68),
		},
	}
	for _, k := range allKeys {
		if _, ok := s.Factor(k); !ok {
			t.Fatalf("populated shortline factor %s should be present", k)
		}
	}
	if v, ok := s.Factor(FactorPrevOpenCount); !ok || v != 0 {
		t.Fatalf("explicit 0 prev_open_count must be ok=true, got (%v,%v)", v, ok)
	}
	if b, ok := s.FactorBool(FactorLadderHasGap); !ok || b {
		t.Fatalf("explicit false ladder_has_gap must be (false, true), got (%v,%v)", b, ok)
	}
	if b, ok := s.FactorBool(FactorIsSectorLeader); !ok || !b {
		t.Fatalf("explicit true is_sector_leader must be (true, true), got (%v,%v)", b, ok)
	}
}

// ==================== 3. FuseV2 硬 Veto 闸门全覆盖 ====================

func TestFuseV2VetoGates(t *testing.T) {
	p := DefaultFuse()
	highAI := 99.0

	// 基准洁净快照（所有可选因子缺失不误触 Veto）
	clean := firstBoardSnap()
	res := p.FuseV2(FuseInput{Snapshot: clean, Strategy: NameFirstBoard, RuleScore: 86, AIScore: &highAI})
	if !res.VetoPassed || len(res.VetoReasons) != 0 || !res.Selected {
		t.Fatalf("clean snapshot should pass: %+v", res)
	}

	cases := []struct {
		name     string
		wantCode VetoCode
		mutate   func(*Snapshot)
	}{
		{
			name:     "ST 风险警示",
			wantCode: VetoCorporateHazard,
			mutate:   func(s *Snapshot) { s.ST = true },
		},
		{
			name:     "退市警示",
			wantCode: VetoCorporateHazard,
			mutate:   func(s *Snapshot) { s.DelistRisk = true },
		},
		{
			name:     "立案调查",
			wantCode: VetoCorporateHazard,
			mutate:   func(s *Snapshot) { s.UnderInvestigation = true },
		},
		{
			name:     "解禁占比超 5%",
			wantCode: VetoCorporateHazard,
			mutate:   func(s *Snapshot) { s.Factors = map[string]float64{FactorLockupRatio: 0.06} },
		},
		{
			name:     "高位死亡换手 + 负 OFI",
			wantCode: VetoDeathTurnover,
			mutate: func(s *Snapshot) {
				s.Factors = map[string]float64{FactorTurnoverRate: 0.48, FactorOFIZ: -1.2}
			},
		},
		{
			name:     "昨日一字板今日预期差为负",
			wantCode: VetoPrevOneWordWeakGap,
			mutate: func(s *Snapshot) {
				s.Factors = map[string]float64{FactorPrevOneWord: 1, FactorGapSurprise: -0.015}
			},
		},
		{
			name:     "昨日一字板 OHLC 推断 + 今日开盘不及预期",
			wantCode: VetoPrevOneWordWeakGap,
			mutate: func(s *Snapshot) {
				// bars[29] 一字封死 11.00
				s.Bars[29] = Bar{Open: 11.00, High: 11.00, Low: 11.00, Close: 11.00, Volume: 5e6, Amount: 5.5e7}
				// 今日仅高开 1% < 3%
				s.Today.Open = 11.11
			},
		},
		{
			name:     "龙虎榜量化席位 > 55%",
			wantCode: VetoSeatToxicity,
			mutate:   func(s *Snapshot) { s.Factors = map[string]float64{FactorLHBQuantRatio: 0.58} },
		},
		{
			name:     "龙虎榜拉萨系 > 55%",
			wantCode: VetoSeatToxicity,
			mutate:   func(s *Snapshot) { s.Factors = map[string]float64{FactorLHBLasaRatio: 0.62} },
		},
		{
			name:     "严重异动停牌空间 < 4%",
			wantCode: VetoRegHeadroom,
			mutate:   func(s *Snapshot) { s.Factors = map[string]float64{FactorRegNextUpHeadroom: 0.032} },
		},
		{
			name:     "板块极度拥挤 > 95% 且龙头炸板",
			wantCode: VetoSectorCrowdingBreak,
			mutate: func(s *Snapshot) {
				s.Factors = map[string]float64{FactorSectorCrowdingPct: 96.5, FactorLeaderBroken: 1}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := firstBoardSnap()
			s.Bars = append([]Bar(nil), s.Bars...)
			td := *s.Today
			s.Today = &td
			tc.mutate(&s)

			out := p.FuseV2(FuseInput{
				Snapshot:  s,
				Strategy:  NameFirstBoard,
				RuleScore: 98,
				AIScore:   &highAI,
			})
			if out.VetoPassed || out.FinalScore != 0 || out.Selected || out.HighValue {
				t.Fatalf("expected hard veto with FinalScore=0 even at AI=99, got %+v", out)
			}
			found := false
			for _, r := range out.VetoReasons {
				if r.Code == tc.wantCode {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected veto code %s in %+v", tc.wantCode, out.VetoReasons)
			}
		})
	}

	// 反例验证：高换手但 OFI > 0（承接强劲）不触发死亡换手 Veto；高拥挤但龙头未炸板不触发拥挤 Veto
	sHealthy := firstBoardSnap()
	sHealthy.Factors = map[string]float64{
		FactorTurnoverRate:      0.50,
		FactorOFIZ:              1.5,
		FactorSectorCrowdingPct: 0.97,
		FactorLeaderBroken:      0,
		FactorRegNextUpHeadroom: 0.05,
	}
	if v := CheckVeto(sHealthy, DefaultVetoConfig()); !v.Passed {
		t.Fatalf("healthy high-turnover/unbroken leader should not be vetoed: %+v", v.Reasons)
	}
}

// ==================== 4. 策略 × 情绪 5×5 矩阵 + Overlay 3 态覆盖 ====================

func TestFuseV2StrategyStageMatrixAndOverlay(t *testing.T) {
	p := DefaultFuse()
	mat := DefaultStrategyStageMatrix()
	stages := []Stage{StageIce, StageRecover, StageWarm, StageHot, StageFade}
	strats := []string{NameFirstBoard, NameAuctionStrong, NameLeaderRelay, NameVolumeBreakout, NamePullback}

	for _, st := range strats {
		for _, stage := range stages {
			wantCoef := mat[st][stage]
			gotCoef := p.StrategyStageCoef(st, stage)
			near(t, st+"_"+string(stage), gotCoef, wantCoef, 1e-9)

			meta := 80.0
			s := firstBoardSnap()
			s.Stage = stage
			res := p.FuseV2(FuseInput{Snapshot: s, Strategy: st, MetaScore: &meta, Overlay: OverlayNormal})
			wantFinal := clamp(wantCoef*meta, 0, 100)
			near(t, "final_"+st+"_"+string(stage), res.FinalScore, wantFinal, 1e-9)
		}
	}

	// 退潮期对 auction_strong / leader_relay 硬置 0.00 禁入
	meta := 95.0
	for _, st := range []string{NameAuctionStrong, NameLeaderRelay} {
		s := firstBoardSnap()
		s.Stage = StageFade
		res := p.FuseV2(FuseInput{Snapshot: s, Strategy: st, MetaScore: &meta})
		if res.FinalScore != 0 || !res.StageBlocked || res.Selected {
			t.Fatalf("%s in FADE must be hard-blocked (0.00), got %+v", st, res)
		}
	}

	// OverlayState: Normal (1.0) vs RiskOff (0.65) vs CrisisShock (0.0)
	s := firstBoardSnap()
	s.Stage = StageWarm
	rNormal := p.FuseV2(FuseInput{Snapshot: s, Strategy: NameFirstBoard, MetaScore: &meta, Overlay: OverlayNormal})
	rRiskOff := p.FuseV2(FuseInput{Snapshot: s, Strategy: NameFirstBoard, MetaScore: &meta, Overlay: OverlayRiskOff})
	rCrisis := p.FuseV2(FuseInput{Snapshot: s, Strategy: NameFirstBoard, MetaScore: &meta, Overlay: OverlayCrisisShock})

	near(t, "normal", rNormal.FinalScore, clamp(1.05*95, 0, 100), 1e-9)
	near(t, "risk_off", rRiskOff.FinalScore, 1.05*0.65*95, 1e-9)
	if rCrisis.FinalScore != 0 || !rCrisis.OverlayBlocked || rCrisis.Selected {
		t.Fatalf("CrisisShock must force FinalScore=0 and OverlayBlocked=true, got %+v", rCrisis)
	}

	// 情绪缺失（Stage==""）系数按 1.0，不伪造 FADE/ICE
	sMiss := firstBoardSnap()
	sMiss.Stage = ""
	if got := p.StrategyStageCoef(NameLeaderRelay, sMiss.Stage); got != 1.0 {
		t.Fatalf("missing stage coef = %v, want 1.0", got)
	}
}

// ==================== 5. 三大模板升级测试 ====================

func TestAuctionStrongMicrostructureUpgrades(t *testing.T) {
	as := NewAuctionStrong(DefaultAuctionStrong(), DefaultPrice())
	makeSnap := func(factors map[string]float64) Snapshot {
		bars := makeSeqBars([]float64{10, 10, 10, 10, 10, 10, 10, 10.60}, 1e8)
		bars[len(bars)-1].Amount = 2.2e8
		return Snapshot{
			Symbol:  "000001.SZ",
			Bars:    bars,
			Today:   &Bar{Open: 10.92, High: 11.15, Low: 10.88, Close: 11.10, Amount: 2.5e8, Volume: 2_000_000},
			Stage:   StageRecover,
			Factors: factors,
		}
	}

	// 健康竞价：gap_surprise > 0, withdraw <= 0.35, auction_to_prev_amt >= 0.05
	good := makeSnap(map[string]float64{
		FactorGapSurprise:          0.025,
		FactorAuctionWithdrawRatio: 0.12,
		FactorAuctionToPrevAmt:     0.09,
	})
	if !as.Filter(ctx, good) {
		t.Fatal("healthy auction_strong must pass")
	}
	baseScore := as.Score(ctx, makeSnap(nil))
	if sc := as.Score(ctx, good); sc <= baseScore {
		t.Fatalf("healthy micro factors should boost score: got %.2f <= base %.2f", sc, baseScore)
	}

	// 撤单诱多 > 0.35 拒绝
	if as.Filter(ctx, makeSnap(map[string]float64{FactorAuctionWithdrawRatio: 0.42})) {
		t.Fatal("withdraw ratio > 0.35 must be rejected")
	}
	// 竞价爆量不足 < 0.05 拒绝
	if as.Filter(ctx, makeSnap(map[string]float64{FactorAuctionToPrevAmt: 0.03})) {
		t.Fatal("auction_to_prev_amt < 0.05 must be rejected")
	}
	// 预期差为负拒绝
	if as.Filter(ctx, makeSnap(map[string]float64{FactorGapSurprise: -0.01})) {
		t.Fatal("negative gap_surprise must be rejected")
	}
}

func TestLeaderRelayUpgrades(t *testing.T) {
	lr := NewLeaderRelay(DefaultLeaderRelay(), DefaultPrice())
	makeSnap := func(factors map[string]float64) Snapshot {
		bars := makeSeqBars([]float64{10, 10, 10, 10, 10, 10, 11.00, 12.10}, 1e8)
		bars[len(bars)-1].High = 12.10
		bars[len(bars)-2].High = 11.00
		bars[len(bars)-1].Amount = 2e8
		return Snapshot{
			Symbol:  "600001.SH",
			Bars:    bars,
			Today:   &Bar{Open: 12.40, High: 12.80, Low: 12.30, Close: 12.75, Amount: 2.5e8, Volume: 2_000_000},
			Stage:   StageWarm,
			Factors: factors,
		}
	}

	// 空间/板块龙头 + 充足异动空间 + 干净席位
	leader := makeSnap(map[string]float64{
		FactorIsSectorLeader:    1,
		FactorSectorLimitCount:  5,
		FactorRegNextUpHeadroom: 0.10,
		FactorLHBQuantRatio:     0.15,
	})
	follower := makeSnap(map[string]float64{
		FactorIsSectorLeader:    0,
		FactorRegNextUpHeadroom: 0.10,
	})
	toxicWarn := makeSnap(map[string]float64{
		FactorIsSectorLeader:    1,
		FactorRegNextUpHeadroom: 0.10,
		FactorLHBQuantRatio:     0.48, // 在 35%..55% 区间扣分
	})

	if !lr.Filter(ctx, leader) {
		t.Fatal("strong sector leader must pass")
	}
	if lr.Score(ctx, leader) <= lr.Score(ctx, follower) {
		t.Fatalf("leader score %.2f must exceed follower %.2f", lr.Score(ctx, leader), lr.Score(ctx, follower))
	}
	if lr.Score(ctx, toxicWarn) >= lr.Score(ctx, leader) {
		t.Fatalf("seat toxicity warning should reduce score: toxic=%.2f leader=%.2f", lr.Score(ctx, toxicWarn), lr.Score(ctx, leader))
	}

	// 严重异动剩余空间 < 4% 拒绝
	if lr.Filter(ctx, makeSnap(map[string]float64{FactorRegNextUpHeadroom: 0.025})) {
		t.Fatal("reg_next_up_headroom < 0.04 must be rejected")
	}
	// 量化 > 55% 或 拉萨 > 55% 拒绝
	if lr.Filter(ctx, makeSnap(map[string]float64{FactorLHBQuantRatio: 0.60})) {
		t.Fatal("lhb_quant_ratio > 0.55 must be rejected")
	}
	if lr.Filter(ctx, makeSnap(map[string]float64{FactorLHBLasaRatio: 0.58})) {
		t.Fatal("lhb_lasa_ratio > 0.55 must be rejected")
	}
	// 龙头炸板时非龙头跟风禁接力
	if lr.Filter(ctx, makeSnap(map[string]float64{FactorIsSectorLeader: 0, FactorLeaderBroken: 1})) {
		t.Fatal("follower must be rejected when leader broken")
	}
}

func TestFirstBoardSealTimeResistanceAndNovelty(t *testing.T) {
	fb := NewFirstBoard(DefaultFirstBoard(), DefaultPrice())

	earlyStrong := firstBoardSnap()
	earlyStrong.Factors = map[string]float64{
		FactorFirstSealMinute:    15,
		FactorChipResistanceDist: 0.12,
		FactorNoveltyScore:       0.88,
		FactorSectorLimitCount:   4,
		FactorPrevOpenCount:      0,
	}
	tailSneak := firstBoardSnap()
	tailSneak.Factors = map[string]float64{
		FactorFirstSealMinute:    225, // 14:45 尾盘偷袭板
		FactorChipResistanceDist: 0.04,
		FactorNoveltyScore:       0.20,
		FactorPrevOpenCount:      3,
	}
	if !fb.Filter(ctx, earlyStrong) {
		t.Fatal("early strong firstboard must pass")
	}
	if fb.Score(ctx, earlyStrong) <= fb.Score(ctx, tailSneak) {
		t.Fatalf("early clean firstboard %.2f must beat tail sneak %.2f", fb.Score(ctx, earlyStrong), fb.Score(ctx, tailSneak))
	}

	// 上方套牢筹码阻力距离 < 3% 直接过滤
	blocked := firstBoardSnap()
	blocked.Factors = map[string]float64{FactorChipResistanceDist: 0.015}
	if fb.Filter(ctx, blocked) {
		t.Fatal("chip_resistance_dist < 0.03 must be filtered out")
	}
}

// ==================== 6. ExitV2 五态退出状态机 + 30s 急跌三路定性 ====================

func TestExitV2FiveTierStateMachine(t *testing.T) {
	price := DefaultPrice()
	basePos := Position{
		Symbol: "600000.SH", Quantity: 1000, Available: 1000,
		AvgCost: 11.00, StopLoss: 10.30, TakeProfit: 11.80, HoldDays: 2,
	}

	// ---- P1：涨停锁仓豁免（封死涨停 12.10 且封单比 2.0% >= 1.5%）----
	// 即使触及止盈 11.80、处于 StageFade 退潮、且 HoldDays >= HoldMax，仍豁免并顺延 1 日！
	sealedSnap := firstBoardSnap()
	sealedSnap.Stage = StageFade
	sealedSnap.Today = &Bar{Open: 11.40, High: 12.10, Low: 11.35, Close: 12.10, Amount: 3e8, Volume: 2.5e7}
	dec := ExitV2(sealedSnap, basePos, ExitContext{
		HoldMax:       2,
		SealToFloatMV: Float64Ptr(0.020),
	}, price)
	if dec.Triggered || !dec.Exempted || dec.Tier != ExitTierP1 || dec.HoldExtended != 1 {
		t.Fatalf("P1 limit-up lock exemption failed: %+v", dec)
	}

	// ---- P0 凌驾 P1：即便封死涨停，逻辑证伪 / 突发利空仍无条件清仓 ----
	p0Dec := ExitV2(sealedSnap, basePos, ExitContext{
		HoldMax:          2,
		SealToFloatMV:    Float64Ptr(0.025),
		LogicInvalidated: true,
		LogicReason:      "核心催化公告证伪",
	}, price)
	if !p0Dec.Triggered || p0Dec.Tier != ExitTierP0 || p0Dec.Plan.ExitKind != ExitLogicInvalid || p0Dec.Plan.Shares != 1000 {
		t.Fatalf("P0 logic invalidation must override P1: %+v", p0Dec)
	}

	// ---- P2a：封单 10s 骤降 > 70% 打破 P1 豁免，先兑现 50% ----
	p2aDec := ExitV2(sealedSnap, basePos, ExitContext{
		HoldMax:        2,
		SealToFloatMV:  Float64Ptr(0.020),
		SealDrop10sPct: Float64Ptr(0.75),
	}, price)
	if !p2aDec.Triggered || p2aDec.Tier != ExitTierP2 || p2aDec.Plan.ExitKind != ExitBrokenBoardPartial || p2aDec.Plan.Shares != 500 {
		t.Fatalf("P2 seal collapse 50%% exit failed: %+v", p2aDec)
	}

	// ---- P2b：炸板 3 分钟破 VWAP → 50% 减仓；二封失败或破 +5% → 全清 ----
	brokenSnap := firstBoardSnap()
	brokenSnap.Stage = StageWarm
	brokenSnap.Today = &Bar{Open: 11.50, High: 12.10, Low: 11.50, Close: 11.70, Amount: 4e8, Volume: 3.4e7}
	p2Partial := ExitV2(brokenSnap, basePos, ExitContext{
		BrokenMinutes: Float64Ptr(3.5),
		VWAP:          Float64Ptr(11.82),
	}, price)
	if !p2Partial.Triggered || p2Partial.Tier != ExitTierP2 || p2Partial.Plan.ExitKind != ExitBrokenBoardPartial || p2Partial.Plan.Shares != 500 {
		t.Fatalf("P2 broken board 50%% partial failed: %+v", p2Partial)
	}

	// 二封失败全清
	p2FullReseal := ExitV2(brokenSnap, basePos, ExitContext{
		HasPartialSold: true,
		ResealFailed:   BoolPtr(true),
	}, price)
	if !p2FullReseal.Triggered || p2FullReseal.Tier != ExitTierP2 || p2FullReseal.Plan.ExitKind != ExitBrokenBoardFull || p2FullReseal.Plan.Shares != 1000 {
		t.Fatalf("P2 reseal failed full exit failed: %+v", p2FullReseal)
	}

	// 炸板回落破 +5%（prev=11.00, +5%=11.55, 现价 11.45）全清
	brokenLow := firstBoardSnap()
	brokenLow.Today = &Bar{Open: 11.50, High: 12.10, Low: 11.40, Close: 11.45, Amount: 4e8, Volume: 3.4e7}
	p2FullFloor := ExitV2(brokenLow, basePos, ExitContext{}, price)
	if !p2FullFloor.Triggered || p2FullFloor.Tier != ExitTierP2 || p2FullFloor.Plan.ExitKind != ExitBrokenBoardFull {
		t.Fatalf("P2 broken board below +5%% must full exit: %+v", p2FullFloor)
	}

	// ---- P3：T+1 09:20-09:25 集合竞价分层处置 ----
	aucTime := time.Date(2026, 10, 10, 9, 22, 0, 0, asOf.Location())
	// P3a：核按钮跌停排队（down=9.90）
	nuclearSnap := firstBoardSnap()
	nuclearSnap.AsOf = aucTime
	nuclearSnap.Today = &Bar{Open: 9.90, High: 9.90, Low: 9.90, Close: 9.90}
	posNoStop := basePos
	posNoStop.StopLoss = 0 // 测纯 P3 路径
	p3a := ExitV2(nuclearSnap, posNoStop, ExitContext{}, price)
	if !p3a.Triggered || p3a.Tier != ExitTierP3 || p3a.Plan.ExitKind != ExitAuctionNuclear || p3a.Plan.Price != 9.90 || p3a.OrderStyle != OrderStyleAuctionQueue {
		t.Fatalf("P3 nuclear queue failed: %+v", p3a)
	}

	// P3b：低开不及预期（开盘 -3%）
	weakAuc := firstBoardSnap()
	weakAuc.AsOf = aucTime
	weakAuc.Today = &Bar{Open: 10.67, High: 10.67, Low: 10.67, Close: 10.67}
	p3b := ExitV2(weakAuc, posNoStop, ExitContext{}, price)
	if !p3b.Triggered || p3b.Tier != ExitTierP3 || p3b.Plan.ExitKind != ExitAuctionWeak || p3b.Plan.Shares != 1000 {
		t.Fatalf("P3 weak low-open failed: %+v", p3b)
	}

	// P3c：高开 +4% 不封且破开盘价 → 50% 减仓
	highBreak := firstBoardSnap()
	highBreak.AsOf = aucTime
	highBreak.Today = &Bar{Open: 11.44, High: 11.50, Low: 11.35, Close: 11.38}
	p3c := ExitV2(highBreak, posNoStop, ExitContext{}, price)
	if !p3c.Triggered || p3c.Tier != ExitTierP3 || p3c.Plan.ExitKind != ExitAuctionHighBreak || p3c.Plan.Shares != 500 {
		t.Fatalf("P3 high-open break open 50%% failed: %+v", p3c)
	}

	// ---- P4：移动止盈/VWAP + 事件半衰期 ----
	trailSnap := firstBoardSnap()
	trailSnap.Stage = StageWarm
	trailSnap.Today = &Bar{Open: 11.40, High: 11.95, Low: 11.35, Close: 11.40}
	posTrail := Position{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00, HoldDays: 1}
	// Peak=11.95 (+8.6% >= 6% 启动线)，现价 11.40 回撤 4.6% >= 4%
	p4Trail := ExitV2(trailSnap, posTrail, ExitContext{PeakPrice: Float64Ptr(11.95)}, price)
	if !p4Trail.Triggered || p4Trail.Tier != ExitTierP4 || p4Trail.Plan.ExitKind != ExitTrailingVWAP {
		t.Fatalf("P4 trailing profit lock failed: %+v", p4Trail)
	}

	// 事件半衰期 1.5x 未走强
	evSnap := firstBoardSnap()
	evSnap.Stage = StageWarm
	evSnap.Today = &Bar{Open: 11.10, High: 11.20, Low: 11.05, Close: 11.12} // 仅 +1.1% < 3%
	p4Event := ExitV2(evSnap, posTrail, ExitContext{
		EventElapsedHours:  Float64Ptr(38),
		EventHalfLifeHours: Float64Ptr(24),
	}, price)
	if !p4Event.Triggered || p4Event.Tier != ExitTierP4 || p4Event.Plan.ExitKind != ExitEventHalfLife {
		t.Fatalf("P4 event half-life time stop failed: %+v", p4Event)
	}

	// 最小可卖手数边界：仅有 100 股时 P2 50% 回退到合法整手 100 股，不出 50 股非法碎股单
	oddPos := basePos
	oddPos.Quantity, oddPos.Available = 100, 100
	p2Odd := ExitV2(brokenSnap, oddPos, ExitContext{BrokenMinutes: Float64Ptr(4), VWAP: Float64Ptr(11.82)}, price)
	if !p2Odd.Triggered || p2Odd.Plan.Shares != 100 {
		t.Fatalf("100-share partial exit must fallback to legal 100 shares, got %+v", p2Odd)
	}
}

func TestIntraday30sThreeWayDropClassifier(t *testing.T) {
	price := DefaultPrice()
	s := firstBoardSnap()
	s.Stage = StageWarm
	pos := Position{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00, StopLoss: 10.30, HoldDays: 1}

	// 1. MarketMispricing：指数 30s 急跌 -0.8% 但板块龙头封死 → 不割地板
	mis := ExitV2(s, pos, ExitContext{
		Drop: &IntradayDropInput{
			Drop30sPct:      Float64Ptr(-0.022),
			IndexDrop30sPct: Float64Ptr(-0.008),
			LeaderSealed:    BoolPtr(true),
		},
	}, price)
	if mis.Triggered || mis.DropDiagnosis == nil || mis.DropDiagnosis.Class != DropMarketMispricing || mis.DropDiagnosis.SellRatio != 0 {
		t.Fatalf("MarketMispricing should suppress sell: %+v", mis)
	}

	// 2. LeaderBrokenContagion：龙头炸板传递熵传导 → 70% 或 100% 撤退
	contagion70 := ExitV2(s, pos, ExitContext{
		Drop: &IntradayDropInput{
			Drop30sPct:       Float64Ptr(-0.022),
			LeaderBroken:     BoolPtr(true),
			ContagionEntropy: Float64Ptr(0.45),
		},
	}, price)
	if !contagion70.Triggered || contagion70.Plan.ExitKind != ExitContagion || contagion70.Plan.Shares != 700 {
		t.Fatalf("LeaderBrokenContagion 70%% failed: %+v", contagion70)
	}

	contagion100 := ExitV2(s, pos, ExitContext{
		Drop: &IntradayDropInput{
			Drop30sPct:       Float64Ptr(-0.025),
			LeaderBroken:     BoolPtr(true),
			ContagionEntropy: Float64Ptr(0.75),
		},
	}, price)
	if !contagion100.Triggered || contagion100.Plan.ExitKind != ExitContagion || contagion100.Plan.Shares != 1000 {
		t.Fatalf("LeaderBrokenContagion 100%% failed: %+v", contagion100)
	}

	// 3. IdiosyncraticDump：OFI < 0 + VPIN > 92% + BOCPD >= 0.70 → 100% 瞬间止损
	dump := ExitV2(s, pos, ExitContext{
		Drop: &IntradayDropInput{
			Drop30sPct: Float64Ptr(-0.024),
			OFIZ:       Float64Ptr(-2.1),
			VPINPct:    Float64Ptr(94.5), // 兼容 0..100 分位
			BOCPDProb:  Float64Ptr(0.82),
		},
	}, price)
	if !dump.Triggered || dump.Plan.ExitKind != ExitIdiosyncraticDump || dump.Plan.Shares != 1000 || dump.OrderStyle != OrderStyleBest5Cancel {
		t.Fatalf("IdiosyncraticDump 100%% stop failed: %+v", dump)
	}
}

// ==================== 7. Review 加固：UTC 时区归一 / P3c 防重复减半 / NaN 防护 ====================

func TestExitV2CallAuctionUTCTimezoneAndNoRepeatedPartialSell(t *testing.T) {
	price := DefaultPrice()
	pos := Position{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00, HoldDays: 1}

	// 01:22 UTC == 09:22 Asia/Shanghai：必须命中 P3 集合竞价窗
	utcInWindow := time.Date(2026, 10, 10, 1, 22, 0, 0, time.UTC)
	snapIn := firstBoardSnap()
	snapIn.AsOf = utcInWindow
	snapIn.Today = &Bar{Open: 11.44, High: 11.50, Low: 11.35, Close: 11.38}

	decFirst := ExitV2(snapIn, pos, ExitContext{}, price)
	if !decFirst.Triggered || decFirst.Tier != ExitTierP3 || decFirst.Plan.ExitKind != ExitAuctionHighBreak || decFirst.Plan.Shares != 500 {
		t.Fatalf("01:22 UTC (=09:22 CST) must trigger P3c 50%% exit, got %+v", decFirst)
	}

	// 已执行首轮 50% 减仓后（HasPartialSold=true），同一 09:20-09:25 竞价窗后续轮询不得重复连砍
	posRemaining := pos
	posRemaining.Quantity, posRemaining.Available = 500, 500
	decRepeat := ExitV2(snapIn, posRemaining, ExitContext{HasPartialSold: true}, price)
	if decRepeat.Triggered {
		t.Fatalf("P3c must not re-trigger after HasPartialSold=true, got %+v", decRepeat)
	}

	// 09:22 UTC == 17:22 Asia/Shanghai：严禁误判进入集合竞价窗
	utcOutWindow := time.Date(2026, 10, 10, 9, 22, 0, 0, time.UTC)
	snapOut := firstBoardSnap()
	snapOut.AsOf = utcOutWindow
	snapOut.Today = &Bar{Open: 10.67, High: 10.67, Low: 10.67, Close: 10.67} // 低开 -3%，仅在真竞价窗才会触发 P3b
	decOut := ExitV2(snapOut, pos, ExitContext{}, price)
	if decOut.Triggered {
		t.Fatalf("09:22 UTC (=17:22 CST) must NOT trigger P3 call-auction exit, got %+v", decOut)
	}
}

func TestExitV2AndDropClassifierNaNInfGuards(t *testing.T) {
	price := DefaultPrice()
	s := firstBoardSnap()
	s.Stage = StageWarm
	pos := Position{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00, HoldDays: 1}

	nan := math.NaN()
	posInf := math.Inf(1)
	negInf := math.Inf(-1)

	// NaN / ±Inf Drop30sPct 即便配合 LeaderBroken=true 也严禁误触 70% 卖出
	for _, badDrop := range []float64{nan, posInf, negInf} {
		diag := ClassifyIntradayDrop(IntradayDropInput{
			Drop30sPct:   Float64Ptr(badDrop),
			LeaderBroken: BoolPtr(true),
			OFIZ:         Float64Ptr(-3.0),
			VPINPct:      Float64Ptr(0.99),
			BOCPDProb:    Float64Ptr(0.95),
		})
		if diag.Class != DropNone || diag.SellRatio != 0 {
			t.Fatalf("non-finite Drop30sPct=%v must yield DropNone, got %+v", badDrop, diag)
		}
		dec := ExitV2(s, pos, ExitContext{
			Drop: &IntradayDropInput{
				Drop30sPct:   Float64Ptr(badDrop),
				LeaderBroken: BoolPtr(true),
			},
		}, price)
		if dec.Triggered {
			t.Fatalf("ExitV2 must not trigger on non-finite Drop30sPct=%v, got %+v", badDrop, dec)
		}
	}

	// ExitContext 各浮点指针为 NaN/Inf 时均视为缺失，不误触 P2/P3/P4
	brokenSnap := firstBoardSnap()
	brokenSnap.Stage = StageWarm
	brokenSnap.Today = &Bar{Open: 11.50, High: 12.10, Low: 11.50, Close: 11.70}
	decNaN := ExitV2(brokenSnap, pos, ExitContext{
		SealDrop10sPct:      Float64Ptr(nan),
		BrokenMinutes:       Float64Ptr(nan),
		ExpectedGap:         Float64Ptr(nan),
		PeakPrice:           Float64Ptr(nan),
		TrailingDrawdownPct: Float64Ptr(nan),
		MinProfitLockPct:    Float64Ptr(nan),
		EventElapsedHours:   Float64Ptr(nan),
		EventHalfLifeHours:  Float64Ptr(nan),
		Drop: &IntradayDropInput{
			Drop30sPct:       Float64Ptr(-0.025),
			OFIZ:             Float64Ptr(nan),
			VPINPct:          Float64Ptr(nan),
			BOCPDProb:        Float64Ptr(nan),
			IndexDrop30sPct:  Float64Ptr(nan),
			ContagionEntropy: Float64Ptr(nan),
		},
	}, price)
	if decNaN.Triggered {
		t.Fatalf("NaN optional fields in ExitContext must not trigger exit, got %+v", decNaN)
	}
}

func TestFuseAndClampNaNInfFailClosed(t *testing.T) {
	if got := clamp(math.NaN(), 0, 100); math.IsNaN(got) || got != 0 {
		t.Fatalf("clamp(NaN, 0, 100) = %v, want 0", got)
	}

	p := DefaultFuse()
	nan := math.NaN()
	inf := math.Inf(1)
	aiGood := 90.0

	// Legacy Fuse: RuleScore=NaN → fail-closed 0; AIScore=NaN → 安全降级只用规则分
	if sc, degr := p.Fuse(nan, &aiGood, StageWarm); math.IsNaN(sc) || sc != 0 || !degr {
		t.Fatalf("Fuse(NaN rule) = (%v, %v), want (0, true)", sc, degr)
	}
	if sc, degr := p.Fuse(80, &nan, StageWarm); math.IsNaN(sc) || sc != 80 || !degr {
		t.Fatalf("Fuse(NaN ai) = (%v, %v), want (80, true)", sc, degr)
	}

	s := firstBoardSnap()
	s.Stage = StageWarm

	// FuseV2: RuleScore=NaN → fail-closed 0
	rRuleNaN := p.FuseV2(FuseInput{Snapshot: s, Strategy: NameFirstBoard, RuleScore: nan, AIScore: &aiGood})
	if math.IsNaN(rRuleNaN.FinalScore) || math.IsNaN(rRuleNaN.MetaScore) || rRuleNaN.FinalScore != 0 || rRuleNaN.Selected || !rRuleNaN.Degraded {
		t.Fatalf("FuseV2 NaN RuleScore must fail closed: %+v", rRuleNaN)
	}

	// FuseV2: AIScore=NaN → 降级只用规则分，不传播 NaN
	rAINaN := p.FuseV2(FuseInput{Snapshot: s, Strategy: NameFirstBoard, RuleScore: 80, AIScore: &nan})
	if math.IsNaN(rAINaN.FinalScore) || !rAINaN.Degraded {
		t.Fatalf("FuseV2 NaN AIScore must degrade safely: %+v", rAINaN)
	}
	near(t, "ai_nan_degraded_final", rAINaN.FinalScore, 1.05*80, 1e-9)

	// FuseV2: MetaScore=NaN / +Inf → fail-closed 0
	for _, badMeta := range []float64{nan, inf} {
		bm := badMeta
		rMeta := p.FuseV2(FuseInput{Snapshot: s, Strategy: NameFirstBoard, MetaScore: &bm})
		if math.IsNaN(rMeta.FinalScore) || rMeta.FinalScore != 0 || rMeta.Selected || !rMeta.Degraded {
			t.Fatalf("FuseV2 non-finite MetaScore=%v must fail closed: %+v", badMeta, rMeta)
		}
	}
}
