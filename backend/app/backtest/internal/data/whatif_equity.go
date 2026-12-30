package data

import (
	"context"
	"time"

	"server/ent"
	"server/ent/accountsnapshot"
)

// LatestEquity 沿用 Equity 的账本和截止时间口径。每次拖动滑块只需最新一条快照。
func (r *Repo) LatestEquity(ctx context.Context, book string, to time.Time) (*float64, error) {
	q := r.client.AccountSnapshot.Query().Where(accountsnapshot.BookEQ(book))
	if !to.IsZero() {
		q = q.Where(accountsnapshot.SnapshotTimeLT(to.AddDate(0, 0, 1)))
	}
	row, err := q.Order(ent.Desc(accountsnapshot.FieldSnapshotTime), ent.Desc(accountsnapshot.FieldID)).
		Select(accountsnapshot.FieldTotalEquity).First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row.TotalEquity, nil
}
