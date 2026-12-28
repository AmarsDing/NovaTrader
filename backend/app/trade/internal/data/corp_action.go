package data

import (
	"context"
	"time"

	"server/app/trade/internal/biz"
	"server/ent"
	"server/ent/corporateaction"
	"server/ent/exitrule"
	"server/ent/ledgeradjustment"
)

var _ biz.CorpActionStore = (*Repo)(nil)

func (r *Repo) PendingCorpActions(ctx context.Context, book, from, to string) ([]biz.CorpAction, error) {
	c := r.clientFor(ctx)
	rows, err := c.CorporateAction.Query().Where(corporateaction.ExDateGTE(from), corporateaction.ExDateLTE(to)).
		Order(ent.Asc(corporateaction.FieldExDate), ent.Asc(corporateaction.FieldSymbol)).All(ctx)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	done, err := c.LedgerAdjustment.Query().Where(ledgeradjustment.Book(book), ledgeradjustment.ExDateGTE(from)).All(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, d := range done {
		seen[d.Symbol+"|"+d.ExDate] = true
	}
	var out []biz.CorpAction
	for _, a := range rows {
		if !seen[a.Symbol+"|"+a.ExDate] {
			out = append(out, biz.CorpAction{Symbol: a.Symbol, ExDate: a.ExDate, Cash: a.CashPerShare, Bonus: a.BonusPerShare,
				Rights: a.RightsPerShare, RightsPrice: a.RightsPrice, PrevClose: a.PrevClose})
		}
	}
	return out, nil
}

func (r *Repo) ListAdjustments(ctx context.Context, book string) ([]biz.LedgerAdjustment, error) {
	rows, err := r.clientFor(ctx).LedgerAdjustment.Query().Where(ledgeradjustment.Book(book)).
		Order(ent.Asc(ledgeradjustment.FieldExDate), ent.Asc(ledgeradjustment.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.LedgerAdjustment, 0, len(rows))
	for _, d := range rows {
		out = append(out, biz.LedgerAdjustment{Book: d.Book, Symbol: d.Symbol, ExDate: d.ExDate, Status: d.Status, BaseQuantity: d.BaseQuantity,
			ShareDelta: d.ShareDelta, CashDelta: d.CashDelta, PriceFactor: d.PriceFactor, Note: d.Note, CreatedAt: d.CreatedAt})
	}
	return out, nil
}

func (r *Repo) SaveAdjustment(ctx context.Context, a biz.LedgerAdjustment) error {
	return r.clientFor(ctx).LedgerAdjustment.Create().SetBook(a.Book).SetSymbol(a.Symbol).SetExDate(a.ExDate).SetStatus(a.Status).
		SetBaseQuantity(a.BaseQuantity).SetShareDelta(a.ShareDelta).SetCashDelta(a.CashDelta).SetPriceFactor(a.PriceFactor).
		SetNote(clipBytes(a.Note, 400)).SetCreatedAt(a.CreatedAt).Exec(ctx)
}

func (r *Repo) RebaseExitRules(ctx context.Context, book, symbol string, before time.Time, factor float64) error {
	rows, err := r.clientFor(ctx).ExitRule.Query().Where(exitrule.BookEQ(book), exitrule.SymbolEQ(symbol),
		exitrule.StatusEQ(biz.ExitActive), exitrule.CreatedAtLT(before)).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		u := r.clientFor(ctx).ExitRule.UpdateOneID(row.ID).SetPrice(row.Price * factor)
		if row.HighWater != nil {
			u.SetHighWater(*row.HighWater * factor)
		}
		if err := u.Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
