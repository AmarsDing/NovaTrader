package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/pgext"
)

// HopDecayWeights defines 1-3 hop attenuation factors per Master Upgrade spec.
var HopDecayWeights = [4]float64{0, 1.0, 0.65, 0.35}

// ── Bi-Temporal Causal Graph Domain Models ───────────────────────────────────

type CausalNode struct {
	ID        int          `json:"id"`
	NodeKey   string       `json:"node_key"`
	NodeType  string       `json:"node_type"`
	Name      string       `json:"name"`
	Aliases   []string     `json:"aliases,omitempty"`
	Embedding pgext.Vector `json:"-"`
	ValidFrom time.Time    `json:"valid_from"`
	ValidTo   *time.Time   `json:"valid_to,omitempty"`
}

type CausalEdge struct {
	ID           int        `json:"id"`
	SrcNodeID    int        `json:"src_node_id"`
	DstNodeID    int        `json:"dst_node_id"`
	SrcKey       string     `json:"src_key,omitempty"`
	DstKey       string     `json:"dst_key,omitempty"`
	SrcName      string     `json:"src_name,omitempty"`
	DstName      string     `json:"dst_name,omitempty"`
	RelationType string     `json:"relation_type"`
	Polarity     int8       `json:"polarity"` // +1 / -1
	Weight       float64    `json:"weight"`   // [0, 1]
	LagDays      *int       `json:"lag_days,omitempty"`
	Source       string     `json:"source"` // seed / llm / human
	Confidence   *float64   `json:"confidence,omitempty"`
	ValidFrom    time.Time  `json:"valid_from"`
	ValidTo      *time.Time `json:"valid_to,omitempty"`
	RecordedAt   time.Time  `json:"recorded_at"`
}

type CausalPathStep struct {
	EdgeID       int     `json:"edge_id"`
	SrcNodeID    int     `json:"src_node_id"`
	SrcKey       string  `json:"src_key"`
	SrcName      string  `json:"src_name"`
	DstNodeID    int     `json:"dst_node_id"`
	DstKey       string  `json:"dst_key"`
	DstName      string  `json:"dst_name"`
	RelationType string  `json:"relation_type"`
	Polarity     int8    `json:"polarity"`
	Weight       float64 `json:"weight"`
	LagDays      *int    `json:"lag_days,omitempty"`
}

type PropagationHit struct {
	CreatedAt       time.Time        `json:"-"`
	ID              int              `json:"id,omitempty"`
	ProfileID       int              `json:"profile_id,omitempty"`
	TargetNodeID    int              `json:"target_node_id"`
	TargetKey       string           `json:"target_key"`
	TargetName      string           `json:"target_name"`
	TargetType      string           `json:"target_type"`
	HopCount        int              `json:"hop_count"` // 1..3
	Direction       int8             `json:"direction"` // +1 / -1
	PropagatedScore float64          `json:"propagated_score"`
	CausalPath      []CausalPathStep `json:"causal_path"`
	HistCarT1       *float64         `json:"hist_car_t1"`
	HistCarT5       *float64         `json:"hist_car_t5"`
	HistCarT20      *float64         `json:"hist_car_t20"`
	HistWinRate     *float64         `json:"hist_win_rate"`
	HistSampleN     int              `json:"hist_sample_n"`
	Insufficient    bool             `json:"insufficient_sample"`
}

func visiblePropagationHits(hits []PropagationHit, cutoff time.Time) []PropagationHit {
	visible := make([]PropagationHit, 0, len(hits))
	for _, hit := range hits {
		if !hit.CreatedAt.After(cutoff) {
			visible = append(visible, hit)
		}
	}
	return visible
}

type EdgeOverrideInput struct {
	Weight     *float64   `json:"weight,omitempty"`
	Polarity   *int8      `json:"polarity,omitempty"`
	Confidence *float64   `json:"confidence,omitempty"`
	LagDays    *int       `json:"lag_days,omitempty"`
	Disable    bool       `json:"disable,omitempty"`
	ValidTo    *time.Time `json:"valid_to,omitempty"`
	Actor      string     `json:"actor,omitempty"`
	ReasonCode string     `json:"reason_code,omitempty"`
}

type CausalGraphQuery struct {
	AsOf      time.Time
	RootKey   string
	NodeType  string
	Search    string
	MaxHops   int
	Magnitude float64
	Polarity  int8
	Limit     int
}

type CausalGraphResponse struct {
	AsOf         time.Time        `json:"as_of"`
	RootKey      string           `json:"root_key,omitempty"`
	Nodes        []CausalNode     `json:"nodes"`
	Edges        []CausalEdge     `json:"edges"`
	Propagations []PropagationHit `json:"propagations,omitempty"`
}

type SeedGraphResult struct {
	NodesUpserted int `json:"nodes_upserted"`
	EdgesUpserted int `json:"edges_upserted"`
}

// ── Bi-Temporal PIT Filter & 1-3 Hop Propagation Engine ──────────────────────

// IsNodeValidPIT checks strict Point-in-Time validity:
// valid_from <= as_of AND (valid_to IS NULL OR valid_to > as_of).
func IsNodeValidPIT(n CausalNode, asOf time.Time) bool {
	if n.ValidFrom.After(asOf) {
		return false
	}
	if n.ValidTo != nil && !n.ValidTo.After(asOf) {
		return false
	}
	return true
}

// IsEdgeValidPIT checks strict Bi-Temporal Point-in-Time validity:
// valid_from <= as_of AND (valid_to IS NULL OR valid_to > as_of) AND recorded_at <= as_of.
func IsEdgeValidPIT(e CausalEdge, asOf time.Time) bool {
	if e.ValidFrom.After(asOf) {
		return false
	}
	if e.ValidTo != nil && !e.ValidTo.After(asOf) {
		return false
	}
	if e.RecordedAt.After(asOf) {
		return false
	}
	return true
}

