package biz

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"server/pkg/market"
)

// 只记录读库参数，不构造行情或因子值。
type factorReadProbe struct {
	Repo
	day, cutoff time.Time
	kind        string
	symbols     []string
}

func (p *factorReadProbe) FactorsAt(ctx context.Context, day time.Time, kind string, cutoff time.Time, symbols []string) ([]FactorRecord, error) {
	p.day, p.cutoff, p.kind, p.symbols = day, cutoff, kind, symbols
	return nil, ctx.Err()
}

func TestFactorsCrossEmptyLiveReadsSameDay(t *testing.T) {
	day := market.DateOf(time.Now())
	symbols := []string{"300521.SZ", "688244.SH"}
	for _, tc := range []struct {
		name, kind string
		asOf       time.Time
	}{
		{"all", "", time.Time{}},
		{"intraday", KindIntraday, time.Time{}},
		{"explicit cutoff", "", day},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &factorReadProbe{}
			u := &Usecase{repo: repo, engine: market.NewEngine(day, market.EngineConfig{})}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			start := time.Now()
			_, err := u.FactorsCross(ctx, day, tc.asOf, tc.kind, symbols, nil)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected read error to propagate, got %v", err)
			}
			if !repo.day.Equal(day) || repo.kind != tc.kind || !slices.Equal(repo.symbols, symbols) {
				t.Fatalf("read changed scope: day=%v kind=%q symbols=%v", repo.day, repo.kind, repo.symbols)
			}
			if tc.asOf.IsZero() {
				if repo.cutoff.Before(start) || repo.cutoff.After(time.Now()) {
					t.Fatalf("cutoff outside request: %v", repo.cutoff)
				}
			} else if !repo.cutoff.Equal(tc.asOf) {
				t.Fatalf("explicit cutoff changed from %v to %v", tc.asOf, repo.cutoff)
			}
		})
	}
}
