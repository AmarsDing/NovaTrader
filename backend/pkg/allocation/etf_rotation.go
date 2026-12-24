package allocation

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// ETFAssetClass 标识免印花税 ETF 轮动池中的资产类别。
type ETFAssetClass string

const (
	ETFAssetEquityCN          ETFAssetClass = "equity_cn"
	ETFAssetEquityCNDefensive ETFAssetClass = "equity_cn_defensive"
	ETFAssetEquityGlobal      ETFAssetClass = "equity_global"
	ETFAssetCommodityGold     ETFAssetClass = "commodity_gold"
	ETFAssetBondRate          ETFAssetClass = "bond_rate"
	ETFAssetMoneyMarket       ETFAssetClass = "money_market"

	// DefaultMoneyETFSymbol 防御兜底场内 T+0 货币 ETF（银华日利）。
	DefaultMoneyETFSymbol = "511880.SH"
)

// ETFSpec 描述轮动池中单只 ETF 的静态属性。
type ETFSpec struct {
	Symbol        string        `json:"symbol"`
	Name          string        `json:"name"`
	AssetClass    ETFAssetClass `json:"asset_class"`
	IsEquity      bool          `json:"is_equity"`
	IsCrossBorder bool          `json:"is_cross_border"`
	IsDefensive   bool          `json:"is_defensive"`
	IsT0          bool          `json:"is_t0"`
	StampDutyFree bool          `json:"stamp_duty_free"`
}

// DefaultETFRotationUniverse 返回 9 只默认免印花税多资产核心 ETF 轮动池：
// CSI300, CSI500, CSI1000, ChiNext, DividendLowVol, Nasdaq100, HSTECH, Gold, 30Y-Bond。
func DefaultETFRotationUniverse() []ETFSpec {
	return []ETFSpec{
		{Symbol: "510300.SH", Name: "沪深300ETF", AssetClass: ETFAssetEquityCN, IsEquity: true, IsCrossBorder: false, IsDefensive: false, IsT0: false, StampDutyFree: true},
		{Symbol: "510500.SH", Name: "中证500ETF", AssetClass: ETFAssetEquityCN, IsEquity: true, IsCrossBorder: false, IsDefensive: false, IsT0: false, StampDutyFree: true},
		{Symbol: "512100.SH", Name: "中证1000ETF", AssetClass: ETFAssetEquityCN, IsEquity: true, IsCrossBorder: false, IsDefensive: false, IsT0: false, StampDutyFree: true},
		{Symbol: "159915.SZ", Name: "创业板ETF", AssetClass: ETFAssetEquityCN, IsEquity: true, IsCrossBorder: false, IsDefensive: false, IsT0: false, StampDutyFree: true},
		{Symbol: "512890.SH", Name: "红利低波ETF", AssetClass: ETFAssetEquityCNDefensive, IsEquity: true, IsCrossBorder: false, IsDefensive: false, IsT0: false, StampDutyFree: true},
		{Symbol: "513100.SH", Name: "纳指ETF", AssetClass: ETFAssetEquityGlobal, IsEquity: true, IsCrossBorder: true, IsDefensive: false, IsT0: true, StampDutyFree: true},
		{Symbol: "513180.SH", Name: "恒生科技ETF", AssetClass: ETFAssetEquityGlobal, IsEquity: true, IsCrossBorder: true, IsDefensive: false, IsT0: true, StampDutyFree: true},
		{Symbol: "518880.SH", Name: "黄金ETF", AssetClass: ETFAssetCommodityGold, IsEquity: false, IsCrossBorder: false, IsDefensive: true, IsT0: true, StampDutyFree: true},
		{Symbol: "511090.SH", Name: "30年国债ETF", AssetClass: ETFAssetBondRate, IsEquity: false, IsCrossBorder: false, IsDefensive: true, IsT0: true, StampDutyFree: true},
	}
}

