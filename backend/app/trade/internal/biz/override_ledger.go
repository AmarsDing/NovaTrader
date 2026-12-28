package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"server/pkg/ashare"
	"server/pkg/brokerif"
	"server/pkg/brokerif/sim"
	"server/pkg/tradecal"
)

// 干预成绩账本：每次人工改动机器建议，都用同一口径算三条线——完全照机器、实际、完全不做。
//
// 口径（改动会让新旧结果不可比，改时必须同时抬高 LedgerVersion）：
//   - 持有到建议当日之后第 5 个交易日收盘；停牌或一字跌停卖不掉就顺延，最多 20 个交易日。
//   - 三条线都扣买卖两端的佣金、印花税、过户费；除权用复权因子折回到建议当日价格。
//   - 能用真实成交就用真实成交；只有反事实才撮合，规则与模拟盘同一个 sim.Match。
//   - 卖出建议以「建议卖出的那部分股份」为对象：不做 = 一直拿着，照机器 = 按建议卖掉。
const (
	LedgerVersion       = 2 // 2：「实际」线计入追价子单的成交
	LedgerHorizonDays   = 5
	ledgerExitGraceDays = 20
	// LedgerMinSamples 以下只展示记录，不下「比机器强/弱」的结论。
	LedgerMinSamples = 30
	// ledgerMinDays 是下结论还需要的不同交易日数：同一天的几次干预受同一行情影响，不算独立证据。
	ledgerMinDays = 10
)

const (
	LedgerBasisReal    = "real_fill"    // 真实成交
	LedgerBasisScaled  = "real_price"   // 同价委托的真实成交价，数量换成机器建议的数量
	LedgerBasisMinute  = "minute_match" // 建议之后的分钟线撮合
	LedgerBasisDaily   = "daily_bound"  // 没有分钟线：只有收盘价仍满足限价才算成交，偏保守
	LedgerBasisNothing = "nothing"      // 没有下单
)

// LedgerBar 是结算用的一根不复权 K 线，缺任何价格的行由数据层丢弃。
type LedgerBar struct {
	At                          time.Time
	Open, High, Low, Close, Pre float64
	Adj                         float64
	Volume                      int64
}

// LedgerMarket 是结算一条记录要的行情。Minute 只含建议当日。
type LedgerMarket struct {
	Minute, Daily []LedgerBar
	ST            bool
}

// LedgerLine 是一条线的结果。没成交时 FillPrice 为空，不用 0 冒充成交价。
type LedgerLine struct {
	Volume    int      `json:"volume"`
	FillPrice *float64 `json:"fill_price"`
	ExitPrice *float64 `json:"exit_price"`
	Cost      float64  `json:"cost"`
	PnL       float64  `json:"pnl"`
	Basis     string   `json:"basis"`
	Note      string   `json:"note,omitempty"`
}

type LedgerResult struct {
	Version    int         `json:"version"`
	Unresolved string      `json:"unresolved,omitempty"`
	Machine    *LedgerLine `json:"machine,omitempty"`
	Actual     *LedgerLine `json:"actual,omitempty"`
	Nothing    *LedgerLine `json:"nothing,omitempty"`
	Net        *float64    `json:"net,omitempty"` // 实际 − 完全照机器，元
	EntryDay   string      `json:"entry_day,omitempty"`
	ExitDay    string      `json:"exit_day,omitempty"`
}

// LedgerInput 是一条待结算的干预。HasOrder 为假表示这次没有委托发出（否决、超时）。
type LedgerInput struct {
	Symbol, Side, Action string
	Price                float64
	Volume               int
	DecidedAt            time.Time
	HasOrder             bool
	ActualPrice          float64
	ActualVolume         int
	OrderDone            bool
	Fills                []Fill
	Market               LedgerMarket
	Fee                  ashare.Fee
	Match                sim.MatchRule
	Now                  time.Time
}

func shDay(t time.Time) string { return t.In(tradecal.Shanghai()).Format("2006-01-02") }

func ledgerBand(sym string, st bool, b LedgerBar) (up, down float64) {
	if b.Pre <= 0 {
		return 0, 0
	}
	ratio, err := ashare.RatioOn(sym, st, b.At)
	if err != nil || ratio <= 0 {
		return 0, 0
	}
	return ashare.Limit(b.Pre, ratio)
}

