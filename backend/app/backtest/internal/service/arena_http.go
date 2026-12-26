package service

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"server/app/backtest/internal/biz"
)

// RegisterExtraHTTP 挂载 Live Arena 赛马榜两级钻取、What-If 压力沙盘与 V2 策略治理端点：
//   - GET      /v1/backtest/arena/leaderboard
//   - GET      /v1/backtest/arena/entry/{id}
//   - POST     /v1/backtest/what-if
//   - GET      /v1/backtest/factor-shadow、/v1/backtest/factor-shadow/stock?symbol=（影子评分，只读）
//   - GET/POST /v1/backtest/lifecycle  (+ /api/backtest/lifecycle)
//   - GET/POST /v1/backtest/tca        (+ /api/backtest/tca)
//   - GET/POST /v1/backtest/metrics28  (+ /api/backtest/metrics28)
func (s *BacktestService) RegisterExtraHTTP(handle func(pattern string, h func(http.ResponseWriter, *http.Request))) {
	handle("/v1/backtest/arena/leaderboard", s.handleArenaLeaderboard)
	handle("/v1/backtest/arena/entry/", s.handleArenaEntry)
	handle("/v1/backtest/what-if", s.handleWhatIf)

	handle("/v1/backtest/factor-shadow", s.handleFactorShadow)
	handle("/v1/backtest/factor-shadow/stock", s.handleStockFactorShadow)

	handle("/v1/backtest/lifecycle", s.handleLifecycle)
	handle("/api/backtest/lifecycle", s.handleLifecycle)

	handle("/v1/backtest/tca", s.handleTCA)
	handle("/api/backtest/tca", s.handleTCA)

	handle("/v1/backtest/metrics28", s.handleMetrics28)
	handle("/api/backtest/metrics28", s.handleMetrics28)
}

func (s *BacktestService) handleArenaLeaderboard(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeBacktestJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "only GET supported"})
		return
	}
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	board, err := s.uc.ArenaLeaderboard(r.Context(), kind)
	if errors.Is(err, biz.ErrBadRequest) {
		writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	if err != nil {
		writeBacktestJSON(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
		return
	}
	writeBacktestJSON(w, http.StatusOK, board)
}

func (s *BacktestService) handleArenaEntry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeBacktestJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "only GET supported"})
		return
	}
	rawID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/backtest/arena/entry/"), "/")
	id, err := url.PathUnescape(rawID)
	if err != nil {
		id = rawID
	}
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	detail, err := s.uc.ArenaEntryDetail(r.Context(), id, limit)
	switch {
	case errors.Is(err, biz.ErrBadRequest):
		writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
	case errors.Is(err, biz.ErrNotFound):
		writeBacktestJSON(w, http.StatusNotFound, map[string]string{"message": err.Error()})
	case err != nil:
		writeBacktestJSON(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
	default:
		writeBacktestJSON(w, http.StatusOK, detail)
	}
}

func (s *BacktestService) handleWhatIf(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeBacktestJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "only POST supported"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": "failed to read body"})
		return
	}
	var req biz.WhatIfRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": "invalid json"})
		return
	}
	res, err := s.uc.RunWhatIf(r.Context(), req)
	if errors.Is(err, biz.ErrBadRequest) {
		writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	if err != nil {
		writeBacktestJSON(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
		return
	}
	writeBacktestJSON(w, http.StatusOK, res)
}

func (s *BacktestService) handleLifecycle(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		strategy := strings.TrimSpace(r.URL.Query().Get("strategy"))
		res, err := s.uc.LifecycleOverview(r.Context(), strategy)
		writeBacktestResult(w, res, err)
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": "failed to read body"})
			return
		}
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(body, &probe); err != nil {
			writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": "invalid json"})
			return
		}
		var req biz.LifecycleEvaluateRequest
		if _, hasWrapped := probe["evidence"]; hasWrapped {
			if err := json.Unmarshal(body, &req); err != nil {
				writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": "invalid lifecycle request json"})
				return
			}
		} else {
			if err := json.Unmarshal(body, &req.Evidence); err != nil {
				writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": "invalid lifecycle evidence json"})
				return
			}
		}
		res, err := s.uc.EvaluateLifecycleRequest(r.Context(), req)
		writeBacktestResult(w, res, err)
	default:
		writeBacktestJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "only GET and POST supported"})
	}
}

func (s *BacktestService) handleTCA(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		taskID, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("task_id")))
		req := biz.TCACalibrationRequest{
			Strategy: strings.TrimSpace(r.URL.Query().Get("strategy")),
			TaskID:   taskID,
			Source:   strings.TrimSpace(r.URL.Query().Get("source")),
		}
		res, err := s.uc.RunTCACalibration(r.Context(), req)
		writeBacktestResult(w, res, err)
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": "failed to read body"})
			return
		}
		var req biz.TCACalibrationRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": "invalid json"})
			return
		}
		res, err := s.uc.RunTCACalibration(r.Context(), req)
		writeBacktestResult(w, res, err)
	default:
		writeBacktestJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "only GET and POST supported"})
	}
}

func (s *BacktestService) handleMetrics28(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		taskID, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("task_id")))
		req := biz.Metrics28Request{
			Strategy: strings.TrimSpace(r.URL.Query().Get("strategy")),
			TaskID:   taskID,
		}
		res, err := s.uc.ComputeMetrics28(r.Context(), req)
		writeBacktestResult(w, res, err)
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": "failed to read body"})
			return
		}
		var req biz.Metrics28Request
		if err := json.Unmarshal(body, &req); err != nil {
			writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": "invalid json"})
			return
		}
		res, err := s.uc.ComputeMetrics28(r.Context(), req)
		writeBacktestResult(w, res, err)
	default:
		writeBacktestJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "only GET and POST supported"})
	}
}

func writeBacktestResult(w http.ResponseWriter, res any, err error) {
	switch {
	case errors.Is(err, biz.ErrBadRequest):
		writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
	case errors.Is(err, biz.ErrNotFound):
		writeBacktestJSON(w, http.StatusNotFound, map[string]string{"message": err.Error()})
	case err != nil:
		writeBacktestJSON(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
	default:
		writeBacktestJSON(w, http.StatusOK, res)
	}
}

func writeBacktestJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
