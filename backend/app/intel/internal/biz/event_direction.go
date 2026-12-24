package biz

import (
	"fmt"
	"math"
	"strings"
	"time"

	"server/pkg/tradecal"
)

// TaxonomyUnclassified 是没有命中任何类别关键词的情报。旧实现把它们塞进「情绪连板题材」，
// 股东大会决议这类例行公告因此带上了题材的机制和传导图。
const TaxonomyUnclassified = "UNCLASSIFIED"

var unclassifiedDef = TaxonomyDef{
	Code:                 TaxonomyUnclassified,
	Category:             "MARKET",
	Name:                 "未分类消息",
	DefaultHorizon:       HorizonPulse,
	DefaultHalfLifeHours: 12,
	DefaultScope:         ScopeStock,
	DefaultMechanisms:    []string{ChannelReflexiveTheme},
}

// 立案、处罚、退市这类硬风险必须先认出来：错过的代价远大于误报。
var hardRiskTerms = []string{
	"被立案", "立案调查", "立案告知", "证监会立案", "立案侦查", "行政处罚", "处罚决定", "退市风险警示", "强制退市", "终止上市", "退市整理",
	"债务违约", "债券违约", "账户冻结", "被留置", "被采取强制措施", "无法表示意见", "否定意见", "资金占用", "违规担保", "财务造假",
}

// 出现这些词说明标题在讲规则本身，不是某家公司出事。
var rulemakingTerms = []string{"新规", "管理办法", "征求意见", "实施细则", "指导意见", "监管规则", "修订", "制度改革"}

// ClassifyTaxonomy 把文本归到 7 大类 36 小类；一个关键词都没命中时返回「未分类」。
// 顺序：硬风险 → 标题命中数 → 标题同分时公司行为优先于行业描述（「光伏企业拟回购」是回购不是光伏）→ 正文命中数。
func ClassifyTaxonomy(title, content string) TaxonomyDef {
	t := maskFalseFriends(title)
	head := maskFalseFriends(firstRunes(content, contentHead))
	rulemaking := scanTerms(t, rulemakingTerms).total() > 0
	if !rulemaking && scanTerms(t, hardRiskTerms).total() > 0 {
		return taxonomyByCode["CORP_COMPLIANCE_RISK"]
	}
	best, bestTitle, bestBody, bestCorp := -1, 0, 0, false
	for i, d := range taxonomyCatalog {
		th, bh := scanTerms(t, d.Keywords).total(), scanTerms(head, d.Keywords).total()
		if th == 0 && bh == 0 {
			continue
		}
		corp := d.Category == "CORP" && !rulemaking
		better := false
		switch {
		case best < 0 || th != bestTitle:
			better = best < 0 || th > bestTitle
		case th > 0 && corp != bestCorp:
			better = corp
		default:
			better = bh > bestBody
		}
		if better {
			best, bestTitle, bestBody, bestCorp = i, th, bh, corp
		}
	}
	if best < 0 {
		return unclassifiedDef
	}
	return taxonomyCatalog[best]
}

// 境外央行：标题在讲它们时，「降息」不能记到国内利率上。
var foreignBanks = []string{"美联储", "FOMC", "联邦基金", "欧央行", "欧洲央行", "日本央行", "日央行", "英国央行", "英央行", "韩国央行", "Fed", "ECB", "BOJ"}

var cnRateTerms = []string{"降息", "加息", "政策利率", "逆回购利率", "公开市场操作利率", "MLF利率", "LPR"}

// SelectSeedNodeKeys 找文本里点名的图谱节点。标题点到就只用标题的；都没点到就不传导。
// 旧实现没点到时退回该类全部节点：印巴冲突会推高「中东」「俄乌」，钴价会推高铜、铝、锂。
func SelectSeedNodeKeys(title, content string, tax TaxonomyDef) []string {
	if len(tax.DefaultSeedNodes) == 0 {
		return nil
	}
	pick := func(text []rune) []string {
		var out []string
		foreign := scanTerms(text, foreignBanks).total() > 0
		for _, key := range tax.DefaultSeedNodes {
			node, ok := SeedNodeByKey(key)
			if !ok {
				continue
			}
			if key == "macro:global_vix" && scanTerms(text, panicCues).total()+scanTerms(text, reliefCues).total() > 0 {
				out = append(out, key)
				continue
			}
			if key == "macro:cn_lpr" && !foreign && scanTerms(text, cnRateTerms).total() > 0 {
				out = append(out, key)
				continue
			}
			if scanTerms(text, append([]string{node.Name}, node.Aliases...)).total() > 0 {
				out = append(out, key)
			}
		}
		return out
	}
	if keys := pick(maskFalseFriends(title)); len(keys) > 0 {
		return keys
	}
	return pick(maskFalseFriends(firstRunes(content, contentHead)))
}

