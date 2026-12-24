package allocation

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"server/pkg/ashare"
	"server/pkg/tradecal"
)

// T0ActionType 描述底仓日内 T+0 引擎发出的确定性动作类型。
type T0ActionType string

const (
	T0ActionNone            T0ActionType = "none"
	T0ActionReverseTSell    T0ActionType = "reverse_t_sell"    // 反 T 开仓：高位先卖底仓
	T0ActionReverseTBuyback T0ActionType = "reverse_t_buyback" // 反 T 平仓：回落买回补足底仓
	T0ActionForwardTBuy     T0ActionType = "forward_t_buy"     // 正 T 开仓：低位先买
	T0ActionForwardTSell    T0ActionType = "forward_t_sell"    // 正 T 平仓：反弹卖出等量底仓
	T0ActionForceFlatBuy    T0ActionType = "force_flat_buy"    // 14:40 强制买回平仓（消除负向敞口）
	T0ActionForceFlatSell   T0ActionType = "force_flat_sell"   // 14:40 强制卖出平仓（消除正向敞口）
)

// IntradayT0Config 配置底仓日内回转 T+0 引擎硬门槛。
type IntradayT0Config struct {
	MinAvailableShares      int     `json:"min_available_shares"`       // 默认 1000 股（可卖底仓）
	MinAvgAmp20D            float64 `json:"min_avg_amp_20d"`            // 默认 0.035（3.5%）
	MinADV20D               float64 `json:"min_adv_20d"`                // 默认 3e8（3 亿元）
	MinLimitDistance        float64 `json:"min_limit_distance"`         // 默认 0.03（距涨跌停 > 3%）
	VWAPSigmaThreshold      float64 `json:"vwap_sigma_threshold"`       // 默认 1.2（VWAP ± 1.2σ）
	WOBIThreshold           float64 `json:"wobi_threshold"`             // 默认 0.20（五档加权盘口失衡背离阈值）
	MinNetSpreadBps         float64    `json:"min_net_spread_bps"`         // 默认 25.0 bps（扣费后净期望收益门槛）
	EstimatedCostBps        float64    `json:"estimated_cost_bps"`         // 兼容展示口径（实际校验与结算使用 ashare.Fee.Cost，含 5 元最低佣金与卖出万 5 印花税）
	Fee                     ashare.Fee `json:"fee"`                        // A 股真实双边费率模型（默认 ashare.DefaultFee()）
	MaxRoundTripsPerDay     int        `json:"max_round_trips_per_day"`    // 默认 2（单票每日最多 2 次完整回转）
	MaxSliceRatio           float64 `json:"max_slice_ratio"`            // 默认 0.40（单次最多动用可卖底仓的 40%）
	AdverseStopSigma        float64 `json:"adverse_stop_sigma"`         // 默认 2.5（在途单极端反向保护止损）
	NewEntryCutoffHour      int     `json:"new_entry_cutoff_hour"`      // 默认 14
	NewEntryCutoffMinute    int     `json:"new_entry_cutoff_minute"`    // 默认 35（14:35 起禁新开 T+0 仓）
	ForceFlatHour           int     `json:"force_flat_hour"`            // 默认 14
	ForceFlatMinute         int     `json:"force_flat_minute"`          // 默认 40（14:40 强制平仓不留隔夜错向敞口）
}

// DefaultIntradayT0Config 返回严格对齐制度与成本模型的默认底仓 T+0 配置。
func DefaultIntradayT0Config() IntradayT0Config {
	return IntradayT0Config{
		MinAvailableShares:   1000,
		MinAvgAmp20D:         0.035,
		MinADV20D:            3e8,
		MinLimitDistance:     0.03,
		VWAPSigmaThreshold:   1.2,
		WOBIThreshold:        0.20,
		MinNetSpreadBps:      25.0,
		EstimatedCostBps:     15.0,
		Fee:                  ashare.DefaultFee(),
		MaxRoundTripsPerDay:  2,
		MaxSliceRatio:        0.40,
		AdverseStopSigma:     2.5,
		NewEntryCutoffHour:   14,
		NewEntryCutoffMinute: 35,
		ForceFlatHour:        14,
		ForceFlatMinute:      40,
	}
}

