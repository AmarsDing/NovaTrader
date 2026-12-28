package rules

import (
	"fmt"
	"math"
	"time"

	"server/pkg/ashare"
)

// ExitTier 标识 A 股五态动态退出状态机的优先级层级。
type ExitTier string

const (
	ExitTierNone ExitTier = ""
	ExitTierP0   ExitTier = "P0" // 突发致命风险 / 硬止损 / 逻辑证伪（不可豁免）
	ExitTierP1   ExitTier = "P1" // 涨停锁仓豁免（封死涨停且封单健康 >= 1.5%，顺延持有）
	ExitTierP2   ExitTier = "P2" // 炸板衰减 50% 减仓 / 破 +5% 或二封失败全清
	ExitTierP3   ExitTier = "P3" // 次日 T+1 09:20-09:25 集合竞价分层处置
	ExitTierP4   ExitTier = "P4" // 移动止盈 / VWAP 破位 / 30s 急跌归因 / 止盈 / 事件半衰期 / 退潮 / 时间止损
)

// 委托执行风格建议（供下游 EMS/交易通道选用）。
const (
	OrderStyleLimit        = "limit"
	OrderStyleBest5Cancel  = "best5_cancel"
	OrderStyleAuctionQueue = "auction_queue"
)

const (
	defaultHealthySealRatio   = 0.015 // 1.5% 封单额 / 流通市值
	defaultSealCollapsePct    = 0.70  // 10 秒封单骤降 > 70%
	defaultBrokenBoardMins    = 3.0   // 炸板 3 分钟无法回封
	defaultBrokenBoardFloor   = 0.5   // 炸板后涨幅跌破涨停幅度的一半全清（10cm→+5%，20cm→+10%，30cm→+15%）
	defaultTrailingLockProfit = 0.06  // 浮盈 >= 6% 开启移动止盈
	defaultTrailingDrawdown   = 0.04  // 自高点回撤 >= 4% 止盈锁利
)

// shanghaiLoc 是 A 股交易时区（Asia/Shanghai，UTC+8），用于统一归一化 UTC/任意时区时间戳。
var shanghaiLoc = func() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}()

// finiteFloat 严格校验可选浮点指针：nil / NaN / Inf 一律视为缺失（「没取到 ≠ 0」）。
func finiteFloat(p *float64) (float64, bool) {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return 0, false
	}
	return *p, true
}

// DropClass 是盘中 30 秒急跌三路定性分类。
type DropClass string

const (
	DropNone                  DropClass = "none"
	DropMarketMispricing      DropClass = "MarketMispricing"      // 指数误杀（龙头封死，不割地板）
	DropLeaderBrokenContagion DropClass = "LeaderBrokenContagion" // 龙头炸板传递熵传导（立即撤退 70%-100%）
	DropIdiosyncraticDump     DropClass = "IdiosyncraticDump"     // 个股独立派发（OFI 翻负 + VPIN > 92% + BOCPD 确认，瞬间止损）
)

// IntradayDropInput 是盘中 30 秒急跌三路定性器的输入。
// 所有字段均为指针，严格遵守「没取到 ≠ 0」。
type IntradayDropInput struct {
	Drop30sPct       *float64 // 近 30 秒个股涨跌幅（负数，如 -0.025 表示急跌 2.5%）
	IndexDrop30sPct  *float64 // 同期大盘指数 30 秒涨跌幅（负数）
	LeaderSealed     *bool    // 板块龙头是否封死涨停
	LeaderBroken     *bool    // 板块龙头是否炸板
	ContagionEntropy *float64 // 板块传递熵 / 联动强度 [0, 1]
	OFIZ             *float64 // 个股订单流失衡 Z-Score
	VPINPct          *float64 // 个股 VPIN 历史分位（0..1，兼容 0..100）
	BOCPDProb        *float64 // BOCPD 变点确认后验概率 [0, 1]
}

// DropDiagnosis 是盘中 30 秒急跌三路定性结果。
type DropDiagnosis struct {
	Class      DropClass
	SellRatio  float64 // 建议减仓比例（0=不割地板，0.7..1.0=传导撤退，1.0=独立派发全清）
	Confidence float64
	Reason     string
}

