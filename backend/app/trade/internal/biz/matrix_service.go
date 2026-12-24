package biz

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"server/pkg/allocation"
	"server/pkg/risk"
	"server/pkg/tradecal"
)

// PortfolioSnapshot 是 MatrixService 从交易引擎/服务读取的只读账户与通道事实。
// 所有实时金额字段采用可空指针，严守「没取到 != 0」。
type PortfolioSnapshot struct {
	Account         string
	Equity          *float64
	Cash            *float64
	OpenHalted      bool
	HaltReason      string
	MacroMaxPos     *float64
	Positions       []Position
	Orders          []Order
	BrokerChannel   string
	BrokerConnected *bool
}

// PortfolioReader 解耦 MatrixService 与具体服务实现（供 desk.go 适配器注入 TradeService）。
type PortfolioReader interface {
	ReadPortfolio(ctx context.Context, account string) (PortfolioSnapshot, error)
}

// MatrixQuery 定义 GET /api/trade/matrix 的查询参数。
type MatrixQuery struct {
	Account     string
	RegimeStage string
	CrisisTier  int
}

// MatrixSnapshot 是 GET /api/trade/matrix 的完整响应体。
type MatrixSnapshot struct {
	Account           string                       `json:"account"`
	AsOf              time.Time                    `json:"as_of"`
	DataStatus        string                       `json:"data_status"` // "verified" / "partial_unverified"
	Budget            allocation.LayerBudgetResult `json:"budget"`
	ActiveAllocation  *allocation.RebalanceResult  `json:"active_allocation,omitempty"`
	ETFRotationMode   string                       `json:"etf_rotation_mode"`
	T0ForceFlatActive bool                         `json:"t0_force_flat_active"`
	PlaybookPosture   PlaybookSummaryBrief         `json:"playbook_posture"`
}

// PlaybookSummaryBrief 是矩阵总览中嵌入的剧本状态摘要。
type PlaybookSummaryBrief struct {
	TriggeredCount   int              `json:"triggered_count"`
	ArmedCount       int              `json:"armed_count"`
	HighestSeverity  PlaybookSeverity `json:"highest_severity"`
	HaltNewOpens     bool             `json:"halt_new_opens"`
	ActiveCrisisTier int              `json:"active_crisis_tier"`
	EffectivePosCap  float64          `json:"effective_pos_cap"`
}

// ETFRotationStatusView 是 GET /api/trade/etf-rotation 的响应体。
type ETFRotationStatusView struct {
	AsOf       time.Time                     `json:"as_of"`
	DataStatus string                        `json:"data_status"` // "verified" / "awaiting_market_data"
	Evaluated  bool                          `json:"evaluated"`
	Config     allocation.ETFRotationConfig  `json:"config"`
	Universe   []allocation.ETFSpec          `json:"universe"`
	Result     *allocation.ETFRotationResult `json:"result,omitempty"`
}

// T0PositionStatusView 描述单只持仓在底仓 T+0 引擎中的资格与日内状态。
type T0PositionStatusView struct {
	Symbol              string                         `json:"symbol"`
	TotalShares         int                            `json:"total_shares"`
	AvailableShares     int                            `json:"available_shares"`
	T1LockedShares      int                            `json:"t1_locked_shares"`
	Eligible            bool                           `json:"eligible"`
	Eligibility         allocation.T0EligibilityResult `json:"eligibility"`
	CompletedRoundTrips int                            `json:"completed_round_trips"`
	RemainingRoundTrips int                            `json:"remaining_round_trips"`
	NetIntradayDelta    int                            `json:"net_intraday_delta"`
	OpenLeg             *allocation.T0OpenLeg          `json:"open_leg,omitempty"`
	RealizedSpreadCNY   float64                        `json:"realized_spread_cny"`
	LastSignal          allocation.T0ActionType        `json:"last_signal"`
}

// T0StatusView 是 GET /api/trade/t0/status 的响应体。
type T0StatusView struct {
	Account              string                      `json:"account"`
	AsOf                 time.Time                   `json:"as_of"`
	ShanghaiTime         string                      `json:"shanghai_time"`
	ForceFlatCutoff      string                      `json:"force_flat_cutoff"`
	ForceFlatActive      bool                        `json:"force_flat_active"`
	OvernightBetaAdded   float64                     `json:"overnight_beta_added"` // 恒为 0
	Config               allocation.IntradayT0Config `json:"config"`
	EligibleCount        int                         `json:"eligible_count"`
	OpenLegsCount        int                         `json:"open_legs_count"`
	TotalRoundTripsToday int                         `json:"total_round_trips_today"`
	MandatoryFlatSignals []allocation.T0Signal       `json:"mandatory_flat_signals,omitempty"`
	Positions            []T0PositionStatusView      `json:"positions"`
}

