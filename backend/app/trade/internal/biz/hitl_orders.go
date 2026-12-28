package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"server/pkg/ashare"
	"server/pkg/brokerif"
	"server/pkg/decision"
	"server/pkg/rules"
)

// 本文件把人工裁决接到真正等人点头的两处：LIVE 待确认委托、SIM 需确认的条件计划。
// 工单由数据库里的委托/计划推出来，不另存一份，重启后不会丢，也不会和委托状态打架。

const (
	DefaultAdjustVolumePct = 0.20
	DefaultAdjustPricePct  = 0.005
	maxAdjustVolumePct     = 0.50
	maxAdjustPricePct      = 0.02
	// adjustCooldown 是放宽可调范围后的冷静期：下单当口临时放宽不能立刻用上。
	adjustCooldown = 10 * time.Minute

	planTicketPrefix = "plan:"
)

// AdjustBounds 是一张工单允许小幅修改的范围。为空表示这张单只能批准或否决。
type AdjustBounds struct {
	MinVolume int     `json:"min_volume"`
	MaxVolume int     `json:"max_volume"`
	MinPrice  float64 `json:"min_price"`
	MaxPrice  float64 `json:"max_price"`
	VolumePct float64 `json:"volume_pct"`
	PricePct  float64 `json:"price_pct"`
}

// EffectiveAdjust 返回此刻生效的可调幅度：放宽要过冷静期，收紧立即生效。
func (c AutonomyConfig) EffectiveAdjust(now time.Time) (volumePct, pricePct float64) {
	volumePct, pricePct = *orPct(c.AdjustVolumePct, DefaultAdjustVolumePct), *orPct(c.AdjustPricePct, DefaultAdjustPricePct)
	if c.AdjustEffectiveAt != nil && now.Before(*c.AdjustEffectiveAt) {
		volumePct = math.Min(volumePct, *orPct(c.PrevAdjustVolumePct, 0))
		pricePct = math.Min(pricePct, *orPct(c.PrevAdjustPricePct, 0))
	}
	return
}

func orPct(p *float64, def float64) *float64 {
	if p == nil {
		return &def
	}
	return p
}

func (c *AutonomyConfig) normalizeAdjust() error {
	for _, it := range []struct {
		p    *float64
		max  float64
		name string
	}{{c.AdjustVolumePct, maxAdjustVolumePct, "数量"}, {c.AdjustPricePct, maxAdjustPricePct, "价格"}} {
		if it.p != nil && (math.IsNaN(*it.p) || *it.p < 0 || *it.p > it.max) {
			return fmt.Errorf("%w: 审批时%s可调幅度必须在 0 到 %.1f%% 之间", ErrInvalid, it.name, it.max*100)
		}
	}
	return nil
}

// applyAdjustCooldown 在保存设置时记录「放宽」的生效时刻。
func applyAdjustCooldown(prev, next AutonomyConfig, now time.Time) AutonomyConfig {
	oldV, oldP := prev.EffectiveAdjust(now)
	newV, newP := *orPct(next.AdjustVolumePct, DefaultAdjustVolumePct), *orPct(next.AdjustPricePct, DefaultAdjustPricePct)
	next.PrevAdjustVolumePct, next.PrevAdjustPricePct, next.AdjustEffectiveAt = nil, nil, nil
	if newV > oldV+1e-12 || newP > oldP+1e-12 {
		at := now.Add(adjustCooldown)
		next.PrevAdjustVolumePct, next.PrevAdjustPricePct, next.AdjustEffectiveAt = &oldV, &oldP, &at
	}
	return next
}

