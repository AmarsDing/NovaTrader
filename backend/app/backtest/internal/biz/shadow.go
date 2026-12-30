package biz

import (
	"context"
	"fmt"
	"math"
	"time"

	"server/pkg/backtest"
	"server/pkg/tradecal"
)

var shadowHorizons = []int{1, 3, 5}

// ShadowRetBasis 是 ret_t1 当前口径。1：买入次日收盘。旧口径 0 用买入当日收盘，T+1 下当日卖不出，收益拿不到。
const ShadowRetBasis = 1

// SyncShadow 把新研判写入影子表，再为未完成的行补参考价和收益。返回新增和更新的行数。
func (uc *Usecase) SyncShadow(ctx context.Context) (added, updated int, err error) {
	after, err := uc.repo.MaxShadowDecision(ctx)
	if err != nil {
		return 0, 0, err
	}
	for {
		rows, err := uc.repo.NewDecisions(ctx, after, 500)
		if err != nil {
			return added, updated, err
		}
		if len(rows) == 0 {
			break
		}
		if err := uc.repo.InsertShadows(ctx, rows); err != nil {
			return added, updated, err
		}
		added += len(rows)
		after = rows[len(rows)-1].DecisionID
	}
	closed, err := uc.LastClosed()
	if err != nil {
		return added, updated, err
	}
	// 对未到期的行也向前推进。已完成的新口径行不再入队，中断后只重查未完成记录。
	const pageSize = 500
	cursor, failed := 0, 0
	var firstErr error
	for {
		open, err := uc.repo.OpenShadowPage(ctx, cursor, pageSize)
		if err != nil {
			return added, updated, err
		}
		cache := shadowPrices{days: make(map[time.Time][]time.Time), bars: make(map[shadowBarKey][]backtest.DayBar)}
		for _, s := range open {
			if s.ID <= cursor {
				return added, updated, fmt.Errorf("影子重算游标未递增 id=%d", s.ID)
			}
			cursor = s.ID
			changed, err := uc.fillShadowCached(ctx, &s, closed, cache)
			if err != nil {
				if ctx.Err() != nil {
					return added, updated, ctx.Err()
				}
				if failed == 0 {
					firstErr = fmt.Errorf("研判 %d %s: %w", s.DecisionID, s.Symbol, err)
				}
				failed++
				continue
			}
			if changed {
				if err := uc.repo.UpdateShadow(ctx, s); err != nil {
					return added, updated, err
				}
				updated++
			}
		}
		if len(open) < pageSize {
			break
		}
	}
	if failed > 0 {
		return added, updated, fmt.Errorf("影子重算失败 %d 条，首项 %w", failed, firstErr)
	}
	return added, updated, nil
}

// 每页共享相同参考日的日历和证券价格路径。不得跨作业沿用旧行情。
type shadowBarKey struct {
	symbol   string
	from, to time.Time
}
type shadowPrices struct {
	days map[time.Time][]time.Time
	bars map[shadowBarKey][]backtest.DayBar
}

// refDay 是研判之后第一个开盘的交易日：09:30 前的研判用当日，其余用下一交易日。
func refDay(decided time.Time) (time.Time, error) {
	t := decided.In(tradecal.Shanghai())
	d := backtest.Day(t)
	open, err := tradecal.Default.Open(d)
	if err != nil {
		return time.Time{}, err
	}
	if open && t.Hour()*60+t.Minute() < 9*60+30 {
		return d, nil
	}
	n, err := tradecal.Default.NextOpen(d)
	return backtest.Day(n), err
}

// fillShadow 参考日记为第 1 日；ret_t1 取次日起首个有成交的交易日收盘，ret_t3、ret_t5 取第 3、第 5 日。第 N 个交易日停牌时用此前最近的收盘。收益按复权因子折算。
func (uc *Usecase) fillShadow(ctx context.Context, s *Shadow, closed time.Time) (bool, error) {
	return uc.fillShadowCached(ctx, s, closed, shadowPrices{})
}

