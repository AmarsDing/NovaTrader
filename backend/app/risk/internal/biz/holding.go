package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/risk"
	"server/pkg/tradecal"
)

// HoldingFill 是一笔成交，HoldingBar 是一根不复权日线。两者用来还原一只持仓的成本口径和持仓以来最高价。
type HoldingFill struct {
	At    time.Time
	Side  risk.Side
	Qty   int
	Price float64
	Bonus bool // 账本登记的送转股，不是成交
}

type HoldingBar struct {
	Day                   time.Time
	High, Close, PreClose float64
}

// HoldingHistory 是一只持仓的全部成交和首笔成交以来的日线，均按时间升序。
type HoldingHistory struct {
	Fills []HoldingFill
	Bars  []HoldingBar
}

// holdingAnchor 是由成交和日线还原的持仓参照。raw 是未除权的买入均价，adj 是折算到最近一根日线口径的均价，
// high 是持仓以来的最高价（同一口径；买入当日的盘中高点无法区分买入前后，不计）。
type holdingAnchor struct {
	raw, adj, high float64
}

// highMark 是盘中见过的最高价。跨日保留，除权日按系数折算。
type highMark struct {
	price float64
	day   string
}

// replayHolding 重放成交和日线。prevOpen 给出上一交易日，两根日线不相邻（缺数据）时不判除权，
// 否则一段缺口期间的涨跌会被误认成除权。
func replayHolding(h HoldingHistory, prevOpen func(time.Time) (time.Time, error)) (holdingAnchor, bool) {
	key := func(t time.Time) string { return t.In(tradecal.Shanghai()).Format("2006-01-02") }
	fills := append([]HoldingFill(nil), h.Fills...)
	sort.SliceStable(fills, func(i, j int) bool { return fills[i].At.Before(fills[j].At) })
	var a holdingAnchor
	qty, next := 0, 0
	apply := func(until string) {
		for ; next < len(fills) && (until == "" || key(fills[next].At) <= until); next++ {
			f := fills[next]
			if f.Bonus { // 送转只加股数，价格口径由日线的除权系数折算
				if qty > 0 {
					qty += f.Qty
				}
				continue
			}
			if f.Qty <= 0 || f.Price <= 0 {
				continue
			}
			if f.Side == risk.Sell {
				if qty -= f.Qty; qty <= 0 {
					qty, a = 0, holdingAnchor{}
				}
				continue
			}
			old, n := float64(qty), float64(f.Qty)
			a.raw = (a.raw*old + f.Price*n) / (old + n)
			a.adj = (a.adj*old + f.Price*n) / (old + n)
			a.high = math.Max(a.high, f.Price)
			qty += f.Qty
		}
	}
	for i, b := range h.Bars {
		day := key(b.Day)
		if i > 0 {
			apply(key(h.Bars[i-1].Day))
		}
		held := qty > 0
		if held && i > 0 {
			if prev, err := prevOpen(b.Day); err == nil && key(prev) == key(h.Bars[i-1].Day) {
				r := exRatio(h.Bars[i-1].Close, b.PreClose)
				a.adj *= r
				a.high *= r
			}
		}
		if held && b.High > 0 {
			a.high = math.Max(a.high, b.High)
		}
		apply(day)
	}
	apply("")
	return a, qty > 0 && a.raw > 0
}

// exRatio 是除权系数：交易所前收盘 / 上一交易日收盘。两者相同或缺任何一个返回 1；
// 比例离谱（低于 0.1 或高于 1）当成脏数据，不折算。
func exRatio(lastClose, preClose float64) float64 {
	if lastClose <= 0 || preClose <= 0 || lastClose-preClose < 0.005 {
		return 1
	}
	if r := preClose / lastClose; r > 0.1 {
		return r
	}
	return 1
}

// todayRatio 是今天的除权系数。调用方持有锁。
func (e *Engine) todayRatio(sym string, preClose float64, now time.Time) float64 {
	ref := e.ref[sym]
	if ref.PrevClose <= 0 || ref.PrevDay.IsZero() {
		return 1
	}
	prev, err := e.cal.PrevOpen(now)
	if err != nil || e.dayKey(prev) != e.dayKey(ref.PrevDay) {
		return 1
	}
	return exRatio(ref.PrevClose, preClose)
}

