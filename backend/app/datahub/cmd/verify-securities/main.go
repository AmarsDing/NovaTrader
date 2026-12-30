// 收盘后只同步当日证券名录。独立于 worker、策略和交易服务，不发布业务事件。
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
	"path/filepath"
	"regexp"
	"server/app/datahub/internal/biz"
	"server/app/datahub/internal/data"
	"server/ent"
	"server/pkg/tradecal"
	"sort"
	"strings"
	"time"
)

func main() {
	apply := flag.String("apply-sha256", "", "仅写入与已复核预览一致的名录")
	listed := flag.String("listing-pages", "", "逐证券上市日期原始页面目录，仅核实未登记的上市日期")
	output := flag.String("output", "", "本次预览文件")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	db, err := sql.Open("pgx", os.Getenv("NT_MARKET_RECOVERY_DSN"))
	if err != nil || os.Getenv("NT_MARKET_RECOVERY_DSN") == "" || db.PingContext(ctx) != nil {
		fmt.Fprintln(os.Stderr, "无法打开指定数据库")
		os.Exit(1)
	}
	defer db.Close()
	c := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	repo := data.NewRepo(c)
	today := time.Now().In(tradecal.Shanghai())
	if today.Hour() < 15 {
		fmt.Fprintln(os.Stderr, "只允许收盘后离线复核")
		os.Exit(1)
	}
	provider := data.NewSina(data.HTTPOptions{QPS: 8, Concurrency: 3, RequestTimeout: 12 * time.Second, Retries: 1}, func(ctx context.Context) ([]string, error) { return repo.ActiveSymbols(ctx, today) })
	pipeline, _ := biz.NewPipeline(biz.Config{AllowUnofficial: true, Sources: map[string]biz.SourceConfig{biz.SourceSina: {Enabled: true, Timeout: 10 * time.Second}}, Domains: map[string]biz.DomainConfig{biz.DomainSecurity: {Enabled: true, Sources: []string{biz.SourceSina}}}}, []biz.Source{provider}, nil)
	history, err := repo.LoadHealth(ctx)
	if err != nil {
		panic(err)
	}
	for _, h := range history {
		if h.Domain == biz.DomainSecurity && h.Source == biz.SourceSina {
			pipeline.SeedHealth([]biz.Health{h}, today)
		}
	}
	items, src, err := biz.Run(ctx, pipeline, biz.DomainSecurity, biz.RunOptions{Budget: 3 * time.Minute}, func(ctx context.Context, s biz.Source) ([]biz.Security, error) {
		return s.(biz.SecuritySource).Securities(ctx)
	}, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if *listed != "" {
		existing, err := repo.ListingDatesKnown(ctx)
		if err != nil {
			panic(err)
		}
		for i := range items {
			code := items[i].Symbol[:6]
			if existing[items[i].Symbol] {
				continue
			}
			page, err := os.ReadFile(filepath.Join(*listed, "co"+code+".raw"))
			if err != nil {
				panic(err)
			}
			m := regexp.MustCompile("stockid=" + code + "[&]InMarketDate=[0-9]{6}[^>]*>([0-9-]{10})</a>").FindSubmatch(page)
			if len(m) < 2 {
				panic("上市日与证券标识不符")
			}
			date, err := time.ParseInLocation("2006-01-02", string(m[1]), tradecal.Shanghai())
			if err != nil || date.After(today) {
				panic("上市日期无效")
			}
			items[i].ListDate = &date
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Symbol < items[j].Symbol })
	paused := 0
	var keys strings.Builder
	for _, s := range items {
		if s.Suspended {
			paused++
		}
		fmt.Fprintf(&keys, "%s|%s|%s|%t|%t|%v\n", today.Format("2006-01-02"), s.Symbol, s.Name, s.ST, s.Suspended, s.ListDate)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(keys.String())))
	fmt.Printf("source=%s rows=%d paused=%d sha256=%s\n", src, len(items), paused, hash)
	if *output != "" {
		raw, err := json.Marshal(items)
		if err != nil {
			panic(err)
		}
		if err = os.WriteFile(*output, raw, 0600); err != nil {
			panic(err)
		}
	}
	if *apply == "" {
		return
	}
	if hash != *apply || len(items) < 3000 {
		fmt.Fprintln(os.Stderr, "名录与复核版本不符，未写入")
		os.Exit(1)
	}
	n, err := repo.UpsertSecurities(ctx, items, src, biz.Ready{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("committed=%d\n", n)
	if err := repo.SaveHealth(ctx, pipeline.Health()); err != nil {
		panic(err)
	}
}
