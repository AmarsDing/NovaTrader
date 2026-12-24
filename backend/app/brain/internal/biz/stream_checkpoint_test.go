package biz

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"server/pkg/llm"
	"server/pkg/tradecal"
)

func fullModeReply(req llm.Request) (string, error) {
	switch req.Task {
	case "fast_analyze":
		return `{"score":74,"summary":"7B 极速研判偏多，量价结构健康","risks":["留意短线波动"],"evidence":["F:close"]}`, nil
	case "synthesis":
		return `{"summary":"四维结论偏多，注意短线回撤风险","evidence":["F:close"]}`, nil
	case "debate_bull":
		return `{"theses":[{"point":"趋势延续与回购公告形成共振","evidence":["F:close","N:7"],"confidence":76}]}`, nil
	case "debate_bear":
		return `{"premortems":[{"failure_mode":"高位获利盘兑现","trigger":"放量跌破均线支撑","severity":"medium","evidence":["F:close"]}]}`, nil
	case "debate_judge":
		return `{"invalidation_redline":"放量跌破均线支撑即触发证伪","disagreement_score":52,"judge_summary":"整体偏多但需防范高位分歧","evidence":["F:close","N:7"]}`, nil
	case "ask":
		return `{"answer":"依据最新收盘与回购公告，当前结构偏强","evidence":["F:close","N:7"]}`, nil
	default:
		return validDim(75, evidenceFor(req.Task)), nil
	}
}

func collectEvents(evs *[]SSEEvent) StreamEmitter {
	var mu sync.Mutex
	return func(ev SSEEvent) {
		mu.Lock()
		*evs = append(*evs, ev)
		mu.Unlock()
	}
}

func hasEvent(evs []SSEEvent, name string) bool {
	for _, e := range evs {
		if e.Event == name {
			return true
		}
	}
	return false
}

func TestAnalyzeStreamThreeComputeTiers(t *testing.T) {
	for _, tc := range []struct {
		mode       string
		wantDebate bool
		wantFast   bool
	}{
		{"fast", false, true},
		{"standard", false, false},
		{"deep", true, false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			e := newEnv(fullModeReply)
			var evs []SSEEvent
			out, err := e.uc.AnalyzeStream(context.Background(), AnalyzeStreamInput{
				AnalyzeInput: AnalyzeInput{Symbol: "600519.SH", RuleScore: 60, Phase: "WARM"},
				Mode:         tc.mode,
			}, collectEvents(&evs))
			if err != nil {
				t.Fatalf("AnalyzeStream(%s) err = %v", tc.mode, err)
			}
			if out.Status != StatusDone || out.Analysis == nil || out.Validation == nil || !out.Validation.Passed {
				t.Fatalf("unexpected outcome for %s: %+v", tc.mode, out)
			}
			for _, reqEv := range []string{"run_started", "step_update", "token_delta", "validation_result", "inline_cards", "done"} {
				if !hasEvent(evs, reqEv) {
					t.Fatalf("mode %s missing required SSE event %q", tc.mode, reqEv)
				}
			}
			if tc.wantDebate && (out.Debate == nil || len(out.Debate.BullThesis) != 2 || len(out.Debate.BearPreMortem) != 2 || out.Debate.InvalidationRedline == "") {
				t.Fatalf("deep mode must produce 2-round debate + redline, got %+v", out.Debate)
			}
			if !tc.wantDebate && out.Debate != nil {
				t.Fatalf("mode %s should not run debate", tc.mode)
			}
			tasks := e.llm.tasks()
			if tc.wantFast {
				if tasks["fast_analyze"] != 1 || tasks["technical"] != 0 {
					t.Fatalf("fast mode expected only fast_analyze, got tasks=%v", tasks)
				}
				// 确认 fast 模式路由到了 Small 档（7B）
				if e.llm.calls[0].Tier != llm.Small {
					t.Fatalf("fast mode expected llm.Small tier, got %s", e.llm.calls[0].Tier)
				}
			} else if tasks["technical"] == 0 || tasks["synthesis"] == 0 {
				t.Fatalf("mode %s expected 4D + synthesis, got tasks=%v", tc.mode, tasks)
			}
		})
	}
}

