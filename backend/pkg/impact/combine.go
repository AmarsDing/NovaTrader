package impact

import (
	"math"
	"sort"
)

// Effect 是一条事件对一个标的的剩余影响。影响与标准误单位为 bp。
type Effect struct {
	ID       string
	Cluster  string // 同簇只取一条
	Type     string
	Subject  string
	Theta    float64 // 剩余影响（已乘方向、意外度与剩余比例）
	SE       float64
	NEff     float64
	Quality  float64 // 来源兑现概率
	Novelty  float64
	Exposure float64 // 标的对事件的暴露，直接关联为 1
	// ExposureSD 是暴露本身的不确定度。
	ExposureSD float64
}

func (e Effect) mean() float64 { return e.Quality * e.Novelty * e.Exposure * e.Theta }

func (e Effect) variance() float64 {
	k := e.Quality * e.Novelty * e.Exposure
	est := k * k * e.SE * e.SE
	full := e.Novelty * e.Exposure * e.Theta
	rumor := full * full * e.Quality * (1 - e.Quality) // 要么是真的全有，要么是假的全无
	x := e.Quality * e.Novelty * e.Theta * e.ExposureSD
	return est + rumor + x*x
}

// Overlap 给出两条事件讲同一份信息的程度，0..1。
type Overlap func(a, b Effect) float64

// DefaultOverlap：同一主体的同类事件高度重叠，同类不同主体次之，同主体不同类较低。
func DefaultOverlap(a, b Effect) float64 {
	switch {
	case a.Type == b.Type && a.Subject == b.Subject:
		return 0.7
	case a.Type == b.Type:
		return 0.5
	case a.Subject == b.Subject && a.Subject != "":
		return 0.2
	}
	return 0
}

// Part 是一条事件在合并结果里的贡献，供瀑布图使用。
type Part struct {
	ID       string  `json:"id"`
	MeanBP   float64 `json:"mean_bp"`   // 单独看的影响
	CountBP  float64 `json:"count_bp"`  // 计入合并的部分
	Weight   float64 `json:"weight"`    // CountBP / MeanBP
	MergedTo string  `json:"merged_to"` // 与哪条同簇，被并掉时非空
}

// Estimate 是合并后的影响，单位 bp。
type Estimate struct {
	MeanBP float64 `json:"mean_bp"`
	SEBP   float64 `json:"se_bp"`
	// Lo80、Hi80 是「平均影响」的 80% 区间；PredLo80、PredHi80 是单次实际走势的 80% 区间，
	// 含个股自身波动，宽得多。对账时用后者。
	Lo80         float64 `json:"lo80_bp"`
	Hi80         float64 `json:"hi80_bp"`
	PredLo80     float64 `json:"pred_lo80_bp"`
	PredHi80     float64 `json:"pred_hi80_bp"`
	ProbPositive float64 `json:"prob_positive"`
	ProbBeatCost float64 `json:"prob_beat_cost"`
	Score        float64 `json:"score"` // −100..100，只供排序和着色
	Parts        []Part  `json:"parts"`
}

// Combine 合并多条事件。noiseBP 是同一窗口的个股特质波动，costBP 是双边成本。
//
//   - 同簇只计来源最可信的一条；
//   - 同方向的相关事件按重叠程度打折：第 k 条只计「前面几条没说过」的部分 ∏(1−重叠)；
//   - 误差按重叠程度相关，不会因为条数多就误以为更确定。
func Combine(effects []Effect, noiseBP, costBP float64, overlap Overlap) Estimate {
	if overlap == nil {
		overlap = DefaultOverlap
	}
	var est Estimate
	rep := map[string]int{}
	merged := make([]string, len(effects))
	for i, e := range effects {
		if e.Cluster == "" {
			continue
		}
		j, seen := rep[e.Cluster]
		if !seen {
			rep[e.Cluster] = i
			continue
		}
		if e.Quality > effects[j].Quality || e.Quality == effects[j].Quality && math.Abs(e.mean()) > math.Abs(effects[j].mean()) {
			rep[e.Cluster] = i
		}
	}
	for i, e := range effects {
		if e.Cluster != "" && rep[e.Cluster] != i {
			merged[i] = effects[rep[e.Cluster]].ID
		}
	}
	order := make([]int, 0, len(effects))
	for i := range effects {
		if merged[i] == "" && finite(effects[i].mean()) {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool {
		return math.Abs(effects[order[a]].mean()) > math.Abs(effects[order[b]].mean())
	})
	weight := make([]float64, len(effects))
	variance, minEff := 0.0, math.Inf(1)
	for k, i := range order {
		e := effects[i]
		w := 1.0
		for _, j := range order[:k] {
			if e.mean()*effects[j].mean() > 0 {
				w *= 1 - clamp(overlap(e, effects[j]), 0, 1)
			}
		}
		weight[i] = w
		est.MeanBP += w * e.mean()
		variance += w * w * e.variance()
		for _, j := range order[:k] {
			variance += 2 * w * weight[j] * clamp(overlap(e, effects[j]), 0, 1) * math.Sqrt(e.variance()*effects[j].variance())
		}
		if e.NEff > 0 {
			minEff = math.Min(minEff, e.NEff)
		}
	}
	for i, e := range effects {
		est.Parts = append(est.Parts, Part{ID: e.ID, MeanBP: round1(e.mean()), CountBP: round1(weight[i] * e.mean()), Weight: weight[i], MergedTo: merged[i]})
	}
	est.SEBP = math.Sqrt(variance)
	df := 1e6
	if !math.IsInf(minEff, 1) {
		df = math.Max(3, minEff-1)
	}
	q := tQuantile(0.9, df)
	est.Lo80, est.Hi80 = est.MeanBP-q*est.SEBP, est.MeanBP+q*est.SEBP
	total := math.Sqrt(variance + noiseBP*noiseBP)
	est.PredLo80, est.PredHi80 = est.MeanBP-q*total, est.MeanBP+q*total
	if total > 0 {
		est.ProbPositive = tCDF(est.MeanBP/total, df)
		est.ProbBeatCost = tCDF((est.MeanBP-costBP)/total, df)
	} else {
		est.ProbPositive, est.ProbBeatCost = 0.5, 0
	}
	if noiseBP > 0 {
		est.Score = round1(100 * math.Tanh(est.MeanBP/(0.5*noiseBP)))
	}
	return est
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
