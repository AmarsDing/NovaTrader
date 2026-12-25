package backtest

import (
	"math"
	"sort"
	"time"

	"server/pkg/factor"
)

const tradingDaysPerYear = 252

// Metrics 是设计文档第 6 节的指标及总方案 §3.3 机构级扩展指标。
// 比例都是小数，0.1 表示 10%。
// 扩展指标全部使用可空指针（nil 表示样本不足或分母为零，严守「没取到 ≠ 0」），
// 同时保持 Metrics 结构体在 Go 中可比较（向后兼容历史测试）。
type Metrics struct {
	TotalReturn     float64   `json:"total_return"`
	AnnualReturn    float64   `json:"annual_return"`
	MaxDrawdown     float64   `json:"max_drawdown"`
	DrawdownPeak    time.Time `json:"drawdown_peak"`
	DrawdownTrough  time.Time `json:"drawdown_trough"`
	Sharpe          float64   `json:"sharpe"`
	Calmar          float64   `json:"calmar"`
	WinRate         float64   `json:"win_rate"`
	ProfitFactor    float64   `json:"profit_factor"`
	Expectancy      float64   `json:"expectancy"`
	AvgWin          float64   `json:"avg_win"`
	AvgLoss         float64   `json:"avg_loss"`
	Turnover        float64   `json:"turnover"`
	AvgHoldDays     float64   `json:"avg_hold_days"`
	Rounds          int       `json:"rounds"`
	Fills           int       `json:"fills"`
	Days            int       `json:"days"`
	FinalEquity     float64   `json:"final_equity"`
	BenchmarkReturn float64   `json:"benchmark_return"`
	Excess          float64   `json:"excess"`

	// 机构级扩展指标（总方案 §3.3），nil 表示不可计算/样本不足。
	Sortino        *float64  `json:"sortino,omitempty"`
	DSR            *float64  `json:"dsr,omitempty"`
	Skewness       *float64  `json:"skewness,omitempty"`
	ExcessKurtosis *float64  `json:"excess_kurtosis,omitempty"`
	CVaR5          *float64  `json:"cvar_5,omitempty"`
	CVaR1          *float64  `json:"cvar_1,omitempty"`
	TUW            *TUWStats `json:"tuw,omitempty"`
}

// YearStat 是一个自然年的表现。
type YearStat struct {
	Year            int     `json:"year"`
	Return          float64 `json:"return"`
	MaxDrawdown     float64 `json:"max_drawdown"`
	Rounds          int     `json:"rounds"`
	BenchmarkReturn float64 `json:"benchmark_return"`
}

// Compute 按初始资金、日权益、回合和成交算指标。权益序列为空时返回零值。
func Compute(initial, riskFree float64, equity []EquityPoint, rounds []Round, trades []Trade) Metrics {
	m := Metrics{Rounds: len(rounds), Days: len(equity)}
	for _, t := range trades {
		if t.Side == "buy" || t.Side == "sell" {
			m.Fills++
		}
	}
	if len(equity) == 0 || initial <= 0 {
		return m
	}
	last := equity[len(equity)-1]
	m.FinalEquity = last.Equity
	m.TotalReturn = last.Equity/initial - 1
	n := float64(len(equity))
	if m.TotalReturn > -1 {
		m.AnnualReturn = math.Pow(1+m.TotalReturn, tradingDaysPerYear/n) - 1
	} else {
		m.AnnualReturn = -1
	}
	m.MaxDrawdown, m.DrawdownPeak, m.DrawdownTrough = maxDrawdown(initial, equity)
	rets := dailyReturns(initial, equity)
	mean, sd := meanStd(rets)
	if sd > 0 {
		m.Sharpe = (mean - riskFree/tradingDaysPerYear) / sd * math.Sqrt(tradingDaysPerYear)
	}
	if m.MaxDrawdown > 0 {
		m.Calmar = m.AnnualReturn / m.MaxDrawdown
	}
	var wins, losses []float64
	sumRet, sumHold := 0.0, 0
	for _, r := range rounds {
		if r.PnL > 0 {
			wins = append(wins, r.PnL)
		} else if r.PnL < 0 {
			losses = append(losses, -r.PnL)
		}
		sumRet += r.Return
		sumHold += r.HoldDays
	}
	if len(rounds) > 0 {
		m.WinRate = float64(len(wins)) / float64(len(rounds))
		m.Expectancy = sumRet / float64(len(rounds))
		m.AvgHoldDays = float64(sumHold) / float64(len(rounds))
	}
	m.AvgWin, _ = meanStd(wins)
	m.AvgLoss, _ = meanStd(losses)
	if m.AvgLoss > 0 {
		m.ProfitFactor = m.AvgWin / m.AvgLoss
	}
	traded, avgEq := 0.0, 0.0
	for _, t := range trades {
		if t.Side == "buy" || t.Side == "sell" {
			traded += t.Amount
		}
	}
	for _, p := range equity {
		avgEq += p.Equity
	}
	avgEq /= n
	if avgEq > 0 {
		m.Turnover = traded / 2 / avgEq * tradingDaysPerYear / n
	}
	if last.Benchmark > 0 {
		m.BenchmarkReturn = last.Benchmark/initial - 1
		m.Excess = m.TotalReturn - m.BenchmarkReturn
	}

	// 机构级扩展指标（样本不足或分母为零时保持 nil，不伪造 0）。
	m.Sortino = ComputeSortino(rets, riskFree)
	m.CVaR5 = ComputeCVaR(rets, 0.05)
	m.CVaR1 = ComputeCVaR(rets, 0.01)
	m.TUW = ComputeTUW(initial, equity)
	dsrRes := ComputeDSR(DSRInput{
		Returns:  rets,
		RiskFree: riskFree,
		Trials:   1,
	})
	m.DSR = dsrRes.DSR
	m.Skewness = dsrRes.Skewness
	m.ExcessKurtosis = dsrRes.ExcessKurtosis

	return m
}

func dailyReturns(initial float64, equity []EquityPoint) []float64 {
	out := make([]float64, 0, len(equity))
	prev := initial
	for _, p := range equity {
		if prev > 0 {
			out = append(out, p.Equity/prev-1)
		}
		prev = p.Equity
	}
	return out
}

func meanStd(v []float64) (mean, sd float64) {
	if len(v) == 0 {
		return 0, 0
	}
	for _, x := range v {
		mean += x
	}
	mean /= float64(len(v))
	if len(v) < 2 {
		return mean, 0
	}
	for _, x := range v {
		sd += (x - mean) * (x - mean)
	}
	return mean, math.Sqrt(sd / float64(len(v)-1))
}

func maxDrawdown(initial float64, equity []EquityPoint) (dd float64, peakDay, troughDay time.Time) {
	peak := initial
	var curPeakDay time.Time
	for _, p := range equity {
		if p.Equity > peak {
			peak, curPeakDay = p.Equity, p.Day
		}
		if peak > 0 {
			if d := (peak - p.Equity) / peak; d > dd {
				dd, peakDay, troughDay = d, curPeakDay, p.Day
			}
		}
	}
	return dd, peakDay, troughDay
}

// FillDrawdown 写入每个权益点的回撤。
func FillDrawdown(initial float64, equity []EquityPoint) {
	peak := initial
	for i := range equity {
		if equity[i].Equity > peak {
			peak = equity[i].Equity
		}
		if peak > 0 {
			equity[i].Drawdown = (peak - equity[i].Equity) / peak
		}
	}
}

// Yearly 按自然年切分。每年的起点是上一年最后一个权益（首年为初始资金）。
func Yearly(initial float64, equity []EquityPoint, rounds []Round) []YearStat {
	var out []YearStat
	startEq, startBench := initial, initial
	for i := 0; i < len(equity); {
		year := equity[i].Day.Year()
		j := i
		for j < len(equity) && equity[j].Day.Year() == year {
			j++
		}
		seg := equity[i:j]
		ys := YearStat{Year: year}
		if startEq > 0 {
			ys.Return = seg[len(seg)-1].Equity/startEq - 1
		}
		ys.MaxDrawdown, _, _ = maxDrawdown(startEq, seg)
		if b := seg[len(seg)-1].Benchmark; b > 0 && startBench > 0 {
			ys.BenchmarkReturn = b/startBench - 1
			startBench = b
		}
		for _, r := range rounds {
			if r.CloseTime.Year() == year {
				ys.Rounds++
			}
		}
		out = append(out, ys)
		startEq = seg[len(seg)-1].Equity
		i = j
	}
	return out
}

