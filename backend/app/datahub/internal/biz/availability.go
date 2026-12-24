package biz

import (
	"context"
	"errors"
	"sort"
	"time"
)

// 数据源历史可用率与主源中断（业务深度方案第二期 N-08）。状态变更落 source_state_log，这里读出来按时段算。
// closed 算可用；disabled（人工关掉）的时段不计入；open、half_open、unavailable 算不可用。

// StateChange 是一次状态变更。
type StateChange struct {
	Domain, Source string
	Priority       int
	From, To       string
	Error          string
	At             time.Time
}

// SourceHistoryReader 读状态变更历史：窗口前每个源最后一次变更，以及窗口内全部变更（按源、时间排序）。
type SourceHistoryReader interface {
	SourceStateHistory(ctx context.Context, from, to time.Time) (before map[string]StateChange, changes []StateChange, err error)
}

// SourceAvailability 是一个源在窗口内的可用情况。Availability 为 nil 表示窗口内没有可观察的时段。
type SourceAvailability struct {
	Domain, Source string
	Priority       int
	State          string // 窗口结束时的状态
	ObservedSec    int64  // 有记录且没被人工关掉的秒数
	UpSec          int64
	Availability   *float64
	Outages        int // 从可用变成不可用的次数
	LastOutageAt   *time.Time
	// Since 是有记录的起点：晚于窗口起点说明记录是那时才开始的
	Since time.Time
}

// Interruption 是主源（priority 0）一段不可用的时段，这期间同域只能靠备用源。
type Interruption struct {
	Domain, Source string
	State          string
	Error          string
	At             time.Time
	BackAt         *time.Time // 还没恢复为 nil
}

func stateKey(domain, source string) string { return domain + "|" + source }

func stateUp(s string) bool      { return s == "closed" }
func stateCounted(s string) bool { return s != "disabled" && s != "" }

// SourceAvailability 算 [now-days, now] 的可用率和主源中断。
func (c *Collector) SourceAvailability(ctx context.Context, days int, now time.Time) ([]SourceAvailability, []Interruption, time.Time, error) {
	r, ok := c.repo.(SourceHistoryReader)
	if !ok {
		return nil, nil, time.Time{}, errors.Join(ErrUnsupported, errors.New("当前存储不支持源状态历史"))
	}
	if days <= 0 {
		days = 7
	}
	if days > 90 {
		days = 90
	}
	from := now.Add(-time.Duration(days) * 24 * time.Hour)
	before, changes, err := r.SourceStateHistory(ctx, from, now)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	items, outs := ComputeAvailability(before, changes, from, now)
	return items, outs, from, nil
}

// ComputeAvailability 是纯函数：按源把窗口切成状态段，累计可用秒数、中断次数，并列出主源的不可用时段。
func ComputeAvailability(before map[string]StateChange, changes []StateChange, from, now time.Time) ([]SourceAvailability, []Interruption) {
	byKey := map[string][]StateChange{}
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for _, ch := range changes {
		k := stateKey(ch.Domain, ch.Source)
		byKey[k] = append(byKey[k], ch)
		keys[k] = true
	}
	var items []SourceAvailability
	var outs []Interruption
	for k := range keys {
		list := byKey[k]
		sort.Slice(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
		var cur StateChange
		start := from
		if b, ok := before[k]; ok {
			cur = b
		} else if len(list) > 0 {
			cur, start, list = list[0], list[0].At, list[1:]
		} else {
			continue
		}
		a := SourceAvailability{Domain: cur.Domain, Source: cur.Source, Priority: cur.Priority, Since: start}
		var open *Interruption
		segment := func(state string, s, e time.Time) {
			if !e.After(s) || !stateCounted(state) {
				return
			}
			sec := int64(e.Sub(s).Seconds())
			a.ObservedSec += sec
			if stateUp(state) {
				a.UpSec += sec
			}
		}
		enter := func(ch StateChange, at time.Time) {
			if a.Priority != 0 {
				return
			}
			down := stateCounted(ch.To) && !stateUp(ch.To)
			switch {
			case down && open == nil:
				open = &Interruption{Domain: ch.Domain, Source: ch.Source, State: ch.To, Error: ch.Error, At: at}
			case !down && open != nil:
				back := at
				open.BackAt = &back
				outs = append(outs, *open)
				open = nil
			}
		}
		enter(cur, start)
		for _, ch := range list {
			segment(cur.To, start, ch.At)
			if stateUp(cur.To) && stateCounted(ch.To) && !stateUp(ch.To) {
				a.Outages++
				at := ch.At
				a.LastOutageAt = &at
			}
			enter(ch, ch.At)
			cur, start = ch, ch.At
		}
		segment(cur.To, start, now)
		if open != nil {
			outs = append(outs, *open)
		}
		a.State = cur.To
		if a.Priority == 0 && cur.Priority != 0 {
			a.Priority = cur.Priority
		}
		if a.ObservedSec > 0 {
			v := float64(a.UpSec) / float64(a.ObservedSec)
			a.Availability = &v
		}
		items = append(items, a)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Domain != items[j].Domain {
			return items[i].Domain < items[j].Domain
		}
		return items[i].Source < items[j].Source
	})
	sort.Slice(outs, func(i, j int) bool { return outs[i].At.After(outs[j].At) })
	return items, outs
}
