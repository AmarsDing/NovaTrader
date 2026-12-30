package biz

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"server/pkg/events"
	"server/pkg/symbol"
	"server/pkg/tradecal"
)

// CashDeltaToleranceCNY 是三方对账允许的最小资金误差上限（0.01 元）；超过即阻断新开仓。
const CashDeltaToleranceCNY = 0.01

// ThreeWayReconcileInput 是一帧用于三方对账（本地账本 ↔ 柜台持仓/资金 ↔ 活动委托/成交）的完整外部事实。
// 严守「没取到 ≠ 0」：各段必须显式携带 Ready 标志，未就绪段不拿 0 参与比对。
type ThreeWayReconcileInput struct {
	Account        string
	Channel        string
	AsOf           time.Time
	PositionsReady bool
	Positions      []RemotePosition
	CashReady      bool
	Cash           BrokerCash
	OrdersReady    bool
	Orders         []BrokerOrderReport
	TradesReady    bool
	Trades         []BrokerExecution
}

// ThreeWayReconcileResult 汇总三方对账结论；只要存在幽灵单、资金差 > 0.01 元、持仓不平
// 或未入账成交，Matched=false 且 OpenHalted=true 阻断新开仓直到人工解决。
type ThreeWayReconcileResult struct {
	Account            string    `json:"account"`
	Channel            string    `json:"channel"`
	AsOf               time.Time `json:"as_of"`
	Matched            bool      `json:"matched"`
	OpenHalted         bool      `json:"open_halted"`
	HaltReason         string    `json:"halt_reason,omitempty"`
	CashDelta          *float64  `json:"cash_delta,omitempty"` // nil 表示柜台资金未就绪（没取到≠0）
	PositionDiffs      []string  `json:"position_diffs,omitempty"`
	GhostOrders        []string  `json:"ghost_orders,omitempty"`
	MissingBrokerOrder []string  `json:"missing_broker_orders,omitempty"`
	UnreconciledTrades []string  `json:"unreconciled_trades,omitempty"`
	AllDiffs           []string  `json:"all_diffs,omitempty"`
	// Settling=true 表示差异都能由在途委托/成交的时差解释：本拍不判平、也不停机，
	// 超过 reconcileSettle 仍存在才升级为停止开仓。
	Settling bool `json:"settling,omitempty"`
	// FeeAdjustment 是本拍按柜台实收把费率差异记入账本的金额（柜台 - 本地，元）。
	FeeAdjustment float64 `json:"fee_adjustment,omitempty"`
}

func isBrokerActiveOrderState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "PENDING", "ACKNOWLEDGED", "PARTIAL", "CANCELLING", "UNKNOWN":
		return true
	default:
		return false
	}
}

func isLocalActiveOrderState(status string) bool {
	return status == StatusSubmitted || status == StatusPartial || status == StatusCancelling
}

// 对账守护盘外最长间隔 30 秒。通道改变、回报过期或时钟回拨均需重新取证。
const liveProofTTL = 45 * time.Second

func (e *Engine) clearLiveProofLocked() {
	e.liveStartupReconciled = false
	e.liveProofChannel = ""
	e.liveLastReconciledAt = time.Time{}
}
func (e *Engine) liveProofLocked() bool {
	age := e.clock().Sub(e.liveLastReconciledAt)
	if !e.liveStartupReconciled || e.liveProofChannel == "" || e.liveProofChannel != e.liveChannelNameLocked() || age > liveProofTTL || age < -5*time.Second {
		e.clearLiveProofLocked()
		return false
	}
	return true
}

