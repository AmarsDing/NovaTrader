package biz

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"server/pkg/tradecal"
)

// numbers.go —— 正文数字的出处核对。
//
// 只比数值不比单位和归属时，编造的数字也很容易「撞上」：事实包约 40 条因子，算上 ×100、÷1万
// 之类的换算和两两四则运算会得到五千多个候选值，随机写一个 0.1%～20% 的百分比有 97% 能通过。
// 所以这里按三条规则收紧：
//  1. 单位要相容：「%」只认百分比事实（或可折成百分比的系数），「元」不认百分比，万/亿 按真实量纲比；
//  2. 只按写出的小数位取整或截断来比，不给 0.5% 的相对误差（大额约数除外）；
//  3. 情报里的数字只有在引用了那条情报时才算有出处。
// 数字挂在哪个指标、方向对不对，由 claims.go 核对。

var numberToken = regexp.MustCompile(`\d+(?:,\d{3})*(?:\.\d+)?(?:%|万亿|亿|万)?`)

// numberTail 取数字后面的记账单位和量词。模型常在数字和单位间加空格，「7400 亿」不能当成无单位的 7400。
var numberTail = regexp.MustCompile(`^\s*(万亿|亿|万)?\s*(元|家|只|板|日|天|倍|股|手|年|月|时|点|分|个月|个|条)?`)

const relTolerance = 0.005

type numUnit uint8

const (
	unitPlain numUnit = iota
	unitPct
	unitYuan  // 元，含万元、亿元
	unitCount // 家、只、日……，具体量词在 count 里
	unitDate  // 年月日时分，只和日期比
)

// numTok 是正文或资料里的一个数字。v 是写出来的数，scale 是记账单位（万/亿），true 值 = v×scale。
type numTok struct {
	start, end int
	v          float64
	scale      float64
	decimals   int
	unit       numUnit
	count      string
}

func (t numTok) real() float64 { return t.v * t.scale }

// numEntry 是一个有出处的数字。ref 是情报编号；事实、标签和上文结论的 ref 为空，不要求单独引用。
type numEntry struct {
	numTok
	src  string
	ref  string
	fact bool
}

type numberSet struct {
	entries []numEntry
	facts   map[string]Fact
	closure []closureEntry
	cited   map[string]bool // nil 表示不限制引用
	user    string          // 用户自己写的问题：里面出现过的价位允许在回答里复述
}

// unitScaleOf 中文记账单位 → 真实量纲换算（万*→1e4、亿*→1e8、万亿→1e12）；不带单位返 1。
// 按前缀归并，覆盖在用的复合单位（亿元、万股、亿股等）。
func unitScaleOf(u string) float64 {
	switch {
	case strings.HasPrefix(u, "万亿"):
		return 1e12
	case strings.HasPrefix(u, "亿"):
		return 1e8
	case strings.HasPrefix(u, "万"):
		return 1e4
	default:
		return 1
	}
}

// factUnit 把 Fact.Unit 归到数字单位。
func factUnit(u string) (numUnit, string) {
	base := strings.TrimLeft(strings.TrimSpace(u), "万亿")
	switch {
	case u == "%":
		return unitPct, ""
	case base == "元":
		return unitYuan, ""
	case base == "" && u != "": // 只写「亿」「万」的事实是金额口径
		return unitYuan, ""
	case base == "":
		return unitPlain, ""
	case base == "只": // 「涨停 60 家」「涨停 60 只」是一回事
		return unitCount, "家"
	case base == "天" || base == "交易日":
		return unitCount, "日"
	default:
		return unitCount, base
	}
}