// adjustBounds 算可调范围。买入可以一直减到一手（更保守），加量不超过幅度；
// 卖出是在减风险，少卖并不更保守，所以加减都限制在幅度内。maxNotional>0 时买入金额不得超过它。
func adjustBounds(sym, side string, price float64, volume int, volPct, pricePct, maxNotional float64) *AdjustBounds {
	b := AdjustBounds{VolumePct: volPct, PricePct: pricePct, MinPrice: price, MaxPrice: price, MinVolume: volume, MaxVolume: volume}
	tick := func(v float64) float64 { return math.Round(v*100) / 100 }
	if lo := math.Ceil(price*(1-pricePct)*100-1e-6) / 100; lo <= price {
		b.MinPrice = tick(lo)
	}
	if hi := math.Floor(price*(1+pricePct)*100+1e-6) / 100; hi >= price {
		b.MaxPrice = tick(hi)
	}
	up := int(math.Floor(float64(volume)*(1+volPct) + 1e-6))
	if side == string(brokerif.Buy) {
		if n, err := ashare.RoundBuy(sym, up); err == nil && n > volume {
			b.MaxVolume = n
		}
		for _, lot := range []int{100, 200} {
			if n, err := ashare.RoundBuy(sym, lot); err == nil && n == lot && lot < volume {
				b.MinVolume = lot
				break
			}
		}
		if maxNotional > 0 && float64(b.MaxVolume)*price > maxNotional {
			b.MaxVolume = volume
		}
		return &b
	}
	if up/100*100 > volume {
		b.MaxVolume = up / 100 * 100
	}
	if lo := int(math.Ceil(float64(volume)*(1-volPct)/100-1e-9)) * 100; lo > 0 && lo < volume {
		b.MinVolume = lo
	}
	return &b
}

func (b *AdjustBounds) check(price float64, volume int, buy bool) error {
	if b == nil {
		return fmt.Errorf("%w: 这张单只能批准或否决，不能改价改量", ErrInvalid)
	}
	if volume < b.MinVolume || volume > b.MaxVolume || price < b.MinPrice-1e-9 || price > b.MaxPrice+1e-9 {
		return fmt.Errorf("%w: 超出你预设的可调范围（数量 %d–%d 股，价格 %.2f–%.2f）。要放宽请先改人机协同设置，%d 分钟后生效，不能在下单时顺手改",
			ErrInvalid, b.MinVolume, b.MaxVolume, b.MinPrice, b.MaxPrice, int(adjustCooldown/time.Minute))
	}
	if !ashare.OnTick(price) {
		return fmt.Errorf("%w: 价格必须是 0.01 元的整数倍", ErrInvalid)
	}
	return nil
}

// machineOrigin 判断委托是否来自机器建议。用户自己手填的单没有「机器原建议」，不进干预账本。
func machineOrigin(o Order) bool {
	return o.SignalID != "" || (o.Source != "" && o.Source != "manual")
}

type humanDecision struct{ actor, action, reason, note string }

type humanDecisionKey struct{}

func withHumanDecision(ctx context.Context, d humanDecision) context.Context {
	return context.WithValue(ctx, humanDecisionKey{}, d)
}

func ledgerBefore(book, sym, side, signalID string, price float64, volume int, snapshot map[string]any) map[string]any {
	return map[string]any{
		"account": accountOf(book), "symbol": sym, "side": side, "signal_id": signalID,
		"price": price, "volume": volume, "snapshot": snapshot,
	}
}

// orderSnapshot 是当时可见数据的引用：靠编号能找回信号和行情，不复制大段内容。
func orderSnapshot(o Order, at time.Time) map[string]any {
	s := map[string]any{"at": at.UTC().Format(time.RFC3339), "signal_id": o.SignalID, "client_order_id": o.ClientOrderID, "strategy_version": o.StrategyVersion}
	for k, v := range map[string]float64{"reference_price": o.ReferencePrice, "decision_price": o.DecisionPrice, "arrival_price": o.ArrivalPrice} {
		if v > 0 {
			s[k] = v
		}
	}
	return s
}

// recordDecision 在账本事务里写一条干预。写不进去就让整笔回滚：没有留痕的人工放行不算数。
func (e *Engine) recordDecision(ctx context.Context, d humanDecision, before, after map[string]any, ref string) error {
	if e.hitl == nil {
		return nil
	}
	if d.actor == "" {
		d.actor = "operator"
	}
	target := mapStr(before, "signal_id")
	if target == "" {
		target = ref
	}
	after["action"], after["note"] = d.action, d.note
	_, err := e.hitl.store.RecordOverride(ctx, OverrideLogEntry{
		TargetType: "signal", TargetID: target, Actor: d.actor, Action: d.action, ReasonCode: d.reason,
		BeforeJSON: before, AfterJSON: after, CreatedAt: e.clock(),
	})
	return err
}

