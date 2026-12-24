package biz

import (
	"context"
	"math"
	"testing"
	"time"

	"server/pkg/market"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

// 业务深度方案 N-06：板块与阈值。
func TestBoardOfAndThreshold(t *testing.T) {
	cases := []struct {
		sym, board, index string
		st                bool
		th                float64
	}{
		{"600000.SH", "main", "000001.SH", false, 20},
		{"600000.SH", "main", "000001.SH", true, 20},
		{"000001.SZ", "main", "399001.SZ", false, 20},
		{"300750.SZ", "chinext", "399006.SZ", true, 30},
		{"688981.SH", "star", "000688.SH", false, 30},
		{"920001.BJ", "bse", "899050.BJ", false, 40},
	}
	for _, c := range cases {
		b, idx := boardOf(c.sym)
		day := time.Date(2026, 7, 6, 0, 0, 0, 0, tradecal.Shanghai())
		if b != c.board || idx != c.index || abnormalThreshold(b, c.st, day) != c.th {
			t.Fatalf("%s: %s %s %v", c.sym, b, idx, abnormalThreshold(b, c.st, day))
		}
	}
	if th := abnormalThreshold("main", true, time.Date(2026, 7, 3, 0, 0, 0, 0, tradecal.Shanghai())); th != 12 {
		t.Fatalf("2026-07-06 之前主板 ST 是 12：%v", th)
	}
}

func regDays(pairs ...[2]float64) []RegRiskDay {
	out := make([]RegRiskDay, len(pairs))
	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	for i, p := range pairs {
		out[i] = RegRiskDay{Day: base.AddDate(0, 0, i), Pct: p[0], BenchPct: p[1], Dev: p[0] - p[1]}
	}
	return out
}

// 真实几何复利偏离：(∏(1+r_i)-1) - (∏(1+b_i)-1)，覆盖 3 日异常、10 日 +100%/-50% 与 30 日 +200%/-70% 严重异常及空间字段。
func TestApplyRegRisk(t *testing.T) {
	// 1. 3 日几何复利接近异常：个股 1%, 8%, 7%，基准 0%, 0%, 0%
	// ∏(1+r)-1 = 1.01*1.08*1.07 - 1 = 16.7156% -> 16.72%
	// 次日触发（基准平盘，前 2 日 1.08*1.07 = 1.1556）：(1.20/1.1556 - 1)*100 = +3.84%
	// 向下：只含次日一天的窗口跌 20% 就触发，比三日窗口的 −30.77% 更早。
	r := RegRisk{Threshold: 20, Days: regDays([2]float64{1, 0}, [2]float64{8, 0}, [2]float64{7, 0})}
	applyRegRisk(&r)
	if r.Dev3 == nil || *r.Dev3 != 16.72 || r.Status != "near" || r.Dev10 != nil || r.Dev30 != nil {
		t.Fatalf("3 日复利 16.72 应为 near: %+v", r)
	}
	if r.NextUp == nil || *r.NextUp != 3.84 || r.NextDown == nil || *r.NextDown != -20 {
		t.Fatalf("next trigger wrong: up=%v down=%v", r.NextUp, r.NextDown)
	}
	if r.Severe10Up != nil || r.Severe30Up != nil {
		t.Fatalf("insufficient days must keep severe headroom nil: %+v", r)
	}

	// 2. 3 日异常波动（含非零基准复利）：个股连续 3 天 +9%, +6%, +5.5%，基准 0%
	// (1.09*1.06*1.055 - 1)*100 = 21.89% >= 20%
	r = RegRisk{Threshold: 20, Days: regDays([2]float64{9, 0}, [2]float64{6, 0}, [2]float64{5.5, 0})}
	applyRegRisk(&r)
	if r.Status != "abnormal" || r.Dev3 == nil || *r.Dev3 != 21.89 {
		t.Fatalf("expected abnormal 21.89%%: %+v", r)
	}

	// 3. 10 日严重异常 +100%：2 日平盘 + 8 连板 +10%（算术和仅 80%，但复利 (1.10^8 - 1) = +114.36% >= 100%！）
	days10 := make([][2]float64, 10)
	days10[0], days10[1] = [2]float64{0, 0}, [2]float64{0, 0}
	for i := 2; i < 10; i++ {
		days10[i] = [2]float64{10, 0}
	}
	r = RegRisk{Threshold: 20, Days: regDays(days10...)}
	applyRegRisk(&r)
	if r.Dev10 == nil || *r.Dev10 != 114.36 || r.Status != "severe" || r.SevereTrigger != "10d_up" {
		t.Fatalf("10 日复利 114.36%% 应触发 10d_up 严重异常: %+v", r)
	}
	if r.Severe10Up == nil || r.Severe10Down == nil {
		t.Fatalf("10 日严重异常空间字段不应为空: %+v", r)
	}

	// 4. 30 日严重异常 +200%（每日 +4%，10 日仅 (1.04^10-1)=48.02% 未触发 10d，但 30 日 (1.04^30-1)=224.34% >= 200%！）
	days30 := make([][2]float64, 30)
	for i := 0; i < 30; i++ {
		days30[i] = [2]float64{4, 0}
	}
	r = RegRisk{Threshold: 20, Days: regDays(days30...)}
	applyRegRisk(&r)
	if r.Dev10 == nil || *r.Dev10 != 48.02 {
		t.Fatalf("10d dev = %v, want 48.02", r.Dev10)
	}
	if r.Dev30 == nil || *r.Dev30 != 224.34 || r.Status != "severe" || r.SevereTrigger != "30d_up" {
		t.Fatalf("30d dev = %v status=%s trigger=%s, want 224.34 severe 30d_up", r.Dev30, r.Status, r.SevereTrigger)
	}
	if r.Severe30Up == nil || r.Severe30Down == nil {
		t.Fatalf("30 日严重异常空间字段不应为空: %+v", r)
	}

	// 5. 不足 3 日保持 unknown & nil
	r = RegRisk{Threshold: 20, Days: regDays([2]float64{1, 0}, [2]float64{2, 0})}
	applyRegRisk(&r)
	if r.Status != "unknown" || r.Dev3 != nil {
		t.Fatalf("不足 3 日应为未知: %+v", r)
	}
}

// 「3 个交易日内」包含不足 3 日的窗口：−5%、+10%、+10% 三日合计 15%，但后两日 21% 已构成异常波动。
func TestRegRiskShorterWindowTriggers(t *testing.T) {
	r := RegRisk{Board: "main", Threshold: 20, Days: regDays([2]float64{-5, 0}, [2]float64{10, 0}, [2]float64{10, 0})}
	applyRegRisk(&r)
	if r.Status != "abnormal" || *r.Dev3 != 14.95 {
		t.Fatalf("%+v", r)
	}
	// 已认定后窗口重新起算，次日要单日 20% 才会再次触发。
	if *r.NextUp != 20 {
		t.Fatalf("next up %v", *r.NextUp)
	}
	// 前一日跌、后一日涨：最先触发的是只含后一日的窗口。
	r = RegRisk{Board: "main", Threshold: 20, Days: regDays([2]float64{0, 0}, [2]float64{-8, 0}, [2]float64{10, 0})}
	applyRegRisk(&r)
	if *r.NextUp != 9.09 {
		t.Fatalf("next up %v, want 9.09", *r.NextUp)
	}
}

// 10 日内 4 次同向异常波动（主板）构成严重异常波动，即使累计涨幅不到 100%。
func TestRegRiskRepeatedEventsAreSevere(t *testing.T) {
	var p [][2]float64
	for i := 0; i < 4; i++ {
		p = append(p, [2]float64{10, 0}, [2]float64{10, 0})
		if i < 2 {
			p = append(p, [2]float64{-15, 0})
		}
	}
	mk := func(board string) RegRisk {
		r := RegRisk{Board: board, Threshold: 20, Days: regDays(p...)}
		applyRegRisk(&r)
		return r
	}
	if r := mk("main"); r.Status != "severe" || r.SevereTrigger != "10d_count_up" || *r.Dev10 >= 100 {
		t.Fatalf("%s %s dev10=%v", r.Status, r.SevereTrigger, *r.Dev10)
	}
	if r := mk("bse"); r.SevereTrigger != "" {
		t.Fatalf("北交所次数标准未核实，不应判：%+v", r.SevereTrigger)
	}
}

type regRisk31Repo struct {
	fakeRepo
	gotStockLimit int
	stockBars     []BarRow
	indexBars     []BarRow
}

func (r *regRisk31Repo) Bars(_ context.Context, sym, _ string, _, _ time.Time, limit int) ([]BarRow, error) {
	if sym == "600000.SH" {
		r.gotStockLimit = limit
		return r.stockBars, nil
	}
	return r.indexBars, nil
}

// 验证 Usecase.RegRisk 拉取 31 根日线并端到端计算 30 日 +200% 严重异常。
func TestUsecaseRegRiskFetches31BarsFor30dSevere(t *testing.T) {
	sh := tradecal.Shanghai()
	base := time.Date(2026, 8, 1, 0, 0, 0, 0, sh)
	stockBars := make([]BarRow, 31)
	indexBars := make([]BarRow, 31)
	px := 10.0
	for i := 0; i < 31; i++ {
		ts := base.AddDate(0, 0, i)
		pre := px
		if i > 0 {
			px = px * 1.04
		}
		stockBars[i] = BarRow{Bar: market.Bar{Symbol: "600000.SH", Time: ts, Close: px}, Adj: 1, PreClose: pre}
		indexBars[i] = BarRow{Bar: market.Bar{Symbol: "000001.SH", Time: ts, Close: 3000}, Adj: 1, PreClose: 3000}
	}
	// 首根置 PreClose=0，校验 31 根日线恰好产出 30 个有效日收益率
	stockBars[0].PreClose = 0
	indexBars[0].PreClose = 0

	repo := &regRisk31Repo{
		fakeRepo:  fakeRepo{basic: StockBasicRow{Found: true, Name: "测试股"}},
		stockBars: stockBars,
		indexBars: indexBars,
	}
	uc := NewUsecase(repo, nil, nil, NewConfig(nil), log.DefaultLogger)
	got, err := uc.RegRisk(context.Background(), "600000.SH", base.AddDate(0, 0, 31))
	if err != nil {
		t.Fatal(err)
	}
	if repo.gotStockLimit < 31 {
		t.Fatalf("RegRisk must fetch >=31 bars, got limit=%d", repo.gotStockLimit)
	}
	if len(got.Days) != 30 || got.Dev30 == nil || math.Abs(*got.Dev30-224.34) > 0.05 || got.Status != "severe" {
		t.Fatalf("30d severe e2e failed: days=%d dev30=%v status=%s", len(got.Days), got.Dev30, got.Status)
	}
}

// 没有昨收时用上一根的收盘价（同源复权折算防除权假跳空），都没有就跳过。
func TestDayPct(t *testing.T) {
	bars := []BarRow{{PreClose: 0, Adj: 1}, {PreClose: 0, Adj: 1}}
	bars[0].Close, bars[1].Close = 10, 11
	if _, ok := dayPct(bars[0], bars, 0); ok {
		t.Fatal("第一根没有昨收时应跳过")
	}
	if p, ok := dayPct(bars[1], bars, 1); !ok || p < 9.999 || p > 10.001 {
		t.Fatalf("用上一根收盘算出 10%%，得到 %v", p)
	}
	// 10 送 10 除权（不复权价腰斩、后复权因子翻倍）：真实涨跌幅应为 0%
	splitBars := []BarRow{
		{Bar: market.Bar{Close: 20}, Adj: 1.0, PreClose: 0},
		{Bar: market.Bar{Close: 10}, Adj: 2.0, PreClose: 0},
	}
	if p, ok := dayPct(splitBars[1], splitBars, 1); !ok || math.Abs(p) > 1e-6 {
		t.Fatalf("ex-dividend split should yield 0%%, got %v", p)
	}
}

func TestIsStockCode(t *testing.T) {
	for sym, want := range map[string]bool{
		"600000.SH": true, "688981.SH": true, "000001.SZ": true, "300750.SZ": true, "920001.BJ": true, "830799.BJ": true,
		"510300.SH": false, "159915.SZ": false, "113050.SH": false, "000001": false,
	} {
		if isStockCode(sym) != want {
			t.Fatalf("%s 判断错误", sym)
		}
	}
}
