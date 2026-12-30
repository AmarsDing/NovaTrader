// 离线运维，仅核对单笔 SIM 意图。默认只读，连接串只从环境读取。
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/go-kratos/kratos/v2/log"
	_ "github.com/jackc/pgx/v5/stdlib"
	"server/app/trade/internal/data"
	"server/ent"
)

func main() {
	id := flag.Int("id", 0, "execution_intents 主键")
	client := flag.String("client-id", "", "原始客户委托号")
	digest := flag.String("request-sha256", "", "与原请求核对的不可变摘要，写入时必填")
	actor := flag.String("actor", "", "核对人")
	evidence := flag.String("evidence", "", "原始凭据引用和未执行依据")
	apply := flag.Bool("record-no-execution", false, "记录已人工证实未执行的 SIM 意图，保留原幂等键")
	flag.Parse()
	dsn := os.Getenv("NT_INTENT_REVIEW_DSN")
	if dsn == "" || *id <= 0 || *client == "" {
		flag.Usage()
		os.Exit(2)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "数据库连接配置错误")
		os.Exit(1)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	repo := data.NewRepo(ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db))), log.DefaultLogger)
	if err := repo.ReviewSIMIntent(ctx, *id, *client, *digest, *actor, *evidence, *apply); err != nil {
		fmt.Fprintln(os.Stderr, "无法核对。请检查账本关联、意图身份、状态、证据和数据库连接")
		os.Exit(1)
	}
	if *apply {
		fmt.Println("已记录未执行结论并写入审计")
	} else {
		fmt.Println("只读预检通过。仍须以原始凭据核实未执行，不会自动销账。")
	}
}
