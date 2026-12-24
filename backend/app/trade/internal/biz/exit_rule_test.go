package biz

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

// exitMem 在内存账本上补一份卖出条件存储。
type exitMem struct {
	*MemStore
	mu    sync.Mutex
	rules map[int]ExitRule
	next  int
}

func (m *exitMem) CreateExitRule(_ context.Context, r ExitRule) (ExitRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.next++
	r.ID = m.next
	m.rules[r.ID] = r
	return r, nil
}

func (m *exitMem) ListExitRules(_ context.Context, book string, _ int) ([]ExitRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ExitRule
	for i := m.next; i >= 1; i-- {
		if r, ok := m.rules[i]; ok && r.Book == book {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *exitMem) ActiveExitRules(_ context.Context, book, symbol string) ([]ExitRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ExitRule
	for i := 1; i <= m.next; i++ {
		if r, ok := m.rules[i]; ok && r.Book == book && r.Symbol == symbol && r.Status == ExitActive {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *exitMem) UpdateExitRule(_ context.Context, r ExitRule, from string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rules[r.ID].Status != from {
		return false, nil
	}
	m.rules[r.ID] = r
	return true, nil
}

func (m *exitMem) GetExitRule(_ context.Context, id int) (ExitRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rules[id]
	if !ok {
		return ExitRule{}, ErrNotFound
	}
	return r, nil
}

func shAt(h, m int) time.Time {
	return time.Date(2026, 12, 7, h, m, 0, 0, tradecal.Shanghai())
}

func TestEvalExitTrailingStop(t *testing.T) {
	r := ExitRule{Kind: ExitTrailingStop, TrailPct: 0.05}
	d := EvalExit(r, Quote{Close: 10})
	if d.Fire || !d.Changed || *d.Rule.HighWater != 10 {
		t.Fatalf("第一根线只记最高价: %+v", d)
	}
	d = EvalExit(d.Rule, Quote{Close: 11})
	if d.Fire || *d.Rule.HighWater != 11 {
		t.Fatalf("创新高后最高价上移: %+v", d)
	}
	d = EvalExit(d.Rule, Quote{Close: 10.5})
	if d.Fire || d.Changed {
		t.Fatalf("回撤不到 5%% 不触发也不改状态: %+v", d)
	}
	d = EvalExit(d.Rule, Quote{Close: 10.45})
	if !d.Fire {
		t.Fatalf("从 11 回撤到 10.45（5%%）应触发: %+v", d)
	}
}

func TestEvalExitLimitBreak(t *testing.T) {
	r := ExitRule{Kind: ExitLimitBreak}
	if d := EvalExit(r, Quote{Close: 10.5, LimitUp: 11}); d.Fire || d.Changed {
		t.Fatalf("没封过板时不触发: %+v", d)
	}
	d := EvalExit(r, Quote{Close: 11, LimitUp: 11})
	if d.Fire || !d.Rule.SealedSeen {
		t.Fatalf("封住涨停时记下: %+v", d)
	}
	if d = EvalExit(d.Rule, Quote{Close: 10.9, LimitUp: 11}); !d.Fire {
		t.Fatalf("封过之后打开应触发: %+v", d)
	}
	if d := EvalExit(ExitRule{Kind: ExitLimitBreak, SealedSeen: true}, Quote{Close: 10.9}); d.Fire {
		t.Fatal("涨停价未知时不求值")
	}
}

func TestEvalExitTimeExit(t *testing.T) {
	r := ExitRule{Kind: ExitTimeExit, AtTime: "14:50"}
	if d := EvalExit(r, Quote{Close: 10, Time: shAt(14, 49)}); d.Fire {
		t.Fatal("14:49 的线不触发")
	}
	if d := EvalExit(r, Quote{Close: 10, Time: shAt(14, 50)}); !d.Fire {
		t.Fatal("14:50 的线应触发")
	}
}

func TestExitPriceFloorsAtLimitDown(t *testing.T) {
	if p := exitPrice(Quote{Close: 10, LimitDown: 9}); p != 9.8 {
		t.Fatalf("让价 2%% 应为 9.80，得到 %v", p)
	}
	if p := exitPrice(Quote{Close: 9.1, LimitDown: 9}); p != 9 {
		t.Fatalf("不低于跌停价，得到 %v", p)
	}
}

func TestCreateExitRuleValidation(t *testing.T) {
	mem := &exitMem{MemStore: NewMemStore(), rules: map[int]ExitRule{}}
	mem.pos[BookPaper+"|600000.SH"] = Position{Book: BookPaper, Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 10, LastPrice: 10}
	e := NewEngine(mem, allow{}, Settings{InitialCash: 1_000_000}, log.DefaultLogger)
	ctx := context.Background()
	now := shAt(10, 0)
	bad := []ExitRuleInput{
		{Account: "LIVE", Symbol: "600000.SH", Kind: ExitLimitBreak},
		{Account: "SIM", Symbol: "600000.SH", Kind: "market_sell"},
		{Account: "SIM", Symbol: "600000.SH", Kind: ExitTrailingStop, TrailPct: 0.5},
		{Account: "SIM", Symbol: "600000.SH", Kind: ExitTimeExit, AtTime: "12:00"},
		{Account: "SIM", Symbol: "600000.SH", Kind: ExitTimeExit, AtTime: "09:45"},
		{Account: "SIM", Symbol: "000001.SZ", Kind: ExitLimitBreak},
	}
	for i, in := range bad {
		if _, err := e.CreateExitRule(ctx, in, now); !errors.Is(err, ErrInvalid) {
			t.Fatalf("第 %d 个非法入参应返回 ErrInvalid，得到 %v", i, err)
		}
	}
	r, err := e.CreateExitRule(ctx, ExitRuleInput{Account: "SIM", Symbol: "600000.SH", Kind: ExitTimeExit, AtTime: "14:50"}, now)
	if err != nil || r.Status != ExitActive || !r.ValidUntil.Equal(shAt(15, 0)) {
		t.Fatalf("合法的定时卖出应建好且当天 15:00 失效: %+v %v", r, err)
	}
	if _, err := e.CreateExitRule(ctx, ExitRuleInput{Account: "SIM", Symbol: "600000.SH", Kind: ExitTimeExit, AtTime: "14:30"}, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("同类条件重复应冲突，得到 %v", err)
	}
	c, err := e.CancelExitRule(ctx, r.ID, "tester")
	if err != nil || c.Status != ExitCancelled {
		t.Fatalf("撤销失败: %+v %v", c, err)
	}
	if _, err := e.CancelExitRule(ctx, r.ID, "tester"); !errors.Is(err, ErrConflict) {
		t.Fatalf("已撤销的不能再撤，得到 %v", err)
	}
}

// 规则过期时直接标记，不下单。
func TestEvalExitRulesExpire(t *testing.T) {
	mem := &exitMem{MemStore: NewMemStore(), rules: map[int]ExitRule{}}
	e := NewEngine(mem, allow{}, Settings{InitialCash: 1_000_000}, log.DefaultLogger)
	r, _ := mem.CreateExitRule(context.Background(), ExitRule{Book: BookPaper, Symbol: "600000.SH", Kind: ExitLimitBreak, Status: ExitActive, ValidUntil: shAt(15, 0)})
	if err := e.EvalExitRules(context.Background(), "600000.SH", Quote{Close: 10, LimitUp: 11}, shAt(15, 1)); err != nil {
		t.Fatal(err)
	}
	if got, _ := mem.GetExitRule(context.Background(), r.ID); got.Status != ExitExpired {
		t.Fatalf("过期后应标 expired，得到 %s", got.Status)
	}
}

// 触发后按可卖数量下卖单，规则标 triggered 并记下单号；再求值不会重复下单。
func TestEvalExitRulesFire(t *testing.T) {
	mem := &exitMem{MemStore: NewMemStore(), rules: map[int]ExitRule{}}
	mem.pos[BookPaper+"|600000.SH"] = Position{Book: BookPaper, Symbol: "600000.SH", Quantity: 1000, Available: 600, AvgCost: 10, LastPrice: 10}
	e := NewEngine(mem, allow{}, Settings{InitialCash: 1_000_000}, log.DefaultLogger)
	e.now = func() time.Time { return shAt(14, 51) }
	ctx := context.Background()
	r, _ := mem.CreateExitRule(ctx, ExitRule{Book: BookPaper, Symbol: "600000.SH", Kind: ExitTimeExit, AtTime: "14:50", Status: ExitActive, ValidUntil: shAt(15, 0)})
	q := Quote{Time: shAt(14, 50), Open: 10, High: 10.1, Low: 9.9, Close: 10, Volume: 1000, LimitUp: 11, LimitDown: 9}
	if err := e.EvalExitRules(ctx, "600000.SH", q, shAt(14, 51)); err != nil {
		t.Fatal(err)
	}
	got, _ := mem.GetExitRule(ctx, r.ID)
	if got.Status != ExitTriggered || got.ClientOrderID != "exit-1" || got.TriggeredAt == nil {
		t.Fatalf("应触发并记下单号: %+v", got)
	}
	o, ok, _ := mem.LoadOrder(ctx, "exit-1")
	if !ok || o.Side != "sell" || o.Volume != 600 || o.Price != 9.8 {
		t.Fatalf("卖单不对: %+v ok=%v", o, ok)
	}
	if err := e.EvalExitRules(ctx, "600000.SH", q, shAt(14, 52)); err != nil {
		t.Fatal(err)
	}
	if n := len(mem.orders); n != 1 {
		t.Fatalf("已触发的规则不应再下单，委托数 %d", n)
	}
}

func TestEvalExitStopAndTake(t *testing.T) {
	if d := EvalExit(ExitRule{Kind: ExitStopLoss, Price: 9.5}, Quote{Close: 9.6}); d.Fire {
		t.Fatal("没跌破止损价不触发")
	}
	if d := EvalExit(ExitRule{Kind: ExitStopLoss, Price: 9.5}, Quote{Close: 9.5}); !d.Fire {
		t.Fatal("收盘等于止损价应触发")
	}
	if d := EvalExit(ExitRule{Kind: ExitTakeProfit, Price: 11, SellRatio: 0.5}, Quote{Close: 11.02}); !d.Fire {
		t.Fatal("达到止盈价应触发")
	}
}

func TestEvalExitOpenWeak(t *testing.T) {
	r := ExitRule{Kind: ExitOpenWeak, OpenMinPct: 2, CreatedAt: shAt(9, 0)}
	// 昨收 10：涨停 11、跌停 9
	open := func(o float64, h, m int) Quote {
		return Quote{Time: shAt(h, m), Open: o, Close: o, LimitUp: 11, LimitDown: 9}
	}
	if d := EvalExit(r, open(10.1, 9, 30)); !d.Fire {
		t.Fatalf("开盘 +1%% 不到预期 +2%% 应卖: %+v", d)
	}
	if d := EvalExit(r, open(10.3, 9, 30)); d.Fire || !d.Done {
		t.Fatalf("开盘 +3%% 达到预期应结束不卖: %+v", d)
	}
	if d := EvalExit(r, open(10.1, 9, 31)); d.Fire || d.Done {
		t.Fatal("只看 09:30 那根线")
	}
	if d := EvalExit(ExitRule{Kind: ExitOpenWeak, OpenMinPct: 2, CreatedAt: shAt(9, 45)}, open(10.1, 9, 30)); d.Fire || d.Done {
		t.Fatal("规则挂上之前的线不算")
	}
	if d := EvalExit(r, Quote{Time: shAt(9, 30), Open: 10.1, Close: 10.1}); d.Fire || d.Done {
		t.Fatal("涨跌停价未知时推不出昨收，不求值")
	}
}

func TestPartialSell(t *testing.T) {
	cases := []struct {
		sym   string
		avail int
		ratio float64
		want  int
	}{
		{"600000.SH", 1000, 0.5, 500},
		{"600000.SH", 1050, 0.5, 500},
		{"600000.SH", 150, 0.5, 150},
		{"600000.SH", 1000, 1, 1000},
		{"688981.SH", 500, 0.5, 250},
		{"688981.SH", 300, 0.5, 300},
	}
	for _, c := range cases {
		if got := partialSell(c.sym, c.avail, c.ratio); got != c.want {
			t.Fatalf("%s 可卖 %d 卖 %.0f%% 应为 %d，得到 %d", c.sym, c.avail, c.ratio*100, c.want, got)
		}
	}
}

func TestCreateExitRuleStopTakeValidation(t *testing.T) {
	mem := &exitMem{MemStore: NewMemStore(), rules: map[int]ExitRule{}}
	mem.pos[BookPaper+"|600000.SH"] = Position{Book: BookPaper, Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 10, LastPrice: 10}
	e := NewEngine(mem, allow{}, Settings{InitialCash: 1_000_000}, log.DefaultLogger)
	ctx := context.Background()
	now := shAt(10, 0)
	for i, in := range []ExitRuleInput{
		{Account: "SIM", Symbol: "600000.SH", Kind: ExitStopLoss, Price: 10.2},
		{Account: "SIM", Symbol: "600000.SH", Kind: ExitTakeProfit, Price: 9.8},
		{Account: "SIM", Symbol: "600000.SH", Kind: ExitTakeProfit, Price: 11, SellRatio: 0.05},
		{Account: "SIM", Symbol: "600000.SH", Kind: ExitOpenWeak, OpenMinPct: 15},
	} {
		if _, err := e.CreateExitRule(ctx, in, now); !errors.Is(err, ErrInvalid) {
			t.Fatalf("第 %d 个应拒绝，得到 %v", i, err)
		}
	}
	r, err := e.CreateExitRule(ctx, ExitRuleInput{Account: "SIM", Symbol: "600000.SH", Kind: ExitTakeProfit, Price: 11.004, SellRatio: 0.5}, now)
	if err != nil || r.Price != 11 || r.SellRatio != 0.5 {
		t.Fatalf("止盈价按分取整、比例保留: %+v %v", r, err)
	}
}

type tagMem struct {
	*MemStore
	saved map[string][]string
}

func (m *tagMem) TradeTags(context.Context, string, []string) (map[string][]string, error) {
	return m.saved, nil
}

func (m *tagMem) SaveTradeTags(_ context.Context, _, key string, tags []string, _, _ string) error {
	m.saved[key] = tags
	return nil
}

// 业务深度方案 N-02：人工标签只收固定词，去重。
func TestSaveTradeTags(t *testing.T) {
	mem := &tagMem{MemStore: NewMemStore(), saved: map[string][]string{}}
	e := NewEngine(mem, allow{}, Settings{InitialCash: 1_000_000}, log.DefaultLogger)
	ctx := context.Background()
	if err := e.SaveTradeTags(ctx, "SIM", "600000.SH@2026-12-07T01:31:00Z", []string{"追高", " 追高", "扛单"}, "", "me"); err != nil {
		t.Fatal(err)
	}
	if got := mem.saved["600000.SH@2026-12-07T01:31:00Z"]; len(got) != 2 || got[0] != "追高" || got[1] != "扛单" {
		t.Fatalf("应去重: %v", got)
	}
	if err := e.SaveTradeTags(ctx, "SIM", "600000.SH@x", []string{"运气好"}, "", "me"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("不认识的标签应拒绝，得到 %v", err)
	}
	if err := e.SaveTradeTags(ctx, "SIM", "bad-key", nil, "", "me"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("交易标识不对应拒绝，得到 %v", err)
	}
}
