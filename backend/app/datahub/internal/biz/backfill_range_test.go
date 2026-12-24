package biz

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
)

type batchRepo struct {
	Repo
	active  []string
	bars    int
	readies []Ready
	jobs    []BackfillJob
	created []BackfillJob
	have    map[string][]string
}

func (r *batchRepo) ActiveSymbols(context.Context, time.Time) ([]string, error) { return r.active, nil }
func (r *batchRepo) UpsertBars(_ context.Context, bars []Bar, _ string, rd Ready) (int, error) {
	r.bars += len(bars)
	r.readies = append(r.readies, rd)
	return len(bars), nil
}
func (r *batchRepo) SaveIssues(context.Context, []Issue) error { return nil }
func (r *batchRepo) UpsertFinance(_ context.Context, items []FinanceItem, _ string, _ Ready) (int, error) {
	return len(items), nil
}
func (r *batchRepo) UpdateBackfill(_ context.Context, j BackfillJob) error { return nil }
func (r *batchRepo) CreateBackfill(_ context.Context, j BackfillJob) (BackfillJob, error) {
	r.created = append(r.created, j)
	return j, nil
}
func (r *batchRepo) PendingBackfills(context.Context) ([]BackfillJob, error) { return r.jobs, nil }
func (r *batchRepo) ListBackfills(context.Context, string, []string, time.Time) ([]BackfillJob, error) {
	return r.created, nil
}
func (r *batchRepo) BarSymbols(_ context.Context, d time.Time, _ string) ([]string, error) {
	return r.have[d.Format("2006-01-02")], nil
}
func (r *batchRepo) DomainRows(context.Context, string, time.Time, time.Time) (int, error) {
	return 1, nil
}

type fakeHistory struct {
	batches []int
	ranges  [][2]string
}

func (s *fakeHistory) Name() string                                          { return SourceTushare }
func (s *fakeHistory) DailyBars(context.Context, BarQuery) (BarBatch, error) { return BarBatch{}, nil }
func (s *fakeHistory) MinuteBars(_ context.Context, q BarQuery) (BarBatch, error) {
	s.batches = append(s.batches, len(q.Symbols))
	var b BarBatch
	for _, sym := range q.Symbols {
		b.Bars = append(b.Bars, Bar{Symbol: sym, Time: q.Start.Add(9*time.Hour + 30*time.Minute), Freq: q.Freq, Open: 1, High: 1, Low: 1, Close: 1, Volume: 100, Amount: 100})
	}
	return b, nil
}
func (s *fakeHistory) Finance(context.Context, time.Time) ([]FinanceItem, error) {
	return nil, fmt.Errorf("只给最近 31 天")
}
func (s *fakeHistory) FinanceRange(_ context.Context, from, to time.Time) ([]FinanceItem, error) {
	s.ranges = append(s.ranges, [2]string{from.Format("2006-01-02"), to.Format("2006-01-02")})
	return make([]FinanceItem, 1), nil
}

func historyCollector(t *testing.T, repo Repo, src Source, domains ...string) *Collector {
	t.Helper()
	cfg := Config{Sources: map[string]SourceConfig{src.Name(): {Enabled: true, Official: true, Timeout: time.Second}}, Domains: map[string]DomainConfig{}}
	for _, d := range domains {
		cfg.Domains[d] = DomainConfig{Enabled: true, Sources: []string{src.Name()}}
	}
	p, warn := NewPipeline(cfg, []Source{src}, nil)
	if len(warn) > 0 {
		t.Fatal(warn)
	}
	return NewCollector(p, repo, nil, nil, nil, nil, Options{}, log.DefaultLogger)
}

func TestFullMarketMinuteBarsAreBatched(t *testing.T) {
	repo := &batchRepo{}
	for i := 0; i < 450; i++ {
		repo.active = append(repo.active, fmt.Sprintf("60%04d.SH", i))
	}
	src := &fakeHistory{}
	r, err := historyCollector(t, repo, src, DomainMinuteBar).CollectMinuteBars(context.Background(), tradeDay(), nil, "")
	if err != nil || r.Rows != 900 || repo.bars != 900 {
		t.Fatalf("%+v %v stored=%d", r, err, repo.bars)
	}
	if fmt.Sprint(src.batches) != "[200 200 50 200 200 50]" {
		t.Fatalf("batches %v", src.batches)
	}
	// 每个周期只有最后一批发完成事件，行数累计到全市场。
	events := 0
	for _, rd := range repo.readies {
		if !rd.SkipVintage {
			t.Fatal("bulk minute bars must skip vintages")
		}
		if rd.Domain != "" {
			events++
			if rd.Prior != 400 {
				t.Fatalf("prior %d", rd.Prior)
			}
		}
	}
	if events != 2 {
		t.Fatalf("ready events %d", events)
	}
}

