package biz

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"server/pkg/llm"
)

func decodeJSON(content string, out any) error {
	if err := json.Unmarshal([]byte(llm.ExtractJSON(content)), out); err != nil {
		return fmt.Errorf("不是合法 JSON：%v", err)
	}
	return nil
}

func checkEvidence(ids map[string]bool, ev []string, min int, where string) error {
	if len(ev) < min {
		return fmt.Errorf("%s 至少引用 %d 个证据编号", where, min)
	}
	for _, id := range ev {
		if !ids[id] {
			return fmt.Errorf("%s 引用的编号 %q 不在事实包里", where, id)
		}
	}
	return nil
}

// checkClaimCitations 校验带论断锚定的引用列表 [{claim_id, evidence_id, quote_span}]。
func checkClaimCitations(ids map[string]bool, citations []ClaimCitation, where string) error {
	for i, c := range citations {
		tag := fmt.Sprintf("%s.citations[%d]", where, i)
		if strings.TrimSpace(c.ClaimID) == "" {
			return fmt.Errorf("%s 缺少 claim_id", tag)
		}
		if !ids[c.EvidenceID] {
			return fmt.Errorf("%s 引用的编号 %q 不在事实包里", tag, c.EvidenceID)
		}
		if err := checkLen(c.QuoteSpan, 200, tag+".quote_span"); err != nil {
			return err
		}
	}
	return nil
}

// ValidateEvidenceIDs 对 analysis（summary + dims.*）与 debate（bull/bear/committee/judge）
// 中所有引用的 evidence_id 与 claim-anchored citations 做确定性存在性校验。
func ValidateEvidenceIDs(pack *FactPack, analysis *Analysis, debate *DebateResult) []ValidationCheck {
	if pack == nil {
		return nil
	}
	ids := pack.ids()
	var checks []ValidationCheck
	seq := 0
	nextID := func() string {
		seq++
		return fmt.Sprintf("chk-ev-%d", seq)
	}
	checkList := func(field string, evs []string) {
		for _, id := range evs {
			if strings.TrimSpace(id) == "" || !ids[id] {
				checks = append(checks, ValidationCheck{
					ID:       nextID(),
					Kind:     "evidence_grounding",
					Field:    field,
					Claim:    id,
					Expected: "valid FactPack evidence ID",
					Passed:   false,
					Severity: "error",
					Message:  fmt.Sprintf("%s 引用的证据编号 %q 不在权威事实包内", field, id),
				})
			}
		}
	}
	checkCits := func(field string, cits []ClaimCitation) {
		for _, c := range cits {
			if !ids[c.EvidenceID] {
				checks = append(checks, ValidationCheck{
					ID:       nextID(),
					Kind:     "evidence_grounding",
					Field:    field,
					Claim:    fmt.Sprintf("%s->%s", c.ClaimID, c.EvidenceID),
					Expected: "valid FactPack evidence ID",
					Passed:   false,
					Severity: "error",
					Message:  fmt.Sprintf("%s 论断 %q 锚定的证据编号 %q 不在权威事实包内", field, c.ClaimID, c.EvidenceID),
				})
			}
		}
	}

	if analysis != nil {
		checkList("summary.evidence", analysis.SummaryEvidence)
		for _, d := range analysis.Dims {
			for i, r := range d.Reasons {
				checkList(fmt.Sprintf("dims.%s[%d].evidence", d.Dim, i), r.Evidence)
			}
		}
	}
	if debate != nil {
		for i, b := range debate.BullThesis {
			checkList(fmt.Sprintf("debate.bull[%d].evidence", i), b.Evidence)
			checkCits(fmt.Sprintf("debate.bull[%d].citations", i), b.Citations)
		}
		for i, b := range debate.BearPreMortem {
			checkList(fmt.Sprintf("debate.bear[%d].evidence", i), b.Evidence)
			checkCits(fmt.Sprintf("debate.bear[%d].citations", i), b.Citations)
		}
		for _, c := range debate.Committee {
			checkList(fmt.Sprintf("debate.committee.%s.evidence", c.Role), c.Evidence)
			checkCits(fmt.Sprintf("debate.committee.%s.citations", c.Role), c.Citations)
		}
		checkList("debate.judge.evidence", debate.JudgeEvidence)
		checkCits("debate.citations", debate.Citations)
	}
	return checks
}