// holdingFactor 返回把账本口径（成本、止损、止盈）换算到今天价格口径的系数。
// 账本拿到分红送转明细时会自己调整（ExAdjusted，或成本已更接近折算后的均价），此时返回 1；
// 没拿到明细、含配股或实盘待核对时账本不动：10 送 10 之后成本仍是 10 元而现价 5 元，要在这里折算。调用方持有锁。
func (e *Engine) holdingFactor(key string, h risk.Holding, today float64) float64 {
	if h.ExAdjusted {
		return 1
	}
	a, ok := e.anchors[key]
	if !ok {
		return today
	}
	want := a.adj * today
	if want >= a.raw-1e-9 || math.Abs(h.AvgCost-want) <= math.Abs(h.AvgCost-a.raw) {
		return 1
	}
	return want / a.raw
}

// restate 把账本口径的成本和止损止盈折算到今天的价格口径。
func restate(h risk.Holding, factor float64) risk.Holding {
	h.AvgCost *= factor
	h.StopPrice *= factor
	h.TakePrice *= factor
	return h
}

// raiseHigh 用现价和历史还原的最高价推高水位线，返回今天口径下的最高价。调用方持有写锁。
func (e *Engine) raiseHigh(key string, last, today float64, day string) float64 {
	m := e.highs[key]
	if m.day != "" && m.day != day {
		m.price *= today
	}
	if a, ok := e.anchors[key]; ok {
		m.price = math.Max(m.price, a.high*today)
	}
	m.price, m.day = math.Max(m.price, last), day
	e.highs[key] = m
	return m.price
}

// exRightsDrop 是今天除权让未调整账本少掉的市值，不是亏损。调用方持有锁。
func (e *Engine) exRightsDrop(acct risk.Account, now time.Time) float64 {
	drop := 0.0
	for sym, h := range acct.Holdings {
		c, ok := e.cache[sym]
		if !ok || e.dayKey(c.snap.Time) != e.dayKey(now) {
			continue
		}
		today := e.todayRatio(sym, c.snap.PreClose, now)
		if today == 1 || e.holdingFactor(string(acct.Type)+"|"+sym, h, today) == 1 {
			continue
		}
		drop += float64(h.Available) * (e.ref[sym].PrevClose - c.snap.PreClose)
	}
	return drop
}

// refreshAnchors 重读持仓的成交与日线。读失败保留上一次的结果，只告警。
func (e *Engine) refreshAnchors(ctx context.Context) {
	e.mu.Lock()
	e.anchorsAt = e.now()
	want := map[risk.AccountType][]string{}
	for t, a := range e.accounts {
		for sym, h := range a.Holdings {
			if h.Quantity > 0 {
				want[t] = append(want[t], sym)
			}
		}
	}
	e.mu.Unlock()
	for t, syms := range want {
		sort.Strings(syms)
		got, err := e.repo.HoldingHistory(ctx, t, syms)
		if err != nil {
			e.log.Warnf("load holding history %s: %v", t, err)
			continue
		}
		e.mu.Lock()
		for sym, h := range got {
			if a, ok := replayHolding(h, e.cal.PrevOpen); ok {
				e.anchors[string(t)+"|"+sym] = a
			}
		}
		e.mu.Unlock()
	}
}

// notice 排队一条需要人看到的风控提示，同一 key 在 every 内只发一次；Tick 负责落库，
// 不在校验和盯盘的热路径上写库。调用方持有写锁。
func (e *Engine) notice(key, msg string, every time.Duration) {
	now := e.now()
	if at, ok := e.noticed[key]; ok && now.Sub(at) < every {
		return
	}
	e.noticed[key] = now
	e.notices = append(e.notices, msg)
}

func (e *Engine) flushNotices(ctx context.Context) {
	e.mu.Lock()
	list := e.notices
	e.notices = nil
	e.mu.Unlock()
	for i, msg := range list {
		if err := e.repo.SaveAlert(ctx, msg); err != nil {
			e.log.Errorf("save notice: %v", err)
			e.mu.Lock()
			e.notices = append(append([]string(nil), list[i:]...), e.notices...)
			e.mu.Unlock()
			return
		}
	}
}

// approval 记一笔当日已放行的委托，用来识别同一编号的二次过审。
type approval struct {
	account risk.AccountType
	symbol  string
	side    risk.Side
	price   float64
	asked   int // 最初申报的数量
	volume  int // 放行的数量
	at      time.Time
}

