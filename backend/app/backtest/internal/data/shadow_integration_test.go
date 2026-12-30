package data

import (
	"context"
	"testing"
	"time"

	"server/app/backtest/internal/biz"
)

// 旧口径已完成的行会被重新打开一次；写回新口径后不再出现，ret_t1 可以被清空。
func TestPostgresLegacyShadowReopensOnce(t *testing.T) {
	client, ctx := datasetClient(t), context.Background()
	decision := client.AgentDecision.Create().SetSymbol("600001.SH").SetModel("integration").SaveX(ctx)
	t.Cleanup(func() { client.AgentDecision.DeleteOne(decision).Exec(ctx) })
	row := client.ShadowSignal.Create().SetDecisionID(decision.ID).SetModel(decision.Model).SetSymbol(decision.Symbol).SetDecidedAt(time.Now()).SetRetT1(0.1).SetRetT5(0.2).SetStatus("done").SaveX(ctx)
	t.Cleanup(func() { client.ShadowSignal.DeleteOne(row).Exec(ctx) })
	r := NewRepo(client)
	find := func() *biz.Shadow {
		rows, err := r.OpenShadowPage(ctx, row.ID-1, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range rows {
			if s.ID == row.ID {
				return &s
			}
		}
		return nil
	}
	s := find()
	if s == nil {
		t.Fatal("旧口径行没有重算")
	}
	client.AgentDecision.UpdateOne(decision).SetAiDegraded(true).ExecX(ctx)
	if find() != nil {
		t.Fatal("降级决策仍进入重算")
	}
	client.AgentDecision.UpdateOne(decision).SetAiDegraded(false).SetModel("different").ExecX(ctx)
	if find() != nil {
		t.Fatal("串错模型的影子进入重算")
	}
	client.AgentDecision.UpdateOne(decision).SetModel(decision.Model).ExecX(ctx)
	s.RetT1, s.RetBasis = nil, biz.ShadowRetBasis
	if err := r.UpdateShadow(ctx, *s); err != nil {
		t.Fatal(err)
	}
	if got := client.ShadowSignal.GetX(ctx, row.ID); got.RetT1 != nil || got.RetT5 == nil {
		t.Fatalf("row = %+v", got)
	}
	if find() != nil {
		t.Fatal("新口径的已完成行不应再打开")
	}
}
