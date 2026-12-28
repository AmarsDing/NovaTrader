package biz

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"server/pkg/events"
	"server/pkg/tradecal"
)

// 本文件把除权除息记进账本。交易所在除权日下调前收盘，账本不跟着加股数、加现金、降成本，
// 就会把送转和分红显示成亏损，可卖数量也少一截。

const (
	AdjustApplied = "applied" // 已改股数、现金、成本
	AdjustNotice  = "notice"  // 实盘：以柜台为准，只提示
	AdjustManual  = "manual"  // 含配股或数据不成立，需人工核对

	corpActionEvery    = time.Minute
	corpActionLookback = 30 // 自然日；更早的除权不再自动补，避免改动已经人工处理过的旧账
	minUnitCost        = 0.01
)

// CorpAction 是一次除权除息方案，每股口径、税前。
type CorpAction struct {
	Symbol, ExDate                   string
	Cash, Bonus, Rights, RightsPrice float64
	PrevClose                        float64
}

// LedgerAdjustment 是一次除权除息在账本里的处理结果。
type LedgerAdjustment struct {
	Book, Symbol, ExDate, Status string
	BaseQuantity, ShareDelta     int
	CashDelta, PriceFactor       float64
	Note                         string
	CreatedAt                    time.Time
}

// CorpActionStore 由 data.Repo 实现；内存账本不实现时不处理除权。
type CorpActionStore interface {
	// PendingCorpActions 返回除权日在 [from, to] 内、该账本还没处理过的方案，按除权日升序。
	PendingCorpActions(ctx context.Context, book, from, to string) ([]CorpAction, error)
	ListAdjustments(ctx context.Context, book string) ([]LedgerAdjustment, error)
	// SaveAdjustment 靠 (book, symbol, ex_date) 唯一约束防重复入账，必须和持仓、资金同一事务。
	SaveAdjustment(ctx context.Context, a LedgerAdjustment) error
	// RebaseExitRules 把除权日之前挂的卖出条件（固定价、移动止损高点）折到新价格口径。
	RebaseExitRules(ctx context.Context, book, symbol string, before time.Time, factor float64) error
}

// factor 是 除权参考价 / 前收盘。含配股时没有唯一答案（取决于是否认购），返回 false。
func (a CorpAction) factor() (float64, bool) {
	for _, v := range []float64{a.Cash, a.Bonus, a.Rights, a.PrevClose} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 1, false
		}
	}
	if a.Rights > 0 || a.PrevClose <= 0 || a.Cash >= a.PrevClose || a.Cash == 0 && a.Bonus == 0 {
		return 1, false
	}
	return (a.PrevClose - a.Cash) / (1 + a.Bonus) / a.PrevClose, true
}

func (a CorpAction) terms() string {
	var out []string
	if a.Bonus > 0 {
		out = append(out, fmt.Sprintf("每 10 股送转 %g 股", round4(a.Bonus*10)))
	}
	if a.Cash > 0 {
		out = append(out, fmt.Sprintf("每 10 股派 %g 元（税前）", round4(a.Cash*10)))
	}
	if a.Rights > 0 {
		out = append(out, fmt.Sprintf("每 10 股配 %g 股、配股价 %.2f 元", round4(a.Rights*10), a.RightsPrice))
	}
	return strings.Join(out, "，")
}

func round4(v float64) float64 { return math.Round(v*1e4) / 1e4 }

