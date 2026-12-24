package biz

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"server/pkg/events"
	"server/pkg/params"
	"server/pkg/rules"
)

const (
	PoolPre      = "pre"
	PoolIntraday = "intraday"

	StageRanked   = "ranked"
	StageAIScored = "ai_scored"
	StageSelected = "selected"
)

// 没入选的原因，写进 strategy_candidates.miss_reason。
const (
	MissHeld       = "held"
	MissCooldown   = "cooldown"
	MissNotInAITop = "not_in_ai_top"
	MissAIInvalid  = "ai_invalid"
	MissBelow      = "below_threshold"
	MissDailyCap   = "daily_cap"
	MissPrice      = "price_invalid"
	MissKillSwitch = "killswitch"
	MissCutoff     = "after_cutoff"
	MissNoQuote    = "no_quote"
	// MissShape 是 B9 形态前置归因：近窗相对基线明显走弱（fading），不配 AI 券。
	// 先于 AITopN 截断执行（见漏斗 eligible 闸段注释）。
	MissShape = "miss_shape"
	// MissBadNews 是当日有重大利空：出口会以利空清仓，入口不能同时把它买进来。
	MissBadNews = "negative_news"
	// MissVeto 是 V2 硬排雷一票否决闸门拦截（死亡换手/席位毒性/异动空间不足/昨日一字不及预期/板块拥挤炸板/合规硬雷）。
	MissVeto = "veto_blocked"
	// MissStageBlocked 是策略 × 情绪矩阵闸门：系数为 0，或满分乘系数后仍低于入选线（rules.FuseParams.EntryGate）。
	MissStageBlocked = "stage_blocked"
	// MissOverlayBlocked 是外盘/系统性冲击 Overlay 闸门：CRISIS_SHOCK，或 RISK_OFF 系数使满分也到不了入选线。
	MissOverlayBlocked = "overlay_blocked"
)

// 扫描取数缺失标记（数据纪律「没取到≠0」，M13-T01）。出现在 ScanReport.Missing
// 与扫描日志里：本轮相应上游没取到，下游按降级口径处理，不冒充有数据。
const (
	// MissSentiment 是本轮情绪截面没取到：快照 Stage 留空，融合系数按 1.0（不误认 WARM）。
	MissSentiment = "sentiment_missing"
	// MissNegativeNews 是本轮当日利空没取到：利空出口对这些代码不触发（不当「无利空」）。
	MissNegativeNews = "negative_news_missing"
)

// ScanRequest 描述一次扫描。Full 为真扫全市场；否则只扫 Symbols 加上当日盘前池。
type ScanRequest struct {
	Pool    string
	Full    bool
	Symbols []string
	AsOf    time.Time
}

// ScanReport 是一次扫描的统计，写日志和给客户端看。
type ScanReport struct {
	TraceID     string
	Pool        string
	Universe    int
	Dropped     map[string]int
	Matched     int
	Ranked      int
	AICalls     int // 本轮真正发出的模型调用数
	AIReused    int // 沿用当日已有研判的候选数（见 judge.go）
	Degraded    int
	VetoBlocked int
	Signals     []int
	Misses      map[string]int
	// Missing 是本轮上游取数缺失标记（MissSentiment 等），显式表达「没取到」。
	Missing   []string
	Elapsed   time.Duration
	KillState bool
}

type scored struct {
	cand    rules.Candidate
	row     *Candidate
	final   float64
	fuse    rules.FuseResult
	ai      *AnalyzeOutput
	degr    bool
	roleTag string
}

