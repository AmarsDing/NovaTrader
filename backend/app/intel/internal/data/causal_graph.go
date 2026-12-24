package data

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"server/app/intel/internal/biz"
	"server/ent"
	"server/ent/causalgraphedge"
	"server/ent/causalgraphnode"
	"server/ent/eventimpactprofile"
	"server/ent/eventpropagationhit"
	"server/pkg/pgext"

	"entgo.io/ent/dialect/sql"
)

var _ biz.CausalGraphStore = (*repo)(nil)

// UpsertSeedCausalGraph idempotently upserts curated seed nodes and bi-temporal edges.
// Human-overridden edges (source == "human") are never overwritten by seed refreshes.
func (r *repo) UpsertSeedCausalGraph(ctx context.Context, nodes []biz.SeedNode, edges []biz.SeedEdge) (biz.SeedGraphResult, error) {
	var res biz.SeedGraphResult
	if len(nodes) == 0 {
		return res, nil
	}

	// 1. Load existing nodes by node_key to minimize roundtrips and guarantee idempotency.
	existingNodes, err := r.client.CausalGraphNode.Query().All(ctx)
	if err != nil {
		return res, err
	}
	keyToID := make(map[string]int, len(existingNodes)+len(nodes))
	for _, n := range existingNodes {
		keyToID[n.NodeKey] = n.ID
	}

	var missingBuilders []*ent.CausalGraphNodeCreate
	for _, sn := range nodes {
		if _, exists := keyToID[sn.NodeKey]; exists {
			continue
		}
		missingBuilders = append(missingBuilders, r.client.CausalGraphNode.Create().
			SetNodeKey(clip(sn.NodeKey, 128)).
			SetNodeType(clip(sn.NodeType, 24)).
			SetName(clip(sn.Name, 128)).
			SetAliases(sn.Aliases).
			SetValidFrom(sn.ValidFrom))
	}
	if len(missingBuilders) > 0 {
		err = r.client.CausalGraphNode.CreateBulk(missingBuilders...).
			OnConflictColumns(causalgraphnode.FieldNodeKey).
			DoNothing().
			Exec(ctx)
		if err != nil && !errors.Is(err, stdsql.ErrNoRows) {
			return res, err
		}
		res.NodesUpserted = len(missingBuilders)
		// Reload node_key -> ID map after bulk insert.
		allNodes, qerr := r.client.CausalGraphNode.Query().
			Select(causalgraphnode.FieldID, causalgraphnode.FieldNodeKey).
			All(ctx)
		if qerr != nil {
			return res, qerr
		}
		for _, n := range allNodes {
			keyToID[n.NodeKey] = n.ID
		}
	}

	// 2. Idempotently insert missing seed edges using composite unique key (src_node_id, dst_node_id, relation_type, valid_from).
	type edgeKey struct {
		src, dst int
		rel      string
		vfUnix   int64
	}
	existingEdges, err := r.client.CausalGraphEdge.Query().
		Select(
			causalgraphedge.FieldSrcNodeID,
			causalgraphedge.FieldDstNodeID,
			causalgraphedge.FieldRelationType,
			causalgraphedge.FieldValidFrom,
		).
		All(ctx)
	if err != nil {
		return res, err
	}
	edgeSeen := make(map[edgeKey]bool, len(existingEdges))
	for _, e := range existingEdges {
		edgeSeen[edgeKey{src: e.SrcNodeID, dst: e.DstNodeID, rel: e.RelationType, vfUnix: e.ValidFrom.UTC().Unix()}] = true
	}

	var edgeBuilders []*ent.CausalGraphEdgeCreate
	for _, se := range edges {
		srcID, okSrc := keyToID[se.SrcKey]
		dstID, okDst := keyToID[se.DstKey]
		if !okSrc || !okDst {
			continue
		}
		ek := edgeKey{src: srcID, dst: dstID, rel: se.RelationType, vfUnix: se.ValidFrom.UTC().Unix()}
		if edgeSeen[ek] {
			continue
		}
		edgeSeen[ek] = true
		conf := se.Confidence
		b := r.client.CausalGraphEdge.Create().
			SetSrcNodeID(srcID).
			SetDstNodeID(dstID).
			SetRelationType(clip(se.RelationType, 32)).
			SetPolarity(se.Polarity).
			SetWeight(se.Weight).
			SetNillableLagDays(se.LagDays).
			SetSource("seed").
			SetConfidence(conf).
			SetValidFrom(se.ValidFrom).
			SetRecordedAt(se.RecordedAt)
		edgeBuilders = append(edgeBuilders, b)
	}
	if len(edgeBuilders) > 0 {
		// Batch in chunks of 200 to stay well below PG parameter limit.
		for i := 0; i < len(edgeBuilders); i += 200 {
			end := min(i+200, len(edgeBuilders))
			err = r.client.CausalGraphEdge.CreateBulk(edgeBuilders[i:end]...).
				OnConflictColumns(
					causalgraphedge.FieldSrcNodeID,
					causalgraphedge.FieldDstNodeID,
					causalgraphedge.FieldRelationType,
					causalgraphedge.FieldValidFrom,
				).
				DoNothing().
				Exec(ctx)
			if err != nil && !errors.Is(err, stdsql.ErrNoRows) {
				return res, err
			}
		}
		res.EdgesUpserted = len(edgeBuilders)
	}
	return res, nil
}

