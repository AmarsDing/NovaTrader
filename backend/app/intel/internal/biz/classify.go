package biz

import (
	"fmt"
	"math"
)

// 事件类型，见设计文档第 6 节。
const (
	EventEarnings        = "earnings"
	EventHoldingIncrease = "holding_increase"
	EventHoldingDecrease = "holding_decrease"
	EventBuyback         = "buyback"
	EventPenalty         = "penalty"
	EventDelistingRisk   = "delisting_risk"
	EventRestructuring   = "restructuring"
	EventContract        = "contract"
	EventUnlock          = "unlock"
	EventSuspension      = "suspension"
	EventPolicy          = "policy"
	// EventRiskRelief 是风险事件被否认或撤回：撤销退市风险警示、终止减持、澄清未被立案。
	// 单独成类，下游按 delisting_risk、penalty、holding_decrease 计风险时不会把它算进去。
	EventRiskRelief = "risk_relief"
	EventOther      = "other"
)

const (
	minute = 1
	hour   = 60 * minute
	day    = 24 * hour
)

type eventRule struct {
	name       string
	words      []string
	sentiment  float64
	importance int
	halfLife   int // 分钟；0 表示按 kind
	// 事情被否认（未中标、不减持）和被撤回（终止重组、撤销警示）时的情感。两者都不是简单取反：
	// 「没被立案」只是没坏消息，「没中标」却是坏消息。
	denied, reversed float64
	// relief 为真时，被否认或撤回后归为 EventRiskRelief。
	relief bool
}

// eventRules 的顺序就是同分时的优先级。
var eventRules = []eventRule{
	{EventDelistingRisk, []string{"退市风险警示", "终止上市", "退市整理", "强制退市", "暂停上市"}, -0.9, 5, 10 * day, 0.1, 0.6, true},
	{EventPenalty, []string{"立案调查", "立案告知", "行政处罚", "处罚决定", "警示函", "监管函", "纪律处分", "公开谴责", "立案"}, -0.7, 4, 10 * day, 0.1, 0.4, true},
	{EventRestructuring, []string{"重大资产重组", "资产重组", "重组", "收购", "并购", "吸收合并", "借壳"}, 0.4, 4, 5 * day, -0.2, -0.5, false},
	{EventEarnings, []string{"业绩预告", "业绩快报", "预增", "预减", "扭亏", "首亏", "续亏", "略增", "略减", "净利润", "年度报告", "半年度报告", "季度报告", "营业收入"}, 0, 3, 5 * day, 0, 0, false},
	{EventBuyback, []string{"回购"}, 0.4, 3, 3 * day, -0.1, -0.3, false},
	{EventHoldingIncrease, []string{"增持"}, 0.5, 3, 3 * day, -0.1, -0.3, false},
	{EventHoldingDecrease, []string{"减持"}, -0.5, 3, 3 * day, 0.3, 0.3, true},
	{EventUnlock, []string{"解禁", "限售股上市流通", "限售股份上市流通"}, -0.3, 2, 2 * day, 0.1, 0.1, true},
	{EventContract, []string{"中标", "签订合同", "签署合同", "重大合同", "战略合作协议", "框架协议"}, 0.3, 2, 2 * day, -0.3, -0.4, false},
	{EventSuspension, []string{"停牌", "复牌"}, 0, 3, 1 * day, 0, 0, false},
	{EventPolicy, []string{"国务院", "证监会", "央行", "人民银行", "发改委", "工信部", "财政部", "印发", "政策"}, 0, 3, 2 * day, 0, 0, false},
}

var eventNames = func() map[string]bool {
	m := map[string]bool{EventOther: true, EventRiskRelief: true}
	for _, r := range eventRules {
		m[r.name] = true
	}
	return m
}()

var kindHalfLife = map[string]int{
	KindFlash:        4 * hour,
	KindNews:         12 * hour,
	KindReport:       3 * day,
	KindSocial:       2 * hour,
	KindAnnouncement: 1 * day,
}

var (
	positiveWords = []string{"增长", "预增", "扭亏", "超预期", "中标", "获批", "上调", "突破", "创新高", "大增", "盈利", "利好"}
	negativeWords = []string{"下滑", "下降", "亏损", "预减", "首亏", "违规", "终止", "风险", "下调", "暴跌", "诉讼", "冻结", "利空", "失败"}

	// 「越少越好」的科目：这些词后面的下降是好事，增长是坏事。
	costNouns = []string{"成本", "费用", "费率", "负债率", "负债", "亏损", "逾期", "不良率", "不良贷款率", "库存", "存货", "应收账款", "减值", "退货率", "能耗", "债务", "坏账", "违约", "投诉", "股权质押", "质押"}
	fallWords = []string{"收窄", "减少", "缩小", "下降", "下滑", "降低", "回落", "改善", "减亏", "压降", "下调"}
	riseWords = []string{"增长", "扩大", "增加", "上升", "大增", "攀升", "加剧", "高企", "上调", "创新高"}
	// 好科目后面跟这些词，科目本身的正向含义要撤掉（盈利下滑）。
	profitSpoil = []string{"下滑", "下降", "预警", "承压", "收窄", "不及", "减少", "恶化"}
)

// 只看正文开头，后面多是模板条款，会把极性词刷满。
const contentHead = 500

