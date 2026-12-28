package market

import (
	"math"
	"testing"
	"time"
)

func pctPtr(v float64) *float64 { return &v }

func TestComputeSentiment(t *testing.T) {
	stocks := []StockDay{
		{Symbol: "a", PctChg: 10, Amount: 100, UpStatus: StatusSealed, Consecutive: 3, PrevSealed: true},
		{Symbol: "b", PctChg: 10, Amount: 100, UpStatus: StatusSealed, Consecutive: 1, PrevSealed: true, OneWord: true},
		{Symbol: "c", PctChg: 4, Amount: 100, UpStatus: StatusBroken, PrevSealed: true},
		{Symbol: "d", PctChg: -10, Amount: 100, DownStatus: StatusSealed},
		{Symbol: "e", PctChg: 0, Amount: 100},
		{Symbol: "f", PctChg: 44, Amount: 100, NoLimit: true, UpStatus: StatusSealed},
		{Symbol: "g", Suspended: true, PctChg: 0},
	}
	s := ComputeSentiment(stocks)
	if s.UpCount != 2 || s.BrokenCount != 1 || s.DownCount != 1 || s.MaxHeight != 3 {
		t.Fatalf("%+v", s)
	}
	if math.Abs(s.BrokenRate-1.0/3) > 1e-12 {
		t.Fatal(s.BrokenRate)
	}
	// 赚钱效应剔除一字板 b：(10 + 4) / 2。
	if s.ProfitEffect != 7 {
		t.Fatal(s.ProfitEffect)
	}
	if s.Advance != 4 || s.Decline != 1 || s.Flat != 1 || s.Amount != 600 {
		t.Fatalf("%+v", s)
	}
}

func TestClassifyPhases(t *testing.T) {
	r := DefaultRules()
	cases := []struct {
		s    Sentiment
		prev Phase
		want Phase
	}{
		{Sentiment{UpCount: 20, DownCount: 40}, PhaseRecover, PhaseIce},
		{Sentiment{UpCount: 60, ProfitEffect: -4}, PhaseWarm, PhaseIce},
		{Sentiment{UpCount: 60, BrokenRate: 0.45, ProfitEffect: 1}, PhaseWarm, PhaseFade},
		{Sentiment{UpCount: 60, BrokenRate: 0.2, ProfitEffect: -1}, PhaseHot, PhaseFade},
		{Sentiment{UpCount: 90, BrokenRate: 0.2, MaxHeight: 6, ProfitEffect: 4}, PhaseWarm, PhaseHot},
		{Sentiment{UpCount: 60, BrokenRate: 0.3, MaxHeight: 3, ProfitEffect: 1}, PhaseRecover, PhaseWarm},
		{Sentiment{UpCount: 40, BrokenRate: 0.3, ProfitEffect: 1}, PhaseIce, PhaseRecover},
	}
	for i, c := range cases {
		got := r.Classify(c.s, c.prev)
		if got.Phase != c.want {
			t.Fatalf("case %d: %s want %s", i, got.Phase, c.want)
		}
		if got.ScoreCoef == 0 || got.PositionScale == 0 {
			t.Fatalf("case %d: coefficients missing", i)
		}
	}
}

func TestParseRulesKeepsDefaults(t *testing.T) {
	r, err := ParseRules(`{"hot_min_up":100,"phases":{"HOT":{"score_coef":1.1,"position_scale":0.9}}}`)
	if err != nil || r.HotMinUp != 100 || r.IceMaxUp != 30 || r.Phases[PhaseHot].ScoreCoef != 1.1 || r.Phases[PhaseIce].PositionScale != 0.3 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := ParseRules(`{"phases":null}`); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseRules(`{bad`); err == nil {
		t.Fatal("bad json")
	}
}