// ClassifyIntradayDrop 执行盘中 30 秒急跌三路定性：
//  1. IdiosyncraticDump：OFI 翻负 + VPIN > 92% + BOCPD 变点确认（>=0.70，或未提供 BOCPD 但 OFI < -1.5）→ 100% 瞬间止损；
//  2. LeaderBrokenContagion：板块龙头炸板传导 → 70%–100% 立即撤退；
//  3. MarketMispricing：指数同步急跌且板块龙头仍封死 → 0% 卖出（指数误杀不割地板）。
func ClassifyIntradayDrop(in IntradayDropInput) DropDiagnosis {
	drop, okDrop := finiteFloat(in.Drop30sPct)
	if !okDrop || drop > -0.015 {
		return DropDiagnosis{Class: DropNone}
	}

	// 1. 个股独立派发（高毒性微结构优先，避免被大盘下跌掩盖）
	if ofi, okOFI := finiteFloat(in.OFIZ); okOFI && ofi < -eps {
		if rawVPIN, okVPIN := finiteFloat(in.VPINPct); okVPIN {
			vpin := normPercentile(rawVPIN)
			if vpin > 0.92+eps {
				if bocpd, okBOCPD := finiteFloat(in.BOCPDProb); okBOCPD {
					if bocpd >= 0.70-eps {
						return DropDiagnosis{
							Class:      DropIdiosyncraticDump,
							SellRatio:  1.0,
							Confidence: 0.92,
							Reason: fmt.Sprintf("30s 急跌 %.2f%%，OFI=%.2f<0 + VPIN=%.1f%% + BOCPD=%.2f 确认个股独立派发",
								drop*100, ofi, vpin*100, bocpd),
						}
					}
				} else if ofi < -1.5 {
					return DropDiagnosis{
						Class:      DropIdiosyncraticDump,
						SellRatio:  1.0,
						Confidence: 0.80,
						Reason: fmt.Sprintf("30s 急跌 %.2f%%，OFI=%.2f<-1.5 + VPIN=%.1f%% 判定个股独立派发",
							drop*100, ofi, vpin*100),
					}
				}
			}
		}
	}

	// 2. 龙头炸板传递熵传导
	if in.LeaderBroken != nil && *in.LeaderBroken {
		ratio := 0.70
		if ent, okEnt := finiteFloat(in.ContagionEntropy); (okEnt && ent >= 0.60-eps) || drop <= -0.03 {
			ratio = 1.0
		}
		return DropDiagnosis{
			Class:      DropLeaderBrokenContagion,
			SellRatio:  ratio,
			Confidence: 0.88,
			Reason:     fmt.Sprintf("30s 急跌 %.2f%% 且板块龙头炸板传导，立即撤退 %.0f%%", drop*100, ratio*100),
		}
	}

	// 3. 指数误杀（大盘急跌但板块龙头封死，不割地板）
	if idxDrop, okIdx := finiteFloat(in.IndexDrop30sPct); okIdx && idxDrop <= -0.005+eps && in.LeaderSealed != nil && *in.LeaderSealed {
		return DropDiagnosis{
			Class:      DropMarketMispricing,
			SellRatio:  0,
			Confidence: 0.85,
			Reason:     fmt.Sprintf("大盘 30s 急跌 %.2f%% 引发误杀，但板块龙头封死涨停，暂不割地板", idxDrop*100),
		}
	}

	return DropDiagnosis{Class: DropNone}
}

