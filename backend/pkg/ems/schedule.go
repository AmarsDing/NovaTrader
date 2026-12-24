package ems

import (
	"fmt"
	"math"
	"sort"
	"time"

	"server/pkg/ashare"
	"server/pkg/brokerif"
	"server/pkg/symbol"
	"server/pkg/tradecal"
)

// ParentOrder represents an algorithmic execution instruction before slicing.
type ParentOrder struct {
	ID              string        `json:"id"`
	Symbol          string        `json:"symbol"`
	Side            brokerif.Side `json:"side"`
	TotalVolume     int           `json:"total_volume"`
	AvailableVolume int           `json:"available_volume,omitempty"` // For Sell: T+1 sellable shares (defaults to TotalVolume if 0)
	LimitPrice      float64       `json:"limit_price,omitempty"`      // Optional cap for Buy / floor for Sell
	StartTime       time.Time     `json:"start_time"`
	EndTime         time.Time     `json:"end_time"`
	Urgency         float64       `json:"urgency,omitempty"` // [0, 1]
}

// ChildOrder is a single exchange-ready child order slice emitted by an EMS algorithm.
type ChildOrder struct {
	SliceIndex  int                `json:"slice_index"`
	ScheduledAt time.Time          `json:"scheduled_at"`
	Symbol      string             `json:"symbol"`
	Side        brokerif.Side      `json:"side"`
	Volume      int                `json:"volume"`
	Price       float64            `json:"price"`
	PriceType   brokerif.PriceType `json:"price_type"`
	Algo        string             `json:"algo"`
	Reason      string             `json:"reason,omitempty"`
	CageClamped bool               `json:"cage_clamped"`
}

// ToBrokerOrder converts a ChildOrder into a brokerif.Order ready for adapter submission.
func (c ChildOrder) ToBrokerOrder(clientID string) brokerif.Order {
	return brokerif.Order{
		ClientID:  clientID,
		Symbol:    c.Symbol,
		Side:      c.Side,
		Price:     c.Price,
		Volume:    c.Volume,
		PriceType: c.PriceType,
	}
}

// SchedulePlanner is the common interface implemented by schedule-based EMS
// algorithms (TWAP, UVWAP).
type SchedulePlanner interface {
	Name() string
	Plan(parent ParentOrder, q Quote) ([]ChildOrder, error)
}

// A-share continuous-auction session bounds (Shanghai time, minutes from 00:00).
const (
	amOpenMin  = 9*60 + 30  // 09:30
	amCloseMin = 11*60 + 30 // 11:30
	pmOpenMin  = 13 * 60    // 13:00
	pmCloseMin = 15 * 60    // 15:00

	totalContinuousMins = 240
)

// continuousMinuteIndex maps a Shanghai timestamp inside continuous trading
// (09:30-11:30 or 13:00-15:00) to [0, 239]. Returns -1 outside continuous trading.
func continuousMinuteIndex(t time.Time) int {
	sh := t.In(tradecal.Shanghai())
	minOfDay := sh.Hour()*60 + sh.Minute()
	if minOfDay >= amOpenMin && minOfDay < amCloseMin {
		return minOfDay - amOpenMin
	}
	if minOfDay >= pmOpenMin && minOfDay < pmCloseMin {
		return 120 + (minOfDay - pmOpenMin)
	}
	return -1
}

// TradingSlots generates scheduled slice timestamps between start (inclusive)
// and end (exclusive) at step interval, skipping the 11:30-13:00 lunch break
// and any non-continuous hours.
func TradingSlots(start, end time.Time, step time.Duration) ([]time.Time, error) {
	if step <= 0 {
		return nil, fmt.Errorf("%w: step must be > 0", ErrInvalidConfig)
	}
	if start.IsZero() || end.IsZero() || !end.After(start) {
		return nil, fmt.Errorf("%w: end must be after start", ErrInvalidWindow)
	}
	loc := tradecal.Shanghai()
	cur := start.In(loc)
	stop := end.In(loc)

	var slots []time.Time
	for cur.Before(stop) {
		if continuousMinuteIndex(cur) >= 0 {
			slots = append(slots, cur)
		}
		cur = cur.Add(step)
	}
	if len(slots) == 0 {
		return nil, fmt.Errorf("%w: no continuous trading minutes in [%s, %s)", ErrInvalidWindow, start.Format(time.RFC3339), end.Format(time.RFC3339))
	}
	return slots, nil
}

// lotSpec holds A-share order lot constraints for a symbol.
type lotSpec struct {
	step     int // Incremental step once above minLot (100 for Main/ChiNext/ETF/CB, 1 for STAR/BJ)
	minBuy   int // Minimum buy lot (100 for Main/ChiNext/BJ/ETF/CB, 200 for STAR)
	maxOrder int // Exchange per-order volume cap
}

func lotSpecForSymbol(raw string) (lotSpec, error) {
	sym, err := symbol.Parse(raw)
	if err != nil {
		return lotSpec{}, fmt.Errorf("%w: %v", ErrInvalidSymbol, err)
	}
	maxVol, err := ashare.MaxOrderVolume(raw)
	if err != nil {
		return lotSpec{}, fmt.Errorf("%w: %v", ErrInvalidSymbol, err)
	}
	switch {
	case ashare.IsSTAR(sym.Code):
		return lotSpec{step: 1, minBuy: 200, maxOrder: maxVol}, nil
	case sym.Market == "BJ":
		return lotSpec{step: 1, minBuy: 100, maxOrder: maxVol}, nil
	default:
		return lotSpec{step: 100, minBuy: 100, maxOrder: maxVol}, nil
	}
}

// RoundBuyVolume rounds shares down to a legal A-share buy quantity.
func RoundBuyVolume(raw string, shares int) (int, error) {
	return ashare.RoundBuy(raw, shares)
}

