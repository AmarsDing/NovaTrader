package decl

import (
	"context"
	"strings"
	"testing"

	"server/pkg/backtest"
	"server/pkg/rules"
)

var _ backtest.Pricer = (*strategy)(nil) // 回测靠它拿止损止盈

const (
	yes     = `{"op":"bool","bool":true}`
	no      = `{"op":"bool","bool":false}`
	unknown = `{"op":"gt","args":[{"op":"field","name":"chip_profit_ratio"},{"op":"num","num":0}]}`
)

func filterOf(t *testing.T, expr string) bool {
	t.Helper()
	d, err := Parse([]byte(`{"version":1,"name":"dsl_l","hold_days":3,"filter":` + expr + `,"score":{"base":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	st, err := d.Strategy(rules.DefaultPrice())
	if err != nil {
		t.Fatal(err)
	}
	return st.Filter(context.Background(), rules.Snapshot{Symbol: "600000.SH"})
}

func TestKleeneLogic(t *testing.T) {
	op := func(name string, args ...string) string {
		return `{"op":"` + name + `","args":[` + strings.Join(args, ",") + `]}`
	}
	for expr, want := range map[string]bool{
		op("or", yes, unknown):                      true,
		op("or", unknown, yes):                      true,
		op("or", no, unknown):                       false,
		op("not", op("or", no, unknown)):            false, // 未知取反仍未知，不通过
		op("not", op("and", no, unknown)):           true,
		op("not", op("and", unknown, no)):           true,
		op("and", yes, unknown):                     false,
		op("not", op("and", yes, unknown)):          false,
		op("and", yes, op("or", unknown, yes), yes): true,
	} {
		if got := filterOf(t, expr); got != want {
			t.Errorf("%s = %v, want %v", expr, got, want)
		}
	}
}

func TestParseRejectsTrailingContent(t *testing.T) {
	def := `{"version":1,"name":"dsl_t","hold_days":3,"filter":` + yes + `,"score":{"base":1}}`
	if _, err := Parse([]byte(def + "\n  ")); err != nil {
		t.Fatalf("trailing whitespace: %v", err)
	}
	for _, tail := range []string{" trailing", def, "}"} {
		if _, err := Parse([]byte(def + tail)); err == nil {
			t.Fatalf("accepted trailing %q", tail)
		}
	}
}

func TestSpecBuildsAndMinBars(t *testing.T) {
	d, err := Parse([]byte(`{"version":1,"name":"dsl_s","hold_days":3,"filter":{"op":"gt","args":[{"op":"field","name":"last"},{"op":"ma_close","args":[{"op":"num","num":20}]}]},"score":{"base":1,"adds":[{"num":{"op":"rsi_n","args":[{"op":"num","num":120}]}}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if n := d.MinBars(); n != 121 {
		t.Fatalf("MinBars=%d", n)
	}
	st, err := d.Spec().New(nil)
	if err != nil || st.Name() != "dsl_s" {
		t.Fatalf("Spec().New: %v %v", st, err)
	}
	bars := make([]rules.Bar, 30)
	for i := range bars {
		bars[i] = rules.Bar{Open: 10, High: 10.2, Low: 9.8, Close: 10}
	}
	limit, stop, take, err := st.(backtest.Pricer).BuyLevels(rules.Snapshot{Symbol: "600000.SH", Bars: bars}, 10)
	if err != nil || !(stop > 0 && stop < 10 && limit >= 10 && take > limit) {
		t.Fatalf("levels %v %v %v %v", limit, stop, take, err)
	}
}
