// Package ems implements NovaTrader's Go-native A-share algorithmic execution
// management system (EMS) with zero external middleware dependencies.
//
// Supported primitives:
//   - Dynamic A-share price-cage clamping and tick rounding (SH/SZ/STAR/ChiNext/BJ + ETF/CB)
//   - TWAP, A-share U-shaped VWAP (UVWAP), POV (3-5% compliance cap),
//     CallAuctionRouter (09:20-09:25 & 14:57-15:00), and ProtectiveExit (best5_cancel)
//   - SellFirstWaveRebalancer (Wave 1 sells -> Wave 2 cash settlement verification -> Wave 3 cash-scaled buys)
package ems

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"server/pkg/ashare"
	"server/pkg/brokerif"
	"server/pkg/symbol"
)

// Sentinel errors for fail-closed execution validation.
var (
	ErrInvalidSymbol    = errors.New("ems: invalid symbol")
	ErrMissingBenchmark = errors.New("ems: missing benchmark price")
	ErrInvalidPrice     = errors.New("ems: invalid price")
	ErrInvalidVolume    = errors.New("ems: invalid volume")
	ErrInvalidWindow    = errors.New("ems: invalid trading window")
	ErrInvalidConfig    = errors.New("ems: invalid configuration")
	ErrInsufficientCash = errors.New("ems: insufficient verified cash")
	ErrSettlementFailed = errors.New("ems: wave 2 cash settlement verification failed")
)

// Tick sizes for A-share instruments.
const (
	TickSizeStock  = 0.01  // A-share equities (SH/SZ/BJ)
	TickSizeFundCB = 0.001 // ETFs, LOFs, and convertible bonds
)

// BoardType classifies the A-share market board / instrument class for price-cage
// and tick-size rules.
type BoardType string

const (
	BoardSHMain  BoardType = "sh_main"
	BoardSZMain  BoardType = "sz_main"
	BoardChiNext BoardType = "chinext"
	BoardSTAR    BoardType = "star"
	BoardBJ      BoardType = "bj"
	BoardETF     BoardType = "etf"
	BoardCB      BoardType = "cb"
)

// RoundMode controls tick-grid rounding direction.
type RoundMode int

const (
	RoundNearest RoundMode = iota
	RoundFloor
	RoundCeil
)

// Quote carries point-in-time market depth and limits needed for EMS pricing.
// Missing numeric fields are represented as 0 and must never be fabricated into
// fake executable prices (strictly honoring "没取到 != 0").
type Quote struct {
	Symbol        string    `json:"symbol"`
	Bid1          float64   `json:"bid1"`
	Ask1          float64   `json:"ask1"`
	Bid1Vol       int64     `json:"bid1_vol"`
	Ask1Vol       int64     `json:"ask1_vol"`
	Last          float64   `json:"last"`
	PrevClose     float64   `json:"prev_close"`
	LimitUp       float64   `json:"limit_up"`
	LimitDown     float64   `json:"limit_down"`
	MinuteVol     int64     `json:"minute_vol"`
	CumulativeVol int64     `json:"cumulative_vol"`
	TickSize      float64   `json:"tick_size,omitempty"` // Optional override (>0)
	At            time.Time `json:"at"`
}

// CageRule parameterizes A-share continuous-auction price-cage boundaries.
type CageRule struct {
	Board      BoardType `json:"board"`
	TickSize   float64   `json:"tick_size"`
	PctBps     int64     `json:"pct_bps"`     // 200 = 2%, 500 = 5%
	FloorTicks int64     `json:"floor_ticks"` // 10 ticks for Main/BJ/ETF/CB, 0 for STAR & ChiNext
}

// CageResult describes the clamped price and active boundaries.
type CageResult struct {
	ClampedPrice float64   `json:"clamped_price"`
	Original     float64   `json:"original"`
	Benchmark    float64   `json:"benchmark"`
	CageBound    float64   `json:"cage_bound"`
	EffectiveMin float64   `json:"effective_min"`
	EffectiveMax float64   `json:"effective_max"`
	TickSize     float64   `json:"tick_size"`
	Board        BoardType `json:"board"`
	Clamped      bool      `json:"clamped"`
	Reason       string    `json:"reason,omitempty"`
}