// ETFRotationConfig 配置免印花税多资产 ETF 轮动引擎参数。
type ETFRotationConfig struct {
	SlopeWindow              int     `json:"slope_window"`                 // 默认 20 个交易日
	MAWindow                 int     `json:"ma_window"`                    // 默认 20 日均线
	TopN                     int     `json:"top_n"`                        // 默认 4（选出 Top 3–4 只）
	MinHoldings              int     `json:"min_holdings"`                 // 默认 3
	MaxCrossBorderPremiumPct float64 `json:"max_cross_border_premium_pct"` // 默认 1.5（即 +1.5%）
	MaxCrowdingPercentile    float64 `json:"max_crowding_percentile"`      // 默认 95.0（即 95 分位）
	AnnualizationDays        float64 `json:"annualization_days"`           // 默认 252
	MinVolFloor              float64 `json:"min_vol_floor"`                // 默认 0.02（防止低波债基除零）
	MoneyETFSymbol           string  `json:"money_etf_symbol"`             // 默认 511880.SH
}

// DefaultETFRotationConfig 返回标准机构级 ETF 轮动默认参数。
func DefaultETFRotationConfig() ETFRotationConfig {
	return ETFRotationConfig{
		SlopeWindow:              20,
		MAWindow:                 20,
		TopN:                     4,
		MinHoldings:              3,
		MaxCrossBorderPremiumPct: 1.5,
		MaxCrowdingPercentile:    95.0,
		AnnualizationDays:        252.0,
		MinVolFloor:              0.02,
		MoneyETFSymbol:           DefaultMoneyETFSymbol,
	}
}

func (c ETFRotationConfig) norm() ETFRotationConfig {
	def := DefaultETFRotationConfig()
	if c.SlopeWindow < 5 {
		c.SlopeWindow = def.SlopeWindow
	}
	if c.MAWindow < 5 {
		c.MAWindow = def.MAWindow
	}
	if c.TopN < 1 {
		c.TopN = def.TopN
	}
	if c.MinHoldings < 1 {
		c.MinHoldings = def.MinHoldings
	}
	if c.MinHoldings > c.TopN {
		c.MinHoldings = c.TopN
	}
	if !finite(c.MaxCrossBorderPremiumPct) || c.MaxCrossBorderPremiumPct <= 0 {
		c.MaxCrossBorderPremiumPct = def.MaxCrossBorderPremiumPct
	}
	if !finite(c.MaxCrowdingPercentile) || c.MaxCrowdingPercentile <= 0 || c.MaxCrowdingPercentile > 100 {
		c.MaxCrowdingPercentile = def.MaxCrowdingPercentile
	}
	if !finite(c.AnnualizationDays) || c.AnnualizationDays <= 0 {
		c.AnnualizationDays = def.AnnualizationDays
	}
	if !finite(c.MinVolFloor) || c.MinVolFloor <= 0 {
		c.MinVolFloor = def.MinVolFloor
	}
	if strings.TrimSpace(c.MoneyETFSymbol) == "" {
		c.MoneyETFSymbol = def.MoneyETFSymbol
	}
	return c
}

// ETFMarketInput 是单只 ETF 用于趋势质量打分与过滤的行情输入。
// 严守「没取到 != 0」：PremiumPct / CrowdingPercentile 为可空指针。
type ETFMarketInput struct {
	Symbol             string    `json:"symbol"`
	Closes             []float64 `json:"closes"`                        // 按时间升序排列的收盘价（至少需 max(SlopeWindow, MAWindow) 根）
	PremiumPct         *float64  `json:"premium_pct,omitempty"`         // 折溢价率（百分点，如 +1.8 表示溢价 1.8%）
	CrowdingPercentile *float64  `json:"crowding_percentile,omitempty"` // 拥挤度历史分位 [0, 100]
}

// ETFRotationInput 是 ETF 轮动引擎单次评估的完整输入。
type ETFRotationInput struct {
	Universe []ETFSpec                 `json:"universe,omitempty"` // 为空时默认使用 9 只核心 ETF
	Market   map[string]ETFMarketInput `json:"market"`
	Config   ETFRotationConfig         `json:"config,omitempty"`
	AsOf     time.Time                 `json:"as_of,omitempty"`
}