// SettleIntervention 结算一条干预。done=false 表示还没到期或行情没齐，reason 说明在等什么；
// done=true 且 Unresolved 非空表示行情缺口已确定补不上，这条永远不计入成绩。
func SettleIntervention(in LedgerInput) (res LedgerResult, done bool, reason string) {
	res.Version = LedgerVersion
	cal := tradecal.Default
	entryDay := shDay(in.DecidedAt)
	res.EntryDay = entryDay
	target := in.DecidedAt
	var err error
	for i := 0; i < LedgerHorizonDays; i++ {
		if target, err = cal.NextOpen(target); err != nil {
			return res, false, "交易日历缺口，暂时无法确定到期日"
		}
	}
	targetDay := shDay(target)
	closed := func(day string) bool {
		n := in.Now.In(tradecal.Shanghai())
		return day < shDay(n) || (day == shDay(n) && n.Hour()*60+n.Minute() >= 15*60+30)
	}
	if !closed(targetDay) {
		return res, false, "未满 5 个交易日"
	}
	if in.HasOrder && !in.OrderDone {
		return res, false, "委托还没有终结"
	}
	deadline := target
	for i := 0; i < ledgerExitGraceDays; i++ {
		if deadline, err = cal.NextOpen(deadline); err != nil {
			break
		}
	}
	expired := err == nil && closed(shDay(deadline))
	missing := func(why string) (LedgerResult, bool, string) {
		if expired {
			res.Unresolved = why
			return res, true, why
		}
		return res, false, why
	}

	daily := append([]LedgerBar{}, in.Market.Daily...)
	sort.Slice(daily, func(i, j int) bool { return daily[i].At.Before(daily[j].At) })
	var entry, exit *LedgerBar
	for i := range daily {
		b := &daily[i]
		day := shDay(b.At)
		if day == entryDay {
			entry = b
		}
		if exit == nil && day >= targetDay && closed(day) && b.Volume > 0 && b.Close > 0 {
			if _, down := ledgerBand(in.Symbol, in.Market.ST, *b); down > 0 && b.High <= down+1e-9 {
				continue // 一字跌停卖不掉，顺延
			}
			exit = b
		}
	}
	if entry == nil {
		return missing("缺建议当日日线")
	}
	if exit == nil {
		return missing("到期后一直停牌、跌停或缺日线")
	}
	res.ExitDay = shDay(exit.At)
	exitPx := exit.Close
	if entry.Adj > 0 && exit.Adj > 0 {
		exitPx *= exit.Adj / entry.Adj
	}

	sell := in.Side == string(brokerif.Sell)
	fee := func(amount float64, isSell bool, day time.Time) float64 {
		if amount <= 0 {
			return 0
		}
		return in.Fee.On(day).Cost(amount, isSell)
	}
	stake := max(in.Volume, in.ActualVolume)
	line := func(qty int, avg, entryFee float64, basis, note string) *LedgerLine {
		l := &LedgerLine{Volume: qty, Basis: basis, Note: note}
		if qty > 0 {
			p := avg
			l.FillPrice = &p
		} else {
			entryFee = 0
		}
		x := exitPx
		q := float64(qty)
		if !sell {
			if qty > 0 {
				l.ExitPrice = &x
				l.Cost = entryFee + fee(q*exitPx, true, exit.At)
				l.PnL = q*(exitPx-avg) - l.Cost
			}
			return l
		}
		rest := float64(stake - qty)
		if rest > 0 {
			l.ExitPrice = &x
		}
		l.Cost = entryFee + fee(rest*exitPx, true, exit.At)
		l.PnL = q*(avg-in.Price) + rest*(exitPx-in.Price) - l.Cost
		return l
	}

	// 实际：只认真实成交。
	aQty, aAmt, aFee := 0, 0.0, 0.0
	for _, f := range in.Fills {
		aQty += f.Qty
		aAmt += f.Price * float64(f.Qty)
		aFee += f.Fee
	}
	aAvg := 0.0
	switch {
	case !in.HasOrder:
		res.Actual = line(0, 0, 0, LedgerBasisNothing, "没有下单")
	case aQty == 0:
		res.Actual = line(0, 0, 0, LedgerBasisReal, "委托没有成交")
	default:
		aAvg = aAmt / float64(aQty)
		res.Actual = line(aQty, aAvg, aFee, LedgerBasisReal, "")
	}
	res.Nothing = line(0, 0, 0, LedgerBasisNothing, "")

	samePrice := math.Abs(in.ActualPrice-in.Price) < 1e-9
	switch {
	case in.HasOrder && samePrice && in.ActualVolume == in.Volume:
		// 没有改动：两条线就是同一笔委托，另行撮合只会把模型误差算成「干预贡献」。
		same := *res.Actual
		res.Machine = &same
	case in.HasOrder && samePrice:
		qty := in.Volume
		if aQty < in.ActualVolume {
			qty = min(aQty, in.Volume) // 小单都没成交完，更大的同价单不会成交更多
		}
		res.Machine = line(qty, aAvg, fee(aAvg*float64(qty), sell, entry.At), LedgerBasisScaled, "")
	default:
		qty, avg, basis, note := ledgerMatch(in, *entry)
		res.Machine = line(qty, avg, fee(avg*float64(qty), sell, entry.At), basis, note)
	}
	net := res.Actual.PnL - res.Machine.PnL
	res.Net = &net
	return res, true, ""
}

