package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"server/app/trade/internal/biz"
	"server/ent"
	"server/ent/executionintent"
	"server/ent/position"
	"server/ent/tradecash"
	"server/ent/tradefill"
	"server/ent/tradeorder"
	"server/ent/tradetag"
	"server/pkg/accountstate"
	"server/pkg/events"
	"server/pkg/market"
	"server/pkg/outbox"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-redis/redis/v8"
)

const (
	metaOrderBook = "meta_order"
	metaPosBook   = "meta_pos"
)

// orderMeta 持久保存 TradeOrder 扩展字段（IntentID、ReferencePrice、Algo、PriceType 及 TCA 基准价），
// 与委托行同事务落库于 trade_tag 内部命名空间（book="meta_order"），避免丢字段且不污染用户人工标签。
type orderMeta struct {
	IntentID          string  `json:"i,omitempty"`
	ReferencePrice    float64 `json:"r,omitempty"`
	PriceType         string  `json:"pt,omitempty"`
	Algo              string  `json:"a,omitempty"`
	ParentOrderID     string  `json:"p,omitempty"`
	DecisionPrice     float64 `json:"dp,omitempty"`
	DecisionTime      string  `json:"dt,omitempty"`
	ArrivalPrice      float64 `json:"ap,omitempty"`
	ArrivalBid1       float64 `json:"ab,omitempty"`
	ArrivalAsk1       float64 `json:"aa,omitempty"`
	IntervalVWAP      float64 `json:"vw,omitempty"`
	MarketIntervalVol int64   `json:"mv,omitempty"`
	ClosePrice        float64 `json:"cp,omitempty"`
}

// posMeta 持久保存 Position 的 T+0 底仓锁定与预留字段（book="meta_pos"）。
type posMeta struct {
	BaseLockedQty int `json:"bl,omitempty"`
	T0ReservedQty int `json:"tr,omitempty"`
}

func hasOrderMeta(o biz.Order) bool {
	return o.IntentID != "" || o.ReferencePrice > 0 || o.PriceType != "" || o.Algo != "" ||
		o.ParentOrderID != "" || o.DecisionPrice > 0 || !o.DecisionTime.IsZero() ||
		o.ArrivalPrice > 0 || o.ArrivalBid1 > 0 || o.ArrivalAsk1 > 0 ||
		o.IntervalVWAP > 0 || o.MarketIntervalVol > 0 || o.ClosePrice > 0
}

func encodeOrderMeta(o biz.Order) (string, error) {
	m := orderMeta{
		IntentID:          o.IntentID,
		ReferencePrice:    o.ReferencePrice,
		PriceType:         o.PriceType,
		Algo:              o.Algo,
		ParentOrderID:     o.ParentOrderID,
		DecisionPrice:     o.DecisionPrice,
		ArrivalPrice:      o.ArrivalPrice,
		ArrivalBid1:       o.ArrivalBid1,
		ArrivalAsk1:       o.ArrivalAsk1,
		IntervalVWAP:      o.IntervalVWAP,
		MarketIntervalVol: o.MarketIntervalVol,
		ClosePrice:        o.ClosePrice,
	}
	if !o.DecisionTime.IsZero() {
		m.DecisionTime = o.DecisionTime.UTC().Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	// 截断后的 JSON 读不回来，算法母子关系和 TCA 基准会静默消失；装不下就让这次落库失败。
	if err := tradetag.NoteValidator(string(raw)); err != nil {
		return "", fmt.Errorf("委托 %s 附加信息过长（%d 字节）: %w", o.ClientOrderID, len(raw), err)
	}
	return string(raw), nil
}

func applyOrderMeta(o *biz.Order, raw string) {
	if raw == "" {
		return
	}
	var m orderMeta
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return
	}
	o.IntentID = m.IntentID
	o.ReferencePrice = m.ReferencePrice
	o.PriceType = m.PriceType
	o.Algo = m.Algo
	o.ParentOrderID = m.ParentOrderID
	o.DecisionPrice = m.DecisionPrice
	if m.DecisionTime != "" {
		if t, err := time.Parse(time.RFC3339Nano, m.DecisionTime); err == nil {
			o.DecisionTime = t
		}
	}
	o.ArrivalPrice = m.ArrivalPrice
	o.ArrivalBid1 = m.ArrivalBid1
	o.ArrivalAsk1 = m.ArrivalAsk1
	o.IntervalVWAP = m.IntervalVWAP
	o.MarketIntervalVol = m.MarketIntervalVol
	o.ClosePrice = m.ClosePrice
}

