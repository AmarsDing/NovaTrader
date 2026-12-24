package biz

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
)

type reasonRepo struct {
	*memRepo
	saved []LimitReason
}

func (r *reasonRepo) ListLimitReasons(context.Context, time.Time, time.Time) ([]LimitReason, error) {
	return r.saved, nil
}

func (r *reasonRepo) SaveLimitReason(_ context.Context, in LimitReason) error {
	r.saved = append(r.saved, in)
	return nil
}

// 业务深度方案 N-05：人工修正的校验与归一。
func TestSaveLimitReason(t *testing.T) {
	repo := &reasonRepo{memRepo: newMemRepo()}
	u := NewUsecase(repo, nil, nil, log.DefaultLogger)
	ctx := context.Background()
	day := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	if err := u.SaveLimitReason(ctx, LimitReason{Symbol: "600519", Theme: "白酒"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("缺交易日应拒绝，得到 %v", err)
	}
	if err := u.SaveLimitReason(ctx, LimitReason{Date: day, Symbol: "x", Theme: "白酒"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("代码不合法应拒绝，得到 %v", err)
	}
	if err := u.SaveLimitReason(ctx, LimitReason{Date: day, Symbol: "600519", Theme: " 白酒 "}); err != nil {
		t.Fatal(err)
	}
	if got := repo.saved[0]; got.Symbol != "600519.SH" || got.Theme != "白酒" {
		t.Fatalf("应归一代码与题材: %+v", got)
	}
	if _, err := u.ListLimitReasons(ctx, day, day.AddDate(0, 2, 0)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("超过 31 天应拒绝，得到 %v", err)
	}
}
