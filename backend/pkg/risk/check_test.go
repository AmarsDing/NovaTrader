package risk

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"server/pkg/tradecal"
)

// 2026-10-09 周五 10:00，连续竞价。
var now = time.Date(2026, 10, 9, 10, 0, 0, 0, tradecal.Shanghai())

func quote(sym string, prev float64) *Quote {
	return &Quote{
		Symbol: sym, Last: prev, PrevClose: prev, Bid1: prev - 0.01, Ask1: prev,
		Amount: 2e8, PrevAmount: 1e8, ListedDays: 1000, Time: now.Add(-time.Second),
	}
}

// base 是一张全部规则都能通过的买单。
func base() Input {
	return Input{
		Now:     now,
		Session: tradecal.Session{Phase: tradecal.AMTrading, Trading: true},
		Mode:    L1,
		Order: Order{
			ClientID: "c1", Account: SIM, Symbol: "000001.SZ", Side: Buy,
			Price: 10.00, Volume: 1000, Source: Auto, Sector: "银行",
		},
		Account: Account{
			Type: SIM, Equity: 1_000_000, Available: 500_000, DayStartEquity: 1_000_000,
			Holdings: map[string]Holding{}, AsOf: now.Add(-5 * time.Second),
		},
		Quote:  quote("000001.SZ", 10.00),
		Market: Market{Phase: "HOT"},
	}
}

func check(t *testing.T, in Input, p Params, wantRule string) Decision {
	t.Helper()
	d := Check(in, p)
	if wantRule == "" {
		if !d.Approved {
			t.Fatalf("want approved, got %s %s", d.Rule, d.Reason)
		}
		return d
	}
	if d.Approved || d.Rule != wantRule {
		t.Fatalf("want reject by %s, got approved=%v rule=%s reason=%s", wantRule, d.Approved, d.Rule, d.Reason)
	}
	return d
}

func TestBaseApproved(t *testing.T) {
	d := check(t, base(), Defaults(), "")
	if d.Volume != 1000 || d.Adjusted || len(d.Results) != len(chain) {
		t.Fatalf("%+v", d)
	}
	for i, r := range d.Results {
		if want := chain[i].id; r.Rule != want {
			t.Fatalf("rule %d is %s, want %s", i, r.Rule, want)
		}
	}
}

func TestInvalidInput(t *testing.T) {
	in := base()
	in.Order.Symbol = "abc"
	check(t, in, Defaults(), RuleInvalid)
	in = base()
	in.Order.Volume = 0
	check(t, in, Defaults(), RuleInvalid)
}

func TestFirstFailureStops(t *testing.T) {
	in := base()
	in.KillSwitch = true
	in.Quote.Time = now.Add(-time.Hour)
	d := check(t, in, Defaults(), "R01")
	if len(d.Results) != 1 {
		t.Fatal("chain should stop at R01")
	}
}

func TestAuth(t *testing.T) {
	p := Defaults()
	in := base()
	in.Mode = L0
	check(t, in, p, "R01")

	in = base()
	in.Order.Account = LIVE
	in.Mode = L1
	check(t, in, p, "R01")
	in.Mode = L2
	check(t, in, p, "R01") // 准入未通过
	p.LiveAdmitted = true
	check(t, in, p, "")

	in = base()
	in.Order.Source = Manual
	check(t, in, Defaults(), "R01") // 缺操作人
	in.Order.Operator = "owner"
	check(t, in, Defaults(), "")

	// Kill Switch：人工卖出放行，自动卖出拒绝。
	in = sellInput(1000, 1000)
	in.KillSwitch = true
	in.Mode = L0
	check(t, in, Defaults(), "R01")
	in.Order.Source = Manual
	in.Order.Operator = "owner"
	check(t, in, Defaults(), "")
}

func TestFresh(t *testing.T) {
	in := base()
	in.Quote.Time = now.Add(-11 * time.Second)
	check(t, in, Defaults(), "R02")
	in.Order.Source = Manual
	in.Order.Operator = "owner"
	check(t, in, Defaults(), "")
	in = base()
	in.Quote = nil
	check(t, in, Defaults(), "R02")
}

