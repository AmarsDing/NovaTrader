package biz

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"server/pkg/tradecal"
)

func testValidatorPack() (*FactPack, []Bar) {
	asOf := time.Date(2026, 10, 8, 15, 0, 0, 0, tradecal.Shanghai())
	bars := []Bar{
		{Time: asOf.AddDate(0, 0, -1), Open: 12.60, High: 12.90, Low: 12.50, Close: 12.80, Volume: 1_000_000, Amount: 12_800_000, AdjFactor: 1},
		{Time: asOf, Open: 12.82, High: 13.05, Low: 12.75, Close: 12.90, Volume: 1_500_000, Amount: 19_350_000, AdjFactor: 1},
	}
	pack := &FactPack{
		Symbol: "600519.SH",
		Name:   "贵州茅台",
		AsOf:   asOf,
		Phase:  "WARM",
		Facts: []Fact{
			{ID: "F:close", Label: "最新收盘价", Value: 12.90, Unit: "元", Dim: Technical},
			{ID: "F:prev_close", Label: "昨收价", Value: 12.80, Unit: "元", Dim: Technical},
			{ID: "F:pct_chg", Label: "涨跌幅", Value: 0.78, Unit: "%", Dim: Technical},
			{ID: "F:ma20", Label: "MA20", Value: 11.95, Unit: "元", Dim: Technical},
			{ID: "F:atr14", Label: "ATR14", Value: 0.35, Unit: "元", Dim: Technical},
			{ID: "F:low20", Label: "近20日最低", Value: 11.80, Unit: "元", Dim: Technical},
			{ID: "F:ret5", Label: "5日涨幅", Value: 6.50, Unit: "%", Dim: Technical},
		},
		Intel: []Intel{
			{ID: "N:101", Title: "公司发布回购进展公告", Body: "稳步推进", Source: "cninfo", Time: asOf, Importance: 4},
		},
	}
	return pack, bars
}

func TestAShareLimitPct(t *testing.T) {
	cases := []struct {
		sym  string
		name string
		want float64
	}{
		{"600519.SH", "贵州茅台", 0.10},
		{"000001.SZ", "平安银行", 0.10},
		// 主板 ST 自 2026-07-06 起由 5% 放宽到 10%，按交易日取当时的制度。
		{"600123.SH", "*ST样例", 0.10},
		{"302132.SZ", "中航成飞", 0.20},
		{"302132", "中航成飞", 0.20},
		{"300750.SZ", "宁德时代", 0.20},
		{"688981.SH", "中芯国际", 0.20},
		{"688001.SH", "*ST科创", 0.20},
		{"830001.BJ", "北交测试", 0.30},
	}
	for _, tc := range cases {
		got := AShareLimitPct(tc.sym, tc.name, time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC))
		if got != tc.want {
			t.Errorf("AShareLimitPct(%q, %q) = %.2f, want %.2f", tc.sym, tc.name, got, tc.want)
		}
	}
	if got := AShareLimitPct("600123.SH", "*ST样例", time.Date(2026, 3, 3, 10, 0, 0, 0, time.UTC)); got != 0.05 {
		t.Errorf("2026-07-06 之前主板 ST 应为 5%%，得到 %.2f", got)
	}
}

