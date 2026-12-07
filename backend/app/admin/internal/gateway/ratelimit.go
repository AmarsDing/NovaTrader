package gateway

import (
	"sync"
	"time"
)

const (
	// LoginMaxFailures 是同一 IP+账号在窗口内允许的连续失败次数（D-04e）。
	LoginMaxFailures = 5
	// LoginWindow 是失败计数窗口：窗口外的失败不累计。
	LoginWindow = 5 * time.Minute
	// LoginLockDuration 是触发上限后的锁定时长。
	LoginLockDuration = 5 * time.Minute
)

type loginEntry struct {
	failures     int
	windowStart  time.Time
	blockedUntil time.Time
}

// LoginLimiter 是进程内的登录失败限流器（按 IP+账号）。
// 单实例部署够用；多副本时需要换成共享存储（Redis），此处不改存储依赖。
type LoginLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]*loginEntry
}

// NewLoginLimiter 构造限流器；now 为空时用 time.Now。
func NewLoginLimiter(now func() time.Time) *LoginLimiter {
	if now == nil {
		now = time.Now
	}
	return &LoginLimiter{now: now, entries: map[string]*loginEntry{}}
}

// Allow 返回是否放行；被锁定时同时返回剩余等待时长。
func (l *LoginLimiter) Allow(key string) (time.Duration, bool) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok {
		return 0, true
	}
	if e.blockedUntil.After(now) {
		return e.blockedUntil.Sub(now), false
	}
	if now.Sub(e.windowStart) > LoginWindow {
		delete(l.entries, key)
	}
	return 0, true
}

// Fail 记一次失败；达到上限后锁定 LoginLockDuration。
func (l *LoginLimiter) Fail(key string) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok || now.Sub(e.windowStart) > LoginWindow {
		l.entries[key] = &loginEntry{failures: 1, windowStart: now}
		l.pruneLocked(now)
		return
	}
	e.failures++
	if e.failures >= LoginMaxFailures {
		e.blockedUntil = now.Add(LoginLockDuration)
		e.failures = 0
		e.windowStart = now
	}
}

// Reset 在登录成功后清空该 key 的失败记录。
func (l *LoginLimiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

// pruneLocked 防止攻击者用大量账号名撑爆进程内存；只在 entry 数过大时清理过期项。
func (l *LoginLimiter) pruneLocked(now time.Time) {
	if len(l.entries) < 1024 {
		return
	}
	for key, e := range l.entries {
		if !e.blockedUntil.After(now) && now.Sub(e.windowStart) > LoginWindow {
			delete(l.entries, key)
		}
	}
}
