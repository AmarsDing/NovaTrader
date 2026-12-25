package main

import (
	"compress/gzip"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"server/pkg/ashare"
	"server/pkg/factor"
	"server/pkg/tradecal"
)

// 目录里的文件：<年>.csv.gz 与 symbols.csv，字段见数据目录的 SOURCE.md。
type loadOpt struct {
	dir     string
	to      time.Time // 只读到这一天，之后的行不进内存
	primary bool      // 只留除权信息完整的股票
	dropEx  bool      // 除权未知且跌破跌停的当天，前收置缺失
}

type row struct {
	t                        int
	o, h, l, c, pc, amt, lim float64
}

type meta struct {
	Rows, Symbols, Days int
	ExDays              int // 除权未知且疑似送转的行数
	From, To            string
}

const (
	knownRatio = 0.95
	// 最后一根 K 线早于这一天的才算退市；数据本身到 2026-12-24。
	endedBefore = "2026-12-01"
)

func load(opt loadOpt) (*factor.Panel, meta, error) {
	var m meta
	files, err := filepath.Glob(filepath.Join(opt.dir, "20[0-9][0-9].csv.gz"))
	if err != nil || len(files) == 0 {
		return nil, m, fmt.Errorf("no yearly csv.gz under %s (%v)", opt.dir, err)
	}
	sort.Strings(files)
	last, err := lastBars(filepath.Join(opt.dir, "symbols.csv"))
	if err != nil {
		return nil, m, err
	}
	type acc struct {
		rows       []row
		known, all int
	}
	data := map[string]*acc{}
	dayIdx := map[string]int{}
	var days []string
	limit := opt.to.Format("2006-01-02")
	for _, f := range files {
		if filepath.Base(f)[:4] > limit[:4] {
			continue
		}
		err := eachRow(f, func(rec []string, col map[string]int) error {
			d := rec[col["date"]]
			if d > limit {
				return nil
			}
			di, seen := dayIdx[d]
			if !seen {
				di = len(days)
				dayIdx[d] = di
				days = append(days, d)
			}
			num := func(name string) float64 {
				v, err := strconv.ParseFloat(rec[col[name]], 64)
				if err != nil {
					return math.NaN()
				}
				return v
			}
			sym := rec[col["symbol"]]
			a := data[sym]
			if a == nil {
				a = &acc{}
				data[sym] = a
			}
			if len(a.rows) > 0 { // 首根没有前收，不计入比例
				a.all++
				if rec[col["adj_known"]] == "1" {
					a.known++
				}
			}
			r := row{t: di, o: num("open"), h: num("high"), l: num("low"), c: num("close"), pc: num("preclose"), amt: num("amount"), lim: num("limit_pct")}
			if rec[col["ex_suspect"]] == "1" {
				m.ExDays++
				if opt.dropEx {
					r.pc = math.NaN()
				}
			}
			a.rows = append(a.rows, r)
			m.Rows++
			return nil
		})
		if err != nil {
			return nil, m, fmt.Errorf("%s: %w", f, err)
		}
	}
	// 文件按股票排序，日期要重排。
	perm := append([]string(nil), days...)
	sort.Strings(perm)
	pos := make([]int, len(days))
	for i, d := range perm {
		pos[dayIdx[d]] = i
	}
	p := &factor.Panel{AmountEstimated: true, GroupKind: "涨跌幅板块"}
	for _, d := range perm {
		t, err := time.ParseInLocation("2006-01-02", d, tradecal.Shanghai())
		if err != nil {
			return nil, m, err
		}
		p.Days = append(p.Days, t)
	}
	for s, a := range data {
		if opt.primary && float64(a.known) < knownRatio*float64(a.all) || a.all == 0 {
			continue
		}
		p.Symbols = append(p.Symbols, s)
	}
	sort.Strings(p.Symbols)
	N, T := len(p.Symbols), len(p.Days)
	for _, x := range []*factor.Matrix{&p.Open, &p.High, &p.Low, &p.Close, &p.PreClose, &p.Amount, &p.UpLimit, &p.DnLimit} {
		*x = factor.NewMatrix(N, T)
	}
	p.EndIdx = make([]int, N)
	for n, s := range p.Symbols {
		p.EndIdx[n] = -1
		var lim float64
		end := 0
		for _, r := range data[s].rows {
			t := pos[r.t]
			p.Open[n][t], p.High[n][t], p.Low[n][t], p.Close[n][t] = r.o, r.h, r.l, r.c
			p.PreClose[n][t], p.Amount[n][t] = r.pc, r.amt
			lim = r.lim
			end = max(end, t)
			if r.pc > 0 && r.lim > 0 {
				p.UpLimit[n][t], p.DnLimit[n][t] = ashare.Limit(r.pc, r.lim)
			}
		}
		// 退市只在最后一根 K 线落在已读入的区间内时才标记，否则等于提前告知。
		if l := last[s]; l < endedBefore && l < limit {
			p.EndIdx[n] = end
		}
		p.Group = append(p.Group, fmt.Sprintf("%.0f%%", lim*100))
	}
	m.Symbols, m.Days, m.From, m.To = N, T, perm[0], perm[T-1]
	return p, m, p.Check()
}

func lastBars(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	recs, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, r := range recs[1:] {
		out[r[0]] = r[2]
	}
	return out, nil
}

func eachRow(path string, fn func(rec []string, col map[string]int) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	r := csv.NewReader(z)
	r.ReuseRecord = true
	head, err := r.Read()
	if err != nil {
		return err
	}
	col := map[string]int{}
	for i, h := range head {
		col[h] = i
	}
	for _, need := range []string{"symbol", "date", "open", "high", "low", "close", "preclose", "amount", "adj_known", "ex_suspect", "limit_pct"} {
		if _, ok := col[need]; !ok {
			return fmt.Errorf("missing column %s", need)
		}
	}
	for {
		rec, err := r.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := fn(rec, col); err != nil {
			return err
		}
	}
}