// 补去年一季度的公告，必须真的去取那段时间，而不是取最近一个月后报成功。
func TestFinanceBackfillUsesRequestedRange(t *testing.T) {
	src := &fakeHistory{}
	c := historyCollector(t, &batchRepo{}, src, DomainFinance)
	d := func(s string) time.Time { v, _ := time.ParseInLocation("2006-01-02", s, shanghai()); return v }
	job := BackfillJob{Domain: DomainFinance, Start: d("2025-01-02"), End: d("2025-03-10"), Total: 42}
	done := c.RunBackfill(context.Background(), job)
	if done.Status != JobSuccess || done.Rows != 3 {
		t.Fatalf("%+v", done)
	}
	if fmt.Sprint(src.ranges) != "[[2025-01-02 2025-02-01] [2025-02-02 2025-03-04] [2025-03-05 2025-03-10]]" {
		t.Fatalf("%v", src.ranges)
	}
}

type recentOnly struct{}

func (recentOnly) Name() string { return SourceBaostock }
func (recentOnly) Finance(context.Context, time.Time) ([]FinanceItem, error) {
	return make([]FinanceItem, 5), nil
}

func TestFinanceBackfillRefusesRecentOnlySource(t *testing.T) {
	c := historyCollector(t, &batchRepo{}, recentOnly{}, DomainFinance)
	if done := c.RunBackfill(context.Background(), BackfillJob{Domain: DomainFinance, Start: tradeDay(), End: tradeDay(), Total: 1}); done.Status != JobFailed {
		t.Fatalf("%+v", done)
	}
}

func TestScanGapsRegistersMissingDaysOnce(t *testing.T) {
	all := []string{"600001.SH", "600002.SH"}
	repo := &batchRepo{active: all, have: map[string][]string{}}
	c := historyCollector(t, repo, &fakeHistory{}, DomainDailyBar)
	now := time.Date(2026, 12, 24, 18, 30, 0, 0, shanghai())
	c.now = func() time.Time { return now }
	day := dateOf(now)
	for i := 0; i < gapScanDays; i++ {
		repo.have[day.Format("2006-01-02")] = all
		day, _ = c.cal.PrevOpen(day)
	}
	delete(repo.have, "2026-12-22")
	repo.have["2026-12-18"] = all[:1]
	r, err := c.ScanGaps(context.Background())
	if err != nil || r.Rows != 2 || len(repo.created) != 2 {
		t.Fatalf("%+v %v %+v", r, err, repo.created)
	}
	for _, j := range repo.created {
		if k := j.Start.Format("2006-01-02"); k != "2026-12-22" && k != "2026-12-18" {
			t.Fatalf("unexpected %s", k)
		}
	}
	if r, _ = c.ScanGaps(context.Background()); r.Rows != 0 {
		t.Fatalf("same gap registered again: %+v", r)
	}
}

type nameSrc struct{ asked [][2]string }

func (s *nameSrc) Name() string                                   { return SourceTushare }
func (s *nameSrc) Securities(context.Context) ([]Security, error) { return nil, nil }
func (s *nameSrc) NameChanges(_ context.Context, from, to time.Time) ([]NameChange, error) {
	s.asked = append(s.asked, [2]string{from.Format("2006-01-02"), to.Format("2006-01-02")})
	return nil, nil
}

type nameRepo struct {
	intelCursorRepo
}

func (r *nameRepo) UpsertNameChanges(context.Context, []NameChange, string) (int, error) {
	return 0, nil
}

// 首次运行每次推进五年直到追上今天，之后只取最后一天以来的增量。
func TestNameHistoryCatchesUp(t *testing.T) {
	src, repo := &nameSrc{}, &nameRepo{intelCursorRepo{cursors: map[string]string{}}}
	c := historyCollector(t, repo, src, DomainSecurity)
	for i := 0; i < 6; i++ {
		if err := c.collectNameChanges(context.Background(), tradeDay()); err != nil {
			t.Fatal(err)
		}
	}
	if repo.cursors[nameCursor] != "2026-12-23" || src.asked[0][0] != "2005-01-01" {
		t.Fatalf("cursor %v, first %v", repo.cursors, src.asked[0])
	}
	if last := src.asked[len(src.asked)-1]; last != [2]string{"2026-12-23", "2026-12-23"} {
		t.Fatalf("incremental fetch %v", last)
	}
}