func TestValidatorCatchesHallucinatedPriceAndPct(t *testing.T) {
	pack, bars := testValidatorPack()
	snap := BuildMarketSnapshot(pack, bars)
	if snap.LastPrice == nil || *snap.LastPrice != 12.90 {
		t.Fatalf("LastPrice = %v, want 12.90", snap.LastPrice)
	}
	if snap.LimitUp == nil || *snap.LimitUp != 14.08 || snap.LimitDown == nil || *snap.LimitDown != 11.52 {
		t.Fatalf("limits = [%v, %v], want [11.52, 14.08]", snap.LimitDown, snap.LimitUp)
	}

	v := NewDeterministicValidator()

	// 1. 合法陈述（引用权威收盘价 12.90、当日涨跌幅 0.78% 与 5日涨幅 6.50%）应全通过
	good := v.Validate(pack, snap, []ValidateField{
		{Name: "summary", Text: "贵州茅台最新收盘价 12.90 元，当日涨幅 0.78%，5日涨幅 6.50%，站稳均线。"},
	}, nil)
	if !good.Passed || good.Degraded || good.FailedCount != 0 {
		t.Fatalf("expected valid report to pass, got %+v", good)
	}

	// 2. 编造高价（现价 15.80 元，既偏离快照 12.90 又超出涨停 14.08）必须被同时捕获
	badPrice := v.Validate(pack, snap, []ValidateField{
		{Name: "summary", Text: "该股现价 15.80 元，放量突破。"},
	}, nil)
	if badPrice.Passed || !badPrice.Degraded {
		t.Fatalf("expected hallucinated price 15.80 to fail, got %+v", badPrice)
	}
	hasPriceMismatch, hasLimitFail := false, false
	for _, c := range badPrice.Checks {
		if !c.Passed && c.Kind == "price_match" {
			hasPriceMismatch = true
		}
		if !c.Passed && c.Kind == "price_limit" {
			hasLimitFail = true
		}
	}
	if !hasPriceMismatch || !hasLimitFail {
		t.Fatalf("expected both price_match and price_limit failure, checks=%+v", badPrice.Checks)
	}

	// 3. 张冠李戴：把事实包里的 MA20(11.95) 当成「现价 11.95 元」仍须被 price_match 捕获
	confused := v.Validate(pack, snap, []ValidateField{
		{Name: "summary", Text: "当前现价 11.95 元，接近支撑。"},
	}, nil)
	if confused.Passed {
		t.Fatalf("expected MA20 confused as spot price to fail, got %+v", confused)
	}

	// 4. 编造当日涨跌幅（15.00% 超出主板 ±10% 且偏离 0.78%）必须被捕获
	badPct := v.Validate(pack, snap, []ValidateField{
		{Name: "summary", Text: "当日涨幅 15.00%，强势拉升。"},
	}, nil)
	if badPct.Passed {
		t.Fatalf("expected hallucinated pct_change to fail, got %+v", badPct)
	}
}

func TestValidatorRejectsOppositeSignPctChange(t *testing.T) {
	pack, bars := testValidatorPack()
	v := NewDeterministicValidator()

	// 正涨 +5.00% 时声称「今日跌幅 5.00%」必须失败，禁止按绝对值放行
	snapUp := BuildMarketSnapshot(pack, bars)
	snapUp.PctChg = f64Ptr(5.00)
	packUp := *pack
	packUp.Facts = append([]Fact(nil), pack.Facts...)
	packUp.Facts[2] = Fact{ID: "F:pct_chg", Label: "涨跌幅", Value: 5.00, Unit: "%", Dim: Technical}

	invUp := v.Validate(&packUp, snapUp, []ValidateField{
		{Name: "summary", Text: "今日跌幅 5.00%，抛压沉重。"},
	}, nil)
	if invUp.Passed || !invUp.Degraded {
		t.Fatalf("expected opposite-sign claim (跌幅 5.00%% vs +5.00%%) to fail, got %+v", invUp)
	}
	foundPctErr := false
	for _, c := range invUp.Checks {
		if !c.Passed && c.Kind == "pct_change_match" {
			foundPctErr = true
		}
	}
	if !foundPctErr {
		t.Fatalf("expected pct_change_match failure, checks=%+v", invUp.Checks)
	}

	// 负跌 -5.00% 时声称「今日跌幅 5.00%」应通过，而声称「今日涨幅 5.00%」必须失败
	snapDn := BuildMarketSnapshot(pack, bars)
	snapDn.PctChg = f64Ptr(-5.00)
	packDn := *pack
	packDn.Facts = append([]Fact(nil), pack.Facts...)
	packDn.Facts[2] = Fact{ID: "F:pct_chg", Label: "涨跌幅", Value: -5.00, Unit: "%", Dim: Technical}

	okDn := v.Validate(&packDn, snapDn, []ValidateField{
		{Name: "summary", Text: "今日跌幅 5.00%，延续调整。"},
	}, nil)
	if !okDn.Passed {
		t.Fatalf("expected matching negative pct_change (跌幅 5.00%% vs -5.00%%) to pass, got %+v", okDn)
	}
	invDn := v.Validate(&packDn, snapDn, []ValidateField{
		{Name: "summary", Text: "今日涨幅 5.00%，强势反弹。"},
	}, nil)
	if invDn.Passed {
		t.Fatalf("expected opposite-sign claim (涨幅 5.00%% vs -5.00%%) to fail, got %+v", invDn)
	}
}

