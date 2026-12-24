package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"server/pkg/llm"

	"github.com/google/uuid"
)

// stream.go —— 独立 SSE 思维链编排器（AnalyzeStream / AskStream）。
//
// 标准生命周期帧：
//   - run_started(thread_id)
//   - step_update(stage, agent, tool, status, elapsed_ms)
//   - token_delta(channel, delta)
//   - missing_tasks(items)
//   - validation_result(checks)
//   - inline_cards(cards)
//   - 终态帧之一：done / paused / aborted / failed

// SSEEvent 是服务端向 SSE 流写出的单个事件帧。
type SSEEvent struct {
	Event string         `json:"event"`
	Data  map[string]any `json:"data"`
}

// StreamEmitter 是单帧推送回调；nil 时静默忽略（供非流式 Resume/RetryMissing 复用）。
type StreamEmitter func(ev SSEEvent)

// AnalyzeStreamInput 是 POST /api/brain/analyze/stream 的请求结构。
type AnalyzeStreamInput struct {
	AnalyzeInput
	Mode     string      `json:"mode,omitempty"`      // fast / standard (std) / deep
	ThreadID string      `json:"thread_id,omitempty"` // 空则自动生成
	Levels   *LevelClaim `json:"levels,omitempty"`    // 可选待验证入场/止损/止盈参考位

	live bool // 没指定 as_of，按当前时刻研判
}

// AskStreamInput 是 POST /api/brain/ask/stream 的请求结构。
type AskStreamInput struct {
	DecisionID int         `json:"decision_id,omitempty"`
	Symbol     string      `json:"symbol,omitempty"`
	Question   string      `json:"question"`
	Pane       string      `json:"pane,omitempty"`
	Mode       string      `json:"mode,omitempty"`
	ThreadID   string      `json:"thread_id,omitempty"`
	Levels     *LevelClaim `json:"levels,omitempty"`
}

// StreamRunOutcome 是单次流式执行的完整终态汇总。
type StreamRunOutcome struct {
	ThreadID     string            `json:"thread_id"`
	Status       string            `json:"status"` // done / paused / aborted / failed
	Mode         ComputeMode       `json:"mode"`
	Symbol       string            `json:"symbol,omitempty"`
	DecisionID   int               `json:"decision_id,omitempty"`
	Analysis     *Analysis         `json:"analysis,omitempty"`
	Debate       *DebateResult     `json:"debate,omitempty"`
	Answer       *AskReply         `json:"answer,omitempty"`
	Validation   *ValidationReport `json:"validation,omitempty"`
	InlineCards  []InlineCard      `json:"inline_cards,omitempty"`
	MissingTasks []MissingTask     `json:"missing_tasks,omitempty"`
	TokenUsage   TokenTelemetry    `json:"token_usage"`
	Error        string            `json:"error,omitempty"`
}

const (
	stageFastAnalyze = "fast_analyze"
	stageDebate      = "debate"
	stageValidator   = "validator"
	stageInlineCards = "inline_cards"
	stageAskContext  = "context"
	stageAskAnswer   = "ask"
)

var fastAnalyzePrompt = Prompt{
	Name:    "fast_analyze",
	Version: "v2",
	System: commonRules + `

本次执行【7B 极速研判】：综合【事实包】给出快速评分与简明核心结论。
输出格式：
{"score": 0到100的整数, "summary": "极速结论，不超过160字", "risks": ["主要风险，不超过50字"], "evidence": ["F:xxx"]}
evidence 至少 1 个，所有数字必须原样来自事实包。`,
}

var validatorRepairPrompt = Prompt{
	Name:    "validator.repair",
	Version: "v2",
	System: commonRules + `

你的上一次输出未通过确定性数字校验器（Validator）。请严格按【权威行情快照】与【失败检查项】修正文字中的错误数字或价位描述，不要编造任何事实包以外的数字。
输出格式：
{"summary": "修正后的综合结论，不超过240字", "evidence": ["F:xxx"]}`,
}

type fastAnalyzeOut struct {
	Score    *float64 `json:"score"`
	Summary  string   `json:"summary"`
	Risks    []string `json:"risks"`
	Evidence []string `json:"evidence"`
}

func (o *fastAnalyzeOut) check(ids map[string]bool, nums numberSet) error {
	if o.Score == nil || *o.Score < 0 || *o.Score > 100 || math.IsNaN(*o.Score) {
		return fmt.Errorf("score 应在 0 到 100 之间")
	}
	if err := checkLen(o.Summary, 300, "summary"); err != nil {
		return err
	}
	if len(o.Risks) > maxRisks {
		return fmt.Errorf("risks 不超过 %d 条", maxRisks)
	}
	for i, r := range o.Risks {
		if err := checkLen(r, maxRiskRunes, fmt.Sprintf("第 %d 条风险", i+1)); err != nil {
			return err
		}
	}
	if err := checkEvidence(ids, o.Evidence, 1, "evidence"); err != nil {
		return err
	}
	return nums.citing(o.Evidence...).check(append([]string{o.Summary}, o.Risks...)...)
}

// AnalyzeStream 执行可观测、可中止、可断点续跑的流式研判。
func (uc *Usecase) AnalyzeStream(ctx context.Context, in AnalyzeStreamInput, emit StreamEmitter) (*StreamRunOutcome, error) {
	mode, err := ParseComputeMode(in.Mode)
	if err != nil {
		return nil, err
	}
	sym, err := normalizeSymbol(in.Symbol)
	if err != nil {
		return nil, err
	}
	if in.RuleScore < 0 || in.RuleScore > 100 || math.IsNaN(in.RuleScore) {
		return nil, badRequest("rule_score 应在 0 到 100 之间")
	}
	callerFacts, err := checkCallerFacts(in.Facts, in.Intel)
	if err != nil {
		return nil, badRequest("%v", err)
	}
	in.Symbol = sym
	in.Facts = callerFacts
	in.Mode = string(mode)
	if strings.TrimSpace(in.ThreadID) == "" {
		in.ThreadID = "thr-" + uuid.NewString()
	}
	in.live = in.AsOf.IsZero()
	if in.live {
		in.AsOf = uc.now()
	}

	// 只有同一只股票、没跑完的研判才接着跑。thread_id 由客户端给，换了股票还沿用旧产物，
	// 就会把 600519 的研判和下单卡显示在 000001 名下。
	if cp, gerr := uc.checkpoints.Get(ctx, in.ThreadID); gerr == nil && cp.Kind != "ask" && cp.Symbol == sym && cp.Mode == mode && cp.Status != StatusDone && cp.Status != StatusAborted {
		return uc.ResumeCheckpoint(ctx, in.ThreadID, emit)
	}
	return uc.runAnalyzeStream(ctx, in, nil, emit)
}

// runBudget 是一次流式运行的总时限。模型挂起时不能让连接和排队位一直占着；
// 到点按暂停落盘，用户可以接着跑。
func (uc *Usecase) runBudget(mode ComputeMode) time.Duration {
	unit := uc.cfg.AnalyzeTimeout
	if unit <= 0 {
		unit = defaultAnalyzeTimeout
	}
	switch mode {
	case ModeFast:
		return 2 * unit
	case ModeDeep:
		return 10 * unit
	default:
		return 4 * unit
	}
}

// interruption 说明运行为什么停下。只有用户点了停止才算中止；断线和超时按暂停处理，
// 前端自动重连时才接得上。
func interruption(h *runHandle, ctx context.Context) (status, reason string, stopped bool) {
	switch {
	case h.superseded.Load():
		return StatusAborted, "superseded", true
	case h.aborted.Load():
		return StatusAborted, "aborted", true
	case h.paused.Load():
		return StatusPaused, "user_paused", true
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return StatusPaused, "timeout", true
	case ctx.Err() != nil:
		return StatusPaused, "client_disconnected", true
	}
	return "", "", false
}