type traversalState struct {
	nodeID      int
	hop         int
	prodWeight  float64
	netPolarity int8
	visited     map[int]bool
	path        []CausalPathStep
}

// TraverseBiTemporalGraph executes deterministic 1-3 hop propagation over bi-temporal nodes/edges
// with strict PIT filtering, cycle prevention, and hop_decay = {1.0, 0.65, 0.35}.
func TraverseBiTemporalGraph(
	nodes []CausalNode,
	edges []CausalEdge,
	rootIDs []int,
	baseMagnitude float64,
	initialPolarity int8,
	maxHops int,
	asOf time.Time,
) []PropagationHit {
	if maxHops <= 0 {
		maxHops = 3
	}
	if maxHops > 3 {
		maxHops = 3
	}
	if initialPolarity == 0 {
		initialPolarity = 1
	}
	baseMagnitude = math.Abs(baseMagnitude)
	if baseMagnitude == 0 {
		baseMagnitude = 1.0
	}

	validNodes := make(map[int]CausalNode, len(nodes))
	for _, n := range nodes {
		if IsNodeValidPIT(n, asOf) {
			validNodes[n.ID] = n
		}
	}

	adj := make(map[int][]CausalEdge)
	for _, e := range edges {
		if !IsEdgeValidPIT(e, asOf) {
			continue
		}
		if _, ok := validNodes[e.SrcNodeID]; !ok {
			continue
		}
		if _, ok := validNodes[e.DstNodeID]; !ok {
			continue
		}
		adj[e.SrcNodeID] = append(adj[e.SrcNodeID], e)
	}
	// Deterministic edge iteration order.
	for src := range adj {
		sort.Slice(adj[src], func(i, j int) bool {
			if adj[src][i].Weight != adj[src][j].Weight {
				return adj[src][i].Weight > adj[src][j].Weight
			}
			return adj[src][i].DstNodeID < adj[src][j].DstNodeID
		})
	}

	frontier := make([]traversalState, 0, len(rootIDs))
	rootSet := make(map[int]bool, len(rootIDs))
	for _, rid := range rootIDs {
		if _, ok := validNodes[rid]; !ok || rootSet[rid] {
			continue
		}
		rootSet[rid] = true
		frontier = append(frontier, traversalState{
			nodeID:      rid,
			hop:         0,
			prodWeight:  1.0,
			netPolarity: initialPolarity,
			visited:     map[int]bool{rid: true},
		})
	}

	type hitKey struct {
		targetID int
		hop      int
	}
	bestHits := make(map[hitKey]PropagationHit)

	for hop := 1; hop <= maxHops && len(frontier) > 0; hop++ {
		nextFrontier := make([]traversalState, 0)
		decay := HopDecayWeights[hop]

		for _, st := range frontier {
			srcNode := validNodes[st.nodeID]
			for _, edge := range adj[st.nodeID] {
				// Cycle prevention: never revisit any node already on this path.
				if st.visited[edge.DstNodeID] {
					continue
				}
				dstNode := validNodes[edge.DstNodeID]
				edgePol := edge.Polarity
				if edgePol == 0 {
					edgePol = 1
				}
				netPol := st.netPolarity * edgePol
				prodW := st.prodWeight * clamp(edge.Weight, 0, 1)
				score := round4(baseMagnitude * prodW * decay)
				if score < 1e-4 {
					continue
				}

				step := CausalPathStep{
					EdgeID:       edge.ID,
					SrcNodeID:    srcNode.ID,
					SrcKey:       srcNode.NodeKey,
					SrcName:      srcNode.Name,
					DstNodeID:    dstNode.ID,
					DstKey:       dstNode.NodeKey,
					DstName:      dstNode.Name,
					RelationType: edge.RelationType,
					Polarity:     edgePol,
					Weight:       edge.Weight,
					LagDays:      edge.LagDays,
				}
				pathCopy := make([]CausalPathStep, len(st.path)+1)
				copy(pathCopy, st.path)
				pathCopy[len(st.path)] = step

				hk := hitKey{targetID: dstNode.ID, hop: hop}
				cand := PropagationHit{
					TargetNodeID:    dstNode.ID,
					TargetKey:       dstNode.NodeKey,
					TargetName:      dstNode.Name,
					TargetType:      dstNode.NodeType,
					HopCount:        hop,
					Direction:       netPol,
					PropagatedScore: score,
					CausalPath:      pathCopy,
					Insufficient:    true,
				}
				if prev, exists := bestHits[hk]; !exists || cand.PropagatedScore > prev.PropagatedScore {
					bestHits[hk] = cand
				}

				if hop < maxHops {
					visCopy := make(map[int]bool, len(st.visited)+1)
					for k, v := range st.visited {
						visCopy[k] = v
					}
					visCopy[dstNode.ID] = true
					nextFrontier = append(nextFrontier, traversalState{
						nodeID:      dstNode.ID,
						hop:         hop,
						prodWeight:  prodW,
						netPolarity: netPol,
						visited:     visCopy,
						path:        pathCopy,
					})
				}
			}
		}
		frontier = nextFrontier
	}

	out := make([]PropagationHit, 0, len(bestHits))
	for _, h := range bestHits {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PropagatedScore != out[j].PropagatedScore {
			return out[i].PropagatedScore > out[j].PropagatedScore
		}
		if out[i].HopCount != out[j].HopCount {
			return out[i].HopCount < out[j].HopCount
		}
		return out[i].TargetNodeID < out[j].TargetNodeID
	})
	return out
}

// ── Historical Event Study Aggregator (T+1 / T+5 / T+20 CAR) ────────────────

const MinEventStudySamples = 3