func TestValidatorLevelOrderingAndPriceLimits(t *testing.T) {
	pack, bars := testValidatorPack()
	snap := BuildMarketSnapshot(pack, bars) // Last=12.90, Limit=[11.52, 14.08]
	v := NewDeterministicValidator()

	// 合法：stop(12.20) < entry(12.90) < take_profit(14.50)，跨日止盈允许高于当日涨停 14.08
	okLevels := &LevelClaim{Entry: f64Ptr(12.90), StopLoss: f64Ptr(12.20), TakeProfit: f64Ptr(14.50)}
	repOK := v.Validate(pack, snap, []ValidateField{{Name: "summary", Text: "收盘价 12.90 元"}}, okLevels)
	if !repOK.Passed {
		t.Fatalf("expected valid levels to pass, got %+v", repOK)
	}

	// 非法顺序：stop(13.10) >= entry(12.90)
	badOrder := &LevelClaim{Entry: f64Ptr(12.90), StopLoss: f64Ptr(13.10), TakeProfit: f64Ptr(14.00)}
	repOrder := v.Validate(pack, snap, nil, badOrder)
	if repOrder.Passed {
		t.Fatalf("expected stop >= entry to fail, got %+v", repOrder)
	}

	// 非法顺序：entry(12.90) >= take_profit(12.80)
	badTP := &LevelClaim{Entry: f64Ptr(12.90), StopLoss: f64Ptr(12.20), TakeProfit: f64Ptr(12.80)}
	repTP := v.Validate(pack, snap, nil, badTP)
	if repTP.Passed {
		t.Fatalf("expected entry >= take_profit to fail, got %+v", repTP)
	}

	// 越界：entry(14.50) 超出当日涨停 14.08
	badEntryLimit := &LevelClaim{Entry: f64Ptr(14.50), StopLoss: f64Ptr(12.20), TakeProfit: f64Ptr(15.20)}
	repLim := v.Validate(pack, snap, nil, badEntryLimit)
	if repLim.Passed {
		t.Fatalf("expected entry above limit_up to fail, got %+v", repLim)
	}
}