func (uc *Usecase) runAnalyzeStream(parentCtx context.Context, in AnalyzeStreamInput, existing *RunCheckpoint, emit StreamEmitter) (*StreamRunOutcome, error) {
	mode, err := ParseComputeMode(in.Mode)
	if err != nil {
		return nil, err
	}
	sym, err := normalizeSymbol(in.Symbol)
	if err != nil {
		return nil, err
	}
	in.Symbol = sym
	if in.AsOf.IsZero() {
		in.AsOf = uc.now()
	}

	threadID := strings.TrimSpace(in.ThreadID)
	if threadID == "" {
		threadID = "thr-" + uuid.NewString()
	}
	trace := newTrace(in.TraceID)
	in.TraceID = trace

	// 线程级可取消 Context：客户端断连或 AbortCheckpoint 立刻取消所有在途下游 LLM 请求。
	runCtx, cancel := context.WithTimeout(parentCtx, uc.runBudget(mode))
	defer cancel()
	handle := uc.runs.register(threadID, cancel)
	defer uc.runs.unregister(threadID, handle)

	start := uc.now()
	resumed := existing != nil
	cp := existing
	if cp == nil {
		cp = &RunCheckpoint{
			ThreadID: threadID,
			Kind:     "analyze",
			Symbol:   sym,
			Mode:     mode,
			Status:   StatusRunning,
			RequestMeta: map[string]any{
				"symbol":     sym,
				"name":       in.Name,
				"trace_id":   trace,
				"rule_score": in.RuleScore,
				"phase":      in.Phase,
				"mode":       string(mode),
				"as_of":      in.AsOf.Format(time.RFC3339),
				"live":       in.live,
				// 重取数时还要用到调用方给的因子、情报和价位
				"facts":  toAny(in.Facts),
				"intel":  toAny(in.Intel),
				"levels": toAny(in.Levels),
			},
			CreatedAt: start,
			UpdatedAt: start,
		}
	} else {
		cp.Status = StatusRunning
		cp.Mode = mode
		cp.UpdatedAt = start
	}
	saveCP := func() {
		if handle.superseded.Load() {
			return
		}
		cp.TokenUsage.ElapsedMS = uc.now().Sub(start).Milliseconds()
		cp.UpdatedAt = uc.now()
		pctx, pcancel := persistCtx(parentCtx)
		defer pcancel()
		_ = uc.checkpoints.Upsert(pctx, cp)
	}
	saveCP()

	var emitMu sync.Mutex
	send := func(evName string, data map[string]any) {
		if emit == nil {
			return
		}
		if data == nil {
			data = map[string]any{}
		}
		data["thread_id"] = threadID
		emitMu.Lock()
		defer emitMu.Unlock()
		emit(SSEEvent{Event: evName, Data: data})
	}
	emitStep := func(stage, agent, tool, status string, elapsedMS int64, detail string) {
		payload := map[string]any{
			"stage":      stage,
			"agent":      agent,
			"tool":       tool,
			"status":     status,
			"elapsed_ms": elapsedMS,
		}
		if detail != "" {
			payload["detail"] = detail
		}
		send("step_update", payload)
	}
	emitDelta := func(channel, text string) {
		streamTextChunks(runCtx, text, 24, func(chunk string) {
			send("token_delta", map[string]any{
				"channel": channel,
				"delta":   chunk,
			})
		})
	}

	send("run_started", map[string]any{
		"kind":       "analyze",
		"symbol":     sym,
		"mode":       string(mode),
		"resumed":    resumed,
		"started_at": start.Format(time.RFC3339),
	})

	// 检查暂停或中止信号，返回是否已终结。
	checkInterrupt := func() (*StreamRunOutcome, bool) {
		status, reason, stopped := interruption(handle, runCtx)
		if !stopped {
			return nil, false
		}
		cp.Status = status
		saveCP()
		send(status, map[string]any{
			"status":           status,
			"completed_stages": cp.CompletedStages,
			"missing_tasks":    cp.UnrecoveredMissing(),
			"reason":           reason,
		})
		return &StreamRunOutcome{
			ThreadID: threadID, Status: status, Mode: mode, Symbol: sym,
			MissingTasks: cp.UnrecoveredMissing(), TokenUsage: cp.TokenUsage,
		}, true
	}

	decisionID := 0
	if uc.decisions != nil {
		if id, derr := uc.decisions.Begin(runCtx, "analyze", sym, trace); derr == nil {
			decisionID = id
		}
	}

	// ---------------- Stage 1: Facts & Missing-Task Detection ----------------
	stages := cp.StageMap()
	var pack FactPack
	var bars []Bar
	if st, ok := stages[stageFacts]; ok && st.Output != nil && st.Output["pack"] != nil {
		_ = fromMap(st.Output["pack"], &pack)
		emitStep(stageFacts, "data_loader", "checkpoint.restore", "skipped", 0, "从检查点恢复事实包")
	} else {
		t0 := uc.now()
		emitStep(stageFacts, "data_loader", "market.load_pack", "running", 0, "采集权威行情与情报事实包")
		var missing []MissingTask
		pack, bars, missing = uc.loadPackWithMissing(runCtx, sym, in.AsOf, in.AnalyzeInput, &cp.TokenUsage)
		if out, stopped := checkInterrupt(); stopped {
			return out, nil
		}
		elapsed := uc.now().Sub(t0).Milliseconds()
		cp.TokenUsage.AddStage(stageFacts, elapsed)
		cp.MissingTasks = mergeMissingTasks(cp.MissingTasks, missing)
		stStatus := "ok"
		if len(missing) > 0 {
			stStatus = "degraded"
		}
		cp.RecordStage(CompletedStage{
			Stage: stageFacts, Agent: "data_loader", Tool: "market.load_pack",
			Status: stStatus, ElapsedMS: elapsed,
			Output: map[string]any{"pack": toMap(pack)},
			At:     uc.now(),
		})
		saveCP()
		emitStep(stageFacts, "data_loader", "market.load_pack", stStatus, elapsed, "")
	}

	if unrec := cp.UnrecoveredMissing(); len(unrec) > 0 {
		send("missing_tasks", map[string]any{"items": unrec})
	}

	snap := BuildMarketSnapshot(&pack, bars)
	analysis := &Analysis{
		DecisionID: decisionID,
		TraceID:    trace,
		Symbol:     sym,
		RuleScore:  in.RuleScore,
		Phase:      strings.ToUpper(strings.TrimSpace(in.Phase)),
	}
	if analysis.Phase == "" {
		analysis.Phase = pack.Phase
	}
	analysis.PhaseCoef = uc.settings().coef(analysis.Phase)
	uc.markReplay(analysis, in.AsOf)

	var debate *DebateResult
	var prompts []string
	var models []string

	// ---------------- Stage 2: Compute Tier Execution ----------------
	switch {
	case len(pack.Facts) == 0 && len(pack.Intel) == 0:
		uc.degrade(analysis, "事实包为空（数据源均缺失），已跳过模型调用")
	case mode == ModeFast:
		// fast 档：单次 7B (llm.Small) 极速研判
		if st, ok := cp.StageMap()[stageFastAnalyze]; reusable(st, ok) && st.Output["analysis"] != nil {
			restoreAnalysis(st.Output["analysis"], analysis)
			prompts = append(prompts, toStrings(st.Output["prompts"])...)
			models = append(models, toStrings(st.Output["models"])...)
			emitStep(stageFastAnalyze, "fast_7b", "checkpoint.restore", "skipped", 0, "恢复极速研判结果")
		} else {
			t0 := uc.now()
			emitStep(stageFastAnalyze, "fast_7b", "llm.small", "running", 0, "7B 极速研判中")
			user := renderPack(&pack)
			ids := pack.ids()
			nums := packNumbers(&pack)
			out, resp, ferr := callJSONWithTier(runCtx, uc, llm.Small, callSpec{
				task: stageFastAnalyze, prompt: fastAnalyzePrompt, prio: in.Priority,
				trace: trace, decision: decisionID, user: user,
			}, func(o *fastAnalyzeOut) error { return o.check(ids, nums) })
			cp.TokenUsage.AddLLM(resp.PromptTokens, resp.CompletionTokens)
			elapsed := uc.now().Sub(t0).Milliseconds()
			cp.TokenUsage.AddStage(stageFastAnalyze, elapsed)
			prompts = append(prompts, fastAnalyzePrompt.Tag())
			models = appendModel(models, resp.Model)

			if outInt, stopped := checkInterrupt(); stopped {
				return outInt, nil
			}
			stStatus := "ok"
			switch {
			case ferr == nil:
				sc := int(math.Round(*out.Score))
				analysis.Weighted = float64(sc)
				analysis.Composite = round(math.Max(0, math.Min(100, float64(sc)*analysis.PhaseCoef)), 2)
				analysis.Summary = out.Summary
				analysis.SummaryEvidence = out.Evidence
				analysis.Dims = []DimScore{{
					Dim: Technical, Score: sc,
					Reasons: []Reason{{Text: out.Summary, Evidence: out.Evidence}},
					Risks:   out.Risks, Source: "model", Model: resp.Model,
				}}
				emitDelta("synthesis", out.Summary)
			case errors.Is(ferr, llm.ErrInvalid):
				analysis.Discarded = true
				analysis.Reason = "极速模型输出两次不合格：" + invalidReason(ferr)
				stStatus = "failed"
			default:
				uc.degrade(analysis, "极速模型不可用，退回规则分："+ferr.Error())
				stStatus = "degraded"
			}
			cp.RecordStage(CompletedStage{
				Stage: stageFastAnalyze, Agent: "fast_7b", Tool: "llm.small",
				Status: stStatus, ElapsedMS: elapsed,
				Output: map[string]any{"analysis": toMap(analysis), "prompts": prompts, "models": models},
				At:     uc.now(),
			})
			saveCP()
			emitStep(stageFastAnalyze, "fast_7b", "llm.small", stStatus, elapsed, analysis.Reason)
		}

	default:
		// standard / deep 档：四维并行 + 综合研判
		if st, ok := cp.StageMap()[stageDimension]; reusable(st, ok) && st.Output["analysis"] != nil {
			restoreAnalysis(st.Output["analysis"], analysis)
			prompts = append(prompts, toStrings(st.Output["prompts"])...)
			models = append(models, toStrings(st.Output["models"])...)
			emitStep(stageDimension, "4d_analysts", "checkpoint.restore", "skipped", 0, "恢复四维研判结果")
		} else {
			t0 := uc.now()
			cp.CompletedStages = keepOnlyStages(cp.CompletedStages, stageFacts) // 四维重算，依赖它的后续阶段一并作废
			emitStep(stageDimension, "4d_analysts", "llm.4d_parallel", "running", 0, "并行执行四维研判")
			dp, dm := uc.scoreDimsStream(runCtx, &pack, analysis, in.Priority, &cp.TokenUsage, emitStep, emitDelta)
			prompts = append(prompts, dp...)
			for _, m := range dm {
				models = appendModel(models, m)
			}
			elapsed := uc.now().Sub(t0).Milliseconds()
			cp.TokenUsage.AddStage(stageDimension, elapsed)
			if outInt, stopped := checkInterrupt(); stopped {
				return outInt, nil
			}
			stStatus := "ok"
			if analysis.Discarded {
				stStatus = "failed"
			} else if analysis.Degraded {
				stStatus = "degraded"
			}
			cp.RecordStage(CompletedStage{
				Stage: stageDimension, Agent: "4d_analysts", Tool: "llm.4d_parallel",
				Status: stStatus, ElapsedMS: elapsed,
				Output: map[string]any{"analysis": toMap(analysis), "prompts": prompts, "models": models},
				At:     uc.now(),
			})
			saveCP()
			emitStep(stageDimension, "4d_analysts", "llm.4d_parallel", stStatus, elapsed, analysis.Reason)
		}

		if outInt, stopped := checkInterrupt(); stopped {
			return outInt, nil
		}

		// Synthesis 阶段
		if !analysis.Degraded && !analysis.Discarded {
			if st, ok := cp.StageMap()[stageSynthesis]; reusable(st, ok) && st.Output["summary"] != nil {
				if s, ok := st.Output["summary"].(string); ok {
					analysis.Summary = s
				}
				_ = fromMap(st.Output["evidence"], &analysis.SummaryEvidence)
				emitStep(stageSynthesis, "synthesizer", "checkpoint.restore", "skipped", 0, "恢复综合结论")
			} else {
				t0 := uc.now()
				emitStep(stageSynthesis, "synthesizer", "llm.synthesis", "running", 0, "合成四维综合结论")
				sp, sm, resp, synthOK := uc.synthesizeWithResp(runCtx, &pack, analysis, in.Priority)
				cp.TokenUsage.AddLLM(resp.PromptTokens, resp.CompletionTokens)
				prompts = append(prompts, sp)
				models = appendModel(models, sm)
				elapsed := uc.now().Sub(t0).Milliseconds()
				cp.TokenUsage.AddStage(stageSynthesis, elapsed)
				if outInt, stopped := checkInterrupt(); stopped {
					return outInt, nil
				}
				emitDelta("synthesis", analysis.Summary)
				cp.RecordStage(CompletedStage{
					Stage: stageSynthesis, Agent: "synthesizer", Tool: "llm.synthesis",
					Status: statusBool(synthOK), ElapsedMS: elapsed,
					Output: map[string]any{"summary": analysis.Summary, "evidence": analysis.SummaryEvidence},
					At:     uc.now(),
				})
				saveCP()
				emitStep(stageSynthesis, "synthesizer", "llm.synthesis", statusBool(synthOK), elapsed, "")
			}
		}

		if outInt, stopped := checkInterrupt(); stopped {
			return outInt, nil
		}

		// Deep 档专属：2 轮多空红蓝对抗 + 四角色投委会 + Pre-Mortem 事前验尸
		if mode == ModeDeep && !analysis.Discarded {
			if st, ok := cp.StageMap()[stageDebate]; reusable(st, ok) && st.Output["debate"] != nil {
				var restored DebateResult
				if fromMap(st.Output["debate"], &restored) == nil {
					debate = &restored
					ApplyDebateRiskAdjustment(analysis, debate)
					prompts = append([]string{debateJudgePrompt.Tag()}, prompts...)
				}
				emitStep(stageDebate, "red_blue_debate", "checkpoint.restore", "skipped", 0, "恢复红蓝对抗结论")
			} else {
				t0 := uc.now()
				emitStep(stageDebate, "red_blue_debate", "llm.debate", "running", 0, "启动两轮多空红蓝对抗与事前验尸")
				var usageMu sync.Mutex
				deb, derr := uc.RunDebate(runCtx, &pack, analysis, in.Priority, decisionID, debateHooks{
					onStep: emitStep,
					onDelta: func(ch, delta string) {
						emitDelta(ch, delta)
					},
					onUsage: func(pt, ct int) {
						usageMu.Lock()
						cp.TokenUsage.AddLLM(pt, ct)
						usageMu.Unlock()
					},
				})
				elapsed := uc.now().Sub(t0).Milliseconds()
				cp.TokenUsage.AddStage(stageDebate, elapsed)
				if derr != nil {
					if outInt, stopped := checkInterrupt(); stopped {
						return outInt, nil
					}
					emitStep(stageDebate, "red_blue_debate", "llm.debate", "failed", elapsed, derr.Error())
				} else {
					debate = deb
					// 回传裁决官分歧度与首席风控官高危 veto 至 Analysis.Composite（风控折价与上限封顶）
					ApplyDebateRiskAdjustment(analysis, debate)
					for _, m := range deb.Models {
						models = appendModel(models, m)
					}
					// 放最前：prompt_version 只存 64 字，校准要靠它区分深度档
					prompts = append([]string{debateJudgePrompt.Tag()}, prompts...)
					stStatus := "ok"
					if deb.Degraded {
						stStatus = "degraded"
					}
					cp.RecordStage(CompletedStage{
						Stage: stageDebate, Agent: "red_blue_debate", Tool: "llm.debate",
						Status: stStatus, ElapsedMS: elapsed,
						Output: map[string]any{"debate": toMap(deb)},
						At:     uc.now(),
					})
					saveCP()
					emitStep(stageDebate, "red_blue_debate", "llm.debate", stStatus, elapsed, deb.Reason)
				}
			}
		}
	}

	if outInt, stopped := checkInterrupt(); stopped {
		return outInt, nil
	}

	// ---------------- Stage 3: Dexter Deterministic Validator + Full-Field Repair + Evidence ID Check ----------------
	tVal := uc.now()
	emitStep(stageValidator, "validator", "deterministic.validator", "running", 0, "执行确定性数字、价位与全字段证据编号自验证")
	validator := NewDeterministicValidator()
	fields := collectValidationFields(analysis, debate)
	valReport := validator.ValidateAndRepair(runCtx, &pack, snap, fields, in.Levels, func(rctx context.Context, failed []ValidationCheck) ([]ValidateField, *LevelClaim, error) {
		if rctx.Err() != nil {
			return nil, nil, rctx.Err()
		}
		repairedAny, rerr := uc.repairFailedFields(rctx, &pack, snap, analysis, debate, failed, in.Priority, trace, decisionID, &cp.TokenUsage, emitDelta)
		if rerr != nil {
			return nil, nil, rerr
		}
		// 同步修剪 summary / dims.* / debate.* 中的无效证据编号
		PruneInvalidEvidenceIDs(&pack, analysis, debate)
		if !repairedAny {
			return collectValidationFields(analysis, debate), in.Levels, nil
		}
		return collectValidationFields(analysis, debate), in.Levels, nil
	})
	// 补齐全字段证据编号存在性校验（summary / dims.* / debate.*）与 1 次确定性自愈
	if evFailed := ValidateEvidenceIDs(&pack, analysis, debate); len(evFailed) > 0 {
		valReport.RepairAttempted = true
		PruneInvalidEvidenceIDs(&pack, analysis, debate)
		afterEv := ValidateEvidenceIDs(&pack, analysis, debate)
		if len(afterEv) == 0 {
			valReport.Checks = append(valReport.Checks, ValidationCheck{
				ID:       "chk-ev-repaired",
				Kind:     "evidence_grounding",
				Field:    "all.evidence",
				Claim:    fmt.Sprintf("repaired %d invalid evidence IDs", len(evFailed)),
				Expected: "valid FactPack evidence ID",
				Passed:   true,
				Severity: "warn",
				Message:  fmt.Sprintf("已确定性修剪 %d 处无效证据编号（summary/dims/debate）", len(evFailed)),
			})
			if valReport.Passed {
				valReport.RepairSucceeded = true
			}
		} else {
			valReport.Checks = append(valReport.Checks, afterEv...)
			valReport.FailedCount += len(afterEv)
			valReport.Passed = false
			valReport.Degraded = true
			valReport.RepairSucceeded = false
			valReport.Summary = fmt.Sprintf("存在 %d 项确定性校验（含证据编号）未通过，已降级标记", valReport.FailedCount)
		}
	}
	valElapsed := uc.now().Sub(tVal).Milliseconds()
	if outInt, stopped := checkInterrupt(); stopped {
		return outInt, nil
	}
	cp.TokenUsage.AddStage(stageValidator, valElapsed)
	cp.ValidatorChecks = valReport.Checks
	if valReport.Degraded {
		analysis.Degraded = true
		if analysis.Reason == "" {
			analysis.Reason = valReport.Summary
		} else {
			analysis.Reason = analysis.Reason + "；" + valReport.Summary
		}
	}
	valStatus := "ok"
	if valReport.Degraded {
		valStatus = "degraded"
	}
	cp.RecordStage(CompletedStage{
		Stage: stageValidator, Agent: "validator", Tool: "deterministic.validator",
		Status: valStatus, ElapsedMS: valElapsed,
		Output: map[string]any{"passed": valReport.Passed, "failed_count": valReport.FailedCount},
		At:     uc.now(),
	})
	send("validation_result", map[string]any{
		"passed":           valReport.Passed,
		"degraded":         valReport.Degraded,
		"repair_attempted": valReport.RepairAttempted,
		"repair_succeeded": valReport.RepairSucceeded,
		"failed_count":     valReport.FailedCount,
		"summary":          valReport.Summary,
		"checks":           valReport.Checks,
	})
	emitStep(stageValidator, "validator", "deterministic.validator", valStatus, valElapsed, valReport.Summary)

	// ---------------- Stage 4: Safe Dynamic Inline Cards ----------------
	tCards := uc.now()
	cards := BuildInlineCards(&pack, snap, analysis, debate)
	cardsElapsed := uc.now().Sub(tCards).Milliseconds()
	cp.TokenUsage.AddStage(stageInlineCards, cardsElapsed)
	cp.RecordStage(CompletedStage{
		Stage: stageInlineCards, Agent: "card_builder", Tool: "deterministic.cards",
		Status: "ok", ElapsedMS: cardsElapsed,
		Output: map[string]any{"count": len(cards)},
		At:     uc.now(),
	})
	if len(cards) > 0 {
		send("inline_cards", map[string]any{"cards": cards})
	}
	emitStep(stageInlineCards, "card_builder", "deterministic.cards", "ok", cardsElapsed, "")

	// ---------------- Finalize & Persist ----------------
	kind, confidence := decisionScore(analysis)
	if confidence != nil {
		analysis.Calibration = uc.calibrate(strings.Join(models, ","), strings.Join(prompts, ","), analysis.Composite)
	}
	analysis.LatencyMS = uc.now().Sub(start).Milliseconds()
	cp.Status = StatusDone
	saveCP()

	if uc.decisions != nil && decisionID > 0 {
		pctx, pcancel := persistCtx(parentCtx)
		defer pcancel()
		_ = uc.decisions.Finish(pctx, decisionID, DecisionRecord{
			Kind: kind, Symbol: sym, TraceID: trace,
			Content: toMap(map[string]any{
				"thread_id":  threadID,
				"mode":       string(mode),
				"pack":       pack,
				"result":     analysis,
				"debate":     debate,
				"validation": valReport,
				"cards":      cards,
			}),
			Confidence:    confidence,
			PromptVersion: strings.Join(prompts, ","),
			Model:         strings.Join(models, ","),
			Degraded:      analysis.Degraded,
			Discarded:     analysis.Discarded,
			LatencyMS:     int(analysis.LatencyMS),
		})
	}

	outcome := &StreamRunOutcome{
		ThreadID:     threadID,
		Status:       StatusDone,
		Mode:         mode,
		Symbol:       sym,
		DecisionID:   decisionID,
		Analysis:     analysis,
		Debate:       debate,
		Validation:   &valReport,
		InlineCards:  cards,
		MissingTasks: cp.UnrecoveredMissing(),
		TokenUsage:   cp.TokenUsage,
	}
	send("done", map[string]any{
		"status":        StatusDone,
		"decision_id":   decisionID,
		"symbol":        sym,
		"mode":          string(mode),
		"degraded":      analysis.Degraded,
		"discarded":     analysis.Discarded,
		"analysis":      analysis,
		"debate":        debate,
		"validation":    valReport,
		"inline_cards":  cards,
		"missing_tasks": cp.UnrecoveredMissing(),
		"token_usage":   cp.TokenUsage,
		"ai_generated":  true,
		"disclosure":    AIDisclosure,
	})
	return outcome, nil
}