// ExitContext 是五态动态退出状态机 ExitV2 的完整上下文。
// 所有可选微结构/事件字段均为指针，nil 严格表示未取到（「没取到 ≠ 0」）。
type ExitContext struct {
	HoldMax int // 最长持有交易日（0 表示禁用常规时间止损）

	// P0 逻辑证伪
	LogicInvalidated bool
	LogicReason      string

	// P1 / P2 涨停封单与炸板微结构
	SealToFloatMV  *float64 // 当前封单额 / 流通市值（>=0.015 为健康封单）
	SealDrop10sPct *float64 // 10 秒封单骤降比例（>0.70 触发减仓预警）
	BrokenMinutes  *float64 // 炸板未回封持续分钟数（>=3 配合破 VWAP 触发 50% 减仓）
	ResealFailed   *bool    // 二封失败确认（触发全清）
	HasPartialSold bool     // 今日是否已完成 P2 50% 减仓

	// P3 次日 09:20-09:25 集合竞价分层处置
	InCallAuction bool     // 显式指定处于竞价窗；false 时也会按 s.AsOf (09:20..09:25) 自动判定
	AuctionGap    *float64 // 竞价涨幅；nil 时用 Today.Open/PrevClose - 1
	ExpectedGap   *float64 // 预期竞价涨幅

	// P4 移动止盈 / VWAP / 事件半衰期
	// 事件三字段只能来自「这笔仓位因该事件买入」的事件；与买入理由无关的事件调用方必须留 nil，
	// 否则任何挂着旧新闻的持仓次日没涨过 3% 就会被清掉。
	VWAP                *float64 // 当日均价 VWAP
	PeakPrice           *float64 // 持仓期最高价
	TrailingDrawdownPct *float64 // 高点允许回撤（nil 时按 ATR 与板块涨跌幅自适应计算）
	MinProfitLockPct    *float64 // 启动移动止盈的最低浮盈（nil 时按板块涨跌幅缩放默认 6%）
	EventElapsedHours   *float64 // 驱动事件已过去小时数
	EventHalfLifeHours  *float64 // 驱动事件半衰期小时数
	EventCARReached75P  *bool    // 是否触及历史 CAR 75 分位

	// StrictPartialTrim 为 true 时，可用股数不足以按 A 股最小交易单位拆手（如仅剩 100 股）
	// 的部分减仓请求不自动升级为 100% 清仓，而是返回不触发（0 股）。
	StrictPartialTrim bool

	// P4 盘中 30 秒急跌三路定性
	Drop *IntradayDropInput
}

// ExitDecision 是五态退出机的结构化裁决结果。
type ExitDecision struct {
	Plan            Plan
	Triggered       bool
	Tier            ExitTier
	Exempted        bool // true 表示触发 P1 涨停锁仓豁免
	ExemptReason    string
	HoldExtended    int     // P1 豁免顺延交易日数
	SellRatio       float64 // 实际卖出占可用股数比例 (0..1]
	EscalatedToFull bool    // true 表示因 <200 股无法拆手，部分减仓已显式升级为全仓清出
	OrderStyle      string
	DropDiagnosis   *DropDiagnosis
}

// Exit 保持向后兼容签名，无缝委托至五态动态退出机 ExitV2。
// 只在盘中（Today 不为空）且有可卖股数时给出卖出计划。
func Exit(s Snapshot, pos Position, holdMax int, price PriceParams) (Plan, bool) {
	ctx := ExitContext{}
	if pos.Exit != nil {
		ctx = *pos.Exit
	}
	if ctx.HoldMax == 0 {
		ctx.HoldMax = holdMax
	}
	dec := ExitV2(s, pos, ctx, price)
	if !dec.Triggered {
		return Plan{}, false
	}
	return dec.Plan, true
}

