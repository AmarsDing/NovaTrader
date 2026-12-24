package risk

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"server/pkg/symbol"
	"server/pkg/tradecal"
)

// CorpActionReason 标识公司行动避雷器触发的雷区类型。
type CorpActionReason string

const (
	CorpActionUnverified        CorpActionReason = "unverified_data"
	CorpActionRightsIssue       CorpActionReason = "rights_issue"
	CorpActionHighDivTax        CorpActionReason = "high_dividend_tax_trap"
	CorpActionFaceValueDelist   CorpActionReason = "face_value_delisting"
	CorpActionLockupUnlock      CorpActionReason = "lockup_unlock"
	CorpActionRegulatoryInquiry CorpActionReason = "regulatory_inquiry"
	CorpActionInvestigation     CorpActionReason = "under_investigation"
)

// CorpActionSeverity 标识避雷处置级别。
type CorpActionSeverity string

const (
	CorpActionBlockBuy  CorpActionSeverity = "block_buy"
	CorpActionForceExit CorpActionSeverity = "force_exit"
	CorpActionWarn      CorpActionSeverity = "warn"
)

// CorpActionConfig 定义公司行动与制度暗礁避雷器阈值。
type CorpActionConfig struct {
	// 配股股权登记日强制清仓截止时刻（上海时区，默认 14:30）。
	RightsExitCutoffHour int `json:"rights_exit_cutoff_hour"`
	RightsExitCutoffMin  int `json:"rights_exit_cutoff_min"`

	// 高红利税陷阱：股息率 > 2.5%、距股权登记日 <= 2 交易日、策略预计持股 <= 15 日。
	DividendYieldThreshold       float64 `json:"dividend_yield_threshold"`
	DividendWindowDays           int     `json:"dividend_window_days"`
	DividendShortTermMaxHoldDays int     `json:"dividend_short_term_max_hold_days"`

	// 面值退市：现价 < 1.20 元 或 近 10 日最低价 < 1.00 元。
	FaceValueMinPrice   float64 `json:"face_value_min_price"`
	FaceValueTouchPrice float64 `json:"face_value_touch_price"`

	// 大额解禁：未来 5 个交易日解禁占比 > 5%。
	LockupUnlockMaxRatio float64 `json:"lockup_unlock_max_ratio"`
}

// DefaultCorpActionConfig 返回默认避雷阈值。
func DefaultCorpActionConfig() CorpActionConfig {
	return CorpActionConfig{
		RightsExitCutoffHour:         14,
		RightsExitCutoffMin:          30,
		DividendYieldThreshold:       0.025,
		DividendWindowDays:           2,
		DividendShortTermMaxHoldDays: 15,
		FaceValueMinPrice:            1.20,
		FaceValueTouchPrice:          1.00,
		LockupUnlockMaxRatio:         0.05,
	}
}

func withCorpActionDefaults(cfg CorpActionConfig) CorpActionConfig {
	def := DefaultCorpActionConfig()
	if cfg.RightsExitCutoffHour <= 0 || cfg.RightsExitCutoffHour > 23 {
		cfg.RightsExitCutoffHour = def.RightsExitCutoffHour
		cfg.RightsExitCutoffMin = def.RightsExitCutoffMin
	}
	if cfg.RightsExitCutoffMin < 0 || cfg.RightsExitCutoffMin > 59 {
		cfg.RightsExitCutoffMin = def.RightsExitCutoffMin
	}
	if cfg.DividendYieldThreshold <= 0 {
		cfg.DividendYieldThreshold = def.DividendYieldThreshold
	}
	if cfg.DividendWindowDays <= 0 {
		cfg.DividendWindowDays = def.DividendWindowDays
	}
	if cfg.DividendShortTermMaxHoldDays <= 0 {
		cfg.DividendShortTermMaxHoldDays = def.DividendShortTermMaxHoldDays
	}
	if cfg.FaceValueMinPrice <= 0 {
		cfg.FaceValueMinPrice = def.FaceValueMinPrice
	}
	if cfg.FaceValueTouchPrice <= 0 {
		cfg.FaceValueTouchPrice = def.FaceValueTouchPrice
	}
	if cfg.LockupUnlockMaxRatio <= 0 {
		cfg.LockupUnlockMaxRatio = def.LockupUnlockMaxRatio
	}
	return cfg
}

