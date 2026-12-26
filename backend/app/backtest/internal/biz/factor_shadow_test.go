package biz

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"testing"
	"time"

	"server/pkg/backtest"
	"server/pkg/factor"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

type shadowMemRepo struct {
	Repo
	runs  []FactorShadowRun
	rows  map[int][]factor.ShadowRow
	mv    map[string]float64
	alive bool
}

func (r *shadowMemRepo) SaveFactorShadow(_ context.Context, run FactorShadowRun, rows []factor.ShadowRow) (bool, error) {
	for _, o := range r.runs {
		if o.Day.Equal(run.Day) && o.Variant == run.Variant && o.WeightID == run.WeightID {
			return false, nil
		}
	}
	run.ID = len(r.runs) + 1
	r.runs = append(r.runs, run)
	if r.rows == nil {
		r.rows = map[int][]factor.ShadowRow{}
	}
	r.rows[run.ID] = rows
	return true, nil
}
func (r *shadowMemRepo) HasFactorShadow(_ context.Context, day time.Time, v, w string) (bool, error) {
	for _, o := range r.runs {
		if o.Day.Equal(day) && o.Variant == v && o.WeightID == w {
			return true, nil
		}
	}
	return false, nil
}
func (r *shadowMemRepo) OpenFactorShadows(context.Context) ([]FactorShadowRun, error) {
	var out []FactorShadowRun
	for _, o := range r.runs {
		if o.SettledAt == nil {
			out = append(out, o)
		}
	}
	return out, nil
}
func (r *shadowMemRepo) FactorShadowRows(_ context.Context, id int) ([]factor.ShadowRow, error) {
	return r.rows[id], nil
}
func (r *shadowMemRepo) SettleFactorShadow(_ context.Context, run FactorShadowRun) error {
	r.runs[run.ID-1] = run
	return nil
}
func (r *shadowMemRepo) FactorShadowRuns(_ context.Context, v, w, h string, limit int) ([]FactorShadowRun, error) {
	var out []FactorShadowRun
	for _, o := range r.runs {
		if o.Variant == v && o.WeightID == w && o.WeightHash == h {
			out = append(out, o)
		}
	}
	return out[max(0, len(out)-limit):], nil
}
func (r *shadowMemRepo) FactorShadowOf(_ context.Context, id int, sym string) (*factor.ShadowRow, error) {
	for _, o := range r.rows[id] {
		if o.Symbol == sym {
			return &o, nil
		}
	}
	return nil, nil
}
func (r *shadowMemRepo) CircMv(context.Context, time.Time, time.Time) (map[string]float64, bool, error) {
	return r.mv, r.alive, nil
}
func (r *shadowMemRepo) Industries(context.Context) (map[string]string, error) {
	out := map[string]string{}
	for s := range r.mv {
		out[s] = "行业" + s[5:6]
	}
	return out, nil
}

// shadowMarket 造 80 只沪市主板股票，用真实交易日历。
func shadowMarket(t *testing.T, last string, n int) *backtest.Memory {
	t.Helper()
	d := shadowDate(last)
	var days []time.Time
	for len(days) < n {
		days = append([]time.Time{backtest.Day(d)}, days...)
		p, err := tradecal.Default.PrevOpen(d)
		if err != nil {
			t.Fatal(err)
		}
		d = p
	}
	rng := rand.New(rand.NewSource(3))
	m := &backtest.Memory{Days: days, Daily: map[string][]backtest.DayBar{}}
	for i := 0; i < 80; i++ {
		s, c := fmt.Sprintf("6000%02d.SH", i), 10.0
		for _, day := range days {
			o := c * (1 + 0.01*(rng.Float64()-0.5))
			x := o * (1 + 0.05*(rng.Float64()-0.5))
			m.Daily[s] = append(m.Daily[s], backtest.DayBar{Day: day, Open: o, Close: x, High: max(o, x) * 1.001, Low: min(o, x) * 0.999,
				Volume: 1e7, Amount: 1e8 * (0.6 + rng.Float64()), Adj: 1, PreClose: c})
			c = x
		}
	}
	return m
}

func shadowDate(s string) time.Time {
	d, err := time.ParseInLocation("2006-01-02", s, tradecal.Shanghai())
	if err != nil {
		panic(err)
	}
	return d
}

