package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"time"

	"server/app/backtest/internal/biz"
	"server/ent"
	"server/ent/marketdata"
	"server/ent/tradefill"
	"server/ent/tradeorder"
	"server/ent/tradetag"
	"server/pkg/backtest"
)

// LiveTCAOrders 与交易服务一样只看 LIVE 账本最近 500 单。只读快照同时
// 取出这些订单的全部成交，避免分页截断被误算为漏单。无任何下单依赖。
func (r *Repo) LiveTCAOrders(ctx context.Context, now time.Time) ([]biz.TCAFillRecord, error) {
	tx, err := r.client.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.TradeOrder.Query().Where(tradeorder.BookEQ("live"), tradeorder.CreatedAtLTE(now)).
		Order(ent.Desc(tradeorder.FieldCreatedAt), ent.Desc(tradeorder.FieldID)).Limit(500).All(ctx)
	if err != nil {
		return nil, err
	}
	var orders []*ent.TradeOrder
	var ids, symbols []string
	earliest := backtest.Day(now)
	for _, o := range rows {
		if !liveCandidate(o) {
			continue
		}
		ids = append(ids, o.ClientOrderID)
		symbols = append(symbols, o.Symbol)
		orders = append(orders, o)
		if d := backtest.Day(o.CreatedAt); d.Before(earliest) {
			earliest = d
		}
	}
	if len(orders) == 0 {
		return nil, nil
	}
	tags, err := tx.TradeTag.Query().Where(tradetag.BookEQ("meta_order"), tradetag.TripKeyIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	notes := map[string]string{}
	for _, tag := range tags {
		notes[tag.TripKey] = tag.Note
	}
	rowsFill, err := tx.TradeFill.Query().Where(tradefill.BookEQ("live"), tradefill.ClientOrderIDIn(ids...), tradefill.CreatedAtLTE(now)).
		Order(ent.Asc(tradefill.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	fills := map[string][]*ent.TradeFill{}
	for _, f := range rowsFill {
		fills[f.ClientOrderID] = append(fills[f.ClientOrderID], f)
	}
	bars, err := tx.MarketData.Query().Where(marketdata.SymbolIn(symbols...), marketdata.FreqEQ(backtest.Freq1d),
		marketdata.BarTimeGTE(earliest.AddDate(0, 0, -90)), marketdata.BarTimeLT(backtest.Day(now).AddDate(0, 0, 1))).
		Select(marketdata.FieldSymbol, marketdata.FieldBarTime, marketdata.FieldAmount, marketdata.FieldClose).
		Order(ent.Desc(marketdata.FieldBarTime)).All(ctx)
	if err != nil {
		return nil, err
	}
	bySymbol := map[string][]*ent.MarketData{}
	for _, b := range bars {
		bySymbol[b.Symbol] = append(bySymbol[b.Symbol], b)
	}
	var out []biz.TCAFillRecord
	for _, o := range orders {
		if v, ok := liveObservation(o, notes[o.ClientOrderID], fills[o.ClientOrderID], bySymbol[o.Symbol], now); ok {
			out = append(out, v)
		}
	}
	return out, nil
}

func liveCandidate(o *ent.TradeOrder) bool {
	return o.Book == "live" && (o.Channel == "qmt" || o.Channel == "eastmoney-file") &&
		(o.Status == "filled" && o.Filled == o.Volume || o.Status == "cancelled" && o.Filled <= o.Volume) &&
		o.Filled > 0 && (o.Side == "buy" || o.Side == "sell")
}

func positivePrice(v float64) bool { return v > 0 && !math.IsInf(v, 0) }

// meta_order 的 dp/r、ap/ab/aa、cp、mv 与 trade/internal/data/orderMeta 一致。
// 分项缺基准时不借用决策价补到达价，也不拿今天的持仓市价去补历史收盘价。
func liveObservation(o *ent.TradeOrder, note string, fills []*ent.TradeFill, bars []*ent.MarketData, now time.Time) (biz.TCAFillRecord, bool) {
	var v biz.TCAFillRecord
	var meta struct {
		DP, R, AP, AB, AA, CP float64
		MV                    int64
	}
	if !liveCandidate(o) || json.Unmarshal([]byte(note), &meta) != nil {
		return v, false
	}
	if !positivePrice(meta.DP) {
		meta.DP = meta.R
	}
	if !positivePrice(meta.AP) && positivePrice(meta.AB) && meta.AA >= meta.AB {
		meta.AP = (meta.AB + meta.AA) / 2
	}
	if !positivePrice(meta.DP) || !positivePrice(meta.AP) {
		return v, false
	}
	qty := 0
	amount, fees := 0.0, 0.0
	for _, f := range fills {
		if f.Book != "live" || f.ClientOrderID != o.ClientOrderID || f.Symbol != o.Symbol || f.Side != o.Side || f.Qty <= 0 ||
			f.Qty > o.Filled-qty || !positivePrice(f.Price) || f.Fee < 0 || math.IsNaN(f.Fee) || math.IsInf(f.Fee, 0) {
			return v, false
		}
		qty += f.Qty
		amount += float64(f.Qty) * f.Price
		fees += f.Fee
	}
	if qty != o.Filled || !positivePrice(amount) {
		return v, false
	}
	day := backtest.Day(o.CreatedAt)
	var count, observed int
	var sum float64
	for _, b := range bars {
		date := backtest.Day(b.BarTime)
		if date.Equal(day) && !positivePrice(meta.CP) && !now.Before(day.Add(15*time.Hour)) && b.Close != nil {
			meta.CP = *b.Close
		}
		// ADV 不含委托当日，缺成交额不估算为零或收盘价乘股数。
		if !date.Before(day) {
			continue
		}
		if b.Amount != nil && positivePrice(*b.Amount) {
			sum += *b.Amount
			count++
		}
		observed++
		if observed == 20 {
			break
		}
	}
	if qty < o.Volume && !positivePrice(meta.CP) {
		return v, false
	}
	v = biz.TCAFillRecord{Source: "live", Symbol: o.Symbol, Side: o.Side, TargetQty: o.Volume, FilledQty: qty, DecisionPrice: meta.DP,
		ArrivalPrice: meta.AP, AvgExecPrice: amount / float64(qty), ClosePrice: meta.CP, ExplicitFees: fees}
	if count > 0 {
		adv := sum / float64(count)
		v.ADVYuan = &adv
	}
	if meta.MV > 0 {
		v.BarVolume = &meta.MV
	}
	return v, true
}
