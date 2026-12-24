package biz

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"server/pkg/tradecal"
)

const (
	// SymbolGC001 上交所 1 天期国债逆回购（10 万元整数倍起借）。
	SymbolGC001 = "204001.SH"
	// SymbolR001 深交所 1 天期国债逆回购（1 千元整数倍起借）。
	SymbolR001 = "131810.SZ"

	GC001MinUnitCNY  = 100_000.0
	R001MinUnitCNY   = 1_000.0
	RepoFaceValueCNY = 100.0 // 债券逆回购每张面值 100 元（100k = 1000 张，1k = 10 张）
	DefaultRepoFee   = 1e-5  // 国债逆回购标准费率：十万分之一（0.001%）
)

// CashRepoConfig 配置 14:52–15:25 尾盘自动国债逆回购策略。
// 默认 DryRun=true（SIM/干跑安全），绝不在未显式开启时触碰实盘柜台。
type CashRepoConfig struct {
	Enabled             bool    `json:"enabled"`
	DryRun              bool    `json:"dry_run"`
	Account             string  `json:"account"`                // SIM / LIVE
	ReserveBufferCNY    float64 `json:"reserve_buffer_cny"`     // 最低预留现金（元）
	ReserveBufferPct    float64 `json:"reserve_buffer_pct"`     // 预留现金比例 [0, 1)
	MinNetAnnualizedPct float64 `json:"min_net_annualized_pct"` // 扣费后最低年化净收益阈值（%）
	FeeRate             float64 `json:"fee_rate"`               // 默认 1e-5
	StartHour           int     `json:"start_hour"`             // 默认 14
	StartMinute         int     `json:"start_minute"`           // 默认 52
	EndHour             int     `json:"end_hour"`               // 默认 15
	EndMinute           int     `json:"end_minute"`             // 默认 25
}

// DefaultCashRepoConfig 返回安全默认配置（14:52–15:25，DryRun=true，1e-5 费率）。
func DefaultCashRepoConfig() CashRepoConfig {
	return CashRepoConfig{
		Enabled:             true,
		DryRun:              true,
		Account:             "SIM",
		ReserveBufferCNY:    5_000.0,
		ReserveBufferPct:    0.02,
		MinNetAnnualizedPct: 0.50,
		FeeRate:             DefaultRepoFee,
		StartHour:           14,
		StartMinute:         52,
		EndHour:             15,
		EndMinute:           25,
	}
}

func (c CashRepoConfig) norm() CashRepoConfig {
	if c.Account == "" {
		c.Account = "SIM"
	}
	if c.FeeRate <= 0 {
		c.FeeRate = DefaultRepoFee
	}
	if c.StartHour == 0 && c.StartMinute == 0 {
		c.StartHour, c.StartMinute = 14, 52
	}
	if c.EndHour == 0 && c.EndMinute == 0 {
		c.EndHour, c.EndMinute = 15, 25
	}
	if c.ReserveBufferCNY < 0 {
		c.ReserveBufferCNY = 0
	}
	if c.ReserveBufferPct < 0 || c.ReserveBufferPct >= 1 {
		c.ReserveBufferPct = 0.02
	}
	return c
}

// RepoQuotes 是逆回购实时年化利率快照（%）。
// 严守「没取到 ≠ 0」：取数失败或缺失必须置 nil，绝不填 0。
type RepoQuotes struct {
	GC001RatePct *float64 `json:"gc001_rate_pct,omitempty"` // 204001.SH 买一/最新年化利率（%）
	R001RatePct  *float64 `json:"r001_rate_pct,omitempty"`  // 131810.SZ 买一/最新年化利率（%）
	// InterestDaysOverride 仅在需要覆盖交易日历（如临时节假日调整）时使用；<=0 则自动用 tradecal 计算。
	InterestDaysOverride int `json:"interest_days_override,omitempty"`
}

