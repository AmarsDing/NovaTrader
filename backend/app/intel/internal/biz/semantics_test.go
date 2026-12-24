package biz

import (
	"math"
	"strings"
	"testing"
	"time"

	"server/pkg/tradecal"
)

func TestRuleScoreHandlesNegationAndReversal(t *testing.T) {
	cases := []struct {
		title, event string
		lo, hi       float64
	}{
		// 被撤回、被否认的风险不是利空
		{"关于公司股票撤销退市风险警示暨停复牌的公告", EventRiskRelief, 0.5, 1},
		{"关于公司股票申请撤销退市风险警示的提示性公告", EventRiskRelief, 0.2, 0.4},
		{"XX股份：不存在被立案调查的情形", EventRiskRelief, 0, 0.2},
		{"XX股份澄清：未收到立案告知书，不存在退市风险", EventRiskRelief, 0, 0.2},
		{"关于控股股东提前终止减持计划的公告", EventRiskRelief, 0.2, 0.5},
		{"关于股东承诺不减持公司股份的公告", EventRiskRelief, 0.2, 0.5},
		// 落空的好事是利空
		{"XX股份：未中标该项目", EventContract, -0.5, -0.2},
		{"关于终止重大资产重组的公告", EventRestructuring, -0.6, -0.3},
		// 反着说的科目
		{"XX股份上半年亏损收窄 成本下降", EventOther, 0.3, 0.6},
		{"XX股份应收账款增长 毛利承压", EventOther, -0.5, -0.1},
		{"净利润同比下降60%", EventEarnings, -0.6, -0.2},
		// 看着像否定、其实不是
		{"XX股份因业绩不达标被立案调查", EventPenalty, -1, -0.6},
		{"因未及时披露业绩预告 公司收到警示函", EventPenalty, -1, -0.6},
		{"某公司股东拟减持不超过2%股份", EventHoldingDecrease, -1, -0.4},
		{"公司股东未终止减持计划", EventHoldingDecrease, -1, -0.4},
		{"关于公司股票可能被终止上市的风险提示公告", EventDelistingRisk, -1, -0.8},
		{"公司被立案调查，不存在退市风险", EventPenalty, -1, -0.6},
		{"2025年年度股东大会决议公告", EventOther, 0, 0},
		{"央行开展1000亿元逆回购操作", EventPolicy, -0.01, 0.01},
	}
	for _, c := range cases {
		s := RuleScore(&Item{Kind: KindNews, Title: c.title})
		if s.EventType != c.event || s.Sentiment < c.lo || s.Sentiment > c.hi {
			t.Errorf("%s: event=%s sentiment=%.2f, want %s in [%.2f, %.2f] (%s)", c.title, s.EventType, s.Sentiment, c.event, c.lo, c.hi, s.Reason)
		}
	}
}

func TestFindTermWordBoundary(t *testing.T) {
	cases := []struct {
		text, term string
		want       int
	}{
		{"Enterprise software increasing demand at Bank", "easing", 0},
		{"Enterprise software increasing demand at Bank", "ban", 0},
		{"US to impose new tariffs", "tariff", 1},
		{"sovereign ETFs bought", "ETF", 1},
		{"de-escalation talks", "escalat", 0},
		{"新建10万m2厂房", "M2", 0},
		{"M2同比增长8%", "M2", 1},
		{"M1与M2剪刀差收窄", "M2", 1},
		{"无锡银行半年报", "锡", 0},
		{"沪锡主力合约大涨", "锡", 1},
		{"虚拟现实项目", "拟", 0},
	}
	for _, c := range cases {
		if got := len(findTerm(maskFalseFriends(c.text), c.term)); got != c.want {
			t.Errorf("findTerm(%q, %q) = %d, want %d", c.text, c.term, got, c.want)
		}
	}
}