// ETFEvalRow 记录单只 ETF 的量化评分、过滤原因与最终目标权重。
// 所有行情派生指标均采用可空指针，缺数时严守「没取到 != 0」。
type ETFEvalRow struct {
	Symbol             string        `json:"symbol"`
	Name               string        `json:"name"`
	AssetClass         ETFAssetClass `json:"asset_class"`
	IsEquity           bool          `json:"is_equity"`
	IsCrossBorder      bool          `json:"is_cross_border"`
	IsDefensive        bool          `json:"is_defensive"`
	IsT0               bool          `json:"is_t0"`
	StampDutyFree      bool          `json:"stamp_duty_free"`
	DataReady          bool          `json:"data_ready"`
	LastClose          *float64      `json:"last_close,omitempty"`
	MA20               *float64      `json:"ma20,omitempty"`
	AboveMA20          *bool         `json:"above_ma20,omitempty"`
	DailyLogSlope      *float64      `json:"daily_log_slope,omitempty"`
	AnnualizedSlope    *float64      `json:"annualized_slope,omitempty"`
	RSquared           *float64      `json:"r_squared,omitempty"`
	TrendScore         *float64      `json:"trend_score,omitempty"`
	AnnualizedVol      *float64      `json:"annualized_vol,omitempty"`
	PremiumPct         *float64      `json:"premium_pct,omitempty"`
	CrowdingPercentile *float64      `json:"crowding_percentile,omitempty"`
	Filtered           bool          `json:"filtered"`
	FilterReasons      []string      `json:"filter_reasons,omitempty"`
	Selected           bool          `json:"selected"`
	TargetWeight       float64       `json:"target_weight"`
}

// ETFRotationResult 是免印花税 ETF 轮动引擎的完整决策输出。
type ETFRotationResult struct {
	AsOf                 time.Time          `json:"as_of"`
	Config               ETFRotationConfig  `json:"config"`
	Mode                 string             `json:"mode"` // "offense_risk_parity" / "defense_all_equity_below_ma20" / "defense_no_qualified_offense" / "unverified_missing_data"
	DefenseMode          bool               `json:"defense_mode"`
	DefenseReason        string             `json:"defense_reason,omitempty"`
	EquityTotalCount     int                `json:"equity_total_count"`
	EquityReadyCount     int                `json:"equity_ready_count"`
	EquityAboveMA20Count int                `json:"equity_above_ma20_count"`
	SelectedSymbols      []string           `json:"selected_symbols"`
	TargetWeights        map[string]float64 `json:"target_weights"`
	MoneyETFWeight       float64            `json:"money_etf_weight"`
	Rows                 []ETFEvalRow       `json:"rows"`
}

// ComputeLogPriceOLS 计算对数收盘价的线性 OLS 回归斜率与判定系数 R^2。
// 输入 prices 须按时间升序且全部严格 > 0，长度 >= 2。
func ComputeLogPriceOLS(prices []float64, annualizationDays float64) (dailySlope, annSlope, r2 float64, err error) {
	n := len(prices)
	if n < 2 {
		return 0, 0, 0, fmt.Errorf("need at least 2 prices for OLS, got %d", n)
	}
	if !finite(annualizationDays) || annualizationDays <= 0 {
		annualizationDays = 252.0
	}

	ys := make([]float64, n)
	yMean := 0.0
	for i, p := range prices {
		if !finite(p) || p <= 0 {
			return 0, 0, 0, fmt.Errorf("invalid non-positive price at index %d", i)
		}
		y := math.Log(p)
		ys[i] = y
		yMean += y
	}
	yMean /= float64(n)
	xMean := float64(n-1) / 2.0

	sxx, sxy, syy := 0.0, 0.0, 0.0
	for i, y := range ys {
		dx := float64(i) - xMean
		dy := y - yMean
		sxx += dx * dx
		sxy += dx * dy
		syy += dy * dy
	}
	if sxx <= 0 {
		return 0, 0, 0, fmt.Errorf("degenerate x variance")
	}
	dailySlope = sxy / sxx
	annSlope = dailySlope * annualizationDays
	if syy <= 1e-18 {
		r2 = 0.0
		return dailySlope, annSlope, r2, nil
	}
	r := sxy / math.Sqrt(sxx*syy)
	r2 = r * r
	if r2 < 0 {
		r2 = 0
	} else if r2 > 1 {
		r2 = 1
	}
	return dailySlope, annSlope, r2, nil
}

