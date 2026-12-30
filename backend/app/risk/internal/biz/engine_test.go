package biz

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"server/pkg/accountstate"
	"server/pkg/risk"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

type fakeRepo struct {
	mu            sync.Mutex
	params        map[string]string
	kill          risk.KillState
	mode          risk.Mode
	haveMode      bool
	failKill      bool
	alerts        []string
	day           DayState
	kills         []risk.KillState
	modes         []risk.Mode
	breakers      []string
	snapshots     []accountstate.Snapshot
	accountErr    error
	blacklist     map[string]bool
	blacklistErr  error
	trend         *RejectTrend
	trendErr      error
	trendFrom     time.Time
	trendTo       time.Time
	records       *RejectRecords
	recordsErr    error
	recordsFilter RejectRecordFilter
	protections   []string
	history       map[string]HoldingHistory
}

func (f *fakeRepo) LoadAccountSnapshots(context.Context) ([]accountstate.Snapshot, error) {
	return f.snapshots, f.accountErr
}

func (f *fakeRepo) LoadParams(context.Context) (map[string]string, error) { return f.params, nil }
func (f *fakeRepo) SaveParam(_ context.Context, key, value, _, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.params == nil {
		f.params = map[string]string{}
	}
	f.params[key] = value
	return nil
}
func (f *fakeRepo) LastKill(context.Context) (risk.KillState, error) { return f.kill, nil }
func (f *fakeRepo) LastMode(context.Context) (risk.Mode, bool, error) {
	return f.mode, f.haveMode, nil
}
func (f *fakeRepo) SaveKill(_ context.Context, k risk.KillState, m risk.Mode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failKill {
		return errors.New("db down")
	}
	f.kill, f.mode, f.haveMode = k, m, true
	f.kills = append(f.kills, k)
	return nil
}
func (f *fakeRepo) SaveMode(_ context.Context, m risk.Mode, _, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mode, f.haveMode = m, true
	f.modes = append(f.modes, m)
	return nil
}
func (f *fakeRepo) SaveAlert(_ context.Context, message string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.alerts = append(f.alerts, message)
	return nil
}
func (f *fakeRepo) SaveBreaker(_ context.Context, _ risk.AccountType, _ bool, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.breakers = append(f.breakers, reason)
	return nil
}
func (f *fakeRepo) SaveProtection(_ context.Context, account risk.AccountType, symbol, reason string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.protections = append(f.protections, string(account)+" "+symbol+" "+reason)
	return nil
}
func (f *fakeRepo) Report(context.Context, time.Time, time.Time) (*Report, error) {
	return &Report{}, nil
}
func (f *fakeRepo) RejectTrend(_ context.Context, from, to time.Time) (*RejectTrend, error) {
	f.trendFrom, f.trendTo = from, to
	return f.trend, f.trendErr
}
func (f *fakeRepo) RejectRecords(_ context.Context, fl RejectRecordFilter) (*RejectRecords, error) {
	f.recordsFilter = fl
	return f.records, f.recordsErr
}
func (f *fakeRepo) RestoreDay(context.Context, time.Time) (DayState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.day, nil
}
func (f *fakeRepo) HoldingHistory(context.Context, risk.AccountType, []string) (map[string]HoldingHistory, error) {
	return f.history, nil
}
func (f *fakeRepo) RefData(context.Context, time.Time) (map[string]RefInfo, error) {
	return map[string]RefInfo{"000001.SZ": {PrevAmount: 3e8, ListDate: time.Date(1991, 4, 3, 0, 0, 0, 0, time.UTC)}}, nil
}
func (f *fakeRepo) Blacklist(context.Context, time.Time) (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.blacklistErr != nil {
		return nil, f.blacklistErr
	}
	out := make(map[string]bool, len(f.blacklist))
	for s := range f.blacklist {
		out[s] = true
	}
	return out, nil
}

type fakeQuotes struct{ m map[string]Snapshot }

func (f *fakeQuotes) Quotes(_ context.Context, syms []string) (map[string]Snapshot, error) {
	out := map[string]Snapshot{}
	for _, s := range syms {
		if q, ok := f.m[s]; ok {
			out[s] = q
		}
	}
	return out, nil
}

type fakeAudit struct {
	full bool
	n    int
}

func (f *fakeAudit) Submit(AuditRecord) bool {
	if f.full {
		return false
	}
	f.n++
	return true
}

type fakePub struct {
	mu   sync.Mutex
	msgs []any
}

func (f *fakePub) Publish(_ context.Context, _ string, p any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, p)
	return nil
}