// AskStream 流式追问接口（POST /api/brain/ask/stream），支持上下文取消、确定性校验与内联卡片。
func (uc *Usecase) AskStream(ctx context.Context, in AskStreamInput, emit StreamEmitter) (*StreamRunOutcome, error) {
	question := strings.TrimSpace(in.Question)
	if question == "" || utf8.RuneCountInString(question) > maxQuestionRunes {
		return nil, badRequest("question 不能为空，且不超过 %d 字", maxQuestionRunes)
	}
	if in.DecisionID <= 0 && strings.TrimSpace(in.Symbol) == "" {
		return nil, badRequest("decision_id 与 symbol 至少提供一项")
	}
	mode, err := ParseComputeMode(in.Mode)
	if err != nil {
		return nil, err
	}
	in.Question = question
	in.Mode = string(mode)
	if strings.TrimSpace(in.ThreadID) == "" {
		in.ThreadID = "thr-" + uuid.NewString()
	}
	// 同一个问题没答完才接着跑；换了问题或标的就重新来，不能拿上一问的答案应付。
	if cp, gerr := uc.checkpoints.Get(ctx, in.ThreadID); gerr == nil && cp.Kind == "ask" && cp.Status != StatusDone && cp.Status != StatusAborted {
		old := askStreamFromMeta(cp)
		sym, _ := normalizeSymbol(in.Symbol)
		if old.Question == question && old.DecisionID == in.DecisionID && (in.DecisionID > 0 || cp.Symbol == sym) {
			return uc.runAskStream(ctx, in, cp, emit)
		}
	}
	return uc.runAskStream(ctx, in, nil, emit)
}

