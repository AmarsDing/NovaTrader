package data

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"server/app/brain/internal/biz"
	"server/ent"
	"server/ent/brainruncheckpoint"

	entsql "entgo.io/ent/dialect/sql"
)

type checkpointRepo struct {
	db *ent.Client
}

// NewCheckpointRepo 返回基于 PostgreSQL + ent (brain_run_checkpoint) 的检查点仓储。
func NewCheckpointRepo(db *ent.Client) biz.CheckpointRepo {
	return &checkpointRepo{db: db}
}

func (r *checkpointRepo) Upsert(ctx context.Context, cp *biz.RunCheckpoint) error {
	if cp == nil {
		return fmt.Errorf("checkpoint: nil")
	}
	stages, err := toMapSlice(cp.CompletedStages)
	if err != nil {
		return fmt.Errorf("checkpoint: marshal completed_stages: %w", err)
	}
	missing, err := toMapSlice(cp.MissingTasks)
	if err != nil {
		return fmt.Errorf("checkpoint: marshal missing_tasks: %w", err)
	}
	checks, err := toMapSlice(cp.ValidatorChecks)
	if err != nil {
		return fmt.Errorf("checkpoint: marshal validator_checks: %w", err)
	}
	usageMap, err := encodeTokenUsage(cp)
	if err != nil {
		return fmt.Errorf("checkpoint: marshal token_usage: %w", err)
	}
	now := cp.UpdatedAt
	if now.IsZero() {
		now = time.Now()
	}
	return r.db.BrainRunCheckpoint.Create().
		SetThreadID(clip(cp.ThreadID, 64)).
		SetSymbol(clip(cp.Symbol, 16)).
		SetMode(clip(string(cp.Mode), 16)).
		SetStatus(clip(cp.Status, 16)).
		SetCompletedStages(stages).
		SetMissingTasks(missing).
		SetValidatorChecks(checks).
		SetTokenUsage(usageMap).
		SetUpdatedAt(now).
		OnConflictColumns(brainruncheckpoint.FieldThreadID).
		UpdateNewValues().
		Exec(ctx)
}

func (r *checkpointRepo) Get(ctx context.Context, threadID string) (*biz.RunCheckpoint, error) {
	row, err := r.db.BrainRunCheckpoint.Query().
		Where(brainruncheckpoint.ThreadIDEQ(threadID)).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, fmt.Errorf("%w: checkpoint %s", biz.ErrNotFound, threadID)
	}
	if err != nil {
		return nil, err
	}
	return entToCheckpoint(row)
}

func (r *checkpointRepo) ListUnfinished(ctx context.Context, limit int) ([]*biz.RunCheckpoint, error) {
	return r.list(ctx, limit, biz.StatusRunning, biz.StatusPaused)
}

func (r *checkpointRepo) ListRecent(ctx context.Context, limit int) ([]*biz.RunCheckpoint, error) {
	return r.list(ctx, limit, biz.StatusRunning, biz.StatusPaused, biz.StatusDone)
}

func (r *checkpointRepo) list(ctx context.Context, limit int, statuses ...string) ([]*biz.RunCheckpoint, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := r.db.BrainRunCheckpoint.Query().
		Where(brainruncheckpoint.StatusIn(statuses...)).
		Order(brainruncheckpoint.ByUpdatedAt(entsql.OrderDesc()), brainruncheckpoint.ByThreadID()).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.RunCheckpoint, 0, len(rows))
	for _, row := range rows {
		cp, err := entToCheckpoint(row)
		if err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	return out, nil
}

func (r *checkpointRepo) UpdateStatus(ctx context.Context, threadID, status string) error {
	n, err := r.db.BrainRunCheckpoint.Update().
		Where(brainruncheckpoint.ThreadIDEQ(threadID)).
		SetStatus(clip(status, 16)).
		SetUpdatedAt(time.Now()).
		Save(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: checkpoint %s", biz.ErrNotFound, threadID)
	}
	return nil
}

func entToCheckpoint(row *ent.BrainRunCheckpoint) (*biz.RunCheckpoint, error) {
	cp := &biz.RunCheckpoint{
		ThreadID:  row.ThreadID,
		Symbol:    row.Symbol,
		Mode:      biz.ComputeMode(row.Mode),
		Status:    row.Status,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
	if len(row.CompletedStages) > 0 {
		if err := remarshal(row.CompletedStages, &cp.CompletedStages); err != nil {
			return nil, err
		}
	}
	if len(row.MissingTasks) > 0 {
		if err := remarshal(row.MissingTasks, &cp.MissingTasks); err != nil {
			return nil, err
		}
	}
	if len(row.ValidatorChecks) > 0 {
		if err := remarshal(row.ValidatorChecks, &cp.ValidatorChecks); err != nil {
			return nil, err
		}
	}
	if len(row.TokenUsage) > 0 {
		if err := decodeTokenUsage(row.TokenUsage, cp); err != nil {
			return nil, err
		}
	}
	return cp, nil
}

func encodeTokenUsage(cp *biz.RunCheckpoint) (map[string]any, error) {
	var m map[string]any
	if err := remarshal(cp.TokenUsage, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]any{}
	}
	if cp.Kind != "" {
		m["_kind"] = cp.Kind
	}
	if len(cp.RequestMeta) > 0 {
		m["_request_meta"] = cp.RequestMeta
	}
	return m, nil
}

func decodeTokenUsage(raw map[string]any, cp *biz.RunCheckpoint) error {
	if k, ok := raw["_kind"].(string); ok {
		cp.Kind = k
	}
	if rm, ok := raw["_request_meta"].(map[string]any); ok {
		cp.RequestMeta = rm
	}
	return remarshal(raw, &cp.TokenUsage)
}

func toMapSlice(v any) ([]map[string]any, error) {
	if v == nil {
		return []map[string]any{}, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if string(b) == "null" {
		return []map[string]any{}, nil
	}
	var out []map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func remarshal(in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}