var t0 = time.Date(2026, 10, 9, 10, 0, 0, 0, tradecal.Shanghai())

type rig struct {
	e          *Engine
	repo       *fakeRepo
	q          *fakeQuotes
	audit      *fakeAudit
	pub        *fakePub
	clock      time.Time
	generation int64
}

func newRig(t *testing.T, repo *fakeRepo) *rig {
	t.Helper()
	if repo == nil {
		repo = &fakeRepo{mode: risk.L1, haveMode: true}
	}
	r := &rig{repo: repo, audit: &fakeAudit{}, pub: &fakePub{}, clock: t0}
	r.q = &fakeQuotes{m: map[string]Snapshot{"000001.SZ": r.snap(10.00)}}
	r.e = NewEngine(repo, r.q, r.audit, r.pub, log.DefaultLogger)
	r.e.now = func() time.Time { return r.clock }
	if err := r.e.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.e.OnMarketState(context.Background(), StatePayload{Phase: "HOT", Position: 1, AsOf: t0})
	return r
}

func (r *rig) snap(last float64) Snapshot {
	return Snapshot{Symbol: "000001.SZ", Time: r.clock, AsOf: r.clock, PreClose: 10, Last: last, Bid1: last - 0.01, Ask1: last, Amount: 3e8}
}

func (r *rig) account(equity, avail float64, holdings ...risk.Holding) {
	r.accountWithOrders(equity, avail, nil, holdings...)
}

func (r *rig) accountWithOrders(equity, avail float64, observed []string, holdings ...risk.Holding) {
	r.generation++
	if holdings == nil {
		holdings = []risk.Holding{}
	}
	for i := range holdings {
		if holdings[i].MarketValue == 0 && holdings[i].Quantity > 0 {
			holdings[i].MarketValue = float64(holdings[i].Quantity) * holdings[i].AvgCost
		}
	}
	cash := equity
	for _, h := range holdings {
		cash -= h.MarketValue
	}
	if observed == nil {
		observed = []string{}
	}
	if err := r.e.OnAccount(context.Background(), AccountPayload{
		Version: 1, Kind: "full", AccountID: "default", SnapshotID: fmt.Sprint(r.generation), Generation: r.generation,
		TradingDay: r.clock.In(tradecal.Shanghai()).Format("2006-01-02"), Cash: cash, FrozenCash: cash - avail, DayStartKnown: true,
		AccountType: risk.SIM, Equity: equity, Available: avail, DayStartEquity: 1_000_000,
		Holdings: holdings, AsOf: r.clock, OpenOrders: []risk.OpenOrder{}, ObservedOrders: observed,
		Reconciliation: accountstate.Reconciliation{Status: "matched", AsOf: r.clock},
	}); err != nil {
		panic(err)
	}
}

func buy(id string, vol int) risk.Order {
	return risk.Order{ClientID: id, Account: risk.SIM, Symbol: "000001.SZ", Side: risk.Buy, Price: 10, Volume: vol, Source: risk.Auto, Sector: "银行"}
}

func TestReservationPreventsDoubleSpend(t *testing.T) {
	r := newRig(t, nil)
	r.account(1_000_000, 15_000)
	ctx := context.Background()
	d1, _ := r.e.Check(ctx, buy("a", 1000))
	if !d1.Approved || d1.Volume != 1000 {
		t.Fatal(d1.Reason)
	}
	d2, _ := r.e.Check(ctx, buy("b", 1000))
	if !d2.Approved || d2.Volume != 400 {
		t.Fatalf("second order should only get the remaining cash: %+v", d2)
	}
	// Merely advancing time cannot clear an order absent from the ledger.
	r.clock = r.clock.Add(3 * time.Second)
	r.q.m["000001.SZ"] = r.snap(10)
	r.account(1_000_000, 15_000)
	if d3, _ := r.e.Check(ctx, buy("c", 1000)); d3.Approved {
		t.Fatal("unobserved approvals must remain reserved", d3.Volume)
	}
	if r.audit.n != 3 {
		t.Fatal("every check is audited", r.audit.n)
	}
}

