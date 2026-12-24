package biz

import (
	"context"
	"fmt"
	"math"
	"strconv"

	"server/pkg/brokerif"
	"server/pkg/brokerif/qmt"
	"server/pkg/brokerif/remote"
	"server/pkg/ems"
	"server/pkg/symbol"
)

// LiveSubmitReceipt 是实盘券商通道提交委托的统一回执。
// State 取值覆盖 MiniQMT（ACKNOWLEDGED/PENDING/UNKNOWN/REJECTED）与
// 东财文件单（FILE_PUBLISHED/UNKNOWN）。
type LiveSubmitReceipt struct {
	ClientOrderID string
	BrokerOrderID string
	State         string
	Duplicate     bool
	Reason        string
}

// LiveCancelReceipt 是实盘券商通道撤单的统一回执。
type LiveCancelReceipt struct {
	ClientOrderID string
	Cancelled     bool
	State         string
	Reason        string
}

// LiveBroker 统一抽象所有实盘执行通道（MiniQMT 为主通道，东财文件单 emfile 为降级备通道）。
// 业务引擎仅面向该接口，彻底消除对 eastmoney-file 的硬编码锁死。
// CancelLive 接收完整 Order 以严格按 order.Channel 锚定原提交通道，绝不跨通道撤单。
type LiveBroker interface {
	ChannelName() string
	SubmitLive(ctx context.Context, order Order) (LiveSubmitReceipt, error)
	CancelLive(ctx context.Context, requestID string, order Order) (LiveCancelReceipt, error)
	IsTransportUnknown(err error) bool
}

// QMTSubmitter 是 MiniQMT 通道的最小客户端接口，*qmt.Client 天然实现。
type QMTSubmitter interface {
	ChannelName() string
	SubmitOrder(ctx context.Context, order brokerif.Order) (qmt.OrderReceipt, error)
	CancelOrder(ctx context.Context, clientID string) (qmt.CancelReceipt, error)
}

type qmtLiveBroker struct {
	cli QMTSubmitter
}

// NewQMTLiveBroker 将 MiniQMT 客户端适配为统一 LiveBroker（主实盘通道）。
func NewQMTLiveBroker(cli QMTSubmitter) LiveBroker {
	if cli == nil {
		return nil
	}
	return &qmtLiveBroker{cli: cli}
}

func (b *qmtLiveBroker) ChannelName() string {
	if name := b.cli.ChannelName(); name != "" {
		return name
	}
	return ChannelQMT
}

func (b *qmtLiveBroker) SubmitLive(ctx context.Context, order Order) (LiveSubmitReceipt, error) {
	parsed, err := symbol.Parse(order.Symbol)
	if err != nil {
		return LiveSubmitReceipt{}, fmt.Errorf("证券代码非法：%v", err)
	}
	canonicalSym := parsed.Tongdaxin()
	tick, err := ems.TickSizeForSymbol(canonicalSym)
	if err != nil {
		return LiveSubmitReceipt{}, fmt.Errorf("无法确定证券 %s 最小变动价位：%v", canonicalSym, err)
	}
	pt := brokerif.PriceType(order.PriceType)
	if pt == "" {
		pt = brokerif.PriceLimit
	}
	switch pt {
	case brokerif.PriceLimit, brokerif.PriceOpponent, brokerif.PriceBest5Cancel, brokerif.PriceMarket:
	default:
		return LiveSubmitReceipt{}, fmt.Errorf("不支持的委托报价类型：%q", pt)
	}
	if math.IsNaN(order.Price) || math.IsInf(order.Price, 0) || order.Price < 0 {
		return LiveSubmitReceipt{}, fmt.Errorf("价格 %.4f 非法", order.Price)
	}
	if pt == brokerif.PriceLimit {
		if order.Price <= 0 || !ems.OnTick(order.Price, tick) {
			return LiveSubmitReceipt{}, fmt.Errorf("限价单价格 %.4f 不是 %.3f 最小变动价位", order.Price, tick)
		}
	} else if order.Price > 0 && !ems.OnTick(order.Price, tick) {
		return LiveSubmitReceipt{}, fmt.Errorf("保护价 %.4f 不是 %.3f 最小变动价位", order.Price, tick)
	}
	rcpt, err := b.cli.SubmitOrder(ctx, brokerif.Order{
		ClientID:  order.ClientOrderID,
		Symbol:    canonicalSym,
		Side:      brokerif.Side(order.Side),
		Price:     order.Price,
		Volume:    order.Volume,
		PriceType: pt,
	})
	if err != nil {
		return LiveSubmitReceipt{}, err
	}
	return LiveSubmitReceipt{
		ClientOrderID: rcpt.ClientID,
		BrokerOrderID: rcpt.BrokerOrder,
		State:         rcpt.State,
		Duplicate:     rcpt.Duplicate,
		Reason:        rcpt.Reason,
	}, nil
}

