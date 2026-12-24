package biz

import (
	"context"
	"math"
	"testing"
	"time"

	"server/conf"
	"server/pkg/pgext"

	"github.com/go-kratos/kratos/v2/log"
)

func TestSeedCausalGraphIntegrity(t *testing.T) {
	nodes := SeedCausalNodes()
	edges := SeedCausalEdges()

	topCount := 0
	midCount := 0
	keySet := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if n.NodeKey == "" || n.Name == "" || n.NodeType == "" {
			t.Fatalf("invalid seed node: %+v", n)
		}
		if keySet[n.NodeKey] {
			t.Fatalf("duplicate seed node key: %s", n.NodeKey)
		}
		keySet[n.NodeKey] = true
		if n.ValidFrom.IsZero() {
			t.Fatalf("seed node %s missing valid_from", n.NodeKey)
		}
		switch n.NodeType {
		case "macro", "geo", "chokepoint", "policy", "commodity":
			topCount++
		case "sector", "style", "theme":
			midCount++
		}
	}
	if topCount < 35 || topCount > 50 {
		t.Fatalf("expected ~40 top macro/geo/commodity nodes, got %d", topCount)
	}
	if midCount < 130 || midCount > 160 {
		t.Fatalf("expected ~140 Shenwan L2/style/theme nodes, got %d", midCount)
	}

	if len(edges) < 180 {
		t.Fatalf("expected rich curated seed edges (>=180), got %d", len(edges))
	}
	for _, e := range edges {
		if !keySet[e.SrcKey] {
			t.Errorf("dangling edge src %q -> %q", e.SrcKey, e.DstKey)
		}
		if !keySet[e.DstKey] {
			t.Errorf("dangling edge dst %q -> %q", e.SrcKey, e.DstKey)
		}
		if e.SrcKey == e.DstKey {
			t.Errorf("self-loop edge %q", e.SrcKey)
		}
		if e.Polarity != 1 && e.Polarity != -1 {
			t.Errorf("edge %s->%s invalid polarity %d", e.SrcKey, e.DstKey, e.Polarity)
		}
		if e.Weight <= 0 || e.Weight > 1 {
			t.Errorf("edge %s->%s invalid weight %v", e.SrcKey, e.DstKey, e.Weight)
		}
		if e.ValidFrom.IsZero() || e.RecordedAt.IsZero() {
			t.Errorf("edge %s->%s missing bi-temporal timestamps", e.SrcKey, e.DstKey)
		}
	}
}