func TestTradable(t *testing.T) {
	p := Defaults()
	in := base()
	in.Session = tradecal.Session{Phase: tradecal.NoonBreak}
	check(t, in, p, "R03")

	in = base()
	in.Quote.Suspended = true
	check(t, in, p, "R03")

	in = base()
	in.Quote.ST = true
	check(t, in, p, "R03")

	in = base()
	in.Quote.ListedDays = 3
	check(t, in, p, "R03")

	in = base()
	p.Blacklist = map[string]bool{"000001.SZ": true}
	in.Order.Symbol = "sz000001"
	check(t, in, p, "R03")

	// ST 卖出不受限制。
	in = sellInput(1000, 1000)
	in.Quote.ST = true
	check(t, in, Defaults(), "")
}

// 集合竞价阶段只看涨跌停，不看价格笼子，便于单独验证各板块幅度。
func auctionBuy(sym string, prev, price float64, vol int, st bool) Input {
	in := base()
	in.Now = time.Date(2026, 10, 9, 9, 20, 0, 0, tradecal.Shanghai())
	in.Session = tradecal.Session{Phase: tradecal.CallAuction}
	in.Order.Symbol, in.Order.Price, in.Order.Volume = sym, price, vol
	in.Quote = quote(sym, prev)
	in.Quote.Time = in.Now
	in.Quote.ST = st
	in.Account.AsOf = in.Now
	return in
}

func TestLimitByBoard(t *testing.T) {
	p := Defaults()
	p.AllowSTBuy = true
	cases := []struct {
		name    string
		sym     string
		st      bool
		ok, bad float64
	}{
		{"主板 10%", "600519.SH", false, 11.00, 11.01},
		{"主板 ST 10%（2026-07-06 起）", "600519.SH", true, 11.00, 11.01},
		{"深主板 10%", "000001.SZ", false, 11.00, 11.01},
		{"创业板 20%", "300750.SZ", false, 12.00, 12.01},
		{"创业板 ST 20%", "300750.SZ", true, 12.00, 12.01},
		{"科创板 20%", "688981.SH", false, 12.00, 12.01},
		{"科创板 ST 20%", "688981.SH", true, 12.00, 12.01},
		{"北交所 30%", "830001.BJ", false, 13.00, 13.01},
	}
	for _, c := range cases {
		vol := 200
		in := auctionBuy(c.sym, 10.00, c.ok, vol, c.st)
		if d := Check(in, p); !d.Approved {
			t.Fatalf("%s: %.2f should pass: %s", c.name, c.ok, d.Reason)
		}
		in = auctionBuy(c.sym, 10.00, c.bad, vol, c.st)
		if d := Check(in, p); d.Approved || d.Rule != "R04" {
			t.Fatalf("%s: %.2f should be rejected by R04, got %s %s", c.name, c.bad, d.Rule, d.Reason)
		}
	}
	// 2026-07-06 之前主板 ST 是 5%。
	in := auctionBuy("600519.SH", 10.00, 10.51, 200, true)
	in.Now = time.Date(2026, 7, 3, 9, 20, 0, 0, tradecal.Shanghai())
	in.Quote.Time, in.Account.AsOf = in.Now, in.Now
	if d := Check(in, p); d.Rule != "R04" {
		t.Fatalf("main ST before 2026-07-06 is 5%%: %s %s", d.Rule, d.Reason)
	}
	// 跌停以下卖出也拒绝。
	in = auctionBuy("600519.SH", 10.00, 8.99, 200, false)
	in.Order.Side = Sell
	in.Account.Holdings = map[string]Holding{"600519.SH": {Symbol: "600519.SH", Quantity: 200, Available: 200}}
	check(t, in, p, "R04")
	// 非 0.01 价位。
	in = auctionBuy("600519.SH", 10.00, 10.005, 200, false)
	check(t, in, p, "R04")
}

