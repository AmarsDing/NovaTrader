// Package pybridge 把外部受控 Python 策略插件适配为标准 rules.Strategy。
//
// 设计原则：
//   - 专业量化用户可用 Python（Pandas/NumPy/LightGBM 等）编写任意策略；
//   - 价格与风控仍由 NovaTrader Go 底座（M08 R01–R16 + M09 账本与准入）统一把关；
//   - Fail-closed：任何超时、网络错、JSON 畸形或非有限数一律视为 Filter=false / 无计划，绝不编造信号。
package pybridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"server/pkg/rules"
)

type Config struct {
	StrategyName string
	Endpoint     string // e.g. http://127.0.0.1:18090
	Token        string
	HoldDays     int // 默认最大持仓日数（缺省 5）
	Timeout      time.Duration
	Transport    http.RoundTripper // 可选注入（便于单测零端口运行）
	Price        rules.PriceParams
}

type Strategy struct {
	name     string
	endpoint string
	token    string
	holdDays int
	client   *http.Client
	price    rules.PriceParams
}

func New(cfg Config) (*Strategy, error) {
	name := strings.TrimSpace(cfg.StrategyName)
	if name == "" {
		return nil, errors.New("pybridge: strategy name required")
	}
	ep := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	u, err := url.Parse(ep)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("pybridge: invalid endpoint url")
	}
	isLoopback := u.Hostname() == "127.0.0.1" || strings.EqualFold(u.Hostname(), "localhost") || u.Hostname() == "::1"
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback {
			return nil, errors.New("pybridge: https required for non-loopback endpoints")
		}
	default:
		return nil, errors.New("pybridge: unsupported endpoint scheme")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	price := cfg.Price
	if price == (rules.PriceParams{}) {
		price = rules.DefaultPrice()
	}
	holdDays := cfg.HoldDays
	if holdDays <= 0 {
		holdDays = 5
	}
	return &Strategy{
		name:     name,
		endpoint: ep,
		token:    strings.TrimSpace(cfg.Token),
		holdDays: holdDays,
		client: &http.Client{
			Timeout:   timeout,
			Transport: cfg.Transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("pybridge: redirects forbidden")
			},
		},
		price: price,
	}, nil
}

// BuyLevels 实现 backtest.Pricer：与内置模板同口径生成入场上限/止损/止盈，防回测零止损。
func (s *Strategy) BuyLevels(snap rules.Snapshot, ref float64) (limit, stop, take float64, err error) {
	lv, err := s.price.Buy(snap, ref)
	if err != nil {
		return 0, 0, 0, err
	}
	return lv.EntryHigh, lv.StopLoss, lv.TakeProfit, nil
}

func (s *Strategy) Name() string { return s.name }

type evalResponse struct {
	Pass     bool    `json:"pass"`
	Score    float64 `json:"score"`
	Price    float64 `json:"price"`
	HoldDays int     `json:"hold_days"`
	Reason   string  `json:"reason"`
	Exit     bool    `json:"exit"`
	ExitKind string  `json:"exit_kind"`
}

func (s *Strategy) eval(ctx context.Context, action string, snap rules.Snapshot, pos *rules.Position) (evalResponse, bool) {
	payload := map[string]any{
		"strategy": s.name,
		"action":   action,
		"snapshot": snap,
	}
	if pos != nil {
		payload["position"] = pos
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return evalResponse{}, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint+"/v1/strategy/eval", bytes.NewReader(raw))
	if err != nil {
		return evalResponse{}, false
	}
	req.Header.Set("Content-Type", "application/json")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return evalResponse{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return evalResponse{}, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return evalResponse{}, false
	}
	var out evalResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return evalResponse{}, false
	}
	if math.IsNaN(out.Score) || math.IsInf(out.Score, 0) || math.IsNaN(out.Price) || math.IsInf(out.Price, 0) {
		return evalResponse{}, false
	}
	return out, true
}

func (s *Strategy) Filter(ctx context.Context, snap rules.Snapshot) bool {
	res, ok := s.eval(ctx, "filter", snap, nil)
	return ok && res.Pass
}

func (s *Strategy) Score(ctx context.Context, snap rules.Snapshot) float64 {
	res, ok := s.eval(ctx, "score", snap, nil)
	if !ok {
		return 0
	}
	if res.Score < 0 {
		return 0
	}
	if res.Score > 100 {
		return 100
	}
	return res.Score
}

func (s *Strategy) EntryPlan(ctx context.Context, snap rules.Snapshot) (rules.Plan, bool) {
	res, ok := s.eval(ctx, "entry", snap, nil)
	if !ok || !res.Pass {
		return rules.Plan{}, false
	}
	px := res.Price
	if px <= 0 {
		px = snap.Last()
	}
	if px <= 0 {
		return rules.Plan{}, false
	}
	hold := res.HoldDays
	if hold <= 0 {
		hold = s.holdDays // 与 ExitPlan 的时间止损同一口径
	}
	reason := strings.TrimSpace(res.Reason)
	if reason == "" {
		reason = "Python 策略 " + s.name
	}
	return rules.Plan{Side: rules.SideBuy, Price: px, HoldDays: hold, Reason: reason}, true
}

func validExitKind(kind string) string {
	switch kind {
	case rules.ExitStopLoss, rules.ExitBadNews, rules.ExitTakeProfit, rules.ExitSentiment, rules.ExitTime:
		return kind
	default:
		return rules.ExitTakeProfit
	}
}

func (s *Strategy) ExitPlan(ctx context.Context, snap rules.Snapshot, pos rules.Position) (rules.Plan, bool) {
	// 严守 A 股盘前禁卖与 T+1（Available<=0 不可卖）硬约束
	if snap.Today == nil || pos.Available <= 0 {
		return rules.Plan{}, false
	}
	if res, ok := s.eval(ctx, "exit", snap, &pos); ok && res.Exit {
		sellPx, err := s.price.SellPrice(snap)
		if err != nil || sellPx <= 0 {
			sellPx = snap.Last()
		}
		px := sellPx
		if res.Price > 0 && sellPx > 0 && res.Price > sellPx {
			px = math.Round(res.Price*100) / 100
		}
		if px > 0 {
			reason := strings.TrimSpace(res.Reason)
			if reason == "" {
				reason = "Python 策略 " + s.name + " 离场"
			}
			return rules.Plan{Side: rules.SideSell, Price: px, Shares: pos.Available, Reason: reason, ExitKind: validExitKind(res.ExitKind)}, true
		}
	}
	// 默认兜底走统一规则离场（止损/利空/止盈/退潮/时间）
	return rules.Exit(snap, pos, s.holdDays, s.price)
}

var _ rules.Strategy = (*Strategy)(nil)