func TestKillSwitchSurvivesRestart(t *testing.T) {
	repo := &fakeRepo{mode: risk.L1, haveMode: true}
	r := newRig(t, repo)
	ctx := context.Background()
	if _, err := r.e.TriggerKill(ctx, risk.KillFromClient, "test", ""); err == nil {
		t.Fatal("client trigger needs operator")
	}
	st, err := r.e.TriggerKill(ctx, risk.KillFromClient, "test", "owner")
	if err != nil || !st.Kill.Active || st.Mode != risk.L0 {
		t.Fatal(err, st)
	}
	// 重启：从库里恢复。
	r2 := newRig(t, repo)
	r2.account(1_000_000, 500_000)
	if d, _ := r2.e.Check(ctx, buy("x", 100)); d.Approved || d.Rule != "R01" {
		t.Fatal("kill switch must survive restart", d)
	}
	if _, err := r2.e.ResetKill(ctx, "owner", "yes", ""); err == nil {
		t.Fatal("needs CONFIRM")
	}
	st, err = r2.e.ResetKill(ctx, "owner", risk.ResetConfirm, "checked")
	if err != nil || st.Kill.Active || st.Mode != risk.L0 {
		t.Fatal(err, st)
	}
	if _, err := r2.e.SetMode(ctx, "L1", "owner", ""); err != nil {
		t.Fatal(err)
	}
	if d, _ := r2.e.Check(ctx, buy("y", 100)); !d.Approved {
		t.Fatal(d.Reason)
	}
}

func TestKillSaveRetried(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	r.repo.failKill = true
	st, err := r.e.TriggerKill(ctx, risk.KillFromTerminal, "终端失联", "")
	if err == nil || !st.Kill.Active {
		t.Fatal("must stop in memory and report the save error", err)
	}
	r.account(1_000_000, 500_000)
	if d, _ := r.e.Check(ctx, buy("a", 100)); d.Rule != "R01" {
		t.Fatal(d.Rule)
	}
	r.repo.failKill = false
	r.e.Tick(ctx)
	if len(r.repo.kills) != 1 || !r.repo.kills[0].Active || r.repo.kills[0].Source != risk.KillFromTerminal {
		t.Fatal(r.repo.kills)
	}
	r.e.Tick(ctx)
	if len(r.repo.kills) != 1 {
		t.Fatal("saved once")
	}
}

func TestNotReadyRejects(t *testing.T) {
	repo := &fakeRepo{}
	e := NewEngine(repo, &fakeQuotes{m: map[string]Snapshot{}}, &fakeAudit{}, &fakePub{}, log.DefaultLogger)
	o := buy("a", 100)
	o.Side, o.Source, o.Operator = risk.Sell, risk.Manual, "owner"
	if d, _ := e.Check(context.Background(), o); d.Approved || d.Rule != risk.RuleInvalid {
		t.Fatal(d)
	}
}

func TestDailyLossLatches(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	r.account(979_000, 500_000)
	if d, _ := r.e.Check(ctx, buy("a", 100)); d.Rule != "R15" {
		t.Fatal(d.Rule, d.Reason)
	}
	// 回本也保持到收盘。
	r.clock = r.clock.Add(time.Minute)
	r.q.m["000001.SZ"] = r.snap(10)
	r.account(1_000_000, 500_000)
	if d, _ := r.e.Check(ctx, buy("b", 100)); d.Rule != "R15" {
		t.Fatal("latched", d.Rule)
	}
	if len(r.repo.breakers) != 1 {
		t.Fatal(r.repo.breakers)
	}
	// 重启后锁存和开仓笔数从库里恢复。
	restarted := newRig(t, &fakeRepo{mode: risk.L1, haveMode: true, day: DayState{
		Breakers: map[risk.AccountType]string{risk.SIM: "当日亏损 -2.10%"},
		Buys:     map[risk.AccountType]int{risk.SIM: 3},
	}})
	restarted.account(1_000_000, 500_000)
	if d, _ := restarted.e.Check(ctx, buy("r", 100)); d.Rule != "R15" {
		t.Fatal("latch must survive restart", d.Rule)
	}
	if restarted.e.State().BuysToday != 3 {
		t.Fatal(restarted.e.State().BuysToday)
	}
	// 卖出放行。
	r.account(1_000_000, 500_000, risk.Holding{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10, MarketValue: 10_000})
	sell := buy("s", 1000)
	sell.Side = risk.Sell
	if d, _ := r.e.Check(ctx, sell); !d.Approved {
		t.Fatal(d.Reason)
	}
	// 下一交易日解除。
	r.clock = time.Date(2026, 10, 12, 10, 0, 0, 0, tradecal.Shanghai())
	r.q.m["000001.SZ"] = r.snap(10)
	r.account(1_000_000, 500_000)
	r.e.OnMarketState(ctx, StatePayload{Phase: "HOT", Position: 1, AsOf: r.clock})
	if d, _ := r.e.Check(ctx, buy("c", 100)); !d.Approved {
		t.Fatal(d.Reason)
	}
}