// Worst 返回亏损最大的 n 个回合。
func Worst(rounds []Round, n int) []Round {
	out := make([]Round, 0, len(rounds))
	for _, r := range rounds {
		if r.PnL < 0 {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].PnL < out[j].PnL })
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// Report 是一个任务的完整报告，整体存进 backtest_report.result。
type Report struct {
	DatasetManifestID    string             `json:"dataset_manifest_id,omitempty"`
	DatasetManifestHash  string             `json:"dataset_manifest_hash,omitempty"`
	DatasetExcludedCount int                `json:"dataset_excluded_count"`
	Kind                 string             `json:"kind"`
	Config               Config             `json:"config"`
	Metrics              Metrics            `json:"metrics"`
	Yearly               []YearStat         `json:"yearly"`
	Equity               []EquityPoint      `json:"equity"`
	Worst                []Round            `json:"worst"`
	Rounds               []Round            `json:"rounds"`
	Open                 []OpenPosition     `json:"open"`
	Rejects              int                `json:"rejects"`
	RejectWhy            map[string]int     `json:"reject_why"`
	Warnings             []string           `json:"warnings"`
	Assumptions          []string           `json:"assumptions"`
	DataHash             string             `json:"data_hash"`
	FillsHash            string             `json:"fills_hash"`
	DataCutoff           time.Time          `json:"data_cutoff"`
	Lookahead            *LookaheadResult   `json:"lookahead,omitempty"`
	MonteCarlo           *MonteCarloResult  `json:"monte_carlo,omitempty"`
	Optimize             *OptimizeResult    `json:"optimize,omitempty"`
	WalkForward          *WalkForwardResult `json:"walk_forward,omitempty"`
	Evolve               *EvolveResult      `json:"evolve,omitempty"`
	Reproduce            *Reproduce         `json:"reproduce,omitempty"`
	DSR                  *DSRResult         `json:"dsr,omitempty"`
	RankIC               *RankICResult       `json:"rank_ic,omitempty"`
	TCA                  *TCASummary         `json:"tca,omitempty"`
	Excursion            *ExcursionSummary   `json:"excursion,omitempty"`
	RegimeMatrix         *RegimeMatrix       `json:"regime_matrix,omitempty"`
	Brinson              *BrinsonAttribution `json:"brinson,omitempty"`
	BarsTotal            int64               `json:"bars_total,omitempty"`
}

// Reproduce 是重跑任务与原任务的比对结果。
type Reproduce struct {
	OriginTaskID int    `json:"origin_task_id"`
	SameData     bool   `json:"same_data"`
	SameFills    bool   `json:"same_fills"`
	Verdict      string `json:"verdict"`
}

// BuildReport 由一次运行的结果生成报告。
func BuildReport(kind string, res *Result) *Report {
	FillDrawdown(res.Config.InitialCash, res.Equity)
	rep := &Report{
		Kind:        kind,
		Config:      res.Config,
		Metrics:     Compute(res.Config.InitialCash, res.Config.RiskFree, res.Equity, res.Rounds, res.Trades),
		Yearly:      Yearly(res.Config.InitialCash, res.Equity, res.Rounds),
		Equity:      res.Equity,
		Worst:       Worst(res.Rounds, 5),
		Rounds:      res.Rounds,
		Open:        res.Open,
		Rejects:     res.Rejects,
		RejectWhy:   res.RejectWhy,
		Warnings:    res.Warnings,
		Assumptions: Assumptions(res.Config),
		DataHash:    res.DataHash,
		FillsHash:   res.FillsHash,
		DataCutoff:  res.DataCutoff,
		BarsTotal:   res.BarsTotal,
	}
	if len(res.TCAOrders) > 0 {
		tca := ComputeImplementationShortfall(res.TCAOrders)
		if tca.ValidOrders > 0 {
			rep.TCA = &tca
		}
	}
	return rep
}

// Assumptions 是写进报告的成交口径，换口径必须换任务参数。
func Assumptions(c Config) []string {
	out := []string{
		"信号在 K 线走完后产生，用下一根 K 线开盘价成交，每张委托只撮合一次",
		"单笔成交不超过该 K 线成交量的 " + pct(c.VolumeCap),
		"买入加 " + itoa(c.SlippageTicks) + " 个最小价位滑点，卖出减同样价位",
		"佣金 " + bp(c.Fee.CommissionRate) + "、最低 " + ftoa(c.Fee.MinCommission) + " 元，卖出印花税 " + bp(c.Fee.StampTaxRate) + "，过户费 " + bp(c.Fee.TransferRate) + "；取现行法定值时，2023-08-28 前印花税、2022-04-29 前过户费按当时税率",
		"T+1：当日买入下一交易日才可卖；不隔夜挂单",
		"历史日线按决策日复权；持仓跨除权日按现金等值入账（近似），止损、止盈、成本同步折算",
		"涨跌停按交易日当时的制度：创业板 2020-08-24 起 20%，主板 ST 2026-07-06 起 10%，新股不设限天数随板块和上市日，退市整理首日不设限",
		"资金不足时先卖后买，买单按决策先后（分数高者优先）成交",
		"持仓股票摘牌后按最后收盘价的 " + pct(c.DelistRecovery) + " 结清",
	}
	if c.Impact != nil {
		out = append(out, "启用平方根市场冲击模型（DeltaP/P = Y·σ20·sqrt(Notional/ADV) + HalfSpread）")
	}
	if c.QueueFill != nil {
		out = append(out, "启用涨跌停打开确定性概率排队成交模型，每只股票每日每个方向抽一次签（按封单比、炸板次数与首次封板时间衰减）")
	}
	if c.LimitFill == "never" {
		out = append(out, "成交价落在涨停（跌停）价就不成交（保守口径）")
	} else {
		out = append(out, "K 线最低价低于涨停价即认为打开过、能买到；分钟线看不到排队，打板成交率可能偏高")
	}
	if c.Freq == Freq1d {
		out = append(out, "日线回测：15:00 出信号，下一交易日开盘成交，只做粗筛")
	}
	return out
}

// ===========================================================================
// 机构级评估指标套件（总方案 §3.3）：
//   1. Deflated Sharpe Ratio (DSR) — Bailey & López de Prado (2014)
//   2. Sortino & Calmar (nullable)
//   3. Time Under Water (TUW)
//   4. CVaR (5% / 1%) & VaR (Acerbi-Tasche Expected Shortfall)
//   5. RankIC / ICIR / IC Half-Life
//   6. Implementation Shortfall (TCA 4-way: delay, slippage, opportunity, explicit fees)
//   7. MFE / MAE & Exit Efficiency
//   8. Regime-Split Performance Matrix (Inner Stage × Outer Overlay)
//
// 所有派生比值与统计量在样本不足、分母为零或存在非有限值时一律返回 nil，
// 严守「没取到 ≠ 0」数据纪律。
// ===========================================================================

const eulerMascheroni = 0.5772156649015329