func posMetaKey(book, sym string) string { return book + "|" + sym }

func encodePosMeta(p biz.Position) (string, error) {
	raw, err := json.Marshal(posMeta{BaseLockedQty: p.BaseLockedQty, T0ReservedQty: p.T0ReservedQty})
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func applyPosMeta(p *biz.Position, raw string) {
	if raw == "" {
		return
	}
	var m posMeta
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return
	}
	p.BaseLockedQty = m.BaseLockedQty
	p.T0ReservedQty = m.T0ReservedQty
}

type Repo struct {
	quote  func(context.Context, string) (market.Snapshot, error)
	rdb    *redis.Client
	client *ent.Client
	log    *log.Helper
}

func NewRepo(client *ent.Client, logger log.Logger) *Repo {
	return &Repo{client: client, log: log.NewHelper(logger)}
}

func (r *Repo) LoadOrder(ctx context.Context, clientID string) (biz.Order, bool, error) {
	row, err := r.clientFor(ctx).TradeOrder.Query().Where(tradeorder.ClientOrderIDEQ(clientID)).Only(ctx)
	if ent.IsNotFound(err) {
		return biz.Order{}, false, nil
	}
	if err != nil {
		return biz.Order{}, false, err
	}
	out := []biz.Order{orderFrom(row)}
	if err := r.hydrateOrders(ctx, out); err != nil {
		return biz.Order{}, false, err
	}
	return out[0], true, nil
}

func (r *Repo) LoadCash(ctx context.Context, book string) (biz.Cash, bool, error) {
	row, err := r.clientFor(ctx).TradeCash.Query().Where(tradecash.BookEQ(book)).Only(ctx)
	if ent.IsNotFound(err) {
		return biz.Cash{}, false, nil
	}
	if err != nil {
		return biz.Cash{}, false, err
	}
	return biz.Cash{
		Book: row.Book, Cash: row.Cash, RealizedPnL: row.RealizedPnl,
		PaperDays: row.PaperDays, OpenHalted: row.OpenHalted, HaltReason: row.HaltReason,
		DayStartDate: row.DayStartDate, DayStartEquity: row.DayStartEquity,
	}, true, nil
}

func (r *Repo) LoadPosition(ctx context.Context, book, symbol string) (biz.Position, bool, error) {
	row, err := r.clientFor(ctx).Position.Query().Where(position.BookEQ(book), position.SymbolEQ(symbol)).Only(ctx)
	if ent.IsNotFound(err) {
		return biz.Position{}, false, nil
	}
	if err != nil {
		return biz.Position{}, false, err
	}
	out := []biz.Position{posFrom(row)}
	if err := r.hydratePositions(ctx, out); err != nil {
		return biz.Position{}, false, err
	}
	return out[0], true, nil
}