func TestMarketDownTriggersKill(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	r.account(1_000_000, 500_000, risk.Holding{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10})
	r.e.OnSnapshot(ctx, SnapshotMetaPayload{})
	r.clock = r.clock.Add(10 * time.Second)
	r.e.Tick(ctx)
	if r.e.State().Kill.Active {
		t.Fatal("too early")
	}
	r.clock = r.clock.Add(31 * time.Second)
	r.e.Tick(ctx)
	st := r.e.State()
	if !st.Kill.Active || st.Kill.Source != risk.KillFromMarket || len(r.repo.kills) != 1 {
		t.Fatalf("%+v", st.Kill)
	}
}

func TestMarketHeartbeatKeepsAlive(t *testing.T) {
	r := newRig(t, nil)
	r.e.ref["000001.SZ"] = RefInfo{Suspended: true, StatusAsOf: r.clock}
	ctx := context.Background()
	r.account(1_000_000, 500_000, risk.Holding{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10})
	r.e.OnSnapshot(ctx, SnapshotMetaPayload{})
	for i := 0; i < 4; i++ {
		r.clock = r.clock.Add(20 * time.Second)
		r.e.OnSnapshot(ctx, SnapshotMetaPayload{AsOf: r.clock, Count: 5000})
		r.e.Tick(ctx)
	}
	if r.e.State().Kill.Active {
		t.Fatal("held stock suspended but market alive")
	}
}

func TestNoonBreakDoesNotTriggerKill(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	r.account(1_000_000, 500_000, risk.Holding{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10})
	r.clock = time.Date(2026, 10, 9, 11, 29, 0, 0, tradecal.Shanghai())
	r.q.m["000001.SZ"] = r.snap(10)
	r.e.OnSnapshot(ctx, SnapshotMetaPayload{})
	r.clock = time.Date(2026, 10, 9, 12, 30, 0, 0, tradecal.Shanghai())
	r.e.Tick(ctx)
	// 13:00 开盘后要等满 30 秒才判断。
	r.clock = time.Date(2026, 10, 9, 13, 0, 1, 0, tradecal.Shanghai())
	r.e.Tick(ctx)
	if r.e.State().Kill.Active {
		t.Fatal("afternoon open must not trip on the lunch gap")
	}
}

func TestWatchPublishesExitOnce(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	r.account(1_000_000, 500_000, risk.Holding{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10, StopPrice: 9.5})
	r.q.m["000001.SZ"] = r.snap(9.40)
	r.e.OnSnapshot(ctx, SnapshotMetaPayload{})
	r.e.OnSnapshot(ctx, SnapshotMetaPayload{})
	if len(r.pub.msgs) != 1 {
		t.Fatal(len(r.pub.msgs))
	}
	ex := r.pub.msgs[0].(ExitPayload)
	if ex.Trigger != risk.ExitStopLoss || ex.Volume != 1000 || ex.ExitID == "" {
		t.Fatalf("%+v", ex)
	}
	r.clock = r.clock.Add(61 * time.Second)
	r.account(1_000_000, 500_000, risk.Holding{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10, StopPrice: 9.5})
	r.q.m["000001.SZ"] = r.snap(9.40)
	r.e.OnSnapshot(ctx, SnapshotMetaPayload{})
	if len(r.pub.msgs) != 2 {
		t.Fatal("cooldown is 60s")
	}
	// 利空标记触发卖出。
	r2 := newRig(t, nil)
	r2.account(1_000_000, 500_000, risk.Holding{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10})
	r2.e.OnIntelAlert(IntelAlertPayload{Stocks: []string{"000001.SZ"}, Sentiment: -0.2})
	r2.e.OnSnapshot(ctx, SnapshotMetaPayload{})
	if len(r2.pub.msgs) != 0 {
		t.Fatal("mild news is not bad news")
	}
	r2.e.OnIntelAlert(IntelAlertPayload{Stocks: []string{"sz000001"}, Sentiment: -0.8, Title: "立案"})
	r2.e.OnSnapshot(ctx, SnapshotMetaPayload{})
	if len(r2.pub.msgs) != 1 || r2.pub.msgs[0].(ExitPayload).Trigger != risk.ExitBadNews {
		t.Fatal(r2.pub.msgs)
	}
}