func TestBiTemporalPITTraversalAndCyclePrevention(t *testing.T) {
	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tFutureRec := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	nodes := []CausalNode{
		{ID: 1, NodeKey: "geo:hormuz", NodeType: "chokepoint", Name: "霍尔木兹", ValidFrom: t0},
		{ID: 2, NodeKey: "cmdty:oil", NodeType: "commodity", Name: "原油", ValidFrom: t0},
		{ID: 3, NodeKey: "sw2:oil_extract", NodeType: "sector", Name: "油气开采", ValidFrom: t0},
		{ID: 4, NodeKey: "sw2:aviation", NodeType: "sector", Name: "航空机场", ValidFrom: t0},
		{ID: 5, NodeKey: "sw2:oilfield", NodeType: "sector", Name: "油服工程", ValidFrom: t0},
		{ID: 6, NodeKey: "sw2:future_sector", NodeType: "sector", Name: "未来节点", ValidFrom: t2},
	}

	edges := []CausalEdge{
		// Hop 1: hormuz -> oil (+1, 0.90)
		{ID: 10, SrcNodeID: 1, DstNodeID: 2, RelationType: "supply_shock", Polarity: +1, Weight: 0.90, ValidFrom: t0, RecordedAt: t0},
		// Hop 2: oil -> oil_extract (+1, 0.80)
		{ID: 11, SrcNodeID: 2, DstNodeID: 3, RelationType: "revenue_boost", Polarity: +1, Weight: 0.80, ValidFrom: t0, RecordedAt: t0},
		// Hop 2: oil -> aviation (-1, 0.85)
		{ID: 12, SrcNodeID: 2, DstNodeID: 4, RelationType: "margin_squeeze", Polarity: -1, Weight: 0.85, ValidFrom: t0, RecordedAt: t0},
		// Hop 3: oil_extract -> oilfield (+1, 0.70)
		{ID: 13, SrcNodeID: 3, DstNodeID: 5, RelationType: "capex_cycle", Polarity: +1, Weight: 0.70, ValidFrom: t0, RecordedAt: t0},
		// Cycle edge: oil_extract -> hormuz (must NOT cause infinite loop or revisit node 1)
		{ID: 14, SrcNodeID: 3, DstNodeID: 1, RelationType: "feedback", Polarity: +1, Weight: 0.50, ValidFrom: t0, RecordedAt: t0},
		// Expired edge: valid_to = t1 (active before t1, inactive at/after t1)
		{ID: 15, SrcNodeID: 1, DstNodeID: 5, RelationType: "expired_direct", Polarity: +1, Weight: 0.99, ValidFrom: t0, ValidTo: &t1, RecordedAt: t0},
		// Lookahead trap edge: valid_from = t0, BUT recorded_at = tFutureRec (must be filtered out at t2!)
		{ID: 16, SrcNodeID: 1, DstNodeID: 4, RelationType: "lookahead_trap", Polarity: +1, Weight: 0.95, ValidFrom: t0, RecordedAt: tFutureRec},
		// Future valid_from edge to node 6
		{ID: 17, SrcNodeID: 2, DstNodeID: 6, RelationType: "future_link", Polarity: +1, Weight: 0.80, ValidFrom: t2, RecordedAt: t2},
	}

	// Query at as_of = t2 (2026-01-01):
	// - Edge 15 (valid_to=2025-01-01) must be excluded.
	// - Edge 16 (recorded_at=2026-06-01 > as_of) must be excluded (anti-lookahead).
	// - Cycle edge 14 must never revisit root node 1.
	hits := TraverseBiTemporalGraph(nodes, edges, []int{1}, 100.0, +1, 3, t2)
	byTarget := map[int]PropagationHit{}
	for _, h := range hits {
		if h.TargetNodeID == 1 {
			t.Fatal("cycle prevention failed: revisited root node 1")
		}
		byTarget[h.TargetNodeID] = h
	}

	// Hop 1: oil = 100 * 0.90 * 1.0 = 90.0 (+1)
	if h, ok := byTarget[2]; !ok || h.HopCount != 1 || h.Direction != +1 || math.Abs(h.PropagatedScore-90.0) > 1e-3 {
		t.Fatalf("unexpected hop 1 hit (oil): %+v", h)
	}
	// Hop 2: oil_extract = 100 * 0.90 * 0.80 * 0.65 = 46.8 (+1)
	if h, ok := byTarget[3]; !ok || h.HopCount != 2 || h.Direction != +1 || math.Abs(h.PropagatedScore-46.8) > 1e-3 {
		t.Fatalf("unexpected hop 2 hit (oil_extract): %+v", h)
	}
	// Hop 2: aviation = 100 * 0.90 * 0.85 * 0.65 = 49.725 (-1); NOT lookahead edge 16 (+1)!
	if h, ok := byTarget[4]; !ok || h.HopCount != 2 || h.Direction != -1 || math.Abs(h.PropagatedScore-49.725) > 1e-3 {
		t.Fatalf("unexpected hop 2 hit (aviation, lookahead trap must be ignored): %+v", h)
	}
	// Hop 3: oilfield = 100 * 0.90 * 0.80 * 0.70 * 0.35 = 17.64 (+1); NOT expired direct edge 15!
	if h, ok := byTarget[5]; !ok || h.HopCount != 3 || h.Direction != +1 || math.Abs(h.PropagatedScore-17.64) > 1e-3 {
		t.Fatalf("unexpected hop 3 hit (oilfield, expired edge must be ignored): %+v", h)
	}
	// Node 6 valid_from == t2 so valid at t2, hop 2 = 100 * 0.90 * 0.80 * 0.65 = 46.8.
	if h, ok := byTarget[6]; !ok || h.HopCount != 2 {
		t.Fatalf("expected node 6 valid at t2, got %+v", h)
	}

	// Query at as_of = 2024-06-01 (before t1): edge 15 IS active, node 6 is NOT active!
	tMid := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	hitsMid := TraverseBiTemporalGraph(nodes, edges, []int{1}, 100.0, +1, 3, tMid)
	foundExpiredAsActive := false
	for _, h := range hitsMid {
		if h.TargetNodeID == 6 {
			t.Fatal("future node 6 must not appear at 2024-06-01")
		}
		if h.TargetNodeID == 5 && h.HopCount == 1 {
			foundExpiredAsActive = true
		}
	}
	if !foundExpiredAsActive {
		t.Fatal("edge 15 should be active before its valid_to (2024-06-01 < 2025-01-01)")
	}
}