func ptrFloat(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	x := v
	return &x
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func filterFinite(vs []float64) []float64 {
	out := make([]float64, 0, len(vs))
	for _, v := range vs {
		if isFinite(v) {
			out = append(out, v)
		}
	}
	return out
}

// normCDF computes the standard normal cumulative distribution Φ(z).
func normCDF(z float64) float64 {
	if math.IsNaN(z) {
		return math.NaN()
	}
	return 0.5 * math.Erfc(-z/math.Sqrt2)
}

// normInv computes the inverse standard normal CDF Φ⁻¹(p) using Peter J.
// Acklam's minimax rational approximation (max relative error < 1.15e-9).
func normInv(p float64) float64 {
	if math.IsNaN(p) || p <= 0 || p >= 1 {
		return math.NaN()
	}
	const (
		a1 = -3.969683028665376e+01
		a2 = 2.209460984245205e+02
		a3 = -2.759285104469687e+02
		a4 = 1.383577518672690e+02
		a5 = -3.066479806614716e+01
		a6 = 2.506628277459239e+00

		b1 = -5.447609879822406e+01
		b2 = 1.615858368580409e+02
		b3 = -1.556989798598866e+02
		b4 = 6.680131188771972e+01
		b5 = -1.328068155288572e+01

		c1 = -7.784894002430293e-03
		c2 = -3.223964580411365e-01
		c3 = -2.400758277161838e+00
		c4 = -2.549732539343734e+00
		c5 = 4.374664141464968e+00
		c6 = 2.938163982698783e+00

		d1 = 7.784695709041462e-03
		d2 = 3.224671290700398e-01
		d3 = 2.445134137142996e+00
		d4 = 3.754408661907416e+00

		pLow  = 0.02425
		pHigh = 1 - pLow
	)

	var q, r float64
	if p < pLow {
		q = math.Sqrt(-2 * math.Log(p))
		return (((((c1*q+c2)*q+c3)*q+c4)*q+c5)*q + c6) /
			((((d1*q+d2)*q+d3)*q+d4)*q + 1)
	}
	if p <= pHigh {
		q = p - 0.5
		r = q * q
		return (((((a1*r+a2)*r+a3)*r+a4)*r+a5)*r + a6) * q /
			(((((b1*r+b2)*r+b3)*r+b4)*r+b5)*r + 1)
	}
	q = math.Sqrt(-2 * math.Log(1-p))
	return -(((((c1*q+c2)*q+c3)*q+c4)*q+c5)*q + c6) /
		((((d1*q+d2)*q+d3)*q+d4)*q + 1)
}

// ---------------------------------------------------------------------------
// 1. Deflated Sharpe Ratio (DSR)
// ---------------------------------------------------------------------------

// DSRInput parameterizes Deflated Sharpe Ratio computation.
type DSRInput struct {
	Returns []float64 `json:"returns"`
	// RiskFree is the annualized risk-free rate (e.g. 0.02 for 2%).
	RiskFree float64 `json:"risk_free"`
	// Trials is the effective number of independent strategy/parameter trials N (>= 1).
	Trials int `json:"trials"`
	// TrialSRStd is the optional cross-sectional standard deviation of annualized
	// Sharpe ratios across the N trials. When <= 0, defaults to the null
	// theoretical per-period std 1/sqrt(T-1).
	TrialSRStd float64 `json:"trial_sr_std,omitempty"`
}

// DSRResult holds the Deflated Sharpe Ratio probability and supporting moments.
type DSRResult struct {
	DSR            *float64 `json:"dsr,omitempty"`             // Probability in [0, 1]
	ObservedSR     *float64 `json:"observed_sr,omitempty"`     // Annualized observed Sharpe
	BenchmarkSR    *float64 `json:"benchmark_sr,omitempty"`    // Annualized selection-bias hurdle SR*
	Skewness       *float64 `json:"skewness,omitempty"`        // Moment skewness γ₃
	ExcessKurtosis *float64 `json:"excess_kurtosis,omitempty"` // Excess kurtosis (κ - 3)
	SampleSize     int      `json:"sample_size"`
	Trials         int      `json:"trials"`
}

// ComputeDSR implements Bailey & López de Prado (2014) Deflated Sharpe Ratio:
//
//	SR* = σ_SR · [(1 - γ)·Φ⁻¹(1 - 1/N) + γ·Φ⁻¹(1 - 1/(N·e))]   (for N > 1; 0 for N = 1)
//	σ(SR̂) = sqrt((1 - γ₃·SR̂ + ((κ - 1)/4)·SR̂²) / (T - 1))
//	DSR = Φ((SR̂ - SR*) / σ(SR̂))
//
// Returns nil DSR when sample size < 4, variance is zero, or non-normality
// causes a non-positive variance estimate.
func ComputeDSR(in DSRInput) DSRResult {
	trials := in.Trials
	if trials < 1 {
		trials = 1
	}
	valid := filterFinite(in.Returns)
	n := len(valid)
	res := DSRResult{SampleSize: n, Trials: trials}
	if n < 4 || !isFinite(in.RiskFree) {
		return res
	}
	mean, sd := meanStd(valid)
	if sd <= 0 || !isFinite(sd) {
		return res
	}

	// Compute central moments for skewness γ₃ and full kurtosis κ.
	var m2, m3, m4 float64
	for _, x := range valid {
		d := x - mean
		d2 := d * d
		m2 += d2
		m3 += d2 * d
		m4 += d2 * d2
	}
	fn := float64(n)
	m2 /= fn
	m3 /= fn
	m4 /= fn
	if m2 <= 0 {
		return res
	}
	skew := m3 / math.Pow(m2, 1.5)
	kurt := m4 / (m2 * m2) // Full kurtosis (normal = 3)
	excessKurt := kurt - 3.0

	res.Skewness = ptrFloat(skew)
	res.ExcessKurtosis = ptrFloat(excessKurt)

	rfDaily := in.RiskFree / tradingDaysPerYear
	srDaily := (mean - rfDaily) / sd
	annScale := math.Sqrt(tradingDaysPerYear)
	res.ObservedSR = ptrFloat(srDaily * annScale)

	// Selection-bias hurdle SR* in per-period units.
	srStarDaily := 0.0
	if trials > 1 {
		srStdDaily := 1.0 / math.Sqrt(float64(n-1))
		if in.TrialSRStd > 0 && isFinite(in.TrialSRStd) {
			srStdDaily = in.TrialSRStd / annScale
		}
		fN := float64(trials)
		z1 := normInv(1.0 - 1.0/fN)
		z2 := normInv(1.0 - 1.0/(fN*math.E))
		srStarDaily = srStdDaily * ((1.0-eulerMascheroni)*z1 + eulerMascheroni*z2)
	}
	res.BenchmarkSR = ptrFloat(srStarDaily * annScale)

	inner := 1.0 - skew*srDaily + ((kurt-1.0)/4.0)*srDaily*srDaily
	if inner <= 0 || !isFinite(inner) {
		return res
	}
	se := math.Sqrt(inner / float64(n-1))
	if se <= 0 || !isFinite(se) {
		return res
	}
	dsr := normCDF((srDaily - srStarDaily) / se)
	if dsr < 0 {
		dsr = 0
	} else if dsr > 1 {
		dsr = 1
	}
	res.DSR = ptrFloat(dsr)
	return res
}

// ---------------------------------------------------------------------------
// 2. Sortino & Nullable Calmar
// ---------------------------------------------------------------------------

// ComputeSortino computes the annualized Sortino ratio using target daily
// return MAR = riskFree / 252 and full-sample downside semi-deviation.
// Returns nil when fewer than 2 finite returns exist or downside deviation is 0.
func ComputeSortino(returns []float64, riskFree float64) *float64 {
	if !isFinite(riskFree) {
		return nil
	}
	valid := filterFinite(returns)
	if len(valid) < 2 {
		return nil
	}
	mar := riskFree / tradingDaysPerYear
	mean, _ := meanStd(valid)
	downSq := 0.0
	for _, r := range valid {
		if diff := r - mar; diff < 0 {
			downSq += diff * diff
		}
	}
	downSD := math.Sqrt(downSq / float64(len(valid)))
	if downSD <= 0 || !isFinite(downSD) {
		return nil
	}
	return ptrFloat((mean - mar) / downSD * math.Sqrt(tradingDaysPerYear))
}

// ComputeCalmar returns annualReturn / maxDrawdown, or nil when maxDrawdown <= 0
// or inputs are non-finite ("没取到 ≠ 0").
func ComputeCalmar(annualReturn, maxDrawdown float64) *float64 {
	if !isFinite(annualReturn) || !isFinite(maxDrawdown) || maxDrawdown <= 0 {
		return nil
	}
	return ptrFloat(annualReturn / maxDrawdown)
}

// ---------------------------------------------------------------------------
// 3. Time Under Water (TUW)
// ---------------------------------------------------------------------------

// TUWStats summarizes drawdown duration in trading days.
// Kept free of slice/map fields so Metrics remains comparable in Go.
type TUWStats struct {
	MaxDays       int       `json:"max_days"`
	AvgDays       *float64  `json:"avg_days,omitempty"`
	CurrentDays   int       `json:"current_days"`
	Episodes      int       `json:"episodes"`
	PctUnderWater *float64  `json:"pct_under_water,omitempty"`
	LongestStart  time.Time `json:"longest_start,omitempty"`
	LongestEnd    time.Time `json:"longest_end,omitempty"`
	Recovered     bool      `json:"recovered"`
}

// ComputeTUW calculates Time Under Water statistics from the daily equity curve.
// Returns nil when equity is empty or initial <= 0.
func ComputeTUW(initial float64, equity []EquityPoint) *TUWStats {
	if len(equity) == 0 || initial <= 0 || !isFinite(initial) {
		return nil
	}
	peak := initial
	curRun := 0
	var curStart, curEnd time.Time

	stats := &TUWStats{}
	totalUnder := 0
	sumEpisodeDays := 0

	closeEpisode := func(recovered bool) {
		if curRun <= 0 {
			return
		}
		stats.Episodes++
		sumEpisodeDays += curRun
		if curRun > stats.MaxDays {
			stats.MaxDays = curRun
			stats.LongestStart = curStart
			stats.LongestEnd = curEnd
			stats.Recovered = recovered
		}
		curRun = 0
	}

	for _, p := range equity {
		if p.Equity >= peak {
			closeEpisode(true)
			peak = p.Equity
		} else {
			totalUnder++
			if curRun == 0 {
				curStart = p.Day
			}
			curRun++
			curEnd = p.Day
		}
	}
	if curRun > 0 {
		stats.CurrentDays = curRun
		closeEpisode(false)
	}
	if stats.Episodes > 0 {
		stats.AvgDays = ptrFloat(float64(sumEpisodeDays) / float64(stats.Episodes))
	}
	stats.PctUnderWater = ptrFloat(float64(totalUnder) / float64(len(equity)))
	return stats
}

// ---------------------------------------------------------------------------
// 4. CVaR (5% / 1%) & VaR (Expected Shortfall)
// ---------------------------------------------------------------------------

// TailRiskMetrics bundles 5% and 1% Value at Risk and Conditional Value at Risk
// (Expected Shortfall, expressed as signed daily return — negative denotes loss).
type TailRiskMetrics struct {
	VaR5       *float64 `json:"var_5,omitempty"`
	CVaR5      *float64 `json:"cvar_5,omitempty"`
	VaR1       *float64 `json:"var_1,omitempty"`
	CVaR1      *float64 `json:"cvar_1,omitempty"`
	SampleDays int      `json:"sample_days"`
}

// ComputeCVaR calculates exact Acerbi-Tasche Expected Shortfall at tail
// probability alpha (e.g. 0.05 for 5%, 0.01 for 1%). Returns signed tail mean
// return (negative = loss).
//
// Requires at least ceil(1/alpha) finite observations (20 for 5%, 100 for 1%)
// so at least one full tail observation exists; otherwise returns nil.
func ComputeCVaR(returns []float64, alpha float64) *float64 {
	if !isFinite(alpha) || alpha <= 0 || alpha >= 1 {
		return nil
	}
	valid := filterFinite(returns)
	minN := int(math.Ceil(1.0/alpha - 1e-12))
	if len(valid) < minN {
		return nil
	}
	sort.Float64s(valid)
	aN := alpha * float64(len(valid))
	k := int(math.Floor(aN))
	frac := aN - float64(k)

	sum := 0.0
	for i := 0; i < k; i++ {
		sum += valid[i]
	}
	if frac > 0 && k < len(valid) {
		sum += frac * valid[k]
	}
	return ptrFloat(sum / aN)
}

// ComputeVaR calculates the Acerbi-Tasche empirical lower-quantile Value at Risk
// at tail probability alpha, guaranteeing coherence (CVaR <= VaR) for both
// integer and non-integer alpha*N.
// Requires at least ceil(1/alpha) finite observations; otherwise returns nil.
func ComputeVaR(returns []float64, alpha float64) *float64 {
	if !isFinite(alpha) || alpha <= 0 || alpha >= 1 {
		return nil
	}
	valid := filterFinite(returns)
	minN := int(math.Ceil(1.0/alpha - 1e-12))
	if len(valid) < minN {
		return nil
	}
	sort.Float64s(valid)
	idx := int(math.Ceil(alpha*float64(len(valid))-1e-12)) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(valid) {
		idx = len(valid) - 1
	}
	return ptrFloat(valid[idx])
}

// ComputeTailRisk computes 5% and 1% VaR and CVaR in one call.
func ComputeTailRisk(returns []float64) TailRiskMetrics {
	valid := filterFinite(returns)
	return TailRiskMetrics{
		VaR5:       ComputeVaR(valid, 0.05),
		CVaR5:      ComputeCVaR(valid, 0.05),
		VaR1:       ComputeVaR(valid, 0.01),
		CVaR1:      ComputeCVaR(valid, 0.01),
		SampleDays: len(valid),
	}
}

// ---------------------------------------------------------------------------
// 5. RankIC / ICIR / IC Half-Life
// ---------------------------------------------------------------------------

// FactorPoint is a single cross-sectional observation pairing factor exposure
// with realized forward return.
type FactorPoint struct {
	Symbol        string  `json:"symbol"`
	Factor        float64 `json:"factor"`
	ForwardReturn float64 `json:"forward_return"`
}

// CrossSectionSlice is one cross-sectional date's factor/return observations.
type CrossSectionSlice struct {
	AsOf   time.Time     `json:"as_of"`
	Points []FactorPoint `json:"points"`
}

// PeriodIC records the computed Spearman RankIC for a single cross-section.
type PeriodIC struct {
	AsOf   time.Time `json:"as_of"`
	RankIC *float64  `json:"rank_ic,omitempty"`
	ValidN int       `json:"valid_n"`
	// Insufficient 表示截面不足 MinRankICSample 只，这一期只展示、不进汇总。
	Insufficient bool `json:"insufficient,omitempty"`
}

// MinRankICSample 是一期 RankIC 进入汇总所需的最少股票数。N 只股票在没有预测力时
// IC 的标准差约为 1/√(N−1)：3 只是 0.71，50 只是 0.14，小截面的 IC 只是噪声。
const MinRankICSample = 50

// HorizonIC pairs a holding horizon in trading days with its mean RankIC for
// exponential decay half-life estimation.
type HorizonIC struct {
	HorizonDays int     `json:"horizon_days"`
	MeanRankIC  float64 `json:"mean_rank_ic"`
}

// RankICResult aggregates cross-sectional RankIC, ICIR, and IC Half-Life.
type RankICResult struct {
	MeanRankIC     *float64   `json:"mean_rank_ic,omitempty"`
	ICStd          *float64   `json:"ic_std,omitempty"`
	ICIR           *float64   `json:"icir,omitempty"`
	// ICIRAnnualized 用 Newey-West 长期标准差、并按实际取样频率年化。h 日标签每日滚动取样时
	// 相邻样本重叠，直接 ICIR×√252 会夸大约 √h 倍。
	ICIRAnnualized *float64 `json:"icir_annualized,omitempty"`
	// NWT 是 IC 均值的 Newey-West t 值，滞后 HoldingDays−1。
	NWT                 *float64 `json:"nw_t,omitempty"`
	HoldingDays         int      `json:"holding_days,omitempty"`
	InsufficientPeriods int      `json:"insufficient_periods,omitempty"`
	// SmallSampleMeanIC 是截面不足的那些期的均值，仅供参考，不得用于准入。
	SmallSampleMeanIC *float64 `json:"small_sample_mean_ic,omitempty"`
	PositiveRatio  *float64   `json:"positive_ratio,omitempty"`
	HalfLifeDays   *float64   `json:"half_life_days,omitempty"`
	ValidPeriods   int        `json:"valid_periods"`
	SkippedPeriods int        `json:"skipped_periods"`
	Series         []PeriodIC `json:"series,omitempty"`
}

// ComputeSpearmanRankIC calculates tie-adjusted Spearman rank correlation for
// a cross-section. Returns nil when fewer than 3 finite pairs exist or either
// series has zero variance (all tied).
func ComputeSpearmanRankIC(points []FactorPoint) *float64 {
	var xs, ys []float64
	for _, pt := range points {
		if isFinite(pt.Factor) && isFinite(pt.ForwardReturn) {
			xs = append(xs, pt.Factor)
			ys = append(ys, pt.ForwardReturn)
		}
	}
	if len(xs) < 3 {
		return nil
	}
	rx := averageRanks(xs)
	ry := averageRanks(ys)
	return pearsonCorr(rx, ry)
}

func averageRanks(vals []float64) []float64 {
	n := len(vals)
	type idxVal struct {
		idx int
		val float64
	}
	pairs := make([]idxVal, n)
	for i, v := range vals {
		pairs[i] = idxVal{idx: i, val: v}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].val < pairs[j].val })

	ranks := make([]float64, n)
	for i := 0; i < n; {
		j := i + 1
		for j < n && pairs[j].val == pairs[i].val {
			j++
		}
		// Average 1-based rank for ties in [i, j).
		avgRank := float64(i+1+j) / 2.0
		for k := i; k < j; k++ {
			ranks[pairs[k].idx] = avgRank
		}
		i = j
	}
	return ranks
}

