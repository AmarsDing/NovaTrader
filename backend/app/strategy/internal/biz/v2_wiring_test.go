package biz

import (
	"context"
	"strings"
	"testing"
	"time"

	"server/pkg/rules"
	"server/pkg/tradecal"
)

type fakeOverlay struct {
	ov rules.OverlayState
	ok bool
}

func (f fakeOverlay) Overlay(context.Context, time.Time) (rules.OverlayState, bool, error) {
	return f.ov, f.ok, nil
}

type fakeRegRisk struct {
	headrooms map[string]float64
}

func (f fakeRegRisk) RegHeadroom(_ context.Context, symbol string) (float64, bool, error) {
	v, ok := f.headrooms[symbol]
	return v, ok, nil
}

type fakeEventImpact struct {
	impacts map[string]EventImpactSnapshot
}

func (f fakeEventImpact) EventImpacts(_ context.Context, _ []string, _ time.Time) (map[string]EventImpactSnapshot, error) {
	return f.impacts, nil
}

// ==================== 1. FuseV2 硬 Veto 拦截 + 归因落盘端到端测试 ====================

func TestScanFuseV2HardVetoBlockingAndAttributionPersistence(t *testing.T) {
	cases := []struct {
		name     string
		wantCode string
		mutate   func(*rules.Snapshot, *env)
	}{
		{
			name:     "death turnover + negative OFI",
			wantCode: string(rules.VetoDeathTurnover),
			mutate: func(s *rules.Snapshot, _ *env) {
				s.Factors = map[string]float64{
					rules.FactorTurnoverRate: 0.49,
					rules.FactorOFIZ:         -1.6,
				}
			},
		},
		{
			name:     "LHB quant dominance > 55%",
			wantCode: string(rules.VetoSeatToxicity),
			mutate: func(s *rules.Snapshot, _ *env) {
				s.Factors = map[string]float64{
					rules.FactorLHBQuantRatio: 0.61,
				}
			},
		},
		{
			name:     "LHB lasa dominance > 55%",
			wantCode: string(rules.VetoSeatToxicity),
			mutate: func(s *rules.Snapshot, _ *env) {
				s.Factors = map[string]float64{
					rules.FactorLHBLasaRatio: 0.59,
				}
			},
		},
		{
			name:     "severe anomaly headroom < 4% via RegRiskSource",
			wantCode: string(rules.VetoRegHeadroom),
			mutate: func(_ *rules.Snapshot, e *env) {
				e.uc.SetRegRisk(fakeRegRisk{headrooms: map[string]float64{"600000.SH": 0.028}})
			},
		},
		{
			name:     "prev one-word underperformance",
			wantCode: string(rules.VetoPrevOneWordWeakGap),
			mutate: func(s *rules.Snapshot, _ *env) {
				s.Factors = map[string]float64{
					rules.FactorPrevOneWord: 1,
					rules.FactorGapSurprise: -0.02,
				}
			},
		},
		{
			name:     "sector crowding > 95% and leader broken",
			wantCode: string(rules.VetoSectorCrowdingBreak),
			mutate: func(s *rules.Snapshot, _ *env) {
				s.Factors = map[string]float64{
					rules.FactorSectorCrowdingPct: 97.0,
					rules.FactorLeaderBroken:      1,
				}
			},
		},
		{
			name:     "corporate lockup > 5%",
			wantCode: string(rules.VetoCorporateHazard),
			mutate: func(s *rules.Snapshot, _ *env) {
				s.Factors = map[string]float64{
					rules.FactorLockupRatio: 0.08,
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := firstBoard("600000.SH")
			e := newEnv(t, scoreAI(99), nil, snap)
			attrRepo := &memAttributionRepo{}
			e.uc.SetAttributions(attrRepo)
			tc.mutate(&e.market.snaps[0], e)

			rep := scan(t, e, ScanRequest{})
			if len(rep.Signals) != 0 {
				t.Fatalf("vetoed candidate must NEVER produce buy signal even at AI=99: rep=%+v", rep)
			}
			if rep.VetoBlocked != 1 || rep.Misses[MissVeto] != 1 {
				t.Fatalf("expected VetoBlocked=1 and MissVeto=1, got rep=%+v", rep)
			}
			c := e.cands.get("600000.SH")
			if c == nil || c.MissReason != MissVeto || c.FinalScore == nil || *c.FinalScore != 0 {
				t.Fatalf("candidate must record MissVeto and FinalScore=0: %+v", c)
			}
			// 即使被拦截也必须落盘 stock_driver_attributions，显式携带 VetoReasons 与 FinalProb=0
			if len(attrRepo.rows) != 1 {
				t.Fatalf("expected 1 persisted attribution for vetoed candidate, got %d", len(attrRepo.rows))
			}
			attr := attrRepo.rows[0]
			if attr.VetoPassed || attr.FinalProb == nil || *attr.FinalProb != 0 || attr.BaseProb == nil || *attr.BaseProb <= 0.5 {
				t.Fatalf("unexpected veto attribution: %+v", attr)
			}
			foundCode := false
			for _, r := range attr.VetoReasons {
				if strings.Contains(r, tc.wantCode) {
					foundCode = true
				}
			}
			if !foundCode {
				t.Fatalf("expected veto reason containing %q, got %v", tc.wantCode, attr.VetoReasons)
			}
			if !strings.Contains(attr.InvalidationCond, "硬闸门拦截") {
				t.Fatalf("invalidation cond should describe veto block: %q", attr.InvalidationCond)
			}
		})
	}
}

func TestScanFuseV2OverlayCrisisAndRiskOff(t *testing.T) {
	t.Run("CrisisShock blocks all entries", func(t *testing.T) {
		e := newEnv(t, scoreAI(95), nil, firstBoard("600000.SH"))
		attrRepo := &memAttributionRepo{}
		e.uc.SetAttributions(attrRepo)
		e.uc.SetOverlay(fakeOverlay{ov: rules.OverlayCrisisShock, ok: true})

		rep := scan(t, e, ScanRequest{})
		if len(rep.Signals) != 0 || rep.Misses[MissOverlayBlocked] != 1 {
			t.Fatalf("CrisisShock must block entry: %+v", rep)
		}
		if len(attrRepo.rows) != 1 || attrRepo.rows[0].VetoPassed || len(attrRepo.rows[0].VetoReasons) == 0 {
			t.Fatalf("CrisisShock attribution must record block: %+v", attrRepo.rows)
		}
	})

	t.Run("RiskOff scales final score by 0.65", func(t *testing.T) {
		e := newEnv(t, scoreAI(90), map[string]string{"m06.select_score": "50"}, firstBoard("600000.SH"))
		e.uc.SetOverlay(fakeOverlay{ov: rules.OverlayRiskOff, ok: true})

		rep := scan(t, e, ScanRequest{})
		if len(rep.Signals) != 1 {
			t.Fatalf("expected 1 signal under lowered threshold: %+v", rep)
		}
		sig, _ := e.signals.Get(ctx, rep.Signals[0])
		want := 1.05 * 0.65 * (0.8*sig.RuleScore + 0.2*90)
		near(t, "risk_off final", sig.FinalScore, want, 1e-9)
	})
}

// ==================== 2. 双向 Top-6 SHAP 归因 + 缺失标记 + 角色识别测试 ====================

func TestScanPersistsRichShapAttributionWithMissingMarkersAndRole(t *testing.T) {
	snap := firstBoard("600519.SH")
	snap.Factors = map[string]float64{
		rules.FactorPromo12:             0.42,
		rules.FactorPrevTierRedRate:     0.78,
		rules.FactorSectorLimitCount:    6,
		rules.FactorIsSectorLeader:      1,
		rules.FactorTurnoverRate:        0.16,
		rules.FactorGapSurprise:         0.025,
		rules.FactorKronosUpProb:        0.74,
		rules.FactorKronosVolAmp:        1.30,
		rules.FactorSectorCrowdingPct:   0.65,
		rules.FactorLHBQuantRatio:       0.12,
		// 刻意省略 ofi_z / vpin_pct，验证「没取到 ≠ 0」不被伪造为 0
	}
	e := newEnv(t, scoreAI(85), nil, snap)
	attrRepo := &memAttributionRepo{}
	e.uc.SetAttributions(attrRepo)
	e.uc.SetRegRisk(fakeRegRisk{headrooms: map[string]float64{"600519.SH": 0.11}})
	evImp := 0.85
	e.uc.SetEventImpact(fakeEventImpact{impacts: map[string]EventImpactSnapshot{
		"600519.SH": {DecayedImpact: &evImp},
	}})

	rep := scan(t, e, ScanRequest{})
	if len(rep.Signals) != 1 {
		t.Fatalf("expected 1 buy signal: %+v", rep)
	}
	if len(attrRepo.rows) != 1 {
		t.Fatalf("expected 1 attribution persisted, got %d", len(attrRepo.rows))
	}
	attr := attrRepo.rows[0]
	if !attr.VetoPassed || len(attr.VetoReasons) != 0 {
		t.Fatalf("expected veto passed: %+v", attr)
	}
	if attr.RoleTag != RoleTurnoverLeader && attr.RoleTag != RoleSpaceLeader {
		t.Fatalf("expected leader role tag, got %q", attr.RoleTag)
	}
	if len(attr.ShapDrivers) != 6 {
		t.Fatalf("expected top-6 shap drivers, got %d: %+v", len(attr.ShapDrivers), attr.ShapDrivers)
	}
	if attr.BaseProb == nil || attr.FinalProb == nil || *attr.FinalProb <= *attr.BaseProb*0.5 {
		t.Fatalf("invalid probs: base=%v final=%v", attr.BaseProb, attr.FinalProb)
	}
	if attr.InvalidationCond == "" {
		t.Fatal("invalidation_cond must not be empty")
	}

	// 验证稀疏快照（仅规则+AI，缺少多数微结构因子）会产出显式 Value=nil 的缺失标记，绝不填 0
	sparseSnap := firstBoard("000001.SZ")
	e2 := newEnv(t, scoreAI(20), modelHeavy(), sparseSnap) // AI=20 低于阈值，验证未入选候选同样落盘归因
	attrRepo2 := &memAttributionRepo{}
	e2.uc.SetAttributions(attrRepo2)
	rep2 := scan(t, e2, ScanRequest{})
	if len(rep2.Signals) != 0 || rep2.Misses[MissBelow] != 1 {
		t.Fatalf("expected MissBelow=1: %+v", rep2)
	}
	if len(attrRepo2.rows) != 1 {
		t.Fatalf("below-threshold candidate must also persist attribution: %+v", attrRepo2.rows)
	}
	hasNilMarker := false
	hasNegDriver := false
	for _, d := range attrRepo2.rows[0].ShapDrivers {
		if d.Value == nil && d.Direction == "neutral" {
			hasNilMarker = true
		}
		if d.Direction == "negative" && d.Contribution < 0 {
			hasNegDriver = true
		}
	}
	if !hasNilMarker || !hasNegDriver {
		t.Fatalf("expected both explicit Value=nil missing marker and negative driver: %+v", attrRepo2.rows[0].ShapDrivers)
	}
}

// ==================== 3. ExitV2 五态退出状态机端到端测试 ====================

func TestScanExitsV2FiveTierStateMachine(t *testing.T) {
	t.Run("P1 limit-up lock exemption suppresses take-profit fade and time stop", func(t *testing.T) {
		snap := firstBoard("600000.SH")
		// prev=11.00, up=12.10；现价封死涨停 12.10 且封单比 2.2% >= 1.5%
		snap.Today = &rules.Bar{Open: 11.40, High: 12.10, Low: 11.35, Close: 12.10, Volume: 2e7, Amount: 2.38e8}
		snap.Factors = map[string]float64{rules.FactorSealToFloatMV: 0.022}

		e := newEnv(t, nil, nil, snap)
		e.sentiment.fn = func(time.Time) (rules.Stage, bool, error) { return rules.StageFade, true, nil }
		e.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00}}
		e.signals.put(Signal{
			Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
			StopLoss: 10.30, TakeProfit: 11.80, HoldDaysMax: 2, TradeDate: tradeDay(asOf.AddDate(0, 0, -5)),
		})
		ids, err := e.uc.ScanExits(ctx, asOf)
		if err != nil || len(ids) != 0 {
			t.Fatalf("P1 limit-up lock must exempt take-profit/fade/time stop, got ids=%v err=%v", ids, err)
		}
	})

	t.Run("P0 logic invalidation overrides P1 limit-up lock", func(t *testing.T) {
		snap := firstBoard("600000.SH")
		snap.Today = &rules.Bar{Open: 11.40, High: 12.10, Low: 11.35, Close: 12.10, Volume: 2e7, Amount: 2.38e8}
		snap.LogicInvalidated = true
		snap.Factors = map[string]float64{rules.FactorSealToFloatMV: 0.03}

		e := newEnv(t, nil, nil, snap)
		e.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00}}
		e.signals.put(Signal{
			Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
			StopLoss: 10.30, TakeProfit: 13.00, TradeDate: tradeDay(asOf.AddDate(0, 0, -1)),
		})
		ids, err := e.uc.ScanExits(ctx, asOf)
		if err != nil || len(ids) != 1 {
			t.Fatalf("P0 must override P1: ids=%v err=%v", ids, err)
		}
		sig, _ := e.signals.Get(ctx, ids[0])
		if sig.ExitKind != rules.ExitLogicInvalid || sig.ExitTier != string(rules.ExitTierP0) || sig.OrderStyle != rules.OrderStyleBest5Cancel {
			t.Fatalf("unexpected P0 exit signal: %+v", sig)
		}
	})

	t.Run("P2 broken-board 50% partial exit and no double-halving", func(t *testing.T) {
		snap := firstBoard("600000.SH")
		// 触及涨停 12.10 后炸板至 11.70（仍在 +5%=11.55 上方），低于 VWAP 11.82 且炸板 3.5 分钟
		snap.Today = &rules.Bar{Open: 11.50, High: 12.10, Low: 11.50, Close: 11.70, Volume: 3e7, Amount: 3.546e8}
		snap.Factors = map[string]float64{
			FactorBrokenMinutes: 3.5,
			rules.FactorVWAP:    11.82,
		}
		e := newEnv(t, nil, nil, snap)
		// AvgCost=11.65 使盘中冲涨停 12.10 浮盈 3.86% < 6%（不触发 P4b 移动止盈），纯粹验证 P2 炸板 50% 与 HasPartialSold 防重复减半
		e.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.65}}
		e.signals.put(Signal{
			Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
			StopLoss: 10.30, TakeProfit: 13.00, TradeDate: tradeDay(asOf.AddDate(0, 0, -1)),
		})
		ids, err := e.uc.ScanExits(ctx, asOf)
		if err != nil || len(ids) != 1 {
			t.Fatalf("expected P2 partial exit: ids=%v err=%v", ids, err)
		}
		sig, _ := e.signals.Get(ctx, ids[0])
		if sig.ExitKind != rules.ExitBrokenBoardPartial || sig.ExitTier != string(rules.ExitTierP2) {
			t.Fatalf("unexpected P2 exit: %+v", sig)
		}
		near(t, "partial position pct", sig.PositionPct, 0.5, 1e-9)

		// 首轮 50% 卖单成交后（StatusDone）并过冷却，同日再次扫描因 HasPartialSold=true 不再重复减半
		_, _ = e.uc.Transition(ctx, ids[0], StatusRiskChecking, "ok", ActorRisk, nil)
		_, _ = e.uc.Transition(ctx, ids[0], StatusApproved, "ok", ActorRisk, nil)
		_, _ = e.uc.Transition(ctx, ids[0], StatusExecuting, "ok", ActorTrade, nil)
		_, _ = e.uc.Transition(ctx, ids[0], StatusDone, "ok", ActorTrade, nil)
		e.pos.list[0].Available = 500
		ids2, err := e.uc.ScanExits(ctx, asOf.Add(10*time.Minute))
		if err != nil || len(ids2) != 0 {
			t.Fatalf("must not double-halve on same day after partial sold: ids=%v err=%v", ids2, err)
		}
	})

	t.Run("P3 09:20-09:25 call-auction nuclear limit-down queue", func(t *testing.T) {
		aucTime := time.Date(2026, 10, 9, 9, 22, 0, 0, tradecal.Shanghai())
		snap := firstBoard("600000.SH")
		snap.Today = &rules.Bar{Open: 9.90, High: 9.90, Low: 9.90, Close: 9.90}

		e := newEnv(t, nil, nil, snap)
		e.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00}}
		e.signals.put(Signal{
			Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
			StopLoss: 0, TakeProfit: 13.00, TradeDate: tradeDay(asOf.AddDate(0, 0, -1)),
		})
		ids, err := e.uc.ScanExits(ctx, aucTime)
		if err != nil || len(ids) != 1 {
			t.Fatalf("expected P3 nuclear queue exit: ids=%v err=%v", ids, err)
		}
		sig, _ := e.signals.Get(ctx, ids[0])
		if sig.ExitKind != rules.ExitAuctionNuclear || sig.ExitTier != string(rules.ExitTierP3) || sig.OrderStyle != rules.OrderStyleAuctionQueue {
			t.Fatalf("unexpected P3 exit: %+v", sig)
		}
		near(t, "limit down price", sig.Entry, 9.90, 1e-6)
	})

	t.Run("P4 event half-life time stop via EventImpactSource", func(t *testing.T) {
		snap := firstBoard("600000.SH")
		snap.Today = &rules.Bar{Open: 11.10, High: 11.20, Low: 11.05, Close: 11.12, Volume: 5e6, Amount: 5.56e7}
		e := newEnv(t, nil, nil, snap)
		elapsed := 40.0
		halfLife := 24.0
		e.uc.SetEventImpact(fakeEventImpact{impacts: map[string]EventImpactSnapshot{
			"600000.SH": {ElapsedHours: &elapsed, HalfLifeHours: &halfLife},
		}})
		e.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00}}
		e.signals.put(Signal{
			Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
			StopLoss: 10.30, TakeProfit: 13.00, TradeDate: tradeDay(asOf.AddDate(0, 0, -1)),
			// 半衰期只约束因该事件买入的仓位：模型引用了事件事实且消息面看多，事件早于买入。
			Time: asOf.Add(-24 * time.Hour), Evidence: []string{factEventImpact}, Dims: map[string]float64{"news": 72},
		})
		ids, err := e.uc.ScanExits(ctx, asOf)
		if err != nil || len(ids) != 1 {
			t.Fatalf("expected P4 event half-life exit: ids=%v err=%v", ids, err)
		}
		sig, _ := e.signals.Get(ctx, ids[0])
		if sig.ExitKind != rules.ExitEventHalfLife || sig.ExitTier != string(rules.ExitTierP4) {
			t.Fatalf("unexpected P4 event exit: %+v", sig)
		}
	})

	t.Run("P4b peak-drawdown trailing stop derives PeakPrice from bars strictly after buy.TradeDate", func(t *testing.T) {
		// 买入日 T-2 (10/07)，T-1 (10/08, bar[29]) 完整持仓日盘中最高触及 11.95（相对成本 11.00 浮盈 +8.6% >= 6% 启动线），
		// T (10/09) 现价 11.40 自高点回撤 4.6% >= 4%，不显式设置 FactorPeakPrice 也必须触发 P4 移动止盈！
		snap := firstBoard("600000.SH")
		dayPrev := tradeDay(asOf.AddDate(0, 0, -1))
		dayBuy := tradeDay(asOf.AddDate(0, 0, -2))
		for i := range snap.Bars {
			snap.Bars[i].Time = dayPrev.AddDate(0, 0, -(len(snap.Bars)-1-i))
		}
		// 故意把更早的历史高点设为 20.00，确认只取买入日之后的持仓期高点
		snap.Bars[5].High = 20.00
		snap.Bars[len(snap.Bars)-1].High = 11.95
		snap.Today = &rules.Bar{Open: 11.50, High: 11.55, Low: 11.35, Close: 11.40, Volume: 5e6, Amount: 5.75e7}

		e := newEnv(t, nil, nil, snap)
		e.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00}}
		e.signals.put(Signal{
			Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
			StopLoss: 10.30, TakeProfit: 13.50, TradeDate: dayBuy,
		})
		ids, err := e.uc.ScanExits(ctx, asOf)
		if err != nil || len(ids) != 1 {
			t.Fatalf("expected P4b peak-drawdown trailing stop: ids=%v err=%v", ids, err)
		}
		sig, _ := e.signals.Get(ctx, ids[0])
		if sig.ExitKind != rules.ExitTrailingVWAP || sig.ExitTier != string(rules.ExitTierP4) {
			t.Fatalf("unexpected P4b trailing exit: %+v", sig)
		}
	})

	t.Run("P4b buy-day pre-entry intraday high does NOT pollute T+1 peak", func(t *testing.T) {
		// 买入日 10/08（bar[29]）：早盘冲高 12.50 后午后回落至 11.00 买入并收于 11.00；
		// 10/09 T+1 现价 11.40（相对成本 11.00 浮盈 +3.6%，当日最高 11.55）绝不得被 10/08 入场前高点 12.50 误触移动止盈！
		snap := firstBoard("600000.SH")
		dayBuy := tradeDay(asOf.AddDate(0, 0, -1))
		for i := range snap.Bars {
			snap.Bars[i].Time = dayBuy.AddDate(0, 0, -(len(snap.Bars)-1-i))
		}
		snap.Bars[len(snap.Bars)-1].High = 12.50
		snap.Bars[len(snap.Bars)-1].Close = 11.00
		snap.Today = &rules.Bar{Open: 11.35, High: 11.55, Low: 11.30, Close: 11.40, Volume: 5e6, Amount: 5.70e7}

		e := newEnv(t, nil, nil, snap)
		e.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00}}
		execPx := 11.00
		e.signals.put(Signal{
			Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
			StopLoss: 10.30, TakeProfit: 13.50, TradeDate: dayBuy, Entry: 11.00, ExecutedPrice: &execPx,
		})
		ids, err := e.uc.ScanExits(ctx, asOf)
		if err != nil || len(ids) != 0 {
			t.Fatalf("buy-day pre-entry high 12.50 must NOT pollute T+1 peak and trigger trailing stop: ids=%v err=%v", ids, err)
		}
	})

	t.Run("P4b VWAP trailing profit lock derives PeakPrice from Today.High without pre-buy leak", func(t *testing.T) {
		// 成本 11.00，今日冲高至 11.80 (+7.3% >= 6%) 后回落至 11.50（仍浮盈 > 11.00，回撤 2.5% < 4%），
		// 但跌破当日 VWAP 11.65 → 触发 P4 浮盈破均价线锁利！
		snap := firstBoard("600000.SH")
		dayBuy := tradeDay(asOf.AddDate(0, 0, -1))
		for i := range snap.Bars {
			snap.Bars[i].Time = dayBuy.AddDate(0, 0, -(len(snap.Bars)-1-i))
		}
		snap.Bars[len(snap.Bars)-1].High = 11.10
		snap.Today = &rules.Bar{Open: 11.30, High: 11.80, Low: 11.30, Close: 11.50, Volume: 1e7, Amount: 1.165e8}

		e := newEnv(t, nil, nil, snap)
		e.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00}}
		e.signals.put(Signal{
			Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
			StopLoss: 10.30, TakeProfit: 13.50, TradeDate: dayBuy,
		})
		ids, err := e.uc.ScanExits(ctx, asOf)
		if err != nil || len(ids) != 1 {
			t.Fatalf("expected P4b VWAP trailing profit lock: ids=%v err=%v", ids, err)
		}
		sig, _ := e.signals.Get(ctx, ids[0])
		if sig.ExitKind != rules.ExitTrailingVWAP || sig.ExitTier != string(rules.ExitTierP4) {
			t.Fatalf("unexpected P4b VWAP exit: %+v", sig)
		}

		// 验证：买入前的历史高点（20.00）绝不触发虚假移动止盈
		snapNoPeak := firstBoard("600000.SH")
		for i := range snapNoPeak.Bars {
			snapNoPeak.Bars[i].Time = dayBuy.AddDate(0, 0, -(len(snapNoPeak.Bars)-1-i))
		}
		snapNoPeak.Bars[5].High = 20.00
		snapNoPeak.Bars[len(snapNoPeak.Bars)-1].High = 11.10
		snapNoPeak.Today = &rules.Bar{Open: 11.10, High: 11.20, Low: 11.05, Close: 11.15, Volume: 1e7, Amount: 1.115e8}
		e2 := newEnv(t, nil, nil, snapNoPeak)
		e2.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00}}
		e2.signals.put(Signal{
			Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
			StopLoss: 10.30, TakeProfit: 13.50, TradeDate: dayBuy,
		})
		if ids2, err := e2.uc.ScanExits(ctx, asOf); err != nil || len(ids2) != 0 {
			t.Fatalf("pre-buy bar high must not trigger trailing stop: ids=%v err=%v", ids2, err)
		}
	})
}

