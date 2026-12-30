// 仅离线回填已到期候选收益。默认只读，不初始化策略任务和消息通道。
package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"server/app/strategy/internal/data"
	"server/ent"
	"server/pkg/tradecal"
)

func main() {
	day := flag.String("day", "", "已收盘日期")
	hash := flag.String("apply-sha256", "", "已核对的变更清单摘要，留空只读")
	output := flag.String("preview", "", "输出变更清单")
	flag.Parse()
	end, err := time.ParseInLocation(time.DateOnly, *day, tradecal.Shanghai())
	dsn := os.Getenv("NT_MARKET_RECOVERY_DSN")
	if err != nil || dsn == "" {
		fmt.Fprintln(os.Stderr, "需要日期和维护库地址")
		os.Exit(1)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "无法打开数据库")
		os.Exit(1)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if db.PingContext(ctx) != nil {
		fmt.Fprintln(os.Stderr, "数据库连接失败")
		os.Exit(1)
	}
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	raw, n, err := data.RecoverOutcomes(ctx, client, end.Add(16*time.Hour), *hash)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if *output != "" && *hash == "" {
		if err := os.WriteFile(*output, raw, 0600); err != nil {
			panic(err)
		}
	}
	fmt.Printf("applied=%t fields=%d sha256=%x\n", *hash != "", n, sha256.Sum256(raw))
}