// ledgerMatch 模拟「当时照机器原价原量下单」能成交多少。只用建议时刻之后开始的分钟线，避免偷看。
func ledgerMatch(in LedgerInput, entry LedgerBar) (int, float64, string, string) {
	side := brokerif.Side(in.Side)
	up, down := ledgerBand(in.Symbol, in.Market.ST, entry)
	rule := in.Match
	rule.QueueFill = nil // 排队抽签带随机性，账本必须可重算
	if len(in.Market.Minute) > 0 {
		bars := append([]LedgerBar{}, in.Market.Minute...)
		sort.Slice(bars, func(i, j int) bool { return bars[i].At.Before(bars[j].At) })
		qty, amt, note := 0, 0.0, "建议之后没有成交机会"
		for _, b := range bars {
			if b.At.Before(in.DecidedAt) || shDay(b.At) != shDay(in.DecidedAt) || qty >= in.Volume {
				continue
			}
			got := sim.Match(in.Symbol, side, in.Volume-qty, in.Volume-qty, in.Price, sim.Quote{
				Open: b.Open, High: b.High, Low: b.Low, Volume: b.Volume, LimitUp: up, LimitDown: down,
			}, rule)
			if got.Qty > 0 {
				qty += got.Qty
				amt += got.Price * float64(got.Qty)
			} else if got.Reason != "" {
				note = got.Reason
			}
		}
		if qty == 0 {
			return 0, 0, LedgerBasisMinute, note
		}
		note = ""
		if qty < in.Volume {
			note = "只能成交一部分"
		}
		return qty, amt / float64(qty), LedgerBasisMinute, note
	}
	// 没有分钟线时，日内最低/最高价可能出现在建议之前，用它会偷看；收盘一定在建议之后。
	hit := entry.Close <= in.Price+1e-9 && !(up > 0 && entry.Close >= up-1e-9)
	if side == brokerif.Sell {
		hit = entry.Close >= in.Price-1e-9 && !(down > 0 && entry.Close <= down+1e-9)
	}
	if !hit || entry.Volume <= 0 {
		return 0, 0, LedgerBasisDaily, "缺分钟线，收盘价不满足限价，按未成交算"
	}
	qty := in.Volume
	if rule.VolumeCap > 0 {
		if limit := int(float64(entry.Volume) * rule.VolumeCap); limit < qty {
			qty = limit / 100 * 100
		}
	}
	return qty, in.Price, LedgerBasisDaily, "缺分钟线，按收盘仍满足限价算成交"
}

// OverrideLedgerStore 提供结算所需的读写。MemStore 不实现时账本只展示记录，不结算。
type OverrideLedgerStore interface {
	// ListLedgerPending 返回还没结算的 signal 类干预，旧的在前。
	ListLedgerPending(ctx context.Context, before time.Time, limit int) ([]OverrideLogEntry, error)
	// SaveLedger 写结算结果；已结算的行不得改写。
	SaveLedger(ctx context.Context, id int, result map[string]any, at time.Time) error
	LedgerMarket(ctx context.Context, symbol string, decidedAt, until time.Time) (LedgerMarket, error)
}

func mapNum(m map[string]any, key string) float64 {
	switch v := m[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	}
	return 0
}

