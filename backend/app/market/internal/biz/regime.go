package biz

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/market"
)

// 内盘五态情绪常量（与 market_regime_snapshot.stage 口径一致）。
const (
	RegimeStageIce     = "ice"
	RegimeStageRecover = "recover"
	RegimeStageWarm    = "warm"
	RegimeStageHot     = "hot"
	RegimeStageFade    = "fade"
)

// 外盘/系统性冲击 Overlay 三态常量（与 market_regime_snapshot.overlay_state 口径一致）。
const (
	OverlayNormal      = "normal"
	OverlayRiskOff     = "risk_off"
	OverlayCrisisShock = "crisis_shock"
)

// 龙虎榜四维席位标签（与 lhb_seat_profiles.seat_tag 口径一致）。
const (
	SeatProfileInstitution = "institution"
	SeatProfileHotMoney    = "hot_money"
	SeatProfileQuant       = "quant"
	SeatProfileLasa        = "lasa"
)

var regimeStages = []string{
	RegimeStageIce,
	RegimeStageRecover,
	RegimeStageWarm,
	RegimeStageHot,
	RegimeStageFade,
}

// 5x5 A 股情绪周期 HMM 状态转移矩阵，行序为 [ice, recover, warm, hot, fade]。
// 强自维持 + 顺周期演化（ice -> recover -> warm -> hot -> fade -> ice），抑制硬阈值抖动。
var hmmTransition = [5][5]float64{
	// ice   recover warm  hot   fade
	{0.62, 0.26, 0.04, 0.01, 0.07}, // from ice
	{0.10, 0.54, 0.26, 0.04, 0.06}, // from recover
	{0.02, 0.12, 0.56, 0.20, 0.10}, // from warm
	{0.02, 0.04, 0.14, 0.56, 0.24}, // from hot
	{0.22, 0.14, 0.06, 0.03, 0.55}, // from fade
}

// StructuralScissors 4 大内盘结构剪刀差；任一输入缺失保持 nil（没取到 != 0）。
type StructuralScissors struct {
	// CSI300VsCSI2000 大小盘风格剪刀差（沪深300涨跌幅 - 中证2000涨跌幅，小数比率如 0.02=+2%）。
	CSI300VsCSI2000 *float64 `json:"csi300_vs_csi2000"`
	// DividendVsStar 红利 vs 科创50 剪刀差（小数比率）。
	DividendVsStar *float64 `json:"dividend_vs_star"`
	// Top3SectorHHI 前三板块成交凝聚度 / HHI 指数（0-1，区分真主线 vs 电风扇轮动）。
	Top3SectorHHI *float64 `json:"top3_sector_hhi"`
	// BroadETFVolSupport 宽基 ETF 异常放量托底倍数（当日成交量 / 近 5 日均量）。
	BroadETFVolSupport *float64 `json:"broad_etf_vol_support"`
}

// CrossAssetAlert 6 大跨资产相关性断裂告警明细。
type CrossAssetAlert struct {
	Code        string             `json:"code"`
	Title       string             `json:"title"`
	Severity    string             `json:"severity"` // warn / critical
	Implication string             `json:"implication"`
	Evidence    map[string]float64 `json:"evidence"`
}

// GRAIResult 海外全球风险偏好指数 GRAI 计算结果。
type GRAIResult struct {
	GRAIZScore       *float64           `json:"grai_zscore"`
	CNOffshoreZScore *float64           `json:"cn_offshore_zscore"`
	Buckets          map[string]float64 `json:"buckets,omitempty"`
	AssetZScores     map[string]float64 `json:"asset_zscores,omitempty"`
	Alerts           []CrossAssetAlert  `json:"cross_asset_alerts"`
}

// RegimeSnapshot 对应 ent 表 market_regime_snapshot 的业务视图。
// 所有可能缺失的读数均用指针表达（nil = NULL = 没取到）。
type RegimeSnapshot struct {
	AsOf               time.Time          `json:"as_of"`
	Stage              string             `json:"stage"`
	HmmProbs           map[string]float64 `json:"hmm_probs"`
	LimitUpCnt         *int               `json:"limit_up_cnt"`
	BrokenRate         *float64           `json:"broken_rate"`
	PrevLimitPremium   *float64           `json:"prev_limit_premium"`
	MaxStreak          *int               `json:"max_streak"`
	TurnoverCrowdP90   *float64           `json:"turnover_crowd_p90"`
	OverlayState       string             `json:"overlay_state"`
	GraiZscore         *float64           `json:"grai_zscore"`
	CnOffshoreZscore   *float64           `json:"cn_offshore_zscore"`
	StyleScissors      *float64           `json:"style_scissors"`
	StructuralScissors StructuralScissors `json:"structural_scissors"`
	GRAIBuckets        map[string]float64 `json:"grai_buckets,omitempty"`
	CrossAssetAlerts   []CrossAssetAlert  `json:"cross_asset_alerts"`
	SuggestedMaxPos    *float64           `json:"suggested_max_pos"`
	// Temperature 是市场温度（同刻滚动分位口径），读取时计算、不落库；历史不足时为 nil 或 available=false。
	Temperature *market.TemperaturePoint `json:"temperature,omitempty"`
}