func (uc *Usecase) fillShadowCached(ctx context.Context, s *Shadow, closed time.Time, cache shadowPrices) (bool, error) {
	changed := false
	if s.RetBasis < ShadowRetBasis && s.RetT1 != nil {
		s.RetT1, changed = nil, true // 旧口径的值先清掉，行情不全时宁可显示没有
	}
	ref := s.RefDate
	if ref == nil {
		d, err := refDay(s.DecidedAt)
		if err != nil {
			return changed, err
		}
		ref = &d
	}
	if ref.After(closed) {
		return changed, nil
	}
	days, found := cache.days[*ref]
	if !found {
		var err error
		days, err = uc.src.TradingDays(ctx, *ref, closed)
		if err != nil {
			return changed, err
		}
		if len(days) > 5 {
			days = days[:5:5]
		}
		if cache.days != nil {
			cache.days[*ref] = days
		}
	}
	if len(days) == 0 {
		return changed, nil
	}
	key := shadowBarKey{s.Symbol, *ref, days[len(days)-1]}
	bars, found := cache.bars[key]
	if !found {
		var err error
		bars, err = uc.repo.DayBars(ctx, key.symbol, key.from, key.to)
		if err != nil {
			return changed, err
		}
		if cache.bars != nil {
			cache.bars[key] = bars
		}
	}
	if len(bars) == 0 || !bars[0].Day.Equal(*ref) {
		return changed, nil
	}
	if s.RefDate == nil {
		s.RefDate, changed = ref, true
	}
	refAdj := adjOf(bars[0])
	if s.RefPrice == nil {
		p := bars[0].Open
		s.RefPrice, changed = &p, true
	}
	retOf := func(b *backtest.DayBar) *float64 {
		if b == nil || *s.RefPrice <= 0 {
			return nil
		}
		r := math.Round((b.Close*adjOf(*b)/(*s.RefPrice*refAdj)-1)*1e6) / 1e6
		return &r
	}
	retAt := func(n int) *float64 {
		if n > len(days) {
			return nil
		}
		target := days[n-1]
		var last *backtest.DayBar
		for i := range bars {
			if !bars[i].Day.After(target) {
				last = &bars[i]
			}
		}
		return retOf(last)
	}
	set := func(dst **float64, n int) {
		if *dst == nil {
			if v := retAt(n); v != nil {
				*dst, changed = v, true
			}
		}
	}
	// 次日停牌也卖不出，顺延到窗口内首个有成交的交易日收盘。
	if s.RetT1 == nil {
		for i := range bars {
			if bars[i].Day.After(*ref) {
				s.RetT1 = retOf(&bars[i])
				changed = changed || s.RetT1 != nil
				break
			}
		}
	}
	// 五日内一直停牌就没有 ret_t1，口径照样标成新的，免得每天重算。
	if (s.RetT1 != nil || len(days) == 5) && s.RetBasis < ShadowRetBasis {
		s.RetBasis, changed = ShadowRetBasis, true
	}
	set(&s.RetT3, 3)
	set(&s.RetT5, 5)
	status := "pending"
	switch {
	case s.RetT5 != nil:
		status = "done"
	case s.RetT1 != nil:
		status = "partial"
	}
	if status != s.Status {
		s.Status, changed = status, true
	}
	return changed, nil
}

func adjOf(b backtest.DayBar) float64 {
	if b.Adj <= 0 {
		return 1
	}
	return b.Adj
}

type HorizonStat struct {
	Horizon   int
	Count     int
	AvgReturn float64
	WinRate   float64
}

type BucketStat struct {
	Bucket string
	Count  int
	Avg    map[int]float64
}

type ShadowStats struct {
	Total     int
	Pending   int
	Horizons  []HorizonStat
	Buckets   []BucketStat
	Monotonic bool
}

var bucketNames = []string{"0-20", "20-40", "40-60", "60-80", "80-100"}

// score100 把 0–1 的置信度换成 0–100。
func score100(v float64) float64 {
	if v <= 1 {
		return v * 100
	}
	return v
}

func (uc *Usecase) ShadowStats(ctx context.Context, f ShadowFilter) (*ShadowStats, error) {
	rows, err := uc.repo.Shadows(ctx, f)
	if err != nil {
		return nil, err
	}
	return shadowStats(rows), nil
}

func shadowStats(rows []Shadow) *ShadowStats {
	out := &ShadowStats{Total: len(rows)}
	type acc struct {
		n    int
		sum  float64
		wins int
	}
	hz := map[int]*acc{}
	bk := make([]map[int]*acc, len(bucketNames))
	bcount := make([]int, len(bucketNames))
	for i := range bk {
		bk[i] = map[int]*acc{}
	}
	for _, r := range rows {
		if r.Status != "done" {
			out.Pending++
		}
		b := -1
		if r.Score != nil {
			b = int(score100(*r.Score) / 20)
			if b > 4 {
				b = 4
			}
			if b < 0 {
				b = 0
			}
			bcount[b]++
		}
		for _, h := range shadowHorizons {
			v := map[int]*float64{1: r.RetT1, 3: r.RetT3, 5: r.RetT5}[h]
			if v == nil {
				continue
			}
			a := hz[h]
			if a == nil {
				a = &acc{}
				hz[h] = a
			}
			a.n++
			a.sum += *v
			if *v > 0 {
				a.wins++
			}
			if b >= 0 {
				ba := bk[b][h]
				if ba == nil {
					ba = &acc{}
					bk[b][h] = ba
				}
				ba.n++
				ba.sum += *v
			}
		}
	}
	for _, h := range shadowHorizons {
		st := HorizonStat{Horizon: h}
		if a := hz[h]; a != nil && a.n > 0 {
			st.Count, st.AvgReturn, st.WinRate = a.n, a.sum/float64(a.n), float64(a.wins)/float64(a.n)
		}
		out.Horizons = append(out.Horizons, st)
	}
	out.Monotonic = true
	prev, seen := 0.0, false
	for i, name := range bucketNames {
		bs := BucketStat{Bucket: name, Count: bcount[i], Avg: map[int]float64{}}
		for _, h := range shadowHorizons {
			if a := bk[i][h]; a != nil && a.n > 0 {
				bs.Avg[h] = a.sum / float64(a.n)
			}
		}
		if a := bk[i][3]; a != nil && a.n > 0 {
			if seen && bs.Avg[3] < prev {
				out.Monotonic = false
			}
			prev, seen = bs.Avg[3], true
		}
		out.Buckets = append(out.Buckets, bs)
	}
	return out
}