// ReconcileThreeWay 执行启动/盘中三方对账：
//  1. 本地持仓 vs 柜台持仓（数量与可卖 T+1）；
//  2. 本地资金 vs 柜台资金（available + frozen，误差 > 0.01 CNY 即阻断开仓）；
//  3. 本地活动委托/已入账成交 vs 柜台活动委托/成交（发现幽灵单或漏单即阻断开仓）。
//
// 不能由在途时差解释的不平立即置 OpenHalted=true；可解释的（见 Settling）持续超过
// reconcileSettle 才升级。停止后须人工核对并显式调用 ResolveReconcileHalt。
func (e *Engine) ReconcileThreeWay(ctx context.Context, in ThreeWayReconcileInput) (out ThreeWayReconcileResult, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	book, _ := bookOf(in.Account)
	if book == BookLive {
		e.clearLiveProofLocked()
	}
	err = e.withLedger(ctx, "global", func(c context.Context) error {
		out, err = e.reconcileThreeWayLocked(c, in)
		return err
	})
	if err != nil {
		return ThreeWayReconcileResult{}, err
	}
	// 只有最外层账本事务提交后才发布通道证明。
	if book == BookLive && out.Matched && !out.OpenHalted && in.Channel != "" && in.Channel == e.liveChannelNameLocked() && !in.AsOf.IsZero() {
		e.liveStartupReconciled = true
		e.liveProofChannel = in.Channel
		e.liveLastReconciledAt = in.AsOf
	}
	return out, nil
}

