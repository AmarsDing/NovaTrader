package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	v1 "server/api/trade/v1"
	"server/app/trade/internal/biz"
	"server/app/trade/internal/service"
	"server/pkg/allocation"
	"server/pkg/brokerif"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

// mountDesk 补上桌面交易页要的三条路由：委托列表、成交列表、实盘确认。
// 生成代码里还没有这几个方法，路径和查询参数按客户端现有调用固定。
func mountDesk(srv *khttp.Server, svc *service.TradeService) {
	r := srv.Route("/")
	r.GET("/v1/trade/orders", func(ctx khttp.Context) error {
		rows, err := svc.Orders(ctx, ctx.Query().Get("account"))
		if err != nil {
			return tradeErr(err)
		}
		out := make([]orderView, 0, len(rows))
		for _, o := range rows {
			out = append(out, orderViewOf(o))
		}
		return ctx.Result(http.StatusOK, map[string]any{"orders": out})
	})
	r.GET("/v1/trade/fills", func(ctx khttp.Context) error {
		rows, err := svc.Fills(ctx, ctx.Query().Get("account"))
		if err != nil {
			return tradeErr(err)
		}
		out := make([]fillView, 0, len(rows))
		for _, f := range rows {
			out = append(out, fillViewOf(f))
		}
		return ctx.Result(http.StatusOK, map[string]any{"fills": out})
	})
	r.POST("/v1/trade/orders/{client_order_id}/confirm", func(ctx khttp.Context) error {
		o, err := svc.Confirm(ctx, ctx.Vars().Get("client_order_id"))
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, orderViewOf(o))
	})

	// 对账停机的唯一人工解除口：此前引擎有解除方法但没有任何入口，停机后只能改库。
	r.POST("/v1/trade/live/reconcile/resolve", func(ctx khttp.Context) error {
		var body struct {
			Account  string `json:"account"`
			Operator string `json:"operator"`
			Note     string `json:"note"`
		}
		if err := json.NewDecoder(ctx.Request().Body).Decode(&body); err != nil {
			return kerrors.BadRequest("TRADE_INVALID", "invalid json body")
		}
		if body.Account == "" {
			body.Account = "LIVE"
		}
		view, err := svc.ResolveReconcileHalt(ctx, body.Account, body.Operator, body.Note)
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, map[string]any{
			"account": body.Account, "open_halted": view.OpenHalted, "halt_reason": view.HaltReason,
		})
	})

	// 统一 L0–L3 自主等级与 L2 5-Gate 异常队列 REST 端点。
	r.GET("/api/trade/hitl/pending", func(ctx khttp.Context) error {
		rows, err := svc.HITLPending(ctx)
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, map[string]any{"pending": rows})
	})
	r.POST("/api/trade/hitl/{id}/decide", func(ctx khttp.Context) error {
		var body biz.HITLDecideRequest
		if err := json.NewDecoder(ctx.Request().Body).Decode(&body); err != nil {
			return kerrors.BadRequest("TRADE_INVALID", "invalid json body")
		}
		ticket, err := svc.HITLDecide(ctx, ctx.Vars().Get("id"), body)
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, ticket)
	})
	r.GET("/api/trade/hitl/override-alpha", func(ctx khttp.Context) error {
		q := ctx.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		rep, err := svc.HITLOverrideAlpha(ctx, biz.OverrideAlphaFilter{
			TargetType: q.Get("target_type"),
			Actor:      q.Get("actor"),
			ReasonCode: q.Get("reason_code"),
			Limit:      limit,
		})
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, rep)
	})
	r.GET("/api/trade/hitl/autonomy", func(ctx khttp.Context) error {
		cfg, err := svc.HITLAutonomy()
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, cfg)
	})
	r.POST("/api/trade/hitl/autonomy", func(ctx khttp.Context) error {
		var body struct {
			Level                 biz.AutonomyLevel `json:"level"`
			MacroMaxPos           *float64          `json:"macro_max_pos"`
			BannedSectors         []string          `json:"banned_sectors"`
			GeoPolicyShockThresh  float64           `json:"geo_policy_shock_threshold"`
			DisagreementThreshold float64           `json:"disagreement_threshold"`
			GreyZoneLow           float64           `json:"grey_zone_low"`
			GreyZoneHigh          float64           `json:"grey_zone_high"`
			LargeOrderNotional    float64           `json:"large_order_notional"`
			ConcentratedPosPct    float64           `json:"concentrated_pos_pct"`
			TimeoutSeconds        int               `json:"timeout_seconds"`
			Actor                 string            `json:"actor"`
			ReasonCode            string            `json:"reason_code"`
		}
		if err := json.NewDecoder(ctx.Request().Body).Decode(&body); err != nil {
			return kerrors.BadRequest("TRADE_INVALID", "invalid json body")
		}
		cur, err := svc.HITLAutonomy()
		if err != nil {
			return tradeErr(err)
		}
		if body.Level != "" {
			cur.Level = body.Level
		}
		if body.MacroMaxPos != nil {
			cur.MacroMaxPos = *body.MacroMaxPos
		}
		if body.BannedSectors != nil {
			cur.BannedSectors = body.BannedSectors
		}
		if body.GeoPolicyShockThresh > 0 {
			cur.GeoPolicyShockThresh = body.GeoPolicyShockThresh
		}
		if body.DisagreementThreshold > 0 {
			cur.DisagreementThreshold = body.DisagreementThreshold
		}
		if body.GreyZoneLow > 0 {
			cur.GreyZoneLow = body.GreyZoneLow
		}
		if body.GreyZoneHigh > 0 {
			cur.GreyZoneHigh = body.GreyZoneHigh
		}
		if body.LargeOrderNotional > 0 {
			cur.LargeOrderNotional = body.LargeOrderNotional
		}
		if body.ConcentratedPosPct > 0 {
			cur.ConcentratedPosPct = body.ConcentratedPosPct
		}
		if body.TimeoutSeconds > 0 {
			cur.TimeoutSeconds = body.TimeoutSeconds
		}
		updated, err := svc.SetHITLAutonomy(ctx, cur, body.Actor, body.ReasonCode)
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, updated)
	})
	cashRepoPlanHandler := func(ctx khttp.Context) error {
		var body struct {
			Account string         `json:"account"`
			Quotes  biz.RepoQuotes `json:"quotes"`
		}
		if err := json.NewDecoder(ctx.Request().Body).Decode(&body); err != nil {
			return kerrors.BadRequest("TRADE_INVALID", "invalid json body")
		}
		plan, err := svc.CashRepoPlan(ctx, body.Account, body.Quotes)
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, plan)
	}
	r.POST("/api/trade/cash-repo/plan", cashRepoPlanHandler)
	r.POST("/v1/trade/cash-repo/plan", cashRepoPlanHandler)

	// V2 四层全天候资金矩阵、周度动态配权、免税 ETF 轮动、底仓 T+0 与六大极端实盘剧本端点（双挂 /api/trade/* 与 /v1/trade/*）。
	matrixSvc := biz.NewMatrixService(tradePortfolioAdapter{svc: svc}, nil)

	matrixHandler := func(ctx khttp.Context) error {
		q := ctx.Query()
		crisisTier, err := parseOptionalInt(q.Get("crisis_tier"))
		if err != nil {
			return kerrors.BadRequest("TRADE_INVALID", "invalid crisis_tier")
		}
		snap, err := matrixSvc.GetMatrix(ctx, biz.MatrixQuery{
			Account:     q.Get("account"),
			RegimeStage: q.Get("regime"),
			CrisisTier:  crisisTier,
		})
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, snap)
	}
	r.GET("/api/trade/matrix", matrixHandler)
	r.GET("/v1/trade/matrix", matrixHandler)

	rebalanceHandler := func(ctx khttp.Context) error {
		var body allocation.RebalanceInput
		if err := json.NewDecoder(ctx.Request().Body).Decode(&body); err != nil {
			return kerrors.BadRequest("TRADE_INVALID", "invalid json body")
		}
		res, err := matrixSvc.RebalanceWeights(ctx, body)
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, res)
	}
	r.POST("/api/trade/matrix/rebalance-weights", rebalanceHandler)
	r.POST("/v1/trade/matrix/rebalance-weights", rebalanceHandler)

	etfRotationHandler := func(ctx khttp.Context) error {
		return ctx.Result(http.StatusOK, matrixSvc.GetETFRotation(ctx))
	}
	r.GET("/api/trade/etf-rotation", etfRotationHandler)
	r.GET("/v1/trade/etf-rotation", etfRotationHandler)

	t0StatusHandler := func(ctx khttp.Context) error {
		return ctx.Result(http.StatusOK, matrixSvc.GetT0Status(ctx, ctx.Query().Get("account")))
	}
	r.GET("/api/trade/t0/status", t0StatusHandler)
	r.GET("/v1/trade/t0/status", t0StatusHandler)

	playbooksHandler := func(ctx khttp.Context) error {
		return ctx.Result(http.StatusOK, matrixSvc.GetPlaybooks(ctx, ctx.Query().Get("account")))
	}
	r.GET("/api/trade/playbooks", playbooksHandler)
	r.GET("/v1/trade/playbooks", playbooksHandler)

	// 实时 Perold 4-Way Implementation Shortfall + 区间 VWAP 滑点遥测端点（双挂 /api/trade/* 与 /v1/trade/*）。
	tcaLiveHandler := func(ctx khttp.Context) error {
		acct := ctx.Query().Get("account")
		orders, err := svc.Orders(ctx, acct)
		if err != nil {
			return tradeErr(err)
		}
		fills, err := svc.Fills(ctx, acct)
		if err != nil {
			return tradeErr(err)
		}
		closeBySym := map[string]float64{}
		if posReply, err := svc.ListPositions(ctx, &v1.ListPositionsRequest{Account: acct}); err == nil && posReply != nil {
			for _, p := range posReply.GetPositions() {
				if p.GetLastPrice() > 0 {
					closeBySym[p.GetSymbol()] = p.GetLastPrice()
				}
			}
		}
		summary := biz.ComputeLiveTCA(acct, orders, fills, closeBySym, time.Now().UTC())
		return ctx.Result(http.StatusOK, summary)
	}
	r.GET("/api/trade/tca/live", tcaLiveHandler)
	r.GET("/v1/trade/tca/live", tcaLiveHandler)

	// 机构执行算法（TWAP / UVWAP / POV / ICEBERG / LIMIT_SWEEP）计划预览与母单管理端点。
	deskAlgo := biz.NewAlgoExecutor(tradeServiceAlgoAdapter{svc: svc})

	algoPlanHandler := func(ctx khttp.Context) error {
		var body biz.AlgoPlanRequest
		if err := json.NewDecoder(ctx.Request().Body).Decode(&body); err != nil {
			return kerrors.BadRequest("TRADE_INVALID", "invalid json body")
		}
		preview, err := biz.PlanAlgo(body, body.Quote)
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, preview)
	}
	r.POST("/api/trade/algo/plan", algoPlanHandler)
	r.POST("/v1/trade/algo/plan", algoPlanHandler)

	algoSubmitHandler := func(ctx khttp.Context) error {
		var body biz.AlgoPlanRequest
		if err := json.NewDecoder(ctx.Request().Body).Decode(&body); err != nil {
			return kerrors.BadRequest("TRADE_INVALID", "invalid json body")
		}
		parent, err := deskAlgo.SubmitParent(ctx, body, body.Quote)
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, parent)
	}
	r.POST("/api/trade/algo/orders", algoSubmitHandler)
	r.POST("/v1/trade/algo/orders", algoSubmitHandler)

	algoListHandler := func(ctx khttp.Context) error {
		rows := deskAlgo.ListParents(ctx.Query().Get("account"))
		return ctx.Result(http.StatusOK, map[string]any{"orders": rows})
	}
	r.GET("/api/trade/algo/orders", algoListHandler)
	r.GET("/v1/trade/algo/orders", algoListHandler)

	algoCancelHandler := func(ctx khttp.Context) error {
		parent, err := deskAlgo.CancelParent(ctx, ctx.Vars().Get("parent_id"))
		if err != nil {
			return tradeErr(err)
		}
		return ctx.Result(http.StatusOK, parent)
	}
	r.POST("/api/trade/algo/orders/{parent_id}/cancel", algoCancelHandler)
	r.POST("/v1/trade/algo/orders/{parent_id}/cancel", algoCancelHandler)
}

