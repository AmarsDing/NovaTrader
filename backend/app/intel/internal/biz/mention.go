package biz

import (
	"strings"
	"unicode"
)

// 股票简称命中之后的二次确认。简称和普通词、媒体名、券商署名同形时，光看字面会把
// 「机器人产业」「据同花顺数据」「中信证券：看好某某」都关联到个股上，进而影响持仓冲击和告警。

type nameClass int8

const (
	namePlain  nameClass = iota
	nameCommon           // 简称本身是普通词：机器人、太阳能、农产品
	nameMedia            // 简称是媒体或数据商：人民网、同花顺、东方财富
	nameBroker           // 券商、期货、基金：经常以研究机构身份出现
	nameWider            // 常被更长的普通词包住：中国银行业、中国软件产业
)

var commonWordNames = setOf(
	"机器人", "太阳能", "太平洋", "农产品", "指南针", "老百姓", "新希望", "好想你", "步步高", "值得买", "天下秀", "大东方",
	"数据港", "电子城", "天目湖", "国际医学", "国际实业", "创新医疗", "今天国际", "生物股份", "中国电影", "中国出版", "中国高科", "时代出版", "北方国际",
)

var widerNames = setOf("中国银行", "中国软件", "中国卫星", "中国化学", "中国医药", "中国核电", "中国船舶", "中国汽研", "中国海防", "明星电力")

var mediaNames = setOf("人民网", "新华网", "同花顺", "东方财富", "大智慧", "财富趋势", "新华传媒", "读者传媒", "芒果超媒", "三六零", "拉卡拉", "每日互动", "万得")

func setOf(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

func classifyName(name string) nameClass {
	switch {
	case mediaNames[name]:
		return nameMedia
	case name == "中金公司" || strings.HasSuffix(name, "证券") || strings.HasSuffix(name, "期货"):
		return nameBroker
	case widerNames[name]:
		return nameWider
	case commonWordNames[name]:
		return nameCommon
	}
	return namePlain
}

// companyCues 是「在说这家公司自己」的证据。
var companyCues = []string{
	"公告", "股份", "股票", "股价", "股东", "涨停", "跌停", "停牌", "复牌", "业绩", "净利", "营收", "营业收入", "预增", "预减", "预亏", "扭亏", "首亏",
	"中标", "回购", "增持", "减持", "董事", "监事", "高管", "实控人", "控股", "子公司", "收到", "被立案", "立案", "处罚", "警示函", "问询函", "关注函",
	"重组", "定增", "配股", "分红", "派息", "解禁", "签订", "签署", "年报", "季报", "半年报", "市值", "H股", "A股", "主力资金", "龙虎榜", "融资净买入", "公司拟", "拟",
}

// 股价动作单独紧跟简称时也算：「机器人涨停」「同花顺大涨」。
var priceMoves = []string{"涨停", "跌停", "大涨", "大跌", "跌超", "涨超", "涨逾", "跌逾", "盘中", "午后", "触及", "封板", "炸板", "(", "（", "A股", "H股", "股价", "股份", "控股"}

// 以信息来源身份出现：据某某、某某讯、某某认为。
var sourceBefore = []string{"据", "来源", "引自", "转自", "援引", "记者", "登录", "来自"}
var sourceAfter = []string{"讯", "网讯", "网评", "评", "数据", "ifind", "choice", "记者", "研究", "研报", "财经", "app", "社区", "股吧", "统计", "报道", "快讯", "消息", "发文", "刊文", "电", "金融", "客户端"}

// 券商以观点身份出现。
var opinionCues = []string{"看好", "认为", "维持", "研报", "研究所", "首席", "分析师", "指出", "预计", "预测", "表示", "给予", "上调", "下调", "评级", "目标价", "建议", "策略", "观点", "点评", "首次覆盖", "推荐", "配置"}

// 名称后面接这些字，说明是更长的普通词：中国银行业、中国化学品。
var widerWord = []string{"业", "间市场", "保险监督", "保监会", "品", "行业", "产业", "产品", "发射", "导航", "工业"}

// mentionValid 判断 text[pos:] 处的简称是不是真的在说这家上市公司。
// other 表示同一条里还有这只股票的代码或来源标注，那就不必再怀疑。
func mentionValid(text []rune, name string, pos, titleLen int, kind string, other bool) bool {
	class := classifyName(name)
	n := len([]rune(name))
	after := text[min(len(text), pos+n):]
	if class == namePlain || other {
		return true
	}
	if (class == nameWider || class == nameCommon) && hasAnyPrefix(after, widerWord) && !hasAnyPrefix(after, []string{"业绩", "业务"}) {
		return false
	}
	if class == nameWider {
		return true
	}
	lo, hi := clauseBounds(text, pos, min(len(text), pos+n))
	before := strings.TrimSpace(string(text[lo:pos]))
	inTitle := pos < titleLen
	// 「简称：……」是公告标题的标准写法，此时看冒号后面有没有公司自己的事。
	colon := hi == pos+n && hi < len(text) && (text[hi] == '：' || text[hi] == ':')
	tailEnd := len(text)
	if inTitle {
		tailEnd = titleLen
	}
	tail := string(text[min(pos+n, tailEnd):tailEnd])
	near := string(text[pos+n : hi])

	for _, w := range sourceBefore {
		if strings.HasSuffix(before, w) {
			return false
		}
	}
	switch class {
	case nameMedia:
		if hasAnyPrefix(after, sourceAfter) {
			return false
		}
	case nameBroker:
		// 研报的署名机构不是被研究的对象。
		if kind == KindReport && !containsAny(near, []string{"股票", "股价", "公告"}) {
			return false
		}
		scope := near
		if colon {
			scope = tail
		}
		if containsAny(scope, opinionCues) && !containsAny(scope, []string{"公告", "业绩", "净利", "回购", "董事会", "配股"}) {
			return false
		}
		if colon {
			return containsAny(tail, companyCues)
		}
		return true
	}
	if colon {
		return containsAny(tail, companyCues) || kind == KindAnnouncement
	}
	return hasAnyPrefix(after, priceMoves) || kind == KindAnnouncement && inTitle || containsAny(near, []string{"公告", "业绩", "净利", "营收", "股东", "回购", "增持", "减持", "中标", "立案"})
}

func hasAnyPrefix(text []rune, words []string) bool {
	i := 0
	for i < len(text) && unicode.IsSpace(text[i]) {
		i++
	}
	low := strings.ToLower(string(text[i:min(len(text), i+12)]))
	for _, w := range words {
		if strings.HasPrefix(low, strings.ToLower(w)) {
			return true
		}
	}
	return false
}

func containsAny(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}