// ==================== 4. 30 秒急跌三路定性诊断测试 ====================

func TestDiagnoseIntradayDropThreeWay(t *testing.T) {
	snap := firstBoard("600000.SH")
	e := newEnv(t, nil, nil, snap)
	e.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00}}
	e.signals.put(Signal{
		Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
		StopLoss: 10.30, TakeProfit: 13.00, TradeDate: tradeDay(asOf.AddDate(0, 0, -1)),
	})

	t.Run("MarketMispricing holds without panic", func(t *testing.T) {
		resp, err := e.uc.DiagnoseIntradayDrop(ctx, DropDiagnoseRequest{
			Symbol:          "600000.sh",
			Drop30sPct:      rules.Float64Ptr(-0.022),
			IndexDrop30sPct: rules.Float64Ptr(-0.008),
			LeaderSealed:    rules.BoolPtr(true),
			AsOf:            &asOf,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp.Class != rules.DropMarketMispricing || resp.Action != "hold_no_panic" || resp.SellRatio != 0 || resp.RecommendedShares != 0 || !resp.Held {
			t.Fatalf("unexpected MarketMispricing resp: %+v", resp)
		}
	})

	t.Run("LeaderBrokenContagion recommends 70% reduction", func(t *testing.T) {
		resp, err := e.uc.DiagnoseIntradayDrop(ctx, DropDiagnoseRequest{
			Symbol:           "600000.SH",
			Drop30sPct:       rules.Float64Ptr(-0.022),
			LeaderBroken:     rules.BoolPtr(true),
			ContagionEntropy: rules.Float64Ptr(0.45),
			AsOf:             &asOf,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp.Class != rules.DropLeaderBrokenContagion || resp.Action != "reduce_contagion" || resp.RecommendedShares != 700 || resp.OrderStyle != rules.OrderStyleBest5Cancel {
			t.Fatalf("unexpected LeaderBrokenContagion resp: %+v", resp)
		}
		near(t, "contagion sell ratio", resp.SellRatio, 0.70, 1e-9)
	})

	t.Run("IdiosyncraticDump recommends 100% immediate stop", func(t *testing.T) {
		resp, err := e.uc.DiagnoseIntradayDrop(ctx, DropDiagnoseRequest{
			Symbol:     "600000.SH",
			Drop30sPct: rules.Float64Ptr(-0.024),
			OFIZ:       rules.Float64Ptr(-2.2),
			VPINPct:    rules.Float64Ptr(95.0),
			BOCPDProb:  rules.Float64Ptr(0.84),
			AsOf:       &asOf,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp.Class != rules.DropIdiosyncraticDump || resp.Action != "immediate_stop_loss" || resp.RecommendedShares != 1000 || resp.OrderStyle != rules.OrderStyleBest5Cancel {
			t.Fatalf("unexpected IdiosyncraticDump resp: %+v", resp)
		}
	})

	t.Run("missing inputs explicitly reported without fabricating zero", func(t *testing.T) {
		resp, err := e.uc.DiagnoseIntradayDrop(ctx, DropDiagnoseRequest{
			Symbol: "600000.SH",
			AsOf:   &asOf,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp.Class != rules.DropNone || len(resp.MissingInputs) < 5 {
			t.Fatalf("expected missing inputs reported: %+v", resp)
		}
	})

	t.Run("P0 hard stop overrides MarketMispricing without contradictory Action", func(t *testing.T) {
		snapStop := firstBoard("600000.SH")
		// 现价 10.20 击穿止损 10.30
		snapStop.Today = &rules.Bar{Open: 10.80, High: 10.85, Low: 10.15, Close: 10.20, Volume: 5e6, Amount: 5.2e7}
		eP0 := newEnv(t, nil, nil, snapStop)
		eP0.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00}}
		eP0.signals.put(Signal{
			Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
			StopLoss: 10.30, TakeProfit: 13.00, TradeDate: tradeDay(asOf.AddDate(0, 0, -1)),
		})
		resp, err := eP0.uc.DiagnoseIntradayDrop(ctx, DropDiagnoseRequest{
			Symbol:          "600000.SH",
			Drop30sPct:      rules.Float64Ptr(-0.022),
			IndexDrop30sPct: rules.Float64Ptr(-0.008),
			LeaderSealed:    rules.BoolPtr(true),
			AsOf:            &asOf,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp.TriggeredExitTier != rules.ExitTierP0 || resp.Action != "immediate_stop_loss" || resp.SellRatio != 1.0 || resp.RecommendedShares != 1000 || resp.OrderStyle != rules.OrderStyleBest5Cancel {
			t.Fatalf("P0 must override MarketMispricing coherently, got %+v", resp)
		}
	})

	t.Run("P1 limit-up lock exemption zeros RecommendedShares and sets hold_limit_up_exempt", func(t *testing.T) {
		snapSealed := firstBoard("600000.SH")
		snapSealed.Today = &rules.Bar{Open: 11.40, High: 12.10, Low: 11.35, Close: 12.10, Volume: 2e7, Amount: 2.38e8}
		snapSealed.Factors = map[string]float64{rules.FactorSealToFloatMV: 0.025}
		eP1 := newEnv(t, nil, nil, snapSealed)
		eP1.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00}}
		eP1.signals.put(Signal{
			Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
			StopLoss: 10.30, TakeProfit: 11.80, TradeDate: tradeDay(asOf.AddDate(0, 0, -1)),
		})
		resp, err := eP1.uc.DiagnoseIntradayDrop(ctx, DropDiagnoseRequest{
			Symbol:           "600000.SH",
			Drop30sPct:       rules.Float64Ptr(-0.024),
			LeaderBroken:     rules.BoolPtr(true),
			ContagionEntropy: rules.Float64Ptr(0.75),
			AsOf:             &asOf,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp.TriggeredExitTier != rules.ExitTierP1 || resp.Action != "hold_limit_up_exempt" || resp.SellRatio != 0 || resp.RecommendedShares != 0 || resp.OrderStyle != "" {
			t.Fatalf("P1 exemption must suppress sell recommendation cleanly, got %+v", resp)
		}
	})

	t.Run("nil params repo does not panic", func(t *testing.T) {
		ucBare := &Usecase{
			cfg:       Settings{Book: "paper"},
			market:    &fakeMarket{snaps: []rules.Snapshot{firstBoard("600000.SH")}},
			positions: &fakePositions{list: []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11.00}}},
		}
		resp, err := ucBare.DiagnoseIntradayDrop(ctx, DropDiagnoseRequest{
			Symbol:     "600000.SH",
			Drop30sPct: rules.Float64Ptr(-0.025),
			OFIZ:       rules.Float64Ptr(-2.0),
			VPINPct:    rules.Float64Ptr(95.0),
			BOCPDProb:  rules.Float64Ptr(0.85),
			AsOf:       &asOf,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp.Action != "immediate_stop_loss" || resp.RecommendedShares != 1000 {
			t.Fatalf("unexpected bare usecase response: %+v", resp)
		}
	})
}

func TestAttachEventImpactsSkipsAlreadyPopulatedSymbols(t *testing.T) {
	var called []string
	uc := &Usecase{
		eventImpact: countingEventImpact{fn: func(syms []string) { called = append(called, syms...) }},
	}
	snaps := []rules.Snapshot{
		{Symbol: "600000.SH", Factors: map[string]float64{FactorEventDecayedImpact: 0.42}},
		{Symbol: "600001.SH", Factors: map[string]float64{FactorEventHalfLifeHours: 24}},
		{Symbol: "600002.SH"},
	}
	uc.attachEventImpacts(ctx, snaps, asOf)
	if len(called) != 1 || called[0] != "600002.SH" {
		t.Fatalf("expected only missing symbol 600002.SH queried, got %v", called)
	}
}

type countingEventImpact struct {
	fn func([]string)
}

func (c countingEventImpact) EventImpacts(_ context.Context, symbols []string, _ time.Time) (map[string]EventImpactSnapshot, error) {
	c.fn(symbols)
	return map[string]EventImpactSnapshot{}, nil
}

func TestScanHardFilterDropsDelistAndInvestigationBeforeAI(t *testing.T) {
	sDelist := firstBoard("600001.SH")
	sDelist.DelistRisk = true
	sInvest := firstBoard("600002.SH")
	sInvest.UnderInvestigation = true

	e := newEnv(t, scoreAI(95), nil, sDelist, sInvest)
	rep := scan(t, e, ScanRequest{})
	if rep.AICalls != 0 || len(rep.Signals) != 0 {
		t.Fatalf("delist/investigation must be filtered before AI calls: rep=%+v", rep)
	}
	if rep.Dropped[rules.DropDelistRisk] != 1 || rep.Dropped[rules.DropUnderInvestigation] != 1 {
		t.Fatalf("expected HardFilter drop counts for delist & investigation, got %+v", rep.Dropped)
	}
}