func (c IntradayT0Config) norm() IntradayT0Config {
	def := DefaultIntradayT0Config()
	if c.MinAvailableShares <= 0 {
		c.MinAvailableShares = def.MinAvailableShares
	}
	if !finite(c.MinAvgAmp20D) || c.MinAvgAmp20D <= 0 {
		c.MinAvgAmp20D = def.MinAvgAmp20D
	}
	if !finite(c.MinADV20D) || c.MinADV20D <= 0 {
		c.MinADV20D = def.MinADV20D
	}
	if !finite(c.MinLimitDistance) || c.MinLimitDistance <= 0 {
		c.MinLimitDistance = def.MinLimitDistance
	}
	if !finite(c.VWAPSigmaThreshold) || c.VWAPSigmaThreshold <= 0 {
		c.VWAPSigmaThreshold = def.VWAPSigmaThreshold
	}
	if !finite(c.WOBIThreshold) || c.WOBIThreshold <= 0 || c.WOBIThreshold >= 1 {
		c.WOBIThreshold = def.WOBIThreshold
	}
	if !finite(c.MinNetSpreadBps) || c.MinNetSpreadBps <= 0 {
		c.MinNetSpreadBps = def.MinNetSpreadBps
	}
	if !finite(c.EstimatedCostBps) || c.EstimatedCostBps < 0 {
		c.EstimatedCostBps = def.EstimatedCostBps
	}
	if c.Fee == (ashare.Fee{}) {
		c.Fee = ashare.DefaultFee()
	}
	if c.MaxRoundTripsPerDay <= 0 {
		c.MaxRoundTripsPerDay = def.MaxRoundTripsPerDay
	}
	if !finite(c.MaxSliceRatio) || c.MaxSliceRatio <= 0 || c.MaxSliceRatio > 1 {
		c.MaxSliceRatio = def.MaxSliceRatio
	}
	if !finite(c.AdverseStopSigma) || c.AdverseStopSigma <= c.VWAPSigmaThreshold {
		c.AdverseStopSigma = def.AdverseStopSigma
	}
	if c.ForceFlatHour == 0 && c.ForceFlatMinute == 0 {
		c.ForceFlatHour, c.ForceFlatMinute = def.ForceFlatHour, def.ForceFlatMinute
	}
	if c.NewEntryCutoffHour == 0 && c.NewEntryCutoffMinute == 0 {
		c.NewEntryCutoffHour, c.NewEntryCutoffMinute = def.NewEntryCutoffHour, def.NewEntryCutoffMinute
	}
	return c
}

// RoundTripFeeCNY 计算一笔完整日内 T+0（一买一卖）的真实 A 股交易费用（元）：
// 严格遵循 ashare.Fee.Cost（买卖双边各自最低 5 元佣金 + 卖出单边万 5 印花税 + 过户费）。
func RoundTripFeeCNY(fee ashare.Fee, buyNotional, sellNotional float64) float64 {
	if fee == (ashare.Fee{}) {
		fee = ashare.DefaultFee()
	}
	return cents(fee.Cost(buyNotional, false) + fee.Cost(sellNotional, true))
}

// RoundTripFeeBps 将一笔完整日内 T+0 的真实 A 股交易费用折算为相对基准名义金额的基点（bps）。
func RoundTripFeeBps(fee ashare.Fee, buyPrice, sellPrice float64, shares int, refPrice float64) float64 {
	if shares <= 0 || !finite(refPrice) || refPrice <= 0 {
		return 0
	}
	buyAmt := buyPrice * float64(shares)
	sellAmt := sellPrice * float64(shares)
	refAmt := refPrice * float64(shares)
	if refAmt <= 0 {
		return 0
	}
	return RoundTripFeeCNY(fee, buyAmt, sellAmt) / refAmt * 10000.0
}

// ComputeWOBI 计算五档加权盘口失衡指标 WOBI ∈ [-1, +1]。
// 档位权重衰减为 [0.40, 0.25, 0.15, 0.12, 0.08]，正值表示买盘占优，负值表示卖盘压制。
func ComputeWOBI(bidVols, askVols []float64) (float64, bool) {
	weights := []float64{0.40, 0.25, 0.15, 0.12, 0.08}
	n := len(bidVols)
	if len(askVols) < n {
		n = len(askVols)
	}
	if n == 0 {
		return 0, false
	}
	if n > len(weights) {
		n = len(weights)
	}
	bSum, aSum := 0.0, 0.0
	for i := 0; i < n; i++ {
		if !finite(bidVols[i]) || !finite(askVols[i]) || bidVols[i] < 0 || askVols[i] < 0 {
			return 0, false
		}
		bSum += weights[i] * bidVols[i]
		aSum += weights[i] * askVols[i]
	}
	total := bSum + aSum
	if total <= 0 {
		return 0, false
	}
	return (bSum - aSum) / total, true
}

// T0EligibilityInput 是判断单只底仓标的是否具备 T+0 资格的输入。
// 严守「没取到 != 0」：所有行情统计字段可空，缺失一律 Fail-Closed 判为不合格。
type T0EligibilityInput struct {
	Symbol          string   `json:"symbol"`
	AvailableShares int      `json:"available_shares"` // 可卖底仓股数（不含 T+1 锁定部分）
	Suspended       bool     `json:"suspended,omitempty"`
	ST              bool     `json:"st,omitempty"`
	AvgAmp20D       *float64 `json:"avg_amp_20d,omitempty"` // 近 20 日日均振幅（如 0.042 = 4.2%）
	ADV20D          *float64 `json:"adv_20d,omitempty"`     // 近 20 日日均成交额（元）
	LastPrice       *float64 `json:"last_price,omitempty"`
	LimitUp         *float64 `json:"limit_up,omitempty"`
	LimitDown       *float64 `json:"limit_down,omitempty"`
}

