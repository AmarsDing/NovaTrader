package data

import (
	"context"
	"testing"

	"server/app/datahub/internal/biz"
	"server/ent/corporateaction"
	"server/ent/position"
)

func TestSaveCorpActionsUpsertsPG(t *testing.T) {
	r, c := pgRepo(t)
	ctx := context.Background()
	const sym = "600994.SH"
	clean := func() {
		_, _ = c.CorporateAction.Delete().Where(corporateaction.Symbol(sym)).Exec(ctx)
		_, _ = c.Position.Delete().Where(position.Symbol(sym)).Exec(ctx)
	}
	clean()
	t.Cleanup(clean)
	for _, book := range []string{"paper", "live"} {
		if err := c.Position.Create().SetBook(book).SetSymbol(sym).SetQuantity(100).SetAvailable(100).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	held, err := r.HeldSymbols(ctx)
	n := 0
	for _, s := range held {
		if s == sym {
			n++
		}
	}
	if err != nil || n != 1 {
		t.Fatalf("两本账同持一只股只列一次：%v %v", held, err)
	}
	for _, cash := range []float64{0.5, 0.6} { // 源头更正以最近一次为准
		if err := r.SaveCorpActions(ctx, []biz.CorpAction{{Symbol: sym, ExDate: "2026-12-23", Cash: cash, Bonus: 0.3, PrevClose: 20}}, "tdx_tcp"); err != nil {
			t.Fatal(err)
		}
	}
	row, err := c.CorporateAction.Query().Where(corporateaction.Symbol(sym)).Only(ctx)
	if err != nil || row.CashPerShare != 0.6 || row.BonusPerShare != 0.3 {
		t.Fatalf("%+v %v", row, err)
	}
}
