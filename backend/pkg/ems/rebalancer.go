package ems

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"server/pkg/ashare"
	"server/pkg/brokerif"
)

// Holding represents a current position entering a portfolio rebalance.
type Holding struct {
	Symbol      string `json:"symbol"`
	TotalQty    int    `json:"total_qty"`
	BoughtToday int    `json:"bought_today"` // T+1 locked shares bought on the current trade day
}

// SellableQty returns T+1 available shares that can legally be sold today.
func (h Holding) SellableQty() int {
	return ashare.Sellable(h.TotalQty, h.BoughtToday)
}

// TargetAllocation specifies the desired post-rebalance share count for a symbol.
type TargetAllocation struct {
	Symbol    string `json:"symbol"`
	TargetQty int    `json:"target_qty"`
}

// FillReport describes the execution outcome of a single child order submitted
// during a rebalance wave.
type FillReport struct {
	OrderID      string        `json:"order_id"`
	Symbol       string        `json:"symbol"`
	Side         brokerif.Side `json:"side"`
	RequestedQty int           `json:"requested_qty"`
	FilledQty    int           `json:"filled_qty"`
	AvgPrice     float64       `json:"avg_price"`
	Fee          float64       `json:"fee"`
	NetCashDelta float64       `json:"net_cash_delta"` // +proceeds for sell, -outlay for buy
}

// SkippedOrder records why a desired rebalance action was skipped or reduced.
type SkippedOrder struct {
	Symbol     string        `json:"symbol"`
	Side       brokerif.Side `json:"side"`
	DesiredQty int           `json:"desired_qty"`
	Reason     string        `json:"reason"`
}

// OrderDispatcher submits child orders to a broker adapter or execution engine.
type OrderDispatcher interface {
	Submit(ctx context.Context, order ChildOrder) (FillReport, error)
}

// CashSettlementVerifier verifies actual settled available cash after Wave 1
// sell orders complete (Wave 2). Implementations must fail closed by returning
// an error if cash state cannot be verified.
type CashSettlementVerifier interface {
	VerifyAvailableCash(ctx context.Context, expectedCash float64) (float64, error)
}

// RebalanceRequest defines inputs to SellFirstWaveRebalancer.
type RebalanceRequest struct {
	InitialCash      float64            `json:"initial_cash"`
	Holdings         []Holding          `json:"holdings"`
	Targets          []TargetAllocation `json:"targets"`
	Quotes           map[string]Quote   `json:"quotes"`
	Fee              ashare.Fee         `json:"fee"`
	CashReserveRatio float64            `json:"cash_reserve_ratio"` // Fraction of verified cash kept unspent (e.g. 0.01 = 1%)
	MinCashReserve   float64            `json:"min_cash_reserve"`   // Absolute minimum cash buffer in CNY
	AggressionTicks  int                `json:"aggression_ticks"`   // Optional tick offset into book (always cage-clamped)
	At               time.Time          `json:"at"`
}

// RebalanceReport audits all three waves and proves the cash-safety invariant:
// TotalBuyOutlay <= UsableCash <= VerifiedAvailableCash.
type RebalanceReport struct {
	Wave1Planned          []ChildOrder   `json:"wave1_planned"`
	Wave1Fills            []FillReport   `json:"wave1_fills"`
	SkippedSells          []SkippedOrder `json:"skipped_sells"`
	InitialCash           float64        `json:"initial_cash"`
	RealizedSellProceeds  float64        `json:"realized_sell_proceeds"`
	VerifiedAvailableCash float64        `json:"verified_available_cash"`
	UsableCash            float64        `json:"usable_cash"`
	ScaleFactor           float64        `json:"scale_factor"`
	Wave3Planned          []ChildOrder   `json:"wave3_planned"`
	Wave3Fills            []FillReport   `json:"wave3_fills"`
	SkippedBuys           []SkippedOrder `json:"skipped_buys"`
	TotalBuyOutlay        float64        `json:"total_buy_outlay"`
}

// SellFirstWaveRebalancer executes portfolio rebalancing in three strict waves:
//   - Wave 1: Execute sells, explicitly skipping T+1 locked shares and limit-down sealed stocks.
//   - Wave 2: Verify actual settled available cash (fail-closed on verification failure).
//   - Wave 3: Scale target buys proportionally to verified usable cash, enforcing
//     A-share lot rounding, price-cage clamping, and TotalBuyOutlay <= UsableCash.
type SellFirstWaveRebalancer struct {
	dispatcher OrderDispatcher
	verifier   CashSettlementVerifier
}