// T0EligibilityResult 汇总资格审查结论及全部不合格原因。
type T0EligibilityResult struct {
	Symbol          string   `json:"symbol"`
	Eligible        bool     `json:"eligible"`
	AvailableShares int      `json:"available_shares"`
	DistToLimitUp   *float64 `json:"dist_to_limit_up,omitempty"`
	DistToLimitDown *float64 `json:"dist_to_limit_down,omitempty"`
	Reasons         []string `json:"reasons,omitempty"`
}

// CheckT0Eligibility 按 4 项硬门槛（可卖股数>=1000、20日振幅>=3.5%、20日成交额>=3亿、距涨跌停>3%）
// 与停牌/ST 排雷执行 Fail-Closed 资格核查。
func CheckT0Eligibility(in T0EligibilityInput, cfg IntradayT0Config) T0EligibilityResult {
	cfg = cfg.norm()
	res := T0EligibilityResult{
		Symbol:          strings.TrimSpace(in.Symbol),
		AvailableShares: in.AvailableShares,
	}
	if res.Symbol == "" {
		res.Reasons = append(res.Reasons, "empty_symbol")
	}
	if in.Suspended {
		res.Reasons = append(res.Reasons, "suspended")
	}
	if in.ST {
		res.Reasons = append(res.Reasons, "st_stock_forbidden")
	}
	if in.AvailableShares < cfg.MinAvailableShares {
		res.Reasons = append(res.Reasons, fmt.Sprintf("available_shares_below_min: %d < %d", in.AvailableShares, cfg.MinAvailableShares))
	}
	if in.AvgAmp20D == nil || !finite(*in.AvgAmp20D) {
		res.Reasons = append(res.Reasons, "missing_20d_avg_amp")
	} else if *in.AvgAmp20D < cfg.MinAvgAmp20D-1e-12 {
		res.Reasons = append(res.Reasons, fmt.Sprintf("20d_avg_amp_too_low: %.2f%% < %.2f%%", *in.AvgAmp20D*100, cfg.MinAvgAmp20D*100))
	}
	if in.ADV20D == nil || !finite(*in.ADV20D) {
		res.Reasons = append(res.Reasons, "missing_20d_adv")
	} else if *in.ADV20D < cfg.MinADV20D-1e-6 {
		res.Reasons = append(res.Reasons, fmt.Sprintf("20d_adv_too_low: %.0f < %.0f", *in.ADV20D, cfg.MinADV20D))
	}
	if in.LastPrice == nil || !finite(*in.LastPrice) || *in.LastPrice <= 0 ||
		in.LimitUp == nil || !finite(*in.LimitUp) || *in.LimitUp <= 0 ||
		in.LimitDown == nil || !finite(*in.LimitDown) || *in.LimitDown <= 0 {
		res.Reasons = append(res.Reasons, "missing_price_or_limits")
	} else {
		last := *in.LastPrice
		distUp := (*in.LimitUp - last) / last
		distDown := (last - *in.LimitDown) / last
		res.DistToLimitUp = fptr(round6(distUp))
		res.DistToLimitDown = fptr(round6(distDown))
		if distUp <= cfg.MinLimitDistance+1e-12 {
			res.Reasons = append(res.Reasons, fmt.Sprintf("too_close_to_limit_up: %.2f%% <= %.2f%%", distUp*100, cfg.MinLimitDistance*100))
		}
		if distDown <= cfg.MinLimitDistance+1e-12 {
			res.Reasons = append(res.Reasons, fmt.Sprintf("too_close_to_limit_down: %.2f%% <= %.2f%%", distDown*100, cfg.MinLimitDistance*100))
		}
	}

	res.Eligible = len(res.Reasons) == 0
	return res
}

// T0MarketTick 是单次盘中评估底仓 T+0 信号的实时微结构快照。
type T0MarketTick struct {
	Symbol          string    `json:"symbol"`
	Now             time.Time `json:"now"`
	AvailableShares int       `json:"available_shares"`
	AvailableCash   *float64  `json:"available_cash,omitempty"` // 正 T 先买需校验可用资金
	Suspended       bool      `json:"suspended,omitempty"`
	ST              bool      `json:"st,omitempty"`
	AvgAmp20D       *float64  `json:"avg_amp_20d,omitempty"`
	ADV20D          *float64  `json:"adv_20d,omitempty"`
	LastPrice       *float64  `json:"last_price,omitempty"`
	LimitUp         *float64  `json:"limit_up,omitempty"`
	LimitDown       *float64  `json:"limit_down,omitempty"`
	VWAP            *float64  `json:"vwap,omitempty"`
	IntradaySigma   *float64  `json:"intraday_sigma,omitempty"` // 日内价格相对 VWAP 标准差（元）
	WOBI            *float64  `json:"wobi,omitempty"`           // 若为空则由 BidVols/AskVols 自动计算
	BidVols         []float64 `json:"bid_vols,omitempty"`
	AskVols         []float64 `json:"ask_vols,omitempty"`
}

