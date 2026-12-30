package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/ashare"
	"server/pkg/backtest"
	"server/pkg/brokerif/sim"
)

// LiquidityBucketKey 定义按 20 日日均成交额 (ADV) 划分的三档 A 股流动性桶，
// 另设 adv_unknown 显式承接 ADV 缺失样本（严守「没取到 ≠ 0」）。
type LiquidityBucketKey string

const (
	LiquidityBucketSmall   LiquidityBucketKey = "adv_lt_2e8"   // ADV < 2亿
	LiquidityBucketMedium  LiquidityBucketKey = "adv_2e8_10e8" // 2-10亿
	LiquidityBucketLarge   LiquidityBucketKey = "adv_gt_10e8"  // > 10亿
	LiquidityBucketUnknown LiquidityBucketKey = "adv_unknown"  // 流动性缺失

	advSmallCutoffYuan = 200_000_000.0   // 2 亿人民币
	advLargeCutoffYuan = 1_000_000_000.0 // 10 亿人民币

	// ExitDiagEarlyOrGiveback 是盘后退出效率诊断的权威标签：
	// 当平均 MFE 偏高且 ExitEfficiency < 40% 时自动发射。
	ExitDiagEarlyOrGiveback = "退出过早/回吐过重"
)

// ClassifyLiquidityBucket 按日均成交额（人民币元）归类流动性桶。
// adv == nil 或 <= 0 或非有限数一律归入 adv_unknown，严禁误判为 <2亿。
func ClassifyLiquidityBucket(advYuan *float64) (LiquidityBucketKey, string) {
	if advYuan == nil || !isFiniteFloat(*advYuan) || *advYuan <= 0 {
		return LiquidityBucketUnknown, "ADV 缺失"
	}
	v := *advYuan
	switch {
	case v < advSmallCutoffYuan:
		return LiquidityBucketSmall, "ADV < 2亿"
	case v <= advLargeCutoffYuan:
		return LiquidityBucketMedium, "2-10亿"
	default:
		return LiquidityBucketLarge, "> 10亿"
	}
}

// TCAFillRecord 是一笔已完结（实盘或模拟盘）母单的执行观测记录。
type TCAFillRecord struct {
	OrderID           string   `json:"order_id,omitempty"`
	Symbol            string   `json:"symbol"`
	Side              string   `json:"side"`             // buy | sell
	Source            string   `json:"source,omitempty"` // live | sim
	TargetQty         int      `json:"target_qty"`
	FilledQty         int      `json:"filled_qty"`
	DecisionPrice     float64  `json:"decision_price"`
	ArrivalPrice      float64  `json:"arrival_price"`
	AvgExecPrice      float64  `json:"avg_exec_price"`
	ClosePrice        float64  `json:"close_price"`
	ExplicitFees      float64  `json:"explicit_fees"`
	ADVYuan           *float64 `json:"adv_yuan,omitempty"`           // 20日日均成交额（元）
	BarVolume         *int64   `json:"bar_volume,omitempty"`         // 成交所在 K 线总成交量（股）
	ParticipationRate *float64 `json:"participation_rate,omitempty"` // 可选直接传入单笔占 K 线量比
	TickSize          *float64 `json:"tick_size,omitempty"`          // 可选最小变动价位，缺省 0.01
}

// TCAExcursionInput 是一笔闭环回合的 MFE/MAE 路径观测记录。
// 支持直接传价格路径（Entry/Exit/MaxHigh/MinLow），也支持直接传金额口径（RealizedPnL/MFEPnL/MAEPnL）。
type TCAExcursionInput struct {
	RoundID         int      `json:"round_id"`
	Symbol          string   `json:"symbol"`
	ADVYuan         *float64 `json:"adv_yuan,omitempty"`
	EntryPrice      float64  `json:"entry_price,omitempty"`
	ExitPrice       float64  `json:"exit_price,omitempty"`
	MaxHigh         float64  `json:"max_high,omitempty"`
	SellableMaxHigh float64  `json:"sellable_max_high,omitempty"`
	MinLow          float64  `json:"min_low,omitempty"`
	RealizedReturn  *float64 `json:"realized_return,omitempty"`
	RealizedPnL     *float64 `json:"realized_pnl,omitempty"`
	MFEPnL          *float64 `json:"mfe_pnl,omitempty"`
	MAEPnL          *float64 `json:"mae_pnl,omitempty"`
	ExitReason      string   `json:"exit_reason,omitempty"`
}

// TCACalibratorConfig 控制 MFE/MAE 诊断阈值和 sim/match.go 自动校准边界。
type TCACalibratorConfig struct {
	CurrentRule          sim.MatchRule `json:"current_rule"`
	MinBucketSamples     int           `json:"min_bucket_samples"`     // 最小可信分桶样本数（默认 3）
	HighMFEThreshold     float64       `json:"high_mfe_threshold"`     // 触发“高MFE”诊断线（默认 0.04 = 4%）
	LowExitEffThreshold  float64       `json:"low_exit_eff_threshold"` // 退出效率警戒线（默认 0.40 = 40%）
	WideMAEThreshold     float64       `json:"wide_mae_threshold"`     // 承压过重线（默认 -0.05 = -5%）
	MinSlippageTicks     int           `json:"min_slippage_ticks"`     // 默认 1
	MaxSlippageTicks     int           `json:"max_slippage_ticks"`     // 默认 15
	MinVolumeCap         float64       `json:"min_volume_cap"`         // 默认 0.01
	MaxVolumeCap         float64       `json:"max_volume_cap"`         // 默认 0.15
	SlippageSafetyBuffer float64       `json:"slippage_safety_buffer"` // 校准缓冲比例（默认 0.15）
}