type tradeServiceAlgoAdapter struct {
	svc *service.TradeService
}

func (a tradeServiceAlgoAdapter) Place(ctx context.Context, req biz.PlaceRequest) (biz.Order, error) {
	if a.svc == nil {
		return biz.Order{}, biz.ErrInvalid
	}
	res, err := a.svc.PlaceOrder(ctx, &v1.PlaceOrderRequest{
		ClientOrderId:   req.ClientOrderID,
		Account:         req.Account,
		Symbol:          req.Symbol,
		Side:            req.Side,
		Price:           req.Price,
		Volume:          int32(req.Volume),
		Source:          req.Source,
		Operator:        req.Operator,
		SignalId:        req.SignalID,
		StrategyVersion: req.StrategyVersion,
		IntentId:        req.IntentID,
		ReferencePrice:  req.ReferencePrice,
	})
	if err != nil {
		return biz.Order{}, err
	}
	return bizOrderFromProto(res), nil
}

func (a tradeServiceAlgoAdapter) Cancel(ctx context.Context, clientID string) (biz.Order, error) {
	if a.svc == nil {
		return biz.Order{}, biz.ErrInvalid
	}
	res, err := a.svc.CancelOrder(ctx, &v1.CancelOrderRequest{ClientOrderId: clientID})
	if err != nil {
		return biz.Order{}, err
	}
	return bizOrderFromProto(res), nil
}

