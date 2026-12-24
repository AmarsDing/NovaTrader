package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"

	"server/pkg/llm"
)

// debate.go —— 机构级四角色投委会对抗与事前验尸（4-Role Investment Committee + Bull vs Bear Pre-Mortem）。
// 角色体系：
//   - TechnicalMicroAnalyst（技术微观结构官）
//   - FundamentalCatalystAnalyst（基本面与催化官）
//   - CapitalLHBAnalyst（资金与龙虎榜席位官）
//   - RiskPreMortemOfficer（首席风控与事前验尸官，拥有高危 risk_veto 一票风控否决权）
//   - Chair / Judge（投委会主席裁决官，产出证伪红线、分歧度与综合裁决）
// 严格遵守安全边界：不给下单指令，所有数字、证据编号与论断引用锚点必须来自权威事实包。

// CommitteeRole 定义四角色投委会成员枚举。
type CommitteeRole string

const (
	RoleTechnicalMicroAnalyst      CommitteeRole = "TechnicalMicroAnalyst"
	RoleFundamentalCatalystAnalyst CommitteeRole = "FundamentalCatalystAnalyst"
	RoleCapitalLHBAnalyst          CommitteeRole = "CapitalLHBAnalyst"
	RoleRiskPreMortemOfficer       CommitteeRole = "RiskPreMortemOfficer"
)

// InvestmentCommitteeRoles 按固定顺序定义四角色投委会。
var InvestmentCommitteeRoles = []CommitteeRole{
	RoleTechnicalMicroAnalyst,
	RoleFundamentalCatalystAnalyst,
	RoleCapitalLHBAnalyst,
	RoleRiskPreMortemOfficer,
}

var committeeRoleLabel = map[CommitteeRole]string{
	RoleTechnicalMicroAnalyst:      "技术微观结构官",
	RoleFundamentalCatalystAnalyst: "基本面与催化官",
	RoleCapitalLHBAnalyst:          "资金与龙虎榜席位官",
	RoleRiskPreMortemOfficer:       "首席风控与事前验尸官",
}

// ClaimCitation 是论断级可溯源引用锚点 [{claim_id, evidence_id, quote_span}]。
type ClaimCitation struct {
	ClaimID    string `json:"claim_id"`
	EvidenceID string `json:"evidence_id"`
	QuoteSpan  string `json:"quote_span"`
}

// CommitteeOpinion 是单个投委会角色的结构化投票与论据输出。
type CommitteeOpinion struct {
	Role        CommitteeRole   `json:"role"`
	Vote        string          `json:"vote"`       // bullish / neutral / bearish
	Conviction  int             `json:"conviction"` // 0-100
	RiskVeto    bool            `json:"risk_veto"`
	Thesis      string          `json:"thesis"`
	FailureMode string          `json:"failure_mode,omitempty"`
	Trigger     string          `json:"trigger,omitempty"`
	Severity    string          `json:"severity,omitempty"` // high / medium / low
	Evidence    []string        `json:"evidence"`
	Citations   []ClaimCitation `json:"citations,omitempty"`
	Round       int             `json:"round"`
	Degraded    bool            `json:"degraded,omitempty"`
}

// DebateThesis 是多头逻辑官的一条结构化论点（兼容既有字段，扩展角色/投票/论断锚点）。
type DebateThesis struct {
	Point      string          `json:"point"`
	Evidence   []string        `json:"evidence"`
	Confidence int             `json:"confidence"` // 0-100
	Round      int             `json:"round"`      // 1 或 2
	Role       CommitteeRole   `json:"role,omitempty"`
	Vote       string          `json:"vote,omitempty"`
	Citations  []ClaimCitation `json:"citations,omitempty"`
}

// BearPreMortem 是空头证伪官（事前验尸）的一条失败假设（兼容既有字段，扩展角色/风控否决/论断锚点）。
type BearPreMortem struct {
	FailureMode string          `json:"failure_mode"`
	Trigger     string          `json:"trigger"`
	Severity    string          `json:"severity"` // high / medium / low
	Evidence    []string        `json:"evidence"`
	Round       int             `json:"round"` // 1 或 2
	Role        CommitteeRole   `json:"role,omitempty"`
	RiskVeto    bool            `json:"risk_veto,omitempty"`
	Citations   []ClaimCitation `json:"citations,omitempty"`
}

// DebateResult 是红蓝对抗 / 四角色投委会与裁决的完整输出（严格向后兼容既有 JSON 字段）。
type DebateResult struct {
	Rounds              int                `json:"rounds"`
	BullThesis          []DebateThesis     `json:"bull_thesis"`
	BearPreMortem       []BearPreMortem    `json:"bear_premortem"`
	Committee           []CommitteeOpinion `json:"committee,omitempty"`
	VoteTally           map[string]int     `json:"vote_tally,omitempty"`
	RiskVetoTriggered   bool               `json:"risk_veto_triggered,omitempty"`
	// RiskReviewMissing：空头证伪官两轮都没跑成。没审过不等于没风险，按否决同一上限封顶。
	RiskReviewMissing bool `json:"risk_review_missing,omitempty"`
	// SingleModel：多空和裁决出自同一个模型，是同一判断的不同角度，不是几份独立意见。
	SingleModel bool `json:"single_model,omitempty"`
	// CommitteeDerived：四角色票由四维分和空头结论换算得来，没有单独投票。
	CommitteeDerived bool `json:"committee_derived,omitempty"`
	// Round2Novelty 是第二轮论点相对第一轮的新内容占比（0–1）；nil 表示有一轮没跑成。
	Round2Novelty *float64 `json:"round2_novelty,omitempty"`
	RiskVetoReasons     []string           `json:"risk_veto_reasons,omitempty"`
	RiskDiscountCoef    float64            `json:"risk_discount_coef,omitempty"`
	CompositeCap        *float64           `json:"composite_cap,omitempty"`
	Citations           []ClaimCitation    `json:"citations,omitempty"`
	InvalidationRedline string             `json:"invalidation_redline"`
	DisagreementScore   float64            `json:"disagreement_score"` // 0-100，越大表示多空分歧越剧烈
	JudgeSummary        string             `json:"judge_summary"`
	JudgeEvidence       []string           `json:"judge_evidence"`
	Models              []string           `json:"models,omitempty"`
	Degraded            bool               `json:"degraded"`
	Reason              string             `json:"reason,omitempty"`
}

var debateBullPrompt = Prompt{
	Name:    "debate.bull",
	Version: "v3",
	System: commonRules + `

你扮演【多头逻辑官（蓝方 · 汇总技术微观结构/催化/资金多头视角）】。基于【事实包】构建最具说服力的看多逻辑；第 2 轮须正面回应空头提出的事前验尸风险。
输出格式：
{"theses": [{"point": "核心看多论点，不超过80字", "evidence": ["F:xxx"], "confidence": 0到100整数, "vote": "bullish 或 neutral", "citations": [{"claim_id": "bull-1", "evidence_id": "F:xxx", "quote_span": "引用的事实包原句或读数"}]}]}
theses 写 1 到 3 条，每条必须引用事实包编号。`,
}