// DefaultTCACalibratorConfig 返回机构级默认校准配置。
func DefaultTCACalibratorConfig() TCACalibratorConfig {
	return TCACalibratorConfig{
		CurrentRule:          sim.DefaultMatchRule(),
		MinBucketSamples:     3,
		HighMFEThreshold:     0.04,
		LowExitEffThreshold:  0.40,
		WideMAEThreshold:     -0.05,
		MinSlippageTicks:     1,
		MaxSlippageTicks:     15,
		MinVolumeCap:         0.01,
		MaxVolumeCap:         0.15,
		SlippageSafetyBuffer: 0.15,
	}
}

func (c TCACalibratorConfig) normalize() TCACalibratorConfig {
	d := DefaultTCACalibratorConfig()
	if c.CurrentRule.VolumeCap <= 0 {
		c.CurrentRule = d.CurrentRule
	}
	if c.MinBucketSamples <= 0 {
		c.MinBucketSamples = d.MinBucketSamples
	}
	if c.HighMFEThreshold <= 0 {
		c.HighMFEThreshold = d.HighMFEThreshold
	}
	if c.LowExitEffThreshold <= 0 || c.LowExitEffThreshold >= 1 {
		c.LowExitEffThreshold = d.LowExitEffThreshold
	}
	if c.WideMAEThreshold >= 0 {
		c.WideMAEThreshold = d.WideMAEThreshold
	}
	if c.MinSlippageTicks <= 0 {
		c.MinSlippageTicks = d.MinSlippageTicks
	}
	if c.MaxSlippageTicks < c.MinSlippageTicks {
		c.MaxSlippageTicks = d.MaxSlippageTicks
	}
	if c.MinVolumeCap <= 0 {
		c.MinVolumeCap = d.MinVolumeCap
	}
	if c.MaxVolumeCap <= c.MinVolumeCap || c.MaxVolumeCap > 1 {
		c.MaxVolumeCap = d.MaxVolumeCap
	}
	if c.SlippageSafetyBuffer < 0 {
		c.SlippageSafetyBuffer = d.SlippageSafetyBuffer
	}
	return c
}

// SimMatchRecommendation 是面向 pkg/brokerif/sim/match.go 的单桶撮合参数回写建议。
type SimMatchRecommendation struct {
	Calibrated               bool          `json:"calibrated"`
	Confidence               string        `json:"confidence"` // high | medium | insufficient_samples
	RecommendedSlippageTicks int           `json:"recommended_slippage_ticks"`
	RecommendedVolumeCap     float64       `json:"recommended_volume_cap"`
	RecommendedLimitFill     string        `json:"recommended_limit_fill"`
	MatchRule                sim.MatchRule `json:"match_rule"`
	DeltaSlippageTicks       int           `json:"delta_slippage_ticks"`
	DeltaVolumeCap           float64       `json:"delta_volume_cap"`
	EmpiricalMeanTicks       *float64      `json:"empirical_mean_ticks,omitempty"`
	EmpiricalP75Ticks        *float64      `json:"empirical_p75_ticks,omitempty"`
	EmpiricalParticipation   *float64      `json:"empirical_participation,omitempty"`
	Rationale                string        `json:"rationale"`
}

// LiquidityBucketTCA 汇总单个流动性分桶的 4 维实现缺口、MFE/MAE 与撮合校准建议。
type LiquidityBucketTCA struct {
	Bucket             LiquidityBucketKey     `json:"bucket"`
	Label              string                 `json:"label"`
	FillCount          int                    `json:"fill_count"`
	SkippedFills       int                    `json:"skipped_fills"`
	TotalPaperNotional float64                `json:"total_paper_notional"`
	FillRate           *float64               `json:"fill_rate"`
	DelayBps           *float64               `json:"delay_bps"`
	SlippageBps        *float64               `json:"slippage_bps"`
	OpportunityBps     *float64               `json:"opportunity_bps"`
	FeesBps            *float64               `json:"fees_bps"`
	TotalISBps         *float64               `json:"total_is_bps"`
	Excursion          *ExitEfficiencySummary `json:"excursion,omitempty"`
	Recommendation     SimMatchRecommendation `json:"recommendation"`
}

// ExitEfficiencyTrade 是单笔闭环回合的 MFE/MAE 退出效率明细。
// MAE 为可空指针（nil 表示未采集到盘中最大不利偏移，严守「没取到 ≠ 0」）。
type ExitEfficiencyTrade struct {
	RoundID        int      `json:"round_id"`
	Symbol         string   `json:"symbol"`
	MFE            float64  `json:"mfe"`
	MAE            *float64 `json:"mae"`
	RealizedValue  float64  `json:"realized_value"` // 收益率口径（小数）或金额口径
	Basis          string   `json:"basis"`          // return | pnl
	ExitEfficiency *float64 `json:"exit_efficiency"`
	Giveback       float64  `json:"giveback"`
	ExitReason     string   `json:"exit_reason,omitempty"`
}

// ExitEfficiencySummary 汇总闭环交易的 MFE/MAE、退出效率与自动诊断标签。
type ExitEfficiencySummary struct {
	Basis                string                `json:"basis,omitempty"` // return | pnl
	SampleCount          int                   `json:"sample_count"`
	SkippedCount         int                   `json:"skipped_count"`
	AvgMFE               *float64              `json:"avg_mfe"`
	MedianMFE            *float64              `json:"median_mfe"`
	AvgMAE               *float64              `json:"avg_mae"`
	MedianMAE            *float64              `json:"median_mae"`
	AvgExitEfficiency    *float64              `json:"avg_exit_efficiency"`
	MedianExitEfficiency *float64              `json:"median_exit_efficiency"`
	AvgGiveback          *float64              `json:"avg_giveback"`
	EdgeRatio            *float64              `json:"edge_ratio"`
	DiagnosticTags       []string              `json:"diagnostic_tags"`
	PerTrade             []ExitEfficiencyTrade `json:"per_trade,omitempty"`
}

