package biz

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// corpActionLookback 是每次回看的自然日数：停机几天后仍能补上期间的除权。
const corpActionLookback = 10

// CorpAction 是一次除权除息方案，每股口径、税前。
type CorpAction struct {
	Symbol                           string
	ExDate                           string // YYYY-MM-DD
	Cash, Bonus, Rights, RightsPrice float64
	PrevClose                        float64
}

// CorpActionSource 能给出逐股分红送配明细的源。复权因子只有总比例，拆不出现金和送股，不能代替它。
type CorpActionSource interface {
	CorpActions(ctx context.Context, from, to time.Time, symbols []string) (items []CorpAction, skipped []string, err error)
}

// CorpActionRepo 由 data.Repo 实现。
type CorpActionRepo interface {
	HeldSymbols(ctx context.Context) ([]string, error)
	SaveCorpActions(ctx context.Context, items []CorpAction, source string) error
}

// CollectCorpActions 只取持仓标的，供交易账本登记送转和分红。
func (c *Collector) CollectCorpActions(ctx context.Context, day time.Time) (CollectSummary, error) {
	out := CollectSummary{Domain: DomainAdjFactor}
	repo, ok := c.repo.(CorpActionRepo)
	if !ok {
		return out, nil
	}
	held, err := repo.HeldSymbols(ctx)
	if err != nil || len(held) == 0 {
		return out, err
	}
	var src CorpActionSource
	c.p.EachSource(func(name string, s Source, enabled bool, cfg SourceConfig) {
		if cs, ok := s.(CorpActionSource); ok && enabled && (cfg.Official || c.p.allowUnofficial.Load()) && src == nil {
			src, out.Source = cs, name
		}
	})
	if src == nil {
		return out, errors.New("没有可用的分红送转明细源（通达信 7709 未启用），持仓遇除权需人工核对股数与现金")
	}
	day = dateOf(day)
	items, skipped, err := src.CorpActions(ctx, day.AddDate(0, 0, -corpActionLookback), day, held)
	if err != nil {
		return out, err
	}
	if err := repo.SaveCorpActions(ctx, items, out.Source); err != nil {
		return out, err
	}
	out.Rows = len(items)
	if len(skipped) > 0 {
		return out, fmt.Errorf("%d 只持仓没取到除权资料：%v", len(skipped), head(skipped, 10))
	}
	return out, nil
}
