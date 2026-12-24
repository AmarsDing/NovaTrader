package biz

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

// claims.go —— 读数归属与方向核对，以及投顾红线。
//
// 数字有出处不代表用对了地方：把 MA20 的 21.95 写成「RSI6 仅 21.95，严重超卖」，
// 或把净流入 0.83 亿写成「净流出 0.83 亿」，数值核对都会放行，结论却完全相反。
// 这里只查「指标名紧跟读数」这种明确的写法，读不准的句式不判。

type metricSpec struct {
	alias string // 正则片段
	ids   []string
}

// 长名在前，避免「量比」先吃掉「竞价量比」。没有列出的指标不查。
var metrics = []metricSpec{
	{`竞价量比`, []string{"F:auction_vol_ratio"}},
	{`竞价涨幅`, []string{"F:auction_pct"}},
	{`竞价换手率?`, []string{"F:auction_turnover"}},
	{`竞价成交额`, []string{"F:auction_amount"}},
	{`两市成交额`, []string{"F:review.capital.amount"}},
	{`今日成交额`, []string{"F:m06_amount", "F:amount"}},
	{`成交额`, []string{"F:amount", "F:m06_amount", "F:review.capital.amount"}},
	{`流通市值`, []string{"F:circ_mv"}},
	{`市盈率(?:TTM)?|PE(?:\(TTM\)|TTM)?`, []string{"F:pe_ttm"}},
	{`换手率?`, []string{"F:turnover"}},
	{`量比`, []string{"F:vol_ratio"}},
	{`振幅`, []string{"F:amplitude"}},
	{`RSI6`, []string{"F:rsi6"}}, {`RSI12`, []string{"F:rsi12"}}, {`RSI24`, []string{"F:rsi24"}},
	{`MA5|5日均线|五日均线`, []string{"F:ma5"}}, {`MA10|10日均线|十日均线`, []string{"F:ma10"}},
	{`MA20|20日均线`, []string{"F:ma20"}}, {`MA60|60日均线`, []string{"F:ma60"}},
	{`EMA12`, []string{"F:ema12"}}, {`EMA26`, []string{"F:ema26"}},
	{`ATR14|ATR`, []string{"F:atr14"}},
	{`布林上轨`, []string{"F:boll_up"}}, {`布林中轨`, []string{"F:boll_mid"}}, {`布林下轨`, []string{"F:boll_low"}},
	{`昨收价?|昨日收盘价?|前收盘?价?`, []string{"F:prev_close", "F:m06_prev_close"}},
	{`现价|当前价格?|最新价|现报|最新收盘价|收盘价|股价`, []string{"F:close", "F:m06_last"}},
	{`今开|开盘价`, []string{"F:m06_open"}},
	{`封板率`, []string{"F:review.emotion.seal_rate"}},
	{`板块热度`, []string{"F:sector.heat"}},
}

// linkWords 是指标名和读数之间允许出现的词。「在 70 以上」是阈值描述，不在此列。
const linkWords = `(?:\s|当前|目前|最新|仅有?|只有|高达|已达|达到|达|约为|约|录得|读数|为|报|是|=|:|：)*`

type compiledMetric struct {
	re  *regexp.Regexp
	ids []string
}

var compiledMetrics = func() []compiledMetric {
	out := make([]compiledMetric, 0, len(metrics))
	for _, m := range metrics {
		out = append(out, compiledMetric{regexp.MustCompile(`(` + m.alias + `)` + linkWords + `(\d)`), m.ids})
	}
	return out
}()

var thresholdTail = regexp.MustCompile(`^\s*元?\s*(以上|以下|之上|之下|上方|下方|附近|关口|一线|左右)`)

// directional 是带方向词的读数：方向要和事实的正负号一致，写出的数字要和事实相等。
type directional struct {
	re   *regexp.Regexp
	ids  []string
	name string
}

const (
	upWord  = `大涨|上涨|收涨|涨幅|涨`
	dnWord  = `大跌|下跌|收跌|跌幅|跌`
	inWord  = `净流入|净买入`
	outWord = `净流出|净卖出`
)

