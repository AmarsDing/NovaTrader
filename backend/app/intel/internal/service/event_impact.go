package service

import (
	"context"
	"time"

	"server/app/intel/internal/biz"
)

// ListNarratives returns narrative threads with 5-stage lifecycle & Bayesian posterior probabilities.
func (s *IntelService) ListNarratives(ctx context.Context, f biz.NarrativeFilter) ([]biz.NarrativeThread, error) {
	rows, err := s.uc.ListNarratives(ctx, f)
	if err != nil {
		return nil, mapErr(err)
	}
	return rows, nil
}

// GetEventImpact returns the 9D impact profile, real-time decay, narrative thread,
// 1-3 hop causal propagation hits, and historical Event Study CAR stats.
func (s *IntelService) GetEventImpact(ctx context.Context, ref biz.EventRef, asOf time.Time) (*biz.EventImpactProfile, error) {
	prof, err := s.uc.GetEventImpactRef(ctx, ref, asOf)
	if err != nil {
		return nil, mapErr(err)
	}
	return prof, nil
}

// AnalyzeEvent runs the 9D Event Impact + Narrative Thread + Causal Propagation pipeline.
func (s *IntelService) AnalyzeEvent(ctx context.Context, in biz.EventAnalyzeInput) (*biz.EventImpactProfile, error) {
	prof, err := s.uc.AnalyzeAndPersistEvent(ctx, in)
	if err != nil {
		return nil, mapErr(err)
	}
	return prof, nil
}

// CalibrateEvent applies human calibration to an event's 9D profile.
func (s *IntelService) CalibrateEvent(ctx context.Context, id int, in biz.EventCalibrationInput) (*biz.EventImpactProfile, error) {
	prof, err := s.uc.CalibrateEventImpact(ctx, id, in)
	if err != nil {
		return nil, mapErr(err)
	}
	return prof, nil
}

// QueryCausalGraph queries the bi-temporal causal graph or 1-3 hop propagation subgraph.
func (s *IntelService) QueryCausalGraph(ctx context.Context, q biz.CausalGraphQuery) (*biz.CausalGraphResponse, error) {
	resp, err := s.uc.QueryCausalGraph(ctx, q)
	if err != nil {
		return nil, mapErr(err)
	}
	return resp, nil
}

// SeedCausalGraph idempotently upserts the curated macro/geo/commodity + Shenwan L2 seed graph.
func (s *IntelService) SeedCausalGraph(ctx context.Context) (biz.SeedGraphResult, error) {
	res, err := s.uc.EnsureSeedCausalGraph(ctx)
	if err != nil {
		return biz.SeedGraphResult{}, mapErr(err)
	}
	return res, nil
}

// OverrideCausalEdge applies human override to a causal graph edge.
func (s *IntelService) OverrideCausalEdge(ctx context.Context, edgeID int, in biz.EdgeOverrideInput) (*biz.CausalEdge, error) {
	edge, err := s.uc.OverrideCausalEdge(ctx, edgeID, in)
	if err != nil {
		return nil, mapErr(err)
	}
	return edge, nil
}

// ListPolicyDiffs returns recent policy semantic diff records.
func (s *IntelService) ListPolicyDiffs(ctx context.Context, limit int) ([]biz.PolicyDiffRecord, error) {
	rows, err := s.uc.ListPolicyDiffs(ctx, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	return rows, nil
}

// RunPolicyDiff computes and optionally persists a sentence-level policy semantic diff.
func (s *IntelService) RunPolicyDiff(ctx context.Context, in biz.PolicyDiffInput) (*biz.PolicyDiffRecord, error) {
	rec, err := s.uc.RunPolicyDiff(ctx, in)
	if err != nil {
		return nil, mapErr(err)
	}
	return rec, nil
}

// ComputeHoldingShock computes portfolio holdings' exposure to active decayed events & 1-3 hop causal hits.
func (s *IntelService) ComputeHoldingShock(ctx context.Context, book string, asOf time.Time, lookbackHours int) (*biz.HoldingShockReport, error) {
	rep, err := s.uc.ComputeHoldingShock(ctx, book, asOf, lookbackHours)
	if err != nil {
		return nil, mapErr(err)
	}
	return rep, nil
}