type EventStudySample struct {
	ProfileID       int
	EventAt         time.Time // 事件可得时刻；缺失的样本不参与统计
	CarT1           *float64
	CarT5           *float64
	CarT20          *float64
	BenchmarkRetT1  *float64 // 可选基准收益，用于市场模型超额收益调整 AR = R - (alpha + beta * R_m)
	BenchmarkRetT5  *float64
	BenchmarkRetT20 *float64
	Alpha           *float64 // 可选市场模型截距（默认 0）
	Beta            *float64 // 可选市场模型贝塔（默认 1.0）
	Direction       int8     // expected direction (+1 / -1); 0 treats >0 as win
}

// ComputeMarketAdjustedCAR 计算市场模型调整后超额收益 AR = R - (alpha + beta * R_m)。
// alpha 缺省 0.0，beta 缺省 1.0（即标准市场调整模型 AR = R - R_m）。
func ComputeMarketAdjustedCAR(rawRet, benchRet float64, alpha, beta *float64) float64 {
	a := 0.0
	if alpha != nil && !math.IsNaN(*alpha) && !math.IsInf(*alpha, 0) {
		a = *alpha
	}
	b := 1.0
	if beta != nil && !math.IsNaN(*beta) && !math.IsInf(*beta, 0) {
		b = *beta
	}
	return rawRet - (a + b*benchRet)
}

type HorizonCARStats struct {
	SampleN            int      `json:"sample_n"`
	InsufficientSample bool     `json:"insufficient_sample"`
	Median             *float64 `json:"median"`
	P25                *float64 `json:"p25"`
	P75                *float64 `json:"p75"`
	WinRate            *float64 `json:"win_rate"`
	Mean               *float64 `json:"mean,omitempty"`
	Std                *float64 `json:"std,omitempty"`
	Min                *float64 `json:"min,omitempty"`
	Max                *float64 `json:"max,omitempty"`
	TStat              *float64 `json:"t_stat,omitempty"`
	PValue             *float64 `json:"p_value,omitempty"`
	CI95Low            *float64 `json:"ci95_low,omitempty"`
	CI95High           *float64 `json:"ci95_high,omitempty"`
	Significant        bool     `json:"significant"`
}

type EventStudyStats struct {
	SampleN            int             `json:"sample_n"`
	InsufficientSample bool            `json:"insufficient_sample"`
	Note               string          `json:"note,omitempty"`
	T1                 HorizonCARStats `json:"t1"`
	T5                 HorizonCARStats `json:"t5"`
	T20                HorizonCARStats `json:"t20"`
}

// AggregateEventStudy computes median, p25, p75, win-rate, and market-adjusted abnormal return
// parametric statistics (Mean, Std, Min, Max, TStat, two-sided Student-t PValue, 95% CI, Significant)
// for T+1/T+5/T+20 CAR.
// Strict "没取到 != 0" discipline: whenever sample_n < MinEventStudySamples (and strictly < 2),
// InsufficientSample is true and all statistical metrics remain nil (NEVER fabricated as 0).
func AggregateEventStudy(samples []EventStudySample) EventStudyStats {
	t1 := computeHorizonStats(samples,
		func(s EventStudySample) *float64 { return s.CarT1 },
		func(s EventStudySample) *float64 { return s.BenchmarkRetT1 },
	)
	t5 := computeHorizonStats(samples,
		func(s EventStudySample) *float64 { return s.CarT5 },
		func(s EventStudySample) *float64 { return s.BenchmarkRetT5 },
	)
	t20 := computeHorizonStats(samples,
		func(s EventStudySample) *float64 { return s.CarT20 },
		func(s EventStudySample) *float64 { return s.BenchmarkRetT20 },
	)

	maxN := max(t1.SampleN, max(t5.SampleN, t20.SampleN))
	insuff := maxN < MinEventStudySamples
	note := ""
	if insuff {
		note = fmt.Sprintf("历史相似样本不足（n=%d < %d），不输出统计值（遵循没取到≠0）", maxN, MinEventStudySamples)
	}
	return EventStudyStats{
		SampleN:            maxN,
		InsufficientSample: insuff,
		Note:               note,
		T1:                 t1,
		T5:                 t5,
		T20:                t20,
	}
}

func computeHorizonStats(
	samples []EventStudySample,
	pick func(EventStudySample) *float64,
	pickBench func(EventStudySample) *float64,
) HorizonCARStats {
	var vals []float64
	wins := 0
	for _, s := range samples {
		v := pick(s)
		if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
			continue
		}
		ar := *v
		if b := pickBench(s); b != nil && !math.IsNaN(*b) && !math.IsInf(*b, 0) {
			ar = ComputeMarketAdjustedCAR(ar, *b, s.Alpha, s.Beta)
		}
		vals = append(vals, ar)
		if s.Direction < 0 {
			if ar < 0 {
				wins++
			}
		} else {
			if ar > 0 {
				wins++
			}
		}
	}
	n := len(vals)
	if n < MinEventStudySamples || n < 2 {
		return HorizonCARStats{
			SampleN:            n,
			InsufficientSample: true,
		}
	}
	sort.Float64s(vals)
	med := round4(percentileSorted(vals, 0.50))
	p25 := round4(percentileSorted(vals, 0.25))
	p75 := round4(percentileSorted(vals, 0.75))
	wr := round4(float64(wins) / float64(n))

	sum := 0.0
	for _, x := range vals {
		sum += x
	}
	meanRaw := sum / float64(n)
	varSq := 0.0
	for _, x := range vals {
		d := x - meanRaw
		varSq += d * d
	}
	stdRaw := math.Sqrt(varSq / float64(n-1))

	mean := round4(meanRaw)
	std := round4(stdRaw)
	minVal := round4(vals[0])
	maxVal := round4(vals[n-1])

	var tStatPtr, pValPtr, ciLowPtr, ciHighPtr *float64
	significant := false
	se := stdRaw / math.Sqrt(float64(n))
	if se > 1e-12 {
		tRaw := meanRaw / se
		tRounded := round4(tRaw)
		tStatPtr = &tRounded

		pRaw := studentTTwoSidedPValue(tRaw, n-1)
		if !math.IsNaN(pRaw) && !math.IsInf(pRaw, 0) {
			pRounded := round4(pRaw)
			pValPtr = &pRounded
			significant = pRaw < 0.05
		}

		tCrit := studentTCrit95(n - 1)
		lo := round4(meanRaw - tCrit*se)
		hi := round4(meanRaw + tCrit*se)
		ciLowPtr = &lo
		ciHighPtr = &hi
	} else if math.Abs(meanRaw) <= 1e-12 {
		z := 0.0
		one := 1.0
		tStatPtr = &z
		pValPtr = &one
		ciLowPtr = &z
		ciHighPtr = &z
	}

	return HorizonCARStats{
		SampleN:            n,
		InsufficientSample: false,
		Median:             &med,
		P25:                &p25,
		P75:                &p75,
		WinRate:            &wr,
		Mean:               &mean,
		Std:                &std,
		Min:                &minVal,
		Max:                &maxVal,
		TStat:              tStatPtr,
		PValue:             pValPtr,
		CI95Low:            ciLowPtr,
		CI95High:           ciHighPtr,
		Significant:        significant,
	}
}

