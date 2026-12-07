package decl

import (
	"context"
	"testing"
	"time"

	"server/pkg/rules"
)

func TestExtendedShortlineFieldsAndOperators(t *testing.T) {
	raw := `{
	  "version": 1,
	  "name": "dsl_shortline_pro",
	  "title": "短线多因子策略",
	  "hold_days": 3,
	  "filter": {"op":"and","args":[
	    {"op":"gte","args":[{"op":"field","name":"stage_num"},{"op":"num","num":3}]},
	    {"op":"gte","args":[{"op":"field","name":"pct_chg"},{"op":"num","num":0.03}]},
	    {"op":"gte","args":[{"op":"field","name":"turnover_rate"},{"op":"num","num":0.05}]},
	    {"op":"gt","args":[{"op":"field","name":"lhb_net_buy"},{"op":"num","num":0}]},
	    {"op":"gt","args":[{"op":"ema_close","args":[{"op":"num","num":5}]},{"op":"ma_close","args":[{"op":"num","num":10}]}]},
	    {"op":"lt","args":[{"op":"rsi_n","args":[{"op":"num","num":6}]},{"op":"num","num":95}]}
	  ]},
	  "score": {"base": 55, "adds": [
	    {"when": {"op":"gte","args":[{"op":"limit_up_count_n","args":[{"op":"num","num":5}]},{"op":"num","num":1}]}, "num": {"op":"num","num":20}},
	    {"when": {"op":"gt","args":[{"op":"atr_n","args":[{"op":"num","num":5}]},{"op":"num","num":0}]}, "num": {"op":"num","num":10}}
	  ]}
	}`
	def, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse extended dsl: %v", err)
	}
	st, err := def.Strategy(rules.DefaultPrice())
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 9, 1, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
	closes := []float64{10, 10.1, 10.2, 10.15, 10.3, 10.4, 10.25, 10.6, 10.7, 11.77}
	bars := make([]rules.Bar, len(closes))
	for i, c := range closes {
		bars[i] = rules.Bar{Time: day.AddDate(0, 0, i), Open: c * 0.99, High: c, Low: c * 0.98, Close: c, Amount: 1e8, Volume: 1_000_000}
	}
	snap := rules.Snapshot{
		Symbol: "600519.SH",
		Bars:   bars,
		Today:  &rules.Bar{Open: 12.0, High: 12.4, Low: 11.95, Close: 12.30, Amount: 2e8, Volume: 1_600_000},
		Stage:  rules.StageWarm,
		Factors: map[string]float64{
			"turnover_rate": 0.09,
			"lhb_net_buy":   15_000_000,
		},
	}
	if !st.Filter(context.Background(), snap) {
		t.Fatal("expected extended shortline DSL to pass")
	}
	if sc := st.Score(context.Background(), snap); sc != 85 {
		t.Fatalf("expected score 85, got %v", sc)
	}
	// 数据纪律：缺失 factor 时不得以 0 冒充，必须 Filter=false
	delete(snap.Factors, "lhb_net_buy")
	if st.Filter(context.Background(), snap) {
		t.Fatal("missing lhb_net_buy factor must fail filter")
	}
}

func TestNullPeriodArgDoesNotPanic(t *testing.T) {
	bad := `{"version":1,"name":"bad_null","hold_days":2,"filter":{"op":"gt","args":[{"op":"rsi_n","args":[null]},{"op":"num","num":50}]},"score":{"base":50}}`
	if _, err := Parse([]byte(bad)); err == nil {
		t.Fatal("expected parse error for null period arg")
	}
}