func (r *repo) ListCausalNodesPIT(ctx context.Context, asOf time.Time, nodeType, search string, limit int) ([]biz.CausalNode, error) {
	q := r.client.CausalGraphNode.Query().Where(
		causalgraphnode.ValidFromLTE(asOf),
		causalgraphnode.Or(
			causalgraphnode.ValidToIsNil(),
			causalgraphnode.ValidToGT(asOf),
		),
	)
	if nodeType != "" {
		q.Where(causalgraphnode.NodeTypeEQ(nodeType))
	}
	if search != "" {
		q.Where(causalgraphnode.Or(
			causalgraphnode.NameContainsFold(search),
			causalgraphnode.NodeKeyContainsFold(search),
		))
	}
	rows, err := q.Order(causalgraphnode.ByNodeType(), causalgraphnode.ByID()).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.CausalNode, 0, len(rows))
	for _, row := range rows {
		out = append(out, toCausalNode(row))
	}
	return out, nil
}

func (r *repo) ListCausalEdgesPIT(ctx context.Context, asOf time.Time, nodeIDs []int) ([]biz.CausalEdge, error) {
	q := r.client.CausalGraphEdge.Query().Where(
		causalgraphedge.ValidFromLTE(asOf),
		causalgraphedge.Or(
			causalgraphedge.ValidToIsNil(),
			causalgraphedge.ValidToGT(asOf),
		),
		causalgraphedge.RecordedAtLTE(asOf),
	)
	if len(nodeIDs) > 0 {
		q.Where(
			causalgraphedge.SrcNodeIDIn(nodeIDs...),
			causalgraphedge.DstNodeIDIn(nodeIDs...),
		)
	}
	rows, err := q.Order(causalgraphedge.ByWeight(sql.OrderDesc()), causalgraphedge.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	return r.enrichEdgeNodes(ctx, rows)
}

func (r *repo) FindNodesByKeysPIT(ctx context.Context, keys []string, asOf time.Time) ([]biz.CausalNode, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := r.client.CausalGraphNode.Query().Where(
		causalgraphnode.NodeKeyIn(keys...),
		causalgraphnode.ValidFromLTE(asOf),
		causalgraphnode.Or(
			causalgraphnode.ValidToIsNil(),
			causalgraphnode.ValidToGT(asOf),
		),
	).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.CausalNode, 0, len(rows))
	for _, row := range rows {
		out = append(out, toCausalNode(row))
	}
	return out, nil
}