// ExitV2 执行 A 股五态动态退出状态机（P0 → P1 → P2 → P3 → P4）。
func ExitV2(s Snapshot, pos Position, ctx ExitContext, price PriceParams) ExitDecision {
	if s.Today == nil || pos.Available <= 0 {
		return ExitDecision{}
	}

	last := s.Last()
	if !isFinite(last) || last <= 0 {
		return ExitDecision{}
	}
	prev := s.PrevClose()
	up, down, limErr := todayLimits(s)
	hasLimits := limErr == nil && up > 0 && down > 0
	isSealedUp := hasLimits && last >= up-eps
	isLimitDown := hasLimits && last <= down+eps
	touchedUp := hasLimits && s.Today.High >= up-eps

	sealRatio, hasSealRatio := resolveOptFloat(ctx.SealToFloatMV, s, FactorSealToFloatMV)
	vwap, hasVWAP := resolveOptFloat(ctx.VWAP, s, FactorVWAP)

	buildSell := func(tier ExitTier, kind, reason string, ratio float64, style string, pxOverride float64, diag *DropDiagnosis) ExitDecision {
		px := pxOverride
		if px <= 0 {
			var err error
			px, err = price.SellPrice(s)
			if err != nil || px <= 0 {
				return ExitDecision{}
			}
		}
		shares, escalated := CalcSellShares(s.Symbol, pos.Available, ratio, !ctx.StrictPartialTrim)
		if shares <= 0 {
			return ExitDecision{}
		}
		actualRatio := float64(shares) / float64(pos.Available)
		if escalated {
			reason += "（可用不足200股无法按A股100股最小单位拆手，已显式升级为全仓清出）"
		}
		return ExitDecision{
			Plan: Plan{
				Side:     SideSell,
				Price:    px,
				Shares:   shares,
				Reason:   reason,
				ExitKind: kind,
			},
			Triggered:       true,
			Tier:            tier,
			SellRatio:       actualRatio,
			EscalatedToFull: escalated,
			OrderStyle:      style,
			DropDiagnosis:   diag,
		}
	}

	// ==================== P0：突发致命风险 / 硬止损 / 逻辑证伪（最高优先级，绝不豁免） ====================
	if isFinite(pos.StopLoss) && pos.StopLoss > 0 && last <= pos.StopLoss+eps {
		return buildSell(ExitTierP0, ExitStopLoss,
			fmt.Sprintf("P0 硬止损：现价 %.2f 触及止损 %.2f", last, pos.StopLoss),
			1.0, OrderStyleBest5Cancel, 0, nil)
	}
	if s.NegativeNews {
		return buildSell(ExitTierP0, ExitBadNews,
			"P0 突发利空：价格笼子内抢跑清仓",
			1.0, OrderStyleBest5Cancel, 0, nil)
	}
	logicInvalid := ctx.LogicInvalidated || s.LogicInvalidated
	if !logicInvalid {
		if flag, ok := s.FactorBool(FactorLogicInvalidated); ok && flag {
			logicInvalid = true
		}
	}
	if logicInvalid {
		msg := "P0 逻辑证伪红线命中，无条件清仓"
		if ctx.LogicReason != "" {
			msg = "P0 逻辑证伪：" + ctx.LogicReason
		}
		return buildSell(ExitTierP0, ExitLogicInvalid, msg, 1.0, OrderStyleBest5Cancel, 0, nil)
	}

	// ==================== P1：涨停锁仓豁免 ====================
	sealDrop10s, hasSealDrop10s := finiteFloat(ctx.SealDrop10sPct)
	sealCollapsing := hasSealDrop10s && sealDrop10s > defaultSealCollapsePct+eps
	if isSealedUp && !sealCollapsing && hasSealRatio && sealRatio >= defaultHealthySealRatio-eps {
		return ExitDecision{
			Triggered:    false,
			Tier:         ExitTierP1,
			Exempted:     true,
			HoldExtended: 1,
			ExemptReason: fmt.Sprintf("P1 涨停锁仓豁免：封死涨停且封单比 %.2f%% >= 1.5%%，豁免止盈/退潮/时间止损并顺延 1 日", sealRatio*100),
		}
	}

	// ==================== P2：炸板衰减分批止盈与二封失败全清 ====================
	if isSealedUp && sealCollapsing && !ctx.HasPartialSold {
		return buildSell(ExitTierP2, ExitBrokenBoardPartial,
			fmt.Sprintf("P2 封单骤降 %.0f%% (>70%%)，先兑现 50%% 利润", sealDrop10s*100),
			0.5, OrderStyleLimit, 0, nil)
	}
	if touchedUp && !isSealedUp {
		// 二封失败或回落破 +5%：全清
		if ctx.ResealFailed != nil && *ctx.ResealFailed {
			return buildSell(ExitTierP2, ExitBrokenBoardFull,
				"P2 炸板二封失败，全仓兑现离场",
				1.0, OrderStyleBest5Cancel, 0, nil)
		}
		// 地板按板块涨停幅度折算：20cm 票从 +20% 炸到 +6% 时若仍用 10cm 的 +5% 线，等于回吐 14 个点还不走。
		floor := defaultBrokenBoardFloor * 0.10
		if ratio, rerr := ashare.RatioOn(s.Symbol, s.ST, s.AsOf); rerr == nil && ratio > 0 {
			floor = defaultBrokenBoardFloor * ratio
		}
		if prev > 0 && last/prev-1 < floor-eps {
			return buildSell(ExitTierP2, ExitBrokenBoardFull,
				fmt.Sprintf("P2 炸板跌破 +%g%%（现涨 %.2f%%），全仓离场", floor*100, (last/prev-1)*100),
				1.0, OrderStyleBest5Cancel, 0, nil)
		}
		// 炸板 >= 3 分钟无法回封且破 VWAP，或封单骤降 > 70%：先减半 50%
		// 严格遵守「没取到 ≠ 0」：VWAP 缺失时绝不误判为破 VWAP。
		if !ctx.HasPartialSold {
			brokenMins, hasBrokenMins := finiteFloat(ctx.BrokenMinutes)
			brokenLong := hasBrokenMins && brokenMins >= defaultBrokenBoardMins-eps
			belowVWAP := hasVWAP && last < vwap-eps
			if (brokenLong && belowVWAP) || sealCollapsing {
				return buildSell(ExitTierP2, ExitBrokenBoardPartial,
					"P2 炸板衰减未回封且走弱，先兑现 50% 仓位",
					0.5, OrderStyleLimit, 0, nil)
			}
		}
	}

	// ==================== P3：次日 T+1 09:20-09:25 集合竞价分层处置 ====================
	if pos.HoldDays >= 1 && (ctx.InCallAuction || isCallAuctionWindow(s.AsOf)) {
		// P3a：核按钮跌停排队抢跑
		if isLimitDown || (hasLimits && s.Today.Open > 0 && s.Today.Open <= down+eps) {
			return buildSell(ExitTierP3, ExitAuctionNuclear,
				fmt.Sprintf("P3 竞价核按钮跌停（%.2f），挂跌停价抢跑排队", down),
				1.0, OrderStyleAuctionQueue, down, nil)
		}
		gap, hasGap := resolveAuctionGap(ctx, s, prev)
		if hasGap {
			// P3b：低开不及预期
			expGap, hasExpGap := finiteFloat(ctx.ExpectedGap)
			if (hasExpGap && gap < expGap-0.02-eps) || gap < -0.02-eps {
				return buildSell(ExitTierP3, ExitAuctionWeak,
					fmt.Sprintf("P3 竞价低开不及预期（%.2f%%），全仓撤退", gap*100),
					1.0, OrderStyleAuctionQueue, 0, nil)
			}
			// P3c：高开不封且破开盘价，先减半 50%（仅首轮减半，防止竞价多 tick 重复连砍）
			if !ctx.HasPartialSold && gap >= 0.02-eps && !isSealedUp && s.Today.Open > 0 && last < s.Today.Open-eps {
				return buildSell(ExitTierP3, ExitAuctionHighBreak,
					fmt.Sprintf("P3 竞价高开 %.2f%% 不封且破开盘价 %.2f，先减半 50%%", gap*100, s.Today.Open),
					0.5, OrderStyleLimit, 0, nil)
			}
		}
	}

	// ==================== P4：30s 急跌定性 + 移动止盈/VWAP + 止盈 + 事件半衰期 + 退潮 + 时间止损 ====================
	var dropDiag *DropDiagnosis
	if ctx.Drop != nil {
		d := ClassifyIntradayDrop(*ctx.Drop)
		if d.Class != DropNone {
			dropDiag = &d
			switch d.Class {
			case DropIdiosyncraticDump:
				return buildSell(ExitTierP4, ExitIdiosyncraticDump,
					"P4 "+d.Reason, d.SellRatio, OrderStyleBest5Cancel, 0, dropDiag)
			case DropLeaderBrokenContagion:
				return buildSell(ExitTierP4, ExitContagion,
					"P4 "+d.Reason, d.SellRatio, OrderStyleBest5Cancel, 0, dropDiag)
			case DropMarketMispricing:
				// 指数误杀且龙头封死：不割地板，抑制 P4 非硬性卖出
				return ExitDecision{
					Triggered:     false,
					Tier:          ExitTierP4,
					ExemptReason:  d.Reason,
					DropDiagnosis: dropDiag,
				}
			}
		}
	}

	// P4b：ATR 与板块涨跌幅自适应移动止盈 / 浮盈破 VWAP 锁利
	if peak, okPeak := finiteFloat(ctx.PeakPrice); isFinite(pos.AvgCost) && pos.AvgCost > 0 && okPeak && peak > 0 {
		atrPeriod := price.ATRPeriod
		if atrPeriod <= 0 {
			atrPeriod = DefaultPrice().ATRPeriod
		}
		minLock, trailDD := AdaptiveTrailingParams(s, peak, atrPeriod)
		if v, ok := finiteFloat(ctx.MinProfitLockPct); ok && v > 0 {
			minLock = v
		}
		if v, ok := finiteFloat(ctx.TrailingDrawdownPct); ok && v > 0 {
			trailDD = v
		}
		if peak >= pos.AvgCost*(1+minLock)-eps {
			if last <= peak*(1-trailDD)+eps {
				return buildSell(ExitTierP4, ExitTrailingVWAP,
					fmt.Sprintf("P4 移动止盈：自高点 %.2f 回撤 %.2f%%（阈值 %.2f%%）触发锁利", peak, (1-last/peak)*100, trailDD*100),
					1.0, OrderStyleLimit, 0, dropDiag)
			}
			if hasVWAP && last < vwap-eps && last > pos.AvgCost {
				return buildSell(ExitTierP4, ExitTrailingVWAP,
					fmt.Sprintf("P4 浮盈破均价线：现价 %.2f < VWAP %.2f，锁利离场", last, vwap),
					1.0, OrderStyleLimit, 0, dropDiag)
			}
		}
	}

	// P4c：固定目标止盈
	if isFinite(pos.TakeProfit) && pos.TakeProfit > 0 && last >= pos.TakeProfit-eps {
		return buildSell(ExitTierP4, ExitTakeProfit,
			fmt.Sprintf("现价 %.2f 触及止盈 %.2f", last, pos.TakeProfit),
			1.0, OrderStyleLimit, 0, dropDiag)
	}

	// P4d：事件驱动退场（触及历史 CAR 75 分位 或 超 1.5 倍半衰期未走强）
	if ctx.EventCARReached75P != nil && *ctx.EventCARReached75P {
		return buildSell(ExitTierP4, ExitEventHalfLife,
			"P4 事件兑现：已达历史 CAR 75 分位止盈离场",
			1.0, OrderStyleLimit, 0, dropDiag)
	}
	if elapsed, okE := finiteFloat(ctx.EventElapsedHours); okE {
		if halfLife, okH := finiteFloat(ctx.EventHalfLifeHours); okH && halfLife > 0 {
			if elapsed >= 1.5*halfLife-eps {
				if pos.AvgCost <= 0 || last < pos.AvgCost*1.03-eps {
					return buildSell(ExitTierP4, ExitEventHalfLife,
						fmt.Sprintf("P4 事件半衰期时间止损：已过 %.1fh >= 1.5×%.1fh 未走强", elapsed, halfLife),
						1.0, OrderStyleLimit, 0, dropDiag)
				}
			}
		}
	}

	// P4e：情绪退潮
	if s.Stage == StageFade {
		return buildSell(ExitTierP4, ExitSentiment, "情绪退潮", 1.0, OrderStyleLimit, 0, dropDiag)
	}

	// P4f：持仓天数上限
	if ctx.HoldMax > 0 && pos.HoldDays >= ctx.HoldMax {
		return buildSell(ExitTierP4, ExitTime,
			fmt.Sprintf("已持有 %d 个交易日，上限 %d", pos.HoldDays, ctx.HoldMax),
			1.0, OrderStyleLimit, 0, dropDiag)
	}

	return ExitDecision{DropDiagnosis: dropDiag}
}