func TestPriceCage(t *testing.T) {
	cases := []struct {
		sym     string
		ask     float64
		ok, bad float64
	}{
		{"000001.SZ", 10.00, 10.20, 10.21},
		{"000001.SZ", 3.00, 3.10, 3.11},    // 10 个价位兜底
		{"688981.SH", 3.00, 3.06, 3.07},    // 科创板没有兜底
		{"830001.BJ", 10.50, 11.02, 11.03}, // 北交所 5%
	}
	for _, c := range cases {
		mk := func(price float64) Input {
			in := base()
			in.Order.Symbol, in.Order.Price, in.Order.Volume = c.sym, price, 200
			in.Quote = quote(c.sym, c.ask)
			in.Quote.Ask1 = c.ask
			return in
		}
		check(t, mk(c.ok), Defaults(), "")
		check(t, mk(c.bad), Defaults(), "R04")
	}
	// 14:57 以后是收盘集合竞价，不检查笼子。
	in := base()
	in.Now = time.Date(2026, 10, 9, 14, 58, 0, 0, tradecal.Shanghai())
	in.Session = tradecal.Session{Phase: tradecal.PMTrading, Trading: true, Late: true}
	in.Quote.Time, in.Account.AsOf = in.Now, in.Now
	in.Order.Price = 10.50
	check(t, in, Defaults(), "")
	// 卖出笼子：买一 10.00 时下限 9.80。
	in = sellInput(1000, 1000)
	in.Quote.Bid1 = 10.00
	in.Order.Price = 9.79
	check(t, in, Defaults(), "R04")
	in.Order.Price = 9.80
	check(t, in, Defaults(), "")
}

func TestLot(t *testing.T) {
	in := base()
	in.Order.Volume = 150
	check(t, in, Defaults(), "R05")

	in = base()
	in.Order.Symbol, in.Order.Volume = "688981.SH", 180
	in.Quote = quote("688981.SH", 10)
	check(t, in, Defaults(), "R05")
	in.Order.Volume = 201
	check(t, in, Defaults(), "")

	in = base()
	in.Order.Symbol, in.Order.Volume = "830001.BJ", 101
	in.Quote = quote("830001.BJ", 10)
	check(t, in, Defaults(), "")

	in = base()
	in.Order.Symbol, in.Order.Volume = "300750.SZ", 300_100
	in.Quote = quote("300750.SZ", 10)
	check(t, in, Defaults(), "R05")
}

func sellInput(qty, avail int) Input {
	in := base()
	in.Order.Side = Sell
	in.Order.Volume = avail
	in.Order.Price = 10.00
	in.Account.Holdings = map[string]Holding{
		"000001.SZ": {Symbol: "000001.SZ", Quantity: qty, Available: avail, AvgCost: 9.5, MarketValue: float64(qty) * 10},
	}
	return in
}

func TestSellableT1(t *testing.T) {
	in := sellInput(1000, 0) // 今天买的，T+1 不能卖
	in.Order.Volume = 100
	check(t, in, Defaults(), "R06")

	in = sellInput(1000, 600)
	h := in.Account.Holdings["000001.SZ"]
	h.FrozenSell = 100
	in.Account.Holdings["000001.SZ"] = h
	in.Order.Volume = 600
	check(t, in, Defaults(), "R06")
	in.Order.Volume = 500
	check(t, in, Defaults(), "")

	// 余股：可卖 250，卖 130 拆开了余股。
	in = sellInput(250, 250)
	in.Order.Volume = 130
	check(t, in, Defaults(), "R06")
	in.Order.Volume = 150
	check(t, in, Defaults(), "")

	// 科创板：可卖 250，卖 30 不足 200。
	in = sellInput(250, 250)
	in.Order.Symbol = "688981.SH"
	in.Quote = quote("688981.SH", 10)
	in.Account.Holdings = map[string]Holding{"688981.SH": {Symbol: "688981.SH", Quantity: 250, Available: 250}}
	in.Order.Volume = 30
	check(t, in, Defaults(), "R06")
	in.Order.Volume = 250
	check(t, in, Defaults(), "")

	// 卖出不受仓位、资金、熔断限制。
	in = sellInput(1000, 1000)
	in.Account.Available = 0
	in.Breaker = "当日亏损"
	in.Counters.BuysToday = 100
	check(t, in, Defaults(), "")
}