// ComputeRealizedVol 计算对数日收益率的样本年化波动率。
func ComputeRealizedVol(prices []float64, annualizationDays float64) (float64, error) {
	if len(prices) < 3 {
		return 0, fmt.Errorf("need at least 3 prices for realized vol, got %d", len(prices))
	}
	if !finite(annualizationDays) || annualizationDays <= 0 {
		annualizationDays = 252.0
	}
	rets := make([]float64, 0, len(prices)-1)
	mean := 0.0
	for i := 1; i < len(prices); i++ {
		if !finite(prices[i-1]) || !finite(prices[i]) || prices[i-1] <= 0 || prices[i] <= 0 {
			return 0, fmt.Errorf("invalid non-positive price for vol")
		}
		r := math.Log(prices[i] / prices[i-1])
		rets = append(rets, r)
		mean += r
	}
	mean /= float64(len(rets))
	ss := 0.0
	for _, r := range rets {
		d := r - mean
		ss += d * d
	}
	variance := ss / float64(len(rets)-1)
	return math.Sqrt(variance) * math.Sqrt(annualizationDays), nil
}

// EvaluateETFRotation 执行免印花税多资产 ETF 轮动引擎：
//  1. 计算每只 ETF 的 20 日对数价 OLS 年化斜率 × R^2 趋势质量分、20 日均线与年化波动率；
//  2. 硬过滤跨境溢价 > +1.5% 与拥挤度 > 95 分位的标的；
//  3. 当所有就绪权益 ETF 均跌破 20 日均线时，自动切换 100% 防御模式（30Y 国债 / 黄金 / 货币 ETF）；
//  4. 常态下选取趋势分最高的 Top 3–4 只合格 ETF，按反波动率风险平价（w_i ∝ 1/sigma_i）配权。
func EvaluateETFRotation(in ETFRotationInput) ETFRotationResult {
	cfg := in.Config.norm()
	universe := in.Universe
	if len(universe) == 0 {
		universe = DefaultETFRotationUniverse()
	}
	asOf := in.AsOf
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}

	needBars := cfg.SlopeWindow
	if cfg.MAWindow > needBars {
		needBars = cfg.MAWindow
	}

	rows := make([]ETFEvalRow, len(universe))
	equityTotal, equityReady, equityAboveMA := 0, 0, 0
	anyReady := false

	for i, spec := range universe {
		row := ETFEvalRow{
			Symbol:        spec.Symbol,
			Name:          spec.Name,
			AssetClass:    spec.AssetClass,
			IsEquity:      spec.IsEquity,
			IsCrossBorder: spec.IsCrossBorder,
			IsDefensive:   spec.IsDefensive,
			IsT0:          spec.IsT0,
			StampDutyFree: spec.StampDutyFree,
		}
		if spec.IsEquity {
			equityTotal++
		}
		mkt, ok := in.Market[spec.Symbol]
		if !ok || len(mkt.Closes) < needBars {
			row.Filtered = true
			row.FilterReasons = append(row.FilterReasons, fmt.Sprintf("missing_bars: need>=%d got=%d", needBars, len(mkt.Closes)))
			rows[i] = row
			continue
		}

		// 日收盘价跳变超过涨跌停可能的幅度，只能是份额拆分/折算未复权。用这种序列算出的
		// 趋势分与均线完全失真（1 拆 2 会被当成单日 -50% 而误触发全仓防御），按数据未就绪处理。
		jumpFrom := max(0, len(mkt.Closes)-needBars-1)
		if at := unadjustedJump(mkt.Closes[jumpFrom:]); at >= 0 {
			row.Filtered = true
			row.FilterReasons = append(row.FilterReasons, fmt.Sprintf("unadjusted_price_jump: bar=%d", jumpFrom+at))
			rows[i] = row
			continue
		}

		// 检查窗口内价格全部有效
		slopeSlice := mkt.Closes[len(mkt.Closes)-cfg.SlopeWindow:]
		maSlice := mkt.Closes[len(mkt.Closes)-cfg.MAWindow:]
		dailySlope, annSlope, r2, err := ComputeLogPriceOLS(slopeSlice, cfg.AnnualizationDays)
		if err != nil {
			row.Filtered = true
			row.FilterReasons = append(row.FilterReasons, "invalid_price_series")
			rows[i] = row
			continue
		}

		// 波动率使用最多 SlopeWindow+1 根收盘价（即 20 个日收益；若恰好 20 根则 19 个日收益）
		volStart := len(mkt.Closes) - (cfg.SlopeWindow + 1)
		if volStart < 0 {
			volStart = 0
		}
		vol, err := ComputeRealizedVol(mkt.Closes[volStart:], cfg.AnnualizationDays)
		if err != nil {
			row.Filtered = true
			row.FilterReasons = append(row.FilterReasons, "invalid_vol_series")
			rows[i] = row
			continue
		}

		maSum := 0.0
		for _, p := range maSlice {
			maSum += p
		}
		ma20 := maSum / float64(len(maSlice))
		lastClose := mkt.Closes[len(mkt.Closes)-1]
		aboveMA := lastClose >= ma20
		score := annSlope * r2

		anyReady = true
		row.DataReady = true
		row.LastClose = fptr(round4(lastClose))
		row.MA20 = fptr(round4(ma20))
		row.AboveMA20 = bptr(aboveMA)
		row.DailyLogSlope = fptr(round6(dailySlope))
		row.AnnualizedSlope = fptr(round6(annSlope))
		row.RSquared = fptr(round6(r2))
		row.TrendScore = fptr(round6(score))
		row.AnnualizedVol = fptr(round6(vol))

		if mkt.PremiumPct != nil && finite(*mkt.PremiumPct) {
			row.PremiumPct = fptr(round4(*mkt.PremiumPct))
			if spec.IsCrossBorder && *mkt.PremiumPct > cfg.MaxCrossBorderPremiumPct+1e-9 {
				row.Filtered = true
				row.FilterReasons = append(row.FilterReasons, fmt.Sprintf("cross_border_premium_too_high: +%.2f%% > +%.2f%%", *mkt.PremiumPct, cfg.MaxCrossBorderPremiumPct))
			}
		} else if spec.IsCrossBorder {
			// 严守 Fail-Closed 与「没取到 != 0」：跨境 ETF 折溢价缺失时禁止绕过 +1.5% 溢价滤网
			row.Filtered = true
			row.FilterReasons = append(row.FilterReasons, "unverified_cross_border_premium")
		}
		if mkt.CrowdingPercentile != nil && finite(*mkt.CrowdingPercentile) {
			row.CrowdingPercentile = fptr(round4(*mkt.CrowdingPercentile))
			if *mkt.CrowdingPercentile > cfg.MaxCrowdingPercentile+1e-9 {
				row.Filtered = true
				row.FilterReasons = append(row.FilterReasons, fmt.Sprintf("crowding_too_high: p%.1f > p%.1f", *mkt.CrowdingPercentile, cfg.MaxCrowdingPercentile))
			}
		}

		if spec.IsEquity {
			equityReady++
			if aboveMA {
				equityAboveMA++
			}
		}

		rows[i] = row
	}

	res := ETFRotationResult{
		AsOf:                 asOf,
		Config:               cfg,
		EquityTotalCount:     equityTotal,
		EquityReadyCount:     equityReady,
		EquityAboveMA20Count: equityAboveMA,
		SelectedSymbols:      []string{},
		TargetWeights:        map[string]float64{},
		Rows:                 rows,
	}

	// 严守「没取到 != 0」与 Fail-Closed：无任何就绪行情时不生成伪造配权
	if !anyReady {
		res.Mode = "unverified_missing_data"
		return res
	}

	// Fail-Closed：当组合包含权益池但全部权益 ETF 缺失行情（equityReady == 0）时，
	// 严禁宣称 offense_risk_parity，必须按未核验权益状态转入防御避险。
	if equityTotal > 0 && equityReady == 0 {
		res.DefenseMode = true
		res.Mode = "defense_unverified_equity_regime"
		res.DefenseReason = "all_equity_etfs_missing_data"
		allocateDefensive(&res, cfg)
		return res
	}

	// 判断是否触发全权益跌破 20 日均线防御切换
	allEquityBroken := equityReady > 0 && equityAboveMA == 0
	if allEquityBroken {
		res.DefenseMode = true
		res.Mode = "defense_all_equity_below_ma20"
		res.DefenseReason = "all_equity_etfs_below_ma20"
		allocateDefensive(&res, cfg)
		return res
	}

	// 常态进攻模式：筛选未过滤、站上 MA20 且趋势质量分 > 0 的候选 ETF
	candidates := make([]int, 0, len(rows))
	for i := range res.Rows {
		r := &res.Rows[i]
		if !r.DataReady || r.Filtered {
			continue
		}
		if r.AboveMA20 == nil || !*r.AboveMA20 {
			r.FilterReasons = append(r.FilterReasons, "below_ma20")
			continue
		}
		if r.TrendScore == nil || *r.TrendScore <= 0 {
			r.FilterReasons = append(r.FilterReasons, "non_positive_trend_score")
			continue
		}
		candidates = append(candidates, i)
	}

	if len(candidates) == 0 {
		// 虽然有权益高于 MA20，但被高溢价/高拥挤或负趋势分全部过滤 → Fail-Closed 转入防御
		res.DefenseMode = true
		res.Mode = "defense_no_qualified_offense"
		res.DefenseReason = "no_offense_etf_passed_filters"
		allocateDefensive(&res, cfg)
		return res
	}

	// 按 TrendScore 降序排名，同分按代码字典序保证确定性
	sort.Slice(candidates, func(a, b int) bool {
		sa := *res.Rows[candidates[a]].TrendScore
		sb := *res.Rows[candidates[b]].TrendScore
		if math.Abs(sa-sb) > 1e-12 {
			return sa > sb
		}
		return res.Rows[candidates[a]].Symbol < res.Rows[candidates[b]].Symbol
	})

	pickCount := cfg.TopN
	if len(candidates) < pickCount {
		pickCount = len(candidates)
	}
	selectedIdx := candidates[:pickCount]

	res.Mode = "offense_risk_parity"
	if len(selectedIdx) < cfg.MinHoldings {
		// 合格标的少于 MinHoldings（默认 3 只）时，单只硬上限 <= 1/MinHoldings 防过度集中，
		// 剩余预算自动路由至防御债/金/货币 ETF，确保总权重严格守恒为 1.0。
		maxSingle := 1.0 / float64(cfg.MinHoldings)
		allocated := assignCappedInverseVolWeights(&res, selectedIdx, cfg.MinVolFloor, 1.0, maxSingle)
		remainder := round6(math.Max(0, 1.0-allocated))
		if remainder > 1e-6 {
			allocateDefensiveBudget(&res, cfg, remainder)
		}
		return res
	}
	assignInverseVolWeights(&res, selectedIdx, cfg.MinVolFloor)
	return res
}

