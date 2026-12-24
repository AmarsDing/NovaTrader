package data

import (
	"context"
	"fmt"
	"time"

	"server/app/admin/internal/gateway"
	"server/ent"
	"server/ent/workspaceuserpref"
)

// GetWorkspacePrefs 读取用户工作区云端偏好（workspace_user_prefs 表）。
func (s *AuditStore) GetWorkspacePrefs(ctx context.Context, userID string) (gateway.WorkspacePrefs, bool, error) {
	if !s.Enabled() {
		return gateway.WorkspacePrefs{}, false, fmt.Errorf("database unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	row, err := s.client.WorkspaceUserPref.Query().
		Where(workspaceuserpref.UserIDEQ(userID)).
		Only(ctx)
	if ent.IsNotFound(err) {
		return gateway.WorkspacePrefs{}, false, nil
	}
	if err != nil {
		return gateway.WorkspacePrefs{}, false, err
	}
	return toWorkspacePrefs(row), true, nil
}

// SaveWorkspacePrefs 幂等写入/更新用户工作区云端偏好（按 user_id upsert）。
func (s *AuditStore) SaveWorkspacePrefs(ctx context.Context, prefs gateway.WorkspacePrefs) (gateway.WorkspacePrefs, error) {
	if !s.Enabled() {
		return gateway.WorkspacePrefs{}, fmt.Errorf("database unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	err := s.client.WorkspaceUserPref.Create().
		SetUserID(clip(prefs.UserID, 64)).
		SetDockLayouts(prefs.DockLayouts).
		SetKlineDrawings(prefs.KlineDrawings).
		SetTableColumns(prefs.TableColumns).
		SetPlotConfigs(prefs.PlotConfigs).
		SetUpdatedAt(now).
		OnConflictColumns(workspaceuserpref.FieldUserID).
		UpdateNewValues().
		Exec(ctx)
	if err != nil {
		return gateway.WorkspacePrefs{}, err
	}
	row, err := s.client.WorkspaceUserPref.Query().
		Where(workspaceuserpref.UserIDEQ(clip(prefs.UserID, 64))).
		Only(ctx)
	if err != nil {
		return gateway.WorkspacePrefs{}, err
	}
	return toWorkspacePrefs(row), nil
}

func toWorkspacePrefs(row *ent.WorkspaceUserPref) gateway.WorkspacePrefs {
	return gateway.WorkspacePrefs{
		UserID:        row.UserID,
		DockLayouts:   row.DockLayouts,
		KlineDrawings: row.KlineDrawings,
		TableColumns:  row.TableColumns,
		PlotConfigs:   row.PlotConfigs,
		UpdatedAt:     row.UpdatedAt.UTC().Format(time.RFC3339),
	}
}