func (uc *Usecase) runAskStream(parentCtx context.Context, in AskStreamInput, existing *RunCheckpoint, emit StreamEmitter) (*StreamRunOutcome, error) {
	mode, err := ParseComputeMode(in.Mode)
	if err != nil {
		return nil, err
	}
	question := strings.TrimSpace(in.Question)
	pane := strings.TrimSpace(in.Pane)
	if utf8.RuneCountInString(pane) > maxPaneRunes {
		pane = string([]rune(pane)[:maxPaneRunes])
	}
	threadID := strings.TrimSpace(in.ThreadID)
	if threadID == "" {
		threadID = "thr-" + uuid.NewString()
	}

	runCtx, cancel := context.WithTimeout(parentCtx, uc.runBudget(mode))
	defer cancel()
	handle := uc.runs.register(threadID, cancel)
	defer uc.runs.unregister(threadID, handle)

	start := uc.now()
	resumed := existing != nil
	sym := strings.TrimSpace(in.Symbol)
	if sym != "" {
		if norm, nerr := normalizeSymbol(sym); nerr == nil {
			sym = norm
		}
	}

	cp := existing
	if cp == nil {
		cp = &RunCheckpoint{
			ThreadID: threadID,
			Kind:     "ask",
			Symbol:   sym,
			Mode:     mode,
			Status:   StatusRunning,
			RequestMeta: map[string]any{
				"decision_id": in.DecisionID,
				"symbol":      sym,
				"question":    question,
				"pane":        pane,
				"mode":        string(mode),
				"levels":      toAny(in.Levels),
			},
			CreatedAt: start,
			UpdatedAt: start,
		}
	} else {
		cp.Status = StatusRunning
		cp.UpdatedAt = start
	}
	saveCP := func() {
		if handle.superseded.Load() {
			return
		}
		cp.TokenUsage.ElapsedMS = uc.now().Sub(start).Milliseconds()
		cp.UpdatedAt = uc.now()
		pctx, pcancel := persistCtx(parentCtx)
		defer pcancel()
		_ = uc.checkpoints.Upsert(pctx, cp)
	}
	saveCP()

	var emitMu sync.Mutex
	send := func(evName string, data map[string]any) {
		if emit == nil {
			return
		}
		if data == nil {
			data = map[string]any{}
		}
		data["thread_id"] = threadID
		emitMu.Lock()
		defer emitMu.Unlock()
		emit(SSEEvent{Event: evName, Data: data})
	}
	emitStep := func(stage, agent, tool, status string, elapsedMS int64, detail string) {
		payload := map[string]any{
			"stage": stage, "agent": agent, "tool": tool, "status": status, "elapsed_ms": elapsedMS,
		}
		if detail != "" {
			payload["detail"] = detail
		}
		send("step_update", payload)
	}
	emitDelta := func(ch, text string) {
		streamTextChunks(runCtx, text, 24, func(chunk string) {
			send("token_delta", map[string]any{"channel": ch, "delta": chunk})
		})
	}

	send("run_started", map[string]any{
		"kind": "ask", "symbol": sym, "mode": string(mode), "resumed": resumed,
		"started_at": start.Format(time.RFC3339),
	})

	checkInterrupt := func() (*StreamRunOutcome, bool) {
		status, reason, stopped := interruption(handle, runCtx)
		if !stopped {
			return nil, false
		}
		cp.Status = status
		saveCP()
		send(status, map[string]any{"status": status, "completed_stages": cp.CompletedStages, "reason": reason})
		return &StreamRunOutcome{ThreadID: threadID, Status: status, Mode: mode, Symbol: cp.Symbol, TokenUsage: cp.TokenUsage}, true
	}

	// Stage 1: Load Ask Context（支持断点恢复与缺数补跑复用）
	stages := cp.StageMap()
	var pack FactPack
	var bars []Bar
	var prior []byte
	traceID := newTrace("")
	if st, ok := stages[stageAskContext]; ok && st.Output != nil && st.Output["pack"] != nil {
		_ = fromMap(st.Output["pack"], &pack)
		if p, ok := st.Output["prior"].(string); ok && p != "" {
			prior = []byte(p)
		}
		if tr, ok := st.Output["trace_id"].(string); ok && tr != "" {
			traceID = tr
		}
		if pack.Symbol != "" {
			sym = pack.Symbol
			cp.Symbol = sym
		}
		emitStep(stageAskContext, "context_loader", "checkpoint.restore", "skipped", 0, "从检查点恢复追问上下文")
	} else {
		tCtx := uc.now()
		emitStep(stageAskContext, "context_loader", "decision.load", "running", 0, "加载追问上下文事实包")
		ctxStatus := "ok"
		if in.DecisionID > 0 {
			parent, err := uc.decisions.Get(runCtx, in.DecisionID)
			if err != nil {
				if out, stopped := checkInterrupt(); stopped {
					return out, nil
				}
				cp.Status = StatusFailed
				saveCP()
				return nil, err
			}
			if err := fromMap(parent.Content["pack"], &pack); err != nil || (len(pack.Facts) == 0 && len(pack.Intel) == 0) {
				berr := badRequest("记录 %d 没有事实包，不能追问", in.DecisionID)
				cp.Status = StatusFailed
				saveCP()
				return nil, berr
			}
			prior, _ = json.Marshal(parent.Content["result"])
			traceID = parent.TraceID
			sym = parent.Symbol
			cp.Symbol = sym
		} else {
			var missing []MissingTask
			pack, bars, missing = uc.loadPackWithMissing(runCtx, sym, uc.now(), AnalyzeInput{Symbol: sym}, &cp.TokenUsage)
			if out, stopped := checkInterrupt(); stopped {
				return out, nil
			}
			cp.MissingTasks = mergeMissingTasks(cp.MissingTasks, missing)
			if len(missing) > 0 {
				ctxStatus = "degraded"
			}
		}
		ctxElapsed := uc.now().Sub(tCtx).Milliseconds()
		cp.TokenUsage.AddStage(stageAskContext, ctxElapsed)
		cp.RecordStage(CompletedStage{
			Stage: stageAskContext, Agent: "context_loader", Tool: "decision.load",
			Status: ctxStatus, ElapsedMS: ctxElapsed,
			Output: map[string]any{
				"pack":     toMap(pack),
				"prior":    string(prior),
				"trace_id": traceID,
			},
			At: uc.now(),
		})
		saveCP()
		emitStep(stageAskContext, "context_loader", "decision.load", ctxStatus, ctxElapsed, "")
	}

	if unrec := cp.UnrecoveredMissing(); len(unrec) > 0 {
		send("missing_tasks", map[string]any{"items": unrec})
	}
	if out, stopped := checkInterrupt(); stopped {
		return out, nil
	}

	decisionID := 0
	if uc.decisions != nil {
		if id, derr := uc.decisions.Begin(runCtx, "ask", sym, traceID); derr == nil {
			decisionID = id
		}
	}

	// Stage 2: Ask LLM（支持断点跳过已完成问答）
	reply := &AskReply{DecisionID: decisionID}
	var respModel string
	if st, ok := cp.StageMap()[stageAskAnswer]; reusable(st, ok) && st.Output["answer"] != nil {
		if a, ok := st.Output["answer"].(string); ok {
			reply.Answer = a
		}
		_ = fromMap(st.Output["evidence"], &reply.Evidence)
		if deg, ok := st.Output["degraded"].(bool); ok {
			reply.Degraded = deg
		}
		if disc, ok := st.Output["discarded"].(bool); ok {
			reply.Discarded = disc
		}
		if rsn, ok := st.Output["reason"].(string); ok {
			reply.Reason = rsn
		}
		if m, ok := st.Output["model"].(string); ok {
			respModel = m
		}
		emitStep(stageAskAnswer, "qa_assistant", "checkpoint.restore", "skipped", 0, "从检查点恢复追问解答")
	} else {
		tAsk := uc.now()
		emitStep(stageAskAnswer, "qa_assistant", "llm.ask", "running", 0, "生成基于事实包的追问解答")
		tier := uc.settings().tier("ask")
		if mode == ModeFast {
			tier = llm.Small
		}
		user := renderPack(&pack)
		if len(prior) > 0 {
			user += "[此前结论]\n" + escapeData(string(prior)) + "\n"
		}
		user += "[问题]\n" + escapeData(question) + "\n"
		ids := pack.ids()
		nums := packNumbers(&pack, string(prior)).asked(question)
		out, resp, aerr := callJSONWithTier(runCtx, uc, tier, callSpec{
			task: "ask", prompt: askPrompt, prio: llm.Intraday, trace: traceID, decision: decisionID, user: user,
		}, func(o *askOut) error { return o.check(ids, nums) })
		cp.TokenUsage.AddLLM(resp.PromptTokens, resp.CompletionTokens)
		askElapsed := uc.now().Sub(tAsk).Milliseconds()
		cp.TokenUsage.AddStage(stageAskAnswer, askElapsed)
		respModel = resp.Model

		if outInt, stopped := checkInterrupt(); stopped {
			return outInt, nil
		}

		askStatus := "ok"
		switch {
		case aerr == nil:
			reply.Answer, reply.Evidence = out.Answer, out.Evidence
			emitDelta("answer", reply.Answer)
		case errors.Is(aerr, llm.ErrInvalid):
			reply.Discarded, reply.Reason = true, "模型输出两次不合格："+invalidReason(aerr)
			askStatus = "failed"
		default:
			reply.Degraded, reply.Reason = true, "模型不可用："+aerr.Error()
			askStatus = "degraded"
		}
		cp.RecordStage(CompletedStage{
			Stage: stageAskAnswer, Agent: "qa_assistant", Tool: "llm.ask",
			Status: askStatus, ElapsedMS: askElapsed,
			Output: map[string]any{
				"answer":    reply.Answer,
				"evidence":  reply.Evidence,
				"degraded":  reply.Degraded,
				"discarded": reply.Discarded,
				"reason":    reply.Reason,
				"model":     respModel,
			},
			At: uc.now(),
		})
		saveCP()
		emitStep(stageAskAnswer, "qa_assistant", "llm.ask", askStatus, askElapsed, reply.Reason)
	}

	if outInt, stopped := checkInterrupt(); stopped {
		return outInt, nil
	}

	// Stage 3: Deterministic Validator on Answer
	snap := BuildMarketSnapshot(&pack, bars)
	tVal := uc.now()
	emitStep(stageValidator, "validator", "deterministic.validator", "running", 0, "校验追问数字一致性")
	validator := NewDeterministicValidator()
	valReport := validator.ValidateAndRepair(runCtx, &pack, snap, []ValidateField{{Name: "answer", Text: reply.Answer}}, in.Levels,
		func(rctx context.Context, failed []ValidationCheck) ([]ValidateField, *LevelClaim, error) {
			if rctx.Err() != nil {
				return nil, nil, rctx.Err()
			}
			repaired, rresp, rerr := uc.attemptTargetedRepair(rctx, &pack, snap, reply.Answer, failed, llm.Intraday, traceID, decisionID)
			cp.TokenUsage.AddLLM(rresp.PromptTokens, rresp.CompletionTokens)
			if rerr != nil {
				return nil, nil, rerr
			}
			reply.Answer = repaired
			emitDelta("validator", "【定向纠偏】"+repaired)
			return []ValidateField{{Name: "answer", Text: reply.Answer}}, in.Levels, nil
		})
	valElapsed := uc.now().Sub(tVal).Milliseconds()
	if outInt, stopped := checkInterrupt(); stopped {
		return outInt, nil
	}
	cp.TokenUsage.AddStage(stageValidator, valElapsed)
	cp.ValidatorChecks = valReport.Checks
	if valReport.Degraded {
		reply.Degraded = true
		if reply.Reason == "" {
			reply.Reason = valReport.Summary
		} else {
			reply.Reason += "；" + valReport.Summary
		}
	}
	cp.RecordStage(CompletedStage{
		Stage: stageValidator, Agent: "validator", Tool: "deterministic.validator",
		Status: statusBool(valReport.Passed), ElapsedMS: valElapsed,
		Output: map[string]any{"passed": valReport.Passed, "failed_count": valReport.FailedCount},
		At:     uc.now(),
	})
	send("validation_result", map[string]any{
		"passed": valReport.Passed, "degraded": valReport.Degraded,
		"repair_attempted": valReport.RepairAttempted, "repair_succeeded": valReport.RepairSucceeded,
		"failed_count": valReport.FailedCount, "summary": valReport.Summary, "checks": valReport.Checks,
	})
	emitStep(stageValidator, "validator", "deterministic.validator", statusBool(valReport.Passed), valElapsed, valReport.Summary)

	// Stage 4: Safe Inline Cards
	cards := BuildInlineCards(&pack, snap, nil, nil)
	if len(cards) > 0 {
		send("inline_cards", map[string]any{"cards": cards})
	}

	cp.Status = StatusDone
	saveCP()

	if uc.decisions != nil && decisionID > 0 {
		pctx, pcancel := persistCtx(parentCtx)
		defer pcancel()
		_ = uc.decisions.Finish(pctx, decisionID, DecisionRecord{
			Kind: "ask", Symbol: sym, TraceID: traceID,
			Content: toMap(map[string]any{
				"thread_id":  threadID,
				"parent_id":  in.DecisionID,
				"question":   question,
				"pane":       pane,
				"result":     reply,
				"validation": valReport,
				"cards":      cards,
			}),
			PromptVersion: askPrompt.Tag(),
			Model:         respModel,
			Degraded:      reply.Degraded,
			Discarded:     reply.Discarded,
			LatencyMS:     int(uc.now().Sub(start).Milliseconds()),
		})
	}

	outcome := &StreamRunOutcome{
		ThreadID: threadID, Status: StatusDone, Mode: mode, Symbol: sym,
		DecisionID: decisionID, Answer: reply, Validation: &valReport,
		InlineCards: cards, MissingTasks: cp.UnrecoveredMissing(), TokenUsage: cp.TokenUsage,
	}
	send("done", map[string]any{
		"status": StatusDone, "decision_id": decisionID, "symbol": sym, "mode": string(mode),
		"degraded": reply.Degraded, "discarded": reply.Discarded,
		"answer": reply, "validation": valReport, "inline_cards": cards,
		"missing_tasks": cp.UnrecoveredMissing(), "token_usage": cp.TokenUsage,
		"ai_generated": true, "disclosure": AIDisclosure,
	})
	return outcome, nil
}

