package data

import (
	"context"
	"time"

	"server/app/notify/internal/biz"
	"server/ent"
	"server/ent/notifymessage"
	"server/ent/notifytierpref"
	"server/ent/position"

	entsql "entgo.io/ent/dialect/sql"
)

var _ biz.TierStore = (*Repo)(nil)

func (r *Repo) ListSince(ctx context.Context, since time.Time, limit int) ([]biz.Message, error) {
	rows, err := r.db.NotifyMessage.Query().Where(notifymessage.CreatedAtGTE(since)).
		Order(notifymessage.ByCreatedAt(entsql.OrderDesc())).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	return toBizList(rows), nil
}

func (r *Repo) SetFold(ctx context.Context, id int, status string, fields map[string]string) error {
	return r.db.NotifyMessage.UpdateOneID(id).SetStatus(status).SetFields(fields).Exec(ctx)
}

func (r *Repo) MarkDigested(ctx context.Context, ids []int, digestID int) error {
	return r.db.NotifyMessage.Update().Where(notifymessage.IDIn(ids...), notifymessage.StatusEQ(biz.StatusQueued)).
		SetStatus(biz.StatusDigested).SetMergedInto(digestID).Exec(ctx)
}

func (r *Repo) TierPrefs(ctx context.Context) ([]biz.TierPref, error) {
	rows, err := r.db.NotifyTierPref.Query().Order(ent.Asc(notifytierpref.FieldKind)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.TierPref, 0, len(rows))
	for _, row := range rows {
		p := biz.TierPref{Kind: row.Kind, Tier: row.Tier, Value: row.IntValue, UpdatedBy: row.UpdatedBy, UpdatedAt: row.UpdatedAt}
		if row.DismissedAt != nil {
			p.DismissedAt = *row.DismissedAt
		}
		out = append(out, p)
	}
	return out, nil
}

func (r *Repo) SaveTierPref(ctx context.Context, p biz.TierPref) error {
	c := r.db.NotifyTierPref.Create().SetKind(p.Kind).SetTier(p.Tier).SetUpdatedBy(p.UpdatedBy).SetNillableIntValue(p.Value)
	if !p.DismissedAt.IsZero() {
		c.SetDismissedAt(p.DismissedAt)
	}
	return c.OnConflictColumns(notifytierpref.FieldKind).UpdateNewValues().Exec(ctx)
}

// Holdings 只读持仓，用来判断一条提醒和用户有没有关系。
func (r *Repo) Holdings(ctx context.Context) ([]biz.Holding, error) {
	rows, err := r.db.Position.Query().Where(position.QuantityGT(0)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.Holding, 0, len(rows))
	for _, row := range rows {
		h := biz.Holding{Symbol: row.Symbol, Qty: row.Quantity, Live: row.Book == "live"}
		if row.CurrentPrice != nil && *row.CurrentPrice > 0 {
			v := *row.CurrentPrice * float64(row.Quantity)
			h.Value = &v
		}
		out = append(out, h)
	}
	return out, nil
}
