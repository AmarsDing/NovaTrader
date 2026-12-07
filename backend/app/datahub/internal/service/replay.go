package service

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"server/pkg/tradecal"
)

// replayDomains 是安全回补支持的域白名单。
// 只放「能从源头按日期重取」的域；盘中快照类（板块热度/因子/溢价）由 market 服务
// 从已入库日线重算，不走这里，避免在 datahub 用当前快照冒充历史。
var replayDomains = map[string]bool{
	"limit_pool": true,
}

type replayRequest struct {
	Domain    string `json:"domain"`
	Date      string `json:"date"`
	DryRun    bool   `json:"dry_run"`
	Overwrite bool   `json:"overwrite"`
}

type replayResponse struct {
	Domain       string `json:"domain"`
	Date         string `json:"date"`
	TradingDay   bool   `json:"trading_day"`
	DryRun       bool   `json:"dry_run"`
	ExistingRows int    `json:"existing_rows"`
	Overwrite    bool   `json:"overwrite"`
	WouldWrite   bool   `json:"would_write"`
	Rows         int    `json:"rows"`
	Source       string `json:"source"`
	Stale        bool   `json:"stale"`
	Message      string `json:"message"`
}

// ReplayHTTP 是交易时段数据的安全回补口（直写 JSON，与 source-catalog 同先例）：
// POST /v1/datahub/replay，经网关出网为 POST /api/datahub/replay（需 Owner，网关已鉴权）。
//
// 安全约束（D-05 数据断档的根治手段）：
//  1. 目标日期必须显式指定且是交易日（休市/周末直接 400，绝不按「今天」猜）；
//  2. 写库前查该日已落行数，已有数据且未声明 overwrite 时 409，防止重复回补污染；
//  3. dry_run=true 只做校验并返回已有行数/是否可写，不落库；
//  4. 数据来自源按日期重取（真实数据），不生成占位行。
func (s *DatahubService) ReplayHTTP() http.HandlerFunc {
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
		domain := strings.ToLower(strings.TrimSpace(req.Domain))
		if !replayDomains[domain] {
			writeReplayErr(w, http.StatusBadRequest, "不支持回补该域："+domain)
			return
		}
		day, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(req.Date), tradecal.Shanghai())
		if err != nil {
			writeReplayErr(w, http.StatusBadRequest, "date 必须是 YYYY-MM-DD")
			return
		}
		open, err := s.c.Calendar().Open(day)
		if err != nil {
			writeReplayErr(w, http.StatusBadRequest, "交易日历不可用："+err.Error())
			return
		}
		if !open {
			writeReplayErr(w, http.StatusBadRequest, req.Date+" 不是交易日（休市/周末），拒绝回补")
			return
		}
		existing, err := s.c.DomainRows(r.Context(), domain, day, day)
		if err != nil {
			writeReplayErr(w, http.StatusServiceUnavailable, "读取已有行数失败："+err.Error())
			return
		}
		resp := replayResponse{
			Domain: domain, Date: day.Format("2006-01-02"), TradingDay: true,
			DryRun: req.DryRun, ExistingRows: existing, Overwrite: req.Overwrite,
			WouldWrite: true,
		}
		if existing > 0 && !req.Overwrite {
			resp.WouldWrite = false
			resp.Message = "该交易日已有数据，未声明 overwrite，拒绝写入（防污染）"
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		if req.DryRun {
			resp.Message = "dry-run：仅校验，未落库"
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		sum, err := s.c.CollectLimitPool(r.Context(), day, "")
		if err != nil {
			resp.Message = "回补失败：" + err.Error()
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		resp.Rows, resp.Source, resp.Stale = sum.Rows, sum.Source, sum.Stale
		resp.Message = "回补完成"
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func writeReplayErr(w http.ResponseWriter, code int, msg string) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