func (a tradeServiceAlgoAdapter) Get(ctx context.Context, clientID string) (biz.Order, error) {
	if a.svc == nil {
		return biz.Order{}, biz.ErrInvalid
	}
	res, err := a.svc.GetOrder(ctx, &v1.GetOrderRequest{ClientOrderId: clientID})
	if err != nil {
		return biz.Order{}, err
	}
	return bizOrderFromProto(res), nil
}

func bizOrderFromProto(o *v1.Order) biz.Order {
	if o == nil {
		return biz.Order{}
	}
	book := biz.BookPaper
	if strings.EqualFold(o.GetAccount(), "LIVE") {
		book = biz.BookLive
	}
	return biz.Order{
		ClientOrderID:   o.GetClientOrderId(),
		Book:            book,
		Symbol:          o.GetSymbol(),
		Side:            o.GetSide(),
		Status:          o.GetStatus(),
		Price:           o.GetPrice(),
		Volume:          int(o.GetVolume()),
		Filled:          int(o.GetFilled()),
		Reason:          o.GetReason(),
		SignalID:        o.GetSignalId(),
		StrategyVersion: o.GetStrategyVersion(),
		IntentID:        o.GetIntentId(),
		ReferencePrice:  o.GetReferencePrice(),
	}
}

func parseOptionalInt(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	return strconv.Atoi(raw)
}

