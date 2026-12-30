package data

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"server/ent/marketdata"
	"server/ent/tradecalendar"
	"server/pkg/market"
	"server/pkg/tradecal"
)

// AuditCalendar 仅核对已收盘的历史区间。逐日比较日历与真实日线，不替换已有临时休市决定。
func (r *Repo) AuditCalendar(ctx context.Context, from, to time.Time, fill bool) ([]string, error) {
	from, to = market.DateOf(from), market.DateOf(to)
	if from.After(to) || to.After(time.Now().Add(-16*time.Hour)) || to.Sub(from) > 366*24*time.Hour {
		return nil, fmt.Errorf("核验区间无效")
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: !fill})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var result []string
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		open, err := tradecal.Default.Open(day)
		if err != nil {
			return nil, err
		}
		n, err := tx.MarketData.Query().Where(marketdata.FreqEQ("1d"), marketdata.BarTimeEQ(day), marketdata.VolumeGT(0)).Count(ctx)
		if err != nil {
			return nil, err
		}
		if open && n < 3000 || !open && n != 0 {
			return nil, fmt.Errorf("日历与市场证据不符 %s %d", day.Format(time.DateOnly), n)
		}
		rows, err := tx.TradeCalendar.Query().Where(tradecalendar.DayEQ(pgDay(day))).All(ctx)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 && rows[0].IsOpen != open {
			return nil, fmt.Errorf("保留单独配置，需核验 %s", day.Format(time.DateOnly))
		}
		if fill && len(rows) == 0 {
			if err := tx.TradeCalendar.Create().SetDay(pgDay(day)).SetIsOpen(open).SetNote("内置交易日历与已核验的历史日线交叉复核").Exec(ctx); err != nil {
				return nil, err
			}
		}
		result = append(result, fmt.Sprintf("%s,%t,%d,%t", day.Format(time.DateOnly), open, n, len(rows) > 0))
	}
	return result, tx.Commit()
}