// RepoLeg 描述拆解后的单笔逆回购委托计划。
type RepoLeg struct {
	ClientOrderID      string  `json:"client_order_id"`
	Symbol             string  `json:"symbol"`
	Side               string  `json:"side"`                // 逆回购出借现金方向恒为 "sell"
	GrossRatePct       float64 `json:"gross_rate_pct"`      // 报价年化利率（%）
	NetAnnualizedPct   float64 `json:"net_annualized_pct"`  // 扣 1e-5 手续费后的等效年化净收益（%）
	InterestDays       int     `json:"interest_days"`       // 实际计息天数（周四/节前自动乘数）
	NotionalCNY        float64 `json:"notional_cny"`        // 出借本金（204001.SH 为 10 万整倍，131810.SZ 为 1 千整倍）
	OrderVolume        int     `json:"order_volume"`        // 张数（面值 100 元/张）
	EstimatedGrossCNY  float64 `json:"estimated_gross_cny"` // 预计毛利息（元）
	EstimatedFeeCNY    float64 `json:"estimated_fee_cny"`   // 预计手续费（元）
	EstimatedNetProfit float64 `json:"estimated_net_cny"`   // 预计净收益（元）
}

// RepoPlanResult 描述单次 14:52–15:25 尾盘逆回购评估与（若非 DryRun）执行结果。
type RepoPlanResult struct {
	TradeDate      string    `json:"trade_date"`
	Account        string    `json:"account"`
	DryRun         bool      `json:"dry_run"`
	Executed       bool      `json:"executed"`
	SkippedReason  string    `json:"skipped_reason,omitempty"`
	AvailableCash  float64   `json:"available_cash"`
	ReserveBuffer  float64   `json:"reserve_buffer"`
	DeployableCash float64   `json:"deployable_cash"`
	InterestDays   int       `json:"interest_days"`
	Legs           []RepoLeg `json:"legs,omitempty"`
	TotalNotional  float64   `json:"total_notional"`
	TotalNetProfit float64   `json:"total_net_profit"`
}

// RepoOrderSubmitter 是逆回购真实下单端口（DryRun=false 且非 SIM 时才会调用）。
type RepoOrderSubmitter interface {
	SubmitRepoOrder(ctx context.Context, account string, leg RepoLeg) (string, error)
}

// CashRepoManager 管理尾盘 14:52–15:25 闲置现金国债逆回购规划与防重执行。
type CashRepoManager struct {
	mu       sync.Mutex
	cfg      CashRepoConfig
	cal      *tradecal.Calendar
	executed map[string]bool // key: account|YYYY-MM-DD|symbol
}

func NewCashRepoManager(cfg CashRepoConfig) *CashRepoManager {
	return &CashRepoManager{
		cfg:      cfg.norm(),
		cal:      tradecal.Default,
		executed: map[string]bool{},
	}
}

// Config 返回当前逆回购配置副本。
func (m *CashRepoManager) Config() CashRepoConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// UpdateConfig 更新逆回购运行配置（线程安全）。
func (m *CashRepoManager) UpdateConfig(cfg CashRepoConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg = cfg.norm()
}

// IsInRepoWindow 判断给定时刻是否落在交易日 14:52–15:25（上海时间）逆回购窗口内。
// 严守 tradecal fail-closed 纪律：日历不可查询或非交易日一律返回 false，绝不猜测。
func (m *CashRepoManager) IsInRepoWindow(now time.Time) bool {
	sh := now.In(tradecal.Shanghai())
	if m.cal != nil {
		ok, err := m.cal.Open(sh)
		if err != nil || !ok {
			return false
		}
	} else if sh.Weekday() == time.Saturday || sh.Weekday() == time.Sunday {
		return false
	}
	mins := sh.Hour()*60 + sh.Minute()
	start := m.cfg.StartHour*60 + m.cfg.StartMinute
	end := m.cfg.EndHour*60 + m.cfg.EndMinute
	return mins >= start && mins <= end
}

// InterestDays 计算 A 股 1 天期国债逆回购实际占款计息天数（2017 新规：T+1 交收至 T+2 可取之间的自然日数）。
// 周一至周三正常为 1 天；周四正常为 3 天（周五交收、周一可取）；遇法定节假日自动包含全部休市自然日。
func (m *CashRepoManager) InterestDays(now time.Time) int {
	sh := now.In(tradecal.Shanghai())
	day := time.Date(sh.Year(), sh.Month(), sh.Day(), 0, 0, 0, 0, tradecal.Shanghai())
	if m.cal != nil {
		t1, err1 := m.cal.NextOpen(day)
		if err1 == nil {
			t2, err2 := m.cal.NextOpen(t1)
			if err2 == nil {
				days := int(math.Round(t2.Sub(t1).Hours() / 24))
				if days >= 1 {
					return days
				}
			}
		}
	}
	// 日历覆盖范围外回退常规周四 3 天规则
	if day.Weekday() == time.Thursday {
		return 3
	}
	return 1
}

