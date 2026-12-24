package core

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"server/pkg/events"
	"server/pkg/market"
	"server/pkg/symbol"
)

const (
	watchSourceTrade   = "trade"
	watchSourceUILease = "ui_lease"

	defaultUILeaseTTL = 90 * time.Second
	maxUILeaseTTL     = 300 * time.Second
	maxUILeaseSymbols = 200
)

// uiWatchLease 是桌面端/网关发布的活跃看盘订阅租约（source == "ui_lease"），
// 使任意当前查看的非持仓标的都能收到实时 1m Bar + 五档盘口流，到期自动回收。
type uiWatchLease struct {
	Version    int      `json:"version"`
	Owner      string   `json:"owner"`
	Symbols    []string `json:"symbols"`
	TTLSeconds int      `json:"ttl_seconds"`
}

func (w *Worker) clockNow() time.Time {
	if w.now != nil {
		return w.now()
	}
	return time.Now()
}

func (w *Worker) onWatchlist(msg *nats.Msg) {
	// No raw payload is logged. The lease is not an order and grants no trading
	// permission; it only requests an existing market stream on the private bus.
	if len(msg.Data) > 48*1024 {
		return
	}
	env, err := events.Unmarshal(msg.Data)
	if err != nil || env.Subject != events.SubjectMarketWatchlist {
		return
	}
	now := w.clockNow()
	switch env.Source {
	case watchSourceTrade:
		var lease market.TradeWatchLease
		if err := json.Unmarshal(env.Payload, &lease); err != nil || lease.Validate() != nil {
			return
		}
		w.uc.Watch().Set(lease.Owner, lease.Symbols, time.Duration(lease.TTLSeconds)*time.Second, now)
	case watchSourceUILease:
		var lease uiWatchLease
		if err := json.Unmarshal(env.Payload, &lease); err != nil {
			return
		}
		owner, syms, ttl, ok := validateUIWatchLease(lease)
		if !ok {
			return
		}
		w.uc.Watch().Set(owner, syms, ttl, now)
	default:
		return
	}
}

// validateUIWatchLease 校验并归一化 UI 活跃订阅租约：
//   - Owner 强制落入 ui_lease./ui. 命名空间，绝不覆盖 trade.* 租约；
//   - TTL 未填默认 90s，超过 300s 截断为 300s，负数拒绝；
//   - Symbols 上限 200 只，逐只规范为 Tongdaxin 代码并去重；空切片表示立即撤销该 owner 租约。
func validateUIWatchLease(l uiWatchLease) (owner string, syms []string, ttl time.Duration, ok bool) {
	if l.Version != 0 && l.Version != market.WatchLeaseVersion {
		return "", nil, 0, false
	}
	if l.TTLSeconds < 0 || len(l.Symbols) > maxUILeaseSymbols {
		return "", nil, 0, false
	}
	rawOwner := strings.TrimSpace(l.Owner)
	if rawOwner == "" || len(rawOwner) > 128 {
		return "", nil, 0, false
	}
	// 防止 ui_lease 伪造或覆盖 trade.* 所有权
	if strings.HasPrefix(rawOwner, "trade.") {
		return "", nil, 0, false
	}
	if strings.HasPrefix(rawOwner, "ui_lease.") || strings.HasPrefix(rawOwner, "ui.") {
		owner = rawOwner
	} else {
		owner = "ui_lease." + rawOwner
	}
	ttl = defaultUILeaseTTL
	if l.TTLSeconds > 0 {
		ttl = time.Duration(l.TTLSeconds) * time.Second
		if ttl > maxUILeaseTTL {
			ttl = maxUILeaseTTL
		}
	}
	seen := make(map[string]struct{}, len(l.Symbols))
	syms = make([]string, 0, len(l.Symbols))
	for _, raw := range l.Symbols {
		s, err := symbol.Parse(strings.TrimSpace(raw))
		if err != nil {
			return "", nil, 0, false
		}
		code := s.Tongdaxin()
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		syms = append(syms, code)
	}
	return owner, syms, ttl, true
}