func TestAuditFullRejects(t *testing.T) {
	r := newRig(t, nil)
	r.account(1_000_000, 500_000)
	r.audit.full = true
	d, _ := r.e.Check(context.Background(), buy("a", 100))
	if d.Approved || d.Rule != risk.RuleInvalid {
		t.Fatal(d)
	}
	if r.e.State().BuysToday != 0 {
		t.Fatal("rejected order must not be counted")
	}
}

func TestRejectRateAlert(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	for _, kv := range [][2]string{
		{"reject_alert_min", "4"},
		{"reject_alert_rate", "0.5"},
		{"reject_alert_cooldown_sec", "60"},
	} {
		if _, err := r.e.UpdateParam(ctx, kv[0], kv[1], "owner"); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		r.e.Check(ctx, buy(string(rune('a'+i)), 100))
	}
	r.e.Tick(ctx)
	if len(r.repo.alerts) != 0 {
		t.Fatal("three rejects are below the minimum")
	}
	r.e.Check(ctx, buy("d", 100))
	r.e.Tick(ctx)
	if len(r.repo.alerts) != 1 {
		t.Fatal(r.repo.alerts)
	}
	r.e.Tick(ctx)
	if len(r.repo.alerts) != 1 {
		t.Fatal("cooldown")
	}
	r.clock = r.clock.Add(61 * time.Second)
	r.e.Tick(ctx)
	if len(r.repo.alerts) != 2 {
		t.Fatal(r.repo.alerts)
	}
}

func TestParamAndMode(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.e.SetMode(ctx, "L2", "owner", ""); err == nil {
		t.Fatal("L2 needs live admission")
	}
	if _, err := r.e.UpdateParam(ctx, "risk.live_admitted", "true", "owner"); err != nil {
		t.Fatal(err)
	}
	if st, err := r.e.SetMode(ctx, "L2", "owner", ""); err != nil || st.Mode != risk.L2 {
		t.Fatal(err)
	}
	st, err := r.e.UpdateParam(ctx, "live_admitted", "false", "owner")
	if err != nil || st.Mode != risk.L1 {
		t.Fatal("closing admission downgrades to L1", err, st.Mode)
	}
	if _, err := r.e.UpdateParam(ctx, "max_orders_per_sec", "500", "owner"); err == nil {
		t.Fatal("HFT line")
	}
	if r.repo.params["risk.live_admitted"] != "false" {
		t.Fatal(r.repo.params)
	}
	// 人工风险度下限 3：仓位系数 0，买单被拒。
	if _, err := r.e.UpdateParam(ctx, "risk_level", "3", "owner"); err != nil {
		t.Fatal(err)
	}
	r.account(1_000_000, 500_000)
	if d, _ := r.e.Check(ctx, buy("a", 100)); d.Approved {
		t.Fatal("risk level 3 blocks buys")
	}
}

// TestProtectionLockEndToEnd 走通 R16 全链路：信号闭合 → 引擎算出保护锁并落库 →
// 后续自动买单被 R16 拒，人工单放行（保护锁只挡自动开仓）。
func TestProtectionLockEndToEnd(t *testing.T) {
	repo := &fakeRepo{mode: risk.L1, haveMode: true, params: map[string]string{
		"risk.protection_loss_streak": "2",
		"risk.protection_lock_min":    "60",
	}}
	r := newRig(t, repo)
	r.account(1_000_000, 500_000)
	ctx := context.Background()

	// 两笔连亏闭合事件触发锁；第一笔不足阈值不触发。
	pnl := -0.01
	for i := 0; i < 2; i++ {
		cl := r.clock.Add(time.Duration(i) * time.Minute)
		r.e.OnSignalClosed(ctx, SignalClosedPayload{
			SignalID: i + 1, Book: "paper", Status: "closed", StockCode: "000001.SZ",
			PnlPct: &pnl, ClosedAt: &cl,
		})
	}
	if len(repo.protections) != 1 {
		t.Fatalf("want exactly one protection record, got %v", repo.protections)
	}

	// 自动买单被 R16 拒。
	if d, _ := r.e.Check(ctx, buy("auto", 1000)); d.Approved || d.Rule != "R16" {
		t.Fatalf("locked auto buy must be rejected by R16: approved=%v rule=%s", d.Approved, d.Rule)
	}

	// 人工买单放行（只挡自动单）。
	m := buy("manual", 1000)
	m.Source, m.Operator = risk.Manual, "owner"
	if dm, _ := r.e.Check(ctx, m); !dm.Approved {
		t.Fatalf("manual buy must bypass protection lock: %s %s", dm.Rule, dm.Reason)
	}

	// 非终态事件不驱动锁：换一只未锁的股票，status=open 不应产生记录。
	open := SignalClosedPayload{SignalID: 3, Book: "paper", Status: "open", StockCode: "600519.SH", PnlPct: &pnl, ClosedAt: &r.clock}
	r.e.OnSignalClosed(ctx, open)
	if len(repo.protections) != 1 {
		t.Fatalf("non-terminal event must not trigger a lock: %v", repo.protections)
	}
}