// TCACalibrationRequest 用于 POST /v1/backtest/tca。
type TCACalibrationRequest struct {
	Strategy   string               `json:"strategy,omitempty"`
	TaskID     int                  `json:"task_id,omitempty"`
	Source     string               `json:"source,omitempty"` // live | sim | all
	Fills      []TCAFillRecord      `json:"fills,omitempty"`
	Excursions []TCAExcursionInput  `json:"excursions,omitempty"`
	Config     *TCACalibratorConfig `json:"config,omitempty"`
}

// TCACalibrationReport 是 4 维 TCA、MFE/MAE 退出效率与 sim/match.go 自动校准的完整报告。
type TCACalibrationReport struct {
	// 仅自动读账时填写。strategy/task_id 标识模拟样本，实盘与实时遥测均为整个 LIVE 账本。
	LiveAccountOrders int                                           `json:"live_account_orders,omitempty"`
	AsOf              string                                        `json:"as_of"`
	Strategy          string                                        `json:"strategy,omitempty"`
	TaskID            *int                                          `json:"task_id,omitempty"`
	Source            string                                        `json:"source"`
	Degraded          bool                                          `json:"degraded"`
	Note              string                                        `json:"note,omitempty"`
	OverallTCA        backtest.TCASummary                           `json:"overall_tca"`
	DelayBps          *float64                                      `json:"delay_bps"`
	SlippageBps       *float64                                      `json:"slippage_bps"`
	OpportunityBps    *float64                                      `json:"opportunity_bps"`
	FeesBps           *float64                                      `json:"fees_bps"`
	TotalISBps        *float64                                      `json:"total_is_bps"`
	FillRate          *float64                                      `json:"fill_rate"`
	Excursion         ExitEfficiencySummary                         `json:"excursion"`
	DiagnosticTags    []string                                      `json:"diagnostic_tags"`
	Buckets           []LiquidityBucketTCA                          `json:"buckets"`
	MatchRuleByBucket map[LiquidityBucketKey]SimMatchRecommendation `json:"match_rule_by_bucket"`
}

// CalibrateTCA 纯函数：按流动性分桶（<2亿 / 2-10亿 / >10亿 / 缺失）计算 4 维实现缺口、
// MFE/MAE 退出效率诊断（含「退出过早/回吐过重」自动标签）及 sim/match.go 校准建议。
func CalibrateTCA(req TCACalibrationRequest, now time.Time) (*TCACalibrationReport, error) {
	cfg := DefaultTCACalibratorConfig()
	if req.Config != nil {
		cfg = req.Config.normalize()
	} else {
		cfg = cfg.normalize()
	}
	sourceFilter := strings.ToLower(strings.TrimSpace(req.Source))
	if sourceFilter == "" {
		sourceFilter = "all"
	}
	if sourceFilter != "all" && sourceFilter != "live" && sourceFilter != "sim" {
		return nil, fmt.Errorf("%w: source must be all, live, or sim", ErrBadRequest)
	}
	if err := validateExcursionBasisConsistency(req.Excursions); err != nil {
		return nil, err
	}

	// 按 source 过滤成交
	filteredFills := make([]TCAFillRecord, 0, len(req.Fills))
	for _, f := range req.Fills {
		fs := strings.ToLower(strings.TrimSpace(f.Source))
		if sourceFilter != "all" && fs != "" && fs != sourceFilter {
			continue
		}
		filteredFills = append(filteredFills, f)
	}

	// 全局 4 维实现缺口
	allOrders := make([]backtest.TCAOrder, 0, len(filteredFills))
	fillsByBucket := map[LiquidityBucketKey][]TCAFillRecord{
		LiquidityBucketSmall:  {},
		LiquidityBucketMedium: {},
		LiquidityBucketLarge:  {},
	}
	for _, f := range filteredFills {
		allOrders = append(allOrders, toBacktestTCAOrder(f))
		bk, _ := ClassifyLiquidityBucket(f.ADVYuan)
		fillsByBucket[bk] = append(fillsByBucket[bk], f)
	}
	overallTCA := backtest.ComputeImplementationShortfall(allOrders)

	// 全局 & 分桶 MFE/MAE 退出效率
	overallExc := evaluateExitEfficiency(req.Excursions, cfg)
	excByBucket := map[LiquidityBucketKey][]TCAExcursionInput{}
	for _, e := range req.Excursions {
		bk, _ := ClassifyLiquidityBucket(e.ADVYuan)
		excByBucket[bk] = append(excByBucket[bk], e)
	}

	// 按固定顺序产出 3 个标准流动性分桶；仅当存在缺失 ADV 样本时附带 adv_unknown 桶
	bucketOrder := []LiquidityBucketKey{LiquidityBucketSmall, LiquidityBucketMedium, LiquidityBucketLarge}
	if len(fillsByBucket[LiquidityBucketUnknown]) > 0 || len(excByBucket[LiquidityBucketUnknown]) > 0 {
		bucketOrder = append(bucketOrder, LiquidityBucketUnknown)
	}

	buckets := make([]LiquidityBucketTCA, 0, len(bucketOrder))
	ruleMap := make(map[LiquidityBucketKey]SimMatchRecommendation, len(bucketOrder))
	for _, bk := range bucketOrder {
		label := bucketLabel(bk)
		bFills := fillsByBucket[bk]
		bOrders := make([]backtest.TCAOrder, 0, len(bFills))
		for _, f := range bFills {
			bOrders = append(bOrders, toBacktestTCAOrder(f))
		}
		bTCA := backtest.ComputeImplementationShortfall(bOrders)
		evidence, evidenceTCA := independentFills(bFills, bTCA)
		rec := recommendSimMatchRule(bk, evidence, evidenceTCA, cfg)
		if len(evidence) == 0 && len(bFills) > 0 && !rec.Calibrated {
			rec.Confidence = "sim_only_not_evidence"
			rec.Rationale = "模拟/回测成交的滑点就是撮合参数本身，不能反过来校准该参数；需要实盘成交样本。" + rec.Rationale
		}

		var bExc *ExitEfficiencySummary
		if len(excByBucket[bk]) > 0 {
			es := evaluateExitEfficiency(excByBucket[bk], cfg)
			bExc = &es
		}

		bt := LiquidityBucketTCA{
			Bucket:             bk,
			Label:              label,
			FillCount:          bTCA.ValidOrders,
			SkippedFills:       bTCA.SkippedOrders,
			TotalPaperNotional: bTCA.TotalPaperNotional,
			FillRate:           bTCA.FillRate,
			DelayBps:           bTCA.DelayBps,
			SlippageBps:        bTCA.SlippageBps,
			OpportunityBps:     bTCA.OpportunityBps,
			FeesBps:            bTCA.ExplicitFeeBps,
			TotalISBps:         bTCA.TotalISBps,
			Excursion:          bExc,
			Recommendation:     rec,
		}
		buckets = append(buckets, bt)
		ruleMap[bk] = rec
	}

	diagTags := append([]string{}, overallExc.DiagnosticTags...)
	if overallTCA.TotalISBps != nil && *overallTCA.TotalISBps > 30.0 {
		diagTags = appendUniqueTag(diagTags, "执行冲击偏高(IS>30bps)")
	}
	if overallTCA.OpportunityBps != nil && *overallTCA.OpportunityBps > 15.0 {
		diagTags = appendUniqueTag(diagTags, "漏单机会成本过高")
	}
	if overallTCA.DelayBps != nil && *overallTCA.DelayBps > 12.0 {
		diagTags = appendUniqueTag(diagTags, "信号至报单延迟偏大")
	}

	degraded := overallTCA.ValidOrders == 0 && overallExc.SampleCount == 0
	note := ""
	if degraded {
		note = "未提供有效成交或闭环回合样本，所有 TCA 与退出效率读数保持缺失（没取到≠0）"
	}

	rep := &TCACalibrationReport{
		AsOf:              now.UTC().Format(time.RFC3339),
		Strategy:          strings.TrimSpace(req.Strategy),
		Source:            sourceFilter,
		Degraded:          degraded,
		Note:              note,
		OverallTCA:        overallTCA,
		DelayBps:          overallTCA.DelayBps,
		SlippageBps:       overallTCA.SlippageBps,
		OpportunityBps:    overallTCA.OpportunityBps,
		FeesBps:           overallTCA.ExplicitFeeBps,
		TotalISBps:        overallTCA.TotalISBps,
		FillRate:          overallTCA.FillRate,
		Excursion:         overallExc,
		DiagnosticTags:    diagTags,
		Buckets:           buckets,
		MatchRuleByBucket: ruleMap,
	}
	if req.TaskID > 0 {
		id := req.TaskID
		rep.TaskID = &id
	}
	return rep, nil
}

