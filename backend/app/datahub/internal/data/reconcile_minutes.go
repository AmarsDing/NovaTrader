package data

import (
	"context"
	"fmt"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	"server/app/datahub/internal/biz"
	"server/ent"
	"server/ent/marketdata"
	"server/pkg/market"
	"server/pkg/tradecal"
)

// 写入前按已入库的日线再次核平。若当天日线尚未就绪、被纠正或已有其他权威分钟源，整批回滚。
// 价格行和无成交格分两种固定列集合写，避免为每种缺失组合缓存不同的预编译语句。
func writeReconciledMinutes(ctx context.Context, tx *ent.Tx, bars []biz.Bar) (int, error) {
	if len(bars) == 0 {
		return 0, fmt.Errorf("分钟批次为空")
	}
	date := day(bars[0].Time)
	bySym := map[string][][]float64{}
	times := map[string]map[int]bool{}
	var symbols []string
	for _, b := range bars {
		slot, ok := market.Slot(b.Time)
		if !ok || !slot.Equal(b.Time) || !day(b.Time).Equal(date) || b.Freq != "1m" {
			return 0, fmt.Errorf("日期频率或分钟时点不一致 %s", b.Symbol)
		}
		if times[b.Symbol] == nil {
			times[b.Symbol] = map[int]bool{}
			symbols = append(symbols, b.Symbol)
		}
		k := market.SlotIndex(b.Time) - 1
		if times[b.Symbol][k] {
			return 0, fmt.Errorf("分钟重复 %s", b.Symbol)
		}
		times[b.Symbol][k] = true
		bySym[b.Symbol] = append(bySym[b.Symbol], []float64{float64(k), b.Open, b.High, b.Low, b.Close, float64(b.Volume), b.Amount})
	}
	rows, err := tx.MarketData.Query().Where(marketdata.SymbolIn(symbols...), marketdata.FreqEQ("1d"), marketdata.BarTimeEQ(date)).ForShare().All(ctx)
	if err != nil {
		return 0, err
	}
	if len(rows) != len(symbols) {
		return 0, fmt.Errorf("分钟对应日线不齐，拒绝覆盖")
	}
	factor := map[string]float64{}
	for _, d := range rows {
		if d.AdjFactor <= 0 || d.Source == "market_partial" || d.Source == "tdx_bj_total" {
			return 0, fmt.Errorf("日线不能作为分钟验证依据 %s", d.Symbol)
		}
		p := []float64{deref(d.Open), deref(d.High), deref(d.Low), deref(d.Close), float64(derefInt(d.Volume)), deref(d.Amount)}
		if err := market.CheckSession(p, bySym[d.Symbol]); err != nil {
			return 0, fmt.Errorf("%s: %w", d.Symbol, err)
		}
		factor[d.Symbol] = d.AdjFactor
	}
	existing, err := tx.MarketData.Query().Where(marketdata.SymbolIn(symbols...), marketdata.FreqEQ("1m"), marketdata.BarTimeGTE(date), marketdata.BarTimeLT(date.AddDate(0, 0, 1)), marketdata.SourceNotIn("sina_verified", "sina_zero", "market_agg")).Exist(ctx)
	if err != nil {
		return 0, err
	}
	if existing {
		return 0, fmt.Errorf("分钟数据已有独立来源，不允许批量替换")
	}
	save := func(bulk []*ent.MarketDataCreate, zero bool) error {
		for i := 0; i < len(bulk); i += 120 {
			part := bulk[i:min(len(bulk), i+120)]
			err := tx.MarketData.CreateBulk(part...).OnConflict(entsql.ConflictColumns(marketdata.FieldSymbol, marketdata.FieldBarTime, marketdata.FieldFreq), entsql.UpdateWhere(entsql.ExprP("market_data.source IN ('market_agg','sina_verified','sina_zero') AND (market_data.open,market_data.high,market_data.low,market_data.close,market_data.volume,market_data.amount,market_data.source,market_data.adj_factor,market_data.pre_close) IS DISTINCT FROM (excluded.open,excluded.high,excluded.low,excluded.close,excluded.volume,excluded.amount,excluded.source,excluded.adj_factor,excluded.pre_close)"))).Update(func(u *ent.MarketDataUpsert) {
				u.UpdateVolume().UpdateAmount().UpdateSource().UpdateAdjFactor().ClearPreClose()
				if zero {
					u.ClearOpen().ClearHigh().ClearLow().ClearClose()
				} else {
					u.UpdateOpen().UpdateHigh().UpdateLow().UpdateClose()
				}
			}).Exec(ctx)
			if err != nil {
				return err
			}
		}
		return nil
	}
	zeros := make([]*ent.MarketDataCreate, 0, 120)
	for _, sym := range symbols {
		at := date.In(tradecal.Shanghai()).Add(570 * time.Minute)
		for k := 0; k < 240; k++ {
			if !times[sym][k] {
				zeros = append(zeros, tx.MarketData.Create().SetSymbol(sym).SetBarTime(at).SetFreq("1m").SetSource("sina_zero").SetAdjFactor(factor[sym]).SetVolume(0).SetAmount(0))
				if len(zeros) == cap(zeros) {
					if err := save(zeros, true); err != nil {
						return 0, err
					}
					zeros = zeros[:0]
				}
			}
			at, _ = market.NextSlot(at)
		}
	}
	if err := save(zeros, true); err != nil {
		return 0, err
	}
	err = chunks(bars, func(part []biz.Bar) error {
		bulk := make([]*ent.MarketDataCreate, 0, len(part))
		for _, b := range part {
			bulk = append(bulk, tx.MarketData.Create().SetSymbol(b.Symbol).SetFreq("1m").SetBarTime(b.Time).SetSource("sina_verified").SetAdjFactor(factor[b.Symbol]).SetOpen(b.Open).SetHigh(b.High).SetLow(b.Low).SetClose(b.Close).SetVolume(b.Volume).SetAmount(b.Amount))
		}
		return save(bulk, false)
	})
	return len(bars), err
}