// adjustPosition 记一次送转分红。成本总额减去现金红利：红利进了现金，不减成本就会把同一笔钱算两遍
// （「初始资金 + 已实现 + 浮动 = 权益」由此保持成立）。成本减到底仍有剩余时计入已实现盈亏。
func adjustPosition(cash *Cash, pos *Position, a CorpAction, factor float64, base int) (shares int, dividend float64) {
	shares = int(math.Floor(float64(base)*a.Bonus + 1e-6))
	dividend = round2(float64(base) * a.Cash)
	total := pos.AvgCost*float64(pos.Quantity) - dividend
	pos.Quantity += shares
	pos.Available += shares // 送转股在除权日即可卖
	kept := math.Max(total, minUnitCost*float64(pos.Quantity))
	cash.Cash += dividend
	cash.RealizedPnL += kept - total
	if pos.Quantity > 0 {
		pos.AvgCost = kept / float64(pos.Quantity)
	}
	// 最近价可能还是除权前的收盘，也可能已是今天的行情；离哪个近就按哪个，否则权益会凭空翻倍或腰斩。
	if math.Abs(pos.LastPrice-a.PrevClose) < math.Abs(pos.LastPrice-a.PrevClose*factor) {
		pos.LastPrice *= factor
	}
	return shares, dividend
}

// entitled 还原股权登记日收盘的持股：当前持股撤掉除权日以来的成交和已入账的送股。
func entitled(pos Position, fills []Fill, done []LedgerAdjustment, exDate string) int {
	n := pos.Quantity
	for _, f := range fills {
		if f.Symbol != pos.Symbol || f.CreatedAt.In(tradecal.Shanghai()).Format("2006-01-02") < exDate {
			continue
		}
		if f.Side == "sell" {
			n += f.Qty
		} else {
			n -= f.Qty
		}
	}
	for _, d := range done {
		if d.Symbol == pos.Symbol && d.ExDate >= exDate && d.Status == AdjustApplied {
			n -= d.ShareDelta
		}
	}
	return n
}

// applyCorpActions 把已到除权日、还没处理的方案记进账本。在账本事务内运行；每分钟最多查一次，
// 因此开盘前取到的方案当天开盘前入账，当天晚些才取到的随后补上。
func (e *Engine) applyCorpActions(ctx context.Context, book string) error {
	store, ok := e.store.(CorpActionStore)
	if !ok {
		return nil
	}
	now := e.clock()
	if now.Sub(e.corpActionAt[book]) < corpActionEvery && !now.Before(e.corpActionAt[book]) {
		return nil
	}
	cash, err := e.cash(ctx, book)
	if err != nil {
		return err
	}
	today := now.In(tradecal.Shanghai()).Format("2006-01-02")
	if book != BookLive && cash.DayStartDate != today {
		return nil // 日初权益还没按除权前口径锁定，先等日切
	}
	from := now.In(tradecal.Shanghai()).AddDate(0, 0, -corpActionLookback).Format("2006-01-02")
	pending, err := store.PendingCorpActions(ctx, book, from, today)
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		e.markCorpAction(book, now)
		return nil
	}
	fills, err := e.store.ListFills(ctx, book, -1)
	if err != nil {
		return err
	}
	done, err := store.ListAdjustments(ctx, book)
	if err != nil {
		return err
	}
	for _, a := range pending {
		pos, _, err := e.store.LoadPosition(ctx, book, a.Symbol)
		if err != nil {
			return err
		}
		pos.Book, pos.Symbol = book, a.Symbol
		base := entitled(pos, fills, done, a.ExDate)
		if base <= 0 {
			continue // 登记日没有持股，无权益
		}
		adj := LedgerAdjustment{Book: book, Symbol: a.Symbol, ExDate: a.ExDate, BaseQuantity: base, PriceFactor: 1, CreatedAt: now}
		factor, known := a.factor()
		batch := Batch{}
		title, level := "持仓除权除息已入账", "info"
		switch {
		case !known:
			adj.Status, title, level = AdjustManual, "持仓除权含配股，需人工核对", "warning"
			adj.Note = fmt.Sprintf("%s：登记日持股 %d；是否认购配股无法判断，账本未改动", a.terms(), base)
		case book == BookLive:
			adj.Status, title, level = AdjustNotice, "实盘持仓除权除息，请与柜台核对", "warning"
			adj.ShareDelta, adj.CashDelta = int(math.Floor(float64(base)*a.Bonus+1e-6)), round2(float64(base)*a.Cash)
			adj.PriceFactor = factor
			adj.Note = fmt.Sprintf("%s：登记日持股 %d，预计增加 %d 股、现金 %.2f 元。以柜台到账为准，本地账本未改动", a.terms(), base, adj.ShareDelta, adj.CashDelta)
		default:
			adj.Status, adj.PriceFactor = AdjustApplied, factor
			adj.ShareDelta, adj.CashDelta = adjustPosition(&cash, &pos, a, factor, base)
			adj.Note = fmt.Sprintf("%s：登记日持股 %d，增加 %d 股、现金 %.2f 元，成本调为 %.4f。红利税按持有期在卖出时扣，未计入", a.terms(), base, adj.ShareDelta, adj.CashDelta, pos.AvgCost)
			exDay, err := time.ParseInLocation("2006-01-02", a.ExDate, tradecal.Shanghai())
			if err != nil {
				return err
			}
			if err := store.RebaseExitRules(ctx, book, a.Symbol, exDay, factor); err != nil {
				return err
			}
			batch.Cash, batch.Positions = &cash, []Position{pos}
		}
		if err := store.SaveAdjustment(ctx, adj); err != nil {
			return err
		}
		batch.Events = []Event{{Subject: events.SubjectNotifyRequest, Payload: map[string]any{
			"level": level, "category": "trade", "title": title, "symbol": a.Symbol,
			"body":      fmt.Sprintf("%s（%s 除权）%s", a.Symbol, a.ExDate, adj.Note),
			"dedup_key": "trade:corp-action:" + book + ":" + a.Symbol + ":" + a.ExDate,
		}}}
		if err := e.store.Commit(ctx, batch); err != nil {
			return err
		}
		done = append(done, adj)
	}
	e.markCorpAction(book, now)
	return nil
}

