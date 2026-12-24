package data

import (
	"context"

	"server/app/trade/internal/biz"
	"server/ent/tradetag"
)

// 交易人工标签读写（业务深度方案第二期 N-02），全部走 ent。

var _ biz.TradeTagStore = (*Repo)(nil)

func (r *Repo) TradeTags(ctx context.Context, book string, keys []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := r.clientFor(ctx).TradeTag.Query().Where(tradetag.BookEQ(book), tradetag.TripKeyIn(keys...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.TripKey] = row.Tags
	}
	return out, nil
}

func (r *Repo) SaveTradeTags(ctx context.Context, book, key string, tags []string, note, operator string) error {
	c := r.clientFor(ctx)
	if len(tags) == 0 && note == "" {
		_, err := c.TradeTag.Delete().Where(tradetag.BookEQ(book), tradetag.TripKeyEQ(key)).Exec(ctx)
		return err
	}
	return c.TradeTag.Create().SetBook(book).SetTripKey(key).SetTags(tags).SetNote(truncate(note, 160)).SetOperator(truncate(operator, 64)).
		OnConflictColumns(tradetag.FieldBook, tradetag.FieldTripKey).UpdateNewValues().Exec(ctx)
}