// LhbSeatProfile 对应 ent 表 lhb_seat_profiles 的业务视图。
type LhbSeatProfile struct {
	SeatName     string    `json:"seat_name"`
	SeatTag      string    `json:"seat_tag"`
	WinRateT1    *float64  `json:"win_rate_t1"`
	AvgPremiumT1 *float64  `json:"avg_premium_t1"`
	SampleCnt    int       `json:"sample_cnt"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// InnerRegimeInput 内盘五态状态机的可空观测输入。
type InnerRegimeInput struct {
	LimitUpCnt       *int
	LimitDownCnt     *int
	BrokenRate       *float64 // 0..1
	PrevLimitPremium *float64 // 小数比率，如 0.03 = +3%
	MaxStreak        *int
	TurnoverCrowdP90 *float64 // 0..1
	AdvanceRatio     *float64 // 0..1
	// CountScale 是涨跌停家数在此刻通常已走完全天的比例（0..1）。发射分布的均值是收盘口径，
	// 09:35 的 20 只涨停直接代入会被判成冰点。0 表示不折算；SkipCounts 表示无从折算，家数不参与判断。
	CountScale float64
	SkipCounts bool
}

// ScissorsInput 4 大内盘结构剪刀差的原始输入。
type ScissorsInput struct {
	CSI300Pct      *float64  // 小数比率，如 0.01 = +1%
	CSI2000Pct     *float64  // 小数比率
	DividendPct    *float64  // 小数比率
	Star50Pct      *float64  // 小数比率
	SectorAmounts  []float64 // 各板块成交额（元）
	BroadETFVolRat []float64 // 各宽基 ETF 当日量 / 5日均量
}

// DualAxisInput 双轴状态机完整输入。
type DualAxisInput struct {
	AsOf           time.Time
	Inner          InnerRegimeInput
	Scissors       ScissorsInput
	OverseasSeries map[string][]float64 // 资产代码 -> 升序日收益率或水平变动序列（最新在末）
	GeoActScore    *float64             // 可选地缘实锤分（0-100），nil=未提供
}

func round4(v float64) float64 {
	return math.Round(v*1e4) / 1e4
}

func ptrFloat(v float64) *float64 {
	r := round4(v)
	return &r
}

func ptrInt(v int) *int {
	c := v
	return &c
}

func gaussKernel(x, mu, sigma float64) float64 {
	if sigma <= 0 {
		return 1
	}
	z := (x - mu) / sigma
	return math.Exp(-0.5 * z * z)
}

// ComputeInnerRegime 基于 5 态 HMM 前向滤波计算平滑后验概率与 MAP 状态。
// 缺失字段跳过（贡献中性似然 1.0），绝不把缺失当作 0 扭曲情绪判断。
func ComputeInnerRegime(in InnerRegimeInput, prevProbs map[string]float64) (string, map[string]float64) {
	var prior [5]float64
	var priorSum float64
	for i, st := range regimeStages {
		if prevProbs != nil {
			if p := prevProbs[st]; p > 0 && !math.IsNaN(p) && !math.IsInf(p, 0) {
				prior[i] = p
				priorSum += p
			}
		}
	}
	if priorSum <= 0 {
		for i := range prior {
			prior[i] = 0.2
		}
	} else {
		for i := range prior {
			prior[i] /= priorSum
		}
	}

	// 预测步：P(S_t = j | O_{1:t-1}) = sum_i P(S_{t-1}=i) * A[i][j]
	var pred [5]float64
	for j := 0; j < 5; j++ {
		var s float64
		for i := 0; i < 5; i++ {
			s += prior[i] * hmmTransition[i][j]
		}
		pred[j] = s
	}

	// 各状态在可观测微结构特征上的中心与标准差（ice, recover, warm, hot, fade）
	upMu := [5]float64{15, 38, 62, 105, 35}
	upSig := [5]float64{15, 16, 20, 30, 18}

	downMu := [5]float64{45, 12, 5, 4, 24}
	downSig := [5]float64{22, 10, 6, 6, 15}

	brokenMu := [5]float64{0.46, 0.30, 0.22, 0.16, 0.48}
	brokenSig := [5]float64{0.15, 0.10, 0.08, 0.08, 0.12}

	premMu := [5]float64{-0.035, 0.004, 0.020, 0.045, -0.015}
	premSig := [5]float64{0.020, 0.014, 0.014, 0.020, 0.018}

	streakMu := [5]float64{2.0, 3.2, 4.5, 7.0, 3.5}
	streakSig := [5]float64{1.2, 1.2, 1.4, 2.0, 1.5}

	advMu := [5]float64{0.20, 0.48, 0.65, 0.78, 0.32}
	advSig := [5]float64{0.14, 0.12, 0.12, 0.14, 0.14}

	crowdMu := [5]float64{0.35, 0.52, 0.68, 0.85, 0.88}
	crowdSig := [5]float64{0.20, 0.18, 0.16, 0.14, 0.14}

	atClose := func(n int) float64 {
		if in.CountScale > 0 && in.CountScale < 1 {
			return float64(n) / in.CountScale
		}
		return float64(n)
	}
	var post [5]float64
	var postSum float64
	for j := 0; j < 5; j++ {
		ll := 1.0
		if in.LimitUpCnt != nil && !in.SkipCounts {
			ll *= gaussKernel(atClose(*in.LimitUpCnt), upMu[j], upSig[j])
		}
		if in.LimitDownCnt != nil && !in.SkipCounts {
			ll *= gaussKernel(atClose(*in.LimitDownCnt), downMu[j], downSig[j])
		}
		if in.BrokenRate != nil {
			ll *= gaussKernel(*in.BrokenRate, brokenMu[j], brokenSig[j])
		}
		if in.PrevLimitPremium != nil {
			ll *= gaussKernel(*in.PrevLimitPremium, premMu[j], premSig[j])
		}
		if in.MaxStreak != nil {
			ll *= gaussKernel(float64(*in.MaxStreak), streakMu[j], streakSig[j])
		}
		if in.AdvanceRatio != nil {
			ll *= gaussKernel(*in.AdvanceRatio, advMu[j], advSig[j])
		}
		if in.TurnoverCrowdP90 != nil {
			ll *= gaussKernel(*in.TurnoverCrowdP90, crowdMu[j], crowdSig[j])
		}
		// 防下溢地板
		if ll < 1e-12 {
			ll = 1e-12
		}
		post[j] = pred[j] * ll
		postSum += post[j]
	}

	probs := make(map[string]float64, 5)
	bestIdx := 1 // 无任何信息时默认回落 recover 温和态
	bestVal := -1.0
	for j, st := range regimeStages {
		p := 0.2
		if postSum > 0 {
			p = post[j] / postSum
		}
		probs[st] = round4(p)
		if p > bestVal {
			bestVal = p
			bestIdx = j
		}
	}
	return regimeStages[bestIdx], probs
}

// ComputeStructuralScissors 计算 4 大内盘结构剪刀差；输入缺失对应字段保持 nil。
func ComputeStructuralScissors(in ScissorsInput) StructuralScissors {
	var out StructuralScissors
	if in.CSI300Pct != nil && in.CSI2000Pct != nil {
		out.CSI300VsCSI2000 = ptrFloat(*in.CSI300Pct - *in.CSI2000Pct)
	}
	if in.DividendPct != nil && in.Star50Pct != nil {
		out.DividendVsStar = ptrFloat(*in.DividendPct - *in.Star50Pct)
	}
	// Top-3 板块成交额 Herfindahl 凝聚度：将所有正成交额板块按成交占比平方求和，同时反映头部 3 板块聚集度。
	var pos []float64
	var total float64
	for _, amt := range in.SectorAmounts {
		if amt > 0 && !math.IsNaN(amt) && !math.IsInf(amt, 0) {
			pos = append(pos, amt)
			total += amt
		}
	}
	if len(pos) >= 3 && total > 0 {
		sort.Slice(pos, func(i, j int) bool { return pos[i] > pos[j] })
		var hhi float64
		for i := 0; i < 3; i++ {
			share := pos[i] / total
			hhi += share * share
		}
		out.Top3SectorHHI = ptrFloat(hhi)
	}
	// 宽基 ETF 放量托底均值
	var volSum float64
	var volN int
	for _, r := range in.BroadETFVolRat {
		if r > 0 && !math.IsNaN(r) && !math.IsInf(r, 0) {
			volSum += r
			volN++
		}
	}
	if volN > 0 {
		out.BroadETFVolSupport = ptrFloat(volSum / float64(volN))
	}
	return out
}

// canonicalOverseasCode 把多源外围标的代码归一到标准资产键。
func canonicalOverseasCode(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "^")
	switch s {
	case "VIX", "CBOE_VIX", "VIX.GI":
		return "VIX"
	case "MOVE", "BOND_VIX", "MOVE.GI":
		return "MOVE"
	case "US10Y", "TNX", "US10YT", "USGG10YR":
		return "US10Y"
	case "DXY", "DX", "DX-Y.NYB", "USDX", "UDI":
		return "DXY"
	case "USDCNH", "CNH", "CNH=X", "USDCNY":
		return "USDCNH"
	case "A50", "XIN9", "FTSE_A50", "CN00Y":
		return "A50"
	case "HXC", "PGJ", "NASDAQ_GOLDEN_DRAGON":
		return "HXC"
	case "HSTECH", "HKTECH", "3033.HK":
		return "HSTECH"
	case "OIL", "CL", "WTI", "BRENT", "BZ", "CL=F":
		return "OIL"
	case "GOLD", "XAU", "GC", "GC=F", "COMEX_GOLD":
		return "GOLD"
	case "COPPER", "HG", "HG=F", "LME_CU":
		return "COPPER"
	case "COPPER_GOLD", "CU_AU":
		return "COPPER_GOLD"
	case "SCFI", "CCFI", "BDI":
		return "SCFI"
	case "NDX", "IXIC", "QQQ", "SOX", "SPX", "GSPC", "US_TECH":
		return "US_TECH"
	default:
		return s
	}
}

// rollingZScore 对时间升序序列计算最新点的 20-60 日 Z-Score。
// 样本不足 5 个或标准差近乎为 0 时返回 (0, false)（没取到 != 0）。
func rollingZScore(vals []float64) (float64, bool) {
	clean := make([]float64, 0, len(vals))
	for _, v := range vals {
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			clean = append(clean, v)
		}
	}
	if len(clean) < 5 {
		return 0, false
	}
	if len(clean) > 60 {
		clean = clean[len(clean)-60:]
	}
	latest := clean[len(clean)-1]
	hist := clean[:len(clean)-1]
	if len(hist) < 4 {
		return 0, false
	}
	var sum float64
	for _, v := range hist {
		sum += v
	}
	mean := sum / float64(len(hist))
	var sq float64
	for _, v := range hist {
		d := v - mean
		sq += d * d
	}
	std := math.Sqrt(sq / float64(len(hist)))
	if std < 1e-9 {
		return 0, false
	}
	z := (latest - mean) / std
	if z > 6 {
		z = 6
	} else if z < -6 {
		z = -6
	}
	return round4(z), true
}

type bucketAsset struct {
	code string
	sign float64 // +1 表示上涨=风险偏好上升，-1 表示上涨=风险厌恶上升
}

var graiBucketDefs = []struct {
	name   string
	weight float64
	assets []bucketAsset
}{
	{
		name:   "vol_panic",
		weight: 0.30,
		assets: []bucketAsset{
			{code: "VIX", sign: -1},
			{code: "MOVE", sign: -1},
		},
	},
	{
		name:   "rates_usd",
		weight: 0.20,
		assets: []bucketAsset{
			{code: "US10Y", sign: -1},
			{code: "DXY", sign: -1},
		},
	},
	{
		name:   "cn_offshore",
		weight: 0.30,
		assets: []bucketAsset{
			{code: "USDCNH", sign: -1},
			{code: "A50", sign: +1},
			{code: "HXC", sign: +1},
			{code: "HSTECH", sign: +1},
		},
	},
	{
		name:   "commodities_geo",
		weight: 0.20,
		assets: []bucketAsset{
			{code: "OIL", sign: -1},
			{code: "GOLD", sign: -1},
			{code: "COPPER_GOLD", sign: +1},
			{code: "SCFI", sign: -1},
		},
	},
}

// ComputeGRAI 计算 4 大外围资产桶的全球风险偏好指数 GRAI Z-Score 及 6 大跨资产相关性断裂告警。
// 严格遵守「没取到 != 0」：任一资产样本不足即跳过，绝不补 0；所有桶均缺数时 GRAIZScore = nil。
func ComputeGRAI(rawSeries map[string][]float64) GRAIResult {
	res := GRAIResult{
		Buckets:      map[string]float64{},
		AssetZScores: map[string]float64{},
		Alerts:       []CrossAssetAlert{},
	}
	// 1. 归一化资产代码并计算各资产原始 Z-Score（正值=该资产当日相对历史显著上升）
	canon := make(map[string][]float64, len(rawSeries))
	// 同类资产（NDX、SPX、SOX 都归 US_TECH）长度相同时按代码取第一个。直接遍历 map 会让同一输入时而用这个时而用那个。
	raws := make([]string, 0, len(rawSeries))
	for k := range rawSeries {
		raws = append(raws, k)
	}
	sort.Strings(raws)
	for _, k := range raws {
		seq := rawSeries[k]
		ck := canonicalOverseasCode(k)
		if existing, ok := canon[ck]; !ok || len(seq) > len(existing) {
			canon[ck] = seq
		}
	}
	for code, seq := range canon {
		if z, ok := rollingZScore(seq); ok {
			res.AssetZScores[code] = z
		}
	}
	// 若无直接 COPPER_GOLD 序列但同时有 COPPER 与 GOLD，由二者 Z-Score 差派生铜金比信号
	if _, hasCG := res.AssetZScores["COPPER_GOLD"]; !hasCG {
		cu, okCu := res.AssetZScores["COPPER"]
		au, okAu := res.AssetZScores["GOLD"]
		if okCu && okAu {
			res.AssetZScores["COPPER_GOLD"] = round4((cu - au) / math.Sqrt2)
		}
	}

	// 2. 4 大资产桶加权聚合
	var weightedSum, weightTotal float64
	for _, b := range graiBucketDefs {
		var sum float64
		var cnt int
		for _, a := range b.assets {
			if z, ok := res.AssetZScores[a.code]; ok {
				sum += a.sign * z
				cnt++
			}
		}
		if cnt == 0 {
			continue
		}
		score := round4(sum / float64(cnt))
		res.Buckets[b.name] = score
		weightedSum += score * b.weight
		weightTotal += b.weight
	}
	if weightTotal > 0 {
		res.GRAIZScore = ptrFloat(weightedSum / weightTotal)
	}
	if cn, ok := res.Buckets["cn_offshore"]; ok {
		res.CNOffshoreZScore = ptrFloat(cn)
	}

	// 3. 检测 6 大跨资产相关性断裂告警（仅当对偶两端均有真实读数时触发）
	res.Alerts = detectCrossAssetBreakdowns(res.AssetZScores, res.CNOffshoreZScore)
	return res
}

// detectCrossAssetBreakdowns 实现 6 大跨资产相关性断裂检测器。
func detectCrossAssetBreakdowns(z map[string]float64, cnOffshore *float64) []CrossAssetAlert {
	alerts := make([]CrossAssetAlert, 0, 6)

	// 1. 黄金 + 实际利率/美债利率同涨 = 主权信用 / 滞胀冲击
	if zGold, okG := z["GOLD"]; okG {
		if zRate, okR := z["US10Y"]; okR && zGold >= 1.2 && zRate >= 1.2 {
			alerts = append(alerts, CrossAssetAlert{
				Code:        "gold_real_rate_co_surge",
				Title:       "黄金与美债利率同涨",
				Severity:    "critical",
				Implication: "主权信用担忧或滞胀定价，股债双杀风险上升",
				Evidence:    map[string]float64{"gold_z": zGold, "us10y_z": zRate},
			})
		}
	}

	// 2. 原油涨 + 铜跌（或铜金比骤降）= 纯供给冲击 + 衰退
	if zOil, okO := z["OIL"]; okO && zOil >= 1.2 {
		zCu, okCu := z["COPPER"]
		zCG, okCG := z["COPPER_GOLD"]
		if (okCu && zCu <= -1.0) || (okCG && zCG <= -1.2) {
			ev := map[string]float64{"oil_z": zOil}
			if okCu {
				ev["copper_z"] = zCu
			}
			if okCG {
				ev["copper_gold_z"] = zCG
			}
			sev := "warn"
			if zOil >= 2.0 && ((okCu && zCu <= -1.5) || (okCG && zCG <= -1.8)) {
				sev = "critical"
			}
			alerts = append(alerts, CrossAssetAlert{
				Code:        "oil_up_copper_down",
				Title:       "原油上涨与铜价走弱背离",
				Severity:    sev,
				Implication: "纯供给冲击叠加需求衰退预期，压制制造业与成长估值",
				Evidence:    ev,
			})
		}
	}

	// 3. 美股科技涨 + A50/离岸人民币跌 = 针对性脱钩风险
	if zUS, okUS := z["US_TECH"]; okUS && zUS >= 0.8 {
		zA50, okA50 := z["A50"]
		zCNH, okCNH := z["USDCNH"]
		hitA50 := okA50 && zA50 <= -1.0
		hitCNH := okCNH && zCNH >= 1.0
		hitOff := cnOffshore != nil && *cnOffshore <= -1.2
		if hitA50 || hitCNH || hitOff {
			ev := map[string]float64{"us_tech_z": zUS}
			if okA50 {
				ev["a50_z"] = zA50
			}
			if okCNH {
				ev["usdcnh_z"] = zCNH
			}
			if cnOffshore != nil {
				ev["cn_offshore_z"] = *cnOffshore
			}
			alerts = append(alerts, CrossAssetAlert{
				Code:        "us_tech_up_cn_offshore_down",
				Title:       "美股科技走强与 A50/离岸人民币背离",
				Severity:    "warn",
				Implication: "针对性脱钩与外资流出压力，警惕北向与权重抛压",
				Evidence:    ev,
			})
		}
	}

	// 4. 美元走弱 + 离岸人民币逆势贬值 = 内生资本外流 / 关税摩擦压力
	if zDXY, okD := z["DXY"]; okD && zDXY <= -0.8 {
		if zCNH, okC := z["USDCNH"]; okC && zCNH >= 1.0 {
			alerts = append(alerts, CrossAssetAlert{
				Code:        "dxy_down_cnh_weak",
				Title:       "美元走弱但离岸人民币逆势贬值",
				Severity:    "warn",
				Implication: "非美元驱动的汇率承压，反映关税或资本外流摩擦",
				Evidence:    map[string]float64{"dxy_z": zDXY, "usdcnh_z": zCNH},
			})
		}
	}

	// 5. 债市恐慌 MOVE 飙升 + 股市 VIX 钝化 = 隐性流动性断裂前兆
	if zMove, okM := z["MOVE"]; okM && zMove >= 1.5 {
		if zVix, okV := z["VIX"]; okV && zVix <= 0.3 {
			alerts = append(alerts, CrossAssetAlert{
				Code:        "bond_vol_equity_calm_divergence",
				Title:       "美债波动率 MOVE 飙升而 VIX 滞后钝化",
				Severity:    "warn",
				Implication: "固定收益流动性压力先行暴露，权益市场存在补跌风险",
				Evidence:    map[string]float64{"move_z": zMove, "vix_z": zVix},
			})
		}
	}

	// 6. 航运运价 SCFI + 原油同步飙升 = 地缘咽喉封锁与输入性冲击
	if zScfi, okS := z["SCFI"]; okS && zScfi >= 1.5 {
		if zOil, okO := z["OIL"]; okO && zOil >= 1.2 {
			alerts = append(alerts, CrossAssetAlert{
				Code:        "freight_oil_spike_risk_off",
				Title:       "航运运价 SCFI 与原油同步飙升",
				Severity:    "critical",
				Implication: "地缘咽喉封锁与供应链中断升级，触发风险偏好收缩",
				Evidence:    map[string]float64{"scfi_z": zScfi, "oil_z": zOil},
			})
		}
	}

	return alerts
}

// ClassifyOverlayAndMaxPos 按双轴正交状态机规则判定外盘/系统性冲击 Overlay 与建议最大仓位上限。
func ClassifyOverlayAndMaxPos(stage string, limitDownCnt *int, styleScissors *float64, geoActScore *float64, grai GRAIResult) (string, *float64) {
	critCount := 0
	for _, a := range grai.Alerts {
		if a.Severity == "critical" {
			critCount++
		}
	}

	overlay := OverlayNormal
	microStampede := limitDownCnt != nil && *limitDownCnt >= 50 && (styleScissors == nil || *styleScissors >= 0.02 || *limitDownCnt >= 60)
	geoShock := geoActScore != nil && *geoActScore >= 85
	extremeGRAI := grai.GRAIZScore != nil && *grai.GRAIZScore <= -2.5

	switch {
	case microStampede || geoShock || extremeGRAI || critCount >= 2:
		overlay = OverlayCrisisShock
	case (grai.GRAIZScore != nil && *grai.GRAIZScore <= -1.5) ||
		(grai.CNOffshoreZScore != nil && *grai.CNOffshoreZScore <= -1.5) ||
		critCount >= 1 || len(grai.Alerts) >= 2:
		overlay = OverlayRiskOff
	default:
		overlay = OverlayNormal
	}

	baseCap := map[string]float64{
		RegimeStageHot:     0.80,
		RegimeStageWarm:    0.90,
		RegimeStageRecover: 0.60,
		RegimeStageFade:    0.30,
		RegimeStageIce:     0.25,
	}[stage]
	if baseCap == 0 {
		baseCap = 0.50
	}

	pos := baseCap
	switch overlay {
	case OverlayRiskOff:
		pos = math.Min(baseCap*0.65, 0.50)
	case OverlayCrisisShock:
		pos = math.Min(baseCap*0.35, 0.20)
	}
	if pos < 0 {
		pos = 0
	}
	if pos > 1 {
		pos = 1
	}
	return overlay, ptrFloat(pos)
}

// ComputeDualAxisRegime 汇总内盘五态 HMM、4 大结构剪刀差、海外 GRAI 与 6 大跨资产告警，产出双轴权威快照。
func ComputeDualAxisRegime(in DualAxisInput, prevProbs map[string]float64) RegimeSnapshot {
	stage, probs := ComputeInnerRegime(in.Inner, prevProbs)
	scissors := ComputeStructuralScissors(in.Scissors)
	grai := ComputeGRAI(in.OverseasSeries)
	overlay, maxPos := ClassifyOverlayAndMaxPos(stage, in.Inner.LimitDownCnt, scissors.CSI300VsCSI2000, in.GeoActScore, grai)

	asOf := in.AsOf
	if asOf.IsZero() {
		asOf = time.Now()
	}
	return RegimeSnapshot{
		AsOf:               asOf,
		Stage:              stage,
		HmmProbs:           probs,
		LimitUpCnt:         in.Inner.LimitUpCnt,
		BrokenRate:         in.Inner.BrokenRate,
		PrevLimitPremium:   in.Inner.PrevLimitPremium,
		MaxStreak:          in.Inner.MaxStreak,
		TurnoverCrowdP90:   in.Inner.TurnoverCrowdP90,
		OverlayState:       overlay,
		GraiZscore:         grai.GRAIZScore,
		CnOffshoreZscore:   grai.CNOffshoreZScore,
		StyleScissors:      scissors.CSI300VsCSI2000,
		StructuralScissors: scissors,
		GRAIBuckets:        grai.Buckets,
		CrossAssetAlerts:   grai.Alerts,
		SuggestedMaxPos:    maxPos,
	}
}

// ClassifySeatTag 根据席位标签表与名称特征判定四维席位标签（institution / hot_money / quant / lasa）。
func ClassifySeatTag(seatName string, knownTag string) string {
	switch strings.ToLower(strings.TrimSpace(knownTag)) {
	case SeatProfileInstitution, "inst", "north":
		return SeatProfileInstitution
	case SeatProfileQuant:
		return SeatProfileQuant
	case SeatProfileLasa:
		return SeatProfileLasa
	case SeatProfileHotMoney, "hot":
		return SeatProfileHotMoney
	}
	name := strings.TrimSpace(seatName)
	switch {
	case strings.Contains(name, "机构专用") || strings.Contains(name, "沪股通专用") || strings.Contains(name, "深股通专用"):
		return SeatProfileInstitution
	case strings.Contains(name, "拉萨"):
		return SeatProfileLasa
	case strings.Contains(name, "量化") || strings.Contains(name, "中金上海分公司") ||
		strings.Contains(name, "中国国际金融股份有限公司上海分公司") ||
		strings.Contains(name, "华鑫证券有限责任公司上海分公司") ||
		strings.Contains(name, "瑞银证券"):
		return SeatProfileQuant
	default:
		return SeatProfileHotMoney
	}
}

// overseasMaxLag 是外围序列最后一个交易日允许落后的最大自然日。
const overseasMaxLag = 10 * 24 * time.Hour

/* ---------- Usecase 编排：双轴 Regime 快照与龙虎榜四维席位画像 ---------- */

var (
	styleSymbols = []string{
		"000300.SH", // 沪深300
		"932000.CSI",
		"399303.SZ", // 国证2000 兜底代理
		"000922.CSI",
		"000015.SH", // 上证红利 兜底代理
		"000688.SH", // 科创50
	}
	broadETFSymbols = []string{
		"510300.SH", // 沪深300ETF
		"510050.SH", // 上证50ETF
		"510500.SH", // 中证500ETF
		"159915.SZ", // 创业板ETF
	}
)

// ComputeAndSaveRegime 采集内盘情绪、结构剪刀差与 60 日外围序列，计算双轴状态机并持久化到 market_regime_snapshot。
func (u *Usecase) ComputeAndSaveRegime(ctx context.Context, now time.Time) (RegimeSnapshot, error) {
	if now.IsZero() {
		now = time.Now()
	}
	snap, hasInput, err := u.buildRegimeSnapshot(ctx, now)
	if err != nil {
		return RegimeSnapshot{}, err
	}
	if !hasInput {
		return snap, nil
	}
	if err := u.repo.SaveRegimeSnapshot(ctx, snap); err != nil {
		return RegimeSnapshot{}, err
	}
	return snap, nil
}

// LatestRegime 返回最新的双轴市场状态快照。优先读 market_regime_snapshot；库空时尝试实时计算。
// 若库与实时引擎均无输入，返回 (nil, nil)（没取到 != 0）。
func (u *Usecase) LatestRegime(ctx context.Context) (*RegimeSnapshot, error) {
	stored, err := u.repo.LatestRegimeSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	if stored != nil {
		stored.Temperature = u.LatestTemperature(ctx, time.Now())
		return stored, nil
	}
	live, hasInput, err := u.buildRegimeSnapshot(ctx, time.Now())
	if err != nil {
		return nil, err
	}
	if !hasInput {
		return nil, nil
	}
	return &live, nil
}

// RegimeHistory 按时间窗口读取历史双轴状态快照（as_of 倒序）。
func (u *Usecase) RegimeHistory(ctx context.Context, from, to time.Time, limit int) ([]RegimeSnapshot, error) {
	if limit <= 0 {
		limit = 60
	}
	if limit > 500 {
		limit = 500
	}
	return u.repo.RegimeHistory(ctx, from, to, limit)
}

// ListLhbSeatProfiles 查询龙虎榜四维席位画像（可按 seat_tag 过滤）。
func (u *Usecase) ListLhbSeatProfiles(ctx context.Context, tag string, limit int) ([]LhbSeatProfile, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	return u.repo.ListLhbSeatProfiles(ctx, strings.ToLower(strings.TrimSpace(tag)), limit)
}

// SyncLhbSeatProfiles 将滚动席位统计同步到 lhb_seat_profiles 表（样本 < 3 时胜率与溢价留 NULL）。
func (u *Usecase) SyncLhbSeatProfiles(ctx context.Context, now time.Time, stats []SeatStatRow) error {
	if len(stats) == 0 {
		return nil
	}
	tags, _ := u.repo.SeatTags(ctx)
	profiles := make([]LhbSeatProfile, 0, len(stats))
	for _, st := range stats {
		var winT1, avgT1 *float64
		if st.Sample >= 3 {
			winT1 = st.WinRateT1
			avgT1 = st.AvgRetT1
		}
		profiles = append(profiles, LhbSeatProfile{
			SeatName:     st.Seat,
			SeatTag:      ClassifySeatTag(st.Seat, tags[st.Seat]),
			WinRateT1:    winT1,
			AvgPremiumT1: avgT1,
			SampleCnt:    st.Sample,
			UpdatedAt:    now,
		})
	}
	return u.repo.SaveLhbSeatProfiles(ctx, profiles)
}

func (u *Usecase) buildRegimeSnapshot(ctx context.Context, now time.Time) (RegimeSnapshot, bool, error) {
	day := market.DateOf(now)
	var prevProbs map[string]float64
	// 转移矩阵是按交易日标定的，先验必须取上一交易日最后一次后验。拿当天上一个检查点当先验，
	// 等于一天推进七次、把同一份涨停数据反复当成新证据，后验会被推到接近 0 或 1。
	if prev, err := u.repo.RegimeHistory(ctx, time.Time{}, day.Add(-time.Nanosecond), 1); err == nil && len(prev) > 0 {
		prevProbs = prev[0].HmmProbs
	}

	var inner InnerRegimeInput
	hasInput := false

	// 1. 内盘情绪截面（优先内存引擎，否则读当日最新落库 sentiment）
	var sent market.Sentiment
	var sentOK bool
	if eng := u.Engine(); eng != nil && sameDate(eng.Day(), day) {
		sent = eng.Sentiment(now)
		if sent.Advance+sent.Decline+sent.Flat > 0 || sent.UpCount > 0 || sent.DownCount > 0 {
			sentOK = true
		}
	}
	if !sentOK {
		if s, ok, err := u.repo.SentimentAt(ctx, day, now); err == nil && ok {
			sent, sentOK = s, true
		}
	}
	if sentOK {
		hasInput = true
		inner.LimitUpCnt = ptrInt(sent.UpCount)
		inner.LimitDownCnt = ptrInt(sent.DownCount)
		if sent.UpCount+sent.BrokenCount > 0 {
			inner.BrokenRate = ptrFloat(sent.BrokenRate)
		}
		if sent.MaxHeight > 0 {
			inner.MaxStreak = ptrInt(sent.MaxHeight)
		}
		// market.Sentiment.ProfitEffect 为百分比（如 2.5 表示 +2.5%），换算为小数比率
		if sent.ProfitEffect != 0 || sent.ProfitSample > 0 {
			inner.PrevLimitPremium = ptrFloat(sent.ProfitEffect / 100.0)
		}
		if tot := sent.Advance + sent.Decline + sent.Flat; tot > 0 {
			inner.AdvanceRatio = ptrFloat(float64(sent.Advance) / float64(tot))
		}
	}

	// 若当日 limit_premium 已有实算溢价，用实算口径覆盖
	if premRows, err := u.repo.PremiumRows(ctx, day); err == nil && len(premRows) > 0 {
		hasInput = true
		var sum float64
		var cnt, closed int
		for _, r := range premRows {
			if r.AsOf.After(now) {
				continue // 比截面时刻更晚才算出来的行
			}
			r = premiumRow(r) // 旧行的负溢价没有落库，一律由价格重算
			if r.HasClose {
				sum += r.ClosePremium
				closed++
				cnt++
			} else if r.Open > 0 && r.BaseClose > 0 {
				sum += r.OpenPremium
				cnt++
			}
		}
		// 盘中这张表只有 09:27 的开盘溢价。已经有实时赚钱效应时不能用它覆盖，
		// 否则高开低走的日子到 14:30 看到的仍是早盘的高溢价。
		if cnt > 0 && (closed > 0 || inner.PrevLimitPremium == nil) {
			inner.PrevLimitPremium = ptrFloat(sum / float64(cnt))
		}
	}
	if sentOK {
		inner.CountScale, inner.SkipCounts = u.limitCountScale(ctx, now)
	}

	// 2. 板块成交凝聚度 + 拥挤度 P90
	var scissorsIn ScissorsInput
	if heat := u.SectorHeatLive(now); len(heat) > 0 {
		hasInput = true
		for _, h := range heat {
			if h.Amount > 0 {
				scissorsIn.SectorAmounts = append(scissorsIn.SectorAmounts, h.Amount)
			}
		}
	} else if heatRows, err := u.repo.SectorHeatAt(ctx, day, now, 50); err == nil && len(heatRows) > 0 {
		hasInput = true
		for _, h := range heatRows {
			if h.Amount > 0 {
				scissorsIn.SectorAmounts = append(scissorsIn.SectorAmounts, h.Amount)
			}
		}
	}
	if len(scissorsIn.SectorAmounts) >= 10 {
		sorted := append([]float64(nil), scissorsIn.SectorAmounts...)
		sort.Float64s(sorted)
		var tot float64
		for _, v := range sorted {
			tot += v
		}
		if tot > 0 {
			// P90 分位板块占均值的拥挤度归一化（裁剪到 0..1）
			p90 := sorted[int(float64(len(sorted)-1)*0.9)]
			avg := tot / float64(len(sorted))
			if avg > 0 {
				crowd := math.Min(1.0, (p90/avg)/5.0)
				inner.TurnoverCrowdP90 = ptrFloat(crowd)
			}
		}
	}

	// 3. 指数风格剪刀差 & 宽基 ETF 放量托底（盘中优先读 Redis 实时快照，缺失时回退 1d 批量日线）
	allSyms := append(append([]string(nil), styleSymbols...), broadETFSymbols...)
	liveSnaps := map[string]market.Snapshot{}
	if u.snaps != nil {
		if snaps, serr := u.snaps.GetMany(ctx, allSyms); serr == nil {
			for _, sp := range snaps {
				if sameDate(sp.Time, day) && !sp.ExpiredInSession(now, u.cfg.StaleAfter) {
					liveSnaps[sp.Symbol] = sp
				}
			}
		}
	}
	barsBySym, _ := u.repo.BarsMulti(ctx, allSyms, "1d", day.AddDate(0, 0, -20), now)
	if len(liveSnaps) > 0 || len(barsBySym) > 0 {
		pctOf := func(codes ...string) *float64 {
			// 优先实时快照（避免盘中 Checkpoint 风格剪刀差滞后为 T-1 收盘值）
			for _, code := range codes {
				if sp, ok := liveSnaps[code]; ok && sp.Last > 0 && sp.PreClose > 0 {
					return ptrFloat((sp.Last - sp.PreClose) / sp.PreClose)
				}
			}
			for _, code := range codes {
				bars := barsBySym[code]
				if len(bars) == 0 {
					continue
				}
				last := bars[len(bars)-1]
				if !sameDate(last.Time, day) {
					continue // 昨天的涨跌幅不能标成今天的
				}
				pre := last.PreClose
				if pre <= 0 && len(bars) >= 2 {
					pre = bars[len(bars)-2].Close
				}
				if pre > 0 && last.Close > 0 {
					return ptrFloat((last.Close - pre) / pre)
				}
			}
			return nil
		}
		scissorsIn.CSI300Pct = pctOf("000300.SH")
		scissorsIn.CSI2000Pct = pctOf("932000.CSI", "399303.SZ")
		scissorsIn.DividendPct = pctOf("000922.CSI", "000015.SH")
		scissorsIn.Star50Pct = pctOf("000688.SH")

		elap := elapsedMinutes(now)
		for _, etf := range broadETFSymbols {
			bars := barsBySym[etf]
			// 优先用当日实时快照成交量对比前 5 个已收盘交易日均量（盘中按已开盘分钟数折算量比）
			if sp, ok := liveSnaps[etf]; ok && sp.Volume > 0 && len(bars) >= 5 {
				var sum float64
				cnt := 0
				for i := len(bars) - 1; i >= 0 && cnt < 5; i-- {
					if sameDate(bars[i].Time, day) {
						continue
					}
					if bars[i].Volume <= 0 {
						cnt = -1
						break
					}
					sum += float64(bars[i].Volume)
					cnt++
				}
				if cnt == 5 && sum > 0 {
					avg5 := sum / 5.0
					pace := float64(market.BarsPerDay)
					if elap > 0 && elap < market.BarsPerDay {
						pace = float64(elap)
					}
					expectedVol := avg5 * (pace / float64(market.BarsPerDay))
					if expectedVol > 0 {
						scissorsIn.BroadETFVolRat = append(scissorsIn.BroadETFVolRat, float64(sp.Volume)/expectedVol)
						continue
					}
				}
			}
			if len(bars) < 6 {
				continue
			}
			lastVol := float64(bars[len(bars)-1].Volume)
			if lastVol <= 0 {
				continue
			}
			var sum float64
			valid := true
			for _, b := range bars[len(bars)-6 : len(bars)-1] {
				if b.Volume <= 0 {
					valid = false
					break
				}
				sum += float64(b.Volume)
			}
			if valid && sum > 0 {
				scissorsIn.BroadETFVolRat = append(scissorsIn.BroadETFVolRat, lastVol/(sum/5.0))
			}
		}
	}

	// 4. 外围 60 日序列（用于 GRAI Z-Score 与 6 大跨资产断裂告警）
	overseasSeries := map[string][]float64{}
	if quotes, err := u.repo.OverseasQuotes(ctx, day.AddDate(0, 0, -100)); err == nil && len(quotes) > 0 {
		hasInput = true
		byCode := map[string][]market.Quote{}
		for _, q := range quotes {
			if q.AsOf.After(now) {
				continue
			}
			byCode[q.Code] = append(byCode[q.Code], q)
		}
		for code, list := range byCode {
			sort.Slice(list, func(i, j int) bool { return list[i].TradeDate.Before(list[j].TradeDate) })
			// 停更的标的不能拿几周前的最后一跳当今天的外围状态。10 天容得下周频的运价和各地长假。
			if day.Sub(list[len(list)-1].TradeDate) > overseasMaxLag {
				continue
			}
			var seq []float64
			for i, q := range list {
				if q.PctChg != nil {
					seq = append(seq, *q.PctChg)
				} else if q.Close != nil && i > 0 && list[i-1].Close != nil && *list[i-1].Close > 0 {
					seq = append(seq, (*q.Close-*list[i-1].Close)/(*list[i-1].Close)*100.0)
				}
			}
			if len(seq) > 0 {
				overseasSeries[code] = seq
			}
		}
	}

	snap := ComputeDualAxisRegime(DualAxisInput{
		AsOf:           now,
		Inner:          inner,
		Scissors:       scissorsIn,
		OverseasSeries: overseasSeries,
	}, prevProbs)
	return snap, hasInput, nil
}