// PruneInvalidEvidenceIDs 确定性剔除 summary / dims.* / debate.* 中不在权威事实包内的无效证据编号与锚定引用，
// 若某条论据剔除后为空则用事实包首个权威编号兜底，返回修复条目数。
func PruneInvalidEvidenceIDs(pack *FactPack, analysis *Analysis, debate *DebateResult) int {
	if pack == nil {
		return 0
	}
	ids := pack.ids()
	fallbackID := ""
	if len(pack.Facts) > 0 {
		fallbackID = pack.Facts[0].ID
	} else if len(pack.Intel) > 0 {
		fallbackID = pack.Intel[0].ID
	}

	fixed := 0
	filterIDs := func(evs []string, allowFallback bool) []string {
		if len(evs) == 0 {
			return evs
		}
		out := make([]string, 0, len(evs))
		seen := make(map[string]bool, len(evs))
		for _, id := range evs {
			if ids[id] {
				if !seen[id] {
					seen[id] = true
					out = append(out, id)
				}
			} else {
				fixed++
			}
		}
		if len(out) == 0 && allowFallback && fallbackID != "" {
			out = append(out, fallbackID)
		}
		return out
	}
	filterCits := func(cits []ClaimCitation) []ClaimCitation {
		if len(cits) == 0 {
			return cits
		}
		out := make([]ClaimCitation, 0, len(cits))
		for _, c := range cits {
			if ids[c.EvidenceID] {
				out = append(out, c)
			} else {
				fixed++
			}
		}
		return out
	}

	if analysis != nil {
		analysis.SummaryEvidence = filterIDs(analysis.SummaryEvidence, true)
		for di := range analysis.Dims {
			for ri := range analysis.Dims[di].Reasons {
				analysis.Dims[di].Reasons[ri].Evidence = filterIDs(analysis.Dims[di].Reasons[ri].Evidence, true)
			}
		}
	}
	if debate != nil {
		for i := range debate.BullThesis {
			debate.BullThesis[i].Evidence = filterIDs(debate.BullThesis[i].Evidence, true)
			debate.BullThesis[i].Citations = filterCits(debate.BullThesis[i].Citations)
		}
		for i := range debate.BearPreMortem {
			debate.BearPreMortem[i].Evidence = filterIDs(debate.BearPreMortem[i].Evidence, true)
			debate.BearPreMortem[i].Citations = filterCits(debate.BearPreMortem[i].Citations)
		}
		for i := range debate.Committee {
			debate.Committee[i].Evidence = filterIDs(debate.Committee[i].Evidence, true)
			debate.Committee[i].Citations = filterCits(debate.Committee[i].Citations)
		}
		debate.JudgeEvidence = filterIDs(debate.JudgeEvidence, true)
		debate.Citations = filterCits(debate.Citations)
	}
	return fixed
}

func checkLen(s string, max int, where string) error {
	if strings.TrimSpace(s) == "" {
		return fmt.Errorf("%s 为空", where)
	}
	if utf8.RuneCountInString(s) > max {
		return fmt.Errorf("%s 超过 %d 字", where, max)
	}
	return nil
}

type dimOut struct {
	Score   *float64 `json:"score"`
	Reasons []Reason `json:"reasons"`
	Risks   []string `json:"risks"`
}

const (
	maxReasons     = 5
	maxRisks       = 5
	maxReasonRunes = 200
	maxRiskRunes   = 100
)