// T0OpenLeg 记录单只标的当前尚未平仓的日内 T+0 敞口（确保 14:40 必平）。
type T0OpenLeg struct {
	Direction       string    `json:"direction"`        // "reverse_t"（先卖后买，敞口<0）或 "forward_t"（先买后卖，敞口>0）
	Shares          int       `json:"shares"`           // 绝对股数（正整数）
	EntryPrice      float64   `json:"entry_price"`      // 开仓均价
	TargetExitPrice float64   `json:"target_exit_price"`// 回归目标平仓价
	OpenedAt        time.Time `json:"opened_at"`
}

// T0SymbolState 保存单只标的当日 T+0 运行状态。
type T0SymbolState struct {
	Symbol              string     `json:"symbol"`
	TradeDate           string     `json:"trade_date"`
	CompletedRoundTrips int        `json:"completed_round_trips"`
	NetIntradayDelta    int        `json:"net_intraday_delta"` // >0 正T多头在途，<0 反T空头在途，0 已平齐
	OpenLeg             *T0OpenLeg `json:"open_leg,omitempty"`
	RealizedSpreadCNY   float64    `json:"realized_spread_cny"`
	LastSignal          T0ActionType `json:"last_signal"`
	LastUpdatedAt       time.Time  `json:"last_updated_at"`
}

// T0Signal 是底仓 T+0 引擎单次评估生成的确定性信号（绝不自动绕过风控下单）。
type T0Signal struct {
	Symbol               string              `json:"symbol"`
	At                   time.Time           `json:"at"`
	Action               T0ActionType        `json:"action"`
	Mandatory            bool                `json:"mandatory"` // true 表示 14:40 强制平仓或反向止损
	Shares               int                 `json:"shares"`
	ReferencePrice       *float64            `json:"reference_price,omitempty"`
	TargetPrice          *float64            `json:"target_price,omitempty"`
	VWAPZScore           *float64            `json:"vwap_z_score,omitempty"`
	WOBI                 *float64            `json:"wobi,omitempty"`
	GrossExpectedBps     *float64            `json:"gross_expected_bps,omitempty"`
	EstimatedCostBps     float64             `json:"estimated_cost_bps"`
	NetExpectedSpreadBps *float64            `json:"net_expected_spread_bps,omitempty"`
	SpreadGatePassed     bool                `json:"spread_gate_passed"`
	ForceFlatActive      bool                `json:"force_flat_active"`
	CompletedRoundTrips  int                 `json:"completed_round_trips"`
	RemainingRoundTrips  int                 `json:"remaining_round_trips"`
	Eligibility          T0EligibilityResult `json:"eligibility"`
	Reason               string              `json:"reason"`
}

// IntradayT0Engine 管理全组合底仓日内回转 T+0 状态机（线程安全）。
type IntradayT0Engine struct {
	mu     sync.RWMutex
	cfg    IntradayT0Config
	states map[string]*T0SymbolState
}

// NewIntradayT0Engine 创建底仓 T+0 引擎。
func NewIntradayT0Engine(cfg IntradayT0Config) *IntradayT0Engine {
	return &IntradayT0Engine{
		cfg:    cfg.norm(),
		states: map[string]*T0SymbolState{},
	}
}

// Config 返回当前 T+0 引擎配置副本。
func (e *IntradayT0Engine) Config() IntradayT0Config {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cfg
}

// IsForceFlatWindow 判断给定时刻（上海时区）是否已到达或超过 14:40 强制平仓截止线。
func (e *IntradayT0Engine) IsForceFlatWindow(now time.Time) bool {
	e.mu.RLock()
	cfg := e.cfg
	e.mu.RUnlock()
	sh := now.In(tradecal.Shanghai())
	mins := sh.Hour()*60 + sh.Minute()
	return mins >= cfg.ForceFlatHour*60+cfg.ForceFlatMinute
}

func (e *IntradayT0Engine) isNewEntryCutoff(now time.Time, cfg IntradayT0Config) bool {
	sh := now.In(tradecal.Shanghai())
	mins := sh.Hour()*60 + sh.Minute()
	return mins >= cfg.NewEntryCutoffHour*60+cfg.NewEntryCutoffMinute
}

func (e *IntradayT0Engine) stateForLocked(sym, tradeDate string) *T0SymbolState {
	st, ok := e.states[sym]
	if !ok || st.TradeDate != tradeDate {
		next := &T0SymbolState{
			Symbol:     sym,
			TradeDate:  tradeDate,
			LastSignal: T0ActionNone,
		}
		if ok && st.NetIntradayDelta != 0 {
			// 昨日没能平掉的腿（跌停、停牌、断线）仍是真实敞口，换日只清次数，不能把它忘掉。
			next.NetIntradayDelta = st.NetIntradayDelta
			next.OpenLeg = st.OpenLeg
		}
		st = next
		e.states[sym] = st
	}
	return st
}

