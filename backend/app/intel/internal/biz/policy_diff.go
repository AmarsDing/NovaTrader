package biz

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
)

// PolicyDiffRecord represents sentence-level semantic diff between two consecutive
// policy or central-bank communications (e.g., Politburo, CEWC, PBOC, FOMC).
type PolicyDiffRecord struct {
	ID                 int                  `json:"id"`
	SourceDocID        int                  `json:"source_doc_id"`
	PrevDocID          *int                 `json:"prev_doc_id,omitempty"`
	HawkishDovishDelta *float64             `json:"hawkish_dovish_delta"` // >0 hawkish shift, <0 dovish shift; nil if no prev doc
	CurrStanceScore    float64              `json:"curr_stance_score"`
	PrevStanceScore    *float64             `json:"prev_stance_score,omitempty"`
	AddedPhrases       []string             `json:"added_phrases"`
	RemovedPhrases     []string             `json:"removed_phrases"`
	ChangedPairs       []PolicySentencePair `json:"changed_pairs,omitempty"`
	PathSurpriseNote   string               `json:"path_surprise_note"`
	CreatedAt          time.Time            `json:"created_at"`
}

// PolicySentencePair links a removed sentence to its closest added replacement sentence.
type PolicySentencePair struct {
	Removed    string  `json:"removed"`
	Added      string  `json:"added"`
	Similarity float64 `json:"similarity"`
}

type PolicyDiffInput struct {
	SourceDocID int    `json:"source_doc_id"`
	PrevDocID   *int   `json:"prev_doc_id,omitempty"`
	CurrText    string `json:"curr_text"`
	PrevText    string `json:"prev_text"`
	Persist     bool   `json:"persist"`
}

type stanceTerm struct {
	Phrase string
	Weight float64 // positive = hawkish, negative = dovish
}

var policyStanceLexicon = []stanceTerm{
	// Chinese dovish terms (negative)
	{"超常规逆周期调节", -3.0},
	{"适度宽松", -2.5},
	{"更加积极", -2.2},
	{"择机降准降息", -2.5},
	{"降准降息", -2.2},
	{"降息", -1.8},
	{"降准", -1.6},
	{"流动性充裕", -1.8},
	{"宽信用", -1.5},
	{"提振消费", -1.4},
	{"大力提振消费", -1.8},
	{"稳住楼市股市", -2.0},
	{"加大财政支出", -1.6},
	{"特别国债", -1.5},
	{"支持性货币政策", -1.6},
	{"逆周期调节", -1.2},
	{"加大逆周期调节", -1.8},
	{"促进房地产市场止跌回稳", -2.0},
	{"合理充裕", -1.0},

	// Chinese hawkish terms (positive)
	{"防风险", 1.2},
	{"去杠杆", 2.0},
	{"防止资金空转", 1.8},
	{"防空转", 1.8},
	{"房住不炒", 1.8},
	{"严控地方债务", 1.6},
	{"跨周期调节", 1.2},
	{"稳健偏紧", 2.2},
	{"收紧", 2.0},
	{"加息", 2.5},
	{"缩表", 2.2},
	{"坚决防范汇率超调", 1.2},
	{"审慎", 0.9},
	{"遏制", 1.4},
	{"坚决遏制", 1.8},
	{"通胀压力", 1.5},
	{"保持定力", 1.0},

	// English FOMC / ECB dovish terms (negative)
	{"rate cut", -2.2},
	{"cut rates", -2.2},
	{"lower the target range", -2.2},
	{"accommodative", -1.8},
	{"easing", -1.6},
	{"downside risks to employment", -1.8},
	{"further progress on inflation", -1.4},
	{"disinflation", -1.4},
	{"dovish", -1.6},
	{"slow the pace of decline", -1.4},

	// English FOMC / ECB hawkish terms (positive)
	{"rate hike", 2.5},
	{"raise the target range", 2.5},
	{"higher for longer", 2.2},
	{"inflation remains elevated", 1.8},
	{"restrictive", 1.6},
	{"tightening", 1.8},
	{"quantitative tightening", 1.8},
	{"hawkish", 1.8},
	{"vigilant", 1.2},
	{"upside risks to inflation", 1.8},
	{"no rush to cut", 1.8},
}