// loadPackWithMissing 独立采集每路权威数据，单路失败记录为 MissingTask 而不中断整次研判（严守「没取到≠0」）。
func (uc *Usecase) loadPackWithMissing(ctx context.Context, sym string, asOf time.Time, in AnalyzeInput, usage *TokenTelemetry) (FactPack, []Bar, []MissingTask) {
	var missing []MissingTask
	addMiss := func(tool, reason string) {
		missing = append(missing, MissingTask{
			ID:     fmt.Sprintf("mt-%s-%s", strings.ReplaceAll(tool, ".", "_"), sym),
			Stage:  stageFacts,
			Tool:   tool,
			Params: map[string]any{"symbol": sym, "as_of": asOf.Format(time.RFC3339)},
			Reason: reason,
		})
	}

	if strings.TrimSpace(in.Phase) == "" {
		usage.ToolCalls++
		if phase, err := uc.market.Phase(ctx, asOf); err != nil {
			addMiss("market.phase", "market_sentiment: "+err.Error())
		} else {
			in.Phase = phase
		}
	}
	usage.ToolCalls++
	factors, ferr := uc.market.Factors(ctx, sym, asOf)
	if ferr != nil {
		addMiss("market.factors", "stock_factor: "+ferr.Error())
	}
	usage.ToolCalls++
	info, ierr := uc.market.Stock(ctx, sym)
	if ierr != nil {
		addMiss("market.stock", "stock_basic: "+ierr.Error())
	}
	info = pointInTime(info, isReplay(asOf, uc.now()))
	n := barsForPack
	if len(factors) > 0 {
		n = 2 // 保留至少 2 根日线以便拿到权威昨收价计算 A 股涨跌停价
	}
	usage.ToolCalls++
	bars, berr := uc.market.DailyBars(ctx, sym, asOf, n)
	if berr != nil {
		addMiss("market.daily_bars", "market_data: "+berr.Error())
	}
	usage.ToolCalls++
	news, nerr := uc.market.StockNews(ctx, sym, asOf.Add(-newsWindow), asOf, newsForPack)
	if nerr != nil {
		addMiss("market.news", "news_sentiment: "+nerr.Error())
	}

	pack := buildPack(sym, asOf, info, bars, factors, news, in)
	pack.Facts = mergeFacts(pack.Facts, prevCloseFact(bars, asOf))
	if uc.settings().KBEnabled && uc.knowledge != nil {
		usage.ToolCalls++
		pack = uc.attachKBCases(ctx, pack)
		if pack.Meta != nil {
			if kbMiss, ok := pack.Meta["kb_missing"].(bool); ok && kbMiss {
				addMiss("kb.similar_cases", "M04 知识库检索不可用或降级")
			}
		}
	}
	return pack, bars, missing
}

