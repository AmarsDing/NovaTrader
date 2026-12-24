package biz

import (
	"context"
	"fmt"
	"strings"

	"server/pkg/journal"
)

// 交易日志的人工标签（业务深度方案第二期 N-02）。自动标签读时计算，人工标签落 trade_tag 表。

// TradeLabels 是允许的人工标签。固定一套词，维度报表才能按标签汇总。
var TradeLabels = []string{"按计划", "计划外", "追高", "抄底", "扛单", "止损不坚决", "卖飞", "仓位过重", "情绪化"}

var tradeLabelSet = func() map[string]bool {
	m := map[string]bool{}
	for _, l := range TradeLabels {
		m[l] = true
	}
	return m
}()

// TradeTagStore 是人工标签的存储。data.Repo 实现它。
type TradeTagStore interface {
	TradeTags(ctx context.Context, book string, keys []string) (map[string][]string, error)
	SaveTradeTags(ctx context.Context, book, key string, tags []string, note, operator string) error
}

// SaveTradeTags 覆盖一笔交易的人工标签；标签为空表示清掉。
func (e *Engine) SaveTradeTags(ctx context.Context, account, key string, tags []string, note, operator string) error {
	store, ok := e.store.(TradeTagStore)
	if !ok {
		return fmt.Errorf("%w: 当前存储不支持交易标签", ErrInvalid)
	}
	book, err := bookOf(account)
	if err != nil {
		return fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	key = strings.TrimSpace(key)
	if sym, at, ok := strings.Cut(key, "@"); !ok || sym == "" || at == "" || len(key) > 64 {
		return fmt.Errorf("%w: 交易标识不对", ErrInvalid)
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		if !tradeLabelSet[t] {
			return fmt.Errorf("%w: 不认识的标签 %q", ErrInvalid, t)
		}
		seen[t] = true
		clean = append(clean, t)
	}
	if len([]rune(note)) > 160 {
		return fmt.Errorf("%w: 备注最多 160 字", ErrInvalid)
	}
	return store.SaveTradeTags(ctx, book, key, clean, strings.TrimSpace(note), operator)
}

// attachTradeTags 给交易填上人工标签。存储不支持时什么都不做（标签是附加信息）。
func (e *Engine) attachTradeTags(ctx context.Context, book string, trips []journal.Trip) error {
	store, ok := e.store.(TradeTagStore)
	if !ok || len(trips) == 0 {
		return nil
	}
	keys := make([]string, len(trips))
	for i, t := range trips {
		keys[i] = t.Key()
	}
	tags, err := store.TradeTags(ctx, book, keys)
	if err != nil {
		return err
	}
	for i := range trips {
		trips[i].Manual = tags[keys[i]]
	}
	return nil
}