// Scan 跑一次漏斗。盘前池只记录候选；盘中才出买入信号。同一时刻只跑一个扫描，避免重复出信号。
func (uc *Usecase) Scan(ctx context.Context, req ScanRequest) (*ScanReport, error) {
	uc.scanMu.Lock()
	defer uc.scanMu.Unlock()
	start := time.Now()
	if req.AsOf.IsZero() {
		req.AsOf = time.Now()
	}
	if req.Pool == "" {
		req.Pool = PoolIntraday
	}
	// 入口开链（合同工具 events.OpenTrace，语义单点维护）：调度/手工触发的
	// 已有链尊重，链根入口没有才开新链；一次扫描内报告、AI 分析、信号共享此链。
	ctx = events.OpenTrace(ctx)
	trace := events.TraceID(ctx)
	day := tradeDay(req.AsOf)
	p := uc.loadParams(ctx)
	rep := &ScanReport{TraceID: trace, Pool: req.Pool, Misses: map[string]int{}, KillState: uc.KillSwitch()}
	// B4：在册声明式策略追加在内置模板之后；行级失败记 library_invalid，绝不半激活。
	p.Strategies = uc.mergeLibrary(ctx, p.Strategies, rep)

	snaps, err := uc.snapshots(ctx, req, day)
	if err != nil {
		return nil, err
	}
	rep.Universe = len(snaps)
	// M13-T01 + V2：情绪阶段、双轴 Overlay 与事件衰减冲击挂到快照上再进漏斗。
	// 取不到是显式缺失（sentiment_missing），Stage/Overlay 留空 → FuseV2 系数按 1.0，恒 WARM 的旧编造口径已去除。
	uc.attachStage(ctx, snaps, req.AsOf, rep)
	uc.attachOverlay(ctx, snaps, req.AsOf)
	uc.attachEventImpacts(ctx, snaps, req.AsOf)
	black, err := uc.blacklist.Active(ctx, req.AsOf)
	if err != nil {
		return nil, fmt.Errorf("strategy: blacklist: %w", err)
	}
	res := rules.Screen(ctx, snaps, p.Strategies, p.Funnel, func(s string) bool { return black[s] })
	// V2：对已通过漏斗的少量候选补充严重异动停牌剩余空间（reg_next_up_headroom），供 FuseV2 Veto 闸门与归因使用。
	uc.attachRegHeadroom(ctx, res.Ranked)
	rep.Dropped, rep.Matched, rep.Ranked = res.Dropped, res.Matched, len(res.Ranked)

	rows := make([]*Candidate, len(res.Ranked))
	for i, c := range res.Ranked {
		rows[i] = &Candidate{
			TradeDate: day, Strategy: c.Strategy.Name(), VersionID: p.VersionID,
			Symbol: c.Snapshot.Symbol, Name: c.Snapshot.Name, Pool: req.Pool,
			Stage: StageRanked, RuleScore: c.Score, RefPrice: c.Snapshot.Last(),
		}
	}
	save := func() error {
		list := make([]Candidate, len(rows))
		for i, r := range rows {
			list[i] = *r
			if r.MissReason != "" {
				rep.Misses[r.MissReason]++
			}
		}
		if err := uc.candidates.Save(ctx, list); err != nil {
			return fmt.Errorf("strategy: save candidates: %w", err)
		}
		rep.Elapsed = time.Since(start)
		return nil
	}
	missAll := func(reason string) {
		for _, r := range rows {
			r.MissReason = reason
		}
	}

	switch {
	case req.Pool == PoolPre:
		return rep, save()
	case uc.KillSwitch():
		missAll(MissKillSwitch)
		return rep, save()
	case minuteOfDay(req.AsOf) >= uc.cfg.BuyCutoff:
		missAll(MissCutoff)
		return rep, save()
	}

	held, err := uc.heldSet(ctx)
	if err != nil {
		return nil, err
	}
	var eligible []int
	gates := map[string]bool{}
	for i, c := range res.Ranked {
		sym := c.Snapshot.Symbol
		if c.Snapshot.Today == nil {
			rows[i].MissReason = MissNoQuote
			continue
		}
		if held[sym] {
			rows[i].MissReason = MissHeld
			continue
		}
		cooled, err := uc.cooled(ctx, sym, rules.SideBuy, req.AsOf, p)
		if err != nil {
			return nil, err
		}
		if cooled {
			rows[i].MissReason = MissCooldown
			continue
		}
		// B9 形态前置（先于 AITopN 截断）：近窗相对基线明显走弱（fading）的候选
		// 直接归 miss_shape、不占 eligible 额——被它占走的 AITopN 券顺位让出。
		// rising/holding 照常进 AI；missing（数据不足或含 0/负价）不惩罚，
		// 取数问题交给 AI fail-open 与数据纪律，不在这里假想形态。
		if p.Shape.Band > 0 && rules.ShapeOfSnapshot(c.Snapshot, p.Shape.Recent, p.Shape.Base, p.Shape.Band) == rules.ShapeFading {
			rows[i].MissReason = MissShape
			continue
		}
		// 硬闸门不依赖模型：先判掉，既不占 AITopN 名额，也不为注定落选的候选花模型调用。
		pre := uc.fuse(p, c, nil)
		if reason := gateMiss(pre); reason != "" {
			if gate := pre.GateReason; gate != "" && !gates[gate] {
				gates[gate] = true
				uc.infof("entry gate closed: %s", gate)
			}
			final := pre.FinalScore
			rows[i].FinalScore, rows[i].MissReason = &final, reason
			if reason == MissVeto {
				rep.VetoBlocked++
			}
			uc.saveAttribution(ctx, BuildAttributionFromFuse(c, pre, nil, req.AsOf))
			continue
		}
		eligible = append(eligible, i)
	}
	if len(eligible) > p.AITopN {
		for _, i := range eligible[p.AITopN:] {
			rows[i].MissReason = MissNotInAITop
		}
		eligible = eligible[:p.AITopN]
	}
	eligible = uc.dropBadNews(ctx, res.Ranked, eligible, rows, req.AsOf, rep)

	outs, calls := uc.judgeAll(ctx, res.Ranked, eligible, trace, req.AsOf, p)
	rep.AICalls, rep.AIReused = calls, len(eligible)-calls
	var picks []scored
	for k, i := range eligible {
		c, row, out := res.Ranked[i], rows[i], outs[k]
		if out != nil && out.Discarded {
			row.MissReason = MissAIInvalid
			continue
		}
		var ai *float64
		if out != nil && !out.Degraded {
			v := out.Score
			ai = &v
		}
		fuseRes := uc.fuse(p, c, ai)
		if fuseRes.Degraded {
			rep.Degraded++
		}
		final := fuseRes.FinalScore
		row.Stage, row.AIScore, row.FinalScore = StageAIScored, ai, &final

		// 对每一只已评估候选落盘 stock_driver_attributions（含 Veto 拦截/未达阈值/入选），
		// 确保前端 NtAttributionWaterfall 可追溯每一次 Veto 红牌与双向 SHAP 贡献。
		attr := BuildAttributionFromFuse(c, fuseRes, out, req.AsOf)
		uc.saveAttribution(ctx, attr)

		if !fuseRes.Selected {
			row.MissReason = MissBelow
			continue
		}
		picks = append(picks, scored{
			cand: c, row: row, final: final, fuse: fuseRes,
			ai: out, degr: fuseRes.Degraded, roleTag: attr.RoleTag,
		})
	}
	sort.SliceStable(picks, func(a, b int) bool { return picks[a].final > picks[b].final })

	used, err := uc.signals.CountBuys(ctx, uc.cfg.Book, day)
	if err != nil {
		return nil, err
	}
	left := p.MaxDaily - used
	for _, pk := range picks {
		if left <= 0 {
			pk.row.MissReason = MissDailyCap
			continue
		}
		sig, ok := uc.buildBuy(ctx, pk, p, req.AsOf, day, trace)
		if !ok {
			pk.row.MissReason = MissPrice
			continue
		}
		id, err := uc.signals.Create(ctx, sig, signalEnvelope)
		if err != nil {
			return nil, fmt.Errorf("strategy: create signal: %w", err)
		}
		pk.row.Stage, pk.row.MissReason, pk.row.SignalID, pk.row.RefPrice = StageSelected, "", &id, sig.Entry
		rep.Signals = append(rep.Signals, id)
		left--
	}
	return rep, save()
}