// prevCloseFact 给出计算涨跌停用的昨收。盘中最后一根日线是上一交易日，它的收盘就是昨收；
// 封盘后最后一根才是当日，昨收取再前一根。取错会把涨跌停区间整体错开一天。
func prevCloseFact(bars []Bar, asOf time.Time) []Fact {
	i := len(bars) - 1
	if i >= 0 && !bars[i].Time.IsZero() && !shDate(bars[i].Time).Before(shDate(asOf)) {
		i--
	}
	if i < 0 || bars[i].Close <= 0 {
		return nil
	}
	return []Fact{{ID: "F:prev_close", Label: "昨收价", Value: round(bars[i].Close, 2), Unit: "元", Dim: Technical}}
}

func (uc *Usecase) scoreDimsStream(
	ctx context.Context,
	pack *FactPack,
	res *Analysis,
	prio llm.Priority,
	usage *TokenTelemetry,
	emitStep func(stage, agent, tool, status string, elapsedMS int64, detail string),
	emitDelta func(ch, delta string),
) (prompts, models []string) {
	scores := make([]DimScore, len(Dims))
	errs := make([]error, len(Dims))
	var usageMu sync.Mutex
	var wg sync.WaitGroup
	for i, d := range Dims {
		if !hasDimData(pack, d) {
			scores[i] = DimScore{
				Dim: d, Score: neutralScore, Source: "rule",
				Reasons: []Reason{{Text: "缺少" + dimNames[d] + "数据，按中性处理"}},
			}
			emitStep("dim_"+string(d), string(d)+"_analyst", "rule.neutral", "skipped", 0, "缺少维度数据，按中性处理")
			continue
		}
		scores[i] = DimScore{Dim: d, Source: "failed"}
		wg.Add(1)
		go func(i int, d Dim) {
			defer wg.Done()
			t0 := uc.now()
			emitStep("dim_"+string(d), string(d)+"_analyst", "llm."+string(d), "running", 0, "分析"+dimNames[d])
			p := dimPrompts[d]
			view := dimView(pack, d)
			user, ids, nums := renderPack(&view), view.ids(), packNumbers(&view)
			out, resp, err := callJSON(ctx, uc, callSpec{
				task: string(d), prompt: p, prio: prio, trace: res.TraceID, decision: res.DecisionID, user: user,
			}, func(o *dimOut) error { return o.check(ids, nums) })
			usageMu.Lock()
			usage.AddLLM(resp.PromptTokens, resp.CompletionTokens)
			usageMu.Unlock()
			elapsed := uc.now().Sub(t0).Milliseconds()
			errs[i] = err
			if err == nil {
				scores[i] = DimScore{Dim: d, Score: out.score(), Reasons: out.Reasons, Risks: out.Risks, Source: "model", Model: resp.Model}
				if len(out.Reasons) > 0 {
					emitDelta(string(d), fmt.Sprintf("【%s %d分】%s\n", dimNames[d], out.score(), out.Reasons[0].Text))
				}
				emitStep("dim_"+string(d), string(d)+"_analyst", "llm."+string(d), "done", elapsed, "")
			} else {
				emitStep("dim_"+string(d), string(d)+"_analyst", "llm."+string(d), "failed", elapsed, err.Error())
			}
		}(i, d)
	}
	wg.Wait()

	for i, d := range Dims {
		if scores[i].Source == "model" || errs[i] != nil {
			prompts = append(prompts, dimPrompts[d].Tag())
		}
		models = appendModel(models, scores[i].Model)
	}
	var invalid, unavailable []string
	for i, err := range errs {
		switch {
		case err == nil:
		case errors.Is(err, llm.ErrInvalid):
			invalid = append(invalid, dimNames[Dims[i]]+"："+invalidReason(err))
		default:
			unavailable = append(unavailable, dimNames[Dims[i]]+"："+err.Error())
		}
	}
	res.Dims = scores
	switch {
	case len(invalid) > 0:
		res.Discarded = true
		res.Reason = "模型输出两次不合格，丢弃候选。" + strings.Join(invalid, "；")
		return prompts, models
	case len(unavailable) > 0:
		uc.degrade(res, "模型不可用，退回规则分。"+strings.Join(unavailable, "；"))
		return prompts, models
	}
	byDim := map[Dim]int{}
	for _, s := range scores {
		byDim[s.Dim] = s.Score
	}
	res.Weighted, res.Composite = composite(byDim, uc.settings().Weights, res.PhaseCoef)
	return prompts, models
}