// allocateDefensive 在防御模式下将 100% 权重切入国债/黄金/货币 ETF：
//   - 优先选取未过滤且站上 MA20（或趋势分 >= 0）的防御 ETF（30Y 国债 / 黄金），按反波动率风险平价配权；
//   - 若全部防御 ETF 均跌破 MA20 且趋势为负，或缺失行情，则 100% 切入场内 T+0 货币 ETF（511880.SH）。
func allocateDefensive(res *ETFRotationResult, cfg ETFRotationConfig) {
	allocateDefensiveBudget(res, cfg, 1.0)
}

func allocateDefensiveBudget(res *ETFRotationResult, cfg ETFRotationConfig, budget float64) {
	if budget <= 1e-9 {
		return
	}
	var strongDef []int
	for i := range res.Rows {
		r := &res.Rows[i]
		if !r.IsDefensive || !r.DataReady || r.Filtered || r.Selected {
			continue
		}
		if (r.AboveMA20 != nil && *r.AboveMA20) || (r.TrendScore != nil && *r.TrendScore >= 0) {
			strongDef = append(strongDef, i)
		}
	}

	if len(strongDef) > 0 {
		// 单只防御 ETF 不超过 maxSingleDefensiveETF：黄金与长债自身也会大幅回撤，
		// 只剩一只合格时把 100% 压上去不是防御。余下的进货币 ETF。
		allocated := assignCappedInverseVolWeights(res, strongDef, cfg.MinVolFloor, budget, maxSingleDefensiveETF)
		budget = round6(budget - allocated)
		if budget <= 1e-6 {
			return
		}
	}
	// 国债与黄金均转弱、已被选入、已触及单只上限或数据缺失时，将剩余防御预算泊入场内 T+0 货币 ETF
	res.MoneyETFWeight = round6(res.MoneyETFWeight + budget)
	res.TargetWeights[cfg.MoneyETFSymbol] = round6(res.TargetWeights[cfg.MoneyETFSymbol] + budget)
	found := false
	for _, s := range res.SelectedSymbols {
		if s == cfg.MoneyETFSymbol {
			found = true
			break
		}
	}
	if !found {
		res.SelectedSymbols = append(res.SelectedSymbols, cfg.MoneyETFSymbol)
	}
}