func pearsonCorr(x, y []float64) *float64 {
	n := len(x)
	if n < 2 || n != len(y) {
		return nil
	}
	mx, _ := meanStd(x)
	my, _ := meanStd(y)
	var num, dx2, dy2 float64
	for i := 0; i < n; i++ {
		dx := x[i] - mx
		dy := y[i] - my
		num += dx * dy
		dx2 += dx * dx
		dy2 += dy * dy
	}
	denom := math.Sqrt(dx2 * dy2)
	if denom <= 0 || !isFinite(denom) {
		return nil
	}
	c := num / denom
	if c > 1 {
		c = 1
	} else if c < -1 {
		c = -1
	}
	return ptrFloat(c)
}

// ComputeRankIC aggregates cross-sectional Spearman RankIC, ICIR, and optional
// multi-horizon IC Half-Life. holdingDays 是标签的持有交易日数，小于 1 按 1 处理。
func ComputeRankIC(slices []CrossSectionSlice, horizonCurve []HorizonIC, holdingDays int) RankICResult {
	holdingDays = max(holdingDays, 1)
	res := RankICResult{
		Series:      make([]PeriodIC, 0, len(slices)),
		HoldingDays: holdingDays,
	}
	var validICs, smallICs []float64
	var asOf []time.Time
	posCount := 0

	for _, sl := range slices {
		validN := 0
		for _, pt := range sl.Points {
			if isFinite(pt.Factor) && isFinite(pt.ForwardReturn) {
				validN++
			}
		}
		ic := ComputeSpearmanRankIC(sl.Points)
		small := validN < MinRankICSample
		res.Series = append(res.Series, PeriodIC{
			AsOf:         sl.AsOf,
			RankIC:       ic,
			ValidN:       validN,
			Insufficient: small,
		})
		if ic == nil {
			res.SkippedPeriods++
			continue
		}
		if small {
			res.InsufficientPeriods++
			smallICs = append(smallICs, *ic)
			continue
		}
		validICs = append(validICs, *ic)
		asOf = append(asOf, sl.AsOf)
		if *ic > 0 {
			posCount++
		}
	}

	if len(smallICs) > 0 {
		m, _ := meanStd(smallICs)
		res.SmallSampleMeanIC = ptrFloat(m)
	}
	res.ValidPeriods = len(validICs)
	if len(validICs) > 0 {
		mean, sd := meanStd(validICs)
		res.MeanRankIC = ptrFloat(mean)
		res.PositiveRatio = ptrFloat(float64(posCount) / float64(len(validICs)))
		if len(validICs) >= 2 {
			res.ICStd = ptrFloat(sd)
			if sd > 0 {
				icir := mean / sd
				res.ICIR = ptrFloat(icir)
			}
			if t := factor.NeweyWestT(validICs, holdingDays-1); isFinite(t) {
				res.NWT = ptrFloat(t)
				res.ICIRAnnualized = ptrFloat(t / math.Sqrt(float64(len(validICs))) * math.Sqrt(periodsPerYear(asOf)))
			}
		}
	}
	if len(horizonCurve) > 0 {
		res.HalfLifeDays = EstimateICHalfLife(horizonCurve)
	}
	return res
}