// 仅限已有实盘账本的只读归因，不参与交易链路。
type liveTCALedger interface {
	LiveTCAOrders(context.Context, time.Time) ([]TCAFillRecord, error)
}

// RunTCACalibration 在没有显式样本时按来源取数。合并的是逐单观测，
// 再统一按目标名义金额计算 IS，不能相加或直接平均两组 bps。
func (uc *Usecase) RunTCACalibration(ctx context.Context, req TCACalibrationRequest) (*TCACalibrationReport, error) {
	source := strings.ToLower(strings.TrimSpace(req.Source))
	loadLive := (source == "" || source == "all" || source == "live") && len(req.Fills) == 0 && len(req.Excursions) == 0
	if source != "live" && (len(req.Fills) == 0 || len(req.Excursions) == 0) && (req.TaskID > 0 || strings.TrimSpace(req.Strategy) != "") && uc.repo != nil {
		var t *Task
		var err error
		if req.TaskID > 0 {
			t, err = uc.repo.GetTask(ctx, req.TaskID)
			if err != nil {
				return nil, err
			}
		} else {
			t, err = uc.repo.LatestSucceeded(ctx, strings.TrimSpace(req.Strategy), KindSingle)
			if err != nil {
				return nil, err
			}
		}
		if t != nil {
			req.TaskID = t.ID
			if req.Strategy == "" {
				req.Strategy = t.Strategy
			}
			var parsed backtest.Report
			hasParsed := false
			if raw, rerr := uc.repo.Report(ctx, t.ID); rerr == nil && len(raw) > 0 {
				if json.Unmarshal(raw, &parsed) == nil {
					hasParsed = true
				}
			}
			if hasParsed {
				if req.Config == nil {
					cfg := DefaultTCACalibratorConfig()
					cfg.CurrentRule = sim.MatchRule{
						SlippageTicks: parsed.Config.SlippageTicks,
						VolumeCap:     parsed.Config.VolumeCap,
						LimitFill:     parsed.Config.LimitFill,
						QueueFill:     parsed.Config.QueueFill,
						Impact:        parsed.Config.Impact,
					}
					req.Config = &cfg
				}
				if len(req.Excursions) == 0 && parsed.Excursion != nil {
					for _, pt := range parsed.Excursion.PerTrade {
						ret := pt.RealizedReturn
						req.Excursions = append(req.Excursions, TCAExcursionInput{
							RoundID:        pt.RoundID,
							Symbol:         pt.Symbol,
							EntryPrice:     1.0,
							ExitPrice:      1.0 + pt.RealizedReturn,
							MaxHigh:        1.0 + pt.MFE,
							MinLow:         1.0 + pt.MAE,
							RealizedReturn: &ret,
						})
					}
				}
				if len(req.Fills) == 0 && parsed.TCA != nil && len(parsed.TCA.Orders) > 0 {
					req.Fills = append(req.Fills, fillsFromReportTCA(parsed.TCA.Orders)...)
				}
			}
			// 历史报告未落 parsed.TCA 时，回退至回测成交明细（Trades）。
			if len(req.Fills) == 0 {
				if trades, _, terr := uc.repo.Trades(ctx, TradeFilter{TaskID: t.ID, Limit: 1000}); terr == nil && len(trades) > 0 {
					slipTicks := 0
					if hasParsed {
						slipTicks = parsed.Config.SlippageTicks
					}
					req.Fills = append(req.Fills, fillsFromBacktestTrades(trades, slipTicks)...)
				}
			}
		}
	}
	now := uc.now()
	liveCount := 0
	if ledger, ok := uc.repo.(liveTCALedger); ok && loadLive {
		live, err := ledger.LiveTCAOrders(ctx, now)
		if err != nil {
			return nil, fmt.Errorf("读取实盘归因样本: %w", err)
		}
		for _, row := range live {
			if row.Source == "live" {
				req.Fills = append(req.Fills, row)
				liveCount++
			}
		}
	}
	report, err := CalibrateTCA(req, now)
	if err == nil {
		report.LiveAccountOrders = liveCount
	}
	return report, err
}