var directionals = []directional{
	{regexp.MustCompile(`(?:五日|5\s*日)(?:累计|合计)?主力(?:资金)?(?:累计|合计)?(` + inWord + `|` + outWord + `)` + linkWords + `(\d)?`), []string{"F:main_net_5d"}, "5日主力净流入"},
	{regexp.MustCompile(`主力(?:资金)?(?:今日|当日)?(` + inWord + `|` + outWord + `)` + linkWords + `(\d)?`), []string{"F:main_net"}, "主力净流入"},
	{regexp.MustCompile(`(?:今日|当日|股价|该股|个股)(?:股价)?(` + upWord + `|` + dnWord + `)` + linkWords + `(\d)`), []string{"F:pct_chg"}, "涨跌幅"},
	{regexp.MustCompile(`黄金(?:价格)?(` + upWord + `|` + dnWord + `)` + linkWords + `(\d)`), []string{"F:external.gold_chg"}, "黄金涨跌幅"},
	{regexp.MustCompile(`板块(?:平均|整体)?(` + upWord + `|` + dnWord + `)` + linkWords + `(\d)`), []string{"F:sector.pct_chg"}, "板块平均涨幅"},
}

type claimProblem struct {
	start int // 数字在正文里的起点；只有方向矛盾、没写数字时为 -1
	msg   string
}

func claimProblems(facts map[string]Fact, text string) []claimProblem {
	if len(facts) == 0 {
		return nil
	}
	toks := map[int]numTok{}
	for _, t := range scanNumbers(text) {
		toks[t.start] = t
	}
	var out []claimProblem
	claimed := map[int]bool{}
	add := func(at int, format string, args ...any) {
		out = append(out, claimProblem{at, fmt.Sprintf(format, args...)})
	}

	for _, d := range directionals {
		f, ok := firstFact(facts, d.ids)
		if !ok {
			continue
		}
		for _, m := range d.re.FindAllStringSubmatchIndex(text, -1) {
			if d.name == "主力净流入" && prefixDays.MatchString(text[:m[0]]) {
				continue // 「近 5 日主力……」不是当日读数
			}
			word := text[m[2]:m[3]]
			down := strings.Contains(word, "跌") || strings.Contains(word, "流出") || strings.Contains(word, "卖出")
			at := m[4]
			if at >= 0 {
				if claimed[at] {
					continue
				}
				claimed[at] = true
			}
			if (down && f.Value > 0) || (!down && f.Value < 0) {
				add(at, "「%s」与事实 %s=%s%s 方向相反", clip18(text[m[0]:m[1]]), f.Label, formatValue(f.Value), unitSuffix(f.Unit))
				continue
			}
			if t, ok := toks[at]; ok && at >= 0 && !t.readsAs(f) {
				add(at, "「%s%s」与事实 %s=%s%s 不符", clip18(text[m[0]:at]), text[t.start:t.end], f.Label, formatValue(f.Value), unitSuffix(f.Unit))
			}
		}
	}

	for _, m := range compiledMetrics {
		for _, loc := range m.re.FindAllStringSubmatchIndex(text, -1) {
			at := loc[len(loc)-2]
			t, ok := toks[at]
			if !ok || claimed[at] {
				continue
			}
			claimed[at] = true
			if thresholdTail.MatchString(text[t.end:]) {
				continue
			}
			var seen *Fact
			match := false
			for _, id := range m.ids {
				f, ok := facts[id]
				if !ok || f.Text != "" {
					continue
				}
				if seen == nil {
					c := f
					seen = &c
				}
				match = match || t.readsAs(f)
			}
			if seen != nil && !match {
				add(at, "「%s%s」与事实 %s=%s%s 不符", text[loc[2]:loc[3]], text[t.start:t.end], seen.Label, formatValue(seen.Value), unitSuffix(seen.Unit))
			}
		}
	}
	return out
}

var prefixDays = regexp.MustCompile(`(\d+|[三五十])\s*(个交易)?日(内|来)?$`)

