package data

import (
	"context"
	"strings"
	"time"

	"server/app/intel/internal/biz"
	"server/ent"
	"server/ent/eventimpactprofile"
	"server/ent/intelcluster"
	"server/ent/intellink"
	"server/ent/kbchunk"
	"server/ent/narrativethread"
	"server/ent/policydiffrecord"
	"server/ent/position"
	"server/ent/sector"
	"server/ent/sectormember"
	"server/ent/stockbasic"

	"entgo.io/ent/dialect/sql"
)

var (
	_ biz.EventImpactStore  = (*repo)(nil)
	_ biz.PolicyDiffStore   = (*repo)(nil)
	_ biz.HoldingShockStore = (*repo)(nil)
)

// ── Narrative Threads & 9D Event Impact Profiles ─────────────────────────────

func (r *repo) ListNarrativeThreads(ctx context.Context, f biz.NarrativeFilter) ([]biz.NarrativeThread, error) {
	if f.Now.IsZero() {
		f.Now = time.Now()
	}
	// Threads are updated in place. An older version cannot be reconstructed
	// from today's row, so exclude it before ordering and limiting the page.
	q := r.client.NarrativeThread.Query().Where(
		narrativethread.CreatedAtLTE(f.Now), narrativethread.UpdatedAtLTE(f.Now),
	)
	if f.Stage != "" {
		st := biz.NormalizeLifecycleStage(f.Stage)
		if st == biz.StageBudding {
			q.Where(narrativethread.LifecycleStageIn(biz.StageBudding, "emerging"))
		} else {
			q.Where(narrativethread.LifecycleStageEQ(st))
		}
	}
	if f.Taxonomy != "" {
		q.Where(narrativethread.TaxonomyCodeEQ(strings.ToUpper(strings.TrimSpace(f.Taxonomy))))
	}
	if f.ActiveOnly {
		q.Where(narrativethread.Or(
			narrativethread.ActiveUntilIsNil(),
			narrativethread.ActiveUntilGTE(f.Now),
		))
	}
	rows, err := q.Order(narrativethread.ByUpdatedAt(sql.OrderDesc()), narrativethread.ByID(sql.OrderDesc())).
		Limit(f.Limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	stats, err := r.threadEventStats(ctx, ids, f.Now)
	if err != nil {
		return nil, err
	}
	out := make([]biz.NarrativeThread, 0, len(rows))
	for _, row := range rows {
		t := toNarrativeThread(row)
		t.EventCount = stats[row.ID].count
		t.ProfileID = stats[row.ID].profileID
		t.EffectiveImpact = stats[row.ID].impact
		out = append(out, t)
	}
	return out, nil
}

type threadStats struct {
	count, profileID int
	impact           *float64
}

func (r *repo) threadEventStats(ctx context.Context, threadIDs []int, asOf time.Time) (map[int]threadStats, error) {
	out := make(map[int]threadStats, len(threadIDs))
	if len(threadIDs) == 0 {
		return out, nil
	}
	rows, err := r.client.EventImpactProfile.Query().
		Where(eventimpactprofile.ThreadIDIn(threadIDs...), eventimpactprofile.CreatedAtLTE(asOf), eventimpactprofile.UpdatedAtLTE(asOf)).
		Order(eventimpactprofile.ByCreatedAt(sql.OrderDesc()), eventimpactprofile.ByID(sql.OrderDesc())).
		Select(eventimpactprofile.FieldThreadID, eventimpactprofile.FieldID, eventimpactprofile.FieldCreatedAt,
			eventimpactprofile.FieldInitialMagnitude, eventimpactprofile.FieldHorizonType, eventimpactprofile.FieldDecayModel,
			eventimpactprofile.FieldHalfLifeHours, eventimpactprofile.FieldRegimeAtEvent, eventimpactprofile.FieldPricedInRatio).
		All(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.ThreadID != nil {
			s := out[*row.ThreadID]
			if s.count == 0 {
				s.profileID = row.ID
				profile := toEventImpactProfile(row)
				biz.EnrichProfileView(&profile, asOf)
				if profile.CurrentDecay != nil {
					s.impact = &profile.CurrentDecay.EffectiveImpact
				}
			}
			s.count++
			out[*row.ThreadID] = s
		}
	}
	return out, nil
}

func (r *repo) GetNarrativeThread(ctx context.Context, id int) (*biz.NarrativeThread, error) {
	row, err := r.client.NarrativeThread.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, biz.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	cnt, err := r.CountThreadEvents(ctx, id)
	if err != nil {
		return nil, err
	}
	t := toNarrativeThread(row)
	t.EventCount = cnt
	return &t, nil
}

func (r *repo) GetNarrativeThreadByKey(ctx context.Context, threadKey string) (*biz.NarrativeThread, error) {
	key := clip(strings.TrimSpace(threadKey), 128)
	if key == "" {
		return nil, biz.ErrNotFound
	}
	row, err := r.client.NarrativeThread.Query().
		Where(narrativethread.ThreadKeyEQ(key)).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	cnt, err := r.CountThreadEvents(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	t := toNarrativeThread(row)
	t.EventCount = cnt
	return &t, nil
}

func (r *repo) UpsertNarrativeThread(ctx context.Context, t biz.NarrativeThread) (*biz.NarrativeThread, error) {
	key := clip(strings.TrimSpace(t.ThreadKey), 128)
	existing, err := r.client.NarrativeThread.Query().
		Where(narrativethread.ThreadKeyEQ(key)).
		Only(ctx)
	if ent.IsNotFound(err) {
		c := r.client.NarrativeThread.Create().
			SetThreadKey(key).
			SetTitle(clip(t.Title, 256)).
			SetTaxonomyCode(clip(t.TaxonomyCode, 64)).
			SetLifecycleStage(biz.NormalizeLifecycleStage(t.LifecycleStage)).
			SetNillableViralVelocity(t.ViralVelocity).
			SetNillablePosteriorProb(t.PosteriorProb).
			SetNillableActiveUntil(t.ActiveUntil)
		row, cerr := c.Save(ctx)
		if cerr != nil {
			return nil, cerr
		}
		out := toNarrativeThread(row)
		return &out, nil
	}
	if err != nil {
		return nil, err
	}
	upd := r.client.NarrativeThread.UpdateOneID(existing.ID).
		SetTitle(clip(t.Title, 256)).
		SetTaxonomyCode(clip(t.TaxonomyCode, 64)).
		SetLifecycleStage(biz.NormalizeLifecycleStage(t.LifecycleStage))
	if t.ViralVelocity != nil {
		upd.SetViralVelocity(*t.ViralVelocity)
	}
	if t.PosteriorProb != nil {
		upd.SetPosteriorProb(*t.PosteriorProb)
	}
	if t.ActiveUntil != nil {
		upd.SetActiveUntil(*t.ActiveUntil)
	}
	row, err := upd.Save(ctx)
	if err != nil {
		return nil, err
	}
	out := toNarrativeThread(row)
	return &out, nil
}

func (r *repo) CountThreadEvents(ctx context.Context, threadID int) (int, error) {
	return r.client.EventImpactProfile.Query().
		Where(eventimpactprofile.ThreadIDEQ(threadID)).
		Count(ctx)
}

func (r *repo) ThreadRecentStats(ctx context.Context, threadID int, now time.Time) (int, int, *float64, *time.Time, error) {
	rows, err := r.client.EventImpactProfile.Query().
		Where(eventimpactprofile.ThreadIDEQ(threadID)).
		Order(eventimpactprofile.ByCreatedAt(sql.OrderDesc())).
		All(ctx)
	if err != nil {
		return 0, 0, nil, nil, err
	}
	t24 := now.Add(-24 * time.Hour)
	t48 := now.Add(-48 * time.Hour)
	var recent24, prev24 int
	var sumPI float64
	var cntPI int
	var lastAt *time.Time

	for i, row := range rows {
		if i == 0 {
			ts := row.CreatedAt
			lastAt = &ts
		}
		if !row.CreatedAt.Before(t24) {
			recent24++
		} else if !row.CreatedAt.Before(t48) {
			prev24++
		}
		if row.PricedInRatio != nil {
			sumPI += *row.PricedInRatio
			cntPI++
		}
	}
	var avgPI *float64
	if cntPI > 0 {
		v := sumPI / float64(cntPI)
		avgPI = &v
	}
	return recent24, prev24, avgPI, lastAt, nil
}

func (r *repo) UpsertEventImpactProfile(ctx context.Context, p biz.EventImpactProfile) (*biz.EventImpactProfile, error) {
	existing, err := r.client.EventImpactProfile.Query().
		Where(eventimpactprofile.ClusterIDEQ(p.ClusterID)).
		Only(ctx)
	if ent.IsNotFound(err) {
		c := r.client.EventImpactProfile.Create().
			SetClusterID(p.ClusterID).
			SetNillableThreadID(p.ThreadID).
			SetTaxonomyCode(clip(p.TaxonomyCode, 64)).
			SetActOrThreat(clip(p.ActOrThreat, 16)).
			SetCredibilityTier(clip(p.CredibilityTier, 8)).
			SetNillableNoveltyScore(p.NoveltyScore).
			SetNillableSurpriseScore(p.SurpriseScore).
			SetMechanisms(p.Mechanisms).
			SetScope(clip(p.Scope, 24)).
			SetHorizonType(clip(p.HorizonType, 24)).
			SetDecayModel(clip(p.DecayModel, 24)).
			SetNillableHalfLifeHours(p.HalfLifeHours).
			SetNillableInitialMagnitude(p.InitialMagnitude).
			SetNillablePreEventCar(p.PreEventCAR).
			SetNillablePricedInRatio(p.PricedInRatio).
			SetRegimeAtEvent(clip(p.RegimeAtEvent, 32)).
			SetHumanVerified(p.HumanVerified)
		if len(p.Embedding) > 0 {
			c.SetEmbedding(p.Embedding)
		}
		if !p.CreatedAt.IsZero() {
			c.SetCreatedAt(p.CreatedAt)
		}
		row, cerr := c.Save(ctx)
		if cerr != nil {
			return nil, cerr
		}
		out := toEventImpactProfile(row)
		return &out, nil
	}
	if err != nil {
		return nil, err
	}

	upd := r.client.EventImpactProfile.UpdateOneID(existing.ID).
		SetTaxonomyCode(clip(p.TaxonomyCode, 64)).
		SetActOrThreat(clip(p.ActOrThreat, 16)).
		SetCredibilityTier(clip(p.CredibilityTier, 8)).
		SetMechanisms(p.Mechanisms).
		SetScope(clip(p.Scope, 24)).
		SetHorizonType(clip(p.HorizonType, 24)).
		SetDecayModel(clip(p.DecayModel, 24)).
		SetRegimeAtEvent(clip(p.RegimeAtEvent, 32)).
		SetHumanVerified(p.HumanVerified)
	if p.ThreadID != nil {
		upd.SetThreadID(*p.ThreadID)
	}
	if p.NoveltyScore != nil {
		upd.SetNoveltyScore(*p.NoveltyScore)
	}
	if p.SurpriseScore != nil {
		upd.SetSurpriseScore(*p.SurpriseScore)
	}
	if p.HalfLifeHours != nil {
		upd.SetHalfLifeHours(*p.HalfLifeHours)
	}
	if p.InitialMagnitude != nil {
		upd.SetInitialMagnitude(*p.InitialMagnitude)
	} else {
		upd.ClearInitialMagnitude() // 重新判断后方向不明，旧分数不能留着
	}
	if p.PreEventCAR != nil {
		upd.SetPreEventCar(*p.PreEventCAR)
	}
	if p.PricedInRatio != nil {
		upd.SetPricedInRatio(*p.PricedInRatio)
	}
	if len(p.Embedding) > 0 {
		upd.SetEmbedding(p.Embedding)
	}
	row, err := upd.Save(ctx)
	if err != nil {
		return nil, err
	}
	out := toEventImpactProfile(row)
	return &out, nil
}

// GetEventImpactByClusterOrID prioritizes cluster_id lookup before falling back to profile id,
// preventing cross-sequence ID collisions between intel_cluster.id and event_impact_profile.id.
func (r *repo) GetEventImpactByClusterOrID(ctx context.Context, id int) (*biz.EventImpactProfile, error) {
	row, err := r.client.EventImpactProfile.Query().
		Where(eventimpactprofile.ClusterIDEQ(id)).
		Only(ctx)
	if ent.IsNotFound(err) {
		row, err = r.client.EventImpactProfile.Query().
			Where(eventimpactprofile.IDEQ(id)).
			Only(ctx)
	}
	if ent.IsNotFound(err) {
		return nil, biz.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := toEventImpactProfile(row)
	return &out, nil
}

// GetEventImpactByProfileID 只按画像主键查，不与簇号混用。
func (r *repo) GetEventImpactByProfileID(ctx context.Context, profileID int) (*biz.EventImpactProfile, error) {
	row, err := r.client.EventImpactProfile.Get(ctx, profileID)
	if ent.IsNotFound(err) {
		return nil, biz.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := toEventImpactProfile(row)
	return &out, nil
}

func (r *repo) ListRecentEventProfiles(ctx context.Context, w biz.ProfileWindow) ([]biz.EventImpactProfile, error) {
	q := r.client.EventImpactProfile.Query()
	if w.LongSince.IsZero() || !w.LongSince.Before(w.Since) {
		q.Where(eventimpactprofile.CreatedAtGTE(w.Since))
	} else {
		q.Where(eventimpactprofile.Or(
			eventimpactprofile.CreatedAtGTE(w.Since),
			eventimpactprofile.And(
				eventimpactprofile.CreatedAtGTE(w.LongSince),
				eventimpactprofile.HorizonTypeIn(biz.HorizonCycle, biz.HorizonStructural),
			),
		))
	}
	if !w.Until.IsZero() {
		q.Where(eventimpactprofile.CreatedAtLTE(w.Until), eventimpactprofile.UpdatedAtLTE(w.Until))
	}
	limit := w.Limit
	if limit <= 0 {
		limit = 100
	}
	rows, err := q.
		Order(eventimpactprofile.ByCreatedAt(sql.OrderDesc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	clusterIDs := make([]int, 0, len(rows))
	for _, row := range rows {
		clusterIDs = append(clusterIDs, row.ClusterID)
	}
	titles := map[int]string{}
	if len(clusterIDs) > 0 {
		query := r.client.IntelCluster.Query().Where(intelcluster.IDIn(clusterIDs...))
		if !w.Until.IsZero() {
			query.Where(intelcluster.LastSeenLTE(w.Until))
		}
		if clusters, cerr := query.
			Select(intelcluster.FieldID, intelcluster.FieldTitle).
			All(ctx); cerr == nil {
			for _, c := range clusters {
				titles[c.ID] = c.Title
			}
		}
	}
	out := make([]biz.EventImpactProfile, 0, len(rows))
	for _, row := range rows {
		p := toEventImpactProfile(row)
		p.Title = titles[row.ClusterID]
		out = append(out, p)
	}
	return out, nil
}

func (r *repo) GetClusterMeta(ctx context.Context, clusterID int) (string, string, string, float64, int, time.Time, error) {
	cl, err := r.client.IntelCluster.Get(ctx, clusterID)
	if ent.IsNotFound(err) {
		return "", "", "", 0, 0, time.Time{}, biz.ErrNotFound
	}
	if err != nil {
		return "", "", "", 0, 0, time.Time{}, err
	}
	source := ""
	if cl.HeadNewsID != nil {
		if news, nerr := r.client.NewsSentiment.Get(ctx, *cl.HeadNewsID); nerr == nil {
			source = deref(news.Source)
		}
	}
	return cl.Title, cl.Kind, source, cl.SentimentScore, cl.Importance, cl.FirstSeen, nil
}

// ── Policy Semantic Diff Storage ─────────────────────────────────────────────

func (r *repo) SavePolicyDiff(ctx context.Context, rec biz.PolicyDiffRecord) (*biz.PolicyDiffRecord, error) {
	q := r.client.PolicyDiffRecord.Query().Where(policydiffrecord.SourceDocIDEQ(rec.SourceDocID))
	if rec.PrevDocID != nil {
		q.Where(policydiffrecord.PrevDocIDEQ(*rec.PrevDocID))
	} else {
		q.Where(policydiffrecord.PrevDocIDIsNil())
	}
	existing, err := q.First(ctx)
	if ent.IsNotFound(err) {
		c := r.client.PolicyDiffRecord.Create().
			SetSourceDocID(rec.SourceDocID).
			SetNillablePrevDocID(rec.PrevDocID).
			SetNillableHawkishDovishDelta(rec.HawkishDovishDelta).
			SetAddedPhrases(rec.AddedPhrases).
			SetRemovedPhrases(rec.RemovedPhrases).
			SetPathSurpriseNote(rec.PathSurpriseNote)
		row, cerr := c.Save(ctx)
		if cerr != nil {
			return nil, cerr
		}
		out := toPolicyDiffRecord(row)
		return &out, nil
	}
	if err != nil {
		return nil, err
	}
	upd := r.client.PolicyDiffRecord.UpdateOneID(existing.ID).
		SetAddedPhrases(rec.AddedPhrases).
		SetRemovedPhrases(rec.RemovedPhrases).
		SetPathSurpriseNote(rec.PathSurpriseNote)
	if rec.HawkishDovishDelta != nil {
		upd.SetHawkishDovishDelta(*rec.HawkishDovishDelta)
	} else {
		upd.ClearHawkishDovishDelta()
	}
	row, err := upd.Save(ctx)
	if err != nil {
		return nil, err
	}
	out := toPolicyDiffRecord(row)
	return &out, nil
}

func (r *repo) ListPolicyDiffs(ctx context.Context, limit int) ([]biz.PolicyDiffRecord, error) {
	rows, err := r.client.PolicyDiffRecord.Query().
		Order(policydiffrecord.ByCreatedAt(sql.OrderDesc()), policydiffrecord.ByID(sql.OrderDesc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.PolicyDiffRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, toPolicyDiffRecord(row))
	}
	return out, nil
}

func (r *repo) LoadKBDocumentText(ctx context.Context, docID int) (string, error) {
	chunks, err := r.client.KbChunk.Query().
		Where(kbchunk.DocIDEQ(docID)).
		Order(kbchunk.BySeq()).
		All(ctx)
	if err != nil {
		return "", err
	}
	if len(chunks) == 0 {
		return "", biz.ErrNotFound
	}
	var b strings.Builder
	for i, ch := range chunks {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(ch.Content)
	}
	return b.String(), nil
}

// ── Holding Shock Data Access ────────────────────────────────────────────────

func (r *repo) ListOpenPositions(ctx context.Context, book string) ([]biz.HoldingPosition, error) {
	q := r.client.Position.Query().Where(position.QuantityGT(0))
	if book != "" && book != "all" {
		q.Where(position.BookEQ(book))
	}
	rows, err := q.Order(position.BySymbol()).All(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return []biz.HoldingPosition{}, nil
	}

	syms := make([]string, 0, len(rows))
	seenSym := map[string]bool{}
	for _, row := range rows {
		if !seenSym[row.Symbol] {
			seenSym[row.Symbol] = true
			syms = append(syms, row.Symbol)
		}
	}

	// Lookup stock names & concept/industry metadata from stock_basic.
	stockNames := map[string]string{}
	stockSectors := map[string][]string{}
	if basics, berr := r.client.StockBasic.Query().
		Where(stockbasic.StockCodeIn(syms...)).
		All(ctx); berr == nil {
		for _, sb := range basics {
			stockNames[sb.StockCode] = sb.StockName
			if sb.Industry != nil && strings.TrimSpace(*sb.Industry) != "" {
				stockSectors[sb.StockCode] = append(stockSectors[sb.StockCode], strings.TrimSpace(*sb.Industry))
			}
			for _, c := range splitConcepts(deref(sb.Concept)) {
				if t := strings.TrimSpace(c); t != "" {
					stockSectors[sb.StockCode] = append(stockSectors[sb.StockCode], t)
				}
			}
		}
	}

	// Lookup active sector_member -> sector name mappings.
	if members, merr := r.client.SectorMember.Query().
		Where(sectormember.SymbolIn(syms...), sectormember.OutDateIsNil()).
		All(ctx); merr == nil && len(members) > 0 {
		secCodes := make([]string, 0, len(members))
		seenSec := map[string]bool{}
		for _, m := range members {
			if !seenSec[m.SectorCode] {
				seenSec[m.SectorCode] = true
				secCodes = append(secCodes, m.SectorCode)
			}
		}
		secNames := map[string]string{}
		if secs, serr := r.client.Sector.Query().
			Where(sector.CodeIn(secCodes...)).
			All(ctx); serr == nil {
			for _, s := range secs {
				secNames[s.Code] = s.Name
			}
		}
		for _, m := range members {
			if nm := secNames[m.SectorCode]; nm != "" {
				stockSectors[m.Symbol] = append(stockSectors[m.Symbol], nm)
			} else {
				stockSectors[m.Symbol] = append(stockSectors[m.Symbol], m.SectorCode)
			}
		}
	}

	out := make([]biz.HoldingPosition, 0, len(rows))
	for _, row := range rows {
		out = append(out, biz.HoldingPosition{
			Book:         row.Book,
			Symbol:       row.Symbol,
			Name:         stockNames[row.Symbol],
			Quantity:     row.Quantity,
			Available:    row.Available,
			AvgCost:      row.AvgCost,
			CurrentPrice: row.CurrentPrice,
			Sectors:      stockSectors[row.Symbol],
		})
	}
	return out, nil
}

func (r *repo) ListDirectClusterLinks(ctx context.Context, clusterIDs []int) (map[int][]string, error) {
	out := make(map[int][]string, len(clusterIDs))
	if len(clusterIDs) == 0 {
		return out, nil
	}
	rows, err := r.client.IntelLink.Query().
		Where(intellink.ClusterIDIn(clusterIDs...), intellink.TargetTypeEQ(biz.TargetStock)).
		Select(intellink.FieldClusterID, intellink.FieldTarget).
		All(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ClusterID] = append(out[row.ClusterID], row.Target)
	}
	return out, nil
}

// ── Entity Converters ────────────────────────────────────────────────────────

func toNarrativeThread(row *ent.NarrativeThread) biz.NarrativeThread {
	return biz.NarrativeThread{
		ID:             row.ID,
		ThreadKey:      row.ThreadKey,
		Title:          row.Title,
		TaxonomyCode:   row.TaxonomyCode,
		LifecycleStage: biz.NormalizeLifecycleStage(row.LifecycleStage),
		ViralVelocity:  row.ViralVelocity,
		PosteriorProb:  row.PosteriorProb,
		ActiveUntil:    row.ActiveUntil,
		CreatedAt:      row.CreatedAt,
		UpdatedAt:      row.UpdatedAt,
	}
}

func toEventImpactProfile(row *ent.EventImpactProfile) biz.EventImpactProfile {
	out := biz.EventImpactProfile{
		ID:               row.ID,
		ClusterID:        row.ClusterID,
		ThreadID:         row.ThreadID,
		TaxonomyCode:     row.TaxonomyCode,
		ActOrThreat:      row.ActOrThreat,
		CredibilityTier:  row.CredibilityTier,
		NoveltyScore:     row.NoveltyScore,
		SurpriseScore:    row.SurpriseScore,
		Mechanisms:       row.Mechanisms,
		Scope:            row.Scope,
		HorizonType:      row.HorizonType,
		DecayModel:       row.DecayModel,
		HalfLifeHours:    row.HalfLifeHours,
		InitialMagnitude: row.InitialMagnitude,
		PreEventCAR:      row.PreEventCar,
		PricedInRatio:    row.PricedInRatio,
		RegimeAtEvent:    row.RegimeAtEvent,
		HumanVerified:    row.HumanVerified,
		CreatedAt:        row.CreatedAt,
		UpdatedAt:        row.UpdatedAt,
	}
	if row.Embedding != nil {
		out.Embedding = *row.Embedding
	}
	return out
}

func toPolicyDiffRecord(row *ent.PolicyDiffRecord) biz.PolicyDiffRecord {
	added := row.AddedPhrases
	if added == nil {
		added = []string{}
	}
	removed := row.RemovedPhrases
	if removed == nil {
		removed = []string{}
	}
	return biz.PolicyDiffRecord{
		ID:                 row.ID,
		SourceDocID:        row.SourceDocID,
		PrevDocID:          row.PrevDocID,
		HawkishDovishDelta: row.HawkishDovishDelta,
		AddedPhrases:       added,
		RemovedPhrases:     removed,
		PathSurpriseNote:   row.PathSurpriseNote,
		CreatedAt:          row.CreatedAt,
	}
}