func TestTaxonomySeedsAndPolarity(t *testing.T) {
	cases := []struct {
		title, tax string
		seeds      string // 节点 键:方向，空为不传导
	}{
		{"无锡银行2026年半年度净息差企稳", TaxonomyUnclassified, ""},
		{"国庆黄金周旅游消费火热", TaxonomyUnclassified, ""},
		{"饮料行业从红海竞争走向差异化", TaxonomyUnclassified, ""},
		{"XX公司：新建10万m2厂房投产", TaxonomyUnclassified, ""},
		{"公司收到证监会立案告知书", "CORP_COMPLIANCE_RISK", ""},
		{"证监会发布减持新规征求意见稿", "POLICY_MARKET_REFORM", ""},
		{"某光伏组件企业拟回购股份", "CORP_CAPITAL_ACTION", ""},
		{"民营药企XX重大资产重组预案", "CORP_MA_RESTRUCTURE", ""},
		{"印巴边境冲突升级", "GEO_MILITARY_CONFLICT", ""},
		{"钴价大涨 刚果金暂停出口", "COMMODITY_INDUSTRIAL_METAL", ""},
		{"国际油价持续下跌 布伦特原油跌破60美元", "COMMODITY_ENERGY_OIL_GAS", "cmdty:crude_oil:-1"},
		{"国际油价大涨 OPEC宣布减产", "COMMODITY_ENERGY_OIL_GAS", "cmdty:crude_oil:+1"},
		{"碳酸锂价格持续走低", "COMMODITY_INDUSTRIAL_METAL", "cmdty:lithium_carbonate:-1"},
		{"以色列拒绝停火协议 继续空袭", "GEO_MILITARY_CONFLICT", "geo:middle_east_conflict:+1"},
		{"俄乌停火谈判破裂", "GEO_MILITARY_CONFLICT", "geo:russia_ukraine:+1"},
		{"美国取消对华关税豁免", "GEO_TARIFF_SANCTION", "geo:us_cn_tariff:+1"},
		{"美国取消对华关税", "GEO_TARIFF_SANCTION", "geo:us_cn_tariff:-1"},
		{"红海停火后航运复航", "GEO_CHOKEPOINT_SHIPPING", "geo:red_sea_suez:-1"},
		{"美联储：暂不降息，通胀仍高", "MACRO_MONETARY_RATE", "macro:us_fed_rate:+1"},
		{"美联储官员：降息预期降温", "MACRO_MONETARY_RATE", "macro:us_fed_rate:+1"},
		{"央行：不会降准降息", "MACRO_MONETARY_RATE", "macro:cn_lpr:+1 macro:cn_rrr:+1"},
		{"央行宣布降准0.5个百分点", "MACRO_MONETARY_RATE", "macro:cn_rrr:-1"},
		{"美股暴跌 纳斯达克重挫4%", "MARKET_OVERSEAS_SPILLOVER", "macro:global_vix:+1"},
	}
	for _, c := range cases {
		tax := ClassifyTaxonomy(c.title, "")
		if tax.Code != c.tax {
			t.Errorf("%s: taxonomy = %s, want %s", c.title, tax.Code, c.tax)
		}
		var parts []string
		for _, k := range SelectSeedNodeKeys(c.title, "", tax) {
			sign := map[int8]string{1: ":+1", -1: ":-1", 0: ":0"}[ResolveRootShockPolarity(k, c.title, "", 0)]
			parts = append(parts, k+sign)
		}
		if got := strings.Join(parts, " "); got != c.seeds {
			t.Errorf("%s: seeds = %q, want %q", c.title, got, c.seeds)
		}
	}
	// 看不出方向就是 0，不能默认 +1。
	if p := ResolveRootShockPolarity("cmdty:crude_oil", "国际原油市场周报", "", 0.6); p != 0 {
		t.Errorf("ambiguous commodity news must stay 0, got %d", p)
	}
	if got := DetectActOrThreat("美联储官员：降息预期降温", "", KindNews); got != ActTypeThreat {
		t.Errorf("a fading rate-cut expectation is not a materialized cut, got %s", got)
	}
}

