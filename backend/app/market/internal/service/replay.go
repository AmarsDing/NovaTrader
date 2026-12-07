package service

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"server/app/market/internal/biz"
	"server/pkg/tradecal"
)

type replayRequest struct {
	Dataset   string `json:"dataset"`
	Date      string `json:"date"`
	DryRun    bool   `json:"dry_run"`
	Overwrite bool   `json:"overwrite"`
}

type replayResponse struct {
	biz.ReplayResult
	ExistingRows int  `json:"existing_rows"`
	Overwrite    bool `json:"overwrite"`
}

// ReplayHTTP 是交易时段数据的安全回补口：POST /v1/market/replay
// （经网关出网为 POST /api/market/replay，需登录 + Owner）。
//
// 与 datahub 的回补口同一套约束：显式交易日期、先校验交易日、写前检查当日已有数据、
// 支持 dry-run。数据只从已入库的真实日线/成分/涨停池重建，缺失输入直接拒绝，不补占位。
func (s *MarketService) ReplayHTTP() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			writeReplayErr(w, http.StatusMethodNotAllowed, "只支持 POST")
			return
		}
		var req replayRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeReplayErr(w, http.StatusBadRequest, "请求不是 JSON")
			return
		}
		dataset := strings.ToLower(strings.TrimSpace(req.Dataset))
		switch dataset {
		case biz.ReplaySectorHeat, biz.ReplayStockFactor, biz.ReplayLimitPremium:
		default:
			writeReplayErr(w, http.StatusBadRequest, "不支持回补该数据集："+dataset)
			return
		}
		day, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(req.Date), tradecal.Shanghai())
		if err != nil {
			writeReplayErr(w, http.StatusBadRequest, "date 必须是 YYYY-MM-DD")
			return
		}
		resp := replayResponse{Overwrite: req.Overwrite}
		existing, err := s.uc.CountReplayRows(r.Context(), dataset, day)
		if err != nil {
			writeReplayErr(w, http.StatusServiceUnavailable, "读取已有行数失败："+err.Error())
			return
		}
		resp.ExistingRows = existing
		if existing > 0 && !req.Overwrite {
			resp.ReplayResult = biz.ReplayResult{Dataset: dataset, Date: day.Format("2006-01-02"), DryRun: req.DryRun}
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		out, err := s.uc.Replay(r.Context(), biz.ReplayRequest{Dataset: dataset, Day: day, DryRun: req.DryRun})
		if err != nil {
			code := http.StatusServiceUnavailable
			switch {
			case errors.Is(err, biz.ErrReplayNotTradingDay), errors.Is(err, biz.ErrReplayUnsupported),
				errors.Is(err, biz.ErrReplayMissingInput):
				code = http.StatusBadRequest
			}
			resp.ReplayResult = out
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(struct {
				replayResponse
				Error string `json:"error"`
			}{resp, err.Error()})
			return
		}
		resp.ReplayResult = out
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func writeReplayErr(w http.ResponseWriter, code int, msg string) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
