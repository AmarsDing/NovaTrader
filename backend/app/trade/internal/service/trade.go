package service

import (
	"context"
	"errors"
	"time"

	v1 "server/api/trade/v1"
	"server/app/trade/internal/biz"
	"server/app/trade/internal/core"
	"server/pkg/brokerif"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/google/wire"
)

var ProviderSet = wire.NewSet(NewTradeService, NewAdmissionService, NewNavService)

type TradeService struct {
	v1.UnimplementedTradeServer
	v1.UnimplementedAutomationServer
	v1.UnimplementedPortfolioAllocationServer
	e    *biz.Engine
	ch   *brokerif.Tracker
	live *core.LiveChannel
}

func NewTradeService(e *biz.Engine, ch *brokerif.Tracker, live *core.LiveChannel) *TradeService {
	return &TradeService{e: e, ch: ch, live: live}
}

// GetChannelStatus 只回服务端真实跟踪的通道（G7）：sim 状态机由 core 心跳记账，
// emfile 状态机由 broker-gw 健康探测折算；两类「没接线」都不出现——
// 未配置 trade.broker_file 时 emfile 如实缺席，配置了起不来才以 down 现身。
func (s *TradeService) GetChannelStatus(context.Context, *v1.GetChannelStatusRequest) (*v1.ChannelStatusReply, error) {
	out := &v1.ChannelStatusReply{}
	if s.ch != nil {
		status, since := s.ch.Current()
		out.Channels = append(out.Channels, &v1.ChannelStatus{
			Channel: "sim", Status: string(status), Since: rfc3339(since),
		})
	}
	if s.live != nil && s.live.QMTTracker != nil {
		status, since := s.live.QMTTracker.Current()
		out.Channels = append(out.Channels, &v1.ChannelStatus{
			Channel: "qmt", Status: string(status), Since: rfc3339(since),
		})
	}
	if s.live != nil && s.live.Tracker != nil {
		status, since := s.live.Tracker.Current()
		out.Channels = append(out.Channels, &v1.ChannelStatus{
			Channel: "emfile", Status: string(status), Since: rfc3339(since),
		})
	}
	return out, nil
}

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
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

func (s *TradeService) PlaceOrder(ctx context.Context, req *v1.PlaceOrderRequest) (*v1.Order, error) {
	if req.GetBar() != nil {
		return nil, kerrors.BadRequest("CLIENT_MARKET_INPUT_DISABLED", "委托不能携带客户端撮合行情；模拟成交仅使用服务器行情")
	}
	in := biz.PlaceRequest{
		ClientOrderID: req.GetClientOrderId(), Account: req.GetAccount(), Symbol: req.GetSymbol(),
		Side: req.GetSide(), Price: req.GetPrice(), Volume: int(req.GetVolume()),
		Source: req.GetSource(), Operator: req.GetOperator(),
		SignalID: req.GetSignalId(), StrategyVersion: req.GetStrategyVersion(),
		IntentID: req.GetIntentId(), ReferencePrice: req.GetReferencePrice(),
	}
	o, err := s.e.Place(ctx, in)
	if err != nil {
		return nil, mapErr(err)
	}
	return toOrder(o), nil
}