// TestProtectionStaleCloseDoesNotAlert 覆盖回放/补发的旧闭合：closed_at 早于锁定时长时
// 算出的锁已过期，不为死锁落库、不发指向过去的告警（引擎层闸门）。
func TestProtectionStaleCloseDoesNotAlert(t *testing.T) {
	repo := &fakeRepo{mode: risk.L1, haveMode: true, params: map[string]string{
		"risk.protection_cooldown_min": "10",
	}}
	r := newRig(t, repo)
	ctx := context.Background()
	pnl := -0.01
	old := r.clock.Add(-2 * time.Hour)
	r.e.OnSignalClosed(ctx, SignalClosedPayload{
		SignalID: 1, Book: "paper", Status: "closed", StockCode: "000001.SZ",
		PnlPct: &pnl, ClosedAt: &old,
	})
	if len(repo.protections) != 0 {
		t.Fatalf("stale close must not persist a protection record, got %v", repo.protections)
	}
	// 且此刻可见状态为未锁定（过期锁不生效）。
	r.account(1_000_000, 500_000)
	if d, _ := r.e.Check(ctx, buy("x", 1000)); !d.Approved {
		t.Fatalf("expired lock must not block buys: %s %s", d.Rule, d.Reason)
	}
}

func (r *rig) accountFor(account risk.AccountType, equity, dayStart, avail float64, holdings ...risk.Holding) {
	r.generation++
	if holdings == nil {
		holdings = []risk.Holding{}
	}
	for i := range holdings {
		if holdings[i].MarketValue == 0 && holdings[i].Quantity > 0 {
			holdings[i].MarketValue = float64(holdings[i].Quantity) * holdings[i].AvgCost
		}
	}
	cash := equity
	for _, h := range holdings {
		cash -= h.MarketValue
	}
	if err := r.e.OnAccount(context.Background(), AccountPayload{
		Version: 1, Kind: "full", AccountID: "default", SnapshotID: fmt.Sprintf("%s-%d", account, r.generation), Generation: r.generation,
		TradingDay: r.clock.In(tradecal.Shanghai()).Format("2006-01-02"), Cash: cash, FrozenCash: cash - avail, DayStartKnown: true,
		AccountType: account, Equity: equity, Available: avail, DayStartEquity: dayStart,
		Holdings: holdings, AsOf: r.clock, OpenOrders: []risk.OpenOrder{}, ObservedOrders: []string{},
		Reconciliation: accountstate.Reconciliation{Status: "matched", AsOf: r.clock},
	}); err != nil {
		panic(err)
	}
}

