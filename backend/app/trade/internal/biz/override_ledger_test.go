package biz

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"server/pkg/ashare"
	"server/pkg/brokerif/sim"
	"server/pkg/tradecal"
)

func ledgerAt(day, hour, min int) time.Time {
	return time.Date(2026, 10, day, hour, min, 0, 0, tradecal.Shanghai())
}

// 2026-10-12（周一）建议，10-19 是第 5 个交易日。
func ledgerInput() LedgerInput {
	daily := []LedgerBar{
		{At: ledgerAt(12, 0, 0), Open: 10, High: 10.3, Low: 9.8, Close: 10.1, Pre: 10, Adj: 1, Volume: 1_000_000},
		{At: ledgerAt(19, 0, 0), Open: 10.8, High: 11.2, Low: 10.7, Close: 11, Pre: 10.7, Adj: 1, Volume: 1_000_000},
	}
	minute := []LedgerBar{
		{At: ledgerAt(12, 9, 59), Open: 9.8, High: 9.8, Low: 9.8, Close: 9.8, Volume: 100_000}, // 建议之前的低价，不能用
		{At: ledgerAt(12, 10, 1), Open: 10, High: 10.02, Low: 9.99, Close: 10, Volume: 100_000},
	}
	return LedgerInput{
		Symbol: "600519.SH", Side: "buy", Action: "veto", Price: 10.05, Volume: 1000, DecidedAt: ledgerAt(12, 10, 0),
		Market: LedgerMarket{Minute: minute, Daily: daily}, Fee: ashare.DefaultFee(), Match: sim.DefaultMatchRule(), Now: ledgerAt(20, 9, 0),
	}
}

func nearYuan(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.01 {
		t.Fatalf("%s = %.4f, want %.4f", name, got, want)
	}
}

func TestLedgerVetoOfWinnerCostsMoney(t *testing.T) {
	in := ledgerInput()
	res, done, why := SettleIntervention(in)
	if !done || res.Unresolved != "" {
		t.Fatalf("not settled: %s %+v", why, res)
	}
	// 机器会以 10.01（开盘 10 + 1 跳）买 1000 股，5 日后 11 卖出。
	fee := in.Fee.On(in.DecidedAt)
	cost := fee.Cost(10_010, false) + fee.Cost(11_000, true)
	nearYuan(t, "machine fill", *res.Machine.FillPrice, 10.01)
	nearYuan(t, "machine pnl", res.Machine.PnL, 990-cost)
	nearYuan(t, "actual pnl", res.Actual.PnL, 0)
	nearYuan(t, "nothing pnl", res.Nothing.PnL, 0)
	nearYuan(t, "net", *res.Net, -(990 - cost))
	if res.Actual.FillPrice != nil {
		t.Fatal("没有成交不能给成交价")
	}
}

func TestLedgerMachineLineRespectsTradability(t *testing.T) {
	// 涨停封死：机器也买不到，否决不该被算成「错过大涨」。
	in := ledgerInput()
	in.Price = 11
	in.Market.Minute = []LedgerBar{{At: ledgerAt(12, 10, 1), Open: 11, High: 11, Low: 11, Close: 11, Volume: 100_000}}
	res, done, _ := SettleIntervention(in)
	if !done || res.Machine.Volume != 0 || *res.Net != 0 {
		t.Fatalf("sealed limit-up must not fill: %+v", res.Machine)
	}
	// 只有建议之前到过限价，也不算成交。
	in = ledgerInput()
	in.Price = 9.9
	res, _, _ = SettleIntervention(in)
	if res.Machine.Volume != 0 {
		t.Fatalf("looked at bars before the decision: %+v", res.Machine)
	}
	// 没有分钟线：日线最低 9.8 到过，但收盘 10.1 不满足 9.9，按未成交算。
	in.Market.Minute = nil
	res, _, _ = SettleIntervention(in)
	if res.Machine.Volume != 0 || res.Machine.Basis != LedgerBasisDaily {
		t.Fatalf("daily low must not count as a fill: %+v", res.Machine)
	}
	// 成交量不够：1 分钟 100 股 ×10% 吃不下 1000 股。
	in = ledgerInput()
	in.Market.Minute[1].Volume = 3000
	res, _, _ = SettleIntervention(in)
	if res.Machine.Volume != 300 {
		t.Fatalf("volume cap ignored: %+v", res.Machine)
	}
}