func TestSingleShrinkAndScale(t *testing.T) {
	in := base()
	in.Account.Holdings["000001.SZ"] = Holding{Symbol: "000001.SZ", Quantity: 4500, MarketValue: 45_000, Sector: "银行"}
	d := check(t, in, Defaults(), "")
	if d.Volume != 500 || !d.Adjusted || !strings.Contains(d.Results[6].Note, "1000 → 500") {
		t.Fatalf("%+v", d.Results[6])
	}

	// 冰点系数 0.2：上限 10000，已有 9950，放不下一手。
	in = base()
	in.Market.Phase = "ICE"
	in.Account.Holdings["000001.SZ"] = Holding{Symbol: "000001.SZ", MarketValue: 9_950}
	check(t, in, Defaults(), "R07")

	// M02 发布的 position_scale 优先于查表：0.6 → 上限 30000。
	in = base()
	in.Market.PositionScale = 0.6
	in.Order.Volume = 4000
	if d := check(t, in, Defaults(), ""); d.Volume != 3000 {
		t.Fatal(d.Volume)
	}

	// 风险度 2：1.0 × 0.4 → 上限 20000。
	in = base()
	in.Market.RiskLevel = 2
	in.Order.Volume = 3000
	if d := check(t, in, Defaults(), ""); d.Volume != 2000 {
		t.Fatal(d.Volume)
	}

	// 情绪缺失按 0.5。
	in = base()
	in.Market.Phase = ""
	in.Order.Volume = 3000
	if d := check(t, in, Defaults(), ""); d.Volume != 2500 {
		t.Fatal(d.Volume)
	}

	in = base()
	in.Account.AsOf = time.Time{}
	check(t, in, Defaults(), "R07")
	in = base()
	in.Account.AsOf = now.Add(-2 * time.Minute)
	check(t, in, Defaults(), "R07")
}

func TestPendingAndReservations(t *testing.T) {
	in := base()
	in.Account.Open = []OpenOrder{{ClientID: "o1", Symbol: "000001.SZ", Side: Buy, Price: 10, Volume: 3000}}
	in.Reservations = []Reservation{
		{ClientID: "o1", Symbol: "000001.SZ", Amount: 30_000}, // 已在在途委托里，不重复计
		{ClientID: "r2", Symbol: "000001.SZ", Amount: 15_000},
	}
	// 单票上限 50000，已用 30000 + 15000，剩 5000。
	if d := check(t, in, Defaults(), ""); d.Volume != 500 {
		t.Fatal(d.Volume, d.Results[6].Note)
	}
	// 预留也从可用资金里扣。
	in = base()
	in.Account.Available = 20_000
	in.Reservations = []Reservation{{ClientID: "r3", Symbol: "600000.SH", Amount: 15_000}}
	if d := check(t, in, Defaults(), ""); d.Volume != 400 {
		t.Fatal(d.Volume, d.Results[11].Note)
	}
}

// spreadHoldings 把总市值均匀分散到 n 只互不相同且分属不同板块的持仓中，
// 避免单个虚拟填充持仓触发 R18 组合集中度 HHI，便于单独验证 R08/R17 总仓上限。
func spreadHoldings(totalMV float64, n int) map[string]Holding {
	m := make(map[string]Holding, n)
	per := totalMV / float64(n)
	for i := 0; i < n; i++ {
		sym := fmt.Sprintf("600%03d.SH", 100+i)
		m[sym] = Holding{Symbol: sym, MarketValue: per, Sector: fmt.Sprintf("板块%02d", i)}
	}
	return m
}

func TestTotalAndSector(t *testing.T) {
	in := base()
	in.Account.Holdings = spreadHoldings(790_000, 10)
	in.Order.Volume = 2000
	if d := check(t, in, Defaults(), ""); d.Volume != 1000 {
		t.Fatal(d.Volume)
	}
	in.Account.Holdings = spreadHoldings(799_999, 10)
	check(t, in, Defaults(), "R08")

	in = base()
	in.Account.Holdings["600036.SH"] = Holding{Symbol: "600036.SH", MarketValue: 295_000, Sector: "银行"}
	if d := check(t, in, Defaults(), ""); d.Volume != 500 {
		t.Fatal(d.Volume)
	}
	in.Order.Sector = ""
	d := check(t, in, Defaults(), "")
	if d.Volume != 1000 || d.Results[8].Note == "" {
		t.Fatal("missing sector passes with a note")
	}
}