// studentTTwoSidedPValue computes exact two-sided Student-t p-value via regularized incomplete beta:
// P(|T| >= |t|) = I_{df / (df + t^2)}(df/2, 1/2).
func studentTTwoSidedPValue(tStat float64, df int) float64 {
	if df <= 0 || math.IsNaN(tStat) || math.IsInf(tStat, 0) {
		return math.NaN()
	}
	if tStat == 0 {
		return 1.0
	}
	x := float64(df) / (float64(df) + tStat*tStat)
	p := regIncompleteBeta(x, 0.5*float64(df), 0.5)
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}

// studentTCrit95 finds two-sided 95% critical value t_{0.975, df} via bisection on studentTTwoSidedPValue.
func studentTCrit95(df int) float64 {
	if df <= 0 {
		return 1.959964
	}
	lo, hi := 0.0, 15.0
	if df == 1 {
		hi = 20.0
	}
	for range 60 {
		mid := 0.5 * (lo + hi)
		if studentTTwoSidedPValue(mid, df) > 0.05 {
			lo = mid
		} else {
			hi = mid
		}
	}
	return 0.5 * (lo + hi)
}

func regIncompleteBeta(x, a, b float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	bt := math.Exp(lab - la - lb + a*math.Log(x) + b*math.Log(1-x))
	if x < (a+1)/(a+b+2) {
		return bt * betacf(a, b, x) / a
	}
	return 1.0 - bt*betacf(b, a, 1-x)/b
}

func betacf(a, b, x float64) float64 {
	const (
		maxIter = 200
		eps     = 3e-12
		fpMin   = 1e-30
	)
	qab := a + b
	qap := a + 1.0
	qam := a - 1.0
	c := 1.0
	d := 1.0 - qab*x/qap
	if math.Abs(d) < fpMin {
		d = fpMin
	}
	d = 1.0 / d
	h := d
	for m := 1; m <= maxIter; m++ {
		mf := float64(m)
		m2 := 2.0 * mf
		aa := mf * (b - mf) * x / ((qam + m2) * (a + m2))
		d = 1.0 + aa*d
		if math.Abs(d) < fpMin {
			d = fpMin
		}
		c = 1.0 + aa/c
		if math.Abs(c) < fpMin {
			c = fpMin
		}
		d = 1.0 / d
		h *= d * c
		aa = -(a + mf) * (qab + mf) * x / ((a + m2) * (qap + m2))
		d = 1.0 + aa*d
		if math.Abs(d) < fpMin {
			d = fpMin
		}
		c = 1.0 + aa/c
		if math.Abs(c) < fpMin {
			c = fpMin
		}
		d = 1.0 / d
		del := d * c
		h *= del
		if math.Abs(del-1.0) < eps {
			break
		}
	}
	return h
}

func percentileSorted(sorted []float64, q float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return sorted[0]
	}
	pos := q * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo] + frac*(sorted[hi]-sorted[lo])
}

// ── Holding Shock Analysis Models ────────────────────────────────────────────

type HoldingPosition struct {
	Book         string   `json:"book"`
	Symbol       string   `json:"symbol"`
	Name         string   `json:"name,omitempty"`
	Quantity     int      `json:"quantity"`
	Available    int      `json:"available"`
	AvgCost      *float64 `json:"avg_cost"`
	CurrentPrice *float64 `json:"current_price"`
	Sectors      []string `json:"sectors,omitempty"` // sector names/codes this stock belongs to
}

type HoldingShockDriver struct {
	ProfileID       int     `json:"profile_id"`
	ClusterID       int     `json:"cluster_id"`
	EventTitle      string  `json:"event_title"`
	TaxonomyCode    string  `json:"taxonomy_code"`
	ActOrThreat     string  `json:"act_or_threat"`
	CredibilityTier string  `json:"credibility_tier"`
	AutoBuyAllowed  bool    `json:"auto_buy_allowed"`
	MatchType       string  `json:"match_type"` // direct_link / causal_hop_1 / causal_hop_2 / causal_hop_3
	HopCount        int     `json:"hop_count"`
	Direction       int8    `json:"direction"`
	DecayedShock    float64 `json:"decayed_shock"` // signed shock contribution
	TargetNodeName  string  `json:"target_node_name,omitempty"`
	LeakageWarning  bool    `json:"leakage_warning"`
	CountedWeight   float64 `json:"counted_weight"`         // 计入净冲击的比例：1 全额，0 为转载
	DuplicateOf     *int    `json:"duplicate_of,omitempty"` // 与哪条画像是同一件事
}

