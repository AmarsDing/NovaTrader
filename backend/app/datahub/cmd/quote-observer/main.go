// quote-observer 是只读行情服务。无账本、券商、数据库、消息总线或交易事件入口。
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"server/app/datahub/internal/biz"
	"server/app/datahub/internal/data"
	"server/pkg/ashare"
	"server/pkg/tradecal"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	_ "time/tzdata"
)

const budget = 5 * time.Second

type list struct {
	date     string
	symbols  []string
	expected map[string]bool
}

func universe(items []biz.Security) (*list, error) {
	a := &list{expected: map[string]bool{}}
	seen := map[string]bool{}
	counts := map[string]int{}
	for _, s := range items {
		if s.AvailableAt == nil || !ashare.IsAStock(s.Symbol) || s.AvailableAt.After(time.Now().Add(time.Second)) {
			return nil, errors.New("invalid security")
		}
		d := s.AvailableAt.In(tradecal.Shanghai()).Format(time.DateOnly)
		if a.date != "" && d != a.date {
			return nil, errors.New("mixed security dates")
		}
		a.date = d
		if seen[s.Symbol] {
			return nil, errors.New("duplicate")
		}
		seen[s.Symbol] = true
		if s.Suspended {
			continue
		}
		counts[s.Symbol[len(s.Symbol)-2:]]++
		a.symbols = append(a.symbols, s.Symbol)
		a.expected[s.Symbol] = true
	}
	if len(a.symbols) < 3000 || counts["BJ"] == 0 || counts["SH"] == 0 || counts["SZ"] == 0 {
		return nil, errors.New("incomplete list")
	}
	sort.Strings(a.symbols)
	return a, nil
}

type stats struct {
	BJPriceOnly                                                int               `json:",omitempty"`
	Failures                                                   map[string]string `json:",omitempty"`
	Minute                                                     *minuteSummary    `json:",omitempty"`
	At                                                         time.Time
	Phase, UniverseDate, Mode, Source, Fault, Error            string
	Expected, Fresh, Closing, Rows, Issues, BJ, Missing, Stale int
	ElapsedMs                                                  int64
	Oldest, Newest                                             time.Time
	Digest                                                     string
	Accepted                                                   bool
	TradingEnabled                                             bool
	Breakers                                                   map[string]string
}
type observer struct {
	minute    minutes
	ctx       context.Context
	current   atomic.Pointer[list]
	latest    atomic.Pointer[stats]
	pipe      *biz.Pipeline
	discovery *data.Sina
	dir       string
}

func plausible(prev, next *list) bool {
	prior, current := map[string]int{}, map[string]int{}
	for _, s := range prev.symbols {
		prior[s[len(s)-2:]]++
	}
	for _, s := range next.symbols {
		current[s[len(s)-2:]]++
	}
	for venue, n := range prior {
		if current[venue]*100 < n*95 {
			return false
		}
	}
	return true
}
func (o *observer) all(ctx context.Context) ([]string, error) { return o.current.Load().symbols, nil }

// 只能在独立的 -verify 进程内模拟失联、慢响应和残包，服务无注入接口。
type probe struct {
	biz.SnapshotSource
	name  string
	fault *atomic.Value
}