func TestDailyBuysLiquidityCash(t *testing.T) {
	in := base()
	in.Counters.BuysToday = 10
	check(t, in, Defaults(), "R10")

	in = base()
	in.Quote.Amount, in.Quote.PrevAmount = 1e7, 4e7
	check(t, in, Defaults(), "R11")
	// 当日成交额为 0 时用昨日成交额：6000 万 × 0.01% = 6000 元，缩到 600 股。
	in = base()
	in.Quote.Amount, in.Quote.PrevAmount = 0, 6e7
	p := Defaults()
	p.MaxParticipation = 0.0001
	if d := check(t, in, p, ""); d.Volume != 600 {
		t.Fatal(d.Volume)
	}

	in = base()
	in.Account.Available = 5_000
	d := check(t, in, Defaults(), "")
	if d.Volume != 400 {
		t.Fatal(d.Volume)
	}
	in.Account.Available = 900
	check(t, in, Defaults(), "R12")
}

func TestSelfTradeAndRate(t *testing.T) {
	in := base()
	in.Account.Open = []OpenOrder{{ClientID: "s1", Symbol: "000001.SZ", Side: Sell, Price: 9.99, Volume: 100}}
	check(t, in, Defaults(), "R13")
	in.Account.Open[0].Price = 10.01
	check(t, in, Defaults(), "")

	in = sellInput(1000, 1000)
	in.Account.Open = []OpenOrder{{ClientID: "b1", Symbol: "000001.SZ", Side: Buy, Price: 10.00, Volume: 100}}
	check(t, in, Defaults(), "R13")

	in = base()
	in.Counters.LastSecond = 5
	check(t, in, Defaults(), "R14")
	in = sellInput(1000, 1000)
	in.Counters.Today = 1000
	check(t, in, Defaults(), "R14")
}

func TestBreaker(t *testing.T) {
	in := base()
	in.Breaker = "当日亏损 2%"
	check(t, in, Defaults(), "R15")

	in = base()
	in.Account.Equity = 979_000
	check(t, in, Defaults(), "R15")
	if !DailyLossHit(in.Account, Defaults()) {
		t.Fatal("daily loss")
	}

	in = base()
	in.Market.IndexChange = -0.021
	check(t, in, Defaults(), "R15")
	in = base()
	in.Market.BurstRate = 0.6
	check(t, in, Defaults(), "R15")
	in = base()
	in.Market.RiskLevel = 3
	// 风险度 3 的仓位系数是 0，R07 先拦下。
	check(t, in, Defaults(), "R07")
}

// TestProtectionRule 覆盖 R16 的三态：锁定的自动买单被拒，卖出与人工单永远放行，
// 未锁定时放行。锁定状态由引擎经 Input.Protection 传入（推导不在规则里）。
func TestProtectionRule(t *testing.T) {
	locked := ProtectionView{Locked: true, Until: now.Add(time.Hour), Reason: "连亏 3 笔保护锁定"}

	// 锁定的自动买单被拒，理由带上锁至时刻。
	in := base()
	in.Protection = locked
	d := check(t, in, Defaults(), "R16")
	if !strings.Contains(d.Reason, "锁至") || !strings.Contains(d.Reason, "连亏 3 笔") {
		t.Fatalf("reason should carry lock text: %s", d.Reason)
	}

	// 锁定的自动卖单放行（保护锁只挡开仓）。
	in = sellInput(1000, 1000)
	in.Protection = locked
	check(t, in, Defaults(), "")

	// 锁定的人工买单放行（人工单不受保护锁约束）。
	in = base()
	in.Order.Source = Manual
	in.Order.Operator = "owner"
	in.Protection = locked
	check(t, in, Defaults(), "")

	// 未锁定时放行。
	in = base()
	check(t, in, Defaults(), "")
}