// noteOrderDecision 记录对一张待确认机器委托的裁决。original 是机器原单，final 是发出去的单（否决为 nil）。
func (e *Engine) noteOrderDecision(ctx context.Context, original Order, final *Order, fallback string) error {
	if !machineOrigin(original) {
		return nil
	}
	d, ok := ctx.Value(humanDecisionKey{}).(humanDecision)
	if !ok {
		d = humanDecision{actor: original.Operator, action: fallback}
		if fallback == "timeout_cancel" {
			d.actor, d.reason = "system/confirm-timeout", "confirm_timeout"
		}
	}
	after := map[string]any{"decided_volume": 0}
	if final != nil {
		after = map[string]any{"decided_volume": final.Volume, "decided_price": final.Price, "client_order_id": final.ClientOrderID}
	}
	err := e.recordDecision(ctx, d, ledgerBefore(original.Book, original.Symbol, original.Side, original.SignalID, original.Price, original.Volume, orderSnapshot(original, e.clock())), after, original.ClientOrderID)
	if err != nil && protectiveOrder(original) {
		// 保护性卖出不能因为审计写不进去而发不出去。
		e.log.Errorf("override log for protective %s: %v", original.ClientOrderID, err)
		return nil
	}
	return err
}

// PendingApprovals 汇总所有等人裁决的单子。
func (e *Engine) PendingApprovals(ctx context.Context) ([]HITLTicket, error) {
	out := []HITLTicket{}
	if e.hitl == nil {
		return out, nil
	}
	out = append(out, e.hitl.ListPending(ctx)...)
	now := e.clock()
	cfg := e.hitl.GetAutonomy()
	orders, err := e.store.ListByStatus(ctx, StatusPending)
	if err != nil {
		return nil, err
	}
	for _, o := range orders {
		if o.Book == BookLive && machineOrigin(o) && !confirmExpired(o, now) {
			out = append(out, e.orderTicket(o, cfg, now))
		}
	}
	if store, err := e.automationStore(); err == nil {
		plans, err := store.ListPlans(ctx, BookPaper, "authorized")
		if err != nil {
			return nil, err
		}
		for _, p := range plans {
			if p.Mode != "sim_confirm" || !now.Before(p.Plan.ValidUntil) {
				continue
			}
			if t, ok := e.planTicket(ctx, p, cfg, now); ok {
				out = append(out, t)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ExpiresAt.Before(out[j].ExpiresAt) })
	return out, nil
}

func (e *Engine) orderTicket(o Order, cfg AutonomyConfig, now time.Time) HITLTicket {
	exp := o.CreatedAt.Add(ConfirmWindow)
	t := HITLTicket{
		ID: o.ClientOrderID, Kind: "order", SignalID: o.SignalID, ClientOrderID: o.ClientOrderID, Account: accountOf(o.Book),
		Symbol: o.Symbol, Side: o.Side, Price: o.Price, OriginalVolume: o.Volume, DecidedVolume: o.Volume, Strategy: o.Source,
		AutonomyLevel: cfg.Level, Status: "pending", CreatedAt: o.CreatedAt, ExpiresAt: exp,
		RemainingSeconds: max(0, int(math.Ceil(exp.Sub(now).Seconds()))),
		Triggers:         []HITLGateHit{{Code: "LIVE_CONFIRM", Name: "实盘逐笔确认", Detail: "实盘委托需要你点头，超时不下单"}},
	}
	if !protectiveOrder(o) {
		v, p := cfg.EffectiveAdjust(now)
		t.Bounds = adjustBounds(o.Symbol, o.Side, o.Price, o.Volume, v, p, 0)
	}
	return t
}

func (e *Engine) planTicket(ctx context.Context, r PlanRecord, cfg AutonomyConfig, now time.Time) (HITLTicket, bool) {
	volume, err := e.planVolumeNow(ctx, r)
	if err != nil || volume <= 0 {
		return HITLTicket{}, false
	}
	v, p := cfg.EffectiveAdjust(now)
	return HITLTicket{
		ID: planTicketPrefix + r.Plan.PlanID + ":" + strconv.Itoa(r.Plan.Revision), Kind: "plan", SignalID: strconv.Itoa(r.Plan.SignalID),
		Account: "SIM", Symbol: r.Plan.Symbol, Side: r.Plan.Side, Price: r.Plan.LimitPrice, OriginalVolume: volume, DecidedVolume: volume,
		Strategy: r.Snapshot.Strategy, AutonomyLevel: cfg.Level, Status: "pending", CreatedAt: r.Plan.ValidFrom, ExpiresAt: r.Plan.ValidUntil,
		RemainingSeconds: max(0, int(math.Ceil(r.Plan.ValidUntil.Sub(now).Seconds()))),
		Triggers:         []HITLGateHit{{Code: "SIM_CONFIRM", Name: "条件计划逐笔确认", Detail: r.Plan.Summary}},
		Bounds:           adjustBounds(r.Plan.Symbol, r.Plan.Side, r.Plan.LimitPrice, volume, v, p, r.Plan.MaxNotional),
	}, true
}

func (e *Engine) planVolumeNow(ctx context.Context, r PlanRecord) (int, error) {
	available := 0
	if r.Plan.Side == string(brokerif.Sell) {
		pos, _, err := e.store.LoadPosition(ctx, BookPaper, r.Plan.Symbol)
		if err != nil {
			return 0, err
		}
		_, frozen, err := e.reserved(ctx, BookPaper, "", nil)
		if err != nil {
			return 0, err
		}
		available = pos.Available - frozen[r.Plan.Symbol]
	}
	return e.planVolume(r, available)
}

// planVolume 是计划的机器建议数量：买入按预算取整并留出费用，卖出是当下可卖数量乘减仓比例。
func (e *Engine) planVolume(r PlanRecord, available int) (int, error) {
	if r.Plan.Side != string(brokerif.Buy) {
		return planSellVolume(r.Plan.Symbol, available, r.Plan.PositionPct), nil
	}
	n, err := ashare.RoundBuy(r.Plan.Symbol, int(r.Plan.MaxNotional/r.Plan.LimitPrice))
	if err != nil {
		return 0, err
	}
	return afford(e.set.Fee, r.Plan.MaxNotional, r.Plan.Symbol, n, r.Plan.LimitPrice), nil
}

// planSellVolume 按减仓比例折成合规股数。卖出信号的 position_pct 是占可卖数量的比例，不是占权益。
// 比例落库只有 6 位小数，300 股卖 100 股读回来是 99.9999，先还原成整股再取整，否则会少卖一手甚至不卖。
// 没写比例（0）的旧信号沿用全部可卖。
func planSellVolume(symbol string, available int, ratio float64) int {
	if available <= 0 {
		return 0
	}
	if ratio <= 0 || ratio >= 1 || math.IsNaN(ratio) {
		return available
	}
	want := float64(available) * ratio
	if whole := math.Round(want); math.Abs(want-whole) <= float64(available)*1e-6 {
		ratio = whole / float64(available)
	}
	n, _ := rules.CalcSellShares(symbol, available, ratio, true)
	return n
}

func planSnapshot(r PlanRecord, at time.Time) map[string]any {
	return map[string]any{
		"at": at.UTC().Format(time.RFC3339), "signal_id": strconv.Itoa(r.Plan.SignalID), "signal_hash": r.Snapshot.SignalHash,
		"plan_id": r.Plan.PlanID, "plan_revision": r.Plan.Revision, "snapshot_id": r.Snapshot.SnapshotID,
		"config_revision": r.Snapshot.ConfigRevision, "strategy_revision": r.Snapshot.StrategyRevision,
		"quote_time": r.Snapshot.SourceTime.UTC().Format(time.RFC3339), "quote_last": r.Snapshot.Quote.Last,
	}
}

func (e *Engine) notePlanDecision(ctx context.Context, r PlanRecord, volume int, final *Order, fallback, actor string) error {
	d, ok := ctx.Value(humanDecisionKey{}).(humanDecision)
	if !ok {
		d = humanDecision{actor: actor, action: fallback}
		if fallback == "timeout_cancel" {
			d.actor, d.reason = "system/plan-timeout", "plan_timeout"
		}
	}
	after := map[string]any{"decided_volume": 0}
	if final != nil {
		after = map[string]any{"decided_volume": final.Volume, "decided_price": final.Price, "client_order_id": final.ClientOrderID}
	}
	return e.recordDecision(ctx, d, ledgerBefore(BookPaper, r.Plan.Symbol, r.Plan.Side, strconv.Itoa(r.Plan.SignalID), r.Plan.LimitPrice, volume, planSnapshot(r, e.clock())), after, r.Plan.PlanID)
}

// planTweak 是人工在执行计划时的小幅修改；nil 表示按机器建议执行。
type planTweak struct {
	price  float64
	volume int
	halve  bool
}

func (e *Engine) resolveTweak(tw *planTweak, r PlanRecord, volume int) (float64, int, error) {
	if tw == nil {
		return r.Plan.LimitPrice, volume, nil
	}
	buy := r.Plan.Side == string(brokerif.Buy)
	if tw.halve {
		n, err := halfVolume(r.Plan.Symbol, r.Plan.Side, volume)
		return r.Plan.LimitPrice, n, err
	}
	v, p := e.hitl.GetAutonomy().EffectiveAdjust(e.clock())
	if err := adjustBounds(r.Plan.Symbol, r.Plan.Side, r.Plan.LimitPrice, volume, v, p, r.Plan.MaxNotional).check(tw.price, tw.volume, buy); err != nil {
		return 0, 0, err
	}
	if buy && tw.price*float64(tw.volume) > r.Plan.MaxNotional+0.001 {
		return 0, 0, fmt.Errorf("%w: 改后金额超过这份计划的上限 %.2f 元", ErrInvalid, r.Plan.MaxNotional)
	}
	return tw.price, tw.volume, nil
}

func halfVolume(sym, side string, volume int) (int, error) {
	half := volume / 2
	if side == string(brokerif.Buy) {
		n, err := ashare.RoundBuy(sym, half)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("%w: 减半后不足一手，请批准或否决", ErrInvalid)
		}
		return n, nil
	}
	if half = half / 100 * 100; half <= 0 {
		return 0, fmt.Errorf("%w: 减半后不足一手，请批准或否决", ErrInvalid)
	}
	return half, nil
}