type HoldingShockItem struct {
	Symbol        string               `json:"symbol"`
	Name          string               `json:"name,omitempty"`
	Book          string               `json:"book"`
	Quantity      int                  `json:"quantity"`
	MarketValue   *float64             `json:"market_value"` // nil when CurrentPrice is missing ("没取到 != 0")
	NetShockScore *float64             `json:"net_shock_score"`
	ShockLabel    string               `json:"shock_label"` // bullish / bearish / neutral / unexposed
	RiskFlags     []string             `json:"risk_flags,omitempty"`
	Drivers       []HoldingShockDriver `json:"drivers"`
	Impact        *HoldingImpact       `json:"impact,omitempty"` // 收益率口径的合并结论与建议动作
}

type HoldingShockReport struct {
	AsOf                time.Time          `json:"as_of"`
	Book                string             `json:"book"`
	HoldingCount        int                `json:"holding_count"`
	ExposedHoldingCount int                `json:"exposed_holding_count"`
	PortfolioNetShock   *float64           `json:"portfolio_net_shock"`
	Items               []HoldingShockItem `json:"items"`
}

// ── CausalGraphStore & HoldingShockStore Ports ───────────────────────────────

type CausalGraphStore interface {
	UpsertSeedCausalGraph(ctx context.Context, nodes []SeedNode, edges []SeedEdge) (SeedGraphResult, error)
	ListCausalNodesPIT(ctx context.Context, asOf time.Time, nodeType, search string, limit int) ([]CausalNode, error)
	ListCausalEdgesPIT(ctx context.Context, asOf time.Time, nodeIDs []int) ([]CausalEdge, error)
	FindNodesByKeysPIT(ctx context.Context, keys []string, asOf time.Time) ([]CausalNode, error)
	TraverseCausalGraphPIT(ctx context.Context, rootIDs []int, baseMagnitude float64, initialPolarity int8, maxHops int, asOf time.Time) ([]CausalNode, []CausalEdge, []PropagationHit, error)
	OverrideCausalEdge(ctx context.Context, edgeID int, in EdgeOverrideInput, now time.Time) (*CausalEdge, error)
	SavePropagationHits(ctx context.Context, profileID int, hits []PropagationHit) error
	ListPropagationHits(ctx context.Context, profileID int) ([]PropagationHit, error)
}

type HoldingShockStore interface {
	ListOpenPositions(ctx context.Context, book string) ([]HoldingPosition, error)
	ListDirectClusterLinks(ctx context.Context, clusterIDs []int) (map[int][]string, error) // cluster_id -> stock symbols
}

func (u *Usecase) causalGraphStore() (CausalGraphStore, error) {
	s, ok := u.repo.(CausalGraphStore)
	if !ok {
		return nil, fmt.Errorf("%w: 当前存储不支持双时态因果图谱", ErrInvalid)
	}
	return s, nil
}

// EnsureSeedCausalGraph idempotently upserts the curated macro/geo/commodity + SW2/theme/style seed graph.
func (u *Usecase) EnsureSeedCausalGraph(ctx context.Context) (SeedGraphResult, error) {
	store, err := u.causalGraphStore()
	if err != nil {
		return SeedGraphResult{}, err
	}
	return store.UpsertSeedCausalGraph(ctx, SeedCausalNodes(), SeedCausalEdges())
}

// QueryCausalGraph queries the bi-temporal causal graph as of asOf.
// If RootKey is provided, returns the 1-3 hop propagation subgraph from that root node.
func (u *Usecase) QueryCausalGraph(ctx context.Context, q CausalGraphQuery) (*CausalGraphResponse, error) {
	store, err := u.causalGraphStore()
	if err != nil {
		return nil, err
	}
	if q.AsOf.IsZero() {
		q.AsOf = u.Now()
	}
	if q.MaxHops <= 0 {
		q.MaxHops = 3
	}
	if q.MaxHops > 3 {
		q.MaxHops = 3
	}
	if q.Limit <= 0 {
		q.Limit = 200
	}
	q.Limit = min(q.Limit, 500)

	if rootKey := strings.TrimSpace(q.RootKey); rootKey != "" {
		roots, err := store.FindNodesByKeysPIT(ctx, []string{rootKey}, q.AsOf)
		if err != nil {
			return nil, err
		}
		if len(roots) == 0 {
			return nil, fmt.Errorf("%w: 未找到有效节点 %q (as_of=%s)", ErrNotFound, rootKey, q.AsOf.Format(time.RFC3339))
		}
		mag := q.Magnitude
		if mag <= 0 {
			mag = 1.0
		}
		pol := q.Polarity
		if pol == 0 {
			pol = 1
		}
		nodes, edges, hits, err := store.TraverseCausalGraphPIT(ctx, []int{roots[0].ID}, mag, pol, q.MaxHops, q.AsOf)
		if err != nil {
			return nil, err
		}
		return &CausalGraphResponse{
			AsOf:         q.AsOf,
			RootKey:      rootKey,
			Nodes:        nodes,
			Edges:        edges,
			Propagations: hits,
		}, nil
	}

	nodes, err := store.ListCausalNodesPIT(ctx, q.AsOf, strings.TrimSpace(q.NodeType), strings.TrimSpace(q.Search), q.Limit)
	if err != nil {
		return nil, err
	}
	nodeIDs := make([]int, len(nodes))
	for i, n := range nodes {
		nodeIDs[i] = n.ID
	}
	edges, err := store.ListCausalEdgesPIT(ctx, q.AsOf, nodeIDs)
	if err != nil {
		return nil, err
	}
	return &CausalGraphResponse{
		AsOf:  q.AsOf,
		Nodes: nodes,
		Edges: edges,
	}, nil
}