func TestEngineWiresR14RateComplianceAndCheckCancel(t *testing.T) {
	repo := &fakeRepo{mode: risk.L1, haveMode: true, params: map[string]string{
		"risk.max_daily_buys":     "50",
		"risk.max_orders_per_sec": "100",
	}}
	r := newRig(t, repo)
	ctx := context.Background()
	r.account(1_000_000, 900_000, risk.Holding{Symbol: "000001.SZ", Quantity: 10_000, Available: 10_000, AvgCost: 10})

	// 放行 20 笔真实卖单（推进时钟避开每秒上限）→ RecordOrder 记满 OrdersToday = 20。
	for i := 0; i < 20; i++ {
		r.clock = r.clock.Add(2 * time.Second)
		r.q.m["000001.SZ"] = r.snap(10)
		r.account(1_000_000, 900_000, risk.Holding{Symbol: "000001.SZ", Quantity: 10_000, Available: 10_000, AvgCost: 10})
		s := buy(fmt.Sprintf("s%d", i), 100)
		s.Side = risk.Sell
		if d, _ := r.e.Check(ctx, s); !d.Approved {
			t.Fatalf("sell %d rejected unexpectedly: %s %s", i, d.Rule, d.Reason)
		}
	}

	// 独立 CheckCancel：留存 1s < 3s → 被 R14 拦截；保护性止损豁免；留存 5s 放行并累计 CancelsToday。
	if d, _ := r.e.CheckCancel(ctx, risk.SIM, r.clock.Add(-1*time.Second), false); d.Approved || d.Rule != "R14" {
		t.Fatalf("1s rest cancel must be rejected by R14: %+v", d)
	}
	if d, _ := r.e.CheckCancel(ctx, risk.SIM, r.clock.Add(-500*time.Millisecond), true); !d.Approved {
		t.Fatalf("protective stop cancel must be exempt: %+v", d)
	}

	// 回报 9 笔撤单，其中第一笔就是上面 CheckCancel 已计过的那笔，不重复计（共 9 笔，9/20 = 45% > 40%）。
	for i := 0; i < 9; i++ {
		r.e.OnOrderAction(OrderActionPayload{ClientID: fmt.Sprintf("c%d", i), AccountType: risk.SIM, Action: "cancel"})
	}
	// 下一笔正常委托必须因真实 OrdersToday=20, CancelsToday=9（45% > 40%）被 R14 拦截！
	r.clock = r.clock.Add(2 * time.Second)
	r.q.m["000001.SZ"] = r.snap(10)
	observed := make([]string, 20) // 卖单都已入账，免得先撞上 R13 自成交
	for i := range observed {
		observed[i] = fmt.Sprintf("s%d", i)
	}
	r.accountWithOrders(1_000_000, 900_000, observed)
	if d, _ := r.e.Check(ctx, buy("after-cancel-storm", 100)); d.Approved || d.Rule != "R14" {
		t.Fatalf("45%% cancel ratio must be enforced live by R14, got %+v", d)
	}
}

func TestEngineWiresCorpActionLow10DCrisisAndSevereAnomaly(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	r.account(1_000_000, 500_000)

	// 1. 公司行动 + Low10D 接入 R03：核验通过放行，Low10D < 1.00 触发面值退市拦截。
	r.e.UpdateCorporateAction(risk.CorporateActionInfo{
		Symbol:       "000001.SZ",
		DataVerified: true,
	})
	if d, _ := r.e.Check(ctx, buy("ca-ok", 100)); !d.Approved {
		t.Fatalf("verified clean corp action should pass: %+v", d)
	}
	r.e.UpdateLow10D("000001.SZ", 0.96)
	if d, _ := r.e.Check(ctx, buy("ca-low10d", 100)); d.Approved || d.Rule != "R03" {
		t.Fatalf("Low10D=0.96 must fail R03 face-value delisting check: %+v", d)
	}
	// 恢复正常 Low10D 并测试全量替换 Fail-Closed：未在名单中的标的禁止买入。
	r.e.SetLow10D(map[string]float64{"000001.SZ": 9.50})
	r.e.ReplaceCorporateActions([]risk.CorporateActionInfo{
		{Symbol: "600519.SH", DataVerified: true},
	})
	if d, _ := r.e.Check(ctx, buy("ca-missing", 100)); d.Approved || d.Rule != "R03" {
		t.Fatalf("missing symbol after ReplaceCorporateActions must fail-closed at R03: %+v", d)
	}
	// 重新把 000001.SZ 加入核验表。
	r.e.UpdateCorporateAction(risk.CorporateActionInfo{Symbol: "000001.SZ", DataVerified: true})

	// 2. 严重异动余量接入 R03：余量 2% < 4% 拦截买入。
	hr := 0.02
	r.e.UpdateSevereAnomaly("000001.SZ", risk.SevereAnomalyState{Headroom10D: &hr})
	if d, _ := r.e.Check(ctx, buy("sa-block", 100)); d.Approved || d.Rule != "R03" {
		t.Fatalf("severe anomaly headroom 2%% must block at R03: %+v", d)
	}
	r.e.ReplaceSevereAnomaly(nil)

	// 3. R17 危机流动性守卫接入：盘中触发 3 项指标升级 Lv3 → 权益买单被 R17 拦截，卖出仍放行。
	ld := 85
	micro := -0.08
	disc := 0.20
	st := r.e.OnCrisisMetricsIntraday(risk.CrisisMetrics{
		LimitDownCount:            &ld,
		MicroVsCSI300Excess3D:     &micro,
		FuturesAnnualizedDiscount: &disc,
	})
	if st.Tier != risk.CrisisLv3 {
		t.Fatalf("want CrisisLv3, got %+v", st)
	}
	if d, _ := r.e.Check(ctx, buy("crisis-block", 100)); d.Approved || d.Rule != "R17" {
		t.Fatalf("Lv3 crisis must block equity buy at R17: %+v", d)
	}
	r.accountWithOrders(1_000_000, 500_000, []string{"ca-ok"}, risk.Holding{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10})
	sell := buy("crisis-sell", 500)
	sell.Side = risk.Sell
	if d, _ := r.e.Check(ctx, sell); !d.Approved {
		t.Fatalf("Lv3 crisis must never block sells: %+v", d)
	}
}