// DecideApproval 执行裁决。批准/减半/小调都会重新走一遍完整风控，否决则作废原单。
func (e *Engine) DecideApproval(ctx context.Context, id string, req HITLDecideRequest) (HITLTicket, error) {
	id = strings.TrimSpace(id)
	if e.hitl == nil {
		return HITLTicket{}, ErrInvalid
	}
	if _, ok := e.hitl.GetTicket(id); ok {
		return e.hitl.Decide(ctx, id, req)
	}
	d := humanDecision{actor: strings.TrimSpace(req.Actor), action: strings.ToLower(strings.TrimSpace(req.Action)), reason: strings.TrimSpace(req.ReasonCode), note: strings.TrimSpace(req.Note)}
	switch d.action {
	case "approve", "halve", "veto":
	case "adjust":
		if req.Price <= 0 || req.Volume <= 0 {
			return HITLTicket{}, fmt.Errorf("%w: 小幅修改要同时给出改后的价格和数量", ErrInvalid)
		}
	default:
		return HITLTicket{}, fmt.Errorf("%w: 裁决动作只能是 approve / halve / adjust / veto", ErrInvalid)
	}
	if d.actor == "" {
		return HITLTicket{}, fmt.Errorf("%w: 人工裁决必须填写操作人", ErrInvalid)
	}
	if d.reason == "" && d.action != "approve" {
		return HITLTicket{}, fmt.Errorf("%w: 改动或否决机器建议必须选一个原因", ErrInvalid)
	}
	ctx = withHumanDecision(ctx, d)
	finish := func(t HITLTicket, final *Order) HITLTicket {
		now := e.clock()
		t.Status = map[string]string{"approve": "approved", "halve": "halved", "adjust": "adjusted", "veto": "vetoed"}[d.action]
		t.DecidedBy, t.DecisionAction, t.ReasonCode, t.Note, t.DecidedAt, t.RemainingSeconds = d.actor, d.action, d.reason, d.note, &now, 0
		t.DecidedVolume = 0
		if final != nil {
			t.DecidedVolume, t.ClientOrderID, t.OrderStatus, t.OrderReason = final.Volume, final.ClientOrderID, final.Status, final.Reason
			px := final.Price
			t.DecidedPrice = &px
		}
		return t
	}
	cfg := e.hitl.GetAutonomy()

	if rest, ok := strings.CutPrefix(id, planTicketPrefix); ok {
		planID, revText, _ := strings.Cut(rest, ":")
		rev, err := strconv.Atoi(revText)
		if err != nil {
			return HITLTicket{}, ErrNotFound
		}
		store, err := e.automationStore()
		if err != nil {
			return HITLTicket{}, err
		}
		r, err := store.GetPlan(ctx, planID, rev)
		if err != nil {
			return HITLTicket{}, err
		}
		if r.State != "authorized" || r.Mode != "sim_confirm" {
			return HITLTicket{}, fmt.Errorf("%w: 计划当前状态 %s，不能再裁决", ErrConflict, r.State)
		}
		t, ok := e.planTicket(ctx, r, cfg, e.clock())
		if !ok {
			return HITLTicket{}, fmt.Errorf("%w: 预算不足一手或当前没有可卖数量", ErrInvalid)
		}
		if d.action == "veto" {
			if _, err := e.AuthorizePlan(ctx, planID, rev, "revoke", d.actor); err != nil {
				return HITLTicket{}, err
			}
			return finish(t, nil), nil
		}
		var tw *planTweak
		if d.action != "approve" {
			tw = &planTweak{price: req.Price, volume: req.Volume, halve: d.action == "halve"}
		}
		out, err := e.executePlan(ctx, planID, rev, d.actor, tw)
		if err != nil {
			return HITLTicket{}, err
		}
		return finish(t, &out), nil
	}

	order, found, err := e.store.LoadOrder(ctx, id)
	if err != nil {
		return HITLTicket{}, err
	}
	if !found {
		return HITLTicket{}, ErrNotFound
	}
	if order.Status != StatusPending || order.Book != BookLive {
		return HITLTicket{}, fmt.Errorf("%w: 委托当前状态 %s，不能再裁决", ErrConflict, order.Status)
	}
	t := e.orderTicket(order, cfg, e.clock())
	switch d.action {
	case "approve":
		out, err := e.Confirm(ctx, id)
		if err != nil {
			return HITLTicket{}, err
		}
		return finish(t, &out), nil
	case "veto":
		// 先锁再核一次状态，别把刚刚确认发出的单当成否决。
		if _, err := e.vetoPending(ctx, id); err != nil {
			return HITLTicket{}, err
		}
		return finish(t, nil), nil
	}
	out, err := e.reviseAndSubmit(ctx, id, req)
	if err != nil {
		return HITLTicket{}, err
	}
	return finish(t, &out), nil
}