// distributeWeightedVolume allocates totalVolume across len(weights) buckets
// proportionally to weights while enforcing A-share buy/sell lot legality and
// per-order volume caps.
//
// Invariant: the sum of returned slice volumes equals the legal rounded total
// volume (every emitted buy slice passes RoundBuy; every emitted sell slice
// passes ashare.CanSell sequentially on remaining available shares).
func distributeWeightedVolume(raw string, side brokerif.Side, totalVol, availVol int, weights []float64) ([]int, error) {
	if len(weights) == 0 {
		return nil, fmt.Errorf("%w: empty weights", ErrInvalidConfig)
	}
	if totalVol <= 0 {
		return nil, fmt.Errorf("%w: volume must be > 0", ErrInvalidVolume)
	}
	spec, err := lotSpecForSymbol(raw)
	if err != nil {
		return nil, err
	}

	if side == brokerif.Buy {
		rounded, err := ashare.RoundBuy(raw, totalVol)
		if err != nil {
			return nil, err
		}
		if rounded <= 0 {
			return nil, fmt.Errorf("%w: buy volume %d below minimum lot %d", ErrInvalidVolume, totalVol, spec.minBuy)
		}
		totalVol = rounded
	} else {
		if availVol <= 0 {
			availVol = totalVol
		}
		if totalVol > availVol {
			totalVol = availVol
		}
		ok, err := ashare.CanSell(raw, availVol, totalVol)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("%w: sell volume %d illegal for available %d on %s", ErrInvalidVolume, totalVol, availVol, raw)
		}
	}

	// Normalize positive weights.
	norm := make([]float64, len(weights))
	wSum := 0.0
	for i, w := range weights {
		if w > 0 && !math.IsNaN(w) && !math.IsInf(w, 0) {
			norm[i] = w
			wSum += w
		}
	}
	if wSum <= 0 {
		for i := range norm {
			norm[i] = 1.0 / float64(len(norm))
		}
	} else {
		for i := range norm {
			norm[i] /= wSum
		}
	}

	// Determine odd-lot tail for sells (must be appended to the final non-zero slice).
	oddTail := 0
	coreVol := totalVol
	if side == brokerif.Sell {
		if spec.step == 100 {
			oddTail = totalVol % 100
			coreVol = totalVol - oddTail
		} else if totalVol < spec.minBuy {
			// STAR (<200) or BJ (<100) full odd-lot liquidation: must be single slice.
			out := make([]int, len(weights))
			out[0] = totalVol
			return out, nil
		}
	}

	out := make([]int, len(weights))
	if spec.step == 100 {
		// Main/ChiNext/ETF/CB: allocate in 100-share lots along the cumulative curve.
		totalLots := coreVol / 100
		if totalLots > 0 {
			allocLots := cumulativeRound(totalLots, norm)
			for i, l := range allocLots {
				out[i] = l * 100
			}
		}
		if oddTail > 0 {
			// Attach odd lot to the last active slice (or first slice if coreVol == 0).
			idx := 0
			for i := len(out) - 1; i >= 0; i-- {
				if out[i] > 0 {
					idx = i
					break
				}
			}
			out[idx] += oddTail
		}
		return out, nil
	}

	// STAR (min 200, step 1) and BJ (min 100, step 1):
	// Every active slice must be >= spec.minBuy (except final sell liquidation if needed).
	maxActive := totalVol / spec.minBuy
	if maxActive <= 0 {
		out[0] = totalVol
		return out, nil
	}
	if maxActive > len(weights) {
		maxActive = len(weights)
	}

	// Select maxActive buckets so every active bucket gets at least spec.minBuy.
	// Buckets are picked along the cumulative weight curve, not "largest weight,
	// earliest first": with equal TWAP weights the latter packs a 30-minute order
	// into its first few minutes.
	type bucket struct {
		idx int
		w   float64
	}
	active := make([]bucket, 0, maxActive)
	picked := make([]bool, len(norm))
	for i, n := range cumulativeRound(maxActive, norm) {
		if n > 0 {
			picked[i] = true
			active = append(active, bucket{idx: i, w: norm[i] + 1e-12})
		}
	}
	if len(active) < maxActive { // 高权重桶被选中多次时，用剩余最重的桶补足
		var rest []bucket
		for i, w := range norm {
			if !picked[i] {
				rest = append(rest, bucket{idx: i, w: w + 1e-12})
			}
		}
		sort.SliceStable(rest, func(i, j int) bool { return rest[i].w > rest[j].w })
		active = append(active, rest[:maxActive-len(active)]...)
	}
	activeWeights := make([]float64, len(active))
	aSum := 0.0
	for i, b := range active {
		activeWeights[i] = b.w
		aSum += b.w
	}
	for i := range activeWeights {
		if aSum > 0 {
			activeWeights[i] /= aSum
		} else {
			activeWeights[i] = 1.0 / float64(len(active))
		}
	}

	// Reserve minBuy per active slice, then distribute remainder proportionally.
	rem := totalVol - maxActive*spec.minBuy
	extra := largestRemainder(rem, activeWeights)
	for i, b := range active {
		out[b.idx] = spec.minBuy + extra[i]
	}
	return out, nil
}

// cumulativeRound allocates total integer units so that the running sum tracks the
// cumulative weight curve within half a unit at every bucket. Unlike the largest
// remainder method it spreads sparse orders over the whole window: 10 lots over 30
// equal minutes land every third minute instead of the first ten.
func cumulativeRound(total int, weights []float64) []int {
	out := make([]int, len(weights))
	if total <= 0 || len(weights) == 0 {
		return out
	}
	cum, used := 0.0, 0
	last := 0
	for i, w := range weights {
		if w > 0 {
			last = i
		}
		cum += w
		n := min(int(math.Floor(cum*float64(total)+0.5+1e-9)), total) - used
		if n > 0 {
			out[i] = n
			used += n
		}
	}
	out[last] += total - used
	return out
}

// largestRemainder distributes total integer units across weights using the
// deterministic Hamilton method (ties broken by earlier index).
func largestRemainder(total int, weights []float64) []int {
	out := make([]int, len(weights))
	if total <= 0 || len(weights) == 0 {
		return out
	}
	type remItem struct {
		idx  int
		frac float64
	}
	rems := make([]remItem, len(weights))
	used := 0
	for i, w := range weights {
		exact := float64(total) * w
		fl := int(math.Floor(exact))
		out[i] = fl
		used += fl
		rems[i] = remItem{idx: i, frac: exact - float64(fl)}
	}
	left := total - used
	sort.SliceStable(rems, func(i, j int) bool {
		if rems[i].frac != rems[j].frac {
			return rems[i].frac > rems[j].frac
		}
		return rems[i].idx < rems[j].idx
	})
	for i := 0; i < left && i < len(rems); i++ {
		out[rems[i].idx]++
	}
	return out
}

// splitByMaxOrder splits a single slice volume into chunks <= spec.maxOrder
// while preserving A-share lot legality.
func splitByMaxOrder(vol int, spec lotSpec) []int {
	if vol <= spec.maxOrder {
		return []int{vol}
	}
	chunk := spec.maxOrder
	if spec.step == 100 {
		chunk = chunk / 100 * 100
	}
	var parts []int
	rem := vol
	for rem > spec.maxOrder {
		// Ensure leaving remainder >= minBuy for STAR/BJ so final chunk stays legal.
		take := chunk
		if spec.step == 1 && rem-take > 0 && rem-take < spec.minBuy {
			take = rem - spec.minBuy
		}
		parts = append(parts, take)
		rem -= take
	}
	if rem > 0 {
		parts = append(parts, rem)
	}
	return parts
}