// forwardGuidanceCues highlights phrases that shape the Path Factor (forward guidance surprise).
var forwardGuidanceCues = []string{
	"适度宽松", "超常规", "更加积极", "择机", "适时", "持续", "进一步", "防空转",
	"稳健", "跨周期", "逆周期", "止跌回稳", "稳住楼市股市",
	"higher for longer", "data dependent", "additional firming", "no rush", "appropriate to reduce", "restrictive",
}

// ComputePolicyDiff performs sentence-level LCS diff and hawkish/dovish stance delta analysis.
// When prevText is empty, PrevDocID and HawkishDovishDelta remain nil ("没取到 != 0").
func ComputePolicyDiff(prevText, currText string) PolicyDiffRecord {
	currSents := splitPolicySentences(currText)
	currScore := scorePolicyStance(currText)

	if strings.TrimSpace(prevText) == "" {
		return PolicyDiffRecord{
			HawkishDovishDelta: nil,
			CurrStanceScore:    currScore,
			PrevStanceScore:    nil,
			AddedPhrases:       extractDistinctPhrases(currSents, nil),
			RemovedPhrases:     []string{},
			PathSurpriseNote:   "首期政策文档，暂无上期对照文本，未计算鹰鸽偏移差",
		}
	}

	prevSents := splitPolicySentences(prevText)
	prevScore := scorePolicyStance(prevText)
	delta := round4(currScore - prevScore)

	removed, added := diffSentencesLCS(prevSents, currSents)
	pairs := pairChangedSentences(removed, added)
	note := buildPathSurpriseNote(delta, added, removed, pairs)

	return PolicyDiffRecord{
		HawkishDovishDelta: &delta,
		CurrStanceScore:    currScore,
		PrevStanceScore:    &prevScore,
		AddedPhrases:       added,
		RemovedPhrases:     removed,
		ChangedPairs:       pairs,
		PathSurpriseNote:   note,
	}
}