func (b *qmtLiveBroker) CancelLive(ctx context.Context, _ string, order Order) (LiveCancelReceipt, error) {
	if order.Channel != "" && order.Channel != b.ChannelName() {
		return LiveCancelReceipt{}, fmt.Errorf("%w: 委托 %s 原提交通道为 %s，禁止经 %s 撤单", ErrInvalid, order.ClientOrderID, order.Channel, b.ChannelName())
	}
	rcpt, err := b.cli.CancelOrder(ctx, order.ClientOrderID)
	if err != nil {
		return LiveCancelReceipt{}, err
	}
	return LiveCancelReceipt{
		ClientOrderID: rcpt.ClientID,
		Cancelled:     rcpt.Cancelled,
		State:         rcpt.State,
		Reason:        rcpt.Reason,
	}, nil
}

func (b *qmtLiveBroker) IsTransportUnknown(err error) bool {
	return qmt.IsTransportUnknown(err)
}

type emFileLiveBroker struct {
	fb FileBroker
}

// NewEMFileLiveBroker 将东财文件单客户端（FileBroker）适配为统一 LiveBroker（降级备通道）。
func NewEMFileLiveBroker(fb FileBroker) LiveBroker {
	if fb == nil {
		return nil
	}
	return &emFileLiveBroker{fb: fb}
}

func (b *emFileLiveBroker) ChannelName() string { return ChannelEMFile }

func (b *emFileLiveBroker) SubmitLive(ctx context.Context, order Order) (LiveSubmitReceipt, error) {
	cmd, err := liveBrokerOrder(order)
	if err != nil {
		return LiveSubmitReceipt{}, err
	}
	rcpt, err := b.fb.Submit(ctx, cmd)
	if err != nil {
		return LiveSubmitReceipt{}, err
	}
	return LiveSubmitReceipt{
		ClientOrderID: order.ClientOrderID,
		State:         rcpt.State,
		Reason:        rcpt.Reason,
	}, nil
}

func (b *emFileLiveBroker) CancelLive(ctx context.Context, requestID string, order Order) (LiveCancelReceipt, error) {
	if order.Channel != "" && order.Channel != b.ChannelName() {
		return LiveCancelReceipt{}, fmt.Errorf("%w: 委托 %s 原提交通道为 %s，禁止经 %s 撤单", ErrInvalid, order.ClientOrderID, order.Channel, b.ChannelName())
	}
	rcpt, err := b.fb.Cancel(ctx, requestID, order.ClientOrderID)
	if err != nil {
		return LiveCancelReceipt{}, err
	}
	return LiveCancelReceipt{
		ClientOrderID: order.ClientOrderID,
		Cancelled:     rcpt.State == "FILE_PUBLISHED",
		State:         rcpt.State,
		Reason:        rcpt.Reason,
	}, nil
}

func (b *emFileLiveBroker) IsTransportUnknown(err error) bool {
	return remote.IsTransportUnknown(err)
}

// FallbackLiveBroker 支持主备多通道路由：优先 MiniQMT（主），当主通道不可用/未配置时
// 自动降级到东财文件单 emfile（备）。
// 纪律：
//   - 下单时按当前主备健康状态选定通道并写入 order.Channel；发单（SubmitLive）与撤单
//     （CancelLive）都只认 order.Channel。主备是两家券商的两个账户，确认窗内通道切换
//     不得把单子改道——否则持仓、资金与撤单全部对不上；
//   - 原通道不可用时 fail-closed 拒绝，绝不跨通道；
//   - 任一已发出请求的 transport_unknown 绝不跨通道重试！
type FallbackLiveBroker struct {
	Primary       LiveBroker
	PrimaryReady  func() bool
	Fallback      LiveBroker
	FallbackReady func() bool
}