var debateBearPrompt = Prompt{
	Name:    "debate.bear",
	Version: "v3",
	System: commonRules + `

你扮演【首席风控与事前验尸官（红方 · RiskPreMortemOfficer）】。假设这笔交易在 3 到 5 个交易日后已经亏损失败，请从【事实包】中找出最致命的失败模式、触发条件、严重程度与是否触发 risk_veto；第 2 轮须针对多头论点逐一证伪。
输出格式：
{"premortems": [{"failure_mode": "失败模式，不超过60字", "trigger": "可观测触发条件，不超过60字", "severity": "high 或 medium 或 low", "risk_veto": false, "evidence": ["F:xxx"], "citations": [{"claim_id": "bear-1", "evidence_id": "F:xxx", "quote_span": "引用的事实包原句或读数"}]}]}
premortems 写 1 到 3 条，每条必须引用事实包编号；仅当存在致命风险（如 severity=high）时设 risk_veto=true。`,
}

var debateJudgePrompt = Prompt{
	Name:    "debate.judge",
	Version: "v3",
	System: commonRules + `

你扮演【投委会主席裁决官（Chair/Judge）】。综合四角色投委会投票、多头逻辑与首席风控事前验尸，给出清晰可观测的【逻辑证伪红线】、多空分歧度（0到100，越高分歧越大）和裁决摘要。
输出格式：
{"invalidation_redline": "逻辑证伪红线，不超过100字", "disagreement_score": 0到100的数字, "judge_summary": "裁决摘要，不超过180字", "evidence": ["F:xxx"], "citations": [{"claim_id": "judge-1", "evidence_id": "F:xxx", "quote_span": "引用的事实包原句或读数"}]}`,
}

func committeeRolePrompt(role CommitteeRole, taskName, focus string) Prompt {
	extra := ""
	if role == RoleRiskPreMortemOfficer {
		extra = `，并必须给出最致命的失败模式（failure_mode）、可观测触发条件（trigger）与严重程度（severity: high/medium/low）；仅当存在致命硬伤时将 risk_veto 置为 true。`
	}
	return Prompt{
		Name:    "committee." + taskName,
		Version: "v2",
		System: commonRules + fmt.Sprintf(`

你扮演机构投委会成员【%s（%s）】。%s%s
输出格式：
{"vote": "bullish 或 neutral 或 bearish", "conviction": 0到100整数, "risk_veto": false, "thesis": "核心研判论点，不超过120字", "failure_mode": "可选失败模式，不超过60字", "trigger": "可选触发条件，不超过60字", "severity": "可选 high/medium/low", "evidence": ["F:xxx"], "citations": [{"claim_id": "c1", "evidence_id": "F:xxx", "quote_span": "引用的事实包原句或读数"}]}
evidence 至少 1 条，citations 中每个 evidence_id 必须来自事实包。`, role, committeeRoleLabel[role], focus, extra),
	}
}

var committeePrompts = map[CommitteeRole]Prompt{
	RoleTechnicalMicroAnalyst: committeeRolePrompt(
		RoleTechnicalMicroAnalyst, "technical_micro",
		"聚焦价格位置、均线排列、量价结构、ATR 波动率、微观盘口与关键支撑阻力位",
	),
	RoleFundamentalCatalystAnalyst: committeeRolePrompt(
		RoleFundamentalCatalystAnalyst, "fundamental_catalyst",
		"聚焦基本面变化、公告/新闻催化、时效性、信源可信度与预期差兑现节奏",
	),
	RoleCapitalLHBAnalyst: committeeRolePrompt(
		RoleCapitalLHBAnalyst, "capital_lhb",
		"聚焦成交额放缩、主力资金流向、筹码分布、龙虎榜席位协同/博弈与板块资金拥挤度",
	),
	RoleRiskPreMortemOfficer: committeeRolePrompt(
		RoleRiskPreMortemOfficer, "risk_premortem",
		"假设该交易在未来 3-5 个交易日已经亏损，以事前验尸视角严苛审视流动风险、解禁/减持、高位分歧与情绪退潮风险",
	),
}

var committeeTaskNames = map[CommitteeRole]string{
	RoleTechnicalMicroAnalyst:      "committee_technical",
	RoleFundamentalCatalystAnalyst: "committee_fundamental",
	RoleCapitalLHBAnalyst:          "committee_capital_lhb",
	RoleRiskPreMortemOfficer:       "committee_risk_premortem",
}

type committeeMemberOut struct {
	Vote        string          `json:"vote"`
	Conviction  *int            `json:"conviction"`
	RiskVeto    bool            `json:"risk_veto"`
	Thesis      string          `json:"thesis"`
	FailureMode string          `json:"failure_mode,omitempty"`
	Trigger     string          `json:"trigger,omitempty"`
	Severity    string          `json:"severity,omitempty"`
	Evidence    []string        `json:"evidence"`
	Citations   []ClaimCitation `json:"citations,omitempty"`
}

func normalizeVote(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "bullish", "neutral", "bearish":
		return strings.ToLower(strings.TrimSpace(v)), true
	default:
		return "", false
	}
}

func (o *committeeMemberOut) check(role CommitteeRole, ids map[string]bool, nums numberSet) error {
	where := string(role)
	if _, ok := normalizeVote(o.Vote); !ok {
		return fmt.Errorf("%s vote 只能是 bullish / neutral / bearish", where)
	}
	if o.Conviction == nil || *o.Conviction < 0 || *o.Conviction > 100 {
		return fmt.Errorf("%s conviction 应在 0 到 100 之间", where)
	}
	if err := checkLen(o.Thesis, 200, where+".thesis"); err != nil {
		return err
	}
	if err := checkEvidence(ids, o.Evidence, 1, where+".evidence"); err != nil {
		return err
	}
	if err := checkClaimCitations(ids, o.Citations, where); err != nil {
		return err
	}
	texts := []string{o.Thesis}
	if role == RoleRiskPreMortemOfficer {
		if err := checkLen(o.FailureMode, 120, where+".failure_mode"); err != nil {
			return err
		}
		if err := checkLen(o.Trigger, 120, where+".trigger"); err != nil {
			return err
		}
		switch strings.ToLower(strings.TrimSpace(o.Severity)) {
		case "high", "medium", "low":
		default:
			return fmt.Errorf("%s severity 只能是 high / medium / low", where)
		}
		texts = append(texts, o.FailureMode, o.Trigger)
	} else if strings.TrimSpace(o.Severity) != "" {
		switch strings.ToLower(strings.TrimSpace(o.Severity)) {
		case "high", "medium", "low":
		default:
			return fmt.Errorf("%s severity 只能是 high / medium / low", where)
		}
	}
	return nums.citing(o.Evidence...).check(texts...)
}

