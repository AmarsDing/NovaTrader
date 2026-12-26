package data

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/url"
	"os"
	"testing"
	"time"

	"server/app/backtest/internal/biz"
	"server/ent"
	"server/ent/migrate"
	"server/pkg/factor"
	"server/pkg/tradecal"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// openShadowDB 在独立 schema 里只建用到的表，不依赖 pgvector；没给 NT_TEST_PG_DSN 就跳过。
func openShadowDB(t *testing.T) *ent.Client {
	t.Helper()
	dsn := os.Getenv("NT_TEST_PG_DSN")
	if port := os.Getenv("NT_TEST_PG_PORT"); dsn == "" && port != "" {
		dsn = "postgres://postgres:postgres@127.0.0.1:" + port + "/postgres?sslmode=disable"
	}
	if dsn == "" {
		t.Skip("set NT_TEST_PG_DSN or NT_TEST_PG_PORT")
	}
	root, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("factor_shadow_%d", time.Now().UnixNano())
	if _, err := root.Exec("CREATE SCHEMA " + name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(dsn)
	q := u.Query()
	q.Set("search_path", name)
	u.RawQuery = q.Encode()
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() {
		client.Close()
		_, _ = root.Exec("DROP SCHEMA " + name + " CASCADE")
		root.Close()
	})
	if err := migrate.Create(context.Background(), client.Schema, []*schema.Table{
		migrate.FactorShadowRunTable, migrate.FactorShadowScoreTable, migrate.StockDailyBasicTable, migrate.StockBasicTable}); err != nil {
		t.Fatal(err)
	}
	return client
}

func TestFactorShadowIsWrittenAndSettledOnce(t *testing.T) {
	r := NewRepo(openShadowDB(t))
	ctx := context.Background()
	day := time.Date(2026, 12, 24, 0, 0, 0, 0, tradecal.Shanghai())
	run := biz.FactorShadowRun{Day: day, Variant: biz.ShadowChampion, WeightID: "w", WeightHash: "h", ScoredAt: day.Add(19 * time.Hour), Universe: 2, Scored: 2, Notes: []string{"口径"}}
	rows := []factor.ShadowRow{
		{Symbol: "600001.SH", Score: -1.23456789, Pct: 0, Bucket: 1, Contrib: map[string]float64{"rev20": -1.23456789}},
		{Symbol: "600002.SH", Score: 1, Pct: 1, Bucket: 10, Contrib: map[string]float64{"rev20": 1}},
	}
	if ok, err := r.SaveFactorShadow(ctx, run, rows); err != nil || !ok {
		t.Fatal(ok, err)
	}
	rows[0].Score = 9
	if ok, err := r.SaveFactorShadow(ctx, run, rows); err != nil || ok {
		t.Fatalf("second write must be refused: %v %v", ok, err)
	}
	open, err := r.OpenFactorShadows(ctx)
	if err != nil || len(open) != 1 || !open[0].Day.Equal(day) || open[0].Notes[0] != "口径" {
		t.Fatalf("%+v %v", open, err)
	}
	got, err := r.FactorShadowRows(ctx, open[0].ID)
	if err != nil || len(got) != 2 || math.Abs(got[0].Score+1.234568) > 1e-9 || got[0].Bucket != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	if one, err := r.FactorShadowOf(ctx, open[0].ID, "600009.SH"); err != nil || one != nil {
		t.Fatalf("%+v %v", one, err)
	}
	settle := func(ic float64) {
		s, at, n := open[0], day.AddDate(0, 0, 22), 2
		s.SettledAt, s.Samples, s.Blocked, s.IC = &at, &n, new(int), &ic
		if err := r.SettleFactorShadow(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	settle(0.1)
	settle(0.9)
	runs, err := r.FactorShadowRuns(ctx, biz.ShadowChampion, "w", "h", 5)
	if err != nil || len(runs) != 1 || *runs[0].IC != 0.1 || runs[0].LowRet != nil {
		t.Fatalf("settlement must be final: %+v %v", runs, err)
	}
	if runs, _ = r.FactorShadowRuns(ctx, biz.ShadowChampion, "w", "other", 5); len(runs) != 0 {
		t.Fatal("edited weight table must not inherit the record")
	}
}

func TestCircMvIsPointInTimeAndPrefersTushare(t *testing.T) {
	client := openShadowDB(t)
	r := NewRepo(client)
	ctx := context.Background()
	day := time.Date(2026, 12, 24, 0, 0, 0, 0, tradecal.Shanghai())
	put := func(sym, src string, mv float64, avail time.Time) {
		client.StockDailyBasic.Create().SetTradeDate(day).SetSymbol(sym).SetSource(src).SetCircMv(mv).SetAvailableAt(avail).SetCollectedAt(avail).ExecX(ctx)
	}
	at := day.Add(17 * time.Hour)
	put("600001.SH", "tushare", 1, at)
	put("600001.SH", "eastmoney", 2, at.Add(time.Minute))
	put("600001.SH", "tushare", 3, at.Add(5*time.Hour)) // 打分之后才来的修正
	put("600002.SH", "eastmoney", 4, at)
	mv, alive, err := r.CircMv(ctx, day, at.Add(time.Hour))
	if err != nil || !alive || mv["600001.SH"] != 1 || mv["600002.SH"] != 4 {
		t.Fatalf("%v %v %v", mv, alive, err)
	}
	if mv, alive, _ = r.CircMv(ctx, day.AddDate(0, 0, 1), at.AddDate(0, 0, 1)); len(mv) != 0 || !alive {
		t.Fatal("feed is alive but the day is missing")
	}
	if _, alive, _ = r.CircMv(ctx, day.AddDate(0, 1, 0), at.AddDate(0, 1, 0)); alive {
		t.Fatal("feed stopped long ago")
	}
}