// NewSellFirstWaveRebalancer creates a 3-wave Sell-First rebalancer.
func NewSellFirstWaveRebalancer(dispatcher OrderDispatcher, verifier CashSettlementVerifier) (*SellFirstWaveRebalancer, error) {
	if dispatcher == nil || verifier == nil {
		return nil, fmt.Errorf("%w: dispatcher and verifier are required", ErrInvalidConfig)
	}
	return &SellFirstWaveRebalancer{
		dispatcher: dispatcher,
		verifier:   verifier,
	}, nil
}

// IsLimitDownSealed reports whether a quote indicates a sealed limit-down
// (no resting bids and price pinned at or below LimitDown).
func IsLimitDownSealed(q Quote) bool {
	if q.LimitDown <= 0 || math.IsNaN(q.LimitDown) {
		return false
	}
	const tol = 1e-6
	noBid := q.Bid1Vol <= 0 && q.Bid1 <= 0
	atDown := (q.Last > 0 && q.Last <= q.LimitDown+tol) ||
		(q.Ask1 > 0 && q.Ask1 <= q.LimitDown+tol)
	return noBid && atDown
}

// IsLimitUpSealed reports whether a quote indicates a sealed limit-up
// (no resting asks and price pinned at or above LimitUp).
func IsLimitUpSealed(q Quote) bool {
	if q.LimitUp <= 0 || math.IsNaN(q.LimitUp) {
		return false
	}
	const tol = 1e-6
	noAsk := q.Ask1Vol <= 0 && q.Ask1 <= 0
	atUp := (q.Last > 0 && q.Last >= q.LimitUp-tol) ||
		(q.Bid1 > 0 && q.Bid1 >= q.LimitUp-tol)
	return noAsk && atUp
}

