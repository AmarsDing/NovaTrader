package server

import (
	"net/http"
	"time"

	"server/app/intel/internal/biz"
	"server/app/intel/internal/service"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

// mountImpactRoutes 挂影响因子引擎接口。
func mountImpactRoutes(srv *khttp.Server, svc *service.IntelService) {
	r := srv.Route("/")

	r.GET("/api/intel/impact/today", func(ctx khttp.Context) error {
		q := ctx.Query()
		asOf, err := parseOptionalRFC3339(q.Get("as_of"))
		if err != nil {
			return err
		}
		v, err := svc.ImpactToday(ctx, q.Get("book"), asOf)
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, v)
	})

	r.GET("/api/intel/impact/coefs", func(ctx khttp.Context) error {
		q := ctx.Query()
		h, err := parseOptionalInt(q.Get("horizon"), 0)
		if err != nil || h < 0 {
			return kerrors.BadRequest("INTEL_INVALID", "invalid horizon")
		}
		v, err := svc.ImpactCoefs(ctx, biz.CoefQuery{Category: q.Get("category"), Horizon: h, Kind: q.Get("kind"), Grade: q.Get("grade")})
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, v)
	})

	r.GET("/api/intel/impact/calibration", func(ctx khttp.Context) error {
		v, err := svc.ImpactCalibration(ctx)
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, v)
	})

	// id_type 与 /events/{id}/impact 相同：cluster / profile / news。
	r.GET("/api/intel/impact/chain/{id}", func(ctx khttp.Context) error {
		id, err := parsePathID(ctx.Vars().Get("id"))
		if err != nil {
			return err
		}
		asOf, err := parseOptionalRFC3339(ctx.Query().Get("as_of"))
		if err != nil {
			return err
		}
		v, err := svc.ImpactChain(ctx, biz.EventRef{ID: id, Type: ctx.Query().Get("id_type")}, asOf)
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, v)
	})

	r.POST("/api/intel/impact/exposures", func(ctx khttp.Context) error {
		var req struct {
			Symbol      string   `json:"symbol"`
			Type        string   `json:"exposure_type"`
			Value       *float64 `json:"value"`
			Period      string   `json:"period"`
			Source      string   `json:"source"`
			AvailableAt string   `json:"available_at"`
		}
		if err := decodeJSONBody(ctx, &req); err != nil {
			return err
		}
		if req.Value == nil {
			return kerrors.BadRequest("INTEL_INVALID", "value is required")
		}
		period, err := time.Parse("2006-01-02", req.Period)
		if err != nil {
			return kerrors.BadRequest("INTEL_INVALID", "period must be YYYY-MM-DD")
		}
		at, err := parseOptionalRFC3339(req.AvailableAt)
		if err != nil {
			return err
		}
		e := biz.CompanyExposure{Symbol: req.Symbol, Type: req.Type, Value: *req.Value, Period: period, Source: req.Source, AvailableAt: at}
		if err := svc.SaveCompanyExposure(ctx, e); err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, map[string]any{"saved": true})
	})
}
