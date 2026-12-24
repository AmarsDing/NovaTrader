package biz

import (
	"regexp"
	"strings"
	"unicode"
)

// 词表匹配的公共底座。规则打分、分类、方向判断、政策对比都走这里，避免各写各的 strings.Count：
//  1. 先把「看着像关键词、其实是别的词」的片段盖掉（无锡、黄金周、虚拟、10万m2……）；
//  2. 英文词按词边界匹配（increasing 不算 easing，Bank 不算 ban）；
//  3. 每次命中都判断同一分句里有没有否定、撤销、破裂，得到「成立 / 被否认 / 被逆转」。

// falseFriends 是含有关键词、但意思无关的词。盖掉后不再参与匹配。
var falseFriends = []string{
	"无锡", "锡林", "锡伯", "锡安", "巴锡",
	"黄金周", "黄金时段", "黄金时间", "黄金地段", "黄金搭档", "黄金位置", "黄金分割", "黄金年代", "黄金赛道", "黄金坑",
	"红海竞争", "红海市场", "红海行业", "红海局面", "红海阶段", "红海之争", "一片红海", "成为红海", "从红海", "竞争红海", "红海转", "红海走向",
	"虚拟", "模拟", "拟合", "拟人", "拟态",
	"逆回购", "正回购", "质押式回购", "国债回购", "回购协议", "回购利率",
	"太平洋副高", "副热带高压",
	"宏观审慎", "审慎经营", "审慎监管", "审慎管理",
	"风险偏好", "风险准备金", "风险管理",
	"处罚金", "可能性",
}

// 面积、产能单位里的 m2 不是货币供应量 M2。
var areaUnit = regexp.MustCompile(`(?i)[0-9万千百亿余]\s*m[123](?:[^0-9a-z]|$)`)

const maskRune = '\uFFFC'

// maskFalseFriends 返回小写化并盖掉误配片段的文本，长度（按字符）不变。
func maskFalseFriends(s string) []rune {
	s = areaUnit.ReplaceAllStringFunc(s, func(m string) string {
		rs := []rune(m)
		for i := 1; i < len(rs); i++ {
			if !unicode.IsSpace(rs[i]) && (rs[i] == 'm' || rs[i] == 'M' || (rs[i] >= '1' && rs[i] <= '3')) {
				rs[i] = maskRune
			}
		}
		return string(rs)
	})
	for _, w := range falseFriends {
		if strings.Contains(s, w) {
			s = strings.ReplaceAll(s, w, strings.Repeat(string(maskRune), len([]rune(w))))
		}
	}
	rs := []rune(s)
	for i, r := range rs {
		rs[i] = unicode.ToLower(r)
	}
	return rs
}

func isASCIIWord(r rune) bool {
	return r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
}

func hasPrefixAt(text []rune, i int, w []rune) bool {
	if i < 0 || i+len(w) > len(text) {
		return false
	}
	for k, r := range w {
		if text[i+k] != r {
			return false
		}
	}
	return true
}

// findTerm 返回词在文本中的起点。text 必须来自 maskFalseFriends。
// 英文词左边必须是词边界；5 个字母以上允许词尾变化（tariff→tariffs、escalat→escalation），更短的右边也要是边界。
func findTerm(text []rune, term string) []int {
	w := []rune(strings.ToLower(strings.TrimSpace(term)))
	if len(w) == 0 || len(w) > len(text) {
		return nil
	}
	leftASCII, rightASCII := isASCIIWord(w[0]), isASCIIWord(w[len(w)-1])
	var out []int
	for i := 0; i+len(w) <= len(text); i++ {
		if text[i] != w[0] || !hasPrefixAt(text, i, w) {
			continue
		}
		if leftASCII && i > 0 && isASCIIWord(text[i-1]) {
			continue
		}
		// de-escalation 里的 escalation 是相反的意思。
		if leftASCII && i >= 3 && text[i-1] == '-' && text[i-2] == 'e' && text[i-3] == 'd' {
			continue
		}
		if end := i + len(w); rightASCII && len(w) < 5 && end < len(text) && isASCIIWord(text[end]) {
			// 允许 ETFs、GPUs 这种复数。
			if text[end] != 's' || end+1 < len(text) && isASCIIWord(text[end+1]) {
				continue
			}
		}
		out = append(out, i)
		i += len(w) - 1
	}
	return out
}

// Stance 是一次命中在句子里的状态。
type Stance int8

const (
	StanceAffirmed Stance = iota // 照字面成立：被立案
	StanceDenied                 // 没发生：未中标、不存在被立案调查
	StanceReversed               // 发生过又被撤回：撤销退市风险警示、终止减持
)