func TestLedgerApprovalIsNeutralAndHalveUsesRealPrice(t *testing.T) {
	in := ledgerInput()
	in.Action, in.HasOrder, in.OrderDone, in.ActualPrice, in.ActualVolume = "approve", true, true, in.Price, in.Volume
	in.Fills = []Fill{{Qty: 1000, Price: 10.05, Fee: 5}}
	res, done, _ := SettleIntervention(in)
	if !done || *res.Net != 0 {
		t.Fatalf("原样批准的净贡献必须是 0: %+v", res)
	}
	in.Action, in.ActualVolume, in.Fills = "halve", 500, []Fill{{Qty: 500, Price: 10.05, Fee: 5}}
	res, _, _ = SettleIntervention(in)
	if res.Machine.Volume != 1000 || *res.Machine.FillPrice != 10.05 || *res.Net >= 0 {
		t.Fatalf("减半了一只上涨的票，净贡献应为负: %+v net %v", res.Machine, *res.Net)
	}
	in.OrderDone = false
	if _, done, _ := SettleIntervention(in); done {
		t.Fatal("委托没终结不能结算")
	}
}

func TestLedgerSellNothingMeansKeepHolding(t *testing.T) {
	in := ledgerInput()
	in.Side, in.Price = "sell", 9.95
	in.Market.Daily[1].Close = 9
	res, done, _ := SettleIntervention(in) // 否决卖出，结果跌到 9
	if !done {
		t.Fatal("not settled")
	}
	nearYuan(t, "actual equals nothing", res.Actual.PnL, res.Nothing.PnL)
	if *res.Net > -900 {
		t.Fatalf("拦下卖单后跌了 10%%，净贡献应约 -990 元: %v", *res.Net)
	}
}

func TestLedgerExitRollsAndAdjusts(t *testing.T) {
	in := ledgerInput()
	in.Market.Daily[1] = LedgerBar{At: ledgerAt(19, 0, 0), Open: 9, High: 9, Low: 9, Close: 9, Pre: 10, Adj: 1, Volume: 100} // 一字跌停
	if _, done, _ := SettleIntervention(in); done {
		t.Fatal("跌停卖不掉必须顺延")
	}
	in.Now = ledgerAt(21, 9, 0)
	in.Market.Daily = append(in.Market.Daily, LedgerBar{At: ledgerAt(20, 0, 0), Open: 8.5, High: 8.6, Low: 8.2, Close: 8.5, Pre: 9, Adj: 2, Volume: 1000})
	res, done, _ := SettleIntervention(in)
	if !done || res.ExitDay != "2026-10-20" || *res.Machine.ExitPrice != 17 {
		t.Fatalf("exit %+v", res)
	}
	in = ledgerInput()
	in.Now = ledgerAt(19, 14, 0)
	if _, done, _ := SettleIntervention(in); done {
		t.Fatal("到期日收盘前不能用当日收盘价")
	}
	in.Market.Daily = in.Market.Daily[:1]
	in.Now = time.Date(2026, 12, 10, 9, 0, 0, 0, tradecal.Shanghai())
	if res, done, _ = SettleIntervention(in); !done || res.Unresolved == "" || res.Net != nil {
		t.Fatalf("补不上的行情必须标无法结算，不能算 0: %+v", res)
	}
}

func ledgerEntry(id int, action string, day time.Time, net float64) OverrideLogEntry {
	line := func(p float64) map[string]any { return map[string]any{"pnl": p} }
	return OverrideLogEntry{ID: id, TargetType: "signal", TargetID: string(rune('a'+id%26)) + strings.Repeat("x", id/26+1), Action: action, CreatedAt: day,
		BeforeJSON: map[string]any{"account": "SIM", "symbol": "600519.SH", "side": "buy", "price": 10.0, "volume": 100.0},
		Ledger:     map[string]any{"version": 1, "machine": line(-net), "actual": line(0), "nothing": line(0), "net": net, "entry_day": shDay(day)}, LedgerSettledAt: &day}
}

