package biz

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"server/pkg/events"
	"server/pkg/rules"
)

// DropDiagnoseRequest 是盘中 30 秒急跌三路定性诊断请求（POST /v1/strategy/diagnose-drop）。
// 所有观测值均为指针，严格遵守「没取到 ≠ 0」：nil 表示未采集，绝不以 0 冒充。
type DropDiagnoseRequest struct {
	Symbol           string     `json:"symbol"`
	Book             string     `json:"book,omitempty"`
	Drop30sPct       *float64   `json:"drop_30s_pct"`
	IndexDrop30sPct  *float64   `json:"index_drop_30s_pct"`
	LeaderSealed     *bool      `json:"leader_sealed"`
	LeaderBroken     *bool      `json:"leader_broken"`
	ContagionEntropy *float64   `json:"contagion_entropy"`
	OFIZ             *float64   `json:"ofi_z"`
	VPINPct          *float64   `json:"vpin_pct"`
	BOCPDProb        *float64   `json:"bocpd_prob"`
	AsOf             *time.Time `json:"as_of,omitempty"`
}

// DropDiagnoseResponse 是盘中 30 秒急跌三路定性的确定性诊断与处置建议（不直接下单）。
type DropDiagnoseResponse struct {
	Symbol            string          `json:"symbol"`
	AsOf              time.Time       `json:"as_of"`
	Held              bool            `json:"held"`
	Quantity          int             `json:"quantity"`
	AvailableShares   int             `json:"available_shares"`
	AvgCost           *float64        `json:"avg_cost"`
	Class             rules.DropClass `json:"class"`  // MarketMispricing | LeaderBrokenContagion | IdiosyncraticDump | none
	Action            string          `json:"action"` // hold_no_panic | reduce_contagion | immediate_stop_loss | monitor
	SellRatio         float64         `json:"sell_ratio"`
	RecommendedShares int             `json:"recommended_shares"`
	OrderStyle        string          `json:"order_style,omitempty"`
	Confidence        float64         `json:"confidence"`
	Reason            string          `json:"reason"`
	MissingInputs     []string        `json:"missing_inputs"`
	TriggeredExitTier rules.ExitTier  `json:"triggered_exit_tier,omitempty"`
	TriggeredExitKind string          `json:"triggered_exit_kind,omitempty"`
}

