package service

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"server/app/market/internal/biz"
	"server/pkg/market"
)

// RegimeLatestHTTP 返回最新双轴市场状态快照：
// GET /v1/market/regime/latest 与 GET /api/market/regime/latest。
// 库与实时引擎均无数据时返回 found=false, snapshot=null（没取到 != 0）。
func (s *MarketService) RegimeLatestHTTP() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			writeJSONErr(w, http.StatusMethodNotAllowed, "只支持 GET")
			return
		}
		snap, err := s.uc.LatestRegime(r.Context())
		if err != nil {
			writeJSONErr(w, http.StatusServiceUnavailable, "读取市场状态快照失败："+err.Error())
			return
		}
		if snap == nil {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"found":    false,
				"snapshot": nil,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"found":    true,
			"snapshot": snap,
		})
	}
}

// RegimeHistoryHTTP 返回双轴市场状态历史序列：
// GET /v1/market/regime/history 与 GET /api/market/regime/history。
// 支持查询参数：from、to（RFC3339 或 YYYY-MM-DD）、days（默认不限）、limit（默认 60，上限 500）。
func (s *MarketService) RegimeHistoryHTTP() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			writeJSONErr(w, http.StatusMethodNotAllowed, "只支持 GET")
			return
		}
		q := r.URL.Query()
		var from, to time.Time
		if raw := strings.TrimSpace(q.Get("from")); raw != "" {
			var err error
			from, err = parseTime(raw)
			if err != nil {
				writeJSONErr(w, http.StatusBadRequest, "from 参数格式无效")
				return
			}
		}
		if raw := strings.TrimSpace(q.Get("to")); raw != "" {
			var err error
			to, err = parseEnd(raw)
			if err != nil {
				writeJSONErr(w, http.StatusBadRequest, "to 参数格式无效")
				return
			}
		}
		if from.IsZero() {
			if rawDays := strings.TrimSpace(q.Get("days")); rawDays != "" {
				days, err := strconv.Atoi(rawDays)
				if err != nil || days <= 0 || days > 3650 {
					writeJSONErr(w, http.StatusBadRequest, "days 必须在 1..3650 之间")
					return
				}
				anchor := to
				if anchor.IsZero() {
					anchor = time.Now()
				}
				from = anchor.AddDate(0, 0, -days)
			}
		}
		limit := 60
		if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
			n, err := strconv.Atoi(rawLimit)
			if err != nil || n <= 0 {
				writeJSONErr(w, http.StatusBadRequest, "limit 必须为正整数")
				return
			}
			limit = n
		}
		items, err := s.uc.RegimeHistory(r.Context(), from, to, limit)
		if err != nil {
			writeJSONErr(w, http.StatusServiceUnavailable, "读取市场状态历史失败："+err.Error())
			return
		}
		if items == nil {
			items = []biz.RegimeSnapshot{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"count": len(items),
			"items": items,
		})
	}
}

// TemperatureHTTP 返回市场温度序列：
// GET /v1/market/regime/temperature 与 GET /api/market/regime/temperature。
// 参数 days（自然日，默认 30，上限 300）。latest 为最新时点；历史不足时 available=false 并给出 reason。
func (s *MarketService) TemperatureHTTP() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			writeJSONErr(w, http.StatusMethodNotAllowed, "只支持 GET")
			return
		}
		days := 30
		if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 || n > 300 {
				writeJSONErr(w, http.StatusBadRequest, "days 必须在 1..300 之间")
				return
			}
			days = n
		}
		now := time.Now()
		pts, err := s.uc.TemperatureSeries(r.Context(), now)
		if err != nil {
			writeJSONErr(w, http.StatusServiceUnavailable, "计算市场温度失败："+err.Error())
			return
		}
		from := now.AddDate(0, 0, -days)
		items := []market.TemperaturePoint{}
		for _, p := range pts {
			if !p.AsOf.Before(from) {
				items = append(items, p)
			}
		}
		var latest *market.TemperaturePoint
		if n := len(items); n > 0 {
			latest = &items[n-1]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"found": latest != nil, "latest": latest, "count": len(items), "items": items,
		})
	}
}

// LhbSeatsHTTP 返回龙虎榜四维席位画像列表：
// GET /v1/market/lhb/seats 与 GET /api/market/lhb/seats。
// 支持查询参数：tag（institution / hot_money / quant / lasa，空=全部）、limit（默认 100，上限 500）。
func (s *MarketService) LhbSeatsHTTP() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			writeJSONErr(w, http.StatusMethodNotAllowed, "只支持 GET")
			return
		}
		q := r.URL.Query()
		tag := strings.ToLower(strings.TrimSpace(q.Get("tag")))
		switch tag {
		case "", biz.SeatProfileInstitution, biz.SeatProfileHotMoney, biz.SeatProfileQuant, biz.SeatProfileLasa:
		default:
			writeJSONErr(w, http.StatusBadRequest, "tag 仅支持 institution / hot_money / quant / lasa")
			return
		}
		limit := 100
		if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
			n, err := strconv.Atoi(rawLimit)
			if err != nil || n <= 0 {
				writeJSONErr(w, http.StatusBadRequest, "limit 必须为正整数")
				return
			}
			limit = n
		}
		items, err := s.uc.ListLhbSeatProfiles(r.Context(), tag, limit)
		if err != nil {
			writeJSONErr(w, http.StatusServiceUnavailable, "读取龙虎榜席位画像失败："+err.Error())
			return
		}
		if items == nil {
			items = []biz.LhbSeatProfile{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"count": len(items),
			"items": items,
		})
	}
}

func writeJSONErr(w http.ResponseWriter, code int, msg string) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
