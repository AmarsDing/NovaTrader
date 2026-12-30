package main

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"server/app/datahub/internal/biz"
	"server/app/datahub/internal/data"
	"server/pkg/tradecal"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type minuteSummary struct {
	Date                                          string
	Phase                                         string
	Expected, Received, Matched, Rejected, Failed int
	At                                            time.Time
}
type minuteRecord struct {
	Symbol, Hash, Error string
	At                  time.Time
	Bars                int
	Raw                 []byte
	Ref                 biz.Bar
}
type minuteSource interface {
	BJMinuteEvidence(context.Context, string) ([]byte, error)
}
type minutes struct {
	running atomic.Bool
	next    time.Time
	latest  atomic.Pointer[minuteSummary]
}

func (m *minutes) start(ctx context.Context, dir string, st stats, u *list, items []biz.Snapshot) {
	if m.running.Load() || st.Mode != "close" || st.Source != biz.SourceSina || !st.Accepted || st.At.Hour()*60+st.At.Minute() < 930 || st.At.Before(m.next) {
		return
	}
	now := st.At
	date := now.Format(time.DateOnly)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, tradecal.Shanghai())
	name := filepath.Join(dir, "minute-"+date)
	var done minuteSummary
	if raw, err := os.ReadFile(name + ".json"); err == nil && json.Unmarshal(raw, &done) == nil && done.Date == date && done.Phase == "archived" {
		if f, e := os.Stat(name + ".jsonl.gz"); e == nil && f.Size() > 0 {
			m.latest.Store(&done)
			return
		}
	}
	refs := make([]biz.Bar, 0, st.BJ)
	for _, s := range items {
		if u.expected[s.Symbol] && strings.HasSuffix(s.Symbol, ".BJ") && !s.Stale && s.Last > 0 && !s.Time.Before(day.Add(15*time.Hour)) {
			refs = append(refs, biz.Bar{Symbol: s.Symbol, Time: day, Freq: "1d", Open: s.Open, High: s.High, Low: s.Low, Close: s.Last, Volume: s.Volume, Amount: s.Amount})
			refs[len(refs)-1].AvailableAt = &s.Time
			refs[len(refs)-1].Evidence = "sina:hq:close"
		}
	}
	expected := 0
	for _, sym := range u.symbols {
		if strings.HasSuffix(sym, ".BJ") {
			expected++
		}
	}
	if expected == 0 || len(refs) != expected {
		return
	}
	m.next = now.Add(30 * time.Minute)
	m.running.Store(true)
	m.latest.Store(&minuteSummary{At: now, Phase: "fetching", Date: date, Expected: expected})
	go func() {
		defer m.running.Store(false)
		cc, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		src := data.NewSina(data.HTTPOptions{Concurrency: 3, QPS: 4, RequestTimeout: 8 * time.Second}, nil)
		result, err := saveMinutes(cc, src, refs, name, date)
		if err != nil {
			result.Phase = "write_failed"
			log.Printf("minute archive: %v", err)
		}
		m.latest.Store(&result)
	}()
}

// 一次最多保留三份原始响应在请求队列中，写临时文件，完整关闭后才替换。
// 当天复试若收到更少回报，保留覆盖更全的旧档案。
func saveMinutes(ctx context.Context, src minuteSource, refs []biz.Bar, name, date string) (minuteSummary, error) {
	summary := minuteSummary{Date: date, Expected: len(refs), Phase: "partial"}
	file, err := os.OpenFile(name+".next", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return summary, err
	}
	defer file.Close()
	w := gzip.NewWriter(file)
	enc := json.NewEncoder(w)
	jobs := make(chan biz.Bar)
	out := make(chan minuteRecord)
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	var group sync.WaitGroup
	for range 3 {
		group.Add(1)
		go func() {
			defer group.Done()
			for r := range jobs {
				raw, err := src.BJMinuteEvidence(work, r.Symbol)
				item := minuteRecord{Symbol: r.Symbol, At: time.Now().In(tradecal.Shanghai()), Ref: r}
				if err != nil {
					item.Error = "request"
					if strings.Contains(err.Error(), "429") || strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "401") {
						cancel()
					}
				} else {
					item.Raw = raw
					item.Hash = fmt.Sprintf("%x", sha256.Sum256(raw))
					rows, e := data.ParseSinaSession(raw, r)
					if e != nil {
						item.Error = "validation"
					} else {
						item.Bars = len(rows)
					}
				}
				select {
				case <-work.Done():
					return
				case out <- item:
				}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, ref := range refs {
			select {
			case <-work.Done():
				return
			case jobs <- ref:
			}
		}
	}()
	go func() { group.Wait(); close(out) }()
	for item := range out {
		if item.Error != "request" {
			summary.Received++
			if item.Error != "" {
				summary.Rejected++
			} else {
				summary.Matched++
			}
		}
		if err := enc.Encode(item); err != nil {
			return summary, err
		}
	}
	summary.At = time.Now().In(tradecal.Shanghai())
	summary.Failed = summary.Expected - summary.Received
	if err := w.Close(); err != nil {
		return summary, err
	}
	if err := file.Sync(); err != nil {
		return summary, err
	}
	if err := file.Close(); err != nil {
		return summary, err
	}
	if ctx.Err() != nil {
		return summary, ctx.Err()
	}
	var old minuteSummary
	if raw, e := os.ReadFile(name + ".json"); e == nil && json.Unmarshal(raw, &old) == nil && old.Received > summary.Received {
		if f, e := os.Stat(name + ".jsonl.gz"); e == nil && f.Size() > 0 {
			return old, nil
		}
	}
	if err := os.Rename(name+".next", name+".jsonl.gz"); err != nil {
		return summary, err
	}
	if summary.Failed == 0 {
		summary.Phase = "archived"
	}
	b, err := json.Marshal(summary)
	if err != nil {
		return summary, err
	}
	if err := publish(name+".json", b); err != nil {
		return summary, err
	}
	entries, err := os.ReadDir(filepath.Dir(name))
	if err != nil {
		return summary, err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		for _, suffix := range []string{".jsonl.gz", ".json", ".next"} {
			d, e := time.ParseInLocation("minute-2006-01-02"+suffix, entry.Name(), tradecal.Shanghai())
			if e == nil && d.Before(summary.At.AddDate(0, 0, -45).Truncate(24*time.Hour)) {
				if err := os.Remove(filepath.Join(filepath.Dir(name), entry.Name())); err != nil {
					return summary, err
				}
			}
		}
	}
	return summary, nil
}