// fuse 是乘性-加性融合：FinalScore = ∏Veto × M(Strategy, Stage, Overlay) × MetaScore。
// 传入来自 Screen() 跨截面 WinsorizeMAD + ZScore 的多因子合成结果 c.Composite。
func (uc *Usecase) fuse(p Params, c rules.Candidate, ai *float64) rules.FuseResult {
	return p.Fuse.FuseV2(rules.FuseInput{
		Snapshot:  c.Snapshot,
		Strategy:  c.Strategy.Name(),
		RuleScore: c.Score,
		AIScore:   ai,
		Composite: c.Composite,
		Overlay:   c.Snapshot.Overlay,
	})
}

// dropBadNews 剔除当日有重大利空的候选。没查成的不拦（没取到不等于有利空），但记进 rep.Missing。
func (uc *Usecase) dropBadNews(ctx context.Context, ranked []rules.Candidate, idx []int, rows []*Candidate, asOf time.Time, rep *ScanReport) []int {
	if uc.news == nil || len(idx) == 0 {
		return idx
	}
	symbols := make([]string, len(idx))
	for k, i := range idx {
		symbols[k] = ranked[i].Snapshot.Symbol
	}
	bad, missing := uc.negativeNews(ctx, symbols, asOf)
	if len(missing) > 0 {
		rep.Missing = append(rep.Missing, MissNegativeNews)
	}
	kept := idx[:0]
	for _, i := range idx {
		if bad[ranked[i].Snapshot.Symbol] {
			rows[i].MissReason = MissBadNews
			continue
		}
		kept = append(kept, i)
	}
	return kept
}