func TestValidatorTargetedRepairAndDegrade(t *testing.T) {
	pack, bars := testValidatorPack()
	snap := BuildMarketSnapshot(pack, bars)
	v := NewDeterministicValidator()
	hallucinated := []ValidateField{{Name: "summary", Text: "现价 22.80 元，建议关注。"}}

	// Case 1: 1 次定向纠偏修复成功
	calls := 0
	repaired := v.ValidateAndRepair(context.Background(), pack, snap, hallucinated, nil,
		func(_ context.Context, failed []ValidationCheck) ([]ValidateField, *LevelClaim, error) {
			calls++
			if len(failed) == 0 {
				t.Fatalf("expected failed checks passed to repairFn")
			}
			return []ValidateField{{Name: "summary", Text: "最新收盘价 12.90 元，当日涨幅 0.78%。"}}, nil, nil
		})
	if calls != 1 || !repaired.Passed || repaired.Degraded || !repaired.RepairAttempted || !repaired.RepairSucceeded {
		t.Fatalf("repair success case unexpected: calls=%d rep=%+v", calls, repaired)
	}

	// Case 2: 纠偏后依然存在幻觉 -> 严格只尝试 1 次，最终显式 degraded=true 并保留失败检查项
	calls = 0
	stillBad := v.ValidateAndRepair(context.Background(), pack, snap, hallucinated, nil,
		func(_ context.Context, _ []ValidationCheck) ([]ValidateField, *LevelClaim, error) {
			calls++
			return []ValidateField{{Name: "summary", Text: "现价 19.99 元依然错误。"}}, nil, nil
		})
	if calls != 1 || stillBad.Passed || !stillBad.Degraded || !stillBad.RepairAttempted || stillBad.RepairSucceeded || stillBad.FailedCount == 0 {
		t.Fatalf("persistent failure should degrade after 1 repair: calls=%d rep=%+v", calls, stillBad)
	}

	// Case 3: repairFn 报错 -> 显式 degraded=true
	errRep := v.ValidateAndRepair(context.Background(), pack, snap, hallucinated, nil,
		func(_ context.Context, _ []ValidationCheck) ([]ValidateField, *LevelClaim, error) {
			return nil, nil, errors.New("llm unavailable")
		})
	if !errRep.Degraded || !errRep.RepairAttempted || errRep.RepairSucceeded {
		t.Fatalf("repair error should degrade: %+v", errRep)
	}
}

func TestBuildInlineCardsSafetyAndMissingDiscipline(t *testing.T) {
	pack, bars := testValidatorPack()
	snap := BuildMarketSnapshot(pack, bars)
	debate := &DebateResult{
		InvalidationRedline: "若收盘跌破 11.95 元 MA20 支撑则多头逻辑证伪",
		JudgeEvidence:       []string{"F:close", "N:101"},
	}
	cards := BuildInlineCards(pack, snap, &Analysis{Composite: 72, SummaryEvidence: []string{"F:close"}}, debate)
	if len(cards) != 3 {
		t.Fatalf("expected 3 inline cards, got %d: %+v", len(cards), cards)
	}
	seenTypes := map[string]bool{}
	for _, c := range cards {
		seenTypes[c.Type] = true
		if !c.ReadOnlyPrefill || c.AutoExecute {
			t.Fatalf("card %s must be ReadOnlyPrefill=true and AutoExecute=false", c.Type)
		}
		if ae, ok := c.Payload["auto_execute"].(bool); !ok || ae {
			t.Fatalf("card %s payload.auto_execute must be false: %+v", c.Type, c.Payload)
		}
		if c.Type == "prefill_order_trial" {
			entry := c.Payload["entry_price"].(float64)
			stop := c.Payload["stop_loss"].(float64)
			tp := c.Payload["take_profit"].(float64)
			if !(stop < entry && entry < tp) {
				t.Fatalf("prefill_order_trial invalid levels: stop=%.2f entry=%.2f tp=%.2f", stop, entry, tp)
			}
		}
		if c.Type == "set_alert_rule" {
			if !strings.Contains(c.Subtitle, "11.95") {
				t.Fatalf("expected invalidation redline in alert card subtitle, got %q", c.Subtitle)
			}
		}
	}
	for _, want := range []string{"prefill_order_trial", "set_alert_rule", "evidence_jump"} {
		if !seenTypes[want] {
			t.Fatalf("missing expected inline card type %q", want)
		}
	}

	// 「没取到≠0」：无价格快照时禁止生成带 0 价的 prefill_order_trial 卡片
	emptySnap := MarketSnapshot{Symbol: "600519.SH", LimitPct: 0.10}
	noPriceCards := BuildInlineCards(&FactPack{Symbol: "600519.SH"}, emptySnap, nil, nil)
	for _, c := range noPriceCards {
		if c.Type == "prefill_order_trial" {
			t.Fatalf("must not emit prefill_order_trial when LastPrice is nil: %+v", c)
		}
	}
}