func TestRankSectorsAndLeader(t *testing.T) {
	early := at("09:35:00")
	late := at("10:35:00")
	day := map[string]MemberDay{
		"a": {Symbol: "a", PctChg: 10, Amount: 2e8, UpStatus: StatusSealed, Consecutive: 2, FirstSealAt: late},
		"b": {Symbol: "b", PctChg: 10, Amount: 2e8, UpStatus: StatusSealed, Consecutive: 2, FirstSealAt: early},
		"c": {Symbol: "c", PctChg: 3, Amount: 2e8},
		"d": {Symbol: "d", PctChg: 1, Amount: 2e8},
		"e": {Symbol: "e", PctChg: -1, Amount: 2e8},
		"f": {Symbol: "f", PctChg: 2, Amount: 2e8},
		"g": {Symbol: "g", PctChg: 1, Amount: 2e8},
		"h": {Symbol: "h", PctChg: 5, Amount: 5e7},
	}
	members := map[string][]string{
		"AI":    {"a", "b", "c", "d", "e"},
		"BANK":  {"c", "d", "e", "f", "g", "h"},
		"SMALL": {"a", "b"},
	}
	out := RankSectors(members, day, map[string]float64{"BANK": 2}, DefaultSectorWeights())
	if len(out) != 2 || out[0].SectorCode != "AI" || out[0].Rank != 1 || out[0].LeaderSymbol != "b" {
		t.Fatalf("%+v", out)
	}
	// BANK 没有涨停股，成交额不足 1 亿的 h 不能当龙头。
	if out[1].LeaderSymbol != "c" || out[1].OverseasImpulse != 2 {
		t.Fatalf("%+v", out[1])
	}	// 中军（E-02）：上涨且不是龙头的成员里成交额最大，成交额相同按代码取最小；下跌的 e 不算。
	if out[0].CoreSymbol != "a" || out[1].CoreSymbol != "d" {
		t.Fatalf("中军不对: AI=%q BANK=%q", out[0].CoreSymbol, out[1].CoreSymbol)
	}
}

func TestImpulseUsesOnlyFreshQuotes(t *testing.T) {
	sh := at("00:00:00").Location()
	d := func(s string) time.Time { x, _ := time.ParseInLocation("2006-01-02 15:04", s, sh); return x }
	quotes := []Quote{
		{Code: "NVDA", TradeDate: d("2026-10-07 00:00"), PctChg: pctPtr(9), AsOf: d("2026-10-08 05:00")},
		{Code: "NVDA", TradeDate: d("2026-10-08 00:00"), PctChg: pctPtr(3), AsOf: d("2026-10-09 05:00")},
		{Code: "NVDA", TradeDate: d("2026-10-09 00:00"), PctChg: pctPtr(-5), AsOf: d("2026-10-10 05:00")},
		{Code: "XAU", TradeDate: d("2026-10-06 00:00"), PctChg: pctPtr(2), AsOf: d("2026-10-07 05:00")},
	}
	maps := []Mapping{{Asset: "NVDA", Sector: "AI", Weight: 0.5}, {Asset: "XAU", Sector: "GOLD", Weight: 1}}
	// 10-09 早盘：A 股上一交易日 10-08，取美股 10-08 的收盘。
	got := Impulse(quotes, maps, d("2026-10-08 00:00"), d("2026-10-09 09:00"))
	if got["AI"] != 1.5 || got["GOLD"] != 0 {
		t.Fatalf("%v", got)
	}
}

func TestCapitalAndAuctionFactors(t *testing.T) {
	f := FlowFactors(1e8, []Flow{{MainNet: ptr(1e6)}, {MainNet: ptr(-2e6)}, {MainNet: ptr(5e6)}})
	if f["main_net_ratio"] != 0.05 || f["main_net_5d"] != 4e6 {
		t.Fatalf("%v", f)
	}
	l := LhbFactors([]Seat{
		{Name: "机构专用", Buy: 3e7, Sell: 1e7},
		{Name: "某游资", Buy: 2e7},
		{Name: "无标签", Buy: 1e6, Sell: 2e6},
	}, map[string]string{"机构专用": SeatInstitution, "某游资": SeatHotMoney})
	if l["lhb_net"] != 39e6 || l["lhb_inst_net"] != 2e7 || l["lhb_hot_buyers"] != 1 {
		t.Fatalf("%v", l)
	}
	pre := Snapshot{Bid: [][2]float64{{11, 5000}}, Ask: [][2]float64{{11, 1000}}}
	a := AuctionFactors(AuctionInput{
		Open:      Snapshot{PreClose: 10, Open: 11, Volume: 2400, Amount: 26400},
		PreMatch:  &pre,
		MA5Volume: 240000, FloatShare: 240000, PrevAmount: 264000, UpLimit: 11,
	})
	if math.Abs(a["auction_pct"]-10) > 1e-9 || a["auction_vol_ratio"] != 2.4 || a["auction_turnover"] != 1 ||
		a["auction_amount_prev"] != 10 || a["auction_unmatched"] != 4000 || a["auction_limit_up"] != 1 {
		t.Fatalf("%v", a)
	}
}