func TestEngineHighsWatermarkClearedOnCloseAndKeptOverNight(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()

	// 1. SIM 和 LIVE 同时持有 000001.SZ，拉高到 12.00 写入 e.highs 水位线。
	r.accountFor(risk.SIM, 1_000_000, 1_000_000, 500_000,
		risk.Holding{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10.00})
	r.accountFor(risk.LIVE, 1_000_000, 1_000_000, 500_000,
		risk.Holding{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10.00})
	r.q.m["000001.SZ"] = Snapshot{Symbol: "000001.SZ", Time: r.clock, AsOf: r.clock, PreClose: 11.50, Last: 12.00, Bid1: 11.99, Ask1: 12.00, Amount: 3e8}
	r.e.OnSnapshot(ctx, SnapshotMetaPayload{})
	if r.e.highs["SIM|000001.SZ"].price != 12.00 || r.e.highs["LIVE|000001.SZ"].price != 12.00 {
		t.Fatalf("expected both watermarks at 12.00, got %+v", r.e.highs)
	}

	// 2. SIM 清仓（持仓表不再包含 000001.SZ）→ installAccount 必须立刻清理 SIM|000001.SZ，同时保留 LIVE|000001.SZ。
	r.accountFor(risk.SIM, 1_000_000, 1_000_000, 1_000_000)
	if _, exists := r.e.highs["SIM|000001.SZ"]; exists {
		t.Fatalf("closed position watermark must be pruned on installAccount: %+v", r.e.highs)
	}
	if r.e.highs["LIVE|000001.SZ"].price != 12.00 {
		t.Fatalf("other account watermark must stay intact: %+v", r.e.highs)
	}

	// 3. SIM 同日重新以 10.00 买入，现价 10.10 不得因旧 12.00 水位线误触发 ExitTrailing！
	r.pub.msgs = nil
	r.accountFor(risk.SIM, 1_000_000, 1_000_000, 500_000,
		risk.Holding{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10.00})
	r.q.m["000001.SZ"] = Snapshot{Symbol: "000001.SZ", Time: r.clock, AsOf: r.clock, PreClose: 10.00, Last: 10.10, Bid1: 10.09, Ask1: 10.10, Amount: 3e8}
	r.e.OnSnapshot(ctx, SnapshotMetaPayload{})
	for _, msg := range r.pub.msgs {
		ex := msg.(ExitPayload)
		if ex.Account == risk.SIM && ex.Trigger == risk.ExitTrailing {
			t.Fatalf("re-entered position must not trigger stale ExitTrailing: %+v", ex)
		}
	}

	// 4. 换日保留仍持有标的的水位线：移动止盈看持仓以来最高价，隔夜清空会漏掉次日回撤。
	r.clock = time.Date(2026, 10, 12, 10, 0, 0, 0, tradecal.Shanghai())
	r.e.rollDay(r.clock)
	if r.e.highs["LIVE|000001.SZ"].price != 12.00 {
		t.Fatalf("held position watermark must survive the night, got %+v", r.e.highs)
	}
}

func TestHeartbeatCannotMaskHeldQuoteLoss(t *testing.T) {
	for _, prior := range []bool{true, false} {
		r := newRig(t, nil)
		ctx := context.Background()
		r.account(1000000, 500000, risk.Holding{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10})
		if prior {
			r.e.ref["000001.SZ"] = RefInfo{Suspended: true, StatusAsOf: r.clock.AddDate(0, 0, -1)}
		}
		r.e.OnSnapshot(ctx, SnapshotMetaPayload{Count: 5000, AsOf: r.clock.Add(time.Hour)})
		if r.e.State().LastQuoteAt.After(r.clock) {
			t.Fatal("future heartbeat accepted")
		}
		r.e.Tick(ctx)
		for i := 0; i < 4; i++ {
			r.clock = r.clock.Add(10 * time.Second)
			r.e.OnSnapshot(ctx, SnapshotMetaPayload{AsOf: r.clock, Count: 5000})
			r.e.Tick(ctx)
		}
		if !r.e.State().Kill.Active || len(r.repo.kills) != 1 {
			t.Fatal("stale holding masked by market")
		}
	}
}