// TraverseCausalGraphPIT performs bi-temporal 1-3 hop graph traversal backed by pure ent queries.
// Strict PIT filter enforced at database level:
//
//	valid_from <= as_of AND (valid_to IS NULL OR valid_to > as_of) AND recorded_at <= as_of.
func (r *repo) TraverseCausalGraphPIT(
	ctx context.Context,
	rootIDs []int,
	baseMagnitude float64,
	initialPolarity int8,
	maxHops int,
	asOf time.Time,
) ([]biz.CausalNode, []biz.CausalEdge, []biz.PropagationHit, error) {
	if len(rootIDs) == 0 {
		return nil, nil, nil, nil
	}
	if maxHops <= 0 {
		maxHops = 3
	}
	if maxHops > 3 {
		maxHops = 3
	}

	// Fetch 1..maxHops outgoing PIT-valid edges using at most 3 batched ent queries.
	frontier := append([]int(nil), rootIDs...)
	seenNodeIDs := map[int]bool{}
	for _, id := range rootIDs {
		seenNodeIDs[id] = true
	}
	edgeMap := map[int]*ent.CausalGraphEdge{}

	for hop := 1; hop <= maxHops && len(frontier) > 0; hop++ {
		rows, err := r.client.CausalGraphEdge.Query().Where(
			causalgraphedge.SrcNodeIDIn(frontier...),
			causalgraphedge.ValidFromLTE(asOf),
			causalgraphedge.Or(
				causalgraphedge.ValidToIsNil(),
				causalgraphedge.ValidToGT(asOf),
			),
			causalgraphedge.RecordedAtLTE(asOf),
		).All(ctx)
		if err != nil {
			return nil, nil, nil, err
		}
		var next []int
		for _, e := range rows {
			edgeMap[e.ID] = e
			if !seenNodeIDs[e.DstNodeID] {
				seenNodeIDs[e.DstNodeID] = true
				next = append(next, e.DstNodeID)
			}
		}
		frontier = next
	}

	allNodeIDs := make([]int, 0, len(seenNodeIDs))
	for id := range seenNodeIDs {
		allNodeIDs = append(allNodeIDs, id)
	}
	nodeRows, err := r.client.CausalGraphNode.Query().Where(
		causalgraphnode.IDIn(allNodeIDs...),
		causalgraphnode.ValidFromLTE(asOf),
		causalgraphnode.Or(
			causalgraphnode.ValidToIsNil(),
			causalgraphnode.ValidToGT(asOf),
		),
	).All(ctx)
	if err != nil {
		return nil, nil, nil, err
	}

	nodes := make([]biz.CausalNode, 0, len(nodeRows))
	nodeByID := make(map[int]biz.CausalNode, len(nodeRows))
	for _, nr := range nodeRows {
		cn := toCausalNode(nr)
		nodes = append(nodes, cn)
		nodeByID[cn.ID] = cn
	}

	edges := make([]biz.CausalEdge, 0, len(edgeMap))
	for _, er := range edgeMap {
		src, okS := nodeByID[er.SrcNodeID]
		dst, okD := nodeByID[er.DstNodeID]
		if !okS || !okD {
			continue
		}
		ce := toCausalEdge(er)
		ce.SrcKey, ce.SrcName = src.NodeKey, src.Name
		ce.DstKey, ce.DstName = dst.NodeKey, dst.Name
		edges = append(edges, ce)
	}

	hits := biz.TraverseBiTemporalGraph(nodes, edges, rootIDs, baseMagnitude, initialPolarity, maxHops, asOf)
	return nodes, edges, hits, nil
}