// periodsPerYear 由样本日期推算一年有多少期，封顶为交易日数。日期不全时按每日取样。
func periodsPerYear(days []time.Time) float64 {
	if n := len(days); n >= 2 && !days[0].IsZero() {
		if span := days[n-1].Sub(days[0]).Hours() / 24; span > 0 {
			return math.Min(float64(n-1)/span*365.25, tradingDaysPerYear)
		}
	}
	return tradingDaysPerYear
}

// EstimateICHalfLife estimates factor IC decay half-life (in trading days) by
// fitting an exponential decay |IC(h)| = |IC_0| * exp(-λ * h) via log-linear
// OLS across multi-horizon RankIC points. Returns nil when fewer than 2 valid
// distinct horizons exist, λ <= 0 (IC is not decaying) or the IC changes sign.
func EstimateICHalfLife(curve []HorizonIC) *float64 {
	var hs, lns []float64
	positive := false
	for _, pt := range curve {
		if pt.HorizonDays <= 0 || !isFinite(pt.MeanRankIC) {
			continue
		}
		mag := math.Abs(pt.MeanRankIC)
		if mag <= 1e-12 {
			continue
		}
		// 符号翻转说明因子由动量变成反转，不是同一个信号在指数衰减，取绝对值拟合会给出无意义的半衰期。
		if s := pt.MeanRankIC > 0; len(hs) > 0 && s != positive {
			return nil
		} else {
			positive = s
		}
		hs = append(hs, float64(pt.HorizonDays))
		lns = append(lns, math.Log(mag))
	}
	if len(hs) < 2 {
		return nil
	}
	meanH, _ := meanStd(hs)
	meanY, _ := meanStd(lns)
	var num, den float64
	for i := range hs {
		dh := hs[i] - meanH
		num += dh * (lns[i] - meanY)
		den += dh * dh
	}
	if den <= 0 {
		return nil
	}
	slope := num / den
	lambda := -slope
	if lambda <= 1e-12 || !isFinite(lambda) {
		return nil
	}
	return ptrFloat(math.Ln2 / lambda)
}

// ---------------------------------------------------------------------------
// 6. Implementation Shortfall (TCA 4-way Decomposition)
// ---------------------------------------------------------------------------

// TCAOrder captures the lifecycle prices of a parent order for Perold (1988)
// 4-way Implementation Shortfall decomposition.
type TCAOrder struct {
	Symbol        string   `json:"symbol"`
	Side          string   `json:"side"` // "buy" or "sell"
	TargetQty     int      `json:"target_qty"`
	FilledQty     int      `json:"filled_qty"`
	DecisionPrice float64  `json:"decision_price"` // P_d: signal/decision price
	ArrivalPrice  float64  `json:"arrival_price"`  // P_a: order release/arrival price
	AvgExecPrice  float64  `json:"avg_exec_price"` // P_e: average fill price
	ClosePrice    float64  `json:"close_price"`    // P_c: benchmark close price for unfilled shares
	ExplicitFees  float64  `json:"explicit_fees"`  // Commission + stamp tax + transfer fee
	ADVYuan       *float64 `json:"adv_yuan,omitempty"`
	BarVolume     *int64   `json:"bar_volume,omitempty"`
}

// TCAOrderBreakdown is the per-order 4-way cost attribution.
// Positive values represent execution cost/drag; negative values represent price improvement.
type TCAOrderBreakdown struct {
	Symbol          string   `json:"symbol"`
	Side            string   `json:"side"`
	TargetQty       int      `json:"target_qty,omitempty"`
	FilledQty       int      `json:"filled_qty,omitempty"`
	DecisionPrice   float64  `json:"decision_price,omitempty"`
	ArrivalPrice    float64  `json:"arrival_price,omitempty"`
	AvgExecPrice    float64  `json:"avg_exec_price,omitempty"`
	ClosePrice      float64  `json:"close_price,omitempty"`
	PaperNotional   float64  `json:"paper_notional"`
	DelayCost       float64  `json:"delay_cost"`
	SlippageCost    float64  `json:"slippage_cost"`
	OpportunityCost float64  `json:"opportunity_cost"`
	ExplicitFees    float64  `json:"explicit_fees"`
	TotalISCost     float64  `json:"total_is_cost"`
	ImpactBps       float64  `json:"impact_bps,omitempty"`
	TotalISBps      float64  `json:"total_is_bps"`
	ADVYuan         *float64 `json:"adv_yuan,omitempty"`
	BarVolume       *int64   `json:"bar_volume,omitempty"`
}

