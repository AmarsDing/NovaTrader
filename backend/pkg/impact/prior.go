package impact

import "strings"

// TypePrior 是一类事件在没有本地样本时能说的话：为什么影响、影响谁、大概持续多久。
// 里面没有幅度。文献里的数字只写进 Literature 供证据抽屉展示，不进入影响分：
// 它们的窗口多半含公告前，样本期也早，直接当作「公告后能赚多少」会高估。
type TypePrior struct {
	Mechanism  string  // 为什么会影响
	Affects    string  // 影响哪类、哪些
	HalfLife   float64 // 起始半衰期，交易日；工程设定
	Horizon    int     // 看多少个交易日
	HardRisk   bool    // 确认后默认禁买，不需要统计显著
	Literature string  // 已核实的外部证据
	LitGrade   Grade
}

// typePriors 按「最长前缀」匹配类型路径，键为路径用 | 连接。数字和等级来自 research/S4-event-impact.md §3。
var typePriors = map[string]TypePrior{
	"MACRO":                            {Mechanism: "改变折现率、流动性或盈利预期，只有超出预期的部分有用", Affects: "全市场；券商、地产、成长和高负债公司弹性更大", HalfLife: 3, Horizon: 10, LitGrade: GradeD},
	"MACRO|MACRO_MONETARY_RATE":        {Mechanism: "降低折现率并改善流动性；已被预期的部分不再推动价格", Affects: "全市场；券商、地产、成长、高负债", HalfLife: 1.5, Horizon: 5, LitGrade: GradeB, Literature: "2020 年 7 次宽松公告 30 分钟合计 +0.22%，标准误 0.33，不显著（NBER w33485）：不能直接写成利好"},
	"MACRO|MACRO_FISCAL_STIMULUS":      {Mechanism: "增加需求和信用，抬升盈利预期与风险偏好", Affects: "基建、消费、金融；前期超跌板块", HalfLife: 8, Horizon: 20, LitGrade: GradeB, Literature: "上证单日大涨 3% 以上之后 5 日中位 −0.2%~+0.4%，20 日 +0.8%~+2.2%，取决于涨之前的位置（山西证券 2026-11）"},
	"GEO":                              {Mechanism: "避险情绪、供应中断和贸易成本", Affects: "军工、黄金、油气受益；航空、化工、高估值承压", HalfLife: 5, Horizon: 20, LitGrade: GradeC, Literature: "跨国样本：重大地缘风险事件当月约 −0.7 个百分点（IMF 2025-04）；A 股分行业系数未查到"},
	"GEO|GEO_TARIFF_SANCTION":          {Mechanism: "压缩出口现金流；同时带来国产替代需求。威胁与落地的影响不同", Affects: "对美收入占比高的公司及其供应商受损；国产替代环节受益", HalfLife: 10, Horizon: 20, LitGrade: GradeC, Literature: "美国公司对华收入占比每高 10 个百分点，3 日收益低 0.92 个百分点；中国公司 3 日有正有负。间接（供应链）暴露与直接暴露一样重要"},
	"POLICY":                           {Mechanism: "改变准入、补贴、交易成本或监管预期", Affects: "被点名的行业与上下游", HalfLife: 8, Horizon: 20, LitGrade: GradeD},
	"COMMODITY":                        {Mechanism: "上游售价与下游成本同时变化，库存周期决定谁先受影响", Affects: "上游同向、下游反向", HalfLife: 4, Horizon: 10, LitGrade: GradeD},
	"INDUSTRY":                         {Mechanism: "需求、技术或供给格局变化", Affects: "对应行业及供应链", HalfLife: 5, Horizon: 10, LitGrade: GradeD},
	"MARKET":                           {Mechanism: "资金流、杠杆和情绪", Affects: "全市场或对应题材", HalfLife: 1.5, Horizon: 5, LitGrade: GradeD},
	"MARKET|MARKET_OVERSEAS_SPILLOVER": {Mechanism: "全球风险偏好和外资流向，主要体现在次日上午", Affects: "全市场；科技、必需消费联系较强", HalfLife: 0.25, Horizon: 1, LitGrade: GradeA, Literature: "标普 500 每 1% → 沪深 300 次日上午约 0.25%，下午约 0；只解释约 6.6% 的上午波动（2010–2020）"},
	"CORP":                             {Mechanism: "公司自身现金流、供给或治理变化", Affects: "个股；同业与关联方连带", HalfLife: 5, Horizon: 10, LitGrade: GradeD},
	"CORP|CORP_EARNINGS_SURPRISE":      {Mechanism: "修正盈利预期；超出一致预期的部分才推动价格", Affects: "个股；同业连带", HalfLife: 8, Horizon: 20, LitGrade: GradeD},
	"CORP|CORP_MA_RESTRUCTURE":         {Mechanism: "注入资产与控制权溢价", Affects: "个股；同类壳概念", HalfLife: 2, Horizon: 5, LitGrade: GradeB, Literature: "176 起并购到公告后 5 日累计 +9.1%，其中 +7.6% 在公告前；公告后只剩约 1.5 个百分点（2007–2017）"},
	"CORP|CORP_COMPLIANCE_RISK":        {Mechanism: "财务真实性、融资能力与退市风险", Affects: "个股；同一实控人、同一审计机构的公司", HalfLife: 20, Horizon: 20, HardRisk: true, LitGrade: GradeD},
	"CORP|CORP_CAPITAL_ACTION":         {Mechanism: "股票供求与内部人信号", Affects: "个股；占流通比例越高影响越大", HalfLife: 5, Horizon: 10, LitGrade: GradeD},
	"CORP|CORP_CAPITAL_ACTION|buyback": {Mechanism: "低估信号与买盘", Affects: "个股", HalfLife: 3, Horizon: 5, LitGrade: GradeB, Literature: "贷款支持类回购 [−5,+5] 均值 +1.6%，中位 +1.3%，窗口含公告前；更大样本中位数接近 0"},
	"CORP|CORP_CAPITAL_ACTION|unlock":  {Mechanism: "供给增加，常被提前交易", Affects: "占流通比例高、浮盈高的个股", HalfLife: 5, Horizon: 10, LitGrade: GradeC, Literature: "解禁 [−10,+10] 约 −2.9%，影响在解禁前已开始；原文显著性存疑，只取方向"},
	"CORP|CORP_ORDER_CONTRACT":         {Mechanism: "增加未来收入，占营收比例小时影响有限", Affects: "个股", HalfLife: 2, Horizon: 5, LitGrade: GradeD},
}

