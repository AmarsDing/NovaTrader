package appcfg

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Lookup 要把「库里没有」与「不知道」分开，鉴权才能在库故障时拒绝而不是退回默认值。
func TestLookupSeparatesUnsetFromUnknown(t *testing.T) {
	saved, wasMissing := current.Load(), missing.Load()
	t.Cleanup(func() { current.Store(saved); missing.Store(wasMissing) })
	ctx := context.Background()

	current.Store(nil)
	missing.Store(false)
	if _, bound, err := Lookup(ctx, "app.auth.a.pwd_epoch"); bound || err != nil {
		t.Fatalf("没有参数库的进程：bound=%v err=%v", bound, err)
	}
	MarkMissing()
	if _, bound, err := Lookup(ctx, "app.auth.a.pwd_epoch"); !bound || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("启动时没连上库应报不可用：bound=%v err=%v", bound, err)
	}

	fresh := time.Now()
	c := &cache{at: fresh, rows: map[string]string{"app.auth.a.pwd_epoch": "3"}, loaded: true, broken: map[string]struct{}{"app.auth.a.password_hash": {}}}
	// 目标服务为 unknown 的键不写回执，用不到数据库连接。
	current.Store(c)
	c.receipts = map[string]time.Time{"admin": fresh, "auth": fresh, "unknown": fresh}
	if v, _, err := Lookup(ctx, "app.auth.a.pwd_epoch"); err != nil || v != "3" {
		t.Fatalf("%q %v", v, err)
	}
	if v, _, err := Lookup(ctx, "app.auth.b.pwd_epoch"); err != nil || v != "" {
		t.Fatalf("库里没有的键应为空且无错：%q %v", v, err)
	}
	if _, _, err := Lookup(ctx, "app.auth.a.password_hash"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("密文解不开不能当成没设置：%v", err)
	}
	// 本进程刚写过、随后读库失败：普通配置沿用旧值，安全键报不可用。
	c.stale = true
	if v := Get(ctx, "app.auth.a.pwd_epoch"); v != "3" {
		t.Fatalf("普通读取应沿用上一份：%q", v)
	}
	if _, _, err := Lookup(ctx, "app.auth.a.pwd_epoch"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("已知过期的缓存不能用于鉴权：%v", err)
	}
}
