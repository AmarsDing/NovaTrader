package service

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"server/app/strategy/internal/biz"
)

// RegisterExtraHTTP 注册单票信号归因与盘中 30 秒急跌三路定性 HTTP 端点：
//   - GET  /v1/strategy/attributions/{symbol}  (proxied from /api/strategy/attributions/:symbol)
//   - GET  /v1/strategy/attributions?symbol=...
//   - POST /v1/strategy/attributions
//   - POST /v1/strategy/diagnose-drop          (proxied from /api/strategy/diagnose-drop)
//   - POST /api/strategy/diagnose-drop
func (s *StrategyService) RegisterExtraHTTP(handle func(pattern string, h func(http.ResponseWriter, *http.Request))) {
	handle("/v1/strategy/attributions", s.handleAttributionsRoot)
	handle("/v1/strategy/attributions/", s.handleAttributionsBySymbol)
	handle("/v1/strategy/diagnose-drop", s.handleDiagnoseDrop)
	handle("/api/strategy/diagnose-drop", s.handleDiagnoseDrop)
}

func (s *StrategyService) handleDiagnoseDrop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeStrategyJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "only POST supported"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<18))
	if err != nil {
		writeStrategyJSON(w, http.StatusBadRequest, map[string]string{"message": "failed to read body"})
		return
	}
	var req biz.DropDiagnoseRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeStrategyJSON(w, http.StatusBadRequest, map[string]string{"message": "invalid json"})
		return
	}
	resp, err := s.uc.DiagnoseIntradayDrop(r.Context(), req)
	if errors.Is(err, biz.ErrBadRequest) {
		writeStrategyJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	if err != nil {
		writeStrategyJSON(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
		return
	}
	writeStrategyJSON(w, http.StatusOK, resp)
}

func (s *StrategyService) handleAttributionsRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		sym := strings.TrimSpace(r.URL.Query().Get("symbol"))
		if sym == "" {
			writeStrategyJSON(w, http.StatusBadRequest, map[string]string{"message": "symbol required"})
			return
		}
		s.serveSymbolAttributions(w, r, sym)
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<18))
		if err != nil {
			writeStrategyJSON(w, http.StatusBadRequest, map[string]string{"message": "failed to read body"})
			return
		}
		var req biz.DriverAttribution
		if err := json.Unmarshal(body, &req); err != nil {
			writeStrategyJSON(w, http.StatusBadRequest, map[string]string{"message": "invalid json"})
			return
		}
		saved, err := s.uc.SaveAttribution(r.Context(), req)
		if errors.Is(err, biz.ErrBadRequest) {
			writeStrategyJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
			return
		}
		if err != nil {
			writeStrategyJSON(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
			return
		}
		writeStrategyJSON(w, http.StatusOK, saved)
	default:
		writeStrategyJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "method not allowed"})
	}
}

func (s *StrategyService) handleAttributionsBySymbol(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeStrategyJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "only GET supported"})
		return
	}
	sym := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/strategy/attributions/"), "/")
	if sym == "" {
		sym = strings.TrimSpace(r.URL.Query().Get("symbol"))
	}
	if sym == "" {
		writeStrategyJSON(w, http.StatusBadRequest, map[string]string{"message": "symbol required"})
		return
	}
	s.serveSymbolAttributions(w, r, sym)
}

func (s *StrategyService) serveSymbolAttributions(w http.ResponseWriter, r *http.Request, symbol string) {
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	rows, err := s.uc.AttributionsBySymbol(r.Context(), symbol, limit)
	if errors.Is(err, biz.ErrBadRequest) {
		writeStrategyJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	if err != nil {
		writeStrategyJSON(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
		return
	}
	var latest *biz.DriverAttribution
	if len(rows) > 0 {
		latest = &rows[0]
	}
	writeStrategyJSON(w, http.StatusOK, map[string]any{
		"symbol": strings.ToUpper(strings.TrimSpace(symbol)),
		"latest": latest,
		"items":  rows,
	})
}

func writeStrategyJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
