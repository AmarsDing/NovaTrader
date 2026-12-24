package gateway

import (
	"sync"
	"time"
)

const (
	// LoginMaxFailures 是同一 IP+账号在窗口内允许的连续失败次数（D-04e）。
	LoginMaxFailures = 5
	// LoginMaxPerIP 是同一来源地址不分账号的失败上限：只按 IP+账号计数时，
	// 每次换一个用户名就能无限试，并且每次都要付一次 bcrypt 的 CPU。
	LoginMaxPerIP = 20
	// LoginWindow 是失败计数窗口：窗口外的失败不累计。
	LoginWindow = 5 * time.Minute
	// LoginLockDuration 是触发上限后的锁定时长。
	LoginLockDuration = 5 * time.Minute
)

type loginEntry struct {
	failures     int
	windowStart  time.Time
	blockedUntil time.Time
	reported     bool
}

// LoginLimiter 是进程内的登录失败限流器（来源地址、来源地址+账号、已认设备三个维度各自计数）。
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

// Take 在校验口令之前先占一次额度，返回是否放行；被锁定时给出剩余等待时长。
// 先占后验是为了堵并发：几十个请求同时到时，若先查后记，全都能赶在第一次失败入账前通过。
// first 表示这是本次锁定期内第一个被挡下的请求（只在这时写审计，避免被用来灌表）。
func (l *LoginLimiter) Take(key string, max int) (retryAfter time.Duration, allowed, first bool) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if ok && e.blockedUntil.After(now) {
		first = !e.reported
		e.reported = true
		return e.blockedUntil.Sub(now), false, first
	}
	if !ok || now.Sub(e.windowStart) > LoginWindow || !e.blockedUntil.IsZero() {
		e = &loginEntry{windowStart: now}
		l.entries[key] = e
		l.pruneLocked(now)
	}
	e.failures++
	if e.failures >= max {
		e.blockedUntil = now.Add(LoginLockDuration)
	}
	return 0, true, false
}

// Refund 退回一次占用：口令正确、或请求在别的维度被挡下时调用。
func (l *LoginLimiter) Refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok {
		return
	}
	e.failures--
	e.blockedUntil = time.Time{}
	if e.failures <= 0 {
		delete(l.entries, key)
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
