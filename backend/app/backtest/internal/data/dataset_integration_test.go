package data

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"server/app/backtest/internal/biz"
	"server/conf"
	"server/ent"
	"server/ent/backtestreport"
	"server/ent/backtesttask"
	"server/ent/backtesttrade"
	"server/ent/datasetmanifest"
	"server/ent/datasetrecord"
	"server/ent/marketdata"
	"server/pkg/backtest"
	"server/pkg/dbinit"
	"server/pkg/entclient"
	"server/pkg/tradecal"
)

func datasetClient(t *testing.T) *ent.Client {
	t.Helper()
	value := os.Getenv("NT_TEST_PG_PORT")
	if value == "" {
		t.Skip("set NT_TEST_PG_PORT for isolated PostgreSQL dataset integration")
	}
	port, e := strconv.Atoi(value)
	if e != nil || port < 1 || port > 65535 {
		t.Fatal("invalid NT_TEST_PG_PORT")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, e := entclient.Open(ctx, entclient.Config{DB: dbinit.Config{Host: "127.0.0.1", Port: int32(port), User: "postgres", Password: "postgres", Database: "novatrader_dataset_replay_test", SSLMode: "disable", Timeout: 3 * time.Second}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c.Client
}

func TestPostgresFreezeQueueReplayImmutable(t *testing.T) {
	client := datasetClient(t)
	ctx := context.Background()
	fixture, days := pitFixture(t)
	hashes := []string{}
	for _, r := range fixture.Records {
		e := client.DatasetRecord.Create().SetDomain(r.Domain).SetBusinessKey(r.BusinessKey).SetSource(r.Source).SetEventTime(r.EventTime).SetNillableAvailableAt(r.AvailableAt).SetAvailability(r.Availability).SetAvailabilityEvidence(r.Evidence).SetObservedAt(r.ObservedAt).SetRawHash(r.RawHash).SetRevisionHash(r.RevisionHash).SetPayload(r.Payload).OnConflictColumns(datasetrecord.FieldRevisionHash).DoNothing().Exec(ctx)
		if e != nil {
			t.Fatal(e)
		}
		hashes = append(hashes, r.RevisionHash)
	}
	var ids []int
	var manifests []string
	t.Cleanup(func() {
		_, _ = client.BacktestTrade.Delete().Where(backtesttrade.TaskIDIn(ids...)).Exec(ctx)
		_, _ = client.BacktestReport.Delete().Where(backtestreport.TaskIDIn(ids...)).Exec(ctx)
		_, _ = client.BacktestTask.Delete().Where(backtesttask.IDIn(ids...)).Exec(ctx)
		_, _ = client.DatasetManifest.Delete().Where(datasetmanifest.ManifestIDIn(manifests...)).Exec(ctx)
		_, _ = client.DatasetRecord.Delete().Where(datasetrecord.RevisionHashIn(hashes...)).Exec(ctx)
	})
	src := NewSource(client)
	repo := NewRepo(client)
	settings := biz.NewSettings(&conf.Backtest{})
	settings.MonteCarloRuns = 10
	uc := biz.NewUsecase(repo, src, nil, settings, nil, log.NewStdLogger(io.Discard))
	cfg := backtest.DefaultConfig()
	cfg.Strategy = "breakout_ref"
	cfg.Freq = "1d"
	cfg.Start = days[30].Format("2006-01-02")
	cfg.End = days[59].Format("2006-01-02")
	cfg.HistoryBars = 30
	cfg.DataMode = backtest.DataModeStrict
	cfg.LookaheadCheck = true
	raw, _ := json.Marshal(cfg)
	task, e := uc.CreateTask(ctx, biz.CreateRequest{Config: raw, CreatedBy: "PIT integration fixture"})
	if e != nil {
		t.Fatal(e)
	}
	ids = append(ids, task.ID)
	manifests = append(manifests, task.Spec.ManifestID)
	if task.Spec.ManifestID == "" || task.Spec.ManifestHash == "" {
		t.Fatal("queued task missing fixed manifest")
	}
	m, e := src.GetDataset(ctx, task.Spec.ManifestID)
	if e != nil {
		t.Fatal(e)
	}
	if m.Hash != task.Spec.ManifestHash {
		t.Fatal("JSONB/time round trip changed manifest identity")
	}
	if _, e = uc.RunNext(ctx); e != nil {
		t.Fatal(e)
	}
	done, e := uc.GetTask(ctx, task.ID)
	if e != nil || done.Status != biz.StatusSucceeded {
		t.Fatalf("first run: task=%+v err=%v", done, e)
	}
	// Simulate mutable source drift after the original task has been queued and executed.
	_, e = client.MarketData.Create().SetSymbol("600001.SH").SetBarTime(days[40]).SetFreq("1d").SetOpen(999).SetHigh(1000).SetLow(998).SetClose(999).SetVolume(100).SetAmount(99900).SetSource("pit-drift").Save(ctx)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		_, _ = client.MarketData.Delete().Where(marketdata.SourceEQ("pit-drift")).Exec(ctx)
	})
	newTask, e := uc.RerunTask(ctx, task.ID, "PIT integration fixture")
	if e != nil {
		t.Fatal(e)
	}
	ids = append(ids, newTask.ID)
	if newTask.Spec.ManifestID != task.Spec.ManifestID || newTask.Spec.ManifestHash != task.Spec.ManifestHash {
		t.Fatal("rerun silently refroze mutable data")
	}
	if _, e = uc.RunNext(ctx); e != nil {
		t.Fatal(e)
	}
	done2, e := uc.GetTask(ctx, newTask.ID)
	if e != nil || done2.Status != biz.StatusSucceeded {
		t.Fatalf("rerun: task=%+v err=%v", done2, e)
	}
	if done.DataHash != done2.DataHash || done.Summary.FillsHash != done2.Summary.FillsHash {
		t.Fatal("mutable table affected frozen replay")
	}
	report, e := uc.Report(ctx, newTask.ID)
	if e != nil {
		t.Fatal(e)
	}
	var rep backtest.Report
	if e = json.Unmarshal(report, &rep); e != nil {
		t.Fatal(e)
	}
	if rep.DatasetManifestHash != m.Hash || rep.Reproduce == nil || rep.Reproduce.Verdict != "复现一致" {
		t.Fatalf("report lost reproduction provenance: %+v", rep.Reproduce)
	}
}

// 生产库的行情来自历史回填，没有发布时间证据。默认口径下从建任务到出报告必须跑通，任务建好后再改行情不影响结果。
func TestPostgresPanelFreezeRunsLegacyBars(t *testing.T) { panelFreezeCase(t, datasetClient(t)) }

func panelFreezeCase(t *testing.T, client *ent.Client) {
	ctx := context.Background()
	fixture, days := pitFixture(t)
	mem, e := sourceFromManifest(fixture)
	if e != nil {
		t.Fatal(e)
	}
	const symbol = "600001.SH"
	var ids []int
	var manifests []string
	t.Cleanup(func() {
		_, _ = client.MarketData.Delete().Where(marketdata.SymbolEQ(symbol)).Exec(ctx)
		_, _ = client.BacktestTrade.Delete().Where(backtesttrade.TaskIDIn(ids...)).Exec(ctx)
		_, _ = client.BacktestReport.Delete().Where(backtestreport.TaskIDIn(ids...)).Exec(ctx)
		_, _ = client.BacktestTask.Delete().Where(backtesttask.IDIn(ids...)).Exec(ctx)
		_, _ = client.DatasetManifest.Delete().Where(datasetmanifest.ManifestIDIn(manifests...)).Exec(ctx)
	})
	for _, b := range mem.Daily[symbol] {
		if e = client.MarketData.Create().SetSymbol(symbol).SetBarTime(b.Day).SetFreq("1d").SetOpen(b.Open).SetHigh(b.High).SetLow(b.Low).SetClose(b.Close).
			SetVolume(b.Volume).SetAmount(b.Amount).SetAdjFactor(1).SetSource("legacy").Exec(ctx); e != nil {
			t.Fatal(e)
		}
	}
	settings := biz.NewSettings(&conf.Backtest{})
	settings.MonteCarloRuns = 10
	uc := biz.NewUsecase(NewRepo(client), NewSource(client), nil, settings, nil, log.NewStdLogger(io.Discard))
	cfg := backtest.DefaultConfig()
	cfg.Strategy, cfg.Freq, cfg.HistoryBars, cfg.LookaheadCheck = "breakout_ref", "1d", 30, true
	cfg.Start, cfg.End = days[30].Format("2006-01-02"), days[59].Format("2006-01-02")
	raw, _ := json.Marshal(cfg)
	task, e := uc.CreateTask(ctx, biz.CreateRequest{Config: raw, CreatedBy: "panel fixture"})
	if e != nil {
		t.Fatal(e)
	}
	ids, manifests = append(ids, task.ID), append(manifests, task.Spec.ManifestID)
	if _, e = client.MarketData.Update().Where(marketdata.SymbolEQ(symbol)).SetClose(1).SetLow(1).Save(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e = uc.RunNext(ctx); e != nil {
		t.Fatal(e)
	}
	done, e := uc.GetTask(ctx, task.ID)
	if e != nil || done.Status != biz.StatusSucceeded {
		t.Fatalf("task=%+v err=%v", done, e)
	}
	rerun, e := uc.RerunTask(ctx, task.ID, "panel fixture")
	if e != nil {
		t.Fatal(e)
	}
	ids = append(ids, rerun.ID)
	if _, e = uc.RunNext(ctx); e != nil {
		t.Fatal(e)
	}
	body, e := uc.Report(ctx, rerun.ID)
	if e != nil {
		t.Fatal(e)
	}
	var rep backtest.Report
	if e = json.Unmarshal(body, &rep); e != nil {
		t.Fatal(e)
	}
	if rep.Reproduce == nil || rep.Reproduce.Verdict != "复现一致" || rep.Lookahead == nil || !rep.Lookahead.Pass {
		t.Fatalf("reproduce=%+v lookahead=%+v", rep.Reproduce, rep.Lookahead)
	}
	if done.Summary.FillsHash != rep.FillsHash || rep.Metrics.Days == 0 || rep.DatasetManifestID != task.Spec.ManifestID {
		t.Fatalf("report = %+v", rep.Metrics)
	}
	src, _, e := NewSource(client).OpenDataset(ctx, task.Spec.ManifestID)
	if e != nil {
		t.Fatal(e)
	}
	bars, e := src.DailyBars(ctx, days[0], days[59])
	if e != nil || len(bars[symbol]) == 0 || bars[symbol][0].Close != mem.Daily[symbol][0].Close {
		t.Fatalf("冻结后的行情被改动: %+v err=%v", bars[symbol][:1], e)
	}
}

// 全市场分钟线一天约 130 万行。日线严格回放补历史记录时只能动日线，否则窗口里有一天分钟线就超出上限。
func TestPostgresBackfillOnlyTouchesReplayFrequency(t *testing.T) {
	client := datasetClient(t)
	ctx := context.Background()
	const sym = "688991.SH"
	day := time.Date(2025, 3, 4, 0, 0, 0, 0, tradecal.Shanghai())
	purge := func() {
		client.MarketData.Delete().Where(marketdata.SymbolEQ(sym)).ExecX(ctx)
		client.DatasetRecord.Delete().Where(datasetrecord.BusinessKeyHasPrefix(sym + "/")).ExecX(ctx)
	}
	purge()
	t.Cleanup(purge)
	put := func(freq string, at time.Time) {
		client.MarketData.Create().SetSymbol(sym).SetFreq(freq).SetBarTime(at).
			SetOpen(10).SetHigh(11).SetLow(9).SetClose(10).SetVolume(100).SetAmount(1000).ExecX(ctx)
	}
	put("1d", day)
	put("1m", day.Add(9*time.Hour+31*time.Minute))
	put("5m", day.Add(9*time.Hour+35*time.Minute))
	src := NewSource(client)
	count := func(freq string) int {
		return client.DatasetRecord.Query().Where(datasetrecord.BusinessKeyHasPrefix(sym+"/"), datasetrecord.BusinessKeyContains("/"+freq+"/")).CountX(ctx)
	}
	// 连跑两次：第二次必须认出已经补过的行，不生成重复记录。
	for i := 0; i < 2; i++ {
		if err := src.backfillLegacyBars(ctx, day, day, "1d"); err != nil {
			t.Fatal(err)
		}
	}
	if d, m := count("1d"), count("1m"); d != 1 || m != 0 {
		t.Fatalf("日线回放: 1d=%d 1m=%d", d, m)
	}
	if err := src.backfillLegacyBars(ctx, day, day, "1m"); err != nil {
		t.Fatal(err)
	}
	if d, m, five := count("1d"), count("1m"), count("5m"); d != 1 || m != 1 || five != 0 {
		t.Fatalf("分钟回放: 1d=%d 1m=%d 5m=%d", d, m, five)
	}
	if n := client.DatasetRecord.Query().Where(datasetrecord.BusinessKeyHasPrefix(sym+"/"), barKeyOf("1d")).CountX(ctx); n != 1 {
		t.Fatalf("日线冻结读到 %d 条", n)
	}
}