type debateBullOut struct {
	Theses []DebateThesis `json:"theses"`
}

func (o *debateBullOut) check(ids map[string]bool, nums numberSet) error {
	if len(o.Theses) == 0 || len(o.Theses) > 4 {
		return fmt.Errorf("theses 应为 1 到 4 条")
	}
	for i, th := range o.Theses {
		where := fmt.Sprintf("第 %d 条多头论点", i+1)
		if err := checkLen(th.Point, 160, where); err != nil {
			return err
		}
		if th.Confidence < 0 || th.Confidence > 100 {
			return fmt.Errorf("%s confidence 应在 0 到 100 之间", where)
		}
		if strings.TrimSpace(th.Vote) != "" {
			if _, ok := normalizeVote(th.Vote); !ok {
				return fmt.Errorf("%s vote 只能是 bullish / neutral / bearish", where)
			}
		}
		if err := checkEvidence(ids, th.Evidence, 1, where); err != nil {
			return err
		}
		if err := checkClaimCitations(ids, th.Citations, where); err != nil {
			return err
		}
		if err := nums.citing(th.Evidence...).check(th.Point); err != nil {
			return err
		}
	}
	return nil
}

type debateBearOut struct {
	PreMortems []BearPreMortem `json:"premortems"`
}

func (o *debateBearOut) check(ids map[string]bool, nums numberSet) error {
	if len(o.PreMortems) == 0 || len(o.PreMortems) > 4 {
		return fmt.Errorf("premortems 应为 1 到 4 条")
	}
	for i, pm := range o.PreMortems {
		where := fmt.Sprintf("第 %d 条空头事前验尸", i+1)
		if err := checkLen(pm.FailureMode, 120, where+".failure_mode"); err != nil {
			return err
		}
		if err := checkLen(pm.Trigger, 120, where+".trigger"); err != nil {
			return err
		}
		switch strings.ToLower(strings.TrimSpace(pm.Severity)) {
		case "high", "medium", "low":
		default:
			return fmt.Errorf("%s severity 只能是 high / medium / low", where)
		}
		if err := checkEvidence(ids, pm.Evidence, 1, where); err != nil {
			return err
		}
		if err := checkClaimCitations(ids, pm.Citations, where); err != nil {
			return err
		}
		if err := nums.citing(pm.Evidence...).check(pm.FailureMode, pm.Trigger); err != nil {
			return err
		}
	}
	return nil
}

type debateJudgeOut struct {
	InvalidationRedline string          `json:"invalidation_redline"`
	DisagreementScore   *float64        `json:"disagreement_score"`
	JudgeSummary        string          `json:"judge_summary"`
	Evidence            []string        `json:"evidence"`
	Citations           []ClaimCitation `json:"citations,omitempty"`
}

func (o *debateJudgeOut) check(ids map[string]bool, nums numberSet) error {
	if err := checkLen(o.InvalidationRedline, 160, "invalidation_redline"); err != nil {
		return err
	}
	if o.DisagreementScore == nil || *o.DisagreementScore < 0 || *o.DisagreementScore > 100 || math.IsNaN(*o.DisagreementScore) {
		return fmt.Errorf("disagreement_score 应在 0 到 100 之间")
	}
	if err := checkLen(o.JudgeSummary, 300, "judge_summary"); err != nil {
		return err
	}
	if err := checkEvidence(ids, o.Evidence, 1, "judge.evidence"); err != nil {
		return err
	}
	if err := checkClaimCitations(ids, o.Citations, "judge"); err != nil {
		return err
	}
	return nums.citing(o.Evidence...).check(o.InvalidationRedline, o.JudgeSummary)
}

// debateHooks 让红蓝对抗可向 SSE 流推送阶段状态、token 增量与 token 用量统计。
type debateHooks struct {
	onStep  func(stage, agent, tool, status string, elapsedMS int64, detail string)
	onDelta func(channel, delta string)
	onUsage func(promptTokens, completionTokens int)
}