// ScanExits 检查可卖持仓，经 V2 五态动态退出状态机 rules.ExitV2 出卖出信号。
// 优先级：P0 致命风险/硬止损/逻辑证伪 → P1 涨停锁仓豁免 → P2 炸板衰减 50% 减仓/全清
// → P3 次日 09:20-09:25 集合竞价分层 → P4 30s 急跌三路定性/VWAP 移动止盈/固定止盈/事件半衰期/退潮/时间止损。
// Kill Switch 不影响卖出。
func (uc *Usecase) ScanExits(ctx context.Context, asOf time.Time) ([]int, error) {
	uc.exitMu.Lock()
	defer uc.exitMu.Unlock()
	if asOf.IsZero() {
		asOf = time.Now()
	}
	ctx = events.OpenTrace(ctx)
	trace := events.TraceID(ctx)
	holdings, err := uc.positions.Holdings(ctx, uc.cfg.Book)
	if err != nil {
		return nil, fmt.Errorf("strategy: positions: %w", err)
	}
	byCode := map[string]Holding{}
	var symbols []string
	for _, h := range holdings {
		if h.Available > 0 {
			byCode[h.Symbol] = h
			symbols = append(symbols, h.Symbol)
		}
	}
	uc.watch = symbols
	if len(symbols) == 0 {
		return nil, nil
	}
	snaps, err := uc.market.Snapshots(ctx, symbols, asOf)
	if err != nil {
		return nil, fmt.Errorf("strategy: snapshots: %w", err)
	}
	// M13-T01 + V2：挂载情绪阶段、双轴 Overlay、当日利空与事件半衰期上下文。
	uc.attachStage(ctx, snaps, asOf, nil)
	uc.attachOverlay(ctx, snaps, asOf)
	uc.attachNews(ctx, snaps, symbols, asOf, nil)
	uc.attachEventImpacts(ctx, snaps, asOf)

	p := uc.loadParams(ctx)
	// B4：出口扫描按策略名取策略定义，在册声明式策略同一装载口径。
	p.Strategies = uc.mergeLibrary(ctx, p.Strategies, nil)
	day := tradeDay(asOf)
	partialSold := uc.todayPartialSoldSet(ctx, day)

	var ids []int
	for _, s := range snaps {
		h, ok := byCode[s.Symbol]
		if !ok {
			continue
		}
		buy, err := uc.signals.LastDoneBuy(ctx, uc.cfg.Book, s.Symbol)
		if err != nil {
			return ids, err
		}
		pos := rules.Position{Symbol: h.Symbol, Quantity: h.Quantity, Available: h.Available, AvgCost: h.AvgCost}
		opened := ""
		if buy != nil {
			opened = buy.Strategy
			pos.HoldDays = uc.holdDays(buy.TradeDate, day)
			buy = uc.rebaseBuy(s, buy, &pos)
		}
		st := rules.ByName(p.Strategies, opened)
		holdMax := resolveHoldMax(st, buy)
		exitCtx := buildExitContext(s, buy, holdMax, partialSold[s.Symbol])

		dec := rules.ExitV2(s, pos, exitCtx, p.Price)
		if dec.Exempted {
			uc.infof("exit exempt %s [%s]: %s", s.Symbol, dec.Tier, dec.ExemptReason)
			continue
		}
		if dec.DropDiagnosis != nil && dec.DropDiagnosis.Class == rules.DropMarketMispricing {
			uc.infof("exit suppress %s [MarketMispricing]: %s", s.Symbol, dec.ExemptReason)
			continue
		}

		var plan rules.Plan
		var exitTier, orderStyle string
		sellRatio := 1.0
		triggered := dec.Triggered
		if triggered {
			plan = dec.Plan
			exitTier = string(dec.Tier)
			orderStyle = dec.OrderStyle
			if dec.SellRatio > 0 && dec.SellRatio <= 1 {
				sellRatio = dec.SellRatio
			}
		} else if holdMax == 0 && st != nil {
			// 对不透明自定义/DSL 策略（buy.HoldDaysMax 未落库时）兜底走其 ExitPlan 时间链。
			if fallbackPlan, fok := st.ExitPlan(ctx, s, pos); fok {
				plan = fallbackPlan
				exitTier = string(rules.ExitTierP4)
				orderStyle = rules.OrderStyleLimit
				triggered = true
			}
		}
		if !triggered {
			continue
		}

		blocked, err := uc.sellBlocked(ctx, s, plan.ExitKind, asOf, p)
		if err != nil {
			return ids, err
		}
		if blocked {
			continue
		}
		sig := &Signal{
			Book: uc.cfg.Book, Time: asOf, TradeDate: day, Symbol: s.Symbol, Name: s.Name,
			Side: rules.SideSell, Strategy: opened, VersionID: p.VersionID,
			Entry: plan.Price, EntryLow: plan.Price, EntryHigh: plan.Price,
			StopLoss: pos.StopLoss, TakeProfit: pos.TakeProfit,
			PositionPct: sellRatio, ValidUntil: validSellUntil(asOf, p.TTL),
			ExitKind: plan.ExitKind, ExitTier: exitTier, OrderStyle: orderStyle,
			Reason: plan.Reason, Status: StatusPending, TraceID: trace,
		}
		id, err := uc.signals.Create(ctx, sig, signalEnvelope)
		if err != nil {
			return ids, fmt.Errorf("strategy: create sell signal: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// rebaseBuy 把买入信号里的原始价（止损/止盈/入场/成交价）折算到当前除权口径，写入 pos 并返回折算后的副本。
// 不折算时 10 送 10 次日现价腰斩、派息 5% 次日现价下移，都会立刻「触及止损」把仓位清掉。
func (uc *Usecase) rebaseBuy(s rules.Snapshot, buy *Signal, pos *rules.Position) *Signal {
	pos.StopLoss, pos.TakeProfit = buy.StopLoss, buy.TakeProfit
	k, ok := s.AdjSince(buy.TradeDate)
	if !ok {
		uc.warnf("exit %s: 买入日 %s 不在日线窗口内，止损按原价执行，期间若有除权需人工核对", s.Symbol, buy.TradeDate.Format("2006-01-02"))
	}
	if math.Abs(k-1) < 1e-6 {
		return buy
	}
	c := *buy
	cent := func(v float64) float64 { return math.Round(v*k*100) / 100 }
	c.Entry, c.StopLoss, c.TakeProfit = cent(buy.Entry), cent(buy.StopLoss), cent(buy.TakeProfit)
	if buy.ExecutedPrice != nil {
		v := cent(*buy.ExecutedPrice)
		c.ExecutedPrice = &v
	}
	pos.StopLoss, pos.TakeProfit = c.StopLoss, c.TakeProfit
	// 柜台除权后通常会同步下调成本价，本地模拟账本不会。离原始成交价更近就说明还没调过。
	raw := buy.Entry
	if buy.ExecutedPrice != nil && *buy.ExecutedPrice > 0 {
		raw = *buy.ExecutedPrice
	}
	if pos.AvgCost > 0 && math.Abs(pos.AvgCost-raw) < math.Abs(pos.AvgCost-raw*k) {
		pos.AvgCost *= k
	}
	uc.infof("exit %s: 持仓期间除权，折算系数 %.4f，止损 %.2f→%.2f", s.Symbol, k, buy.StopLoss, c.StopLoss)
	return &c
}

// SampleMicro 给当前可卖持仓补一次盘口采样。只有每次扫描才看一眼盘口时，10 秒封单骤降永远测不到。
func (uc *Usecase) SampleMicro(ctx context.Context, asOf time.Time) {
	ms, ok := uc.market.(MicroSampler)
	if !ok {
		return
	}
	uc.exitMu.Lock()
	symbols := uc.watch
	uc.exitMu.Unlock()
	if len(symbols) > 0 {
		ms.SampleMicro(ctx, symbols, asOf)
	}
}

// exitRank 是卖出的紧急程度：减仓 < 清仓 < 不可豁免的 P0。
func exitRank(kind string) int {
	switch kind {
	case rules.ExitStopLoss, rules.ExitBadNews, rules.ExitLogicInvalid:
		return 3
	case rules.ExitBrokenBoardPartial, rules.ExitAuctionHighBreak:
		return 1
	default:
		return 2
	}
}

// sellBlocked 判断新的卖出决策是否要让位给已有卖出信号。同级及更低级按「有未结信号 / 终结冷却」抑制；
// 更高级的决策（例如半仓减仓后又跌破硬止损）不能等前一张信号 30 分钟过期，先撤掉旧信号再放行。
// 仍未成交但限价已高于现价的清仓信号同样撤掉重报，否则止损单会一直挂在上方。
func (uc *Usecase) sellBlocked(ctx context.Context, s rules.Snapshot, kind string, now time.Time, p Params) (bool, error) {
	last, err := uc.signals.Latest(ctx, uc.cfg.Book, s.Symbol, rules.SideSell)
	if err != nil || last == nil {
		return false, err
	}
	rank, lastRank := exitRank(kind), exitRank(last.ExitKind)
	if last.Status.Terminal() || last.Status == StatusDone {
		return rank <= lastRank && now.Sub(last.UpdatedAt) < p.SellCooldown, nil
	}
	why := ""
	switch {
	case rank > lastRank:
		why = "被更高优先级的卖出替代：" + kind
	case rank > 1 && rank == lastRank && s.Last() < last.Entry-1e-9 && now.Sub(last.CreatedAt) >= time.Minute:
		why = fmt.Sprintf("限价 %.2f 已高于现价 %.2f，撤销重报", last.Entry, s.Last())
	default:
		return true, nil
	}
	switch last.Status {
	case StatusPending, StatusApproved:
		_, err = uc.signals.Transition(ctx, last.ID, last.Status, StatusCancelled, why, ActorStrategy, last.TraceID, uc.signalEnv(ctx), nil)
		switch {
		case err == nil:
			return false, nil
		case errors.Is(err, ErrExecutionProtected):
			// 已有委托在途：由交易侧处理撤单。减仓单只冻结了一部分股数，余下可卖部分照样要止损。
			return lastRank > 1, nil
		case errors.Is(err, ErrConflict):
			return true, nil // 状态刚被别人改掉，下一轮再看
		default:
			return true, err
		}
	case StatusExecuting:
		return lastRank > 1, nil
	default: // risk_checking 只持续毫秒级，下一轮再处理
		return true, nil
	}
}

// newsDrivenMin 是消息面维度分达到多少才算「由消息驱动」。
const newsDrivenMin = 60

// eventDriven 判断这笔买入是否以事件冲击为依据（模型引用了事件事实且消息面看多），且该事件在买入时已经发生。
func eventDriven(s rules.Snapshot, buy *Signal) bool {
	if buy == nil {
		return false
	}
	cited := false
	for _, id := range buy.Evidence {
		cited = cited || id == factEventImpact
	}
	elapsed, ok := s.Factor(FactorEventElapsedHours)
	return cited && buy.Dims["news"] >= newsDrivenMin && ok && !buy.Time.IsZero() && elapsed >= s.AsOf.Sub(buy.Time).Hours()
}

// DiagnoseIntradayDrop 对持仓或关注标的执行盘中 30 秒急跌三路定性诊断：
//   - MarketMispricing：大盘急跌引发误杀且板块龙头封死 → 不割地板（sell_ratio=0）；
//   - LeaderBrokenContagion：板块龙头炸板传递熵传导 → 立即撤退 70%–100%；
//   - IdiosyncraticDump：OFI 翻负 + VPIN > 92% + BOCPD 确认 → 100% 瞬间止损（best5_cancel）。
//
// 本方法为纯确定性诊断与处置建议，永不直接下单。
func (uc *Usecase) DiagnoseIntradayDrop(ctx context.Context, req DropDiagnoseRequest) (*DropDiagnoseResponse, error) {
	symbol := strings.ToUpper(strings.TrimSpace(req.Symbol))
	if symbol == "" {
		return nil, fmt.Errorf("%w: symbol is required", ErrBadRequest)
	}
	asOf := time.Now()
	if req.AsOf != nil && !req.AsOf.IsZero() {
		asOf = *req.AsOf
	}
	book := strings.TrimSpace(req.Book)
	if book == "" {
		book = uc.cfg.Book
	}

	dropIn := rules.IntradayDropInput{
		Drop30sPct:       req.Drop30sPct,
		IndexDrop30sPct:  req.IndexDrop30sPct,
		LeaderSealed:     req.LeaderSealed,
		LeaderBroken:     req.LeaderBroken,
		ContagionEntropy: req.ContagionEntropy,
		OFIZ:             req.OFIZ,
		VPINPct:          req.VPINPct,
		BOCPDProb:        req.BOCPDProb,
	}

	// 若调用方未显式传部分微结构因子，尝试从实时快照补齐（仍严格遵循「没取到 ≠ 0」）。
	var liveSnap *rules.Snapshot
	if uc.market != nil {
		if snaps, err := uc.market.Snapshots(ctx, []string{symbol}, asOf); err == nil && len(snaps) > 0 {
			uc.attachStage(ctx, snaps[:1], asOf, nil)
			uc.attachOverlay(ctx, snaps[:1], asOf)
			uc.attachNews(ctx, snaps[:1], []string{symbol}, asOf, nil)
			uc.attachEventImpacts(ctx, snaps[:1], asOf)
			s := snaps[0]
			liveSnap = &s
			if dropIn.OFIZ == nil {
				if v, ok := s.Factor(rules.FactorOFIZ); ok {
					dropIn.OFIZ = rules.Float64Ptr(v)
				}
			}
			if dropIn.VPINPct == nil {
				if v, ok := s.Factor(rules.FactorVPINPct); ok {
					dropIn.VPINPct = rules.Float64Ptr(v)
				}
			}
			if dropIn.LeaderBroken == nil {
				if b, ok := s.FactorBool(rules.FactorLeaderBroken); ok {
					dropIn.LeaderBroken = rules.BoolPtr(b)
				}
			}
			if dropIn.LeaderSealed == nil {
				if b, ok := s.FactorBool(FactorLeaderSealed); ok {
					dropIn.LeaderSealed = rules.BoolPtr(b)
				}
			}
		}
	}

	missingInputs := collectMissingDropInputs(dropIn)
	diag := rules.ClassifyIntradayDrop(dropIn)

	resp := &DropDiagnoseResponse{
		Symbol:        symbol,
		AsOf:          asOf.UTC(),
		Class:         diag.Class,
		Action:        dropActionFor(diag.Class),
		SellRatio:     diag.SellRatio,
		Confidence:    diag.Confidence,
		Reason:        diag.Reason,
		MissingInputs: missingInputs,
	}
	if resp.Reason == "" {
		if dropIn.Drop30sPct == nil {
			resp.Reason = "缺少 30 秒涨跌幅观测值（drop_30s_pct），保持监控不误判"
		} else {
			resp.Reason = "未触发 30 秒急跌三路定性阈值，继续观察盘口微结构"
		}
	}

	// 查询持仓与最新已成交买入信号，给出可落地的减仓股数与 ExitV2 交叉验证。
	var held Holding
	if uc.positions != nil {
		if list, err := uc.positions.Holdings(ctx, book); err == nil {
			for _, h := range list {
				if strings.EqualFold(h.Symbol, symbol) && h.Quantity > 0 {
					held = h
					resp.Held = true
					resp.Quantity = h.Quantity
					resp.AvailableShares = h.Available
					if h.AvgCost > 0 {
						cost := h.AvgCost
						resp.AvgCost = &cost
					}
					break
				}
			}
		}
	}

	exemptedByExitV2 := false
	triggeredByExitV2 := false
	if resp.Held && held.Available > 0 {
		if liveSnap != nil && liveSnap.Today != nil {
			pos := rules.Position{
				Symbol:    held.Symbol,
				Quantity:  held.Quantity,
				Available: held.Available,
				AvgCost:   held.AvgCost,
			}
			var buy *Signal
			opened := ""
			day := tradeDay(asOf)
			if uc.signals != nil {
				if b, err := uc.signals.LastDoneBuy(ctx, book, held.Symbol); err == nil && b != nil {
					opened = b.Strategy
					pos.HoldDays = uc.holdDays(b.TradeDate, day)
					buy = uc.rebaseBuy(*liveSnap, b, &pos)
				}
			}
			p := uc.loadParams(ctx)
			p.Strategies = uc.mergeLibrary(ctx, p.Strategies, nil)
			st := rules.ByName(p.Strategies, opened)
			holdMax := resolveHoldMax(st, buy)
			partialSold := uc.todayPartialSoldSetForBook(ctx, book, day)
			ectx := buildExitContext(*liveSnap, buy, holdMax, partialSold[held.Symbol])
			ectx.Drop = &dropIn
			dec := rules.ExitV2(*liveSnap, pos, ectx, p.Price)
			switch {
			case dec.Exempted:
				// P1 涨停锁仓豁免高于一切非 P0 退出：清零卖出建议并同步 Action，杜绝矛盾响应。
				exemptedByExitV2 = true
				resp.TriggeredExitTier = dec.Tier
				resp.TriggeredExitKind = ""
				resp.Action = "hold_limit_up_exempt"
				resp.SellRatio = 0
				resp.RecommendedShares = 0
				resp.OrderStyle = ""
				if dec.ExemptReason != "" {
					resp.Reason = dec.ExemptReason
				}
			case dec.Triggered:
				triggeredByExitV2 = true
				resp.TriggeredExitTier = dec.Tier
				resp.TriggeredExitKind = dec.Plan.ExitKind
				resp.RecommendedShares = dec.Plan.Shares
				resp.OrderStyle = dec.OrderStyle
				if dec.SellRatio > 0 {
					resp.SellRatio = dec.SellRatio
				}
				resp.Action = exitDecisionAction(dec)
				if dec.Plan.Reason != "" && (dec.Tier != rules.ExitTierP4 || (dec.Plan.ExitKind != rules.ExitIdiosyncraticDump && dec.Plan.ExitKind != rules.ExitContagion)) {
					resp.Reason = dec.Plan.Reason
				}
			}
		}
		if !exemptedByExitV2 && !triggeredByExitV2 && resp.SellRatio > 0 {
			resp.RecommendedShares = recommendedSellShares(symbol, held.Available, resp.SellRatio)
		}
	}
	if !exemptedByExitV2 && resp.OrderStyle == "" && resp.SellRatio > 0 {
		switch diag.Class {
		case rules.DropIdiosyncraticDump, rules.DropLeaderBrokenContagion:
			resp.OrderStyle = rules.OrderStyleBest5Cancel
		default:
			resp.OrderStyle = rules.OrderStyleLimit
		}
	}
	return resp, nil
}

func exitDecisionAction(dec rules.ExitDecision) string {
	switch dec.Tier {
	case rules.ExitTierP0:
		return "immediate_stop_loss"
	case rules.ExitTierP2:
		if dec.Plan.ExitKind == rules.ExitBrokenBoardPartial {
			return "reduce_broken_board"
		}
		return "exit_broken_board"
	case rules.ExitTierP3:
		return "auction_exit"
	case rules.ExitTierP4:
		switch dec.Plan.ExitKind {
		case rules.ExitIdiosyncraticDump:
			return "immediate_stop_loss"
		case rules.ExitContagion:
			return "reduce_contagion"
		default:
			return "exit_rule_triggered"
		}
	default:
		return "exit_rule_triggered"
	}
}

func dropActionFor(class rules.DropClass) string {
	switch class {
	case rules.DropMarketMispricing:
		return "hold_no_panic"
	case rules.DropLeaderBrokenContagion:
		return "reduce_contagion"
	case rules.DropIdiosyncraticDump:
		return "immediate_stop_loss"
	default:
		return "monitor"
	}
}

func collectMissingDropInputs(in rules.IntradayDropInput) []string {
	out := make([]string, 0, 6)
	if in.Drop30sPct == nil || !isFiniteNum(*in.Drop30sPct) {
		out = append(out, "drop_30s_pct")
	}
	if in.OFIZ == nil || !isFiniteNum(*in.OFIZ) {
		out = append(out, "ofi_z")
	}
	if in.VPINPct == nil || !isFiniteNum(*in.VPINPct) {
		out = append(out, "vpin_pct")
	}
	if in.BOCPDProb == nil || !isFiniteNum(*in.BOCPDProb) {
		out = append(out, "bocpd_prob")
	}
	if in.IndexDrop30sPct == nil || !isFiniteNum(*in.IndexDrop30sPct) {
		out = append(out, "index_drop_30s_pct")
	}
	if in.LeaderBroken == nil && in.LeaderSealed == nil {
		out = append(out, "leader_status")
	}
	return out
}

func recommendedSellShares(symbol string, available int, ratio float64) int {
	shares, _ := rules.CalcSellShares(symbol, available, ratio, true)
	return shares
}

func (uc *Usecase) todayPartialSoldSet(ctx context.Context, day time.Time) map[string]bool {
	return uc.todayPartialSoldSetForBook(ctx, uc.cfg.Book, day)
}

func (uc *Usecase) todayPartialSoldSetForBook(ctx context.Context, book string, day time.Time) map[string]bool {
	out := map[string]bool{}
	if uc == nil || uc.signals == nil {
		return out
	}
	list, err := uc.signals.List(ctx, SignalFilter{
		Book:  book,
		Day:   day,
		Side:  rules.SideSell,
		Limit: 200,
	})
	if err != nil {
		return out
	}
	for _, sig := range list {
		if sig.Status == StatusRejected || sig.Status == StatusCancelled || sig.Status == StatusExpired {
			continue
		}
		if sig.ExitKind == rules.ExitBrokenBoardPartial || sig.ExitKind == rules.ExitAuctionHighBreak {
			out[sig.Symbol] = true
		}
	}
	return out
}

func resolveHoldMax(st rules.Strategy, buy *Signal) int {
	if buy != nil && buy.HoldDaysMax > 0 {
		return buy.HoldDaysMax
	}
	switch s := st.(type) {
	case *rules.FirstBoard:
		return s.P.HoldDays
	case *rules.Pullback:
		return s.P.HoldDays
	case *rules.LeaderRelay:
		return s.P.HoldDays
	case *rules.AuctionStrong:
		return s.P.HoldDays
	case *rules.VolumeBreakout:
		return s.P.HoldDays
	default:
		return 0
	}
}

// buildExitContext 从快照的 Factors / Shortline 与持仓历史 K 线严格提取 ExitV2 所需的全部可选指针字段。
// 严格遵守「没取到 ≠ 0」：所有缺失因子保持 nil；持仓最高价 PeakPrice 缺显式因子时，
// 确定性地取 max(Today.High, Bars[tradeDay >= buy.TradeDate].High)（绝不混入开仓前历史高价）。
func buildExitContext(s rules.Snapshot, buy *Signal, holdMax int, hasPartialSold bool) rules.ExitContext {
	ectx := rules.ExitContext{
		HoldMax:          holdMax,
		LogicInvalidated: s.LogicInvalidated,
		HasPartialSold:   hasPartialSold,
	}
	if v, ok := s.Factor(rules.FactorSealToFloatMV); ok {
		ectx.SealToFloatMV = rules.Float64Ptr(v)
	}
	if v, ok := s.Factor(FactorSealDrop10sPct); ok {
		ectx.SealDrop10sPct = rules.Float64Ptr(v)
	}
	if v, ok := s.Factor(FactorBrokenMinutes); ok {
		ectx.BrokenMinutes = rules.Float64Ptr(v)
	}
	if b, ok := s.FactorBool(FactorResealFailed); ok {
		ectx.ResealFailed = rules.BoolPtr(b)
	}
	if v, ok := s.Factor(rules.FactorVWAP); ok && v > 0 {
		ectx.VWAP = rules.Float64Ptr(v)
	} else if s.Today != nil && s.Today.Volume > 0 && s.Today.Amount > 0 {
		vwap := s.Today.Amount / float64(s.Today.Volume)
		if isFiniteNum(vwap) && vwap > 0 {
			ectx.VWAP = rules.Float64Ptr(vwap)
		}
	}
	if v, ok := s.Factor(FactorPeakPrice); ok && v > 0 {
		ectx.PeakPrice = rules.Float64Ptr(v)
	} else if peak, ok := deriveHoldingPeakPrice(s, buy); ok {
		ectx.PeakPrice = rules.Float64Ptr(peak)
	}
	// 快照上的事件是「这只票近 7 天冲击最大的事件」，不等于买入理由；只有因它买入的仓位才按它的半衰期退场。
	if eventDriven(s, buy) {
		if v, ok := s.Factor(FactorEventElapsedHours); ok {
			ectx.EventElapsedHours = rules.Float64Ptr(v)
		}
		if v, ok := s.Factor(FactorEventHalfLifeHours); ok && v > 0 {
			ectx.EventHalfLifeHours = rules.Float64Ptr(v)
		}
		if b, ok := s.FactorBool(FactorEventCAR75P); ok {
			ectx.EventCARReached75P = rules.BoolPtr(b)
		}
	}
	if dropPct, ok := s.Factor(FactorDrop30sPct); ok {
		di := &rules.IntradayDropInput{
			Drop30sPct: rules.Float64Ptr(dropPct),
		}
		if v, ok := s.Factor(FactorIndexDrop30sPct); ok {
			di.IndexDrop30sPct = rules.Float64Ptr(v)
		}
		if b, ok := s.FactorBool(FactorLeaderSealed); ok {
			di.LeaderSealed = rules.BoolPtr(b)
		}
		if b, ok := s.FactorBool(rules.FactorLeaderBroken); ok {
			di.LeaderBroken = rules.BoolPtr(b)
		}
		if v, ok := s.Factor(FactorContagionEntropy); ok {
			di.ContagionEntropy = rules.Float64Ptr(v)
		}
		if v, ok := s.Factor(rules.FactorOFIZ); ok {
			di.OFIZ = rules.Float64Ptr(v)
		}
		if v, ok := s.Factor(rules.FactorVPINPct); ok {
			di.VPINPct = rules.Float64Ptr(v)
		}
		if v, ok := s.Factor(FactorBOCPDProb); ok {
			di.BOCPDProb = rules.Float64Ptr(v)
		}
		ectx.Drop = di
	}
	return ectx
}

// deriveHoldingPeakPrice 确定性计算持仓期最高价，严防买入日入场前盘中冲高污染 T+1 峰值：
//   - 买入日之后的完整持有交易日（tradeDay > buy.TradeDate）：全天持仓，取 b.High；
//   - 买入日当日已收盘日线（tradeDay == buy.TradeDate）：日线无法区分 High 发生在入场前还是入场后，
//     只取确属入场后的 15:00 收盘价 b.Close 与成交锚价（ExecutedPrice / Entry），绝不取买入日 b.High；
//   - 当日实时 Bar（s.Today）：若今日晚于买入日（T+1 及以后）取 s.Today.High；若今日即买入日（T+0），仅取 s.Today.Close；
//   - 无买入记录时仅取 s.Today.High，绝不混入历史 K 线高点或编造数据。
func deriveHoldingPeakPrice(s rules.Snapshot, buy *Signal) (float64, bool) {
	peak := 0.0
	consider := func(v float64) {
		if isFiniteNum(v) && v > peak {
			peak = v
		}
	}

	hasBuyDay := buy != nil && !buy.TradeDate.IsZero()
	var buyDay time.Time
	if hasBuyDay {
		buyDay = tradeDay(buy.TradeDate)
		if buy.ExecutedPrice != nil {
			consider(*buy.ExecutedPrice)
		} else {
			consider(buy.Entry)
		}
		for _, b := range s.Bars {
			if b.Time.IsZero() {
				continue
			}
			bDay := tradeDay(b.Time)
			switch {
			case bDay.After(buyDay):
				consider(b.High)
			case bDay.Equal(buyDay):
				// 买入日 15:00 收盘价必然在盘中成交之后，安全作为买入日收盘后峰值；
				// 买入日 High 可能发生在开仓之前，严禁纳入。
				consider(b.Close)
			}
		}
	}

	if s.Today != nil {
		todayDay := tradeDay(s.AsOf)
		if !s.Today.Time.IsZero() {
			todayDay = tradeDay(s.Today.Time)
		}
		if hasBuyDay && !todayDay.IsZero() && todayDay.Equal(buyDay) {
			consider(s.Today.Close)
		} else {
			consider(s.Today.High)
		}
	}

	if peak > 0 {
		return peak, true
	}
	return 0, false
}

// holdDays 是买入日之后到 day（含）经过的交易日数。日历缺年份时按工作日估算。
func (uc *Usecase) holdDays(bought, day time.Time) int {
	if bought.IsZero() {
		return 0
	}
	n := 0
	for d := tradeDay(bought).AddDate(0, 0, 1); !d.After(day); d = d.AddDate(0, 0, 1) {
		open, err := uc.cal.Open(d)
		if err != nil {
			open = d.Weekday() != time.Saturday && d.Weekday() != time.Sunday
		}
		if open {
			n++
		}
	}
	return n
}