func TestAnalyzeStreamContextCancellationAbortsDownstreamLLM(t *testing.T) {
	blk := &blockingLLM{started: make(chan struct{})}
	e := newEnv(nil)
	e.uc.llm = blk

	ctx, cancel := context.WithCancel(context.Background())
	var evs []SSEEvent
	done := make(chan *StreamRunOutcome, 1)
	go func() {
		out, _ := e.uc.AnalyzeStream(ctx, AnalyzeStreamInput{
			AnalyzeInput: AnalyzeInput{Symbol: "600519.SH", RuleScore: 55, Phase: "WARM"},
			Mode:         "fast",
			ThreadID:     "thr-abort-test",
		}, collectEvents(&evs))
		done <- out
	}()

	<-blk.started
	cancel()
	out := <-done
	// 断线不是用户中止：下游模型调用要停，检查点留在 paused，前端重连才能接着跑。
	if out == nil || out.Status != StatusPaused {
		t.Fatalf("expected StatusPaused, got %+v", out)
	}
	if !hasEvent(evs, "paused") {
		t.Fatalf("expected paused SSE event, got %+v", evs)
	}
	cp, err := e.uc.GetCheckpoint(context.Background(), "thr-abort-test")
	if err != nil || cp.Status != StatusPaused {
		t.Fatalf("expected persisted paused checkpoint, got cp=%+v err=%v", cp, err)
	}
	e.uc.llm = &fakeLLM{reply: fullModeReply}
	resumed, err := e.uc.ResumeCheckpoint(context.Background(), "thr-abort-test", nil)
	if err != nil || resumed.Status != StatusDone || resumed.Analysis == nil {
		t.Fatalf("断线后应能续跑: %+v %v", resumed, err)
	}
}

// pauseableLLM 在收到第一个任务调用时触发信号并等待 ctx 取消，便于确定性测试暂停→恢复流程。
type pauseableLLM struct {
	mu           sync.Mutex
	blockTask    string
	blockedOnce  bool
	entered      chan struct{}
	delegate     func(llm.Request) (string, error)
	invokedTasks map[string]int
}

func (p *pauseableLLM) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	p.mu.Lock()
	if p.invokedTasks == nil {
		p.invokedTasks = map[string]int{}
	}
	p.invokedTasks[req.Task]++
	shouldBlock := req.Task == p.blockTask && !p.blockedOnce
	if shouldBlock {
		p.blockedOnce = true
	}
	p.mu.Unlock()

	if shouldBlock {
		close(p.entered)
		<-ctx.Done()
		return llm.Response{}, ctx.Err()
	}
	content, err := p.delegate(req)
	resp := llm.Response{Content: content, Model: "fake-" + string(req.Tier), PromptTokens: 100, CompletionTokens: 40}
	if err != nil {
		return resp, err
	}
	if req.Validate != nil {
		if verr := req.Validate(content); verr != nil {
			return resp, verr
		}
	}
	return resp, nil
}

func (p *pauseableLLM) Stats(context.Context) []llm.TierStats { return nil }

func TestCheckpointPauseResumeAndListUnfinished(t *testing.T) {
	e := newEnv(fullModeReply)
	pl := &pauseableLLM{
		blockTask: "synthesis",
		entered:   make(chan struct{}),
		delegate:  fullModeReply,
	}
	e.uc.llm = pl

	threadID := "thr-pause-resume-1"
	var firstEvs []SSEEvent
	done := make(chan *StreamRunOutcome, 1)
	go func() {
		out, _ := e.uc.AnalyzeStream(context.Background(), AnalyzeStreamInput{
			AnalyzeInput: AnalyzeInput{Symbol: "600519.SH", RuleScore: 60, Phase: "WARM"},
			Mode:         "standard",
			ThreadID:     threadID,
		}, collectEvents(&firstEvs))
		done <- out
	}()

	// 等四维完成并进入 synthesis 时触发暂停
	<-pl.entered
	pausedCP, err := e.uc.PauseCheckpoint(context.Background(), threadID)
	if err != nil || pausedCP.Status != StatusPaused {
		t.Fatalf("PauseCheckpoint = %+v, %v", pausedCP, err)
	}
	firstOut := <-done
	if firstOut == nil || firstOut.Status != StatusPaused {
		t.Fatalf("expected first run to pause cleanly, got %+v", firstOut)
	}
	if !hasEvent(firstEvs, "paused") {
		t.Fatalf("expected paused SSE frame")
	}

	// GET 未完成检查点列表应包含该 paused 任务
	unfinished, err := e.uc.ListCheckpoints(context.Background(), 20)
	if err != nil || len(unfinished) != 1 || unfinished[0].ThreadID != threadID {
		t.Fatalf("ListCheckpoints = %+v, %v", unfinished, err)
	}

	// 记录暂停前 technical 调用次数，确认 Resume 会跳过已完成的 facts & dimension 阶段
	pl.mu.Lock()
	techBefore := pl.invokedTasks["technical"]
	pl.mu.Unlock()

	var resumeEvs []SSEEvent
	resumedOut, err := e.uc.ResumeCheckpoint(context.Background(), threadID, collectEvents(&resumeEvs))
	if err != nil || resumedOut.Status != StatusDone {
		t.Fatalf("ResumeCheckpoint = %+v, %v", resumedOut, err)
	}
	pl.mu.Lock()
	techAfter := pl.invokedTasks["technical"]
	pl.mu.Unlock()
	if techAfter != techBefore {
		t.Fatalf("expected dimension stage to be skipped on resume (tech calls %d -> %d)", techBefore, techAfter)
	}
	if !hasEvent(resumeEvs, "done") {
		t.Fatalf("expected done SSE frame on resume")
	}
	// 完成后不再出现在未完成列表中
	afterList, err := e.uc.ListCheckpoints(context.Background(), 20)
	if err != nil || len(afterList) != 0 {
		t.Fatalf("expected 0 unfinished checkpoints after done, got %d", len(afterList))
	}
}