// NetAnnualizedYieldPct 计算扣除手续费（默认 1e-5）后的等效年化净收益率（%）。
// 公式：NetYield% = GrossRate% - (feeRate * 365 / interestDays) * 100。
func NetAnnualizedYieldPct(grossRatePct float64, interestDays int, feeRate float64) float64 {
	if interestDays <= 0 {
		interestDays = 1
	}
	if feeRate <= 0 {
		feeRate = DefaultRepoFee
	}
	feeAnnualizedPct := (feeRate * 365.0 / float64(interestDays)) * 100.0
	return grossRatePct - feeAnnualizedPct
}

// Plan 依据可用资金、预留缓冲、GC001/R-001 实时报价与计息天数生成最优出借组合。
// 不产生任何副作用，可在任意时段干跑预览；Execute 会在窗口内按 DryRun/SIM 纪律执行。
func (m *CashRepoManager) Plan(now time.Time, availableCash float64, quotes RepoQuotes) RepoPlanResult {
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()
	sh := now.In(tradecal.Shanghai())
	tradeDate := sh.Format("2006-01-02")
	interestDays := quotes.InterestDaysOverride
	if interestDays <= 0 {
		interestDays = m.InterestDays(now)
	}
	if math.IsNaN(availableCash) || math.IsInf(availableCash, 0) || availableCash < 0 {
		return RepoPlanResult{
			TradeDate:     tradeDate,
			Account:       cfg.Account,
			DryRun:        cfg.DryRun || cfg.Account == "SIM",
			SkippedReason: "invalid_available_cash",
			InterestDays:  interestDays,
		}
	}
	reserve := math.Max(cfg.ReserveBufferCNY, availableCash*cfg.ReserveBufferPct)
	deployable := availableCash - reserve
	if deployable < 0 {
		deployable = 0
	}

	res := RepoPlanResult{
		TradeDate:      tradeDate,
		Account:        cfg.Account,
		DryRun:         cfg.DryRun || cfg.Account == "SIM",
		AvailableCash:  round2(availableCash),
		ReserveBuffer:  round2(reserve),
		DeployableCash: round2(deployable),
		InterestDays:   interestDays,
	}

	if !cfg.Enabled {
		res.SkippedReason = "cash_repo_disabled"
		return res
	}
	if !m.IsInRepoWindow(now) {
		res.SkippedReason = "outside_repo_window"
		return res
	}
	if deployable < R001MinUnitCNY {
		res.SkippedReason = "insufficient_idle_cash"
		return res
	}
	if quotes.GC001RatePct == nil && quotes.R001RatePct == nil {
		res.SkippedReason = "quotes_unavailable"
		return res
	}

	gcOK := false
	gcNet := math.Inf(-1)
	if quotes.GC001RatePct != nil && !math.IsNaN(*quotes.GC001RatePct) && !math.IsInf(*quotes.GC001RatePct, 0) && *quotes.GC001RatePct > 0 {
		gcNet = NetAnnualizedYieldPct(*quotes.GC001RatePct, interestDays, cfg.FeeRate)
		gcOK = gcNet > 0 && gcNet >= cfg.MinNetAnnualizedPct
	}
	r001OK := false
	r001Net := math.Inf(-1)
	if quotes.R001RatePct != nil && !math.IsNaN(*quotes.R001RatePct) && !math.IsInf(*quotes.R001RatePct, 0) && *quotes.R001RatePct > 0 {
		r001Net = NetAnnualizedYieldPct(*quotes.R001RatePct, interestDays, cfg.FeeRate)
		r001OK = r001Net > 0 && r001Net >= cfg.MinNetAnnualizedPct
	}

	if !gcOK && !r001OK {
		res.SkippedReason = "net_yield_below_threshold"
		return res
	}

	remaining := deployable
	makeLeg := func(sym string, grossPct, netPct, notional float64) RepoLeg {
		grossAmt := notional * (grossPct / 100.0) * (float64(interestDays) / 365.0)
		feeAmt := notional * cfg.FeeRate
		netAmt := grossAmt - feeAmt
		return RepoLeg{
			ClientOrderID:      fmt.Sprintf("repo:%s:%s:%s", cfg.Account, tradeDate, sym),
			Symbol:             sym,
			Side:               "sell",
			GrossRatePct:       grossPct,
			NetAnnualizedPct:   math.Round(netPct*10000) / 10000,
			InterestDays:       interestDays,
			NotionalCNY:        notional,
			OrderVolume:        int(math.Round(notional / RepoFaceValueCNY)),
			EstimatedGrossCNY:  round2(grossAmt),
			EstimatedFeeCNY:    round2(feeAmt),
			EstimatedNetProfit: round2(netAmt),
		}
	}

	// 净收益比较：
	// - 若 GC001 可用且净收益 >= R-001（或 R-001 不可用），先按 10 万整倍配给 204001.SH，
	//   零头（>= 1 千）若 R-001 同样盈利则顺延配给 131810.SZ，最大化闲置现金利用率；
	// - 若 R-001 净收益严格高于 GC001，则全部按 1 千整倍配给 131810.SZ。
	if gcOK && (!r001OK || gcNet >= r001Net) && remaining >= GC001MinUnitCNY {
		shNotional := math.Floor(remaining/GC001MinUnitCNY) * GC001MinUnitCNY
		if shNotional >= GC001MinUnitCNY {
			res.Legs = append(res.Legs, makeLeg(SymbolGC001, *quotes.GC001RatePct, gcNet, shNotional))
			remaining -= shNotional
		}
	}
	if r001OK && remaining >= R001MinUnitCNY {
		szNotional := math.Floor(remaining/R001MinUnitCNY) * R001MinUnitCNY
		if szNotional >= R001MinUnitCNY {
			res.Legs = append(res.Legs, makeLeg(SymbolR001, *quotes.R001RatePct, r001Net, szNotional))
			remaining -= szNotional
		}
	}

	if len(res.Legs) == 0 {
		res.SkippedReason = "below_minimum_lot"
		return res
	}
	for _, leg := range res.Legs {
		res.TotalNotional += leg.NotionalCNY
		res.TotalNetProfit = round2(res.TotalNetProfit + leg.EstimatedNetProfit)
	}
	return res
}

