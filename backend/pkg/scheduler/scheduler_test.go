package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"server/pkg/tradecal"
)

func sh(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", s, tradecal.Shanghai())
	if err != nil {
		panic(err)
	}
	return t
}

func TestSkipsHolidayAndMakeupWeekend(t *testing.T) {
	mem := NewMemory()
	var ran []string
	job := Job{
		Name: "scan", Spec: "0 10 * * *", TradingDayOnly: true, MaxDelay: time.Hour,
		Run: func(context.Context) error {
			ran = append(ran, "scan")
			return nil
		},
	}
	s := New(tradecal.Default, mem, job)
	if err := s.Tick(context.Background(), sh("2026-10-01 10:05:00")); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 0 {
		t.Fatal("holiday must not run")
	}
	if err := s.Tick(context.Background(), sh("2026-10-10 10:05:00")); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 0 {
		t.Fatal("exchange is closed on a makeup Saturday")
	}
	if err := s.Tick(context.Background(), sh("2026-10-09 10:05:00")); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 1 {
		t.Fatal("trading day should run")
	}
	if err := s.Tick(context.Background(), sh("2026-10-09 10:20:00")); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 1 {
		t.Fatal("same slot ran twice")
	}
}

func TestFailingJobDoesNotBlockOthersAndCoolsDown(t *testing.T) {
	mem := NewMemory()
	fails := 0
	bad := Job{
		Name: "bad", Spec: "0 9 * * *", TradingDayOnly: true, MaxDelay: time.Hour,
		Run: func(context.Context) error { fails++; return errors.New("boom") },
	}
	goodRan := 0
	good := Job{
		Name: "good", Spec: "10 9 * * *", TradingDayOnly: true, MaxDelay: time.Hour,
		Run: func(context.Context) error { goodRan++; return nil },
	}
	s := New(tradecal.Default, mem, bad, good)
	// 09:12 两个作业都到期：bad 失败不能让同轮的 good 一起停摆。
	if err := s.Tick(context.Background(), sh("2026-10-08 09:12:00")); err == nil {
		t.Fatal("应返回失败作业的错误")
	}
	if fails != 1 || goodRan != 1 {
		t.Fatalf("fails=%d goodRan=%d（失败作业不应阻断后续作业）", fails, goodRan)
	}
	// 同一个 slot 进入冷却：下一拍不再重跑，避免长作业每 20 秒重来一轮饿死调度器。
	if err := s.Tick(context.Background(), sh("2026-10-08 09:13:00")); err != nil {
		t.Fatal(err)
	}
	if fails != 1 {
		t.Fatalf("冷却期内不应重跑：fails=%d", fails)
	}
}

func TestCatchUpRetryAndDependency(t *testing.T) {
	mem := NewMemory()
	attempts := 0
	parent := Job{
		Name: "parent", Spec: "0 9 * * *", TradingDayOnly: true,
		Retry: 1, Timeout: time.Second,
		Run: func(context.Context) error {
			attempts++
			if attempts == 1 {
				return errors.New("temporary")
			}
			return nil
		},
	}
	childRan := 0
	child := Job{
		Name: "child", Spec: "5 9 * * *", TradingDayOnly: true, DependsOn: []string{"parent"},
		Run: func(context.Context) error {
			childRan++
			return nil
		},
	}
	s := New(tradecal.Default, mem, child, parent)
	if err := s.Tick(context.Background(), sh("2026-10-08 09:06:00")); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || childRan != 1 {
		t.Fatalf("attempts=%d child=%d", attempts, childRan)
	}
}