func gateMiss(r rules.FuseResult) string {
	switch {
	case !r.VetoPassed:
		return MissVeto
	case r.OverlayBlocked:
		return MissOverlayBlocked
	case r.StageBlocked:
		return MissStageBlocked
	}
	return ""
}

func (uc *Usecase) saveAttribution(ctx context.Context, attr DriverAttribution) {
	if uc.attributions == nil {
		return
	}
	if _, err := uc.SaveAttribution(ctx, attr); err != nil {
		uc.log.Warnf("strategy: save attribution %s: %v", attr.Symbol, err)
	}
}

func (uc *Usecase) loadParams(ctx context.Context) Params {
	if uc == nil || uc.params == nil {
		return LoadParams(nil, nil)
	}
	if repo, ok := uc.params.(interface {
		ConfigSnapshot(context.Context) (params.Snapshot, error)
		RecordConfig(context.Context, int, string) error
	}); ok {
		s, err := repo.ConfigSnapshot(ctx)
		if err != nil {
			uc.log.Warn("configuration snapshot unavailable")
			return LoadParams(nil, nil)
		}
		patch := map[string]string{}
		for k, v := range s.Values {
			if strings.HasPrefix(k, "m06.") {
				patch[k] = v
			}
		}
		if len(patch) > 0 {
			if _, err = params.ValidatePatch(s.Values, patch); err != nil {
				_ = repo.RecordConfig(ctx, s.Revision, "failed")
				return LoadParams(nil, nil)
			}
		}
		p := LoadParams(s.Values, &s.Revision)
		if err = repo.RecordConfig(ctx, s.Revision, "applied"); err != nil {
			uc.log.Warn("configuration load receipt unavailable")
		}
		return p
	}
	values, err := uc.params.Values(ctx)
	if err != nil {
		uc.log.Warnf("strategy_config unavailable, using defaults: %v", err)
		values = nil
	}
	version, err := uc.params.ActiveVersion(ctx)
	if err != nil {
		uc.log.Warnf("strategy_version unavailable: %v", err)
		version = nil
	}
	return LoadParams(values, version)
}