func (e *Engine) markCorpAction(book string, at time.Time) {
	if e.corpActionAt == nil {
		e.corpActionAt = map[string]time.Time{}
	}
	e.corpActionAt[book] = at
}

// planFactors 返回「计划形成日之后入账的除权」对止损止盈的折算系数。计划本身不改写。
func planFactors(done []LedgerAdjustment) func(symbol string, formed time.Time) float64 {
	return func(symbol string, formed time.Time) float64 {
		k, day := 1.0, formed.In(tradecal.Shanghai()).Format("2006-01-02")
		for _, d := range done {
			if d.Symbol == symbol && d.Status == AdjustApplied && d.ExDate > day && d.PriceFactor > 0 {
				k *= d.PriceFactor
			}
		}
		return k
	}
}

// explainPositionDiff 给实盘持仓差异标出「和登记的除权相符」，免得把送转当成漏单去查。只是归类，不自动放行。
func explainPositionDiff(done []LedgerAdjustment, symbol string, local, broker int) string {
	for i := len(done) - 1; i >= 0; i-- {
		if d := done[i]; d.Symbol == symbol && d.Status == AdjustNotice && d.ShareDelta > 0 && broker-local == d.ShareDelta {
			return fmt.Sprintf("（与 %s 除权送转 %d 股相符）", d.ExDate, d.ShareDelta)
		}
	}
	return ""
}

func explainCashDelta(done []LedgerAdjustment, local, broker float64) string {
	for i := len(done) - 1; i >= 0; i-- {
		if d := done[i]; d.Status == AdjustNotice && d.CashDelta > 0 && math.Abs(broker-local-d.CashDelta) <= 0.02 {
			return fmt.Sprintf("（与 %s %s 现金红利 %.2f 元相符）", d.Symbol, d.ExDate, d.CashDelta)
		}
	}
	return ""
}

func (e *Engine) adjustments(ctx context.Context, book string) []LedgerAdjustment {
	store, ok := e.store.(CorpActionStore)
	if !ok {
		return nil
	}
	done, err := store.ListAdjustments(ctx, book)
	if err != nil {
		e.log.Warnf("读取除权登记失败，止损价与对账归类暂不折算: %v", err)
		return nil
	}
	return done
}
