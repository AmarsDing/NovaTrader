package service

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"server/app/notify/internal/biz"
)

// RegisterExtraHTTP 挂载 alert_incidents 与只读飞书指令 HTTP 端点（不改 proto 边界）。
// admin 网关将 /api/notify/* 转发到 /notify/v1/*。
func (s *NotifyService) RegisterExtraHTTP(handle func(pattern string, h func(http.ResponseWriter, *http.Request))) {
	handle("/notify/v1/incidents", s.handleIncidentsRoot)
	handle("/notify/v1/incidents/", s.handleIncidentsSub)
	handle("/notify/v1/feishu/command", s.handleFeishuCommand)
	handle("/notify/v1/inbox", s.handleInbox)
	handle("/notify/v1/tiering", s.handleTiering)
}

func (s *NotifyService) handleIncidentsRoot(w http.ResponseWriter, r *http.Request) {
	eng := s.p.Incidents()
	if eng == nil {
		writeJSONErr(w, http.StatusServiceUnavailable, "incident engine unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet:
		limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
		rows, stats, err := eng.List(r.Context(), biz.IncidentFilter{
			Severity:      r.URL.Query().Get("severity"),
			RootCauseType: r.URL.Query().Get("root_cause_type"),
			SectorCode:    r.URL.Query().Get("sector_code"),
			Feedback:      r.URL.Query().Get("feedback"),
			Limit:         limit,
		})
		if err != nil {
			writeJSONErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONOK(w, map[string]any{"items": rows, "stats": stats})
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<18))
		if err != nil {
			writeJSONErr(w, http.StatusBadRequest, "failed to read body")
			return
		}
		var ev biz.IncidentEvent
		if err := json.Unmarshal(body, &ev); err != nil {
			writeJSONErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		res, err := eng.Evaluate(r.Context(), ev)
		if errors.Is(err, biz.ErrInvalidIncident) {
			writeJSONErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err != nil {
			writeJSONErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONOK(w, res)
	default:
		writeJSONErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *NotifyService) handleIncidentsSub(w http.ResponseWriter, r *http.Request) {
	eng := s.p.Incidents()
	if eng == nil {
		writeJSONErr(w, http.StatusServiceUnavailable, "incident engine unavailable")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/notify/v1/incidents/")
	rest = strings.Trim(rest, "/")
	if rest == "" {
		s.handleIncidentsRoot(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	incidentID := parts[0]

	if len(parts) == 1 && r.Method == http.MethodGet {
		inc, err := eng.Get(r.Context(), incidentID)
		if errors.Is(err, biz.ErrNotFound) {
			writeJSONErr(w, http.StatusNotFound, "incident not found")
			return
		}
		if err != nil {
			writeJSONErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONOK(w, inc)
		return
	}

	if len(parts) == 2 && parts[1] == "feedback" && (r.Method == http.MethodPost || r.Method == http.MethodPut) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<14))
		if err != nil {
			writeJSONErr(w, http.StatusBadRequest, "failed to read body")
			return
		}
		var req struct {
			Feedback string `json:"feedback"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			writeJSONErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		updated, err := eng.SubmitFeedback(r.Context(), incidentID, req.Feedback)
		switch {
		case errors.Is(err, biz.ErrInvalidFeedback), errors.Is(err, biz.ErrInvalidIncident):
			writeJSONErr(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, biz.ErrNotFound):
			writeJSONErr(w, http.StatusNotFound, "incident not found")
		case err != nil:
			writeJSONErr(w, http.StatusInternalServerError, err.Error())
		default:
			writeJSONOK(w, updated)
		}
		return
	}

	writeJSONErr(w, http.StatusNotFound, "not found")
}

// handleFeishuCommand 处理飞书只读指令（/status、/quote <symbol>、/analyze <symbol>）。
// 严禁任何买入/卖出/下单/撤单命令，命中交易意图直接 403 Forbidden。
func (s *NotifyService) handleFeishuCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONErr(w, http.StatusMethodNotAllowed, "only POST supported")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		writeJSONErr(w, http.StatusBadRequest, "failed to read body")
		return
	}
	var req struct {
		Text    string `json:"text"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSONErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	raw := strings.TrimSpace(req.Text)
	if raw == "" {
		raw = strings.TrimSpace(req.Command)
	}
	res := s.p.FeishuBot().HandleCommand(r.Context(), raw)
	code := http.StatusOK
	if res.Rejected {
		if res.Reason == "trading_forbidden" {
			code = http.StatusForbidden
		} else {
			code = http.StatusBadRequest
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(res)
}

func writeJSONOK(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(body)
}

func writeJSONErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}