// TCASummary aggregates 4-way Implementation Shortfall across orders.
// Basis-point fields are nil when no valid orders exist.
type TCASummary struct {
	ValidOrders        int                 `json:"valid_orders"`
	SkippedOrders      int                 `json:"skipped_orders"`
	TotalPaperNotional float64             `json:"total_paper_notional"`
	FillRate           *float64            `json:"fill_rate,omitempty"`
	DelayCost          float64             `json:"delay_cost"`
	SlippageCost       float64             `json:"slippage_cost"`
	OpportunityCost    float64             `json:"opportunity_cost"`
	ExplicitFees       float64             `json:"explicit_fees"`
	TotalISCost        float64             `json:"total_is_cost"`
	DelayBps           *float64            `json:"delay_bps,omitempty"`
	SlippageBps        *float64            `json:"slippage_bps,omitempty"`
	ImpactBps          *float64            `json:"impact_bps,omitempty"`
	OpportunityBps     *float64            `json:"opportunity_bps,omitempty"`
	ExplicitFeeBps     *float64            `json:"explicit_fee_bps,omitempty"`
	TotalISBps         *float64            `json:"total_is_bps,omitempty"`
	Orders             []TCAOrderBreakdown `json:"orders,omitempty"`
}

// ComputeImplementationShortfall decomposes execution shortfall into exact
// Perold (1988) 4-way components:
//
//	Delay       = s · Q_fill · (P_arrival - P_decision)
//	Slippage    = s · Q_fill · (P_exec    - P_arrival)
//	Opportunity = s · (Q_target - Q_fill) · (P_close - P_decision)
//	Fees        = ExplicitFees
//	Total IS    = Delay + Slippage + Opportunity + Fees
//
// where s = +1 for buy and s = -1 for sell. Invalid or incomplete orders are
// skipped and counted in SkippedOrders instead of fabricating zeros.
func ComputeImplementationShortfall(orders []TCAOrder) TCASummary {
	var sum TCASummary
	var totalTarget, totalFilled int

	for _, o := range orders {
		var sign float64
		switch o.Side {
		case "buy":
			sign = 1
		case "sell":
			sign = -1
		default:
			sum.SkippedOrders++
			continue
		}
		if o.TargetQty <= 0 || o.FilledQty < 0 || o.FilledQty > o.TargetQty {
			sum.SkippedOrders++
			continue
		}
		if !isFinite(o.DecisionPrice) || o.DecisionPrice <= 0 || !isFinite(o.ExplicitFees) || o.ExplicitFees < 0 {
			sum.SkippedOrders++
			continue
		}
		if o.FilledQty > 0 && (!isFinite(o.ArrivalPrice) || o.ArrivalPrice <= 0 || !isFinite(o.AvgExecPrice) || o.AvgExecPrice <= 0) {
			sum.SkippedOrders++
			continue
		}
		unfilled := o.TargetQty - o.FilledQty
		if unfilled > 0 && (!isFinite(o.ClosePrice) || o.ClosePrice <= 0) {
			sum.SkippedOrders++
			continue
		}

		paperNotional := float64(o.TargetQty) * o.DecisionPrice
		delay := 0.0
		slippage := 0.0
		if o.FilledQty > 0 {
			fq := float64(o.FilledQty)
			delay = sign * fq * (o.ArrivalPrice - o.DecisionPrice)
			slippage = sign * fq * (o.AvgExecPrice - o.ArrivalPrice)
		}
		opp := 0.0
		if unfilled > 0 {
			opp = sign * float64(unfilled) * (o.ClosePrice - o.DecisionPrice)
		}
		total := delay + slippage + opp + o.ExplicitFees

		sum.ValidOrders++
		totalTarget += o.TargetQty
		totalFilled += o.FilledQty
		sum.TotalPaperNotional += paperNotional
		sum.DelayCost += delay
		sum.SlippageCost += slippage
		sum.OpportunityCost += opp
		sum.ExplicitFees += o.ExplicitFees
		sum.TotalISCost += total
		sum.Orders = append(sum.Orders, TCAOrderBreakdown{
			Symbol:          o.Symbol,
			Side:            o.Side,
			TargetQty:       o.TargetQty,
			FilledQty:       o.FilledQty,
			DecisionPrice:   o.DecisionPrice,
			ArrivalPrice:    o.ArrivalPrice,
			AvgExecPrice:    o.AvgExecPrice,
			ClosePrice:      o.ClosePrice,
			PaperNotional:   paperNotional,
			DelayCost:       delay,
			SlippageCost:    slippage,
			OpportunityCost: opp,
			ExplicitFees:    o.ExplicitFees,
			TotalISCost:     total,
			ImpactBps:       slippage / paperNotional * 10000.0,
			TotalISBps:      total / paperNotional * 10000.0,
			ADVYuan:         o.ADVYuan,
			BarVolume:       o.BarVolume,
		})
	}

	if sum.ValidOrders > 0 && sum.TotalPaperNotional > 0 {
		bpsScale := 10000.0 / sum.TotalPaperNotional
		sum.DelayBps = ptrFloat(sum.DelayCost * bpsScale)
		sum.SlippageBps = ptrFloat(sum.SlippageCost * bpsScale)
		sum.ImpactBps = ptrFloat(sum.SlippageCost * bpsScale)
		sum.OpportunityBps = ptrFloat(sum.OpportunityCost * bpsScale)
		sum.ExplicitFeeBps = ptrFloat(sum.ExplicitFees * bpsScale)
		sum.TotalISBps = ptrFloat(sum.TotalISCost * bpsScale)
		sum.FillRate = ptrFloat(float64(totalFilled) / float64(totalTarget))
	}
	return sum
}

// ---------------------------------------------------------------------------
// 7. MFE / MAE & Exit Efficiency
// ---------------------------------------------------------------------------

// TradeExcursion holds path extrema for a closed round to diagnose exit quality.
// Matches pkg/journal conventions: MFE = MaxHigh/Entry - 1, MAE = MinLow/Entry - 1.
type TradeExcursion struct {
	RoundID         int      `json:"round_id"`
	Symbol          string   `json:"symbol"`
	EntryPrice      float64  `json:"entry_price"`
	ExitPrice       float64  `json:"exit_price"`
	MaxHigh         float64  `json:"max_high"`                    // Highest price during hold
	SellableMaxHigh float64  `json:"sellable_max_high,omitempty"` // Optional T+1 sellable-window high
	MinLow          float64  `json:"min_low"`                     // Lowest price during hold
	RealizedReturn  *float64 `json:"realized_return,omitempty"`   // Optional net-of-fee return override
}

// TradeExcursionResult is the per-round excursion & exit-efficiency diagnostic.
type TradeExcursionResult struct {
	RoundID        int      `json:"round_id"`
	Symbol         string   `json:"symbol"`
	MFE            float64  `json:"mfe"`
	MAE            float64  `json:"mae"`
	RealizedReturn float64  `json:"realized_return"`
	ExitEfficiency *float64 `json:"exit_efficiency,omitempty"` // nil if sellable MFE <= 0
	Giveback       float64  `json:"giveback"`                  // SellableMFE - RealizedReturn
}

// ExcursionSummary aggregates MFE, MAE, Exit Efficiency, and Edge Ratio.
type ExcursionSummary struct {
	SampleCount          int                    `json:"sample_count"`
	SkippedCount         int                    `json:"skipped_count"`
	AvgMFE               *float64               `json:"avg_mfe,omitempty"`
	MedianMFE            *float64               `json:"median_mfe,omitempty"`
	AvgMAE               *float64               `json:"avg_mae,omitempty"`
	MedianMAE            *float64               `json:"median_mae,omitempty"`
	AvgExitEfficiency    *float64               `json:"avg_exit_efficiency,omitempty"`
	MedianExitEfficiency *float64               `json:"median_exit_efficiency,omitempty"`
	EdgeRatio            *float64               `json:"edge_ratio,omitempty"` // AvgMFE / |AvgMAE|
	AvgGiveback          *float64               `json:"avg_giveback,omitempty"`
	PerTrade             []TradeExcursionResult `json:"per_trade,omitempty"`
}