func firstFact(facts map[string]Fact, ids []string) (Fact, bool) {
	for _, id := range ids {
		if f, ok := facts[id]; ok && f.Text == "" {
			return f, true
		}
	}
	return Fact{}, false
}

// readsAs 判断写出的读数是不是事实 f 的值（符号由方向词另查）。
func (t numTok) readsAs(f Fact) bool {
	u, c := factUnit(f.Unit)
	e := numEntry{numTok: numTok{v: math.Abs(f.Value), scale: unitScaleOf(f.Unit), unit: u, count: c}, fact: true}
	return t.sameAs(e) || (t.unit != unitPct && matches(t.v, t.decimals, math.Abs(f.Value)))
}

func clip18(s string) string {
	if utf8.RuneCountInString(s) <= excerptRunes {
		return s
	}
	return clipRunes(s, excerptRunes) + "…"
}

// ---------------------------------------------------------------------------
// 投顾红线：模型只做评分和解释。面向公众时，具体买卖价位、买卖指令、收益承诺
// 属于证券投资咨询业务或违规宣传，不能由模型写出来。
// ---------------------------------------------------------------------------

var (
	priceAdvice = regexp.MustCompile(`(目标价位?|目标位|建议(?:买入|卖出)价?|(?:买入|建仓|入场|卖出|止损|止盈)(?:价位?|点位?|位))[^，。；、\d]{0,6}(\d+(?:\.\d+)?)`)
	orderAdvice = regexp.MustCompile(`(建议|推荐|应当?|可以?|务必|立即|马上|果断)(?:投资者|您|你)?(?:立即|马上|果断|逢低|逢高|分批|重仓|轻仓|积极|继续)*(买入|卖出|加仓|减仓|清仓|建仓|抄底|满仓|追涨)|(?:重仓|满仓|全仓)(?:买入|介入|参与)|梭哈`)
	promiseText = regexp.MustCompile(`必涨|必将上涨|稳赚|包赚|保本|零风险|无风险套利|保证(?:收益|盈利|赚钱)|(?:一定|肯定)(?:会)?(?:上?涨|赚)|稳(?:赢|操胜券)`)
	negated     = regexp.MustCompile(`(不|勿|别|非|没有?|无法|避免|禁止|不要|不得|不能|并非)[^，。；]{0,4}$`)
)

func adviceProblems(text, userText string) []string {
	var out []string
	for _, m := range priceAdvice.FindAllStringSubmatch(text, -1) {
		if userText != "" && strings.Contains(userText, m[2]) {
			continue // 用户自己给的价位，回答里可以复述
		}
		out = append(out, fmt.Sprintf("「%s」给出了买卖价位，只能评分和解释", m[0]))
	}
	for _, re := range []*regexp.Regexp{orderAdvice, promiseText} {
		for _, loc := range re.FindAllStringIndex(text, -1) {
			if negated.MatchString(text[:loc[0]]) {
				continue
			}
			out = append(out, fmt.Sprintf("「%s」属于买卖指令或收益承诺，不能出现在研判里", text[loc[0]:loc[1]]))
		}
	}
	return out
}

const adviceRedacted = "（涉及买卖指令或收益承诺，已略）"

var clause = regexp.MustCompile(`[^。；！？\n]*[。；！？\n]?`)

// redactAdvice 把越线的整句换成占位，用于晨报和复盘这类不因一句话整篇作废的正文。
func redactAdvice(text, userText string) (string, []EvidenceItem) {
	if len(adviceProblems(text, userText)) == 0 {
		return text, nil
	}
	var b strings.Builder
	var items []EvidenceItem
	for _, c := range clause.FindAllString(text, -1) {
		bad := adviceProblems(c, userText)
		if len(bad) == 0 {
			b.WriteString(c)
			continue
		}
		b.WriteString(adviceRedacted)
		items = append(items, EvidenceItem{Span: clip18(strings.TrimSpace(c)), Verdict: "omitted", Match: strings.Join(bad, "；")})
	}
	return b.String(), items
}