type tradePortfolioAdapter struct {
	svc *service.TradeService
}

func (a tradePortfolioAdapter) ReadPortfolio(ctx context.Context, account string) (biz.PortfolioSnapshot, error) {
	snap := biz.PortfolioSnapshot{Account: account}
	if a.svc == nil {
		return snap, nil
	}
	if acct, err := a.svc.GetAccount(ctx, &v1.GetAccountRequest{Account: account}); err == nil && acct != nil {
		if acct.GetEquity() > 0 {
			eq := acct.GetEquity()
			snap.Equity = &eq
		}
		// 严守「没取到 != 0」：未初始化/未注资账户（Equity==0 && Cash==0）保持 snap.Cash=nil，
		// 避免把空壳 LIVE 账户伪装成可用资金 0.00。
		if acct.GetEquity() > 0 || acct.GetCash() > 0 {
			cash := acct.GetCash()
			snap.Cash = &cash
		}
		snap.OpenHalted = acct.GetOpenHalted()
		snap.HaltReason = acct.GetHaltReason()
	}
	if posReply, err := a.svc.ListPositions(ctx, &v1.ListPositionsRequest{Account: account}); err == nil && posReply != nil {
		for _, p := range posReply.GetPositions() {
			snap.Positions = append(snap.Positions, biz.Position{
				Symbol:    p.GetSymbol(),
				Quantity:  int(p.GetQuantity()),
				Available: int(p.GetAvailable()),
				AvgCost:   p.GetAvgCost(),
				LastPrice: p.GetLastPrice(),
			})
		}
	}
	if orders, err := a.svc.Orders(ctx, account); err == nil {
		snap.Orders = orders
	}
	if cfg, err := a.svc.HITLAutonomy(); err == nil {
		mp := cfg.MacroMaxPos
		snap.MacroMaxPos = &mp
	}
	if chReply, err := a.svc.GetChannelStatus(ctx, &v1.GetChannelStatusRequest{}); err == nil && chReply != nil {
		wantLive := strings.EqualFold(account, "LIVE")
		for _, ch := range chReply.GetChannels() {
			name := strings.ToLower(strings.TrimSpace(ch.GetChannel()))
			if wantLive && name == "sim" {
				continue
			}
			if !wantLive && name != "sim" {
				continue
			}
			snap.BrokerChannel = name
			switch brokerif.Status(strings.ToLower(strings.TrimSpace(ch.GetStatus()))) {
			case brokerif.Connected, brokerif.Degraded:
				ok := true
				snap.BrokerConnected = &ok
			case brokerif.Down:
				ok := false
				snap.BrokerConnected = &ok
			}
			if wantLive && name == "qmt" {
				break
			}
		}
	}
	return snap, nil
}

