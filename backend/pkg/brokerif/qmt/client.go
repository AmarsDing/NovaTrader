// Package qmt 是面向迅投 MiniQMT（xtquant）边车网关的实盘通道适配器。
//
// 设计原则：
//   - 实现 brokerif.Adapter，直接复用 M08（R01–R16 风控链）与 M09（20 日准入闸门/幂等账本）；
//   - 支持沪深京（.SH/.SZ/.BJ）全市场与限价/对手方最优/五档即成剩撤/市价四种委托方式；
//   - 所有网络不确定错误一律归入 ErrTransportUnknown，禁止自动重发，必须按 client_order_id 只读查询；
//   - 接入 brokerif.Tracker 观测状态机，实时向运维与风控面回报通道健康与延迟。
package qmt

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"server/pkg/brokerif"
	"server/pkg/ems"
	"server/pkg/symbol"
)

const (
	Protocol = "novatrader-qmt-v1"
	Channel  = "qmt"
)

// ErrTransportUnknown 表示委托请求已发出但传输结局未知：必须按原 ClientID 只读查询，禁止重发。
var ErrTransportUnknown = errors.New("broker qmt: transport unknown; query original client_id, do not resubmit")

// IsTransportUnknown 判断错误是否属于“发单结果未知”族。
func IsTransportUnknown(err error) bool { return errors.Is(err, ErrTransportUnknown) }

var safeAccount = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
var safeClientID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:#-]{0,95}$`)

// Config 配置 MiniQMT 边车连接。生产环境强制 HTTPS/mTLS；仅本地回环开发允许 Bearertoken+HTTP。
type Config struct {
	URL            string
	AccountID      string
	Token          string // Bearer 鉴权令牌（可选，与 mTLS 可叠加）
	CAPEM          []byte
	CertificatePEM []byte
	PrivateKeyPEM  []byte
	AllowLoopback  bool // 仅允许 127.0.0.1/localhost HTTP 联调，非回环地址强制 HTTPS
	Timeout        time.Duration
	Track          *brokerif.Tracker
	Transport      http.RoundTripper // 可选注入（便于单测零端口运行）
}

type Client struct {
	base    string
	account string
	token   string
	http    *http.Client
	obs     *brokerif.Observer
}

// Health 描述 MiniQMT 边车与极速柜台连接状态。
type Health struct {
	Protocol         string  `json:"protocol"`
	Mode             string  `json:"mode"` // LIVE / SIM / DRYRUN
	AccountID        string  `json:"account_id"`
	Connected        bool    `json:"connected"`
	TerminalReady    bool    `json:"terminal_ready"`
	CanOpenLive      bool    `json:"can_open_live"`
	LatencyMS        float64 `json:"latency_ms"`
	TransportUnknown int     `json:"transport_unknown,omitempty"`
	EventSeq         int64   `json:"event_seq,omitempty"`
	Reason           string  `json:"reason,omitempty"`
}

// OrderReceipt 是 MiniQMT 网关返回的委托受理回执与当日委托条目。
type OrderReceipt struct {
	ClientID     string  `json:"client_id"`
	BrokerOrder  string  `json:"broker_order_id"`
	Symbol       string  `json:"symbol,omitempty"`
	Side         string  `json:"side,omitempty"`
	Price        float64 `json:"price,omitempty"`
	Volume       int     `json:"volume,omitempty"`
	PriceType    string  `json:"price_type,omitempty"`
	State        string  `json:"state"` // PENDING/ACKNOWLEDGED/CANCELLING/PARTIAL/FILLED/CANCELLED/REJECTED/UNKNOWN
	Duplicate    bool    `json:"duplicate"`
	BrokerACK    bool    `json:"broker_ack"`
	FilledVolume int     `json:"filled_volume"`
	FilledAmount float64 `json:"filled_amount"`
	Reason       string  `json:"reason,omitempty"`
}