// fillsFromReportTCA 将 backtest.Report.TCA.Orders 映射为 TCAFillRecord。
// 优先使用明细携带的真实价格与数量；存量报告若缺少逐单价格，则按 PaperNotional 与四维成本还原等价母单。
func fillsFromReportTCA(orders []backtest.TCAOrderBreakdown) []TCAFillRecord {
	out := make([]TCAFillRecord, 0, len(orders))
	for _, o := range orders {
		side := strings.ToLower(strings.TrimSpace(o.Side))
		if side != "buy" && side != "sell" {
			continue
		}
		if o.TargetQty > 0 && o.DecisionPrice > 0 {
			rec := TCAFillRecord{
				Symbol:        o.Symbol,
				Side:          side,
				Source:        "sim",
				TargetQty:     o.TargetQty,
				FilledQty:     o.FilledQty,
				DecisionPrice: o.DecisionPrice,
				ArrivalPrice:  o.ArrivalPrice,
				AvgExecPrice:  o.AvgExecPrice,
				ClosePrice:    o.ClosePrice,
				ExplicitFees:  o.ExplicitFees,
				ADVYuan:       o.ADVYuan,
				BarVolume:     o.BarVolume,
			}
			if rec.ArrivalPrice <= 0 {
				rec.ArrivalPrice = rec.DecisionPrice
			}
			if rec.ClosePrice <= 0 {
				rec.ClosePrice = rec.DecisionPrice
			}
			out = append(out, rec)
			continue
		}
		// 兼容仅含金额汇总的存量 TCAOrderBreakdown：按 100 股规范还原，保持四维 bps 完全守恒。
		if o.PaperNotional <= 0 || !isFiniteFloat(o.PaperNotional) {
			continue
		}
		const normQty = 100
		sign := 1.0
		if side == "sell" {
			sign = -1.0
		}
		pDec := o.PaperNotional / float64(normQty)
		pArr := pDec + sign*(o.DelayCost/float64(normQty))
		pExec := pArr + sign*(o.SlippageCost/float64(normQty))
		if pDec <= 0 || pArr <= 0 || pExec <= 0 {
			continue
		}
		out = append(out, TCAFillRecord{
			Symbol:        o.Symbol,
			Side:          side,
			Source:        "sim",
			TargetQty:     normQty,
			FilledQty:     normQty,
			DecisionPrice: pDec,
			ArrivalPrice:  pArr,
			AvgExecPrice:  pExec,
			ClosePrice:    pExec,
			ExplicitFees:  math.Max(0, o.ExplicitFees),
			ADVYuan:       o.ADVYuan,
			BarVolume:     o.BarVolume,
		})
	}
	return out
}

// fillsFromBacktestTrades 将回测成交明细（buy/sell）转为 TCAFillRecord。
func fillsFromBacktestTrades(trades []backtest.Trade, slippageTicks int) []TCAFillRecord {
	out := make([]TCAFillRecord, 0, len(trades))
	for _, tr := range trades {
		side := strings.ToLower(strings.TrimSpace(tr.Side))
		if side != "buy" && side != "sell" {
			continue
		}
		if tr.Qty <= 0 || tr.Price <= 0 || !isFiniteFloat(tr.Price) {
			continue
		}
		arrival := tr.ArrivalPrice
		if arrival <= 0 || !isFiniteFloat(arrival) {
			if tr.ImpactBps > 0 && isFiniteFloat(tr.ImpactBps) {
				frac := tr.ImpactBps / 10000.0
				if side == "buy" {
					arrival = tr.Price / (1.0 + frac)
				} else if frac < 1.0 {
					arrival = tr.Price / (1.0 - frac)
				}
			} else if slippageTicks > 0 {
				tickDelta := float64(slippageTicks) * ashare.Tick
				if side == "buy" && tr.Price > tickDelta {
					arrival = tr.Price - tickDelta
				} else if side == "sell" {
					arrival = tr.Price + tickDelta
				}
			}
			if arrival <= 0 {
				arrival = tr.Price
			}
		}
		out = append(out, TCAFillRecord{
			Symbol:        tr.Symbol,
			Side:          side,
			Source:        "sim",
			TargetQty:     tr.Qty,
			FilledQty:     tr.Qty,
			DecisionPrice: arrival,
			ArrivalPrice:  arrival,
			AvgExecPrice:  tr.Price,
			ClosePrice:    tr.Price,
			ExplicitFees:  math.Max(0, tr.Fee),
		})
	}
	return out
}

