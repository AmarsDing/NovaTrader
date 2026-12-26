package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/tradecal"
)

// SubjectTradeExecutionTCA 是每笔成交/终态委托发出的实时 TCA 归因事件主题。
const SubjectTradeExecutionTCA = "trade.execution.tca"

// LiveTCAOrder 是单笔委托的实时 Perold (1988) 四维执行缺口（Implementation Shortfall）
// 与区间 VWAP 滑点、POV 参与率归因明细。
// 严守「没取到 != 0」：所有缺失基准或无法计算的指标保持 nil，绝不填 0。
type LiveTCAOrder struct {
	ClientOrderID       string    `json:"client_order_id"`
	ParentOrderID       string    `json:"parent_order_id,omitempty"`
	Algo                string    `json:"algo,omitempty"`
	Symbol              string    `json:"symbol"`
	Side                string    `json:"side"`
	Status              string    `json:"status"`
	TargetQty           int       `json:"target_qty"`
	FilledQty           int       `json:"filled_qty"`
	FillRate            *float64  `json:"fill_rate,omitempty"`
	DecisionPrice       *float64  `json:"decision_price,omitempty"`
	ArrivalPrice        *float64  `json:"arrival_price,omitempty"`
	AvgExecPrice        *float64  `json:"avg_exec_price,omitempty"`
	IntervalVWAP        *float64  `json:"interval_vwap,omitempty"`
	ClosePrice          *float64  `json:"close_price,omitempty"`
	PaperNotional       float64   `json:"paper_notional"`
	DelayCost           *float64  `json:"delay_cost,omitempty"`
	DelayBps            *float64  `json:"delay_bps,omitempty"`
	ArrivalSlippageCost *float64  `json:"arrival_slippage_cost,omitempty"`
	ArrivalSlippageBps  *float64  `json:"arrival_slippage_bps,omitempty"`
	OpportunityCost     *float64  `json:"opportunity_cost,omitempty"`
	OpportunityBps      *float64  `json:"opportunity_bps,omitempty"`
	ExplicitFees        float64   `json:"explicit_fees"`
	ExplicitFeeBps      *float64  `json:"explicit_fee_bps,omitempty"`
	TotalISCost         *float64  `json:"total_is_cost,omitempty"`
	TotalISBps          *float64  `json:"total_is_bps,omitempty"`
	VWAPSlippageBps     *float64  `json:"vwap_slippage_bps,omitempty"`
	ParticipationRate   *float64  `json:"participation_rate,omitempty"`
	EvaluatedAt         time.Time `json:"evaluated_at"`
}

// LiveTCASummary 汇总一个账本的实时 TCA 指标。
// 正值表示执行成本/拖累，负值表示价格改善（跑赢基准）。
type LiveTCASummary struct {
	Account              string         `json:"account"`
	AsOf                 time.Time      `json:"as_of"`
	TotalOrders          int            `json:"total_orders"`
	ValidOrders          int            `json:"valid_orders"`
	SkippedOrders        int            `json:"skipped_orders"`
	TotalPaperNotional   float64        `json:"total_paper_notional"`
	FillRate             *float64       `json:"fill_rate,omitempty"`
	DelayCost            float64        `json:"delay_cost"`
	ArrivalSlippageCost  float64        `json:"arrival_slippage_cost"`
	OpportunityCost      *float64       `json:"opportunity_cost,omitempty"`
	ExplicitFees         float64        `json:"explicit_fees"`
	TotalISCost          *float64       `json:"total_is_cost,omitempty"`
	DelayBps             *float64       `json:"delay_bps,omitempty"`
	ArrivalSlippageBps   *float64       `json:"arrival_slippage_bps,omitempty"`
	OpportunityBps       *float64       `json:"opportunity_bps,omitempty"`
	ExplicitFeeBps       *float64       `json:"explicit_fee_bps,omitempty"`
	TotalISBps           *float64       `json:"total_is_bps,omitempty"`
	AvgVWAPSlippageBps   *float64       `json:"avg_vwap_slippage_bps,omitempty"`
	AvgParticipationRate *float64       `json:"avg_participation_rate,omitempty"`
	Orders               []LiveTCAOrder `json:"orders"`
}

