package data

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"server/ent"
	"server/ent/margindetail"
	"server/ent/migrate"
	"server/pkg/dbinit"
	"server/pkg/tradecal"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	entschema "entgo.io/ent/dialect/sql/schema"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// brainTestDB 是本包专用的测试库。用例会按代码、日期删行，不能连业务库 novatrader。
const brainTestDB = "novatrader_braintest"

// openTestDB 在独立 schema 里只建本包读口用到的表，不碰业务数据，也不依赖 pgvector。
// 连不上库就跳过；地址可用 NT_TEST_PG_DSN 覆盖（默认与 CI 一致）。
func openTestDB(t *testing.T) *ent.Client {
	t.Helper()
	dsn := os.Getenv("NT_TEST_PG_DSN")
	if dsn == "" {
		dsn = "postgres://postgres:postgres@127.0.0.1:5432/" + brainTestDB + "?sslmode=disable"
		// 先建库：否则全新环境里本用例排在建库用例之前时会静默跳过。
		if err := dbinit.EnsureDatabase(context.Background(), dbinit.Config{DSN: dsn, Timeout: 3 * time.Second}); err != nil {
			t.Skip(err)
		}
	}
	root, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Skip(err)
	}
	if err := root.Ping(); err != nil {
		root.Close()
		t.Skip(err)
	}
	name := fmt.Sprintf("brain_read_%d", time.Now().UnixNano())
	if _, err := root.Exec("CREATE SCHEMA " + name); err != nil {
		root.Close()
		t.Skip(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", name)
	u.RawQuery = q.Encode()
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		_, _ = root.Exec("DROP SCHEMA " + name + " CASCADE")
		root.Close()
	})
	drv := entsql.OpenDB(dialect.Postgres, db)
	m, err := entschema.NewMigrate(drv, entschema.WithSchemaName(name))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Create(context.Background(), migrate.StockFactorTable, migrate.MarketSentimentTable, migrate.MarketDataTable, migrate.AgentDecisionsTable, migrate.StockBasicTable, migrate.NewsSentimentTable, migrate.IntelLinkTable, migrate.MarginDetailTable); err != nil {
		t.Fatal(err)
	}
	return ent.NewClient(ent.Driver(drv))
}

func TestDailyBarCutoffHidesUnfinishedDay(t *testing.T) {
	sh := tradecal.Shanghai()
	d := time.Date(2026, 11, 3, 0, 0, 0, 0, sh)
	for _, c := range []struct {
		at   time.Time
		want time.Time
	}{
		{d, d},
		{d.Add(10 * time.Hour), d},
		{d.Add(10 * time.Hour).UTC(), d},
		{d.Add(15*time.Hour - time.Second), d},
		{d.Add(15 * time.Hour), d.AddDate(0, 0, 1)},
	} {
		if got := dailyBarCutoff(c.at); !got.Equal(c.want) {
			t.Errorf("cutoff(%s) = %s, want %s", c.at, got, c.want)
		}
	}
}

