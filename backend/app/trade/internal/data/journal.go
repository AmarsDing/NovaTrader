package data

import (
	"context"
	"strconv"
	"time"

	"server/app/trade/internal/biz"
	"server/ent"
	"server/ent/marketdata"
	"server/ent/tradefill"
	"server/ent/tradesignal"
	"server/pkg/journal"
)

// 交易日志的只读查询（业务深度方案第二期 N-01）。全部走 ent，不写裸 SQL。

var _ biz.JournalSource = (*Repo)(nil)

// JournalFills 取 [from, to) 内的成交，按时间正序。
func (r *Repo) JournalFills(ctx context.Context, book string, from, to time.Time) ([]biz.Fill, error) {
	rows, err := r.clientFor(ctx).TradeFill.Query().
		Where(tradefill.BookEQ(book), tradefill.CreatedAtGTE(from), tradefill.CreatedAtLT(to)).
		Order(ent.Asc(tradefill.FieldCreatedAt)).
		// 个人账户 90 天内远到不了这个量；到了说明窗口太大，配对会缺最近的成交
		Limit(20000).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.Fill, 0, len(rows))
	for _, row := range rows {
		out = append(out, fillFrom(row))
	}
	return out, nil
}

// JournalSignals 按信号编号取模板、入场价、止损、目标与信号时间。
func (r *Repo) JournalSignals(ctx context.Context, ids []int) (map[string]journal.Signal, error) {
	out := map[string]journal.Signal{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.clientFor(ctx).TradeSignal.Query().Where(tradesignal.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range rows {
		id := strconv.Itoa(s.ID)
		out[id] = journal.Signal{ID: id, Strategy: s.Strategy, Entry: s.EntryPrice, Stop: s.StopLoss, Take: s.TakeProfit, At: s.SignalTime}
	}
	return out, nil
}

// JournalBars 取某标的 [from, to] 的 K 线高低点；缺高低价的行跳过，不按 0 算。
func (r *Repo) JournalBars(ctx context.Context, symbol, freq string, from, to time.Time) ([]journal.Bar, error) {
	rows, err := r.clientFor(ctx).MarketData.Query().
		Where(marketdata.SymbolEQ(symbol), marketdata.FreqEQ(freq), marketdata.BarTimeGTE(from), marketdata.BarTimeLTE(to)).
		Order(ent.Asc(marketdata.FieldBarTime)).
		Limit(20000).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]journal.Bar, 0, len(rows))
	for _, b := range rows {
		if b.High == nil || b.Low == nil {
			continue
		}
		out = append(out, journal.Bar{At: b.BarTime, High: *b.High, Low: *b.Low})
	}
	return out, nil
}