// ComputeExcursion calculates MFE, MAE, Exit Efficiency, Giveback, and E-Ratio.
// Incomplete or non-finite entries are skipped rather than fabricated as 0.
func ComputeExcursion(trades []TradeExcursion) ExcursionSummary {
	var sum ExcursionSummary
	var mfes, maes, effs, givebacks []float64

	for _, tr := range trades {
		if !isFinite(tr.EntryPrice) || tr.EntryPrice <= 0 ||
			!isFinite(tr.MaxHigh) || tr.MaxHigh <= 0 ||
			!isFinite(tr.MinLow) || tr.MinLow <= 0 {
			sum.SkippedCount++
			continue
		}
		var realized float64
		if tr.RealizedReturn != nil {
			if !isFinite(*tr.RealizedReturn) {
				sum.SkippedCount++
				continue
			}
			realized = *tr.RealizedReturn
		} else {
			if !isFinite(tr.ExitPrice) || tr.ExitPrice <= 0 {
				sum.SkippedCount++
				continue
			}
			realized = tr.ExitPrice/tr.EntryPrice - 1
		}

		mfe := tr.MaxHigh/tr.EntryPrice - 1
		mae := tr.MinLow/tr.EntryPrice - 1
		sellHi := tr.MaxHigh
		if tr.SellableMaxHigh > 0 && isFinite(tr.SellableMaxHigh) {
			sellHi = tr.SellableMaxHigh
		}
		sellableMFE := sellHi/tr.EntryPrice - 1
		giveback := sellableMFE - realized

		var exitEff *float64
		if sellableMFE > 0 {
			e := realized / sellableMFE
			if e > 1 {
				e = 1
			}
			exitEff = ptrFloat(e)
			if exitEff != nil {
				effs = append(effs, *exitEff)
			}
		}

		mfes = append(mfes, mfe)
		maes = append(maes, mae)
		givebacks = append(givebacks, giveback)
		sum.PerTrade = append(sum.PerTrade, TradeExcursionResult{
			RoundID:        tr.RoundID,
			Symbol:         tr.Symbol,
			MFE:            mfe,
			MAE:            mae,
			RealizedReturn: realized,
			ExitEfficiency: exitEff,
			Giveback:       giveback,
		})
	}

	sum.SampleCount = len(mfes)
	if len(mfes) > 0 {
		avgMFE, _ := meanStd(mfes)
		avgMAE, _ := meanStd(maes)
		avgGB, _ := meanStd(givebacks)
		sum.AvgMFE = ptrFloat(avgMFE)
		sum.MedianMFE = ptrFloat(sortedMedian(mfes))
		sum.AvgMAE = ptrFloat(avgMAE)
		sum.MedianMAE = ptrFloat(sortedMedian(maes))
		sum.AvgGiveback = ptrFloat(avgGB)
		if avgMAE < 0 {
			sum.EdgeRatio = ptrFloat(avgMFE / math.Abs(avgMAE))
		}
	}
	if len(effs) > 0 {
		avgEff, _ := meanStd(effs)
		sum.AvgExitEfficiency = ptrFloat(avgEff)
		sum.MedianExitEfficiency = ptrFloat(sortedMedian(effs))
	}
	return sum
}

func sortedMedian(vals []float64) float64 {
	if len(vals) == 0 {
		return math.NaN()
	}
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	return median(cp)
}

// ---------------------------------------------------------------------------
// 8. Regime-Split Performance Matrix
// ---------------------------------------------------------------------------

// RegimeTag labels a trading day along NovaTrader's dual-axis Regime state
// machine: inner market sentiment Stage (ice/recover/warm/hot/fade) and outer
// global risk Overlay (normal/risk_off/crisis_shock).
type RegimeTag struct {
	Day     time.Time `json:"day"`
	Stage   string    `json:"stage"`
	Overlay string    `json:"overlay,omitempty"`
}

// RegimeMetrics holds performance statistics sliced to a single regime bucket.
// All ratios are nil when sample size is insufficient or denominators are zero.
type RegimeMetrics struct {
	Regime           string   `json:"regime"`
	Days             int      `json:"days"`
	CumulativeReturn *float64 `json:"cumulative_return,omitempty"`
	AnnualReturn     *float64 `json:"annual_return,omitempty"`
	AvgDailyReturn   *float64 `json:"avg_daily_return,omitempty"`
	Volatility       *float64 `json:"volatility,omitempty"`
	Sharpe           *float64 `json:"sharpe,omitempty"`
	Sortino          *float64 `json:"sortino,omitempty"`
	MaxDrawdown      *float64 `json:"max_drawdown,omitempty"`
	Calmar           *float64 `json:"calmar,omitempty"`
	CVaR5            *float64 `json:"cvar_5,omitempty"`
	Rounds           int      `json:"rounds"`
	WinRate          *float64 `json:"win_rate,omitempty"`
	Expectancy       *float64 `json:"expectancy,omitempty"`
}

// RegimeMatrix reports performance decomposed by inner stage, outer overlay,
// and the 2D stage|overlay cross-product.
type RegimeMatrix struct {
	ByStage        []RegimeMetrics `json:"by_stage,omitempty"`
	ByOverlay      []RegimeMetrics `json:"by_overlay,omitempty"`
	ByCell         []RegimeMetrics `json:"by_cell,omitempty"`
	UnlabelledDays int             `json:"unlabelled_days"`
}

// ComputeRegimeMatrix partitions daily returns and closed rounds (attributed by
// entry day OpenTime) across regime labels. Days lacking a tag are counted in
// UnlabelledDays and never merged into synthetic zero buckets.
func ComputeRegimeMatrix(initial, riskFree float64, equity []EquityPoint, rounds []Round, tags []RegimeTag) RegimeMatrix {
	var mat RegimeMatrix
	if len(equity) == 0 || initial <= 0 || !isFinite(initial) {
		return mat
	}

	tagByDay := make(map[string]RegimeTag, len(tags))
	for _, tg := range tags {
		tagByDay[dayKey(tg.Day)] = tg
	}

	stageRets := map[string][]float64{}
	overlayRets := map[string][]float64{}
	cellRets := map[string][]float64{}

	prev := initial
	for _, p := range equity {
		if !isFinite(prev) || prev <= 0 || !isFinite(p.Equity) {
			prev = p.Equity
			continue
		}
		ret := p.Equity/prev - 1
		prev = p.Equity
		if !isFinite(ret) {
			continue
		}

		tg, ok := tagByDay[dayKey(p.Day)]
		if !ok || (tg.Stage == "" && tg.Overlay == "") {
			mat.UnlabelledDays++
			continue
		}
		if tg.Stage != "" {
			stageRets[tg.Stage] = append(stageRets[tg.Stage], ret)
		}
		if tg.Overlay != "" {
			overlayRets[tg.Overlay] = append(overlayRets[tg.Overlay], ret)
		}
		if tg.Stage != "" && tg.Overlay != "" {
			cell := tg.Stage + "|" + tg.Overlay
			cellRets[cell] = append(cellRets[cell], ret)
		}
	}

	stageRounds := map[string][]Round{}
	overlayRounds := map[string][]Round{}
	cellRounds := map[string][]Round{}
	for _, r := range rounds {
		tg, ok := tagByDay[dayKey(r.OpenTime)]
		if !ok {
			continue
		}
		if tg.Stage != "" {
			stageRounds[tg.Stage] = append(stageRounds[tg.Stage], r)
		}
		if tg.Overlay != "" {
			overlayRounds[tg.Overlay] = append(overlayRounds[tg.Overlay], r)
		}
		if tg.Stage != "" && tg.Overlay != "" {
			cell := tg.Stage + "|" + tg.Overlay
			cellRounds[cell] = append(cellRounds[cell], r)
		}
	}

	mat.ByStage = buildRegimeSlice(stageRets, stageRounds, riskFree)
	mat.ByOverlay = buildRegimeSlice(overlayRets, overlayRounds, riskFree)
	mat.ByCell = buildRegimeSlice(cellRets, cellRounds, riskFree)
	return mat
}

