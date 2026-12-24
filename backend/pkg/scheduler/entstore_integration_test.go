package scheduler

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"server/ent"
	"server/ent/migrate"
	"server/ent/taskrun"
	"server/pkg/tradecal"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// 任务跑到一半进程被重启：留下的 running 行不能让之后的成功记不上。
func TestPostgresInterruptedRunDoesNotLoop(t *testing.T) {
	port := os.Getenv("NT_TEST_PG_PORT")
	if port == "" || port == "5432" {
		t.Skip("set isolated NT_TEST_PG_PORT")
	}
	dsn := fmt.Sprintf("host=127.0.0.1 port=%s user=postgres password=postgres dbname=postgres sslmode=disable", port)
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("scheduler_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE SCHEMA " + name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA " + name + " CASCADE"); admin.Close() })
	db, err := sql.Open("pgx", dsn+" search_path="+name)
	if err != nil {
		t.Fatal(err)
	}
	drv := entsql.OpenDB(dialect.Postgres, db)
	var tables []*schema.Table
	for _, tb := range migrate.Tables {
		if tb.Name == taskrun.Table {
			tables = append(tables, tb)
		}
	}
	ctx := context.Background()
	if err := migrate.Create(ctx, migrate.NewSchema(drv), tables); err != nil {
		t.Fatal(err)
	}
	client := ent.NewClient(ent.Driver(drv))
	defer client.Close()

	now := time.Date(2026, 12, 23, 16, 5, 0, 0, tradecal.Shanghai())
	store := NewEntStore(client)
	if err := store.Start(ctx, "daily", now.Truncate(time.Hour), 1); err != nil {
		t.Fatal(err)
	}
	runs := 0
	s := New(nil, store, Job{Name: "daily", Spec: "0 16 * * *", Run: func(context.Context) error { runs++; return nil }})
	for i := 0; i < 3; i++ {
		if err := s.Tick(ctx, now.Add(time.Duration(i)*20*time.Second)); err != nil {
			t.Fatalf("tick %d: %v", i, err)
		}
	}
	if runs != 1 {
		t.Fatalf("job ran %d times", runs)
	}
}