// 否认：事情没有发生。长的在前。gap 为否定词与关键词之间最多隔几个字。
type negator struct {
	word string
	gap  int
}

var denyBefore = []negator{
	{"不存在", 24}, {"不涉及", 16}, {"未涉及", 16}, {"没有收到", 16}, {"未收到", 16}, {"未接到", 16}, {"尚未收到", 16},
	{"没有被", 10}, {"未被", 10}, {"不会被", 10}, {"否认", 16}, {"并非", 8}, {"从未", 10}, {"没有任何", 14}, {"无任何", 14},
	{"不会", 8}, {"不再", 6}, {"暂不", 6}, {"没有", 8}, {"未能", 6}, {"无法", 6}, {"尚未", 6}, {"并未", 6}, {"并不", 6},
	{"不搞", 6}, {"不宜", 5}, {"避免", 8}, {"免于", 8}, {"不", 3}, {"未", 3}, {"无", 3},
	{"no longer", 14}, {"not ", 14}, {"unlikely to", 14}, {"without", 14}, {"no plan to", 14}, {"rule out", 14}, {"rules out", 14}, {"ruled out", 14},
}

// 撤回：把已发生或拟发生的事取消。
var reverseBefore = []negator{
	{"提前终止", 10}, {"撤销", 12}, {"撤回", 10}, {"解除", 10}, {"摘除", 8}, {"取消", 10}, {"终止", 10}, {"中止", 10}, {"停止", 8},
	{"放弃", 8}, {"驳回", 8}, {"否决", 8}, {"拒绝", 8}, {"拒不", 6}, {"叫停", 8}, {"推迟", 8}, {"暂缓", 8}, {"化解", 8}, {"违反", 6}, {"撕毁", 8},
	{"reject", 14}, {"cancel", 14}, {"suspend", 14}, {"lift", 14}, {"end ", 14}, {"scrap", 14},
}

var reverseAfter = []negator{
	{"提前终止", 10}, {"预期降温", 3}, {"预期落空", 3}, {"预期回落", 3}, {"预期减弱", 3}, {"预期消退", 3},
	{"终止", 8}, {"取消", 6}, {"撤销", 8}, {"解除", 8}, {"撤回", 6}, {"破裂", 8}, {"失败", 6}, {"告吹", 6}, {"流产", 6}, {"泡汤", 6}, {"落空", 6},
	{"被否", 6}, {"未获通过", 8}, {"未获批", 8}, {"遭拒", 6}, {"被拒", 6}, {"结案", 6}, {"消除", 6}, {"到期未", 6},
	{"collapse", 14}, {"rejected", 14}, {"fail", 14}, {"called off", 14}, {"scrapped", 14}, {"lifted", 14},
}

var denyAfter = []negator{{"不属实", 12}, {"不实", 8}, {"系谣言", 10}, {"为谣言", 10}, {"是谣言", 10}, {"为假", 6}}

// 含「不、未、无」但不否定后文的词，先盖掉再找否定词。
var notNegation = []string{
	"不断", "不仅", "不但", "不光", "不只", "不超过", "不超", "不低于", "不少于", "不高于", "不及", "不足", "不良", "不动产", "不确定", "不可", "不得不",
	"不同", "不过", "不利", "不佳", "不当", "不实", "不力", "不符", "不少", "不达标", "不达", "不合规", "不合格", "不规范", "不准确", "不完整", "不真实", "不日",
	"未来", "未经", "未及时", "未按", "未披露", "未履行", "未必", "未如实", "未完成", "未达", "未决", "未弥补",
	"无锡", "无人", "无形", "无线", "无证", "无偿", "无缝", "无极", "无疑", "无条件", "无限", "无关", "无纺", "无菌", "无损", "无风险利率", "无法表示意见", "无保留",
}

// 单字否定词和关键词之间出现这些字，说明关键词是另一件事（业绩「不」好「被」立案）。
const clauseShift = "被遭因但却后而致受将并"

func clauseSplit(r rune) bool {
	switch r {
	case '。', '；', '！', '？', '，', ',', ';', '!', '?', '\n', '：', '｜', '|', '】', '【':
		return true
	}
	return false
}

func clauseBounds(text []rune, from, to int) (int, int) {
	lo, hi := from, to
	for lo > 0 && !clauseSplit(text[lo-1]) {
		lo--
	}
	for hi < len(text) && !clauseSplit(text[hi]) {
		hi++
	}
	return lo, hi
}