// Evaluate 对单只持仓标的执行一次实时底仓 T+0 信号评估：
//  1. 若已到 >= 14:40 上海时间，任何在途敞口（NetIntradayDelta != 0）立即触发 Mandatory 强制平仓，且严禁新开仓；
//  2. 若已有在途单（< 14:40），检查是否回归目标价（完成回转）或触发反向止损；
//  3. 若当前无在途单，依次校验：每日 <= 2 次上限 → 4 项资格硬门槛 → WOBI + VWAP ± 1.2σ 背离 → >= 25bps 净收益门槛（覆盖 15bps 成本）。
func (e *IntradayT0Engine) Evaluate(tick T0MarketTick) T0Signal {
	now := tick.Now
	if now.IsZero() {
		now = time.Now()
	}
	sh := now.In(tradecal.Shanghai())
	tradeDate := sh.Format("2006-01-02")
	sym := strings.TrimSpace(tick.Symbol)

	e.mu.Lock()
	cfg := e.cfg
	st := e.stateForLocked(sym, tradeDate)
	completed := st.CompletedRoundTrips
	netDelta := st.NetIntradayDelta
	var openLeg *T0OpenLeg
	if st.OpenLeg != nil {
		cp := *st.OpenLeg
		openLeg = &cp
	}
	e.mu.Unlock()

	forceFlat := sh.Hour()*60+sh.Minute() >= cfg.ForceFlatHour*60+cfg.ForceFlatMinute
	remTrips := cfg.MaxRoundTripsPerDay - completed
	if remTrips < 0 {
		remTrips = 0
	}

	elig := CheckT0Eligibility(T0EligibilityInput{
		Symbol:          sym,
		AvailableShares: tick.AvailableShares,
		Suspended:       tick.Suspended,
		ST:              tick.ST,
		AvgAmp20D:       tick.AvgAmp20D,
		ADV20D:          tick.ADV20D,
		LastPrice:       tick.LastPrice,
		LimitUp:         tick.LimitUp,
		LimitDown:       tick.LimitDown,
	}, cfg)

	sig := T0Signal{
		Symbol:              sym,
		At:                  now,
		Action:              T0ActionNone,
		EstimatedCostBps:    cfg.EstimatedCostBps,
		ForceFlatActive:     forceFlat,
		CompletedRoundTrips: completed,
		RemainingRoundTrips: remTrips,
		Eligibility:         elig,
	}
	if tick.LastPrice != nil && finite(*tick.LastPrice) && *tick.LastPrice > 0 {
		sig.ReferencePrice = fptr(cents(*tick.LastPrice))
	}

	// 计算 WOBI（若已传则校验范围，否则由五档买卖量计算）
	var wobiVal float64
	wobiOK := false
	if tick.WOBI != nil && finite(*tick.WOBI) && *tick.WOBI >= -1 && *tick.WOBI <= 1 {
		wobiVal = *tick.WOBI
		wobiOK = true
	} else if len(tick.BidVols) > 0 && len(tick.AskVols) > 0 {
		wobiVal, wobiOK = ComputeWOBI(tick.BidVols, tick.AskVols)
	}
	if wobiOK {
		sig.WOBI = fptr(round4(wobiVal))
	}

	// 计算 VWAP Z-Score
	var zVal float64
	vwapOK := false
	if tick.LastPrice != nil && finite(*tick.LastPrice) && *tick.LastPrice > 0 &&
		tick.VWAP != nil && finite(*tick.VWAP) && *tick.VWAP > 0 &&
		tick.IntradaySigma != nil && finite(*tick.IntradaySigma) && *tick.IntradaySigma > 0 {
		zVal = (*tick.LastPrice - *tick.VWAP) / *tick.IntradaySigma
		sig.VWAPZScore = fptr(round4(zVal))
		vwapOK = true
	}

	// 1. 最高优先级：14:40 强制平仓铁律（绝不留任何隔夜错向 T+0 敞口）
	if forceFlat {
		if netDelta < 0 {
			sig.Action = T0ActionForceFlatBuy
			sig.Mandatory = true
			sig.Shares = -netDelta
			sig.Reason = "mandatory_1440_flat_close: buy back reverse-T short leg to restore base position"
			e.recordLastSignal(sym, tradeDate, sig.Action, now)
			return sig
		}
		if netDelta > 0 {
			sig.Action = T0ActionForceFlatSell
			sig.Mandatory = true
			sig.Shares = netDelta
			sig.Reason = "mandatory_1440_flat_close: sell base shares to close forward-T long leg"
			e.recordLastSignal(sym, tradeDate, sig.Action, now)
			return sig
		}
		sig.Reason = "after_1440_flat_close_cutoff: new T+0 entries disabled"
		return sig
	}

	// 非连续竞价时段（集合竞价、午休、夜间）的价格不可成交，不产生开平信号。
	if s, err := tradecal.Default.SessionAt(now); err != nil || !s.Trading {
		sig.Reason = "outside_continuous_session"
		return sig
	}

	// 2. 若当前已有在途 T+0 敞口，检查止盈回归或极端反向止损
	if openLeg != nil && netDelta != 0 {
		if tick.LastPrice == nil || !finite(*tick.LastPrice) || *tick.LastPrice <= 0 {
			sig.Reason = "open_leg_waiting_price"
			return sig
		}
		last := *tick.LastPrice
		if netDelta < 0 {
			// 反 T 在途（已先卖，待买回）
			if last <= openLeg.TargetExitPrice+1e-6 || (vwapOK && zVal <= 0) {
				sig.Action = T0ActionReverseTBuyback
				sig.Shares = -netDelta
				sig.TargetPrice = fptr(cents(last))
				sig.Reason = "reverse_t_mean_reversion_buyback"
				e.recordLastSignal(sym, tradeDate, sig.Action, now)
				return sig
			}
			if vwapOK && zVal >= cfg.AdverseStopSigma {
				sig.Action = T0ActionReverseTBuyback
				sig.Mandatory = true
				sig.Shares = -netDelta
				sig.TargetPrice = fptr(cents(last))
				sig.Reason = fmt.Sprintf("reverse_t_adverse_stop: z=%.2f >= %.2f", zVal, cfg.AdverseStopSigma)
				e.recordLastSignal(sym, tradeDate, sig.Action, now)
				return sig
			}
			sig.Reason = "reverse_t_leg_open_holding"
			return sig
		}
		// 正 T 在途（已先买，待卖底仓）
		if last >= openLeg.TargetExitPrice-1e-6 || (vwapOK && zVal >= 0) {
			sig.Action = T0ActionForwardTSell
			sig.Shares = netDelta
			sig.TargetPrice = fptr(cents(last))
			sig.Reason = "forward_t_mean_reversion_sell"
			e.recordLastSignal(sym, tradeDate, sig.Action, now)
			return sig
		}
		if vwapOK && zVal <= -cfg.AdverseStopSigma {
			sig.Action = T0ActionForwardTSell
			sig.Mandatory = true
			sig.Shares = netDelta
			sig.TargetPrice = fptr(cents(last))
			sig.Reason = fmt.Sprintf("forward_t_adverse_stop: z=%.2f <= -%.2f", zVal, cfg.AdverseStopSigma)
			e.recordLastSignal(sym, tradeDate, sig.Action, now)
			return sig
		}
		sig.Reason = "forward_t_leg_open_holding"
		return sig
	}

	// 3. 新开仓前检查：时间窗、每日回转次数上限、4 项资格门禁
	if e.isNewEntryCutoff(now, cfg) {
		sig.Reason = "new_entry_cutoff_reached_before_1440_flat"
		return sig
	}
	if completed >= cfg.MaxRoundTripsPerDay {
		sig.Reason = fmt.Sprintf("max_round_trips_reached: %d/%d", completed, cfg.MaxRoundTripsPerDay)
		return sig
	}
	if !elig.Eligible {
		sig.Reason = "ineligible: " + strings.Join(elig.Reasons, "; ")
		return sig
	}
	if !vwapOK {
		sig.Reason = "missing_vwap_or_intraday_sigma"
		return sig
	}
	if !wobiOK {
		sig.Reason = "missing_wobi_orderbook"
		return sig
	}

	last := *tick.LastPrice
	vwap := *tick.VWAP

	// 计算合法整手回转股数
	rawSlice := int(math.Floor(float64(tick.AvailableShares) * cfg.MaxSliceRatio))
	sliceShares, err := ashare.RoundBuy(sym, rawSlice)
	if err != nil || sliceShares <= 0 {
		sliceShares, err = ashare.RoundBuy(sym, tick.AvailableShares)
	}
	if err != nil || sliceShares <= 0 {
		sig.Reason = "slice_below_min_lot"
		return sig
	}

	// 4. 判定反 T（高位卖底仓）或正 T（低位先买）背离信号
	if zVal >= cfg.VWAPSigmaThreshold && wobiVal <= -cfg.WOBIThreshold {
		// 反 T：价格上穿 VWAP + 1.2σ 且五档 WOBI 翻负（卖压占优），目标回归至 VWAP
		targetBuyback := cents(vwap)
		grossBps := ((last - targetBuyback) / last) * 10000.0
		costBps := RoundTripFeeBps(cfg.Fee, targetBuyback, last, sliceShares, last)
		netBps := grossBps - costBps
		sig.EstimatedCostBps = round2f(costBps)
		sig.TargetPrice = fptr(targetBuyback)
		sig.GrossExpectedBps = fptr(round2f(grossBps))
		sig.NetExpectedSpreadBps = fptr(round2f(netBps))
		if netBps < cfg.MinNetSpreadBps-1e-9 {
			sig.Reason = fmt.Sprintf("net_spread_below_25bps_gate: net=%.1fbps < %.1fbps (gross=%.1fbps cost=%.1fbps)", netBps, cfg.MinNetSpreadBps, grossBps, costBps)
			return sig
		}
		sig.SpreadGatePassed = true
		sig.Action = T0ActionReverseTSell
		sig.Shares = sliceShares
		sig.Reason = fmt.Sprintf("reverse_t_signal: z=+%.2f>=%.2f wobi=%.2f<=-%.2f net=%.1fbps", zVal, cfg.VWAPSigmaThreshold, wobiVal, cfg.WOBIThreshold, netBps)
		e.recordLastSignal(sym, tradeDate, sig.Action, now)
		return sig
	}

	if zVal <= -cfg.VWAPSigmaThreshold && wobiVal >= cfg.WOBIThreshold {
		// 正 T：价格下破 VWAP - 1.2σ 且五档 WOBI 翻正（买盘托底），目标反弹至 VWAP
		// 严守 Fail-Closed：先买必须核验有效且有限的可用资金，nil / NaN / <=0 一律拒发买单
		if tick.AvailableCash == nil || !finite(*tick.AvailableCash) || *tick.AvailableCash <= 0 {
			sig.Reason = "unverified_available_cash_for_forward_t"
			return sig
		}
		if *tick.AvailableCash < last*float64(sliceShares) {
			affordable := int(math.Floor(*tick.AvailableCash / last))
			sliceShares, _ = ashare.RoundBuy(sym, affordable)
			if sliceShares <= 0 {
				sig.Reason = "insufficient_cash_for_forward_t"
				return sig
			}
		}
		targetSell := cents(vwap)
		grossBps := ((targetSell - last) / last) * 10000.0
		costBps := RoundTripFeeBps(cfg.Fee, last, targetSell, sliceShares, last)
		netBps := grossBps - costBps
		sig.EstimatedCostBps = round2f(costBps)
		sig.TargetPrice = fptr(targetSell)
		sig.GrossExpectedBps = fptr(round2f(grossBps))
		sig.NetExpectedSpreadBps = fptr(round2f(netBps))
		if netBps < cfg.MinNetSpreadBps-1e-9 {
			sig.Reason = fmt.Sprintf("net_spread_below_25bps_gate: net=%.1fbps < %.1fbps (gross=%.1fbps cost=%.1fbps)", netBps, cfg.MinNetSpreadBps, grossBps, costBps)
			return sig
		}
		sig.SpreadGatePassed = true
		sig.Action = T0ActionForwardTBuy
		sig.Shares = sliceShares
		sig.Reason = fmt.Sprintf("forward_t_signal: z=%.2f<=-%.2f wobi=+%.2f>=%.2f net=%.1fbps", zVal, cfg.VWAPSigmaThreshold, wobiVal, cfg.WOBIThreshold, netBps)
		e.recordLastSignal(sym, tradeDate, sig.Action, now)
		return sig
	}

	sig.Reason = "no_vwap_wobi_divergence"
	return sig
}

