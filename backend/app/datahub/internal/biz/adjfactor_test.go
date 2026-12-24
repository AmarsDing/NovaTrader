package biz

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
)

func fp(v float64) *float64 { return &v }

func tradeDay() time.Time { return time.Date(2026, 12, 23, 0, 0, 0, 0, shanghai()) }

func factorsOf(items []AdjFactor) map[string]float64 {
	out := map[string]float64{}
	for _, it := range items {
		out[it.Symbol] = it.Factor
	}
	return out
}

// 10 送 10：前收从 20 调成 10，因子应接着昨天的 3 变成 6，而不是停在默认值 1（后复权价会跌掉 83%）。
func TestResolveAdjFactorsKeepsChain(t *testing.T) {
	prev := map[string]AdjBase{
		"600001.SH": {Factor: 3, Close: 20}, "600002.SH": {Factor: 3, Close: 20}, "600003.SH": {Factor: 2, Close: 8},
		"600005.SH": {Factor: 4, Close: 8}, "000300.SH": {Factor: 1, Close: 4000},
	}
	today := map[string]Bar{
		"600001.SH": {Symbol: "600001.SH", Close: 10.1, PreClose: fp(10)},
		"600002.SH": {Symbol: "600002.SH", Close: 10.1, PreClose: fp(10)},
		"600003.SH": {Symbol: "600003.SH", Close: 8.1},
		"600004.SH": {Symbol: "600004.SH", Close: 30, PreClose: fp(25)}, // 新股，没有历史
		"600005.SH": {Symbol: "600005.SH", Close: 8.2, PreClose: fp(8)},
		"000300.SH": {Symbol: "000300.SH", Close: 4100, PreClose: fp(4000)},
	}
	items := []AdjFactor{
		{Symbol: "600001.SH", Date: tradeDay(), Ratio: fp(2)}, // 通达信只给当日比例
		{Symbol: "600005.SH", Date: tradeDay(), Factor: 1.2},  // 累计源起点不同，前收说明今天没有除权
		{Symbol: "600004.SH", Date: tradeDay(), Ratio: fp(1)}, // 没有可接续的因子
	}
	out, issues, unresolved := resolveAdjFactors(tradeDay(), items, prev, today)
	got := factorsOf(out)
	want := map[string]float64{"600001.SH": 6, "600002.SH": 6, "600003.SH": 2, "600005.SH": 1.2}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for s, f := range want {
		if math.Abs(got[s]-f) > 1e-9 {
			t.Errorf("%s = %v, want %v", s, got[s], f)
		}
	}
	if len(unresolved) != 1 || unresolved[0] != "600003.SH" {
		t.Errorf("unresolved %v", unresolved)
	}
	flagged := false
	for _, is := range issues {
		flagged = flagged || (is.Symbol == "600005.SH" && is.Check == CheckReconcile)
	}
	if !flagged {
		t.Errorf("factor jump 4 → 1.2 without ex-right must be reported: %+v", issues)
	}
}

type adjRepo struct {
	Repo
	today map[string]Bar
	prev  map[string]AdjBase
	saved []AdjFactor
	rd    Ready
}

func (r *adjRepo) ActiveSymbols(context.Context, time.Time) ([]string, error) {
	return []string{"600001.SH"}, nil
}
func (r *adjRepo) DailyBars(context.Context, time.Time, []string) (map[string]Bar, map[string]string, error) {
	return r.today, nil, nil
}
func (r *adjRepo) PrevAdjBases(context.Context, time.Time, []string) (map[string]AdjBase, error) {
	return r.prev, nil
}
func (r *adjRepo) UpdateAdjFactors(_ context.Context, items []AdjFactor, rd Ready) (int, error) {
	r.saved, r.rd = items, rd
	return len(items), nil
}
func (r *adjRepo) SaveIssues(context.Context, []Issue) error { return nil }

type slowAdj struct {
	budget time.Duration
	err    error
}

