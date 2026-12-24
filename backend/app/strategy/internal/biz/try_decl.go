package biz

import (
	"context"
	"fmt"
	"sort"
	"time"

	"server/pkg/rules"
	"server/pkg/rules/decl"
)

// DeclHit 是试扫命中的一只票。
type DeclHit struct {
	Symbol string
	Name   string
	Score  float64
	Entry  *float64
}

// DeclTry 是一次试扫的结果。
type DeclTry struct {
	Name     string
	Title    string
	Universe int
	Matched  int
	Hits     []DeclHit
}

const declTryMaxHits = 50

// TryDecl 用一份声明式规则在当前股池上试扫（业务深度方案第三期「一句话选股」）：
// 只求值、不出信号、不写候选池、不过 AI，结果仅供人看。规则先过 decl.Parse 白名单校验，
// 不合法直接报错（带路径），绝不半执行。股池：给了 symbols 就用它们，否则用今天的盘前池，
// full=true 用全市场。
func (uc *Usecase) TryDecl(ctx context.Context, code []byte, symbols []string, full bool, now time.Time) (*DeclTry, error) {
	def, err := decl.Parse(code)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	st, err := def.Strategy(rules.LoadPrice(nil))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	pool := PoolIntraday
	if full {
		pool = PoolPre
	}
	snaps, err := uc.snapshots(ctx, ScanRequest{Pool: pool, Full: full, Symbols: symbols, AsOf: now}, tradeDay(now))
	if err != nil {
		return nil, err
	}
	out := &DeclTry{Name: def.Name, Title: def.Title, Universe: len(snaps)}
	for _, s := range snaps {
		if s.ST || s.Suspended || !st.Filter(ctx, s) {
			continue
		}
		out.Matched++
		hit := DeclHit{Symbol: s.Symbol, Name: s.Name, Score: st.Score(ctx, s)}
		if plan, ok := st.EntryPlan(ctx, s); ok && plan.Price > 0 {
			v := plan.Price
			hit.Entry = &v
		}
		out.Hits = append(out.Hits, hit)
	}
	sort.SliceStable(out.Hits, func(i, j int) bool { return out.Hits[i].Score > out.Hits[j].Score })
	if len(out.Hits) > declTryMaxHits {
		out.Hits = out.Hits[:declTryMaxHits]
	}
	return out, nil
}