func TestLinkSkipsCommonWordsMediaAndAuthors(t *testing.T) {
	d := BuildDictionary([]StockEntry{
		{Code: "600030.SH", Name: "中信证券"}, {Code: "300024.SZ", Name: "机器人"}, {Code: "000591.SZ", Name: "太阳能"},
		{Code: "601099.SH", Name: "太平洋"}, {Code: "300033.SZ", Name: "同花顺"}, {Code: "300059.SZ", Name: "东方财富"},
		{Code: "000061.SZ", Name: "农产品"}, {Code: "600519.SH", Name: "贵州茅台"}, {Code: "603000.SH", Name: "人民网"},
		{Code: "601988.SH", Name: "中国银行"},
	}, nil)
	cases := []struct {
		title, content string
		kind           string
		codes          []string
		want           string
	}{
		{"中信证券：看好贵州茅台长期价值", "", KindNews, nil, "600519.SH"},
		{"中信证券：2026年净利润预增30%", "", KindNews, nil, "600030.SH"},
		{"人形机器人产业迎来政策利好", "", KindNews, nil, ""},
		{"机器人：中标1.2亿元项目", "", KindAnnouncement, nil, "300024.SZ"},
		{"机器人涨停 封单超3亿", "", KindFlash, nil, "300024.SZ"},
		{"太阳能装机创新高", "", KindNews, nil, ""},
		{"台风生成 太平洋副高加强", "", KindNews, nil, ""},
		{"据同花顺iFinD数据，两市成交破万亿", "", KindFlash, nil, ""},
		{"同花顺股东拟减持1%", "", KindNews, nil, "300033.SZ"},
		{"东方财富网讯，某某公司公告", "", KindNews, nil, ""},
		{"农产品价格指数回升", "", KindNews, nil, ""},
		{"人民网评：加强监管", "", KindNews, nil, ""},
		{"中国银行业协会发布报告", "", KindNews, nil, ""},
		{"中国银行下调存款利率", "", KindNews, nil, "601988.SH"},
		{"机器人行业报告", "机器人（300024）发布新品", KindNews, nil, "300024.SZ"},
		{"太阳能装机创新高", "", KindNews, []string{"000591.SZ"}, "000591.SZ"},
	}
	for _, c := range cases {
		var got []string
		for _, l := range d.LinkItem(&Item{Title: c.title, Content: c.content, Kind: c.kind, Codes: c.codes}, 0.6) {
			got = append(got, l.Target)
		}
		if s := strings.Join(got, ","); s != c.want {
			t.Errorf("%s: links = %q, want %q", c.title, s, c.want)
		}
	}
}

func TestMarketElapsedSkipsClosedDays(t *testing.T) {
	loc := tradecal.Shanghai()
	at := func(m, d, h, mi int) time.Time { return time.Date(2026, time.Month(m), d, h, mi, 0, 0, loc) }
	cases := []struct {
		name     string
		from, to time.Time
		want     float64 // 小时
	}{
		{"周五盘后到周一开盘前", at(12, 18, 22, 0), at(12, 21, 9, 30), 0},
		{"周五收盘到周一 10:30", at(12, 18, 15, 0), at(12, 21, 10, 30), 1},
		{"周五 14:00 到周一 10:00，周末不计", at(12, 18, 14, 0), at(12, 21, 10, 0), 20},
		{"盘中两小时", at(12, 21, 10, 0), at(12, 21, 12, 0), 2},
		{"周六发布，周日看", at(12, 19, 12, 0), at(12, 20, 12, 0), 0},
		{"时间倒流", at(12, 21, 12, 0), at(12, 21, 10, 0), 0},
		{"国庆长假前后", at(9, 30, 14, 0), at(10, 8, 9, 0), 19},
	}
	for _, c := range cases {
		if got := MarketElapsed(c.from, c.to).Hours(); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s: %.2f h, want %.2f", c.name, got, c.want)
		}
	}
	// 回看 72 小时：周末不算，周一 10:00 往回数到上周三 10:00。
	if got, want := lookbackStart(at(12, 21, 10, 0), 72*time.Hour), at(12, 16, 10, 0); !got.Equal(want) {
		t.Errorf("lookbackStart = %s, want %s", got, want)
	}
}

func TestPolicyStanceNegationAndOverlap(t *testing.T) {
	d := ComputePolicyDiff("年内不会降准降息。", "年内将降准降息。")
	if *d.HawkishDovishDelta > -2 {
		t.Errorf("removing a negation must be a clear dovish shift, got %v", *d.HawkishDovishDelta)
	}
	if s := scorePolicyStance("不存在加息条件"); s >= 0 {
		t.Errorf("denied hike = %v, want dovish", s)
	}
	if s := scorePolicyStance("择机降准降息"); s != -2.5 {
		t.Errorf("overlapping phrases must count once, got %v", s)
	}
	for _, neutral := range []string{"健全宏观审慎政策框架", "The labor force is increasing and leasing activity is decreasing."} {
		if s := scorePolicyStance(neutral); s != 0 {
			t.Errorf("%q = %v, want 0", neutral, s)
		}
	}
}