func TestPriceCageMissingBenchmarkAndChiNextStrict(t *testing.T) {
	// 1. bench <= 0 时 Fail-Closed，给出明确缺失基准价错误，不再出现「上限 0.00」或卖单静默绕过。
	in := base()
	in.Quote = &Quote{Symbol: "000001.SZ", ListedDays: 1, Time: now}
	p := Defaults()
	out := rulePrice(&in, &p, 1000)
	if out.ok || !strings.Contains(out.note, "缺少价格笼子基准价") || strings.Contains(out.note, "0.00") {
		t.Fatalf("buy with bench=0 must fail-closed with clear missing-benchmark message, got %+v", out)
	}

	inSell := sellInput(1000, 1000)
	inSell.Quote = &Quote{Symbol: "000001.SZ", ListedDays: 1, Time: now}
	out = rulePrice(&inSell, &p, 1000)
	if out.ok || !strings.Contains(out.note, "缺少价格笼子基准价") {
		t.Fatalf("sell with bench=0 must also fail-closed, got %+v", out)
	}

	// 2. 创业板（300/301）低价股严格 ±2%，无 ±10 价位兜底：基准 3.00 -> 上限 3.06，3.07 必须被 R04 拒绝。
	for _, sym := range []string{"300750.SZ", "301001.SZ"} {
		mk := func(price float64) Input {
			x := base()
			x.Order.Symbol, x.Order.Price, x.Order.Volume = sym, price, 200
			x.Quote = quote(sym, 3.00)
			x.Quote.Ask1 = 3.00
			return x
		}
		check(t, mk(3.06), Defaults(), "")
		check(t, mk(3.07), Defaults(), "R04")
	}
}

func TestSevereAnomalyGuard(t *testing.T) {
	// 1. 样本不足时严格返回 nil（「没取到 ≠ 0」）。
	short := ComputeSevereAnomalyState([]float64{0.10, 0.10}, []float64{0, 0})
	if short.Headroom10D != nil || short.Headroom30D != nil || short.CumDev10D != nil || short.MinHeadroom() != nil {
		t.Fatalf("insufficient bars must stay nil: %+v", short)
	}

	// 2. 10 日 +100% 复利几何精度验证：连续 9 日每天涨 7.7%（基准 0%），
	//    (1.077)^9 = 1.9498 → 剩余次日空间 = 2.0/1.9498 - 1 = 2.57% < 4%（线性近似会误算成 5.02%）。
	sr9 := make([]float64, 9)
	br9 := make([]float64, 9)
	for i := range sr9 {
		sr9[i] = 0.077
	}
	st10 := ComputeSevereAnomalyState(sr9, br9)
	if st10.Headroom10D == nil || *st10.Headroom10D >= 0.04 || *st10.Headroom10D <= 0.02 {
		t.Fatalf("expected compounded 10d headroom ~0.0257, got %+v", st10)
	}
	p := Defaults()
	p.SevereAnomaly = map[string]SevereAnomalyState{"000001.SZ": st10}
	in := base()
	d := check(t, in, p, "R03")
	if !strings.Contains(d.Reason, "10日+100%") {
		t.Fatalf("expected 10d severe anomaly reason, got: %s", d.Reason)
	}

	// 人工买单同样受 R03 严重异动红线约束（堵住旁路漏洞）。
	inManual := base()
	inManual.Order.Source = Manual
	inManual.Order.Operator = "owner"
	check(t, inManual, p, "R03")

	// 卖出永远放行，绝不被严重异动困住退出通道。
	inSell := sellInput(1000, 1000)
	check(t, inSell, p, "")

	// 3. 30 日 +200% 慢牛爬坡：连续 29 日每天涨 3.8%（基准 0%），
	//    (1.038)^29 ≈ 2.950 → 剩余次日空间 ≈ 1.69% < 4%（10 日窗口远未触线，但 30 日红线拦截）。
	sr29 := make([]float64, 29)
	br29 := make([]float64, 29)
	for i := range sr29 {
		sr29[i] = 0.038
	}
	st30 := ComputeSevereAnomalyState(sr29, br29)
	if st30.Headroom30D == nil || *st30.Headroom30D >= 0.04 {
		t.Fatalf("expected 30d headroom < 4%%, got %+v", st30)
	}
	if st30.Headroom10D == nil || *st30.Headroom10D < 0.30 {
		t.Fatalf("10d headroom should be well above threshold, got %+v", st30)
	}
	p.SevereAnomaly = map[string]SevereAnomalyState{"000001.SZ": st30}
	d = check(t, base(), p, "R03")
	if !strings.Contains(d.Reason, "30日+200%") {
		t.Fatalf("expected 30d severe anomaly reason, got: %s", d.Reason)
	}

	// 4. 已触发严重异动红线（Triggered=true），即使阈值设为 0 也拦截买入。
	p.MinSevereAnomalyHeadroom = 0
	p.SevereAnomaly = map[string]SevereAnomalyState{"000001.SZ": {Triggered: true}}
	check(t, base(), p, "R03")
}