// accountPartition 严格隔离单个账本（SIM 或 LIVE）的 T+0 状态机、六大剧本状态机与持仓上下文，
// 遵守 CLAUDE.md「模拟盘与实盘严格隔离」硬约束，杜绝跨账户污染与交替轮询抖动。
type accountPartition struct {
	t0Engine      *allocation.IntradayT0Engine
	playbooks     *PlaybookEngine
	latestCrisis  *risk.CrisisMetrics
	holdingExtras map[string]PlaybookHoldingState
	watchCorp     []risk.CorporateActionInfo
}

func newAccountPartition() *accountPartition {
	return &accountPartition{
		t0Engine:      allocation.NewIntradayT0Engine(allocation.DefaultIntradayT0Config()),
		playbooks:     NewPlaybookEngine(DefaultPlaybookConfig()),
		holdingExtras: map[string]PlaybookHoldingState{},
	}
}

// MatrixService 统一编排四层全天候资金矩阵、周度动态配权、免税 ETF 轮动、底仓 T+0 与六大极端实盘剧本。
// 线程安全，严格按 SIM/LIVE 账户隔离 T+0 与剧本状态机，严守「没取到 != 0」与 Fail-Closed 纪律。
type MatrixService struct {
	mu              sync.RWMutex
	reader          PortfolioReader
	now             func() time.Time
	etfConfig       allocation.ETFRotationConfig
	etfUniverse     []allocation.ETFSpec
	lastETFRotation *allocation.ETFRotationResult
	lastRebalance   *allocation.RebalanceResult
	t0MarketMetrics map[string]allocation.T0EligibilityInput // 市场行情指标（振幅/ADV/涨跌停）与账户无关
	partitions      map[string]*accountPartition             // key: "SIM" | "LIVE"
}

// NewMatrixService 创建四层全天候策略矩阵服务。reader 与 clock 均可为空（默认系统时钟与只读无账户降级模式）。
func NewMatrixService(reader PortfolioReader, clock func() time.Time) *MatrixService {
	if clock == nil {
		clock = time.Now
	}
	return &MatrixService{
		reader:          reader,
		now:             clock,
		etfConfig:       allocation.DefaultETFRotationConfig(),
		etfUniverse:     allocation.DefaultETFRotationUniverse(),
		t0MarketMetrics: map[string]allocation.T0EligibilityInput{},
		partitions: map[string]*accountPartition{
			"SIM":  newAccountPartition(),
			"LIVE": newAccountPartition(),
		},
	}
}