// OverrideCausalEdge applies human calibration/override to a causal graph edge.
func (u *Usecase) OverrideCausalEdge(ctx context.Context, edgeID int, in EdgeOverrideInput) (*CausalEdge, error) {
	store, err := u.causalGraphStore()
	if err != nil {
		return nil, err
	}
	if edgeID <= 0 {
		return nil, fmt.Errorf("%w: edge id 必须为正整数", ErrInvalid)
	}
	if in.Weight != nil && (math.IsNaN(*in.Weight) || math.IsInf(*in.Weight, 0) || *in.Weight < 0 || *in.Weight > 1) {
		return nil, fmt.Errorf("%w: weight 必须在 [0, 1] 范围内", ErrInvalid)
	}
	if in.Polarity != nil && *in.Polarity != 1 && *in.Polarity != -1 {
		return nil, fmt.Errorf("%w: polarity 必须为 +1 或 -1", ErrInvalid)
	}
	if in.Confidence != nil && (math.IsNaN(*in.Confidence) || math.IsInf(*in.Confidence, 0) || *in.Confidence < 0 || *in.Confidence > 1) {
		return nil, fmt.Errorf("%w: confidence 必须在 [0, 1] 范围内", ErrInvalid)
	}
	if in.LagDays != nil && *in.LagDays < 0 {
		return nil, fmt.Errorf("%w: lag_days 不能为负数", ErrInvalid)
	}
	return store.OverrideCausalEdge(ctx, edgeID, in, u.Now())
}

// SimilarEventQuery 查历史同类事件的真实收益样本。AsOf 是硬上限：事件与它的收益窗口都必须在 AsOf 之前结束。
type SimilarEventQuery struct {
	TaxonomyCode     string
	ExcludeProfileID int
	AsOf             time.Time
}

// minSignificantSamples 以下只给分位数，不宣称显著：同日事件彼此相关，小样本的 t 检验误报率远高于 5%。
const minSignificantSamples = 30

// QueryEventStudy 汇总历史同类事件的超额收益。样本来自 market_data 的真实日线，且全部发生在 AsOf 之前。
// 旧实现把 event_propagation_hit.hist_car_* 当样本，而那一列又是由它自己的中位数写回的，从来没有接触过行情。
func (u *Usecase) QueryEventStudy(_ context.Context, q SimilarEventQuery) (EventStudyStats, error) {
	if q.AsOf.IsZero() {
		q.AsOf = u.Now()
	}
	var kept []EventStudySample
	category := ""
	if tax, ok := LookupTaxonomy(q.TaxonomyCode); ok {
		category = tax.Category
	}
	snap, pending := u.impactFor(category, q.AsOf)
	if snap != nil {
		for _, s := range snap.samples {
			if snap.taxOf[s.ProfileID] != q.TaxonomyCode || s.EventAt.IsZero() || !s.EventAt.Before(q.AsOf) || q.ExcludeProfileID > 0 && s.ProfileID == q.ExcludeProfileID {
				continue
			}
			kept = append(kept, s)
		}
	}
	out := AggregateEventStudy(kept)
	if pending {
		out.Note = "历史样本正在后台计算，稍后刷新"
	}
	for _, h := range []*HorizonCARStats{&out.T1, &out.T5, &out.T20} {
		if h.SampleN < minSignificantSamples {
			h.Significant = false
		}
	}
	return out, nil
}

func (u *Usecase) propagateForProfile(
	ctx context.Context,
	cgStore CausalGraphStore,
	prof *EventImpactProfile,
	seedKeys []string,
	title, content string,
	sentiment float64,
	baseMagnitude float64,
	asOf time.Time,
	replace bool, // 画像此前已有传导结果，这次即使为空也要覆盖掉
) ([]PropagationHit, error) {
	var roots []CausalNode
	if len(seedKeys) > 0 {
		var err error
		if roots, err = cgStore.FindNodesByKeysPIT(ctx, seedKeys, asOf); err != nil {
			return nil, err
		}
	}

	// Group matched root nodes by their semantic shock polarity (+1 / -1) and merge strongest hits.
	type hitKey struct {
		targetID int
		hop      int
	}
	merged := map[hitKey]PropagationHit{}
	byPolarity := map[int8][]int{}
	for _, r := range roots {
		pol := ResolveRootShockPolarity(r.NodeKey, title, content, sentiment)
		if pol == 0 {
			continue // 方向不明就不传导，不能默认 +1
		}
		byPolarity[pol] = append(byPolarity[pol], r.ID)
	}

	for pol, rootIDs := range byPolarity {
		_, _, partHits, terr := cgStore.TraverseCausalGraphPIT(ctx, rootIDs, baseMagnitude, pol, 3, asOf)
		if terr != nil {
			return nil, terr
		}
		for _, h := range partHits {
			hk := hitKey{targetID: h.TargetNodeID, hop: h.HopCount}
			if prev, exists := merged[hk]; !exists || h.PropagatedScore > prev.PropagatedScore {
				merged[hk] = h
			}
		}
	}

	hits := make([]PropagationHit, 0, len(merged))
	for _, h := range merged {
		hits = append(hits, h)
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].PropagatedScore != hits[j].PropagatedScore {
			return hits[i].PropagatedScore > hits[j].PropagatedScore
		}
		if hits[i].HopCount != hits[j].HopCount {
			return hits[i].HopCount < hits[j].HopCount
		}
		return hits[i].TargetNodeID < hits[j].TargetNodeID
	})

	// 节点（行业、商品）目前没有实测的历史超额收益，hist_car_* 一律留空并标样本不足。
	for i := range hits {
		hits[i].ProfileID = prof.ID
		hits[i].Insufficient = true
	}
	if len(hits) > 0 || replace {
		if err := cgStore.SavePropagationHits(ctx, prof.ID, hits); err != nil {
			return hits, err
		}
	}
	return hits, nil
}

// batchHitStore 一次取多条画像的传导结果；存储没实现时逐条查。
type batchHitStore interface {
	ListPropagationHitsFor(ctx context.Context, profileIDs []int) (map[int][]PropagationHit, error)
}

const (
	shockLongWindow  = 60 * 24 * time.Hour // 长周期事件最多往回看多久
	shockMaxProfiles = 3000
)

