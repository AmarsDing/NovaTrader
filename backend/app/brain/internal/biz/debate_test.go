package biz

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"server/pkg/llm"
)

func TestRunDebateTwoRoundsAndJudgeSynthesis(t *testing.T) {
	var (
		mu         sync.Mutex
		bullRounds int
		bearRounds int
		r2SawBear  bool
		r2SawBull  bool
	)
	e := newEnv(func(req llm.Request) (string, error) {
		user := req.Messages[len(req.Messages)-1].Content
		switch req.Task {
		case "debate_bull":
			mu.Lock()
			bullRounds++
			cur := bullRounds
			if cur == 2 && strings.Contains(user, "流动性衰减") {
				r2SawBear = true
			}
			mu.Unlock()
			return `{"theses":[{"point":"趋势稳步抬升，公告回购提供安全垫","evidence":["F:close","N:7"],"confidence":78}]}`, nil
		case "debate_bear":
			mu.Lock()
			bearRounds++
			cur := bearRounds
			if cur == 2 && strings.Contains(user, "公告回购") {
				r2SawBull = true
			}
			mu.Unlock()
			return `{"premortems":[{"failure_mode":"流动性衰减导致高位派发","trigger":"收盘跌破近期低点且成交萎缩","severity":"high","evidence":["F:close"]}]}`, nil
		case "debate_judge":
			return `{"invalidation_redline":"若收盘跌破近期低点且量能萎缩则看多逻辑证伪","disagreement_score":66,"judge_summary":"多空在趋势延续与高位分歧之间存在明显博弈，须严守证伪红线","evidence":["F:close","N:7"]}`, nil
		default:
			return `{"summary":"ok","evidence":["F:close"]}`, nil
		}
	})

	pack, _ := testValidatorPack()
	pack.Intel = append(pack.Intel, Intel{ID: "N:7", Title: "回购公告", Importance: 4})
	analysis := &Analysis{
		TraceID: "tr-debate",
		Symbol:  pack.Symbol,
		Dims: []DimScore{
			{Dim: Technical, Score: 80, Reasons: []Reason{{Text: "强势", Evidence: []string{"F:close"}}}},
			{Dim: News, Score: 75, Reasons: []Reason{{Text: "回购", Evidence: []string{"N:7"}}}},
			{Dim: Capital, Score: 55},
			{Dim: External, Score: 45},
		},
	}

	var stepStages []string
	var deltaChannels []string
	var stepMu sync.Mutex
	res, err := e.uc.RunDebate(context.Background(), pack, analysis, llm.Intraday, 1, debateHooks{
		onStep: func(stage, _, _, status string, _ int64, _ string) {
			stepMu.Lock()
			if status == "done" {
				stepStages = append(stepStages, stage)
			}
			stepMu.Unlock()
		},
		onDelta: func(ch, _ string) {
			stepMu.Lock()
			deltaChannels = append(deltaChannels, ch)
			stepMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("RunDebate err = %v", err)
	}
	if res.Degraded {
		t.Fatalf("expected clean debate, got degraded: %s", res.Reason)
	}
	if res.Rounds != 2 || len(res.BullThesis) != 2 || len(res.BearPreMortem) != 2 {
		t.Fatalf("expected 2 rounds bull & bear, got rounds=%d bull=%d bear=%d", res.Rounds, len(res.BullThesis), len(res.BearPreMortem))
	}
	if !r2SawBear || !r2SawBull {
		t.Fatalf("expected round 2 cross-rebuttal context: r2SawBear=%v r2SawBull=%v", r2SawBear, r2SawBull)
	}
	if res.InvalidationRedline == "" || res.DisagreementScore <= 0 || res.DisagreementScore > 100 {
		t.Fatalf("invalid judge output: redline=%q disagreement=%.2f", res.InvalidationRedline, res.DisagreementScore)
	}
	if len(stepStages) != 5 {
		t.Fatalf("expected 5 completed debate stages, got %v", stepStages)
	}
	if len(deltaChannels) < 5 {
		t.Fatalf("expected bull/bear/judge token deltas, got %v", deltaChannels)
	}
}

func TestRunDebateDegradesCleanlyOnJudgeFailure(t *testing.T) {
	e := newEnv(func(req llm.Request) (string, error) {
		switch req.Task {
		case "debate_bull":
			return `{"theses":[{"point":"基本面稳健","evidence":["F:close"],"confidence":70}]}`, nil
		case "debate_bear":
			return `{"premortems":[{"failure_mode":"量能不济","trigger":"跌破均线支撑","severity":"high","evidence":["F:close"]}]}`, nil
		case "debate_judge":
			return "", errors.New("judge model timeout")
		default:
			return "", errors.New("unexpected")
		}
	})
	pack, _ := testValidatorPack()
	analysis := &Analysis{TraceID: "tr-deb-deg", Symbol: pack.Symbol, Dims: []DimScore{{Dim: Technical, Score: 75}, {Dim: Capital, Score: 40}}}

	res, err := e.uc.RunDebate(context.Background(), pack, analysis, llm.Intraday, 1, debateHooks{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Degraded || res.InvalidationRedline == "" || res.DisagreementScore <= 0 {
		t.Fatalf("expected graceful fallback redline and disagreement score, got %+v", res)
	}
}

// blockingLLM 阻塞直到 ctx 取消，用于验证 Context 取消立即中止下游 LLM 调用。
type blockingLLM struct {
	started chan struct{}
	once    sync.Once
}

func (b *blockingLLM) Chat(ctx context.Context, _ llm.Request) (llm.Response, error) {
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	return llm.Response{}, ctx.Err()
}

func (b *blockingLLM) Stats(context.Context) []llm.TierStats { return nil }

func TestRunDebateCancelsImmediately(t *testing.T) {
	blk := &blockingLLM{started: make(chan struct{})}
	e := newEnv(nil)
	e.uc.llm = blk
	pack, _ := testValidatorPack()
	analysis := &Analysis{TraceID: "tr-cancel", Symbol: pack.Symbol}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := e.uc.RunDebate(ctx, pack, analysis, llm.Intraday, 1, debateHooks{})
		done <- err
	}()
	<-blk.started
	cancel()
	err := <-done
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

type cancelOnJudgeLLM struct {
	judgeStarted chan struct{}
	once         sync.Once
}

func (c *cancelOnJudgeLLM) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	if req.Task == "debate_judge" {
		c.once.Do(func() { close(c.judgeStarted) })
		<-ctx.Done()
		return llm.Response{}, ctx.Err()
	}
	var content string
	if req.Task == "debate_bull" {
		content = `{"theses":[{"point":"走势稳健","evidence":["F:close"],"confidence":75}]}`
	} else {
		content = `{"premortems":[{"failure_mode":"量能不足","trigger":"跌破均线","severity":"medium","evidence":["F:close"]}]}`
	}
	resp := llm.Response{Content: content, Model: "fake"}
	if req.Validate != nil {
		if err := req.Validate(content); err != nil {
			return resp, err
		}
	}
	return resp, nil
}

func (c *cancelOnJudgeLLM) Stats(context.Context) []llm.TierStats { return nil }

func TestRunDebateCancelsDuringJudgeDoesNotDegrade(t *testing.T) {
	jl := &cancelOnJudgeLLM{judgeStarted: make(chan struct{})}
	e := newEnv(nil)
	e.uc.llm = jl
	pack, _ := testValidatorPack()
	analysis := &Analysis{TraceID: "tr-judge-cancel", Symbol: pack.Symbol}

	ctx, cancel := context.WithCancel(context.Background())
	type resPair struct {
		res *DebateResult
		err error
	}
	ch := make(chan resPair, 1)
	go func() {
		r, err := e.uc.RunDebate(ctx, pack, analysis, llm.Intraday, 1, debateHooks{})
		ch <- resPair{r, err}
	}()
	<-jl.judgeStarted
	cancel()
	got := <-ch
	if !errors.Is(got.err, context.Canceled) || got.res != nil {
		t.Fatalf("expected (nil, context.Canceled) on judge cancel, got (%+v, %v)", got.res, got.err)
	}
}

func TestRunInvestmentCommitteeFourRolesVoteVetoAndCitations(t *testing.T) {
	e := newEnv(func(req llm.Request) (string, error) {
		switch req.Task {
		case "committee_technical":
			return `{"vote":"bullish","conviction":82,"risk_veto":false,"thesis":"最新收盘价站稳均线，量价健康","evidence":["F:close","F:ma20"],"citations":[{"claim_id":"tech-1","evidence_id":"F:close","quote_span":"最新收盘价 12.90 元"}]}`, nil
		case "committee_fundamental":
			return `{"vote":"bullish","conviction":74,"risk_veto":false,"thesis":"公司回购公告持续推进形成催化","evidence":["N:101"],"citations":[{"claim_id":"fund-1","evidence_id":"N:101","quote_span":"公司发布回购进展公告"}]}`, nil
		case "committee_capital_lhb":
			return `{"vote":"neutral","conviction":55,"risk_veto":false,"thesis":"筹码与资金面中性观察","evidence":["F:close"],"citations":[{"claim_id":"cap-1","evidence_id":"F:close","quote_span":"最新收盘价 12.90 元"}]}`, nil
		case "committee_risk_premortem":
			return `{"vote":"bearish","conviction":88,"risk_veto":true,"thesis":"高位量能承接存在脆弱性","failure_mode":"放量滞涨后快速派发","trigger":"收盘跌破近期支撑位","severity":"high","evidence":["F:low20"],"citations":[{"claim_id":"risk-1","evidence_id":"F:low20","quote_span":"近20日最低 11.80 元"}]}`, nil
		case "debate_judge":
			return `{"invalidation_redline":"若收盘跌破近期支撑位则多头逻辑证伪","disagreement_score":74,"judge_summary":"技术与催化看多但首席风控触发高危否决，必须保守降权","evidence":["F:close","F:low20"],"citations":[{"claim_id":"judge-1","evidence_id":"F:low20","quote_span":"近20日最低 11.80 元"}]}`, nil
		default:
			return "", errors.New("unexpected task: " + req.Task)
		}
	})

	pack, _ := testValidatorPack()
	analysis := &Analysis{
		TraceID:   "tr-committee",
		Symbol:    pack.Symbol,
		Composite: 82.0,
		Dims: []DimScore{
			{Dim: Technical, Score: 82},
			{Dim: News, Score: 74},
			{Dim: Capital, Score: 55},
			{Dim: External, Score: 45},
		},
	}

	res, err := e.uc.RunInvestmentCommittee(context.Background(), pack, analysis, llm.Intraday, 1, debateHooks{})
	if err != nil {
		t.Fatalf("RunInvestmentCommittee err = %v", err)
	}
	if res.Degraded {
		t.Fatalf("expected non-degraded committee, got reason=%q", res.Reason)
	}
	if len(res.Committee) != 4 {
		t.Fatalf("expected 4 committee roles, got %d", len(res.Committee))
	}
	if res.VoteTally["bullish"] != 2 || res.VoteTally["neutral"] != 1 || res.VoteTally["bearish"] != 1 {
		t.Fatalf("unexpected vote tally: %+v", res.VoteTally)
	}
	if !res.RiskVetoTriggered || len(res.RiskVetoReasons) == 0 {
		t.Fatalf("expected RiskPreMortemOfficer veto triggered, got %+v", res)
	}
	if len(res.Citations) < 5 {
		t.Fatalf("expected claim-anchored citations from all 4 roles + judge, got %+v", res.Citations)
	}
	for _, c := range res.Citations {
		if c.ClaimID == "" || c.EvidenceID == "" || c.QuoteSpan == "" {
			t.Fatalf("incomplete claim citation: %+v", c)
		}
	}

	// Verify ApplyDebateRiskAdjustment discounts & caps Composite under high disagreement + veto
	ApplyDebateRiskAdjustment(analysis, res)
	if res.RiskDiscountCoef >= 1.0 || res.CompositeCap == nil {
		t.Fatalf("expected risk discount and cap, got coef=%.4f cap=%v", res.RiskDiscountCoef, res.CompositeCap)
	}
	if analysis.Composite > *res.CompositeCap || analysis.Composite >= 82.0 {
		t.Fatalf("expected analysis.Composite discounted and capped <= %.2f, got %.2f", *res.CompositeCap, analysis.Composite)
	}
}

func TestApplyDebateRiskAdjustmentBranches(t *testing.T) {
	// 1. Low disagreement & no veto => untouched
	a1 := &Analysis{Composite: 78.0}
	d1 := &DebateResult{DisagreementScore: 35.0}
	ApplyDebateRiskAdjustment(a1, d1)
	if a1.Composite != 78.0 || d1.RiskDiscountCoef != 1.0 || d1.CompositeCap != nil {
		t.Fatalf("low disagreement should not discount: comp=%.2f coef=%.4f cap=%v", a1.Composite, d1.RiskDiscountCoef, d1.CompositeCap)
	}

	// 2. High disagreement (>=70) without veto => discount 0.85, cap 65.0
	a2 := &Analysis{Composite: 90.0}
	d2 := &DebateResult{DisagreementScore: 72.0}
	ApplyDebateRiskAdjustment(a2, d2)
	if a2.Composite != 65.0 || d2.CompositeCap == nil || *d2.CompositeCap != 65.0 {
		t.Fatalf("high disagreement expected cap 65.0, got comp=%.2f cap=%v", a2.Composite, d2.CompositeCap)
	}

	// 3. RiskPreMortemOfficer high-severity veto + moderate disagreement => cap 55.0
	a3 := &Analysis{Composite: 85.0}
	d3 := &DebateResult{
		DisagreementScore: 50.0,
		BearPreMortem:     []BearPreMortem{{FailureMode: "解禁冲击", Severity: "high", RiskVeto: true}},
	}
	ApplyDebateRiskAdjustment(a3, d3)
	if !d3.RiskVetoTriggered || a3.Composite != 55.0 || d3.CompositeCap == nil || *d3.CompositeCap != 55.0 {
		t.Fatalf("veto expected cap 55.0, got comp=%.2f cap=%v veto=%v", a3.Composite, d3.CompositeCap, d3.RiskVetoTriggered)
	}

	// 4. Both high disagreement (>=70) AND veto => cap 45.0
	a4 := &Analysis{Composite: 88.0}
	d4 := &DebateResult{
		DisagreementScore: 76.0,
		BearPreMortem:     []BearPreMortem{{FailureMode: "退潮核按钮", Severity: "high", RiskVeto: true}},
	}
	ApplyDebateRiskAdjustment(a4, d4)
	if a4.Composite != 45.0 || d4.CompositeCap == nil || *d4.CompositeCap != 45.0 {
		t.Fatalf("veto+high disagreement expected cap 45.0, got comp=%.2f cap=%v", a4.Composite, d4.CompositeCap)
	}
}

func TestRenderPackIncludesKBMissingMeta(t *testing.T) {
	pack, _ := testValidatorPack()
	pack.Meta = map[string]any{"kb_missing": true, "lhb_source": "degraded"}
	rendered := renderPack(pack)
	if !strings.Contains(rendered, "kb_missing=true") {
		t.Fatalf("renderPack must render FactPack.Meta[kb_missing], got:\n%s", rendered)
	}
	if !strings.Contains(rendered, "lhb_source=degraded") {
		t.Fatalf("renderPack must render extra Meta keys, got:\n%s", rendered)
	}
}

func TestValidateAndPruneEvidenceIDsAcrossDimsAndDebate(t *testing.T) {
	pack, _ := testValidatorPack()
	analysis := &Analysis{
		SummaryEvidence: []string{"F:close", "F:ghost_summary"},
		Dims: []DimScore{
			{Dim: Technical, Score: 70, Reasons: []Reason{{Text: "强势", Evidence: []string{"F:ghost_dim"}}}},
		},
	}
	debate := &DebateResult{
		BullThesis:    []DebateThesis{{Point: "看多", Evidence: []string{"F:close", "F:ghost_bull"}}},
		BearPreMortem: []BearPreMortem{{FailureMode: "回撤", Trigger: "破位", Severity: "medium", Evidence: []string{"F:ghost_bear"}}},
		Committee: []CommitteeOpinion{
			{Role: RoleTechnicalMicroAnalyst, Evidence: []string{"F:ghost_comm"}, Citations: []ClaimCitation{{ClaimID: "c1", EvidenceID: "F:ghost_cit", QuoteSpan: "bad"}}},
		},
		JudgeEvidence: []string{"F:ghost_judge"},
	}

	checks := ValidateEvidenceIDs(pack, analysis, debate)
	if len(checks) != 7 {
		t.Fatalf("expected 7 invalid evidence checks across summary/dims/debate, got %d: %+v", len(checks), checks)
	}
	fixed := PruneInvalidEvidenceIDs(pack, analysis, debate)
	if fixed != 7 {
		t.Fatalf("expected 7 pruned invalid evidence IDs, got %d", fixed)
	}
	after := ValidateEvidenceIDs(pack, analysis, debate)
	if len(after) != 0 {
		t.Fatalf("expected 0 invalid evidence IDs after prune, got %+v", after)
	}
	if len(analysis.Dims[0].Reasons[0].Evidence) != 1 || analysis.Dims[0].Reasons[0].Evidence[0] != "F:close" {
		t.Fatalf("expected fallback valid evidence ID after pruning empty dim slice, got %v", analysis.Dims[0].Reasons[0].Evidence)
	}
}