func TestLedgerReportWithholdsConclusionBelowThirty(t *testing.T) {
	var rows []OverrideLogEntry
	for i := 0; i < 29; i++ {
		rows = append(rows, ledgerEntry(i, "veto", ledgerAt(1, 10, 0).AddDate(0, 0, i), 100+float64(i%3)))
	}
	rep := BuildInterventionLedger("SIM", rows)
	if rep.Verdict != "insufficient" || rep.NetLow != nil || rep.Settled != 29 || *rep.Net <= 0 {
		t.Fatalf("%+v", rep)
	}
	rows = append(rows, ledgerEntry(29, "adjust", ledgerAt(1, 10, 0).AddDate(0, 0, 29), 100))
	// 超时、原样批准都不算「人的改动」。
	rows = append(rows, ledgerEntry(30, "timeout_cancel", ledgerAt(1, 10, 0), -5000), ledgerEntry(31, "approve", ledgerAt(1, 10, 0), 0))
	rep = BuildInterventionLedger("SIM", rows)
	if rep.Verdict != "better" || rep.Settled != 30 || rep.Timeouts != 1 || *rep.TimeoutNet != -5000 || rep.Approvals != 1 {
		t.Fatalf("%+v", rep)
	}
	nearYuan(t, "net = actual - machine", *rep.Net, *rep.Actual-*rep.Machine)
	// 30 次挤在一天，不下结论。
	for i := range rows[:30] {
		rows[i].Ledger["entry_day"] = "2026-10-12"
	}
	if rep = BuildInterventionLedger("SIM", rows); rep.Verdict != "insufficient" {
		t.Fatalf("同一天的 30 次不是独立证据: %+v", rep.Verdict)
	}
	// 同一信号先否决又批准，只算最后一次。
	a, b := ledgerEntry(1, "approve", ledgerAt(12, 10, 0), 0), ledgerEntry(1, "veto", ledgerAt(12, 9, 50), 100)
	if rep = BuildInterventionLedger("SIM", []OverrideLogEntry{a, b}); rep.Interventions != 0 || rep.Approvals != 1 {
		t.Fatalf("double counted: %+v", rep)
	}
	if rep = BuildInterventionLedger("SIM", nil); rep.Net != nil || rep.Machine != nil {
		t.Fatal("没有样本时必须为空而不是 0")
	}
}

func liveSuggestion(t *testing.T, e *Engine, id string, side string, vol int) Order {
	t.Helper()
	o, err := e.Place(context.Background(), PlaceRequest{ClientOrderID: id, Account: "LIVE", Symbol: "600519.SH", Side: side, Price: 10, Volume: vol, Source: "auto", Operator: "ada", SignalID: "7"})
	if err != nil || o.Status != StatusPending {
		t.Fatalf("%+v %v", o, err)
	}
	return o
}

func lastOverride(t *testing.T, e *Engine) OverrideLogEntry {
	t.Helper()
	rows, err := e.hitl.store.ListOverrides(context.Background(), OverrideAlphaFilter{TargetType: "signal"})
	if err != nil || len(rows) == 0 {
		t.Fatalf("no override: %v", err)
	}
	return rows[0]
}

