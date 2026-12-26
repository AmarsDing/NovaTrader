package data

import (
	"context"
	"strings"
	"time"

	"server/app/trade/internal/biz"
	"server/ent"
	"server/ent/humanoverridelog"
	"server/ent/marketdata"
	"server/ent/stockbasic"
	"server/pkg/tradecal"
)

var _ biz.OverrideLedgerStore = (*Repo)(nil)

func (r *Repo) ListLedgerPending(ctx context.Context, before time.Time, limit int) ([]biz.OverrideLogEntry, error) {
	rows, err := r.clientFor(ctx).HumanOverrideLog.Query().
		Where(humanoverridelog.TargetTypeEQ("signal"), humanoverridelog.LedgerSettledAtIsNil(), humanoverridelog.CreatedAtLTE(before)).
		Order(ent.Asc(humanoverridelog.FieldCreatedAt)).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.OverrideLogEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, overrideLogFrom(row))
	}
	return out, nil
}

// SaveLedger 只写还没结算的行：账本一经结算不再改写。
func (r *Repo) SaveLedger(ctx context.Context, id int, result map[string]any, at time.Time) error {
	return r.clientFor(ctx).HumanOverrideLog.Update().
		Where(humanoverridelog.ID(id), humanoverridelog.LedgerSettledAtIsNil()).
		SetLedgerJSON(result).SetLedgerSettledAt(at).Exec(ctx)
}

// LedgerMarket 取建议当日的分钟线，以及建议当日到 until 的日线（最多约两个月）。
func (r *Repo) LedgerMarket(ctx context.Context, symbol string, decidedAt, until time.Time) (biz.LedgerMarket, error) {
	var out biz.LedgerMarket
	loc := tradecal.Shanghai()
	d := decidedAt.In(loc)
	day := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
	if limit := day.AddDate(0, 2, 0); until.After(limit) {
		until = limit
	}
	load := func(freq string, from, to time.Time) ([]biz.LedgerBar, error) {
		rows, err := r.clientFor(ctx).MarketData.Query().
			Where(marketdata.SymbolEQ(symbol), marketdata.FreqEQ(freq), marketdata.BarTimeGTE(from), marketdata.BarTimeLT(to)).
			Order(ent.Asc(marketdata.FieldBarTime)).All(ctx)
		if err != nil {
			return nil, err
		}
		bars := make([]biz.LedgerBar, 0, len(rows))
		for _, b := range rows {
			if b.Open == nil || b.High == nil || b.Low == nil || b.Close == nil || b.Volume == nil {
				continue
			}
			bar := biz.LedgerBar{At: b.BarTime, Open: *b.Open, High: *b.High, Low: *b.Low, Close: *b.Close, Volume: *b.Volume, Adj: b.AdjFactor}
			if b.PreClose != nil {
				bar.Pre = *b.PreClose
			}
			bars = append(bars, bar)
		}
		return bars, nil
	}
	var err error
	if out.Minute, err = load("1m", day, day.AddDate(0, 0, 1)); err != nil {
		return out, err
	}
	if out.Daily, err = load("1d", day, until.Add(time.Second)); err != nil {
		return out, err
	}
	basic, err := r.clientFor(ctx).StockBasic.Query().Where(stockbasic.StockCodeEQ(symbol)).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return out, err
	}
	if basic != nil {
		out.ST = strings.Contains(strings.ToUpper(basic.StockName), "ST")
	}
	return out, nil
}
