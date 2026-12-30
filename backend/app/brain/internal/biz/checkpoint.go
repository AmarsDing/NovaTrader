package biz

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ComputeMode 表示研判算力档位。
// fast: 7B 极速单通；standard (别名 std): 标准四维；deep: 四维 + 两轮红蓝对抗事前验尸 + Validator 深度自验证。
type ComputeMode string

const (
	ModeFast     ComputeMode = "fast"
	ModeStandard ComputeMode = "standard"
	ModeDeep     ComputeMode = "deep"
)

// ParseComputeMode 归一算力档位；空串和 "std" 均归一为 ModeStandard。
func ParseComputeMode(raw string) (ComputeMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "std", "standard":
		return ModeStandard, nil
	case "fast":
		return ModeFast, nil
	case "deep":
		return ModeDeep, nil
	default:
		return "", badRequest("未知算力档位 %q，仅支持 fast / standard / deep", raw)
	}
}

// Checkpoint 状态枚举（与 brain_run_checkpoint.status 字段对齐）。
const (
	StatusRunning = "running"
	StatusPaused  = "paused"
	StatusDone    = "done"
	StatusAborted = "aborted"
	StatusFailed  = "failed"
)

// CompletedStage 记录一个已完成阶段的检查点与中间结构化产物，供断连续跑与恢复跳过已完成阶段。
type CompletedStage struct {
	Stage     string         `json:"stage"`
	Agent     string         `json:"agent,omitempty"`
	Tool      string         `json:"tool,omitempty"`
	Status    string         `json:"status"` // ok / degraded / skipped / failed
	ElapsedMS int64          `json:"elapsed_ms"`
	Output    map[string]any `json:"output,omitempty"`
	At        time.Time      `json:"at"`
}

// MissingTask 记录单次取数/工具失败导致的缺失项，支持单点重试补数与重算（把「没取到≠0」升维为可自愈）。
type MissingTask struct {
	ID         string         `json:"id"`
	Stage      string         `json:"stage"`
	Tool       string         `json:"tool"`
	Params     map[string]any `json:"params,omitempty"`
	Reason     string         `json:"reason"`
	RetryCount int            `json:"retry_count"`
	Recovered  bool           `json:"recovered"`
	LastError  string         `json:"last_error,omitempty"`
}

// TokenTelemetry 聚合本次研判的 Token 消耗、工具调用次数与各阶段耗时。
type TokenTelemetry struct {
	PromptTokens     int              `json:"prompt_tokens"`
	CompletionTokens int              `json:"completion_tokens"`
	TotalTokens      int              `json:"total_tokens"`
	ToolCalls        int              `json:"tool_calls"`
	LLMCalls         int              `json:"llm_calls"`
	ElapsedMS        int64            `json:"elapsed_ms"`
	StageLatencyMS   map[string]int64 `json:"stage_latency_ms,omitempty"`
}

// AddLLM 累加一次模型调用的 token 与次数统计。
func (t *TokenTelemetry) AddLLM(promptTokens, completionTokens int) {
	t.PromptTokens += promptTokens
	t.CompletionTokens += completionTokens
	t.TotalTokens += promptTokens + completionTokens
	t.LLMCalls++
}

// AddStage 记录阶段耗时。
func (t *TokenTelemetry) AddStage(stage string, elapsedMS int64) {
	if t.StageLatencyMS == nil {
		t.StageLatencyMS = map[string]int64{}
	}
	t.StageLatencyMS[stage] += elapsedMS
}