func TestApprovalAdjustRechecksRiskAndRecords(t *testing.T) {
	ctx := context.Background()
	base := ledgerAt(12, 10, 0)
	broker := &fakeFileBroker{}
	e, mem := newLiveEngine(t, broker, base)
	liveSuggestion(t, e, "s1", "buy", 1000)
	list, err := e.PendingApprovals(ctx)
	if err != nil || len(list) != 1 || list[0].Bounds == nil || list[0].Bounds.MaxVolume != 1200 || list[0].Bounds.MinVolume != 100 || list[0].Bounds.MaxPrice != 10.05 {
		t.Fatalf("%+v %v", list, err)
	}
	bad := HITLDecideRequest{Action: "adjust", Actor: "ada", ReasonCode: "too_big", Price: 10.5, Volume: 1000}
	if _, err := e.DecideApproval(ctx, "s1", bad); err == nil || !strings.Contains(err.Error(), "可调范围") {
		t.Fatalf("越界必须拒绝: %v", err)
	}
	if o, _, _ := mem.LoadOrder(ctx, "s1"); o.Status != StatusPending || broker.submitCount() != 0 {
		t.Fatalf("越界后原单应仍待确认: %+v", o)
	}
	seen := &captureRisk{}
	e.risk = seen
	got, err := e.DecideApproval(ctx, "s1", HITLDecideRequest{Action: "adjust", Actor: "ada", ReasonCode: "too_big", Price: 9.98, Volume: 800, Note: "先小点"})
	if err != nil || got.Status != "adjusted" || got.DecidedVolume != 800 {
		t.Fatalf("%+v %v", got, err)
	}
	if len(seen.in) == 0 || seen.in[len(seen.in)-1].Volume != 800 || seen.in[len(seen.in)-1].Price != 9.98 {
		t.Fatalf("改后的价量没有重新过风控: %+v", seen.in)
	}
	if broker.submitCount() != 1 {
		t.Fatalf("submits %d", broker.submitCount())
	}
	if o, _, _ := mem.LoadOrder(ctx, "s1"); o.Status != StatusCancelled {
		t.Fatalf("原单应作废: %+v", o)
	}
	row := lastOverride(t, e)
	if row.Action != "adjust" || mapNum(row.BeforeJSON, "volume") != 1000 || mapNum(row.AfterJSON, "decided_volume") != 800 || mapStr(row.AfterJSON, "client_order_id") != "s1-adj" || row.BeforeJSON["snapshot"] == nil {
		t.Fatalf("%+v", row)
	}
}

type captureRisk struct {
	in  []CheckIn
	bad bool
}

func (c *captureRisk) Check(_ context.Context, in CheckIn) (CheckOut, error) {
	c.in = append(c.in, in)
	return CheckOut{Approved: !c.bad, Volume: in.Volume, Reason: "单票超限"}, nil
}

func TestApprovalRiskRejectKeepsOriginalPending(t *testing.T) {
	ctx := context.Background()
	broker := &fakeFileBroker{}
	e, mem := newLiveEngine(t, broker, ledgerAt(12, 10, 0))
	liveSuggestion(t, e, "s2", "buy", 1000)
	e.risk = &captureRisk{bad: true}
	if _, err := e.DecideApproval(ctx, "s2", HITLDecideRequest{Action: "adjust", Actor: "ada", ReasonCode: "x", Price: 10, Volume: 1200}); err == nil {
		t.Fatal("风控拒绝必须报错")
	}
	if o, _, _ := mem.LoadOrder(ctx, "s2"); o.Status != StatusPending || broker.submitCount() != 0 {
		t.Fatalf("%+v", o)
	}
}

func TestApprovalTimeoutVetoAndManual(t *testing.T) {
	ctx := context.Background()
	base := ledgerAt(12, 10, 0)
	broker := &fakeFileBroker{}
	e, mem := newLiveEngine(t, broker, base)
	liveSuggestion(t, e, "s3", "buy", 1000)
	e.now = func() time.Time { return base.Add(ConfirmWindow + time.Second) }
	if _, err := e.DecideApproval(ctx, "s3", HITLDecideRequest{Action: "adjust", Actor: "ada", ReasonCode: "x", Price: 10, Volume: 900}); err == nil {
		t.Fatal("超时后不能再改单")
	}
	if o, _, _ := mem.LoadOrder(ctx, "s3"); o.Status != StatusCancelled || broker.submitCount() != 0 {
		t.Fatalf("超时默认不下单: %+v", o)
	}
	if row := lastOverride(t, e); row.Action != "timeout_cancel" {
		t.Fatalf("%+v", row)
	}
	e.now = func() time.Time { return base }
	// 手填单没有机器原建议：确认、放弃都不进账本，也不进裁决队列。
	placeLiveManual(t, e, "m1", "600519.SH", 10, 100)
	if list, _ := e.PendingApprovals(ctx); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
	if _, err := e.Cancel(ctx, "m1"); err != nil {
		t.Fatal(err)
	}
	if row := lastOverride(t, e); row.Action != "timeout_cancel" {
		t.Fatalf("手填单被记成干预: %+v", row)
	}
	if _, err := e.DecideApproval(ctx, "m1", HITLDecideRequest{Action: "veto", Actor: "ada"}); err == nil {
		t.Fatal("否决必须带原因")
	}
}