func (s *slowAdj) Name() string { return SourceTdxTCP }
func (s *slowAdj) AdjFactors(ctx context.Context, d time.Time, _ []string) ([]AdjFactor, error) {
	dl, _ := ctx.Deadline()
	s.budget = time.Until(dl)
	return []AdjFactor{{Symbol: "600001.SH", Date: d, Ratio: fp(1)}}, s.err
}

func adjCollector(t *testing.T, src *slowAdj, repo Repo) *Collector {
	t.Helper()
	p, warn := NewPipeline(Config{AllowUnofficial: true,
		Sources: map[string]SourceConfig{SourceTdxTCP: {Enabled: true, Timeout: 8 * time.Second}},
		Domains: map[string]DomainConfig{DomainAdjFactor: {Enabled: true, Sources: []string{SourceTdxTCP}}}}, []Source{src}, nil)
	if len(warn) > 0 {
		t.Fatal(warn)
	}
	return NewCollector(p, repo, nil, nil, nil, nil, Options{}, log.DefaultLogger)
}

// 逐股取因子要几分钟，不能被源配置里 8 秒的单请求超时截断。
func TestAdjFactorGetsBatchBudget(t *testing.T) {
	repo := &adjRepo{today: map[string]Bar{"600001.SH": {Symbol: "600001.SH", PreClose: fp(10)}}, prev: map[string]AdjBase{"600001.SH": {Factor: 3, Close: 10}}}
	src := &slowAdj{}
	if _, err := adjCollector(t, src, repo).CollectAdjFactors(context.Background(), tradeDay(), nil, ""); err != nil {
		t.Fatal(err)
	}
	if src.budget < 10*time.Minute {
		t.Fatalf("budget %v", src.budget)
	}
	if len(repo.saved) != 1 || repo.saved[0].Factor != 3 {
		t.Fatalf("%+v", repo.saved)
	}
}

func TestAdjFactorFallsBackToPreCloseWhenSourcesFail(t *testing.T) {
	repo := &adjRepo{today: map[string]Bar{"600001.SH": {Symbol: "600001.SH", PreClose: fp(5)}}, prev: map[string]AdjBase{"600001.SH": {Factor: 3, Close: 10}}}
	r, err := adjCollector(t, &slowAdj{err: errors.New("down")}, repo).CollectAdjFactors(context.Background(), tradeDay(), nil, "")
	if err != nil || r.Source != sourcePreClose || len(repo.saved) != 1 || repo.saved[0].Factor != 6 {
		t.Fatalf("%+v %v %+v", r, err, repo.saved)
	}
	// 连前收都没有时照样接续，但任务要报错等重试。
	repo.today = map[string]Bar{"600001.SH": {Symbol: "600001.SH"}}
	if _, err := adjCollector(t, &slowAdj{err: errors.New("down")}, repo).CollectAdjFactors(context.Background(), tradeDay(), nil, ""); err == nil {
		t.Fatal("expected the source error")
	}
}

func TestCheckUnits(t *testing.T) {
	bar := func(sym string, vol int64, amount float64) Bar {
		return Bar{Symbol: sym, Close: 10, Volume: vol, Amount: amount}
	}
	for name, c := range map[string]struct {
		bars []Bar
		bad  bool
	}{
		"股和元":      {[]Bar{bar("600001.SH", 1000, 10000)}, false},
		"手又乘了 100": {[]Bar{bar("600001.SH", 100000, 10000)}, true},
		"成交额是千元":   {[]Bar{bar("600001.SH", 1000, 10)}, true},
		"单只异常不毙整批": {[]Bar{bar("600001.SH", 1000, 10000), bar("600002.SH", 1000, 10000), bar("600003.SH", 100000, 10000)}, false},
		"指数和停牌不参与": {[]Bar{bar("000300.SH", 1000, 1), bar("600001.SH", 0, 0)}, false},
	} {
		if err := CheckUnits(c.bars); (err != nil) != c.bad {
			t.Errorf("%s: %v", name, err)
		}
	}
}