// RunDebate 执行两轮 Bull vs Bear 红蓝对抗与裁决官汇总。
// Context 取消时立刻中止所有在途模型请求并返回错误。
func (uc *Usecase) RunDebate(ctx context.Context, pack *FactPack, analysis *Analysis, prio llm.Priority, decisionID int, hooks debateHooks) (*DebateResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res := &DebateResult{Rounds: 2}
	ids := pack.ids()
	baseUser := renderDebateContext(pack, analysis)
	packText := renderPack(pack) // 数字出处从事实包结构里取，上文只算四维初评和对方论点

	var (
		mu       sync.Mutex
		models   []string
		degraded []string
	)
	recordModel := func(m string) {
		mu.Lock()
		models = appendModel(models, m)
		mu.Unlock()
	}
	recordDegrade := func(msg string) {
		mu.Lock()
		degraded = append(degraded, msg)
		mu.Unlock()
	}
	emitStep := func(stage, agent, tool, status string, elapsedMS int64, detail string) {
		if hooks.onStep != nil {
			hooks.onStep(stage, agent, tool, status, elapsedMS, detail)
		}
	}
	emitDelta := func(ch, delta string) {
		if hooks.onDelta != nil && delta != "" {
			hooks.onDelta(ch, delta)
		}
	}
	addUsage := func(resp llm.Response) {
		if hooks.onUsage != nil {
			hooks.onUsage(resp.PromptTokens, resp.CompletionTokens)
		}
	}

	var r1Bull []DebateThesis
	var r1Bear []BearPreMortem

	// ---------- Round 1：多空并行立论 ----------
	{
		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			t0 := uc.now()
			emitStep("debate_r1_bull", "bull_advocate", "llm.debate_bull", "running", 0, "第 1 轮多头立论")
			user := baseUser + "\n[对抗轮次] 第 1 轮：请基于事实包构建核心看多论点。\n"
			nums := packNumbers(pack, strings.TrimPrefix(user, packText))
			out, resp, err := callJSON(ctx, uc, callSpec{
				task: "debate_bull", prompt: debateBullPrompt, prio: prio, trace: analysis.TraceID, decision: decisionID, user: user,
			}, func(o *debateBullOut) error { return o.check(ids, nums) })
			addUsage(resp)
			elapsed := uc.now().Sub(t0).Milliseconds()
			if err != nil {
				recordDegrade("R1 多头：" + err.Error())
				emitStep("debate_r1_bull", "bull_advocate", "llm.debate_bull", "failed", elapsed, err.Error())
				return
			}
			recordModel(resp.Model)
			for i := range out.Theses {
				out.Theses[i].Citations = groundCitations(pack, out.Theses[i].Citations)
				out.Theses[i].Round = 1
			}
			mu.Lock()
			r1Bull = out.Theses
			mu.Unlock()
			for _, th := range out.Theses {
				emitDelta("bull", fmt.Sprintf("[R1 多头 置信%d] %s\n", th.Confidence, th.Point))
			}
			emitStep("debate_r1_bull", "bull_advocate", "llm.debate_bull", "done", elapsed, "")
		}()

		go func() {
			defer wg.Done()
			t0 := uc.now()
			emitStep("debate_r1_bear", "bear_premortem", "llm.debate_bear", "running", 0, "第 1 轮空头事前验尸")
			user := baseUser + "\n[对抗轮次] 第 1 轮：假设交易已亏损失败，请列出最致命的事前验尸风险。\n"
			nums := packNumbers(pack, strings.TrimPrefix(user, packText))
			out, resp, err := callJSON(ctx, uc, callSpec{
				task: "debate_bear", prompt: debateBearPrompt, prio: prio, trace: analysis.TraceID, decision: decisionID, user: user,
			}, func(o *debateBearOut) error { return o.check(ids, nums) })
			addUsage(resp)
			elapsed := uc.now().Sub(t0).Milliseconds()
			if err != nil {
				recordDegrade("R1 空头：" + err.Error())
				emitStep("debate_r1_bear", "bear_premortem", "llm.debate_bear", "failed", elapsed, err.Error())
				return
			}
			recordModel(resp.Model)
			for i := range out.PreMortems {
				out.PreMortems[i].Citations = groundCitations(pack, out.PreMortems[i].Citations)
				out.PreMortems[i].Round = 1
				out.PreMortems[i].Severity = strings.ToLower(strings.TrimSpace(out.PreMortems[i].Severity))
			}
			mu.Lock()
			r1Bear = out.PreMortems
			mu.Unlock()
			for _, pm := range out.PreMortems {
				emitDelta("bear", fmt.Sprintf("[R1 验尸 %s] %s（触发：%s）\n", pm.Severity, pm.FailureMode, pm.Trigger))
			}
			emitStep("debate_r1_bear", "bear_premortem", "llm.debate_bear", "done", elapsed, "")
		}()

		wg.Wait()
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// ---------- Round 2：多空交叉驳辩 ----------
	var r2Bull []DebateThesis
	var r2Bear []BearPreMortem
	{
		r1BearJSON, _ := json.Marshal(r1Bear)
		r1BullJSON, _ := json.Marshal(r1Bull)

		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			t0 := uc.now()
			emitStep("debate_r2_bull", "bull_advocate", "llm.debate_bull", "running", 0, "第 2 轮多头回应事前验尸")
			user := baseUser + "\n[第 1 轮空头事前验尸]\n" + escapeData(string(r1BearJSON)) + "\n[对抗轮次] 第 2 轮：请回应空头失败假设并加固看多论据。\n"
			nums := packNumbers(pack, strings.TrimPrefix(user, packText))
			out, resp, err := callJSON(ctx, uc, callSpec{
				task: "debate_bull", prompt: debateBullPrompt, prio: prio, trace: analysis.TraceID, decision: decisionID, user: user,
			}, func(o *debateBullOut) error { return o.check(ids, nums) })
			addUsage(resp)
			elapsed := uc.now().Sub(t0).Milliseconds()
			if err != nil {
				recordDegrade("R2 多头：" + err.Error())
				emitStep("debate_r2_bull", "bull_advocate", "llm.debate_bull", "failed", elapsed, err.Error())
				return
			}
			recordModel(resp.Model)
			for i := range out.Theses {
				out.Theses[i].Citations = groundCitations(pack, out.Theses[i].Citations)
				out.Theses[i].Round = 2
			}
			mu.Lock()
			r2Bull = out.Theses
			mu.Unlock()
			for _, th := range out.Theses {
				emitDelta("bull", fmt.Sprintf("[R2 多头驳辩 置信%d] %s\n", th.Confidence, th.Point))
			}
			emitStep("debate_r2_bull", "bull_advocate", "llm.debate_bull", "done", elapsed, "")
		}()

		go func() {
			defer wg.Done()
			t0 := uc.now()
			emitStep("debate_r2_bear", "bear_premortem", "llm.debate_bear", "running", 0, "第 2 轮空头证伪多头论点")
			user := baseUser + "\n[第 1 轮多头论点]\n" + escapeData(string(r1BullJSON)) + "\n[对抗轮次] 第 2 轮：请针对多头论点给出反证与二次事前验尸。\n"
			nums := packNumbers(pack, strings.TrimPrefix(user, packText))
			out, resp, err := callJSON(ctx, uc, callSpec{
				task: "debate_bear", prompt: debateBearPrompt, prio: prio, trace: analysis.TraceID, decision: decisionID, user: user,
			}, func(o *debateBearOut) error { return o.check(ids, nums) })
			addUsage(resp)
			elapsed := uc.now().Sub(t0).Milliseconds()
			if err != nil {
				recordDegrade("R2 空头：" + err.Error())
				emitStep("debate_r2_bear", "bear_premortem", "llm.debate_bear", "failed", elapsed, err.Error())
				return
			}
			recordModel(resp.Model)
			for i := range out.PreMortems {
				out.PreMortems[i].Citations = groundCitations(pack, out.PreMortems[i].Citations)
				out.PreMortems[i].Round = 2
				out.PreMortems[i].Severity = strings.ToLower(strings.TrimSpace(out.PreMortems[i].Severity))
			}
			mu.Lock()
			r2Bear = out.PreMortems
			mu.Unlock()
			for _, pm := range out.PreMortems {
				emitDelta("bear", fmt.Sprintf("[R2 证伪 %s] %s（触发：%s）\n", pm.Severity, pm.FailureMode, pm.Trigger))
			}
			emitStep("debate_r2_bear", "bear_premortem", "llm.debate_bear", "done", elapsed, "")
		}()

		wg.Wait()
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	res.BullThesis = append(append([]DebateThesis(nil), r1Bull...), r2Bull...)
	res.BearPreMortem = append(append([]BearPreMortem(nil), r1Bear...), r2Bear...)
	ensureDebateCitations(pack, res)

	// ---------- Judge 裁决官 ----------
	tJudge := uc.now()
	emitStep("debate_judge", "debate_judge", "llm.debate_judge", "running", 0, "裁决官汇总证伪红线与分歧度")
	bullRaw, _ := json.Marshal(res.BullThesis)
	bearRaw, _ := json.Marshal(res.BearPreMortem)
	judgeUser := baseUser + "\n[多头两轮论点]\n" + escapeData(string(bullRaw)) + "\n[空头两轮事前验尸]\n" + escapeData(string(bearRaw)) + "\n请给出裁决与证伪红线。\n"
	judgeNums := packNumbers(pack, strings.TrimPrefix(judgeUser, packText))
	jOut, jResp, jErr := callJSON(ctx, uc, callSpec{
		task: "debate_judge", prompt: debateJudgePrompt, prio: prio, trace: analysis.TraceID, decision: decisionID, user: judgeUser,
	}, func(o *debateJudgeOut) error { return o.check(ids, judgeNums) })
	addUsage(jResp)
	jElapsed := uc.now().Sub(tJudge).Milliseconds()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	detScore := computeDisagreementScore(analysis, res.BullThesis, res.BearPreMortem)
	if jErr == nil {
		recordModel(jResp.Model)
		res.InvalidationRedline = jOut.InvalidationRedline
		res.JudgeSummary = jOut.JudgeSummary
		res.JudgeEvidence = jOut.Evidence
		if len(jOut.Citations) > 0 {
			res.Citations = append(res.Citations, groundCitations(pack, jOut.Citations)...)
		} else {
			res.Citations = append(res.Citations, anchorCitations(pack, "judge", jOut.JudgeSummary, jOut.Evidence)...)
		}
		// 融合裁决官主观分歧与客观离散度（各占 50%），防止模型极端打分
		res.DisagreementScore = round(0.5*(*jOut.DisagreementScore)+0.5*detScore, 2)
		emitDelta("judge", fmt.Sprintf("【裁决】%s\n【证伪红线】%s\n", res.JudgeSummary, res.InvalidationRedline))
		emitStep("debate_judge", "debate_judge", "llm.debate_judge", "done", jElapsed, "")
	} else {
		recordDegrade("裁决官：" + jErr.Error())
		res.DisagreementScore = detScore
		res.InvalidationRedline = fallbackRedline(res.BearPreMortem, analysis)
		res.JudgeSummary = fallbackJudgeSummary(res.BullThesis, res.BearPreMortem, detScore)
		res.JudgeEvidence = collectEvidenceIDs(pack, analysis, nil)
		res.Citations = append(res.Citations, anchorCitations(pack, "judge", res.JudgeSummary, res.JudgeEvidence)...)
		emitStep("debate_judge", "debate_judge", "llm.debate_judge", "degraded", jElapsed, jErr.Error())
	}

	res.RiskReviewMissing = len(res.BearPreMortem) == 0
	res.Round2Novelty = roundNovelty(r1Bull, r2Bull, r1Bear, r2Bear)
	// 将两轮对抗与四维评估结构化映射为四角色投委会投票、风险否决与论断引用锚点。
	res.CommitteeDerived = true
	res.Committee = synthesizeCommitteeFromDebate(pack, analysis, res.BullThesis, res.BearPreMortem)
	res.Models = models
	finalizeCommitteeMetrics(res)

	if len(degraded) > 0 {
		res.Degraded = true
		res.Reason = strings.Join(degraded, "；")
	}
	return res, nil
}