func (e *Engine) reconcileThreeWayLocked(ctx context.Context, in ThreeWayReconcileInput) (ThreeWayReconcileResult, error) {
	book, err := bookOf(in.Account)
	if err != nil {
		return ThreeWayReconcileResult{}, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	asOf := in.AsOf
	if asOf.IsZero() {
		asOf = e.clock()
	}
	res := ThreeWayReconcileResult{
		Account: accountOf(book),
		Channel: in.Channel,
		AsOf:    asOf,
	}

	// 隔夜先结转：柜台开盘即把昨日买入转为可卖，本地不结转会整仓误报不平。
	if err := e.prepareDay(ctx, book, false, false); err != nil {
		return ThreeWayReconcileResult{}, fmt.Errorf("day roll before reconcile: %w", err)
	}
	if err := e.applyCorpActions(ctx, book); err != nil {
		return ThreeWayReconcileResult{}, fmt.Errorf("corporate action: %w", err)
	}
	cash, cashFound, err := e.store.LoadCash(ctx, book)
	if err != nil {
		return ThreeWayReconcileResult{}, err
	}
	cash.Book = book

	activeOrders, err := e.store.ListOpen(ctx, book, "")
	if err != nil {
		return ThreeWayReconcileResult{}, err
	}
	frozenSell, movingSymbol := map[string]int{}, e.guard.movingSymbols(activeOrders, e.clock())
	for _, o := range activeOrders {
		if o.Side == "sell" && o.Volume > o.Filled {
			frozenSell[o.Symbol] += o.Volume - o.Filled
		}
	}
	hard, settling := false, map[string]bool{}
	note := func(key string, explained bool) {
		if explained {
			settling[key] = true
		} else {
			hard = true
		}
	}

	// 0) 严守「没取到 ≠ 0」：任一节未就绪时绝不可判 Matched=true，必须 fail-closed 阻断。
	if !in.PositionsReady || !in.CashReady || !in.OrdersReady || !in.TradesReady {
		res.AllDiffs = append(res.AllDiffs, fmt.Sprintf("reconcile_unverified: positions=%t cash=%t orders=%t trades=%t", in.PositionsReady, in.CashReady, in.OrdersReady, in.TradesReady))
		hard = true
	}

	if book == BookLive {
		if !cashFound || cash.DayStartDate == "" {
			hard = true
			res.AllDiffs = append(res.AllDiffs, "reconcile_unverified: 缺少本地实盘日初账本")
		}
		age := e.clock().Sub(asOf)
		if in.Channel == "" || in.AsOf.IsZero() || age > liveProofTTL || age < -5*time.Second || (e.liveBroker != nil && e.liveChannelNameLocked() != in.Channel) {
			res.AllDiffs = append(res.AllDiffs, "reconcile_unverified: 通道不匹配或回报时间无效")
			hard = true
		}
	}
	// 1) 持仓对账
	if in.PositionsReady {
		localPos, err := e.store.ListPositions(ctx, book)
		if err != nil {
			return ThreeWayReconcileResult{}, err
		}
		want := make(map[string]RemotePosition, len(in.Positions))
		for _, r := range in.Positions {
			sym := r.Symbol
			if parsed, perr := symbol.Parse(sym); perr == nil {
				sym = parsed.Tongdaxin()
			}
			if _, dup := want[sym]; dup || r.Available < 0 || r.Quantity < r.Available {
				res.PositionDiffs = append(res.PositionDiffs, "position_invalid:"+sym)
				hard = true
			}
			r.Symbol = sym
			want[sym] = r
		}
		seen := make(map[string]bool, len(localPos))
		for _, p := range localPos {
			if p.Quantity == 0 {
				continue
			}
			seen[p.Symbol] = true
			r, ok := want[p.Symbol]
			if !ok || r.Quantity != p.Quantity || !availableMatches(p, frozenSell[p.Symbol], r.Available) {
				diff := fmt.Sprintf("position:%s 本地(%d/%d) 柜台(%d/%d)", p.Symbol, p.Quantity, p.Available, r.Quantity, r.Available) +
					explainPositionDiff(e.adjustments(ctx, book), p.Symbol, p.Quantity, r.Quantity)
				res.PositionDiffs = append(res.PositionDiffs, diff)
				note("position:"+p.Symbol, movingSymbol[p.Symbol])
			}
		}
		for _, r := range want {
			if seen[r.Symbol] || r.Quantity == 0 {
				continue
			}
			diff := fmt.Sprintf("position:%s 本地(0/0) 柜台(%d/%d)", r.Symbol, r.Quantity, r.Available)
			res.PositionDiffs = append(res.PositionDiffs, diff)
			note("position:"+r.Symbol, movingSymbol[r.Symbol])
		}
	}

	// 2) 资金对账（容差 0.01 元；NaN/Inf 必须 fail-closed）。放到最后判定：费率差异
	// 只有在持仓、委托、成交都对得上时才能认定。
	cashCheck := func() error {
		if !in.CashReady {
			return nil
		}
		if in.Cash.Frozen < 0 || math.IsInf(in.Cash.Available+in.Cash.Frozen, 0) || math.IsInf(in.Cash.Balance, 0) || math.IsNaN(in.Cash.Balance) || math.IsNaN(in.Cash.Available) || math.IsInf(in.Cash.Available, 0) ||
			math.IsNaN(in.Cash.Frozen) || math.IsInf(in.Cash.Frozen, 0) ||
			math.IsNaN(cash.Cash) || math.IsInf(cash.Cash, 0) {
			res.AllDiffs = append(res.AllDiffs, "cash_invalid: 柜台或本地资金数值异常")
			hard = true
		} else {
			brokerCashTotal := in.Cash.Available + in.Cash.Frozen
			delta := math.Abs(cash.Cash - brokerCashTotal)
			res.CashDelta = &delta
			if delta > CashDeltaToleranceCNY {
				clean := !hard && len(res.AllDiffs) == 0 && in.PositionsReady && in.OrdersReady && in.TradesReady &&
					len(res.PositionDiffs)+len(res.GhostOrders)+len(res.MissingBrokerOrder)+len(res.UnreconciledTrades) == 0
				if clean {
					local := cash.Cash
					ok, err := e.trueUpFees(ctx, &cash, brokerCashTotal)
					if err != nil {
						return err
					}
					if ok {
						res.FeeAdjustment = round2(brokerCashTotal - local)
						return nil
					}
				}
				note("cash", len(movingSymbol) > 0)
				res.AllDiffs = append(res.AllDiffs, fmt.Sprintf("cash_delta: 本地 %.2f 柜台 %.2f(可用%.2f+冻结%.2f) 差额 %.4f > %.2f",
					cash.Cash, brokerCashTotal, in.Cash.Available, in.Cash.Frozen, delta, CashDeltaToleranceCNY)+
					explainCashDelta(e.adjustments(ctx, book), cash.Cash, brokerCashTotal))
			}
		}
		return nil
	}

	// 3) 活动委托对账（幽灵单 / 终态与活动态分歧 / 本地悬挂孤儿单）
	if in.OrdersReady {
		// 仅按活动集对账，异常 SID 再精确查询。避免每 7 秒回读账户全部历史及扩展标签。
		localOrders := activeOrders
		localByID := make(map[string]Order, len(localOrders))
		for _, o := range localOrders {
			localByID[o.ClientOrderID] = o
		}
		brokerByID := make(map[string]BrokerOrderReport, len(in.Orders))
		for _, bo := range in.Orders {
			sid := strings.TrimSpace(bo.SID)
			bo.State = strings.ToUpper(strings.TrimSpace(bo.State))
			if !isBrokerActiveOrderState(bo.State) && bo.State != "FILLED" && bo.State != "CANCELLED" && bo.State != "REJECTED" && bo.State != "EXPIRED" {
				hard = true
				res.GhostOrders = append(res.GhostOrders, "unrecognized_order_state:"+sid)
				continue
			}
			if previous, ok := brokerByID[sid]; ok && previous == bo {
				continue
			}
			if _, dup := brokerByID[sid]; dup || sid == "" {
				hard = true
				res.GhostOrders = append(res.GhostOrders, "invalid_or_duplicate_sid:"+sid)
				continue
			}
			brokerByID[sid] = bo
			if !isBrokerActiveOrderState(bo.State) {
				continue
			}
			lo, ok := localByID[sid]
			if !ok {
				var lookupErr error
				lo, ok, lookupErr = e.store.LoadOrder(ctx, sid)
				if lookupErr != nil {
					return ThreeWayReconcileResult{}, lookupErr
				}
			}
			if !ok || lo.Book != book {
				hard = true
				g := fmt.Sprintf("ghost_order: sid=%s symbol=%s side=%s vol=%d state=%s", sid, bo.Symbol, bo.Side, bo.Volume, bo.State)
				res.GhostOrders = append(res.GhostOrders, g)
				continue
			}
			if isTerminal(lo.Status) {
				hard = true
				g := fmt.Sprintf("ghost_order_terminal_divergence: sid=%s local_status=%s broker_state=%s", sid, lo.Status, bo.State)
				res.GhostOrders = append(res.GhostOrders, g)
				continue
			}
			bs, be := symbol.Parse(bo.Symbol)
			localType := strings.ToLower(lo.PriceType)
			if localType == "" {
				localType = "limit"
			}
			remoteType := strings.ToLower(bo.PriceType)
			if remoteType == "" && in.Channel == ChannelEMFile {
				remoteType = "limit"
			}
			ls, le := symbol.Parse(lo.Symbol)
			// 文件单只支持限价。QMT 回报缺少委托类型不得推定为限价。
			if be != nil || le != nil || bs.Tongdaxin() != ls.Tongdaxin() || !strings.EqualFold(bo.Side, lo.Side) ||
				(lo.Channel != "" && lo.Channel != in.Channel) || localType != remoteType ||
				math.IsNaN(bo.Price) || math.IsInf(bo.Price, 0) || (localType == "limit" && (bo.Price <= 0 || math.Abs(lo.Price-bo.Price) > 0.000001)) ||
				bo.Volume <= 0 || lo.Volume != bo.Volume || bo.Filled < 0 || bo.Filled > bo.Volume || bo.State == "UNKNOWN" || !isLocalActiveOrderState(lo.Status) {
				hard = true
				g := fmt.Sprintf("ghost_order_mismatch: sid=%s local=%s/%s/%d@%.4f broker=%s/%s/%d@%.4f", sid, lo.Symbol, lo.Side, lo.Volume, lo.Price, bo.Symbol, bo.Side, bo.Volume, bo.Price)
				res.GhostOrders = append(res.GhostOrders, g)
			} else if bo.Filled != lo.Filled {
				res.AllDiffs = append(res.AllDiffs, fmt.Sprintf("filled_mismatch:%s local=%d broker=%d", sid, lo.Filled, bo.Filled))
				note("filled:"+sid, movingSymbol[lo.Symbol])
			}
		}
		for _, lo := range localOrders {
			if !isLocalActiveOrderState(lo.Status) {
				continue
			}
			bo, ok := brokerByID[lo.ClientOrderID]
			if !ok {
				m := fmt.Sprintf("missing_broker_order: sid=%s symbol=%s status=%s", lo.ClientOrderID, lo.Symbol, lo.Status)
				res.MissingBrokerOrder = append(res.MissingBrokerOrder, m)
				// 快照可能早于发单，或柜台还没把新单写进回报。
				sent, known := e.guard.submittedAt[lo.ClientOrderID]
				note("order:"+lo.ClientOrderID, known && asOf.Before(sent.Add(reconcileSettle)))
				continue
			}
			if !isBrokerActiveOrderState(bo.State) {
				m := fmt.Sprintf("order_state_divergence: sid=%s local_status=%s broker_state=%s", lo.ClientOrderID, lo.Status, bo.State)
				res.MissingBrokerOrder = append(res.MissingBrokerOrder, m)
				// 只有能看到成交明细的柜台终态才算在途：否则等不来补齐。
				note("order:"+lo.ClientOrderID, in.TradesReady && bo.State != "REJECTED")
			}
		}
	}

	// 4) 成交对账（发现柜台已有成交但本地未入账）
	if in.TradesReady {
		for _, tr := range in.Trades {
			if tr.Kind == "CANCEL_REJECTED" {
				continue
			}
			if tr.Kind != "" && tr.Kind != "FILL" {
				hard = true
				res.UnreconciledTrades = append(res.UnreconciledTrades, "未识别的成交回报类型")
				continue
			}
			if strings.TrimSpace(tr.ExecID) == "" || strings.TrimSpace(tr.SID) == "" {
				hard = true
				res.UnreconciledTrades = append(res.UnreconciledTrades, "成交缺少委托或成交编号")
				continue
			}
			local, seen, err := e.reconcileFill(ctx, book, tr)
			if err != nil {
				return ThreeWayReconcileResult{}, err
			}
			if seen && !sameExecution(local, tr) {
				hard = true
				res.UnreconciledTrades = append(res.UnreconciledTrades, fmt.Sprintf("execution_mismatch: exec=%s sid=%s", tr.ExecID, tr.SID))
				continue
			}
			if !seen {
				res.UnreconciledTrades = append(res.UnreconciledTrades,
					fmt.Sprintf("unreconciled_trade: exec=%s sid=%s %s %d@%.2f", tr.ExecID, tr.SID, tr.Symbol, tr.Qty, tr.Price))
				known := false
				for _, o := range activeOrders {
					known = known || o.ClientOrderID == tr.SID
				}
				note("trade:"+tr.SID+"|"+tr.ExecID, known)
			}
		}
	}

	if err := cashCheck(); err != nil {
		return ThreeWayReconcileResult{}, err
	}

	res.AllDiffs = append(res.AllDiffs, res.PositionDiffs...)
	res.AllDiffs = append(res.AllDiffs, res.GhostOrders...)
	res.AllDiffs = append(res.AllDiffs, res.MissingBrokerOrder...)
	res.AllDiffs = append(res.AllDiffs, res.UnreconciledTrades...)
	res.Matched = len(res.AllDiffs) == 0
	res.Settling = !e.settleDiffs("3way/", settling, asOf) && !hard && !res.Matched

	var reasons []string
	if len(res.GhostOrders) > 0 {
		reasons = append(reasons, fmt.Sprintf("幽灵委托(%d)", len(res.GhostOrders)))
	}
	if res.CashDelta != nil && *res.CashDelta > CashDeltaToleranceCNY {
		reasons = append(reasons, fmt.Sprintf("资金差额%.2f元", *res.CashDelta))
	}
	if len(res.PositionDiffs) > 0 {
		reasons = append(reasons, fmt.Sprintf("持仓不平(%d)", len(res.PositionDiffs)))
	}
	if len(res.MissingBrokerOrder) > 0 {
		reasons = append(reasons, fmt.Sprintf("本地活动单柜台缺失(%d)", len(res.MissingBrokerOrder)))
	}
	if len(res.UnreconciledTrades) > 0 {
		reasons = append(reasons, fmt.Sprintf("未入账成交(%d)", len(res.UnreconciledTrades)))
	}

	var evs []Event
	if len(res.AllDiffs) > 0 && len(reasons) == 0 {
		reasons = append(reasons, "快照未就绪或数据异常")
	}
	if res.Settling {
		res.OpenHalted = cash.OpenHalted
		res.HaltReason = cash.HaltReason
	} else if !res.Matched {
		cash.OpenHalted = true
		cash.HaltReason = "三方对账不平：" + strings.Join(reasons, "，")
		res.OpenHalted = true
		res.HaltReason = cash.HaltReason
		evs = append(evs, notifyCritical(
			"trade:reconcile-3way:"+book,
			"三方对账不平，已自动阻断新开仓",
			fmt.Sprintf("账户 %s（通道 %s）%s。明细：%s", res.Account, res.Channel, cash.HaltReason, clipRunes(strings.Join(res.AllDiffs, "; "), 240)),
		))
	} else {
		// 保持既有 OpenHalted 状态：不静默自动解禁，必须由人工显式 ResolveReconcileHalt 解除。
		res.OpenHalted = cash.OpenHalted
		res.HaltReason = cash.HaltReason

	}

	evs = append(evs, Event{
		Subject: events.SubjectTradeReconciliation,
		Payload: map[string]any{
			"version":      2,
			"kind":         "three_way",
			"account_type": res.Account,
			"channel":      res.Channel,
			"book":         book,
			"matched":      res.Matched,
			"halted":       res.OpenHalted,
			"halt_reason":  res.HaltReason,
			"cash_delta":   res.CashDelta,
			"settling":     res.Settling,
			"fee_adjust":   res.FeeAdjustment,
			"diffs":        res.AllDiffs,
			"as_of":        asOf,
		},
	})

	batch := Batch{Events: evs}
	if !res.Matched && !res.Settling || res.FeeAdjustment != 0 {
		batch.Cash = &cash
	}
	if err := e.store.Commit(ctx, batch); err != nil {
		return ThreeWayReconcileResult{}, err
	}
	return res, nil
}

// availableMatches 比较可卖数量。挂着的卖单在柜台侧已冻结可用、在本地账本仍计入
// Available（另行计算冻结），因此柜台可卖落在 [本地可卖-在途卖单, 本地可卖] 内即为一致。
func availableMatches(p Position, frozenSell, brokerAvailable int) bool {
	return brokerAvailable <= p.Available && brokerAvailable >= p.Available-frozenSell
}

// settleDiffs 记录可解释差异的首次出现时刻，返回是否已有差异持续超过观察窗（应升级）。
// scope 区分两方/三方两条对账链，互不清除对方的计时。
func (e *Engine) settleDiffs(scope string, keys map[string]bool, at time.Time) bool {
	if e.guard.diffSince == nil {
		e.guard.diffSince = map[string]time.Time{}
	}
	for k := range e.guard.diffSince {
		if strings.HasPrefix(k, scope) && !keys[strings.TrimPrefix(k, scope)] {
			delete(e.guard.diffSince, k)
		}
	}
	expired := false
	for k := range keys {
		first, ok := e.guard.diffSince[scope+k]
		if !ok {
			e.guard.diffSince[scope+k] = at
			continue
		}
		expired = expired || !at.Before(first.Add(reconcileSettle))
	}
	return expired
}

// trueUpFees 处理「本地按默认费率计费、柜台按客户实际费率收费」造成的资金差。
// 仅当持仓、委托、成交全部一致时由调用方进入；差额不得超过近两个交易日本地已计费用
// 的合计，且当日累计校正也受同一上限约束，超出仍按资金不平停机。校正计入已实现盈亏。
func (e *Engine) trueUpFees(ctx context.Context, cash *Cash, brokerTotal float64) (bool, error) {
	delta := brokerTotal - cash.Cash
	fills, err := e.store.ListFills(ctx, cash.Book, -1)
	if err != nil {
		return false, err
	}
	now := e.clock().In(tradecal.Shanghai())
	day := now.Format("2006-01-02")
	since := now.AddDate(0, 0, -1)
	for i := 0; i < 15; i++ {
		if open, err := tradecal.Default.Open(since); err != nil {
			return false, nil
		} else if open {
			break
		}
		since = since.AddDate(0, 0, -1)
	}
	from, band := since.Format("2006-01-02"), 0.0
	for _, f := range fills {
		if f.CreatedAt.In(tradecal.Shanghai()).Format("2006-01-02") >= from {
			band += f.Fee
		}
	}
	if e.guard.trueUpDay != day {
		e.guard.trueUpDay, e.guard.trueUpSum = day, 0
	}
	if used := e.guard.trueUpSum + math.Abs(delta); band <= 0 || used > band+CashDeltaToleranceCNY {
		return false, nil
	}
	e.guard.trueUpSum += math.Abs(delta)
	cash.Cash = brokerTotal
	cash.RealizedPnL += delta
	return true, nil
}

// ResolveReconcileHalt 由操作员在核对并修复对账差异后显式解除 OpenHalted 阻断，
// 全程写审计留痕与事件，绝不静默清零。
func (e *Engine) ResolveReconcileHalt(ctx context.Context, account, operator, note string) (AccountView, error) {
	operator = strings.TrimSpace(operator)
	note = strings.TrimSpace(note)
	if operator == "" || note == "" {
		return AccountView{}, fmt.Errorf("%w: 解除对账阻断必须填写操作人与处置说明", ErrInvalid)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if book, _ := bookOf(account); book == BookLive {
		e.clearLiveProofLocked()
	}
	var view AccountView
	err := e.withLedger(ctx, "global", func(c context.Context) error {
		book, err := bookOf(account)
		if err != nil {
			return fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
		}
		cash, err := e.cash(c, book)
		if err != nil {
			return err
		}
		prevReason := cash.HaltReason
		cash.OpenHalted = false
		cash.HaltReason = ""
		if err := e.store.Commit(c, Batch{
			Cash: &cash,
			Events: []Event{{
				Subject: events.SubjectTradeReconciliation,
				Payload: map[string]any{
					"version":     2,
					"kind":        "halt_resolved",
					"book":        book,
					"prev_reason": prevReason,
					"operator":    operator,
					"note":        note,
					"as_of":       e.clock(),
				},
			}},
		}); err != nil {
			return err
		}
		if audit, ok := e.store.(ReportAuditStore); ok {
			_, _ = audit.RecordDisposition(c, Disposition{
				EventID: fmt.Sprintf("reconcile-resolve:%s:%d", book, e.clock().Unix()),
				TraceID: events.TraceID(c),
				Action:  "reconcile_halt_resolved",
				Note:    fmt.Sprintf("解除阻断（原原因：%s）：%s", prevReason, note),
				Actor:   "operator/" + operator,
			})
		}
		view, err = e.view(c, book)
		return err
	})
	return view, err
}

// 已入账的成交编号也要核对经济内容。持久层同时兼容旧裸号和超长编号的存储形式。
func (e *Engine) reconcileFill(ctx context.Context, book string, tr BrokerExecution) (Fill, bool, error) {
	if store, ok := e.store.(interface {
		LookupFillExec(context.Context, string, string, string) (Fill, bool, error)
	}); ok {
		return store.LookupFillExec(ctx, book, tr.SID, tr.ExecID)
	}
	rows, err := e.orderFills(ctx, Order{Book: book, ClientOrderID: tr.SID})
	if err != nil {
		return Fill{}, false, err
	}
	for _, row := range rows {
		if row.Book == book && row.ClientOrderID == tr.SID && row.ExecID == tr.ExecID {
			return row, true, nil
		}
	}
	return Fill{}, false, nil
}

func sameExecution(local Fill, tr BrokerExecution) bool {
	a, errA := symbol.Parse(local.Symbol)
	b, errB := symbol.Parse(tr.Symbol)
	return errA == nil && errB == nil && a.Tongdaxin() == b.Tongdaxin() &&
		strings.EqualFold(tr.Side, local.Side) && tr.Qty > 0 && tr.Qty == local.Qty &&
		tr.Price > 0 && math.Abs(local.Price-tr.Price) <= 0.000001 &&
		(tr.Amount == 0 || tr.Amount > 0 && math.Abs(local.Amount-tr.Amount) <= 0.010001)
}