// PreviewOrder 干跑（W5a）：同形请求只读校验+估算，不落单不记账。
func (s *TradeService) PreviewOrder(ctx context.Context, req *v1.PlaceOrderRequest) (*v1.OrderPreview, error) {
	if req.GetBar() != nil {
		return nil, kerrors.BadRequest("CLIENT_MARKET_INPUT_DISABLED", "预览不能携带客户端撮合行情")
	}
	p, err := s.e.Preview(ctx, biz.PlaceRequest{
		ClientOrderID: req.GetClientOrderId(), Account: req.GetAccount(), Symbol: req.GetSymbol(),
		Side: req.GetSide(), Price: req.GetPrice(), Volume: int(req.GetVolume()),
		Source: req.GetSource(), Operator: req.GetOperator(),
		SignalID: req.GetSignalId(), StrategyVersion: req.GetStrategyVersion(),
		ReferencePrice: req.GetReferencePrice(),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.OrderPreview{
		Accepted: p.Accepted, Reasons: p.Reasons,
		EstimatedAmount: p.Amount, Price: p.Price, Volume: int32(p.Volume),
		Side: p.Side, Symbol: p.Symbol,
	}
	if p.DistancePct != nil {
		out.PriceDistancePct = p.DistancePct
	}
	return out, nil
}

func (s *TradeService) CancelOrder(ctx context.Context, req *v1.CancelOrderRequest) (*v1.Order, error) {
	o, err := s.e.Cancel(ctx, req.GetClientOrderId())
	if err != nil {
		return nil, mapErr(err)
	}
	return toOrder(o), nil
}

func (s *TradeService) GetOrder(ctx context.Context, req *v1.GetOrderRequest) (*v1.Order, error) {
	o, err := s.e.Get(ctx, req.GetClientOrderId())
	if err != nil {
		return nil, mapErr(err)
	}
	return toOrder(o), nil
}

func (s *TradeService) ListPositions(ctx context.Context, req *v1.ListPositionsRequest) (*v1.ListPositionsReply, error) {
	rows, err := s.e.Positions(ctx, req.GetAccount())
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.ListPositionsReply{}
	for _, p := range rows {
		out.Positions = append(out.Positions, &v1.Position{
			Symbol: p.Symbol, Quantity: int32(p.Quantity), Available: int32(p.Available),
			AvgCost: p.AvgCost, LastPrice: p.LastPrice,
		})
	}
	return out, nil
}

func (s *TradeService) GetAccount(ctx context.Context, req *v1.GetAccountRequest) (*v1.Account, error) {
	view, err := s.e.Account(ctx, req.GetAccount())
	if err != nil {
		return nil, mapErr(err)
	}
	return toAccount(view), nil
}

func (s *TradeService) ApplyBar(ctx context.Context, req *v1.ApplyBarRequest) (*v1.ApplyBarReply, error) {
	return nil, kerrors.Forbidden("CLIENT_MARKET_INPUT_DISABLED", "公开接口不接受撮合行情；模拟账本由服务器行情驱动")
}

func (s *TradeService) RollDay(ctx context.Context, req *v1.RollDayRequest) (*v1.Account, error) {
	view, err := s.e.RollDay(ctx, req.GetAccount())
	if err != nil {
		return nil, mapErr(err)
	}
	return toAccount(view), nil
}

func (s *TradeService) Orders(ctx context.Context, account string) ([]biz.Order, error) {
	return s.e.Orders(ctx, account)
}

func (s *TradeService) Fills(ctx context.Context, account string) ([]biz.Fill, error) {
	return s.e.Fills(ctx, account)
}

func (s *TradeService) Confirm(ctx context.Context, clientID string) (biz.Order, error) {
	return s.e.Confirm(ctx, clientID)
}

func (s *TradeService) Reconcile(ctx context.Context, req *v1.ReconcileRequest) (*v1.ReconcileReply, error) {
	var remote []biz.RemotePosition
	for _, p := range req.GetPositions() {
		remote = append(remote, biz.RemotePosition{Symbol: p.GetSymbol(), Quantity: int(p.GetQuantity()), Available: int(p.GetAvailable())})
	}
	ok, diffs, err := s.e.Reconcile(ctx, req.GetAccount(), remote)
	if err != nil {
		return nil, mapErr(err)
	}
	return &v1.ReconcileReply{Matched: ok, OpenHalted: !ok, Diffs: diffs}, nil
}

// SeedLiveCashBaseline 是 LIVE 资金基线的唯一写入口（网关侧非 GET 一律 owner 闸门，
// gate.go 另有 trade.cash_baseline 审计动作名）。
func (s *TradeService) SeedLiveCashBaseline(ctx context.Context, req *v1.SeedLiveCashBaselineRequest) (*v1.Account, error) {
	view, err := s.e.SeedLiveCashBaseline(ctx, biz.LiveCashSeed{
		Available: req.GetAvailable(), Operator: req.GetOperator(), SourceNote: req.GetSourceNote(),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return toAccount(view), nil
}

func quoteOf(b *v1.Bar) *biz.Quote {
	if b == nil {
		return &biz.Quote{}
	}
	return &biz.Quote{
		Open: b.GetOpen(), High: b.GetHigh(), Low: b.GetLow(), Close: b.GetClose(),
		Volume: b.GetVolume(), LimitUp: b.GetLimitUp(), LimitDown: b.GetLimitDown(),
	}
}

func toOrder(o biz.Order) *v1.Order {
	account := "SIM"
	if o.Book == biz.BookLive {
		account = "LIVE"
	}
	return &v1.Order{
		ClientOrderId: o.ClientOrderID, Account: account, Symbol: o.Symbol, Side: o.Side,
		Status: o.Status, Price: o.Price, Volume: int32(o.Volume), Filled: int32(o.Filled),
		Reason: o.Reason, SignalId: o.SignalID, StrategyVersion: o.StrategyVersion,
		IntentId: o.IntentID, ReferencePrice: o.ReferencePrice,
	}
}

func toAccount(v biz.AccountView) *v1.Account {
	account := "SIM"
	if v.Book == biz.BookLive {
		account = "LIVE"
	}
	return &v1.Account{
		Account: account, Cash: v.Cash, Equity: v.Equity, RealizedPnl: v.RealizedPnL,
		UnrealizedPnl: v.UnrealizedPnL, PositionCount: int32(v.PositionCount),
		PaperDays: int32(v.PaperDays), OpenHalted: v.OpenHalted, HaltReason: v.HaltReason,
	}
}