func newNumberSet(facts []Fact, texts ...string) numberSet {
	s := numberSet{facts: make(map[string]Fact, len(facts))}
	var base []operand
	for _, f := range facts {
		s.facts[f.ID] = f
		s.addText(f.Label, "")
		if f.Text != "" {
			s.addText(f.Text, "")
			continue
		}
		u, c := factUnit(f.Unit)
		s.entries = append(s.entries, numEntry{
			numTok: numTok{v: math.Abs(f.Value), scale: unitScaleOf(f.Unit), unit: u, count: c},
			src:    f.Label, fact: true,
		})
		base = append(base, operand{v: math.Abs(f.Value), label: f.Label})
	}
	for _, t := range texts {
		s.addText(t, "")
	}
	s.closure = buildClosure(base)
	return s
}

// packNumbers 收集事实包里的数字；extra 是同一次输入里的上文（四维结论、对方论点等）。
// 提示词模板不算出处：里面的「0 到 100」「不超过 80 字」会让 80、100 这类数字凭空获得出处。
func packNumbers(p *FactPack, extra ...string) numberSet {
	s := newNumberSet(p.Facts, extra...)
	if !p.AsOf.IsZero() {
		at := p.AsOf.In(tradecal.Shanghai())
		s.addText(at.Format("2006年1月2日 15:04"), "")
	}
	s.addText(p.Name, "")
	for _, n := range p.Intel {
		if n.Quarantined {
			continue
		}
		s.addText(n.Title, n.ID)
		s.addText(clipRunes(n.Body, intelBodyRunes), n.ID)
	}
	return s
}

// asked 记下用户的问题，问题里的数字可以在回答里复述。
func (s numberSet) asked(question string) numberSet {
	s.entries = append([]numEntry(nil), s.entries...)
	s.addText(question, "")
	s.user = question
	return s
}

// citing 限定本段引用了哪些证据：只出现在未引用情报里的数字按无出处处理。
func (s numberSet) citing(evidence ...string) numberSet {
	s.cited = make(map[string]bool, len(evidence))
	for _, id := range evidence {
		s.cited[id] = true
	}
	return s
}

func (s *numberSet) addText(t, ref string) {
	for _, tok := range scanNumbers(t) {
		s.entries = append(s.entries, numEntry{numTok: tok, src: excerpt(t, []int{tok.start, tok.end}), ref: ref})
	}
}

// excerpt 截取 token 前后的文本片段（前后各 excerptRunes 个字符），作为文本数字的出处。
const excerptRunes = 18

func excerpt(text string, loc []int) string {
	runes := []rune(text)
	start := utf8.RuneCountInString(text[:loc[0]])
	end := start + utf8.RuneCountInString(text[loc[0]:loc[1]])
	from := max(0, start-excerptRunes)
	to := min(len(runes), end+excerptRunes)
	snip := string(runes[from:to])
	if from > 0 {
		snip = "…" + snip
	}
	if to < len(runes) {
		snip += "…"
	}
	return strings.TrimSpace(snip)
}

var indexNamePrefix = []string{"沪深", "上证", "中证", "国证", "科创", "创业板", "深证"}