func TestHistoricalEventStudyAggregator(t *testing.T) {
	// Fewer than 3 samples => strictly flagged insufficient with nil metrics ("没取到 != 0").
	insuff := AggregateEventStudy([]EventStudySample{
		{ProfileID: 1, CarT1: floatPtr(0.02), CarT5: floatPtr(0.05), CarT20: floatPtr(0.09), Direction: +1},
		{ProfileID: 2, CarT1: floatPtr(0.01), CarT5: floatPtr(0.03), CarT20: floatPtr(0.06), Direction: +1},
	})
	if !insuff.InsufficientSample || insuff.SampleN != 2 {
		t.Fatalf("expected insufficient_sample with n=2, got %+v", insuff)
	}
	if insuff.T1.Median != nil || insuff.T5.Median != nil || insuff.T20.Median != nil || insuff.T5.WinRate != nil {
		t.Fatalf("sample_n < 3 must leave CAR/win_rate strictly nil, got %+v", insuff)
	}

	// 5 samples => exact median, p25, p75, win_rate.
	// T5 sorted: [-0.02, 0.01, 0.04, 0.06, 0.10] -> p25=0.01, median=0.04, p75=0.06, win_rate=4/5=0.80.
	stats := AggregateEventStudy([]EventStudySample{
		{ProfileID: 1, CarT1: floatPtr(0.01), CarT5: floatPtr(0.04), CarT20: floatPtr(0.08), Direction: +1},
		{ProfileID: 2, CarT1: floatPtr(-0.01), CarT5: floatPtr(-0.02), CarT20: floatPtr(-0.03), Direction: +1},
		{ProfileID: 3, CarT1: floatPtr(0.02), CarT5: floatPtr(0.06), CarT20: floatPtr(0.12), Direction: +1},
		{ProfileID: 4, CarT1: floatPtr(0.005), CarT5: floatPtr(0.01), CarT20: floatPtr(0.03), Direction: +1},
		{ProfileID: 5, CarT1: floatPtr(0.03), CarT5: floatPtr(0.10), CarT20: floatPtr(0.18), Direction: +1},
	})
	if stats.InsufficientSample || stats.SampleN != 5 {
		t.Fatalf("expected sufficient stats n=5, got %+v", stats)
	}
	if stats.T5.Median == nil || math.Abs(*stats.T5.Median-0.04) > 1e-4 {
		t.Fatalf("T5 median = %v, want 0.04", stats.T5.Median)
	}
	if stats.T5.P25 == nil || math.Abs(*stats.T5.P25-0.01) > 1e-4 {
		t.Fatalf("T5 p25 = %v, want 0.01", stats.T5.P25)
	}
	if stats.T5.P75 == nil || math.Abs(*stats.T5.P75-0.06) > 1e-4 {
		t.Fatalf("T5 p75 = %v, want 0.06", stats.T5.P75)
	}
	if stats.T5.WinRate == nil || math.Abs(*stats.T5.WinRate-0.80) > 1e-4 {
		t.Fatalf("T5 win_rate = %v, want 0.80", stats.T5.WinRate)
	}
	// Parametric stats on T5 = [-0.02, 0.01, 0.04, 0.06, 0.10]:
	// mean = 0.038, min = -0.02, max = 0.10, std = sqrt(0.00848/4) = 0.046043, t = 0.038 / (0.046043/sqrt(5)) = 1.8454
	if stats.T5.Mean == nil || math.Abs(*stats.T5.Mean-0.038) > 1e-4 {
		t.Fatalf("T5 mean = %v, want 0.038", stats.T5.Mean)
	}
	if stats.T5.Min == nil || *stats.T5.Min != -0.02 || stats.T5.Max == nil || *stats.T5.Max != 0.10 {
		t.Fatalf("T5 min/max = %v/%v, want -0.02/0.10", stats.T5.Min, stats.T5.Max)
	}
	if stats.T5.Std == nil || math.Abs(*stats.T5.Std-0.0460) > 1e-3 {
		t.Fatalf("T5 std = %v, want ~0.0460", stats.T5.Std)
	}
	if stats.T5.TStat == nil || math.Abs(*stats.T5.TStat-1.8454) > 0.005 {
		t.Fatalf("T5 t_stat = %v, want ~1.8454", *stats.T5.TStat)
	}
	if stats.T5.Significant {
		t.Fatalf("t=1.8454 (df=4, crit=2.776) should NOT be significant at 5%%, got p=%v", stats.T5.PValue)
	}
	// Ensure sample_n < 2 leaves all parametric fields strictly nil ("没取到 != 0")
	oneSample := AggregateEventStudy([]EventStudySample{
		{ProfileID: 1, CarT1: floatPtr(0.05), CarT5: floatPtr(0.08), Direction: +1},
	})
	if oneSample.T5.Mean != nil || oneSample.T5.Std != nil || oneSample.T5.Min != nil || oneSample.T5.Max != nil || oneSample.T5.TStat != nil || oneSample.T5.Significant {
		t.Fatalf("n=1 must leave all parametric stats nil, got %+v", oneSample.T5)
	}
	if insuff.T5.Mean != nil || insuff.T5.Std != nil || insuff.T5.TStat != nil {
		t.Fatalf("n=2 (< MinEventStudySamples) must leave parametric stats nil, got %+v", insuff.T5)
	}

	// Market-model adjusted abnormal return AR = R - (alpha + beta * R_m) with high significance:
	// Raw T5 = [0.09, 0.10, 0.11, 0.08, 0.12], Bench = [0.02, 0.02, 0.02, 0.02, 0.02], beta=1.5 => AR = [0.06, 0.07, 0.08, 0.05, 0.09]
	// Mean=0.07, Std=0.015811, SE=0.007071, t=9.8995 => p < 0.001, Significant=true, CI95=[0.0504, 0.0896]
	beta := 1.5
	adjStats := AggregateEventStudy([]EventStudySample{
		{ProfileID: 1, CarT5: floatPtr(0.09), BenchmarkRetT5: floatPtr(0.02), Beta: &beta, Direction: +1},
		{ProfileID: 2, CarT5: floatPtr(0.10), BenchmarkRetT5: floatPtr(0.02), Beta: &beta, Direction: +1},
		{ProfileID: 3, CarT5: floatPtr(0.11), BenchmarkRetT5: floatPtr(0.02), Beta: &beta, Direction: +1},
		{ProfileID: 4, CarT5: floatPtr(0.08), BenchmarkRetT5: floatPtr(0.02), Beta: &beta, Direction: +1},
		{ProfileID: 5, CarT5: floatPtr(0.12), BenchmarkRetT5: floatPtr(0.02), Beta: &beta, Direction: +1},
	})
	if adjStats.T5.Mean == nil || math.Abs(*adjStats.T5.Mean-0.07) > 1e-4 {
		t.Fatalf("market-adjusted T5 mean = %v, want 0.07", adjStats.T5.Mean)
	}
	if !adjStats.T5.Significant || adjStats.T5.TStat == nil || *adjStats.T5.TStat < 9.0 {
		t.Fatalf("expected significant positive market-adjusted CAR, got %+v", adjStats.T5)
	}
	if adjStats.T5.CI95Low == nil || adjStats.T5.CI95High == nil || *adjStats.T5.CI95Low <= 0.04 || *adjStats.T5.CI95High >= 0.10 {
		t.Fatalf("unexpected 95%% CI: [%v, %v]", adjStats.T5.CI95Low, adjStats.T5.CI95High)
	}
}