// ClassifyInstrument infers the A-share board and default tick size from a
// standard symbol (e.g. "600519.SH", "300750.SZ", "688981.SH", "830001.BJ",
// "510300.SH", "159915.SZ", "113050.SH", "123118.SZ").
func ClassifyInstrument(raw string) (BoardType, float64, error) {
	sym, err := symbol.Parse(raw)
	if err != nil {
		return "", 0, fmt.Errorf("%w: %v", ErrInvalidSymbol, err)
	}
	c := sym.Code
	switch sym.Market {
	case "BJ":
		return BoardBJ, TickSizeStock, nil
	case "SH":
		switch {
		case ashare.IsSTAR(c):
			return BoardSTAR, TickSizeStock, nil
		case strings.HasPrefix(c, "50"), strings.HasPrefix(c, "51"),
			strings.HasPrefix(c, "52"), strings.HasPrefix(c, "56"),
			strings.HasPrefix(c, "58"):
			return BoardETF, TickSizeFundCB, nil
		case strings.HasPrefix(c, "110"), strings.HasPrefix(c, "111"),
			strings.HasPrefix(c, "113"), strings.HasPrefix(c, "118"):
			return BoardCB, TickSizeFundCB, nil
		default:
			return BoardSHMain, TickSizeStock, nil
		}
	case "SZ":
		switch {
		case strings.HasPrefix(c, "30"):
			return BoardChiNext, TickSizeStock, nil
		case strings.HasPrefix(c, "15"), strings.HasPrefix(c, "16"),
			strings.HasPrefix(c, "18"):
			return BoardETF, TickSizeFundCB, nil
		case strings.HasPrefix(c, "123"), strings.HasPrefix(c, "127"),
			strings.HasPrefix(c, "128"):
			return BoardCB, TickSizeFundCB, nil
		default:
			return BoardSZMain, TickSizeStock, nil
		}
	default:
		return "", 0, fmt.Errorf("%w: unsupported market %q", ErrInvalidSymbol, sym.Market)
	}
}

// TickSizeForSymbol returns the instrument's tick size (0.01 for equities,
// 0.001 for ETFs and convertible bonds).
func TickSizeForSymbol(raw string) (float64, error) {
	_, tick, err := ClassifyInstrument(raw)
	return tick, err
}

// RuleForSymbol returns the A-share continuous-auction price-cage rule for a
// symbol. If tickOverride > 0, it overrides the default tick size.
//
// Rules:
//   - SH Main / SZ Main: ±2% or ±10 ticks (whichever is wider), 0.01 tick
//   - STAR (688/689) & ChiNext (300/301): strictly ±2% with NO 10-tick floor, 0.01 tick
//   - BJ (Beijing Stock Exchange): ±5% or ±10 ticks (whichever is wider), 0.01 tick
//   - ETF / Convertible Bond: ±2% or ±10 ticks (whichever is wider), 0.001 tick
func RuleForSymbol(raw string, tickOverride float64) (CageRule, error) {
	board, tick, err := ClassifyInstrument(raw)
	if err != nil {
		return CageRule{}, err
	}
	if math.IsNaN(tickOverride) || math.IsInf(tickOverride, 0) || tickOverride < 0 {
		return CageRule{}, fmt.Errorf("%w: invalid tick override %v", ErrInvalidConfig, tickOverride)
	}
	if tickOverride > 0 {
		tick = tickOverride
	}
	rule := CageRule{
		Board:      board,
		TickSize:   tick,
		PctBps:     200,
		FloorTicks: 10,
	}
	switch board {
	case BoardSTAR, BoardChiNext:
		rule.FloorTicks = 0
	case BoardBJ:
		rule.PctBps = 500
	}
	return rule, nil
}

func isFinitePos(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

// tickScale returns the integer scale factor for tick (e.g. 100 for 0.01,
// 1000 for 0.001). Falls back to 1/tick when non-decimal.
func tickScale(tick float64) float64 {
	if tick <= 0 {
		return 100
	}
	inv := 1.0 / tick
	if math.Abs(inv-math.Round(inv)) < 1e-6 {
		return math.Round(inv)
	}
	return inv
}

// RoundTick rounds price onto the tick grid using the specified direction.
func RoundTick(price, tick float64, mode RoundMode) float64 {
	if tick <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return price
	}
	scale := tickScale(tick)
	const eps = 1e-9
	var units float64
	switch mode {
	case RoundFloor:
		units = math.Floor(price*scale + eps)
	case RoundCeil:
		units = math.Ceil(price*scale - eps)
	default:
		units = math.Round(price * scale)
	}
	return units / scale
}

// OnTick reports whether price lies cleanly on the instrument tick grid.
func OnTick(price, tick float64) bool {
	if tick <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return false
	}
	scale := tickScale(tick)
	u := price * scale
	return math.Abs(u-math.Round(u)) < 1e-6
}

// CageBound computes the dynamic continuous-auction price-cage limit for a
// symbol and side from the given benchmark price.
//
// For Buy orders it returns the maximum legal order price (floored to tick).
// For Sell orders it returns the minimum legal order price (ceiled to tick).
func CageBound(raw string, side brokerif.Side, benchmark, tickOverride float64) (float64, CageRule, error) {
	if side != brokerif.Buy && side != brokerif.Sell {
		return 0, CageRule{}, fmt.Errorf("%w: unsupported side %q", ErrInvalidConfig, side)
	}
	rule, err := RuleForSymbol(raw, tickOverride)
	if err != nil {
		return 0, CageRule{}, err
	}
	if benchmark <= 0 || math.IsNaN(benchmark) || math.IsInf(benchmark, 0) {
		return 0, rule, fmt.Errorf("%w: benchmark=%v for %s", ErrMissingBenchmark, benchmark, raw)
	}
	scale := tickScale(rule.TickSize)
	benchUnits := int64(math.Round(benchmark * scale))
	if benchUnits <= 0 {
		return 0, rule, fmt.Errorf("%w: benchmark below 1 tick for %s", ErrMissingBenchmark, raw)
	}

	if side == brokerif.Buy {
		byPct := benchUnits * (10000 + rule.PctBps) / 10000
		if byTick := benchUnits + rule.FloorTicks; byTick > byPct {
			byPct = byTick
		}
		return float64(byPct) / scale, rule, nil
	}

	// Sell: ceiling division so the lower bound never breaches below -pct%.
	byPct := (benchUnits*(10000-rule.PctBps) + 9999) / 10000
	if byTick := benchUnits - rule.FloorTicks; byTick < byPct {
		byPct = byTick
	}
	if byPct < 1 {
		byPct = 1
	}
	return float64(byPct) / scale, rule, nil
}