func TestComputeSentimentTouchedOnlyAndResealSuccessRate(t *testing.T) {
	stocks := []StockDay{
		{Symbol: "s1", PctChg: 10, UpStatus: StatusSealed, Consecutive: 2},                                     // 干净封板
		{Symbol: "s2", PctChg: 10, UpStatus: StatusSealed, Consecutive: 1, OpenCount: 1, Resealed: true},       // 炸后回封
		{Symbol: "s3", PctChg: 10, UpStatus: StatusSealed, Consecutive: 1, OpenCount: 2, Resealed: true},       // 炸后回封
		{Symbol: "s4", PctChg: 5, UpStatus: StatusBroken, OpenCount: 1, EverSealedBroken: true},                // 真实炸板
		{Symbol: "s5", PctChg: 7, UpStatus: StatusBroken, TouchedOnly: true},                                   // 仅摸板未封
	}
	s := ComputeSentiment(stocks)
	if s.UpCount != 3 || s.BrokenCount != 1 || s.TouchedOnlyCount != 1 || s.EverSealedBrokenCount != 1 || s.ResealedCount != 2 {
		t.Fatalf("unexpected sentiment: %+v", s)
	}
	if math.Abs(s.BrokenRate-0.25) > 1e-9 {
		t.Fatalf("BrokenRate = %v, want 0.25", s.BrokenRate)
	}
	// ResealSuccessRate = 2 / (1 + 2) = 2/3
	if s.ResealSuccessRate == nil || math.Abs(*s.ResealSuccessRate-2.0/3.0) > 1e-9 {
		t.Fatalf("ResealSuccessRate = %v, want 2/3", s.ResealSuccessRate)
	}
	// 无任何开板事件时 ResealSuccessRate 必须为 nil（「没取到 ≠ 0」）
	clean := ComputeSentiment([]StockDay{{Symbol: "s1", PctChg: 10, UpStatus: StatusSealed, Consecutive: 1}})
	if clean.ResealSuccessRate != nil {
		t.Fatalf("expected nil ResealSuccessRate when no breaks, got %v", *clean.ResealSuccessRate)
	}
}

func TestCapitalFlowBreakdownAndDivergence(t *testing.T) {
	// 无分档明细时只产出 main_net 系列，不编造 super_net/main_retail_divergence
	basic := FlowFactors(1e8, []Flow{{MainNet: ptr(5e6)}})
	if _, ok := basic["super_net"]; ok {
		t.Fatalf("missing breakdown should not emit super_net: %v", basic)
	}
	if _, ok := basic["main_retail_divergence"]; ok {
		t.Fatalf("missing breakdown should not emit main_retail_divergence: %v", basic)
	}

	// 有分档明细：super=2e7, big=1e7, mid=-0.5e7, small=-2.5e7, amount=2e8
	// main_retail_divergence = (2e7 + 1e7 - (-2.5e7)) / 2e8 = 5.5e7 / 2e8 = 0.275
	detailed := FlowFactors(2e8, []Flow{{
		MainNet: ptr(3e7), SuperNet: ptr(2e7), BigNet: ptr(1e7), MidNet: ptr(-5e6), SmallNet: ptr(-2.5e7),
	}})
	if detailed["super_net"] != 2e7 || detailed["big_net"] != 1e7 || detailed["mid_net"] != -5e6 || detailed["small_net"] != -2.5e7 {
		t.Fatalf("breakdown values wrong: %v", detailed)
	}
	if math.Abs(detailed["main_retail_divergence"]-0.275) > 1e-9 {
		t.Fatalf("main_retail_divergence = %v, want 0.275", detailed["main_retail_divergence"])
	}
	if math.Abs(detailed["super_big_ratio"]-0.15) > 1e-9 {
		t.Fatalf("super_big_ratio = %v, want 0.15", detailed["super_big_ratio"])
	}
}

