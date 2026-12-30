package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/impact"
	"server/pkg/pgext"
)

// ── 9D Event Impact Profile Constants ────────────────────────────────────────

const (
	ActTypeAct    = "ACT"    // GPRA: materialized action / confirmed shock
	ActTypeThreat = "THREAT" // GPRT: threat / proposal / warning / rumor
)

const (
	CredibilityT1 = "T1" // Statutory disclosure / central bank / tier-1 wire
	CredibilityT2 = "T2" // Authoritative financial media / institutional research
	CredibilityT3 = "T3" // General news portals / 7x24 flashes
	CredibilityT4 = "T4" // Social / retail forums / unverified rumors (auto-buy blocked)
)

const (
	ChannelCashflow         = "CASHFLOW"
	ChannelValuationERP     = "VALUATION_ERP"
	ChannelSupplyChokepoint = "SUPPLY_CHOKEPOINT"
	ChannelSubstitution     = "SUBSTITUTION"
	ChannelFlowSafeHaven    = "FLOW_SAFE_HAVEN"
	ChannelReflexiveTheme   = "REFLEXIVE_THEME"
)

const (
	HorizonPulse      = "PULSE"
	HorizonSwing      = "SWING"
	HorizonCycle      = "CYCLE"
	HorizonStructural = "STRUCTURAL"
)

const (
	DecayModelExponential = "exponential"
	DecayModelPowerLaw    = "power_law"
)

const (
	ScopeStock     = "stock"
	ScopeSubsector = "subsector"
	ScopeSector    = "sector"
	ScopeMarket    = "market"
	ScopeGlobal    = "global"
)

// Narrative 5-stage lifecycle.
const (
	StageBudding      = "budding"
	StageAccelerating = "accelerating"
	StageConsensus    = "consensus"
	StageCrowded      = "crowded"
	StageFading       = "fading"
)

// Leakage warning statuses.
const (
	LeakageInsufficient = "insufficient_data"
	LeakageClean        = "clean"
	LeakagePartial      = "partial_priced_in"
	LeakageHighWarning  = "high_leakage_warning"
)

const (
	// DefaultPricedInPhi controls how strongly pre-event priced-in ratio discounts residual impact.
	DefaultPricedInPhi = 0.85
	// LeakageThreshold flags CAR_pre > 60% of expected CAR as pre-event leakage / priced-in warning.
	LeakageThreshold = 0.60
)

// ── Taxonomy (7 Categories x 36 Subcategories) ───────────────────────────────

type TaxonomyDef struct {
	Code                 string
	Category             string
	Name                 string
	Keywords             []string
	DefaultHorizon       string
	DefaultHalfLifeHours float64
	DefaultScope         string
	DefaultMechanisms    []string
	DefaultSeedNodes     []string
}

