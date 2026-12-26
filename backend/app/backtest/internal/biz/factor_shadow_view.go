package biz

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"server/pkg/ashare"
	"server/pkg/factor"
	"server/pkg/symbol"
)

const (
	ShadowCollecting = "collecting" // 已结算不足 60 日
	ShadowTracked    = "tracked"

	shadowWhat = "每天收盘后，用日线多因子方案给沪深两市的股票打一次分并锁定，到期再用次日开盘买、第 6 个交易日开盘卖的真实行情对答案。它只做记录，不参与选股，也不影响下单。"
)

// ShadowPoint 是一个已结算信号日。
type ShadowPoint struct {
	Day       string   `json:"day"`
	IC        *float64 `json:"ic"`
	LowExcess *float64 `json:"low_excess"`
	Samples   int      `json:"samples"`
	Blocked   int      `json:"blocked"`
}

// ShadowVariantView 是一个版本的滚动成绩。收益都是 5 日、扣费前。
type ShadowVariantView struct {
	Variant     string        `json:"variant"`
	Label       string        `json:"label"`
	Desc        string        `json:"desc"`
	Status      string        `json:"status"`
	Conclusion  string        `json:"conclusion"`
	SettledDays int           `json:"settled_days"`
	PendingDays int           `json:"pending_days"`
	ICMean      *float64      `json:"ic_mean"`
	ICT         *float64      `json:"ic_t"`
	ICPositive  *float64      `json:"ic_positive"`
	LowExcess   *float64      `json:"low_excess"`
	LowT        *float64      `json:"low_t"`
	AvgSamples  *float64      `json:"avg_samples"`
	LastScored  string        `json:"last_scored"`
	LastSettled string        `json:"last_settled"`
	Notes       []string      `json:"notes"`
	Points      []ShadowPoint `json:"points"`
}

// FactorShadowView 是影子评分卡的内容。
type FactorShadowView struct {
	What         string              `json:"what"`
	Headline     string              `json:"headline"`
	Verdict      string              `json:"verdict"` // 权重表里的样本外结论原话
	WeightID     string              `json:"weight_id"`
	SampleFrom   string              `json:"sample_from"`
	SampleTo     string              `json:"sample_to"`
	RequiredDays int                 `json:"required_days"`
	SettleDays   int                 `json:"settle_days"` // 打分后要过多少个交易日才结算
	Variants     []ShadowVariantView `json:"variants"`
}

// FactorShadow 汇总两个版本的影子成绩。
func (uc *Usecase) FactorShadow(ctx context.Context) (*FactorShadowView, error) {
	repo, err := uc.shadowRepo()
	if err != nil {
		return nil, err
	}
	table, err := factor.LoadWeights(factor.DailyComposite)
	if err != nil {
		return nil, err
	}
	hash, err := factor.WeightHash(factor.DailyComposite)
	if err != nil {
		return nil, err
	}
	out := &FactorShadowView{What: shadowWhat, Headline: table.Headline, Verdict: table.Verdict, WeightID: factor.DailyComposite,
		SampleFrom: table.Sample.From, SampleTo: table.Sample.To,
		RequiredDays: factor.ShadowMinDays, SettleDays: factor.ShadowHold + factor.ShadowRoll}
	for _, v := range []ShadowVariantView{
		{Variant: ShadowChampion, Label: "原方案", Desc: "与历史评测完全同口径"},
		{Variant: ShadowChallenger, Label: "中性化对照", Desc: "先去掉行业和流通市值的影响再打分。没有历史评测，只和原方案并行比较，不会替换它"},
	} {
		// 多取的部分覆盖尚未到期的和截面不足、不计入统计的日子。
		runs, err := repo.FactorShadowRuns(ctx, v.Variant, factor.DailyComposite, hash, 2*factor.ShadowMinDays)
		if err != nil {
			return nil, err
		}
		fillShadowView(&v, runs)
		out.Variants = append(out.Variants, v)
	}
	return out, nil
}

func fillShadowView(v *ShadowVariantView, runs []FactorShadowRun) {
	v.Points, v.Notes = []ShadowPoint{}, []string{}
	var outs []factor.ShadowOutcome
	for _, r := range runs {
		v.LastScored = r.Day.Format("2006-01-02")
		v.Notes = append([]string{}, r.Notes...)
		if r.SettledAt == nil {
			v.PendingDays++
			continue
		}
		v.LastSettled = r.Day.Format("2006-01-02")
		o := factor.ShadowOutcome{IC: ptrNaN(r.IC), PoolRet: ptrNaN(r.PoolRet), LowRet: ptrNaN(r.LowRet), HiRet: ptrNaN(r.HighRet)}
		if r.Samples != nil {
			o.Samples = *r.Samples
		}
		if r.Blocked != nil {
			o.Blocked = *r.Blocked
		}
		outs = append(outs, o)
		v.Points = append(v.Points, ShadowPoint{Day: v.LastSettled, IC: r.IC, LowExcess: finitePtr(o.LowRet - o.PoolRet), Samples: o.Samples, Blocked: o.Blocked})
	}
	if n := len(v.Points); n > factor.ShadowMinDays {
		v.Points = v.Points[n-factor.ShadowMinDays:]
	}
	t := factor.ShadowRolling(outs)
	v.SettledDays = t.Days
	v.ICMean, v.ICT, v.ICPositive = finitePtr(t.IC.Mean), finitePtr(t.IC.T), finitePtr(t.IC.Positive)
	v.LowExcess, v.LowT, v.AvgSamples = finitePtr(t.LowExcess), finitePtr(t.LowT), finitePtr(t.AvgSamples)
	v.Status, v.Conclusion = shadowConclusion(v.LastScored != "", t)
}

