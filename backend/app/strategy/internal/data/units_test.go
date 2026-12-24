package data

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	brainv1 "server/api/brain/v1"
	marketv1 "server/api/market/v1"
	"server/conf"
	"server/pkg/market"
	"server/pkg/rules"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

func sh(d, h, m, s int) time.Time {
	return time.Date(2026, 10, d, h, m, s, 0, tradecal.Shanghai())
}

// 市场服务以百分点落库的预期差进规则前必须换成小数，否则 +0.2 个百分点被当成 +20%。
func TestStockFactorUnits(t *testing.T) {
	s := rules.Snapshot{}
	applyStockFactor(&s, "gap_surprise", 0.2)
	applyStockFactor(&s, "turnover", 15)
	applyStockFactor(&s, "auction_amount_prev", 6)
	for k, want := range map[string]float64{rules.FactorGapSurprise: 0.002, rules.FactorTurnoverRate: 0.15, rules.FactorAuctionToPrevAmt: 0.06} {
		if v, ok := s.Factor(k); !ok || math.Abs(v-want) > 1e-12 {
			t.Errorf("%s=%v ok=%v want %v", k, v, ok, want)
		}
	}
}

func TestTradingMinutes(t *testing.T) {
	for hm, want := range map[[2]int]float64{{9, 25}: 0, {10, 0}: 30, {11, 30}: 120, {12, 0}: 120, {13, 1}: 121, {14, 30}: 210, {15, 0}: 240} {
		if got := tradingMinutes(hm[0]*60 + hm[1]); got != want {
			t.Errorf("%02d:%02d = %v want %v", hm[0], hm[1], got, want)
		}
	}
}

func TestAuctionAmountOnlyInsideAuctionWindow(t *testing.T) {
	q := market.Snapshot{Last: 10, Amount: 3e7, Volume: 3e6}
	for _, c := range []struct {
		at   time.Time
		want bool
	}{{sh(9, 9, 24, 0), false}, {sh(9, 9, 27, 0), true}, {sh(9, 9, 33, 0), false}} {
		s := rules.Snapshot{Symbol: "600900.SH", AsOf: c.at, Bars: []rules.Bar{{Close: 10, Amount: 1e8}}}
		enrichFromLiveQuote(&s, nil, q, c.at)
		if _, ok := s.Factor(rules.FactorAuctionToPrevAmt); ok != c.want {
			t.Errorf("%s: %v", c.at.Format("15:04"), ok)
		}
	}
}

func exBars(last time.Time, close float64) []rules.Bar {
	out := make([]rules.Bar, 3)
	for i := range out {
		out[i] = rules.Bar{Open: close, High: close, Low: close, Close: close, Volume: 100, Adj: 1, Time: last.AddDate(0, 0, i-2)}
	}
	return out
}

func TestApplyPreCloseRebasesExRights(t *testing.T) {
	m := &marketSource{log: log.NewHelper(log.DefaultLogger)}
	// 2026-10-09（周五）的上一交易日是 10-08（国庆休市到 7 日）。
	cached := exBars(sh(8, 0, 0, 0), 20)
	s := rules.Snapshot{Symbol: "600000.SH", AsOf: sh(9, 10, 0, 0), Bars: cached}
	m.applyPreClose(&s, 10)
	if s.PrevClose() != 10 || s.Bars[2].Close != 10 || s.Bars[2].Adj != 0.5 {
		t.Fatalf("prev=%v last=%+v", s.PrevClose(), s.Bars[2])
	}
	if cached[2].Close != 20 || cached[2].Adj != 1 {
		t.Fatal("折算改写了共享缓存")
	}
	if k, ok := s.AdjSince(sh(8, 10, 0, 0)); !ok || k != 0.5 {
		t.Fatalf("AdjSince=%v %v", k, ok)
	}
	// 末根日线不是上一交易日：只能说明缺数据，不能当除权。
	s = rules.Snapshot{Symbol: "600000.SH", AsOf: sh(9, 10, 0, 0), Bars: exBars(sh(8, 0, 0, 0).AddDate(0, 0, -20), 20)}
	m.applyPreClose(&s, 10)
	if s.PrevClose() != 10 || s.Bars[2].Close != 20 {
		t.Fatalf("缺日线时历史价被折算：%+v", s.Bars[2])
	}
	s = rules.Snapshot{Symbol: "600000.SH", AsOf: sh(9, 10, 0, 0), Bars: exBars(sh(8, 0, 0, 0), 20)}
	m.applyPreClose(&s, 0)
	if s.PreClose != 0 || s.PrevClose() != 20 {
		t.Fatal("没取到昨收时应回落日线")
	}
}