func tradeErr(err error) error {
	if errors.Is(err, biz.ErrConflict) || errors.Is(err, biz.ErrUncertain) {
		return kerrors.Conflict("TRADE_CONFLICT", err.Error())
	}
	if errors.Is(err, biz.ErrInvalid) {
		return kerrors.BadRequest("TRADE_INVALID", err.Error())
	}
	if errors.Is(err, biz.ErrNotFound) {
		return kerrors.NotFound("TRADE_NOT_FOUND", err.Error())
	}
	return err
}

type orderView struct {
	ClientOrderID   string  `json:"client_order_id"`
	Account         string  `json:"account"`
	Symbol          string  `json:"symbol"`
	Side            string  `json:"side"`
	Status          string  `json:"status"`
	Price           float64 `json:"price"`
	Volume          int     `json:"volume"`
	Filled          int     `json:"filled"`
	Reason          string  `json:"reason"`
	SignalID        string  `json:"signal_id"`
	StrategyVersion string  `json:"strategy_version"`
	IntentID        string  `json:"intent_id,omitempty"`
	ReferencePrice  float64 `json:"reference_price,omitempty"`
	PriceType       string  `json:"price_type,omitempty"`
	Algo            string  `json:"algo,omitempty"`
	ParentOrderID   string  `json:"parent_order_id,omitempty"`
	// 业务深度方案 E-04：委托时间与来源，复盘与执行质量要用；时间为空表示没记录
	CreatedAt string `json:"created_at"`
	Source    string `json:"source"`
}

type fillView struct {
	ClientOrderID string  `json:"client_order_id"`
	Symbol        string  `json:"symbol"`
	Side          string  `json:"side"`
	Qty           int     `json:"qty"`
	Price         float64 `json:"price"`
	Amount        float64 `json:"amount"`
	Time          string  `json:"time"`
	// 业务深度方案 E-04：本笔费用与关联信号（trade_fill 早已落库，此前不透传）
	Fee      float64 `json:"fee"`
	SignalID string  `json:"signal_id"`
}

func orderViewOf(o biz.Order) orderView {
	account := "SIM"
	if o.Book == biz.BookLive {
		account = "LIVE"
	}
	return orderView{
		ClientOrderID: o.ClientOrderID, Account: account, Symbol: o.Symbol, Side: o.Side,
		Status: o.Status, Price: o.Price, Volume: o.Volume, Filled: o.Filled, Reason: o.Reason,
		SignalID: o.SignalID, StrategyVersion: o.StrategyVersion,
		IntentID: o.IntentID, ReferencePrice: o.ReferencePrice,
		PriceType: o.PriceType, Algo: o.Algo, ParentOrderID: o.ParentOrderID,
		CreatedAt: rfc3339(o.CreatedAt), Source: o.Source,
	}
}

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func fillViewOf(f biz.Fill) fillView {
	at := ""
	if !f.CreatedAt.IsZero() {
		at = f.CreatedAt.Format(time.RFC3339)
	}
	return fillView{
		ClientOrderID: f.ClientOrderID, Symbol: f.Symbol, Side: f.Side,
		Qty: f.Qty, Price: f.Price, Amount: f.Amount, Time: at, Fee: f.Fee, SignalID: f.SignalID,
	}
}