// RecordExecution 将已成交的 T+0 腿落账到日内状态机，跟踪开平仓、已完成回转次数与实现价差。
func (e *IntradayT0Engine) RecordExecution(sym string, action T0ActionType, shares int, fillPrice, targetExitPrice float64, at time.Time) (T0SymbolState, error) {
	sym = strings.TrimSpace(sym)
	if sym == "" || shares <= 0 || !finite(fillPrice) || fillPrice <= 0 {
		return T0SymbolState{}, fmt.Errorf("invalid T+0 execution parameters")
	}
	if at.IsZero() {
		at = time.Now()
	}
	tradeDate := at.In(tradecal.Shanghai()).Format("2006-01-02")

	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.stateForLocked(sym, tradeDate)

	switch action {
	case T0ActionReverseTSell:
		if st.CompletedRoundTrips >= e.cfg.MaxRoundTripsPerDay {
			return *st, fmt.Errorf("max round trips (%d) already reached for %s", e.cfg.MaxRoundTripsPerDay, sym)
		}
		if st.NetIntradayDelta != 0 {
			return *st, fmt.Errorf("symbol %s already has open T+0 leg (%d)", sym, st.NetIntradayDelta)
		}
		st.NetIntradayDelta = -shares
		st.OpenLeg = &T0OpenLeg{
			Direction:       "reverse_t",
			Shares:          shares,
			EntryPrice:      fillPrice,
			TargetExitPrice: targetExitPrice,
			OpenedAt:        at,
		}
	case T0ActionForwardTBuy:
		if st.CompletedRoundTrips >= e.cfg.MaxRoundTripsPerDay {
			return *st, fmt.Errorf("max round trips (%d) already reached for %s", e.cfg.MaxRoundTripsPerDay, sym)
		}
		if st.NetIntradayDelta != 0 {
			return *st, fmt.Errorf("symbol %s already has open T+0 leg (%d)", sym, st.NetIntradayDelta)
		}
		st.NetIntradayDelta = shares
		st.OpenLeg = &T0OpenLeg{
			Direction:       "forward_t",
			Shares:          shares,
			EntryPrice:      fillPrice,
			TargetExitPrice: targetExitPrice,
			OpenedAt:        at,
		}
	case T0ActionReverseTBuyback, T0ActionForceFlatBuy:
		if st.NetIntradayDelta >= 0 {
			return *st, fmt.Errorf("no reverse-T short leg open for %s", sym)
		}
		closeQty := shares
		if closeQty > -st.NetIntradayDelta {
			closeQty = -st.NetIntradayDelta
		}
		if st.OpenLeg != nil {
			gross := (st.OpenLeg.EntryPrice - fillPrice) * float64(closeQty)
			sellNotional := st.OpenLeg.EntryPrice * float64(closeQty)
			buyNotional := fillPrice * float64(closeQty)
			cost := RoundTripFeeCNY(e.cfg.Fee, buyNotional, sellNotional)
			st.RealizedSpreadCNY = cents(st.RealizedSpreadCNY + gross - cost)
		}
		st.NetIntradayDelta += closeQty
		if st.NetIntradayDelta == 0 {
			st.OpenLeg = nil
			st.CompletedRoundTrips++
		} else if st.OpenLeg != nil {
			st.OpenLeg.Shares = -st.NetIntradayDelta
		}
	case T0ActionForwardTSell, T0ActionForceFlatSell:
		if st.NetIntradayDelta <= 0 {
			return *st, fmt.Errorf("no forward-T long leg open for %s", sym)
		}
		closeQty := shares
		if closeQty > st.NetIntradayDelta {
			closeQty = st.NetIntradayDelta
		}
		if st.OpenLeg != nil {
			gross := (fillPrice - st.OpenLeg.EntryPrice) * float64(closeQty)
			buyNotional := st.OpenLeg.EntryPrice * float64(closeQty)
			sellNotional := fillPrice * float64(closeQty)
			cost := RoundTripFeeCNY(e.cfg.Fee, buyNotional, sellNotional)
			st.RealizedSpreadCNY = cents(st.RealizedSpreadCNY + gross - cost)
		}
		st.NetIntradayDelta -= closeQty
		if st.NetIntradayDelta == 0 {
			st.OpenLeg = nil
			st.CompletedRoundTrips++
		} else if st.OpenLeg != nil {
			st.OpenLeg.Shares = st.NetIntradayDelta
		}
	default:
		return *st, fmt.Errorf("unsupported T+0 execution action %q", action)
	}
	st.LastSignal = action
	st.LastUpdatedAt = at
	return cloneT0State(*st), nil
}