// OverrideCausalEdge records a human override bi-temporally so historical PIT queries
// (as_of < now) never experience lookahead leakage from later human edits.
//   - Disable=true: closes the existing row with valid_to = now.
//   - Non-disable override when row.ValidFrom != now: inside a transaction, closes the prior
//     edge at valid_to = now (preserving its historical attributes) and inserts a new version
//     with valid_from = now, recorded_at = now, source = "human".
//   - Non-disable override when row.ValidFrom == now: updates that same-instant version in place.
func (r *repo) OverrideCausalEdge(ctx context.Context, edgeID int, in biz.EdgeOverrideInput, now time.Time) (*biz.CausalEdge, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return nil, err
	}
	row, err := tx.CausalGraphEdge.Get(ctx, edgeID)
	if ent.IsNotFound(err) {
		_ = tx.Rollback()
		return nil, biz.ErrNotFound
	}
	if err != nil {
		return nil, rollback(tx, err)
	}

	var result *ent.CausalGraphEdge
	switch {
	case in.Disable:
		saved, uerr := tx.CausalGraphEdge.UpdateOneID(row.ID).
			SetValidTo(now).
			Save(ctx)
		if uerr != nil {
			return nil, rollback(tx, uerr)
		}
		result = saved

	case row.ValidFrom.Equal(now):
		upd := tx.CausalGraphEdge.UpdateOneID(row.ID).
			SetSource("human").
			SetRecordedAt(now)
		if in.Weight != nil {
			upd.SetWeight(*in.Weight)
		}
		if in.Polarity != nil {
			upd.SetPolarity(*in.Polarity)
		}
		if in.Confidence != nil {
			upd.SetConfidence(*in.Confidence)
		}
		if in.LagDays != nil {
			upd.SetLagDays(*in.LagDays)
		}
		if in.ValidTo != nil {
			upd.SetValidTo(*in.ValidTo)
		}
		saved, uerr := upd.Save(ctx)
		if uerr != nil {
			return nil, rollback(tx, uerr)
		}
		result = saved

	default:
		// Close prior version bi-temporally without mutating its historical weight/polarity/source.
		if err := tx.CausalGraphEdge.UpdateOneID(row.ID).
			SetValidTo(now).
			Exec(ctx); err != nil {
			return nil, rollback(tx, err)
		}
		weight := row.Weight
		if in.Weight != nil {
			weight = *in.Weight
		}
		polarity := row.Polarity
		if in.Polarity != nil {
			polarity = *in.Polarity
		}
		conf := row.Confidence
		if in.Confidence != nil {
			v := *in.Confidence
			conf = &v
		}
		lag := row.LagDays
		if in.LagDays != nil {
			v := *in.LagDays
			lag = &v
		}
		create := tx.CausalGraphEdge.Create().
			SetSrcNodeID(row.SrcNodeID).
			SetDstNodeID(row.DstNodeID).
			SetRelationType(row.RelationType).
			SetPolarity(polarity).
			SetWeight(weight).
			SetNillableLagDays(lag).
			SetSource("human").
			SetNillableConfidence(conf).
			SetValidFrom(now).
			SetNillableValidTo(in.ValidTo).
			SetRecordedAt(now)
		saved, cerr := create.Save(ctx)
		if cerr != nil {
			return nil, rollback(tx, cerr)
		}
		result = saved
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	enriched, err := r.enrichEdgeNodes(ctx, []*ent.CausalGraphEdge{result})
	if err != nil || len(enriched) == 0 {
		ce := toCausalEdge(result)
		return &ce, err
	}
	return &enriched[0], nil
}

func (r *repo) SavePropagationHits(ctx context.Context, profileID int, hits []biz.PropagationHit) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return err
	}
	if _, err := tx.EventPropagationHit.Delete().
		Where(eventpropagationhit.ProfileIDEQ(profileID)).
		Exec(ctx); err != nil {
		return rollback(tx, err)
	}
	if len(hits) > 0 {
		builders := make([]*ent.EventPropagationHitCreate, 0, len(hits))
		for _, h := range hits {
			pathJSON := make([]map[string]any, 0, len(h.CausalPath))
			for _, step := range h.CausalPath {
				m := map[string]any{
					"edge_id":       step.EdgeID,
					"src_node_id":   step.SrcNodeID,
					"src_key":       step.SrcKey,
					"src_name":      step.SrcName,
					"dst_node_id":   step.DstNodeID,
					"dst_key":       step.DstKey,
					"dst_name":      step.DstName,
					"relation_type": step.RelationType,
					"polarity":      step.Polarity,
					"weight":        step.Weight,
				}
				if step.LagDays != nil {
					m["lag_days"] = *step.LagDays
				}
				pathJSON = append(pathJSON, m)
			}
			b := tx.EventPropagationHit.Create().
				SetProfileID(profileID).
				SetTargetNodeID(h.TargetNodeID).
				SetHopCount(h.HopCount).
				SetDirection(h.Direction).
				SetPropagatedScore(h.PropagatedScore).
				SetCausalPath(pathJSON).
				SetNillableHistCarT1(h.HistCarT1).
				SetNillableHistCarT5(h.HistCarT5).
				SetNillableHistCarT20(h.HistCarT20).
				SetNillableHistWinRate(h.HistWinRate).
				SetHistSampleN(h.HistSampleN)
			builders = append(builders, b)
		}
		if err := tx.EventPropagationHit.CreateBulk(builders...).Exec(ctx); err != nil {
			return rollback(tx, err)
		}
	}
	return tx.Commit()
}