func TestAdjustBoundsLooseningNeedsCooldown(t *testing.T) {
	now := ledgerAt(12, 10, 0)
	m := NewHITLManager(nil, func() time.Time { return now })
	cfg := m.GetAutonomy()
	wide := 0.4
	cfg.AdjustVolumePct = &wide
	saved, err := m.SetAutonomy(context.Background(), cfg, "ada", "")
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := saved.EffectiveAdjust(now.Add(9 * time.Minute)); v != DefaultAdjustVolumePct {
		t.Fatalf("放宽不能立即生效: %v", v)
	}
	if v, _ := saved.EffectiveAdjust(now.Add(11 * time.Minute)); v != 0.4 {
		t.Fatalf("冷静期后应生效: %v", v)
	}
	tight := 0.1
	saved.AdjustVolumePct = &tight
	saved, err = m.SetAutonomy(context.Background(), saved, "ada", "")
	if v, _ := saved.EffectiveAdjust(now); err != nil || v != 0.1 {
		t.Fatalf("收紧应立即生效: %v %v", v, err)
	}
	over := 0.9
	saved.AdjustVolumePct = &over
	if _, err := m.SetAutonomy(context.Background(), saved, "ada", ""); err == nil {
		t.Fatal("超过硬上限必须拒绝")
	}
	// 卖出少卖并不更保守，不能一路减到一手。
	if b := adjustBounds("600519.SH", "sell", 10, 1000, 0.2, 0.005, 0); b.MinVolume != 800 || b.MaxVolume != 1200 {
		t.Fatalf("%+v", b)
	}
}

func TestSimPlanApprovalRecorded(t *testing.T) {
	ctx := context.Background()
	e, store := newAutoEngine(t)
	plan, err := e.CreatePlan(ctx, 11, "SIM", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.AuthorizePlan(ctx, plan.Plan.PlanID, 1, "sim_confirm", "ada"); err != nil {
		t.Fatal(err)
	}
	list, err := e.PendingApprovals(ctx)
	if err != nil || len(list) != 1 || list[0].Kind != "plan" {
		t.Fatalf("%+v %v", list, err)
	}
	machine := list[0].OriginalVolume
	got, err := e.DecideApproval(ctx, list[0].ID, HITLDecideRequest{Action: "adjust", Actor: "ada", ReasonCode: "too_big", Price: 9.99, Volume: machine - 1000})
	if err != nil || got.DecidedVolume != machine-1000 {
		t.Fatalf("%+v %v", got, err)
	}
	row := lastOverride(t, e)
	if row.Action != "adjust" || row.TargetID != "11" || int(mapNum(row.BeforeJSON, "volume")) != machine {
		t.Fatalf("%+v", row)
	}
	// 另一份计划等到过期：默认不下单，记超时。
	plan, err = e.CreatePlan(ctx, 12, "SIM", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.AuthorizePlan(ctx, plan.Plan.PlanID, 1, "sim_confirm", "ada"); err != nil {
		t.Fatal(err)
	}
	e.now = func() time.Time { return time.Now().Add(time.Hour) }
	if err := e.TickPlans(ctx); err != nil {
		t.Fatal(err)
	}
	r, _ := store.GetPlan(ctx, plan.Plan.PlanID, 1)
	if row = lastOverride(t, e); r.State != "expired" || row.Action != "timeout_cancel" || row.TargetID != "12" {
		t.Fatalf("%s %+v", r.State, row)
	}
}
