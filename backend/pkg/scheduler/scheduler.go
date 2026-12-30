package scheduler

import (
	"context"
	"errors"
	"fmt"
	"server/ent"
	"sync"
	"time"

	"server/pkg/tradecal"
)

// Job 是一项计划任务。Spec 为五段 cron，时区按上海时间解释。
type Job struct {
	Name           string
	Spec           string
	TradingDayOnly bool
	DependsOn      []string
	Timeout        time.Duration
	Retry          int
	MaxDelay       time.Duration
	Run            func(ctx context.Context) error
}

// OutcomeError 表示任务已持久化但只得到部分结果，不能当完整成功或当作未执行反复重跑。
type OutcomeError string

func (e OutcomeError) Error() string { return string(e) }

const Partial OutcomeError = "partial"
const Degraded OutcomeError = "degraded"

type durableAttempts interface {
	Reserve(context.Context, string, time.Time, int, time.Duration) (int, bool, error)
	Complete(context.Context, int, error) error
}

// Store 保存执行记录，用来补跑和避免同一时刻重复执行。
type Store interface {
	SucceededOn(ctx context.Context, name string, day time.Time) (bool, error)
	Start(ctx context.Context, name string, slot time.Time, attempt int) error
	Finish(ctx context.Context, name string, slot time.Time, attempt int, runErr error) error
}

// Scheduler 按交易日历触发任务。节假日上的仅交易日任务不会执行。
type Scheduler struct {
	cal   *tradecal.Calendar
	jobs  []Job
	store Store
	// 失败冷却（D-05 背压）：同一个 slot 的一轮重试用尽后，按 10m/30m/1h/2h 退避推迟
	// 下一轮。串行调度器里，长期失败的长作业（板块成分一轮约 15 分钟）若每拍都重跑，
	// 会把后续作业饿死到 MaxDelay 之外；冷却保证失败作业不再独占总线。
	mu       sync.Mutex
	cooldown map[string]time.Time
	rounds   map[string]int
}

func New(cal *tradecal.Calendar, store Store, jobs ...Job) *Scheduler {
	if cal == nil {
		cal = tradecal.Default
	}
	return &Scheduler{
		cal:      cal,
		jobs:     jobs,
		store:    store,
		cooldown: map[string]time.Time{},
		rounds:   map[string]int{},
	}
}

// Tick 检查当前时刻到期的任务。错过的时刻在 MaxDelay 内会补跑一次。
// 同一轮里会多扫几遍，让依赖任务排在后面也能在这次 Tick 里执行。
// 单个作业失败不中断本轮：只记录首个错误并在扫描结束后返回，避免失败作业阻断后续作业
// （D-05：板块采集失败曾让 08:05/08:10 的早间作业一直等到 MaxDelay 才跑）。
func (s *Scheduler) Tick(ctx context.Context, now time.Time) error {
	now = now.In(tradecal.Shanghai())
	attempted := map[string]bool{}
	var firstErr error
	for pass := 0; pass < len(s.jobs); pass++ {
		progress := false
		for _, job := range s.jobs {
			if attempted[job.Name] {
				continue
			}
			ran, err := s.runJob(ctx, job, now)
			if ran {
				attempted[job.Name] = true
				progress = true
			}
			if err != nil && firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", job.Name, err)
			}
		}
		if !progress {
			break
		}
	}
	return firstErr
}

func slotKey(name string, slot time.Time) string {
	return name + "|" + slot.In(tradecal.Shanghai()).Format("2006-01-02T15:04")
}

// cooldownActive 报告该作业该 slot 是否仍在失败冷却中。
func (s *Scheduler) cooldownActive(name string, slot, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.cooldown[slotKey(name, slot)]
	return ok && now.Before(until)
}