func tcaFinitePos(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func tcaRound4(v float64) float64 { return math.Round(v*10000) / 10000 }
func tcaRound2(v float64) float64 { return math.Round(v*100) / 100 }
func tcaPtr(v float64) *float64   { return &v }

// ComputeOrderTCA 对单笔委托执行精确的 Perold (1988) 四维执行缺口拆解与区间 VWAP 滑点计算：
//
//	Delay       = s · Q_fill · (P_a - P_d)
//	Slippage    = s · Q_fill · (P_e - P_a)
//	Opportunity = s · (Q_target - Q_fill) · (P_c - P_d)
//	Fees        = ExplicitFees
//	Total IS    = Delay + Slippage + Opportunity + Fees
//	VWAP Slip   = s · (P_e - VWAP) / VWAP · 10000 (bps)
//
// 其中买单 s = +1，卖单 s = -1。缺少决策基准价 P_d 时返回 false（不虚构 0）。
func ComputeOrderTCA(order Order, orderFills []Fill, closePrice float64, at time.Time) (LiveTCAOrder, bool) {
	side := strings.ToLower(strings.TrimSpace(order.Side))
	var sign float64
	switch side {
	case "buy":
		sign = 1
	case "sell":
		sign = -1
	default:
		return LiveTCAOrder{}, false
	}
	if order.Volume <= 0 {
		return LiveTCAOrder{}, false
	}

	// 1. 解析决策基准价 P_d（DecisionPrice 优先，其次 ReferencePrice；缺省则无法计算 IS）
	pd := order.DecisionPrice
	if !tcaFinitePos(pd) {
		pd = order.ReferencePrice
	}
	if !tcaFinitePos(pd) {
		return LiveTCAOrder{}, false
	}

	// 2. 解析到达基准价 P_a（ArrivalPrice -> 盘口中间价）。两者都没有时延迟与冲击
	// 无法拆分：不能拿 P_d 顶替，那会把未知的延迟成本报成 0。
	pa := order.ArrivalPrice
	if !tcaFinitePos(pa) && tcaFinitePos(order.ArrivalBid1) && tcaFinitePos(order.ArrivalAsk1) {
		pa = (order.ArrivalBid1 + order.ArrivalAsk1) / 2.0
	}
	arrivalKnown := tcaFinitePos(pa)

	// 3. 从真实成交流水汇总成交量、加权均价 P_e 与显性费用
	var filledQty int
	var filledAmt, totalFees float64
	for _, f := range orderFills {
		if f.Qty <= 0 || !tcaFinitePos(f.Price) {
			continue
		}
		filledQty += f.Qty
		filledAmt += float64(f.Qty) * f.Price
		if !math.IsNaN(f.Fee) && !math.IsInf(f.Fee, 0) && f.Fee >= 0 {
			totalFees += f.Fee
		}
	}
	if filledQty > order.Volume {
		filledQty = order.Volume
	}

	paperNotional := float64(order.Volume) * pd
	if !tcaFinitePos(paperNotional) {
		return LiveTCAOrder{}, false
	}
	fillRate := float64(filledQty) / float64(order.Volume)

	rec := LiveTCAOrder{
		ClientOrderID:  order.ClientOrderID,
		ParentOrderID:  order.ParentOrderID,
		Algo:           order.Algo,
		Symbol:         order.Symbol,
		Side:           side,
		Status:         order.Status,
		TargetQty:      order.Volume,
		FilledQty:      filledQty,
		FillRate:       tcaPtr(tcaRound4(fillRate)),
		DecisionPrice:  tcaPtr(tcaRound4(pd)),
		PaperNotional:  tcaRound2(paperNotional),
		ExplicitFees:   tcaRound2(totalFees),
		ExplicitFeeBps: tcaPtr(tcaRound2(totalFees / paperNotional * 10000.0)),
		EvaluatedAt:    at,
	}

	if arrivalKnown {
		rec.ArrivalPrice = tcaPtr(tcaRound4(pa))
	}

	var execCost float64 // Delay + Slippage = s · Q_fill · (P_e - P_d)，不依赖 P_a
	if filledQty > 0 {
		pe := filledAmt / float64(filledQty)
		rec.AvgExecPrice = tcaPtr(tcaRound4(pe))
		fq := float64(filledQty)
		execCost = sign * fq * (pe - pd)
		if arrivalKnown {
			delayCost := sign * fq * (pa - pd)
			slipCost := sign * fq * (pe - pa)
			rec.DelayCost = tcaPtr(tcaRound2(delayCost))
			rec.ArrivalSlippageCost = tcaPtr(tcaRound2(slipCost))
			rec.DelayBps = tcaPtr(tcaRound2(delayCost / paperNotional * 10000.0))
			rec.ArrivalSlippageBps = tcaPtr(tcaRound2(slipCost / paperNotional * 10000.0))
		}

		if tcaFinitePos(order.IntervalVWAP) {
			rec.IntervalVWAP = tcaPtr(tcaRound4(order.IntervalVWAP))
			vwapBps := sign * (pe - order.IntervalVWAP) / order.IntervalVWAP * 10000.0
			rec.VWAPSlippageBps = tcaPtr(tcaRound2(vwapBps))
		}
		if order.MarketIntervalVol > 0 {
			part := float64(filledQty) / float64(order.MarketIntervalVol)
			rec.ParticipationRate = tcaPtr(tcaRound4(part))
		}
	} else {
		rec.DelayCost, rec.ArrivalSlippageCost = tcaPtr(0), tcaPtr(0)
		rec.DelayBps, rec.ArrivalSlippageBps = tcaPtr(0), tcaPtr(0)
	}

	// 4. 机会成本（未成交部分 * (P_c - P_d)）：有未成交量且缺少 P_c 时保持 nil（没取到 != 0）
	unfilled := order.Volume - filledQty
	pc := order.ClosePrice
	if !tcaFinitePos(pc) {
		pc = closePrice
	}
	if tcaFinitePos(pc) {
		rec.ClosePrice = tcaPtr(tcaRound4(pc))
	}

	if unfilled == 0 {
		rec.OpportunityCost = tcaPtr(0)
		rec.OpportunityBps = tcaPtr(0)
		tot := execCost + totalFees
		rec.TotalISCost = tcaPtr(tcaRound2(tot))
		rec.TotalISBps = tcaPtr(tcaRound2(tot / paperNotional * 10000.0))
	} else if tcaFinitePos(pc) {
		opp := sign * float64(unfilled) * (pc - pd)
		rec.OpportunityCost = tcaPtr(tcaRound2(opp))
		rec.OpportunityBps = tcaPtr(tcaRound2(opp / paperNotional * 10000.0))
		tot := execCost + opp + totalFees
		rec.TotalISCost = tcaPtr(tcaRound2(tot))
		rec.TotalISBps = tcaPtr(tcaRound2(tot / paperNotional * 10000.0))
	}

	return rec, true
}

// ComputeLiveTCA 聚合一批委托与成交流水的实时 Perold 4-Way IS 与区间 VWAP 滑点遥测。
func ComputeLiveTCA(account string, orders []Order, fills []Fill, closePrices map[string]float64, asOf time.Time) LiveTCASummary {
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}
	acct := normalizeAccountName(account)
	fillsByOrder := make(map[string][]Fill, len(orders))
	for _, f := range fills {
		fillsByOrder[f.ClientOrderID] = append(fillsByOrder[f.ClientOrderID], f)
	}

	out := LiveTCASummary{
		Account:     acct,
		AsOf:        asOf,
		TotalOrders: len(orders),
		Orders:      make([]LiveTCAOrder, 0, len(orders)),
	}

	var totalTarget, totalFilled int
	var sumNotional, sumDelay, sumSlip, sumFees float64
	var arrivalNotional float64 // 仅统计到达价已知的委托，延迟/冲击 bps 以它为分母
	var sumOpp, sumTotal float64
	oppAllKnown := true
	var sumVWAPBps float64
	vwapCount := 0
	var sumPart float64
	partCount := 0

	for _, o := range orders {
		orderFills := fillsByOrder[o.ClientOrderID]
		have := 0
		for _, f := range orderFills {
			have += f.Qty
		}
		if have < o.Filled {
			// 成交流水被读取上限截断：拿残缺成交算会把已成交部分误报成机会成本。
			out.SkippedOrders++
			continue
		}
		// 现价只能给当日委托估机会成本；拿今天的价格评价几天前撤掉的单没有意义。
		pc := 0.0
		if o.CreatedAt.IsZero() || sameShanghaiDay(o.CreatedAt, asOf) {
			pc = closePrices[o.Symbol]
		}
		rec, ok := ComputeOrderTCA(o, orderFills, pc, asOf)
		if !ok {
			out.SkippedOrders++
			continue
		}
		out.ValidOrders++
		out.Orders = append(out.Orders, rec)
		totalTarget += rec.TargetQty
		totalFilled += rec.FilledQty
		sumNotional += rec.PaperNotional
		if rec.DelayCost != nil && rec.ArrivalSlippageCost != nil {
			sumDelay += *rec.DelayCost
			sumSlip += *rec.ArrivalSlippageCost
			arrivalNotional += rec.PaperNotional
		}
		if rec.TotalISCost != nil {
			sumTotal += *rec.TotalISCost
		}
		sumFees += rec.ExplicitFees
		if rec.OpportunityCost != nil {
			sumOpp += *rec.OpportunityCost
		} else {
			oppAllKnown = false
		}
		if rec.VWAPSlippageBps != nil {
			sumVWAPBps += *rec.VWAPSlippageBps
			vwapCount++
		}
		if rec.ParticipationRate != nil {
			sumPart += *rec.ParticipationRate
			partCount++
		}
	}

	sort.SliceStable(out.Orders, func(i, j int) bool {
		return out.Orders[i].ClientOrderID < out.Orders[j].ClientOrderID
	})

	if out.ValidOrders > 0 && sumNotional > 0 {
		out.TotalPaperNotional = tcaRound2(sumNotional)
		out.DelayCost = tcaRound2(sumDelay)
		out.ArrivalSlippageCost = tcaRound2(sumSlip)
		out.ExplicitFees = tcaRound2(sumFees)
		if totalTarget > 0 {
			out.FillRate = tcaPtr(tcaRound4(float64(totalFilled) / float64(totalTarget)))
		}
		if arrivalNotional > 0 {
			out.DelayBps = tcaPtr(tcaRound2(sumDelay / arrivalNotional * 10000.0))
			out.ArrivalSlippageBps = tcaPtr(tcaRound2(sumSlip / arrivalNotional * 10000.0))
		}
		out.ExplicitFeeBps = tcaPtr(tcaRound2(sumFees / sumNotional * 10000.0))
		if oppAllKnown {
			out.OpportunityCost = tcaPtr(tcaRound2(sumOpp))
			out.OpportunityBps = tcaPtr(tcaRound2(sumOpp / sumNotional * 10000.0))
			out.TotalISCost = tcaPtr(tcaRound2(sumTotal))
			out.TotalISBps = tcaPtr(tcaRound2(sumTotal / sumNotional * 10000.0))
		}
	}
	if vwapCount > 0 {
		out.AvgVWAPSlippageBps = tcaPtr(tcaRound2(sumVWAPBps / float64(vwapCount)))
	}
	if partCount > 0 {
		out.AvgParticipationRate = tcaPtr(tcaRound4(sumPart / float64(partCount)))
	}
	return out
}