// shadowConclusion 只说这 60 天能支持的话。排序有效不等于扣费后能赚钱，历史评测正是前者成立、后者不显著。
func shadowConclusion(started bool, t factor.ShadowTrack) (string, string) {
	switch {
	case !started:
		return ShadowCollecting, "还没有打过分。"
	case !t.Enough:
		return ShadowCollecting, fmt.Sprintf("还在收集，不能下结论（已结算 %d / %d 个交易日）。", t.Days, factor.ShadowMinDays)
	case math.IsNaN(t.IC.T) || math.Abs(t.IC.T) < 2:
		return ShadowTracked, "近 60 个已结算交易日里，看不出分数高低和之后涨跌有稳定关系。"
	case t.IC.T < 0:
		return ShadowTracked, "近 60 个已结算交易日里，分数方向与之后涨跌相反，方案可能已经失效。"
	}
	low := "最低一档没有明显更弱"
	if t.LowExcess < 0 && t.LowT <= -2 {
		low = "最低一档明显落后全池"
	}
	return ShadowTracked, "近 60 个已结算交易日里，分数高低与之后涨跌方向一致，" + low + "。这是扣费前的排序关系，不代表照着买能赚钱。"
}

// ShadowContribution 是一个因子对分数的贡献。
type ShadowContribution struct {
	Key   string  `json:"key"`
	Label string  `json:"label"`
	Value float64 `json:"value"`
}

// StockFactorShadow 是个股最近一次影子分。Status：ok 有分；unscored 当日有打分但它不在范围内；none 还没有打过分。
type StockFactorShadow struct {
	Symbol  string   `json:"symbol"`
	Status  string   `json:"status"`
	Day     string   `json:"day"`
	Score   *float64 `json:"score"`
	Pct     *float64 `json:"pct"`
	Bucket  int      `json:"bucket"`
	Buckets int      `json:"buckets"`
	Lowest  bool     `json:"lowest"`
	Text    string   `json:"text"`
	// Headline 是这套方案的样本外结论，和分数一起显示。
	Headline string               `json:"headline"`
	Contrib  []ShadowContribution `json:"contrib"`
}

// shadowStaleAfter 之前的分数不再展示：五个交易日的持有期早过了，拿出来只会误导。
const shadowStaleAfter = 10 * 24 * time.Hour

func (uc *Usecase) StockFactorShadow(ctx context.Context, raw string) (*StockFactorShadow, error) {
	sym, err := symbol.Parse(strings.TrimSpace(raw))
	if err != nil || !ashare.IsAStock(sym.Tongdaxin()) {
		return nil, fmt.Errorf("%w: symbol %q", ErrBadRequest, raw)
	}
	repo, err := uc.shadowRepo()
	if err != nil {
		return nil, err
	}
	hash, err := factor.WeightHash(factor.DailyComposite)
	if err != nil {
		return nil, err
	}
	table, err := factor.LoadWeights(factor.DailyComposite)
	if err != nil {
		return nil, err
	}
	out := &StockFactorShadow{Symbol: sym.Tongdaxin(), Headline: table.Headline, Status: "none", Buckets: factor.ShadowBuckets, Contrib: []ShadowContribution{}, Text: "还没有影子评分。"}
	runs, err := repo.FactorShadowRuns(ctx, ShadowChampion, factor.DailyComposite, hash, 1)
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 || uc.now().Sub(runs[0].Day) > shadowStaleAfter {
		return out, nil
	}
	run := runs[0]
	out.Day = run.Day.Format("2006-01-02")
	row, err := repo.FactorShadowOf(ctx, run.ID, out.Symbol)
	if err != nil {
		return nil, err
	}
	if row == nil {
		out.Status = "unscored"
		out.Text = "不在评分范围内（上市不满 60 个交易日、近 20 日日均成交额低于 5000 万元、股价低于 2 元、当日停牌，或北交所股票）。"
		return out, nil
	}
	out.Status, out.Score, out.Pct, out.Bucket = "ok", &row.Score, &row.Pct, row.Bucket
	out.Lowest = row.Bucket == 1
	out.Text = fmt.Sprintf("十档里排第 %d 档（1 最低）。仅供参考，不影响选股和下单。", row.Bucket)
	if out.Lowest {
		out.Text = "处于最低一档，历史上偏弱，仅供参考。不影响选股和下单。"
	}
	for _, d := range factor.Defs() { // 固定顺序，不随 map 变
		if v, ok := row.Contrib[d.Key]; ok {
			out.Contrib = append(out.Contrib, ShadowContribution{Key: d.Key, Label: d.Label, Value: v})
		}
	}
	return out, nil
}