// scanNumbers 取出文本里的数字。指标名（MA5、RSI6）、证据编号、T+1、5G、沪深300、1进2 里的数字是名字，跳过。
func scanNumbers(text string) []numTok {
	var out []numTok
	iso := isoDate.FindAllStringSubmatchIndex(text, -1)
	for _, loc := range numberToken.FindAllStringIndex(text, -1) {
		before, after := text[:loc[0]], text[loc[1]:]
		if isNameDigit(before, after) {
			continue
		}
		tok, ok := parseToken(text[loc[0]:loc[1]])
		if !ok {
			continue
		}
		tok.start, tok.end = loc[0], loc[1]
		if part := isoPart(iso, loc[0]); part != "" {
			tok.unit, tok.count = unitDate, part
			out = append(out, tok)
			continue
		}
		if clockAfter.MatchString(after) || clockBefore.MatchString(before) {
			tok.unit, tok.count = unitDate, "时刻"
			out = append(out, tok)
			continue
		}
		if tok.unit != unitPct {
			m := numberTail.FindStringSubmatch(after)
			if m[1] != "" && tok.scale == 1 {
				tok.scale = unitScaleOf(m[1])
			}
			switch m[2] {
			case "":
				if tok.scale > 1 {
					tok.unit = unitYuan
				}
			case "元":
				tok.unit = unitYuan
			case "年", "月", "时":
				tok.unit, tok.count = unitDate, m[2]
			case "分":
				// 「9点30分」是时刻，「75 分」是评分。
				if t := strings.TrimSpace(before); strings.HasSuffix(t, "点") || strings.HasSuffix(t, "时") {
					tok.unit, tok.count = unitDate, "分"
				}
			case "点":
				// 「88 个点」「3300 点」是点位，只有「15点30分」是时刻。
				if tok.v <= 24 && tok.decimals == 0 && regexpClock.MatchString(after) {
					tok.unit, tok.count = unitDate, "点"
				}
			case "日":
				tok.unit, tok.count = unitCount, "日"
				if strings.HasSuffix(strings.TrimSpace(before), "月") {
					tok.unit, tok.count = unitDate, "日"
				}
			case "天":
				tok.unit, tok.count = unitCount, "日"
			case "个", "条":
				// 「3 个交易日」「2 条理由」：量词太泛，按无单位处理。
			case "只":
				tok.unit, tok.count = unitCount, "家"
			default:
				tok.unit, tok.count = unitCount, m[2]
			}
		}
		out = append(out, tok)
	}
	return out
}

var (
	isoDate     = regexp.MustCompile(`(\d{4})[-/](\d{1,2})[-/](\d{1,2})`)
	clockAfter  = regexp.MustCompile(`^[:：]\d{2}`)
	clockBefore = regexp.MustCompile(`\d[:：]$`)
)

func isoPart(iso [][]int, at int) string {
	for _, m := range iso {
		for i, part := range []string{"年", "月", "日"} {
			if m[2+2*i] == at {
				return part
			}
		}
	}
	return ""
}

var regexpClock = regexp.MustCompile(`^\s*点\s*(\d|半|整|前|后)`)

func isNameDigit(before, after string) bool {
	if r, _ := utf8.DecodeLastRuneInString(before); r != utf8.RuneError {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || r == '_') {
			return true
		}
		if r == '+' && strings.HasSuffix(before, "T+") {
			return true
		}
		if r == '进' {
			if q, _ := utf8.DecodeLastRuneInString(strings.TrimSuffix(before, "进")); unicode.IsDigit(q) {
				return true
			}
		}
	}
	if r, n := utf8.DecodeRuneInString(after); r != utf8.RuneError {
		if r < unicode.MaxASCII && unicode.IsLetter(r) {
			return true
		}
		if r == '进' {
			if q, _ := utf8.DecodeRuneInString(after[n:]); unicode.IsDigit(q) {
				return true
			}
		}
	}
	for _, p := range indexNamePrefix {
		if strings.HasSuffix(before, p) {
			return true
		}
	}
	return false
}

func parseToken(raw string) (numTok, bool) {
	t := numTok{scale: 1}
	tok := raw
	if strings.HasSuffix(tok, "%") {
		t.unit, tok = unitPct, strings.TrimSuffix(tok, "%")
	} else {
		for _, u := range []string{"万亿", "亿", "万"} {
			if strings.HasSuffix(tok, u) {
				t.scale, tok = unitScaleOf(u), strings.TrimSuffix(tok, u)
				break
			}
		}
	}
	tok = strings.ReplaceAll(tok, ",", "")
	if i := strings.IndexByte(tok, '.'); i >= 0 {
		t.decimals = len(tok) - i - 1
	}
	v, err := strconv.ParseFloat(tok, 64)
	if err != nil {
		return numTok{}, false
	}
	t.v = v
	return t, true
}