func buildRegimeSlice(retsMap map[string][]float64, roundsMap map[string][]Round, riskFree float64) []RegimeMetrics {
	if len(retsMap) == 0 && len(roundsMap) == 0 {
		return nil
	}
	keys := make([]string, 0, len(retsMap))
	seen := make(map[string]struct{}, len(retsMap))
	for k := range retsMap {
		keys = append(keys, k)
		seen[k] = struct{}{}
	}
	for k := range roundsMap {
		if _, ok := seen[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	out := make([]RegimeMetrics, 0, len(keys))
	for _, k := range keys {
		out = append(out, computeRegimeBucket(k, retsMap[k], roundsMap[k], riskFree))
	}
	return out
}

func computeRegimeBucket(label string, rets []float64, rounds []Round, riskFree float64) RegimeMetrics {
	rm := RegimeMetrics{
		Regime: label,
		Days:   len(rets),
		Rounds: len(rounds),
	}

	if len(rets) > 0 {
		nav := 1.0
		peak := 1.0
		mdd := 0.0
		for _, r := range rets {
			nav *= 1 + r
			if nav > peak {
				peak = nav
			}
			if peak > 0 {
				if dd := (peak - nav) / peak; dd > mdd {
					mdd = dd
				}
			}
		}
		cum := nav - 1
		rm.CumulativeReturn = ptrFloat(cum)
		rm.MaxDrawdown = ptrFloat(mdd)

		var ann float64
		if cum > -1 {
			ann = math.Pow(1+cum, tradingDaysPerYear/float64(len(rets))) - 1
		} else {
			ann = -1
		}
		rm.AnnualReturn = ptrFloat(ann)
		rm.Calmar = ComputeCalmar(ann, mdd)

		mean, sd := meanStd(rets)
		rm.AvgDailyReturn = ptrFloat(mean)
		if len(rets) >= 2 {
			rm.Volatility = ptrFloat(sd * math.Sqrt(tradingDaysPerYear))
			if sd > 0 && isFinite(riskFree) {
				rm.Sharpe = ptrFloat((mean - riskFree/tradingDaysPerYear) / sd * math.Sqrt(tradingDaysPerYear))
			}
		}
		rm.Sortino = ComputeSortino(rets, riskFree)
		rm.CVaR5 = ComputeCVaR(rets, 0.05)
	}

	if len(rounds) > 0 {
		wins := 0
		sumRet := 0.0
		for _, r := range rounds {
			if r.PnL > 0 {
				wins++
			}
			sumRet += r.Return
		}
		rm.WinRate = ptrFloat(float64(wins) / float64(len(rounds)))
		rm.Expectancy = ptrFloat(sumRet / float64(len(rounds)))
	}
	return rm
}

// ---------------------------------------------------------------------------
// 9. Brinson-Fachler Sector Attribution
// ---------------------------------------------------------------------------

// BrinsonHolding 表示组合在某一行业（如 SW1/SW2）或单只持仓上的权重与收益率。
// 同一行业传入多笔持仓时自动按权重合并。
type BrinsonHolding struct {
	Sector string  `json:"sector"`
	Weight float64 `json:"weight"`
	Return float64 `json:"return"`
}

// BrinsonSectorEffect 是单个行业的 Brinson-Fachler (1985) 三因子归因明细。
type BrinsonSectorEffect struct {
	Sector          string  `json:"sector"`
	PortfolioWeight float64 `json:"portfolio_weight"`
	BenchmarkWeight float64 `json:"benchmark_weight"`
	ActiveWeight    float64 `json:"active_weight"`
	PortfolioReturn float64 `json:"portfolio_return"`
	BenchmarkReturn float64 `json:"benchmark_return"`
	Allocation      float64 `json:"allocation"`  // A_i = (w_p,i - w_b,i) * (r_b,i - R_b)
	Selection       float64 `json:"selection"`   // S_i = w_b,i * (r_p,i - r_b,i)
	Interaction     float64 `json:"interaction"` // I_i = (w_p,i - w_b,i) * (r_p,i - r_b,i)
	TotalEffect     float64 `json:"total_effect"`
}

// BrinsonAttribution 是组合相对基准的 Brinson-Fachler 行业归因汇总。
type BrinsonAttribution struct {
	PortfolioReturn float64               `json:"portfolio_return"`
	BenchmarkReturn float64               `json:"benchmark_return"`
	ExcessReturn    float64               `json:"excess_return"`
	Allocation      float64               `json:"allocation"`
	Selection       float64               `json:"selection"`
	Interaction     float64               `json:"interaction"`
	Residual        float64               `json:"residual"`
	Sectors         []BrinsonSectorEffect `json:"sectors"`
}

// ComputeBrinsonAttribution 计算 Brinson-Fachler 行业归因分解：
//
//	Allocation  A_i = (w_p,i - w_b,i) * (r_b,i - R_b)
//	Selection   S_i = w_b,i * (r_p,i - r_b,i)
//	Interaction I_i = (w_p,i - w_b,i) * (r_p,i - r_b,i)
//
// 严守「没取到 ≠ 0」：当基准行业权重缺失/为空、基准总权重 <= 0、组合持仓为空、
// 或任一正权重基准行业缺失有效基准收益时，直接返回 nil。
func ComputeBrinsonAttribution(
	portfolioHoldings []BrinsonHolding,
	benchmarkWeights map[string]float64,
	sectorReturns map[string]float64,
) *BrinsonAttribution {
	if len(portfolioHoldings) == 0 || len(benchmarkWeights) == 0 {
		return nil
	}

	// 1. 校验并汇总基准行业权重与基准总收益 R_b = sum_i(w_b,i * r_b,i)。
	benchW := make(map[string]float64, len(benchmarkWeights))
	benchWeightSum := 0.0
	benchRet := 0.0
	sectorSet := make(map[string]struct{}, len(benchmarkWeights)+len(portfolioHoldings))
	for sec, w := range benchmarkWeights {
		if sec == "" || !isFinite(w) || w < 0 {
			return nil
		}
		if w == 0 {
			continue
		}
		rb, ok := sectorReturns[sec]
		if !ok || !isFinite(rb) {
			// 正权重基准行业缺失收益率：严守「没取到 ≠ 0」，不得补 0。
			return nil
		}
		benchW[sec] = w
		benchWeightSum += w
		benchRet += w * rb
		sectorSet[sec] = struct{}{}
	}
	if benchWeightSum <= 0 || !isFinite(benchRet) {
		return nil
	}
	// 归一化基准权重至和为 1.0，保证 R_b 与 Brinson-Fachler 精确恒等式对未归一/舍入漂移权重严格守恒。
	for sec := range benchW {
		benchW[sec] /= benchWeightSum
	}
	benchRet /= benchWeightSum

	// 2. 汇总组合各行业权重 w_p,i 与加权收益率 r_p,i。
	portW := make(map[string]float64, len(portfolioHoldings))
	portWR := make(map[string]float64, len(portfolioHoldings))
	portWeightSum := 0.0
	for _, h := range portfolioHoldings {
		if h.Sector == "" || !isFinite(h.Weight) || !isFinite(h.Return) || h.Weight < 0 {
			return nil
		}
		if h.Weight == 0 {
			continue
		}
		portW[h.Sector] += h.Weight
		portWR[h.Sector] += h.Weight * h.Return
		portWeightSum += h.Weight
		sectorSet[h.Sector] = struct{}{}
	}
	if portWeightSum <= 0 {
		return nil
	}

	sectors := make([]string, 0, len(sectorSet))
	for sec := range sectorSet {
		sectors = append(sectors, sec)
	}
	sort.Strings(sectors)

	// 归一化组合权重至和为 1.0（保留各行业内部加权收益率 rp = portWR[sec]/rawW[sec] 不变），
	// 确保 sum(w_p,i) == sum(w_b,i) == 1，使 sum(A_i + S_i + I_i) == R_p - R_b 精确到机器精度。
	portRet := 0.0
	for sec, w := range portW {
		if w > 0 {
			portW[sec] = w / portWeightSum
			portWR[sec] /= portWeightSum
			portRet += portWR[sec]
		}
	}

	out := &BrinsonAttribution{
		PortfolioReturn: portRet,
		BenchmarkReturn: benchRet,
		ExcessReturn:    portRet - benchRet,
		Sectors:         make([]BrinsonSectorEffect, 0, len(sectors)),
	}

	for _, sec := range sectors {
		wp := portW[sec]
		wb := benchW[sec]
		rb, hasRB := sectorReturns[sec]
		if !hasRB || !isFinite(rb) {
			// 基准权重为 0 的组合外行业若缺板块基准收益，回退至总基准收益 R_b，
			// 使 Allocation = 0 且总归因严格守恒。
			rb = benchRet
		}
		rp := rb
		if wp > 0 {
			rp = portWR[sec] / wp
		}
		activeW := wp - wb
		alloc := activeW * (rb - benchRet)
		sel := wb * (rp - rb)
		inter := activeW * (rp - rb)
		total := alloc + sel + inter

		out.Allocation += alloc
		out.Selection += sel
		out.Interaction += inter
		out.Sectors = append(out.Sectors, BrinsonSectorEffect{
			Sector:          sec,
			PortfolioWeight: wp,
			BenchmarkWeight: wb,
			ActiveWeight:    activeW,
			PortfolioReturn: rp,
			BenchmarkReturn: rb,
			Allocation:      alloc,
			Selection:       sel,
			Interaction:     inter,
			TotalEffect:     total,
		})
	}
	out.Residual = out.ExcessReturn - (out.Allocation + out.Selection + out.Interaction)
	return out
}
