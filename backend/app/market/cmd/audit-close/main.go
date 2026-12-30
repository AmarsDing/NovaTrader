// 不发布事件的行情维护入口。默认只读，两个写入开关分别限定于缺失日历或分钟质检。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"server/app/market/internal/data"
	"server/ent"
	"server/pkg/tradecal"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	from := flag.String("from", "", "开始日期")
	to := flag.String("to", "", "截止日期")
	fill := flag.Bool("fill-calendar", false, "只插入与行情交叉核对通过的缺失历史日历")
	quality := flag.Bool("save-quality", false, "写入单个交易日分钟质检告警")
	flag.Parse()
	a, e1 := time.ParseInLocation(time.DateOnly, *from, tradecal.Shanghai())
	b, e2 := time.ParseInLocation(time.DateOnly, *to, tradecal.Shanghai())
	dsn := os.Getenv("NT_MARKET_RECOVERY_DSN")
	if e1 != nil || e2 != nil || dsn == "" || (*quality && (*fill || *from != *to)) {
		return fmt.Errorf("请检查维护库与日期参数")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("连接失败")
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
	cfg.RuntimeParams["work_mem"] = "6MB"
	cfg.RuntimeParams["statement_timeout"] = "90s"
	cfg.RuntimeParams["max_parallel_workers_per_gather"] = "0"
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if db.PingContext(ctx) != nil {
		return fmt.Errorf("数据库不可用")
	}
	repo := data.NewRepo(ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db))))
	rows, err := repo.AuditCalendar(ctx, a, b, *fill)
	if err != nil {
		return err
	}
	fmt.Println("day,is_open,traded,previously_present")
	for _, row := range rows {
		fmt.Println(row)
	}
	if *quality {
		if ok, err := tradecal.Default.Open(a); err != nil || !ok {
			return fmt.Errorf("请指定交易日")
		}
		return repo.CheckMinutes(ctx, a)
	}
	return nil
}
