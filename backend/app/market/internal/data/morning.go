package data

import (
	"context"
	"time"

	"server/ent/marketdata"
	"server/pkg/market"

	entsql "entgo.io/ent/dialect/sql"
)

// MorningBars 仅恢复本引擎已封口的连续早盘。按股票在库内聚合，避免预热时
// 把全市场几十万根分钟线搬进进程。分钟起点唯一且整分，区间内恰好 120 根即连续。
func (r *Repo) MorningBars(ctx context.Context, day time.Time) ([]market.Bar, error) {
	start := market.DateOf(day).Add(9*time.Hour + 30*time.Minute)
	var bars []market.Bar
	err := r.db.MarketData.Query().Where(
		marketdata.SourceEQ(SourceAgg), marketdata.FreqEQ("1m"),
		marketdata.BarTimeGTE(start), marketdata.BarTimeLT(start.Add(2*time.Hour)),
	).GroupBy(marketdata.FieldSymbol).Aggregate(
		func(s *entsql.Selector) string {
			s.Having(entsql.ExprP(`COUNT(*) = 120 AND COUNT(DISTINCT bar_time) = 120
				AND COUNT(*) FILTER (WHERE date_trunc('minute',bar_time) = bar_time
				AND volume >= 0 AND amount >= 0 AND low > 0
				AND open BETWEEN low AND high AND close BETWEEN low AND high) = 120`))
			return "MAX(bar_time) AS time"
		},
		func(*entsql.Selector) string { return "(array_agg(open ORDER BY bar_time))[1] AS open" },
		func(*entsql.Selector) string { return "MAX(high) AS high" },
		func(*entsql.Selector) string { return "MIN(low) AS low" },
		func(*entsql.Selector) string { return "(array_agg(close ORDER BY bar_time DESC))[1] AS close" },
		func(*entsql.Selector) string { return "SUM(volume)::bigint AS volume" },
		func(*entsql.Selector) string { return "SUM(amount)::float8 AS amount" },
	).Scan(ctx, &bars)
	return bars, err
}
