package appcfg

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"server/ent"
	"server/pkg/params"
	"server/pkg/secret"
)

// 配置页写入 strategy_config 的 app.* 键。各服务启动后按这个缓存读取，盖过配置文件。

const (
	ttl = 5 * time.Second
	// retryAfter 是读库失败后的重试间隔：比 ttl 短，库恢复后登录与令牌校验尽快恢复。
	retryAfter = time.Second
)

type cache struct {
	client   *ent.Client
	mu       sync.Mutex
	at       time.Time
	rows     map[string]string
	revision int
	failed   bool
	// loaded 表示至少成功读过一次库；stale 表示本进程刚写过配置、缓存已知过期。
	// 两者只给 Lookup 用：安全键不能把「没读到」当成「没设置」。
	loaded   bool
	stale    bool
	broken   map[string]struct{} // 库里有密文但解不开的键
	receipts map[string]time.Time
}

// ErrUnavailable 表示现在没法确认这个键的真实取值（库读不到、密文解不开）。
var ErrUnavailable = errors.New("appcfg: value unavailable")

var (
	current atomic.Pointer[cache]
	missing atomic.Bool
)

// MarkMissing 声明本进程本该绑定参数库、但启动时没连上。此后 Lookup 一律返回
// ErrUnavailable，直到 Bind 成功；没有调用过它的进程（工具、单测）仍按「未绑定」处理。
func MarkMissing() { missing.Store(true) }

// Lookup 与 Get 读同一份缓存，但把「没设置」和「不知道」分开：
// 空串 + nil 表示库里确实没有这个键；ErrUnavailable 表示无法确认。
// 口令哈希、令牌版本号这类键必须用它——Get 在库故障时回空串，会让鉴权退回
// 配置文件里的旧口令并让已吊销的令牌复活。bound=false 表示本进程没有参数库。
func Lookup(ctx context.Context, key string) (value string, bound bool, err error) {
	c := current.Load()
	if c == nil {
		if missing.Load() {
			return "", true, ErrUnavailable
		}
		return "", false, nil
	}
	service, _ := params.Target(key)
	rows := c.snapshot(ctx, service)
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.loaded || c.stale {
		return "", true, ErrUnavailable
	}
	if _, bad := c.broken[key]; bad {
		return "", true, ErrUnavailable
	}
	return rows[key], true, nil
}

// Bind 让本进程之后的 Get 读这份库。各服务打开 ent 时调用一次。
func Bind(client *ent.Client) {
	if client == nil {
		return
	}
	current.Store(&cache{client: client})
	missing.Store(false)
}

// Get 返回一个键。没绑定或库暂时读不到时返回空字符串。
func Get(ctx context.Context, key string) string {
	if key == "" {
		return ""
	}
	c := current.Load()
	if c == nil {
		return ""
	}
	service, _ := params.Target(key)
	rows := c.snapshot(ctx, service)
	return rows[key]
}

// Snapshot 返回当前 app 配置的副本。
func Snapshot(ctx context.Context) map[string]string {
	c := current.Load()
	if c == nil {
		return map[string]string{}
	}
	return c.snapshot(ctx, "brain")
}

// Invalidate 丢掉当前缓存，让下一次 Get 重新读库。写入方（admin 配置保存/改口令）成功后调用：
// 否则「保存成功」后 5 秒内仍读旧值，改口令后立刻用新口令登录会被旧哈希拒掉。
func Invalidate() {
	c := current.Load()
	if c == nil {
		return
	}
	c.mu.Lock()
	// 旧值留着：紧接着的一次读库若失败，普通配置退回上一份而不是全部变成未设置。
	c.stale = true
	c.at = time.Time{}
	c.receipts = nil
	c.mu.Unlock()
}

func (c *cache) snapshot(ctx context.Context, service string) map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.ack(ctx, service)
	if c.rows != nil && time.Since(c.at) < ttl {
		return clone(c.rows)
	}
	// 缓存是全进程共用的：一个客户端断开不该让这次读库算失败、连累后面几秒的所有请求。
	loaded, broken, err := c.load(context.WithoutCancel(ctx))
	if err != nil {
		c.failed = true
		if c.rows == nil {
			c.rows = map[string]string{}
		}
		c.at = time.Now().Add(retryAfter - ttl)
		return clone(c.rows)
	}
	c.failed, c.loaded, c.stale, c.broken = false, true, false, broken
	if c.revision != loaded.Revision {
		c.receipts = nil
	}
	c.revision = loaded.Revision
	c.rows = loaded.Values
	c.at = time.Now()
	return clone(c.rows)
}

func (c *cache) load(ctx context.Context) (params.Snapshot, map[string]struct{}, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	snap, err := params.Read(ctx, c.client)
	if err != nil {
		return snap, nil, err
	}
	var broken map[string]struct{}
	// 读侧解密（配置中心 P1）：密钥类值在库内是 encv1: 密文，消费方只应看到明文。
	// 解密失败（主密钥不匹配/缺失）按「该键未配置」处理——fail-closed，不清空库内值。
	for k, v := range snap.Values {
		if v == "" || !params.Secret(k) {
			continue
		}
		plain, err := secret.DecryptValue(v)
		if err != nil {
			delete(snap.Values, k)
			if broken == nil {
				broken = map[string]struct{}{}
			}
			broken[k] = struct{}{}
			continue
		}
		snap.Values[k] = plain
	}
	return snap, broken, nil
}

func (c *cache) ack(ctx context.Context, service string) {
	if service == "unknown" {
		return
	}
	if time.Since(c.receipts[service]) < 30*time.Second {
		return
	}
	status := "cache_loaded"
	if c.failed {
		status = "failed"
	}
	ackCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if params.Record(ackCtx, c.client, service, "app_cache", c.revision, status) == nil {
		if c.receipts == nil {
			c.receipts = map[string]time.Time{}
		}
		c.receipts[service] = time.Now()
	}
}

func clone(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