func resolveOptFloat(ptr *float64, s Snapshot, factorKey string) (float64, bool) {
	if ptr != nil && !math.IsNaN(*ptr) && !math.IsInf(*ptr, 0) {
		return *ptr, true
	}
	return s.Factor(factorKey)
}

func resolveAuctionGap(ctx ExitContext, s Snapshot, prev float64) (float64, bool) {
	if ctx.AuctionGap != nil && !math.IsNaN(*ctx.AuctionGap) && !math.IsInf(*ctx.AuctionGap, 0) {
		return *ctx.AuctionGap, true
	}
	if s.Today != nil && prev > 0 && s.Today.Open > 0 {
		return s.Today.Open/prev - 1, true
	}
	return 0, false
}

// isCallAuctionWindow 判断是否处于次日集合竞价不可撤单处置窗 09:20–09:25（统一按 Asia/Shanghai UTC+8 判定）。
func isCallAuctionWindow(t time.Time) bool {
	if t.IsZero() {
		return false
	}
	t = t.In(shanghaiLoc)
	m := t.Hour()*60 + t.Minute()
	return m >= 9*60+20 && m <= 9*60+25
}

// AdaptiveTrailingParams 按股票 ATR 与所属板块涨跌停幅度（10% 主板 / 20% 创业板科创板 / 30% 北交所）
// 计算自适应移动止盈启动浮盈与允许回撤：
//   - boardMult = clamp(1 + 0.5*(limitRatio/0.10 - 1), 0.75, 2.0)（10%→1.0, 20%→1.5, 30%→2.0）
//   - drawdown  = clamp(1.5 * ATR / peak * boardMult, 0.025*boardMult, 0.08*boardMult)
//   - ATR 缺失时回退至 defaultTrailingDrawdown * boardMult。
func AdaptiveTrailingParams(s Snapshot, peak float64, atrPeriod int) (minLock, drawdown float64) {
	boardMult := trailingBoardScale(s)
	minLock = defaultTrailingLockProfit * boardMult
	floorDD := 0.025 * boardMult
	capDD := 0.08 * boardMult
	if atrPeriod <= 0 {
		atrPeriod = DefaultPrice().ATRPeriod
	}
	if peak > 0 {
		if atr, ok := ATR(s.Bars, atrPeriod); ok && atr > 0 && isFinite(atr) {
			raw := 1.5 * (atr / peak) * boardMult
			return minLock, clamp(raw, floorDD, capDD)
		}
	}
	return minLock, clamp(defaultTrailingDrawdown*boardMult, floorDD, capDD)
}