func (s *MatrixService) partitionFor(account string) (string, *accountPartition) {
	acct := normalizeAccountName(account)
	s.mu.RLock()
	p, ok := s.partitions[acct]
	s.mu.RUnlock()
	if ok {
		return acct, p
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok = s.partitions[acct]; !ok {
		p = newAccountPartition()
		s.partitions[acct] = p
	}
	return acct, p
}

// GetMatrix 返回指定账户（SIM/LIVE 严格隔离）的四层全天候资金预算、最新周度动态配权与风险保护摘要。
// 自动将活跃 PB5 危机档位与仓位上限折算进 ComputeLayerBudget，保证 Budget.EffectiveRiskCap 绝不与 PlaybookPosture 矛盾。
func (s *MatrixService) GetMatrix(ctx context.Context, q MatrixQuery) (MatrixSnapshot, error) {
	if q.CrisisTier < 0 || q.CrisisTier > 3 {
		return MatrixSnapshot{}, fmt.Errorf("%w: invalid crisis_tier %d: must be in [0, 3]", ErrInvalid, q.CrisisTier)
	}
	acct, part := s.partitionFor(q.Account)
	now := s.now()

	var snap PortfolioSnapshot
	if s.reader != nil {
		var err error
		snap, err = s.reader.ReadPortfolio(ctx, acct)
		if err != nil {
			// 读账户失败时不伪造 0，保留空指针继续返回政策比例
			snap = PortfolioSnapshot{Account: acct}
		}
	}

	// 先评估该账户隔离的六大极端剧本，将活跃 R17 危机档位与有效仓位上限折入预算引擎
	posture := s.evaluatePlaybooksWithSnapshot(acct, part, snap, now)

	effectiveCrisisTier := q.CrisisTier
	if posture.ActiveCrisisTier > effectiveCrisisTier {
		effectiveCrisisTier = posture.ActiveCrisisTier
	}

	effectiveMacroPos := snap.MacroMaxPos
	if posture.EffectivePosCap > 0 && posture.EffectivePosCap < 1.0 {
		capVal := posture.EffectivePosCap
		if effectiveMacroPos == nil || capVal < *effectiveMacroPos {
			effectiveMacroPos = &capVal
		}
	}

	var baseHoldingsVal *float64
	if len(snap.Positions) > 0 {
		sum := 0.0
		havePrice := false
		for _, p := range snap.Positions {
			if p.Available > 0 && p.LastPrice > 0 {
				sum += float64(p.Available) * p.LastPrice
				havePrice = true
			}
		}
		if havePrice {
			v := sum
			baseHoldingsVal = &v
		}
	}

	budget, err := allocation.ComputeLayerBudget(allocation.BudgetInput{
		TotalEquity:       snap.Equity,
		IdleCash:          snap.Cash,
		BaseHoldingsValue: baseHoldingsVal,
		MacroMaxPos:       effectiveMacroPos,
		CrisisTier:        effectiveCrisisTier,
		RegimeStage:       q.RegimeStage,
		AsOf:              now,
	})
	if err != nil {
		return MatrixSnapshot{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}

	s.mu.RLock()
	var activeAlloc *allocation.RebalanceResult
	if s.lastRebalance != nil {
		cp := *s.lastRebalance
		cp.Weights = append([]allocation.StrategyWeightResult(nil), s.lastRebalance.Weights...)
		activeAlloc = &cp
	}
	etfMode := "awaiting_market_data"
	if s.lastETFRotation != nil {
		etfMode = s.lastETFRotation.Mode
	}
	s.mu.RUnlock()

	dataStatus := "partial_unverified"
	if budget.DataComplete {
		dataStatus = "verified"
	}

	return MatrixSnapshot{
		Account:           acct,
		AsOf:              now,
		DataStatus:        dataStatus,
		Budget:            budget,
		ActiveAllocation:  activeAlloc,
		ETFRotationMode:   etfMode,
		T0ForceFlatActive: part.t0Engine.IsForceFlatWindow(now),
		PlaybookPosture: PlaybookSummaryBrief{
			TriggeredCount:   posture.TriggeredCount,
			ArmedCount:       posture.ArmedCount,
			HighestSeverity:  posture.HighestSeverity,
			HaltNewOpens:     posture.HaltNewOpens,
			ActiveCrisisTier: posture.ActiveCrisisTier,
			EffectivePosCap:  posture.EffectivePosCap,
		},
	}, nil
}

// RebalanceWeights 执行周度动态资金重配（精确实现 W_k 公式与 <=35% 单策略硬上限）并持久化为当前有效配权。
func (s *MatrixService) RebalanceWeights(_ context.Context, in allocation.RebalanceInput) (allocation.RebalanceResult, error) {
	if in.AsOf.IsZero() {
		in.AsOf = s.now()
	}
	res, err := allocation.RebalanceWeeklyWeights(in)
	if err != nil {
		return allocation.RebalanceResult{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	s.mu.Lock()
	cp := res
	cp.Weights = append([]allocation.StrategyWeightResult(nil), res.Weights...)
	s.lastRebalance = &cp
	s.mu.Unlock()
	return res, nil
}

// EvaluateETFRotation 使用真实行情评估免印花税 ETF 轮动并缓存最新结果。
func (s *MatrixService) EvaluateETFRotation(_ context.Context, in allocation.ETFRotationInput) allocation.ETFRotationResult {
	if in.AsOf.IsZero() {
		in.AsOf = s.now()
	}
	s.mu.RLock()
	if len(in.Universe) == 0 {
		in.Universe = append([]allocation.ETFSpec(nil), s.etfUniverse...)
	}
	if in.Config == (allocation.ETFRotationConfig{}) {
		in.Config = s.etfConfig
	}
	s.mu.RUnlock()

	res := allocation.EvaluateETFRotation(in)
	s.mu.Lock()
	cp := res
	cp.Rows = append([]allocation.ETFEvalRow(nil), res.Rows...)
	cp.SelectedSymbols = append([]string(nil), res.SelectedSymbols...)
	s.lastETFRotation = &cp
	s.mu.Unlock()
	return res
}

// GetETFRotation 返回免税 ETF 轮动配置、9 只默认核心标的池与最新轮动评估结论。
func (s *MatrixService) GetETFRotation(_ context.Context) ETFRotationStatusView {
	now := s.now()
	s.mu.RLock()
	defer s.mu.RUnlock()

	view := ETFRotationStatusView{
		AsOf:       now,
		DataStatus: "awaiting_market_data",
		Evaluated:  false,
		Config:     s.etfConfig,
		Universe:   append([]allocation.ETFSpec(nil), s.etfUniverse...),
	}
	if s.lastETFRotation != nil {
		cp := *s.lastETFRotation
		cp.Rows = append([]allocation.ETFEvalRow(nil), s.lastETFRotation.Rows...)
		cp.SelectedSymbols = append([]string(nil), s.lastETFRotation.SelectedSymbols...)
		view.Result = &cp
		view.Evaluated = true
		if cp.Mode != "unverified_missing_data" {
			view.DataStatus = "verified"
		}
	}
	return view
}

// UpdateT0MarketMetrics 注入单只标的的 20 日振幅/日均成交额/涨跌停行情快照，用于底仓 T+0 资格核验。
func (s *MatrixService) UpdateT0MarketMetrics(m allocation.T0EligibilityInput) {
	sym := strings.TrimSpace(m.Symbol)
	if sym == "" {
		return
	}
	m.Symbol = sym
	s.mu.Lock()
	s.t0MarketMetrics[sym] = m
	s.mu.Unlock()
}

// EvaluateT0Tick 对默认 SIM 账本执行一次底仓 T+0 微结构信号评估。
func (s *MatrixService) EvaluateT0Tick(tick allocation.T0MarketTick) allocation.T0Signal {
	return s.EvaluateT0TickFor("SIM", tick)
}

// EvaluateT0TickFor 对指定账户（SIM/LIVE 严格隔离）执行一次底仓 T+0 微结构信号评估。
func (s *MatrixService) EvaluateT0TickFor(account string, tick allocation.T0MarketTick) allocation.T0Signal {
	if tick.Now.IsZero() {
		tick.Now = s.now()
	}
	_, part := s.partitionFor(account)
	return part.t0Engine.Evaluate(tick)
}

// RecordT0Execution 落账一次默认 SIM 账本的 T+0 成交腿。
func (s *MatrixService) RecordT0Execution(sym string, action allocation.T0ActionType, shares int, fillPrice, targetExitPrice float64) (allocation.T0SymbolState, error) {
	return s.RecordT0ExecutionFor("SIM", sym, action, shares, fillPrice, targetExitPrice)
}

// RecordT0ExecutionFor 落账一次指定账户（SIM/LIVE 严格隔离）的 T+0 成交腿。
func (s *MatrixService) RecordT0ExecutionFor(account, sym string, action allocation.T0ActionType, shares int, fillPrice, targetExitPrice float64) (allocation.T0SymbolState, error) {
	_, part := s.partitionFor(account)
	return part.t0Engine.RecordExecution(sym, action, shares, fillPrice, targetExitPrice, s.now())
}

// GetT0Status 返回指定账户（SIM/LIVE 严格隔离）的底仓日内 T+0 引擎状态、14:40 必平状态与回转明细。
func (s *MatrixService) GetT0Status(ctx context.Context, account string) T0StatusView {
	acct, part := s.partitionFor(account)
	now := s.now()
	sh := now.In(tradecal.Shanghai())
	cfg := part.t0Engine.Config()
	forceFlat := part.t0Engine.IsForceFlatWindow(now)

	var positions []Position
	var openSellBySym = map[string]int{}
	if s.reader != nil {
		if snap, err := s.reader.ReadPortfolio(ctx, acct); err == nil {
			positions = snap.Positions
			for _, o := range snap.Orders {
				if o.Side == "sell" && (o.Status == StatusSubmitted || o.Status == StatusPartial || o.Status == StatusCancelling) {
					rem := o.Volume - o.Filled
					if rem > 0 {
						openSellBySym[o.Symbol] += rem
					}
				}
			}
		}
	}

	stateList := part.t0Engine.SnapshotStates(now)
	stateBySym := make(map[string]allocation.T0SymbolState, len(stateList))
	for _, st := range stateList {
		stateBySym[st.Symbol] = st
	}

	s.mu.RLock()
	metricsCopy := make(map[string]allocation.T0EligibilityInput, len(s.t0MarketMetrics))
	for k, v := range s.t0MarketMetrics {
		metricsCopy[k] = v
	}
	s.mu.RUnlock()

	symSet := map[string]Position{}
	for _, p := range positions {
		if p.Quantity > 0 {
			symSet[p.Symbol] = p
		}
	}
	for sym := range stateBySym {
		if _, ok := symSet[sym]; !ok {
			symSet[sym] = Position{Symbol: sym}
		}
	}

	syms := make([]string, 0, len(symSet))
	for sym := range symSet {
		syms = append(syms, sym)
	}
	sort.Strings(syms)

	rows := make([]T0PositionStatusView, 0, len(syms))
	eligibleCnt, openLegsCnt, totalTrips := 0, 0, 0

	for _, sym := range syms {
		pos := symSet[sym]
		m := metricsCopy[sym]
		m.Symbol = sym
		freeAvail := pos.Available - openSellBySym[sym]
		if freeAvail < 0 {
			freeAvail = 0
		}
		m.AvailableShares = freeAvail
		if m.LastPrice == nil && pos.LastPrice > 0 {
			p := pos.LastPrice
			m.LastPrice = &p
		}
		elig := allocation.CheckT0Eligibility(m, cfg)
		if elig.Eligible {
			eligibleCnt++
		}

		st := stateBySym[sym]
		if st.NetIntradayDelta != 0 {
			openLegsCnt++
		}
		totalTrips += st.CompletedRoundTrips
		rem := cfg.MaxRoundTripsPerDay - st.CompletedRoundTrips
		if rem < 0 {
			rem = 0
		}
		t1Locked := pos.Quantity - pos.Available
		if t1Locked < 0 {
			t1Locked = 0
		}
		lastSig := st.LastSignal
		if lastSig == "" {
			lastSig = allocation.T0ActionNone
		}
		rows = append(rows, T0PositionStatusView{
			Symbol:              sym,
			TotalShares:         pos.Quantity,
			AvailableShares:     freeAvail,
			T1LockedShares:      t1Locked,
			Eligible:            elig.Eligible,
			Eligibility:         elig,
			CompletedRoundTrips: st.CompletedRoundTrips,
			RemainingRoundTrips: rem,
			NetIntradayDelta:    st.NetIntradayDelta,
			OpenLeg:             st.OpenLeg,
			RealizedSpreadCNY:   st.RealizedSpreadCNY,
			LastSignal:          lastSig,
		})
	}

	return T0StatusView{
		Account:              acct,
		AsOf:                 now,
		ShanghaiTime:         sh.Format("2006-01-02 15:04:05"),
		ForceFlatCutoff:      fmt.Sprintf("%02d:%02d", cfg.ForceFlatHour, cfg.ForceFlatMinute),
		ForceFlatActive:      forceFlat,
		OvernightBetaAdded:   0.0,
		Config:               cfg,
		EligibleCount:        eligibleCnt,
		OpenLegsCount:        openLegsCnt,
		TotalRoundTripsToday: totalTrips,
		MandatoryFlatSignals: part.t0Engine.ForceFlatSignals(now),
		Positions:            rows,
	}
}

// UpdatePlaybookContext 注入默认 SIM 账本的危机指标与个股微观状态。
func (s *MatrixService) UpdatePlaybookContext(crisis *risk.CrisisMetrics, holdingExtras []PlaybookHoldingState, watchCorp []risk.CorporateActionInfo) {
	s.UpdatePlaybookContextFor("SIM", crisis, holdingExtras, watchCorp)
}

// UpdatePlaybookContextFor 注入指定账户（SIM/LIVE 严格隔离）的危机指标、个股微观行情/异动/公司行动状态。
func (s *MatrixService) UpdatePlaybookContextFor(account string, crisis *risk.CrisisMetrics, holdingExtras []PlaybookHoldingState, watchCorp []risk.CorporateActionInfo) {
	_, part := s.partitionFor(account)
	s.mu.Lock()
	defer s.mu.Unlock()
	if crisis != nil {
		cp := *crisis
		part.latestCrisis = &cp
	}
	for _, h := range holdingExtras {
		sym := strings.TrimSpace(h.Symbol)
		if sym == "" {
			continue
		}
		h.Symbol = sym
		part.holdingExtras[sym] = h
	}
	if watchCorp != nil {
		part.watchCorp = append([]risk.CorporateActionInfo(nil), watchCorp...)
	}
}

// EvaluatePlaybooks 显式使用完整上下文执行一次对应账户（SIM/LIVE 隔离）的六大极端实盘剧本评估。
func (s *MatrixService) EvaluatePlaybooks(_ context.Context, in PlaybookEvalInput) PlaybookPosture {
	if in.Now.IsZero() {
		in.Now = s.now()
	}
	acct, part := s.partitionFor(in.Account)
	in.Account = acct
	return part.playbooks.Evaluate(in)
}

// EvaluateCrisisDayClose 在交易日收盘后推进指定账户 PB5（R17）严格右侧恢复（连续 2 日健康才阶梯恢复 +20%/日）。
func (s *MatrixService) EvaluateCrisisDayClose(account, tradingDay string, m risk.CrisisMetrics) PlaybookPosture {
	acct, part := s.partitionFor(account)
	now := s.now()
	s.mu.Lock()
	cp := m
	part.latestCrisis = &cp
	s.mu.Unlock()
	return part.playbooks.EvaluateCrisisDayClose(acct, tradingDay, m, now)
}

// GetPlaybooks 聚合指定账户（SIM/LIVE 严格隔离）实盘持仓/通道健康度与已注入行情上下文，执行并输出六大极端剧本态势与审计日志。
func (s *MatrixService) GetPlaybooks(ctx context.Context, account string) PlaybookPosture {
	acct, part := s.partitionFor(account)
	now := s.now()

	var snap PortfolioSnapshot
	if s.reader != nil {
		if r, err := s.reader.ReadPortfolio(ctx, acct); err == nil {
			snap = r
		}
	}
	return s.evaluatePlaybooksWithSnapshot(acct, part, snap, now)
}

func (s *MatrixService) evaluatePlaybooksWithSnapshot(acct string, part *accountPartition, snap PortfolioSnapshot, now time.Time) PlaybookPosture {
	s.mu.RLock()
	var crisis *risk.CrisisMetrics
	if part.latestCrisis != nil {
		cp := *part.latestCrisis
		crisis = &cp
	}
	extras := make(map[string]PlaybookHoldingState, len(part.holdingExtras))
	for k, v := range part.holdingExtras {
		extras[k] = v
	}
	watchCorp := append([]risk.CorporateActionInfo(nil), part.watchCorp...)
	s.mu.RUnlock()

	holdings := make([]PlaybookHoldingState, 0, len(snap.Positions))
	seen := map[string]bool{}
	for _, p := range snap.Positions {
		if p.Quantity <= 0 {
			continue
		}
		seen[p.Symbol] = true
		h := extras[p.Symbol]
		h.Symbol = p.Symbol
		h.Quantity = p.Quantity
		h.Available = p.Available
		h.AvgCost = p.AvgCost
		if h.LastPrice == nil && p.LastPrice > 0 {
			lp := p.LastPrice
			h.LastPrice = &lp
		}
		holdings = append(holdings, h)
	}
	for sym, h := range extras {
		if !seen[sym] && h.Quantity > 0 {
			holdings = append(holdings, h)
		}
	}
	sort.Slice(holdings, func(i, j int) bool { return holdings[i].Symbol < holdings[j].Symbol })

	var broker *PlaybookBrokerHealth
	if snap.OpenHalted || snap.BrokerConnected != nil || snap.BrokerChannel != "" {
		broker = &PlaybookBrokerHealth{
			Channel:    snap.BrokerChannel,
			Connected:  snap.BrokerConnected,
			OpenHalted: snap.OpenHalted,
			HaltReason: snap.HaltReason,
		}
	}

	return part.playbooks.Evaluate(PlaybookEvalInput{
		Account:          acct,
		Now:              now,
		Holdings:         holdings,
		WatchCorpActions: watchCorp,
		Crisis:           crisis,
		Broker:           broker,
	})
}

func normalizeAccountName(account string) string {
	switch strings.ToUpper(strings.TrimSpace(account)) {
	case "LIVE":
		return "LIVE"
	default:
		return "SIM"
	}
}