func TestR18PortfolioConcentrationHHI(t *testing.T) {
	// 1. 权益 <= 0 时严格返回 nil（「没取到 ≠ 0」）。
	emptyHHI := ComputePortfolioHHI(Account{Equity: 0}, nil, nil)
	if emptyHHI.StockHHI != nil || emptyHHI.SectorHHI != nil || emptyHHI.EffectiveN != nil {
		t.Fatalf("invalid equity must return nil HHI: %+v", emptyHHI)
	}

	// 2. 精确公式与 SectorHHI >= StockHHI 不变量：
	//    两只银行股各 20 万（权 0.2），一只医药股 10 万（权 0.1），总权益 100 万：
	//    StockHHI = 0.2^2 + 0.2^2 + 0.1^2 = 0.09；EffectiveN = 1/0.09 ≈ 11.111；
	//    SectorHHI = (0.2+0.2)^2 + 0.1^2 = 0.17 >= 0.09。
	acct := Account{
		Equity: 1_000_000,
		Holdings: map[string]Holding{
			"000001.SZ": {Symbol: "000001.SZ", MarketValue: 200_000, Sector: "银行"},
			"600036.SH": {Symbol: "600036.SH", MarketValue: 200_000, Sector: "银行"},
			"600276.SH": {Symbol: "600276.SH", MarketValue: 100_000, Sector: "医药"},
		},
	}
	hhi := ComputePortfolioHHI(acct, nil, nil)
	if math.Abs(*hhi.StockHHI-0.09) > 1e-9 || math.Abs(*hhi.SectorHHI-0.17) > 1e-9 || math.Abs(*hhi.EffectiveN-1.0/0.09) > 1e-6 {
		t.Fatalf("unexpected HHI: stock=%v sector=%v effN=%v", *hhi.StockHHI, *hhi.SectorHHI, *hhi.EffectiveN)
	}

	// 3. R18 个股 HHI 解析二次方程缩量：
	//    两只不同板块持仓各 27.294 万（总市值 54.588 万 << R08 上限 80 万），
	//    otherHHI = 2 * 0.27294^2 = 0.148992，MaxStockHHI = 0.15 → 剩余空间 0.001008 →
	//    sqrt(0.001008)*1e6 ≈ 31,749 元 → 买 4000 股@10 由 R18 精确缩至 3100 股！
	in := base()
	in.Order.Volume = 4000
	in.Account.Holdings = map[string]Holding{
		"600101.SH": {Symbol: "600101.SH", MarketValue: 272_940, Sector: "行业1"},
		"600102.SH": {Symbol: "600102.SH", MarketValue: 272_940, Sector: "行业2"},
	}
	d := check(t, in, Defaults(), "")
	if d.Volume != 3100 || !d.Adjusted {
		t.Fatalf("expected R18 stock HHI shrink 4000 -> 3100, got vol=%d adj=%v results=%+v", d.Volume, d.Adjusted, d.Results)
	}
	lastRes := d.Results[len(d.Results)-1]
	if lastRes.Rule != "R18" || !lastRes.Pass || !strings.Contains(lastRes.Note, "个股 HHI") {
		t.Fatalf("expected R18 shrink result row, got %+v", lastRes)
	}

	// 4. R18 板块 HHI 拒绝：
	//    配置 MaxSectorHHI = 0.04（单板块上限约 20%，远低于 R09 的 30% 上限），银行板块已有 19.95 万（w^2=0.03980），
	//    再买 100 股@10（1000 元，银行）会令 SectorHHI = 0.2005^2 = 0.04020 > 0.04，放不下一手 → R18 拒绝！
	p := Defaults()
	p.MaxSectorHHI = 0.04
	in = base()
	in.Order.Volume = 100
	in.Account.Holdings = map[string]Holding{
		"600036.SH": {Symbol: "600036.SH", MarketValue: 100_000, Sector: "银行"},
		"601398.SH": {Symbol: "601398.SH", MarketValue: 99_500, Sector: "银行"},
	}
	d = check(t, in, p, "R18")
	if !strings.Contains(d.Reason, "板块 HHI") {
		t.Fatalf("expected sector HHI reject reason, got: %s", d.Reason)
	}

	// 5. 卖出永远放行 R18（即使当前组合极度集中）。
	inSell := sellInput(1000, 1000)
	inSell.Account.Holdings["600000.SH"] = Holding{Symbol: "600000.SH", MarketValue: 900_000, Sector: "银行"}
	check(t, inSell, Defaults(), "")
}