// 真库：今日盘中因子不被昨日收盘盖掉、盘中看不到当日日线、成交额按交易日取够 n 天。
func TestMarketReadsPointInTime(t *testing.T) {
	c := openTestDB(t)
	ctx := context.Background()
	const sym = "600123.SH"
	sh := tradecal.Shanghai()
	d0 := time.Date(2046, 11, 5, 0, 0, 0, 0, sh)
	d1 := d0.AddDate(0, 0, 1)
	utc := func(d time.Time) time.Time { return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC) }
	put := func(day time.Time, kind string, at time.Time, v map[string]float64) {
		c.StockFactor.Create().SetSymbol(sym).SetTradeDate(utc(day)).SetKind(kind).SetAsOf(at).SetFactors(v).ExecX(ctx)
	}
	put(d0, "auction", d0.Add(565*time.Minute), map[string]float64{"auction_pct": 4})
	put(d0, "close", d0.Add(15*time.Hour), map[string]float64{"pct_chg": 9.98, "vol_ratio": 3.1, "ma60": 20.1})
	put(d1, "intraday", d1.Add(10*time.Hour), map[string]float64{"pct_chg": -6.5, "vol_ratio": 0.7})
	repo := NewMarketRepo(c)
	at := d1.Add(605 * time.Minute)
	got, err := repo.Factors(ctx, sym, at)
	if err != nil {
		t.Fatal(err)
	}
	if got["pct_chg"] != -6.5 || got["vol_ratio"] != 0.7 || got["ma60"] != 20.1 {
		t.Fatalf("今日盘中读数被昨收覆盖: %v", got)
	}
	if _, ok := got["auction_pct"]; ok {
		t.Fatalf("昨日竞价不能当今日竞价: %v", got)
	}
	if old, _ := repo.Factors(ctx, sym, d1.AddDate(0, 2, 0)); len(old) != 0 {
		t.Fatalf("两个月前的因子不应再用: %v", old)
	}
	for i, px := range []float64{20, 18.7} {
		c.MarketData.Create().SetSymbol(sym).SetFreq("1d").SetBarTime([]time.Time{d0, d1}[i]).
			SetOpen(px).SetHigh(px).SetLow(px).SetClose(px).ExecX(ctx)
	}
	if bars, _ := repo.DailyBars(ctx, sym, at, 2); len(bars) != 1 || bars[0].Close != 20 {
		t.Fatalf("盘中看到了当日日线（前视）: %+v", bars)
	}
	if bars, _ := repo.DailyBars(ctx, sym, d1.Add(15*time.Hour), 2); len(bars) != 2 {
		t.Fatalf("封盘后应看到当日日线: %+v", bars)
	}

	for i := 0; i < 65; i++ {
		d := d1.AddDate(0, 0, -i)
		for k, h := range []time.Duration{575, 690, 900} {
			c.MarketSentiment.Create().SetTradeDate(utc(d)).SetAsOf(d.Add(h * time.Minute)).SetPhase("WARM").
				SetAmount(float64(1000-i) + float64(k)/10).ExecX(ctx)
		}
	}
	am, err := NewReviewRepo(c).SentimentAmounts(ctx, utc(d1), 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(am) != 60 || am[59] != 1000.2 || am[0] != 941.2 {
		t.Fatalf("应返回 60 天的收盘截面、升序: n=%d last=%v first=%v", len(am), am[len(am)-1], am[0])
	}
}

// 关联表按入库时间收窄：发布日前几天就入库的公告仍要读到，窗口外的旧情报不读。
func TestStockNewsUsesRecentLinksOnly(t *testing.T) {
	c := openTestDB(t)
	ctx := context.Background()
	const sym = "600123.SH"
	at := time.Date(2046, 11, 5, 9, 0, 0, 0, tradecal.Shanghai())
	put := func(title string, published, linked time.Time) {
		n := c.NewsSentiment.Create().SetNewsTitle(title).SetImportance(3).SetStatus("scored").SetPublishTime(published).SaveX(ctx)
		c.IntelLink.Create().SetNewsID(n.ID).SetClusterID(0).SetTargetType("stock").SetTarget(sym).
			SetConfidence(0.9).SetMethod("name").SetCreatedAt(linked).ExecX(ctx)
	}
	put("当日快讯", at.Add(-time.Hour), at.Add(-time.Hour))
	put("周五收到的周一公告", at.Add(-9*time.Hour), at.Add(-64*time.Hour))
	put("上月旧闻", at.AddDate(0, -1, 0), at.AddDate(0, -1, 0))
	got, err := NewMarketRepo(c).StockNews(ctx, sym, at.Add(-24*time.Hour), at, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Title != "当日快讯" || got[1].Title != "周五收到的周一公告" {
		t.Fatalf("%+v", got)
	}
}

// 缺值的个股超过 1% 时，两融合计会少加一批，不能当成余额下降。
func TestMarginTotalRefusesPartialColumn(t *testing.T) {
	client := openTestDB(t)
	ctx := context.Background()
	r := &reviewRepo{db: client}
	d := time.Date(2025, 3, 5, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 200; i++ {
		c := client.MarginDetail.Create().SetSymbol(fmt.Sprintf("%06d.SZ", i)).SetTradeDate(d)
		if i > 0 {
			c.SetRzrqye(10)
		}
		c.ExecX(ctx)
	}
	if v, ok, err := r.MarginTotal(ctx, d); err != nil || !ok || v != 1990 {
		t.Fatalf("v=%v ok=%v err=%v", v, ok, err)
	}
	client.MarginDetail.Update().Where(margindetail.SymbolLT("000050.SZ")).ClearRzrqye().ExecX(ctx)
	if v, ok, err := r.MarginTotal(ctx, d); err != nil || ok {
		t.Fatalf("缺四分之一仍给出合计 v=%v ok=%v err=%v", v, ok, err)
	}
}
