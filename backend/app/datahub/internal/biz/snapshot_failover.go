package biz

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type snapshotResult struct {
	batch             *SnapshotBatch
	source, attempted string
	issues            []Issue
	fresh             int
	err               error
}

// CheckSnapshots 已拒绝重复代码，非名录内的指数不参与计数。
func venueCoverage(items []Snapshot, expected map[string]bool, minimum float64) error {
	if len(expected) == 0 {
		return errors.New("缺少当日证券基数")
	}
	count, ok := map[string]int{}, map[string]int{}
	for sym, present := range expected {
		if !present {
			continue
		}
		if len(sym) < 3 {
			return errors.New("证券代码异常")
		}
		count[sym[len(sym)-2:]]++
	}
	for _, s := range items {
		if expected[s.Symbol] && !s.Stale && s.Last > 0 && !s.Time.IsZero() {
			ok[s.Symbol[len(s.Symbol)-2:]]++
		}
	}
	for venue, n := range count {
		if float64(ok[venue]) < float64(n)*minimum {
			return fmt.Errorf("%s 有效个股不足 %d/%d", venue, ok[venue], n)
		}
	}
	return nil
}

// 每次尝试独立清洗，只有一份完整回报可进入缓存。取消的慢请求没有提交权限。
func (c *Collector) fetchSnapshots(ctx context.Context, rules SnapshotRules, expected map[string]bool) snapshotResult {
	p := c.p
	ds := p.domains[DomainSnapshot]
	if ds == nil || !ds.enabled {
		return snapshotResult{err: fmt.Errorf("datahub: domain snapshot is disabled")}
	}
	ctx = context.WithValue(ctx, domainKey{}, DomainSnapshot)
	applySourceSwitches(ctx, p, p.get)
	applySourceLimits(ctx, p, p.get)
	applyDomainChains(ctx, p, p.get)
	chain := ds.activeChain()
	if len(chain) == 2 && chain[0].state.src.Name() == SourceSina && chain[1].state.src.Name() == SourceTencent && c.opt.SnapshotHedgeAfter > 0 {
		if state, _ := chain[1].breaker.State(); state == StateOpen {
			chain[0].breaker.tryPrimary(c.now())
		}
	}
	run := func(parent context.Context, lo, hi int) (r snapshotResult) {
		rules := rules
		r.batch, r.source, r.err = runEntries(parent, p, DomainSnapshot, RunOptions{Timeout: c.opt.SnapshotTimeout}, chain[lo:hi], lo,
			func(ctx context.Context, s Source) (*SnapshotBatch, error) {
				r.attempted = s.Name()
				b, err := s.(SnapshotSource).Snapshots(ctx, nil)
				return &b, err
			}, func(b *SnapshotBatch) error {
				rules.Now = c.now()
				clean, iss, err := CheckSnapshots(b.Items, rules)
				b.Items = clean
				fresh := freshStocks(clean, expected)
				if err == nil && (fresh < rules.MinCount || len(expected) > 0 && float64(fresh)/float64(len(expected)) < c.opt.CompletenessFail) {
					err = fmt.Errorf("有效个股不足 %d/%d，最少需要 %d", fresh, len(expected), rules.MinCount)
				}
				if err == nil && c.opt.MinVenueCoverage > 0 {
					err = venueCoverage(clean, expected, c.opt.MinVenueCoverage)
				}
				if err != nil {
					check := CheckCompleteness
					var stale *StaleError
					if errors.As(err, &stale) {
						check = CheckStale
					} else if len(clean) == 0 {
						check = CheckEmpty
					}
					iss = append(iss, Issue{Check: check, Severity: "error", Message: err.Error()})
				}
				for i := range iss {
					iss[i].Source = r.attempted
				}
				r.fresh = fresh
				r.issues = append(r.issues, iss...)
				return err
			})
		return
	}
	delay := c.opt.SnapshotHedgeAfter
	if len(chain) < 2 || delay <= 0 || delay >= c.opt.SnapshotTimeout || chain[0].state.src.Name() != SourceSina || chain[1].state.src.Name() != SourceTencent {
		return run(ctx, 0, len(chain))
	}
	// 快源正常时仅发一次。主源超时前给备源完整的分片时间，遇到明确失败立即切换。
	race, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan snapshotResult, 2)
	start := func(i int) { go func() { results <- run(race, i, i+1) }() }
	start(0)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	tick := timer.C
	failures := map[string]string{}
	var issues []Issue
	for n := 0; n < 2; {
		select {
		case <-ctx.Done():
			return snapshotResult{issues: issues, err: ctx.Err()}
		case <-tick:
			tick = nil
			start(1)
		case r := <-results:
			if ctx.Err() != nil {
				return snapshotResult{issues: issues, err: ctx.Err()}
			}
			issues = append(issues, r.issues...)
			if r.err == nil {
				r.issues = issues
				return r
			}
			var se *NoSourceError
			if errors.As(r.err, &se) {
				for k, v := range se.Errors {
					failures[k] = v
				}
			} else if r.attempted != "" {
				failures[r.attempted] = r.err.Error()
			}
			n++
			if tick != nil {
				timer.Stop()
				tick = nil
				start(1)
			}
		}
	}
	r := run(ctx, 2, len(chain))
	r.issues = append(issues, r.issues...)
	var se *NoSourceError
	if errors.As(r.err, &se) {
		for k, v := range failures {
			se.Errors[k] = v
		}
	}
	return r
}

// ObserveSnapshots 供只读采集进程使用，与正式链共用分片、切换和质量判定，
// 不需要数据库、缓存、事件总线或交易服务。调用方负责用当日证券名录建立分母。
func (p *Pipeline) ObserveSnapshots(ctx context.Context, rules SnapshotRules, expected map[string]bool, opts Options) ([]Snapshot, string, int, []Issue, error) {
	if len(expected) == 0 || (!rules.Trading && rules.CloseAt.IsZero()) || rules.Trading && rules.StaleAfter <= 0 {
		return nil, "", 0, nil, fmt.Errorf("缺少证券基数或行情时间约束")
	}
	opts.defaults()
	if rules.MinCount <= 0 {
		rules.MinCount = opts.MinSnapshotCount
	}
	c := Collector{p: p, now: time.Now, opt: opts}
	r := c.fetchSnapshots(ctx, rules, expected)
	if r.err != nil {
		return nil, "", 0, r.issues, r.err
	}
	return r.batch.Items, r.source, r.fresh, r.issues, nil
}