// Rebalance runs Waves 1, 2, and 3 sequentially.
func (r *SellFirstWaveRebalancer) Rebalance(ctx context.Context, req RebalanceRequest) (*RebalanceReport, error) {
	if req.InitialCash < 0 || math.IsNaN(req.InitialCash) || math.IsInf(req.InitialCash, 0) {
		return nil, fmt.Errorf("%w: invalid initial cash %v", ErrInvalidConfig, req.InitialCash)
	}
	if req.CashReserveRatio < 0 || req.CashReserveRatio >= 1 || math.IsNaN(req.CashReserveRatio) {
		return nil, fmt.Errorf("%w: cash_reserve_ratio must be in [0, 1)", ErrInvalidConfig)
	}
	if req.MinCashReserve < 0 || math.IsNaN(req.MinCashReserve) {
		return nil, fmt.Errorf("%w: min_cash_reserve must be >= 0", ErrInvalidConfig)
	}
	fee := req.Fee
	if fee == (ashare.Fee{}) {
		fee = ashare.DefaultFee()
	}

	holdingMap := make(map[string]Holding, len(req.Holdings))
	for _, h := range req.Holdings {
		holdingMap[h.Symbol] = h
	}
	targetMap := make(map[string]int, len(req.Targets))
	for _, t := range req.Targets {
		if t.TargetQty < 0 {
			return nil, fmt.Errorf("%w: negative target qty for %s", ErrInvalidVolume, t.Symbol)
		}
		targetMap[t.Symbol] = t.TargetQty
	}

	// Deterministic union of all symbols across holdings and targets.
	symSet := make(map[string]struct{}, len(holdingMap)+len(targetMap))
	for s := range holdingMap {
		symSet[s] = struct{}{}
	}
	for s := range targetMap {
		symSet[s] = struct{}{}
	}
	symbols := make([]string, 0, len(symSet))
	for s := range symSet {
		symbols = append(symbols, s)
	}
	sort.Strings(symbols)

	report := &RebalanceReport{
		InitialCash: req.InitialCash,
		ScaleFactor: 1.0,
	}

	// -----------------------------------------------------------------------
	// WAVE 1: Sells (skip T+1 locked and limit-down sealed)
	// -----------------------------------------------------------------------
	sellIdx := 0
	for _, sym := range symbols {
		h := holdingMap[sym]
		targetQty := targetMap[sym]
		if h.TotalQty <= targetQty {
			continue
		}
		desiredSell := h.TotalQty - targetQty

		q, ok := req.Quotes[sym]
		if !ok || SelectCageBenchmark(brokerif.Sell, q) <= 0 {
			report.SkippedSells = append(report.SkippedSells, SkippedOrder{
				Symbol:     sym,
				Side:       brokerif.Sell,
				DesiredQty: desiredSell,
				Reason:     "missing_quote",
			})
			continue
		}

		avail := h.SellableQty()
		if avail <= 0 {
			report.SkippedSells = append(report.SkippedSells, SkippedOrder{
				Symbol:     sym,
				Side:       brokerif.Sell,
				DesiredQty: desiredSell,
				Reason:     "t1_locked",
			})
			continue
		}

		if IsLimitDownSealed(q) {
			report.SkippedSells = append(report.SkippedSells, SkippedOrder{
				Symbol:     sym,
				Side:       brokerif.Sell,
				DesiredQty: desiredSell,
				Reason:     "limit_down_sealed",
			})
			continue
		}

		sellQty := desiredSell
		if sellQty > avail {
			report.SkippedSells = append(report.SkippedSells, SkippedOrder{
				Symbol:     sym,
				Side:       brokerif.Sell,
				DesiredQty: sellQty - avail,
				Reason:     "t1_partial_lock",
			})
			sellQty = avail
		}

		// Ensure sell quantity satisfies A-share odd-lot rules.
		sellQty, err := alignLegalSellQty(sym, avail, sellQty)
		if err != nil || sellQty <= 0 {
			report.SkippedSells = append(report.SkippedSells, SkippedOrder{
				Symbol:     sym,
				Side:       brokerif.Sell,
				DesiredQty: desiredSell,
				Reason:     "below_min_lot",
			})
			continue
		}

		priceRes, err := resolveSlicePrice(ParentOrder{
			Symbol: sym,
			Side:   brokerif.Sell,
		}, q, req.AggressionTicks)
		if err != nil {
			report.SkippedSells = append(report.SkippedSells, SkippedOrder{
				Symbol:     sym,
				Side:       brokerif.Sell,
				DesiredQty: sellQty,
				Reason:     "pricing_failed",
			})
			continue
		}

		spec, err := lotSpecForSymbol(sym)
		if err != nil {
			return nil, err
		}
		for _, chunk := range splitByMaxOrder(sellQty, spec) {
			child := ChildOrder{
				SliceIndex:  sellIdx,
				ScheduledAt: req.At,
				Symbol:      sym,
				Side:        brokerif.Sell,
				Volume:      chunk,
				Price:       priceRes.ClampedPrice,
				PriceType:   brokerif.PriceLimit,
				Algo:        "SellFirstWave1",
				Reason:      priceRes.Reason,
				CageClamped: priceRes.Clamped,
			}
			sellIdx++
			report.Wave1Planned = append(report.Wave1Planned, child)

			fill, err := r.dispatcher.Submit(ctx, child)
			if err != nil {
				return report, fmt.Errorf("ems: wave 1 sell %s failed: %w", sym, err)
			}
			report.Wave1Fills = append(report.Wave1Fills, fill)
			if fill.NetCashDelta > 0 {
				report.RealizedSellProceeds += fill.NetCashDelta
			} else if fill.FilledQty > 0 && fill.AvgPrice > 0 {
				gross := float64(fill.FilledQty) * fill.AvgPrice
				f := fill.Fee
				if f <= 0 {
					f = fee.Cost(gross, true)
				}
				report.RealizedSellProceeds += gross - f
			}
		}
	}

	// -----------------------------------------------------------------------
	// WAVE 2: Cash Settlement Verification (Fail-Closed)
	// -----------------------------------------------------------------------
	expectedCash := req.InitialCash + report.RealizedSellProceeds
	verifiedCash, err := r.verifier.VerifyAvailableCash(ctx, expectedCash)
	if err != nil {
		return report, fmt.Errorf("%w: %v", ErrSettlementFailed, err)
	}
	if math.IsNaN(verifiedCash) || math.IsInf(verifiedCash, 0) || verifiedCash < 0 {
		return report, fmt.Errorf("%w: invalid verified cash %v", ErrSettlementFailed, verifiedCash)
	}
	report.VerifiedAvailableCash = verifiedCash

	reserve := verifiedCash * req.CashReserveRatio
	if req.MinCashReserve > reserve {
		reserve = req.MinCashReserve
	}
	usableCash := verifiedCash - reserve
	if usableCash < 0 {
		usableCash = 0
	}
	report.UsableCash = usableCash

	// -----------------------------------------------------------------------
	// WAVE 3: Buys scaled to verified usable cash
	// -----------------------------------------------------------------------
	var candidates []buyCandidate
	totalRequired := 0.0

	for _, sym := range symbols {
		h := holdingMap[sym]
		targetQty := targetMap[sym]
		if targetQty <= h.TotalQty {
			continue
		}
		desiredBuy := targetQty - h.TotalQty

		q, ok := req.Quotes[sym]
		if !ok || SelectCageBenchmark(brokerif.Buy, q) <= 0 {
			report.SkippedBuys = append(report.SkippedBuys, SkippedOrder{
				Symbol:     sym,
				Side:       brokerif.Buy,
				DesiredQty: desiredBuy,
				Reason:     "missing_quote",
			})
			continue
		}
		if IsLimitUpSealed(q) {
			report.SkippedBuys = append(report.SkippedBuys, SkippedOrder{
				Symbol:     sym,
				Side:       brokerif.Buy,
				DesiredQty: desiredBuy,
				Reason:     "limit_up_sealed",
			})
			continue
		}
		roundedQty, err := ashare.RoundBuy(sym, desiredBuy)
		if err != nil || roundedQty <= 0 {
			report.SkippedBuys = append(report.SkippedBuys, SkippedOrder{
				Symbol:     sym,
				Side:       brokerif.Buy,
				DesiredQty: desiredBuy,
				Reason:     "below_min_lot",
			})
			continue
		}
		priceRes, err := resolveSlicePrice(ParentOrder{
			Symbol: sym,
			Side:   brokerif.Buy,
		}, q, req.AggressionTicks)
		if err != nil {
			report.SkippedBuys = append(report.SkippedBuys, SkippedOrder{
				Symbol:     sym,
				Side:       brokerif.Buy,
				DesiredQty: roundedQty,
				Reason:     "pricing_failed",
			})
			continue
		}
		spec, err := lotSpecForSymbol(sym)
		if err != nil {
			return nil, err
		}
		outlay := buyOutlay(roundedQty, priceRes.ClampedPrice, fee)
		totalRequired += outlay
		candidates = append(candidates, buyCandidate{
			symbol:   sym,
			qty:      roundedQty,
			price:    priceRes.ClampedPrice,
			priceRes: priceRes,
			spec:     spec,
		})
	}

	if len(candidates) == 0 {
		return report, nil
	}

	// Scale candidate quantities proportionally when totalRequired > usableCash.
	if usableCash <= 0 {
		report.ScaleFactor = 0
		for _, c := range candidates {
			report.SkippedBuys = append(report.SkippedBuys, SkippedOrder{
				Symbol:     c.symbol,
				Side:       brokerif.Buy,
				DesiredQty: c.qty,
				Reason:     "insufficient_cash",
			})
		}
		return report, nil
	}

	if totalRequired > usableCash {
		scale := usableCash / totalRequired
		report.ScaleFactor = scale
		origQtys := make([]int, len(candidates))
		for i := range candidates {
			origQtys[i] = candidates[i].qty
			scaledRaw := int(math.Floor(float64(origQtys[i]) * scale))
			rounded, _ := ashare.RoundBuy(candidates[i].symbol, scaledRaw)
			candidates[i].qty = rounded
		}

		// Step 2: Deterministic fee-budget trimming (MinCommission can push
		// rounded quantities slightly over usableCash).
		for totalCandidateOutlay(candidates, fee) > usableCash+1e-9 {
			bestIdx := -1
			bestOutlay := -1.0
			for i, c := range candidates {
				if c.qty <= 0 {
					continue
				}
				o := buyOutlay(c.qty, c.price, fee)
				if o > bestOutlay {
					bestOutlay = o
					bestIdx = i
				}
			}
			if bestIdx < 0 {
				break
			}
			c := &candidates[bestIdx]
			nextQty := c.qty - c.spec.step
			if nextQty < c.spec.minBuy {
				c.qty = 0
			} else {
				c.qty = nextQty
			}
		}

		// Step 3: Remainder-budget restoration (prevents lot-flooring starvation
		// when e.g. scale=0.996 floors all 1-lot candidates to 0 despite usableCash
		// being able to fund a subset of them). Always strictly respects usableCash
		// and never exceeds origQtys[i].
		for {
			curOutlay := totalCandidateOutlay(candidates, fee)
			bestIdx := -1
			bestDeficit := -1.0
			bestAdd := 0
			for i, c := range candidates {
				if c.qty >= origQtys[i] {
					continue
				}
				add := c.spec.step
				if c.qty == 0 {
					add = c.spec.minBuy
				}
				if c.qty+add > origQtys[i] {
					continue
				}
				deltaOutlay := buyOutlay(c.qty+add, c.price, fee) - buyOutlay(c.qty, c.price, fee)
				if curOutlay+deltaOutlay > usableCash+1e-9 {
					continue
				}
				deficit := float64(origQtys[i])*scale - float64(c.qty)
				if deficit > bestDeficit+1e-12 {
					bestDeficit = deficit
					bestIdx = i
					bestAdd = add
				}
			}
			if bestIdx < 0 {
				break
			}
			candidates[bestIdx].qty += bestAdd
		}

		// Record any candidates that ended at 0 after scaling & restoration.
		for i, c := range candidates {
			if c.qty <= 0 {
				report.SkippedBuys = append(report.SkippedBuys, SkippedOrder{
					Symbol:     c.symbol,
					Side:       brokerif.Buy,
					DesiredQty: origQtys[i],
					Reason:     "insufficient_cash",
				})
			}
		}
	}

	// Submit Wave 3 buys with live remaining-cash guard (defense in depth).
	remainingCash := usableCash
	buyIdx := 0
	for _, c := range candidates {
		if c.qty <= 0 {
			continue
		}
		for _, chunk := range splitByMaxOrder(c.qty, c.spec) {
			estOutlay := buyOutlay(chunk, c.price, fee)
			if estOutlay > remainingCash+1e-9 {
				report.SkippedBuys = append(report.SkippedBuys, SkippedOrder{
					Symbol:     c.symbol,
					Side:       brokerif.Buy,
					DesiredQty: chunk,
					Reason:     "insufficient_cash",
				})
				continue
			}
			child := ChildOrder{
				SliceIndex:  buyIdx,
				ScheduledAt: req.At,
				Symbol:      c.symbol,
				Side:        brokerif.Buy,
				Volume:      chunk,
				Price:       c.price,
				PriceType:   brokerif.PriceLimit,
				Algo:        "SellFirstWave3",
				Reason:      c.priceRes.Reason,
				CageClamped: c.priceRes.Clamped,
			}
			buyIdx++
			report.Wave3Planned = append(report.Wave3Planned, child)

			fill, err := r.dispatcher.Submit(ctx, child)
			if err != nil {
				return report, fmt.Errorf("ems: wave 3 buy %s failed: %w", c.symbol, err)
			}
			report.Wave3Fills = append(report.Wave3Fills, fill)

			actualOutlay := 0.0
			if fill.NetCashDelta < 0 {
				actualOutlay = -fill.NetCashDelta
			} else if fill.FilledQty > 0 && fill.AvgPrice > 0 {
				gross := float64(fill.FilledQty) * fill.AvgPrice
				f := fill.Fee
				if f <= 0 {
					f = fee.Cost(gross, false)
				}
				actualOutlay = gross + f
			} else {
				actualOutlay = estOutlay
			}
			report.TotalBuyOutlay += actualOutlay
			remainingCash -= actualOutlay
			if remainingCash < 0 {
				remainingCash = 0
			}
		}
	}

	return report, nil
}