func toBacktestTCAOrder(f TCAFillRecord) backtest.TCAOrder {
	return backtest.TCAOrder{
		Symbol:        strings.ToUpper(strings.TrimSpace(f.Symbol)),
		Side:          strings.ToLower(strings.TrimSpace(f.Side)),
		TargetQty:     f.TargetQty,
		FilledQty:     f.FilledQty,
		DecisionPrice: f.DecisionPrice,
		ArrivalPrice:  f.ArrivalPrice,
		AvgExecPrice:  f.AvgExecPrice,
		ClosePrice:    f.ClosePrice,
		ExplicitFees:  f.ExplicitFees,
		ADVYuan:       f.ADVYuan,
		BarVolume:     f.BarVolume,
	}
}

func bucketLabel(k LiquidityBucketKey) string {
	switch k {
	case LiquidityBucketSmall:
		return "ADV < 2亿"
	case LiquidityBucketMedium:
		return "2-10亿"
	case LiquidityBucketLarge:
		return "> 10亿"
	default:
		return "ADV 缺失"
	}
}

func classifyExcursionInput(in TCAExcursionInput) string {
	if isFiniteFloat(in.EntryPrice) && in.EntryPrice > 0 &&
		isFiniteFloat(in.MaxHigh) && in.MaxHigh > 0 &&
		isFiniteFloat(in.MinLow) && in.MinLow > 0 {
		if (in.RealizedReturn != nil && isFiniteFloat(*in.RealizedReturn)) ||
			(isFiniteFloat(in.ExitPrice) && in.ExitPrice > 0) {
			return "return"
		}
	}
	if in.RealizedPnL != nil && in.MFEPnL != nil &&
		isFiniteFloat(*in.RealizedPnL) && isFiniteFloat(*in.MFEPnL) {
		return "pnl"
	}
	return ""
}

func validateExcursionBasisConsistency(inputs []TCAExcursionInput) error {
	seen := ""
	for _, in := range inputs {
		b := classifyExcursionInput(in)
		if b == "" {
			continue
		}
		if seen == "" {
			seen = b
		} else if seen != b {
			return fmt.Errorf("%w: cannot mix return-basis and pnl-basis excursion records in the same batch", ErrBadRequest)
		}
	}
	return nil
}

func evaluateExitEfficiency(inputs []TCAExcursionInput, cfg TCACalibratorConfig) ExitEfficiencySummary {
	sum := ExitEfficiencySummary{
		DiagnosticTags: []string{},
	}
	var mfes, maes, effs, givebacks []float64
	highMFESampleCount := 0
	activeBasis := ""

	for _, in := range inputs {
		basis := classifyExcursionInput(in)
		if basis == "" {
			sum.SkippedCount++
			continue
		}
		// 严禁把 return 口径（小数 ~0.08）与 pnl 口径（元 ~6000）混入同一均值。
		if activeBasis == "" {
			activeBasis = basis
		} else if activeBasis != basis {
			sum.SkippedCount++
			continue
		}

		// 模式 A：价格路径口径（与 backtest.ComputeExcursion 完全一致）
		if basis == "return" {
			var realized float64
			if in.RealizedReturn != nil {
				realized = *in.RealizedReturn
			} else {
				realized = in.ExitPrice/in.EntryPrice - 1
			}

			mfe := in.MaxHigh/in.EntryPrice - 1
			mae := in.MinLow/in.EntryPrice - 1
			sellHi := in.MaxHigh
			if in.SellableMaxHigh > 0 && isFiniteFloat(in.SellableMaxHigh) {
				sellHi = in.SellableMaxHigh
			}
			sellableMFE := sellHi/in.EntryPrice - 1
			giveback := sellableMFE - realized

			var eff *float64
			if sellableMFE > 1e-12 {
				e := realized / sellableMFE
				if e > 1.0 {
					e = 1.0
				}
				eff = floatPtr(e)
				if eff != nil {
					effs = append(effs, *eff)
				}
			}
			if mfe >= cfg.HighMFEThreshold {
				highMFESampleCount++
			}
			mfes = append(mfes, mfe)
			maes = append(maes, mae)
			givebacks = append(givebacks, giveback)
			sum.PerTrade = append(sum.PerTrade, ExitEfficiencyTrade{
				RoundID:        in.RoundID,
				Symbol:         strings.ToUpper(strings.TrimSpace(in.Symbol)),
				MFE:            mfe,
				MAE:            floatPtr(mae),
				RealizedValue:  realized,
				Basis:          "return",
				ExitEfficiency: eff,
				Giveback:       giveback,
				ExitReason:     in.ExitReason,
			})
			continue
		}

		// 模式 B：直接金额口径（RealizedPnL / MFEPnL / 可空 MAEPnL）
		// 严守「没取到 ≠ 0」：MAEPnL 缺失或非有限时保持 nil，绝不补 0 稀释 AvgMAE / EdgeRatio。
		mfe := *in.MFEPnL
		realized := *in.RealizedPnL
		var maePtr *float64
		if in.MAEPnL != nil && isFiniteFloat(*in.MAEPnL) {
			maePtr = floatPtr(*in.MAEPnL)
			maes = append(maes, *in.MAEPnL)
		}
		giveback := mfe - realized
		var eff *float64
		if mfe > 1e-12 {
			e := realized / mfe
			if e > 1.0 {
				e = 1.0
			}
			eff = floatPtr(e)
			if eff != nil {
				effs = append(effs, *eff)
			}
		}
		if mfe > 0 {
			highMFESampleCount++
		}
		mfes = append(mfes, mfe)
		givebacks = append(givebacks, giveback)
		sum.PerTrade = append(sum.PerTrade, ExitEfficiencyTrade{
			RoundID:        in.RoundID,
			Symbol:         strings.ToUpper(strings.TrimSpace(in.Symbol)),
			MFE:            mfe,
			MAE:            maePtr,
			RealizedValue:  realized,
			Basis:          "pnl",
			ExitEfficiency: eff,
			Giveback:       giveback,
			ExitReason:     in.ExitReason,
		})
	}

	sum.Basis = activeBasis
	sum.SampleCount = len(mfes)
	if len(mfes) > 0 {
		avgMFE := sliceMean(mfes)
		avgGB := sliceMean(givebacks)
		sum.AvgMFE = floatPtr(avgMFE)
		sum.MedianMFE = floatPtr(sliceQuantile(mfes, 0.50))
		sum.AvgGiveback = floatPtr(avgGB)
		if len(maes) > 0 {
			avgMAE := sliceMean(maes)
			sum.AvgMAE = floatPtr(avgMAE)
			sum.MedianMAE = floatPtr(sliceQuantile(maes, 0.50))
			if avgMAE < -1e-12 {
				sum.EdgeRatio = floatPtr(avgMFE / math.Abs(avgMAE))
			}
		}
	}
	if len(effs) > 0 {
		avgEff := sliceMean(effs)
		sum.AvgExitEfficiency = floatPtr(avgEff)
		sum.MedianExitEfficiency = floatPtr(sliceQuantile(effs, 0.50))

		// 核心自动诊断规则：当平均 MFE 偏高且 ExitEfficiency < 40% 时自动发射「退出过早/回吐过重」
		avgMFEHigh := false
		if sum.AvgMFE != nil {
			if activeBasis == "return" {
				avgMFEHigh = *sum.AvgMFE >= cfg.HighMFEThreshold
			} else {
				avgMFEHigh = *sum.AvgMFE > 0 && highMFESampleCount > 0
			}
		}
		if avgMFEHigh && avgEff < cfg.LowExitEffThreshold {
			sum.DiagnosticTags = appendUniqueTag(sum.DiagnosticTags, ExitDiagEarlyOrGiveback)
		}
	}
	if sum.AvgMAE != nil && activeBasis == "return" && *sum.AvgMAE < cfg.WideMAEThreshold {
		sum.DiagnosticTags = appendUniqueTag(sum.DiagnosticTags, "止损偏宽/盘中承压过重")
	}
	return sum
}

