package data

import (
	"context"
	"fmt"
	"unicode/utf8"

	"server/app/trade/internal/biz"
	"server/ent"
	"server/ent/exitrule"
)

// 卖出条件读写（业务深度方案第二期 E-08），全部走 ent。

var _ biz.ExitRuleStore = (*Repo)(nil)

func (r *Repo) CreateExitRule(ctx context.Context, in biz.ExitRule) (biz.ExitRule, error) {
	row, err := r.clientFor(ctx).ExitRule.Create().
		SetBook(in.Book).SetSymbol(in.Symbol).SetKind(in.Kind).
		SetTrailPct(in.TrailPct).SetAtTime(in.AtTime).
		SetPrice(in.Price).SetSellRatio(in.SellRatio).SetOpenMinPct(in.OpenMinPct).
		SetStatus(in.Status).SetReason(truncate(in.Reason, 300)).SetOperator(in.Operator).
		SetValidUntil(in.ValidUntil).
		Save(ctx)
	if err != nil {
		return biz.ExitRule{}, err
	}
	return exitRuleFrom(row), nil
}

func (r *Repo) ListExitRules(ctx context.Context, book string, limit int) ([]biz.ExitRule, error) {
	rows, err := r.clientFor(ctx).ExitRule.Query().
		Where(exitrule.BookEQ(book)).
		Order(ent.Desc(exitrule.FieldCreatedAt), ent.Desc(exitrule.FieldID)).
		Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	return exitRulesFrom(rows), nil
}

func (r *Repo) ActiveExitRules(ctx context.Context, book, symbol string) ([]biz.ExitRule, error) {
	rows, err := r.clientFor(ctx).ExitRule.Query().
		Where(exitrule.BookEQ(book), exitrule.SymbolEQ(symbol), exitrule.StatusEQ(biz.ExitActive)).
		Order(ent.Asc(exitrule.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	return exitRulesFrom(rows), nil
}

func (r *Repo) GetExitRule(ctx context.Context, id int) (biz.ExitRule, error) {
	row, err := r.clientFor(ctx).ExitRule.Get(ctx, id)
	if ent.IsNotFound(err) {
		return biz.ExitRule{}, fmt.Errorf("%w: 卖出条件 #%d 不存在", biz.ErrNotFound, id)
	}
	if err != nil {
		return biz.ExitRule{}, err
	}
	return exitRuleFrom(row), nil
}

// UpdateExitRule 带状态条件更新：规则已不是 fromStatus（例如另一处刚触发或撤销）时不写，返回 false。
func (r *Repo) UpdateExitRule(ctx context.Context, in biz.ExitRule, fromStatus string) (bool, error) {
	u := r.clientFor(ctx).ExitRule.Update().
		Where(exitrule.ID(in.ID), exitrule.StatusEQ(fromStatus)).
		SetStatus(in.Status).SetReason(truncate(in.Reason, 300)).
		SetSealedSeen(in.SealedSeen).SetClientOrderID(in.ClientOrderID)
	if in.HighWater != nil {
		u.SetHighWater(*in.HighWater)
	}
	if in.TriggeredAt != nil {
		u.SetTriggeredAt(*in.TriggeredAt)
	}
	n, err := u.Save(ctx)
	return n == 1, err
}

func exitRulesFrom(rows []*ent.ExitRule) []biz.ExitRule {
	out := make([]biz.ExitRule, 0, len(rows))
	for _, row := range rows {
		out = append(out, exitRuleFrom(row))
	}
	return out
}

func exitRuleFrom(row *ent.ExitRule) biz.ExitRule {
	return biz.ExitRule{
		ID: row.ID, Book: row.Book, Symbol: row.Symbol, Kind: row.Kind, TrailPct: row.TrailPct, AtTime: row.AtTime,
		Price: row.Price, SellRatio: row.SellRatio, OpenMinPct: row.OpenMinPct,
		HighWater: row.HighWater, SealedSeen: row.SealedSeen, Status: row.Status, Reason: row.Reason,
		ClientOrderID: row.ClientOrderID, Operator: row.Operator, ValidUntil: row.ValidUntil,
		TriggeredAt: row.TriggeredAt, CreatedAt: row.CreatedAt,
	}
}

// truncate 按字符截断，避免超过列宽。
// clipBytes 按字节上限截断并保持 UTF-8 完整。ent 的 MaxLen 校验的是字节数而不是字数：
// 67 个汉字的拒单原因就超过 200，校验失败会让整笔账本事务回滚——委托已被柜台拒绝却仍记为
// 在途、对账不平却没能停机、成交因一条留痕过长而无法入账。
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func truncate(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n])
}