// 北交所只有上市首日不设涨跌幅；第 3 日起按 30% 校验。沪深注册制新股前 5 日不设限。
func TestLimitPricesNewListingByBoard(t *testing.T) {
	in := base()
	in.Order.Symbol = "920001.BJ"
	in.Quote = quote("920001.BJ", 10)
	in.Quote.ListedDays = 1
	if _, _, ok, err := LimitPrices(&in); ok || err != nil {
		t.Fatal("北交所首日不设限", err)
	}
	in.Quote.ListedDays = 3
	if up, down, ok, err := LimitPrices(&in); !ok || err != nil || up != 13 || down != 7 {
		t.Fatal(up, down, ok, err)
	}
	in.Order.Symbol = "301001.SZ"
	if _, _, ok, _ := LimitPrices(&in); ok {
		t.Fatal("创业板新股第 3 日不设限")
	}
}

func noteOf(d Decision, rule string) string {
	for _, r := range d.Results {
		if r.Rule == rule {
			return r.Note
		}
	}
	return "missing " + rule
}

// 没有数据的检查只能写「未核对」，不能和核对过的通过一个样；卖出不查这几项，也就不提示。
func TestMissingDataIsReportedAsUnchecked(t *testing.T) {
	d := check(t, base(), Defaults(), "")
	if got := noteOf(d, "R03"); !strings.HasPrefix(got, Unchecked) || !strings.Contains(got, "公司行动") || !strings.Contains(got, "严重异动") {
		t.Fatal(got)
	}
	if got := noteOf(d, "R17"); !strings.HasPrefix(got, Unchecked) {
		t.Fatal(got)
	}

	in, p := base(), Defaults()
	room := 0.5
	p.SevereAnomaly = map[string]SevereAnomalyState{"000001.SZ": {Headroom10D: &room}}
	in.CorporateAction = &CorporateActionInfo{Symbol: "000001.SZ", DataVerified: true}
	g := NewCrisisLiquidityGuard(p.Crisis)
	g.EvaluateIntraday(CrisisMetrics{}, now) // 空指标不算核对过
	st := g.State()
	in.Crisis = &st
	if got := noteOf(check(t, in, p, ""), "R17"); !strings.HasPrefix(got, Unchecked) {
		t.Fatal(got)
	}
	down := 3
	st = g.EvaluateIntraday(CrisisMetrics{LimitDownCount: &down}, now)
	in.Crisis = &st
	d = check(t, in, p, "")
	if a, b := noteOf(d, "R03"), noteOf(d, "R17"); strings.Contains(a+b, Unchecked) {
		t.Fatal(a, b)
	}

	in = base()
	in.Order.Side = Sell
	in.Account.Holdings = map[string]Holding{"000001.SZ": {Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10, MarketValue: 10_000}}
	d = check(t, in, Defaults(), "")
	if a, b := noteOf(d, "R03"), noteOf(d, "R17"); strings.Contains(a+b, Unchecked) {
		t.Fatal(a, b)
	}
}