// flakyNewsMarket 模拟新闻接口首次失败、重试后恢复的缺数自愈场景。
type flakyNewsMarket struct {
	*fakeMarket
	failNews atomic.Bool
}

func (m *flakyNewsMarket) StockNews(ctx context.Context, sym string, from, to time.Time, limit int) ([]Intel, error) {
	if m.failNews.Load() {
		return nil, errors.New("news upstream timeout")
	}
	return m.fakeMarket.StockNews(ctx, sym, from, to, limit)
}

func TestCheckpointMissingTasksAndRetryMissingSelfHeal(t *testing.T) {
	e := newEnv(fullModeReply)
	flaky := &flakyNewsMarket{fakeMarket: e.market}
	flaky.failNews.Store(true)
	e.uc.market = flaky

	threadID := "thr-self-heal-1"
	var evs []SSEEvent
	out, err := e.uc.AnalyzeStream(context.Background(), AnalyzeStreamInput{
		AnalyzeInput: AnalyzeInput{Symbol: "600519.SH", RuleScore: 60, Phase: "WARM"},
		Mode:         "standard",
		ThreadID:     threadID,
	}, collectEvents(&evs))
	if err != nil {
		t.Fatalf("AnalyzeStream err = %v", err)
	}
	if !hasEvent(evs, "missing_tasks") {
		t.Fatalf("expected missing_tasks SSE frame when news failed")
	}
	if len(out.MissingTasks) != 1 || out.MissingTasks[0].Tool != "market.news" || out.MissingTasks[0].Recovered {
		t.Fatalf("unexpected missing_tasks = %+v", out.MissingTasks)
	}
	// 缺新闻时 news 维度应按 rule 中性处理
	for _, d := range out.Analysis.Dims {
		if d.Dim == News && d.Source != "rule" {
			t.Fatalf("expected news dim source=rule when news missing, got %+v", d)
		}
	}

	// 新闻上游恢复 -> 单点补数重跑
	flaky.failNews.Store(false)
	var retryEvs []SSEEvent
	retryRes, err := e.uc.RetryMissing(context.Background(), RetryMissingInput{
		ThreadID: threadID,
		Tool:     "market.news",
	}, collectEvents(&retryEvs))
	if err != nil {
		t.Fatalf("RetryMissing err = %v", err)
	}
	if retryRes.Retried != 1 || retryRes.Recovered != 1 || len(retryRes.StillMissing) != 0 {
		t.Fatalf("expected 1 recovered & 0 still missing, got %+v", retryRes)
	}
	if retryRes.StreamOutcome == nil || retryRes.StreamOutcome.Status != StatusDone {
		t.Fatalf("expected rerun outcome done, got %+v", retryRes.StreamOutcome)
	}
	// 补数重算后 news 维度已用恢复的情报走模型评分
	newsScoredByModel := false
	for _, d := range retryRes.StreamOutcome.Analysis.Dims {
		if d.Dim == News && d.Source == "model" {
			newsScoredByModel = true
		}
	}
	if !newsScoredByModel {
		t.Fatalf("expected news dim to be scored by model after self-heal retry: %+v", retryRes.StreamOutcome.Analysis.Dims)
	}
	if retryRes.Checkpoint.MissingTasks[0].RetryCount != 1 || !retryRes.Checkpoint.MissingTasks[0].Recovered {
		t.Fatalf("checkpoint missing task telemetry mismatch: %+v", retryRes.Checkpoint.MissingTasks)
	}
}

