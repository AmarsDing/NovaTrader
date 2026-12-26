package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"server/app/datahub/internal/biz"
	"server/ent"
	"server/ent/migrate"
	"server/ent/stockdailybasic"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func f64(v float64) *float64 { return &v }

// 样例按 Tushare daily_basic 文档的字段与单位编写：股本万股、市值万元、换手 %。
const tushareDailyBasic = `{"code":0,"data":{"fields":["ts_code","trade_date","close","turnover_rate","turnover_rate_f","total_share","float_share","free_share","total_mv","circ_mv"],
"items":[["600519.SH","20261224",1400.5,0.2531,0.5820,125227.0215,125227.0215,54461.8,175380443.61,175380443.61],
["300001.SZ","20261224",20,1.5,null,10000,8000,null,200000,160000],
["000002.SZ","20261223",9,1,1,10,10,10,90,90]]}}`

func TestTushareDailyBasicsConvertsUnits(t *testing.T) {
	var asked map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&asked)
		fmt.Fprint(w, tushareDailyBasic)
	}))
	defer srv.Close()
	d := time.Date(2026, 12, 24, 0, 0, 0, 0, shanghaiLoc())
	items, err := NewTushare(srv.URL, "x", HTTPOptions{}).DailyBasics(context.Background(), d)
	if err != nil || len(items) != 2 { // 日期对不上的行不收
		t.Fatalf("%+v %v", items, err)
	}
	if p := asked["params"].(map[string]any); p["trade_date"] != "20261224" {
		t.Fatalf("params %v", p)
	}
	a, b := items[0], items[1]
	if *a.TotalShare != 1_252_270_215 || *a.FreeShare != 544_618_000 || math.Abs(*a.TotalMv-1.7538044361e12) > 1 {
		t.Fatalf("%+v", a)
	}
	if math.Abs(*a.Turnover-0.002531) > 1e-12 || math.Abs(*a.TurnoverFree-0.00582) > 1e-12 {
		t.Fatalf("turnover %v %v", *a.Turnover, *a.TurnoverFree)
	}
	if b.TurnoverFree != nil || b.FreeShare != nil {
		t.Fatal("null must stay missing")
	}
}

func TestEastmoneyDailyBasicsOnlyToday(t *testing.T) {
	e := NewEastmoney(HTTPOptions{QPS: 1000})
	if _, err := e.DailyBasics(context.Background(), time.Now().AddDate(0, 0, -1)); err != biz.ErrUnsupported {
		t.Fatalf("history must be unsupported, got %v", err)
	}
	morning := time.Date(2026, 12, 24, 10, 0, 0, 0, shanghaiLoc())
	e.clock = func() time.Time { return morning }
	if _, err := e.DailyBasics(context.Background(), morning); err != biz.ErrUnsupported {
		t.Fatalf("收盘前不取当日市值, got %v", err)
	}
	now := time.Date(2026, 12, 24, 17, 10, 0, 0, shanghaiLoc())
	e.clock = func() time.Time { return now }
	e.hc.hc.Transport = roundTrip(func(*http.Request) string {
		return fmt.Sprintf(`{"data":{"total":3,"diff":[
{"f2":20,"f8":1.5,"f12":"300001","f13":0,"f20":2000000000,"f21":1600000000,"f38":100000000,"f39":80000000,"f124":%d},
{"f2":10,"f8":"-","f12":"600001","f13":1,"f20":"-","f21":0,"f38":100,"f39":"-","f124":%d},
{"f2":"-","f8":"-","f12":"600002","f13":1,"f20":5,"f21":5,"f38":5,"f39":5,"f124":%d}]}}`, now.Unix(), now.Unix(), now.AddDate(0, 0, -5).Unix())
	})
	items, err := e.DailyBasics(context.Background(), now)
	if err != nil || len(items) != 2 {
		t.Fatalf("%+v %v", items, err)
	}
	if a := items[0]; *a.CircMv != 1.6e9 || *a.FloatShare != 80_000_000 || math.Abs(*a.Turnover-0.015) > 1e-12 || a.TurnoverFree != nil || a.FreeShare != nil {
		t.Fatalf("%+v", a)
	}
	if b := items[1]; b.TotalMv != nil || b.CircMv != nil || b.Turnover != nil || b.FloatShare != nil {
		t.Fatalf("placeholder must stay missing: %+v", b)
	}
}

// openBasicDB 在独立 schema 里只建本用例的表，不依赖 pgvector；没给 NT_TEST_PG_DSN 就跳过。
func openBasicDB(t *testing.T) *ent.Client {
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
	name := fmt.Sprintf("daily_basic_%d", time.Now().UnixNano())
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
	if err := migrate.Create(context.Background(), client.Schema, []*schema.Table{migrate.StockDailyBasicTable}); err != nil {
		t.Fatal(err)
	}
	return client
}

func TestAppendDailyBasicsKeepsHistory(t *testing.T) {
	client := openBasicDB(t)
	r := &Repo{client: client}
	ctx := context.Background()
	d := time.Date(2026, 12, 24, 0, 0, 0, 0, shanghaiLoc())
	row := func(mv float64) []biz.DailyBasic {
		return []biz.DailyBasic{{Symbol: "600001.SH", Turnover: f64(0.0123456789), CircMv: f64(mv)}}
	}
	put := func(items []biz.DailyBasic, at time.Time, want int) {
		t.Helper()
		if n, err := r.AppendDailyBasics(ctx, d, items, "tushare", at, biz.Ready{}); err != nil || n != want {
			t.Fatalf("n=%d err=%v want %d", n, err, want)
		}
	}
	late := d.AddDate(0, 0, 2).Add(9 * time.Hour)
	put(row(1.5e9), late, 1)                  // 事后补采：可得时刻按 17:00 推定
	put(row(1.5e9), late.Add(time.Hour), 0)   // 内容没变不写
	put(row(1.6e9), late.Add(2*time.Hour), 1) // 内容变了另写一行，旧行不动
	rows := client.StockDailyBasic.Query().Order(stockdailybasic.ByAvailableAt()).AllX(ctx)
	if len(rows) != 2 {
		t.Fatalf("%d rows", len(rows))
	}
	if !rows[0].AvailableInferred || !rows[0].AvailableAt.Equal(d.Add(17*time.Hour)) || *rows[0].CircMv != 1.5e9 || rows[0].FloatShare != nil {
		t.Fatalf("%+v", rows[0])
	}
	if rows[1].AvailableInferred || !rows[1].AvailableAt.Equal(late.Add(2*time.Hour)) {
		t.Fatalf("revision must carry its own arrival time: %+v", rows[1])
	}
	if n, err := r.DomainRows(ctx, biz.DomainDailyBasic, d, d); err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
}