// ComputeHoldingShock evaluates current portfolio holdings' exposure to active decayed events
// and their 1-3 hop causal graph propagation hits.
func (u *Usecase) ComputeHoldingShock(ctx context.Context, book string, asOf time.Time, lookbackHours int) (*HoldingShockReport, error) {
	eiStore, err := u.eventImpactStore()
	if err != nil {
		return nil, err
	}
	hsStore, ok := u.repo.(HoldingShockStore)
	if !ok {
		return nil, fmt.Errorf("%w: 当前存储不支持持仓事件冲击透视", ErrInvalid)
	}
	if asOf.IsZero() {
		asOf = u.Now()
	}
	if lookbackHours <= 0 {
		lookbackHours = 72
	}
	book = strings.ToLower(strings.TrimSpace(book))
	if book == "" {
		book = "paper"
	}
	if book != "paper" && book != "live" && book != "all" {
		return nil, fmt.Errorf("%w: book 必须为 paper / live / all", ErrInvalid)
	}

	positions, err := hsStore.ListOpenPositions(ctx, book)
	if err != nil {
		return nil, err
	}
	// 起点跳过休市日；关税这类长周期事件的半衰期是 30 天，不能过了 72 小时就整条消失。
	window := ProfileWindow{
		Since:     lookbackStart(asOf, time.Duration(lookbackHours)*time.Hour),
		LongSince: lookbackStart(asOf, shockLongWindow),
		Until:     asOf,
		Limit:     shockMaxProfiles,
	}
	if window.LongSince.After(window.Since) {
		window.LongSince = window.Since
	}
	loaded, err := eiStore.ListRecentEventProfiles(ctx, window)
	if err != nil {
		return nil, err
	}
	profiles := loaded[:0:0]
	for _, p := range loaded {
		if window.Contains(p) {
			profiles = append(profiles, p)
		}
	}

	clusterIDs := make([]int, 0, len(profiles))
	for i := range profiles {
		EnrichProfileView(&profiles[i], asOf)
		clusterIDs = append(clusterIDs, profiles[i].ClusterID)
	}
	directLinks, err := hsStore.ListDirectClusterLinks(ctx, clusterIDs)
	if err != nil {
		return nil, err
	}

	cgStore, hasCG := u.repo.(CausalGraphStore)
	hitsByProfile := make(map[int][]PropagationHit, len(profiles))
	if batch, ok := u.repo.(batchHitStore); ok {
		ids := make([]int, 0, len(profiles))
		for _, p := range profiles {
			ids = append(ids, p.ID)
		}
		if hitsByProfile, err = batch.ListPropagationHitsFor(ctx, ids); err != nil {
			return nil, err
		}
	} else if hasCG {
		for _, p := range profiles {
			if hits, herr := cgStore.ListPropagationHits(ctx, p.ID); herr == nil {
				hitsByProfile[p.ID] = hits
			}
		}
	}

	for id, hits := range hitsByProfile {
		hitsByProfile[id] = visiblePropagationHits(hits, asOf)
	}
	eventTypes := map[int]string{}
	if h := u.historyStore(); h != nil {
		if m, terr := h.ClusterEventTypes(ctx, clusterIDs); terr == nil {
			eventTypes = m
		}
	}

	items := make([]HoldingShockItem, 0, len(positions))
	exposed := 0
	var weightedSum, weightDenom float64
	hasWeighted := false

	for _, pos := range positions {
		var mvPtr *float64
		if pos.CurrentPrice != nil {
			mv := round4(*pos.CurrentPrice * float64(pos.Quantity))
			mvPtr = &mv
		}

		sectorTerms := make([]string, 0, len(pos.Sectors))
		for _, s := range pos.Sectors {
			if t := strings.ToLower(strings.TrimSpace(s)); t != "" {
				sectorTerms = append(sectorTerms, t)
			}
		}

		var drivers []HoldingShockDriver
		var direct []*EventImpactProfile
		riskFlagsMap := map[string]bool{}

		for i := range profiles {
			prof := profiles[i]
			if prof.HalfLifeHours == nil {
				continue
			}
			leakWarn := prof.Leakage != nil && prof.Leakage.LeakageDetected

			// 1. Direct stock link match
			matchedDirect := false
			for _, sym := range directLinks[prof.ClusterID] {
				if strings.EqualFold(sym, pos.Symbol) {
					matchedDirect = true
					break
				}
			}
			if matchedDirect {
				// 直接关联但方向不明（股东大会决议、停牌公告）：不产生分数，更不能算利好。
				if prof.CurrentDecay == nil || math.Abs(prof.CurrentDecay.EffectiveImpact) < 0.5 {
					continue
				}
				eff := prof.CurrentDecay.EffectiveImpact
				direct = append(direct, &profiles[i])
				dir := int8(1)
				if eff < 0 {
					dir = -1
				}
				drivers = append(drivers, HoldingShockDriver{
					ProfileID:       prof.ID,
					ClusterID:       prof.ClusterID,
					EventTitle:      prof.Title,
					TaxonomyCode:    prof.TaxonomyCode,
					ActOrThreat:     prof.ActOrThreat,
					CredibilityTier: prof.CredibilityTier,
					AutoBuyAllowed:  prof.AutoBuyAllowed,
					MatchType:       "direct_link",
					HopCount:        0,
					Direction:       dir,
					DecayedShock:    round4(eff),
					LeakageWarning:  leakWarn,
				})
				if !prof.AutoBuyAllowed {
					riskFlagsMap["T4_UNVERIFIED_SOURCE"] = true
				}
				if leakWarn {
					riskFlagsMap["PRE_EVENT_LEAKAGE"] = true
				}
				continue
			}

			// 2. Causal graph 1-3 hop sector/theme match
			if len(sectorTerms) == 0 {
				continue
			}
			for _, hit := range hitsByProfile[prof.ID] {
				var aliases []string
				if sn, ok := SeedNodeByKey(hit.TargetKey); ok {
					aliases = sn.Aliases
				}
				if !sectorMatchesNode(sectorTerms, hit.TargetKey, hit.TargetName, aliases) {
					continue
				}
				// Scale propagated score by current decay & priced-in factor.
				unit := profileDecay(&prof, 1, asOf)
				decayRatio := unit.DecayFactor * unit.PricedInFactor
				shockMag := round4(hit.PropagatedScore * decayRatio)
				if shockMag < 0.25 {
					continue
				}
				signedShock := shockMag
				if hit.Direction < 0 {
					signedShock = -shockMag
				}
				drivers = append(drivers, HoldingShockDriver{
					ProfileID:       prof.ID,
					ClusterID:       prof.ClusterID,
					EventTitle:      prof.Title,
					TaxonomyCode:    prof.TaxonomyCode,
					ActOrThreat:     prof.ActOrThreat,
					CredibilityTier: prof.CredibilityTier,
					AutoBuyAllowed:  prof.AutoBuyAllowed,
					MatchType:       fmt.Sprintf("causal_hop_%d", hit.HopCount),
					HopCount:        hit.HopCount,
					Direction:       hit.Direction,
					DecayedShock:    round4(signedShock),
					TargetNodeName:  hit.TargetName,
					LeakageWarning:  leakWarn,
				})
				if !prof.AutoBuyAllowed {
					riskFlagsMap["T4_UNVERIFIED_SOURCE"] = true
				}
				if leakWarn {
					riskFlagsMap["PRE_EVENT_LEAKAGE"] = true
				}
				break // one strongest causal match per (holding, event)
			}
		}

		sort.Slice(drivers, func(i, j int) bool {
			return math.Abs(drivers[i].DecayedShock) > math.Abs(drivers[j].DecayedShock)
		})

		var netPtr *float64
		label := "unexposed"
		if len(drivers) > 0 {
			exposed++
			v := combineDrivers(drivers)
			netPtr = &v
			switch {
			case v >= 5:
				label = "bullish"
			case v <= -5:
				label = "bearish"
			default:
				label = "neutral"
			}
			w := 1.0
			if mvPtr != nil && *mvPtr > 0 {
				w = *mvPtr
			}
			weightedSum += v * w
			weightDenom += w
			hasWeighted = true
		}

		var held *HoldingImpact
		if len(direct) > 0 {
			held = u.assessHolding(ctx, pos.Symbol, direct, eventTypes, directLinks, drivers, asOf)
		}

		var flags []string
		for f := range riskFlagsMap {
			flags = append(flags, f)
		}
		sort.Strings(flags)

		items = append(items, HoldingShockItem{
			Symbol:        pos.Symbol,
			Name:          pos.Name,
			Book:          pos.Book,
			Quantity:      pos.Quantity,
			MarketValue:   mvPtr,
			NetShockScore: netPtr,
			ShockLabel:    label,
			RiskFlags:     flags,
			Drivers:       drivers,
			Impact:        held,
		})
	}

	sort.Slice(items, func(i, j int) bool {
		ai := math.Abs(derefFloat(items[i].NetShockScore))
		aj := math.Abs(derefFloat(items[j].NetShockScore))
		if ai != aj {
			return ai > aj
		}
		return items[i].Symbol < items[j].Symbol
	})

	var portNet *float64
	if hasWeighted && weightDenom > 0 {
		v := round4(weightedSum / weightDenom)
		portNet = &v
	}

	return &HoldingShockReport{
		AsOf:                asOf,
		Book:                book,
		HoldingCount:        len(items),
		ExposedHoldingCount: exposed,
		PortfolioNetShock:   portNet,
		Items:               items,
	}, nil
}