func (o *dimOut) check(ids map[string]bool, nums numberSet) error {
	if o.Score == nil {
		return fmt.Errorf("缺少 score")
	}
	if *o.Score < 0 || *o.Score > 100 || math.IsNaN(*o.Score) {
		return fmt.Errorf("score 应在 0 到 100 之间")
	}
	if len(o.Reasons) == 0 || len(o.Reasons) > maxReasons {
		return fmt.Errorf("reasons 应为 1 到 %d 条", maxReasons)
	}
	if len(o.Risks) > maxRisks {
		return fmt.Errorf("risks 不超过 %d 条", maxRisks)
	}
	var texts, cited []string
	for i, r := range o.Reasons {
		where := fmt.Sprintf("第 %d 条理由", i+1)
		if err := checkLen(r.Text, maxReasonRunes, where); err != nil {
			return err
		}
		if err := checkEvidence(ids, r.Evidence, 1, where); err != nil {
			return err
		}
		if err := nums.citing(r.Evidence...).check(r.Text); err != nil {
			return err
		}
		cited = append(cited, r.Evidence...)
	}
	for i, r := range o.Risks {
		if err := checkLen(r, maxRiskRunes, fmt.Sprintf("第 %d 条风险", i+1)); err != nil {
			return err
		}
		texts = append(texts, r)
	}
	return nums.citing(cited...).check(texts...)
}

func (o *dimOut) score() int {
	return int(math.Round(*o.Score))
}

type summaryOut struct {
	Summary  string   `json:"summary"`
	Evidence []string `json:"evidence"`
}

func (o *summaryOut) check(ids map[string]bool, nums numberSet) error {
	if err := checkLen(o.Summary, 400, "summary"); err != nil {
		return err
	}
	if err := checkEvidence(ids, o.Evidence, 1, "summary"); err != nil {
		return err
	}
	return nums.citing(o.Evidence...).check(o.Summary)
}

type explainOut struct {
	Summary  string   `json:"summary"`
	Impact   string   `json:"impact"`
	Risks    []string `json:"risks"`
	Evidence []string `json:"evidence"`
}

func (o *explainOut) check(ids map[string]bool, nums numberSet) error {
	if err := checkLen(o.Summary, 300, "summary"); err != nil {
		return err
	}
	switch o.Impact {
	case "positive", "negative", "neutral":
	default:
		return fmt.Errorf("impact 只能是 positive、negative、neutral")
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

type askOut struct {
	Answer   string   `json:"answer"`
	Evidence []string `json:"evidence"`
}

func (o *askOut) check(ids map[string]bool, nums numberSet) error {
	if err := checkLen(o.Answer, 600, "answer"); err != nil {
		return err
	}
	if err := checkEvidence(ids, o.Evidence, 1, "evidence"); err != nil {
		return err
	}
	return nums.citing(o.Evidence...).check(o.Answer)
}

type briefOut struct {
	Headline   string         `json:"headline"`
	MarketView string         `json:"market_view"`
	Risks      []string       `json:"risks"`
	Watchlist  []WatchItem    `json:"watchlist"`
	Positions  []PositionView `json:"positions"`
}

// check 做结构与证据编号校验（长度、编号、关注股在事实包、持仓看法只针对持仓）。
// 数字三档核对不在本步拦截——结构合格后由 scrubBriefing 原地修复并留痕（P1-5）。
func (o *briefOut) check(ids map[string]bool, known, held map[string]bool) error {
	if err := checkLen(o.Headline, 80, "headline"); err != nil {
		return err
	}
	if err := checkLen(o.MarketView, 600, "market_view"); err != nil {
		return err
	}
	if len(o.Risks) > maxRisks {
		return fmt.Errorf("risks 不超过 %d 条", maxRisks)
	}
	if len(o.Watchlist) > 10 {
		return fmt.Errorf("watchlist 不超过 10 只")
	}
	for i, r := range o.Risks {
		if err := checkLen(r, 120, fmt.Sprintf("第 %d 条风险", i+1)); err != nil {
			return err
		}
	}
	for _, w := range o.Watchlist {
		if !known[w.Symbol] {
			return fmt.Errorf("watchlist 里的 %q 不在事实包里", w.Symbol)
		}
		if err := checkLen(w.Reason, 160, "watchlist.reason"); err != nil {
			return err
		}
		if err := checkEvidence(ids, w.Evidence, 1, "watchlist "+w.Symbol); err != nil {
			return err
		}
	}
	for _, p := range o.Positions {
		if !held[p.Symbol] {
			return fmt.Errorf("positions 里的 %q 不是持仓", p.Symbol)
		}
		if err := checkLen(p.View, 160, "positions.view"); err != nil {
			return err
		}
		if err := checkEvidence(ids, p.Evidence, 1, "positions "+p.Symbol); err != nil {
			return err
		}
	}
	return nil
}