func (e *Engine) vetoPending(ctx context.Context, id string) (out Order, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	err = e.withLedger(ctx, "global", func(c context.Context) error {
		cur, ok, err := e.store.LoadOrder(c, id)
		if err != nil {
			return err
		}
		if !ok || cur.Status != StatusPending {
			return fmt.Errorf("%w: 委托已不在待确认状态", ErrConflict)
		}
		out, err = e.cancelOrder(c, id)
		return err
	})
	return
}

// reviseAndSubmit 按人工修改作废原单、另下新单并直接发出。新单走完整下单链（风控、资金、总仓位、T+1），
// 任何一关不过都整笔回滚，原单仍在确认窗内。
func (e *Engine) reviseAndSubmit(ctx context.Context, id string, req HITLDecideRequest) (out Order, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var refuse error
	err = e.withLedger(ctx, "global", func(c context.Context) error {
		order, ok, err := e.store.LoadOrder(c, id)
		if err != nil {
			return err
		}
		if !ok || order.Status != StatusPending {
			return fmt.Errorf("%w: 委托已不在待确认状态", ErrConflict)
		}
		if confirmExpired(order, e.clock()) {
			if _, err := e.expireOrder(c, order); err != nil {
				return err
			}
			refuse = fmt.Errorf("%w: 确认超时作废", ErrInvalid)
			return nil
		}
		if protectiveOrder(order) {
			return fmt.Errorf("%w: 止损/风控卖出只能批准或否决，不能改小", ErrInvalid)
		}
		price, volume := req.Price, req.Volume
		if strings.EqualFold(strings.TrimSpace(req.Action), "halve") {
			price = order.Price
			if volume, err = halfVolume(order.Symbol, order.Side, order.Volume); err != nil {
				return err
			}
		} else {
			v, p := e.hitl.GetAutonomy().EffectiveAdjust(e.clock())
			if err := adjustBounds(order.Symbol, order.Side, order.Price, order.Volume, v, p, 0).check(price, volume, order.Side == string(brokerif.Buy)); err != nil {
				return err
			}
		}
		if err := e.liveChannelReady(order); err != nil {
			return err
		}
		newID := order.ClientOrderID + "-adj"
		if len(newID) > 60 {
			newID = "adj-" + decision.Hash(order.ClientOrderID)[:40]
		}
		check, err := e.risk.Check(c, CheckIn{ClientOrderID: newID, Account: accountOf(order.Book), Symbol: order.Symbol, Side: order.Side, Price: price, Volume: volume, Source: order.Source, Operator: order.Operator})
		if err != nil || !check.Approved {
			return fmt.Errorf("%w: 改后的委托没有通过最新风控：%s", ErrInvalid, check.Reason)
		}
		if _, err := e.void(c, order, "按人工修改改单，原委托作废"); err != nil {
			return err
		}
		out, err = e.placeDurable(c, PlaceRequest{
			ClientOrderID: newID, BusinessKey: "adjust:" + order.ClientOrderID, ParentOrderID: order.ClientOrderID,
			Account: accountOf(order.Book), Symbol: order.Symbol, Side: order.Side, Price: price, Volume: volume,
			Source: order.Source, Operator: order.Operator, SignalID: order.SignalID, StrategyVersion: order.StrategyVersion,
			PriceType: order.PriceType, ReferencePrice: order.ReferencePrice, DecisionPrice: order.DecisionPrice, DecisionTime: order.DecisionTime,
			ArrivalPrice: order.ArrivalPrice, ArrivalBid1: order.ArrivalBid1, ArrivalAsk1: order.ArrivalAsk1,
			inheritedConfirm: true, confirmNote: "人工小幅修改后确认",
		})
		if err != nil {
			return err
		}
		if out.Status != StatusSubmitted {
			return fmt.Errorf("%w: 改后的委托没有通过：%s", ErrInvalid, out.Reason)
		}
		return e.noteOrderDecision(c, order, &out, "adjust")
	})
	if err != nil {
		return Order{}, err
	}
	if refuse != nil {
		return Order{}, refuse
	}
	return e.settleLiveSubmit(ctx, out)
}

// expireOrder 作废超时未确认的委托，并把「超时没下单」记进账本。
func (e *Engine) expireOrder(ctx context.Context, order Order) (Order, error) {
	out, err := e.void(ctx, order, "确认超时作废")
	if err != nil {
		return out, err
	}
	clean := context.WithValue(ctx, humanDecisionKey{}, nil) // 超时不是人的决定
	return out, e.noteOrderDecision(clean, order, nil, "timeout_cancel")
}