// Execute 执行一次尾盘逆回购规划：
//   - DryRun=true 或 Account=="SIM" 时严格安全干跑，不触碰实盘下单口；
//   - 实盘模式下按 (account, tradeDate, symbol) 幂等防重，避免 14:52–15:25 轮询重复出借。
func (m *CashRepoManager) Execute(ctx context.Context, now time.Time, availableCash float64, quotes RepoQuotes, submitter RepoOrderSubmitter) (RepoPlanResult, error) {
	plan := m.Plan(now, availableCash, quotes)
	if plan.SkippedReason != "" || len(plan.Legs) == 0 {
		return plan, nil
	}
	if plan.DryRun || submitter == nil {
		plan.Executed = false
		return plan, nil
	}

	m.mu.Lock()
	var toSubmit []RepoLeg
	for _, leg := range plan.Legs {
		key := fmt.Sprintf("%s|%s|%s", plan.Account, plan.TradeDate, leg.Symbol)
		if !m.executed[key] {
			toSubmit = append(toSubmit, leg)
		}
	}
	m.mu.Unlock()

	if len(toSubmit) == 0 {
		plan.SkippedReason = "already_executed_today"
		return plan, nil
	}

	for _, leg := range toSubmit {
		if _, err := submitter.SubmitRepoOrder(ctx, plan.Account, leg); err != nil {
			return plan, err
		}
		m.mu.Lock()
		m.executed[fmt.Sprintf("%s|%s|%s", plan.Account, plan.TradeDate, leg.Symbol)] = true
		m.mu.Unlock()
	}
	plan.Executed = true
	return plan, nil
}
