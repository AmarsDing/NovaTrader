package biz

import "time"

// SeedNode defines a curated bi-temporal causal graph node.
type SeedNode struct {
	NodeKey   string
	NodeType  string // macro / geo / chokepoint / policy / commodity / sector / style / theme / stock
	Name      string
	Aliases   []string
	ValidFrom time.Time
}

// SeedEdge defines a curated bi-temporal directed causal edge.
type SeedEdge struct {
	SrcKey       string
	DstKey       string
	RelationType string
	Polarity     int8 // +1 bullish / -1 bearish
	Weight       float64
	LagDays      *int
	Confidence   float64
	ValidFrom    time.Time
	RecordedAt   time.Time
}

var (
	seedEpoch = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
)

func intPtr(v int) *int { return &v }

// SeedCausalNodes returns ~42 top macro/geopolitical chokepoint/policy/commodity nodes
// plus ~142 Shenwan L2 industry/style/theme nodes (~184 curated nodes total).
func SeedCausalNodes() []SeedNode {
	vf := seedEpoch
	nodes := []SeedNode{
		// ── Top Layer: Macro (10) ───────────────────────────────────────────
		{NodeKey: "macro:us_fed_rate", NodeType: "macro", Name: "美联储联邦基金利率", Aliases: []string{"美联储", "FOMC", "FOMC利率", "联邦基金利率", "美联储降息", "美联储加息"}, ValidFrom: vf},
		{NodeKey: "macro:us10y_yield", NodeType: "macro", Name: "美国10年期国债收益率", Aliases: []string{"美债", "美债收益率", "US10Y", "十年期美债"}, ValidFrom: vf},
		{NodeKey: "macro:dxy", NodeType: "macro", Name: "美元指数DXY", Aliases: []string{"美元指数", "DXY", "强美元", "弱美元"}, ValidFrom: vf},
		{NodeKey: "macro:usdcnh", NodeType: "macro", Name: "离岸人民币汇率USDCNH", Aliases: []string{"人民币汇率", "离岸人民币", "USDCNH", "汇率"}, ValidFrom: vf},
		{NodeKey: "macro:cn_lpr", NodeType: "macro", Name: "中国LPR基准利率", Aliases: []string{"LPR", "MLF", "贷款市场报价利率", "央行降息"}, ValidFrom: vf},
		{NodeKey: "macro:cn_rrr", NodeType: "macro", Name: "中国存款准备金率", Aliases: []string{"降准", "存款准备金", "存款准备金率"}, ValidFrom: vf},
		{NodeKey: "macro:cn_fiscal_deficit", NodeType: "macro", Name: "中国财政赤字与特别国债", Aliases: []string{"财政赤字", "财政刺激", "特别国债", "专项债", "化债"}, ValidFrom: vf},
		{NodeKey: "macro:cn_pmi", NodeType: "macro", Name: "中国制造业PMI与社融", Aliases: []string{"PMI", "社融", "制造业PMI", "新增信贷"}, ValidFrom: vf},
		{NodeKey: "macro:cn_cpi_ppi", NodeType: "macro", Name: "中国CPI与PPI通胀周期", Aliases: []string{"CPI", "PPI", "通胀", "物价指数"}, ValidFrom: vf},
		{NodeKey: "macro:global_vix", NodeType: "macro", Name: "全球VIX恐慌指数", Aliases: []string{"VIX", "恐慌指数", "波动率飙升"}, ValidFrom: vf},

		// ── Top Layer: Geo & Chokepoints (10) ───────────────────────────────
		{NodeKey: "geo:hormuz_strait", NodeType: "chokepoint", Name: "霍尔木兹海峡航运咽喉", Aliases: []string{"霍尔木兹", "霍尔木兹海峡", "波斯湾油运"}, ValidFrom: vf},
		{NodeKey: "geo:red_sea_suez", NodeType: "chokepoint", Name: "红海-苏伊士运河航道", Aliases: []string{"红海", "红海危机", "苏伊士运河", "曼德海峡"}, ValidFrom: vf},
		{NodeKey: "geo:malacca_strait", NodeType: "chokepoint", Name: "马六甲海峡能源咽喉", Aliases: []string{"马六甲", "马六甲海峡"}, ValidFrom: vf},
		{NodeKey: "geo:panama_canal", NodeType: "chokepoint", Name: "巴拿马运河航道", Aliases: []string{"巴拿马运河", "巴拿马"}, ValidFrom: vf},
		{NodeKey: "geo:us_cn_tariff", NodeType: "geo", Name: "中美关税与贸易摩擦", Aliases: []string{"中美关税", "加征关税", "贸易战", "301关税", "对华关税"}, ValidFrom: vf},
		{NodeKey: "geo:us_tech_sanction", NodeType: "geo", Name: "美对华半导体AI出口管制", Aliases: []string{"实体清单", "芯片禁令", "出口管制", "半导体禁令", "光刻机禁令"}, ValidFrom: vf},
		{NodeKey: "geo:russia_ukraine", NodeType: "geo", Name: "俄乌地缘冲突", Aliases: []string{"俄乌", "俄乌战争", "乌克兰", "黑海航运"}, ValidFrom: vf},
		{NodeKey: "geo:middle_east_conflict", NodeType: "geo", Name: "中东地缘冲突升级", Aliases: []string{"中东", "中东局势", "伊以冲突", "伊朗", "以色列"}, ValidFrom: vf},
		{NodeKey: "geo:taiwan_strait", NodeType: "geo", Name: "台海地缘风险", Aliases: []string{"台海", "台海局势"}, ValidFrom: vf},
		{NodeKey: "geo:eu_ev_tariff", NodeType: "geo", Name: "欧盟对华新能源关税", Aliases: []string{"欧盟反补贴", "欧盟关税", "欧洲电车关税"}, ValidFrom: vf},

		// ── Top Layer: Policy (8) ───────────────────────────────────────────
		{NodeKey: "policy:politburo_easing", NodeType: "policy", Name: "政治局会议超常规宽松定调", Aliases: []string{"政治局会议", "中央经济工作会议", "适度宽松", "超常规"}, ValidFrom: vf},
		{NodeKey: "policy:equipment_renewal", NodeType: "policy", Name: "大规模设备更新与以旧换新", Aliases: []string{"以旧换新", "设备更新", "消费补贴"}, ValidFrom: vf},
		{NodeKey: "policy:property_rescue", NodeType: "policy", Name: "房地产去库存与保交楼", Aliases: []string{"房地产", "止跌回稳", "保交楼", "去库存", "收储"}, ValidFrom: vf},
		{NodeKey: "policy:capital_market_reform", NodeType: "policy", Name: "新国九条与并购重组改革", Aliases: []string{"国九条", "并购六条", "市值管理", "并购重组"}, ValidFrom: vf},
		{NodeKey: "policy:anti_involution", NodeType: "policy", Name: "行业反内卷与供给侧出清", Aliases: []string{"反内卷", "产能自律", "供给侧改革", "限产保价"}, ValidFrom: vf},
		{NodeKey: "policy:dual_carbon", NodeType: "policy", Name: "双碳目标与绿电配额", Aliases: []string{"双碳", "碳中和", "碳达峰", "节能降碳"}, ValidFrom: vf},
		{NodeKey: "policy:new_quality_tech", NodeType: "policy", Name: "新质生产力与科技自主可控", Aliases: []string{"新质生产力", "自主可控", "安全可控"}, ValidFrom: vf},
		{NodeKey: "policy:state_team_stabilize", NodeType: "policy", Name: "平准资金与宽基ETF托底", Aliases: []string{"中央汇金", "国家队", "宽基ETF", "平准基金"}, ValidFrom: vf},

		// ── Top Layer: Commodities & Freight (14) ───────────────────────────
		{NodeKey: "cmdty:crude_oil", NodeType: "commodity", Name: "国际原油Brent/WTI", Aliases: []string{"原油", "油价", "布伦特", "WTI", "OPEC+"}, ValidFrom: vf},
		{NodeKey: "cmdty:natural_gas", NodeType: "commodity", Name: "天然气TTF/LNG", Aliases: []string{"天然气", "欧洲气价", "LNG"}, ValidFrom: vf},
		{NodeKey: "cmdty:gold", NodeType: "commodity", Name: "国际黄金COMEX/SHFE", Aliases: []string{"黄金", "沪金", "金价", "COMEX黄金"}, ValidFrom: vf},
		{NodeKey: "cmdty:copper", NodeType: "commodity", Name: "国际铜LME/沪铜", Aliases: []string{"铜价", "伦铜", "沪铜", "LME铜", "铜矿"}, ValidFrom: vf},
		{NodeKey: "cmdty:aluminum", NodeType: "commodity", Name: "铝土矿与电解铝", Aliases: []string{"氧化铝", "电解铝", "铝土矿", "铝价"}, ValidFrom: vf},
		{NodeKey: "cmdty:lithium_carbonate", NodeType: "commodity", Name: "碳酸锂与锂矿", Aliases: []string{"碳酸锂", "锂矿", "锂辉石"}, ValidFrom: vf},
		{NodeKey: "cmdty:rare_earth", NodeType: "commodity", Name: "稀土与战略小金属", Aliases: []string{"稀土", "轻重稀土", "氧化镨钕", "钨", "锑", "锡"}, ValidFrom: vf},
		{NodeKey: "cmdty:thermal_coal", NodeType: "commodity", Name: "动力煤与炼焦煤", Aliases: []string{"动力煤", "焦煤", "煤炭价格", "煤价"}, ValidFrom: vf},
		{NodeKey: "cmdty:iron_ore", NodeType: "commodity", Name: "铁矿石与螺纹钢", Aliases: []string{"铁矿石", "螺纹钢", "普氏铁矿"}, ValidFrom: vf},
		{NodeKey: "cmdty:container_freight", NodeType: "commodity", Name: "集装箱运价SCFI/欧线", Aliases: []string{"集运", "集装箱运价", "欧线运价", "SCFI"}, ValidFrom: vf},
		{NodeKey: "cmdty:vlcc_tanker", NodeType: "commodity", Name: "油运运价BDTI/VLCC", Aliases: []string{"VLCC", "油运", "油轮运价", "BDTI"}, ValidFrom: vf},
		{NodeKey: "cmdty:polysilicon", NodeType: "commodity", Name: "多晶硅与光伏硅料", Aliases: []string{"多晶硅", "硅料", "硅片价格"}, ValidFrom: vf},
		{NodeKey: "cmdty:hog_pork", NodeType: "commodity", Name: "生猪与猪肉价格", Aliases: []string{"生猪", "猪价", "猪肉", "能繁母猪"}, ValidFrom: vf},
		{NodeKey: "cmdty:grain_soybean", NodeType: "commodity", Name: "粮食大豆与农产品", Aliases: []string{"粮食", "大豆", "玉米", "小麦"}, ValidFrom: vf},

		// ── Mid Layer: Shenwan L2 Industries (126) ──────────────────────────
		// 石油石化 (3)
		{NodeKey: "sw2:oil_gas_extract", NodeType: "sector", Name: "油气开采Ⅱ", Aliases: []string{"油气开采", "石油开采"}, ValidFrom: vf},
		{NodeKey: "sw2:oilfield_service", NodeType: "sector", Name: "油服工程", Aliases: []string{"油服", "油气工程"}, ValidFrom: vf},
		{NodeKey: "sw2:refining_petrochem", NodeType: "sector", Name: "炼化及贸易", Aliases: []string{"石油炼化", "民营大炼化"}, ValidFrom: vf},
		// 煤炭 (2)
		{NodeKey: "sw2:coal_extract", NodeType: "sector", Name: "煤炭开采", Aliases: []string{"煤炭", "动力煤开采"}, ValidFrom: vf},
		{NodeKey: "sw2:coking", NodeType: "sector", Name: "焦炭Ⅱ", Aliases: []string{"焦炭", "煤焦化"}, ValidFrom: vf},
		// 有色金属 (5)
		{NodeKey: "sw2:precious_metal", NodeType: "sector", Name: "贵金属", Aliases: []string{"黄金股", "白银股"}, ValidFrom: vf},
		{NodeKey: "sw2:industrial_metal", NodeType: "sector", Name: "工业金属", Aliases: []string{"铜铝铅锌", "有色铜铝"}, ValidFrom: vf},
		{NodeKey: "sw2:minor_metal", NodeType: "sector", Name: "小金属", Aliases: []string{"稀土永磁", "钨钼锡锑"}, ValidFrom: vf},
		{NodeKey: "sw2:energy_metal", NodeType: "sector", Name: "能源金属", Aliases: []string{"锂矿", "钴镍"}, ValidFrom: vf},
		{NodeKey: "sw2:metal_new_mat", NodeType: "sector", Name: "金属新材料", Aliases: []string{"磁性材料", "高温合金"}, ValidFrom: vf},
		// 钢铁 (3)
		{NodeKey: "sw2:steel_general", NodeType: "sector", Name: "普钢", Aliases: []string{"钢铁", "螺纹钢企"}, ValidFrom: vf},
		{NodeKey: "sw2:steel_special", NodeType: "sector", Name: "特钢Ⅱ", Aliases: []string{"特钢"}, ValidFrom: vf},
		{NodeKey: "sw2:steel_mining", NodeType: "sector", Name: "冶钢原料", Aliases: []string{"铁矿石企业"}, ValidFrom: vf},
		// 基础化工 (7)
		{NodeKey: "sw2:chem_raw", NodeType: "sector", Name: "化学原料", Aliases: []string{"氯碱", "纯碱", "钛白粉"}, ValidFrom: vf},
		{NodeKey: "sw2:chem_product", NodeType: "sector", Name: "化学制品", Aliases: []string{"聚氨酯", "氟化工", "有机硅", "MDI"}, ValidFrom: vf},
		{NodeKey: "sw2:chem_fiber", NodeType: "sector", Name: "化学纤维", Aliases: []string{"涤纶", "氨纶", "粘胶"}, ValidFrom: vf},
		{NodeKey: "sw2:plastics", NodeType: "sector", Name: "塑料", Aliases: []string{"改性塑料", "工程塑料"}, ValidFrom: vf},
		{NodeKey: "sw2:rubber", NodeType: "sector", Name: "橡胶", Aliases: []string{"轮胎"}, ValidFrom: vf},
		{NodeKey: "sw2:agrochemical", NodeType: "sector", Name: "农化制品", Aliases: []string{"化肥", "农药", "磷化工", "钾肥"}, ValidFrom: vf},
		{NodeKey: "sw2:nonmetal_mat", NodeType: "sector", Name: "非金属材料Ⅱ", Aliases: []string{"碳纤维", "金刚石"}, ValidFrom: vf},
		// 电子 (6)
		{NodeKey: "sw2:semiconductor", NodeType: "sector", Name: "半导体", Aliases: []string{"芯片", "集成电路", "存储芯片", "半导体设备"}, ValidFrom: vf},
		{NodeKey: "sw2:consumer_elec", NodeType: "sector", Name: "消费电子", Aliases: []string{"果链", "AI手机", "穿戴设备"}, ValidFrom: vf},
		{NodeKey: "sw2:optics_optoelec", NodeType: "sector", Name: "光学光电子", Aliases: []string{"面板", "LED", "光学镜头"}, ValidFrom: vf},
		{NodeKey: "sw2:component", NodeType: "sector", Name: "元件", Aliases: []string{"PCB", "被动元件", "覆铜板"}, ValidFrom: vf},
		{NodeKey: "sw2:other_elec", NodeType: "sector", Name: "其他电子Ⅱ", Aliases: []string{"电子分销"}, ValidFrom: vf},
		{NodeKey: "sw2:elec_chem", NodeType: "sector", Name: "电子化学品Ⅱ", Aliases: []string{"光刻胶", "电子特气"}, ValidFrom: vf},
		// 计算机 (3)
		{NodeKey: "sw2:it_service", NodeType: "sector", Name: "IT服务Ⅱ", Aliases: []string{"算力服务", "IT外包", "数字政府"}, ValidFrom: vf},
		{NodeKey: "sw2:software_dev", NodeType: "sector", Name: "软件开发", Aliases: []string{"基础软件", "信创软件", "AI应用"}, ValidFrom: vf},
		{NodeKey: "sw2:computer_equip", NodeType: "sector", Name: "计算机设备", Aliases: []string{"AI服务器", "服务器", "安防设备"}, ValidFrom: vf},
		// 通信 (2)
		{NodeKey: "sw2:comm_equip", NodeType: "sector", Name: "通信设备", Aliases: []string{"光模块", "CPO", "基站设备", "卫星通信"}, ValidFrom: vf},
		{NodeKey: "sw2:comm_service", NodeType: "sector", Name: "通信服务", Aliases: []string{"三大运营商", "电信运营", "IDC"}, ValidFrom: vf},
		// 传媒 (6)
		{NodeKey: "sw2:gaming", NodeType: "sector", Name: "游戏Ⅱ", Aliases: []string{"网络游戏"}, ValidFrom: vf},
		{NodeKey: "sw2:ad_marketing", NodeType: "sector", Name: "广告营销", Aliases: []string{"数字营销", "AI营销"}, ValidFrom: vf},
		{NodeKey: "sw2:film_theater", NodeType: "sector", Name: "影视院线", Aliases: []string{"电影院线", "短剧"}, ValidFrom: vf},
		{NodeKey: "sw2:digital_media", NodeType: "sector", Name: "数字媒体", Aliases: []string{"流媒体", "在线视频"}, ValidFrom: vf},
		{NodeKey: "sw2:publishing", NodeType: "sector", Name: "出版", Aliases: []string{"出版传媒", "高股息出版"}, ValidFrom: vf},
		{NodeKey: "sw2:tv_broadcast", NodeType: "sector", Name: "电视广播Ⅱ", Aliases: []string{"广电"}, ValidFrom: vf},
		// 电力设备 (6)
		{NodeKey: "sw2:pv_equip", NodeType: "sector", Name: "光伏设备", Aliases: []string{"光伏", "硅料组件", "逆变器"}, ValidFrom: vf},
		{NodeKey: "sw2:wind_equip", NodeType: "sector", Name: "风电设备", Aliases: []string{"海风", "风电整机"}, ValidFrom: vf},
		{NodeKey: "sw2:battery", NodeType: "sector", Name: "电池", Aliases: []string{"锂电池", "动力电池", "储能电池"}, ValidFrom: vf},
		{NodeKey: "sw2:grid_equip", NodeType: "sector", Name: "电网设备", Aliases: []string{"特高压", "电力变压器", "智能电网"}, ValidFrom: vf},
		{NodeKey: "sw2:motor", NodeType: "sector", Name: "电机Ⅱ", Aliases: []string{"电机", "伺服电机"}, ValidFrom: vf},
		{NodeKey: "sw2:other_power_equip", NodeType: "sector", Name: "其他电源设备Ⅱ", Aliases: []string{"核电设备", "UPS电源"}, ValidFrom: vf},
		// 机械设备 (5)
		{NodeKey: "sw2:general_equip", NodeType: "sector", Name: "通用设备", Aliases: []string{"工业母机", "机床", "减速器"}, ValidFrom: vf},
		{NodeKey: "sw2:special_equip", NodeType: "sector", Name: "专用设备", Aliases: []string{"锂电设备", "半导体设备", "矿机"}, ValidFrom: vf},
		{NodeKey: "sw2:rail_transit_equip", NodeType: "sector", Name: "轨交设备Ⅱ", Aliases: []string{"高铁动车", "铁路装备"}, ValidFrom: vf},
		{NodeKey: "sw2:construction_mach", NodeType: "sector", Name: "工程机械", Aliases: []string{"挖掘机", "起重机"}, ValidFrom: vf},
		{NodeKey: "sw2:automation_equip", NodeType: "sector", Name: "自动化设备", Aliases: []string{"工业机器人", "工控自动化"}, ValidFrom: vf},
		// 国防军工 (5)
		{NodeKey: "sw2:defense_aviation", NodeType: "sector", Name: "航空装备Ⅱ", Aliases: []string{"战斗机", "航空发动机", "无人机"}, ValidFrom: vf},
		{NodeKey: "sw2:defense_aerospace", NodeType: "sector", Name: "航天装备Ⅱ", Aliases: []string{"导弹火箭", "卫星制造"}, ValidFrom: vf},
		{NodeKey: "sw2:defense_marine", NodeType: "sector", Name: "航海装备Ⅱ", Aliases: []string{"船舶制造", "军船造船"}, ValidFrom: vf},
		{NodeKey: "sw2:defense_ground", NodeType: "sector", Name: "地面兵装Ⅱ", Aliases: []string{"陆军装备", "远火弹药"}, ValidFrom: vf},
		{NodeKey: "sw2:defense_elec", NodeType: "sector", Name: "军工电子Ⅱ", Aliases: []string{"军工芯片", "雷达通信"}, ValidFrom: vf},
		// 汽车 (5)
		{NodeKey: "sw2:auto_oem", NodeType: "sector", Name: "乘用车", Aliases: []string{"整车", "新能源汽车整车"}, ValidFrom: vf},
		{NodeKey: "sw2:commercial_veh", NodeType: "sector", Name: "商用车", Aliases: []string{"重卡", "客车"}, ValidFrom: vf},
		{NodeKey: "sw2:auto_parts", NodeType: "sector", Name: "汽车零部件", Aliases: []string{"汽配", "一体化压铸", "线控底盘"}, ValidFrom: vf},
		{NodeKey: "sw2:auto_service", NodeType: "sector", Name: "汽车服务", Aliases: []string{"汽车经销"}, ValidFrom: vf},
		{NodeKey: "sw2:motorcycle_other", NodeType: "sector", Name: "摩托车及其他", Aliases: []string{"两轮车", "摩托车"}, ValidFrom: vf},
		// 交通运输 (5)
		{NodeKey: "sw2:shipping_port", NodeType: "sector", Name: "航运港口", Aliases: []string{"集运", "油运", "港口"}, ValidFrom: vf},
		{NodeKey: "sw2:aviation_airport", NodeType: "sector", Name: "航空机场", Aliases: []string{"航空", "民航", "机场"}, ValidFrom: vf},
		{NodeKey: "sw2:logistics", NodeType: "sector", Name: "物流", Aliases: []string{"快递", "跨境物流", "供应链物流"}, ValidFrom: vf},
		{NodeKey: "sw2:rail_highway", NodeType: "sector", Name: "铁路公路", Aliases: []string{"高速公路", "铁路货运"}, ValidFrom: vf},
		{NodeKey: "sw2:public_transit", NodeType: "sector", Name: "公交", Aliases: []string{"城市公交"}, ValidFrom: vf},
		// 银行 (4)
		{NodeKey: "sw2:bank_state", NodeType: "sector", Name: "国有大型银行Ⅱ", Aliases: []string{"国有大行", "五大行"}, ValidFrom: vf},
		{NodeKey: "sw2:bank_joint", NodeType: "sector", Name: "股份制银行Ⅱ", Aliases: []string{"股份行"}, ValidFrom: vf},
		{NodeKey: "sw2:bank_city", NodeType: "sector", Name: "城商行Ⅱ", Aliases: []string{"城商行"}, ValidFrom: vf},
		{NodeKey: "sw2:bank_rural", NodeType: "sector", Name: "农商行Ⅱ", Aliases: []string{"农商行"}, ValidFrom: vf},
		// 非银金融 (3)
		{NodeKey: "sw2:securities", NodeType: "sector", Name: "证券Ⅱ", Aliases: []string{"券商", "证券"}, ValidFrom: vf},
		{NodeKey: "sw2:insurance", NodeType: "sector", Name: "保险Ⅱ", Aliases: []string{"保险", "寿险财险"}, ValidFrom: vf},
		{NodeKey: "sw2:multi_finance", NodeType: "sector", Name: "多元金融", Aliases: []string{"信托", "期货", "租赁"}, ValidFrom: vf},
		// 房地产 (2)
		{NodeKey: "sw2:real_estate_dev", NodeType: "sector", Name: "房地产开发", Aliases: []string{"地产开发", "房企"}, ValidFrom: vf},
		{NodeKey: "sw2:real_estate_svc", NodeType: "sector", Name: "房地产服务", Aliases: []string{"物业管理", "房产中介"}, ValidFrom: vf},
		// 建筑装饰 (5)
		{NodeKey: "sw2:infra_construct", NodeType: "sector", Name: "基础建设", Aliases: []string{"大基建", "建筑央企"}, ValidFrom: vf},
		{NodeKey: "sw2:housing_construct", NodeType: "sector", Name: "房屋建设Ⅱ", Aliases: []string{"房建"}, ValidFrom: vf},
		{NodeKey: "sw2:decor_construct", NodeType: "sector", Name: "装修装饰Ⅱ", Aliases: []string{"建筑装饰"}, ValidFrom: vf},
		{NodeKey: "sw2:special_eng", NodeType: "sector", Name: "专业工程", Aliases: []string{"化工工程", "冶金工程"}, ValidFrom: vf},
		{NodeKey: "sw2:eng_consult", NodeType: "sector", Name: "工程咨询服务Ⅱ", Aliases: []string{"设计咨询"}, ValidFrom: vf},
		// 建筑材料 (3)
		{NodeKey: "sw2:cement", NodeType: "sector", Name: "水泥", Aliases: []string{"水泥建材"}, ValidFrom: vf},
		{NodeKey: "sw2:glass_fiber", NodeType: "sector", Name: "玻璃玻纤", Aliases: []string{"浮法玻璃", "光伏玻璃", "玻纤"}, ValidFrom: vf},
		{NodeKey: "sw2:decor_materials", NodeType: "sector", Name: "装修建材", Aliases: []string{"防水涂料", "管材"}, ValidFrom: vf},
		// 公用事业 (2)
		{NodeKey: "sw2:power_gen", NodeType: "sector", Name: "电力", Aliases: []string{"火电", "水电", "核电", "绿电"}, ValidFrom: vf},
		{NodeKey: "sw2:gas_util", NodeType: "sector", Name: "燃气Ⅱ", Aliases: []string{"城燃", "天然气分销"}, ValidFrom: vf},
		// 环保 (2)
		{NodeKey: "sw2:env_governance", NodeType: "sector", Name: "环境治理", Aliases: []string{"水务", "固废处理"}, ValidFrom: vf},
		{NodeKey: "sw2:env_equip", NodeType: "sector", Name: "环保设备Ⅱ", Aliases: []string{"节能环保设备"}, ValidFrom: vf},
		// 医药生物 (6)
		{NodeKey: "sw2:chem_pharma", NodeType: "sector", Name: "化学制药", Aliases: []string{"创新药", "仿制药", "原料药"}, ValidFrom: vf},
		{NodeKey: "sw2:biopharma", NodeType: "sector", Name: "生物制品", Aliases: []string{"疫苗", "血制品", "生物药"}, ValidFrom: vf},
		{NodeKey: "sw2:tcm", NodeType: "sector", Name: "中药Ⅱ", Aliases: []string{"中药", "品牌中药"}, ValidFrom: vf},
		{NodeKey: "sw2:med_device", NodeType: "sector", Name: "医疗器械", Aliases: []string{"影像设备", "耗材", "IVD"}, ValidFrom: vf},
		{NodeKey: "sw2:med_service", NodeType: "sector", Name: "医疗服务", Aliases: []string{"CXO", "民营医院"}, ValidFrom: vf},
		{NodeKey: "sw2:pharma_commerce", NodeType: "sector", Name: "医药商业", Aliases: []string{"连锁药店", "医药流通"}, ValidFrom: vf},
		// 食品饮料 (6)
		{NodeKey: "sw2:baijiu", NodeType: "sector", Name: "白酒Ⅱ", Aliases: []string{"白酒", "高端酒"}, ValidFrom: vf},
		{NodeKey: "sw2:non_baijiu_alc", NodeType: "sector", Name: "非白酒", Aliases: []string{"啤酒", "黄酒"}, ValidFrom: vf},
		{NodeKey: "sw2:beverage_dairy", NodeType: "sector", Name: "饮料乳品", Aliases: []string{"乳制品", "软饮料"}, ValidFrom: vf},
		{NodeKey: "sw2:snack_food", NodeType: "sector", Name: "休闲食品", Aliases: []string{"零食"}, ValidFrom: vf},
		{NodeKey: "sw2:condiment", NodeType: "sector", Name: "调味发酵品Ⅱ", Aliases: []string{"调味品"}, ValidFrom: vf},
		{NodeKey: "sw2:food_processing", NodeType: "sector", Name: "食品加工", Aliases: []string{"预制菜", "速冻食品"}, ValidFrom: vf},
		// 家用电器 (6)
		{NodeKey: "sw2:white_goods", NodeType: "sector", Name: "白色家电", Aliases: []string{"空调冰洗", "白电"}, ValidFrom: vf},
		{NodeKey: "sw2:black_goods", NodeType: "sector", Name: "黑色家电", Aliases: []string{"彩电", "电视"}, ValidFrom: vf},
		{NodeKey: "sw2:small_appliance", NodeType: "sector", Name: "小家电", Aliases: []string{"扫地机器人", "清洁电器"}, ValidFrom: vf},
		{NodeKey: "sw2:kitchen_bath", NodeType: "sector", Name: "厨卫电器", Aliases: []string{"厨电"}, ValidFrom: vf},
		{NodeKey: "sw2:lighting_equip", NodeType: "sector", Name: "照明设备Ⅱ", Aliases: []string{"LED照明"}, ValidFrom: vf},
		{NodeKey: "sw2:appliance_parts", NodeType: "sector", Name: "家电零部件Ⅱ", Aliases: []string{"压缩机", "热管理部件"}, ValidFrom: vf},
		// 农林牧渔 (6)
		{NodeKey: "sw2:livestock", NodeType: "sector", Name: "养殖业", Aliases: []string{"生猪养殖", "肉鸡养殖"}, ValidFrom: vf},
		{NodeKey: "sw2:feed", NodeType: "sector", Name: "饲料", Aliases: []string{"畜禽饲料"}, ValidFrom: vf},
		{NodeKey: "sw2:animal_health", NodeType: "sector", Name: "动物保健Ⅱ", Aliases: []string{"动保", "兽药疫苗"}, ValidFrom: vf},
		{NodeKey: "sw2:planting", NodeType: "sector", Name: "种植业", Aliases: []string{"种业", "转基因种子"}, ValidFrom: vf},
		{NodeKey: "sw2:agri_process", NodeType: "sector", Name: "农产品加工", Aliases: []string{"粮油加工"}, ValidFrom: vf},
		{NodeKey: "sw2:fishery", NodeType: "sector", Name: "渔业", Aliases: []string{"水产养殖"}, ValidFrom: vf},
		// 商贸零售 (4)
		{NodeKey: "sw2:general_retail", NodeType: "sector", Name: "一般零售", Aliases: []string{"百货超市", "商超"}, ValidFrom: vf},
		{NodeKey: "sw2:internet_ecomm", NodeType: "sector", Name: "互联网电商", Aliases: []string{"跨境电商", "电商"}, ValidFrom: vf},
		{NodeKey: "sw2:trade_ii", NodeType: "sector", Name: "贸易Ⅱ", Aliases: []string{"大宗贸易"}, ValidFrom: vf},
		{NodeKey: "sw2:duty_free_chain", NodeType: "sector", Name: "专业连锁Ⅱ", Aliases: []string{"免税店", "专业零售"}, ValidFrom: vf},
		// 社会服务 (4)
		{NodeKey: "sw2:tourism_scenic", NodeType: "sector", Name: "旅游及景区", Aliases: []string{"文旅景区"}, ValidFrom: vf},
		{NodeKey: "sw2:hotel_catering", NodeType: "sector", Name: "酒店餐饮", Aliases: []string{"酒店", "餐饮"}, ValidFrom: vf},
		{NodeKey: "sw2:education", NodeType: "sector", Name: "教育", Aliases: []string{"职业教育", "AI教育"}, ValidFrom: vf},
		{NodeKey: "sw2:prof_service", NodeType: "sector", Name: "专业服务", Aliases: []string{"检测认证", "人力资源"}, ValidFrom: vf},
		// 轻工制造 (4)
		{NodeKey: "sw2:papermaking", NodeType: "sector", Name: "造纸", Aliases: []string{"浆纸"}, ValidFrom: vf},
		{NodeKey: "sw2:packaging_print", NodeType: "sector", Name: "包装印刷", Aliases: []string{"包装"}, ValidFrom: vf},
		{NodeKey: "sw2:home_furnishing", NodeType: "sector", Name: "家居用品", Aliases: []string{"定制家居", "软体家居"}, ValidFrom: vf},
		{NodeKey: "sw2:stationery_other", NodeType: "sector", Name: "文娱用品", Aliases: []string{"潮玩", "文具"}, ValidFrom: vf},
		// 纺织服饰 (3)
		{NodeKey: "sw2:textile_mfg", NodeType: "sector", Name: "纺织制造", Aliases: []string{"代工纺织", "出口纺服"}, ValidFrom: vf},
		{NodeKey: "sw2:apparel_home", NodeType: "sector", Name: "服装家纺", Aliases: []string{"品牌服饰"}, ValidFrom: vf},
		{NodeKey: "sw2:jewelry_acc", NodeType: "sector", Name: "饰品", Aliases: []string{"黄金珠宝"}, ValidFrom: vf},
		// 美容护理 (2)
		{NodeKey: "sw2:cosmetics", NodeType: "sector", Name: "化妆品", Aliases: []string{"国货美妆"}, ValidFrom: vf},
		{NodeKey: "sw2:medical_beauty", NodeType: "sector", Name: "医疗美容", Aliases: []string{"医美"}, ValidFrom: vf},
		// 综合 (1)
		{NodeKey: "sw2:conglomerate", NodeType: "sector", Name: "综合Ⅱ", Aliases: []string{"综合类"}, ValidFrom: vf},

		// ── Mid Layer: A-Share Major Style Nodes (6) ────────────────────────
		{NodeKey: "style:dividend_low_vol", NodeType: "style", Name: "红利低波风格", Aliases: []string{"中证红利", "高股息"}, ValidFrom: vf},
		{NodeKey: "style:large_cap_core", NodeType: "style", Name: "大盘核心资产风格", Aliases: []string{"沪深300", "茅指数", "外资重仓"}, ValidFrom: vf},
		{NodeKey: "style:small_micro_cap", NodeType: "style", Name: "小微盘成长风格", Aliases: []string{"中证2000", "微盘股", "国证2000"}, ValidFrom: vf},
		{NodeKey: "style:tech_growth", NodeType: "style", Name: "科技成长风格", Aliases: []string{"科创50", "创业板指", "TMT成长"}, ValidFrom: vf},
		{NodeKey: "style:cyclical_resource", NodeType: "style", Name: "顺周期资源风格", Aliases: []string{"资源股", "上游通胀"}, ValidFrom: vf},
		{NodeKey: "style:safe_haven_bond", NodeType: "style", Name: "避险防御风格", Aliases: []string{"长债防御", "避险资产"}, ValidFrom: vf},

		// ── Mid Layer: High-Elasticity Themes (10) ──────────────────────────
		{NodeKey: "theme:ai_compute", NodeType: "theme", Name: "AI算力与光模块液冷", Aliases: []string{"算力", "光模块", "CPO", "液冷"}, ValidFrom: vf},
		{NodeKey: "theme:humanoid_robot", NodeType: "theme", Name: "人形机器人与具身智能", Aliases: []string{"机器人", "丝杠减速器"}, ValidFrom: vf},
		{NodeKey: "theme:autonomous_driving", NodeType: "theme", Name: "智能驾驶与车路云", Aliases: []string{"智驾", "Robotaxi"}, ValidFrom: vf},
		{NodeKey: "theme:low_altitude_econ", NodeType: "theme", Name: "低空经济与eVTOL", Aliases: []string{"低空经济", "飞行汽车"}, ValidFrom: vf},
		{NodeKey: "theme:domestic_chip", NodeType: "theme", Name: "国产芯片与自主可控", Aliases: []string{"国产替代", "光刻机", "信创"}, ValidFrom: vf},
		{NodeKey: "theme:solid_state_battery", NodeType: "theme", Name: "固态电池与新技术", Aliases: []string{"固态电池", "硫化物电解质"}, ValidFrom: vf},
		{NodeKey: "theme:commercial_space", NodeType: "theme", Name: "商业航天与卫星互联网", Aliases: []string{"商业航天", "低轨卫星"}, ValidFrom: vf},
		{NodeKey: "theme:huawei_ecosystem", NodeType: "theme", Name: "华为鸿蒙与昇腾算力生态", Aliases: []string{"鸿蒙", "昇腾"}, ValidFrom: vf},
		{NodeKey: "theme:central_soe_reform", NodeType: "theme", Name: "央国企改革与并购重组", Aliases: []string{"中特估", "央国企并购"}, ValidFrom: vf},
		{NodeKey: "theme:high_dividend_go_global", NodeType: "theme", Name: "优势制造出海链", Aliases: []string{"出海链", "一带一路"}, ValidFrom: vf},
	}
	return nodes
}

