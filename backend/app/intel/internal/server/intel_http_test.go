package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"server/app/intel/internal/biz"
	"server/app/intel/internal/service"
	"server/conf"
	"server/pkg/internalhttp/internalhttptest"

	"github.com/go-kratos/kratos/v2/log"
)

// stubStore implements biz.Repo + EventImpactStore + CausalGraphStore + PolicyDiffStore + HoldingShockStore for HTTP tests.
type stubStore struct {
	threads   map[int]*biz.NarrativeThread
	profiles  map[int]*biz.EventImpactProfile
	nodes     map[int]*biz.CausalNode
	edges     map[int]*biz.CausalEdge
	hits      map[int][]biz.PropagationHit
	diffs     []biz.PolicyDiffRecord
	positions []biz.HoldingPosition
	seq       int
}

func newStubStore() *stubStore {
	return &stubStore{
		threads:  map[int]*biz.NarrativeThread{},
		profiles: map[int]*biz.EventImpactProfile{},
		nodes:    map[int]*biz.CausalNode{},
		edges:    map[int]*biz.CausalEdge{},
		hits:     map[int][]biz.PropagationHit{},
	}
}

// Minimal biz.Repo methods
func (s *stubStore) Find(context.Context, string, string, string) (*biz.Item, string, error) {
	return nil, "", nil
}
func (s *stubStore) CreateItem(context.Context, *biz.Item, string, string) error { return nil }
func (s *stubStore) SaveScored(context.Context, *biz.Scored) error               { return nil }
func (s *stubStore) Fingerprints(context.Context, time.Time) ([]biz.Fingerprint, error) {
	return nil, nil
}
func (s *stubStore) Pending(context.Context, int) ([]*biz.Item, error) { return nil, nil }
func (s *stubStore) SentimentInputs(context.Context, string, time.Time) ([]biz.SentimentInput, error) {
	return nil, nil
}
func (s *stubStore) Dictionary(context.Context) ([]biz.StockEntry, []biz.AliasEntry, error) {
	return nil, nil, nil
}
func (s *stubStore) UpsertAlias(context.Context, biz.AliasInput) (int, error) { return 0, nil }
func (s *stubStore) GetItem(context.Context, int) (*biz.ItemView, error)      { return nil, biz.ErrNotFound }
func (s *stubStore) Timeline(context.Context, string, time.Time, time.Time, int) ([]*biz.ItemView, error) {
	return nil, nil
}
func (s *stubStore) HotCounts(context.Context, time.Time, time.Time) (map[[2]string]int, error) {
	return map[[2]string]int{}, nil
}