// splitPolicySentences segments Chinese/English policy communications into normalized clauses/sentences.
func splitPolicySentences(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var out []string
	var cur strings.Builder

	flush := func() {
		s := strings.TrimSpace(cur.String())
		cur.Reset()
		// Strip leading bullet markers / numbering punctuation.
		s = strings.TrimLeft(s, " \t-•·*、，,.")
		if len([]rune(s)) >= 2 {
			out = append(out, s)
		}
	}

	runes := []rune(text)
	for i, r := range runes {
		switch r {
		case '。', '；', '！', '？', '\n', ';', '!', '?':
			flush()
		case '.':
			// Split English sentence period if followed by whitespace or end of string (avoid decimals like 2.5%).
			if i+1 >= len(runes) || unicode.IsSpace(runes[i+1]) {
				flush()
			} else {
				cur.WriteRune(r)
			}
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// diffSentencesLCS computes exact sentence-level additions and removals via Longest Common Subsequence.
func diffSentencesLCS(prev, curr []string) (removed []string, added []string) {
	m, n := len(prev), len(curr)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if prev[i] == curr[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	i, j := 0, 0
	for i < m && j < n {
		switch {
		case prev[i] == curr[j]:
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			removed = append(removed, prev[i])
			i++
		default:
			added = append(added, curr[j])
			j++
		}
	}
	for ; i < m; i++ {
		removed = append(removed, prev[i])
	}
	for ; j < n; j++ {
		added = append(added, curr[j])
	}
	if removed == nil {
		removed = []string{}
	}
	if added == nil {
		added = []string{}
	}
	return removed, added
}

// pairChangedSentences aligns removed and added sentences that represent wording revisions.
func pairChangedSentences(removed, added []string) []PolicySentencePair {
	usedAdd := make([]bool, len(added))
	var pairs []PolicySentencePair
	for _, r := range removed {
		bestJ := -1
		bestSim := 0.0
		for j, a := range added {
			if usedAdd[j] {
				continue
			}
			sim := bigramJaccard(r, a)
			if sim >= 0.30 && sim > bestSim {
				bestSim = sim
				bestJ = j
			}
		}
		if bestJ >= 0 {
			usedAdd[bestJ] = true
			pairs = append(pairs, PolicySentencePair{
				Removed:    r,
				Added:      added[bestJ],
				Similarity: round4(bestSim),
			})
		}
	}
	return pairs
}

func bigramJaccard(a, b string) float64 {
	sa := runeBigrams(strings.ToLower(a))
	sb := runeBigrams(strings.ToLower(b))
	if len(sa) == 0 || len(sb) == 0 {
		return 0
	}
	inter := 0
	for k := range sa {
		if sb[k] {
			inter++
		}
	}
	union := len(sa) + len(sb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func runeBigrams(s string) map[string]bool {
	var clean []rune
	for _, r := range s {
		if !unicode.IsSpace(r) && !unicode.IsPunct(r) {
			clean = append(clean, r)
		}
	}
	out := make(map[string]bool, len(clean))
	if len(clean) == 1 {
		out[string(clean)] = true
		return out
	}
	for i := 0; i+1 < len(clean); i++ {
		out[string(clean[i:i+2])] = true
	}
	return out
}

// negatedStanceFactor：「不会降准降息」不只是没有宽松信号，还打消了预期，记反方向的一半。
const negatedStanceFactor = -0.5

// scorePolicyStance 给措辞打鹰鸽分。重叠的词只算最长的一个（「择机降准降息」不再同时计入「降准」「降息」），
// 被否定的措辞反向计半分；英文按词边界匹配。
func scorePolicyStance(text string) float64 {
	rs := maskFalseFriends(text)
	type span struct{ at, end, term int }
	var spans []span
	for i, term := range policyStanceLexicon {
		n := len([]rune(term.Phrase))
		for _, at := range findTerm(rs, term.Phrase) {
			spans = append(spans, span{at, at + n, i})
		}
	}
	said := make([]int, len(policyStanceLexicon))
	denied := make([]int, len(policyStanceLexicon))
	for i, s := range spans {
		covered := false
		for j, o := range spans {
			if i != j && o.at <= s.at && s.end <= o.end && (o.end-o.at > s.end-s.at || j < i) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		if stanceAt(rs, s.at, s.end-s.at) == StanceAffirmed {
			said[s.term]++
		} else {
			denied[s.term]++
		}
	}
	total := 0.0
	for i, term := range policyStanceLexicon {
		// Dampen repeated mentions with sqrt so verbosity doesn't dominate stance.
		total += term.Weight * (math.Sqrt(float64(said[i])) + negatedStanceFactor*math.Sqrt(float64(denied[i])))
	}
	return round4(total)
}

func extractDistinctPhrases(curr, prev []string) []string {
	prevSet := make(map[string]bool, len(prev))
	for _, p := range prev {
		prevSet[p] = true
	}
	out := make([]string, 0, len(curr))
	for _, c := range curr {
		if !prevSet[c] {
			out = append(out, c)
		}
	}
	return out
}

func buildPathSurpriseNote(delta float64, added, removed []string, pairs []PolicySentencePair) string {
	var b strings.Builder
	switch {
	case delta <= -1.5:
		b.WriteString(fmt.Sprintf("显著转鸽（偏移 %.2f）：前瞻指引释放明确宽松/托底信号", delta))
	case delta <= -0.4:
		b.WriteString(fmt.Sprintf("边际偏鸽（偏移 %.2f）：政策基调有所放松", delta))
	case delta >= 1.5:
		b.WriteString(fmt.Sprintf("显著转鹰（偏移 +%.2f）：前瞻指引趋紧或强化防风险/控通胀", delta))
	case delta >= 0.4:
		b.WriteString(fmt.Sprintf("边际偏鹰（偏移 +%.2f）：政策表态边际收紧", delta))
	default:
		b.WriteString(fmt.Sprintf("政策定调基本持平（偏移 %.2f）", delta))
	}

	var addedCues, removedCues []string
	addedText := strings.ToLower(strings.Join(added, " "))
	removedText := strings.ToLower(strings.Join(removed, " "))
	for _, cue := range forwardGuidanceCues {
		lowCue := strings.ToLower(cue)
		inAdd := strings.Contains(addedText, lowCue)
		inRem := strings.Contains(removedText, lowCue)
		if inAdd && !inRem {
			addedCues = append(addedCues, cue)
		} else if inRem && !inAdd {
			removedCues = append(removedCues, cue)
		}
	}
	if len(addedCues) > 0 {
		b.WriteString("；新增前瞻关键词：")
		b.WriteString(strings.Join(addedCues, "、"))
	}
	if len(removedCues) > 0 {
		b.WriteString("；删去原表述：")
		b.WriteString(strings.Join(removedCues, "、"))
	}
	if len(pairs) > 0 {
		b.WriteString(fmt.Sprintf("；共识别 %d 处关键措辞替换", len(pairs)))
	}
	return b.String()
}

// ── PolicyDiffStore Port & Usecase Methods ───────────────────────────────────

type PolicyDiffStore interface {
	SavePolicyDiff(ctx context.Context, rec PolicyDiffRecord) (*PolicyDiffRecord, error)
	ListPolicyDiffs(ctx context.Context, limit int) ([]PolicyDiffRecord, error)
	LoadKBDocumentText(ctx context.Context, docID int) (string, error)
}

func (u *Usecase) policyDiffStore() (PolicyDiffStore, error) {
	s, ok := u.repo.(PolicyDiffStore)
	if !ok {
		return nil, fmt.Errorf("%w: 当前存储不支持政策语义 Diff", ErrInvalid)
	}
	return s, nil
}

// RunPolicyDiff computes sentence-level semantic diff from texts or kb_document IDs and persists when requested.
func (u *Usecase) RunPolicyDiff(ctx context.Context, in PolicyDiffInput) (*PolicyDiffRecord, error) {
	currText := strings.TrimSpace(in.CurrText)
	prevText := strings.TrimSpace(in.PrevText)

	var store PolicyDiffStore
	if s, ok := u.repo.(PolicyDiffStore); ok {
		store = s
	}

	if currText == "" && in.SourceDocID > 0 {
		if store == nil {
			return nil, fmt.Errorf("%w: 当前存储不支持读取 kb_document", ErrInvalid)
		}
		var err error
		currText, err = store.LoadKBDocumentText(ctx, in.SourceDocID)
		if err != nil {
			return nil, err
		}
	}
	if prevText == "" && in.PrevDocID != nil && *in.PrevDocID > 0 {
		if store == nil {
			return nil, fmt.Errorf("%w: 当前存储不支持读取 kb_document", ErrInvalid)
		}
		var err error
		prevText, err = store.LoadKBDocumentText(ctx, *in.PrevDocID)
		if err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(currText) == "" {
		return nil, fmt.Errorf("%w: 本期政策文本不能为空", ErrInvalid)
	}

	rec := ComputePolicyDiff(prevText, currText)
	rec.SourceDocID = in.SourceDocID
	rec.PrevDocID = in.PrevDocID
	rec.CreatedAt = u.Now()

	if in.Persist && store != nil && in.SourceDocID > 0 {
		saved, err := store.SavePolicyDiff(ctx, rec)
		if err != nil {
			return nil, err
		}
		saved.CurrStanceScore = rec.CurrStanceScore
		saved.PrevStanceScore = rec.PrevStanceScore
		saved.ChangedPairs = rec.ChangedPairs
		return saved, nil
	}
	return &rec, nil
}

// ListPolicyDiffs returns recent persisted policy diff records.
func (u *Usecase) ListPolicyDiffs(ctx context.Context, limit int) ([]PolicyDiffRecord, error) {
	store, err := u.policyDiffStore()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 100)
	return store.ListPolicyDiffs(ctx, limit)
}