func maskWords(rs []rune, words []string) []rune {
	out := append([]rune(nil), rs...)
	for _, w := range words {
		ws := []rune(w)
		for i := 0; i+len(ws) <= len(out); i++ {
			if hasPrefixAt(out, i, ws) {
				for k := range ws {
					out[i+k] = maskRune
				}
			}
		}
	}
	return out
}

// lastWithin 在 prefix 中找离末尾不超过 gap 个字的否定词，返回起点和词长，没有返回 -1。
func lastWithin(prefix []rune, list []negator) (at, length int) {
	at = -1
	for _, n := range list {
		w := []rune(n.word)
		for i := len(prefix) - len(w); i >= 0 && len(prefix)-i-len(w) <= n.gap; i-- {
			if !hasPrefixAt(prefix, i, w) {
				continue
			}
			if isASCIIWord(w[0]) && i > 0 && isASCIIWord(prefix[i-1]) {
				continue
			}
			if len(w) == 1 && strings.ContainsAny(string(prefix[i+1:]), clauseShift) {
				continue
			}
			if i > at || i == at && len(w) > length {
				at, length = i, len(w)
			}
			break
		}
	}
	return at, length
}

func firstWithin(suffix []rune, list []negator) bool {
	for _, n := range list {
		w := []rune(n.word)
		for i := 0; i+len(w) <= len(suffix) && i <= n.gap; i++ {
			if hasPrefixAt(suffix, i, w) {
				return true
			}
		}
	}
	return false
}

// stanceAt 判断 [at, at+n) 这次命中的状态。只看同一分句；空格在中文标题里也常当分隔，
// 因此否定词与关键词之间若隔着空格（中文语境）就不算。
// 「未」「终止」叠加时按奇偶抵消：「未终止减持」仍是减持。
func stanceAt(text []rune, at, n int) Stance {
	lo, hi := clauseBounds(text, at, at+n)
	prefix := maskWords(text[lo:at], notNegation)
	suffix := text[at+n : hi]
	if at < len(text) && !isASCIIWord(text[at]) {
		for i := len(prefix) - 1; i >= 0; i-- {
			if unicode.IsSpace(prefix[i]) {
				prefix = prefix[i+1:]
				break
			}
		}
		for i, r := range suffix {
			if unicode.IsSpace(r) {
				suffix = suffix[:i]
				break
			}
		}
	}
	deniedAt, _ := lastWithin(prefix, denyBefore)
	reversedAt, _ := lastWithin(prefix, reverseBefore)
	reversed := reversedAt >= 0
	if !reversed && firstWithin(suffix, reverseAfter) {
		reversed = true
	}
	denied := deniedAt >= 0 || firstWithin(suffix, denyAfter)
	switch {
	case denied && reversed:
		// 「不会取消关税」「未终止减持」：否定作用在撤回动作上，事情照旧。
		if reversedAt >= 0 && deniedAt >= 0 && deniedAt < reversedAt || reversedAt < 0 {
			return StanceAffirmed
		}
		return StanceReversed
	case reversed:
		return StanceReversed
	case denied:
		return StanceDenied
	}
	return StanceAffirmed
}

// termHits 是一组词的命中，按状态分开计数。
type termHits struct {
	affirmed, denied, reversed int
	spans                      [][2]int
}

func (h termHits) total() int { return h.affirmed + h.denied + h.reversed }

// negated 是被否认或被撤回的次数。
func (h termHits) negated() int { return h.denied + h.reversed }

// scanTerms 统计一组词。同一位置只算最长的词，「重大资产重组」不会再算一次「重组」。
func scanTerms(text []rune, words []string) termHits {
	type span struct{ at, n int }
	var all []span
	for _, w := range words {
		n := len([]rune(strings.TrimSpace(w)))
		for _, at := range findTerm(text, w) {
			all = append(all, span{at, n})
		}
	}
	var h termHits
	for i, s := range all {
		covered := false
		for j, o := range all {
			if i != j && o.at <= s.at && s.at+s.n <= o.at+o.n && (o.n > s.n || j < i) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		h.spans = append(h.spans, [2]int{s.at, s.at + s.n})
		switch stanceAt(text, s.at, s.n) {
		case StanceDenied:
			h.denied++
		case StanceReversed:
			h.reversed++
		default:
			h.affirmed++
		}
	}
	return h
}

// signedHits 是「成立的次数减去被否定的次数」，给方向判断用。
func signedHits(text []rune, words []string) int {
	h := scanTerms(text, words)
	return h.affirmed - h.negated()
}

func blankSpans(text []rune, spans [][2]int) []rune {
	out := append([]rune(nil), text...)
	for _, s := range spans {
		for i := s[0]; i < s[1] && i < len(out); i++ {
			out[i] = maskRune
		}
	}
	return out
}