func sameShanghaiDay(a, b time.Time) bool {
	return a.In(tradecal.Shanghai()).Format("2006-01-02") == b.In(tradecal.Shanghai()).Format("2006-01-02")
}

// LiveTCA 读取引擎账本中的委托、成交与持仓现价，输出实时 TCA 遥测汇总。
func (e *Engine) LiveTCA(ctx context.Context, account string) (LiveTCASummary, error) {
	book, err := bookOf(account)
	if err != nil {
		return LiveTCASummary{}, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	orders, err := e.store.ListOrders(ctx, book, 500)
	if err != nil {
		return LiveTCASummary{}, err
	}
	fills, err := e.store.ListFills(ctx, book, 1000)
	if err != nil {
		return LiveTCASummary{}, err
	}
	positions, err := e.store.ListPositions(ctx, book)
	if err != nil {
		return LiveTCASummary{}, err
	}
	closeBySym := make(map[string]float64, len(positions))
	for _, p := range positions {
		if p.LastPrice > 0 {
			closeBySym[p.Symbol] = p.LastPrice
		}
	}
	return ComputeLiveTCA(accountOf(book), orders, fills, closeBySym, e.clock()), nil
}

// buildTCAEvent 在成交或委托进入终态时生成 trade.execution.tca 事件（若委托缺乏决策基准价则跳过，不伪造 0）。
func buildTCAEvent(order Order, orderFills []Fill, closePrice float64, at time.Time) (Event, bool) {
	rec, ok := ComputeOrderTCA(order, orderFills, closePrice, at)
	if !ok {
		return Event{}, false
	}
	return Event{
		Subject: SubjectTradeExecutionTCA,
		Payload: rec,
	}, true
}
