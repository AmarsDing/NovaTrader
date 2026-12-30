package server

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"server/app/market/internal/biz"
	"server/app/market/internal/service"
	"server/pkg/market"
	"server/pkg/symbol"
	"server/pkg/tradecal"

	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

// mountMicrostructureHTTP 从 MarketService 解析 biz.Usecase 并挂载 V2 微结构与板块角色 HTTP 路由。
func mountMicrostructureHTTP(srv *khttp.Server, svc *service.MarketService) {
	MountMicrostructureRoutes(srv, resolveUsecase(svc))
}

// MountMicrostructureRoutes 双挂 /v1/market/*（供网关反代）与 /api/market/*（供直连）：
//   - GET /api/market/auction/board
//   - GET /api/market/microstructure/{symbol}
//   - GET /api/market/sector-roles
func MountMicrostructureRoutes(srv *khttp.Server, uc *biz.Usecase) {
	r := srv.Route("/")

	auctionHandler := handleAuctionBoard(uc)
	r.GET("/v1/market/auction/board", auctionHandler)
	r.GET("/api/market/auction/board", auctionHandler)

	microHandler := handleSymbolMicrostructure(uc)
	r.GET("/v1/market/microstructure/{symbol}", microHandler)
	r.GET("/api/market/microstructure/{symbol}", microHandler)

	sectorRolesHandler := handleSectorRoles(uc)
	r.GET("/v1/market/sector-roles", sectorRolesHandler)
	r.GET("/api/market/sector-roles", sectorRolesHandler)
}

func resolveUsecase(svc *service.MarketService) *biz.Usecase {
	if svc == nil {
		return nil
	}
	if p, ok := any(svc).(interface{ Usecase() *biz.Usecase }); ok {
		return p.Usecase()
	}
	v := reflect.ValueOf(svc)
	if v.Kind() != reflect.Ptr || v.IsNil() {
		return nil
	}
	elem := v.Elem()
	if elem.Kind() != reflect.Struct {
		return nil
	}
	f := elem.FieldByName("uc")
	if !f.IsValid() || f.Kind() != reflect.Ptr || f.IsNil() || f.Type() != reflect.TypeOf((*biz.Usecase)(nil)) {
		return nil
	}
	return (*biz.Usecase)(f.UnsafePointer())
}

func handleAuctionBoard(uc *biz.Usecase) khttp.HandlerFunc {
	return func(ctx khttp.Context) error {
		w := ctx.Response()
		r := ctx.Request()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if uc == nil {
			return writeMicroJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "market usecase unavailable"})
		}

		q := r.URL.Query()
		day, err := parseOptionalDay(firstNonEmpty(q.Get("date"), q.Get("trade_date")))
		if err != nil {
			return writeMicroJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		top, err := parseOptionalPositiveInt(q.Get("top"), 50)
		if err != nil {
			return writeMicroJSON(w, http.StatusBadRequest, map[string]string{"error": "top must be a positive integer"})
		}
		asOf, err := parseOptionalTimestamp(q.Get("as_of"))
		if err != nil {
			return writeMicroJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		}

		report, err := uc.CallAuctionBoard(r.Context(), day, top, asOf)
		if err != nil {
			return writeMicroJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "failed to build call auction board: " + err.Error()})
		}
		return writeMicroJSON(w, http.StatusOK, report)
	}
}

func handleSymbolMicrostructure(uc *biz.Usecase) khttp.HandlerFunc {
	return func(ctx khttp.Context) error {
		w := ctx.Response()
		r := ctx.Request()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if uc == nil {
			return writeMicroJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "market usecase unavailable"})
		}

		rawSym := strings.TrimSpace(ctx.Vars().Get("symbol"))
		if rawSym == "" {
			return writeMicroJSON(w, http.StatusBadRequest, map[string]string{"error": "symbol is required"})
		}
		parsed, err := symbol.ParseAShare(rawSym)
		if err != nil {
			return writeMicroJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		asOf, err := parseOptionalTimestamp(r.URL.Query().Get("as_of"))
		if err != nil {
			return writeMicroJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		}

		report, err := uc.SymbolMicrostructure(r.Context(), parsed.Tongdaxin(), asOf)
		if err != nil {
			return writeMicroJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "failed to compute microstructure: " + err.Error()})
		}
		return writeMicroJSON(w, http.StatusOK, report)
	}
}

func handleSectorRoles(uc *biz.Usecase) khttp.HandlerFunc {
	return func(ctx khttp.Context) error {
		w := ctx.Response()
		r := ctx.Request()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if uc == nil {
			return writeMicroJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "market usecase unavailable"})
		}

		q := r.URL.Query()
		day, err := parseOptionalDay(firstNonEmpty(q.Get("date"), q.Get("trade_date")))
		if err != nil {
			return writeMicroJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		top, err := parseOptionalPositiveInt(q.Get("top"), 10)
		if err != nil {
			return writeMicroJSON(w, http.StatusBadRequest, map[string]string{"error": "top must be a positive integer"})
		}
		asOf, err := parseOptionalTimestamp(q.Get("as_of"))
		if err != nil {
			return writeMicroJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		sectorCode := firstNonEmpty(q.Get("sector"), q.Get("sector_code"))

		classify := uc.SectorRoles
		if q.Get("view") == "screener" {
			classify = uc.ScreenerRoles
		}
		report, err := classify(r.Context(), day, sectorCode, top, asOf)
		if err != nil {
			return writeMicroJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "failed to classify sector roles: " + err.Error()})
		}
		return writeMicroJSON(w, http.StatusOK, report)
	}
}

func writeMicroJSON(w http.ResponseWriter, status int, payload any) error {
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(payload)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func parseOptionalPositiveInt(raw string, def int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, strconv.ErrSyntax
	}
	return n, nil
}

func parseOptionalDay(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", raw, tradecal.Shanghai()); err == nil {
		return market.DateOf(t), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return market.DateOf(t), nil
	}
	return time.Time{}, errInvalidTime("date must be YYYY-MM-DD or RFC3339")
}

func parseOptionalTimestamp(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, raw, tradecal.Shanghai()); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errInvalidTime("as_of must be RFC3339 or YYYY-MM-DD HH:MM:SS")
}

type invalidParamError string

func (e invalidParamError) Error() string { return string(e) }

func errInvalidTime(msg string) error { return invalidParamError(msg) }