// same 判断是不是同一笔委托再次过审：数量只能是最初申报数或上次放行数。
func (a approval) same(o risk.Order) bool {
	return a.account == o.Account && a.symbol == o.Symbol && a.side == o.Side &&
		math.Abs(a.price-o.Price) < 1e-6 && (o.Volume == a.asked || o.Volume == a.volume)
}

// gate 是规则链之外的账户守卫，返回拒绝原因。买入要求账本完整、已对账、没有悬而未决的放行；
// 卖出只减仓，只要求账户快照新鲜：日初权益未知与卖出无关；对账不平时账本停的是开仓，
// 人工仍须能卖，自动单则因持仓数量不可信继续拦。调用方持有锁。
func (e *Engine) gate(o risk.Order, now time.Time, p risk.Params) string {
	state, known := e.accountStates[o.Account]
	const notReady = "账户完整快照缺失、过期、日初权益未知或对账未就绪"
	if !known {
		return notReady
	}
	if o.Side == risk.Sell {
		trusted := state.Reconciliation.Status == "matched" ||
			state.Reconciliation.Status == "blocked" && o.Source == risk.Manual
		if !state.Fresh(now, p.AccountMaxAge) || !trusted {
			return notReady
		}
		return ""
	}
	if !state.Ready(now, p.AccountMaxAge) {
		return notReady
	}
	for id, r := range e.reservations {
		if id != o.ClientID && r.account == o.Account && r.Side != risk.Sell && now.Sub(r.At) > reservationTTL {
			return "已批准委托仍未进入账户账本，请核对原委托"
		}
	}
	return ""
}

// settleReservations 清理不会再入账的预留。卖单预留过了 TTL 就不再占可卖数量：trade 自己的账本仍会
// 挡住超卖，而丢失的预留会让止损一直报不出去。买单预留要有证据才放：trade 在同一把锁里先过审后落库，
// 且快照列出当日全部委托，所以放行 5 分钟之后形成的已对账快照里仍没有这个编号，说明委托从未入账
// （例如过审后最终检查没通过）。调用方持有写锁。
func (e *Engine) settleReservations(now time.Time) {
	for id, r := range e.reservations {
		if r.Side == risk.Sell {
			if now.Sub(r.At) > reservationTTL {
				delete(e.reservations, id)
			}
			continue
		}
		state, ok := e.accountStates[r.account]
		if ok && state.Ready(now, e.params.AccountMaxAge) && state.AsOf.Sub(r.At) > reservationAbandon {
			delete(e.reservations, id)
			e.notice("abandon|"+id, fmt.Sprintf("%s 买单 %s（%s）放行后 %d 分钟仍未入账，已释放预留额度",
				r.account, id, r.Symbol, int(reservationAbandon.Minutes())), time.Hour)
		}
	}
}

// marketAge 是市场状态的年龄，扣掉午休。
func marketAge(at, now time.Time) time.Duration {
	n := now.In(tradecal.Shanghai())
	age := n.Sub(at)
	noon := time.Date(n.Year(), n.Month(), n.Day(), 11, 30, 0, 0, tradecal.Shanghai())
	reopen := noon.Add(90 * time.Minute)
	from, to := at, n
	if from.Before(noon) {
		from = noon
	}
	if to.After(reopen) {
		to = reopen
	}
	if to.After(from) {
		age -= to.Sub(from)
	}
	return age
}

// 以下撤销原因来自 trade：委托还没到柜台，或由柜台收盘清理，不是主动撤单，不进撤单率。
var notCancels = map[string]bool{"确认超时作废": true, "确认已放弃": true, "柜台过期": true}

// NotCancelReasons 供 data 层恢复当日撤单数时用同一口径。
func NotCancelReasons() []string {
	out := make([]string, 0, len(notCancels))
	for r := range notCancels {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// accountType 兼容两种写法：trade.order 实际只带 book，旧载荷带 account_type。
func (p OrderActionPayload) accountType() risk.AccountType {
	if p.AccountType != "" {
		return p.AccountType
	}
	switch strings.ToLower(p.Book) {
	case "live":
		return risk.LIVE
	case "paper":
		return risk.SIM
	}
	return ""
}

func (p OrderActionPayload) cancelled() bool {
	return p.Action == "cancel" || p.Status == "cancelled" && !notCancels[p.Reason]
}