func TestAskStreamEndToEnd(t *testing.T) {
	e := newEnv(fullModeReply)
	e.uc.now = func() time.Time { return time.Date(2026, 10, 8, 10, 30, 0, 0, tradecal.Shanghai()) }
	an, err := e.uc.Analyze(context.Background(), AnalyzeInput{Symbol: "600519.SH", RuleScore: 65, Phase: "WARM"})
	if err != nil {
		t.Fatalf("Analyze err = %v", err)
	}

	var evs []SSEEvent
	out, err := e.uc.AskStream(context.Background(), AskStreamInput{
		DecisionID: an.DecisionID,
		Question:   "当前核心逻辑是什么？",
		Pane:       "decision-desk",
		Mode:       "fast",
	}, collectEvents(&evs))
	if err != nil {
		t.Fatalf("AskStream err = %v", err)
	}
	if out.Status != StatusDone || out.Answer == nil || out.Answer.Answer == "" {
		t.Fatalf("AskStream outcome = %+v", out)
	}
	for _, want := range []string{"run_started", "step_update", "token_delta", "validation_result", "inline_cards", "done"} {
		if !hasEvent(evs, want) {
			t.Fatalf("AskStream missing SSE event %q", want)
		}
	}
}

// blockingMarket 在读取 DailyBars 时阻塞直至 ctx 取消，验证 Stage 1 暂停/中止不污染 checkpoint。
type blockingMarket struct {
	*fakeMarket
	entered chan struct{}
	once    sync.Once
}

