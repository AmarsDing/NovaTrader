package data

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"server/app/datahub/internal/biz"
	"server/ent"
	"server/ent/datasetrecord"
	"server/ent/limitpool"
	"server/ent/macroseries"
	"server/ent/marketdata"
	"server/ent/migrate"
	"server/ent/stockbasic"
	"server/ent/stocknamehistory"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// pgRepo 在隔离实例里建一个临时 schema，只建用到的表，不依赖 pgvector 扩展。
func pgRepo(t *testing.T) (*Repo, *ent.Client) {
	t.Helper()
	port := os.Getenv("NT_TEST_PG_PORT")
	if port == "" || port == "5432" {
		t.Skip("set isolated NT_TEST_PG_PORT")
	}
	dsn := func(path string) string {
		s := fmt.Sprintf("host=127.0.0.1 port=%s user=postgres password=postgres dbname=postgres sslmode=disable", port)
		if path != "" {
			s += " search_path=" + path
		}
		return s
	}
	admin, err := sql.Open("pgx", dsn(""))
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("datahub_repo_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE SCHEMA " + name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA " + name + " CASCADE"); admin.Close() })
	db, err := sql.Open("pgx", dsn(name))
	if err != nil {
		t.Fatal(err)
	}
	drv := entsql.OpenDB(dialect.Postgres, db)
	need := map[string]bool{"market_data": true, "dataset_record": true, "limit_pool": true, "macro_series": true, "stock_basic": true, "stock_name_history": true, "outbox": true}
	var tables []*schema.Table
	for _, tb := range migrate.Tables {
		if need[tb.Name] {
			tables = append(tables, tb)
		}
	}
	if len(tables) != len(need) {
		t.Fatalf("tables = %d, want %d", len(tables), len(need))
	}
	if err := migrate.Create(context.Background(), migrate.NewSchema(drv), tables); err != nil {
		t.Fatal(err)
	}
	c := ent.NewClient(ent.Driver(drv))
	t.Cleanup(func() { c.Close() })
	return NewRepo(c), c
}

func dayBar(sym string, d time.Time, pre, last float64) biz.Bar {
	return biz.Bar{Symbol: sym, Time: d, Freq: "1d", Open: last, High: last, Low: last, Close: last, PreClose: &pre, Volume: 100, Amount: last * 100}
}

func TestPostgresAdjBasesAndVintages(t *testing.T) {
	r, c := pgRepo(t)
	ctx := context.Background()
	d := testDay()
	old, prev := d.AddDate(0, -4, 0), d.AddDate(0, 0, -1)
	for _, b := range []biz.Bar{dayBar("600001.SH", prev.AddDate(0, 0, -1), 9, 9.5), dayBar("600001.SH", prev, 9.5, 10), dayBar("600002.SH", old, 7, 7), dayBar("600001.SH", d, 5, 5.1)} {
		if _, err := r.UpsertBars(ctx, []biz.Bar{b}, "tushare", biz.Ready{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.UpdateAdjFactors(ctx, []biz.AdjFactor{{Symbol: "600001.SH", Date: prev, Factor: 3}, {Symbol: "600002.SH", Date: old, Factor: 2}}, biz.Ready{Source: "tushare"}); err != nil {
		t.Fatal(err)
	}
	got, err := r.PrevAdjBases(ctx, d, []string{"600001.SH", "600002.SH", "600003.SH"})
	if err != nil {
		t.Fatal(err)
	}
	// 600002 停牌四个月，超出 30 天窗口也要找得到；600003 没有历史，不能出现。
	if len(got) != 2 || got["600001.SH"] != (biz.AdjBase{Factor: 3, Close: 10}) || got["600002.SH"] != (biz.AdjBase{Factor: 2, Close: 7}) {
		t.Fatalf("%+v", got)
	}

	rows := func() []*ent.DatasetRecord {
		return c.DatasetRecord.Query().Where(datasetrecord.DomainEQ("bar"), datasetrecord.BusinessKeyHasPrefix("600001.SH/1d/"), datasetrecord.EventTimeEQ(prev)).Order(datasetrecord.ByID()).AllX(ctx)
	}
	first := rows()
	if len(first) != 1 || first[0].AvailableAt == nil || !first[0].AvailableAt.Equal(prev.Add(15*time.Hour)) || !strings.HasPrefix(first[0].AvailabilityEvidence, "rule:") {
		t.Fatalf("first vintage %+v", first)
	}
	// 原样重采不新增版本；事后修订的收盘价不能冒充当天 15:00 就可得。
	for _, b := range []biz.Bar{dayBar("600001.SH", prev, 9.5, 10), dayBar("600001.SH", prev, 9.5, 10.2)} {
		if _, err := r.UpsertBars(ctx, []biz.Bar{b}, "tushare", biz.Ready{}); err != nil {
			t.Fatal(err)
		}
	}
	all := rows()
	if len(all) != 2 || all[1].AvailableAt != nil || all[1].AvailabilityEvidence != evidenceCorrection {
		t.Fatalf("correction vintage %+v", all)
	}
	// 全市场分钟线不逐行留版本。
	m := dayBar("600001.SH", d.Add(9*time.Hour+30*time.Minute), 5, 5)
	m.Freq = "1m"
	n := c.DatasetRecord.Query().CountX(ctx)
	if _, err := r.UpsertBars(ctx, []biz.Bar{m}, "tdx_file", biz.Ready{SkipVintage: true}); err != nil {
		t.Fatal(err)
	}
	if c.DatasetRecord.Query().CountX(ctx) != n || !c.MarketData.Query().Where(marketdata.FreqEQ("1m")).ExistX(ctx) {
		t.Fatal("bulk minute bars should be stored without vintages")
	}
}

func TestPostgresLimitPoolIsCurrentMembership(t *testing.T) {
	r, c := pgRepo(t)
	ctx := context.Background()
	d := testDay()
	up := func(sym string) biz.LimitEntry { return biz.LimitEntry{Symbol: sym, Pool: biz.PoolUp} }
	if _, err := r.UpsertLimitPool(ctx, d, []biz.LimitEntry{up("600001.SH"), up("600002.SH"), {Symbol: "600009.SH", Pool: biz.PoolDown}}, "eastmoney", biz.Ready{}); err != nil {
		t.Fatal(err)
	}
	// 600002 午后开板转入炸板池；跌停池这一轮缺席，按未知处理，不清。
	if _, err := r.UpsertLimitPool(ctx, d, []biz.LimitEntry{up("600001.SH"), {Symbol: "600002.SH", Pool: biz.PoolBroken}}, "eastmoney", biz.Ready{}); err != nil {
		t.Fatal(err)
	}
	if n := c.LimitPool.Query().Where(limitpool.PoolEQ(biz.PoolUp)).CountX(ctx); n != 1 {
		t.Fatalf("up pool has %d rows, want 1", n)
	}
	if n := c.LimitPool.Query().Where(limitpool.PoolIn(biz.PoolBroken, biz.PoolDown)).CountX(ctx); n != 2 {
		t.Fatalf("broken+down = %d, want 2", n)
	}
}

func TestPostgresMacroDropsMisdatedRows(t *testing.T) {
	r, c := pgRepo(t)
	ctx := context.Background()
	c.MacroSeries.Create().SetCode("CPI_YOY").SetName("CPI同比").SetObsDate(testDay()).SetValue(9.9).SetSource("akshare").SetAsOf(time.Now()).ExecX(ctx)
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, shanghaiLoc())
	if _, err := r.UpsertMacro(ctx, []biz.MacroPoint{{Code: "CPI_YOY", Name: "CPI同比", Date: nov, Value: 0.7, Unit: "%"}}, "akshare", biz.Ready{}); err != nil {
		t.Fatal(err)
	}
	row := c.MacroSeries.Query().Order(macroseries.ByObsDate(entsql.OrderDesc())).FirstX(ctx)
	if row.Value != 0.7 || c.MacroSeries.Query().CountX(ctx) != 1 {
		t.Fatalf("latest = %+v", row)
	}
}

func TestPostgresDelistedStaysOutOfToday(t *testing.T) {
	r, c := pgRepo(t)
	ctx := context.Background()
	list, gone := time.Date(2010, 1, 4, 0, 0, 0, 0, shanghaiLoc()), time.Date(2024, 6, 3, 0, 0, 0, 0, shanghaiLoc())
	if _, err := r.UpsertSecurities(ctx, []biz.Security{{Symbol: "600001.SH", Name: "在市", Market: "SH", ListDate: &list}, {Symbol: "600002.SH", Name: "退市", Market: "SH", ListDate: &list, DelistDate: &gone}}, "tushare", biz.Ready{}); err != nil {
		t.Fatal(err)
	}
	now, _ := r.ActiveSymbols(ctx, time.Now())
	then, _ := r.ActiveSymbols(ctx, time.Date(2023, 6, 1, 0, 0, 0, 0, shanghaiLoc()))
	if len(now) != 1 || len(then) != 2 || !c.StockBasic.Query().Where(stockbasic.DelistDateNotNil()).ExistX(ctx) {
		t.Fatalf("now=%v then=%v", now, then)
	}
}

func TestPostgresNameHistorySpansJoin(t *testing.T) {
	r, c := pgRepo(t)
	ctx := context.Background()
	d := func(s string) time.Time { v, _ := time.ParseInLocation("2006-01-02", s, shanghaiLoc()); return v }
	first := biz.NameChange{Symbol: "600001.SH", Name: "甲股份", Start: d("2010-01-04")}
	st := biz.NameChange{Symbol: "600001.SH", Name: "*ST甲", Start: d("2024-04-30")}
	if _, err := r.UpsertNameChanges(ctx, []biz.NameChange{first, first}, "tushare"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // 重复采集幂等
		if _, err := r.UpsertNameChanges(ctx, []biz.NameChange{st}, "tushare"); err != nil {
			t.Fatal(err)
		}
	}
	rows := c.StockNameHistory.Query().Order(stocknamehistory.ByStartDate()).AllX(ctx)
	if len(rows) != 2 || rows[0].EndDate == nil || rows[0].EndDate.Format("2006-01-02") != "2024-04-29" || rows[1].EndDate != nil {
		t.Fatalf("%+v", rows)
	}
}