// maxSingleDefensiveETF 是防御模式下单只债/金 ETF 的权重上限。
const maxSingleDefensiveETF = 0.6

// unadjustedJump 返回首个不可能由交易产生的日间跳变位置，没有则为 -1。
// 场内 ETF 最大涨跌幅 20%（创业板/科创板系），放宽到 21% 容纳四舍五入。
func unadjustedJump(closes []float64) int {
	for i := 1; i < len(closes); i++ {
		if closes[i-1] <= 0 || !finite(closes[i-1]) || !finite(closes[i]) {
			continue // 非法价格由后续校验按原因拒绝
		}
		if r := closes[i] / closes[i-1]; r > 1.21 || r < 0.79 {
			return i
		}
	}
	return -1
}

// assignCappedInverseVolWeights 把 budget 按反波动率分配，单只不超过 maxPerETF，返回实际分配量。
func assignCappedInverseVolWeights(res *ETFRotationResult, indices []int, minVolFloor, budget, maxPerETF float64) float64 {
	invVols := make([]float64, len(indices))
	for k, idx := range indices {
		vol := minVolFloor
		if res.Rows[idx].AnnualizedVol != nil && *res.Rows[idx].AnnualizedVol > minVolFloor {
			vol = *res.Rows[idx].AnnualizedVol
		}
		invVols[k] = 1.0 / vol
	}
	if budget <= 0 {
		return 0
	}
	wVec, _ := projectCappedWeights(invVols, maxPerETF/budget)
	totalW := 0.0
	for k, idx := range indices {
		w := round6(wVec[k] * budget)
		res.Rows[idx].Selected = true
		res.Rows[idx].TargetWeight = w
		res.TargetWeights[res.Rows[idx].Symbol] = w
		res.SelectedSymbols = append(res.SelectedSymbols, res.Rows[idx].Symbol)
		totalW += w
	}
	return round6(totalW)
}