// EventImpactStore
func (s *stubStore) ListNarrativeThreads(_ context.Context, _ biz.NarrativeFilter) ([]biz.NarrativeThread, error) {
	out := make([]biz.NarrativeThread, 0, len(s.threads))
	for _, t := range s.threads {
		out = append(out, *t)
	}
	return out, nil
}
func (s *stubStore) GetNarrativeThread(_ context.Context, id int) (*biz.NarrativeThread, error) {
	t, ok := s.threads[id]
	if !ok {
		return nil, biz.ErrNotFound
	}
	cp := *t
	return &cp, nil
}
func (s *stubStore) GetNarrativeThreadByKey(_ context.Context, threadKey string) (*biz.NarrativeThread, error) {
	for _, t := range s.threads {
		if t.ThreadKey == threadKey {
			cp := *t
			return &cp, nil
		}
	}
	return nil, biz.ErrNotFound
}
func (s *stubStore) UpsertNarrativeThread(_ context.Context, t biz.NarrativeThread) (*biz.NarrativeThread, error) {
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
func (s *stubStore) CountThreadEvents(_ context.Context, tid int) (int, error) {
	n := 0
	for _, p := range s.profiles {
		if p.ThreadID != nil && *p.ThreadID == tid {
			n++
		}
	}
	return n, nil
}
func (s *stubStore) ThreadRecentStats(_ context.Context, _ int, _ time.Time) (int, int, *float64, *time.Time, error) {
	return 1, 0, nil, nil, nil
}
func (s *stubStore) UpsertEventImpactProfile(_ context.Context, p biz.EventImpactProfile) (*biz.EventImpactProfile, error) {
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
func (s *stubStore) GetEventImpactByClusterOrID(_ context.Context, id int) (*biz.EventImpactProfile, error) {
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
	return nil, biz.ErrNotFound
}
func (s *stubStore) GetEventImpactByProfileID(_ context.Context, id int) (*biz.EventImpactProfile, error) {
	if p, ok := s.profiles[id]; ok {
		cp := *p
		return &cp, nil
	}
	return nil, biz.ErrNotFound
}
func (s *stubStore) ListRecentEventProfiles(_ context.Context, w biz.ProfileWindow) ([]biz.EventImpactProfile, error) {
	var out []biz.EventImpactProfile
	for _, p := range s.profiles {
		if w.Contains(*p) {
			out = append(out, *p)
		}
	}
	return out, nil
}
func (s *stubStore) GetClusterMeta(_ context.Context, _ int) (string, string, string, float64, int, time.Time, error) {
	return "", "", "", 0, 0, time.Time{}, biz.ErrNotFound
}

// CausalGraphStore
func (s *stubStore) UpsertSeedCausalGraph(_ context.Context, nodes []biz.SeedNode, edges []biz.SeedEdge) (biz.SeedGraphResult, error) {
	keyToID := map[string]int{}
	for _, n := range s.nodes {
		keyToID[n.NodeKey] = n.ID
	}
	var res biz.SeedGraphResult
	for _, sn := range nodes {
		if _, ok := keyToID[sn.NodeKey]; ok {
			continue
		}
		s.seq++
		cn := biz.CausalNode{ID: s.seq, NodeKey: sn.NodeKey, NodeType: sn.NodeType, Name: sn.Name, Aliases: sn.Aliases, ValidFrom: sn.ValidFrom}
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
		s.seq++
		conf := se.Confidence
		ce := biz.CausalEdge{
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
func (s *stubStore) ListCausalNodesPIT(_ context.Context, asOf time.Time, nodeType, _ string, limit int) ([]biz.CausalNode, error) {
	var out []biz.CausalNode
	for _, n := range s.nodes {
		if !biz.IsNodeValidPIT(*n, asOf) {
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
func (s *stubStore) ListCausalEdgesPIT(_ context.Context, asOf time.Time, _ []int) ([]biz.CausalEdge, error) {
	var out []biz.CausalEdge
	for _, e := range s.edges {
		if biz.IsEdgeValidPIT(*e, asOf) {
			out = append(out, *e)
		}
	}
	return out, nil
}
func (s *stubStore) FindNodesByKeysPIT(_ context.Context, keys []string, asOf time.Time) ([]biz.CausalNode, error) {
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	var out []biz.CausalNode
	for _, n := range s.nodes {
		if want[n.NodeKey] && biz.IsNodeValidPIT(*n, asOf) {
			out = append(out, *n)
		}
	}
	return out, nil
}
func (s *stubStore) TraverseCausalGraphPIT(_ context.Context, rootIDs []int, baseMag float64, pol int8, maxHops int, asOf time.Time) ([]biz.CausalNode, []biz.CausalEdge, []biz.PropagationHit, error) {
	var nodes []biz.CausalNode
	for _, n := range s.nodes {
		nodes = append(nodes, *n)
	}
	var edges []biz.CausalEdge
	for _, e := range s.edges {
		edges = append(edges, *e)
	}
	return nodes, edges, biz.TraverseBiTemporalGraph(nodes, edges, rootIDs, baseMag, pol, maxHops, asOf), nil
}
func (s *stubStore) OverrideCausalEdge(_ context.Context, edgeID int, in biz.EdgeOverrideInput, now time.Time) (*biz.CausalEdge, error) {
	e, ok := s.edges[edgeID]
	if !ok {
		return nil, biz.ErrNotFound
	}
	if in.Disable {
		t := now
		e.ValidTo = &t
		cp := *e
		return &cp, nil
	}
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
	s.edges[nw.ID] = &nw
	cp := nw
	return &cp, nil
}
func (s *stubStore) SavePropagationHits(_ context.Context, pid int, hits []biz.PropagationHit) error {
	s.hits[pid] = append([]biz.PropagationHit(nil), hits...)
	return nil
}
func (s *stubStore) ListPropagationHits(_ context.Context, pid int) ([]biz.PropagationHit, error) {
	return append([]biz.PropagationHit(nil), s.hits[pid]...), nil
}

// PolicyDiffStore
func (s *stubStore) SavePolicyDiff(_ context.Context, rec biz.PolicyDiffRecord) (*biz.PolicyDiffRecord, error) {
	s.seq++
	rec.ID = s.seq
	s.diffs = append(s.diffs, rec)
	return &rec, nil
}
func (s *stubStore) ListPolicyDiffs(_ context.Context, _ int) ([]biz.PolicyDiffRecord, error) {
	return append([]biz.PolicyDiffRecord(nil), s.diffs...), nil
}
func (s *stubStore) LoadKBDocumentText(_ context.Context, _ int) (string, error) {
	return "", biz.ErrNotFound
}

// HoldingShockStore
func (s *stubStore) ListOpenPositions(_ context.Context, _ string) ([]biz.HoldingPosition, error) {
	return s.positions, nil
}
func (s *stubStore) ListDirectClusterLinks(_ context.Context, _ []int) (map[int][]string, error) {
	return map[int][]string{}, nil
}

func TestIntelUpgradeHTTPEndpoints(t *testing.T) {
	st := newStubStore()
	uc := biz.NewUsecase(st, nil, &conf.Intel{}, log.DefaultLogger)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	uc.Now = func() time.Time { return now }

	svc := service.NewIntelService(uc)
	srv := NewHTTPServer(&conf.Intel{}, svc, nil, log.DefaultLogger)

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req := internalhttptest.NewRequest(method, path, &buf)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. POST /api/intel/causal-graph/seed
	rec := doReq(http.MethodPost, "/api/intel/causal-graph/seed", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("seed status = %d body = %s", rec.Code, rec.Body.String())
	}

	// 2. GET /api/intel/causal-graph?root=geo:hormuz_strait&max_hops=3
	rec = doReq(http.MethodGet, "/api/intel/causal-graph?root=geo:hormuz_strait&max_hops=3", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("causal-graph status = %d body = %s", rec.Code, rec.Body.String())
	}
	var cgResp biz.CausalGraphResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &cgResp); err != nil || len(cgResp.Propagations) == 0 {
		t.Fatalf("expected propagations from hormuz_strait, got %+v err=%v", cgResp, err)
	}

	// 3. PUT /api/intel/causal-graph/edges/{id} (human override)
	var firstEdgeID int
	for id := range st.edges {
		firstEdgeID = id
		break
	}
	rec = doReq(http.MethodPut, "/api/intel/causal-graph/edges/"+itoa(firstEdgeID), map[string]any{
		"weight": 0.42, "actor": "pm", "reason_code": "manual_trim",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("edge override status = %d body = %s", rec.Code, rec.Body.String())
	}
	var edgeOut biz.CausalEdge
	if err := json.Unmarshal(rec.Body.Bytes(), &edgeOut); err != nil || edgeOut.Source != "human" || edgeOut.Weight != 0.42 {
		t.Fatalf("unexpected edge override response: %+v err=%v", edgeOut, err)
	}

	// 4. POST /api/intel/events/analyze -> GET /api/intel/events/{id}/impact -> POST /api/intel/events/{id}/calibrate
	rec = doReq(http.MethodPost, "/api/intel/events/analyze", map[string]any{
		"cluster_id": 77,
		"title":      "霍尔木兹海峡遭遇封锁，国际油价暴涨",
		"content":    "航道中断，油气板块拉升",
		"kind":       "news",
		"source":     "reuters",
		"sentiment":  0.9,
		"importance": 5,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("analyze status = %d body = %s", rec.Code, rec.Body.String())
	}

	rec = doReq(http.MethodGet, "/api/intel/events/77/impact", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("event impact status = %d body = %s", rec.Code, rec.Body.String())
	}
	var profOut biz.EventImpactProfile
	if err := json.Unmarshal(rec.Body.Bytes(), &profOut); err != nil || profOut.ClusterID != 77 || profOut.TaxonomyCode != "GEO_CHOKEPOINT_SHIPPING" {
		t.Fatalf("unexpected impact profile: %+v err=%v", profOut, err)
	}

	rec = doReq(http.MethodPost, "/api/intel/events/77/calibrate", map[string]any{
		"priced_in_ratio": 0.72,
		"actor":           "trader",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("calibrate status = %d body = %s", rec.Code, rec.Body.String())
	}
	var calOut biz.EventImpactProfile
	if err := json.Unmarshal(rec.Body.Bytes(), &calOut); err != nil || !calOut.HumanVerified || calOut.Leakage == nil || !calOut.Leakage.LeakageDetected {
		t.Fatalf("unexpected calibrate response: %+v err=%v", calOut, err)
	}

	// 5. GET /api/intel/narratives
	rec = doReq(http.MethodGet, "/api/intel/narratives", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("narratives status = %d body = %s", rec.Code, rec.Body.String())
	}
	var narResp struct {
		Narratives []biz.NarrativeThread `json:"narratives"`
		Total      int                   `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &narResp); err != nil || narResp.Total == 0 {
		t.Fatalf("expected >=1 narrative thread, got %+v err=%v", narResp, err)
	}
	// 同一份数据回看至创建日前，列表和总数须同时排除未来记录。
	// 测试仓库不经过数据库默认时间戳，显式模拟入库时刻。
	for _, thread := range st.threads {
		thread.CreatedAt, thread.UpdatedAt = now, now
	}
	rec = doReq(http.MethodGet, "/api/intel/narratives?as_of=2026-11-24T10:00:00Z", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &narResp); err != nil || rec.Code != http.StatusOK || narResp.Total != 0 || len(narResp.Narratives) != 0 {
		t.Fatalf("PIT status=%d threads=%d total=%d err=%v", rec.Code, len(narResp.Narratives), narResp.Total, err)
	}
	rec = doReq(http.MethodGet, "/api/intel/narratives?as_of=2026-12-24T10:00:00Z", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &narResp); err != nil || rec.Code != http.StatusOK || narResp.Total == 0 || narResp.Total != len(narResp.Narratives) {
		t.Fatalf("PIT boundary status=%d threads=%d total=%d err=%v", rec.Code, len(narResp.Narratives), narResp.Total, err)
	}

	// 6. POST /api/intel/policy-diff & GET /api/intel/policy-diff
	rec = doReq(http.MethodPost, "/api/intel/policy-diff", map[string]any{
		"source_doc_id": 102,
		"prev_doc_id":   101,
		"prev_text":     "实施稳健的货币政策，防止资金空转。",
		"curr_text":     "实施适度宽松的货币政策，加强超常规逆周期调节，择机降准降息。",
		"persist":       true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("policy-diff POST status = %d body = %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/api/intel/policy-diff", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("policy-diff GET status = %d body = %s", rec.Code, rec.Body.String())
	}

	// 7. GET /api/intel/holding-shock
	price := 30.0
	st.positions = []biz.HoldingPosition{
		{Book: "paper", Symbol: "600938.SH", Name: "中国海油", Quantity: 500, CurrentPrice: &price, Sectors: []string{"油气开采"}},
	}
	rec = doReq(http.MethodGet, "/api/intel/holding-shock?book=paper", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("holding-shock status = %d body = %s", rec.Code, rec.Body.String())
	}
	var hsResp biz.HoldingShockReport
	if err := json.Unmarshal(rec.Body.Bytes(), &hsResp); err != nil || hsResp.ExposedHoldingCount != 1 {
		t.Fatalf("expected 1 exposed holding, got %+v err=%v", hsResp, err)
	}

	// 8. Input validation guardrails: NaN/Inf magnitude, negative lag_days, invalid scope/mechanisms.
	if r := doReq(http.MethodGet, "/api/intel/causal-graph?root=geo:hormuz_strait&magnitude=NaN", nil); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for NaN magnitude, got %d", r.Code)
	}
	if r := doReq(http.MethodGet, "/api/intel/causal-graph?root=geo:hormuz_strait&magnitude=Inf", nil); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for Inf magnitude, got %d", r.Code)
	}
	if r := doReq(http.MethodPut, "/api/intel/causal-graph/edges/"+itoa(firstEdgeID), map[string]any{"lag_days": -2}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative lag_days, got %d", r.Code)
	}
	if r := doReq(http.MethodPost, "/api/intel/events/77/calibrate", map[string]any{"scope": "universe"}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid scope, got %d", r.Code)
	}
	if r := doReq(http.MethodPost, "/api/intel/events/77/calibrate", map[string]any{"mechanisms": []string{"BOGUS"}}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid mechanisms, got %d", r.Code)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
