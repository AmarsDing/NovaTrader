package biz

import (
	"context"
	"fmt"
	"strings"
	"time"

	"server/pkg/symbol"
)

// 涨停原因人工修正（业务深度方案第二期 N-05）。机器归类在前端按板块成分 × 当日热度算，这里只存人改过的。

// LimitReason 是一只涨停股某天的人工题材。
type LimitReason struct {
	Date     time.Time // 上海日期零点
	Symbol   string
	Theme    string
	Note     string
	Operator string
}

// LimitReasonStore 是人工修正的存储。data 层实现它。
type LimitReasonStore interface {
	ListLimitReasons(ctx context.Context, from, to time.Time) ([]LimitReason, error)
	// SaveLimitReason 写入或覆盖；Theme 为空时删除这一行。
	SaveLimitReason(ctx context.Context, r LimitReason) error
}

func (u *Usecase) limitReasonStore() (LimitReasonStore, error) {
	s, ok := u.repo.(LimitReasonStore)
	if !ok {
		return nil, fmt.Errorf("%w: 当前存储不支持涨停原因修正", ErrInvalid)
	}
	return s, nil
}

// ListLimitReasons 查 [from, to] 内的人工修正，最多 31 天。
func (u *Usecase) ListLimitReasons(ctx context.Context, from, to time.Time) ([]LimitReason, error) {
	store, err := u.limitReasonStore()
	if err != nil {
		return nil, err
	}
	if to.Before(from) || to.Sub(from) > 31*24*time.Hour {
		return nil, fmt.Errorf("%w: 日期区间要在 31 天以内", ErrInvalid)
	}
	return store.ListLimitReasons(ctx, from, to)
}

// SaveLimitReason 保存一条修正；题材为空表示撤销。
func (u *Usecase) SaveLimitReason(ctx context.Context, r LimitReason) error {
	store, err := u.limitReasonStore()
	if err != nil {
		return err
	}
	if r.Date.IsZero() {
		return fmt.Errorf("%w: 交易日必填", ErrInvalid)
	}
	sym, err := symbol.ParseAShare(r.Symbol)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	r.Symbol = sym.Tongdaxin()
	r.Theme = strings.TrimSpace(r.Theme)
	r.Note = strings.TrimSpace(r.Note)
	if len([]rune(r.Theme)) > 30 || len([]rune(r.Note)) > 160 {
		return fmt.Errorf("%w: 题材最多 30 字，说明最多 160 字", ErrInvalid)
	}
	return store.SaveLimitReason(ctx, r)
}