var (
	geoDeescalationCues = []string{
		"停火", "缓和", "豁免", "下调关税", "降低关税", "取消加征", "解除制裁", "解除封锁", "复航", "通航",
		"和平协议", "降温", "谈判取得进展", "达成协议", "撤军", "停战", "和谈",
		"ceasefire", "de-escalat", "waiver", "lift sanction", "reopen", "truce",
	}
	geoEscalationCues = []string{
		"封锁", "升级", "加征", "制裁", "实体清单", "出口管制", "袭击", "空袭", "导弹",
		"中断", "冲突", "战争", "遇袭", "禁令", "开火", "飙升", "恐慌", "撤侨", "报复", "反制", "入侵", "轰炸", "开战",
		"blockade", "escalat", "impose", "sanction", "strike", "tariff", "ban", "banned",
	}
	rateDownCues = []string{
		"降息", "降准", "下调", "适度宽松", "宽松", "利率下行", "收益率下行", "收益率回落", "美债回落", "美元走弱",
		"人民币升值", "人民币走强", "转鸽", "鸽派",
		"rate cut", "cut rates", "lower the target", "easing", "dovish", "accommodative",
	}
	rateUpCues = []string{
		"加息", "上调", "收紧", "利率上行", "收益率上行", "收益率飙升", "美债飙升", "美元走强", "人民币贬值", "人民币走弱", "破7",
		"转鹰", "鹰派", "缩表",
		"rate hike", "raise the target", "tighten", "hawkish", "restrictive", "higher for longer",
	}
	positiveShockCues = []string{
		"暴涨", "大涨", "上涨", "走高", "上行", "反弹", "回升", "涨破", "突破", "创新高", "新高", "飙升", "涨价", "提价", "紧缺", "减产", "停产", "暂停出口", "限产",
		"短缺", "加码", "刺激", "超预期", "高于预期", "扩张", "爆发", "获批", "提振", "托底", "反内卷", "自律减产",
	}
	negativeShockCues = []string{
		"暴跌", "大跌", "下跌", "走低", "下行", "回落", "跌破", "创新低", "新低", "重挫", "下挫", "降价", "过剩", "增产", "累库", "取消补贴", "退坡",
		"不及预期", "低于预期", "收缩", "下滑", "疲软",
	}
	panicCues  = []string{"恐慌", "暴跌", "大跌", "重挫", "熔断", "踩踏", "挤兑", "VIX飙升", "危机"}
	reliefCues = []string{"大涨", "反弹", "创新高", "恐慌消退", "情绪修复"}
)

// weigh 返回标题 3 倍、正文 1 倍的带符号命中：被否认、被撤回的命中算反方向。
func weigh(title, head []rune, cues []string) int {
	return 3*signedHits(title, cues) + signedHits(head, cues)
}

// ResolveRootShockPolarity 按节点语义判断冲击方向：+1、-1；看不出来返回 0，由调用方放弃传导。
//   - 地缘、制裁节点：+1 为升级，-1 为缓和；VIX：+1 为恐慌；
//   - 利率、准备金、收益率、美元、USDCNH：+1 为上行收紧，-1 为下行宽松。「不会降准」「降息预期降温」是宽松落空，记 +1；
//   - 商品：+1 为涨价或供给收紧，-1 为跌价。新闻情感不代表价格方向，不拿来兜底；
//   - 政策、题材：没有明确词时才参考情感，且情感要够强。
//
// 旧实现看不出方向时一律给 +1，「油价跌破 60 美元」也按上涨传导。
func ResolveRootShockPolarity(nodeKey, title, content string, sentiment float64) int8 {
	t := maskFalseFriends(title)
	head := maskFalseFriends(firstRunes(content, contentHead))
	switch {
	case nodeKey == "macro:global_vix":
		if s := signOf(weigh(t, head, panicCues) - weigh(t, head, reliefCues)); s != 0 {
			return s
		}
		return signOf(weigh(t, head, geoEscalationCues) - weigh(t, head, geoDeescalationCues))

	case strings.HasPrefix(nodeKey, "geo:"):
		esc := weigh(t, head, geoEscalationCues)
		deesc := weigh(t, head, geoDeescalationCues)
		// 「取消关税」是缓和，「取消关税豁免」是升级；后者已由「豁免」被撤回计入。
		if !strings.Contains(title, "豁免") {
			deesc += 3 * scanTerms(t, []string{"关税"}).reversed
		}
		return signOf(esc - deesc)

	case nodeKey == "macro:cn_lpr" || nodeKey == "macro:cn_rrr" ||
		nodeKey == "macro:us_fed_rate" || nodeKey == "macro:us10y_yield" ||
		nodeKey == "macro:dxy" || nodeKey == "macro:usdcnh":
		return signOf(weigh(t, head, rateUpCues) - weigh(t, head, rateDownCues))

	default:
		if s := signOf(weigh(t, head, positiveShockCues) - weigh(t, head, negativeShockCues)); s != 0 {
			return s
		}
		if strings.HasPrefix(nodeKey, "cmdty:") || strings.HasPrefix(nodeKey, "macro:") {
			return 0
		}
		switch {
		case sentiment >= 0.15:
			return +1
		case sentiment <= -0.15:
			return -1
		}
		return 0
	}
}