func (uc *Usecase) snapshots(ctx context.Context, req ScanRequest, day time.Time) ([]rules.Snapshot, error) {
	if req.Full || req.Pool == PoolPre {
		snaps, err := uc.market.Universe(ctx, req.AsOf)
		if err != nil {
			return nil, fmt.Errorf("strategy: universe: %w", err)
		}
		return snaps, nil
	}
	pre, err := uc.candidates.PoolSymbols(ctx, day, PoolPre)
	if err != nil {
		return nil, fmt.Errorf("strategy: pre pool: %w", err)
	}
	set := map[string]struct{}{}
	var symbols []string
	for _, s := range append(append([]string(nil), req.Symbols...), pre...) {
		if _, ok := set[s]; ok || s == "" {
			continue
		}
		set[s] = struct{}{}
		symbols = append(symbols, s)
	}
	if len(symbols) == 0 {
		return nil, nil
	}
	snaps, err := uc.market.Snapshots(ctx, symbols, req.AsOf)
	if err != nil {
		return nil, fmt.Errorf("strategy: snapshots: %w", err)
	}
	return snaps, nil
}

func (uc *Usecase) heldSet(ctx context.Context) (map[string]bool, error) {
	list, err := uc.positions.Holdings(ctx, uc.cfg.Book)
	if err != nil {
		return nil, fmt.Errorf("strategy: positions: %w", err)
	}
	out := make(map[string]bool, len(list))
	for _, h := range list {
		if h.Quantity > 0 {
			out[h.Symbol] = true
		}
	}
	return out, nil
}

// cooled 判断同股同方向是否在冷却：有未结信号，或买入在 BuyCooldown 内出过，或卖出终结不到 SellCooldown。
func (uc *Usecase) cooled(ctx context.Context, symbol, side string, now time.Time, p Params) (bool, error) {
	open, err := uc.signals.HasOpen(ctx, uc.cfg.Book, symbol, side)
	if err != nil || open {
		return open, err
	}
	last, err := uc.signals.Latest(ctx, uc.cfg.Book, symbol, side)
	if err != nil || last == nil {
		return false, err
	}
	if side == rules.SideBuy {
		return now.Sub(last.CreatedAt) < p.BuyCooldown, nil
	}
	return now.Sub(last.UpdatedAt) < p.SellCooldown, nil
}

// analyzeAll 并发调用 M05。返回与 idx 一一对应；nil 表示模型不可用。
func (uc *Usecase) analyzeAll(ctx context.Context, ranked []rules.Candidate, idx []int, trace string, asOf time.Time) []*AnalyzeOutput {
	outs := make([]*AnalyzeOutput, len(idx))
	if uc.analyzer == nil || len(idx) == 0 {
		return outs
	}
	n := uc.cfg.AIConcurrency
	if n <= 0 {
		n = 1
	}
	sem := make(chan struct{}, n)
	var wg sync.WaitGroup
	for k, i := range idx {
		wg.Add(1)
		sem <- struct{}{}
		go func(k int, c rules.Candidate) {
			defer wg.Done()
			defer func() { <-sem }()
			actx, cancel := context.WithTimeout(ctx, uc.cfg.AITimeout)
			defer cancel()
			out, err := uc.analyzer.Analyze(actx, analyzeInput(c, trace, asOf))
			if err != nil {
				uc.log.Warnf("brain analyze %s: %v", c.Snapshot.Symbol, err)
				return
			}
			outs[k] = &out
		}(k, ranked[i])
	}
	wg.Wait()
	return outs
}

// factEventImpact 是事件冲击事实的编号。模型引用它即视为本次买入由该事件驱动，出口据此启用事件半衰期。
const factEventImpact = "F:m06_event_impact"