type buyCandidate struct {
	symbol   string
	qty      int
	price    float64
	priceRes CageResult
	spec     lotSpec
}

func buyOutlay(qty int, price float64, fee ashare.Fee) float64 {
	if qty <= 0 || price <= 0 {
		return 0
	}
	gross := float64(qty) * price
	return gross + fee.Cost(gross, false)
}

func totalCandidateOutlay(candidates []buyCandidate, fee ashare.Fee) float64 {
	total := 0.0
	for _, c := range candidates {
		if c.qty > 0 {
			total += buyOutlay(c.qty, c.price, fee)
		}
	}
	return total
}

// alignLegalSellQty adjusts desired sell quantity downward if needed so it
// satisfies ashare.CanSell(sym, available, qty).
func alignLegalSellQty(sym string, avail, desired int) (int, error) {
	if desired <= 0 || avail <= 0 {
		return 0, nil
	}
	if desired > avail {
		desired = avail
	}
	ok, err := ashare.CanSell(sym, avail, desired)
	if err != nil {
		return 0, err
	}
	if ok {
		return desired, nil
	}
	spec, err := lotSpecForSymbol(sym)
	if err != nil {
		return 0, err
	}
	if spec.step == 100 {
		return desired / 100 * 100, nil
	}
	// STAR/BJ: if desired < minBuy and desired != avail, cannot legally partially sell.
	return 0, nil
}