var seedNodeByKey = func() map[string]SeedNode {
	nodes := SeedCausalNodes()
	m := make(map[string]SeedNode, len(nodes))
	for _, n := range nodes {
		m[n.NodeKey] = n
	}
	return m
}()

// SeedNodeByKey looks up a curated seed node definition by node_key.
func SeedNodeByKey(key string) (SeedNode, bool) {
	n, ok := seedNodeByKey[key]
	return n, ok
}

// SeedCausalEdges returns curated bi-temporal directed weighted edges across 1-3 hops.
func SeedCausalEdges() []SeedEdge {
	vf := seedEpoch
	ra := seedEpoch
	e := func(src, dst, rel string, pol int8, wt float64, lag int, conf float64) SeedEdge {
		return SeedEdge{
			SrcKey: src, DstKey: dst, RelationType: rel,
			Polarity: pol, Weight: wt, LagDays: intPtr(lag), Confidence: conf,
			ValidFrom: vf, RecordedAt: ra,
		}
	}

	return []SeedEdge{
		// ── 1. Geopolitical Chokepoints & Conflicts -> Commodities / Defense / Shipping ──
		e("geo:hormuz_strait", "cmdty:crude_oil", "supply_shock", +1, 0.92, 0, 0.95),
		e("geo:hormuz_strait", "cmdty:natural_gas", "supply_shock", +1, 0.78, 0, 0.88),
		e("geo:hormuz_strait", "cmdty:vlcc_tanker", "supply_shock", +1, 0.88, 0, 0.92),
		e("geo:hormuz_strait", "cmdty:gold", "safe_haven_flow", +1, 0.72, 0, 0.85),
		e("geo:hormuz_strait", "macro:global_vix", "risk_premium", +1, 0.80, 0, 0.90),

		e("geo:red_sea_suez", "cmdty:container_freight", "supply_shock", +1, 0.90, 0, 0.95),
		e("geo:red_sea_suez", "cmdty:vlcc_tanker", "supply_shock", +1, 0.75, 1, 0.85),
		e("geo:red_sea_suez", "cmdty:crude_oil", "supply_shock", +1, 0.55, 1, 0.78),
		e("geo:red_sea_suez", "sw2:shipping_port", "demand_boost", +1, 0.82, 0, 0.90),
		e("geo:red_sea_suez", "sw2:defense_marine", "demand_boost", +1, 0.50, 3, 0.75),

		e("geo:malacca_strait", "cmdty:crude_oil", "supply_shock", +1, 0.70, 0, 0.82),
		e("geo:malacca_strait", "cmdty:container_freight", "supply_shock", +1, 0.82, 0, 0.88),
		e("geo:malacca_strait", "cmdty:iron_ore", "supply_shock", +1, 0.60, 1, 0.75),

		e("geo:panama_canal", "cmdty:container_freight", "supply_shock", +1, 0.72, 1, 0.85),
		e("geo:panama_canal", "cmdty:grain_soybean", "supply_shock", +1, 0.62, 2, 0.80),
		e("geo:panama_canal", "cmdty:natural_gas", "supply_shock", +1, 0.55, 2, 0.76),

		e("geo:middle_east_conflict", "geo:hormuz_strait", "escalation", +1, 0.75, 0, 0.85),
		e("geo:middle_east_conflict", "geo:red_sea_suez", "escalation", +1, 0.80, 0, 0.88),
		e("geo:middle_east_conflict", "cmdty:crude_oil", "supply_shock", +1, 0.85, 0, 0.90),
		e("geo:middle_east_conflict", "cmdty:gold", "safe_haven_flow", +1, 0.82, 0, 0.90),
		e("geo:middle_east_conflict", "sw2:defense_aviation", "demand_boost", +1, 0.70, 0, 0.85),
		e("geo:middle_east_conflict", "sw2:defense_aerospace", "demand_boost", +1, 0.72, 0, 0.85),
		e("geo:middle_east_conflict", "sw2:defense_elec", "demand_boost", +1, 0.65, 1, 0.82),
		e("geo:middle_east_conflict", "sw2:defense_ground", "demand_boost", +1, 0.68, 1, 0.82),

		e("geo:russia_ukraine", "cmdty:natural_gas", "supply_shock", +1, 0.85, 0, 0.90),
		e("geo:russia_ukraine", "cmdty:crude_oil", "supply_shock", +1, 0.75, 0, 0.88),
		e("geo:russia_ukraine", "cmdty:grain_soybean", "supply_shock", +1, 0.78, 1, 0.86),
		e("geo:russia_ukraine", "cmdty:gold", "safe_haven_flow", +1, 0.72, 0, 0.85),
		e("geo:russia_ukraine", "sw2:agrochemical", "cost_pass_through", +1, 0.70, 2, 0.82),
		e("geo:russia_ukraine", "sw2:defense_aviation", "demand_boost", +1, 0.65, 1, 0.80),

		e("geo:taiwan_strait", "macro:global_vix", "risk_premium", +1, 0.88, 0, 0.90),
		e("geo:taiwan_strait", "cmdty:gold", "safe_haven_flow", +1, 0.80, 0, 0.88),
		e("geo:taiwan_strait", "sw2:defense_aviation", "demand_boost", +1, 0.85, 0, 0.90),
		e("geo:taiwan_strait", "sw2:defense_marine", "demand_boost", +1, 0.85, 0, 0.90),
		e("geo:taiwan_strait", "sw2:defense_elec", "demand_boost", +1, 0.82, 0, 0.88),
		e("geo:taiwan_strait", "style:safe_haven_bond", "safe_haven_flow", +1, 0.75, 0, 0.85),
		e("geo:taiwan_strait", "style:large_cap_core", "valuation_erp", -1, 0.70, 0, 0.82),

		// ── 2. Tariffs & Tech Sanctions -> Localization / Export Headwinds ──
		e("geo:us_tech_sanction", "theme:domestic_chip", "substitute", +1, 0.92, 0, 0.95),
		e("geo:us_tech_sanction", "sw2:semiconductor", "substitute", +1, 0.82, 0, 0.88),
		e("geo:us_tech_sanction", "sw2:elec_chem", "substitute", +1, 0.78, 1, 0.85),
		e("geo:us_tech_sanction", "sw2:software_dev", "substitute", +1, 0.74, 1, 0.84),
		e("geo:us_tech_sanction", "theme:huawei_ecosystem", "substitute", +1, 0.80, 0, 0.86),
		e("geo:us_tech_sanction", "sw2:computer_equip", "substitute", +1, 0.68, 1, 0.80),
		e("geo:us_tech_sanction", "cmdty:rare_earth", "countermeasure", +1, 0.72, 1, 0.82),

		e("geo:us_cn_tariff", "macro:usdcnh", "fx_pressure", +1, 0.78, 0, 0.88),
		e("geo:us_cn_tariff", "cmdty:rare_earth", "countermeasure", +1, 0.75, 0, 0.85),
		e("geo:us_cn_tariff", "sw2:consumer_elec", "tariff_headwind", -1, 0.72, 0, 0.85),
		e("geo:us_cn_tariff", "sw2:textile_mfg", "tariff_headwind", -1, 0.70, 1, 0.85),
		e("geo:us_cn_tariff", "sw2:home_furnishing", "tariff_headwind", -1, 0.65, 1, 0.80),
		e("geo:us_cn_tariff", "sw2:small_appliance", "tariff_headwind", -1, 0.68, 1, 0.82),
		e("geo:us_cn_tariff", "sw2:auto_parts", "tariff_headwind", -1, 0.62, 1, 0.78),
		e("geo:us_cn_tariff", "sw2:med_service", "tariff_headwind", -1, 0.65, 0, 0.80),
		e("geo:us_cn_tariff", "sw2:planting", "substitute", +1, 0.72, 1, 0.84),
		e("geo:us_cn_tariff", "theme:high_dividend_go_global", "tariff_headwind", -1, 0.65, 1, 0.80),

		e("geo:eu_ev_tariff", "sw2:auto_oem", "tariff_headwind", -1, 0.68, 0, 0.84),
		e("geo:eu_ev_tariff", "sw2:battery", "tariff_headwind", -1, 0.55, 1, 0.78),

		// ── 3. Macro Rates, FX & Liquidity -> Commodities / Styles / Financials ──
		e("macro:us_fed_rate", "macro:us10y_yield", "rate_transmission", +1, 0.88, 0, 0.94),
		e("macro:us_fed_rate", "macro:dxy", "rate_transmission", +1, 0.82, 0, 0.90),
		e("macro:us_fed_rate", "cmdty:gold", "valuation_erp", -1, 0.76, 0, 0.86),
		e("macro:us_fed_rate", "style:tech_growth", "valuation_erp", -1, 0.70, 1, 0.82),
		e("macro:us_fed_rate", "sw2:biopharma", "valuation_erp", -1, 0.68, 1, 0.82),
		e("macro:us_fed_rate", "sw2:med_service", "valuation_erp", -1, 0.66, 1, 0.80),

		e("macro:us10y_yield", "cmdty:gold", "valuation_erp", -1, 0.80, 0, 0.88),
		e("macro:us10y_yield", "style:tech_growth", "valuation_erp", -1, 0.74, 0, 0.85),
		e("macro:us10y_yield", "style:large_cap_core", "valuation_erp", -1, 0.62, 1, 0.80),
		e("macro:us10y_yield", "sw2:insurance", "asset_yield", +1, 0.52, 2, 0.75),

		e("macro:dxy", "macro:usdcnh", "fx_transmission", +1, 0.86, 0, 0.92),
		e("macro:dxy", "cmdty:gold", "fx_transmission", -1, 0.78, 0, 0.88),
		e("macro:dxy", "cmdty:copper", "fx_transmission", -1, 0.74, 0, 0.86),
		e("macro:dxy", "cmdty:crude_oil", "fx_transmission", -1, 0.62, 0, 0.80),

		e("macro:usdcnh", "sw2:aviation_airport", "fx_debt_cost", -1, 0.75, 0, 0.88),
		e("macro:usdcnh", "sw2:papermaking", "import_cost", -1, 0.65, 1, 0.82),
		e("macro:usdcnh", "sw2:textile_mfg", "export_margin", +1, 0.68, 1, 0.82),
		e("macro:usdcnh", "sw2:white_goods", "export_margin", +1, 0.55, 2, 0.78),
		e("macro:usdcnh", "sw2:internet_ecomm", "export_margin", +1, 0.60, 1, 0.78),
		e("macro:usdcnh", "style:large_cap_core", "foreign_flow", -1, 0.68, 0, 0.84),

		// Note: cn_lpr / cn_rrr represent rate/RRR level (higher = tighter, lower = looser);
		// polarity reflects "increase in rate => negative for growth/property" (and when event sentiment is -1 / cut, polarity flips!).
		e("macro:cn_lpr", "sw2:real_estate_dev", "rate_transmission", -1, 0.82, 0, 0.90),
		e("macro:cn_lpr", "sw2:securities", "valuation_erp", -1, 0.72, 0, 0.85),
		e("macro:cn_lpr", "style:tech_growth", "valuation_erp", -1, 0.70, 0, 0.84),
		e("macro:cn_lpr", "style:dividend_low_vol", "valuation_erp", -1, 0.62, 1, 0.80),
		e("macro:cn_lpr", "sw2:bank_state", "nim_impact", +1, 0.58, 1, 0.78),
		e("macro:cn_lpr", "sw2:bank_joint", "nim_impact", +1, 0.55, 1, 0.76),

		e("macro:cn_rrr", "sw2:bank_state", "liquidity_release", -1, 0.72, 0, 0.86),
		e("macro:cn_rrr", "sw2:bank_joint", "liquidity_release", -1, 0.74, 0, 0.86),
		e("macro:cn_rrr", "sw2:securities", "liquidity_release", -1, 0.78, 0, 0.88),
		e("macro:cn_rrr", "style:small_micro_cap", "liquidity_release", -1, 0.65, 1, 0.80),

		e("macro:cn_fiscal_deficit", "sw2:infra_construct", "demand_boost", +1, 0.86, 1, 0.90),
		e("macro:cn_fiscal_deficit", "sw2:cement", "demand_boost", +1, 0.74, 2, 0.85),
		e("macro:cn_fiscal_deficit", "sw2:construction_mach", "demand_boost", +1, 0.78, 2, 0.86),
		e("macro:cn_fiscal_deficit", "sw2:steel_general", "demand_boost", +1, 0.70, 2, 0.84),
		e("macro:cn_fiscal_deficit", "sw2:rail_transit_equip", "demand_boost", +1, 0.68, 2, 0.82),
		e("macro:cn_fiscal_deficit", "sw2:env_governance", "debt_relief", +1, 0.72, 2, 0.84),
		e("macro:cn_fiscal_deficit", "sw2:it_service", "debt_relief", +1, 0.65, 2, 0.80),
		e("macro:cn_fiscal_deficit", "sw2:bank_city", "debt_relief", +1, 0.68, 2, 0.82),

		e("macro:cn_pmi", "cmdty:copper", "demand_boost", +1, 0.78, 0, 0.88),
		e("macro:cn_pmi", "cmdty:iron_ore", "demand_boost", +1, 0.76, 0, 0.86),
		e("macro:cn_pmi", "sw2:general_equip", "demand_boost", +1, 0.74, 1, 0.84),
		e("macro:cn_pmi", "sw2:automation_equip", "demand_boost", +1, 0.76, 1, 0.85),
		e("macro:cn_pmi", "sw2:chem_product", "demand_boost", +1, 0.70, 1, 0.82),
		e("macro:cn_pmi", "style:cyclical_resource", "demand_boost", +1, 0.82, 0, 0.88),

		e("macro:cn_cpi_ppi", "sw2:baijiu", "pricing_power", +1, 0.68, 2, 0.82),
		e("macro:cn_cpi_ppi", "sw2:condiment", "pricing_power", +1, 0.64, 2, 0.80),
		e("macro:cn_cpi_ppi", "sw2:beverage_dairy", "pricing_power", +1, 0.60, 2, 0.78),
		e("macro:cn_cpi_ppi", "sw2:general_retail", "pricing_power", +1, 0.62, 2, 0.78),

		e("macro:global_vix", "cmdty:gold", "safe_haven_flow", +1, 0.75, 0, 0.86),
		e("macro:global_vix", "style:safe_haven_bond", "safe_haven_flow", +1, 0.82, 0, 0.90),
		e("macro:global_vix", "style:dividend_low_vol", "safe_haven_flow", +1, 0.60, 0, 0.80),
		e("macro:global_vix", "style:small_micro_cap", "risk_off", -1, 0.78, 0, 0.88),
		e("macro:global_vix", "style:tech_growth", "risk_off", -1, 0.74, 0, 0.86),

		// ── 4. Domestic Policy Catalysts -> Sectors / Themes / Styles ───────
		e("policy:politburo_easing", "sw2:securities", "policy_catalyst", +1, 0.90, 0, 0.94),
		e("policy:politburo_easing", "sw2:baijiu", "policy_catalyst", +1, 0.82, 0, 0.88),
		e("policy:politburo_easing", "sw2:real_estate_dev", "policy_catalyst", +1, 0.84, 0, 0.90),
		e("policy:politburo_easing", "sw2:insurance", "policy_catalyst", +1, 0.78, 0, 0.86),
		e("policy:politburo_easing", "style:large_cap_core", "policy_catalyst", +1, 0.82, 0, 0.88),
		e("policy:politburo_easing", "macro:cn_fiscal_deficit", "policy_catalyst", +1, 0.85, 1, 0.90),

		e("policy:equipment_renewal", "sw2:white_goods", "policy_catalyst", +1, 0.86, 0, 0.92),
		e("policy:equipment_renewal", "sw2:black_goods", "policy_catalyst", +1, 0.76, 0, 0.86),
		e("policy:equipment_renewal", "sw2:kitchen_bath", "policy_catalyst", +1, 0.74, 1, 0.84),
		e("policy:equipment_renewal", "sw2:auto_oem", "policy_catalyst", +1, 0.82, 0, 0.90),
		e("policy:equipment_renewal", "sw2:commercial_veh", "policy_catalyst", +1, 0.78, 1, 0.86),
		e("policy:equipment_renewal", "sw2:general_equip", "policy_catalyst", +1, 0.80, 1, 0.88),
		e("policy:equipment_renewal", "sw2:construction_mach", "policy_catalyst", +1, 0.75, 1, 0.85),
		e("policy:equipment_renewal", "sw2:med_device", "policy_catalyst", +1, 0.74, 1, 0.84),
		e("policy:equipment_renewal", "sw2:rail_transit_equip", "policy_catalyst", +1, 0.72, 1, 0.84),

		e("policy:property_rescue", "sw2:real_estate_dev", "policy_catalyst", +1, 0.92, 0, 0.94),
		e("policy:property_rescue", "sw2:real_estate_svc", "policy_catalyst", +1, 0.80, 0, 0.88),
		e("policy:property_rescue", "sw2:decor_materials", "demand_boost", +1, 0.82, 1, 0.88),
		e("policy:property_rescue", "sw2:home_furnishing", "demand_boost", +1, 0.78, 1, 0.86),
		e("policy:property_rescue", "sw2:cement", "demand_boost", +1, 0.74, 1, 0.84),
		e("policy:property_rescue", "sw2:glass_fiber", "demand_boost", +1, 0.70, 1, 0.82),
		e("policy:property_rescue", "sw2:bank_joint", "credit_repair", +1, 0.72, 1, 0.84),
		e("policy:property_rescue", "sw2:insurance", "credit_repair", +1, 0.65, 1, 0.80),

		e("policy:capital_market_reform", "sw2:securities", "policy_catalyst", +1, 0.88, 0, 0.92),
		e("policy:capital_market_reform", "sw2:multi_finance", "policy_catalyst", +1, 0.76, 0, 0.85),
		e("policy:capital_market_reform", "theme:central_soe_reform", "policy_catalyst", +1, 0.84, 0, 0.90),
		e("policy:capital_market_reform", "style:dividend_low_vol", "policy_catalyst", +1, 0.82, 0, 0.90),
		e("policy:capital_market_reform", "style:small_micro_cap", "delisting_filter", -1, 0.58, 0, 0.78),

		e("policy:anti_involution", "cmdty:polysilicon", "supply_discipline", +1, 0.85, 0, 0.90),
		e("policy:anti_involution", "sw2:pv_equip", "supply_discipline", +1, 0.84, 0, 0.88),
		e("policy:anti_involution", "sw2:battery", "supply_discipline", +1, 0.76, 1, 0.84),
		e("policy:anti_involution", "sw2:steel_general", "supply_discipline", +1, 0.78, 1, 0.86),
		e("policy:anti_involution", "sw2:cement", "supply_discipline", +1, 0.75, 1, 0.84),
		e("policy:anti_involution", "sw2:chem_raw", "supply_discipline", +1, 0.72, 1, 0.82),
		e("policy:anti_involution", "sw2:auto_oem", "supply_discipline", +1, 0.68, 1, 0.80),

		e("policy:dual_carbon", "sw2:pv_equip", "policy_catalyst", +1, 0.80, 1, 0.88),
		e("policy:dual_carbon", "sw2:wind_equip", "policy_catalyst", +1, 0.80, 1, 0.88),
		e("policy:dual_carbon", "sw2:grid_equip", "policy_catalyst", +1, 0.82, 1, 0.90),
		e("policy:dual_carbon", "sw2:power_gen", "policy_catalyst", +1, 0.74, 1, 0.85),
		e("policy:dual_carbon", "sw2:env_equip", "policy_catalyst", +1, 0.72, 1, 0.82),
		e("policy:dual_carbon", "sw2:coal_extract", "supply_constraint", -1, 0.45, 3, 0.72),

		e("policy:new_quality_tech", "theme:ai_compute", "policy_catalyst", +1, 0.86, 0, 0.90),
		e("policy:new_quality_tech", "theme:domestic_chip", "policy_catalyst", +1, 0.88, 0, 0.92),
		e("policy:new_quality_tech", "theme:humanoid_robot", "policy_catalyst", +1, 0.82, 0, 0.88),
		e("policy:new_quality_tech", "theme:low_altitude_econ", "policy_catalyst", +1, 0.80, 0, 0.86),
		e("policy:new_quality_tech", "theme:commercial_space", "policy_catalyst", +1, 0.78, 0, 0.85),
		e("policy:new_quality_tech", "style:tech_growth", "policy_catalyst", +1, 0.84, 0, 0.90),

		e("policy:state_team_stabilize", "style:large_cap_core", "etf_inflow", +1, 0.90, 0, 0.95),
		e("policy:state_team_stabilize", "sw2:bank_state", "etf_inflow", +1, 0.85, 0, 0.92),
		e("policy:state_team_stabilize", "sw2:insurance", "etf_inflow", +1, 0.80, 0, 0.88),
		e("policy:state_team_stabilize", "sw2:securities", "etf_inflow", +1, 0.78, 0, 0.86),
		e("policy:state_team_stabilize", "sw2:comm_service", "etf_inflow", +1, 0.76, 0, 0.86),

		// ── 5. Commodities & Freight -> Upstream Beneficiaries & Downstream Cost Squeeze (Hop 2/3) ──
		e("cmdty:crude_oil", "sw2:oil_gas_extract", "revenue_boost", +1, 0.92, 0, 0.95),
		e("cmdty:crude_oil", "sw2:oilfield_service", "capex_cycle", +1, 0.84, 1, 0.90),
		e("cmdty:crude_oil", "sw2:coal_extract", "substitute", +1, 0.62, 1, 0.82),
		e("cmdty:crude_oil", "sw2:aviation_airport", "margin_squeeze", -1, 0.85, 0, 0.92),
		e("cmdty:crude_oil", "sw2:refining_petrochem", "margin_squeeze", -1, 0.58, 1, 0.78),
		e("cmdty:crude_oil", "sw2:chem_fiber", "margin_squeeze", -1, 0.62, 1, 0.80),
		e("cmdty:crude_oil", "sw2:plastics", "margin_squeeze", -1, 0.60, 1, 0.80),
		e("cmdty:crude_oil", "sw2:rubber", "margin_squeeze", -1, 0.55, 2, 0.76),
		e("cmdty:crude_oil", "sw2:logistics", "margin_squeeze", -1, 0.52, 1, 0.78),

		e("cmdty:natural_gas", "sw2:oil_gas_extract", "revenue_boost", +1, 0.78, 0, 0.88),
		e("cmdty:natural_gas", "sw2:gas_util", "cost_pass_through", +1, 0.68, 1, 0.82),
		e("cmdty:natural_gas", "sw2:agrochemical", "cost_pass_through", +1, 0.60, 2, 0.78),
		e("cmdty:natural_gas", "sw2:coal_extract", "substitute", +1, 0.58, 1, 0.80),

		e("cmdty:gold", "sw2:precious_metal", "revenue_boost", +1, 0.95, 0, 0.96),
		e("cmdty:gold", "sw2:jewelry_acc", "inventory_reval", +1, 0.65, 1, 0.82),
		e("cmdty:gold", "style:cyclical_resource", "sector_drag", +1, 0.60, 0, 0.80),

		e("cmdty:copper", "sw2:industrial_metal", "revenue_boost", +1, 0.92, 0, 0.95),
		e("cmdty:copper", "style:cyclical_resource", "sector_drag", +1, 0.78, 0, 0.88),
		e("cmdty:copper", "sw2:grid_equip", "margin_squeeze", -1, 0.52, 2, 0.76),
		e("cmdty:copper", "sw2:white_goods", "margin_squeeze", -1, 0.50, 2, 0.76),
		e("cmdty:copper", "sw2:component", "margin_squeeze", -1, 0.48, 2, 0.74),

		e("cmdty:aluminum", "sw2:industrial_metal", "revenue_boost", +1, 0.86, 0, 0.92),
		e("cmdty:aluminum", "sw2:auto_parts", "margin_squeeze", -1, 0.50, 2, 0.76),
		e("cmdty:aluminum", "sw2:white_goods", "margin_squeeze", -1, 0.48, 2, 0.74),

		e("cmdty:lithium_carbonate", "sw2:energy_metal", "revenue_boost", +1, 0.94, 0, 0.96),
		e("cmdty:lithium_carbonate", "sw2:battery", "margin_squeeze", -1, 0.58, 1, 0.80),
		e("cmdty:lithium_carbonate", "sw2:auto_oem", "margin_squeeze", -1, 0.45, 2, 0.75),

		e("cmdty:rare_earth", "sw2:minor_metal", "revenue_boost", +1, 0.92, 0, 0.94),
		e("cmdty:rare_earth", "sw2:metal_new_mat", "cost_pass_through", +1, 0.76, 1, 0.85),
		e("cmdty:rare_earth", "sw2:motor", "margin_squeeze", -1, 0.45, 2, 0.74),

		e("cmdty:thermal_coal", "sw2:coal_extract", "revenue_boost", +1, 0.94, 0, 0.96),
		e("cmdty:thermal_coal", "sw2:coking", "cost_pass_through", +1, 0.74, 1, 0.85),
		e("cmdty:thermal_coal", "sw2:power_gen", "margin_squeeze", -1, 0.78, 0, 0.90),
		e("cmdty:thermal_coal", "sw2:cement", "margin_squeeze", -1, 0.56, 2, 0.78),
		e("cmdty:thermal_coal", "style:dividend_low_vol", "cashflow_boost", +1, 0.62, 1, 0.82),

		e("cmdty:iron_ore", "sw2:steel_mining", "revenue_boost", +1, 0.90, 0, 0.94),
		e("cmdty:iron_ore", "sw2:steel_general", "margin_squeeze", -1, 0.68, 1, 0.84),
		e("cmdty:iron_ore", "sw2:steel_special", "margin_squeeze", -1, 0.52, 1, 0.78),

		e("cmdty:container_freight", "sw2:shipping_port", "revenue_boost", +1, 0.94, 0, 0.96),
		e("cmdty:container_freight", "sw2:logistics", "cost_pass_through", +1, 0.64, 1, 0.82),
		e("cmdty:container_freight", "sw2:defense_marine", "capex_cycle", +1, 0.66, 2, 0.82),
		e("cmdty:container_freight", "sw2:home_furnishing", "margin_squeeze", -1, 0.50, 2, 0.76),
		e("cmdty:container_freight", "sw2:white_goods", "margin_squeeze", -1, 0.46, 2, 0.75),

		e("cmdty:vlcc_tanker", "sw2:shipping_port", "revenue_boost", +1, 0.90, 0, 0.94),
		e("cmdty:vlcc_tanker", "sw2:defense_marine", "capex_cycle", +1, 0.62, 2, 0.80),

		e("cmdty:polysilicon", "sw2:pv_equip", "price_inflection", +1, 0.82, 0, 0.88),
		e("cmdty:polysilicon", "sw2:glass_fiber", "demand_boost", +1, 0.58, 1, 0.78),

		e("cmdty:hog_pork", "sw2:livestock", "revenue_boost", +1, 0.94, 0, 0.96),
		e("cmdty:hog_pork", "sw2:feed", "demand_boost", +1, 0.68, 1, 0.84),
		e("cmdty:hog_pork", "sw2:animal_health", "demand_boost", +1, 0.72, 1, 0.85),
		e("cmdty:hog_pork", "sw2:food_processing", "margin_squeeze", -1, 0.55, 2, 0.78),

		e("cmdty:grain_soybean", "sw2:planting", "revenue_boost", +1, 0.88, 0, 0.92),
		e("cmdty:grain_soybean", "sw2:agrochemical", "demand_boost", +1, 0.72, 1, 0.84),
		e("cmdty:grain_soybean", "sw2:agri_process", "cost_pass_through", +1, 0.58, 1, 0.78),
		e("cmdty:grain_soybean", "sw2:feed", "margin_squeeze", -1, 0.65, 1, 0.82),
		e("cmdty:grain_soybean", "sw2:livestock", "margin_squeeze", -1, 0.58, 2, 0.80),

		// ── 6. High-Elasticity Themes -> Shenwan L2 Industry Supply Chains (Hop 2/3) ──
		e("theme:ai_compute", "sw2:comm_equip", "capex_cycle", +1, 0.92, 0, 0.95),
		e("theme:ai_compute", "sw2:computer_equip", "capex_cycle", +1, 0.90, 0, 0.94),
		e("theme:ai_compute", "sw2:component", "capex_cycle", +1, 0.86, 0, 0.92),
		e("theme:ai_compute", "sw2:semiconductor", "capex_cycle", +1, 0.84, 0, 0.90),
		e("theme:ai_compute", "sw2:it_service", "demand_boost", +1, 0.78, 1, 0.86),
		e("theme:ai_compute", "sw2:other_power_equip", "demand_boost", +1, 0.72, 1, 0.84),
		e("theme:ai_compute", "sw2:comm_service", "demand_boost", +1, 0.66, 1, 0.80),
		e("theme:ai_compute", "sw2:software_dev", "downstream_app", +1, 0.74, 1, 0.84),
		e("theme:ai_compute", "sw2:ad_marketing", "downstream_app", +1, 0.62, 2, 0.78),
		e("theme:ai_compute", "sw2:gaming", "downstream_app", +1, 0.60, 2, 0.78),

		e("theme:humanoid_robot", "sw2:automation_equip", "demand_boost", +1, 0.90, 0, 0.94),
		e("theme:humanoid_robot", "sw2:motor", "demand_boost", +1, 0.88, 0, 0.92),
		e("theme:humanoid_robot", "sw2:general_equip", "demand_boost", +1, 0.85, 0, 0.90),
		e("theme:humanoid_robot", "sw2:auto_parts", "supply_overlap", +1, 0.78, 1, 0.86),
		e("theme:humanoid_robot", "sw2:metal_new_mat", "demand_boost", +1, 0.72, 1, 0.82),

		e("theme:autonomous_driving", "sw2:auto_oem", "tech_catalyst", +1, 0.82, 0, 0.88),
		e("theme:autonomous_driving", "sw2:auto_parts", "demand_boost", +1, 0.86, 0, 0.90),
		e("theme:autonomous_driving", "sw2:optics_optoelec", "demand_boost", +1, 0.76, 1, 0.84),
		e("theme:autonomous_driving", "sw2:software_dev", "demand_boost", +1, 0.78, 0, 0.86),

		e("theme:low_altitude_econ", "sw2:defense_aviation", "demand_boost", +1, 0.84, 0, 0.88),
		e("theme:low_altitude_econ", "sw2:comm_equip", "demand_boost", +1, 0.72, 1, 0.82),
		e("theme:low_altitude_econ", "sw2:nonmetal_mat", "demand_boost", +1, 0.74, 1, 0.84),
		e("theme:low_altitude_econ", "sw2:battery", "demand_boost", +1, 0.68, 1, 0.80),

		e("theme:domestic_chip", "sw2:semiconductor", "substitute", +1, 0.94, 0, 0.96),
		e("theme:domestic_chip", "sw2:elec_chem", "substitute", +1, 0.86, 0, 0.90),
		e("theme:domestic_chip", "sw2:special_equip", "substitute", +1, 0.84, 0, 0.90),
		e("theme:domestic_chip", "sw2:software_dev", "substitute", +1, 0.76, 1, 0.85),

		e("theme:solid_state_battery", "sw2:battery", "tech_catalyst", +1, 0.90, 0, 0.94),
		e("theme:solid_state_battery", "sw2:chem_product", "demand_boost", +1, 0.80, 1, 0.86),
		e("theme:solid_state_battery", "sw2:special_equip", "capex_cycle", +1, 0.78, 1, 0.85),
		e("theme:solid_state_battery", "sw2:energy_metal", "demand_boost", +1, 0.72, 1, 0.82),

		e("theme:commercial_space", "sw2:defense_aerospace", "demand_boost", +1, 0.92, 0, 0.94),
		e("theme:commercial_space", "sw2:defense_elec", "demand_boost", +1, 0.84, 0, 0.88),
		e("theme:commercial_space", "sw2:comm_equip", "demand_boost", +1, 0.78, 1, 0.85),

		e("theme:huawei_ecosystem", "sw2:software_dev", "ecosystem_boost", +1, 0.88, 0, 0.92),
		e("theme:huawei_ecosystem", "sw2:it_service", "ecosystem_boost", +1, 0.84, 0, 0.88),
		e("theme:huawei_ecosystem", "sw2:consumer_elec", "ecosystem_boost", +1, 0.82, 0, 0.88),
		e("theme:huawei_ecosystem", "sw2:computer_equip", "ecosystem_boost", +1, 0.80, 0, 0.86),

		e("theme:central_soe_reform", "sw2:infra_construct", "valuation_reval", +1, 0.80, 0, 0.88),
		e("theme:central_soe_reform", "sw2:comm_service", "valuation_reval", +1, 0.82, 0, 0.88),
		e("theme:central_soe_reform", "sw2:oil_gas_extract", "valuation_reval", +1, 0.78, 0, 0.86),
		e("theme:central_soe_reform", "sw2:bank_state", "valuation_reval", +1, 0.76, 0, 0.86),
		e("theme:central_soe_reform", "sw2:defense_aviation", "asset_injection", +1, 0.75, 1, 0.84),
		e("theme:central_soe_reform", "sw2:securities", "ma_consolidation", +1, 0.82, 0, 0.88),

		e("theme:high_dividend_go_global", "sw2:construction_mach", "export_growth", +1, 0.80, 1, 0.86),
		e("theme:high_dividend_go_global", "sw2:grid_equip", "export_growth", +1, 0.84, 1, 0.88),
		e("theme:high_dividend_go_global", "sw2:white_goods", "export_growth", +1, 0.78, 1, 0.85),
		e("theme:high_dividend_go_global", "sw2:commercial_veh", "export_growth", +1, 0.76, 1, 0.84),
		e("theme:high_dividend_go_global", "sw2:rubber", "export_growth", +1, 0.74, 1, 0.82),

		// ── 7. Cross-Sector Cascade Edges (enabling rich 2nd/3rd hop chains) ──
		e("sw2:oil_gas_extract", "sw2:oilfield_service", "capex_cycle", +1, 0.80, 2, 0.88),
		e("sw2:oil_gas_extract", "style:dividend_low_vol", "cashflow_boost", +1, 0.65, 1, 0.82),
		e("sw2:real_estate_dev", "sw2:decor_construct", "demand_boost", +1, 0.74, 2, 0.84),
		e("sw2:real_estate_dev", "sw2:housing_construct", "demand_boost", +1, 0.78, 1, 0.86),
		e("sw2:real_estate_dev", "sw2:appliance_parts", "demand_boost", +1, 0.55, 3, 0.76),
		e("sw2:auto_oem", "sw2:auto_parts", "demand_boost", +1, 0.84, 1, 0.90),
		e("sw2:auto_oem", "sw2:battery", "demand_boost", +1, 0.80, 1, 0.88),
		e("sw2:auto_oem", "sw2:auto_service", "demand_boost", +1, 0.62, 2, 0.78),
		e("sw2:pv_equip", "sw2:grid_equip", "demand_boost", +1, 0.70, 2, 0.82),
		e("sw2:wind_equip", "sw2:grid_equip", "demand_boost", +1, 0.68, 2, 0.82),
		e("sw2:semiconductor", "sw2:special_equip", "capex_cycle", +1, 0.82, 1, 0.88),
		e("sw2:semiconductor", "sw2:elec_chem", "demand_boost", +1, 0.80, 1, 0.88),
		e("sw2:semiconductor", "style:tech_growth", "sector_drag", +1, 0.82, 0, 0.90),
		e("sw2:baijiu", "style:large_cap_core", "sector_drag", +1, 0.78, 0, 0.88),
		e("sw2:bank_state", "style:dividend_low_vol", "sector_drag", +1, 0.82, 0, 0.90),
		e("sw2:power_gen", "style:dividend_low_vol", "sector_drag", +1, 0.76, 0, 0.86),
		e("sw2:comm_service", "style:dividend_low_vol", "sector_drag", +1, 0.78, 0, 0.88),
		e("sw2:rail_highway", "style:dividend_low_vol", "sector_drag", +1, 0.74, 0, 0.85),
		e("sw2:publishing", "style:dividend_low_vol", "sector_drag", +1, 0.64, 0, 0.80),
		e("sw2:tourism_scenic", "sw2:hotel_catering", "demand_boost", +1, 0.82, 0, 0.88),
		e("sw2:tourism_scenic", "sw2:duty_free_chain", "demand_boost", +1, 0.76, 0, 0.85),
		e("sw2:tourism_scenic", "sw2:aviation_airport", "demand_boost", +1, 0.74, 0, 0.84),
		e("sw2:chem_pharma", "sw2:med_service", "capex_cycle", +1, 0.76, 2, 0.84),
		e("sw2:biopharma", "sw2:med_service", "capex_cycle", +1, 0.78, 2, 0.85),
		e("sw2:chem_pharma", "sw2:pharma_commerce", "demand_boost", +1, 0.62, 2, 0.78),
		e("sw2:cosmetics", "sw2:medical_beauty", "demand_boost", +1, 0.65, 1, 0.80),
		e("sw2:general_retail", "sw2:snack_food", "demand_boost", +1, 0.64, 1, 0.80),
		e("sw2:general_retail", "sw2:beverage_dairy", "demand_boost", +1, 0.62, 1, 0.78),
		e("sw2:internet_ecomm", "sw2:logistics", "demand_boost", +1, 0.78, 1, 0.86),
		e("sw2:internet_ecomm", "sw2:ad_marketing", "demand_boost", +1, 0.70, 1, 0.82),
		e("sw2:film_theater", "sw2:digital_media", "demand_boost", +1, 0.62, 1, 0.78),
	}
}
