package server

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"server/app/intel/internal/biz"
	"server/app/intel/internal/service"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

// mountIntelUpgradeRoutes registers HTTP JSON endpoints for 9D event impact profiles,
// narrative threads, bi-temporal causal graph, policy semantic diff, and holding shock.
func mountIntelUpgradeRoutes(srv *khttp.Server, svc *service.IntelService) {
	r := srv.Route("/")

	// 1. Narrative threads
	r.GET("/api/intel/narratives", func(ctx khttp.Context) error {
		q := ctx.Query()
		limit, err := parseOptionalInt(q.Get("limit"), 50)
		if err != nil {
			return kerrors.BadRequest("INTEL_INVALID", "invalid limit")
		}
		activeOnly := strings.EqualFold(q.Get("active_only"), "true") || q.Get("active_only") == "1"
		asOf, err := parseOptionalRFC3339(q.Get("as_of"))
		if err != nil {
			return err
		}
		rows, err := svc.ListNarratives(ctx, biz.NarrativeFilter{
			Stage:      q.Get("stage"),
			Taxonomy:   q.Get("taxonomy"),
			ActiveOnly: activeOnly,
			Now:        asOf,
			Limit:      limit,
		})
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, map[string]any{
			"narratives": rows,
			"total":      len(rows),
		})
	})

	// 2. 9D Event Impact Profile；id_type=cluster|profile|news 指明编号种类，不传按旧约定先簇后画像
	r.GET("/api/intel/events/{id}/impact", func(ctx khttp.Context) error {
		id, err := parsePathID(ctx.Vars().Get("id"))
		if err != nil {
			return err
		}
		asOf, err := parseOptionalRFC3339(ctx.Query().Get("as_of"))
		if err != nil {
			return err
		}
		prof, err := svc.GetEventImpact(ctx, biz.EventRef{ID: id, Type: ctx.Query().Get("id_type")}, asOf)
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, prof)
	})

	// Optional convenience endpoint: run full 9D analysis & persist.
	r.POST("/api/intel/events/analyze", func(ctx khttp.Context) error {
		var req struct {
			ClusterID        int      `json:"cluster_id"`
			Title            string   `json:"title"`
			Content          string   `json:"content"`
			Kind             string   `json:"kind"`
			Source           string   `json:"source"`
			Sentiment        float64  `json:"sentiment"`
			Importance       int      `json:"importance"`
			PublishTime      string   `json:"publish_time"`
			Regime           string   `json:"regime"`
			PreEventCAR      *float64 `json:"pre_event_car"`
			ExpectedTotalCAR *float64 `json:"expected_total_car"`
			PricedInRatio    *float64 `json:"priced_in_ratio"`
			SurpriseScore    *float64 `json:"surprise_score"`
			ThreadKey        string   `json:"thread_key"`
			MentionRank      int      `json:"mention_rank"`
		}
		if err := decodeJSONBody(ctx, &req); err != nil {
			return err
		}
		pubTime, err := parseOptionalRFC3339(req.PublishTime)
		if err != nil {
			return err
		}
		prof, err := svc.AnalyzeEvent(ctx, biz.EventAnalyzeInput{
			ClusterID:        req.ClusterID,
			Title:            req.Title,
			Content:          req.Content,
			Kind:             req.Kind,
			Source:           req.Source,
			Sentiment:        req.Sentiment,
			Importance:       req.Importance,
			PublishTime:      pubTime,
			Regime:           req.Regime,
			PreEventCAR:      req.PreEventCAR,
			ExpectedTotalCAR: req.ExpectedTotalCAR,
			PricedInRatio:    req.PricedInRatio,
			SurpriseScore:    req.SurpriseScore,
			ThreadKey:        req.ThreadKey,
			MentionRank:      req.MentionRank,
		})
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, prof)
	})

	// 3. Human calibration for 9D Event Impact Profile
	calibrateHandler := func(ctx khttp.Context) error {
		id, err := parsePathID(ctx.Vars().Get("id"))
		if err != nil {
			return err
		}
		var in biz.EventCalibrationInput
		if err := decodeJSONBody(ctx, &in); err != nil {
			return err
		}
		if q := ctx.Query().Get("id_type"); in.IDType == "" {
			in.IDType = q
		}
		prof, err := svc.CalibrateEvent(ctx, id, in)
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, prof)
	}
	r.POST("/api/intel/events/{id}/calibrate", calibrateHandler)
	r.PUT("/api/intel/events/{id}/calibrate", calibrateHandler)

	// 4. Bi-temporal PG Causal Graph query & seed upsert
	r.GET("/api/intel/causal-graph", func(ctx khttp.Context) error {
		q := ctx.Query()
		asOf, err := parseOptionalRFC3339(q.Get("as_of"))
		if err != nil {
			return err
		}
		maxHops, err := parseOptionalInt(q.Get("max_hops"), 3)
		if err != nil {
			return kerrors.BadRequest("INTEL_INVALID", "invalid max_hops")
		}
		limit, err := parseOptionalInt(q.Get("limit"), 200)
		if err != nil {
			return kerrors.BadRequest("INTEL_INVALID", "invalid limit")
		}
		mag, err := parseOptionalFloat(q.Get("magnitude"), 1.0)
		if err != nil {
			return kerrors.BadRequest("INTEL_INVALID", "invalid magnitude")
		}
		polInt, err := parseOptionalInt(q.Get("polarity"), 1)
		if err != nil || (polInt != 1 && polInt != -1) {
			return kerrors.BadRequest("INTEL_INVALID", "polarity must be 1 or -1")
		}
		rootKey := q.Get("root")
		if rootKey == "" {
			rootKey = q.Get("node_key")
		}
		if strings.EqualFold(q.Get("seed"), "true") || q.Get("seed") == "1" {
			if _, serr := svc.SeedCausalGraph(ctx); serr != nil {
				return serr
			}
		}
		resp, err := svc.QueryCausalGraph(ctx, biz.CausalGraphQuery{
			AsOf:      asOf,
			RootKey:   rootKey,
			NodeType:  q.Get("node_type"),
			Search:    q.Get("q"),
			MaxHops:   maxHops,
			Magnitude: mag,
			Polarity:  int8(polInt),
			Limit:     limit,
		})
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, resp)
	})

	r.POST("/api/intel/causal-graph/seed", func(ctx khttp.Context) error {
		res, err := svc.SeedCausalGraph(ctx)
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, res)
	})

	// 5. Human override on causal graph edge
	edgeOverrideHandler := func(ctx khttp.Context) error {
		id, err := parsePathID(ctx.Vars().Get("id"))
		if err != nil {
			return err
		}
		var in biz.EdgeOverrideInput
		if err := decodeJSONBody(ctx, &in); err != nil {
			return err
		}
		edge, err := svc.OverrideCausalEdge(ctx, id, in)
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, edge)
	}
	r.PUT("/api/intel/causal-graph/edges/{id}", edgeOverrideHandler)
	r.PATCH("/api/intel/causal-graph/edges/{id}", edgeOverrideHandler)

	// 6. Policy Semantic Diff (GET list + POST compute/save)
	r.GET("/api/intel/policy-diff", func(ctx khttp.Context) error {
		limit, err := parseOptionalInt(ctx.Query().Get("limit"), 20)
		if err != nil {
			return kerrors.BadRequest("INTEL_INVALID", "invalid limit")
		}
		rows, err := svc.ListPolicyDiffs(ctx, limit)
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, map[string]any{
			"diffs": rows,
			"total": len(rows),
		})
	})

	r.POST("/api/intel/policy-diff", func(ctx khttp.Context) error {
		var in biz.PolicyDiffInput
		if err := decodeJSONBody(ctx, &in); err != nil {
			return err
		}
		rec, err := svc.RunPolicyDiff(ctx, in)
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, rec)
	})

	// 7. Portfolio Holding Event Shock exposure
	r.GET("/api/intel/holding-shock", func(ctx khttp.Context) error {
		q := ctx.Query()
		asOf, err := parseOptionalRFC3339(q.Get("as_of"))
		if err != nil {
			return err
		}
		lookback, err := parseOptionalInt(q.Get("lookback_hours"), 72)
		if err != nil {
			return kerrors.BadRequest("INTEL_INVALID", "invalid lookback_hours")
		}
		rep, err := svc.ComputeHoldingShock(ctx, q.Get("book"), asOf, lookback)
		if err != nil {
			return err
		}
		return ctx.Result(http.StatusOK, rep)
	})
}

func parsePathID(raw string) (int, error) {
	id, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || id <= 0 {
		return 0, kerrors.BadRequest("INTEL_INVALID", "id must be a positive integer")
	}
	return id, nil
}

func parseOptionalInt(raw string, def int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	return strconv.Atoi(raw)
}

func parseOptionalFloat(raw string, def float64) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, kerrors.BadRequest("INTEL_INVALID", "numeric parameter must be finite")
	}
	return v, nil
}

func parseOptionalRFC3339(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, kerrors.BadRequest("INTEL_INVALID", "time must be RFC3339: "+raw)
	}
	return t, nil
}

func decodeJSONBody(ctx khttp.Context, dst any) error {
	dec := json.NewDecoder(ctx.Request().Body)
	if err := dec.Decode(dst); err != nil {
		return kerrors.BadRequest("INTEL_INVALID", "invalid json payload: "+err.Error())
	}
	return nil
}
