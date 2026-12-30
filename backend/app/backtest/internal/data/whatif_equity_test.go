package data

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "github.com/jackc/pgx/v5/stdlib"

	"server/ent"
)

func TestShanghaiDailyAndLatestEquity(t *testing.T) {
	dsn := os.Getenv("NT_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("set NT_TEST_PG_DSN")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	// Use a session-local table only. The explicit pg_temp qualifier prevents writes to a real book.
	if _, err := db.Exec("CREATE TEMP TABLE account_snapshots (id bigint PRIMARY KEY, book text, snapshot_time timestamptz, total_equity numeric)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO pg_temp.account_snapshots VALUES
		(1,'paper','2026-12-27 15:00:00Z',100),
		(2,'paper','2026-12-27 15:59:59Z',101.5),
		(3,'paper','2026-12-27 16:00:00Z',125.5),
		(4,'paper','2026-12-27 16:00:00Z',119.5),
		(5,'live','2026-12-27 16:01:00Z',625.5),
		(6,'paper','2026-12-28 16:00:00Z',123.5)`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := NewRepo(ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db))))
	to := time.Date(2026, 12, 27, 16, 0, 0, 0, time.UTC)
	days, err := repo.Equity(ctx, "paper", time.Time{}, to)
	if err != nil || len(days) != 2 || days[0].Day.Day() != 27 || days[0].Equity != 101.5 ||
		days[1].Day.Day() != 28 || days[1].Equity != 119.5 {
		t.Fatalf("daily equity: %+v, %v", days, err)
	}
	last, err := repo.LatestEquity(ctx, "paper", to)
	if err != nil || last == nil || *last != days[1].Equity {
		t.Fatalf("latest snapshot should match last daily value: %v", err)
	}
	days, err = repo.Equity(ctx, "live", to, to)
	if err != nil || len(days) != 1 || days[0].Equity != 625.5 {
		t.Fatalf("wrong book: %+v, %v", days, err)
	}
}