func analyzeInput(c rules.Candidate, trace string, asOf time.Time) AnalyzeInput {
	s := c.Snapshot
	facts := []Fact{
		{ID: "F:m06_strategy", Label: "选股模板", Text: c.Strategy.Name(), Dim: "technical"},
		{ID: "F:m06_rule_score", Label: "规则分", Value: c.Score, Dim: "technical"},
		{ID: "F:m06_prev_close", Label: "昨收", Value: s.PrevClose(), Unit: "元", Dim: "technical"},
		{ID: "F:m06_last", Label: "现价", Value: s.Last(), Unit: "元", Dim: "technical"},
	}
	if s.Today != nil {
		facts = append(facts,
			Fact{ID: "F:m06_open", Label: "今开", Value: s.Today.Open, Unit: "元", Dim: "technical"},
			Fact{ID: "F:m06_amount", Label: "今日成交额", Value: s.Today.Amount, Unit: "元", Dim: "capital"},
		)
	}
	for _, spec := range []struct {
		key, id, label, unit, dim string
	}{
		{rules.FactorGapSurprise, "F:m06_gap_surprise", "开盘预期差", "", "technical"},
		{rules.FactorOFIZ, "F:m06_ofi_z", "订单流失衡OFI-Z", "", "capital"},
		{rules.FactorVPINPct, "F:m06_vpin_pct", "VPIN成交毒性分位", "", "capital"},
		{rules.FactorLHBQuantRatio, "F:m06_lhb_quant", "龙虎榜量化席位占比", "", "capital"},
		{rules.FactorLHBLasaRatio, "F:m06_lhb_lasa", "龙虎榜拉萨席位占比", "", "capital"},
		{rules.FactorRegNextUpHeadroom, "F:m06_reg_headroom", "严重异动停牌剩余空间", "", "technical"},
		{rules.FactorSectorLimitCount, "F:m06_sector_limits", "所属题材涨停家数", "只", "sector"},
		{rules.FactorSectorCrowdingPct, "F:m06_sector_crowding", "板块拥挤度分位", "", "sector"},
		{rules.FactorKronosUpProb, "F:m06_kronos_up", "Kronos上涨概率", "", "technical"},
		{rules.FactorKronosVolAmp, "F:m06_kronos_vol", "Kronos波动放大倍数", "", "technical"},
		{FactorEventDecayedImpact, factEventImpact, "事件衰减冲击I(t)", "", "news"},
	} {
		if v, ok := s.Factor(spec.key); ok {
			facts = append(facts, Fact{ID: spec.id, Label: spec.label, Value: v, Unit: spec.unit, Dim: spec.dim})
		}
	}
	return AnalyzeInput{
		Symbol: s.Symbol, Name: s.Name, TraceID: trace, RuleScore: c.Score,
		Stage: s.Stage, AsOf: asOf, Facts: facts,
	}
}

func (uc *Usecase) buildBuy(ctx context.Context, pk scored, p Params, asOf, day time.Time, trace string) (*Signal, bool) {
	c := pk.cand
	plan, ok := c.Strategy.EntryPlan(ctx, c.Snapshot)
	if !ok {
		return nil, false
	}
	lv, err := p.Price.Buy(c.Snapshot, plan.Price)
	if err != nil {
		uc.log.Infof("skip %s: %v", c.Snapshot.Symbol, err)
		return nil, false
	}
	high := pk.fuse.HighValue
	if !high && pk.fuse.FinalScore == 0 {
		_, high = p.Fuse.Selected(pk.final)
	}
	sig := &Signal{
		Book: uc.cfg.Book, Time: asOf, TradeDate: day, Symbol: c.Snapshot.Symbol, Name: c.Snapshot.Name,
		Side: rules.SideBuy, Strategy: c.Strategy.Name(), VersionID: p.VersionID,
		Entry: lv.Entry, EntryLow: lv.EntryLow, EntryHigh: lv.EntryHigh,
		StopLoss: lv.StopLoss, TakeProfit: lv.TakeProfit, ATR: lv.ATR,
		PositionPct: p.Price.PositionPctVolTarget(high, lv.ATR, lv.Entry, p.Price.TargetDailyVol), ValidUntil: validUntil(asOf, p.TTL), HoldDaysMax: plan.HoldDays,
		RuleScore: c.Score, AIScore: pk.row.AIScore, FinalScore: pk.final,
		AIDegraded: pk.degr, HighValue: high, RoleTag: pk.roleTag, Reason: plan.Reason,
		Status: StatusPending, TraceID: trace,
	}
	if out := pk.ai; out != nil && !out.Degraded {
		sig.Dims, sig.Evidence = out.Dims, out.Evidence
		if out.Summary != "" {
			sig.Reason += "。研判：" + out.Summary
		}
	}
	if pk.degr {
		sig.Reason += "。模型不可用，只用规则分"
	}
	return sig, true
}