// CorporateActionInfo 是单只标的的盘前/盘中公司行动与监管雷区快照。
// 严守「没取到 != 0」与 Fail-Closed：
//   - DataVerified=false 表示当日公司行动源未核验，新买单默认硬拦截；
//   - 可选数值字段均为指针，nil 表示未知而非 0。
type CorporateActionInfo struct {
	Symbol       string    `json:"symbol"`
	DataVerified bool      `json:"data_verified"`
	AsOf         time.Time `json:"as_of,omitempty"`

	// 1. 配股（Rights Issue）
	HasRightsIssue            bool       `json:"has_rights_issue"`
	RightsRecordDate          *time.Time `json:"rights_record_date,omitempty"`
	RightsTradingDaysToRecord *int       `json:"rights_trading_days_to_record,omitempty"`

	// 2. 高红利税陷阱（High Dividend Tax Trap）
	DividendYield               *float64   `json:"dividend_yield,omitempty"`
	DividendRecordDate          *time.Time `json:"dividend_record_date,omitempty"`
	DividendTradingDaysToRecord *int       `json:"dividend_trading_days_to_record,omitempty"`

	// 3. 面值退市（Face-Value Delisting）
	CurrentPrice *float64 `json:"current_price,omitempty"`
	Low10D       *float64 `json:"low_10d,omitempty"`

	// 4. 大额解禁与监管问询/立案调查
	LockupUnlockRatio5D *float64 `json:"lockup_unlock_ratio_5d,omitempty"`
	RegulatoryInquiry   bool     `json:"regulatory_inquiry"`
	UnderInvestigation  bool     `json:"under_investigation"`
	Note                string   `json:"note,omitempty"`
}

// CorpActionAlert 是一条具体的公司行动避雷告警或强制处置指令。
type CorpActionAlert struct {
	Symbol         string             `json:"symbol"`
	Reason         CorpActionReason   `json:"reason"`
	Action         CorpActionSeverity `json:"action"`
	Message        string             `json:"message"`
	MustExitBefore *time.Time         `json:"must_exit_before,omitempty"`
}

// CorpActionDecision 是单笔委托的事前公司行动校验结论。
type CorpActionDecision struct {
	Allowed bool              `json:"allowed"`
	Reason  CorpActionReason  `json:"reason,omitempty"`
	Message string            `json:"message,omitempty"`
	Alerts  []CorpActionAlert `json:"alerts,omitempty"`
}

// CorpActionCheckInput 是事前公司行动校验的入参。
type CorpActionCheckInput struct {
	Symbol           string    `json:"symbol"`
	Side             Side      `json:"side"`
	Price            float64   `json:"price"`
	Low10D           *float64  `json:"low_10d,omitempty"`
	ExpectedHoldDays *int      `json:"expected_hold_days,omitempty"`
	Now              time.Time `json:"now"`
}

// PreOpenReport 是盘前（如 08:30）全量持仓与观察池扫描报告。
type PreOpenReport struct {
	ScannedAt   time.Time                    `json:"scanned_at"`
	ForceExits  []CorpActionAlert            `json:"force_exits,omitempty"`
	BlockedBuys map[string][]CorpActionAlert `json:"blocked_buys,omitempty"`
	Warnings    []CorpActionAlert            `json:"warnings,omitempty"`
}

// CorporateActionGuard 是 Fail-Closed 盘前/事前公司行动与监管雷区过滤器。并发安全。
type CorporateActionGuard struct {
	mu    sync.RWMutex
	cfg   CorpActionConfig
	cal   *tradecal.Calendar
	infos map[string]CorporateActionInfo
}