func (uc *Usecase) synthesizeWithResp(ctx context.Context, pack *FactPack, res *Analysis, prio llm.Priority) (string, string, llm.Response, bool) {
	user, nums := synthesisInput(pack, res)
	ids := pack.ids()
	out, resp, err := callJSON(ctx, uc, callSpec{
		task: "synthesis", prompt: synthesisPrompt, prio: prio, trace: res.TraceID, decision: res.DecisionID, user: user,
	}, func(o *summaryOut) error { return o.check(ids, nums) })
	if err == nil {
		res.Summary, res.SummaryEvidence = out.Summary, out.Evidence
		return synthesisPrompt.Tag(), resp.Model, resp, true
	}
	uc.log.Warnf("analyze stream %s: synthesis fallback: %v", res.Symbol, err)
	res.Summary, res.SummaryEvidence = fallbackSummary(res.Dims)
	return synthesisPrompt.Tag(), resp.Model, resp, false
}

func (uc *Usecase) attemptTargetedRepair(
	ctx context.Context,
	pack *FactPack,
	snap MarketSnapshot,
	original string,
	failed []ValidationCheck,
	prio llm.Priority,
	trace string,
	decisionID int,
) (string, llm.Response, error) {
	var b strings.Builder
	b.WriteString(renderPack(pack))
	b.WriteString("[权威行情快照]\n")
	snapRaw, _ := json.Marshal(snap)
	b.WriteString(escapeData(string(snapRaw)) + "\n")
	b.WriteString("[原输出]\n" + escapeData(original) + "\n")
	b.WriteString("[失败检查项]\n")
	for _, f := range failed {
		fmt.Fprintf(&b, "- [%s] %s：%s（期望 %s）\n", f.Kind, f.Claim, f.Message, f.Expected)
	}
	user := b.String()
	ids := pack.ids()
	nums := packNumbers(pack)
	out, resp, err := callJSONWithTier(ctx, uc, llm.Small, callSpec{
		task: "validator_repair", prompt: validatorRepairPrompt, prio: prio, trace: trace, decision: decisionID, user: user,
	}, func(o *summaryOut) error { return o.check(ids, nums) })
	if err != nil {
		return "", resp, err
	}
	return out.Summary, resp, nil
}

// callJSONWithTier 允许显式指定模型档位（如 fast 模式强制 llm.Small）。
func callJSONWithTier[T any](ctx context.Context, uc *Usecase, tier llm.Tier, spec callSpec, check func(*T) error) (T, llm.Response, error) {
	msgs := []llm.Message{{Role: "system", Content: spec.prompt.System}, {Role: "user", Content: spec.user}}
	var decision *int
	if spec.decision > 0 {
		decision = &spec.decision
	}
	var zero T
	for attempt := 1; ; attempt++ {
		var cur T
		resp, err := uc.llm.Chat(ctx, llm.Request{
			Task: spec.task, Tier: tier, Priority: spec.prio, Messages: msgs,
			TraceID: spec.trace, PromptVersion: spec.prompt.Tag(), PromptHash: spec.prompt.Hash(),
			Attempt: attempt, DecisionID: decision,
			Validate: func(content string) error {
				cur = zero
				if err := decodeJSON(content, &cur); err != nil {
					return err
				}
				return check(&cur)
			},
		})
		if err == nil {
			return cur, resp, nil
		}
		if !errors.Is(err, llm.ErrInvalid) || attempt >= 2 {
			return zero, resp, err
		}
		msgs = append(msgs,
			llm.Message{Role: "assistant", Content: resp.Content},
			llm.Message{Role: "user", Content: fmt.Sprintf(retryHint, invalidReason(err))},
		)
	}
}

func (uc *Usecase) repairFailedFields(
	ctx context.Context,
	pack *FactPack,
	snap MarketSnapshot,
	analysis *Analysis,
	debate *DebateResult,
	failed []ValidationCheck,
	prio llm.Priority,
	trace string,
	decisionID int,
	usage *TokenTelemetry,
	emitDelta func(ch, delta string),
) (bool, error) {
	byField := map[string][]ValidationCheck{}
	var fieldOrder []string
	for _, f := range failed {
		name := f.Field
		if name == "" || name == "levels" || strings.HasPrefix(name, "levels.") {
			name = "summary"
		}
		if _, ok := byField[name]; !ok {
			fieldOrder = append(fieldOrder, name)
		}
		byField[name] = append(byField[name], f)
	}

	repairedAny := false
	for _, fieldName := range fieldOrder {
		if ctx.Err() != nil {
			return repairedAny, ctx.Err()
		}
		checks := byField[fieldName]
		orig, setter, ok := lookupValidationFieldMutator(analysis, debate, fieldName)
		if !ok {
			continue
		}
		repaired, resp, err := uc.attemptTargetedRepair(ctx, pack, snap, orig, checks, prio, trace, decisionID)
		if usage != nil {
			usage.AddLLM(resp.PromptTokens, resp.CompletionTokens)
		}
		if err != nil {
			return repairedAny, err
		}
		setter(repaired)
		repairedAny = true
		if emitDelta != nil {
			emitDelta("validator", fmt.Sprintf("【定向纠偏·%s】%s", fieldName, repaired))
		}
	}
	return repairedAny, nil
}