// resolveSlicePrice computes a cage-clamped limit price for a child slice,
// respecting parent.LimitPrice and optional aggression tick offset.
func resolveSlicePrice(parent ParentOrder, q Quote, aggressionTicks int) (CageResult, error) {
	bench := SelectCageBenchmark(parent.Side, q)
	if bench <= 0 || math.IsNaN(bench) || math.IsInf(bench, 0) {
		return CageResult{}, fmt.Errorf("%w: no quote price for %s", ErrMissingBenchmark, parent.Symbol)
	}
	rule, err := RuleForSymbol(parent.Symbol, q.TickSize)
	if err != nil {
		return CageResult{}, err
	}
	desired := bench
	if aggressionTicks != 0 {
		if parent.Side == brokerif.Buy {
			desired = bench + float64(aggressionTicks)*rule.TickSize
		} else {
			desired = bench - float64(aggressionTicks)*rule.TickSize
		}
	}
	if parent.LimitPrice > 0 {
		if parent.Side == brokerif.Buy && desired > parent.LimitPrice {
			desired = parent.LimitPrice
		} else if parent.Side == brokerif.Sell && desired < parent.LimitPrice {
			desired = parent.LimitPrice
		}
	}
	if desired <= 0 {
		desired = rule.TickSize
	}
	res, err := ClampPrice(parent.Symbol, parent.Side, desired, q)
	if err != nil {
		return CageResult{}, err
	}
	// Re-enforce parent limit price if cage clamped against it (never breach parent limit).
	if parent.LimitPrice > 0 {
		if parent.Side == brokerif.Buy && res.ClampedPrice > parent.LimitPrice {
			capped := RoundTick(parent.LimitPrice, rule.TickSize, RoundFloor)
			if capped < res.EffectiveMin {
				return CageResult{}, fmt.Errorf("%w: buy limit %.4f below effective min %.4f", ErrInvalidPrice, parent.LimitPrice, res.EffectiveMin)
			}
			res.ClampedPrice = capped
			res.Clamped = true
			res.Reason = "parent_limit_capped"
		} else if parent.Side == brokerif.Sell && res.ClampedPrice < parent.LimitPrice {
			floored := RoundTick(parent.LimitPrice, rule.TickSize, RoundCeil)
			if !math.IsInf(res.EffectiveMax, 1) && floored > res.EffectiveMax {
				return CageResult{}, fmt.Errorf("%w: sell limit %.4f above effective max %.4f", ErrInvalidPrice, parent.LimitPrice, res.EffectiveMax)
			}
			res.ClampedPrice = floored
			res.Clamped = true
			res.Reason = "parent_limit_floored"
		}
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// 1. TWAP Scheduler
// ---------------------------------------------------------------------------

// TWAPScheduler splits a parent order uniformly across continuous trading
// intervals between StartTime and EndTime (automatically skipping 11:30-13:00).
type TWAPScheduler struct {
	Interval        time.Duration
	AggressionTicks int
}

// NewTWAPScheduler returns a TWAPScheduler with sensible defaults (1m slices).
func NewTWAPScheduler(interval time.Duration, aggressionTicks int) *TWAPScheduler {
	if interval <= 0 {
		interval = time.Minute
	}
	return &TWAPScheduler{Interval: interval, AggressionTicks: aggressionTicks}
}

func (s *TWAPScheduler) Name() string { return "TWAP" }

// Plan produces evenly-weighted child slices across the trading window.
func (s *TWAPScheduler) Plan(parent ParentOrder, q Quote) ([]ChildOrder, error) {
	interval := s.Interval
	if interval <= 0 {
		interval = time.Minute
	}
	slots, err := TradingSlots(parent.StartTime, parent.EndTime, interval)
	if err != nil {
		return nil, err
	}
	weights := make([]float64, len(slots))
	for i := range weights {
		weights[i] = 1.0
	}
	return buildScheduledChildren("TWAP", parent, q, slots, weights, s.AggressionTicks)
}

// ---------------------------------------------------------------------------
// 2. A-share U-Shaped VWAP (UVWAP) Scheduler
// ---------------------------------------------------------------------------

// DefaultAShareUProfile returns a 240-minute normalized A-share intraday volume
// curve that weights the opening 30 minutes (09:30-10:00) and closing 30 minutes
// (14:30-15:00) substantially higher than midday hours.
func DefaultAShareUProfile() []float64 {
	raw := make([]float64, totalContinuousMins)
	for m := 0; m < totalContinuousMins; m++ {
		switch {
		case m < 15: // 09:30-09:45: opening surge
			raw[m] = 3.20
		case m < 30: // 09:45-10:00: opening continuation
			raw[m] = 2.00
		case m < 60: // 10:00-10:30: mid-morning decay
			raw[m] = 1.15
		case m < 120: // 10:30-11:30: late-morning trough
			raw[m] = 0.75
		case m < 180: // 13:00-14:00: post-lunch trough
			raw[m] = 0.70
		case m < 210: // 14:00-14:30: afternoon build
			raw[m] = 0.95
		case m < 225: // 14:30-14:45: pre-close ramp
			raw[m] = 1.45
		default: // 14:45-15:00: closing surge
			raw[m] = 2.20
		}
	}
	sum := 0.0
	for _, v := range raw {
		sum += v
	}
	for i := range raw {
		raw[i] /= sum
	}
	return raw
}

// UVWAPScheduler distributes order quantity along an A-share U-shaped volume
// profile weighting open 30m and close 30m heavily relative to midday.
type UVWAPScheduler struct {
	Interval        time.Duration
	Profile         []float64 // Optional 240-minute curve; defaults to DefaultAShareUProfile()
	AggressionTicks int
}

// NewUVWAPScheduler constructs an A-share U-VWAP scheduler.
func NewUVWAPScheduler(interval time.Duration, profile []float64, aggressionTicks int) *UVWAPScheduler {
	if interval <= 0 {
		interval = time.Minute
	}
	return &UVWAPScheduler{
		Interval:        interval,
		Profile:         profile,
		AggressionTicks: aggressionTicks,
	}
}

func (s *UVWAPScheduler) Name() string { return "UVWAP" }

// Plan produces U-curve weighted child orders across the trading window.
func (s *UVWAPScheduler) Plan(parent ParentOrder, q Quote) ([]ChildOrder, error) {
	interval := s.Interval
	if interval <= 0 {
		interval = time.Minute
	}
	profile := s.Profile
	if len(profile) == 0 {
		profile = DefaultAShareUProfile()
	} else if len(profile) != totalContinuousMins {
		return nil, fmt.Errorf("%w: UVWAP profile must have %d minute weights, got %d", ErrInvalidConfig, totalContinuousMins, len(profile))
	}

	slots, err := TradingSlots(parent.StartTime, parent.EndTime, interval)
	if err != nil {
		return nil, err
	}
	stepMins := int(math.Max(1, math.Round(interval.Minutes())))
	weights := make([]float64, len(slots))
	for i, ts := range slots {
		idx := continuousMinuteIndex(ts)
		if idx < 0 {
			continue
		}
		// Integrate profile weight across the slot duration without crossing lunch/close.
		w := 0.0
		endIdx := idx + stepMins
		if idx < 120 && endIdx > 120 {
			endIdx = 120
		}
		if endIdx > totalContinuousMins {
			endIdx = totalContinuousMins
		}
		for m := idx; m < endIdx; m++ {
			if profile[m] > 0 {
				w += profile[m]
			}
		}
		weights[i] = w
	}
	return buildScheduledChildren("UVWAP", parent, q, slots, weights, s.AggressionTicks)
}

func buildScheduledChildren(algo string, parent ParentOrder, q Quote, slots []time.Time, weights []float64, aggressionTicks int) ([]ChildOrder, error) {
	spec, err := lotSpecForSymbol(parent.Symbol)
	if err != nil {
		return nil, err
	}
	priceRes, err := resolveSlicePrice(parent, q, aggressionTicks)
	if err != nil {
		return nil, err
	}
	vols, err := distributeWeightedVolume(parent.Symbol, parent.Side, parent.TotalVolume, parent.AvailableVolume, weights)
	if err != nil {
		return nil, err
	}

	var out []ChildOrder
	sliceIdx := 0
	for i, v := range vols {
		if v <= 0 {
			continue
		}
		for _, chunk := range splitByMaxOrder(v, spec) {
			out = append(out, ChildOrder{
				SliceIndex:  sliceIdx,
				ScheduledAt: slots[i],
				Symbol:      parent.Symbol,
				Side:        parent.Side,
				Volume:      chunk,
				Price:       priceRes.ClampedPrice,
				PriceType:   brokerif.PriceLimit,
				Algo:        algo,
				Reason:      priceRes.Reason,
				CageClamped: priceRes.Clamped,
			})
			sliceIdx++
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 3. POV (Percentage of Volume) Scheduler — 3%–5% regulatory participation cap
// ---------------------------------------------------------------------------

// Regulatory default participation bounds aligned with 2025.07 A-share R14 cap (<= 5%).
const (
	DefaultPOVMin    = 0.03
	DefaultPOVTarget = 0.04
	DefaultPOVMax    = 0.05
	HardPOVMaxCap    = 0.05
)

// POVScheduler slices volume dynamically in proportion to observed market
// volume while strictly capping participation within [MinParticipation, MaxParticipation].
type POVScheduler struct {
	MinParticipation    float64
	TargetParticipation float64
	MaxParticipation    float64
	AggressionTicks     int
}

// NewPOVScheduler constructs a POV scheduler constrained to the 3%–5% A-share
// market participation compliance envelope.
func NewPOVScheduler(target, minCap, maxCap float64, aggressionTicks int) (*POVScheduler, error) {
	if math.IsNaN(target) || math.IsInf(target, 0) || target < 0 ||
		math.IsNaN(minCap) || math.IsInf(minCap, 0) || minCap < 0 ||
		math.IsNaN(maxCap) || math.IsInf(maxCap, 0) || maxCap < 0 {
		return nil, fmt.Errorf("%w: non-finite or negative participation parameter", ErrInvalidConfig)
	}
	if minCap == 0 {
		minCap = DefaultPOVMin
	}
	if maxCap == 0 {
		maxCap = DefaultPOVMax
	}
	if target == 0 {
		target = DefaultPOVTarget
	}
	if maxCap > HardPOVMaxCap+1e-12 {
		return nil, fmt.Errorf("%w: max participation %.4f exceeds regulatory hard cap %.4f", ErrInvalidConfig, maxCap, HardPOVMaxCap)
	}
	if minCap > maxCap {
		return nil, fmt.Errorf("%w: min participation %.4f > max participation %.4f", ErrInvalidConfig, minCap, maxCap)
	}
	if target < minCap {
		target = minCap
	}
	if target > maxCap {
		target = maxCap
	}
	return &POVScheduler{
		MinParticipation:    minCap,
		TargetParticipation: target,
		MaxParticipation:    maxCap,
		AggressionTicks:     aggressionTicks,
	}, nil
}

func (s *POVScheduler) Name() string { return "POV" }

// EffectiveRate blends TargetParticipation with parent Urgency within [Min, Max].
func (s *POVScheduler) EffectiveRate(urgency float64) float64 {
	if math.IsNaN(urgency) || math.IsInf(urgency, 0) || urgency <= 0 {
		return s.TargetParticipation
	}
	if urgency > 1 {
		urgency = 1
	}
	rate := s.MinParticipation + urgency*(s.MaxParticipation-s.MinParticipation)
	if rate > s.MaxParticipation {
		rate = s.MaxParticipation
	}
	if rate < s.MinParticipation {
		rate = s.MinParticipation
	}
	return rate
}

// NextSlice computes the next POV child order from the observed market interval
// volume. Returns (nil, skipReason, nil) when no order should be sent for this
// interval (e.g. zero market volume or capped volume below minimum lot).
func (s *POVScheduler) NextSlice(parent ParentOrder, remaining int, marketIntervalVol int64, q Quote, sliceIdx int) (*ChildOrder, string, error) {
	if parent.Side != brokerif.Buy && parent.Side != brokerif.Sell {
		return nil, "", fmt.Errorf("%w: unsupported side %q", ErrInvalidConfig, parent.Side)
	}
	if remaining <= 0 {
		return nil, "completed", nil
	}
	if marketIntervalVol <= 0 {
		return nil, "no_market_volume", nil
	}
	spec, err := lotSpecForSymbol(parent.Symbol)
	if err != nil {
		return nil, "", err
	}
	rate := s.EffectiveRate(parent.Urgency)
	if rate > HardPOVMaxCap {
		rate = HardPOVMaxCap
	}

	rawTarget := int(math.Floor(float64(marketIntervalVol) * rate))
	hardCap := int(math.Floor(float64(marketIntervalVol) * s.MaxParticipation))
	vol := rawTarget
	if vol > hardCap {
		vol = hardCap
	}
	if vol > remaining {
		vol = remaining
	}
	if vol > spec.maxOrder {
		vol = spec.maxOrder
	}

	// Enforce lot legality without EVER exceeding hardCap.
	if parent.Side == brokerif.Buy {
		vol, err = ashare.RoundBuy(parent.Symbol, vol)
		if err != nil {
			return nil, "", err
		}
		if vol <= 0 {
			return nil, "below_min_lot", nil
		}
	} else {
		// Derive current remaining sellable shares even when the caller keeps
		// ParentOrder immutable across slices and only decrements remaining.
		avail := parent.AvailableVolume
		if avail <= 0 {
			avail = remaining
		} else if parent.TotalVolume > remaining && avail > remaining {
			sold := parent.TotalVolume - remaining
			if avail-sold >= remaining {
				avail -= sold
			} else {
				avail = remaining
			}
		}
		if vol > avail {
			vol = avail
		}
		// Keep sell legal on remaining available shares without crossing hardCap.
		if spec.step == 100 {
			if vol != avail {
				vol = vol / 100 * 100
			}
			if vol <= 0 {
				return nil, "below_min_lot", nil
			}
		} else {
			if vol < spec.minBuy && vol != avail {
				return nil, "below_min_lot", nil
			}
		}
		ok, err := ashare.CanSell(parent.Symbol, avail, vol)
		if err != nil {
			return nil, "", err
		}
		if !ok {
			return nil, "illegal_sell_lot", nil
		}
	}

	priceRes, err := resolveSlicePrice(parent, q, s.AggressionTicks)
	if err != nil {
		return nil, "", err
	}

	at := q.At
	if at.IsZero() {
		at = parent.StartTime
	}
	return &ChildOrder{
		SliceIndex:  sliceIdx,
		ScheduledAt: at,
		Symbol:      parent.Symbol,
		Side:        parent.Side,
		Volume:      vol,
		Price:       priceRes.ClampedPrice,
		PriceType:   brokerif.PriceLimit,
		Algo:        "POV",
		Reason:      priceRes.Reason,
		CageClamped: priceRes.Clamped,
	}, "", nil
}

// ---------------------------------------------------------------------------
// 4. CallAuctionRouter (09:20-09:25 & 14:57-15:00 offset pricing)
// ---------------------------------------------------------------------------

// CallAuctionPhase identifies an A-share call auction window.
type CallAuctionPhase string

const (
	CallAuctionNone    CallAuctionPhase = "none"
	CallAuctionMorning CallAuctionPhase = "morning_0920_0925"
	CallAuctionClosing CallAuctionPhase = "closing_1457_1500"
)

// CallAuctionPhaseAt classifies whether t (in Shanghai time) falls inside the
// non-cancellable morning auction [09:20, 09:25) or closing auction [14:57, 15:00).
func CallAuctionPhaseAt(t time.Time) CallAuctionPhase {
	sh := t.In(tradecal.Shanghai())
	sec := sh.Hour()*3600 + sh.Minute()*60 + sh.Second()
	switch {
	case sec >= 9*3600+20*60 && sec < 9*3600+25*60:
		return CallAuctionMorning
	case sec >= 14*3600+57*60 && sec < 15*3600:
		return CallAuctionClosing
	default:
		return CallAuctionNone
	}
}

// isAnyCallAuction reports whether t (Shanghai time) is inside any A-share
// call auction window ([09:15, 09:25) or [14:57, 15:00)), during which
// exchanges reject best5_cancel market orders.
func isAnyCallAuction(t time.Time) bool {
	sh := t.In(tradecal.Shanghai())
	sec := sh.Hour()*3600 + sh.Minute()*60 + sh.Second()
	return (sec >= 9*3600+15*60 && sec < 9*3600+25*60) ||
		(sec >= 14*3600+57*60 && sec < 15*3600)
}

// CallAuctionRouter routes orders during A-share call auctions (09:20-09:25
// and 14:57-15:00) using configurable tick or bps aggression offsets bounded by
// daily [LimitDown, LimitUp] limits (continuous-auction 2% cage does not apply
// during call auction).
type CallAuctionRouter struct {
	OffsetTicks int     // Positive = more aggressive (+ticks for buy, -ticks for sell)
	OffsetBps   float64 // Optional bps offset; if > 0 and OffsetTicks == 0, uses bps
}

// NewCallAuctionRouter creates a call-auction order router.
func NewCallAuctionRouter(offsetTicks int, offsetBps float64) *CallAuctionRouter {
	return &CallAuctionRouter{OffsetTicks: offsetTicks, OffsetBps: offsetBps}
}

func (r *CallAuctionRouter) Name() string { return "CallAuctionRouter" }

// Route produces exchange-legal limit child orders for the active call auction
// window at timestamp at.
func (r *CallAuctionRouter) Route(parent ParentOrder, q Quote, at time.Time) ([]ChildOrder, error) {
	if parent.Side != brokerif.Buy && parent.Side != brokerif.Sell {
		return nil, fmt.Errorf("%w: unsupported side %q", ErrInvalidConfig, parent.Side)
	}
	if math.IsNaN(r.OffsetBps) || math.IsInf(r.OffsetBps, 0) {
		return nil, fmt.Errorf("%w: non-finite offset_bps %v", ErrInvalidConfig, r.OffsetBps)
	}
	if math.IsNaN(parent.LimitPrice) || math.IsInf(parent.LimitPrice, 0) || parent.LimitPrice < 0 {
		return nil, fmt.Errorf("%w: invalid limit_price %v", ErrInvalidPrice, parent.LimitPrice)
	}
	phase := CallAuctionPhaseAt(at)
	if phase == CallAuctionNone {
		return nil, fmt.Errorf("%w: %s is outside call auction windows (09:20-09:25, 14:57-15:00)", ErrInvalidWindow, at.In(tradecal.Shanghai()).Format("15:04:05"))
	}
	rule, err := RuleForSymbol(parent.Symbol, q.TickSize)
	if err != nil {
		return nil, err
	}
	spec, err := lotSpecForSymbol(parent.Symbol)
	if err != nil {
		return nil, err
	}

	// Reference price: indicative match / last -> opposing quote -> prev close.
	ref := 0.0
	if isFinitePos(q.Last) {
		ref = q.Last
	} else {
		ref = SelectCageBenchmark(parent.Side, q)
	}
	if !isFinitePos(ref) {
		return nil, fmt.Errorf("%w: no auction reference price for %s", ErrMissingBenchmark, parent.Symbol)
	}

	delta := float64(r.OffsetTicks) * rule.TickSize
	if r.OffsetTicks == 0 && r.OffsetBps != 0 {
		delta = ref * (r.OffsetBps / 10000.0)
	}

	var rawPrice float64
	if parent.Side == brokerif.Buy {
		rawPrice = ref + delta
		rawPrice = RoundTick(rawPrice, rule.TickSize, RoundFloor)
	} else {
		rawPrice = ref - delta
		rawPrice = RoundTick(rawPrice, rule.TickSize, RoundCeil)
	}

	// Respect parent limit price.
	if parent.LimitPrice > 0 {
		if parent.Side == brokerif.Buy && rawPrice > parent.LimitPrice {
			rawPrice = RoundTick(parent.LimitPrice, rule.TickSize, RoundFloor)
		} else if parent.Side == brokerif.Sell && rawPrice < parent.LimitPrice {
			rawPrice = RoundTick(parent.LimitPrice, rule.TickSize, RoundCeil)
		}
	}

	// Clamp to exchange daily [LimitDown, LimitUp].
	clamped := false
	reason := string(phase)
	if isFinitePos(q.LimitUp) {
		up := RoundTick(q.LimitUp, rule.TickSize, RoundFloor)
		if rawPrice > up {
			rawPrice = up
			clamped = true
			reason = string(phase) + "_limit_up_clamped"
		}
	}
	if isFinitePos(q.LimitDown) {
		down := RoundTick(q.LimitDown, rule.TickSize, RoundCeil)
		if rawPrice < down {
			rawPrice = down
			clamped = true
			reason = string(phase) + "_limit_down_clamped"
		}
	}
	if rawPrice < rule.TickSize {
		rawPrice = rule.TickSize
	}

	// Fail closed if exchange daily-limit clamping breached parent.LimitPrice.
	if parent.LimitPrice > 0 {
		if parent.Side == brokerif.Buy && rawPrice > parent.LimitPrice+1e-9 {
			return nil, fmt.Errorf("%w: buy limit %.4f below exchange minimum %.4f", ErrInvalidPrice, parent.LimitPrice, rawPrice)
		}
		if parent.Side == brokerif.Sell && rawPrice < parent.LimitPrice-1e-9 {
			return nil, fmt.Errorf("%w: sell limit %.4f above exchange maximum %.4f", ErrInvalidPrice, parent.LimitPrice, rawPrice)
		}
	}

	vols, err := distributeWeightedVolume(parent.Symbol, parent.Side, parent.TotalVolume, parent.AvailableVolume, []float64{1.0})
	if err != nil {
		return nil, err
	}

	var out []ChildOrder
	sliceIdx := 0
	for _, chunk := range splitByMaxOrder(vols[0], spec) {
		out = append(out, ChildOrder{
			SliceIndex:  sliceIdx,
			ScheduledAt: at,
			Symbol:      parent.Symbol,
			Side:        parent.Side,
			Volume:      chunk,
			Price:       rawPrice,
			PriceType:   brokerif.PriceLimit, // Call auction only accepts limit orders
			Algo:        "CallAuctionRouter",
			Reason:      reason,
			CageClamped: clamped,
		})
		sliceIdx++
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 5. ProtectiveExit (best5_cancel inside dynamic price cage)
// ---------------------------------------------------------------------------

// ProtectiveExit constructs urgent sell orders for stop-loss, limit-break exit,
// or R17 crisis deleveraging. During continuous auction on SH/SZ/STAR/ChiNext
// it emits brokerif.PriceBest5Cancel priced at the dynamic sell cage floor so
// top-5 bids are swept immediately without causing exchange price-cage rejects.
type ProtectiveExit struct{}

// NewProtectiveExit constructs a ProtectiveExit router.
func NewProtectiveExit() *ProtectiveExit { return &ProtectiveExit{} }

func (p *ProtectiveExit) Name() string { return "ProtectiveExit" }

// PlanExit generates protective liquidation child orders for availableQty shares.
func (p *ProtectiveExit) PlanExit(rawSymbol string, availableQty int, q Quote, at time.Time) ([]ChildOrder, error) {
	if availableQty <= 0 {
		return nil, fmt.Errorf("%w: availableQty must be > 0", ErrInvalidVolume)
	}
	spec, err := lotSpecForSymbol(rawSymbol)
	if err != nil {
		return nil, err
	}
	rule, err := RuleForSymbol(rawSymbol, q.TickSize)
	if err != nil {
		return nil, err
	}

	// During call auction windows (09:15-09:25 and 14:57-15:00), best5_cancel
	// is rejected by exchanges; fall back to an aggressive limit sell at
	// LimitDown (or -2% ref).
	if isAnyCallAuction(at) {
		ref := 0.0
		if isFinitePos(q.Last) {
			ref = q.Last
		} else {
			ref = SelectCageBenchmark(brokerif.Sell, q)
		}
		if !isFinitePos(ref) {
			return nil, fmt.Errorf("%w: no reference price for %s", ErrMissingBenchmark, rawSymbol)
		}
		price := RoundTick(ref*0.98, rule.TickSize, RoundCeil)
		if isFinitePos(q.LimitDown) {
			price = RoundTick(q.LimitDown, rule.TickSize, RoundCeil)
		}
		if price < rule.TickSize {
			price = rule.TickSize
		}
		var out []ChildOrder
		for i, chunk := range splitByMaxOrder(availableQty, spec) {
			out = append(out, ChildOrder{
				SliceIndex:  i,
				ScheduledAt: at,
				Symbol:      rawSymbol,
				Side:        brokerif.Sell,
				Volume:      chunk,
				Price:       price,
				PriceType:   brokerif.PriceLimit,
				Algo:        "ProtectiveExit",
				Reason:      "protective_exit_auction_limit",
				CageClamped: true,
			})
		}
		return out, nil
	}

	// Continuous auction: target the floor (LimitDown or minimal tick) and let
	// ClampPrice anchor it strictly onto the legal sell cage floor inside [effMin, effMax].
	desiredFloor := rule.TickSize
	if q.LimitDown > 0 {
		desiredFloor = q.LimitDown
	}
	cageRes, err := ClampPrice(rawSymbol, brokerif.Sell, desiredFloor, q)
	if err != nil {
		return nil, err
	}

	priceType := brokerif.PriceBest5Cancel
	reason := "protective_exit_best5_cancel_in_cage"
	if rule.Board == BoardBJ {
		// BJ exchange continuous auction uses limit orders inside its ±5% cage.
		priceType = brokerif.PriceLimit
		reason = "protective_exit_bj_limit_in_cage"
	}

	var out []ChildOrder
	for i, chunk := range splitByMaxOrder(availableQty, spec) {
		out = append(out, ChildOrder{
			SliceIndex:  i,
			ScheduledAt: at,
			Symbol:      rawSymbol,
			Side:        brokerif.Sell,
			Volume:      chunk,
			Price:       cageRes.ClampedPrice,
			PriceType:   priceType,
			Algo:        "ProtectiveExit",
			Reason:      reason,
			CageClamped: true,
		})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 6. Iceberg Scheduler (display_qty + reserve auto-replenishment on fill/cancel)
// ---------------------------------------------------------------------------

// IcebergState holds the mutable execution state of an Iceberg parent order.
type IcebergState struct {
	Parent            ParentOrder `json:"parent"`
	DisplayQty        int         `json:"display_qty"`
	TotalVolume       int         `json:"total_volume"`
	FilledQty         int         `json:"filled_qty"`
	RemainingQty      int         `json:"remaining_qty"`
	ReserveQty        int         `json:"reserve_qty"`
	ActiveChildQty    int         `json:"active_child_qty"`
	ActiveChildFilled int         `json:"active_child_filled"`
	ReplenishCount    int         `json:"replenish_count"`
	SliceIndex        int         `json:"slice_index"`
	Completed         bool        `json:"completed"`
}

// IcebergScheduler hides institutional order size by exposing only DisplayQty
// at a time and replenishing from reserve whenever the active visible child
// fills or is cancelled.
type IcebergScheduler struct {
	DisplayQty      int
	AggressionTicks int
	MaxReplenishes  int // 0 = unlimited until parent fully filled
}

// NewIcebergScheduler creates an IcebergScheduler with visible tip size displayQty.
func NewIcebergScheduler(displayQty, aggressionTicks int) (*IcebergScheduler, error) {
	if displayQty <= 0 {
		return nil, fmt.Errorf("%w: iceberg display_qty must be > 0", ErrInvalidConfig)
	}
	return &IcebergScheduler{
		DisplayQty:      displayQty,
		AggressionTicks: aggressionTicks,
	}, nil
}

func (s *IcebergScheduler) Name() string { return "ICEBERG" }

// Init validates parent volume/lot legality and initializes an IcebergState.
func (s *IcebergScheduler) Init(parent ParentOrder) (*IcebergState, error) {
	if parent.Side != brokerif.Buy && parent.Side != brokerif.Sell {
		return nil, fmt.Errorf("%w: unsupported side %q", ErrInvalidConfig, parent.Side)
	}
	if parent.TotalVolume <= 0 {
		return nil, fmt.Errorf("%w: total_volume must be > 0", ErrInvalidVolume)
	}
	spec, err := lotSpecForSymbol(parent.Symbol)
	if err != nil {
		return nil, err
	}

	totalVol := parent.TotalVolume
	if parent.Side == brokerif.Buy {
		rounded, err := ashare.RoundBuy(parent.Symbol, totalVol)
		if err != nil {
			return nil, err
		}
		if rounded <= 0 {
			return nil, fmt.Errorf("%w: buy volume %d below minimum lot %d", ErrInvalidVolume, totalVol, spec.minBuy)
		}
		totalVol = rounded
	} else {
		avail := parent.AvailableVolume
		if avail <= 0 {
			avail = totalVol
		}
		if totalVol > avail {
			totalVol = avail
		}
		ok, err := ashare.CanSell(parent.Symbol, avail, totalVol)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("%w: sell volume %d illegal for available %d on %s", ErrInvalidVolume, totalVol, avail, parent.Symbol)
		}
		parent.AvailableVolume = avail
	}

	disp := s.DisplayQty
	if disp <= 0 {
		return nil, fmt.Errorf("%w: display_qty must be > 0", ErrInvalidConfig)
	}
	if disp > spec.maxOrder {
		disp = spec.maxOrder
	}
	if parent.Side == brokerif.Buy {
		if d, err := ashare.RoundBuy(parent.Symbol, disp); err == nil && d > 0 {
			disp = d
		} else {
			disp = spec.minBuy
		}
	} else if spec.step == 100 {
		if disp >= 100 {
			disp = disp / 100 * 100
		} else if totalVol >= 100 {
			disp = 100
		}
	} else if disp < spec.minBuy && totalVol >= spec.minBuy {
		disp = spec.minBuy
	}
	if disp > totalVol {
		disp = totalVol
	}

	parent.TotalVolume = totalVol
	return &IcebergState{
		Parent:       parent,
		DisplayQty:   disp,
		TotalVolume:  totalVol,
		RemainingQty: totalVol,
		ReserveQty:   totalVol,
	}, nil
}

// NextSlice emits the next visible Iceberg tip when no active child is working.
// Returns (nil, reason, nil) when waiting for the current tip to complete.
func (s *IcebergScheduler) NextSlice(st *IcebergState, q Quote, now time.Time) (*ChildOrder, string, error) {
	if st == nil {
		return nil, "", fmt.Errorf("%w: nil iceberg state", ErrInvalidConfig)
	}
	if st.RemainingQty <= 0 || st.Completed {
		st.Completed = true
		return nil, "completed", nil
	}
	if st.ActiveChildQty > 0 {
		return nil, "child_active", nil
	}
	if s.MaxReplenishes > 0 && st.ReplenishCount >= s.MaxReplenishes {
		return nil, "max_replenishes_reached", nil
	}
	spec, err := lotSpecForSymbol(st.Parent.Symbol)
	if err != nil {
		return nil, "", err
	}

	vol := st.DisplayQty
	if vol > st.RemainingQty {
		vol = st.RemainingQty
	}
	if vol > spec.maxOrder {
		vol = spec.maxOrder
	}

	if st.Parent.Side == brokerif.Buy {
		// Ensure leaving remainder >= minBuy for STAR/BJ so final buy tip stays legal.
		if spec.step == 1 && st.RemainingQty-vol > 0 && st.RemainingQty-vol < spec.minBuy {
			if st.RemainingQty <= spec.maxOrder {
				vol = st.RemainingQty
			} else {
				vol = st.RemainingQty - spec.minBuy
			}
		}
		vol, err = ashare.RoundBuy(st.Parent.Symbol, vol)
		if err != nil {
			return nil, "", err
		}
		if vol <= 0 {
			return nil, "below_min_lot", nil
		}
	} else {
		// Compute remaining sellable shares after prior fills.
		avail := st.Parent.AvailableVolume - st.FilledQty
		if avail < st.RemainingQty {
			avail = st.RemainingQty
		}
		if spec.step == 100 {
			// If remaining is strictly smaller than 100 or this is the final slice, sweep all remaining (including odd-lot tail).
			if vol < st.RemainingQty {
				vol = vol / 100 * 100
				if vol <= 0 {
					vol = st.RemainingQty
				}
			}
		} else {
			if vol < spec.minBuy && st.RemainingQty >= spec.minBuy {
				vol = spec.minBuy
			}
			if st.RemainingQty-vol > 0 && st.RemainingQty-vol < spec.minBuy {
				// Avoid stranding an unsellable sub-minBuy tail on STAR/BJ unless it's the entire remaining position.
				if st.RemainingQty <= spec.maxOrder {
					vol = st.RemainingQty
				} else {
					vol = st.RemainingQty - spec.minBuy
				}
			}
		}
		ok, err := ashare.CanSell(st.Parent.Symbol, avail, vol)
		if err != nil {
			return nil, "", err
		}
		if !ok {
			return nil, "illegal_sell_lot", nil
		}
	}

	priceRes, err := resolveSlicePrice(st.Parent, q, s.AggressionTicks)
	if err != nil {
		return nil, "", err
	}
	at := now
	if at.IsZero() {
		at = q.At
	}
	if at.IsZero() {
		at = st.Parent.StartTime
	}

	child := &ChildOrder{
		SliceIndex:  st.SliceIndex,
		ScheduledAt: at,
		Symbol:      st.Parent.Symbol,
		Side:        st.Parent.Side,
		Volume:      vol,
		Price:       priceRes.ClampedPrice,
		PriceType:   brokerif.PriceLimit,
		Algo:        "ICEBERG",
		Reason:      priceRes.Reason,
		CageClamped: priceRes.Clamped,
	}
	st.SliceIndex++
	st.ActiveChildQty = vol
	st.ActiveChildFilled = 0
	st.ReserveQty = st.RemainingQty - vol
	if st.ReserveQty < 0 {
		st.ReserveQty = 0
	}
	return child, "", nil
}

// OnChildFill records an incremental fill on the active Iceberg child order.
// When the active tip is fully filled, it clears ActiveChildQty and marks the
// state ready for automatic reserve replenishment on the next NextSlice call.
func (s *IcebergScheduler) OnChildFill(st *IcebergState, filledDelta int) {
	if st == nil || filledDelta <= 0 {
		return
	}
	if filledDelta > st.RemainingQty {
		filledDelta = st.RemainingQty
	}
	st.FilledQty += filledDelta
	st.RemainingQty -= filledDelta
	st.ActiveChildFilled += filledDelta
	if filledDelta >= st.ActiveChildQty {
		st.ActiveChildQty = 0
		st.ActiveChildFilled = 0
		if st.RemainingQty > 0 {
			st.ReplenishCount++
		}
	} else {
		st.ActiveChildQty -= filledDelta
	}
	if st.RemainingQty <= 0 {
		st.RemainingQty = 0
		st.ReserveQty = 0
		st.ActiveChildQty = 0
		st.Completed = true
	} else {
		st.ReserveQty = st.RemainingQty - st.ActiveChildQty
		if st.ReserveQty < 0 {
			st.ReserveQty = 0
		}
	}
}

// OnChildCancel releases the unfilled portion of the active Iceberg tip back
// into reserve so NextSlice immediately replenishes at the latest price.
func (s *IcebergScheduler) OnChildCancel(st *IcebergState) {
	if st == nil || st.ActiveChildQty <= 0 {
		return
	}
	st.ActiveChildQty = 0
	st.ActiveChildFilled = 0
	st.ReserveQty = st.RemainingQty
	if st.RemainingQty > 0 {
		st.ReplenishCount++
	}
}

// Plan returns a dry-run preview of sequential Iceberg slices assuming each
// visible tip fills completely before the next replenishes.
func (s *IcebergScheduler) Plan(parent ParentOrder, q Quote) ([]ChildOrder, error) {
	st, err := s.Init(parent)
	if err != nil {
		return nil, err
	}
	var out []ChildOrder
	at := parent.StartTime
	if at.IsZero() {
		at = q.At
	}
	for !st.Completed {
		child, skip, err := s.NextSlice(st, q, at)
		if err != nil {
			return nil, err
		}
		if child == nil {
			if skip == "completed" || skip == "max_replenishes_reached" || skip == "below_min_lot" {
				break
			}
			break
		}
		out = append(out, *child)
		s.OnChildFill(st, child.Volume)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 7. Limit-Sweep Scheduler (cross-spread sweep inside ±2% cage + residual rest/reprice)
// ---------------------------------------------------------------------------

// LimitSweepPhase represents the state machine phase of a LimitSweepScheduler.
type LimitSweepPhase string

const (
	SweepPhaseInit      LimitSweepPhase = "init"
	SweepPhaseSweeping  LimitSweepPhase = "sweeping"
	SweepPhaseResting   LimitSweepPhase = "resting"
	SweepPhaseRepricing LimitSweepPhase = "repricing"
	SweepPhaseDone      LimitSweepPhase = "done"
)

// LimitSweepState tracks a Limit-Sweep parent order across sweep and residual
// resting/repricing cycles.
type LimitSweepState struct {
	Parent           ParentOrder     `json:"parent"`
	Phase            LimitSweepPhase `json:"phase"`
	TotalVolume      int             `json:"total_volume"`
	FilledQty        int             `json:"filled_qty"`
	RemainingQty     int             `json:"remaining_qty"`
	ActiveChildQty   int             `json:"active_child_qty"`
	ActiveChildPrice float64         `json:"active_child_price"`
	ActivePlacedAt   time.Time       `json:"active_placed_at"`
	RepriceCount     int             `json:"reprice_count"`
	SliceIndex       int             `json:"slice_index"`
}

// LimitSweepAction is the next action emitted by LimitSweepScheduler.NextAction.
type LimitSweepAction struct {
	Kind   string      `json:"kind"` // "submit", "cancel_and_reprice", "wait", "done"
	Child  *ChildOrder `json:"child,omitempty"`
	Reason string      `json:"reason,omitempty"`
}

// LimitSweepScheduler performs an aggressive cross-spread sweep inside the
// A-share ±2% dynamic price cage (using PriceBest5Cancel or PriceOpponent
// during continuous auction, falling back to PriceLimit on BJ or call auction),
// then rests any unfilled residual as a cage-clamped limit order and reprices
// up to MaxReprices times when the market moves away.
type LimitSweepScheduler struct {
	SweepPriceType  brokerif.PriceType // PriceBest5Cancel (default) or PriceOpponent
	AggressionTicks int                // Tick offset for sweep/reprice limit price (default 2)
	MaxReprices     int                // Max residual reprice cycles (default 3)
	RepriceInterval time.Duration      // Cooldown before repricing resting residual (default 15s)
}

// NewLimitSweepScheduler constructs a LimitSweepScheduler with safe defaults.
func NewLimitSweepScheduler(sweepType brokerif.PriceType, aggressionTicks, maxReprices int, repriceInterval time.Duration) (*LimitSweepScheduler, error) {
	if sweepType == "" {
		sweepType = brokerif.PriceBest5Cancel
	}
	if sweepType != brokerif.PriceBest5Cancel && sweepType != brokerif.PriceOpponent && sweepType != brokerif.PriceLimit {
		return nil, fmt.Errorf("%w: unsupported limit-sweep price_type %q", ErrInvalidConfig, sweepType)
	}
	if maxReprices < 0 {
		return nil, fmt.Errorf("%w: max_reprices must be >= 0", ErrInvalidConfig)
	}
	if repriceInterval <= 0 {
		repriceInterval = 15 * time.Second
	}
	return &LimitSweepScheduler{
		SweepPriceType:  sweepType,
		AggressionTicks: aggressionTicks,
		MaxReprices:     maxReprices,
		RepriceInterval: repriceInterval,
	}, nil
}

func (s *LimitSweepScheduler) Name() string { return "LIMIT_SWEEP" }

// Init validates the parent order and initializes LimitSweepState.
func (s *LimitSweepScheduler) Init(parent ParentOrder) (*LimitSweepState, error) {
	if parent.Side != brokerif.Buy && parent.Side != brokerif.Sell {
		return nil, fmt.Errorf("%w: unsupported side %q", ErrInvalidConfig, parent.Side)
	}
	if parent.TotalVolume <= 0 {
		return nil, fmt.Errorf("%w: total_volume must be > 0", ErrInvalidVolume)
	}
	spec, err := lotSpecForSymbol(parent.Symbol)
	if err != nil {
		return nil, err
	}
	totalVol := parent.TotalVolume
	if parent.Side == brokerif.Buy {
		rounded, err := ashare.RoundBuy(parent.Symbol, totalVol)
		if err != nil {
			return nil, err
		}
		if rounded <= 0 {
			return nil, fmt.Errorf("%w: buy volume %d below minimum lot %d", ErrInvalidVolume, totalVol, spec.minBuy)
		}
		totalVol = rounded
	} else {
		avail := parent.AvailableVolume
		if avail <= 0 {
			avail = totalVol
		}
		if totalVol > avail {
			totalVol = avail
		}
		ok, err := ashare.CanSell(parent.Symbol, avail, totalVol)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("%w: sell volume %d illegal for available %d on %s", ErrInvalidVolume, totalVol, avail, parent.Symbol)
		}
		parent.AvailableVolume = avail
	}
	parent.TotalVolume = totalVol
	return &LimitSweepState{
		Parent:       parent,
		Phase:        SweepPhaseInit,
		TotalVolume:  totalVol,
		RemainingQty: totalVol,
	}, nil
}

// resolveSweepPrice computes an aggressive cross-spread price bounded strictly
// by ems.ClampPrice (±2% cage / ±5% BJ), daily [LimitDown, LimitUp], and parent.LimitPrice.
func (s *LimitSweepScheduler) resolveSweepPrice(parent ParentOrder, q Quote, aggressive bool) (CageResult, error) {
	rule, err := RuleForSymbol(parent.Symbol, q.TickSize)
	if err != nil {
		return CageResult{}, err
	}
	ticks := s.AggressionTicks
	if aggressive && ticks == 0 {
		// Sweep wave crosses to the cage boundary (or parent limit) by default.
		bench := SelectCageBenchmark(parent.Side, q)
		if !isFinitePos(bench) {
			return CageResult{}, fmt.Errorf("%w: no benchmark price for %s", ErrMissingBenchmark, parent.Symbol)
		}
		bound, _, err := CageBound(parent.Symbol, parent.Side, bench, q.TickSize)
		if err != nil {
			return CageResult{}, err
		}
		desired := bound
		if parent.LimitPrice > 0 {
			if parent.Side == brokerif.Buy && desired > parent.LimitPrice {
				desired = parent.LimitPrice
			} else if parent.Side == brokerif.Sell && desired < parent.LimitPrice {
				desired = parent.LimitPrice
			}
		}
		res, err := ClampPrice(parent.Symbol, parent.Side, desired, q)
		if err != nil {
			return CageResult{}, err
		}
		if parent.LimitPrice > 0 {
			if parent.Side == brokerif.Buy && res.ClampedPrice > parent.LimitPrice+1e-9 {
				capped := RoundTick(parent.LimitPrice, rule.TickSize, RoundFloor)
				if capped < res.EffectiveMin {
					return CageResult{}, fmt.Errorf("%w: buy limit %.4f below effective min %.4f", ErrInvalidPrice, parent.LimitPrice, res.EffectiveMin)
				}
				res.ClampedPrice = capped
				res.Clamped = true
				res.Reason = "parent_limit_capped"
			} else if parent.Side == brokerif.Sell && res.ClampedPrice < parent.LimitPrice-1e-9 {
				floored := RoundTick(parent.LimitPrice, rule.TickSize, RoundCeil)
				if !math.IsInf(res.EffectiveMax, 1) && floored > res.EffectiveMax {
					return CageResult{}, fmt.Errorf("%w: sell limit %.4f above effective max %.4f", ErrInvalidPrice, parent.LimitPrice, res.EffectiveMax)
				}
				res.ClampedPrice = floored
				res.Clamped = true
				res.Reason = "parent_limit_floored"
			}
		}
		return res, nil
	}
	return resolveSlicePrice(parent, q, ticks)
}

// NextAction advances the Limit-Sweep state machine for the current quote and clock.
func (s *LimitSweepScheduler) NextAction(st *LimitSweepState, q Quote, now time.Time) (LimitSweepAction, error) {
	if st == nil {
		return LimitSweepAction{}, fmt.Errorf("%w: nil limit-sweep state", ErrInvalidConfig)
	}
	if st.RemainingQty <= 0 || st.Phase == SweepPhaseDone {
		st.Phase = SweepPhaseDone
		return LimitSweepAction{Kind: "done", Reason: "completed"}, nil
	}
	at := now
	if at.IsZero() {
		at = q.At
	}
	if at.IsZero() {
		at = st.Parent.StartTime
	}

	rule, err := RuleForSymbol(st.Parent.Symbol, q.TickSize)
	if err != nil {
		return LimitSweepAction{}, err
	}
	spec, err := lotSpecForSymbol(st.Parent.Symbol)
	if err != nil {
		return LimitSweepAction{}, err
	}

	// If a resting limit order is active, check whether it should be cancelled and repriced.
	if st.ActiveChildQty > 0 {
		if st.Phase == SweepPhaseResting && st.RepriceCount < s.MaxReprices && !st.ActivePlacedAt.IsZero() && at.Sub(st.ActivePlacedAt) >= s.RepriceInterval {
			target, err := s.resolveSweepPrice(st.Parent, q, false)
			if err == nil && math.Abs(target.ClampedPrice-st.ActiveChildPrice) >= rule.TickSize*0.5 {
				// Only reprice in the aggressive direction (higher for buy, lower for sell).
				movedAway := (st.Parent.Side == brokerif.Buy && target.ClampedPrice > st.ActiveChildPrice) ||
					(st.Parent.Side == brokerif.Sell && target.ClampedPrice < st.ActiveChildPrice)
				if movedAway {
					st.Phase = SweepPhaseRepricing
					return LimitSweepAction{
						Kind:   "cancel_and_reprice",
						Reason: fmt.Sprintf("reprice_%d: %.4f -> %.4f inside cage", st.RepriceCount+1, st.ActiveChildPrice, target.ClampedPrice),
					}, nil
				}
			}
		}
		return LimitSweepAction{Kind: "wait", Reason: "child_active"}, nil
	}

	vol := st.RemainingQty
	if vol > spec.maxOrder {
		vol = spec.maxOrder
		if spec.step == 100 {
			vol = vol / 100 * 100
		} else if st.RemainingQty-vol > 0 && st.RemainingQty-vol < spec.minBuy {
			vol = st.RemainingQty - spec.minBuy
		}
	}
	if st.Parent.Side == brokerif.Buy {
		rounded, err := ashare.RoundBuy(st.Parent.Symbol, vol)
		if err != nil {
			return LimitSweepAction{}, err
		}
		if rounded <= 0 {
			st.Phase = SweepPhaseDone
			return LimitSweepAction{Kind: "done", Reason: "residual_below_min_lot"}, nil
		}
		vol = rounded
	} else {
		avail := st.Parent.AvailableVolume - st.FilledQty
		if avail < st.RemainingQty {
			avail = st.RemainingQty
		}
		if spec.step == 100 && vol < st.RemainingQty {
			vol = vol / 100 * 100
		}
		ok, err := ashare.CanSell(st.Parent.Symbol, avail, vol)
		if err != nil {
			return LimitSweepAction{}, err
		}
		if !ok {
			st.Phase = SweepPhaseDone
			return LimitSweepAction{Kind: "done", Reason: "illegal_sell_lot"}, nil
		}
	}

	isInitialSweep := st.Phase == SweepPhaseInit
	priceRes, err := s.resolveSweepPrice(st.Parent, q, isInitialSweep)
	if err != nil {
		return LimitSweepAction{}, err
	}

	priceType := brokerif.PriceLimit
	reason := "limit_sweep_rest_in_cage"
	if isInitialSweep {
		priceType = s.SweepPriceType
		reason = "limit_sweep_cross_spread_in_cage"
		if rule.Board == BoardBJ || isAnyCallAuction(at) {
			priceType = brokerif.PriceLimit
			reason = "limit_sweep_auction_or_bj_limit"
		}
		st.Phase = SweepPhaseSweeping
	} else {
		if st.Phase == SweepPhaseRepricing {
			st.RepriceCount++
			reason = fmt.Sprintf("limit_sweep_reprice_%d_in_cage", st.RepriceCount)
		}
		st.Phase = SweepPhaseResting
	}

	child := &ChildOrder{
		SliceIndex:  st.SliceIndex,
		ScheduledAt: at,
		Symbol:      st.Parent.Symbol,
		Side:        st.Parent.Side,
		Volume:      vol,
		Price:       priceRes.ClampedPrice,
		PriceType:   priceType,
		Algo:        "LIMIT_SWEEP",
		Reason:      reason,
		CageClamped: priceRes.Clamped,
	}
	st.SliceIndex++
	st.ActiveChildQty = vol
	st.ActiveChildPrice = priceRes.ClampedPrice
	st.ActivePlacedAt = at
	return LimitSweepAction{Kind: "submit", Child: child, Reason: reason}, nil
}

// OnChildTerminal notifies the state machine that the active child order has
// reached a terminal state (FILLED / CANCELLED / REJECTED) with filledQty shares.
func (s *LimitSweepScheduler) OnChildTerminal(st *LimitSweepState, filledQty int) {
	if st == nil {
		return
	}
	if filledQty < 0 {
		filledQty = 0
	}
	if filledQty > st.RemainingQty {
		filledQty = st.RemainingQty
	}
	st.FilledQty += filledQty
	st.RemainingQty -= filledQty
	st.ActiveChildQty = 0
	st.ActiveChildPrice = 0
	st.ActivePlacedAt = time.Time{}

	if st.RemainingQty <= 0 {
		st.RemainingQty = 0
		st.Phase = SweepPhaseDone
		return
	}
	// After an IOC/best5_cancel sweep leaves residual volume, transition to resting limit phase.
	if st.Phase == SweepPhaseSweeping {
		st.Phase = SweepPhaseResting
	}
}

// Plan returns a dry-run preview of the initial cross-spread sweep wave(s).
func (s *LimitSweepScheduler) Plan(parent ParentOrder, q Quote) ([]ChildOrder, error) {
	st, err := s.Init(parent)
	if err != nil {
		return nil, err
	}
	at := parent.StartTime
	if at.IsZero() {
		at = q.At
	}
	var out []ChildOrder
	for st.RemainingQty > 0 {
		act, err := s.NextAction(st, q, at)
		if err != nil {
			return nil, err
		}
		if act.Kind != "submit" || act.Child == nil {
			break
		}
		out = append(out, *act.Child)
		s.OnChildTerminal(st, act.Child.Volume)
	}
	return out, nil
}
