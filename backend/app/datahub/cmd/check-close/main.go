// 探测当日收盘来源。只比较行情，不入库 K 线，不发布任何事件。
package main

import (
	"bytes"
	"context"
	"database/sql"
	"flag"
	"fmt"
	"github.com/go-redis/redis/v8"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"server/app/datahub/internal/biz"
	"server/app/datahub/internal/data"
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
	sample := flag.String("sample", "", "另从线上核验指定证券的 1m、5m")
	raw := flag.String("minutes", "", "从原始存档复核全市场分钟线")
	health := flag.Bool("record-daily-health", false, "仅当线上全市场收盘与库内逐股一致时记录日线来源成功")
	backup := flag.String("cache-backup", "", "盘后核验行情缓存，首次预览时独占创建旧值备份")
	applyCache := flag.String("apply-cache-sha256", "", "必须与缓存及报价预览一致；仅更新收盘缓存，不发布事件")
	flag.Parse()
	if *applyCache != "" && *backup == "" || *backup != "" && (*health || *sample != "" || *raw != "") {
		return fmt.Errorf("缓存维护需单独运行并提供备份路径")
	}
	today := time.Now().In(tradecal.Shanghai())
	y, m, d := today.Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, tradecal.Shanghai())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dsn := os.Getenv("NT_MARKET_RECOVERY_DSN")
	if dsn == "" {
		return fmt.Errorf("需要显式指定行情库")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("连接失败")
	}
	defer db.Close()
	if db.PingContext(ctx) != nil {
		return fmt.Errorf("无法访问行情库")
	}
	repo := data.NewRepo(ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db))))
	symbols, err := repo.ActiveSymbols(ctx, day)
	if err != nil {
		return err
	}
	provider := data.NewSina(data.HTTPOptions{QPS: 8, Concurrency: 3, RequestTimeout: 12 * time.Second, Retries: 1}, func(context.Context) ([]string, error) { return symbols, nil })
	pipeline, _ := biz.NewPipeline(biz.Config{AllowUnofficial: true, Sources: map[string]biz.SourceConfig{biz.SourceSina: {Enabled: true, Timeout: 10 * time.Second}}, Domains: map[string]biz.DomainConfig{biz.DomainDailyBar: {Enabled: true, Sources: []string{biz.SourceSina}}}}, []biz.Source{provider}, nil)
	history, err := repo.LoadHealth(ctx)
	if err != nil {
		return err
	}
	for _, h := range history {
		if h.Domain == biz.DomainDailyBar && h.Source == biz.SourceSina {
			pipeline.SeedHealth([]biz.Health{h}, today)
		}
	}
	q := biz.BarQuery{Freq: "1d", Start: day, End: day, Expect: day, Symbols: symbols}
	ref, _, err := repo.DailyBars(ctx, day, symbols)
	if err != nil {
		return err
	}
	rows, name, err := biz.Run(ctx, pipeline, biz.DomainDailyBar, biz.RunOptions{Budget: 3 * time.Minute}, func(c context.Context, s biz.Source) (biz.BarBatch, error) {
		return s.(biz.DailyBarSource).DailyBars(c, q)
	}, func(batch biz.BarBatch) error {
		if len(batch.Bars) < 3000 || len(batch.Bars) != len(symbols) || len(ref) != len(symbols) {
			return fmt.Errorf("基数不符 %d/%d/%d", len(batch.Bars), len(symbols), len(ref))
		}
		for _, b := range batch.Bars {
			r := ref[b.Symbol]
			if r.PreClose == nil || *r.PreClose != *b.PreClose || r.Open != b.Open || r.High != b.High || r.Low != b.Low || r.Close != b.Close || r.Volume != b.Volume || math.Abs(r.Amount-b.Amount) > .0001 {
				return fmt.Errorf("与入库值不一致 %s", b.Symbol)
			}
		}
		return biz.CheckUnits(batch.Bars)
	})
	if err != nil {
		return err
	}
	fmt.Printf("source=%s day=%s confirmed=%d\n", name, day.Format(time.DateOnly), len(rows.Bars))
	if *backup != "" {
		addr := os.Getenv("NT_CLOSE_CACHE_ADDR")
		if addr == "" {
			return fmt.Errorf("需要显式指定行情缓存")
		}
		rdb := redis.NewClient(&redis.Options{Addr: addr, Password: os.Getenv("NT_CLOSE_CACHE_PASSWORD"), ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, MaxRetries: -1})
		defer rdb.Close()
		start := time.Now()
		batch, err := provider.Snapshots(ctx, nil)
		if err != nil {
			return err
		}
		store := data.NewSnapshotStore(rdb)
		if *applyCache != "" {
			b, token, err := store.VerifyCloseCache(ctx, ref, batch.Items, start, "")
			if err != nil {
				return err
			}
			old, err := os.ReadFile(*backup)
			if err != nil || !bytes.Equal(old, b) || token != *applyCache {
				return fmt.Errorf("请核实备份或预览")
			}
		}
		b, token, err := store.VerifyCloseCache(ctx, ref, batch.Items, start, *applyCache)
		if err != nil {
			return err
		}
		if *applyCache == "" {
			f, err := os.OpenFile(*backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			defer f.Close()
			if _, err := f.Write(b); err != nil {
				return err
			}
			if err := f.Sync(); err != nil {
				return err
			}
		}
		fmt.Printf("verified=%d cache-sha256=%s applied=%v\n", len(batch.Items), token, *applyCache != "")
		return nil
	}
	if *health {
		for _, h := range pipeline.Health() {
			if h.Domain == biz.DomainDailyBar && h.Source == name {
				if err := repo.SaveHealth(ctx, []biz.Health{h}); err != nil {
					return err
				}
				fmt.Println("daily health recorded")
			}
		}
	}
	if *sample != "" {
		q.Symbols = strings.Split(*sample, ",")
		for _, freq := range []string{"1m", "5m"} {
			q.Freq = freq
			result, err := provider.MinuteBars(ctx, q)
			if err != nil {
				return err
			}
			n := map[string]int{}
			for _, b := range result.Bars {
				n[b.Symbol]++
			}
			fmt.Printf("live %s %v\n", freq, n)
			if len(n) != len(q.Symbols) {
				return fmt.Errorf("实取样本不齐")
			}
		}
	}
	if *raw != "" {
		n, total := 0, 0
		for _, b := range rows.Bars {
			file, err := os.ReadFile(filepath.Join(*raw, b.Symbol+".json"))
			if err != nil {
				return err
			}
			minutes, err := data.ParseSinaSession(file, b)
			if err != nil {
				fmt.Printf("excluded %s %s\n", b.Symbol, err)
				continue
			}
			n++
			total += len(minutes)
		}
		fmt.Printf("archive verified=%d/%d bars=%d excluded=%d\n", n, len(rows.Bars), total, len(rows.Bars)-n)
		if n != len(rows.Bars) {
			return fmt.Errorf("存在未核平的证券")
		}
	}
	return nil
}
