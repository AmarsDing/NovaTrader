package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

// WorkspacePrefs 对应 workspace_user_prefs 表：按登录用户持久化工作区云端偏好。
type WorkspacePrefs struct {
	UserID        string         `json:"user_id"`
	DockLayouts   map[string]any `json:"dock_layouts,omitempty"`
	KlineDrawings map[string]any `json:"kline_drawings,omitempty"`
	TableColumns  map[string]any `json:"table_columns,omitempty"`
	PlotConfigs   map[string]any `json:"plot_configs,omitempty"`
	UpdatedAt     string         `json:"updated_at,omitempty"`
}

// WorkspacePrefStore 由 data.AuditStore 实现；通过接口断言接入 Gate，保持构造兼容。
type WorkspacePrefStore interface {
	GetWorkspacePrefs(ctx context.Context, userID string) (WorkspacePrefs, bool, error)
	SaveWorkspacePrefs(ctx context.Context, prefs WorkspacePrefs) (WorkspacePrefs, error)
}

const maxWorkspacePrefsBytes = 2 << 20 // 2 MiB

func (g *Gate) workspacePrefStore() WorkspacePrefStore {
	if g.WorkspacePrefs != nil {
		return g.WorkspacePrefs
	}
	if store, ok := g.Audit.(WorkspacePrefStore); ok && store != nil {
		return store
	}
	return nil
}

// workspacePrefs 处理 GET/PUT /api/workspace/prefs。
// 作用域严格绑定登录用户（principal.Name），不跨用户读写。
func (g *Gate) workspacePrefs(w http.ResponseWriter, r *http.Request) {
	principal, ok := g.principal(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "未登录")
		return
	}
	store := g.workspacePrefStore()
	if store == nil {
		writeErr(w, http.StatusServiceUnavailable, "工作区偏好存储未启用")
		return
	}
	switch r.Method {
	case http.MethodGet:
		prefs, found, err := store.GetWorkspacePrefs(r.Context(), principal.Name)
		if err != nil {
			writeErr(w, http.StatusServiceUnavailable, "工作区偏好读取失败")
			return
		}
		if !found {
			writeJSON(w, http.StatusOK, map[string]any{
				"user_id":        principal.Name,
				"found":          false,
				"dock_layouts":   map[string]any{},
				"kline_drawings": map[string]any{},
				"table_columns":  map[string]any{},
				"plot_configs":   map[string]any{},
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"user_id":        prefs.UserID,
			"found":          true,
			"dock_layouts":   nonNilMap(prefs.DockLayouts),
			"kline_drawings": nonNilMap(prefs.KlineDrawings),
			"table_columns":  nonNilMap(prefs.TableColumns),
			"plot_configs":   nonNilMap(prefs.PlotConfigs),
			"updated_at":     prefs.UpdatedAt,
		})
	case http.MethodPut:
		body, err := io.ReadAll(io.LimitReader(r.Body, maxWorkspacePrefsBytes+1))
		if err != nil {
			writeErr(w, http.StatusBadRequest, "请求读不了")
			return
		}
		if len(body) > maxWorkspacePrefsBytes {
			writeErr(w, http.StatusRequestEntityTooLarge, "工作区偏好载荷超过 2MB 上限")
			return
		}
		var req struct {
			DockLayouts   map[string]any `json:"dock_layouts"`
			KlineDrawings map[string]any `json:"kline_drawings"`
			TableColumns  map[string]any `json:"table_columns"`
			PlotConfigs   map[string]any `json:"plot_configs"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求不是合法 JSON 对象")
			return
		}
		saved, err := store.SaveWorkspacePrefs(r.Context(), WorkspacePrefs{
			UserID:        principal.Name,
			DockLayouts:   nonNilMap(req.DockLayouts),
			KlineDrawings: nonNilMap(req.KlineDrawings),
			TableColumns:  nonNilMap(req.TableColumns),
			PlotConfigs:   nonNilMap(req.PlotConfigs),
		})
		if err != nil {
			writeErr(w, http.StatusServiceUnavailable, "工作区偏好保存失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"user_id":        saved.UserID,
			"found":          true,
			"dock_layouts":   nonNilMap(saved.DockLayouts),
			"kline_drawings": nonNilMap(saved.KlineDrawings),
			"table_columns":  nonNilMap(saved.TableColumns),
			"plot_configs":   nonNilMap(saved.PlotConfigs),
			"updated_at":     saved.UpdatedAt,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "只支持 GET/PUT")
	}
}

func nonNilMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}