// ── Full In-Memory Store Test for Usecase Integration & Holding Shock ────────

type fullMemStore struct {
	*memRepo
	threads   map[int]*NarrativeThread
	profiles  map[int]*EventImpactProfile
	nodes     map[int]*CausalNode
	edges     map[int]*CausalEdge
	hits      map[int][]PropagationHit
	diffs     []PolicyDiffRecord
	positions []HoldingPosition
	links     map[int][]string
	seq       int
}

func newFullMemStore() *fullMemStore {
	return &fullMemStore{
		memRepo:  newMemRepo(),
		threads:  map[int]*NarrativeThread{},
		profiles: map[int]*EventImpactProfile{},
		nodes:    map[int]*CausalNode{},
		edges:    map[int]*CausalEdge{},
		hits:     map[int][]PropagationHit{},
		links:    map[int][]string{},
	}
}

func (s *fullMemStore) ListNarrativeThreads(_ context.Context, _ NarrativeFilter) ([]NarrativeThread, error) {
	var out []NarrativeThread
	for _, t := range s.threads {
		out = append(out, *t)
	}
	return out, nil
}
func (s *fullMemStore) GetNarrativeThread(_ context.Context, id int) (*NarrativeThread, error) {
	t, ok := s.threads[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *t
	return &cp, nil
}
func (s *fullMemStore) GetNarrativeThreadByKey(_ context.Context, threadKey string) (*NarrativeThread, error) {
	for _, t := range s.threads {
		if t.ThreadKey == threadKey {
			cp := *t
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}
func (s *fullMemStore) UpsertNarrativeThread(_ context.Context, t NarrativeThread) (*NarrativeThread, error) {
	for _, ex := range s.threads {
		if ex.ThreadKey == t.ThreadKey {
			t.ID = ex.ID
			cp := t
			s.threads[ex.ID] = &cp
			return &cp, nil
		}
	}
	s.seq++
	t.ID = s.seq
	cp := t
	s.threads[t.ID] = &cp
	return &cp, nil
}
func (s *fullMemStore) CountThreadEvents(_ context.Context, threadID int) (int, error) {
	n := 0
	for _, p := range s.profiles {
		if p.ThreadID != nil && *p.ThreadID == threadID {
			n++
		}
	}
	return n, nil
}
func (s *fullMemStore) ThreadRecentStats(_ context.Context, _ int, _ time.Time) (int, int, *float64, *time.Time, error) {
	return 1, 0, nil, nil, nil
}
func (s *fullMemStore) UpsertEventImpactProfile(_ context.Context, p EventImpactProfile) (*EventImpactProfile, error) {
	for _, ex := range s.profiles {
		if ex.ClusterID == p.ClusterID {
			p.ID = ex.ID
			cp := p
			s.profiles[ex.ID] = &cp
			return &cp, nil
		}
	}
	s.seq++
	p.ID = s.seq
	cp := p
	s.profiles[p.ID] = &cp
	return &cp, nil
}
func (s *fullMemStore) GetEventImpactByClusterOrID(_ context.Context, id int) (*EventImpactProfile, error) {
	for _, p := range s.profiles {
		if p.ClusterID == id {
			cp := *p
			return &cp, nil
		}
	}
	if p, ok := s.profiles[id]; ok {
		cp := *p
		return &cp, nil
	}
	return nil, ErrNotFound
}
func (s *fullMemStore) ListRecentEventProfiles(_ context.Context, since time.Time, _ int) ([]EventImpactProfile, error) {
	var out []EventImpactProfile
	for _, p := range s.profiles {
		if !p.CreatedAt.Before(since) {
			out = append(out, *p)
		}
	}
	return out, nil
}
func (s *fullMemStore) GetClusterMeta(_ context.Context, _ int) (string, string, string, float64, int, time.Time, error) {
	return "", "", "", 0, 0, time.Time{}, ErrNotFound
}

func (s *fullMemStore) UpsertSeedCausalGraph(_ context.Context, nodes []SeedNode, edges []SeedEdge) (SeedGraphResult, error) {
	keyToID := map[string]int{}
	for _, n := range s.nodes {
		keyToID[n.NodeKey] = n.ID
	}
	var res SeedGraphResult
	for _, sn := range nodes {
		if _, ok := keyToID[sn.NodeKey]; ok {
			continue
		}
		s.seq++
		cn := CausalNode{ID: s.seq, NodeKey: sn.NodeKey, NodeType: sn.NodeType, Name: sn.Name, Aliases: sn.Aliases, ValidFrom: sn.ValidFrom}
		s.nodes[cn.ID] = &cn
		keyToID[sn.NodeKey] = cn.ID
		res.NodesUpserted++
	}
	for _, se := range edges {
		srcID, okS := keyToID[se.SrcKey]
		dstID, okD := keyToID[se.DstKey]
		if !okS || !okD {
			continue
		}
		dup := false
		for _, e := range s.edges {
			if e.SrcNodeID == srcID && e.DstNodeID == dstID && e.RelationType == se.RelationType {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		s.seq++
		conf := se.Confidence
		ce := CausalEdge{
			ID: s.seq, SrcNodeID: srcID, DstNodeID: dstID,
			SrcKey: se.SrcKey, DstKey: se.DstKey,
			RelationType: se.RelationType, Polarity: se.Polarity, Weight: se.Weight,
			LagDays: se.LagDays, Source: "seed", Confidence: &conf,
			ValidFrom: se.ValidFrom, RecordedAt: se.RecordedAt,
		}
		s.edges[ce.ID] = &ce
		res.EdgesUpserted++
	}
	return res, nil
}
func (s *fullMemStore) ListCausalNodesPIT(_ context.Context, asOf time.Time, nodeType, _ string, limit int) ([]CausalNode, error) {
	var out []CausalNode
	for _, n := range s.nodes {
		if !IsNodeValidPIT(*n, asOf) {
			continue
		}
		if nodeType != "" && n.NodeType != nodeType {
			continue
		}
		out = append(out, *n)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}
func (s *fullMemStore) ListCausalEdgesPIT(_ context.Context, asOf time.Time, _ []int) ([]CausalEdge, error) {
	var out []CausalEdge
	for _, e := range s.edges {
		if IsEdgeValidPIT(*e, asOf) {
			out = append(out, *e)
		}
	}
	return out, nil
}
func (s *fullMemStore) FindNodesByKeysPIT(_ context.Context, keys []string, asOf time.Time) ([]CausalNode, error) {
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	var out []CausalNode
	for _, n := range s.nodes {
		if want[n.NodeKey] && IsNodeValidPIT(*n, asOf) {
			out = append(out, *n)
		}
	}
	return out, nil
}
func (s *fullMemStore) TraverseCausalGraphPIT(_ context.Context, rootIDs []int, baseMag float64, pol int8, maxHops int, asOf time.Time) ([]CausalNode, []CausalEdge, []PropagationHit, error) {
	var nodes []CausalNode
	for _, n := range s.nodes {
		nodes = append(nodes, *n)
	}
	var edges []CausalEdge
	for _, e := range s.edges {
		edges = append(edges, *e)
	}
	hits := TraverseBiTemporalGraph(nodes, edges, rootIDs, baseMag, pol, maxHops, asOf)
	return nodes, edges, hits, nil
}
func (s *fullMemStore) OverrideCausalEdge(_ context.Context, edgeID int, in EdgeOverrideInput, now time.Time) (*CausalEdge, error) {
	e, ok := s.edges[edgeID]
	if !ok {
		return nil, ErrNotFound
	}
	if in.Disable {
		t := now
		e.ValidTo = &t
		cp := *e
		return &cp, nil
	}
	if e.ValidFrom.Equal(now) {
		e.Source = "human"
		e.RecordedAt = now
		if in.Weight != nil {
			e.Weight = *in.Weight
		}
		if in.Polarity != nil {
			e.Polarity = *in.Polarity
		}
		if in.Confidence != nil {
			v := *in.Confidence
			e.Confidence = &v
		}
		if in.LagDays != nil {
			v := *in.LagDays
			e.LagDays = &v
		}
		cp := *e
		return &cp, nil
	}
	// Bi-temporal close prior + insert new human version.
	t := now
	e.ValidTo = &t
	s.seq++
	nw := *e
	nw.ID = s.seq
	nw.Source = "human"
	nw.ValidFrom = now
	nw.ValidTo = in.ValidTo
	nw.RecordedAt = now
	if in.Weight != nil {
		nw.Weight = *in.Weight
	}
	if in.Polarity != nil {
		nw.Polarity = *in.Polarity
	}
	if in.Confidence != nil {
		v := *in.Confidence
		nw.Confidence = &v
	}
	if in.LagDays != nil {
		v := *in.LagDays
		nw.LagDays = &v
	}
	s.edges[nw.ID] = &nw
	cp := nw
	return &cp, nil
}
func (s *fullMemStore) SavePropagationHits(_ context.Context, profileID int, hits []PropagationHit) error {
	s.hits[profileID] = append([]PropagationHit(nil), hits...)
	return nil
}
func (s *fullMemStore) ListPropagationHits(_ context.Context, profileID int) ([]PropagationHit, error) {
	return append([]PropagationHit(nil), s.hits[profileID]...), nil
}
func (s *fullMemStore) QuerySimilarEventSamples(_ context.Context, taxonomyCode string, _ pgext.Vector, targetNodeID, excludeProfileID, _ int) ([]EventStudySample, error) {
	var out []EventStudySample
	for pid, hits := range s.hits {
		if excludeProfileID > 0 && pid == excludeProfileID {
			continue
		}
		prof := s.profiles[pid]
		if prof == nil || (taxonomyCode != "" && prof.TaxonomyCode != taxonomyCode) {
			continue
		}
		for _, h := range hits {
			if targetNodeID > 0 && h.TargetNodeID != targetNodeID {
				continue
			}
			if h.HistCarT1 == nil && h.HistCarT5 == nil && h.HistCarT20 == nil {
				continue
			}
			out = append(out, EventStudySample{
				ProfileID: pid,
				CarT1:     h.HistCarT1,
				CarT5:     h.HistCarT5,
				CarT20:    h.HistCarT20,
				Direction: h.Direction,
			})
		}
	}
	return out, nil
}
func (s *fullMemStore) SavePolicyDiff(_ context.Context, rec PolicyDiffRecord) (*PolicyDiffRecord, error) {
	s.seq++
	rec.ID = s.seq
	s.diffs = append(s.diffs, rec)
	return &rec, nil
}
func (s *fullMemStore) ListPolicyDiffs(_ context.Context, _ int) ([]PolicyDiffRecord, error) {
	return append([]PolicyDiffRecord(nil), s.diffs...), nil
}
func (s *fullMemStore) LoadKBDocumentText(_ context.Context, _ int) (string, error) {
	return "", ErrNotFound
}
func (s *fullMemStore) ListOpenPositions(_ context.Context, book string) ([]HoldingPosition, error) {
	var out []HoldingPosition
	for _, p := range s.positions {
		if book == "all" || p.Book == book {
			out = append(out, p)
		}
	}
	return out, nil
}
func (s *fullMemStore) ListDirectClusterLinks(_ context.Context, clusterIDs []int) (map[int][]string, error) {
	out := map[int][]string{}
	for _, cid := range clusterIDs {
		out[cid] = s.links[cid]
	}
	return out, nil
}

func TestUsecaseEventImpactCalibrationAndHoldingShock(t *testing.T) {
	st := newFullMemStore()
	u := NewUsecase(st, nil, &conf.Intel{}, log.DefaultLogger)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	u.Now = func() time.Time { return now }

	ctx := context.Background()
	seedRes, err := u.EnsureSeedCausalGraph(ctx)
	if err != nil || seedRes.NodesUpserted < 180 || seedRes.EdgesUpserted < 180 {
		t.Fatalf("seed failed: res=%+v err=%v", seedRes, err)
	}
	// Idempotent second call must insert 0 new nodes/edges.
	seedRes2, err := u.EnsureSeedCausalGraph(ctx)
	if err != nil || seedRes2.NodesUpserted != 0 || seedRes2.EdgesUpserted != 0 {
		t.Fatalf("second seed should be idempotent (0/0), got %+v err=%v", seedRes2, err)
	}

	// Analyze a Hormuz chokepoint event WITH NEGATIVE NEWS SENTIMENT (-0.85):
	// 1. Must leave ViralVelocity == nil on brand-new single-event thread ("没取到 != 0").
	// 2. Must propagate +1 escalation (NOT inverted!) to Oil Extraction (+1) & Aviation (-1).
	// 3. Must NOT cross-contaminate via Panama Canal (grain_soybean) or Red Sea (container_freight).
	prof, err := u.AnalyzeAndPersistEvent(ctx, EventAnalyzeInput{
		ClusterID:   1001,
		Title:       "霍尔木兹海峡遭遇封锁，航道中断引发恐慌",
		Content:     "消息确认霍尔木兹海峡油轮遇袭，冲突升级",
		Kind:        KindNews,
		Source:      "reuters",
		Sentiment:   -0.85,
		Importance:  5,
		PublishTime: now.Add(-1 * time.Hour),
	})
	if err != nil {
		t.Fatalf("AnalyzeAndPersistEvent: %v", err)
	}
	if prof.Narrative == nil || prof.Narrative.ViralVelocity != nil {
		t.Fatalf("brand-new single-event thread must leave ViralVelocity=nil, got %+v", prof.Narrative)
	}
	if len(prof.Propagations) == 0 {
		t.Fatal("expected 1-3 hop propagation hits from Hormuz event")
	}
	var sawOilBull, sawAirBear, sawGrain bool
	for _, h := range prof.Propagations {
		switch h.TargetKey {
		case "sw2:oil_gas_extract":
			if h.Direction == +1 {
				sawOilBull = true
			}
		case "sw2:aviation_airport":
			if h.Direction == -1 {
				sawAirBear = true
			}
		case "cmdty:grain_soybean":
			sawGrain = true
		}
	}
	if !sawOilBull || !sawAirBear {
		t.Fatalf("Hormuz blockade with negative sentiment must still yield oil(+1) & aviation(-1); sawOilBull=%v sawAirBear=%v", sawOilBull, sawAirBear)
	}
	if sawGrain {
		t.Fatal("Hormuz event must NOT cross-contaminate via geo:panama_canal -> cmdty:grain_soybean")
	}

	// Human calibration overrides priced_in_ratio to 0.75 (triggers leakage warning) & sets human_verified=true.
	cal, err := u.CalibrateEventImpact(ctx, 1001, EventCalibrationInput{
		PricedInRatio: floatPtr(0.75),
		Actor:         "trader1",
		ReasonCode:    "market_pre_run",
	})
	if err != nil || !cal.HumanVerified || cal.Leakage == nil || !cal.Leakage.LeakageDetected {
		t.Fatalf("calibration failed: %+v err=%v", cal, err)
	}

	// Calibration must reject invalid Scope and invalid Mechanisms.
	badScope := "planet"
	if _, err := u.CalibrateEventImpact(ctx, 1001, EventCalibrationInput{Scope: &badScope}); err == nil {
		t.Fatal("expected error for invalid scope")
	}
	if _, err := u.CalibrateEventImpact(ctx, 1001, EventCalibrationInput{Mechanisms: []string{"FAKE_CHANNEL"}}); err == nil {
		t.Fatal("expected error for invalid mechanisms")
	}

	// Setup holdings: one oil stock (with price), one airline (without price -> MarketValue must stay nil!).
	st.positions = []HoldingPosition{
		{Book: "paper", Symbol: "600938.SH", Name: "中国海油", Quantity: 1000, CurrentPrice: floatPtr(28.5), Sectors: []string{"油气开采"}},
		{Book: "paper", Symbol: "601111.SH", Name: "中国国航", Quantity: 2000, CurrentPrice: nil, Sectors: []string{"航空机场"}},
	}
	report, err := u.ComputeHoldingShock(ctx, "paper", now, 72)
	if err != nil {
		t.Fatalf("ComputeHoldingShock: %v", err)
	}
	if report.HoldingCount != 2 || report.ExposedHoldingCount != 2 {
		t.Fatalf("expected 2 exposed holdings, got %+v", report)
	}
	var oilItem, airItem *HoldingShockItem
	for i := range report.Items {
		if report.Items[i].Symbol == "600938.SH" {
			oilItem = &report.Items[i]
		}
		if report.Items[i].Symbol == "601111.SH" {
			airItem = &report.Items[i]
		}
	}
	if oilItem == nil || oilItem.NetShockScore == nil || *oilItem.NetShockScore <= 0 {
		t.Fatalf("oil stock should receive positive causal shock, got %+v", oilItem)
	}
	if airItem == nil || airItem.NetShockScore == nil || *airItem.NetShockScore >= 0 {
		t.Fatalf("airline stock should receive negative causal shock, got %+v", airItem)
	}
	if airItem.MarketValue != nil {
		t.Fatalf("missing current_price must keep MarketValue=nil (没取到!=0), got %v", *airItem.MarketValue)
	}
}

func TestBiTemporalOverrideNoLookaheadAndSectorMatching(t *testing.T) {
	st := newFullMemStore()
	u := NewUsecase(st, nil, &conf.Intel{}, log.DefaultLogger)
	tOverride := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	u.Now = func() time.Time { return tOverride }
	ctx := context.Background()

	if _, err := u.EnsureSeedCausalGraph(ctx); err != nil {
		t.Fatal(err)
	}
	// Find edge geo:hormuz_strait -> cmdty:crude_oil (seed weight = 0.92).
	var targetEdgeID int
	for id, e := range st.edges {
		if e.SrcKey == "geo:hormuz_strait" && e.DstKey == "cmdty:crude_oil" {
			targetEdgeID = id
			break
		}
	}
	if targetEdgeID == 0 {
		t.Fatal("missing seed edge hormuz -> crude_oil")
	}

	// Negative lag_days must be rejected.
	negLag := -1
	if _, err := u.OverrideCausalEdge(ctx, targetEdgeID, EdgeOverrideInput{LagDays: &negLag}); err == nil {
		t.Fatal("expected error for negative lag_days")
	}

	// Human override weight to 0.50 at tOverride.
	ov, err := u.OverrideCausalEdge(ctx, targetEdgeID, EdgeOverrideInput{Weight: floatPtr(0.50)})
	if err != nil {
		t.Fatalf("OverrideCausalEdge: %v", err)
	}
	if ov.ID == targetEdgeID || ov.Source != "human" || ov.Weight != 0.50 || !ov.ValidFrom.Equal(tOverride) || !ov.RecordedAt.Equal(tOverride) {
		t.Fatalf("expected new bi-temporal human version, got %+v", ov)
	}

	// PIT query BEFORE override (tOverride - 1h) must still see original seed weight 0.92 (zero lookahead!).
	histResp, err := u.QueryCausalGraph(ctx, CausalGraphQuery{
		AsOf: tOverride.Add(-time.Hour), RootKey: "geo:hormuz_strait", MaxHops: 1, Magnitude: 100, Polarity: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range histResp.Propagations {
		if h.TargetKey == "cmdty:crude_oil" && math.Abs(h.PropagatedScore-92.0) > 1e-3 {
			t.Fatalf("historical PIT query leaked human override: got %v, want 92.0", h.PropagatedScore)
		}
	}

	// PIT query AT override (tOverride) must see new human weight 0.50 (score = 50.0).
	curResp, err := u.QueryCausalGraph(ctx, CausalGraphQuery{
		AsOf: tOverride, RootKey: "geo:hormuz_strait", MaxHops: 1, Magnitude: 100, Polarity: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range curResp.Propagations {
		if h.TargetKey == "cmdty:crude_oil" && math.Abs(h.PropagatedScore-50.0) > 1e-3 {
			t.Fatalf("current PIT query should reflect human override 50.0, got %v", h.PropagatedScore)
		}
	}

	// Sector matching anti-false-positive checks.
	if !sectorMatchesNode([]string{"白酒"}, "sw2:baijiu", "白酒Ⅱ", []string{"白酒", "高端酒"}) {
		t.Fatal("白酒 should match sw2:baijiu")
	}
	if sectorMatchesNode([]string{"白酒"}, "sw2:non_baijiu_alc", "非白酒", []string{"啤酒", "黄酒"}) {
		t.Fatal("白酒 must NEVER match 非白酒")
	}
	if sectorMatchesNode([]string{"电力设备"}, "sw2:power_gen", "电力", []string{"火电", "水电", "核电", "绿电"}) {
		t.Fatal("电力设备 must NEVER match 电力 (sw2:power_gen)")
	}
	if !sectorMatchesNode([]string{"火电"}, "sw2:power_gen", "电力", []string{"火电", "水电", "核电", "绿电"}) {
		t.Fatal("火电 should match sw2:power_gen via alias")
	}

	// Event Study self-contamination check: profile's own hit must be excluded.
	st.profiles[900] = &EventImpactProfile{ID: 900, ClusterID: 900, TaxonomyCode: "GEO_CHOKEPOINT_SHIPPING"}
	st.hits[900] = []PropagationHit{
		{ProfileID: 900, TargetNodeID: 55, Direction: +1, HistCarT1: floatPtr(0.05), HistCarT5: floatPtr(0.10), HistCarT20: floatPtr(0.15)},
		{ProfileID: 900, TargetNodeID: 55, Direction: +1, HistCarT1: floatPtr(0.04), HistCarT5: floatPtr(0.08), HistCarT20: floatPtr(0.12)},
		{ProfileID: 900, TargetNodeID: 55, Direction: +1, HistCarT1: floatPtr(0.03), HistCarT5: floatPtr(0.06), HistCarT20: floatPtr(0.10)},
	}
	es, err := u.QueryEventStudy(ctx, "GEO_CHOKEPOINT_SHIPPING", nil, 55, 900, 20)
	if err != nil {
		t.Fatal(err)
	}
	if !es.InsufficientSample || es.SampleN != 0 {
		t.Fatalf("self-contamination failed: profile 900's own hits must be excluded, got %+v", es)
	}
}