// independentFills 只保留非模拟来源的成交。模拟成交滑点 = 当前 SlippageTicks 的输出，
// 再加安全缓冲回写会形成自激棘轮：1→2→3→…→15 tick，回测越校准越悲观。
func independentFills(fills []TCAFillRecord, all backtest.TCASummary) ([]TCAFillRecord, backtest.TCASummary) {
	out := make([]TCAFillRecord, 0, len(fills))
	orders := make([]backtest.TCAOrder, 0, len(fills))
	for _, f := range fills {
		if strings.EqualFold(strings.TrimSpace(f.Source), "sim") {
			continue
		}
		out = append(out, f)
		orders = append(orders, toBacktestTCAOrder(f))
	}
	if len(out) == len(fills) {
		return fills, all
	}
	return out, backtest.ComputeImplementationShortfall(orders)
}

// recommendSimMatchRule 基于真实分桶滑点（tick）、成交率与机会成本，
// 反向推导 pkg/brokerif/sim/match.go 的 RecommendedSlippageTicks 与 RecommendedVolumeCap。
func recommendSimMatchRule(
	bk LiquidityBucketKey,
	fills []TCAFillRecord,
	tca backtest.TCASummary,
	cfg TCACalibratorConfig,
) SimMatchRecommendation {
	baseVolCap, minTicksFloor, defaultLimitFill := liquidityDefaults(bk, cfg)

	// 样本不足时不硬拍新参数，保持保守基准并明确标注 insufficient_samples
	if tca.ValidOrders < cfg.MinBucketSamples {
		rule := sim.MatchRule{
			SlippageTicks: clampInt(maxInt(cfg.CurrentRule.SlippageTicks, minTicksFloor), cfg.MinSlippageTicks, cfg.MaxSlippageTicks),
			VolumeCap:     round4(clampFloat(baseVolCap, cfg.MinVolumeCap, cfg.MaxVolumeCap)),
			LimitFill:     defaultLimitFill,
		}
		return SimMatchRecommendation{
			Calibrated:               false,
			Confidence:               "insufficient_samples",
			RecommendedSlippageTicks: rule.SlippageTicks,
			RecommendedVolumeCap:     rule.VolumeCap,
			RecommendedLimitFill:     rule.LimitFill,
			MatchRule:                rule,
			DeltaSlippageTicks:       rule.SlippageTicks - cfg.CurrentRule.SlippageTicks,
			DeltaVolumeCap:           round4(rule.VolumeCap - cfg.CurrentRule.VolumeCap),
			Rationale:                fmt.Sprintf("有效样本 %d < 最小校准门槛 %d，暂沿用流动性分桶保守先验参数", tca.ValidOrders, cfg.MinBucketSamples),
		}
	}

	// 1. 统计每笔有效成交的真实滑点 Tick（不利方向为正）与占 K 线成交量比例
	var slipTicks []float64
	var parts []float64
	for _, f := range fills {
		if f.FilledQty <= 0 || !isFiniteFloat(f.ArrivalPrice) || f.ArrivalPrice <= 0 || !isFiniteFloat(f.AvgExecPrice) || f.AvgExecPrice <= 0 {
			continue
		}
		sign := 0.0
		switch strings.ToLower(strings.TrimSpace(f.Side)) {
		case "buy":
			sign = 1.0
		case "sell":
			sign = -1.0
		default:
			continue
		}
		tick := ashare.Tick
		if f.TickSize != nil && isFiniteFloat(*f.TickSize) && *f.TickSize > 0 {
			tick = *f.TickSize
		}
		adverseTicks := sign * (f.AvgExecPrice - f.ArrivalPrice) / tick
		slipTicks = append(slipTicks, adverseTicks)

		if f.ParticipationRate != nil && isFiniteFloat(*f.ParticipationRate) && *f.ParticipationRate > 0 {
			parts = append(parts, *f.ParticipationRate)
		} else if f.BarVolume != nil && *f.BarVolume > 0 {
			parts = append(parts, float64(f.FilledQty)/float64(*f.BarVolume))
		}
	}

	// 2. 推导 RecommendedSlippageTicks：混合均值与 P75 上分位 + 安全缓冲，防止回测低估实盘冲击
	var meanTicksPtr, p75TicksPtr *float64
	recTicks := minTicksFloor
	if len(slipTicks) > 0 {
		meanT := sliceMean(slipTicks)
		p75T := sliceQuantile(slipTicks, 0.75)
		meanTicksPtr = floatPtr(round4(meanT))
		p75TicksPtr = floatPtr(round4(p75T))

		// 取均值与 P75 的稳健加权，忽略负滑点（价格改善不用于调低保守滑点至 0）
		effTicks := math.Max(0, 0.5*math.Max(0, meanT)+0.5*math.Max(0, p75T))
		buffered := effTicks * (1.0 + cfg.SlippageSafetyBuffer)
		recTicks = int(math.Ceil(buffered - 1e-9))
		if recTicks < minTicksFloor {
			recTicks = minTicksFloor
		}
	}
	recTicks = clampInt(recTicks, cfg.MinSlippageTicks, cfg.MaxSlippageTicks)

	// 3. 推导 RecommendedVolumeCap：综合流动性基线、实测成交率、机会成本与盘口参与度
	volCap := baseVolCap
	var empPartPtr *float64
	if len(parts) > 0 {
		p75Part := sliceQuantile(parts, 0.75)
		empPartPtr = floatPtr(round4(p75Part))
		// 若实测低冲击参与度更紧，向实测 P75 收敛
		if p75Part > 0 && p75Part < volCap {
			volCap = 0.5*volCap + 0.5*p75Part
		}
	}
	if tca.FillRate != nil && *tca.FillRate < 0.90 {
		// 成交率不足说明模拟盘原先对单 K 线可吸纳量过于乐观，按成交率收紧 VolumeCap
		scale := math.Max(0.40, *tca.FillRate)
		volCap *= scale
	}
	if tca.OpportunityBps != nil && *tca.OpportunityBps > 10.0 {
		// 高机会成本（漏单严重）进一步收缩模拟成交量上限
		penalty := math.Max(0.60, 1.0-(*tca.OpportunityBps-10.0)/100.0)
		volCap *= penalty
	}
	if tca.SlippageBps != nil && *tca.SlippageBps > 15.0 {
		// 高滑点反映冲击已穿透盘口深度，降低单 K 线吃单占比上限
		volCap *= 0.85
	}
	volCap = round4(clampFloat(volCap, cfg.MinVolumeCap, cfg.MaxVolumeCap))

	// 4. 推导 LimitFill 口径
	limitFill := defaultLimitFill
	if tca.FillRate != nil && *tca.FillRate < 0.75 {
		limitFill = sim.LimitFillNever
	}

	conf := "medium"
	if tca.ValidOrders >= 15 {
		conf = "high"
	}

	rule := sim.MatchRule{
		SlippageTicks: recTicks,
		VolumeCap:     volCap,
		LimitFill:     limitFill,
	}
	rationale := fmt.Sprintf("基于 %d 笔有效成交校准：滑点建议 %d tick（原 %d），VolumeCap 建议 %.2f%%（原 %.2f%%），涨跌停口径 %s",
		tca.ValidOrders, recTicks, cfg.CurrentRule.SlippageTicks, volCap*100, cfg.CurrentRule.VolumeCap*100, limitFill)

	return SimMatchRecommendation{
		Calibrated:               true,
		Confidence:               conf,
		RecommendedSlippageTicks: recTicks,
		RecommendedVolumeCap:     volCap,
		RecommendedLimitFill:     limitFill,
		MatchRule:                rule,
		DeltaSlippageTicks:       recTicks - cfg.CurrentRule.SlippageTicks,
		DeltaVolumeCap:           round4(volCap - cfg.CurrentRule.VolumeCap),
		EmpiricalMeanTicks:       meanTicksPtr,
		EmpiricalP75Ticks:        p75TicksPtr,
		EmpiricalParticipation:   empPartPtr,
		Rationale:                rationale,
	}
}