// NewCorporateActionGuard 创建公司行动避雷器。
func NewCorporateActionGuard(cfg CorpActionConfig) *CorporateActionGuard {
	return &CorporateActionGuard{
		cfg:   withCorpActionDefaults(cfg),
		cal:   tradecal.Default,
		infos: map[string]CorporateActionInfo{},
	}
}

// Update 写入或更新单只标的的公司行动快照。
func (g *CorporateActionGuard) Update(info CorporateActionInfo) {
	sym := normalizeCorpSymbol(info.Symbol)
	if sym == "" {
		return
	}
	info.Symbol = sym
	g.mu.Lock()
	defer g.mu.Unlock()
	g.infos[sym] = info
}

// ReplaceAll 原子替换全量公司行动快照（通常在盘前 08:30 刷新后调用）。
func (g *CorporateActionGuard) ReplaceAll(list []CorporateActionInfo) {
	next := make(map[string]CorporateActionInfo, len(list))
	for _, info := range list {
		sym := normalizeCorpSymbol(info.Symbol)
		if sym == "" {
			continue
		}
		info.Symbol = sym
		next[sym] = info
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.infos = next
}

// Get 读取单只标的的公司行动快照。
func (g *CorporateActionGuard) Get(rawSym string) (CorporateActionInfo, bool) {
	sym := normalizeCorpSymbol(rawSym)
	g.mu.RLock()
	defer g.mu.RUnlock()
	info, ok := g.infos[sym]
	return info, ok
}

// CheckPreTrade 基于内存快照执行事前公司行动校验（Fail-Closed：买单找不到记录或未核验一律拒单）。
func (g *CorporateActionGuard) CheckPreTrade(in CorpActionCheckInput) CorpActionDecision {
	sym := normalizeCorpSymbol(in.Symbol)
	g.mu.RLock()
	info, ok := g.infos[sym]
	cfg := g.cfg
	cal := g.cal
	g.mu.RUnlock()

	if !ok {
		return CheckCorporateAction(nil, sym, in.Side, in.Price, in.Low10D, in.ExpectedHoldDays, in.Now, cfg, cal)
	}
	return CheckCorporateAction(&info, sym, in.Side, in.Price, in.Low10D, in.ExpectedHoldDays, in.Now, cfg, cal)
}

// CheckHolding 检查单只现有持仓是否触发强制清仓（如配股登记日 14:30 前）或雷区告警。
func (g *CorporateActionGuard) CheckHolding(h Holding, now time.Time) []CorpActionAlert {
	if h.Quantity <= 0 {
		return nil
	}
	sym := normalizeCorpSymbol(h.Symbol)
	g.mu.RLock()
	info, ok := g.infos[sym]
	cfg := g.cfg
	cal := g.cal
	g.mu.RUnlock()

	if !ok || !info.DataVerified {
		return []CorpActionAlert{{
			Symbol:  sym,
			Reason:  CorpActionUnverified,
			Action:  CorpActionWarn,
			Message: "持仓标的公司行动数据未核验，请人工确认是否存在配股/停牌/监管雷区",
		}}
	}

	var alerts []CorpActionAlert

	// 1. 配股强制清仓（股权登记日 14:30 前必须退出，避免未缴款自动暴亏 15%+）
	if info.HasRightsIssue {
		days, known := tradingDaysToRecord(cal, now, info.RightsTradingDaysToRecord, info.RightsRecordDate)
		cutoff := rightsExitCutoff(now, info.RightsRecordDate, days, cfg)
		switch {
		case !known:
			alerts = append(alerts, CorpActionAlert{
				Symbol:         sym,
				Reason:         CorpActionRightsIssue,
				Action:         CorpActionForceExit,
				Message:        "持仓存在配股但股权登记日未知（Fail-Closed），请立即核查并强制清仓",
				MustExitBefore: cutoff,
			})
		case days == 0:
			msg := fmt.Sprintf("配股股权登记日当日：必须在 %02d:%02d 前强制清仓（避免未缴款除权暴亏）", cfg.RightsExitCutoffHour, cfg.RightsExitCutoffMin)
			if cutoff != nil && !now.In(tradecal.Shanghai()).Before(*cutoff) {
				msg = fmt.Sprintf("配股股权登记日已达/超过 %02d:%02d 截止线：立即强制清仓", cfg.RightsExitCutoffHour, cfg.RightsExitCutoffMin)
			}
			alerts = append(alerts, CorpActionAlert{
				Symbol:         sym,
				Reason:         CorpActionRightsIssue,
				Action:         CorpActionForceExit,
				Message:        msg,
				MustExitBefore: cutoff,
			})
		case days > 0:
			alerts = append(alerts, CorpActionAlert{
				Symbol:         sym,
				Reason:         CorpActionRightsIssue,
				Action:         CorpActionWarn,
				Message:        fmt.Sprintf("持仓将于 %d 个交易日后进入配股股权登记日，须在登记日 %02d:%02d 前清仓", days, cfg.RightsExitCutoffHour, cfg.RightsExitCutoffMin),
				MustExitBefore: cutoff,
			})
		}
	}

	// 2. 持仓面值退市风险提示
	effPrice := 0.0
	if info.CurrentPrice != nil {
		effPrice = *info.CurrentPrice
	} else if h.MarketValue > 0 && h.Quantity > 0 {
		effPrice = h.MarketValue / float64(h.Quantity)
	}
	if effPrice > 0 && effPrice < cfg.FaceValueMinPrice-1e-9 {
		alerts = append(alerts, CorpActionAlert{
			Symbol:  sym,
			Reason:  CorpActionFaceValueDelist,
			Action:  CorpActionWarn,
			Message: fmt.Sprintf("持仓面值退市预警：现价 %.2f 元低于 %.2f 元红线", effPrice, cfg.FaceValueMinPrice),
		})
	} else if info.Low10D != nil && *info.Low10D < cfg.FaceValueTouchPrice-1e-9 {
		alerts = append(alerts, CorpActionAlert{
			Symbol:  sym,
			Reason:  CorpActionFaceValueDelist,
			Action:  CorpActionWarn,
			Message: fmt.Sprintf("持仓面值退市预警：近 10 日最低价 %.2f 元低于 %.2f 元面值", *info.Low10D, cfg.FaceValueTouchPrice),
		})
	}

	// 3. 持仓大额解禁/问询/立案预警
	if info.LockupUnlockRatio5D != nil && *info.LockupUnlockRatio5D > cfg.LockupUnlockMaxRatio+1e-9 {
		alerts = append(alerts, CorpActionAlert{
			Symbol:  sym,
			Reason:  CorpActionLockupUnlock,
			Action:  CorpActionWarn,
			Message: fmt.Sprintf("持仓未来 5 个交易日大额解禁占比 %.2f%%（>%.1f%%）", *info.LockupUnlockRatio5D*100, cfg.LockupUnlockMaxRatio*100),
		})
	}
	if info.UnderInvestigation {
		alerts = append(alerts, CorpActionAlert{
			Symbol:  sym,
			Reason:  CorpActionInvestigation,
			Action:  CorpActionWarn,
			Message: "持仓标的被立案调查，请评估立即止损退出",
		})
	}
	if info.RegulatoryInquiry {
		alerts = append(alerts, CorpActionAlert{
			Symbol:  sym,
			Reason:  CorpActionRegulatoryInquiry,
			Action:  CorpActionWarn,
			Message: "持仓标的收到交易所问询函/关注函，请严密跟踪",
		})
	}
	return alerts
}

// ScanPreOpen 执行盘前（如 08:30）持仓与观察池全量扫雷。
// - 持仓命中配股登记日 -> 进入 ForceExits（要求 14:30 前清仓）；
// - 观察池标的命中任意买单雷区 -> 进入 BlockedBuys（当日硬禁买）。
func (g *CorporateActionGuard) ScanPreOpen(holdings map[string]Holding, watchlist []string, now time.Time) PreOpenReport {
	rep := PreOpenReport{
		ScannedAt:   now,
		BlockedBuys: map[string][]CorpActionAlert{},
	}
	for _, h := range holdings {
		for _, a := range g.CheckHolding(h, now) {
			if a.Action == CorpActionForceExit {
				rep.ForceExits = append(rep.ForceExits, a)
			} else {
				rep.Warnings = append(rep.Warnings, a)
			}
		}
	}
	for _, rawSym := range watchlist {
		sym := normalizeCorpSymbol(rawSym)
		if sym == "" {
			continue
		}
		// 盘前观察池按短线保守视角扫雷（ExpectedHoldDays=nil，按 Fail-Closed 捕获高红利税等全部买单雷区）。
		var price float64
		if info, ok := g.Get(sym); ok && info.CurrentPrice != nil {
			price = *info.CurrentPrice
		}
		d := g.CheckPreTrade(CorpActionCheckInput{
			Symbol: sym,
			Side:   Buy,
			Price:  price,
			Now:    now,
		})
		if !d.Allowed {
			rep.BlockedBuys[sym] = d.Alerts
		}
	}
	return rep
}

// CheckCorporateAction 是无状态的事前公司行动校验纯函数，供 CorporateActionGuard 与 R03 规则链共用。
// 卖出永远放行（绝不因雷区或数据缺失困住卖出通道）；买入严格 Fail-Closed。
func CheckCorporateAction(
	info *CorporateActionInfo,
	sym string,
	side Side,
	orderPrice float64,
	quoteLow10D *float64,
	holdDays *int,
	now time.Time,
	cfg CorpActionConfig,
	cal *tradecal.Calendar,
) CorpActionDecision {
	if side != Buy {
		return CorpActionDecision{Allowed: true}
	}
	cfg = withCorpActionDefaults(cfg)
	if cal == nil {
		cal = tradecal.Default
	}
	sym = normalizeCorpSymbol(sym)

	// Fail-Closed：未核验或缺失公司行动快照时，禁止买入。
	if info == nil || !info.DataVerified {
		msg := "公司行动数据未核验（Fail-Closed），禁止买入"
		a := CorpActionAlert{Symbol: sym, Reason: CorpActionUnverified, Action: CorpActionBlockBuy, Message: msg}
		return CorpActionDecision{Allowed: false, Reason: CorpActionUnverified, Message: msg, Alerts: []CorpActionAlert{a}}
	}
	// Fail-Closed：快照代码与委托代码不匹配时，严禁误用他股核验状态与价格。
	if info.Symbol != "" && normalizeCorpSymbol(info.Symbol) != sym {
		msg := fmt.Sprintf("公司行动快照代码 %s 与委托代码 %s 不匹配（Fail-Closed），禁止买入", normalizeCorpSymbol(info.Symbol), sym)
		a := CorpActionAlert{Symbol: sym, Reason: CorpActionUnverified, Action: CorpActionBlockBuy, Message: msg}
		return CorpActionDecision{Allowed: false, Reason: CorpActionUnverified, Message: msg, Alerts: []CorpActionAlert{a}}
	}

	var alerts []CorpActionAlert

	// 1. 配股：登记日及之前硬禁新买入（登记日已过则不再拦截）。
	if info.HasRightsIssue {
		days, known := tradingDaysToRecord(cal, now, info.RightsTradingDaysToRecord, info.RightsRecordDate)
		if !known {
			alerts = append(alerts, CorpActionAlert{
				Symbol:  sym,
				Reason:  CorpActionRightsIssue,
				Action:  CorpActionBlockBuy,
				Message: "配股公告生效但股权登记日未知（Fail-Closed），严禁买入",
			})
		} else if days >= 0 {
			alerts = append(alerts, CorpActionAlert{
				Symbol:  sym,
				Reason:  CorpActionRightsIssue,
				Action:  CorpActionBlockBuy,
				Message: fmt.Sprintf("配股雷区（距股权登记日 %d 个交易日），严禁新买入", days),
			})
		}
	}

	// 2. 高红利税陷阱：股息率 > 2.5% 且距股权登记日 0–2 个交易日内，拦截短线策略（HoldDays <= 15 或未知）。
	if info.DividendYield != nil && *info.DividendYield > cfg.DividendYieldThreshold+1e-9 {
		days, known := tradingDaysToRecord(cal, now, info.DividendTradingDaysToRecord, info.DividendRecordDate)
		if known && days >= 0 && days <= cfg.DividendWindowDays {
			if holdDays == nil {
				alerts = append(alerts, CorpActionAlert{
					Symbol: sym,
					Reason: CorpActionHighDivTax,
					Action: CorpActionBlockBuy,
					Message: fmt.Sprintf("高红利税陷阱：股息率 %.2f%%（>%.1f%%）且距登记日 %d 个交易日，预计持股周期未知（Fail-Closed）禁止买入",
						*info.DividendYield*100, cfg.DividendYieldThreshold*100, days),
				})
			} else if *holdDays <= cfg.DividendShortTermMaxHoldDays {
				alerts = append(alerts, CorpActionAlert{
					Symbol: sym,
					Reason: CorpActionHighDivTax,
					Action: CorpActionBlockBuy,
					Message: fmt.Sprintf("高红利税陷阱：股息率 %.2f%%（>%.1f%%）且距登记日 %d 个交易日，短线策略持股 %d 日（≤%d日，面临20%%红利税）禁止买入",
						*info.DividendYield*100, cfg.DividendYieldThreshold*100, days, *holdDays, cfg.DividendShortTermMaxHoldDays),
				})
			}
		}
	}

	// 3. 面值退市：现价 < 1.20 元 或 近 10 日最低价 < 1.00 元，硬禁买入。
	// 取盘前快照与实时行情/委托价两者中的更严（更低）值，防止盘中急跌跌破 1.20 / 1.00 被盘前快照掩盖。
	var effPrice float64
	switch {
	case info.CurrentPrice != nil && *info.CurrentPrice <= 0:
		// 显式传入非正价格时保持 Fail-Closed，不用其他价格覆盖。
		effPrice = 0
	case info.CurrentPrice != nil && orderPrice > 0:
		effPrice = math.Min(*info.CurrentPrice, orderPrice)
	case info.CurrentPrice != nil:
		effPrice = *info.CurrentPrice
	default:
		effPrice = orderPrice
	}
	var effLow10D *float64
	switch {
	case info.Low10D != nil && quoteLow10D != nil:
		m := math.Min(*info.Low10D, *quoteLow10D)
		effLow10D = &m
	case info.Low10D != nil:
		effLow10D = info.Low10D
	default:
		effLow10D = quoteLow10D
	}
	if effPrice <= 0 {
		alerts = append(alerts, CorpActionAlert{
			Symbol:  sym,
			Reason:  CorpActionFaceValueDelist,
			Action:  CorpActionBlockBuy,
			Message: "面值退市校验失败：标的现价缺失（Fail-Closed），禁止买入",
		})
	} else if effPrice < cfg.FaceValueMinPrice-1e-9 {
		alerts = append(alerts, CorpActionAlert{
			Symbol:  sym,
			Reason:  CorpActionFaceValueDelist,
			Action:  CorpActionBlockBuy,
			Message: fmt.Sprintf("面值退市雷区：现价 %.2f 元低于 %.2f 元安全线，禁止买入", effPrice, cfg.FaceValueMinPrice),
		})
	}
	if effLow10D != nil && *effLow10D < cfg.FaceValueTouchPrice-1e-9 {
		alerts = append(alerts, CorpActionAlert{
			Symbol:  sym,
			Reason:  CorpActionFaceValueDelist,
			Action:  CorpActionBlockBuy,
			Message: fmt.Sprintf("面值退市雷区：近 10 日触及 %.2f 元（低于 %.2f 元面值），禁止买入", *effLow10D, cfg.FaceValueTouchPrice),
		})
	}

	// 4. 未来 5 交易日大额解禁 > 5% / 监管问询 / 立案调查：硬禁买入。
	if info.LockupUnlockRatio5D != nil && *info.LockupUnlockRatio5D > cfg.LockupUnlockMaxRatio+1e-9 {
		alerts = append(alerts, CorpActionAlert{
			Symbol:  sym,
			Reason:  CorpActionLockupUnlock,
			Action:  CorpActionBlockBuy,
			Message: fmt.Sprintf("大额解禁雷区：未来 5 个交易日解禁占比 %.2f%% 超过 %.1f%%，禁止买入", *info.LockupUnlockRatio5D*100, cfg.LockupUnlockMaxRatio*100),
		})
	}
	if info.UnderInvestigation {
		alerts = append(alerts, CorpActionAlert{
			Symbol:  sym,
			Reason:  CorpActionInvestigation,
			Action:  CorpActionBlockBuy,
			Message: "监管雷区：标的处于立案调查期，禁止买入",
		})
	}
	if info.RegulatoryInquiry {
		alerts = append(alerts, CorpActionAlert{
			Symbol:  sym,
			Reason:  CorpActionRegulatoryInquiry,
			Action:  CorpActionBlockBuy,
			Message: "监管雷区：标的收到交易所问询函/关注函，禁止买入",
		})
	}

	if len(alerts) > 0 {
		return CorpActionDecision{
			Allowed: false,
			Reason:  alerts[0].Reason,
			Message: alerts[0].Message,
			Alerts:  alerts,
		}
	}
	return CorpActionDecision{Allowed: true}
}

func normalizeCorpSymbol(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if s, err := symbol.Parse(raw); err == nil {
		return s.Tongdaxin()
	}
	return strings.ToUpper(raw)
}

func rightsExitCutoff(now time.Time, recordDate *time.Time, daysToRecord int, cfg CorpActionConfig) *time.Time {
	loc := tradecal.Shanghai()
	var base time.Time
	switch {
	case recordDate != nil && !recordDate.IsZero():
		base = recordDate.In(loc)
	case daysToRecord == 0 && !now.IsZero():
		base = now.In(loc)
	default:
		return nil
	}
	t := time.Date(base.Year(), base.Month(), base.Day(), cfg.RightsExitCutoffHour, cfg.RightsExitCutoffMin, 0, 0, loc)
	return &t
}

// tradingDaysToRecord 计算从 now 到股权登记日的交易日差（0=当日，>0=未来N个交易日，<0=已过）。
func tradingDaysToRecord(cal *tradecal.Calendar, now time.Time, explicitDays *int, recordDate *time.Time) (int, bool) {
	if explicitDays != nil {
		return *explicitDays, true
	}
	if recordDate == nil || recordDate.IsZero() || now.IsZero() {
		return 0, false
	}
	loc := tradecal.Shanghai()
	a := now.In(loc)
	b := recordDate.In(loc)
	from := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, loc)
	to := time.Date(b.Year(), b.Month(), b.Day(), 0, 0, 0, 0, loc)
	if from.Equal(to) {
		return 0, true
	}
	isOpen := func(d time.Time) bool {
		if cal != nil {
			if open, err := cal.Open(d); err == nil {
				return open
			}
		}
		wd := d.Weekday()
		return wd != time.Saturday && wd != time.Sunday
	}
	if to.After(from) {
		count := 0
		for d := from.AddDate(0, 0, 1); !d.After(to); d = d.AddDate(0, 0, 1) {
			if isOpen(d) {
				count++
			}
		}
		return count, true
	}
	count := 0
	for d := from.AddDate(0, 0, -1); !d.Before(to); d = d.AddDate(0, 0, -1) {
		if isOpen(d) {
			count--
		}
	}
	return count, true
}
