package biz

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 一句话选股试扫（业务深度方案第三期）：只求值，不写候选池、不出信号。
func TestTryDeclFiltersAndRanks(t *testing.T) {
	asOf := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	e := newEnv(t, nil, nil, firstBoard("600001.SH"), firstBoard("600002.SH"))
	code := []byte(`{"version":1,"name":"dsl_try","title":"试扫","hold_days":2,
		"filter":{"op":"gt","args":[{"op":"field","name":"last"},{"op":"num","num":1}]},
		"score":{"base":50}}`)
	res, err := e.uc.TryDecl(context.Background(), code, []string{"600001.SH", "600002.SH"}, false, asOf)
	if err != nil {
		t.Fatal(err)
	}
	if res.Name != "dsl_try" || res.Universe != 2 || res.Matched != 2 || len(res.Hits) != 2 || res.Hits[0].Score != 50 {
		t.Fatalf("unexpected try result: %+v", res)
	}
	if res.Hits[0].Entry == nil || *res.Hits[0].Entry <= 0 {
		t.Fatalf("entry price missing: %+v", res.Hits[0])
	}
	if len(e.cands.rows) != 0 || len(e.signals.rows) != 0 {
		t.Fatal("try must not write candidates or signals")
	}
}

func TestTryDeclRejectsInvalidRule(t *testing.T) {
	e := newEnv(t, nil, nil)
	_, err := e.uc.TryDecl(context.Background(), []byte(`{"version":1,"name":"x","filter":{"op":"drop_table"}}`), nil, false, time.Now())
	if !errors.Is(err, ErrBadRequest) {
		t.Fatalf("want bad request, got %v", err)
	}
}