func (f *FallbackLiveBroker) active() LiveBroker {
	if f == nil {
		return nil
	}
	if f.Primary != nil && (f.PrimaryReady == nil || f.PrimaryReady()) {
		return f.Primary
	}
	if f.Fallback != nil && (f.FallbackReady == nil || f.FallbackReady()) {
		return f.Fallback
	}
	// Fail-closed：主备通道均未就绪时绝不回退到已宕机通道，返回 nil 阻断新单。
	return nil
}

func (f *FallbackLiveBroker) brokerForChannel(channel string) (LiveBroker, error) {
	if f == nil {
		return nil, fmt.Errorf("%w: 实盘券商通道未装配", ErrInvalid)
	}
	if channel == "" {
		b := f.active()
		if b == nil {
			return nil, fmt.Errorf("%w: 实盘券商通道未装配", ErrInvalid)
		}
		return b, nil
	}
	if f.Primary != nil && f.Primary.ChannelName() == channel {
		if f.PrimaryReady != nil && !f.PrimaryReady() {
			return nil, fmt.Errorf("%w: 原提交通道 %s 当前不可用，fail-closed 拒绝跨通道操作", ErrInvalid, channel)
		}
		return f.Primary, nil
	}
	if f.Fallback != nil && f.Fallback.ChannelName() == channel {
		if f.FallbackReady != nil && !f.FallbackReady() {
			return nil, fmt.Errorf("%w: 原提交通道 %s 当前不可用，fail-closed 拒绝跨通道操作", ErrInvalid, channel)
		}
		return f.Fallback, nil
	}
	return nil, fmt.Errorf("%w: 未装配原提交通道 %s，拒绝跨通道操作", ErrInvalid, channel)
}

func (f *FallbackLiveBroker) ChannelName() string {
	if b := f.active(); b != nil {
		return b.ChannelName()
	}
	return ""
}

func (f *FallbackLiveBroker) SubmitLive(ctx context.Context, order Order) (LiveSubmitReceipt, error) {
	b, err := f.brokerForChannel(order.Channel)
	if err != nil {
		return LiveSubmitReceipt{}, err
	}
	return b.SubmitLive(ctx, order)
}

func (f *FallbackLiveBroker) CancelLive(ctx context.Context, requestID string, order Order) (LiveCancelReceipt, error) {
	b, err := f.brokerForChannel(order.Channel)
	if err != nil {
		return LiveCancelReceipt{}, err
	}
	return b.CancelLive(ctx, requestID, order)
}

func (f *FallbackLiveBroker) IsTransportUnknown(err error) bool {
	return qmt.IsTransportUnknown(err) || remote.IsTransportUnknown(err)
}

// liveBrokerOrder 把本地委托翻成东财文件单载荷。价格必须是合法的最小变动价位
// （股票 0.01，ETF/可转债 0.001）——传输层契约不许代为入舍，入不了位的本地直接判明确错误。
func liveBrokerOrder(order Order) (remote.Order, error) {
	parsed, err := symbol.Parse(order.Symbol)
	if err != nil {
		return remote.Order{}, fmt.Errorf("证券代码非法：%v", err)
	}
	tick, err := ems.TickSizeForSymbol(parsed.Tongdaxin())
	if err != nil {
		return remote.Order{}, fmt.Errorf("无法确定证券 %s 最小变动价位：%v", order.Symbol, err)
	}
	if order.Price <= 0 || math.IsNaN(order.Price) || math.IsInf(order.Price, 0) || !ems.OnTick(order.Price, tick) {
		return remote.Order{}, fmt.Errorf("价格 %.4f 不是 %.3f 最小变动价位", order.Price, tick)
	}
	prec := 2
	if tick < 0.005 {
		prec = 3
	}
	return remote.Order{
		SID:    order.ClientOrderID,
		Symbol: parsed.EastMoney(),
		Side:   order.Side,
		Price:  strconv.FormatFloat(order.Price, 'f', prec, 64),
		Volume: order.Volume,
	}, nil
}

// 编译期断言确保 *qmt.Client 满足 QMTSubmitter。
var _ QMTSubmitter = (*qmt.Client)(nil)
