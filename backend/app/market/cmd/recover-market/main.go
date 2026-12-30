// 独立的收盘后修复工具。只连接行情库，不初始化任何交易、事件和任务服务。
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/jackc/pgx/v5"
	"io"
	"os"
	"os/signal"
	"sort"
	"syscall"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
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
	path := flag.String("input", "", "已核验的不复权行情 JSONL")
	apply := flag.String("apply-sha256", "", "必须与整份预览摘要相同才会写入")
	quality := flag.String("recheck", "", "写后仅运行当日行情质检并保留告警历史")
	flag.Parse()
	// 预检只保留不可变行索引，避免把全市场几百万个浮点切片同时留在堆中。
	// 同一已打开的文件按偏移读取，写前逐行核对摘要，拒绝预览后被替换的行。
	file, err := os.Open(*path)
	if err != nil {
		return err
	}
	defer file.Close()
	type record struct {
		day, symbol, source string
		prior               bool
		offset              int64
		size                int
		hash                [32]byte
	}
	digest := sha256.New()
	reader := bufio.NewReaderSize(io.TeeReader(file, digest), 1024*1024)
	var offset int64
	var rows []record
	seen := map[string]bool{}
	n := 0
	var minutes bool
	for {
		line, readErr := reader.ReadSlice('\n')
		if readErr != nil && readErr != io.EOF {
			return fmt.Errorf("读取第 %d 行: %w", len(rows)+1, readErr)
		}
		if len(line) == 0 {
			break
		}
		var v data.Recovery
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&v); err != nil || !json.Valid(line) {
			return fmt.Errorf("第 %d 行格式错误: %v", len(rows)+1, err)
		}
		if err := v.Validate(time.Now()); err != nil {
			return fmt.Errorf("%s %s: %w", v.Symbol, v.Day, err)
		}
		key := v.Day + v.Symbol
		if seen[key] || len(rows) > 0 && minutes != (v.Bars != nil) {
			return fmt.Errorf("重复或混合频率 %s", key)
		}
		seen[key] = true
		minutes = v.Bars != nil
		n += len(v.Bars)
		rows = append(rows, record{v.Day, v.Symbol, v.Source, v.Prior != nil, offset, len(line), sha256.Sum256(line)})
		offset += int64(len(line))
		if readErr == io.EOF {
			break
		}
	}
	if len(rows) == 0 {
		return fmt.Errorf("清单为空")
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].prior != rows[j].prior {
			return !rows[i].prior
		}
		if rows[i].day != rows[j].day {
			return rows[i].day < rows[j].day
		}
		return rows[i].symbol < rows[j].symbol
	})
	hash := fmt.Sprintf("%x", digest.Sum(nil))
	fmt.Printf("days=%d bars=%d sha256=%s\n", len(rows), n, hash)
	if *apply == "" {
		return nil
	}
	if hash != *apply {
		return fmt.Errorf("清单与预览不一致")
	}
	var check time.Time
	if *quality != "" {
		check, err = time.ParseInLocation(time.DateOnly, *quality, tradecal.Shanghai())
		if err != nil || *quality != rows[0].day || *quality != rows[len(rows)-1].day || n == 0 {
			return fmt.Errorf("质检日期或频率无效")
		}
	}
	dsn := os.Getenv("NT_MARKET_RECOVERY_DSN")
	if dsn == "" {
		return fmt.Errorf("缺少显式维护库地址")
	}
	// 不缓存按空值组合变化的批量 INSERT，避免后端常驻大量不同的预编译计划。
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("无法打开数据库")
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
	cfg.StatementCacheCapacity = 0
	cfg.DescriptionCacheCapacity = 0
	cfg.RuntimeParams["lock_timeout"] = "3s"
	cfg.RuntimeParams["statement_timeout"] = "30s"
	cfg.RuntimeParams["work_mem"] = "4MB"
	cfg.RuntimeParams["max_parallel_workers_per_gather"] = "0"
	cfg.RuntimeParams["idle_in_transaction_session_timeout"] = "15s"
	cfg.RuntimeParams["application_name"] = "nt-market-recovery"
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(10 * time.Second)
	defer db.Close()
	parent, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, 40*time.Minute)
	defer cancel()
	if db.PingContext(ctx) != nil {
		return fmt.Errorf("连接失败")
	}
	repo := data.NewRepo(ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db))))
	limit := data.RecoveryLimit(minutes)
	for i := 0; i < len(rows); {
		j := i + 1
		for j < len(rows) && j < i+limit && rows[j].day == rows[i].day && rows[i].prior == rows[j].prior &&
			(!minutes || rows[j].source == rows[i].source) {
			j++
		}
		batch := make([]data.Recovery, j-i)
		for k, m := range rows[i:j] {
			line := make([]byte, m.size)
			if _, err := file.ReadAt(line, m.offset); err != nil || sha256.Sum256(line) != m.hash {
				return fmt.Errorf("committed=%d: 文件内容已改变", i)
			}
			if err := json.Unmarshal(line, &batch[k]); err != nil {
				return fmt.Errorf("committed=%d: %w", i, err)
			}
		}
		if err := repo.RecoverBatch(ctx, batch); err != nil {
			return fmt.Errorf("committed=%d: %w", i, err)
		}
		if j/300 > i/300 || j == len(rows) {
			fmt.Printf("committed=%d last=%s %s\n", j, rows[j-1].day, rows[j-1].symbol)
		}
		i = j
	}
	if !check.IsZero() {
		if err := repo.CheckMinutes(ctx, check); err != nil {
			return err
		}
		fmt.Println("quality rechecked")
	}
	return nil
}