func lookupValidationFieldMutator(analysis *Analysis, debate *DebateResult, fieldName string) (string, func(string), bool) {
	if fieldName == "summary" && analysis != nil {
		return analysis.Summary, func(s string) { analysis.Summary = s }, true
	}
	if strings.HasPrefix(fieldName, "dims.") && analysis != nil {
		rest := strings.TrimPrefix(fieldName, "dims.")
		lb := strings.IndexByte(rest, '[')
		rb := strings.IndexByte(rest, ']')
		if lb > 0 && rb > lb+1 {
			dimStr := rest[:lb]
			idx := 0
			if _, err := fmt.Sscanf(rest[lb+1:rb], "%d", &idx); err == nil {
				for di := range analysis.Dims {
					if string(analysis.Dims[di].Dim) == dimStr && idx >= 0 && idx < len(analysis.Dims[di].Reasons) {
						dIdx, rIdx := di, idx
						return analysis.Dims[dIdx].Reasons[rIdx].Text, func(s string) {
							analysis.Dims[dIdx].Reasons[rIdx].Text = s
						}, true
					}
				}
			}
		}
	}
	if debate != nil {
		if fieldName == "debate.redline" {
			return debate.InvalidationRedline, func(s string) { debate.InvalidationRedline = s }, true
		}
		if fieldName == "debate.judge" {
			return debate.JudgeSummary, func(s string) { debate.JudgeSummary = s }, true
		}
		if strings.HasPrefix(fieldName, "debate.bull[") && strings.HasSuffix(fieldName, "]") {
			idx := 0
			if _, err := fmt.Sscanf(fieldName, "debate.bull[%d]", &idx); err == nil && idx >= 0 && idx < len(debate.BullThesis) {
				bIdx := idx
				return debate.BullThesis[bIdx].Point, func(s string) { debate.BullThesis[bIdx].Point = s }, true
			}
		}
		if strings.HasPrefix(fieldName, "debate.bear[") && strings.HasSuffix(fieldName, "]") {
			idx := 0
			if _, err := fmt.Sscanf(fieldName, "debate.bear[%d]", &idx); err == nil && idx >= 0 && idx < len(debate.BearPreMortem) {
				bIdx := idx
				orig := debate.BearPreMortem[bIdx].FailureMode + " " + debate.BearPreMortem[bIdx].Trigger
				return orig, func(s string) {
					debate.BearPreMortem[bIdx].FailureMode = s
					debate.BearPreMortem[bIdx].Trigger = ""
				}, true
			}
		}
		if strings.HasPrefix(fieldName, "debate.committee.") {
			roleName := strings.TrimPrefix(fieldName, "debate.committee.")
			for ci := range debate.Committee {
				if string(debate.Committee[ci].Role) == roleName {
					cIdx := ci
					return debate.Committee[cIdx].Thesis, func(s string) { debate.Committee[cIdx].Thesis = s }, true
				}
			}
		}
	}
	return "", nil, false
}

func collectValidationFields(analysis *Analysis, debate *DebateResult) []ValidateField {
	var fields []ValidateField
	if analysis != nil {
		if strings.TrimSpace(analysis.Summary) != "" {
			fields = append(fields, ValidateField{Name: "summary", Text: analysis.Summary})
		}
		for _, d := range analysis.Dims {
			for i, r := range d.Reasons {
				fields = append(fields, ValidateField{Name: fmt.Sprintf("dims.%s[%d]", d.Dim, i), Text: r.Text})
			}
		}
	}
	if debate != nil {
		for i, b := range debate.BullThesis {
			fields = append(fields, ValidateField{Name: fmt.Sprintf("debate.bull[%d]", i), Text: b.Point})
		}
		for i, b := range debate.BearPreMortem {
			fields = append(fields, ValidateField{Name: fmt.Sprintf("debate.bear[%d]", i), Text: b.FailureMode + " " + b.Trigger})
		}
		if strings.TrimSpace(debate.InvalidationRedline) != "" {
			fields = append(fields, ValidateField{Name: "debate.redline", Text: debate.InvalidationRedline})
		}
		if strings.TrimSpace(debate.JudgeSummary) != "" {
			fields = append(fields, ValidateField{Name: "debate.judge", Text: debate.JudgeSummary})
		}
	}
	return fields
}

func streamTextChunks(ctx context.Context, text string, chunkRunes int, fn func(string)) {
	if text == "" || fn == nil {
		return
	}
	if chunkRunes <= 0 {
		chunkRunes = 24
	}
	runes := []rune(text)
	for i := 0; i < len(runes); i += chunkRunes {
		if ctx.Err() != nil {
			return
		}
		end := i + chunkRunes
		if end > len(runes) {
			end = len(runes)
		}
		fn(string(runes[i:end]))
	}
}

func mergeMissingTasks(existing, added []MissingTask) []MissingTask {
	idx := map[string]int{}
	out := append([]MissingTask(nil), existing...)
	for i, m := range out {
		idx[m.ID] = i
	}
	for _, m := range added {
		if i, ok := idx[m.ID]; ok {
			if !out[i].Recovered {
				out[i].Reason = m.Reason
			}
			continue
		}
		idx[m.ID] = len(out)
		out = append(out, m)
	}
	return out
}

func statusBool(ok bool) string {
	if ok {
		return "ok"
	}
	return "degraded"
}

// restoreAnalysis 恢复阶段产物，但保留本次运行自己的记录编号和链路号。
func restoreAnalysis(raw any, a *Analysis) {
	id, trace := a.DecisionID, a.TraceID
	_ = fromMap(raw, a)
	a.DecisionID, a.TraceID = id, trace
}

func analyzeStreamFromMeta(cp *RunCheckpoint) AnalyzeStreamInput {
	in := AnalyzeStreamInput{
		AnalyzeInput: AnalyzeInput{
			Symbol: cp.Symbol,
		},
		Mode:     string(cp.Mode),
		ThreadID: cp.ThreadID,
	}
	if cp.RequestMeta == nil {
		return in
	}
	if s, ok := cp.RequestMeta["name"].(string); ok {
		in.Name = s
	}
	if s, ok := cp.RequestMeta["trace_id"].(string); ok {
		in.TraceID = s
	}
	if s, ok := cp.RequestMeta["phase"].(string); ok {
		in.Phase = s
	}
	if v, ok := cp.RequestMeta["rule_score"].(float64); ok {
		in.RuleScore = v
	}
	if s, ok := cp.RequestMeta["as_of"].(string); ok && s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			in.AsOf = t
		}
	}
	in.live, _ = cp.RequestMeta["live"].(bool)
	_ = fromMap(cp.RequestMeta["facts"], &in.Facts)
	_ = fromMap(cp.RequestMeta["intel"], &in.Intel)
	_ = fromMap(cp.RequestMeta["levels"], &in.Levels)
	return in
}

// toAny 转成 JSON 通用值，检查点走内存和走库读回来的形状一致。空值返回 nil。
func toAny(v any) any {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return nil
	}
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func askStreamFromMeta(cp *RunCheckpoint) AskStreamInput {
	in := AskStreamInput{
		Symbol:   cp.Symbol,
		Mode:     string(cp.Mode),
		ThreadID: cp.ThreadID,
	}
	if cp.RequestMeta == nil {
		return in
	}
	if v, ok := cp.RequestMeta["decision_id"].(float64); ok {
		in.DecisionID = int(v)
	} else if v, ok := cp.RequestMeta["decision_id"].(int); ok {
		in.DecisionID = v
	}
	if s, ok := cp.RequestMeta["question"].(string); ok {
		in.Question = s
	}
	if s, ok := cp.RequestMeta["pane"].(string); ok {
		in.Pane = s
	}
	_ = fromMap(cp.RequestMeta["levels"], &in.Levels)
	return in
}