// LookupPrior 按最长前缀取先验；什么都没匹配到时返回通用说明。
func LookupPrior(path []string) TypePrior {
	for l := len(path); l >= 1; l-- {
		if p, ok := typePriors[strings.Join(path[:l], "|")]; ok {
			return p
		}
	}
	return TypePrior{Mechanism: "尚未归类，机制未知", Affects: "未知", HalfLife: 2, Horizon: 5, LitGrade: GradeD}
}

// 外围隔夜传导的文献系数（A 级）：前一日标普 500 → 沪深 300。
const (
	overnightMorningBeta = 0.253
	overnightMorningSE   = 0.020
	OvernightMorningR2   = 0.066
)

// OvernightMorning 给出外围隔夜对次日上午的预期影响（bp）及其 80% 区间。
// morningVolBP 是沪深 300 上午收益的标准差；下午预期为 0，不能延续。
func OvernightMorning(spxReturn, morningVolBP float64) Estimate {
	return Combine([]Effect{{
		ID: "spx", Type: "overnight", Theta: overnightMorningBeta * spxReturn * 1e4, SE: overnightMorningSE * absf(spxReturn) * 1e4,
		Quality: 1, Novelty: 1, Exposure: 1,
	}}, morningVolBP, 0, nil)
}

func absf(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
