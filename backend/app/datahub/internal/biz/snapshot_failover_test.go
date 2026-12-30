package biz

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

type quoteTestLink struct {
	key  string
	poll func(context.Context) (SnapshotBatch, error)
}

func (s quoteTestLink) Name() string { return s.key }
func (s quoteTestLink) Snapshots(ctx context.Context, _ []string) (SnapshotBatch, error) {
	return s.poll(ctx)
}

func TestVenueLossTriggersBackupDespiteMarketCoverage(t *testing.T) {
	now := time.Now()
	var full []Snapshot
	expected := map[string]bool{}
	for i := 1; i <= 25; i++ {
		sym := fmt.Sprintf("600%03d.SH", i)
		if i == 25 {
			sym = "920123.BJ"
		}
		full = append(full, Snapshot{Symbol: sym, Time: now, Last: 10})
		expected[sym] = true
	}
	a := quoteTestLink{SourceSina, func(context.Context) (SnapshotBatch, error) { return SnapshotBatch{Items: full[:24]}, nil }}
	b := quoteTestLink{SourceTencent, func(context.Context) (SnapshotBatch, error) { return SnapshotBatch{Items: full}, nil }}
	p := testPipe(t, []Source{a, b}, a.key, b.key)
	rows, src, n, issues, e := p.ObserveSnapshots(context.Background(), SnapshotRules{Trading: true, StaleAfter: 10 * time.Second, MinCount: 1}, expected, Options{CompletenessFail: .95, MinVenueCoverage: .95, SnapshotHedgeAfter: time.Second})
	if e != nil || len(rows) != 25 || src != SourceTencent || n != 25 || len(issues) == 0 || issues[0].Source != SourceSina {
		t.Fatalf("%d %s %d %v %v", len(rows), src, n, issues, e)
	}
}

func TestHedgeCancelsSlowLinkAndRejectsInvalidTimes(t *testing.T) {
	canceled := make(chan struct{})
	a := quoteTestLink{SourceSina, func(ctx context.Context) (SnapshotBatch, error) {
		<-ctx.Done()
		close(canceled)
		return SnapshotBatch{}, ctx.Err()
	}}
	b := quoteTestLink{SourceTencent, func(context.Context) (SnapshotBatch, error) {
		return SnapshotBatch{Items: []Snapshot{{Time: time.Now(), Symbol: "920123.BJ", Last: 1}}}, nil
	}}
	p := testPipe(t, []Source{a, b}, a.key, b.key)
	want := map[string]bool{"920123.BJ": true}
	opts := Options{SnapshotTimeout: 900 * time.Millisecond, SnapshotHedgeAfter: 10 * time.Millisecond, MinVenueCoverage: .95}
	rules := SnapshotRules{Trading: true, StaleAfter: 10 * time.Second, MinCount: 1}
	_, src, n, _, e := p.ObserveSnapshots(context.Background(), rules, want, opts)
	if e != nil || src != SourceTencent || n != 1 {
		t.Fatal(e, src, n)
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("pending primary")
	}
	for _, offset := range []time.Duration{2 * time.Second, -12 * time.Second} {
		b.poll = func(context.Context) (SnapshotBatch, error) {
			return SnapshotBatch{Items: []Snapshot{{Time: time.Now().Add(offset), Symbol: "920123.BJ", Last: 1}}}, nil
		}
		a.poll = func(context.Context) (SnapshotBatch, error) { return SnapshotBatch{}, errors.New("link lost") }
		p = testPipe(t, []Source{a, b}, a.key, b.key)
		if rows, _, _, _, e := p.ObserveSnapshots(context.Background(), rules, want, opts); e == nil || len(rows) > 0 {
			t.Fatal(offset)
		}
	}
}

func TestOnlyOneEarlyPrimaryAfterDoubleOutage(t *testing.T) {
	now := time.Now()
	b := NewBreaker(1, time.Minute)
	b.record(false, now, true)
	b.tryPrimary(now.Add(5 * time.Second))
	if b.Allow(now.Add(5 * time.Second)) {
		t.Fatal("early probe")
	}
	b.tryPrimary(now.Add(6 * time.Second))
	if !b.Allow(now.Add(6*time.Second)) || b.Allow(now.Add(6*time.Second)) {
		t.Fatal("allow exactly one")
	}
	b.record(false, now.Add(6*time.Second), true)
	b.tryPrimary(now.Add(12 * time.Second))
	if b.Allow(now.Add(12 * time.Second)) {
		t.Fatal("repeated probe")
	}
	other := NewBreaker(1, time.Minute)
	other.Record(false, now)
	other.tryPrimary(now.Add(10 * time.Second))
	if other.Allow(now.Add(10 * time.Second)) {
		t.Fatal("shortened non-timeout cooldown")
	}
}