func shadowUC(m *backtest.Memory, r *shadowMemRepo, now time.Time) *Usecase {
	uc := NewUsecase(r, m, nil, Settings{}, nil, log.NewStdLogger(io.Discard))
	uc.now = func() time.Time { return now }
	return uc
}

func TestFactorShadowScoresOnceThenSettles(t *testing.T) {
	ctx := context.Background()
	m := shadowMarket(t, "2026-12-24", 300)
	repo := &shadowMemRepo{}
	day := m.Days[len(m.Days)-20]
	uc := shadowUC(m, repo, day.Add(18*time.Hour+40*time.Minute))
	// 库里已有之后的行情时，打分也只看到当天为止。
	if scored, settled, err := uc.RunFactorShadow(ctx); err != nil || scored != 1 || settled != 0 {
		t.Fatalf("%d %d %v", scored, settled, err)
	}
	if !repo.runs[0].Day.Equal(day) || repo.runs[0].Variant != ShadowChampion || repo.runs[0].Scored != 80 {
		t.Fatalf("%+v", repo.runs[0])
	}
	frozen := fmt.Sprint(repo.rows[1])
	m.Daily["600000.SH"][len(m.Days)-20].Close *= 1.05 // 事后修正行情
	if scored, _, err := uc.RunFactorShadow(ctx); err != nil || scored != 0 || fmt.Sprint(repo.rows[1]) != frozen {
		t.Fatalf("frozen score changed: %d %v", scored, err)
	}
	// 第 14 个交易日还可能有顺延未卖出的，不结算；第 15 个交易日收盘后结算。
	uc.now = func() time.Time { return m.Days[len(m.Days)-6].Add(16 * time.Hour) }
	if n, err := uc.settleFactorShadow(ctx, repo); err != nil || n != 0 {
		t.Fatalf("settled early: %d %v", n, err)
	}
	uc.now = func() time.Time { return m.Days[len(m.Days)-5].Add(16 * time.Hour) }
	if n, err := uc.settleFactorShadow(ctx, repo); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if r := repo.runs[0]; r.SettledAt == nil || r.IC == nil || *r.Samples+*r.Blocked != 80 || r.LowRet == nil {
		t.Fatalf("%+v", r)
	}
	v, err := uc.FactorShadow(ctx)
	if err != nil || len(v.Variants) != 2 {
		t.Fatalf("%+v %v", v, err)
	}
	if c := v.Variants[0]; c.Status != ShadowCollecting || c.SettledDays != 1 || !strings.Contains(c.Conclusion, "不能下结论") || c.ICT != nil {
		t.Fatalf("%+v", c)
	}
	if !strings.Contains(v.Verdict, "不显著") || !strings.Contains(v.Headline, "没有显著跑赢等权市场") {
		t.Fatalf("verdict must quote the evaluation: %s", v.Verdict)
	}
}

func TestFactorShadowRefusesLateOrIncomplete(t *testing.T) {
	ctx := context.Background()
	m := shadowMarket(t, "2026-12-24", 280)
	repo := &shadowMemRepo{}
	// 2026-12-25 是周五，09:20 已过集合竞价开始，不能补记前一天的。
	uc := shadowUC(m, repo, shadowDate("2026-12-25").Add(9*time.Hour+20*time.Minute))
	if n, _, err := uc.RunFactorShadow(ctx); err != nil || n != 0 || len(repo.runs) != 0 {
		t.Fatalf("late scoring: %d %v", n, err)
	}
	// 当天只采到一部分。
	for i := 0; i < 20; i++ {
		s := fmt.Sprintf("6000%02d.SH", i)
		m.Daily[s] = m.Daily[s][:279]
	}
	uc = shadowUC(m, repo, shadowDate("2026-12-24").Add(18*time.Hour+40*time.Minute))
	if _, _, err := uc.RunFactorShadow(ctx); !errors.Is(err, ErrShadowNotReady) || len(repo.runs) != 0 {
		t.Fatalf("partial day must wait: %v", err)
	}
}