func trailingBoardScale(s Snapshot) float64 {
	ratio, err := ashare.RatioOn(s.Symbol, s.ST, s.AsOf)
	if err != nil || !isFinite(ratio) || ratio <= 0 {
		return 1.0
	}
	return clamp(1.0+0.5*(ratio/0.10-1.0), 0.75, 2.0)
}

// CalcSellShares 按比例计算合规的 A 股卖出股数，并明确报告是否因无法拆手升级为全仓清出。
// 规则：
//  1. ratio >= 1 时全仓卖出，escalated=false；
//  2. 优先按 100 股整手向下取整，其次尝试科创板/北交所 1 股增量合法卖单（均严格 < available）；
//  3. 100 < available < 200 且存在碎股尾数时，优先选择距目标最近的合法部分减仓手数（available%100 或 100），
//     绝不静默升级为 100% 清仓；
//  4. 仅当不存在任何严格小于 available 的合法部分卖单（例如主板/创业板仅余 100 股单手）时：
//     allowFullFallback && ratio >= 0.5 才显式升级为全仓（escalated=true），否则返回 (0, false)。
func CalcSellShares(symbol string, available int, ratio float64, allowFullFallback bool) (shares int, escalated bool) {
	if available <= 0 || ratio <= 0 || !isFinite(ratio) {
		return 0, false
	}
	if ratio >= 1.0-eps {
		return available, false
	}
	canPartial := func(want int) bool {
		if want <= 0 || want >= available {
			return false
		}
		ok, err := ashare.CanSell(symbol, available, want)
		if err != nil {
			// 测试夹具非标准代码时允许整手部分卖
			return want%100 == 0
		}
		return ok
	}

	raw := int(math.Floor(float64(available)*ratio + eps))
	// 优先精确匹配目标股数（兼容科创板 >=200 / 北交所 >=100 的 1 股步长，以及主板恰好带出碎股尾数保留整手）
	if canPartial(raw) {
		return raw, false
	}
	lot := (raw / 100) * 100
	if canPartial(lot) {
		return lot, false
	}
	// <200 股且含碎股尾数（如 150 股）：在合法部分卖单候选（碎股尾数 oddTail 与 100 股整手）
	// 中选最接近 raw 的数量（等距优先卖碎股尾数以保留整手），避免静默 100% 清仓。
	if available > 100 && available < 200 {
		best := 0
		bestDist := math.MaxInt
		oddTail := available % 100
		for _, cand := range []int{oddTail, 100} {
			if !canPartial(cand) {
				continue
			}
			dist := raw - cand
			if dist < 0 {
				dist = -dist
			}
			if best == 0 || dist < bestDist {
				best = cand
				bestDist = dist
			}
		}
		if best > 0 {
			return best, false
		}
	}

	if allowFullFallback && ratio >= 0.5-eps {
		return available, true
	}
	return 0, false
}

func calcSellShares(symbol string, available int, ratio float64) int {
	shares, _ := CalcSellShares(symbol, available, ratio, true)
	return shares
}