func (r *Repo) ListPositions(ctx context.Context, book string) ([]biz.Position, error) {
	rows, err := r.clientFor(ctx).Position.Query().Where(position.BookEQ(book)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.Position, 0, len(rows))
	for _, row := range rows {
		out = append(out, posFrom(row))
	}
	if err := r.hydratePositions(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Repo) ListOpen(ctx context.Context, book, symbol string) ([]biz.Order, error) {
	q := r.clientFor(ctx).TradeOrder.Query().Where(
		tradeorder.BookEQ(book),
		tradeorder.StatusIn(biz.StatusSubmitted, biz.StatusPartial, biz.StatusCancelling),
	)
	if symbol != "" {
		q = q.Where(tradeorder.SymbolEQ(symbol))
	}
	rows, err := q.Order(ent.Asc(tradeorder.FieldCreatedAt)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.Order, 0, len(rows))
	for _, row := range rows {
		out = append(out, orderFrom(row))
	}
	if err := r.hydrateOrders(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Repo) ListOrders(ctx context.Context, book string, limit int) ([]biz.Order, error) {
	if limit == 0 {
		limit = 100
	}
	q := r.clientFor(ctx).TradeOrder.Query().Where(tradeorder.BookEQ(book)).Order(ent.Desc(tradeorder.FieldCreatedAt))
	if limit > 0 {
		q = q.Limit(limit)
	}
	rows, err := q.All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.Order, 0, len(rows))
	for _, row := range rows {
		out = append(out, orderFrom(row))
	}
	if err := r.hydrateOrders(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Repo) ListFills(ctx context.Context, book string, limit int) ([]biz.Fill, error) {
	if limit == 0 {
		limit = 100
	}
	q := r.clientFor(ctx).TradeFill.Query().Where(tradefill.BookEQ(book)).Order(ent.Desc(tradefill.FieldCreatedAt))
	if limit > 0 {
		q = q.Limit(limit)
	}
	rows, err := q.All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.Fill, 0, len(rows))
	for _, row := range rows {
		out = append(out, fillFrom(row))
	}
	return out, nil
}

func (r *Repo) ListByStatus(ctx context.Context, status string) ([]biz.Order, error) {
	rows, err := r.clientFor(ctx).TradeOrder.Query().Where(tradeorder.StatusEQ(status)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.Order, 0, len(rows))
	for _, row := range rows {
		out = append(out, orderFrom(row))
	}
	if err := r.hydrateOrders(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Repo) hydrateOrders(ctx context.Context, orders []biz.Order) error {
	if len(orders) == 0 {
		return nil
	}
	ids := make([]string, len(orders))
	for i := range orders {
		ids[i] = orders[i].ClientOrderID
	}
	rows, err := r.clientFor(ctx).TradeTag.Query().
		Where(tradetag.BookEQ(metaOrderBook), tradetag.TripKeyIn(ids...)).All(ctx)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	byID := make(map[string]string, len(rows))
	for _, row := range rows {
		byID[row.TripKey] = row.Note
	}
	for i := range orders {
		if raw, ok := byID[orders[i].ClientOrderID]; ok {
			applyOrderMeta(&orders[i], raw)
		}
	}
	return nil
}

func (r *Repo) hydratePositions(ctx context.Context, positions []biz.Position) error {
	if len(positions) == 0 {
		return nil
	}
	keys := make([]string, len(positions))
	for i := range positions {
		keys[i] = posMetaKey(positions[i].Book, positions[i].Symbol)
	}
	rows, err := r.clientFor(ctx).TradeTag.Query().
		Where(tradetag.BookEQ(metaPosBook), tradetag.TripKeyIn(keys...)).All(ctx)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	byKey := make(map[string]string, len(rows))
	for _, row := range rows {
		byKey[row.TripKey] = row.Note
	}
	for i := range positions {
		if raw, ok := byKey[posMetaKey(positions[i].Book, positions[i].Symbol)]; ok {
			applyPosMeta(&positions[i], raw)
		}
	}
	return nil
}

func (r *Repo) Commit(ctx context.Context, batch biz.Batch) error {
	tx, commit, rollback, err := r.transaction(ctx)
	if err != nil {
		return err
	}
	defer rollback()
	now := time.Now()
	for _, o := range batch.Orders {
		if _, err := tx.ExecutionIntent.Update().Where(executionintent.ClientOrderID(o.ClientOrderID)).SetState(o.Status).SetReason(clipBytes(o.Reason, 256)).Save(ctx); err != nil {
			return err
		}
		if err := tx.TradeOrder.Create().
			SetClientOrderID(o.ClientOrderID).
			SetBook(o.Book).
			SetSymbol(o.Symbol).
			SetSide(o.Side).
			SetStatus(o.Status).
			SetPrice(o.Price).
			SetVolume(o.Volume).
			SetFilled(o.Filled).
			SetSource(o.Source).
			SetOperator(o.Operator).
			SetSignalID(o.SignalID).
			SetStrategyVersion(o.StrategyVersion).
			SetReason(clipBytes(o.Reason, 200)).
			SetChannel(o.Channel).
			SetCreatedAt(o.CreatedAt).
			SetUpdatedAt(now).
			OnConflictColumns(tradeorder.FieldClientOrderID).
			UpdateNewValues().
			Exec(ctx); err != nil {
			return err
		}
		if hasOrderMeta(o) {
			metaRaw, merr := encodeOrderMeta(o)
			if merr != nil {
				return merr
			}
			if err := tx.TradeTag.Create().
				SetBook(metaOrderBook).
				SetTripKey(o.ClientOrderID).
				SetNote(metaRaw).
				SetOperator("trade/meta").
				SetUpdatedAt(now).
				OnConflictColumns(tradetag.FieldBook, tradetag.FieldTripKey).
				UpdateNewValues().
				Exec(ctx); err != nil {
				return err
			}
		}
	}
	for _, f := range batch.Fills {
		b := tx.TradeFill.Create().
			SetClientOrderID(f.ClientOrderID).
			SetBook(f.Book).
			SetSymbol(f.Symbol).
			SetSide(f.Side).
			SetQty(f.Qty).
			SetPrice(f.Price).
			SetAmount(f.Amount).
			SetFee(f.Fee).
			SetSignalID(f.SignalID).
			SetStrategyVersion(f.StrategyVersion)
		if f.ExecID != "" {
			// 实盘回报幂等兜底：biz 的 HasFillExec 预检是正常路径，
			// (book, exec_id) 唯一索引兜并发与修复脚本漏判——重复即跳过，
			// 绝不二次入账（M13-T04 与 M09 回报纪律）。DoNothing 碰上纯跳过时
			// driver 可能报 sql.ErrNoRows（与 durable.go 账本锁同例）。
			if err := b.SetExecID(fillExecKey(f.ClientOrderID, f.ExecID)).OnConflictColumns(tradefill.FieldBook, tradefill.FieldExecID).DoNothing().Exec(ctx); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			continue
		}
		if err := b.Exec(ctx); err != nil {
			return err
		}
	}
	for _, t := range batch.Trails {
		if err := tx.OrderTrail.Create().
			SetClientOrderID(t.ClientOrderID).
			SetStatus(t.Status).
			SetNote(clipBytes(t.Note, 200)).
			Exec(ctx); err != nil {
			return err
		}
	}
	if c := batch.Cash; c != nil {
		if err := tx.TradeCash.Create().
			SetBook(c.Book).
			SetCash(c.Cash).
			SetRealizedPnl(c.RealizedPnL).
			SetDayStartDate(c.DayStartDate).
			SetDayStartEquity(c.DayStartEquity).
			SetPaperDays(c.PaperDays).
			SetOpenHalted(c.OpenHalted).
			SetHaltReason(clipBytes(c.HaltReason, 200)).
			SetUpdatedAt(now).
			OnConflictColumns(tradecash.FieldBook).
			UpdateNewValues().
			Exec(ctx); err != nil {
			return err
		}
	}
	for _, p := range batch.Positions {
		b := tx.Position.Create().
			SetBook(p.Book).
			SetSymbol(p.Symbol).
			SetQuantity(p.Quantity).
			SetAvailable(p.Available).
			SetUpdatedAt(now)
		if p.AvgCost > 0 {
			b.SetAvgCost(p.AvgCost)
		}
		if p.LastPrice > 0 {
			b.SetCurrentPrice(p.LastPrice)
		}
		pnl := (p.LastPrice - p.AvgCost) * float64(p.Quantity)
		if p.LastPrice > 0 {
			b.SetPnl(pnl)
		}
		if err := b.OnConflictColumns(position.FieldBook, position.FieldSymbol).UpdateNewValues().Exec(ctx); err != nil {
			return err
		}
		key := posMetaKey(p.Book, p.Symbol)
		if p.BaseLockedQty > 0 || p.T0ReservedQty > 0 {
			metaRaw, merr := encodePosMeta(p)
			if merr != nil {
				return merr
			}
			if err := tx.TradeTag.Create().
				SetBook(metaPosBook).
				SetTripKey(key).
				SetNote(metaRaw).
				SetOperator("trade/meta").
				SetUpdatedAt(now).
				OnConflictColumns(tradetag.FieldBook, tradetag.FieldTripKey).
				UpdateNewValues().
				Exec(ctx); err != nil {
				return err
			}
		} else {
			if _, err := tx.TradeTag.Delete().
				Where(tradetag.BookEQ(metaPosBook), tradetag.TripKeyEQ(key)).
				Exec(ctx); err != nil {
				return err
			}
		}
	}
	for _, ev := range batch.Events {
		env, err := events.NewWithContext(ctx, "trade", ev.Subject, ev.Payload)
		if err != nil {
			return err
		}
		if err := outbox.Insert(ctx, tx, env); err != nil {
			return err
		}
	}
	return commit()
}

func (r *Repo) CommitSnapshot(ctx context.Context, book string, view biz.AccountView, cash biz.Cash, state accountstate.Snapshot) (accountstate.Snapshot, error) {
	// PostgreSQL timestamptz persists microseconds. Keep the complete JSON,
	// indexed timestamp and transactional outbox on exactly the same clock value.
	state.AsOf = state.AsOf.UTC().Truncate(time.Microsecond)
	state.Reconciliation.AsOf = state.Reconciliation.AsOf.UTC().Truncate(time.Microsecond)
	tx, commit, rollback, err := r.transaction(ctx)
	if err != nil {
		return accountstate.Snapshot{}, err
	}
	defer rollback()
	ratio := 0.0
	if view.Equity > 0 {
		ratio = (view.Equity - view.Cash) / view.Equity
	}
	row, err := tx.AccountSnapshot.Create().
		SetBook(book).
		SetSnapshotTime(state.AsOf).
		SetTotalEquity(view.Equity).
		SetAvailableFunds(state.Available).
		SetUnrealizedPnl(view.UnrealizedPnL).
		SetRealizedPnl(view.RealizedPnL).
		SetMarginUsed(0).
		SetRiskRatio(ratio).
		SetPositionCount(view.PositionCount).
		Save(ctx)
	if err != nil {
		return accountstate.Snapshot{}, err
	}
	state.Generation = int64(row.ID)
	if err := snapshotValuation(ctx, tx.Client(), book, &state); err != nil {
		return accountstate.Snapshot{}, err
	}
	if err := state.Validate(); err != nil {
		return accountstate.Snapshot{}, err
	}
	env, err := events.NewWithContext(ctx, "trade", events.SubjectTradeAccount, state)
	if err != nil {
		return accountstate.Snapshot{}, err
	}
	env.EntityID = string(state.AccountType) + ":" + state.AccountID
	env.EntityVersion = state.Generation
	if err := tx.AccountSnapshot.UpdateOne(row).SetState(env.Payload).Exec(ctx); err != nil {
		return accountstate.Snapshot{}, err
	}
	// The baseline and initial cash are committed with the snapshot. A crash can
	// never expose an outbox frame whose full state was not stored.
	if err := tx.TradeCash.Create().SetBook(cash.Book).SetCash(cash.Cash).
		SetRealizedPnl(cash.RealizedPnL).SetPaperDays(cash.PaperDays).
		SetOpenHalted(cash.OpenHalted).SetHaltReason(clipBytes(cash.HaltReason, 200)).
		SetDayStartDate(cash.DayStartDate).SetDayStartEquity(cash.DayStartEquity).
		OnConflictColumns(tradecash.FieldBook).UpdateNewValues().Exec(ctx); err != nil {
		return accountstate.Snapshot{}, err
	}
	if err := outbox.Insert(ctx, tx, env); err != nil {
		return accountstate.Snapshot{}, err
	}
	if err := commit(); err != nil {
		return accountstate.Snapshot{}, err
	}
	return state, nil
}

func orderFrom(row *ent.TradeOrder) biz.Order {
	return biz.Order{
		ClientOrderID: row.ClientOrderID, Book: row.Book, Symbol: row.Symbol, Side: row.Side,
		Status: row.Status, Price: row.Price, Volume: row.Volume, Filled: row.Filled,
		Source: row.Source, Operator: row.Operator, SignalID: row.SignalID,
		StrategyVersion: row.StrategyVersion, Reason: row.Reason, Channel: row.Channel,
		CreatedAt: row.CreatedAt,
	}
}

func fillFrom(row *ent.TradeFill) biz.Fill {
	f := biz.Fill{
		ClientOrderID: row.ClientOrderID, Book: row.Book, Symbol: row.Symbol, Side: row.Side,
		Qty: row.Qty, Price: row.Price, Amount: row.Amount, Fee: row.Fee,
		SignalID: row.SignalID, StrategyVersion: row.StrategyVersion, CreatedAt: row.CreatedAt,
	}
	if row.ExecID != nil {
		f.ExecID = fillExecFrom(row.ClientOrderID, *row.ExecID)
	}
	return f
}

func posFrom(row *ent.Position) biz.Position {
	p := biz.Position{Book: row.Book, Symbol: row.Symbol, Quantity: row.Quantity, Available: row.Available}
	if row.AvgCost != nil {
		p.AvgCost = *row.AvgCost
	}
	if row.CurrentPrice != nil {
		p.LastPrice = *row.CurrentPrice
	}
	return p
}