func liquidityDefaults(bk LiquidityBucketKey, cfg TCACalibratorConfig) (baseVolCap float64, minTicks int, limitFill string) {
	switch bk {
	case LiquidityBucketSmall:
		return 0.05, 2, sim.LimitFillNever
	case LiquidityBucketMedium:
		return 0.08, 1, sim.LimitFillOpened
	case LiquidityBucketLarge:
		return 0.12, 1, sim.LimitFillOpened
	default:
		return cfg.CurrentRule.VolumeCap, cfg.MinSlippageTicks, sim.LimitFillNever
	}
}

func sliceMean(vs []float64) float64 {
	if len(vs) == 0 {
		return math.NaN()
	}
	sum := 0.0
	for _, v := range vs {
		sum += v
	}
	return sum / float64(len(vs))
}

func sliceQuantile(vs []float64, q float64) float64 {
	if len(vs) == 0 {
		return math.NaN()
	}
	cp := make([]float64, len(vs))
	copy(cp, vs)
	sort.Float64s(cp)
	if len(cp) == 1 {
		return cp[0]
	}
	pos := q * float64(len(cp)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return cp[lo]
	}
	frac := pos - float64(lo)
	return cp[lo]*(1-frac) + cp[hi]*frac
}

func appendUniqueTag(tags []string, tag string) []string {
	for _, t := range tags {
		if t == tag {
			return tags
		}
	}
	return append(tags, tag)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round4(v float64) float64 {
	return math.Round(v*10000.0) / 10000.0
}