// 全市场 500 只一批应答约 5.6MB，旧的 4MB 上限会把 JSON 拦腰截断。
func TestBarsBatchWholeMarket(t *testing.T) {
	st := newStubMarket()
	defer st.Close()
	codes := make([]string, 500)
	for i := range codes {
		codes[i] = fmt.Sprintf("%06d.SH", 600000+i)
		rows := make([]*marketv1.Bar, 80)
		for j := range rows {
			d := sh(8, 0, 0, 0).AddDate(0, 0, j-80)
			rows[j] = &marketv1.Bar{Time: d.Format(time.RFC3339), Open: 12.3456, High: 12.3456, Low: 12.3456, Close: 12.3456, Volume: 123456789, Amount: 1234567890.12, AdjFactor: 1.234567}
		}
		st.setBars(codes[i], rows...)
	}
	c := NewMarketClient(&conf.Strategy{MarketAddr: st.URL}, log.DefaultLogger)
	got, err := c.dailyBarsBatch(context.Background(), codes, sh(9, 0, 0, 0))
	if err != nil || len(got) != len(codes) {
		t.Fatalf("got=%d err=%v", len(got), err)
	}
}

func TestReadReplyReportsOversize(t *testing.T) {
	if _, err := readReply(strings.NewReader(strings.Repeat("x", maxReplyBytes+1))); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("err=%v", err)
	}
}

func TestAnalysisScoreExcludesPhaseCoef(t *testing.T) {
	out := fromAnalysis(&brainv1.Analysis{CompositeScore: 80, WeightedScore: 100, PhaseCoef: 0.8})
	r := rules.DefaultFuse().FuseV2(rules.FuseInput{Snapshot: rules.Snapshot{Symbol: "600000.SH", Stage: rules.StageIce}, Strategy: rules.NameFirstBoard, RuleScore: 100, AIScore: &out.Score})
	if math.Abs(r.FinalScore-50) > 1e-9 {
		t.Fatalf("冰点期满分应为 50（情绪系数只乘一次），得到 %.2f", r.FinalScore)
	}
	if got := fromAnalysis(&brainv1.Analysis{CompositeScore: 70}); got.Score != 70 {
		t.Fatalf("旧应答没有系数时沿用综合分：%v", got.Score)
	}
}

func book(bq, aq float64) (bid, ask [][2]float64) {
	return [][2]float64{{10, bq}}, [][2]float64{{10.01, aq}}
}

// 静态盘口没有流量；一张盘口不能冒充订单流失衡。
func TestOrderFlowNeedsFlow(t *testing.T) {
	tr := NewIntradayMicroTracker()
	bid, ask := book(1000, 9000)
	if _, ok := tr.ObserveBook("A", sh(9, 10, 0, 0), bid, ask); ok {
		t.Fatal("单张盘口给出了 OFI")
	}
	var z float64
	var ok bool
	for i := 1; i <= 20; i++ {
		z, ok = tr.ObserveBook("A", sh(9, 10, 0, 3*i), bid, ask)
	}
	if !ok || z != 0 {
		t.Fatalf("静态盘口 z=%v ok=%v", z, ok)
	}
	for _, dir := range []float64{1, -1} {
		sym := fmt.Sprint(dir)
		for i := 0; i <= 20; i++ {
			// 单边：买盘逐笔加厚/变薄，卖盘不动。
			b, a := book(5000+dir*200*float64(i), 5000)
			z, ok = tr.ObserveBook(sym, sh(9, 10, 0, 3*i), b, a)
		}
		if !ok || z*dir <= 0 {
			t.Fatalf("dir=%v z=%v ok=%v", dir, z, ok)
		}
	}
	if _, ok := tr.ObserveBook("A", sh(9, 10, 5, 0), bid, nil); ok {
		t.Fatal("封板的单边盘口不该有 OFI")
	}
	if _, ok := tr.ObserveBook("A", sh(9, 10, 5, 3), bid, ask); ok {
		t.Fatal("窗口清空后应重新累计")
	}
}

// 出口扫描每 15 秒一次、其间每 3 秒补采：10 秒封单骤降能测到，且不需要查库。
func TestQuoteSamplingCatchesSealCollapse(t *testing.T) {
	tr := NewIntradayMicroTracker()
	q := func(sec int, vol float64) market.Snapshot {
		return market.Snapshot{Symbol: "A", Time: sh(9, 10, 0, sec), Last: 11, High: 11, Bid: [][2]float64{{11, vol}}}
	}
	tr.ObserveQuote("A", q(0, 1e6)) // 涨停价未知：跳过，不猜
	tr.SetLimitUp("A", sh(9, 10, 0, 0), 11)
	for s := 3; s <= 12; s += 3 {
		tr.ObserveQuote("A", q(s, 1e6))
	}
	m := tr.Observe("A", sh(9, 10, 0, 15), 11, 11*2e5, true, true)
	if m.SealDrop10sPct == nil || math.Abs(*m.SealDrop10sPct-0.8) > 1e-9 {
		t.Fatalf("seal drop %v", m.SealDrop10sPct)
	}
}