// sectorMatchesNode matches a holding's sector/concept labels against a causal graph node.
// Requires exact match against node key/name/aliases first, and guards substring fallback
// against negation prefixes ("非白酒" vs "白酒") and short ambiguous terms ("电力" vs "电力设备").
func sectorMatchesNode(sectorTerms []string, nodeKey, nodeName string, aliases []string) bool {
	nk := strings.ToLower(strings.TrimSpace(nodeKey))
	nn := normalizeSectorLabel(nodeName)

	normAliases := make([]string, 0, len(aliases))
	for _, a := range aliases {
		if na := normalizeSectorLabel(a); na != "" {
			normAliases = append(normAliases, na)
		}
	}

	// Pass 1: exact match against key, normalized name, or any alias.
	for _, term := range sectorTerms {
		ct := normalizeSectorLabel(term)
		if ct == "" {
			continue
		}
		if ct == nk || ct == nn {
			return true
		}
		for _, a := range normAliases {
			if ct == a {
				return true
			}
		}
	}

	// Pass 2: guarded substring match only for sufficiently specific terms (>= 3 runes)
	// with matching negation polarity (never match "白酒" <-> "非白酒" or "电力" <-> "电力设备").
	for _, term := range sectorTerms {
		ct := normalizeSectorLabel(term)
		if ct == "" {
			continue
		}
		if safeSectorSubstring(ct, nn) {
			return true
		}
		for _, a := range normAliases {
			if safeSectorSubstring(ct, a) {
				return true
			}
		}
	}
	return false
}

func normalizeSectorLabel(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimSuffix(s, "Ⅱ")
	s = strings.TrimSuffix(s, "ⅱ")
	return strings.TrimSpace(s)
}

func safeSectorSubstring(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	// Guard against Chinese negation prefix mismatch ("非白酒" vs "白酒", "非银" vs "银行").
	if strings.HasPrefix(a, "非") != strings.HasPrefix(b, "非") {
		return false
	}
	// Reject substring match when the shorter label is too short (< 3 runes) to avoid
	// false positives like "电力" matching "电力设备" or "电池" matching "锂电池设备".
	ra, rb := len([]rune(a)), len([]rune(b))
	if min(ra, rb) < 3 {
		return false
	}
	// Avoid matching distinct sub-industry categories sharing a 3-rune prefix (e.g. "房地产开发" vs "房地产服务").
	return strings.Contains(a, b) || strings.Contains(b, a)
}
