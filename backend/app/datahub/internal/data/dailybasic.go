package data

import (
	"context"
	"math"
	"time"

	"server/app/datahub/internal/biz"
	"server/ent"
	"server/ent/stockdailybasic"
)

// basicPublishHour 是事后补采时推定的可得时刻：Tushare 文档写明当日 15–17 点更新。
const basicPublishHour = 17

// AppendDailyBasics 只追加。首次写入按发布规则或实际收到时刻记 available_at；
// 之后内容变了，那是新知道的事，available_at 只能记本次收到的时刻。
func (r *Repo) AppendDailyBasics(ctx context.Context, d time.Time, items []biz.DailyBasic, source string, at time.Time, rd biz.Ready) (int, error) {
	d = day(d)
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		old, err := tx.StockDailyBasic.Query().
			Where(stockdailybasic.TradeDate(d), stockdailybasic.Source(source)).
			Order(stockdailybasic.ByAvailableAt()).All(ctx)
		if err != nil {
			return 0, err
		}
		latest := make(map[string]*ent.StockDailyBasic, len(old))
		for _, o := range old {
			latest[o.Symbol] = o
		}
		first, inferred := at, false
		if publish := d.Add(basicPublishHour * time.Hour); !day(at).Equal(d) {
			first, inferred = publish, true
		}
		bulk := make([]*ent.StockDailyBasicCreate, 0, len(items))
		seen := make(map[string]bool, len(items))
		for _, b := range items {
			if seen[b.Symbol] {
				continue
			}
			seen[b.Symbol] = true
			avail, inf := first, inferred
			if o := latest[b.Symbol]; o != nil {
				if sameBasic(o, b) {
					continue
				}
				avail, inf = at, false
			}
			bulk = append(bulk, tx.StockDailyBasic.Create().
				SetTradeDate(d).SetSymbol(b.Symbol).
				SetNillableTurnover(b.Turnover).SetNillableTurnoverFree(b.TurnoverFree).
				SetNillableTotalShare(b.TotalShare).SetNillableFloatShare(b.FloatShare).SetNillableFreeShare(b.FreeShare).
				SetNillableTotalMv(b.TotalMv).SetNillableCircMv(b.CircMv).
				SetAvailableAt(avail).SetAvailableInferred(inf).SetCollectedAt(at).SetSource(source))
		}
		err = chunks(bulk, func(part []*ent.StockDailyBasicCreate) error {
			return tx.StockDailyBasic.CreateBulk(part...).Exec(ctx)
		})
		return len(bulk), err
	})
}

// sameBasic 按入库精度比较，避免 numeric 四舍五入后每次都被当成变化。
func sameBasic(o *ent.StockDailyBasic, b biz.DailyBasic) bool {
	f := func(x, y *float64, tol float64) bool {
		if x == nil || y == nil {
			return x == y
		}
		return math.Abs(*x-*y) <= tol
	}
	n := func(x, y *int64) bool {
		if x == nil || y == nil {
			return x == y
		}
		return *x == *y
	}
	return f(o.Turnover, b.Turnover, 1e-6) && f(o.TurnoverFree, b.TurnoverFree, 1e-6) &&
		n(o.TotalShare, b.TotalShare) && n(o.FloatShare, b.FloatShare) && n(o.FreeShare, b.FreeShare) &&
		f(o.TotalMv, b.TotalMv, 0.01) && f(o.CircMv, b.CircMv, 0.01)
}
