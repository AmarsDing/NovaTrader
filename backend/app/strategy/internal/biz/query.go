package biz

import (
	"context"
	"fmt"
	"time"
)

const (
	defaultSignalLimit    = 100
	defaultCandidateLimit = 200
	maxListLimit          = 1000
)

func clampLimit(n, def int) int {
	if n <= 0 {
		return def
	}
	if n > maxListLimit {
		return maxListLimit
	}
	return n
}

// maxSignalRangeDays 是区间查询的最长跨度。
const maxSignalRangeDays = 366

// ListSignals 只看本服务的账本。没有区间且 Day 为零时取今天。
// 多取一行判断后面还有没有记录；hasMore 为真时返回的条数等于 Limit。
func (uc *Usecase) ListSignals(ctx context.Context, f SignalFilter) (list []*Signal, hasMore bool, err error) {
	f.Book = uc.cfg.Book
	ranged := !f.From.IsZero() || !f.To.IsZero()
	if ranged {
		if f.From.IsZero() || f.To.IsZero() {
			return nil, false, fmt.Errorf("%w: start_date 和 end_date 要同时给出", ErrBadRequest)
		}
		if f.To.Before(f.From) {
			return nil, false, fmt.Errorf("%w: end_date 早于 start_date", ErrBadRequest)
		}
		if f.To.Sub(f.From) > maxSignalRangeDays*24*time.Hour {
			return nil, false, fmt.Errorf("%w: 区间不能超过 %d 天", ErrBadRequest, maxSignalRangeDays)
		}
		f.Day = time.Time{}
	} else if f.Day.IsZero() {
		f.Day = tradeDay(time.Now())
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	f.Limit = clampLimit(f.Limit, defaultSignalLimit)
	want := f.Limit
	f.Limit = want + 1
	list, err = uc.signals.List(ctx, f)
	if err != nil {
		return nil, false, err
	}
	if len(list) > want {
		return list[:want], true, nil
	}
	return list, false, nil
}

func (uc *Usecase) GetSignal(ctx context.Context, id int) (*Signal, error) {
	return uc.signals.Get(ctx, id)
}

// ListCandidates 的 Day 为零时取今天。
func (uc *Usecase) ListCandidates(ctx context.Context, f CandidateFilter) ([]Candidate, error) {
	if f.Day.IsZero() {
		f.Day = tradeDay(time.Now())
	}
	f.Limit = clampLimit(f.Limit, defaultCandidateLimit)
	return uc.candidates.List(ctx, f)
}