func (p probe) Name() string { return p.name }
func (p probe) Snapshots(ctx context.Context, given []string) (biz.SnapshotBatch, error) {
	mode := p.fault.Load().(string)
	if mode == "both" || mode == "down" && p.name == "sina" {
		return biz.SnapshotBatch{}, fmt.Errorf("probe: source offline: %w", context.DeadlineExceeded)
	}
	if p.name == "sina" {
		switch mode {
		case "slow":
			<-ctx.Done()
			return biz.SnapshotBatch{}, ctx.Err()
		case "short":
			given = []string{"600519.SH"}
		}
	}
	b, err := p.SnapshotSource.Snapshots(ctx, given)
	if err == nil && p.name == "sina" && mode == "bj_gap" {
		kept := b.Items[:0]
		lost := 0
		for _, s := range b.Items {
			if len(s.Symbol) > 2 && s.Symbol[len(s.Symbol)-2:] == "BJ" && lost < 200 {
				lost++
				continue
			}
			kept = append(kept, s)
		}
		b.Items = kept
	}
	return b, err
}
func (o *observer) init(fault *atomic.Value, verify bool) {
	opt := data.HTTPOptions{Concurrency: 4, QPS: 8, RequestTimeout: budget}
	o.discovery = data.NewSina(data.HTTPOptions{Concurrency: 3, QPS: 4, RequestTimeout: budget}, o.all)
	tx := opt
	tx.Concurrency = 8
	a, b := data.NewSina(opt, o.all), data.NewTencent(tx, o.all)
	src := []biz.Source{a, b}
	if verify {
		src = []biz.Source{probe{a, "sina", fault}, probe{b, "tencent", fault}}
	}
	cfg := biz.SourceConfig{Enabled: true, Timeout: budget}
	cooldown := time.Minute

	p, w := biz.NewPipeline(biz.Config{AllowUnofficial: true, Sources: map[string]biz.SourceConfig{"sina": cfg, "tencent": {Enabled: true, Timeout: 7 * time.Second}}, Domains: map[string]biz.DomainConfig{biz.DomainSnapshot: {Enabled: true, Sources: []string{"sina", "tencent"}}}, BreakerFailures: 3, BreakerCooldown: cooldown}, src, nil)
	if len(w) > 0 {
		log.Fatal(w)
	}
	o.pipe = p
}
func (o *observer) round(ctx context.Context, mode string) stats {
	now := time.Now().In(tradecal.Shanghai())
	u := o.current.Load()
	sess, err := tradecal.Default.SessionAt(now)
	st := stats{At: now, Phase: string(sess.Phase), Expected: len(u.symbols), UniverseDate: u.date, Mode: "waiting", Fault: mode}
	if err != nil {
		st.Error = "calendar"
		return st
	}

	rules := biz.SnapshotRules{Now: now, Trading: biz.InQuoteSession(sess), StaleAfter: 10 * time.Second, MinCount: 3000}
	if rules.Trading {
		st.Mode = "session"
	} else if now.Hour() >= 15 {
		ok, err := tradecal.Default.Open(now)
		if err != nil || !ok {
			return st
		}
		rules.CloseAt = time.Date(now.Year(), now.Month(), now.Day(), 15, 0, 0, 0, now.Location())
		st.Mode = "close"
	} else {
		return st
	}
	if u.date != now.Format(time.DateOnly) {
		st.Error = "universe_date"
		return st
	}
	ctx, cancel := context.WithTimeout(ctx, 9600*time.Millisecond)
	defer cancel()
	items, source, fresh, issues, e := o.pipe.ObserveSnapshots(ctx, rules, u.expected, biz.Options{SnapshotTimeout: 7 * time.Second, SnapshotHedgeAfter: 2450 * time.Millisecond, CompletenessFail: .95, MinVenueCoverage: .95})
	st.ElapsedMs = time.Since(now).Milliseconds()
	st.Breakers = map[string]string{}
	for _, h := range o.pipe.Health() {
		st.Breakers[h.Source] = h.State
	}
	st.Issues = len(issues)
	st.Source = source
	if rules.Trading {
		st.Fresh = fresh
	} else {
		st.Closing = fresh
	}
	st.Rows = len(items)
	if e != nil {
		st.Error = fmt.Sprintf("%T", e)
		var se *biz.NoSourceError
		if errors.As(e, &se) {
			st.Failures = map[string]string{}
			for key, reason := range se.Errors {
				switch {
				case strings.Contains(reason, "deadline exceeded") || strings.Contains(reason, "timeout"):
					st.Failures[key] = "timeout"
				case strings.Contains(reason, "断路"):
					st.Failures[key] = "circuit_open"
				case strings.Contains(reason, "429") || strings.Contains(reason, "403"):
					st.Failures[key] = "refused"
				default:
					st.Failures[key] = "quality_or_transport"
				}
			}
		}
		return st
	}
	seen := 0
	received := time.Now().In(now.Location())
	for i := range items {
		items[i].AsOf = received
		items[i].Source = source
		s := items[i]
		if !u.expected[s.Symbol] {
			continue
		}
		seen++
		if s.Stale || s.Last <= 0 {
			st.Stale++
			continue
		}
		if s.Symbol[len(s.Symbol)-2:] == "BJ" {
			st.BJ++
			if st.Mode == "close" && source == biz.SourceTencent {
				st.BJPriceOnly++
			}
		}
		if st.Oldest.IsZero() || s.Time.Before(st.Oldest) {
			st.Oldest = s.Time
		}
		if s.Time.After(st.Newest) {
			st.Newest = s.Time
		}
	}
	st.Missing = st.Expected - seen
	raw, err := json.Marshal(items)
	if err != nil || len(raw) == 0 || fresh == 0 {
		st.Error = "serialization"
		return st
	}
	st.Digest = fmt.Sprintf("%x", sha256.Sum256(raw))
	st.Accepted = true
	if o.dir != "" {
		if rules.Trading {
			if err := archive(o.dir, st, items); err != nil {
				st.Accepted = false
				st.Error = "archive"
				return st
			}
		}
		if err := publish(filepath.Join(o.dir, "latest.json"), raw); err != nil {
			st.Accepted = false
			st.Error = "snapshot_write"
		} else if !rules.Trading {
			o.minute.start(o.ctx, o.dir, st, u, items)
		}
	}
	return st
}
func publish(name string, b []byte) error {
	if err := os.WriteFile(name+".next", b, 0600); err != nil {
		return err
	}
	return os.Rename(name+".next", name)
}
func (o *observer) record(s stats) {
	s.Minute = o.minute.latest.Load()
	if o.dir != "" && !s.Accepted {
		if err := publish(filepath.Join(o.dir, "latest.json"), []byte("[]")); err != nil {
			log.Fatal(err)
		}
	}
	a, _ := json.Marshal(s)
	if o.dir != "" {
		if err := publish(filepath.Join(o.dir, "status.json"), a); err != nil {
			log.Fatal(err)
		}
	}
	o.latest.Store(&s)
	fmt.Println(string(a))
}
func (o *observer) serve(ctx context.Context) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		s := o.latest.Load()
		sess, err := tradecal.Default.SessionAt(time.Now().In(tradecal.Shanghai()))
		if err != nil || s == nil || biz.InQuoteSession(sess) && s.Mode != "session" || time.Since(s.At) > 90*time.Second || s.Mode == "session" && (!s.Accepted || time.Since(s.At) > 12*time.Second) || s.Error != "" {
			http.Error(w, "unavailable", 503)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(o.latest.Load())
	})
	srv := &http.Server{Addr: "127.0.0.1:9447", Handler: mux, ReadHeaderTimeout: 2 * time.Second, WriteTimeout: 3 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
func main() {
	seed := flag.String("universe", "/etc/quotes/universe.json", "核准的证券名录")
	verify := flag.Bool("verify", false, "隔离探测，禁止写行情目录")
	dir := flag.String("state", "/var/lib/quotes", "只读行情与盘中证据")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	buf, err := os.ReadFile(*seed)
	if err != nil {
		log.Fatal(err)
	}
	var items []biz.Security
	if err := json.Unmarshal(buf, &items); err != nil {
		log.Fatal(err)
	}
	u, err := universe(items)
	if err != nil {
		log.Fatal(err)
	}
	o := observer{ctx: ctx}
	o.current.Store(u)
	var fault atomic.Value
	fault.Store("")
	o.init(&fault, *verify)
	if *verify {
		if u.date != time.Now().In(tradecal.Shanghai()).Format(time.DateOnly) {
			cc, cancel := context.WithTimeout(ctx, 55*time.Second)
			securities, err := o.discovery.Securities(cc)
			cancel()
			if err != nil {
				log.Fatal(err)
			}
			u, err = universe(securities)
			if err != nil {
				log.Fatal(err)
			}
			o.current.Store(u)
		}
		failed := false
		sequence := []string{"", "bj_gap", "", "short", "down", "down", "down", "down"}
		for range 21 {
			sequence = append(sequence, "")
		}
		sequence = append(sequence, "slow", "both", "", "short", "slow", "down", "")
		var sawOpen, sawRecovery bool
		for _, f := range sequence {
			fault.Store(f)
			s := o.round(ctx, f)
			o.record(s)
			if s.Breakers[biz.SourceSina] == "open" {
				sawOpen = true
			}
			if sawOpen && s.Source == biz.SourceSina && s.Breakers[biz.SourceSina] == "closed" {
				sawRecovery = true
			}
			if s.Mode == "waiting" || (f == "both") == s.Accepted || s.Accepted && f != "" && s.Source != "tencent" {
				failed = true
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(max(100*time.Millisecond, 3*time.Second-time.Since(s.At))):
			}
		}
		if failed || !sawOpen || !sawRecovery {
			os.Exit(2)
		}
		return
	}
	o.dir = *dir
	if err := os.MkdirAll(o.dir, 0700); err != nil {
		log.Fatal(err)
	}
	go o.serve(ctx)
	var next time.Time
	for ctx.Err() == nil {
		now := time.Now().In(tradecal.Shanghai())
		if o.current.Load().date != now.Format(time.DateOnly) && now.Hour()*60+now.Minute() >= 555 && now.After(next) {
			if open, _ := tradecal.Default.Open(now); open {
				cc, cancel := context.WithTimeout(ctx, 55*time.Second)
				list, err := o.discovery.Securities(cc)
				cancel()
				if err == nil {
					if nu, e := universe(list); e == nil && nu.date == now.Format(time.DateOnly) && plausible(o.current.Load(), nu) {
						o.current.Store(nu)
					}
				}
				next = time.Now().Add(time.Minute)
			}
		}
		st := o.round(ctx, "")
		o.record(st)
		wait := time.Minute
		if st.Mode == "session" {
			wait = max(100*time.Millisecond, 3*time.Second-time.Since(st.At))
		} else if st.Mode == "waiting" {
			wait = 15 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