func assignInverseVolWeights(res *ETFRotationResult, indices []int, minVolFloor float64) {
	assignScaledInverseVolWeights(res, indices, minVolFloor, 1.0)
}

func assignScaledInverseVolWeights(res *ETFRotationResult, indices []int, minVolFloor, budget float64) {
	invVols := make([]float64, len(indices))
	sumInv := 0.0
	for k, idx := range indices {
		vol := minVolFloor
		if res.Rows[idx].AnnualizedVol != nil && *res.Rows[idx].AnnualizedVol > minVolFloor {
			vol = *res.Rows[idx].AnnualizedVol
		}
		inv := 1.0 / vol
		invVols[k] = inv
		sumInv += inv
	}
	if sumInv <= 0 {
		return
	}

	totalW := 0.0
	for k, idx := range indices {
		w := round6(budget * (invVols[k] / sumInv))
		res.Rows[idx].Selected = true
		res.Rows[idx].TargetWeight = round6(res.Rows[idx].TargetWeight + w)
		res.TargetWeights[res.Rows[idx].Symbol] = res.Rows[idx].TargetWeight
		res.SelectedSymbols = append(res.SelectedSymbols, res.Rows[idx].Symbol)
		totalW += w
	}
	// 将浮点尾部舍入误差吸收到最高权重标的，保证严格守恒 sum = budget
	if len(indices) > 0 && math.Abs(totalW-budget) > 1e-9 && math.Abs(totalW-budget) <= 1e-3 {
		diff := round6(budget - totalW)
		first := indices[0]
		res.Rows[first].TargetWeight = round6(res.Rows[first].TargetWeight + diff)
		res.TargetWeights[res.Rows[first].Symbol] = res.Rows[first].TargetWeight
	}
}

func bptr(v bool) *bool { return &v }
