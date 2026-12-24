package biz

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"server/pkg/events"
	"server/pkg/symbol"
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

// ReconcileThreeWay 执行启动/盘中三方对账：
//  1. 本地持仓 vs 柜台持仓（数量与可卖 T+1）；
//  2. 本地资金 vs 柜台资金（available + frozen，误差 > 0.01 CNY 即阻断开仓）；
//  3. 本地活动委托/已入账成交 vs 柜台活动委托/成交（发现幽灵单或漏单即阻断开仓）。
//
// 发现任意不平立即置 OpenHalted=true，直到人工核对并显式调用 ResolveReconcileHalt。
func (e *Engine) ReconcileThreeWay(ctx context.Context, in ThreeWayReconcileInput) (out ThreeWayReconcileResult, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	err = e.withLedger(ctx, "global", func(c context.Context) error {
		out, err = e.reconcileThreeWayLocked(c, in)
		return err
	})
	return out, err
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

	cash, _, err := e.store.LoadCash(ctx, book)
	if err != nil {
		return ThreeWayReconcileResult{}, err
	}
	cash.Book = book

	// 0) 严守「没取到 ≠ 0」：四节全部未就绪时绝不可判 Matched=true，必须 fail-closed 阻断。
	if !in.PositionsReady && !in.CashReady && !in.OrdersReady && !in.TradesReady {
		res.AllDiffs = append(res.AllDiffs, "reconcile_unverified: 全部柜台快照分节未就绪")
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
			if !ok || r.Quantity != p.Quantity || r.Available != p.Available {
				diff := fmt.Sprintf("position:%s 本地(%d/%d) 柜台(%d/%d)", p.Symbol, p.Quantity, p.Available, r.Quantity, r.Available)
				res.PositionDiffs = append(res.PositionDiffs, diff)
			}
		}
		for _, r := range want {
			if seen[r.Symbol] || r.Quantity == 0 {
				continue
			}
			diff := fmt.Sprintf("position:%s 本地(0/0) 柜台(%d/%d)", r.Symbol, r.Quantity, r.Available)
			res.PositionDiffs = append(res.PositionDiffs, diff)
		}
	}

	// 2) 资金对账（容差 0.01 元；NaN/Inf 必须 fail-closed）
	if in.CashReady {
		if math.IsNaN(in.Cash.Available) || math.IsInf(in.Cash.Available, 0) ||
			math.IsNaN(in.Cash.Frozen) || math.IsInf(in.Cash.Frozen, 0) ||
			math.IsNaN(cash.Cash) || math.IsInf(cash.Cash, 0) {
			res.AllDiffs = append(res.AllDiffs, "cash_invalid: 柜台或本地资金数值异常(NaN/Inf)")
		} else {
			brokerCashTotal := in.Cash.Available + in.Cash.Frozen
			delta := math.Abs(cash.Cash - brokerCashTotal)
			res.CashDelta = &delta
			if delta > CashDeltaToleranceCNY {
				res.AllDiffs = append(res.AllDiffs, fmt.Sprintf("cash_delta: 本地 %.2f 柜台 %.2f(可用%.2f+冻结%.2f) 差额 %.4f > %.2f",
					cash.Cash, brokerCashTotal, in.Cash.Available, in.Cash.Frozen, delta, CashDeltaToleranceCNY))
			}
		}
	}

	// 3) 活动委托对账（幽灵单 / 终态与活动态分歧 / 本地悬挂孤儿单）
	if in.OrdersReady {
		localOrders, err := e.store.ListOrders(ctx, book, -1)
		if err != nil {
			return ThreeWayReconcileResult{}, err
		}
		localByID := make(map[string]Order, len(localOrders))
		for _, o := range localOrders {
			localByID[o.ClientOrderID] = o
		}
		brokerByID := make(map[string]BrokerOrderReport, len(in.Orders))
		for _, bo := range in.Orders {
			sid := strings.TrimSpace(bo.SID)
			if sid != "" {
				brokerByID[sid] = bo
			}
			if !isBrokerActiveOrderState(bo.State) {
				continue
			}
			lo, ok := localByID[sid]
			if !ok {
				g := fmt.Sprintf("ghost_order: sid=%s symbol=%s side=%s vol=%d state=%s", sid, bo.Symbol, bo.Side, bo.Volume, bo.State)
				res.GhostOrders = append(res.GhostOrders, g)
				continue
			}
			if isTerminal(lo.Status) {
				g := fmt.Sprintf("ghost_order_terminal_divergence: sid=%s local_status=%s broker_state=%s", sid, lo.Status, bo.State)
				res.GhostOrders = append(res.GhostOrders, g)
				continue
			}
			if bo.Volume > 0 && lo.Volume != bo.Volume {
				g := fmt.Sprintf("ghost_order_mismatch: sid=%s local_vol=%d broker_vol=%d", sid, lo.Volume, bo.Volume)
				res.GhostOrders = append(res.GhostOrders, g)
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
				continue
			}
			if !isBrokerActiveOrderState(bo.State) {
				m := fmt.Sprintf("order_state_divergence: sid=%s local_status=%s broker_state=%s", lo.ClientOrderID, lo.Status, bo.State)
				res.MissingBrokerOrder = append(res.MissingBrokerOrder, m)
			}
		}
	}

	// 4) 成交对账（发现柜台已有成交但本地未入账）
	if in.TradesReady {
		execStore, hasExecStore := e.store.(FillExecStore)
		for _, tr := range in.Trades {
			if tr.Kind != "" && tr.Kind != "FILL" {
				continue
			}
			if tr.ExecID == "" {
				continue
			}
			seen := false
			if hasExecStore {
				var err error
				seen, err = execStore.HasFillExec(ctx, book, tr.ExecID)
				if err != nil {
					return ThreeWayReconcileResult{}, err
				}
			}
			if !seen {
				res.UnreconciledTrades = append(res.UnreconciledTrades,
					fmt.Sprintf("unreconciled_trade: exec=%s sid=%s %s %d@%.2f", tr.ExecID, tr.SID, tr.Symbol, tr.Qty, tr.Price))
			}
		}
	}

	res.AllDiffs = append(res.AllDiffs, res.PositionDiffs...)
	res.AllDiffs = append(res.AllDiffs, res.GhostOrders...)
	res.AllDiffs = append(res.AllDiffs, res.MissingBrokerOrder...)
	res.AllDiffs = append(res.AllDiffs, res.UnreconciledTrades...)
	res.Matched = len(res.AllDiffs) == 0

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
	if !res.Matched {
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
		if book == BookLive && !cash.OpenHalted {
			e.liveStartupReconciled = true
			e.liveLastReconciledAt = asOf
		}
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
			"diffs":        res.AllDiffs,
			"as_of":        asOf,
		},
	})

	batch := Batch{Events: evs}
	if !res.Matched {
		batch.Cash = &cash
	}
	if err := e.store.Commit(ctx, batch); err != nil {
		return ThreeWayReconcileResult{}, err
	}
	return res, nil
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