// SelectCageBenchmark resolves the A-share price-cage benchmark from Quote:
//   - Buy:  Ask1 -> Bid1 -> Last -> PrevClose
//   - Sell: Bid1 -> Ask1 -> Last -> PrevClose
func SelectCageBenchmark(side brokerif.Side, q Quote) float64 {
	clean := func(v float64) float64 {
		if isFinitePos(v) {
			return v
		}
		return 0
	}
	return ashare.CageBenchmark(side == brokerif.Sell, clean(q.Bid1), clean(q.Ask1), clean(q.Last), clean(q.PrevClose))
}

// ClampPrice clamps a desired continuous-auction limit price into both the
// dynamic A-share price cage and daily [LimitDown, LimitUp] band, aligned to
// the instrument's tick size.
func ClampPrice(raw string, side brokerif.Side, desired float64, q Quote) (CageResult, error) {
	if side != brokerif.Buy && side != brokerif.Sell {
		return CageResult{}, fmt.Errorf("%w: unsupported side %q", ErrInvalidConfig, side)
	}
	if desired <= 0 || math.IsNaN(desired) || math.IsInf(desired, 0) {
		return CageResult{}, fmt.Errorf("%w: desired=%v", ErrInvalidPrice, desired)
	}
	bench := SelectCageBenchmark(side, q)
	if bench <= 0 || math.IsNaN(bench) || math.IsInf(bench, 0) {
		return CageResult{}, fmt.Errorf("%w: quote has no valid reference price for %s", ErrMissingBenchmark, raw)
	}
	cageBound, rule, err := CageBound(raw, side, bench, q.TickSize)
	if err != nil {
		return CageResult{}, err
	}

	tick := rule.TickSize
	effMin := tick
	effMax := math.Inf(1)

	if q.LimitDown > 0 && !math.IsNaN(q.LimitDown) && !math.IsInf(q.LimitDown, 0) {
		effMin = RoundTick(q.LimitDown, tick, RoundCeil)
	}
	if q.LimitUp > 0 && !math.IsNaN(q.LimitUp) && !math.IsInf(q.LimitUp, 0) {
		effMax = RoundTick(q.LimitUp, tick, RoundFloor)
	}

	if side == brokerif.Buy {
		if cageBound < effMax {
			effMax = cageBound
		}
		// If daily limit-up is below lower bound (degenerate quote), anchor to effMin.
		if effMax < effMin {
			effMax = effMin
		}
	} else {
		if cageBound > effMin {
			effMin = cageBound
		}
		if !math.IsInf(effMax, 1) && effMin > effMax {
			effMin = effMax
		}
	}

	// Round desired price safely onto tick grid first.
	rounded := RoundTick(desired, tick, RoundNearest)
	clamped := rounded
	reason := ""

	if clamped > effMax {
		clamped = effMax
		if side == brokerif.Buy && math.Abs(effMax-cageBound) < tick*0.5 {
			reason = "cage_upper_clamped"
		} else {
			reason = "limit_up_clamped"
		}
	} else if clamped < effMin {
		clamped = effMin
		if side == brokerif.Sell && math.Abs(effMin-cageBound) < tick*0.5 {
			reason = "cage_lower_clamped"
		} else {
			reason = "limit_down_clamped"
		}
	} else if math.Abs(rounded-desired) > 1e-9 {
		reason = "tick_rounded"
	}

	return CageResult{
		ClampedPrice: clamped,
		Original:     desired,
		Benchmark:    bench,
		CageBound:    cageBound,
		EffectiveMin: effMin,
		EffectiveMax: effMax,
		TickSize:     tick,
		Board:        rule.Board,
		Clamped:      reason != "",
		Reason:       reason,
	}, nil
}

// IsInsideCage reports whether price is on the valid tick grid and within both
// the continuous-auction price cage and daily price limits.
func IsInsideCage(raw string, side brokerif.Side, price float64, q Quote) (bool, error) {
	res, err := ClampPrice(raw, side, price, q)
	if err != nil {
		return false, err
	}
	return OnTick(price, res.TickSize) && math.Abs(price-res.ClampedPrice) < 1e-9, nil
}
