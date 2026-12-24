package data

import (
	"context"
	"time"

	"server/app/trade/internal/biz"
	"server/ent"
	"server/ent/dayplan"
	"server/ent/schema"
)

// 日计划读写（业务深度方案第二期 N-04），全部走 ent。

var _ biz.DayPlanStore = (*Repo)(nil)

// planDay 把上海日期零点换成 UTC 零点再写 date 列：直接传 +08:00 的时刻，PG 按会话时区（UTC）取日期会落到前一天。
func planDay(t time.Time) time.Time {
	l := t.In(shanghaiLoc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

// fromPlanDay 把 date 列读回上海日期零点。
func fromPlanDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, shanghaiLoc)
}

var shanghaiLoc = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}()

func (r *Repo) LoadDayPlan(ctx context.Context, book string, day time.Time) (biz.DayPlan, bool, error) {
	row, err := r.clientFor(ctx).DayPlan.Query().Where(dayplan.BookEQ(book), dayplan.TradeDateEQ(planDay(day))).Only(ctx)
	if ent.IsNotFound(err) {
		return biz.DayPlan{Book: book, Day: day}, false, nil
	}
	if err != nil {
		return biz.DayPlan{}, false, err
	}
	return dayPlanFrom(row), true, nil
}

func (r *Repo) SaveDayPlan(ctx context.Context, p biz.DayPlan) (biz.DayPlan, error) {
	items := make([]schema.DayPlanItem, 0, len(p.Items))
	for _, it := range p.Items {
		items = append(items, schema.DayPlanItem{Symbol: it.Symbol, Trigger: it.Trigger, MaxPct: it.MaxPct, Note: it.Note})
	}
	c := r.clientFor(ctx)
	existing, err := c.DayPlan.Query().Where(dayplan.BookEQ(p.Book), dayplan.TradeDateEQ(planDay(p.Day))).Only(ctx)
	switch {
	case ent.IsNotFound(err):
		row, err := c.DayPlan.Create().SetBook(p.Book).SetTradeDate(planDay(p.Day)).SetOutlook(p.Outlook).
			SetPositionCap(p.PositionCap).SetItems(items).SetOperator(p.Operator).Save(ctx)
		if err != nil {
			return biz.DayPlan{}, err
		}
		return dayPlanFrom(row), nil
	case err != nil:
		return biz.DayPlan{}, err
	default:
		row, err := existing.Update().SetOutlook(p.Outlook).SetPositionCap(p.PositionCap).
			SetItems(items).SetOperator(p.Operator).Save(ctx)
		if err != nil {
			return biz.DayPlan{}, err
		}
		return dayPlanFrom(row), nil
	}
}

func dayPlanFrom(row *ent.DayPlan) biz.DayPlan {
	p := biz.DayPlan{
		Book: row.Book, Day: fromPlanDay(row.TradeDate), Outlook: row.Outlook, PositionCap: row.PositionCap,
		Operator: row.Operator, UpdatedAt: row.UpdatedAt,
	}
	for _, it := range row.Items {
		p.Items = append(p.Items, biz.PlanItem{Symbol: it.Symbol, Trigger: it.Trigger, MaxPct: it.MaxPct, Note: it.Note})
	}
	return p
}
