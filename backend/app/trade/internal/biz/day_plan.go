package biz

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// PlanItem 是日计划里的一只关注票。
type PlanItem struct {
	Symbol  string
	Trigger string
	MaxPct  float64
	Note    string
}

// DayPlan 是一个账本某个交易日的计划（业务深度方案第二期 N-04）。
type DayPlan struct {
	Book        string
	Day         time.Time
	Outlook     string
	PositionCap float64
	Items       []PlanItem
	Operator    string
	UpdatedAt   time.Time
}

// PlanItemCheck 是计划内一只票当天的执行情况。
type PlanItemCheck struct {
	Symbol  string
	Traded  bool
	BuyQty  int
	BuyAvg  *float64
	SellQty int
}

// PlanCheck 是计划与当天成交的对账。
type PlanCheck struct {
	Planned       int
	TradedPlanned int
	Items         []PlanItemCheck
	OffPlan       []string
}

// DayPlanStore 读写日计划。data.Repo 实现。
type DayPlanStore interface {
	LoadDayPlan(ctx context.Context, book string, day time.Time) (DayPlan, bool, error)
	SaveDayPlan(ctx context.Context, p DayPlan) (DayPlan, error)
}

const maxPlanItems = 30

func (e *Engine) planStores() (DayPlanStore, JournalSource, error) {
	ps, ok := e.store.(DayPlanStore)
	if !ok {
		return nil, nil, fmt.Errorf("%w: 当前存储不支持日计划", ErrInvalid)
	}
	js, ok := e.store.(JournalSource)
	if !ok {
		return nil, nil, fmt.Errorf("%w: 当前存储不支持成交查询", ErrInvalid)
	}
	return ps, js, nil
}

// GetDayPlan 读计划并与当天成交对账。没有计划时 found=false，对账里只列当天的计划外买入。
func (e *Engine) GetDayPlan(ctx context.Context, account string, day time.Time) (DayPlan, bool, PlanCheck, error) {
	book, err := bookOf(account)
	if err != nil {
		return DayPlan{}, false, PlanCheck{}, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	ps, js, err := e.planStores()
	if err != nil {
		return DayPlan{}, false, PlanCheck{}, err
	}
	p, found, err := ps.LoadDayPlan(ctx, book, day)
	if err != nil {
		return DayPlan{}, false, PlanCheck{}, err
	}
	fills, err := js.JournalFills(ctx, book, day, day.Add(24*time.Hour))
	if err != nil {
		return DayPlan{}, false, PlanCheck{}, err
	}
	return p, found, CheckPlan(p.Items, fills), nil
}

// SaveDayPlan 整份覆盖保存。标的去重、去空，最多 30 只；比例必须在 0–1 之间。
func (e *Engine) SaveDayPlan(ctx context.Context, account string, p DayPlan) (DayPlan, error) {
	book, err := bookOf(account)
	if err != nil {
		return DayPlan{}, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	ps, _, err := e.planStores()
	if err != nil {
		return DayPlan{}, err
	}
	if p.PositionCap < 0 || p.PositionCap > 1 {
		return DayPlan{}, fmt.Errorf("%w: 仓位上限要在 0 到 1 之间", ErrInvalid)
	}
	seen := map[string]bool{}
	items := make([]PlanItem, 0, len(p.Items))
	for _, it := range p.Items {
		sym := strings.ToUpper(strings.TrimSpace(it.Symbol))
		if sym == "" || seen[sym] {
			continue
		}
		if it.MaxPct < 0 || it.MaxPct > 1 {
			return DayPlan{}, fmt.Errorf("%w: %s 的仓位比例要在 0 到 1 之间", ErrInvalid, sym)
		}
		seen[sym] = true
		it.Symbol = sym
		it.Trigger = strings.TrimSpace(it.Trigger)
		items = append(items, it)
	}
	if len(items) > maxPlanItems {
		return DayPlan{}, fmt.Errorf("%w: 关注清单最多 %d 只", ErrInvalid, maxPlanItems)
	}
	p.Book = book
	p.Items = items
	p.Outlook = strings.TrimSpace(p.Outlook)
	return ps.SaveDayPlan(ctx, p)
}

// CheckPlan 是纯计算：计划内各票当天的买卖，以及计划外买入的标的。
func CheckPlan(items []PlanItem, fills []Fill) PlanCheck {
	type agg struct {
		buyQty, sellQty int
		buyAmt          float64
	}
	by := map[string]*agg{}
	for _, f := range fills {
		a := by[f.Symbol]
		if a == nil {
			a = &agg{}
			by[f.Symbol] = a
		}
		switch strings.ToLower(f.Side) {
		case "buy":
			a.buyQty += f.Qty
			a.buyAmt += float64(f.Qty) * f.Price
		case "sell":
			a.sellQty += f.Qty
		}
	}
	out := PlanCheck{Planned: len(items)}
	planned := map[string]bool{}
	for _, it := range items {
		planned[it.Symbol] = true
		c := PlanItemCheck{Symbol: it.Symbol}
		if a := by[it.Symbol]; a != nil {
			c.BuyQty, c.SellQty = a.buyQty, a.sellQty
			if a.buyQty > 0 {
				avg := a.buyAmt / float64(a.buyQty)
				c.BuyAvg = &avg
				c.Traded = true
				out.TradedPlanned++
			}
		}
		out.Items = append(out.Items, c)
	}
	for sym, a := range by {
		if a.buyQty > 0 && !planned[sym] {
			out.OffPlan = append(out.OffPlan, sym)
		}
	}
	sort.Strings(out.OffPlan)
	return out
}