func signOf(n int) int8 {
	switch {
	case n > 0:
		return 1
	case n < 0:
		return -1
	}
	return 0
}

// evidenceDirection 判断一条新消息是在印证还是在反驳叙事，与利好利空无关。
// 叙事的命题按类固定：地缘为「冲突升级」，利率为「走向宽松」，商品为「涨价或供给收紧」，
// 其余为「这件事确实发生」。旧实现拿负面情感当反证，战争越打越大，后验反而从 0.27 掉到 0.02。
func evidenceDirection(title, content string, tax TaxonomyDef, seeds []string, sentiment float64) int {
	if tax.Code == TaxonomyUnclassified {
		return 0
	}
	if len(seeds) > 0 && (tax.Category == "GEO" || tax.Category == "MACRO" || tax.Category == "COMMODITY" || tax.Category == "MARKET") {
		p := int(ResolveRootShockPolarity(seeds[0], title, content, sentiment))
		if tax.Code == "MACRO_MONETARY_RATE" {
			return -p
		}
		return p
	}
	if tax.Category == "GEO" {
		return int(ResolveRootShockPolarity("geo:generic", title, content, sentiment))
	}
	words := tax.Keywords
	if tax.Code == "CORP_COMPLIANCE_RISK" {
		words = append(append([]string(nil), words...), hardRiskTerms...)
	}
	h := scanTerms(maskFalseFriends(title), words)
	if h.total() == 0 {
		h = scanTerms(maskFalseFriends(firstRunes(content, contentHead)), words)
	}
	if h.affirmed == 0 && h.negated() > 0 {
		return -1
	}
	return 1
}

// defaultThreadKey 决定哪些事件属于同一条叙事。
// 公司事件按「类别 + 公司」归并，宏观和商品按「类别 + 图谱节点」归并；认不出主体时各自成线，
// 宁可多几条线，也不把互不相干的公司揉成一条（旧键只有类别和月份）。
func defaultThreadKey(tax TaxonomyDef, seeds []string, subjects []string, clusterID int, at time.Time) string {
	scope := ""
	switch {
	case len(seeds) > 0:
		scope = seeds[0]
	case len(subjects) > 0:
		scope = subjects[0]
	case tax.Category == "MACRO" || tax.Category == "POLICY":
		scope = "general"
	default:
		scope = fmt.Sprintf("c%d", clusterID)
	}
	return fmt.Sprintf("thread:%s:%s:%s", strings.ToLower(tax.Code), strings.ToLower(scope), at.In(tradecal.Shanghai()).Format("200601"))
}

// neutralSentiment 以内视为没有方向。
const neutralSentiment = 0.05

// shockIntensity 是不带方向的冲击强度（0..100），只用于图谱传导的底数。
// 这是人工刻度的展示分，不是收益率；收益率口径见 pkg/impact。
func shockIntensity(importance int, sentiment, credibility float64, act bool) float64 {
	boost := 1.0
	if act {
		boost = 1.15
	}
	return round4(clamp(clamp(float64(importance), 1, 5)*16*math.Max(0.35, math.Abs(sentiment))*credibility*boost, 5, 100))
}

// signedMagnitude 是带方向的初始冲击。情感看不出方向时返回 nil，不能给一个正的默认值：
// 旧实现让「年度股东大会决议公告」得到 +19.3 分并标成利好。
func signedMagnitude(importance int, sentiment, credibility float64, act bool) *float64 {
	if math.IsNaN(sentiment) || math.Abs(sentiment) < neutralSentiment {
		return nil
	}
	boost := 1.0
	if act {
		boost = 1.15
	}
	v := round4(clamp(clamp(float64(importance), 1, 5)*16*sentiment*credibility*boost, -100, 100))
	return &v
}