// ForceFlatSignals 在 >= 14:40 时扫描全部未平仓 T+0 腿，统一生成强制平仓指令。
func (e *IntradayT0Engine) ForceFlatSignals(now time.Time) []T0Signal {
	if now.IsZero() {
		now = time.Now()
	}
	if !e.IsForceFlatWindow(now) {
		return nil
	}
	tradeDate := now.In(tradecal.Shanghai()).Format("2006-01-02")

	e.mu.RLock()
	cfg := e.cfg
	var out []T0Signal
	for _, st := range e.states {
		if st.TradeDate > tradeDate || st.NetIntradayDelta == 0 {
			continue
		}
		sig := T0Signal{
			Symbol:              st.Symbol,
			At:                  now,
			Mandatory:           true,
			EstimatedCostBps:    cfg.EstimatedCostBps,
			ForceFlatActive:     true,
			CompletedRoundTrips: st.CompletedRoundTrips,
			RemainingRoundTrips: 0,
		}
		if st.NetIntradayDelta < 0 {
			sig.Action = T0ActionForceFlatBuy
			sig.Shares = -st.NetIntradayDelta
			sig.Reason = "mandatory_1440_flat_close: buy back reverse-T short leg"
		} else {
			sig.Action = T0ActionForceFlatSell
			sig.Shares = st.NetIntradayDelta
			sig.Reason = "mandatory_1440_flat_close: sell base shares for forward-T long leg"
		}
		out = append(out, sig)
	}
	e.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool { return out[i].Symbol < out[j].Symbol })
	return out
}