func mapStr(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

// chainFills 汇总一笔委托及其追价子单（根编号#1、#2…）的成交；整条链都到终态才算结束。
// 只看原单会漏掉追价补上的部分，把「实际」线算少，凭空得出人工干预亏钱或赚钱的结论。
func (e *Engine) chainFills(ctx context.Context, order Order) ([]Fill, bool, error) {
	var out []Fill
	done := true
	root, gen := splitChase(order.ClientOrderID)
	for {
		fills, err := e.orderFills(ctx, order)
		if err != nil {
			return nil, false, err
		}
		out = append(out, fills...)
		done = done && isTerminal(order.Status)
		gen++
		next, found, err := e.store.LoadOrder(ctx, root+"#"+strconv.Itoa(gen))
		if err != nil {
			return nil, false, err
		}
		if !found || next.Book != order.Book || next.Symbol != order.Symbol || next.Side != order.Side {
			return out, done, nil
		}
		order = next
	}
}

// SettleOverrides 结算到期的干预。单条失败不影响其他条；返回本次结算条数。
func (e *Engine) SettleOverrides(ctx context.Context) (int, error) {
	store, ok := e.store.(OverrideLedgerStore)
	if !ok {
		return 0, nil
	}
	now := e.clock()
	rows, err := store.ListLedgerPending(ctx, now.AddDate(0, 0, -LedgerHorizonDays), 200)
	if err != nil {
		return 0, err
	}
	n := 0
	var firstErr error
	for _, row := range rows {
		res, done, err := e.settleOverride(ctx, store, row, now)
		if err == nil && done {
			var raw []byte
			out := map[string]any{}
			if raw, err = json.Marshal(res); err == nil {
				if err = json.Unmarshal(raw, &out); err == nil {
					err = store.SaveLedger(ctx, row.ID, out, now)
				}
			}
			if err == nil {
				n++
			}
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("结算干预 %d: %w", row.ID, err)
		}
	}
	return n, firstErr
}

func (e *Engine) settleOverride(ctx context.Context, store OverrideLedgerStore, row OverrideLogEntry, now time.Time) (LedgerResult, bool, error) {
	in := LedgerInput{
		Symbol: mapStr(row.BeforeJSON, "symbol"), Side: strings.ToLower(mapStr(row.BeforeJSON, "side")), Action: row.Action,
		Price: mapNum(row.BeforeJSON, "price"), Volume: int(mapNum(row.BeforeJSON, "volume")),
		DecidedAt: row.CreatedAt, Fee: e.set.Fee, Match: e.set.Match, Now: now,
	}
	if in.Symbol == "" || in.Price <= 0 || in.Volume <= 0 || (in.Side != "buy" && in.Side != "sell") {
		return LedgerResult{Version: LedgerVersion, Unresolved: "记录里没有完整的机器原建议"}, true, nil
	}
	if id := mapStr(row.AfterJSON, "client_order_id"); id != "" {
		order, found, err := e.store.LoadOrder(ctx, id)
		if err != nil {
			return LedgerResult{}, false, err
		}
		if !found {
			return LedgerResult{Version: LedgerVersion, Unresolved: "找不到对应委托"}, true, nil
		}
		fills, done, err := e.chainFills(ctx, order)
		if err != nil {
			return LedgerResult{}, false, err
		}
		in.HasOrder, in.ActualPrice, in.ActualVolume, in.Fills, in.OrderDone = true, order.Price, order.Volume, fills, done
		if v := int(mapNum(row.AfterJSON, "decided_volume")); v > 0 {
			in.ActualVolume = v
		}
	}
	mk, err := store.LedgerMarket(ctx, in.Symbol, row.CreatedAt, now)
	if err != nil {
		return LedgerResult{}, false, err
	}
	in.Market = mk
	res, done, _ := SettleIntervention(in)
	return res, done, nil
}

type LedgerRow struct {
	ID            int            `json:"id"`
	At            time.Time      `json:"at"`
	Account       string         `json:"account"`
	Symbol        string         `json:"symbol"`
	Side          string         `json:"side"`
	Action        string         `json:"action"`
	ReasonCode    string         `json:"reason_code"`
	Note          string         `json:"note,omitempty"`
	Actor         string         `json:"actor"`
	SignalID      string         `json:"signal_id"`
	MachinePrice  *float64       `json:"machine_price"`
	MachineVolume *int           `json:"machine_volume"`
	DecidedPrice  *float64       `json:"decided_price"`
	DecidedVolume *int           `json:"decided_volume"`
	Snapshot      map[string]any `json:"snapshot,omitempty"`
	Status        string         `json:"status"` // pending / settled / unresolved
	StatusText    string         `json:"status_text"`
	Result        *LedgerResult  `json:"result,omitempty"`
	countsAsHuman bool
	timedOut      bool
}

type LedgerGroup struct {
	Key     string   `json:"key"`
	Count   int      `json:"count"`
	Settled int      `json:"settled"`
	Net     *float64 `json:"net"`
}

// InterventionLedger 是账本报表。金额单位元；没有已结算样本时三条线与净贡献都为 null。
type InterventionLedger struct {
	Account       string        `json:"account"`
	HorizonDays   int           `json:"horizon_days"`
	MinSamples    int           `json:"min_samples"`
	Interventions int           `json:"interventions"` // 改动过建议的次数（否决、减半、小调），不含原样批准与超时
	Settled       int           `json:"settled"`
	Pending       int           `json:"pending"`
	Unresolved    int           `json:"unresolved"`
	Approvals     int           `json:"approvals"`
	Machine       *float64      `json:"machine"`
	Actual        *float64      `json:"actual"`
	Nothing       *float64      `json:"nothing"`
	Net           *float64      `json:"net"`
	NetLow        *float64      `json:"net_low"`
	NetHigh       *float64      `json:"net_high"`
	Verdict       string        `json:"verdict"` // insufficient / better / worse / unclear
	VerdictText   string        `json:"verdict_text"`
	Timeouts      int           `json:"timeouts"`
	TimeoutNet    *float64      `json:"timeout_net"` // 超时没下单相对照机器的差额，不算人的判断
	ByAction      []LedgerGroup `json:"by_action"`
	ByReason      []LedgerGroup `json:"by_reason"`
	Rows          []LedgerRow   `json:"rows"`
}

func ledgerRowFrom(e OverrideLogEntry) LedgerRow {
	r := LedgerRow{
		ID: e.ID, At: e.CreatedAt, Account: mapStr(e.BeforeJSON, "account"), Symbol: mapStr(e.BeforeJSON, "symbol"),
		Side: mapStr(e.BeforeJSON, "side"), Action: e.Action, ReasonCode: e.ReasonCode, Actor: e.Actor,
		Note: mapStr(e.AfterJSON, "note"), SignalID: mapStr(e.BeforeJSON, "signal_id"), Status: "pending", StatusText: "未满 5 个交易日或行情未齐",
	}
	if v := mapNum(e.BeforeJSON, "price"); v > 0 {
		r.MachinePrice = &v
	}
	if v := int(mapNum(e.BeforeJSON, "volume")); v > 0 {
		r.MachineVolume = &v
	}
	if v := mapNum(e.AfterJSON, "decided_price"); v > 0 {
		r.DecidedPrice = &v
	}
	if _, ok := e.AfterJSON["decided_volume"]; ok {
		v := int(mapNum(e.AfterJSON, "decided_volume"))
		r.DecidedVolume = &v
	}
	if snap, ok := e.BeforeJSON["snapshot"].(map[string]any); ok {
		r.Snapshot = snap
	}
	switch strings.ToLower(e.Action) {
	case "veto", "halve", "adjust":
		r.countsAsHuman = true
	case "timeout_cancel":
		r.timedOut = true
	}
	if e.LedgerSettledAt != nil && e.Ledger != nil {
		var res LedgerResult
		if raw, err := json.Marshal(e.Ledger); err == nil && json.Unmarshal(raw, &res) == nil {
			r.Result = &res
			if res.Unresolved != "" || res.Net == nil {
				r.Status, r.StatusText = "unresolved", res.Unresolved
			} else {
				r.Status, r.StatusText = "settled", "已结算"
			}
		}
	}
	return r
}

// BuildInterventionLedger 汇总。rows 新的在前；同一账户同一信号只取最后一次决定，
// 避免「先否决、又批准」把同一笔钱算两遍。
func BuildInterventionLedger(account string, entries []OverrideLogEntry) InterventionLedger {
	out := InterventionLedger{Account: account, HorizonDays: LedgerHorizonDays, MinSamples: LedgerMinSamples, Rows: []LedgerRow{}, ByAction: []LedgerGroup{}, ByReason: []LedgerGroup{}}
	seen := map[string]bool{}
	add := func(p **float64, v float64) {
		if *p == nil {
			*p = new(float64)
		}
		**p += v
	}
	actions, reasons := map[string]*LedgerGroup{}, map[string]*LedgerGroup{}
	days := map[string]float64{}
	for _, e := range entries {
		if e.TargetType != "signal" {
			continue
		}
		r := ledgerRowFrom(e)
		if account != "" && !strings.EqualFold(r.Account, account) {
			continue
		}
		key := r.Account + "|" + e.TargetID
		if seen[key] {
			continue
		}
		seen[key] = true
		out.Rows = append(out.Rows, r)
		settled := r.Status == "settled"
		if r.timedOut {
			out.Timeouts++
			if settled {
				add(&out.TimeoutNet, *r.Result.Net)
			}
			continue
		}
		if settled {
			add(&out.Machine, r.Result.Machine.PnL)
			add(&out.Actual, r.Result.Actual.PnL)
			add(&out.Nothing, r.Result.Nothing.PnL)
		}
		if !r.countsAsHuman {
			out.Approvals++
			continue
		}
		out.Interventions++
		switch r.Status {
		case "settled":
			out.Settled++
			add(&out.Net, *r.Result.Net)
			days[r.Result.EntryDay] += *r.Result.Net
		case "unresolved":
			out.Unresolved++
		default:
			out.Pending++
		}
		reason := r.ReasonCode
		if reason == "" {
			reason = "unspecified"
		}
		for _, g := range []struct {
			m map[string]*LedgerGroup
			k string
		}{{actions, r.Action}, {reasons, reason}} {
			cur := g.m[g.k]
			if cur == nil {
				cur = &LedgerGroup{Key: g.k}
				g.m[g.k] = cur
			}
			cur.Count++
			if settled {
				cur.Settled++
				add(&cur.Net, *r.Result.Net)
			}
		}
	}
	flat := func(m map[string]*LedgerGroup) []LedgerGroup {
		list := []LedgerGroup{}
		for _, g := range m {
			list = append(list, *g)
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].Count != list[j].Count {
				return list[i].Count > list[j].Count
			}
			return list[i].Key < list[j].Key
		})
		return list
	}
	out.ByAction, out.ByReason = flat(actions), flat(reasons)
	out.Verdict = "insufficient"
	if out.Settled < LedgerMinSamples {
		out.VerdictText = fmt.Sprintf("已结算 %d 次，不足 %d 次，只展示记录，不下结论", out.Settled, LedgerMinSamples)
		return out
	}
	if len(days) < ledgerMinDays {
		out.VerdictText = fmt.Sprintf("干预集中在 %d 个交易日，不足 %d 天，不下结论", len(days), ledgerMinDays)
		return out
	}
	// 区间按交易日聚合：同一天多次干预常赌同一方向，当成独立样本会把区间算得过窄。
	n := float64(len(days))
	mean := *out.Net / n
	ss := 0.0
	for _, v := range days {
		ss += (v - mean) * (v - mean)
	}
	half := (1.96 + 2.5/(n-1)) * math.Sqrt(ss/(n-1)) * math.Sqrt(n)
	low, high := *out.Net-half, *out.Net+half
	out.NetLow, out.NetHigh = &low, &high
	switch {
	case low > 0:
		out.Verdict, out.VerdictText = "better", "这段时间你的改动比照机器多赚，95% 区间不含 0"
	case high < 0:
		out.Verdict, out.VerdictText = "worse", "这段时间你的改动比照机器少赚，95% 区间不含 0"
	default:
		out.Verdict, out.VerdictText = "unclear", "区间跨 0，看不出你的改动比照机器更好或更差"
	}
	return out
}

// InterventionLedger 读取账本。读之前顺手结算到期的记录；结算失败不挡查看。
func (e *Engine) InterventionLedger(ctx context.Context, account string, limit int) (InterventionLedger, error) {
	book, err := bookOf(account)
	if err != nil {
		return InterventionLedger{}, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	if _, err := e.SettleOverrides(ctx); err != nil {
		e.log.Warnf("override ledger settle: %v", err)
	}
	if limit <= 0 || limit > 2000 {
		limit = 1000
	}
	rows, err := e.hitl.store.ListOverrides(ctx, OverrideAlphaFilter{TargetType: "signal", Limit: limit})
	if err != nil {
		return InterventionLedger{}, err
	}
	return BuildInterventionLedger(accountOf(book), rows), nil
}