func TestFactorShadowChallengerNeedsSizeAndIndustry(t *testing.T) {
	ctx := context.Background()
	m := shadowMarket(t, "2026-12-24", 280)
	now := shadowDate("2026-12-24").Add(18*time.Hour + 40*time.Minute)
	repo := &shadowMemRepo{alive: true, mv: map[string]float64{"600001.SH": 1e10}}
	uc := shadowUC(m, repo, now)
	// 市值还没到齐：原方案照常落库，中性化版本等重试。
	if n, _, err := uc.RunFactorShadow(ctx); n != 1 || !errors.Is(err, ErrShadowNotReady) {
		t.Fatalf("%d %v", n, err)
	}
	for i := 0; i < 80; i++ {
		repo.mv[fmt.Sprintf("6000%02d.SH", i)] = 1e9 * float64(1+i)
	}
	if n, _, err := uc.RunFactorShadow(ctx); n != 1 || err != nil || repo.runs[1].Variant != ShadowChallenger {
		t.Fatalf("%d %v", n, err)
	}
	if fmt.Sprint(repo.rows[1]) == fmt.Sprint(repo.rows[2]) {
		t.Fatal("neutralised scores must differ")
	}
	// 从没采过市值的部署不该天天报错。
	repo = &shadowMemRepo{}
	if n, _, err := shadowUC(m, repo, now).RunFactorShadow(ctx); n != 1 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
}

func TestStockFactorShadowText(t *testing.T) {
	ctx := context.Background()
	m := shadowMarket(t, "2026-12-24", 280)
	repo := &shadowMemRepo{}
	uc := shadowUC(m, repo, shadowDate("2026-12-24").Add(19*time.Hour))
	if v, err := uc.StockFactorShadow(ctx, "600001.SH"); err != nil || v.Status != "none" {
		t.Fatalf("%+v %v", v, err)
	}
	if _, _, err := uc.RunFactorShadow(ctx); err != nil {
		t.Fatal(err)
	}
	low := ""
	for _, r := range repo.rows[1] {
		if r.Bucket == 1 {
			low = r.Symbol
		}
	}
	v, err := uc.StockFactorShadow(ctx, low)
	if err != nil || !v.Lowest || !strings.Contains(v.Text, "历史上偏弱，仅供参考") || len(v.Contrib) != 8 {
		t.Fatalf("%+v %v", v, err)
	}
	if v, err = uc.StockFactorShadow(ctx, "830799.BJ"); err != nil || v.Status != "unscored" || v.Score != nil {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err = uc.StockFactorShadow(ctx, "000001.SH"); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("index must be refused: %v", err)
	}
	uc.now = func() time.Time { return shadowDate("2027-01-20") }
	if v, _ = uc.StockFactorShadow(ctx, low); v.Status != "none" {
		t.Fatalf("stale score shown: %+v", v)
	}
}

func TestShadowPanelPreCloseAndHalts(t *testing.T) {
	d := []time.Time{shadowDate("2026-12-22"), shadowDate("2026-12-23"), shadowDate("2026-12-24")}
	bar := func(i int, c, pre, adj float64, vol int64) backtest.DayBar {
		return backtest.DayBar{Day: d[i], Open: c, High: c, Low: c, Close: c, Volume: vol, Amount: float64(vol) * c, Adj: adj, PreClose: pre}
	}
	p, _ := buildShadowPanel(d, map[string][]backtest.DayBar{
		"600001.SH": {bar(0, 20, 0, 1.5, 100), bar(1, 10, 0, 3, 100), bar(2, 10, 10, 3, 0)},
		"600002.SH": {bar(0, 20, 0, 1, 100), bar(1, 10, 0, 1, 100)},
		"830799.BJ": {bar(0, 20, 0, 1, 100)},
		"000001.SH": {bar(0, 3900, 0, 1, 100)},
	}, nil)
	if len(p.Symbols) != 2 {
		t.Fatalf("%v", p.Symbols)
	}
	if p.PreClose[0][1] != 10 || p.UpLimit[0][1] != 11 {
		t.Fatalf("ex-right pre close %v up %v", p.PreClose[0][1], p.UpLimit[0][1])
	}
	if p.Close[0][2] == p.Close[0][2] {
		t.Fatal("flat zero-volume bar is a halt, not a trade")
	}
	if p.PreClose[1][1] == p.PreClose[1][1] {
		t.Fatal("default factor 1 cannot tell whether there was an ex-right day")
	}
}
