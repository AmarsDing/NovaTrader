package biz

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"server/pkg/ashare"
	"server/pkg/backtest"
	"server/pkg/tradecal"
)

// 只读挂载的研究日档。首次接入不足一个历史窗口时，可在正式行情起点前预热。
// 数据来自不复权通达信日档，金额为原单精度元，股数按股，价格按分。未包含除权前收。
type shadowManifest struct {
	Format    string    `json:"format"`
	SHA       string    `json:"sha256"`
	SourceSHA string    `json:"source_sha256"`
	First     string    `json:"first_day"`
	Last      string    `json:"last_day"`
	Days      int       `json:"days"`
	Rows      int       `json:"rows"`
	Generated time.Time `json:"generated_at"`
}

func shadowWarmup(ctx context.Context, days []time.Time, live map[string][]backtest.DayBar, now time.Time) (map[string][]backtest.DayBar, string, error) {
	if len(days) == 0 {
		return live, "", nil
	}
	first := time.Time{}
	for s, seq := range live {
		if !ashare.IsAStock(s) || strings.HasSuffix(s, ".BJ") {
			continue
		}
		for _, v := range seq {
			if first.IsZero() || v.Day.Before(first) {
				first = v.Day
			}
		}
	}
	// 不管单股何时开始有记录，所有标的共用同一个起点。不能填正式行情中的断档。
	if first.IsZero() || !backtest.Day(first).After(backtest.Day(days[0])) {
		return live, "", nil
	}
	dir := os.Getenv("NT_FACTOR_SHADOW_HISTORY_DIR")
	if dir == "" {
		dir = "/app/configs/factor-shadow"
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			return live, "", nil
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, "", err
	}
	var m shadowManifest
	if err = json.Unmarshal(raw, &m); err != nil {
		return nil, "", err
	}
	src, err := hex.DecodeString(m.SourceSHA)
	if err != nil || len(src) != sha256.Size || m.Format != "tdx-daily-v1" || m.Rows < 1 || m.Days < 1 || m.Generated.IsZero() || m.Generated.After(now) {
		return nil, "", errors.New("来源、格式、记录数或生成时间无效")
	}
	// 以业务日历为准过滤；只允许来自打分日之前已发布的历史行。
	before := backtest.Day(first)
	valid := map[string]bool{}
	for _, d := range days {
		if backtest.Day(d).Before(before) {
			valid[backtest.Day(d).Format(time.DateOnly)] = true
		}
	}
	f, err := os.Open(filepath.Join(dir, "history.csv.gz"))
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	const maxCompressed = 64 << 20
	data, err := io.ReadAll(io.LimitReader(f, maxCompressed+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxCompressed || fmt.Sprintf("%x", sha256.Sum256(data)) != m.SHA {
		return nil, "", errors.New("日档大小或 SHA256 不符")
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	defer gz.Close()
	limit := &io.LimitedReader{R: gz, N: 256 << 20}
	r := csv.NewReader(limit)
	r.ReuseRecord = true
	r.FieldsPerRecord = 8
	header, err := r.Read()
	if err != nil || strings.Join(header, ",") != "symbol,day,open_fen,high_fen,low_fen,close_fen,shares,amount_yuan" {
		return nil, "", errors.New("日档表头无效")
	}
	merged := make(map[string][]backtest.DayBar, len(live))
	dates := map[string]time.Time{}
	var prevSym, prevDay, lo, hi string
	n, used := 0, 0
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", err
		}
		if n%1024 == 0 && ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		n++
		sym, d := row[0], row[1]
		if n > m.Rows || sym < prevSym || sym == prevSym && d <= prevDay {
			return nil, "", fmt.Errorf("日档第 %d 行重复、乱序或超出清单", n)
		}
		if sym != prevSym && (len(sym) != 9 || !ashare.IsAStock(sym) || sym[6:] != ".SH" && sym[6:] != ".SZ") {
			return nil, "", fmt.Errorf("日档第 %d 行不属于沪深 A 股", n)
		}
		prevSym, prevDay = sym, d
		dt, ok := dates[d]
		if !ok {
			dt, err = time.ParseInLocation(time.DateOnly, d, tradecal.Shanghai())
			if err != nil || !dt.Before(backtest.Day(days[len(days)-1])) || !dt.Before(m.Generated) {
				return nil, "", fmt.Errorf("日档日期 %q 无效或越过评分时点", d)
			}
			dates[d] = dt
		}
		b, err := parseShadowBar(dt, row[2:])
		if err != nil {
			return nil, "", fmt.Errorf("日档第 %d 行: %w", n, err)
		}
		if !valid[d] {
			continue
		}
		merged[sym] = append(merged[sym], b)
		used++
		if lo == "" || d < lo {
			lo = d
		}
		if d > hi {
			hi = d
		}
	}
	if limit.N == 0 || n != m.Rows || len(dates) != m.Days || dates[m.First].IsZero() || dates[m.Last].IsZero() {
		return nil, "", errors.New("日档行数或日期与清单不符")
	}
	for d := range dates {
		if d < m.First || d > m.Last {
			return nil, "", errors.New("日档超出声明范围")
		}
	}
	if used == 0 {
		return live, "", nil
	}
	for s, seq := range live {
		merged[s] = append(merged[s], seq...)
	}
	note := fmt.Sprintf("通达信研究日档 %s 至 %s，%d 根，仅用于打分预热。未提供除权前收。SHA256 %s", lo, hi, used, m.SHA)
	return merged, note, nil
}

func parseShadowBar(d time.Time, fields []string) (backtest.DayBar, error) {
	b := backtest.DayBar{Day: d}
	for i, dst := range []*float64{&b.Open, &b.High, &b.Low, &b.Close} {
		v, err := strconv.ParseUint(fields[i], 10, 32)
		if err != nil || v == 0 {
			return b, errors.New("价格无效")
		}
		*dst = float64(v) / 100
	}
	v, e := strconv.ParseUint(fields[4], 10, 32)
	a, err := strconv.ParseFloat(fields[5], 64)
	// 只给源文件 float32 的存储误差和整元发布误差留余量。
	tolerance := 1 + a*1e-7
	if e != nil || v == 0 || err != nil || a <= 0 || math.IsNaN(a) || math.IsInf(a, 0) || b.Low > min(b.Open, b.Close) || b.High < max(b.Open, b.Close) ||
		a+tolerance < b.Low*float64(v) || a-tolerance > b.High*float64(v) {
		return b, errors.New("量额与价格区间不符")
	}
	b.Volume, b.Amount = int64(v), a
	return b, nil
}