// matches 判断写出的 x（decimals 位小数）是不是 v 四舍五入或截断的结果。
// 只有四位以上的大数允许 0.5% 的约数（「约 7400 亿」对 7412.3 亿）；
// 价格、涨跌幅给相对误差会让 23.41 元写成 23.30 也算对。
func matches(x float64, decimals int, v float64) bool {
	v = math.Abs(v)
	if math.Abs(round(v, decimals)-x) < 1e-9 {
		return true
	}
	if m := math.Pow(10, float64(decimals)); decimals > 0 && math.Abs(math.Floor(v*m+1e-9)/m-x) < 1e-9 {
		return true
	}
	return math.Abs(x) >= 1000 && math.Abs(x-v) <= relTolerance*v
}

// sameAs 判断正文数字 t 能否由出处 e 得到。
func (t numTok) sameAs(e numEntry) bool {
	if (t.unit == unitDate) != (e.unit == unitDate) {
		// 「2025 年」可以引「2025」，反过来不行：日期不能给普通数字作证。
		return t.unit == unitDate && e.unit == unitPlain && !e.fact && t.v == e.v
	}
	switch t.unit {
	case unitDate:
		return t.count == e.count && t.v == e.v
	case unitPct:
		if e.unit == unitPct {
			return matches(t.v, t.decimals, e.v)
		}
		// 系数写成百分比：0.618 → 61.8%。只对无单位的小系数成立，均线价位不能当百分比。
		return e.fact && e.unit == unitPlain && e.scale == 1 && e.v <= 2 && matches(t.v, t.decimals, e.v*100)
	case unitYuan:
		return e.unit != unitPct && e.unit != unitCount && matches(t.v, t.decimals, e.real()/t.scale)
	case unitCount:
		if t.scale == 1 && e.unit == unitCount && e.count != t.count {
			return false
		}
		if t.count != "倍" && e.fact && e.unit == unitPlain && e.v != math.Trunc(e.v) {
			return false // RSI 71.36 不能给「71 家」作证
		}
		return e.unit != unitPct && e.unit != unitYuan && matches(t.v, t.decimals, e.real()/t.scale)
	default:
		return matches(t.v, t.decimals, e.v) || (e.unit != unitPct && matches(t.v, t.decimals, e.real()))
	}
}

// ordinal：「3 点理由」「2 个信号」这类十以内的无单位整数是叙述用语，不是行情读数，不要求出处。
func (t numTok) ordinal() bool {
	return t.unit == unitPlain && t.scale == 1 && t.decimals == 0 && t.v <= 10
}

func (s numberSet) source(t numTok) (string, bool) {
	for _, e := range s.entries {
		if e.ref != "" && s.cited != nil && !s.cited[e.ref] {
			continue
		}
		if t.sameAs(e) {
			return e.src, true
		}
	}
	return "", false
}

// problems 列出正文里不合格的地方：数字没有出处、读数挂错指标或方向、越过投顾红线的表述。
func (s numberSet) problems(text string) []string {
	var out []string
	claims := claimProblems(s.facts, text)
	bad := map[int]bool{}
	for _, c := range claims {
		bad[c.start] = true
		out = append(out, c.msg)
	}
	var missing []string
	for _, t := range scanNumbers(text) {
		if bad[t.start] || t.ordinal() {
			continue
		}
		if _, ok := s.source(t); !ok {
			missing = append(missing, text[t.start:t.end])
		}
	}
	if len(missing) > 0 {
		out = append(out, fmt.Sprintf("正文中的数字 %s 在事实包里找不到（情报里的数字要引用那条情报）", strings.Join(missing, "、")))
	}
	return append(out, adviceProblems(text, s.user)...)
}

// check 核对一段或多段正文，返回全部不合格项，供模型按原因重写。
func (s numberSet) check(texts ...string) error {
	var bad []string
	for _, t := range texts {
		bad = append(bad, s.problems(t)...)
	}
	if len(bad) > 0 {
		return fmt.Errorf("%s", strings.Join(bad, "；"))
	}
	return nil
}