func (r *repo) ListPropagationHits(ctx context.Context, profileID int) ([]biz.PropagationHit, error) {
	rows, err := r.client.EventPropagationHit.Query().
		Where(eventpropagationhit.ProfileIDEQ(profileID)).
		Order(eventpropagationhit.ByPropagatedScore(sql.OrderDesc()), eventpropagationhit.ByHopCount()).
		All(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return []biz.PropagationHit{}, nil
	}
	nodeIDs := make([]int, 0, len(rows))
	for _, row := range rows {
		nodeIDs = append(nodeIDs, row.TargetNodeID)
	}
	nodeRows, err := r.client.CausalGraphNode.Query().
		Where(causalgraphnode.IDIn(nodeIDs...)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	nodeByID := make(map[int]*ent.CausalGraphNode, len(nodeRows))
	for _, nr := range nodeRows {
		nodeByID[nr.ID] = nr
	}

	out := make([]biz.PropagationHit, 0, len(rows))
	for _, row := range rows {
		h := biz.PropagationHit{
			ID:              row.ID,
			ProfileID:       row.ProfileID,
			TargetNodeID:    row.TargetNodeID,
			HopCount:        row.HopCount,
			Direction:       row.Direction,
			PropagatedScore: row.PropagatedScore,
			CausalPath:      parseCausalPath(row.CausalPath),
			HistCarT1:       row.HistCarT1,
			HistCarT5:       row.HistCarT5,
			HistCarT20:      row.HistCarT20,
			HistWinRate:     row.HistWinRate,
			HistSampleN:     row.HistSampleN,
			Insufficient:    row.HistSampleN < biz.MinEventStudySamples,
		}
		if nr := nodeByID[row.TargetNodeID]; nr != nil {
			h.TargetKey = nr.NodeKey
			h.TargetName = nr.Name
			h.TargetType = nr.NodeType
		}
		out = append(out, h)
	}
	return out, nil
}

// QuerySimilarEventSamples retrieves historical event study samples via pgvector cosine similarity
// (when embedding is provided) with automatic taxonomy_code fallback, strictly excluding excludeProfileID.
func (r *repo) QuerySimilarEventSamples(
	ctx context.Context,
	taxonomyCode string,
	embedding pgext.Vector,
	targetNodeID int,
	excludeProfileID int,
	limit int,
) ([]biz.EventStudySample, error) {
	if limit <= 0 {
		limit = 20
	}
	var profileIDs []int
	if len(embedding) > 0 {
		v, err := embedding.Value()
		if err == nil {
			distance := func(s *sql.Selector) {
				s.OrderExpr(sql.ExprFunc(func(b *sql.Builder) {
					b.Ident(s.C(eventimpactprofile.FieldEmbedding)).WriteString(" <=> ").Arg(v).WriteString("::vector")
				}))
			}
			pq := r.client.EventImpactProfile.Query().
				Where(eventimpactprofile.EmbeddingNotNil())
			if excludeProfileID > 0 {
				pq.Where(eventimpactprofile.IDNEQ(excludeProfileID))
			}
			ids, qerr := pq.Order(distance, eventimpactprofile.ByID()).
				Limit(limit).
				IDs(ctx)
			if qerr == nil && len(ids) > 0 {
				profileIDs = ids
			}
		}
	}
	if len(profileIDs) == 0 && strings.TrimSpace(taxonomyCode) != "" {
		pq := r.client.EventImpactProfile.Query().
			Where(eventimpactprofile.TaxonomyCodeEQ(strings.ToUpper(strings.TrimSpace(taxonomyCode))))
		if excludeProfileID > 0 {
			pq.Where(eventimpactprofile.IDNEQ(excludeProfileID))
		}
		ids, err := pq.Order(eventimpactprofile.ByCreatedAt(sql.OrderDesc())).
			Limit(limit).
			IDs(ctx)
		if err != nil {
			return nil, err
		}
		profileIDs = ids
	}
	if len(profileIDs) == 0 {
		return nil, nil
	}

	hq := r.client.EventPropagationHit.Query().
		Where(eventpropagationhit.ProfileIDIn(profileIDs...))
	if excludeProfileID > 0 {
		hq.Where(eventpropagationhit.ProfileIDNEQ(excludeProfileID))
	}
	if targetNodeID > 0 {
		hq.Where(eventpropagationhit.TargetNodeIDEQ(targetNodeID))
	}
	hits, err := hq.All(ctx)
	if err != nil {
		return nil, err
	}

	samples := make([]biz.EventStudySample, 0, len(hits))
	for _, h := range hits {
		if h.HistCarT1 == nil && h.HistCarT5 == nil && h.HistCarT20 == nil {
			continue
		}
		samples = append(samples, biz.EventStudySample{
			ProfileID: h.ProfileID,
			CarT1:     h.HistCarT1,
			CarT5:     h.HistCarT5,
			CarT20:    h.HistCarT20,
			Direction: h.Direction,
		})
	}
	return samples, nil
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func (r *repo) enrichEdgeNodes(ctx context.Context, rows []*ent.CausalGraphEdge) ([]biz.CausalEdge, error) {
	if len(rows) == 0 {
		return []biz.CausalEdge{}, nil
	}
	idSet := make(map[int]bool, len(rows)*2)
	ids := make([]int, 0, len(rows)*2)
	for _, e := range rows {
		if !idSet[e.SrcNodeID] {
			idSet[e.SrcNodeID] = true
			ids = append(ids, e.SrcNodeID)
		}
		if !idSet[e.DstNodeID] {
			idSet[e.DstNodeID] = true
			ids = append(ids, e.DstNodeID)
		}
	}
	nodeRows, err := r.client.CausalGraphNode.Query().
		Where(causalgraphnode.IDIn(ids...)).
		Select(causalgraphnode.FieldID, causalgraphnode.FieldNodeKey, causalgraphnode.FieldName).
		All(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int]*ent.CausalGraphNode, len(nodeRows))
	for _, nr := range nodeRows {
		byID[nr.ID] = nr
	}
	out := make([]biz.CausalEdge, 0, len(rows))
	for _, e := range rows {
		ce := toCausalEdge(e)
		if s := byID[e.SrcNodeID]; s != nil {
			ce.SrcKey, ce.SrcName = s.NodeKey, s.Name
		}
		if d := byID[e.DstNodeID]; d != nil {
			ce.DstKey, ce.DstName = d.NodeKey, d.Name
		}
		out = append(out, ce)
	}
	return out, nil
}

func toCausalNode(row *ent.CausalGraphNode) biz.CausalNode {
	n := biz.CausalNode{
		ID:        row.ID,
		NodeKey:   row.NodeKey,
		NodeType:  row.NodeType,
		Name:      row.Name,
		Aliases:   row.Aliases,
		ValidFrom: row.ValidFrom,
		ValidTo:   row.ValidTo,
	}
	if row.Embedding != nil {
		n.Embedding = *row.Embedding
	}
	return n
}

func toCausalEdge(row *ent.CausalGraphEdge) biz.CausalEdge {
	return biz.CausalEdge{
		ID:           row.ID,
		SrcNodeID:    row.SrcNodeID,
		DstNodeID:    row.DstNodeID,
		RelationType: row.RelationType,
		Polarity:     row.Polarity,
		Weight:       row.Weight,
		LagDays:      row.LagDays,
		Source:       row.Source,
		Confidence:   row.Confidence,
		ValidFrom:    row.ValidFrom,
		ValidTo:      row.ValidTo,
		RecordedAt:   row.RecordedAt,
	}
}

func parseCausalPath(raw []map[string]any) []biz.CausalPathStep {
	if len(raw) == 0 {
		return nil
	}
	out := make([]biz.CausalPathStep, 0, len(raw))
	for _, m := range raw {
		step := biz.CausalPathStep{
			EdgeID:       asInt(m["edge_id"]),
			SrcNodeID:    asInt(m["src_node_id"]),
			SrcKey:       asString(m["src_key"]),
			SrcName:      asString(m["src_name"]),
			DstNodeID:    asInt(m["dst_node_id"]),
			DstKey:       asString(m["dst_key"]),
			DstName:      asString(m["dst_name"]),
			RelationType: asString(m["relation_type"]),
			Polarity:     int8(asInt(m["polarity"])),
			Weight:       asFloat(m["weight"]),
		}
		if v, ok := m["lag_days"]; ok && v != nil {
			ld := asInt(v)
			step.LagDays = &ld
		}
		out = append(out, step)
	}
	return out
}

func asInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	default:
		return 0
	}
}

func asFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	default:
		return 0
	}
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