// RunInvestmentCommittee 执行完整的机构级【四角色投委会 + 主席裁决】流程：
// 4 个独立角色（TechnicalMicroAnalyst / FundamentalCatalystAnalyst / CapitalLHBAnalyst / RiskPreMortemOfficer）
// 并行投票表决并产出论断锚定引用 [{claim_id, evidence_id, quote_span}] 与 risk_veto，随后由 Chair/Judge 汇总证伪红线与分歧度。
func (uc *Usecase) RunInvestmentCommittee(ctx context.Context, pack *FactPack, analysis *Analysis, prio llm.Priority, decisionID int, hooks debateHooks) (*DebateResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res := &DebateResult{Rounds: 1}
	ids := pack.ids()
	baseUser := renderDebateContext(pack, analysis)
	packText := renderPack(pack) // 数字出处从事实包结构里取，上文只算四维初评和对方论点

	var (
		mu       sync.Mutex
		models   []string
		degraded []string
	)
	recordModel := func(m string) {
		mu.Lock()
		models = appendModel(models, m)
		mu.Unlock()
	}
	recordDegrade := func(msg string) {
		mu.Lock()
		degraded = append(degraded, msg)
		mu.Unlock()
	}
	emitStep := func(stage, agent, tool, status string, elapsedMS int64, detail string) {
		if hooks.onStep != nil {
			hooks.onStep(stage, agent, tool, status, elapsedMS, detail)
		}
	}
	emitDelta := func(ch, delta string) {
		if hooks.onDelta != nil && delta != "" {
			hooks.onDelta(ch, delta)
		}
	}
	addUsage := func(resp llm.Response) {
		if hooks.onUsage != nil {
			hooks.onUsage(resp.PromptTokens, resp.CompletionTokens)
		}
	}

	opinions := make([]CommitteeOpinion, len(InvestmentCommitteeRoles))
	var wg sync.WaitGroup
	for idx, role := range InvestmentCommitteeRoles {
		wg.Add(1)
		go func(i int, r CommitteeRole) {
			defer wg.Done()
			t0 := uc.now()
			taskName := committeeTaskNames[r]
			p := committeePrompts[r]
			stage := "committee_" + strings.ToLower(string(r))
			emitStep(stage, string(r), "llm."+taskName, "running", 0, "投委会角色表决："+committeeRoleLabel[r])

			user := baseUser + fmt.Sprintf("\n[投委会角色] 请以 %s（%s）身份给出方向投票、确信度、风控否决与论断锚定引用。\n", r, committeeRoleLabel[r])
			nums := packNumbers(pack, strings.TrimPrefix(user, packText))
			trace := ""
			if analysis != nil {
				trace = analysis.TraceID
			}
			out, resp, err := callJSON(ctx, uc, callSpec{
				task: taskName, prompt: p, prio: prio, trace: trace, decision: decisionID, user: user,
			}, func(o *committeeMemberOut) error { return o.check(r, ids, nums) })
			addUsage(resp)
			elapsed := uc.now().Sub(t0).Milliseconds()
			if err != nil {
				recordDegrade(string(r) + "：" + err.Error())
				opinions[i] = CommitteeOpinion{
					Role:     r,
					Vote:     "neutral",
					Round:    1,
					Degraded: true,
				}
				emitStep(stage, string(r), "llm."+taskName, "failed", elapsed, err.Error())
				return
			}
			recordModel(resp.Model)
			vote, _ := normalizeVote(out.Vote)
			sev := strings.ToLower(strings.TrimSpace(out.Severity))
			cits := groundCitations(pack, out.Citations)
			if len(cits) == 0 {
				cits = anchorCitations(pack, strings.ToLower(string(r)), out.Thesis, out.Evidence)
			}
			riskVeto := out.RiskVeto || (r == RoleRiskPreMortemOfficer && sev == "high")
			opinions[i] = CommitteeOpinion{
				Role:        r,
				Vote:        vote,
				Conviction:  *out.Conviction,
				RiskVeto:    riskVeto,
				Thesis:      out.Thesis,
				FailureMode: out.FailureMode,
				Trigger:     out.Trigger,
				Severity:    sev,
				Evidence:    out.Evidence,
				Citations:   cits,
				Round:       1,
			}
			emitDelta(taskName, fmt.Sprintf("[%s %s 确信%d veto=%v] %s\n", r, vote, *out.Conviction, riskVeto, out.Thesis))
			emitStep(stage, string(r), "llm."+taskName, "done", elapsed, "")
		}(idx, role)
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	res.Committee = opinions
	for _, op := range opinions {
		if op.Degraded {
			continue
		}
		if op.Role == RoleRiskPreMortemOfficer || op.Vote == "bearish" {
			fm := op.FailureMode
			if fm == "" {
				fm = op.Thesis
			}
			trig := op.Trigger
			if trig == "" {
				trig = "跌破关键支撑位或主线逻辑证伪"
			}
			sev := op.Severity
			if sev == "" {
				if op.RiskVeto || op.Conviction >= 75 {
					sev = "high"
				} else if op.Conviction >= 50 {
					sev = "medium"
				} else {
					sev = "low"
				}
			}
			res.BearPreMortem = append(res.BearPreMortem, BearPreMortem{
				FailureMode: fm,
				Trigger:     trig,
				Severity:    sev,
				Evidence:    op.Evidence,
				Round:       1,
				Role:        op.Role,
				RiskVeto:    op.RiskVeto,
				Citations:   op.Citations,
			})
		}
		if op.Role != RoleRiskPreMortemOfficer && (op.Vote == "bullish" || op.Vote == "neutral") {
			res.BullThesis = append(res.BullThesis, DebateThesis{
				Point:      op.Thesis,
				Evidence:   op.Evidence,
				Confidence: op.Conviction,
				Round:      1,
				Role:       op.Role,
				Vote:       op.Vote,
				Citations:  op.Citations,
			})
		}
	}

	// Chair / Judge 裁决官汇总
	tJudge := uc.now()
	emitStep("debate_judge", "debate_judge", "llm.debate_judge", "running", 0, "投委会主席汇总投票与证伪红线")
	commRaw, _ := json.Marshal(res.Committee)
	judgeUser := baseUser + "\n[四角色投委会表决]\n" + escapeData(string(commRaw)) + "\n请以投委会主席身份汇总证伪红线、多空分歧度与综合裁决。\n"
	judgeNums := packNumbers(pack, strings.TrimPrefix(judgeUser, packText))
	trace := ""
	if analysis != nil {
		trace = analysis.TraceID
	}
	jOut, jResp, jErr := callJSON(ctx, uc, callSpec{
		task: "debate_judge", prompt: debateJudgePrompt, prio: prio, trace: trace, decision: decisionID, user: judgeUser,
	}, func(o *debateJudgeOut) error { return o.check(ids, judgeNums) })
	addUsage(jResp)
	jElapsed := uc.now().Sub(tJudge).Milliseconds()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	for _, op := range opinions {
		if op.Role == RoleRiskPreMortemOfficer && op.Degraded {
			res.RiskReviewMissing = true
		}
	}
	detScore := computeCommitteeDisagreementScore(analysis, res.Committee, res.BullThesis, res.BearPreMortem)
	if jErr == nil {
		recordModel(jResp.Model)
		res.InvalidationRedline = jOut.InvalidationRedline
		res.JudgeSummary = jOut.JudgeSummary
		res.JudgeEvidence = jOut.Evidence
		if len(jOut.Citations) > 0 {
			res.Citations = append(res.Citations, groundCitations(pack, jOut.Citations)...)
		} else {
			res.Citations = append(res.Citations, anchorCitations(pack, "judge", jOut.JudgeSummary, jOut.Evidence)...)
		}
		res.DisagreementScore = round(0.5*(*jOut.DisagreementScore)+0.5*detScore, 2)
		emitDelta("judge", fmt.Sprintf("【主席裁决】%s\n【证伪红线】%s\n", res.JudgeSummary, res.InvalidationRedline))
		emitStep("debate_judge", "debate_judge", "llm.debate_judge", "done", jElapsed, "")
	} else {
		recordDegrade("裁决官：" + jErr.Error())
		res.DisagreementScore = detScore
		res.InvalidationRedline = fallbackRedline(res.BearPreMortem, analysis)
		res.JudgeSummary = fallbackJudgeSummary(res.BullThesis, res.BearPreMortem, detScore)
		res.JudgeEvidence = collectEvidenceIDs(pack, analysis, nil)
		res.Citations = append(res.Citations, anchorCitations(pack, "judge", res.JudgeSummary, res.JudgeEvidence)...)
		emitStep("debate_judge", "debate_judge", "llm.debate_judge", "degraded", jElapsed, jErr.Error())
	}

	res.Models = models
	finalizeCommitteeMetrics(res)
	if len(degraded) > 0 {
		res.Degraded = true
		res.Reason = strings.Join(degraded, "；")
	}
	return res, nil
}

// riskCap 是风控否决或没做风险审查时的综合分上限，低于预填买入卡的门槛。
const riskCap = 55.0

// ApplyDebateRiskAdjustment 将裁决官分歧度（DisagreementScore）与首席风控官（RiskPreMortemOfficer）
// 高危一票否决（risk_veto / high-severity premortem）回传至 Analysis.Composite（风控折价与上限封顶）。
func ApplyDebateRiskAdjustment(analysis *Analysis, debate *DebateResult) {
	if debate == nil {
		return
	}
	finalizeCommitteeMetrics(debate)

	discount := 1.0
	var capPtr *float64
	setCap := func(v float64) {
		if capPtr == nil || v < *capPtr {
			vv := v
			capPtr = &vv
		}
	}

	if debate.DisagreementScore >= 70 {
		discount *= 0.85
		setCap(65.0)
	} else if debate.DisagreementScore >= 55 {
		discount *= 0.92
	}

	if debate.RiskVetoTriggered {
		if len(debate.RiskVetoReasons) >= 2 {
			discount *= 0.75
		} else {
			discount *= 0.80
		}
		if debate.DisagreementScore >= 70 {
			setCap(45.0)
		} else {
			setCap(riskCap)
		}
	}

	if debate.RiskReviewMissing {
		setCap(riskCap)
	}

	debate.RiskDiscountCoef = round(discount, 4)
	debate.CompositeCap = capPtr

	if analysis == nil || analysis.Discarded {
		return
	}
	if debate.RiskReviewMissing {
		note := "空头证伪官不可用，本次没有完成风险审查，综合分已封顶"
		if !strings.Contains(analysis.Reason, note) {
			analysis.Reason = strings.TrimPrefix(analysis.Reason+"；"+note, "；")
		}
	}
	if discount < 1.0 || capPtr != nil {
		adjusted := round(analysis.Composite*discount, 2)
		if capPtr != nil && adjusted > *capPtr {
			adjusted = *capPtr
		}
		if adjusted < 0 {
			adjusted = 0
		}
		analysis.Composite = adjusted
	}
}

func finalizeCommitteeMetrics(res *DebateResult) {
	if res == nil {
		return
	}
	tally := map[string]int{"bullish": 0, "neutral": 0, "bearish": 0}
	var vetoReasons []string
	seenVeto := map[string]bool{}
	addVeto := func(r string) {
		r = strings.TrimSpace(r)
		if r == "" || seenVeto[r] {
			return
		}
		seenVeto[r] = true
		vetoReasons = append(vetoReasons, r)
	}

	seenCit := map[string]bool{}
	var allCits []ClaimCitation
	addCits := func(cits []ClaimCitation) {
		for _, c := range cits {
			k := c.ClaimID + "|" + c.EvidenceID + "|" + c.QuoteSpan
			if seenCit[k] {
				continue
			}
			seenCit[k] = true
			allCits = append(allCits, c)
		}
	}

	res.SingleModel = len(res.Models) == 1
	for _, op := range res.Committee {
		if v, ok := normalizeVote(op.Vote); ok && !op.Degraded { // 没跑成的角色不算一张中性票
			tally[v]++
		}
		if op.RiskVeto || (op.Role == RoleRiskPreMortemOfficer && strings.ToLower(op.Severity) == "high") {
			reason := op.FailureMode
			if reason == "" {
				reason = op.Thesis
			}
			addVeto(fmt.Sprintf("%s: %s", op.Role, reason))
		}
		addCits(op.Citations)
	}
	for _, b := range res.BullThesis {
		addCits(b.Citations)
	}
	for _, b := range res.BearPreMortem {
		if b.RiskVeto || strings.ToLower(b.Severity) == "high" {
			addVeto(fmt.Sprintf("%s: %s", RoleRiskPreMortemOfficer, b.FailureMode))
		}
		addCits(b.Citations)
	}
	addCits(res.Citations)

	res.VoteTally = tally
	res.RiskVetoReasons = vetoReasons
	res.RiskVetoTriggered = len(vetoReasons) > 0
	res.Citations = allCits
	if res.RiskDiscountCoef == 0 {
		res.RiskDiscountCoef = 1.0
	}
}

func ensureDebateCitations(pack *FactPack, res *DebateResult) {
	for i := range res.BullThesis {
		if res.BullThesis[i].Vote == "" {
			res.BullThesis[i].Vote = "bullish"
		}
		if len(res.BullThesis[i].Citations) == 0 {
			res.BullThesis[i].Citations = anchorCitations(pack, fmt.Sprintf("bull-%d", i+1), res.BullThesis[i].Point, res.BullThesis[i].Evidence)
		}
	}
	for i := range res.BearPreMortem {
		if res.BearPreMortem[i].Role == "" {
			res.BearPreMortem[i].Role = RoleRiskPreMortemOfficer
		}
		if strings.ToLower(res.BearPreMortem[i].Severity) == "high" {
			res.BearPreMortem[i].RiskVeto = true
		}
		if len(res.BearPreMortem[i].Citations) == 0 {
			res.BearPreMortem[i].Citations = anchorCitations(pack, fmt.Sprintf("bear-%d", i+1), res.BearPreMortem[i].FailureMode, res.BearPreMortem[i].Evidence)
		}
	}
}

func anchorCitations(pack *FactPack, claimPrefix, claimText string, evidence []string) []ClaimCitation {
	if len(evidence) == 0 {
		return nil
	}
	factMap := map[string]Fact{}
	intelMap := map[string]Intel{}
	if pack != nil {
		for _, f := range pack.Facts {
			factMap[f.ID] = f
		}
		for _, n := range pack.Intel {
			intelMap[n.ID] = n
		}
	}
	out := make([]ClaimCitation, 0, len(evidence))
	for i, id := range evidence {
		quote := claimText
		if f, ok := factMap[id]; ok {
			if f.Text != "" {
				quote = f.Label + ": " + f.Text
			} else {
				quote = fmt.Sprintf("%s=%s%s", f.Label, formatValue(f.Value), unitSuffix(f.Unit))
			}
		} else if n, ok := intelMap[id]; ok {
			quote = n.Title
		}
		out = append(out, ClaimCitation{
			ClaimID:    fmt.Sprintf("%s.%d", claimPrefix, i+1),
			EvidenceID: id,
			QuoteSpan:  clipRunes(strings.TrimSpace(quote), 160),
		})
	}
	return out
}

func synthesizeCommitteeFromDebate(pack *FactPack, analysis *Analysis, bulls []DebateThesis, bears []BearPreMortem) []CommitteeOpinion {
	dimMap := map[Dim]DimScore{}
	if analysis != nil {
		for _, d := range analysis.Dims {
			dimMap[d.Dim] = d
		}
	}
	fallbackEv := collectEvidenceIDs(pack, analysis, nil)
	if len(fallbackEv) > 2 {
		fallbackEv = fallbackEv[:2]
	}

	voteFromScore := func(score int) string {
		switch {
		case score >= 60:
			return "bullish"
		case score <= 40:
			return "bearish"
		default:
			return "neutral"
		}
	}
	buildAnalyst := func(role CommitteeRole, d Dim, fallbackThesis string, claimPrefix string) CommitteeOpinion {
		ds, ok := dimMap[d]
		score := 50
		thesis := fallbackThesis
		var ev []string
		if ok {
			score = ds.Score
			if len(ds.Reasons) > 0 {
				thesis = ds.Reasons[0].Text
				ev = ds.Reasons[0].Evidence
			}
		}
		if len(ev) == 0 && len(bulls) > 0 {
			ev = bulls[0].Evidence
			if thesis == fallbackThesis {
				thesis = bulls[0].Point
			}
		}
		if len(ev) == 0 {
			ev = fallbackEv
		}
		return CommitteeOpinion{
			Role:       role,
			Vote:       voteFromScore(score),
			Conviction: score,
			RiskVeto:   false,
			Thesis:     thesis,
			Evidence:   ev,
			Citations:  anchorCitations(pack, claimPrefix, thesis, ev),
			Round:      2,
		}
	}

	techOp := buildAnalyst(RoleTechnicalMicroAnalyst, Technical, "技术微观结构中性观察", "tech")
	fundOp := buildAnalyst(RoleFundamentalCatalystAnalyst, News, "催化与基本面中性观察", "fund")
	capOp := buildAnalyst(RoleCapitalLHBAnalyst, Capital, "资金与龙虎榜筹码中性观察", "cap")

	// RiskPreMortemOfficer 汇总最严重的事前验尸假设
	riskOp := CommitteeOpinion{
		Role:       RoleRiskPreMortemOfficer,
		Vote:       "neutral",
		Conviction: 50,
		Thesis:     "空头证伪官不可用，本次没有完成风险审查",
		Evidence:   fallbackEv,
		Round:      2,
		Degraded:   true,
	}
	if len(bears) > 0 {
		chosen := bears[0]
		for _, b := range bears {
			if strings.ToLower(b.Severity) == "high" {
				chosen = b
				break
			}
		}
		sev := strings.ToLower(strings.TrimSpace(chosen.Severity))
		conv := 45
		vote := "neutral"
		veto := chosen.RiskVeto
		switch sev {
		case "high":
			conv = 85
			vote = "bearish"
			veto = true
		case "medium":
			conv = 65
			vote = "bearish"
		default:
			conv = 40
		}
		cits := chosen.Citations
		if len(cits) == 0 {
			cits = anchorCitations(pack, "risk", chosen.FailureMode, chosen.Evidence)
		}
		riskOp = CommitteeOpinion{
			Role:        RoleRiskPreMortemOfficer,
			Vote:        vote,
			Conviction:  conv,
			RiskVeto:    veto,
			Thesis:      chosen.FailureMode,
			FailureMode: chosen.FailureMode,
			Trigger:     chosen.Trigger,
			Severity:    sev,
			Evidence:    chosen.Evidence,
			Citations:   cits,
			Round:       chosen.Round,
		}
	}

	return []CommitteeOpinion{techOp, fundOp, capOp, riskOp}
}

func computeCommitteeDisagreementScore(analysis *Analysis, committee []CommitteeOpinion, bulls []DebateThesis, bears []BearPreMortem) float64 {
	base := computeDisagreementScore(analysis, bulls, bears)
	bullVotes, bearVotes := 0, 0
	var convs []float64
	for _, c := range committee {
		if c.Degraded {
			continue
		}
		convs = append(convs, float64(c.Conviction))
		switch c.Vote {
		case "bullish":
			bullVotes++
		case "bearish":
			bearVotes++
		}
	}
	totalDirectional := bullVotes + bearVotes
	voteConflict := 0.0
	if totalDirectional > 0 {
		// Maximum conflict (100) when bullish and bearish counts are equal
		balance := 1.0 - math.Abs(float64(bullVotes-bearVotes))/float64(totalDirectional)
		voteConflict = 100.0 * balance
	}
	score := 0.5*base + 0.5*voteConflict
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return round(score, 2)
}

func renderDebateContext(pack *FactPack, analysis *Analysis) string {
	var b strings.Builder
	b.WriteString(renderPack(pack))
	if analysis != nil && len(analysis.Dims) > 0 {
		b.WriteString("[四维初评]\n")
		for _, d := range analysis.Dims {
			fmt.Fprintf(&b, "%s：%d 分", dimNames[d.Dim], d.Score)
			if len(d.Reasons) > 0 {
				b.WriteString("（" + d.Reasons[0].Text + "）")
			}
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// computeDisagreementScore 按确定性规则计算 0..100 分歧度：结合多空强度对抗与四维评分标准差。
func computeDisagreementScore(analysis *Analysis, bulls []DebateThesis, bears []BearPreMortem) float64 {
	var bullStrength float64
	if len(bulls) > 0 {
		sum := 0.0
		for _, b := range bulls {
			sum += float64(b.Confidence)
		}
		bullStrength = sum / float64(len(bulls))
	}
	var bearStrength float64
	if len(bears) > 0 {
		sum := 0.0
		for _, b := range bears {
			switch strings.ToLower(b.Severity) {
			case "high":
				sum += 85
			case "medium":
				sum += 60
			default:
				sum += 35
			}
		}
		bearStrength = sum / float64(len(bears))
	}
	// 当多头和空头都很强（均接近 80+）时分歧最大：tension = min(bull, bear)
	tension := math.Min(bullStrength, bearStrength)

	var dimSpread float64
	if analysis != nil && len(analysis.Dims) >= 2 {
		minS, maxS := 100, 0
		for _, d := range analysis.Dims {
			if d.Score < minS {
				minS = d.Score
			}
			if d.Score > maxS {
				maxS = d.Score
			}
		}
		dimSpread = float64(maxS - minS)
	}
	score := 0.6*tension + 0.4*dimSpread
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return round(score, 2)
}

// roundNovelty 用二字切片重合度衡量第二轮有多少新内容。同一个模型自问自答时，
// 第二轮常常是第一轮换个说法，比例很低说明多跑的这一轮没有带来信息。
func roundNovelty(b1, b2 []DebateThesis, r1, r2 []BearPreMortem) *float64 {
	var first, second strings.Builder
	for _, x := range b1 {
		first.WriteString(x.Point + "\n")
	}
	for _, x := range r1 {
		first.WriteString(x.FailureMode + x.Trigger + "\n")
	}
	for _, x := range b2 {
		second.WriteString(x.Point + "\n")
	}
	for _, x := range r2 {
		second.WriteString(x.FailureMode + x.Trigger + "\n")
	}
	grams := func(s string) map[string]bool {
		out := map[string]bool{}
		for _, line := range strings.Split(s, "\n") {
			r := []rune(line)
			for i := 0; i+1 < len(r); i++ {
				out[string(r[i:i+2])] = true
			}
		}
		return out
	}
	a, b := grams(first.String()), grams(second.String())
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	fresh := 0
	for g := range b {
		if !a[g] {
			fresh++
		}
	}
	v := round(float64(fresh)/float64(len(b)), 2)
	return &v
}

func fallbackRedline(bears []BearPreMortem, analysis *Analysis) string {
	for _, b := range bears {
		if strings.ToLower(b.Severity) == "high" && b.Trigger != "" {
			return b.Trigger
		}
	}
	if len(bears) > 0 && bears[0].Trigger != "" {
		return bears[0].Trigger
	}
	if analysis != nil {
		for _, d := range analysis.Dims {
			if len(d.Risks) > 0 {
				return d.Risks[0]
			}
		}
	}
	return "若关键量价或催化逻辑失效，立即放弃或按确定性风控止损"
}

func fallbackJudgeSummary(bulls []DebateThesis, bears []BearPreMortem, disagreement float64) string {
	return fmt.Sprintf("红蓝对抗完成（多头 %d 条、空头事前验尸 %d 条），客观分歧度 %.1f；裁决官降级汇总。", len(bulls), len(bears), disagreement)
}
