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

func TestKronosChanWaveAndShortlineFactorsInDSL(t *testing.T) {
	raw := `{
	  "version": 1,
	  "name": "dsl_kronos_chan_pro",
	  "title": "Kronos + 缠波 + 竞价预期差策略",
	  "hold_days": 3,
	  "filter": {"op":"and","args":[
	    {"op":"gte","args":[{"op":"field","name":"kronos_up_prob"},{"op":"num","num":0.65}]},
	    {"op":"lte","args":[{"op":"field","name":"kronos_vol_amp"},{"op":"num","num":1.8}]},
	    {"op":"eq","args":[{"op":"field","name":"chan_bi_dir"},{"op":"num","num":1}]},
	    {"op":"gte","args":[{"op":"field","name":"chan_pivot_pos"},{"op":"num","num":0}]},
	    {"op":"gt","args":[{"op":"field","name":"chan_beichi_score"},{"op":"num","num":0.3}]},
	    {"op":"eq","args":[{"op":"field","name":"wave_stage"},{"op":"num","num":3}]},
	    {"op":"gt","args":[{"op":"field","name":"gap_surprise"},{"op":"num","num":0.01}]},
	    {"op":"lte","args":[{"op":"field","name":"auction_withdraw_ratio"},{"op":"num","num":0.35}]},
	    {"op":"gte","args":[{"op":"field","name":"reg_next_up_headroom"},{"op":"num","num":0.04}]}
	  ]},
	  "score": {"base": 60, "adds": [
	    {"when": {"op":"eq","args":[{"op":"field","name":"is_sector_leader"},{"op":"num","num":1}]}, "num": {"op":"num","num":20}},
	    {"when": {"op":"gte","args":[{"op":"field","name":"promo_12"},{"op":"num","num":0.3}]}, "num": {"op":"num","num":10}}
	  ]}
	}`
	def, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse kronos/chan-wave dsl: %v", err)
	}
	st, err := def.Strategy(rules.DefaultPrice())
	if err != nil {
		t.Fatal(err)
	}
	snap := rules.Snapshot{
		Symbol: "600519.SH",
		Today:  &rules.Bar{Open: 100, High: 104, Low: 99, Close: 103, Amount: 5e8, Volume: 5_000_000},
		Factors: map[string]float64{
			rules.FactorChanBiDir:       1,
			rules.FactorChanPivotPos:    1,
			rules.FactorChanBeichiScore: 0.6,
			rules.FactorWaveStage:       3,
		},
		Shortline: &rules.ShortlineFactors{
			KronosUpProb:         rules.Float64Ptr(0.72),
			KronosVolAmp:         rules.Float64Ptr(1.25),
			GapSurprise:          rules.Float64Ptr(0.02),
			AuctionWithdrawRatio: rules.Float64Ptr(0.15),
			RegNextUpHeadroom:    rules.Float64Ptr(0.08),
			IsSectorLeader:       rules.BoolPtr(true),
			Promo12:              rules.Float64Ptr(0.35),
		},
	}
	if !st.Filter(context.Background(), snap) {
		t.Fatal("expected kronos + chan-wave + shortline DSL to pass")
	}
	if sc := st.Score(context.Background(), snap); sc != 90 {
		t.Fatalf("score = %v, want 90", sc)
	}

	// 严格缺失纪律：删去 kronos_up_prob 后不得按 0 冒充，必须 Filter=false
	snap.Shortline.KronosUpProb = nil
	if st.Filter(context.Background(), snap) {
		t.Fatal("missing kronos_up_prob must fail filter")
	}
}