func TestSectorUpLimitRatioAmountShareRotationAccelAndJaccardChurn(t *testing.T) {
	day := map[string]MemberDay{
		"a": {Symbol: "a", PctChg: 10, Amount: 4e8, UpStatus: StatusSealed, Consecutive: 2},
		"b": {Symbol: "b", PctChg: 10, Amount: 2e8, UpStatus: StatusSealed, Consecutive: 1},
		"c": {Symbol: "c", PctChg: 2, Amount: 1e8},
		"d": {Symbol: "d", PctChg: 1, Amount: 1e8},
		"e": {Symbol: "e", PctChg: 1, Amount: 2e8},
	}
	members := map[string][]string{"AI": {"a", "b", "c", "d", "e"}}
	w := DefaultSectorWeights()
	w.LimitRatio = 0.5
	rows := RankSectors(members, day, nil, w)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	// 2/5 = 0.40 UpLimitRatio; totalMarketAmount = 1e9 -> AmountShare = 1.0
	if math.Abs(rows[0].UpLimitRatio-0.40) > 1e-9 || math.Abs(rows[0].AmountShare-1.0) > 1e-9 {
		t.Fatalf("UpLimitRatio=%v AmountShare=%v", rows[0].UpLimitRatio, rows[0].AmountShare)
	}

	// 二阶轮动加速度测试：t-2 Heat=10, t-1 Heat=12 (+2), t Heat=17 (+5) -> RotationAccel = +3, RankDelta = 4 - 1 = +3
	t2 := []SectorHeat{{SectorCode: "AI", Rank: 6, Heat: 10, AmountShare: 0.05, UpLimitRatio: 0.05}}
	t1 := []SectorHeat{{SectorCode: "AI", Rank: 4, Heat: 12, AmountShare: 0.08, UpLimitRatio: 0.10}}
	t0 := []SectorHeat{{SectorCode: "AI", Rank: 1, Heat: 17, AmountShare: 0.15, UpLimitRatio: 0.25}}
	got := ApplySectorRotationDelta(t0, t1, t2)
	if got[0].HeatDelta == nil || *got[0].HeatDelta != 5 || got[0].RankDelta == nil || *got[0].RankDelta != 3 {
		t.Fatalf("first-order delta wrong: %+v", got[0])
	}
	if got[0].RotationAccel == nil || *got[0].RotationAccel != 3 {
		t.Fatalf("RotationAccel = %v, want 3", got[0].RotationAccel)
	}
	if got[0].AmountShareDelta == nil || math.Abs(*got[0].AmountShareDelta-0.07) > 1e-6 {
		t.Fatalf("AmountShareDelta = %v, want 0.07", got[0].AmountShareDelta)
	}

	// JaccardChurn 测试
	if c := ComputeJaccardChurn([]string{"A", "B", "C"}, []string{"A", "B", "C"}); c == nil || *c != 0 {
		t.Fatalf("identical sets churn must be 0, got %v", c)
	}
	if c := ComputeJaccardChurn([]string{"A", "B"}, []string{"C", "D"}); c == nil || *c != 1 {
		t.Fatalf("disjoint sets churn must be 1, got %v", c)
	}
	// {A,B,C} vs {A,B,D}: inter=2, union=4 -> churn=0.5
	if c := ComputeJaccardChurn([]string{"A", "B", "C"}, []string{"A", "B", "D"}); c == nil || math.Abs(*c-0.5) > 1e-4 {
		t.Fatalf("expected churn 0.5, got %v", c)
	}
	if c := ComputeJaccardChurn(nil, []string{"A"}); c != nil {
		t.Fatalf("empty input churn must be nil, got %v", *c)
	}
}

func ptr(v float64) *float64 { return &v }

// 换源当天两种口径不能相加；缺值的日子也不能按 0 累计。
func TestFlowFactorsNeverMixSourcesOrFillZero(t *testing.T) {
	mk := func(src string, v *float64) Flow { return Flow{Source: src, MainNet: v} }
	day := []Flow{mk("tushare", ptr(8e7)), mk("tushare", ptr(9e7)), mk("eastmoney", ptr(-1e7))}
	f := FlowFactors(1e9, day)
	if f["main_net"] != -1e7 {
		t.Fatalf("当天值应保留: %v", f)
	}
	if v, ok := f["main_net_5d"]; ok {
		t.Fatalf("跨源拼出了 5 日累计 %v", v)
	}
	// 换源满 5 个交易日后恢复
	same := []Flow{mk("tushare", ptr(8e7))}
	for i := 0; i < 5; i++ {
		same = append(same, mk("eastmoney", ptr(1e6)))
	}
	if v := FlowFactors(1e9, same)["main_net_5d"]; v != 5e6 {
		t.Fatalf("5d = %v", v)
	}
	if v, ok := FlowFactors(1e9, []Flow{mk("tushare", ptr(1e6)), mk("tushare", nil), mk("tushare", ptr(1e6))})["main_net_5d"]; ok {
		t.Fatalf("缺一天仍给出 5 日累计 %v", v)
	}
	part := FlowFactors(1e9, []Flow{{SuperNet: ptr(2e6), SmallNet: ptr(0)}})
	for _, k := range []string{"main_net", "main_net_ratio", "big_net", "super_big_ratio", "main_retail_divergence"} {
		if v, ok := part[k]; ok {
			t.Fatalf("%s 缺输入却给出 %v", k, v)
		}
	}
	if v, ok := part["small_net"]; !ok || v != 0 {
		t.Fatalf("真实的 0 被丢掉: %v", part)
	}
}