// SnapshotStates 返回指定交易日全部 T+0 标的状态副本（按代码排序）。
func (e *IntradayT0Engine) SnapshotStates(now time.Time) []T0SymbolState {
	if now.IsZero() {
		now = time.Now()
	}
	tradeDate := now.In(tradecal.Shanghai()).Format("2006-01-02")
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]T0SymbolState, 0, len(e.states))
	for _, st := range e.states {
		if st.TradeDate != tradeDate && (st.NetIntradayDelta == 0 || st.TradeDate > tradeDate) {
			continue
		}
		out = append(out, cloneT0State(*st))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Symbol < out[j].Symbol })
	return out
}

// RestoreStates 从持久化快照恢复指定交易日的 T+0 标的状态（重启后不丢失在途腿）。
func (e *IntradayT0Engine) RestoreStates(states []T0SymbolState) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, st := range states {
		sym := strings.TrimSpace(st.Symbol)
		if sym == "" {
			continue
		}
		cp := cloneT0State(st)
		cp.Symbol = sym
		e.states[sym] = &cp
	}
}

func (e *IntradayT0Engine) recordLastSignal(sym, tradeDate string, action T0ActionType, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.stateForLocked(sym, tradeDate)
	st.LastSignal = action
	st.LastUpdatedAt = now
}

func cloneT0State(st T0SymbolState) T0SymbolState {
	if st.OpenLeg != nil {
		cp := *st.OpenLeg
		st.OpenLeg = &cp
	}
	return st
}

func round2f(v float64) float64 { return math.Round(v*100) / 100 }
