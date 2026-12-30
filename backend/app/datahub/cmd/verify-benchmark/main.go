// 独立的历史基准导入器，不初始化交易、策略或消息服务。
package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"flag"
	"fmt"
	_ "github.com/jackc/pgx/v5/stdlib"
	"os"
	"server/app/datahub/internal/data"
	"server/ent"
	"server/pkg/backtest"
	"time"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	input := flag.String("input", "", "已经逐日核对的沪深300日线 JSON 数组")
	confirm := flag.String("apply-sha256", "", "仅允许与预览一致的文件")
	flag.Parse()
	raw, err := os.ReadFile(*input)
	if err != nil {
		return err
	}
	var bars []backtest.DayBar
	if err := json.Unmarshal(raw, &bars); err != nil {
		return err
	}
	sha := fmt.Sprintf("%x", sha256.Sum256(raw))
	if *confirm != "" && *confirm != sha {
		return fmt.Errorf("预览摘要不匹配")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := os.Getenv("NT_MARKET_RECOVERY_DSN")
	if dsn == "" {
		return fmt.Errorf("缺少维护地址")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("无法打开数据库")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if db.PingContext(ctx) != nil {
		return fmt.Errorf("维护库不可用")
	}
	repo := data.NewRepo(ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db))))
	if err := repo.CheckBenchmark(ctx, bars, *confirm != ""); err != nil {
		return err
	}
	fmt.Printf("000300.SH days=%d sha256=%s applied=%v\n", len(bars), sha, *confirm != "")
	return nil
}