var taxonomyCatalog = []TaxonomyDef{
	// 1. MACRO (6 subcategories)
	{
		Code: "MACRO_MONETARY_RATE", Category: "MACRO", Name: "利率与准备金政策",
		Keywords:             []string{"降息", "加息", "降准", "LPR", "MLF", "逆回购利率", "美联储", "FOMC", "联邦基金利率", "基准利率", "公开市场操作"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 240,
		DefaultScope:         ScopeMarket,
		DefaultMechanisms:    []string{ChannelValuationERP, ChannelFlowSafeHaven},
		DefaultSeedNodes:     []string{"macro:cn_lpr", "macro:cn_rrr", "macro:us_fed_rate"},
	},
	{
		Code: "MACRO_FISCAL_STIMULUS", Category: "MACRO", Name: "财政赤字与国债刺激",
		Keywords:             []string{"财政赤字", "特别国债", "专项债", "化债", "财政刺激", "财政支出", "减税降费", "超长期国债"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 360,
		DefaultScope:         ScopeMarket,
		DefaultMechanisms:    []string{ChannelCashflow, ChannelValuationERP},
		DefaultSeedNodes:     []string{"macro:cn_fiscal_deficit", "policy:politburo_easing"},
	},
	{
		Code: "MACRO_INFLATION_CPI_PPI", Category: "MACRO", Name: "通胀CPI与PPI剪刀差",
		Keywords:             []string{"CPI", "PPI", "通胀", "通缩", "核心通胀", "PCE", "物价指数", "涨价潮"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 96,
		DefaultScope:         ScopeMarket,
		DefaultMechanisms:    []string{ChannelValuationERP, ChannelCashflow},
		DefaultSeedNodes:     []string{"macro:cn_cpi_ppi", "macro:us10y_yield"},
	},
	{
		Code: "MACRO_GROWTH_GDP_PMI", Category: "MACRO", Name: "经济增长GDP与PMI社融",
		Keywords:             []string{"GDP", "PMI", "社融", "新增信贷", "M1", "M2", "工业增加值", "社零", "非农就业", "出口增速"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 72,
		DefaultScope:         ScopeMarket,
		DefaultMechanisms:    []string{ChannelCashflow, ChannelValuationERP},
		DefaultSeedNodes:     []string{"macro:cn_pmi"},
	},
	{
		Code: "MACRO_FX_LIQUIDITY", Category: "MACRO", Name: "汇率与跨境流动性",
		Keywords:             []string{"人民币汇率", "离岸人民币", "USDCNH", "美元指数", "DXY", "汇率破", "外汇储备", "跨境资金", "流动性收紧"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 72,
		DefaultScope:         ScopeGlobal,
		DefaultMechanisms:    []string{ChannelFlowSafeHaven, ChannelValuationERP},
		DefaultSeedNodes:     []string{"macro:usdcnh", "macro:dxy"},
	},
	{
		Code: "MACRO_PROPERTY_CREDIT", Category: "MACRO", Name: "房地产政策与信用周期",
		Keywords:             []string{"房地产", "首付比例", "按揭利率", "保交楼", "去库存", "城中村改造", "限购松绑", "房企违约", "土拍"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 240,
		DefaultScope:         ScopeSector,
		DefaultMechanisms:    []string{ChannelCashflow, ChannelValuationERP},
		DefaultSeedNodes:     []string{"policy:property_rescue"},
	},

	// 2. GEO (5 subcategories)
	{
		Code: "GEO_MILITARY_CONFLICT", Category: "GEO", Name: "军事冲突与地缘升级",
		Keywords:             []string{"军事冲突", "战争", "导弹", "空袭", "开火", "边境冲突", "中东局势", "俄乌", "以色列", "伊朗", "局势升级"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 96,
		DefaultScope:         ScopeGlobal,
		DefaultMechanisms:    []string{ChannelFlowSafeHaven, ChannelSupplyChokepoint, ChannelValuationERP},
		DefaultSeedNodes:     []string{"geo:middle_east_conflict", "geo:russia_ukraine"},
	},
	{
		Code: "GEO_CHOKEPOINT_SHIPPING", Category: "GEO", Name: "航运咽喉封锁与通道受阻",
		Keywords:             []string{"霍尔木兹", "红海", "苏伊士运河", "马六甲", "巴拿马运河", "海峡封锁", "绕行好望角", "油轮遇袭", "航道中断"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 120,
		DefaultScope:         ScopeGlobal,
		DefaultMechanisms:    []string{ChannelSupplyChokepoint, ChannelCashflow, ChannelFlowSafeHaven},
		DefaultSeedNodes:     []string{"geo:hormuz_strait", "geo:red_sea_suez", "geo:malacca_strait", "geo:panama_canal"},
	},
	{
		Code: "GEO_TARIFF_SANCTION", Category: "GEO", Name: "关税制裁与出口管制",
		Keywords:             []string{"加征关税", "关税", "制裁", "实体清单", "出口管制", "反倾销", "反补贴", "芯片禁令", "301条款", "tariff", "sanction"},
		DefaultHorizon:       HorizonStructural,
		DefaultHalfLifeHours: 720,
		DefaultScope:         ScopeGlobal,
		DefaultMechanisms:    []string{ChannelSubstitution, ChannelSupplyChokepoint, ChannelValuationERP},
		DefaultSeedNodes:     []string{"geo:us_cn_tariff", "geo:us_tech_sanction", "geo:eu_ev_tariff"},
	},
	{
		Code: "GEO_DIPLOMACY_SUMMIT", Category: "GEO", Name: "外交峰会与缓和协议",
		Keywords:             []string{"峰会", "会晤", "停火协议", "和平谈判", "关税豁免", "贸易协定", "关系缓和", "外交突破"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 72,
		DefaultScope:         ScopeGlobal,
		DefaultMechanisms:    []string{ChannelValuationERP, ChannelFlowSafeHaven},
		DefaultSeedNodes:     []string{"geo:us_cn_tariff"},
	},
	{
		Code: "GEO_ELECTION_REGIME", Category: "GEO", Name: "大选与政局变动",
		Keywords:             []string{"大选", "总统选举", "政权更迭", "政局动荡", "内阁重组", "弹劾", "议会选举"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 168,
		DefaultScope:         ScopeGlobal,
		DefaultMechanisms:    []string{ChannelValuationERP, ChannelFlowSafeHaven},
		DefaultSeedNodes:     []string{"macro:global_vix", "macro:dxy"},
	},

	// 3. POLICY (5 subcategories)
	{
		Code: "POLICY_CENTRAL_MEETING", Category: "POLICY", Name: "高层重要会议定调",
		Keywords:             []string{"政治局会议", "中央经济工作会议", "国务院常务会", "国常会", "全国两会", "政府工作报告", "中央金融工作会议"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 240,
		DefaultScope:         ScopeMarket,
		DefaultMechanisms:    []string{ChannelValuationERP, ChannelReflexiveTheme},
		DefaultSeedNodes:     []string{"policy:politburo_easing"},
	},
	{
		Code: "POLICY_INDUSTRY_PLAN", Category: "POLICY", Name: "产业规划补贴与设备更新",
		Keywords:             []string{"以旧换新", "设备更新", "消费补贴", "产业规划", "新质生产力", "工信部", "发改委印发", "行动方案", "专项扶持"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 192,
		DefaultScope:         ScopeSector,
		DefaultMechanisms:    []string{ChannelCashflow, ChannelReflexiveTheme},
		DefaultSeedNodes:     []string{"policy:equipment_renewal", "policy:new_quality_tech"},
	},
	{
		Code: "POLICY_MARKET_REFORM", Category: "POLICY", Name: "资本市场改革与交易制度",
		Keywords:             []string{"国九条", "证监会", "减持新规", "量化新规", "新规", "管理办法", "印花税", "IPO节奏", "并购重组新规", "退市新规", "市值管理", "平准基金", "分红指引"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 240,
		DefaultScope:         ScopeMarket,
		DefaultMechanisms:    []string{ChannelValuationERP, ChannelFlowSafeHaven},
		DefaultSeedNodes:     []string{"policy:capital_market_reform", "policy:state_team_stabilize"},
	},
	{
		Code: "POLICY_ANTITRUST_PRICE", Category: "POLICY", Name: "反垄断反内卷与价格监管",
		Keywords:             []string{"反内卷", "供给侧改革", "反垄断", "集采", "限产保价", "产能自律", "价格管控", "恶性竞争"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 216,
		DefaultScope:         ScopeSector,
		DefaultMechanisms:    []string{ChannelSupplyChokepoint, ChannelCashflow},
		DefaultSeedNodes:     []string{"policy:anti_involution"},
	},
	{
		Code: "POLICY_ENV_CARBON", Category: "POLICY", Name: "双碳环保与能耗配额",
		Keywords:             []string{"双碳", "碳达峰", "碳中和", "环保限产", "能耗双控", "绿电配额", "碳交易", "节能降碳"},
		DefaultHorizon:       HorizonStructural,
		DefaultHalfLifeHours: 540,
		DefaultScope:         ScopeSector,
		DefaultMechanisms:    []string{ChannelSupplyChokepoint, ChannelSubstitution},
		DefaultSeedNodes:     []string{"policy:dual_carbon"},
	},

	// 4. COMMODITY (5 subcategories)
	{
		Code: "COMMODITY_ENERGY_OIL_GAS", Category: "COMMODITY", Name: "能源原油天然气煤炭冲击",
		Keywords:             []string{"原油", "布伦特", "WTI", "OPEC", "减产", "天然气", "LNG", "动力煤", "焦煤", "油价", "电力紧缺"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 96,
		DefaultScope:         ScopeSector,
		DefaultMechanisms:    []string{ChannelSupplyChokepoint, ChannelCashflow},
		DefaultSeedNodes:     []string{"cmdty:crude_oil", "cmdty:natural_gas", "cmdty:thermal_coal"},
	},
	{
		Code: "COMMODITY_PRECIOUS_METAL", Category: "COMMODITY", Name: "贵金属黄金白银异动",
		Keywords:             []string{"黄金", "金价", "白银", "央行购金", "COMEX黄金", "沪金", "避险买盘"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 168,
		DefaultScope:         ScopeSector,
		DefaultMechanisms:    []string{ChannelFlowSafeHaven, ChannelCashflow},
		DefaultSeedNodes:     []string{"cmdty:gold"},
	},
	{
		Code: "COMMODITY_INDUSTRIAL_METAL", Category: "COMMODITY", Name: "工业金属与小金属稀土",
		Keywords:             []string{"铜价", "沪铜", "LME铜", "铝土矿", "电解铝", "碳酸锂", "稀土", "钨", "锡", "锑", "矿山停产", "钴", "镍"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 168,
		DefaultScope:         ScopeSector,
		DefaultMechanisms:    []string{ChannelSupplyChokepoint, ChannelCashflow},
		DefaultSeedNodes:     []string{"cmdty:copper", "cmdty:aluminum", "cmdty:lithium_carbonate", "cmdty:rare_earth"},
	},
	{
		Code: "COMMODITY_AGRI_FOOD", Category: "COMMODITY", Name: "农产品生猪与极端天气",
		Keywords:             []string{"生猪", "猪价", "猪周期", "能繁母猪", "大豆", "玉米", "小麦", "粮食减产", "厄尔尼诺", "化肥"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 168,
		DefaultScope:         ScopeSector,
		DefaultMechanisms:    []string{ChannelSupplyChokepoint, ChannelCashflow},
		DefaultSeedNodes:     []string{"cmdty:hog_pork", "cmdty:grain_soybean"},
	},
	{
		Code: "COMMODITY_CHEM_SHIPPING", Category: "COMMODITY", Name: "化工涨价与海运运价",
		Keywords:             []string{"SCFI", "BDI", "BDTI", "欧线集运", "运价飙升", "化工涨价", "MDI", "TDI", "钛白粉", "有机硅", "维生素涨价", "氟化工"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 96,
		DefaultScope:         ScopeSubsector,
		DefaultMechanisms:    []string{ChannelCashflow, ChannelSupplyChokepoint},
		DefaultSeedNodes:     []string{"cmdty:container_freight", "cmdty:vlcc_tanker"},
	},

	// 5. INDUSTRY (5 subcategories)
	{
		Code: "INDUSTRY_AI_COMPUTE", Category: "INDUSTRY", Name: "AI大模型算力与具身智能",
		Keywords:             []string{"大模型", "AI算力", "GPU", "光模块", "CPO", "液冷", "数据中心", "人形机器人", "具身智能", "智驾", "算力租赁", "英伟达"},
		DefaultHorizon:       HorizonStructural,
		DefaultHalfLifeHours: 480,
		DefaultScope:         ScopeSector,
		DefaultMechanisms:    []string{ChannelCashflow, ChannelReflexiveTheme},
		DefaultSeedNodes:     []string{"theme:ai_compute", "theme:humanoid_robot"},
	},
	{
		Code: "INDUSTRY_SEMI_LOCALIZE", Category: "INDUSTRY", Name: "半导体先进制程与国产替代",
		Keywords:             []string{"半导体", "光刻机", "先进制程", "国产替代", "自主可控", "晶圆代工", "HBM", "存储涨价", "信创", "鸿蒙", "昇腾"},
		DefaultHorizon:       HorizonStructural,
		DefaultHalfLifeHours: 540,
		DefaultScope:         ScopeSector,
		DefaultMechanisms:    []string{ChannelSubstitution, ChannelCashflow},
		DefaultSeedNodes:     []string{"theme:domestic_chip", "sw2:semiconductor"},
	},
	{
		Code: "INDUSTRY_NEW_ENERGY", Category: "INDUSTRY", Name: "新能源光伏储能固态电池",
		Keywords:             []string{"光伏", "硅料", "风电", "储能", "固态电池", "新能源汽车", "渗透率", "装机量", "锂电排产", "特高压"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 192,
		DefaultScope:         ScopeSector,
		DefaultMechanisms:    []string{ChannelCashflow, ChannelSubstitution},
		DefaultSeedNodes:     []string{"theme:solid_state_battery", "cmdty:polysilicon"},
	},
	{
		Code: "INDUSTRY_BIO_MED", Category: "INDUSTRY", Name: "创新药临床获批与出海BD",
		Keywords:             []string{"创新药", "FDA获批", "临床三期", "临床试验", "BD出海", "License-out", "医保谈判", "ADC", "GLP-1", "医疗器械"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 168,
		DefaultScope:         ScopeSubsector,
		DefaultMechanisms:    []string{ChannelCashflow, ChannelValuationERP},
		DefaultSeedNodes:     []string{"sw2:biopharma", "sw2:chem_pharma"},
	},
	{
		Code: "INDUSTRY_DEMAND_INVENTORY", Category: "INDUSTRY", Name: "行业订单排产与库存周期",
		Keywords:             []string{"订单爆发", "排产超预期", "去库存", "补库周期", "产能出清", "出货量创新高", "景气度回升", "满产满销"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 168,
		DefaultScope:         ScopeSubsector,
		DefaultMechanisms:    []string{ChannelCashflow},
		DefaultSeedNodes:     []string{"macro:cn_pmi"},
	},

	// 6. CORP (5 subcategories)
	{
		Code: "CORP_EARNINGS_SURPRISE", Category: "CORP", Name: "公司业绩超预期或暴雷",
		Keywords:             []string{"业绩预告", "业绩快报", "预增", "扭亏", "净利润同比增长", "业绩超预期", "预减", "首亏", "预亏", "业绩暴雷", "净利润同比下降", "业绩变脸", "续亏", "商誉减值"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 96,
		DefaultScope:         ScopeStock,
		DefaultMechanisms:    []string{ChannelCashflow},
	},
	{
		Code: "CORP_MA_RESTRUCTURE", Category: "CORP", Name: "重大资产重组并购与控股权",
		Keywords:             []string{"重大资产重组", "资产重组", "并购", "借壳", "控制权变更", "吸收合并", "央国企整合", "资产注入"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 120,
		DefaultScope:         ScopeStock,
		DefaultMechanisms:    []string{ChannelValuationERP, ChannelReflexiveTheme},
		DefaultSeedNodes:     []string{"theme:central_soe_reform"},
	},
	{
		Code: "CORP_ORDER_CONTRACT", Category: "CORP", Name: "重大合同中标与合作",
		Keywords:             []string{"重大合同", "中标", "签署合同", "框架协议", "战略合作协议", "定点通知书", "供货协议"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 48,
		DefaultScope:         ScopeStock,
		DefaultMechanisms:    []string{ChannelCashflow},
	},
	{
		Code: "CORP_CAPITAL_ACTION", Category: "CORP", Name: "回购增减持解禁与分红配股",
		Keywords:             []string{"回购", "增持", "减持", "解禁", "限售股上市", "特别分红", "高分红", "配股", "定增"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 72,
		DefaultScope:         ScopeStock,
		DefaultMechanisms:    []string{ChannelFlowSafeHaven, ChannelValuationERP},
	},
	{
		Code: "CORP_COMPLIANCE_RISK", Category: "CORP", Name: "立案处罚ST退市与信用风险",
		Keywords:             []string{"立案调查", "立案告知书", "被立案", "行政处罚", "处罚决定", "警示函", "监管函", "纪律处分", "公开谴责", "退市风险警示", "强制退市", "终止上市", "债务违约", "账户冻结", "实控人被留置"},
		DefaultHorizon:       HorizonCycle,
		DefaultHalfLifeHours: 240,
		DefaultScope:         ScopeStock,
		DefaultMechanisms:    []string{ChannelValuationERP, ChannelFlowSafeHaven},
	},

	// 7. MARKET (5 subcategories)
	{
		Code: "MARKET_FLOW_ETFS", Category: "MARKET", Name: "宽基ETF放量与大资金流向",
		Keywords:             []string{"沪深300ETF", "宽基ETF", "中央汇金", "汇金增持", "国家队", "国家队增持", "北向资金", "外资净流入", "险资举牌", "公募增配"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 48,
		DefaultScope:         ScopeMarket,
		DefaultMechanisms:    []string{ChannelFlowSafeHaven, ChannelValuationERP},
		DefaultSeedNodes:     []string{"policy:state_team_stabilize"},
	},
	{
		Code: "MARKET_LEVERAGE_MARGIN", Category: "MARKET", Name: "两融杠杆雪球与量化波动",
		Keywords:             []string{"两融余额", "融资买入", "雪球敲入", "量化限卖", "平仓风险", "质押爆仓", "转融通", "融券"},
		DefaultHorizon:       HorizonPulse,
		DefaultHalfLifeHours: 24,
		DefaultScope:         ScopeMarket,
		DefaultMechanisms:    []string{ChannelFlowSafeHaven, ChannelReflexiveTheme},
		DefaultSeedNodes:     []string{"style:small_micro_cap"},
	},
	{
		Code: "MARKET_LIQUIDITY_CRISIS", Category: "MARKET", Name: "流动性踩踏与系统性危机",
		Keywords:             []string{"流动性危机", "微盘踩踏", "跌停潮", "银行挤兑", "主权违约", "金融危机", "股债双杀", "熔断"},
		DefaultHorizon:       HorizonSwing,
		DefaultHalfLifeHours: 96,
		DefaultScope:         ScopeGlobal,
		DefaultMechanisms:    []string{ChannelFlowSafeHaven, ChannelValuationERP},
		DefaultSeedNodes:     []string{"macro:global_vix", "style:safe_haven_bond"},
	},
	{
		Code: "MARKET_THEME_SPECULATION", Category: "MARKET", Name: "情绪连板题材发酵与异动监管",
		Keywords:             []string{"连板", "涨停潮", "严重异动", "停牌核查", "情绪退潮", "龙头炸板", "题材发酵", "低空经济", "商业航天"},
		DefaultHorizon:       HorizonPulse,
		DefaultHalfLifeHours: 16,
		DefaultScope:         ScopeSubsector,
		DefaultMechanisms:    []string{ChannelReflexiveTheme},
		DefaultSeedNodes:     []string{"theme:low_altitude_econ", "theme:commercial_space"},
	},
	{
		Code: "MARKET_OVERSEAS_SPILLOVER", Category: "MARKET", Name: "外围美股A50与套息交易外溢",
		Keywords:             []string{"纳斯达克", "标普500", "美股暴跌", "A50期货", "富时A50", "恒生科技", "日元套息", "日经暴跌", "中概股"},
		DefaultHorizon:       HorizonPulse,
		DefaultHalfLifeHours: 18,
		DefaultScope:         ScopeGlobal,
		DefaultMechanisms:    []string{ChannelFlowSafeHaven, ChannelValuationERP},
		DefaultSeedNodes:     []string{"macro:global_vix", "macro:us10y_yield"},
	},
}

var taxonomyByCode = func() map[string]TaxonomyDef {
	m := make(map[string]TaxonomyDef, len(taxonomyCatalog)+1)
	for _, d := range taxonomyCatalog {
		m[d.Code] = d
	}
	m[TaxonomyUnclassified] = unclassifiedDef
	return m
}()

// TaxonomyCatalog returns a copy of all 7x36=36 taxonomy definitions.
func TaxonomyCatalog() []TaxonomyDef {
	out := make([]TaxonomyDef, len(taxonomyCatalog))
	copy(out, taxonomyCatalog)
	return out
}

// LookupTaxonomy finds a taxonomy definition by code.
func LookupTaxonomy(code string) (TaxonomyDef, bool) {
	d, ok := taxonomyByCode[strings.ToUpper(strings.TrimSpace(code))]
	return d, ok
}

// ── ACT (GPRA) vs THREAT (GPRT) Detector ─────────────────────────────────────

var (
	actKeywords = []string{
		"正式生效", "正式实施", "正式印发", "已签署", "签署合同", "中标", "获批", "批准",
		"宣布下调", "宣布上调", "降息", "加息", "降准", "实施制裁", "列入实体清单",
		"发动袭击", "空袭", "封锁海峡", "航道中断", "立案告知书", "行政处罚决定",
		"停产", "落地", "已经执行", "完成收购", "发布公告",
		"enacted", "imposed", "struck", "approved", "signed", "launched", "confirmed", "cut rates", "hiked rates",
	}
	threatKeywords = []string{
		"威胁", "拟", "考虑", "酝酿", "警告", "扬言", "或将", "可能", "草案", "征求意见稿",
		"计划", "预计", "传闻", "网传", "小作文", "评估", "讨论", "恐将", "拟定", "正在研究",
		"threaten", "threat", "consider", "warn", "propose", "draft", "may", "could", "rumor", "mulling",
	}
)

// DetectActOrThreat classifies an event as ACT (GPRA) or THREAT (GPRT).
func DetectActOrThreat(title, content, kind string) string {
	t := maskFalseFriends(title)
	head := maskFalseFriends(firstRunes(content, contentHead))
	// 「暂不降息」「降息预期降温」不是已经降息，只数照字面成立的。
	actScore := 3*scanTerms(t, actKeywords).affirmed + scanTerms(head, actKeywords).affirmed
	threatScore := 3*scanTerms(t, threatKeywords).total() + scanTerms(head, threatKeywords).total()
	if strings.EqualFold(kind, KindAnnouncement) {
		actScore += 2
	}
	if strings.EqualFold(kind, KindSocial) {
		threatScore += 2
	}
	if threatScore > actScore {
		return ActTypeThreat
	}
	if actScore > 0 {
		return ActTypeAct
	}
	// Default: official announcements are ACT; unconfirmed news/social default to THREAT if ambiguous.
	if strings.EqualFold(kind, KindAnnouncement) {
		return ActTypeAct
	}
	return ActTypeThreat
}

// ── T1-T4 Source Credibility Weighting ───────────────────────────────────────

var (
	t1Sources = map[string]bool{
		"cninfo": true, "sse": true, "szse": true, "bse": true, "csrc": true,
		"pboc": true, "ndrc": true, "mof": true, "miit": true, "gov": true, "stats": true,
		"fed": true, "ecb": true, "boj": true, "reuters": true, "bloomberg": true, "xinhua": true, "cctv": true,
	}
	t2Sources = map[string]bool{
		"cls": true, "stcn": true, "cs": true, "cnstock": true, "caixin": true, "yicai": true,
		"wallstreetcn": true, "ft": true, "wsj": true, "eastmoney_report": true, "research": true,
	}
	t4Sources = map[string]bool{
		"guba": true, "xueqiu": true, "weibo": true, "taoguba": true, "zhihu": true,
		"wechat_rumor": true, "forum": true, "social": true, "telegram": true, "twitter": true, "x": true, "unknown": true,
	}
	rumorMarkers = []string{"小作文", "网传", "未经证实", "市场传闻", "听说", "据说"}
)

type CredibilityAssessment struct {
	Tier           string  `json:"credibility_tier"`
	Weight         float64 `json:"credibility_weight"`
	AutoBuyAllowed bool    `json:"auto_buy_allowed"`
	Reason         string  `json:"reason,omitempty"`
}

// AssessCredibility maps (kind, source, title/content) to T1-T4 credibility tier and weight.
// T4 sources are strictly blocked from automated buy execution.
func AssessCredibility(kind, source, title, content string) CredibilityAssessment {
	k := strings.ToLower(strings.TrimSpace(kind))
	s := strings.ToLower(strings.TrimSpace(source))

	if k == KindAnnouncement || t1Sources[s] {
		return CredibilityAssessment{Tier: CredibilityT1, Weight: 1.00, AutoBuyAllowed: true, Reason: "法定披露或权威一手信源"}
	}
	if k == KindSocial || t4Sources[s] || s == "" {
		return CredibilityAssessment{Tier: CredibilityT4, Weight: 0.30, AutoBuyAllowed: false, Reason: "社交/论坛/未知来源，禁止触发自动买入"}
	}
	// Downgrade non-T1 items with explicit rumor markers to T4.
	if scanTerms(maskFalseFriends(title+"\n"+firstRunes(content, 200)), rumorMarkers).total() > 0 {
		return CredibilityAssessment{Tier: CredibilityT4, Weight: 0.30, AutoBuyAllowed: false, Reason: "含未证实传闻标记，降级为T4并禁止自动买入"}
	}
	if k == KindReport || t2Sources[s] {
		return CredibilityAssessment{Tier: CredibilityT2, Weight: 0.85, AutoBuyAllowed: true, Reason: "权威财经媒体或机构研报"}
	}
	return CredibilityAssessment{Tier: CredibilityT3, Weight: 0.65, AutoBuyAllowed: true, Reason: "常规财经门户与快讯"}
}

// CredibilityWeight returns the deterministic weight and auto-buy gate for a T1-T4 tier.
func CredibilityWeight(tier string) (float64, bool) {
	switch strings.ToUpper(strings.TrimSpace(tier)) {
	case CredibilityT1:
		return 1.00, true
	case CredibilityT2:
		return 0.85, true
	case CredibilityT3:
		return 0.65, true
	default:
		return 0.30, false
	}
}

// ── Novelty Decay: 100 / sqrt(k) ─────────────────────────────────────────────

// NoveltyScore computes 100 / sqrt(k) for mention rank k >= 1.
// Returns (0, false) if k <= 0 (data discipline: missing != 0).
func NoveltyScore(k int) (float64, bool) {
	if k <= 0 {
		return 0, false
	}
	return round4(100.0 / math.Sqrt(float64(k))), true
}

// ── Pre-Event Leakage Detector (CAR_pre > 60%) ───────────────────────────────

type LeakageAssessment struct {
	PreEventCAR     *float64 `json:"pre_event_car"`
	ExpectedCAR     *float64 `json:"expected_car,omitempty"`
	PricedInRatio   *float64 `json:"priced_in_ratio"`
	LeakageDetected bool     `json:"leakage_detected"`
	Status          string   `json:"leakage_status"`
	Warning         string   `json:"leakage_warning,omitempty"`
}

// DetectPreEventLeakage evaluates pre-event [-3d, 0) CAR against expected total CAR.
// Honors "没取到 != 0": if either input is nil or expected CAR is near zero, returns insufficient_data with nil ratio.
func DetectPreEventLeakage(preEventCAR, expectedTotalCAR *float64) LeakageAssessment {
	if preEventCAR == nil || expectedTotalCAR == nil || math.Abs(*expectedTotalCAR) < 1e-6 {
		return LeakageAssessment{
			PreEventCAR:     preEventCAR,
			ExpectedCAR:     expectedTotalCAR,
			PricedInRatio:   nil,
			LeakageDetected: false,
			Status:          LeakageInsufficient,
		}
	}
	rawRatio := *preEventCAR / *expectedTotalCAR
	clamped := clamp(rawRatio, 0, 1.5)
	r := round4(clamped)
	out := LeakageAssessment{
		PreEventCAR:   preEventCAR,
		ExpectedCAR:   expectedTotalCAR,
		PricedInRatio: &r,
	}
	applyLeakageClassification(&out, rawRatio)
	return out
}

// DetectLeakageFromRatio classifies a directly observed/calibrated priced_in_ratio.
func DetectLeakageFromRatio(preEventCAR, pricedInRatio *float64) LeakageAssessment {
	if pricedInRatio == nil {
		return LeakageAssessment{
			PreEventCAR:     preEventCAR,
			PricedInRatio:   nil,
			LeakageDetected: false,
			Status:          LeakageInsufficient,
		}
	}
	r := round4(clamp(*pricedInRatio, 0, 1.5))
	out := LeakageAssessment{
		PreEventCAR:   preEventCAR,
		PricedInRatio: &r,
	}
	applyLeakageClassification(&out, *pricedInRatio)
	return out
}

func applyLeakageClassification(out *LeakageAssessment, ratio float64) {
	switch {
	case ratio > LeakageThreshold:
		out.LeakageDetected = true
		out.Status = LeakageHighWarning
		out.Warning = fmt.Sprintf("事件前[-3d,0)已提前计价 %.1f%%（>60%%阈值），存在信息泄密或兑现/见光死风险", ratio*100)
	case ratio > 0.35:
		out.LeakageDetected = false
		out.Status = LeakagePartial
		out.Warning = fmt.Sprintf("事件前已部分计价 %.1f%%，剩余弹性折减", ratio*100)
	default:
		out.LeakageDetected = false
		out.Status = LeakageClean
	}
}

// ── 6 Transmission Channels Classifier ───────────────────────────────────────

var channelKeywords = []struct {
	Channel string
	Words   []string
}{
	{ChannelCashflow, []string{"营收", "利润", "净利润", "毛利率", "涨价", "订单", "中标", "排产", "业绩", "出货量", "成本", "现金流"}},
	{ChannelValuationERP, []string{"降息", "加息", "利率", "美债", "估值", "风险偏好", "ERP", "改革", "并购重组", "政治局", "国九条", "贴现率", "退市", "立案"}},
	{ChannelSupplyChokepoint, []string{"封锁", "海峡", "咽喉", "停产", "断供", "减产", "限产", "运价", "航道", "矿山", "短缺", "反内卷", "产能出清"}},
	{ChannelSubstitution, []string{"国产替代", "自主可控", "制裁", "实体清单", "出口管制", "关税", "光刻机", "信创", "替代", "去美化", "国产化"}},
	{ChannelFlowSafeHaven, []string{"避险", "黄金", "国债", "ETF", "国家队", "北向资金", "外资", "汇率", "流动性", "挤兑", "踩踏", "回购", "分红"}},
	{ChannelReflexiveTheme, []string{"连板", "龙头", "题材", "概念", "涨停潮", "情绪", "大模型", "人形机器人", "低空经济", "商业航天", "炒作", "发酵"}},
}

// DetectChannels returns the active subset of the 6 canonical transmission channels.
func DetectChannels(title, content string, tax TaxonomyDef) []string {
	text := maskFalseFriends(title + "\n" + firstRunes(content, contentHead))
	seen := map[string]bool{}
	var out []string
	for _, ck := range channelKeywords {
		if scanTerms(text, ck.Words).total() > 0 {
			seen[ck.Channel] = true
			out = append(out, ck.Channel)
		}
	}
	for _, defCh := range tax.DefaultMechanisms {
		if !seen[defCh] {
			seen[defCh] = true
			out = append(out, defCh)
		}
	}
	if len(out) == 0 {
		out = append(out, ChannelReflexiveTheme)
	}
	return out
}

// ── Dual-Mode Decay Engine x Priced-In Discount ──────────────────────────────

// DecayModelForHorizon selects exponential for PULSE/SWING and power_law for CYCLE/STRUCTURAL.
func DecayModelForHorizon(horizon string) string {
	switch strings.ToUpper(strings.TrimSpace(horizon)) {
	case HorizonCycle, HorizonStructural:
		return DecayModelPowerLaw
	default:
		return DecayModelExponential
	}
}

// RegimeHalfLifeMultiplier adjusts effective half-life based on the dual-axis market regime.
func RegimeHalfLifeMultiplier(regime string) float64 {
	r := strings.ToLower(strings.TrimSpace(regime))
	switch {
	case strings.Contains(r, "crisis_shock"):
		return 1.40
	case strings.Contains(r, "risk_off"):
		return 0.80
	case strings.Contains(r, "hot"):
		return 1.30
	case strings.Contains(r, "warm"):
		return 1.15
	case strings.Contains(r, "recover"):
		return 1.00
	case strings.Contains(r, "fade"):
		return 0.70
	case strings.Contains(r, "ice"):
		return 0.65
	default:
		return 1.00
	}
}

// PowerLawBeta returns the heavy-tail exponent beta for CYCLE vs STRUCTURAL horizons.
func PowerLawBeta(horizon string) float64 {
	if strings.EqualFold(strings.TrimSpace(horizon), HorizonStructural) {
		return 0.50
	}
	return 0.75
}

type DecayParams struct {
	InitialMagnitude float64  // M0 (can be signed or magnitude)
	HorizonType      string   // PULSE / SWING / CYCLE / STRUCTURAL
	DecayModel       string   // exponential / power_law (auto-derived from HorizonType if empty)
	HalfLifeHours    float64  // base tau_{1/2} in hours
	Regime           string   // optional dual-axis regime string
	PricedInRatio    *float64 // nil means unknown (no fabricated 0)
	Phi              float64  // discount coefficient (defaults to DefaultPricedInPhi)
}

type DecayOutput struct {
	RawDecayed      float64 `json:"raw_decayed"`
	EffectiveImpact float64 `json:"effective_impact"`
	DecayFactor     float64 `json:"decay_factor"`
	PricedInFactor  float64 `json:"priced_in_factor"`
	EffectiveHalfHr float64 `json:"effective_half_life_hours"`
	DecayModel      string  `json:"decay_model"`
	PricedInMissing bool    `json:"priced_in_missing"`
}

// ComputeDecayedImpact calculates I(t) using:
//   - Exponential decay (PULSE/SWING): M0 * exp(-ln(2) * t / tau_eff) * (1 - phi * priced_in)
//   - Power-Law heavy-tail decay (CYCLE/STRUCTURAL): M0 / (1 + alpha*t)^beta * (1 - phi * priced_in)
//     where alpha = (2^(1/beta) - 1) / tau_eff so decay_factor(tau_eff) == 0.5.
func ComputeDecayedImpact(p DecayParams, elapsedHours float64) DecayOutput {
	if elapsedHours < 0 {
		elapsedHours = 0
	}
	model := strings.ToLower(strings.TrimSpace(p.DecayModel))
	if model != DecayModelExponential && model != DecayModelPowerLaw {
		model = DecayModelForHorizon(p.HorizonType)
	}
	hl := p.HalfLifeHours
	if hl <= 0 {
		hl = 24
	}
	effHL := hl * RegimeHalfLifeMultiplier(p.Regime)
	if effHL <= 1e-6 {
		effHL = 1
	}

	var decayFactor float64
	if model == DecayModelPowerLaw {
		beta := PowerLawBeta(p.HorizonType)
		alpha := (math.Pow(2.0, 1.0/beta) - 1.0) / effHL
		decayFactor = math.Pow(1.0+alpha*elapsedHours, -beta)
	} else {
		decayFactor = math.Exp(-math.Ln2 * elapsedHours / effHL)
	}

	phi := p.Phi
	if phi <= 0 {
		phi = DefaultPricedInPhi
	}
	pricedInFactor := 1.0
	pricedInMissing := p.PricedInRatio == nil
	if p.PricedInRatio != nil {
		pricedInFactor = math.Max(0, 1.0-phi*clamp(*p.PricedInRatio, 0, 1.5))
	}

	rawDecayed := p.InitialMagnitude * decayFactor
	effective := rawDecayed * pricedInFactor
	return DecayOutput{
		RawDecayed:      round4(rawDecayed),
		EffectiveImpact: round4(effective),
		DecayFactor:     round4(decayFactor),
		PricedInFactor:  round4(pricedInFactor),
		EffectiveHalfHr: round4(effHL),
		DecayModel:      model,
		PricedInMissing: pricedInMissing,
	}
}

// ── Narrative Thread Bayesian Belief Updating & 5-Stage Lifecycle ────────────

type BayesianEvidence struct {
	Direction       int     // +1 confirming, -1 refuting
	CredibilityTier string  // T1-T4
	ActOrThreat     string  // ACT or THREAT
	Strength        float64 // [0, 1], normalized evidence intensity
	MentionRank     int     // k >= 1 for novelty dampening (100/sqrt(k))
}

// UpdateBayesianBelief computes P(H | E_{1:k}) from prior P(H | E_{1:k-1}) and new evidence E_k.
// Smoothly updates posterior odds using credibility-weighted, novelty-dampened Bayes factors.
func UpdateBayesianBelief(prior float64, ev BayesianEvidence) float64 {
	p := clamp(prior, 0.01, 0.99)
	if ev.Direction == 0 {
		return round4(p)
	}
	dir := 1.0
	if ev.Direction < 0 {
		dir = -1.0
	}
	credWeight, _ := CredibilityWeight(ev.CredibilityTier)
	strength := clamp(ev.Strength, 0.05, 1.0)
	novelty := 1.0
	if n, ok := NoveltyScore(ev.MentionRank); ok {
		novelty = n / 100.0
	}
	gamma := 1.0
	if strings.EqualFold(ev.ActOrThreat, ActTypeAct) {
		gamma = 1.8
	}
	logLR := dir * gamma * credWeight * strength * novelty
	lr := math.Exp(logLR)
	post := (p * lr) / (p*lr + (1.0 - p))
	return round4(clamp(post, 0.01, 0.99))
}

// NormalizeLifecycleStage maps legacy "emerging" to canonical "budding".
func NormalizeLifecycleStage(stage string) string {
	s := strings.ToLower(strings.TrimSpace(stage))
	switch s {
	case "", "emerging", StageBudding:
		return StageBudding
	case StageAccelerating:
		return StageAccelerating
	case StageConsensus:
		return StageConsensus
	case StageCrowded:
		return StageCrowded
	case StageFading:
		return StageFading
	default:
		return StageBudding
	}
}

type LifecycleMetrics struct {
	EventCount          int
	ViralVelocity       *float64 // nil when insufficient prior observation window ("没取到 != 0")
	PosteriorProb       float64  // [0, 1]
	AvgPricedInRatio    *float64 // nil if unknown
	HoursSinceLastEvent float64
}

// ClassifyNarrativeLifecycle tracks the 5-stage narrative evolution:
// budding -> accelerating -> consensus -> crowded -> fading.
func ClassifyNarrativeLifecycle(m LifecycleMetrics) string {
	if m.HoursSinceLastEvent > 72 ||
		(m.ViralVelocity != nil && *m.ViralVelocity < -0.25) ||
		(m.PosteriorProb < 0.25 && m.EventCount >= 3) {
		return StageFading
	}
	if (m.AvgPricedInRatio != nil && *m.AvgPricedInRatio >= 0.70) ||
		(m.EventCount >= 10 && m.PosteriorProb >= 0.75 && (m.ViralVelocity == nil || *m.ViralVelocity <= 0.15)) {
		return StageCrowded
	}
	if m.PosteriorProb >= 0.65 && m.EventCount >= 5 {
		return StageConsensus
	}
	if (m.ViralVelocity != nil && *m.ViralVelocity >= 0.30) || (m.EventCount >= 2 && m.PosteriorProb >= 0.45) {
		return StageAccelerating
	}
	return StageBudding
}

// ── Domain Models & Storage Port ─────────────────────────────────────────────

type NarrativeThread struct {
	ID              int        `json:"id"`
	ThreadKey       string     `json:"thread_key"`
	Title           string     `json:"title"`
	TaxonomyCode    string     `json:"taxonomy_code"`
	LifecycleStage  string     `json:"lifecycle_stage"`
	ViralVelocity   *float64   `json:"viral_velocity"`
	PosteriorProb   *float64   `json:"posterior_prob"`
	ActiveUntil     *time.Time `json:"active_until,omitempty"`
	EventCount      int        `json:"event_count,omitempty"`
	ProfileID       int        `json:"profile_id,omitempty"`
	EffectiveImpact *float64   `json:"effective_impact,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type EventImpactProfile struct {
	ID               int          `json:"id"`
	ClusterID        int          `json:"cluster_id"`
	ThreadID         *int         `json:"thread_id,omitempty"`
	Title            string       `json:"title,omitempty"`
	TaxonomyCode     string       `json:"taxonomy_code"`
	TaxonomyCategory string       `json:"taxonomy_category,omitempty"`
	TaxonomyName     string       `json:"taxonomy_name,omitempty"`
	ActOrThreat      string       `json:"act_or_threat"`
	CredibilityTier  string       `json:"credibility_tier"`
	CredibilityWt    float64      `json:"credibility_weight"`
	AutoBuyAllowed   bool         `json:"auto_buy_allowed"`
	NoveltyScore     *float64     `json:"novelty_score"`
	SurpriseScore    *float64     `json:"surprise_score"`
	Mechanisms       []string     `json:"mechanisms"`
	Scope            string       `json:"scope"`
	HorizonType      string       `json:"horizon_type"`
	DecayModel       string       `json:"decay_model"`
	HalfLifeHours    *float64     `json:"half_life_hours"`
	InitialMagnitude *float64     `json:"initial_magnitude"` // 看不出方向时为 nil，不是 0
	Direction        *int8        `json:"direction"`         // -1 / +1；nil 表示没有判断出方向
	PreEventCAR      *float64     `json:"pre_event_car"`
	PricedInRatio    *float64     `json:"priced_in_ratio"`
	RegimeAtEvent    string       `json:"regime_at_event"`
	Embedding        pgext.Vector `json:"-"`
	HumanVerified    bool         `json:"human_verified"`
	CreatedAt        time.Time    `json:"created_at"`
	UpdatedAt        time.Time    `json:"updated_at"`

	// Enriched real-time computed views (not stored directly).
	CurrentDecay *DecayOutput       `json:"current_decay,omitempty"`
	Leakage      *LeakageAssessment `json:"leakage,omitempty"`
	Narrative    *NarrativeThread   `json:"narrative,omitempty"`
	Propagations []PropagationHit   `json:"propagations,omitempty"`
	EventStudy   *EventStudyStats   `json:"event_study,omitempty"`
	// Impact 是收益率口径的影响结论（范围、机制、幅度 bp、区间、半衰期、证据等级、建议动作）。
	// 没有实测样本时其中的幅度为 null，证据等级为 D。
	Impact *impact.Assessment `json:"impact,omitempty"`
}

// EventAnalyzeInput carries raw/cluster metadata to build a 9D profile.
type EventAnalyzeInput struct {
	ClusterID        int
	Title            string
	Content          string
	Kind             string
	Source           string
	Sentiment        float64
	Importance       int
	PublishTime      time.Time
	Regime           string
	PreEventCAR      *float64
	ExpectedTotalCAR *float64
	PricedInRatio    *float64
	SurpriseScore    *float64
	ThreadKey        string
	MentionRank      int
	Embedding        pgext.Vector
	Subjects         []string // 主体股票，第一个为主；用于按公司归并叙事
}

// EventCalibrationInput allows human override of 9D event attributes.
type EventCalibrationInput struct {
	TaxonomyCode     *string  `json:"taxonomy_code,omitempty"`
	ActOrThreat      *string  `json:"act_or_threat,omitempty"`
	CredibilityTier  *string  `json:"credibility_tier,omitempty"`
	HorizonType      *string  `json:"horizon_type,omitempty"`
	DecayModel       *string  `json:"decay_model,omitempty"`
	HalfLifeHours    *float64 `json:"half_life_hours,omitempty"`
	InitialMagnitude *float64 `json:"initial_magnitude,omitempty"`
	PreEventCAR      *float64 `json:"pre_event_car,omitempty"`
	PricedInRatio    *float64 `json:"priced_in_ratio,omitempty"`
	SurpriseScore    *float64 `json:"surprise_score,omitempty"`
	Mechanisms       []string `json:"mechanisms,omitempty"`
	Scope            *string  `json:"scope,omitempty"`
	Actor            string   `json:"actor,omitempty"`
	ReasonCode       string   `json:"reason_code,omitempty"`
	IDType           string   `json:"id_type,omitempty"` // cluster / profile / news；空为旧约定
}

// BuildEventImpactProfile constructs a deterministic 9D EventImpactProfile from input signals.
func BuildEventImpactProfile(in EventAnalyzeInput, now time.Time) EventImpactProfile {
	tax := ClassifyTaxonomy(in.Title, in.Content)
	actOrThreat := DetectActOrThreat(in.Title, in.Content, in.Kind)
	cred := AssessCredibility(in.Kind, in.Source, in.Title, in.Content)
	channels := DetectChannels(in.Title, in.Content, tax)

	rank := in.MentionRank
	if rank <= 0 {
		rank = 1
	}
	var noveltyPtr *float64
	if n, ok := NoveltyScore(rank); ok {
		noveltyPtr = &n
	}

	horizon := tax.DefaultHorizon
	decayModel := DecayModelForHorizon(horizon)
	hl := tax.DefaultHalfLifeHours
	if hl <= 0 {
		hl = 24
	}
	// ACT events tend to resolve faster than lingering THREATs on short horizons.
	if actOrThreat == ActTypeThreat && (horizon == HorizonPulse || horizon == HorizonSwing) {
		hl = round4(hl * 1.25)
	}

	mag := signedMagnitude(in.Importance, in.Sentiment, cred.Weight, actOrThreat == ActTypeAct)

	// Leakage & priced-in detection (data discipline: keep nil if unmeasured).
	var leakage LeakageAssessment
	if in.PreEventCAR != nil && in.ExpectedTotalCAR != nil {
		leakage = DetectPreEventLeakage(in.PreEventCAR, in.ExpectedTotalCAR)
	} else {
		leakage = DetectLeakageFromRatio(in.PreEventCAR, in.PricedInRatio)
	}

	created := in.PublishTime
	if created.IsZero() {
		created = now
	}

	prof := EventImpactProfile{
		ClusterID:        in.ClusterID,
		Title:            in.Title,
		TaxonomyCode:     tax.Code,
		TaxonomyCategory: tax.Category,
		TaxonomyName:     tax.Name,
		ActOrThreat:      actOrThreat,
		CredibilityTier:  cred.Tier,
		CredibilityWt:    cred.Weight,
		AutoBuyAllowed:   cred.AutoBuyAllowed,
		NoveltyScore:     noveltyPtr,
		SurpriseScore:    in.SurpriseScore,
		Mechanisms:       channels,
		Scope:            tax.DefaultScope,
		HorizonType:      horizon,
		DecayModel:       decayModel,
		HalfLifeHours:    &hl,
		InitialMagnitude: mag,
		PreEventCAR:      leakage.PreEventCAR,
		PricedInRatio:    leakage.PricedInRatio,
		RegimeAtEvent:    in.Regime,
		Embedding:        in.Embedding,
		HumanVerified:    false,
		CreatedAt:        created,
		UpdatedAt:        now,
		Leakage:          &leakage,
	}
	EnrichProfileView(&prof, now)
	return prof
}

// EnrichProfileView populates derived fields (taxonomy display, credibility weight, auto-buy gate,
// current decayed impact, leakage status) without fabricating missing inputs.
func EnrichProfileView(p *EventImpactProfile, asOf time.Time) {
	if p == nil {
		return
	}
	if tax, ok := LookupTaxonomy(p.TaxonomyCode); ok {
		p.TaxonomyCategory = tax.Category
		p.TaxonomyName = tax.Name
	}
	wt, autoBuy := CredibilityWeight(p.CredibilityTier)
	p.CredibilityWt = wt
	p.AutoBuyAllowed = autoBuy

	leak := DetectLeakageFromRatio(p.PreEventCAR, p.PricedInRatio)
	p.Leakage = &leak

	p.Direction, p.CurrentDecay = nil, nil
	if p.InitialMagnitude != nil && *p.InitialMagnitude != 0 {
		d := int8(1)
		if *p.InitialMagnitude < 0 {
			d = -1
		}
		p.Direction = &d
	}

	if p.InitialMagnitude != nil && p.HalfLifeHours != nil {
		d := profileDecay(p, *p.InitialMagnitude, asOf)
		p.CurrentDecay = &d
	}
}

// profileDecay 按市场时钟（休市日不计）算画像在 asOf 的衰减。
func profileDecay(p *EventImpactProfile, magnitude float64, asOf time.Time) DecayOutput {
	return ComputeDecayedImpact(DecayParams{
		InitialMagnitude: magnitude,
		HorizonType:      p.HorizonType,
		DecayModel:       p.DecayModel,
		HalfLifeHours:    derefFloat(p.HalfLifeHours),
		Regime:           p.RegimeAtEvent,
		PricedInRatio:    p.PricedInRatio,
		Phi:              DefaultPricedInPhi,
	}, MarketElapsed(p.CreatedAt, asOf).Hours())
}

// ── EventImpactStore Port ────────────────────────────────────────────────────

type NarrativeFilter struct {
	Stage      string
	Taxonomy   string
	ActiveOnly bool
	Now        time.Time
	Limit      int
}

// ProfileWindow 圈定持仓冲击要看的事件。Until 是硬上限，回看历史时不许取到之后的事件。
type ProfileWindow struct {
	Since     time.Time // 短周期事件的起点
	LongSince time.Time // CYCLE / STRUCTURAL 事件的起点，早于 Since；零值表示与 Since 相同
	Until     time.Time
	Limit     int
}

// Contains 判断画像是否落在窗口内，供存储实现共用。
func (w ProfileWindow) Contains(p EventImpactProfile) bool {
	if !w.Until.IsZero() && (p.CreatedAt.After(w.Until) || p.UpdatedAt.After(w.Until)) {
		return false
	}
	if !p.CreatedAt.Before(w.Since) {
		return true
	}
	long := p.HorizonType == HorizonCycle || p.HorizonType == HorizonStructural
	return long && !w.LongSince.IsZero() && !p.CreatedAt.Before(w.LongSince)
}

type EventImpactStore interface {
	ListNarrativeThreads(ctx context.Context, f NarrativeFilter) ([]NarrativeThread, error)
	GetNarrativeThread(ctx context.Context, id int) (*NarrativeThread, error)
	GetNarrativeThreadByKey(ctx context.Context, threadKey string) (*NarrativeThread, error)
	UpsertNarrativeThread(ctx context.Context, t NarrativeThread) (*NarrativeThread, error)
	CountThreadEvents(ctx context.Context, threadID int) (int, error)
	ThreadRecentStats(ctx context.Context, threadID int, now time.Time) (recent24h int, prev24h int, avgPricedIn *float64, lastEventAt *time.Time, err error)

	UpsertEventImpactProfile(ctx context.Context, p EventImpactProfile) (*EventImpactProfile, error)
	GetEventImpactByClusterOrID(ctx context.Context, id int) (*EventImpactProfile, error)
	GetEventImpactByProfileID(ctx context.Context, profileID int) (*EventImpactProfile, error)
	ListRecentEventProfiles(ctx context.Context, w ProfileWindow) ([]EventImpactProfile, error)
	GetClusterMeta(ctx context.Context, clusterID int) (title, kind, source string, sentiment float64, importance int, firstSeen time.Time, err error)
}

func (u *Usecase) eventImpactStore() (EventImpactStore, error) {
	s, ok := u.repo.(EventImpactStore)
	if !ok {
		return nil, fmt.Errorf("%w: 当前存储不支持事件 9D 画像与叙事线程", ErrInvalid)
	}
	return s, nil
}

// ListNarratives returns tracked narrative threads ordered by freshness / posterior probability.
func (u *Usecase) ListNarratives(ctx context.Context, f NarrativeFilter) ([]NarrativeThread, error) {
	store, err := u.eventImpactStore()
	if err != nil {
		return nil, err
	}
	asOfRequested := !f.Now.IsZero()
	if !asOfRequested {
		f.Now = u.Now()
	}
	if f.Limit <= 0 {
		f.Limit = 50
	}
	f.Limit = min(f.Limit, 200)
	rows, err := store.ListNarrativeThreads(ctx, f)
	if err != nil {
		return nil, err
	}
	visible := make([]NarrativeThread, 0, len(rows))
	for _, row := range rows {
		// 只有时间戳齐全的版本才能证明在指定时点已有这条记录。
		if asOfRequested && (row.CreatedAt.IsZero() || row.UpdatedAt.IsZero()) {
			continue
		}
		if row.CreatedAt.After(f.Now) || row.UpdatedAt.After(f.Now) {
			continue
		}
		row.LifecycleStage = NormalizeLifecycleStage(row.LifecycleStage)
		visible = append(visible, row)
	}
	return visible, nil
}

// AnalyzeAndPersistEvent runs the full 9D Event Impact pipeline:
// 1. Taxonomy, ACT/THREAT, T1-T4 credibility, Novelty, Leakage, 6 Channels, Dual-Mode Decay
// 2. Narrative Thread Bayesian belief update & 5-stage lifecycle update
// 3. Optional 1-3 hop Causal Graph propagation & Historical Event Study attachment
func (u *Usecase) AnalyzeAndPersistEvent(ctx context.Context, in EventAnalyzeInput) (*EventImpactProfile, error) {
	store, err := u.eventImpactStore()
	if err != nil {
		return nil, err
	}
	now := u.Now()
	if in.ClusterID <= 0 {
		return nil, fmt.Errorf("%w: cluster_id 必须为正整数", ErrInvalid)
	}
	if strings.TrimSpace(in.Title) == "" && strings.TrimSpace(in.Content) == "" {
		return nil, fmt.Errorf("%w: 事件标题和正文不能同时为空", ErrInvalid)
	}

	// 同一簇重跑（补画像、重试）不能再算一次提及，也不能覆盖人工校准。
	var prev *EventImpactProfile
	if got, gerr := store.GetEventImpactByClusterOrID(ctx, in.ClusterID); gerr == nil && got.ClusterID == in.ClusterID {
		prev = got
	} else if gerr != nil && !errorsIsNotFound(gerr) {
		return nil, gerr
	}
	if prev != nil && prev.HumanVerified {
		return u.GetEventImpact(ctx, in.ClusterID, time.Time{})
	}

	tax := ClassifyTaxonomy(in.Title, in.Content)
	seedKeys := SelectSeedNodeKeys(in.Title, in.Content, tax)
	if len(in.Subjects) == 0 {
		if links, ok := u.repo.(HoldingShockStore); ok {
			if m, lerr := links.ListDirectClusterLinks(ctx, []int{in.ClusterID}); lerr == nil {
				in.Subjects = m[in.ClusterID]
			}
		}
	}
	threadKey := strings.TrimSpace(in.ThreadKey)
	if threadKey == "" {
		at := in.PublishTime
		if at.IsZero() {
			at = now
		}
		threadKey = defaultThreadKey(tax, seedKeys, in.Subjects, in.ClusterID, at)
	}

	// Direct O(1) lookup by unique thread_key (never truncated by list pagination or taxonomy mismatch).
	existing, err := store.GetNarrativeThreadByKey(ctx, threadKey)
	if err != nil && !errorsIsNotFound(err) {
		return nil, err
	}
	if errorsIsNotFound(err) {
		existing = nil
	}

	rank := in.MentionRank
	prior := 0.50
	if existing != nil {
		cnt, cerr := store.CountThreadEvents(ctx, existing.ID)
		if cerr == nil && rank <= 0 {
			rank = cnt + 1
		}
		if existing.PosteriorProb != nil {
			prior = *existing.PosteriorProb
		}
	}
	if rank <= 0 {
		rank = 1
	}
	replay := prev != nil && existing != nil && prev.ThreadID != nil && *prev.ThreadID == existing.ID
	if replay && in.MentionRank <= 0 {
		rank = max(1, rank-1)
	}
	in.MentionRank = rank

	prof := BuildEventImpactProfile(in, now)
	if replay && prev.NoveltyScore != nil {
		prof.NoveltyScore = prev.NoveltyScore
	}

	// 印证还是反驳叙事，看内容，不看利好利空；同一簇重跑不再更新一次信念。
	dir := evidenceDirection(in.Title, in.Content, tax, seedKeys, in.Sentiment)
	if replay {
		dir = 0
	}
	strength := clamp(float64(max(1, in.Importance))/5.0, 0.2, 1.0)
	post := UpdateBayesianBelief(prior, BayesianEvidence{
		Direction:       dir,
		CredibilityTier: prof.CredibilityTier,
		ActOrThreat:     prof.ActOrThreat,
		Strength:        strength,
		MentionRank:     rank,
	})

	// Compute viral velocity & 5-stage lifecycle.
	// Data discipline ("没取到 != 0"): a brand-new single-event thread has no prior window, so viral_velocity stays nil.
	var velocityPtr *float64
	stage := StageBudding
	activeUntil := now.Add(time.Duration(math.Max(24, derefFloat(prof.HalfLifeHours)*3)) * time.Hour)
	if existing != nil {
		r24, p24, avgPI, _, serr := store.ThreadRecentStats(ctx, existing.ID, now)
		if serr == nil {
			if replay {
				r24 = max(0, r24-1)
			}
			if r24 > 0 || p24 > 0 {
				vel := round4(float64(r24+1-p24) / float64(max(1, p24)))
				velocityPtr = &vel
			}
			stage = ClassifyNarrativeLifecycle(LifecycleMetrics{
				EventCount:          rank,
				ViralVelocity:       velocityPtr,
				PosteriorProb:       post,
				AvgPricedInRatio:    avgPI,
				HoursSinceLastEvent: 0,
			})
		}
	} else {
		stage = ClassifyNarrativeLifecycle(LifecycleMetrics{
			EventCount:          1,
			ViralVelocity:       nil,
			PosteriorProb:       post,
			AvgPricedInRatio:    prof.PricedInRatio,
			HoursSinceLastEvent: 0,
		})
	}

	threadTitle := tax.Name
	if existing != nil && existing.Title != "" {
		threadTitle = existing.Title
	} else if in.Title != "" {
		threadTitle = firstRunes(in.Title, 80)
	}
	savedThread, err := store.UpsertNarrativeThread(ctx, NarrativeThread{
		ThreadKey:      threadKey,
		Title:          threadTitle,
		TaxonomyCode:   prof.TaxonomyCode,
		LifecycleStage: stage,
		ViralVelocity:  velocityPtr,
		PosteriorProb:  &post,
		ActiveUntil:    &activeUntil,
	})
	if err != nil {
		return nil, err
	}
	prof.ThreadID = &savedThread.ID
	prof.Narrative = savedThread

	savedProf, err := store.UpsertEventImpactProfile(ctx, prof)
	if err != nil {
		return nil, err
	}
	savedProf.Narrative = savedThread
	savedProf.Title = in.Title
	EnrichProfileView(savedProf, now)

	// 图谱传导只用文本点名的节点；方向由节点语义决定，情感为 0 的宏观消息也可以传导。
	if cgStore, ok := u.repo.(CausalGraphStore); ok && (len(seedKeys) > 0 || prev != nil) {
		base := shockIntensity(in.Importance, in.Sentiment, savedProf.CredibilityWt, savedProf.ActOrThreat == ActTypeAct)
		hits, perr := u.propagateForProfile(ctx, cgStore, savedProf, seedKeys, in.Title, in.Content, in.Sentiment, base, now, prev != nil)
		if perr == nil {
			savedProf.Propagations = hits
		} else {
			u.log.Warnf("causal propagation skipped: cluster=%d err=%v", in.ClusterID, perr)
		}
	}
	return savedProf, nil
}

// GetEventImpact returns the enriched 9D profile, real-time decay, narrative thread,
// 1-3 hop causal propagation hits, and historical Event Study CAR stats.
//
// id 按「先簇号、后画像号」解释；知道编号种类时用 GetEventImpactRef。
func (u *Usecase) GetEventImpact(ctx context.Context, id int, asOf time.Time) (*EventImpactProfile, error) {
	return u.GetEventImpactRef(ctx, EventRef{ID: id}, asOf)
}

// 事件编号的种类。三个序列各自自增，数值会撞：画像 2 和簇 2 往往是两件事。
const (
	EventIDCluster = "cluster"
	EventIDProfile = "profile"
	EventIDNews    = "news"
)

// ReasonRedAlert 是前端「升级红警」预设的原因码。
const ReasonRedAlert = "human_escalate_red_alert"

// EventRef 指明一个事件。Type 为空时按旧约定猜：先当簇号，再当画像号。
type EventRef struct {
	ID   int
	Type string
}

// resolveRef 把引用换成画像；画像不存在时返回簇号，供按需生成。
func (u *Usecase) resolveRef(ctx context.Context, store EventImpactStore, ref EventRef) (prof *EventImpactProfile, clusterID int, err error) {
	if ref.ID <= 0 {
		return nil, 0, fmt.Errorf("%w: event id 必须为正整数", ErrInvalid)
	}
	switch strings.ToLower(strings.TrimSpace(ref.Type)) {
	case "":
		prof, err = store.GetEventImpactByClusterOrID(ctx, ref.ID)
		return prof, ref.ID, err
	case EventIDProfile:
		prof, err = store.GetEventImpactByProfileID(ctx, ref.ID)
		return prof, 0, err
	case EventIDNews:
		it, gerr := u.repo.GetItem(ctx, ref.ID)
		if gerr != nil {
			return nil, 0, gerr
		}
		clusterID = it.ClusterID
	case EventIDCluster:
		clusterID = ref.ID
	default:
		return nil, 0, fmt.Errorf("%w: id_type 必须为 cluster / profile / news", ErrInvalid)
	}
	prof, err = store.GetEventImpactByClusterOrID(ctx, clusterID)
	if err == nil && prof.ClusterID != clusterID {
		// 存储层找不到簇时会退回按画像号查，这里要的是簇，撞号的不算。
		return nil, clusterID, ErrNotFound
	}
	return prof, clusterID, err
}

// GetEventImpactRef 同 GetEventImpact，但由调用方指明编号种类。
func (u *Usecase) GetEventImpactRef(ctx context.Context, ref EventRef, asOf time.Time) (*EventImpactProfile, error) {
	store, err := u.eventImpactStore()
	if err != nil {
		return nil, err
	}
	historical := !asOf.IsZero()
	if asOf.IsZero() {
		asOf = u.Now()
	}
	prof, id, err := u.resolveRef(ctx, store, ref)
	if errorsIsNotFound(err) && id > 0 && !historical {
		// On-demand fallback: synthesize 9D profile from existing intel_cluster if present.
		title, kind, source, sent, imp, firstSeen, cerr := store.GetClusterMeta(ctx, id)
		if cerr != nil {
			return nil, cerr
		}
		return u.AnalyzeAndPersistEvent(ctx, EventAnalyzeInput{
			ClusterID:   id,
			Title:       title,
			Kind:        kind,
			Source:      source,
			Sentiment:   sent,
			Importance:  imp,
			PublishTime: firstSeen,
		})
	}
	if err != nil {
		return nil, err
	}
	if prof.CreatedAt.After(asOf) || prof.UpdatedAt.After(asOf) {
		return nil, ErrNotFound
	}
	if !historical {
		if title, _, _, _, _, _, cerr := store.GetClusterMeta(ctx, prof.ClusterID); cerr == nil && title != "" {
			prof.Title = title
		}
	}
	EnrichProfileView(prof, asOf)
	if prof.ThreadID != nil && *prof.ThreadID > 0 {
		if nt, terr := store.GetNarrativeThread(ctx, *prof.ThreadID); terr == nil && !nt.CreatedAt.After(asOf) && !nt.UpdatedAt.After(asOf) {
			nt.LifecycleStage = NormalizeLifecycleStage(nt.LifecycleStage)
			prof.Narrative = nt
		}
	}
	if cgStore, ok := u.repo.(CausalGraphStore); ok {
		if hits, herr := cgStore.ListPropagationHits(ctx, prof.ID); herr == nil {
			prof.Propagations = visiblePropagationHits(hits, asOf)
		}
		if es, eerr := u.QueryEventStudy(ctx, SimilarEventQuery{TaxonomyCode: prof.TaxonomyCode, ExcludeProfileID: prof.ID, AsOf: asOf}); eerr == nil {
			prof.EventStudy = &es
		}
	}
	u.attachImpact(ctx, prof, asOf)
	return prof, nil
}

// attachImpact 补上收益率口径的结论。事件类型和关联股票取不到时按空处理。
func (u *Usecase) attachImpact(ctx context.Context, prof *EventImpactProfile, asOf time.Time) {
	eventType := ""
	if h := u.historyStore(); h != nil {
		if m, err := h.ClusterEventTypes(ctx, []int{prof.ClusterID}); err == nil {
			eventType = m[prof.ClusterID]
		}
	}
	if eventType == "" && prof.Title != "" {
		eventType = RuleScore(&Item{Title: prof.Title}).EventType
	}
	var links []string
	if s, ok := u.repo.(HoldingShockStore); ok {
		if m, err := s.ListDirectClusterLinks(ctx, []int{prof.ClusterID}); err == nil {
			links = m[prof.ClusterID]
		}
	}
	prof.Impact = u.assessProfile(ctx, prof, eventType, links, false, nil, asOf)
}

// CalibrateEventImpact applies human calibration to an EventImpactProfile and marks human_verified=true.
func (u *Usecase) CalibrateEventImpact(ctx context.Context, id int, in EventCalibrationInput) (*EventImpactProfile, error) {
	store, err := u.eventImpactStore()
	if err != nil {
		return nil, err
	}
	now := u.Now()
	ref := EventRef{ID: id, Type: in.IDType}
	if strings.TrimSpace(in.IDType) == "" {
		// 写操作不能猜：同一个数既是某个簇又是另一个画像时，要求调用方说清楚，否则会改到别的事件上。
		byCluster, cerr := store.GetEventImpactByClusterOrID(ctx, id)
		byProfile, perr := store.GetEventImpactByProfileID(ctx, id)
		if cerr == nil && perr == nil && byCluster.ID != byProfile.ID {
			return nil, fmt.Errorf("%w: 编号 %d 同时是事件簇和另一条画像，请用 id_type 指明 cluster / profile / news", ErrInvalid, id)
		}
	}
	prof, err := u.GetEventImpactRef(ctx, ref, time.Time{})
	if err != nil {
		return nil, err
	}

	if in.TaxonomyCode != nil && strings.TrimSpace(*in.TaxonomyCode) != "" {
		code := strings.ToUpper(strings.TrimSpace(*in.TaxonomyCode))
		if _, ok := LookupTaxonomy(code); !ok {
			return nil, fmt.Errorf("%w: 未知事件分类码 %q", ErrInvalid, code)
		}
		prof.TaxonomyCode = code
	}
	if in.ActOrThreat != nil && strings.TrimSpace(*in.ActOrThreat) != "" {
		aot := strings.ToUpper(strings.TrimSpace(*in.ActOrThreat))
		if aot != ActTypeAct && aot != ActTypeThreat {
			return nil, fmt.Errorf("%w: act_or_threat 必须为 ACT 或 THREAT", ErrInvalid)
		}
		prof.ActOrThreat = aot
	}
	if in.CredibilityTier != nil && strings.TrimSpace(*in.CredibilityTier) != "" {
		tier := strings.ToUpper(strings.TrimSpace(*in.CredibilityTier))
		if tier != CredibilityT1 && tier != CredibilityT2 && tier != CredibilityT3 && tier != CredibilityT4 {
			return nil, fmt.Errorf("%w: credibility_tier 必须为 T1/T2/T3/T4", ErrInvalid)
		}
		prof.CredibilityTier = tier
	}
	if in.HorizonType != nil && strings.TrimSpace(*in.HorizonType) != "" {
		ht := strings.ToUpper(strings.TrimSpace(*in.HorizonType))
		if ht != HorizonPulse && ht != HorizonSwing && ht != HorizonCycle && ht != HorizonStructural {
			return nil, fmt.Errorf("%w: horizon_type 必须为 PULSE/SWING/CYCLE/STRUCTURAL", ErrInvalid)
		}
		prof.HorizonType = ht
		if in.DecayModel == nil {
			prof.DecayModel = DecayModelForHorizon(ht)
		}
	}
	if in.DecayModel != nil && strings.TrimSpace(*in.DecayModel) != "" {
		dm := strings.ToLower(strings.TrimSpace(*in.DecayModel))
		if dm != DecayModelExponential && dm != DecayModelPowerLaw {
			return nil, fmt.Errorf("%w: decay_model 必须为 exponential 或 power_law", ErrInvalid)
		}
		prof.DecayModel = dm
	}
	if in.HalfLifeHours != nil {
		if math.IsNaN(*in.HalfLifeHours) || math.IsInf(*in.HalfLifeHours, 0) || *in.HalfLifeHours <= 0 {
			return nil, fmt.Errorf("%w: half_life_hours 必须为大于 0 的有限值", ErrInvalid)
		}
		v := round4(*in.HalfLifeHours)
		prof.HalfLifeHours = &v
	}
	if in.InitialMagnitude != nil {
		if math.IsNaN(*in.InitialMagnitude) || math.IsInf(*in.InitialMagnitude, 0) {
			return nil, fmt.Errorf("%w: initial_magnitude 必须为有限值", ErrInvalid)
		}
		v := round4(clamp(*in.InitialMagnitude, -100, 100))
		if in.ReasonCode == ReasonRedAlert {
			// 「升级红警 · 强度 90」给的是强度不是方向：保留原方向，原来没方向按利空。
			// 直接写 +90 会把立案公告翻成强利好。
			v = math.Abs(v)
			if derefFloat(prof.InitialMagnitude) <= 0 {
				v = -v
			}
		}
		prof.InitialMagnitude = &v
	}
	if in.PreEventCAR != nil {
		if math.IsNaN(*in.PreEventCAR) || math.IsInf(*in.PreEventCAR, 0) {
			return nil, fmt.Errorf("%w: pre_event_car 必须为有限值", ErrInvalid)
		}
		v := round4(*in.PreEventCAR)
		prof.PreEventCAR = &v
	}
	if in.PricedInRatio != nil {
		if math.IsNaN(*in.PricedInRatio) || math.IsInf(*in.PricedInRatio, 0) || *in.PricedInRatio < 0 || *in.PricedInRatio > 2.0 {
			return nil, fmt.Errorf("%w: priced_in_ratio 应在 [0, 2] 之间", ErrInvalid)
		}
		v := round4(*in.PricedInRatio)
		prof.PricedInRatio = &v
	}
	if in.SurpriseScore != nil {
		if math.IsNaN(*in.SurpriseScore) || math.IsInf(*in.SurpriseScore, 0) {
			return nil, fmt.Errorf("%w: surprise_score 必须为有限值", ErrInvalid)
		}
		v := round4(clamp(*in.SurpriseScore, -100, 100))
		prof.SurpriseScore = &v
	}
	if len(in.Mechanisms) > 0 {
		norm, invalid := normalizeChannelsStrict(in.Mechanisms)
		if len(invalid) > 0 || len(norm) == 0 {
			return nil, fmt.Errorf("%w: 包含无效传导通道 %v", ErrInvalid, invalid)
		}
		prof.Mechanisms = norm
	}
	if in.Scope != nil && strings.TrimSpace(*in.Scope) != "" {
		sc := strings.ToLower(strings.TrimSpace(*in.Scope))
		if !isValidScope(sc) {
			return nil, fmt.Errorf("%w: scope 必须为 stock/subsector/sector/market/global", ErrInvalid)
		}
		prof.Scope = sc
	}

	prof.HumanVerified = true
	prof.UpdatedAt = now
	saved, err := store.UpsertEventImpactProfile(ctx, *prof)
	if err != nil {
		return nil, err
	}
	saved.Title = prof.Title
	saved.Narrative = prof.Narrative
	EnrichProfileView(saved, now)

	// Re-propagate causal hits if magnitude/taxonomy was calibrated.
	if cgStore, ok := u.repo.(CausalGraphStore); ok {
		if tax, ok := LookupTaxonomy(saved.TaxonomyCode); ok && derefFloat(saved.InitialMagnitude) != 0 {
			seedKeys := SelectSeedNodeKeys(saved.Title, "", tax)
			if len(seedKeys) > 0 {
				sent := *saved.InitialMagnitude / 100.0
				if hits, perr := u.propagateForProfile(ctx, cgStore, saved, seedKeys, saved.Title, "", sent, math.Abs(*saved.InitialMagnitude), now, true); perr == nil {
					saved.Propagations = hits
				}
			}
		}
	}
	return saved, nil
}

func isValidScope(sc string) bool {
	switch sc {
	case ScopeStock, ScopeSubsector, ScopeSector, ScopeMarket, ScopeGlobal:
		return true
	default:
		return false
	}
}

func normalizeChannelsStrict(in []string) ([]string, []string) {
	valid := map[string]bool{
		ChannelCashflow: true, ChannelValuationERP: true, ChannelSupplyChokepoint: true,
		ChannelSubstitution: true, ChannelFlowSafeHaven: true, ChannelReflexiveTheme: true,
	}
	seen := map[string]bool{}
	var out []string
	var invalid []string
	for _, ch := range in {
		c := strings.ToUpper(strings.TrimSpace(ch))
		if c == "" {
			invalid = append(invalid, ch)
			continue
		}
		if !valid[c] {
			invalid = append(invalid, ch)
			continue
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out, invalid
}

func derefFloat(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func errorsIsNotFound(err error) bool {
	if err == nil {
		return false
	}
	return err == ErrNotFound || strings.Contains(err.Error(), ErrNotFound.Error())
}