func (m *blockingMarket) DailyBars(ctx context.Context, sym string, asOf time.Time, n int) ([]Bar, error) {
	m.once.Do(func() { close(m.entered) })
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestAnalyzeStreamInterruptDuringFactsDoesNotPoisonCheckpoint(t *testing.T) {
	e := newEnv(fullModeReply)
	bm := &blockingMarket{fakeMarket: e.market, entered: make(chan struct{})}
	e.uc.market = bm

	threadID := "thr-pause-stage1"
	var evs []SSEEvent
	done := make(chan *StreamRunOutcome, 1)
	go func() {
		out, _ := e.uc.AnalyzeStream(context.Background(), AnalyzeStreamInput{
			AnalyzeInput: AnalyzeInput{Symbol: "600519.SH", RuleScore: 60, Phase: "WARM"},
			Mode:         "standard",
			ThreadID:     threadID,
		}, collectEvents(&evs))
		done <- out
	}()

	<-bm.entered
	if _, err := e.uc.PauseCheckpoint(context.Background(), threadID); err != nil {
		t.Fatalf("PauseCheckpoint err = %v", err)
	}
	out := <-done
	if out == nil || out.Status != StatusPaused {
		t.Fatalf("expected StatusPaused, got %+v", out)
	}
	cp, err := e.uc.GetCheckpoint(context.Background(), threadID)
	if err != nil {
		t.Fatal(err)
	}
	if _, hasFacts := cp.StageMap()[stageFacts]; hasFacts {
		t.Fatalf("interrupted Stage 1 must NOT record stageFacts as completed: %+v", cp.CompletedStages)
	}
	if len(cp.MissingTasks) != 0 {
		t.Fatalf("interrupted Stage 1 must NOT persist canceled queries as missing_tasks: %+v", cp.MissingTasks)
	}
	if hasEvent(evs, "missing_tasks") {
		t.Fatalf("interrupted Stage 1 must NOT emit missing_tasks frame")
	}

	// 恢复正常行情后 ResumeCheckpoint 必须重新执行 Stage 1 并产出完整研判（而非空 FactPack 降级）
	e.uc.market = e.market
	resumed, err := e.uc.ResumeCheckpoint(context.Background(), threadID, nil)
	if err != nil || resumed.Status != StatusDone || resumed.Analysis == nil || resumed.Analysis.Degraded {
		t.Fatalf("resumed run should cleanly complete Stage 1 + 4D: out=%+v err=%v", resumed, err)
	}
}

func TestAskStreamRetryMissingAndValidatorRepairPauseResume(t *testing.T) {
	// 1. 独立符号 AskStream 缺失 market.news -> RetryMissing 补齐并重算（且复用已保存的 context 不重复拉全量行情）
	e := newEnv(fullModeReply)
	flaky := &flakyNewsMarket{fakeMarket: e.market}
	flaky.failNews.Store(true)
	e.uc.market = flaky

	askThread := "thr-ask-heal-1"
	out, err := e.uc.AskStream(context.Background(), AskStreamInput{
		Symbol:   "600519.SH",
		Question: "最新公告有哪些？",
		Mode:     "fast",
		ThreadID: askThread,
	}, nil)
	if err != nil || out.Status != StatusDone || len(out.MissingTasks) != 1 || out.MissingTasks[0].Tool != "market.news" {
		t.Fatalf("expected ask with missing market.news, got out=%+v err=%v", out, err)
	}
	flaky.failNews.Store(false)
	retryRes, err := e.uc.RetryMissing(context.Background(), RetryMissingInput{
		ThreadID: askThread,
		Tool:     "market.news",
	}, nil)
	if err != nil || retryRes.Recovered != 1 || len(retryRes.StillMissing) != 0 || retryRes.StreamOutcome == nil || retryRes.StreamOutcome.Status != StatusDone {
		t.Fatalf("AskStream RetryMissing failed: res=%+v err=%v", retryRes, err)
	}

	// 2. AskStream 在 Validator repair 期间被暂停 -> 必须落盘 paused（而非 done），Resume 跳过已完成问答阶段
	e2 := newEnv(nil)
	pl := &pauseableLLM{
		blockTask: "validator_repair",
		entered:   make(chan struct{}),
		delegate: func(req llm.Request) (string, error) {
			if req.Task == "ask" {
				// 8% 是主力净流入占比，写成当日涨幅：数字有出处，但和涨跌幅 1.2% 对不上，由 Validator 拦下触发 repair
				return `{"answer":"涨幅 8%，走势偏稳","evidence":["F:close"]}`, nil
			}
			return `{"summary":"最新收盘价 12.90 元，走势偏稳","evidence":["F:close"]}`, nil
		},
	}
	e2.uc.llm = pl
	e2.market.factors = map[string]float64{"pct_chg": 1.2, "main_net_ratio": 0.08}

	repairThread := "thr-ask-repair-pause"
	var firstEvs []SSEEvent
	done := make(chan *StreamRunOutcome, 1)
	go func() {
		o, _ := e2.uc.AskStream(context.Background(), AskStreamInput{
			Symbol:   "600519.SH",
			Question: "现价多少？",
			Mode:     "fast",
			ThreadID: repairThread,
		}, collectEvents(&firstEvs))
		done <- o
	}()

	<-pl.entered
	if _, err := e2.uc.PauseCheckpoint(context.Background(), repairThread); err != nil {
		t.Fatalf("PauseCheckpoint err = %v", err)
	}
	firstOut := <-done
	if firstOut == nil || firstOut.Status != StatusPaused {
		t.Fatalf("expected StatusPaused during ask validator repair, got %+v", firstOut)
	}
	if hasEvent(firstEvs, "done") || !hasEvent(firstEvs, "paused") {
		t.Fatalf("expected paused (and NOT done) on repair interrupt, events=%+v", firstEvs)
	}
	pl.mu.Lock()
	askCallsBefore := pl.invokedTasks["ask"]
	pl.mu.Unlock()

	resumed, err := e2.uc.ResumeCheckpoint(context.Background(), repairThread, nil)
	if err != nil || resumed.Status != StatusDone {
		t.Fatalf("ResumeCheckpoint after repair pause failed: out=%+v err=%v", resumed, err)
	}
	pl.mu.Lock()
	askCallsAfter := pl.invokedTasks["ask"]
	pl.mu.Unlock()
	if askCallsAfter != askCallsBefore {
		t.Fatalf("expected stageAskAnswer skipped on resume (ask calls %d -> %d)", askCallsBefore, askCallsAfter)
	}
}

func TestAnalyzeStreamDeepModeFeedsVetoAndRepairsDimsAndDebate(t *testing.T) {
	// 1. Deep mode with high-severity RiskPreMortemOfficer veto + high disagreement must discount & cap Analysis.Composite
	e := newEnv(func(req llm.Request) (string, error) {
		switch req.Task {
		case "synthesis":
			return `{"summary":"四维初评强势，但须留意高位风险","evidence":["F:close"]}`, nil
		case "debate_bull":
			return `{"theses":[{"point":"趋势偏强，公告形成催化","evidence":["F:close","N:7"],"confidence":82}]}`, nil
		case "debate_bear":
			return `{"premortems":[{"failure_mode":"高位资金派发","trigger":"跌破均线支撑","severity":"high","risk_veto":true,"evidence":["F:close"]}]}`, nil
		case "debate_judge":
			return `{"invalidation_redline":"跌破均线支撑即证伪","disagreement_score":80,"judge_summary":"多空分歧巨大且触发高危风控否决","evidence":["F:close","N:7"]}`, nil
		default:
			return validDim(85, evidenceFor(req.Task)), nil
		}
	})
	out, err := e.uc.AnalyzeStream(context.Background(), AnalyzeStreamInput{
		AnalyzeInput: AnalyzeInput{Symbol: "600519.SH", RuleScore: 70, Phase: "WARM"},
		Mode:         "deep",
	}, nil)
	if err != nil {
		t.Fatalf("AnalyzeStream err = %v", err)
	}
	if out.Debate == nil || !out.Debate.RiskVetoTriggered || out.Debate.CompositeCap == nil {
		t.Fatalf("expected veto & composite cap on debate, got %+v", out.Debate)
	}
	if out.Analysis.Composite > *out.Debate.CompositeCap {
		t.Fatalf("expected Analysis.Composite capped <= %.2f, got %.2f", *out.Debate.CompositeCap, out.Analysis.Composite)
	}
	if len(out.Debate.Committee) != 4 {
		t.Fatalf("expected 4-role committee populated on deep debate, got %d", len(out.Debate.Committee))
	}

	// 2. Hallucinated spot price inside dims.technical[0] & debate.bull[0] (NOT summary) must be repaired by repairFn
	repairCalls := 0
	e2 := newEnv(func(req llm.Request) (string, error) {
		switch req.Task {
		case "technical":
			// 8% 是振幅，写成涨幅：数字有出处所以 dimOut.check 放行，Validator 按涨跌幅 1.2% 拦下
			return `{"score":75,"reasons":[{"text":"涨幅 8%，处于均线附近","evidence":["F:close"]}],"risks":[]}`, nil
		case "synthesis":
			return `{"summary":"最新收盘价 12.90 元，四维整体偏多","evidence":["F:close"]}`, nil
		case "debate_bull":
			return `{"theses":[{"point":"涨幅 8%，具备性价比","evidence":["F:close"],"confidence":70}]}`, nil
		case "debate_bear":
			return `{"premortems":[{"failure_mode":"量能衰减","trigger":"跌破均线","severity":"medium","evidence":["F:close"]}]}`, nil
		case "debate_judge":
			return `{"invalidation_redline":"跌破均线即证伪","disagreement_score":45,"judge_summary":"整体偏多","evidence":["F:close"]}`, nil
		case "validator_repair":
			repairCalls++
			return `{"summary":"最新收盘价 12.90 元，趋势平稳","evidence":["F:close"]}`, nil
		default:
			return validDim(75, evidenceFor(req.Task)), nil
		}
	})
	e2.market.factors = map[string]float64{"ma5": 10.00, "pct_chg": 1.2, "amplitude": 8}

	out2, err := e2.uc.AnalyzeStream(context.Background(), AnalyzeStreamInput{
		AnalyzeInput: AnalyzeInput{Symbol: "600519.SH", RuleScore: 60, Phase: "WARM"},
		Mode:         "deep",
	}, nil)
	if err != nil {
		t.Fatalf("AnalyzeStream repair test err = %v", err)
	}
	if repairCalls < 2 {
		t.Fatalf("expected repairFn to repair both dims.technical[0] and debate.bull[*], repairCalls=%d", repairCalls)
	}
	if out2.Validation == nil || !out2.Validation.Passed || !out2.Validation.RepairAttempted || !out2.Validation.RepairSucceeded {
		t.Fatalf("expected full-field repair to pass validation, got %+v", out2.Validation)
	}
}