// TradeReceipt 描述 MiniQMT 返回的单笔成交明细。
type TradeReceipt struct {
	ExecID      string  `json:"exec_id"`
	ClientID    string  `json:"client_id"`
	BrokerOrder string  `json:"broker_order_id"`
	Symbol      string  `json:"symbol"`
	Side        string  `json:"side"`
	Volume      int     `json:"volume"`
	Price       float64 `json:"price"`
	Amount      float64 `json:"amount"`
	TradedTime  float64 `json:"traded_time"`
}

// CancelReceipt 描述 MiniQMT 撤单请求回执。
type CancelReceipt struct {
	ClientID  string `json:"client_id"`
	Cancelled bool   `json:"cancelled"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
}

// BrokerEvent 描述网关异步回调队列（on_stock_order/trade/order_error/cancel_error 等）产出的单条事件。
type BrokerEvent struct {
	Seq     int64           `json:"seq"`
	Type    string          `json:"type"` // order / trade / order_error / cancel_error / connected / disconnected
	TS      float64         `json:"ts"`
	Payload json.RawMessage `json:"payload"`
}

// EventPollResult 是 /v1/events/poll 的游标拉取结果。
type EventPollResult struct {
	Events  []BrokerEvent `json:"events"`
	NextSeq int64         `json:"next_seq"`
	Dropped int           `json:"dropped"`
}

// AccountSnapshot 描述 MiniQMT 实时资金、持仓、当日委托与成交快照。
type AccountSnapshot struct {
	AccountID  string              `json:"account_id"`
	Balance    float64             `json:"balance"`
	Available  float64             `json:"available"`
	Frozen     float64             `json:"frozen"`
	Positions  []brokerif.Position `json:"positions"`
	Orders     []OrderReceipt      `json:"orders"`
	Trades     []TradeReceipt      `json:"trades"`
	ObservedAt float64             `json:"observed_at"`
}

// New 构造 MiniQMT 通道客户端。
func New(cfg Config) (*Client, error) {
	rawURL := strings.TrimSpace(cfg.URL)
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("broker qmt: invalid endpoint url")
	}
	if !safeAccount.MatchString(strings.TrimSpace(cfg.AccountID)) {
		return nil, errors.New("broker qmt: invalid account_id")
	}
	isLoopback := u.Hostname() == "127.0.0.1" || strings.EqualFold(u.Hostname(), "localhost") || u.Hostname() == "::1"
	switch u.Scheme {
	case "https":
		// ok
	case "http":
		if !cfg.AllowLoopback || !isLoopback {
			return nil, errors.New("broker qmt: https required for non-loopback endpoints")
		}
	default:
		return nil, errors.New("broker qmt: unsupported scheme")
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	if timeout < 500*time.Millisecond || timeout > 30*time.Second {
		return nil, errors.New("broker qmt: timeout out of range [500ms, 30s]")
	}
	transport := &http.Transport{
		TLSHandshakeTimeout:   3 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxConnsPerHost:       16,
		MaxIdleConnsPerHost:   4,
	}
	if u.Scheme == "https" && (len(cfg.CAPEM) > 0 || len(cfg.CertificatePEM) > 0 || len(cfg.PrivateKeyPEM) > 0) {
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if len(cfg.CAPEM) > 0 {
			roots := x509.NewCertPool()
			if !roots.AppendCertsFromPEM(cfg.CAPEM) {
				return nil, errors.New("broker qmt: invalid CA PEM")
			}
			tlsCfg.RootCAs = roots
		}
		if (len(cfg.CertificatePEM) > 0) != (len(cfg.PrivateKeyPEM) > 0) {
			return nil, errors.New("broker qmt: client cert and key must both be provided")
		}
		if len(cfg.CertificatePEM) > 0 {
			cert, err := tls.X509KeyPair(cfg.CertificatePEM, cfg.PrivateKeyPEM)
			if err != nil {
				return nil, errors.New("broker qmt: invalid client cert/key")
			}
			tlsCfg.Certificates = []tls.Certificate{cert}
		}
		transport.TLSClientConfig = tlsCfg
	}
	var rt http.RoundTripper = transport
	if cfg.Transport != nil {
		rt = cfg.Transport
	}
	c := &Client{
		base:    strings.TrimRight(rawURL, "/"),
		account: strings.TrimSpace(cfg.AccountID),
		token:   strings.TrimSpace(cfg.Token),
		http: &http.Client{
			Transport: rt,
			Timeout:   timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("broker qmt: redirects forbidden")
			},
		},
	}
	if cfg.Track != nil {
		c.obs = brokerif.NewObserver(cfg.Track, time.Now)
	}
	return c, nil
}

func (c *Client) Account() string     { return c.account }
func (c *Client) ChannelName() string { return Channel }
func (c *Client) Close()              { c.http.CloseIdleConnections() }

// Submit 实现 brokerif.Adapter：提交委托并返回柜台委托编号。
func (c *Client) Submit(ctx context.Context, order brokerif.Order) (string, error) {
	rcpt, err := c.SubmitOrder(ctx, order)
	if err != nil {
		return "", err
	}
	if rcpt.BrokerOrder != "" {
		return rcpt.BrokerOrder, nil
	}
	return rcpt.ClientID, nil
}

// SubmitOrder 提交委托并返回完整回执（含重复幂等标志与柜台 ACK 状态）。
func (c *Client) SubmitOrder(ctx context.Context, order brokerif.Order) (OrderReceipt, error) {
	if !safeClientID.MatchString(order.ClientID) {
		return OrderReceipt{}, errors.New("broker qmt: invalid client_id")
	}
	sym, err := symbol.Parse(order.Symbol)
	if err != nil {
		return OrderReceipt{}, fmt.Errorf("broker qmt: invalid symbol: %w", err)
	}
	if order.Side != brokerif.Buy && order.Side != brokerif.Sell {
		return OrderReceipt{}, fmt.Errorf("broker qmt: invalid side %q", order.Side)
	}
	if order.Volume <= 0 {
		return OrderReceipt{}, errors.New("broker qmt: volume must be positive")
	}
	pt := order.PriceType
	if pt == "" {
		pt = brokerif.PriceLimit
	}
	switch pt {
	case brokerif.PriceLimit, brokerif.PriceOpponent, brokerif.PriceBest5Cancel, brokerif.PriceMarket:
	default:
		return OrderReceipt{}, fmt.Errorf("broker qmt: unsupported price_type %q", pt)
	}
	if math.IsNaN(order.Price) || math.IsInf(order.Price, 0) || order.Price < 0 {
		return OrderReceipt{}, errors.New("broker qmt: invalid price")
	}
	if pt == brokerif.PriceLimit {
		if order.Price <= 0 {
			return OrderReceipt{}, errors.New("broker qmt: limit order requires positive price")
		}
		// 最小价位按品种取：股票 0.01，ETF/可转债 0.001。固定 0.01 会拒掉全部 ETF 报价。
		tick, err := ems.TickSizeForSymbol(order.Symbol)
		if err != nil {
			return OrderReceipt{}, fmt.Errorf("broker qmt: tick size: %w", err)
		}
		if !ems.OnTick(order.Price, tick) {
			return OrderReceipt{}, fmt.Errorf("broker qmt: limit price must align to %.3f tick", tick)
		}
	}
	payload := map[string]any{
		"order": map[string]any{
			"client_id":  order.ClientID,
			"symbol":     sym.Tongdaxin(),
			"side":       string(order.Side),
			"price":      fmt.Sprintf("%.2f", order.Price),
			"volume":     order.Volume,
			"price_type": string(pt),
		},
	}
	var out OrderReceipt
	if err := c.call(ctx, http.MethodPost, "/v1/qmt/orders", payload, &out, true); err != nil {
		return OrderReceipt{}, err
	}
	if out.ClientID != order.ClientID {
		c.noteFail()
		return OrderReceipt{}, fmt.Errorf("%w: client_id echo mismatch", ErrTransportUnknown)
	}
	c.noteOK()
	return out, nil
}

// Cancel 实现 brokerif.Adapter：按 client_id 撤单。
func (c *Client) Cancel(ctx context.Context, clientID string) error {
	out, err := c.CancelOrder(ctx, clientID)
	if err != nil {
		return err
	}
	if !out.Cancelled {
		return fmt.Errorf("broker qmt: cancel not executed (state=%s %s)", out.State, out.Reason)
	}
	return nil
}

// CancelOrder 按 client_id 撤单并返回完整回执（网络/5xx 不确定错误归入 ErrTransportUnknown，禁止盲目重发）。
func (c *Client) CancelOrder(ctx context.Context, clientID string) (CancelReceipt, error) {
	if !safeClientID.MatchString(clientID) {
		return CancelReceipt{}, errors.New("broker qmt: invalid client_id")
	}
	var out CancelReceipt
	if err := c.call(ctx, http.MethodPost, "/v1/qmt/cancels", map[string]any{"client_id": clientID}, &out, true); err != nil {
		return CancelReceipt{}, err
	}
	if out.ClientID == "" {
		out.ClientID = clientID
	}
	if out.ClientID != clientID {
		c.noteFail()
		return CancelReceipt{}, fmt.Errorf("%w: cancel client_id echo mismatch", ErrTransportUnknown)
	}
	c.noteOK()
	return out, nil
}

// Positions 实现 brokerif.Adapter：读取最新实时持仓。
func (c *Client) Positions(ctx context.Context) ([]brokerif.Position, error) {
	snap, err := c.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return snap.Positions, nil
}

// Snapshot 拉取资金、持仓、当日委托实时快照。
func (c *Client) Snapshot(ctx context.Context) (AccountSnapshot, error) {
	// 用指针区分缺字段与明确返回的零值，空数组与 null 也不可混用。
	var raw struct {
		AccountSnapshot
		Balance   *float64 `json:"balance"`
		Available *float64 `json:"available"`
		Frozen    *float64 `json:"frozen"`
	}
	if err := c.call(ctx, http.MethodGet, "/v1/qmt/snapshot", nil, &raw, false); err != nil {
		return AccountSnapshot{}, err
	}
	out := raw.AccountSnapshot
	if raw.Balance == nil || raw.Available == nil || raw.Frozen == nil || out.ObservedAt <= 0 || out.Orders == nil || out.Trades == nil || out.Positions == nil {
		c.noteFail()
		return AccountSnapshot{}, errors.New("broker qmt: incomplete account snapshot")
	}
	out.Balance, out.Available, out.Frozen = *raw.Balance, *raw.Available, *raw.Frozen
	if out.AccountID != c.account {
		c.noteFail()
		return AccountSnapshot{}, errors.New("broker qmt: snapshot account mismatch")
	}
	c.noteOK()
	return out, nil
}

// QueryOrder 只读查询单笔委托当前状态（用于 ErrTransportUnknown 后对账）。
func (c *Client) QueryOrder(ctx context.Context, clientID string) (OrderReceipt, error) {
	if !safeClientID.MatchString(clientID) {
		return OrderReceipt{}, errors.New("broker qmt: invalid client_id")
	}
	var out OrderReceipt
	if err := c.call(ctx, http.MethodGet, "/v1/qmt/orders/"+url.PathEscape(clientID), nil, &out, false); err != nil {
		return OrderReceipt{}, err
	}
	if out.ClientID != clientID {
		c.noteFail()
		return OrderReceipt{}, errors.New("broker qmt: query client_id mismatch")
	}
	c.noteOK()
	return out, nil
}

// QueryOrders 只读拉取当日全量委托列表（用于启动与盘中三方对账）。
func (c *Client) QueryOrders(ctx context.Context) ([]OrderReceipt, error) {
	var out struct {
		Orders []OrderReceipt `json:"orders"`
	}
	if err := c.call(ctx, http.MethodGet, "/v1/qmt/orders", nil, &out, false); err != nil {
		return nil, err
	}
	c.noteOK()
	return out.Orders, nil
}

// PollEvents 按游标拉取 MiniQMT 异步回调事件队列（/v1/events/poll）。
// 重试同一 sinceSeq 幂等安全，不会丢事件。
func (c *Client) PollEvents(ctx context.Context, sinceSeq int64, limit int) (EventPollResult, error) {
	if sinceSeq < 0 {
		return EventPollResult{}, errors.New("broker qmt: since_seq must be non-negative")
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	path := fmt.Sprintf("/v1/events/poll?since_seq=%d&limit=%d", sinceSeq, limit)
	var out EventPollResult
	if err := c.call(ctx, http.MethodGet, path, nil, &out, false); err != nil {
		return EventPollResult{}, err
	}
	c.noteOK()
	return out, nil
}

// Health 探测 MiniQMT 边车与柜台连通性。
func (c *Client) Health(ctx context.Context) (Health, error) {
	var out Health
	if err := c.call(ctx, http.MethodGet, "/v1/qmt/health", nil, &out, false); err != nil {
		return Health{}, err
	}
	if out.AccountID != c.account || !out.Connected {
		c.noteFail()
		return out, errors.New("broker qmt: terminal not connected or account mismatch")
	}
	c.noteOK()
	return out, nil
}

type envelope struct {
	Protocol  string          `json:"protocol"`
	AccountID string          `json:"account_id"`
	Payload   json.RawMessage `json:"payload"`
	Error     string          `json:"error"`
}

func (c *Client) call(ctx context.Context, method, path string, body any, dst any, writeOp bool) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("X-NT-Protocol", Protocol)
	req.Header.Set("X-NT-Account", c.account)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.noteFail()
		if writeOp {
			return fmt.Errorf("%w: %v", ErrTransportUnknown, err)
		}
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		c.noteFail()
		if writeOp {
			return fmt.Errorf("%w: read body: %v", ErrTransportUnknown, err)
		}
		return err
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		c.noteFail()
		if writeOp {
			return fmt.Errorf("%w: bad json response", ErrTransportUnknown)
		}
		return fmt.Errorf("broker qmt: bad json response (status %d)", resp.StatusCode)
	}
	if resp.StatusCode >= 500 {
		c.noteFail()
		if writeOp {
			return fmt.Errorf("%w: gateway %d %s", ErrTransportUnknown, resp.StatusCode, env.Error)
		}
		return fmt.Errorf("broker qmt: gateway %d %s", resp.StatusCode, env.Error)
	}
	if resp.StatusCode >= 400 {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || env.Error == "TRANSPORT_UNAVAILABLE_QUERY_ONLY" {
			c.noteFail()
		}
		if env.Error == "IDENTITY_CONFLICT" || env.Error == "TRANSPORT_UNAVAILABLE_QUERY_ONLY" {
			return fmt.Errorf("%w: %s", ErrTransportUnknown, env.Error)
		}
		return fmt.Errorf("broker qmt: rejected (%d): %s", resp.StatusCode, env.Error)
	}
	if env.Protocol != Protocol || env.AccountID != c.account {
		c.noteFail()
		if writeOp {
			return fmt.Errorf("%w: protocol or account mismatch", ErrTransportUnknown)
		}
		return errors.New("broker qmt: protocol or account mismatch")
	}
	if dst != nil {
		if len(bytes.TrimSpace(env.Payload)) == 0 || string(bytes.TrimSpace(env.Payload)) == "null" {
			c.noteFail()
			if writeOp {
				return fmt.Errorf("%w: empty payload", ErrTransportUnknown)
			}
			return errors.New("broker qmt: empty payload")
		}
		if err := json.Unmarshal(env.Payload, dst); err != nil {
			c.noteFail()
			if writeOp {
				return fmt.Errorf("%w: decode payload: %v", ErrTransportUnknown, err)
			}
			return err
		}
	}
	return nil
}

func (c *Client) noteOK() {
	if c.obs != nil {
		c.obs.Ok()
	}
}

func (c *Client) noteFail() {
	if c.obs != nil {
		c.obs.Fail()
	}
}

// 编译期接口断言：确保 *Client 完整实现 brokerif.Adapter。
var _ brokerif.Adapter = (*Client)(nil)