// RunCheckpoint 对应 brain_run_checkpoint 表，保存 SSE 研判的断点状态与缺数清单。
type RunCheckpoint struct {
	ThreadID        string            `json:"thread_id"`
	Kind            string            `json:"kind,omitempty"` // analyze / ask
	Symbol          string            `json:"symbol"`
	Mode            ComputeMode       `json:"mode"`
	Status          string            `json:"status"`
	CompletedStages []CompletedStage  `json:"completed_stages"`
	MissingTasks    []MissingTask     `json:"missing_tasks"`
	ValidatorChecks []ValidationCheck `json:"validator_checks"`
	TokenUsage      TokenTelemetry    `json:"token_usage"`
	RequestMeta     map[string]any    `json:"request_meta,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

// StageMap 按阶段名索引已完成阶段，便于断点恢复时 O(1) 跳过。
func (c *RunCheckpoint) StageMap() map[string]CompletedStage {
	out := make(map[string]CompletedStage, len(c.CompletedStages))
	for _, s := range c.CompletedStages {
		out[s.Stage] = s
	}
	return out
}

// RecordStage 覆盖或追加一个已完成阶段检查点。
func (c *RunCheckpoint) RecordStage(st CompletedStage) {
	for i := range c.CompletedStages {
		if c.CompletedStages[i].Stage == st.Stage {
			c.CompletedStages[i] = st
			return
		}
	}
	c.CompletedStages = append(c.CompletedStages, st)
}

// UnrecoveredMissing 返回尚未补齐的缺失任务列表。
func (c *RunCheckpoint) UnrecoveredMissing() []MissingTask {
	var out []MissingTask
	for _, m := range c.MissingTasks {
		if !m.Recovered {
			out = append(out, m)
		}
	}
	return out
}

// CheckpointRepo 是 brain_run_checkpoint 的数据端口。
type CheckpointRepo interface {
	Upsert(ctx context.Context, cp *RunCheckpoint) error
	Get(ctx context.Context, threadID string) (*RunCheckpoint, error)
	ListUnfinished(ctx context.Context, limit int) ([]*RunCheckpoint, error)
	ListRecent(ctx context.Context, limit int) ([]*RunCheckpoint, error)
	UpdateStatus(ctx context.Context, threadID, status string) error
}

// MemCheckpointRepo 是并发安全的内存实现，用于单元测试或未注入 PG 仓储时的兜底。
type MemCheckpointRepo struct {
	mu   sync.RWMutex
	rows map[string]*RunCheckpoint
}

func NewMemCheckpointRepo() *MemCheckpointRepo {
	return &MemCheckpointRepo{rows: map[string]*RunCheckpoint{}}
}

func cloneCheckpoint(in *RunCheckpoint) *RunCheckpoint {
	if in == nil {
		return nil
	}
	cp := *in
	if in.CompletedStages != nil {
		cp.CompletedStages = append([]CompletedStage(nil), in.CompletedStages...)
	}
	if in.MissingTasks != nil {
		cp.MissingTasks = append([]MissingTask(nil), in.MissingTasks...)
	}
	if in.ValidatorChecks != nil {
		cp.ValidatorChecks = append([]ValidationCheck(nil), in.ValidatorChecks...)
	}
	if in.TokenUsage.StageLatencyMS != nil {
		cp.TokenUsage.StageLatencyMS = make(map[string]int64, len(in.TokenUsage.StageLatencyMS))
		for k, v := range in.TokenUsage.StageLatencyMS {
			cp.TokenUsage.StageLatencyMS[k] = v
		}
	}
	if in.RequestMeta != nil {
		cp.RequestMeta = make(map[string]any, len(in.RequestMeta))
		for k, v := range in.RequestMeta {
			cp.RequestMeta[k] = v
		}
	}
	return &cp
}

func (m *MemCheckpointRepo) Upsert(_ context.Context, cp *RunCheckpoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	next := cloneCheckpoint(cp)
	if old, ok := m.rows[cp.ThreadID]; ok {
		if next.CreatedAt.IsZero() {
			next.CreatedAt = old.CreatedAt
		}
	} else if next.CreatedAt.IsZero() {
		next.CreatedAt = now
	}
	next.UpdatedAt = now
	m.rows[cp.ThreadID] = next
	return nil
}

func (m *MemCheckpointRepo) Get(_ context.Context, threadID string) (*RunCheckpoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	row, ok := m.rows[threadID]
	if !ok {
		return nil, fmt.Errorf("%w: checkpoint %s", ErrNotFound, threadID)
	}
	return cloneCheckpoint(row), nil
}

func (m *MemCheckpointRepo) ListUnfinished(_ context.Context, limit int) ([]*RunCheckpoint, error) {
	return m.list(limit, false)
}

func (m *MemCheckpointRepo) ListRecent(_ context.Context, limit int) ([]*RunCheckpoint, error) {
	return m.list(limit, true)
}

func (m *MemCheckpointRepo) list(limit int, includeDone bool) ([]*RunCheckpoint, error) {
	if limit <= 0 {
		limit = 50
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*RunCheckpoint
	for _, r := range m.rows {
		if r.Status == StatusRunning || r.Status == StatusPaused || (includeDone && r.Status == StatusDone) {
			out = append(out, cloneCheckpoint(r))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].ThreadID < out[j].ThreadID
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemCheckpointRepo) UpdateStatus(_ context.Context, threadID, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.rows[threadID]
	if !ok {
		return fmt.Errorf("%w: checkpoint %s", ErrNotFound, threadID)
	}
	row.Status = status
	row.UpdatedAt = time.Now()
	return nil
}

// runHandle 管控单个在途 SSE 任务的暂停与停止信号；Abort 立即取消下游 LLM Context。
type runHandle struct {
	threadID string
	cancel   context.CancelFunc
	paused   atomic.Bool
	aborted  atomic.Bool
	// superseded：同一 thread 又起了新的一次（断线重连、换股重跑）。旧的立刻停，且不再写检查点，否则会盖掉新的。
	superseded atomic.Bool
}

func (h *runHandle) requestPause() {
	h.paused.Store(true)
	if h.cancel != nil {
		h.cancel()
	}
}

func (h *runHandle) requestAbort() {
	h.aborted.Store(true)
	if h.cancel != nil {
		h.cancel()
	}
}

type runRegistry struct {
	mu      sync.Mutex
	handles map[string]*runHandle
}

func newRunRegistry() *runRegistry {
	return &runRegistry{handles: map[string]*runHandle{}}
}

func (r *runRegistry) register(threadID string, cancel context.CancelFunc) *runHandle {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := &runHandle{threadID: threadID, cancel: cancel}
	if old, ok := r.handles[threadID]; ok {
		old.superseded.Store(true)
		if old.cancel != nil {
			old.cancel()
		}
	}
	r.handles[threadID] = h
	return h
}

func (r *runRegistry) unregister(threadID string, h *runHandle) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.handles[threadID]; ok && cur == h {
		delete(r.handles, threadID)
	}
}

// checkpointMaxAge 内的断点可以接着跑；更久就重新取数：拿几十分钟前的价格续写研判，
// 用户看到的却是「刚完成」。历史回放的时点是固定的，不受此限。
const checkpointMaxAge = 15 * time.Minute

// reusable 判断阶段产物能不能直接恢复。降级和失败的阶段要重跑，否则模型恢复了，续跑还是给出降级结果。
func reusable(st CompletedStage, ok bool) bool {
	return ok && st.Output != nil && st.Status == "ok"
}

func (r *runRegistry) get(threadID string) (*runHandle, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.handles[threadID]
	return h, ok
}

// ListCheckpoints 查询未完成（running / paused）的研判检查点。
func (uc *Usecase) ListCheckpoints(ctx context.Context, limit int) ([]*RunCheckpoint, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	return uc.checkpoints.ListUnfinished(ctx, limit)
}

// ListRecentCheckpoints 返回最近五条活跃或已完成的会话。历史问答和分析正文仅在按 ID 查看时加载。
func (uc *Usecase) ListRecentCheckpoints(ctx context.Context, limit int) ([]*RunCheckpoint, error) {
	if limit <= 0 || limit > 5 {
		limit = 5
	}
	items, err := uc.checkpoints.ListRecent(ctx, limit)
	if err != nil {
		return nil, err
	}
	for _, cp := range items {
		cp.RequestMeta = nil
		cp.ValidatorChecks = nil
		for i := range cp.CompletedStages {
			cp.CompletedStages[i].Output = nil
		}
		if cp.Status == StatusDone {
			cp.MissingTasks = nil
		}
	}
	return items, nil
}

// GetCheckpoint 查询单个 thread_id 的检查点详情。
func (uc *Usecase) GetCheckpoint(ctx context.Context, threadID string) (*RunCheckpoint, error) {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return nil, badRequest("thread_id 不能为空")
	}
	return uc.checkpoints.Get(ctx, threadID)
}

// PauseCheckpoint 暂停指定 thread_id 的研判任务并落盘 paused 状态。
func (uc *Usecase) PauseCheckpoint(ctx context.Context, threadID string) (*RunCheckpoint, error) {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return nil, badRequest("thread_id 不能为空")
	}
	cp, err := uc.checkpoints.Get(ctx, threadID)
	if err != nil {
		return nil, err
	}
	if cp.Status == StatusDone || cp.Status == StatusAborted {
		return nil, badRequest("任务 %s 已终态 (%s)，无法暂停", threadID, cp.Status)
	}
	if h, ok := uc.runs.get(threadID); ok {
		h.requestPause()
	}
	if err := uc.checkpoints.UpdateStatus(ctx, threadID, StatusPaused); err != nil {
		return nil, err
	}
	cp.Status = StatusPaused
	cp.UpdatedAt = uc.now()
	return cp, nil
}

// AbortCheckpoint 立即停止指定 thread_id 的研判任务（取消下游 LLM 请求）并标记 aborted。
func (uc *Usecase) AbortCheckpoint(ctx context.Context, threadID string) (*RunCheckpoint, error) {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return nil, badRequest("thread_id 不能为空")
	}
	cp, err := uc.checkpoints.Get(ctx, threadID)
	if err != nil {
		return nil, err
	}
	if h, ok := uc.runs.get(threadID); ok {
		h.requestAbort()
	}
	if cp.Status == StatusDone {
		return cp, nil
	}
	if err := uc.checkpoints.UpdateStatus(ctx, threadID, StatusAborted); err != nil {
		return nil, err
	}
	cp.Status = StatusAborted
	cp.UpdatedAt = uc.now()
	return cp, nil
}

// RetryMissingInput 指定要单点重试的缺失任务；TaskID 与 Tool 均为空时重试该 thread 下所有未恢复缺失项。
type RetryMissingInput struct {
	ThreadID string `json:"thread_id"`
	TaskID   string `json:"task_id,omitempty"`
	Tool     string `json:"tool,omitempty"`
	Rerun    *bool  `json:"rerun,omitempty"` // 默认 true：补齐后重算下游研判
}

// RetryMissingResult 返回单点补数结果与重算后的最新产物。
type RetryMissingResult struct {
	ThreadID      string            `json:"thread_id"`
	Retried       int               `json:"retried"`
	Recovered     int               `json:"recovered"`
	StillMissing  []MissingTask     `json:"still_missing"`
	Checkpoint    *RunCheckpoint    `json:"checkpoint"`
	StreamOutcome *StreamRunOutcome `json:"outcome,omitempty"`
}

// ResumeCheckpoint 从已保存的断点恢复执行剩余阶段，可选将事件推送到 emit 回调（供 SSE 或同步 JSON 复用）。
func (uc *Usecase) ResumeCheckpoint(ctx context.Context, threadID string, emit StreamEmitter) (*StreamRunOutcome, error) {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return nil, badRequest("thread_id 不能为空")
	}
	cp, err := uc.checkpoints.Get(ctx, threadID)
	if err != nil {
		return nil, err
	}
	if cp.Status == StatusAborted {
		return nil, badRequest("任务 %s 已中止，无法恢复", threadID)
	}
	if cp.Kind == "ask" {
		req := askStreamFromMeta(cp)
		req.ThreadID = cp.ThreadID
		return uc.runAskStream(ctx, req, cp, emit)
	}
	req := analyzeStreamFromMeta(cp)
	req.ThreadID = cp.ThreadID
	if live, _ := cp.RequestMeta["live"].(bool); live && uc.now().Sub(req.AsOf) > checkpointMaxAge {
		uc.log.Infof("checkpoint %s: facts from %s are stale, restart", threadID, req.AsOf.Format(time.RFC3339))
		req.AsOf = uc.now()
		cp.CompletedStages, cp.MissingTasks = nil, nil
		cp.RequestMeta["as_of"] = req.AsOf.Format(time.RFC3339)
	}
	return uc.runAnalyzeStream(ctx, req, cp, emit)
}

// RetryMissing 对检查点记录的 missing_tasks 执行单点重试，并在有数据恢复时重算下游研判。
func (uc *Usecase) RetryMissing(ctx context.Context, in RetryMissingInput, emit StreamEmitter) (*RetryMissingResult, error) {
	threadID := strings.TrimSpace(in.ThreadID)
	if threadID == "" {
		return nil, badRequest("thread_id 不能为空")
	}
	cp, err := uc.checkpoints.Get(ctx, threadID)
	if err != nil {
		return nil, err
	}
	req := analyzeStreamFromMeta(cp)
	asOf := req.AsOf
	if asOf.IsZero() {
		asOf = uc.now()
	}

	// 从已完成 facts 阶段恢复既有 FactPack，避免丢弃之前已经成功取到的数据。
	pack := restoreFactPackFromCheckpoint(cp, req.Symbol, req.Name, asOf, req.Phase)
	retried, recovered := 0, 0
	for i := range cp.MissingTasks {
		mt := &cp.MissingTasks[i]
		if mt.Recovered {
			continue
		}
		if in.TaskID != "" && mt.ID != in.TaskID {
			continue
		}
		if in.Tool != "" && mt.Tool != in.Tool {
			continue
		}
		retried++
		mt.RetryCount++
		cp.TokenUsage.ToolCalls++
		if err := uc.retrySingleTool(ctx, mt, &pack, asOf); err != nil {
			mt.LastError = err.Error()
		} else {
			mt.Recovered = true
			mt.LastError = ""
			recovered++
		}
	}

	// 更新 facts/context 阶段的缓存产物，并清除受影响下游阶段以便用补齐数据重算。
	if recovered > 0 {
		contextStage := stageFacts
		stageOut := map[string]any{"pack": toMap(pack)}
		if cp.Kind == "ask" {
			contextStage = stageAskContext
			if prev, ok := cp.StageMap()[stageAskContext]; ok && prev.Output != nil {
				if prior, exists := prev.Output["prior"]; exists {
					stageOut["prior"] = prior
				}
				if tr, exists := prev.Output["trace_id"]; exists {
					stageOut["trace_id"] = tr
				}
			}
		}
		cp.RecordStage(CompletedStage{
			Stage:  contextStage,
			Agent:  "data_loader",
			Tool:   "retry_missing",
			Status: "ok",
			Output: stageOut,
			At:     uc.now(),
		})
		// 仅保留事实/上下文阶段，强制下游维度/综合/辩论/问答/验证用新补齐的数据重新计算。
		cp.CompletedStages = keepOnlyStages(cp.CompletedStages, contextStage)
		cp.Status = StatusRunning
	}
	cp.UpdatedAt = uc.now()
	if err := uc.checkpoints.Upsert(ctx, cp); err != nil {
		return nil, fmt.Errorf("brain: save checkpoint after retry: %w", err)
	}

	res := &RetryMissingResult{
		ThreadID:     threadID,
		Retried:      retried,
		Recovered:    recovered,
		StillMissing: cp.UnrecoveredMissing(),
		Checkpoint:   cp,
	}

	shouldRerun := true
	if in.Rerun != nil {
		shouldRerun = *in.Rerun
	}
	if shouldRerun && recovered > 0 {
		var outcome *StreamRunOutcome
		var rerr error
		if cp.Kind == "ask" {
			askReq := askStreamFromMeta(cp)
			askReq.ThreadID = cp.ThreadID
			outcome, rerr = uc.runAskStream(ctx, askReq, cp, emit)
		} else {
			req.ThreadID = cp.ThreadID
			outcome, rerr = uc.runAnalyzeStream(ctx, req, cp, emit)
		}
		if rerr != nil {
			return res, rerr
		}
		res.StreamOutcome = outcome
		if latest, gerr := uc.checkpoints.Get(ctx, threadID); gerr == nil {
			res.Checkpoint = latest
			res.StillMissing = latest.UnrecoveredMissing()
		}
	}
	return res, nil
}

func (uc *Usecase) retrySingleTool(ctx context.Context, mt *MissingTask, pack *FactPack, asOf time.Time) error {
	sym := pack.Symbol
	if s, ok := mt.Params["symbol"].(string); ok && s != "" {
		sym = s
	}
	switch mt.Tool {
	case "market.phase":
		phase, err := uc.market.Phase(ctx, asOf)
		if err != nil {
			return err
		}
		if phase != "" {
			pack.Phase = strings.ToUpper(strings.TrimSpace(phase))
			pack.Facts = mergeFacts(pack.Facts, []Fact{{ID: "F:sentiment.phase", Label: "情绪阶段", Text: pack.Phase, Dim: External}})
		}
		return nil
	case "market.stock":
		info, err := uc.market.Stock(ctx, sym)
		if err != nil {
			return err
		}
		if info == nil {
			return fmt.Errorf("stock_basic 未找到 %s", sym)
		}
		info = pointInTime(info, isReplay(asOf, uc.now()))
		if pack.Name == "" {
			pack.Name = info.Name
		}
		pack.Facts = mergeFacts(pack.Facts, stockFacts(info))
		return nil
	case "market.factors":
		factors, err := uc.market.Factors(ctx, sym, asOf)
		if err != nil {
			return err
		}
		if len(factors) > 0 {
			pack.Facts = mergeFacts(pack.Facts, factorFacts(factors))
		}
		return nil
	case "market.daily_bars":
		bars, err := uc.market.DailyBars(ctx, sym, asOf, barsForPack)
		if err != nil {
			return err
		}
		if len(bars) == 0 {
			return fmt.Errorf("market_data 无日线 %s", sym)
		}
		pack.Facts = mergeFacts(pack.Facts, barFacts(bars))
		pack.Facts = mergeFacts(pack.Facts, prevCloseFact(bars, asOf))
		return nil
	case "market.news":
		news, err := uc.market.StockNews(ctx, sym, asOf.Add(-newsWindow), asOf, newsForPack)
		if err != nil {
			return err
		}
		pack.attachIntel(mergeIntel(pack.Intel, news))
		return nil
	case "kb.similar_cases":
		updated := uc.attachKBCases(ctx, *pack)
		if updated.Meta != nil {
			if miss, ok := updated.Meta["kb_missing"].(bool); ok && miss {
				return fmt.Errorf("knowledge base 仍不可用")
			}
		}
		*pack = updated
		return nil
	default:
		return fmt.Errorf("未知补数工具 %q", mt.Tool)
	}
}

func keepOnlyStages(stages []CompletedStage, keep ...string) []CompletedStage {
	allowed := map[string]bool{}
	for _, k := range keep {
		allowed[k] = true
	}
	var out []CompletedStage
	for _, s := range stages {
		if allowed[s.Stage] {
			out = append(out, s)
		}
	}
	return out
}

func restoreFactPackFromCheckpoint(cp *RunCheckpoint, sym, name string, asOf time.Time, phase string) FactPack {
	stageMap := cp.StageMap()
	for _, stageName := range []string{stageFacts, stageAskContext} {
		if st, ok := stageMap[stageName]; ok && st.Output != nil {
			if rawPack, exists := st.Output["pack"]; exists {
				var p FactPack
				if err := fromMap(rawPack, &p); err == nil && p.Symbol != "" {
					return p
				}
			}
		}
	}
	return FactPack{Symbol: sym, Name: name, AsOf: asOf, Phase: phase}
}
