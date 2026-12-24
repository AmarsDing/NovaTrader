package data

import (
	"context"
	"time"

	"server/app/intel/internal/biz"
	"server/ent"
	"server/ent/limitreason"
)

// 涨停原因人工修正读写（业务深度方案第二期 N-05），全部走 ent。

var _ biz.LimitReasonStore = (*repo)(nil)

func (r *repo) ListLimitReasons(ctx context.Context, from, to time.Time) ([]biz.LimitReason, error) {
	rows, err := r.client.LimitReason.Query().Where(
		limitreason.TradeDateGTE(calendarDay(from)), limitreason.TradeDateLTE(calendarDay(to)),
	).Order(ent.Asc(limitreason.FieldTradeDate), ent.Asc(limitreason.FieldSymbol)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.LimitReason, 0, len(rows))
	for _, row := range rows {
		out = append(out, biz.LimitReason{
			Date: fromCalendarDay(row.TradeDate), Symbol: row.Symbol, Theme: row.Theme, Note: row.Note, Operator: row.Operator,
		})
	}
	return out, nil
}

func (r *repo) SaveLimitReason(ctx context.Context, in biz.LimitReason) error {
	day := calendarDay(in.Date)
	if in.Theme == "" {
		_, err := r.client.LimitReason.Delete().Where(limitreason.TradeDateEQ(day), limitreason.SymbolEQ(in.Symbol)).Exec(ctx)
		return err
	}
	return r.client.LimitReason.Create().
		SetTradeDate(day).SetSymbol(in.Symbol).SetTheme(clip(in.Theme, 96)).SetNote(clip(in.Note, 512)).
		SetOperator(clip(in.Operator, 64)).
		OnConflictColumns(limitreason.FieldTradeDate, limitreason.FieldSymbol).
		UpdateNewValues().Exec(ctx)
}