// RuleScore 用关键词给事件分类、打情感和重要度。总是可用，是模型失败时的兜底。
// 常规公告（回购、增减持、业绩）停在 3，重要度 4 以上只留给处罚、重组、退市风险，避免盘后公告潮刷屏告警。
func RuleScore(it *Item) Score {
	title := maskFalseFriends(it.Title)
	head := maskFalseFriends(firstRunes(it.Content, contentHead))
	type hit struct{ title, head termHits }
	hits := make([]hit, len(eventRules))
	best, bestScore := -1, 0
	for i, r := range eventRules {
		h := hit{scanTerms(title, r.words), scanTerms(head, r.words)}
		hits[i] = h
		// 照字面成立的命中优先于被否认的：「被立案，但不存在退市风险」按立案算。
		score := 6*h.title.affirmed + 3*h.title.negated() + 2*h.head.affirmed + h.head.negated()
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	s := Score{EventType: EventOther, Importance: 1, Scorer: ScorerRule}
	base, state := 0.0, ""
	if best >= 0 {
		r := eventRules[best]
		s.EventType, s.Importance, s.HalfLifeMinutes, base = r.name, r.importance, r.halfLife, r.sentiment
		// 标题说了算；标题没提才看正文。
		h := hits[best].title
		if h.total() == 0 {
			h = hits[best].head
		}
		if h.affirmed == 0 && h.negated() > 0 {
			base, state = r.denied, "被否认"
			if h.reversed > 0 {
				base, state = r.reversed, "被撤回"
				if containsAny(it.Title, []string{"申请", "拟撤销", "可能"}) {
					base /= 2 // 只是在申请，还没批下来
				}
			}
			if r.relief {
				s.EventType = EventRiskRelief
			}
			// 没发生的事不该按发生了来惊动人；撤销退市警示这类仍保留 4。
			s.Importance = min(s.Importance, 3)
			if h.reversed > 0 && r.importance >= 5 {
				s.Importance = 4
			}
		}
	}
	if s.HalfLifeMinutes == 0 {
		s.HalfLifeMinutes = HalfLife(it.Kind, s.EventType)
	}
	// 事件词自己已经定了基准分，里面的「风险」「终止」不再重复计入极性。业绩类没有基准分，仍靠「预增」「首亏」定方向。
	if best >= 0 && eventRules[best].sentiment != 0 {
		title = blankSpans(title, hits[best].title.spans)
		head = blankSpans(head, hits[best].head.spans)
	}
	tp, tn := polarityHits(title, state != "")
	hp, hn := polarityHits(head, state != "")
	pos, neg := 2*tp+hp, 2*tn+hn
	polarity := clamp(0.15*float64(pos-neg), -0.6, 0.6)
	s.Sentiment = round4(clamp(base+polarity, -1, 1))
	if it.Kind == KindSocial {
		s.Importance--
	}
	s.Importance = clampInt(s.Importance, 0, 5)
	s.Reason = fmt.Sprintf("规则：事件=%s%s 正向词=%d 负向词=%d", s.EventType, state, pos, neg)
	return s
}

// polarityHits 数正负向词，处理否定、撤回和「亏损收窄」「成本下降」这类反着说的话。
// undone 为真表示主事件已被否认或撤回，「终止」只是在描述撤回动作，不再当坏词。
func polarityHits(text []rune, undone bool) (pos, neg int) {
	done := append([]rune(nil), text...)
	for _, n := range costNouns {
		ns := []rune(n)
		for _, at := range findTerm(done, n) {
			_, hi := clauseBounds(done, at, at+len(ns))
			tail := done[at+len(ns) : min(hi, at+len(ns)+6)]
			word, good := nearest(tail, fallWords), true
			if word == nil {
				word, good = nearest(tail, riseWords), false
			}
			if word == nil {
				continue
			}
			if good {
				pos++
			} else {
				neg++
			}
			done = blankSpans(done, [][2]int{{at, at + len(ns) + word[1]}})
		}
	}
	count := func(words []string) (same, flipped int) {
		for _, w := range words {
			n := len([]rune(w))
			for _, at := range findTerm(done, w) {
				if undone && (w == "终止" || w == "失败") {
					continue
				}
				if w == "盈利" {
					if t := done[at+n : min(len(done), at+n+6)]; nearest(t, profitSpoil) != nil {
						continue
					}
				}
				if stanceAt(done, at, n) == StanceAffirmed {
					same++
				} else {
					flipped++
				}
			}
		}
		return same, flipped
	}
	pUp, pDown := count(positiveWords)
	nUp, _ := count(negativeWords)
	// 坏事被否认只是「没有坏消息」，不加分；好事落空算坏消息。
	return pos + pUp, neg + nUp + pDown
}

// nearest 返回 words 中在 text 里最先出现的词的 [起, 止)，没有返回 nil。
func nearest(text []rune, words []string) []int {
	var best []int
	for _, w := range words {
		for _, at := range findTerm(text, w) {
			if best == nil || at < best[0] {
				best = []int{at, at + len([]rune(w))}
			}
			break
		}
	}
	return best
}

// HalfLife 返回事件类型的半衰期；类型没有固定值时按情报种类。
func HalfLife(kind, eventType string) int {
	for _, r := range eventRules {
		if r.name == eventType && r.halfLife > 0 {
			return r.halfLife
		}
	}
	if v, ok := kindHalfLife[kind]; ok {
		return v
	}
	return kindHalfLife[KindNews]
}

func firstRunes(s string, n int) string {
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}

func clamp(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return math.Max(lo, math.Min(hi, v))
}

func clampInt(v, lo, hi int) int {
	return max(lo, min(hi, v))
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