// noteFailure 记录一轮失败并把下一轮推迟 10m/30m/1h/2h（上限 2h）。
func (s *Scheduler) noteFailure(name string, slot, now time.Time) {
	key := slotKey(name, slot)
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.rounds[key] + 1
	s.rounds[key] = n
	wait := 10 * time.Minute
	for i := 1; i < n && wait < 2*time.Hour; i++ {
		wait *= 3
	}
	if wait > 2*time.Hour {
		wait = 2 * time.Hour
	}
	s.cooldown[key] = now.Add(wait)
}

func (s *Scheduler) clearFailure(name string, slot time.Time) {
	key := slotKey(name, slot)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.cooldown, key)
	delete(s.rounds, key)
}

func (s *Scheduler) runJob(ctx context.Context, job Job, now time.Time) (bool, error) {
	slot, err := Previous(job.Spec, now)
	if err != nil {
		return false, err
	}
	delay := job.MaxDelay
	if delay <= 0 {
		delay = 6 * time.Hour
	}
	if now.Sub(slot) > delay {
		return false, nil
	}
	if s.cooldownActive(job.Name, slot, now) {
		return false, nil
	}
	if job.TradingDayOnly {
		open, err := s.cal.Open(slot)
		if err != nil {
			return false, err
		}
		if !open {
			return false, nil
		}
	}
	done, err := s.store.SucceededOn(ctx, job.Name, slot)
	if err != nil {
		return false, err
	}
	if done {
		return false, nil
	}
	for _, dep := range job.DependsOn {
		ok, err := s.store.SucceededOn(ctx, dep, slot)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	attempts := job.Retry + 1
	if attempts < 1 {
		attempts = 1
	}
	timeout := job.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	began := time.Now()
	var runErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		durable, ok := s.store.(durableAttempts)
		id := 0
		if ok {
			var acquired bool
			id, acquired, err = durable.Reserve(ctx, job.Name, slot, attempt, timeout)
			if err != nil || !acquired {
				return false, err
			}
		} else if err := s.store.Start(ctx, job.Name, slot, attempt); err != nil {
			return false, err
		}
		runCtx, cancel := context.WithTimeout(ctx, timeout)
		runErr = job.Run(runCtx)
		cancel()
		if ok {
			persist, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err = durable.Complete(persist, id, runErr)
			stop()
			if err != nil {
				return false, err
			}
		} else if err := s.store.Finish(ctx, job.Name, slot, attempt, runErr); err != nil {
			return false, err
		}
		if errors.Is(runErr, Partial) || errors.Is(runErr, Degraded) || ent.IsValidationError(runErr) {
			s.noteFailure(job.Name, slot, now.Add(time.Since(began)))
			return true, runErr
		}
		if runErr == nil {
			s.clearFailure(job.Name, slot)
			return true, nil
		}
	}
	// 本轮重试用尽：进入冷却，避免同一个 slot 每 20 秒重跑一轮长作业。
	s.noteFailure(job.Name, slot, now.Add(time.Since(began)))
	return true, runErr
}

// Memory 是测试和单进程用的执行记录。
type Memory struct {
	mu   sync.Mutex
	ok   map[string]map[string]bool
	runs []string
}

func NewMemory() *Memory {
	return &Memory{ok: map[string]map[string]bool{}}
}

func dayKey(t time.Time) string {
	return t.In(tradecal.Shanghai()).Format("2006-01-02")
}

func (m *Memory) SucceededOn(_ context.Context, name string, day time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ok[name][dayKey(day)], nil
}

func (m *Memory) Start(context.Context, string, time.Time, int) error { return nil }

func (m *Memory) Finish(_ context.Context, name string, slot time.Time, attempt int, runErr error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs = append(m.runs, name)
	if runErr == nil {
		if m.ok[name] == nil {
			m.ok[name] = map[string]bool{}
		}
		m.ok[name][dayKey(slot)] = true
	}
	_ = attempt
	return nil
}

func (m *Memory) Calls(name string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, item := range m.runs {
		if item == name {
			n++
		}
	}
	return n
}
