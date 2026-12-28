package risk

import (
	"fmt"
	"math"
	"strings"
	"time"

	"server/pkg/ashare"
	"server/pkg/symbol"
	"server/pkg/tradecal"
)

// RuleInvalid 是输入不完整或审计不可用时的拒绝编号，不属于 R01–R17。
const RuleInvalid = "R00"

type outcome struct {
	ok     bool
	volume int
	note   string
}

// Unchecked 是「规则没有数据、实际没有核对」的备注前缀。结果仍是放行（没有数据不等于违规），
// 但不能和核对过的「通过」混为一谈；前端按这个前缀显示「未核对」。
const Unchecked = "未核对（缺数据）"

func pass(vol int) outcome                  { return outcome{ok: true, volume: vol} }
func passNote(vol int, note string) outcome { return outcome{ok: true, volume: vol, note: note} }
func reject(format string, a ...any) outcome {
	return outcome{note: fmt.Sprintf(format, a...)}
}

type rule struct {
	id   string
	name string
	fn   func(in *Input, p *Params, vol int) outcome
}

// chain 的顺序就是需求文档的顺序，不能调整。
var chain = []rule{
	{"R01", "授权", ruleAuth},
	{"R02", "行情新鲜", ruleFresh},
	{"R03", "可交易", ruleTradable},
	{"R04", "涨跌停与价格笼子", rulePrice},
	{"R05", "手数", ruleLot},
	{"R06", "可卖数量", ruleSellable},
	{"R07", "单票仓位", ruleSingle},
	{"R08", "总仓", ruleTotal},
	{"R09", "板块集中", ruleSector},
	{"R10", "当日开仓笔数", ruleDailyBuys},
	{"R11", "流动性", ruleLiquidity},
	{"R12", "资金", ruleCash},
	{"R13", "禁止自成交", ruleSelfTrade},
	{"R14", "速度上限", ruleRate},
	{"R15", "熔断", ruleBreaker},
	// R16 是声明式保护规则位（2026-11-08 借法 freqtrade protections），追加在末尾，
	// R01–R15 的顺序与语义不变。锁定状态由引擎按信号闭合历史算好经 Input.Protection 传入。
	{"R16", "保护锁定", ruleProtection},
	// R17 极端流动性危机四级降仓与严格右侧恢复（Normal/Lv1/Lv2/Lv3）。
	{"R17", "危机流动性降仓", ruleCrisis},
}

// RuleName 返回规则编号对应的名称。
func RuleName(id string) string {
	switch id {
	case RuleInvalid:
		return "输入无效"
	case "R18":
		return "组合集中度 HHI"
	case "R19":
		return "组合 VaR/CVaR 预算"
	}
	for _, r := range chain {
		if r.id == id {
			return r.name
		}
	}
	return ""
}

// Check 按固定顺序执行规则，第一条拒绝即停止。
// 仓位、流动性、资金、组合集中度（R18）超限时缩量放行，缩量后的数量写在 Decision.Volume 和对应规则的 Note 里。
// 持仓表的键和 Order.Symbol 都按 600519.SH 形式比较。
func Check(in Input, p Params) Decision {
	if msg := validate(in.Order); msg != "" {
		return Reject(RuleInvalid, msg)
	}
	sym, _ := symbol.Parse(in.Order.Symbol)
	in.Order.Symbol = sym.Tongdaxin()
	in = withoutSelf(in, p)
	vol := in.Order.Volume
	d := Decision{Results: make([]Result, 0, len(chain))}
	for _, r := range chain {
		out := r.fn(&in, &p, vol)
		d.Results = append(d.Results, Result{Rule: r.id, Name: r.name, Pass: out.ok, Note: out.note, Volume: out.volume})
		if !out.ok {
			d.Rule = r.id
			d.Reason = r.name + "：" + out.note
			return d
		}
		vol = out.volume
	}
	// R18 组合集中度 HHI（仅在拦截或缩量时附加到 Results，放行无缩量时保持 R01–R17 17 行向后兼容）。
	if out := ruleConcentrationHHI(&in, &p, vol); !out.ok {
		d.Results = append(d.Results, Result{Rule: "R18", Name: RuleName("R18"), Pass: false, Note: out.note})
		d.Rule = "R18"
		d.Reason = RuleName("R18") + "：" + out.note
		return d
	} else if out.volume != vol || out.note != "" {
		d.Results = append(d.Results, Result{Rule: "R18", Name: RuleName("R18"), Pass: true, Note: out.note, Volume: out.volume})
		vol = out.volume
	}
	d.Approved = true
	d.Volume = vol
	d.Adjusted = vol != in.Order.Volume
	return d
}

// Reject 生成一条不经过规则链的拒绝，供服务在超时、审计不可用时使用。
func Reject(rule, reason string) Decision {
	return Decision{Rule: rule, Reason: reason, Results: []Result{{Rule: rule, Name: RuleName(rule), Note: reason}}}
}

func validate(o Order) string {
	switch {
	case strings.TrimSpace(o.ClientID) == "":
		return "缺少 client_order_id"
	case o.Side != Buy && o.Side != Sell:
		return fmt.Sprintf("方向无效 %q", o.Side)
	case o.Volume <= 0:
		return "数量必须大于 0"
	case o.Account != SIM && o.Account != LIVE:
		return fmt.Sprintf("账户类型无效 %q", o.Account)
	case o.Source != Auto && o.Source != Watch && o.Source != Manual:
		return fmt.Sprintf("来源无效 %q", o.Source)
	}
	if _, err := symbol.Parse(o.Symbol); err != nil {
		return "证券代码无效"
	}
	return ""
}

func isAuto(o Order) bool { return o.Source != Manual }

// protective 判断是不是保护性卖单（盯盘止损，或显式标记）。它只会减少持仓。
func protective(o Order) bool {
	return o.Side == Sell && !o.IsCancel && (o.Source == Watch || o.ProtectiveStop)
}

// withoutSelf 把待校验委托自己从账户占用里剔掉。实盘单先过审入账为待确认，确认时用同一编号再过一次；
// 不剔除的话，自己冻结的资金和股份会被当成别人的占用：卖单必被 R06 拒，买单被 R07 缩到剩下的额度。
func withoutSelf(in Input, p Params) Input {
	id := in.Order.ClientID
	for i, r := range in.Reservations {
		if r.ClientID == id {
			rest := make([]Reservation, 0, len(in.Reservations)-1)
			rest = append(rest, in.Reservations[:i]...)
			in.Reservations = append(rest, in.Reservations[i+1:]...)
			break
		}
	}
	for i, o := range in.Account.Open {
		if o.ClientID != id {
			continue
		}
		rest := make([]OpenOrder, 0, len(in.Account.Open)-1)
		rest = append(rest, in.Account.Open[:i]...)
		in.Account.Open = append(rest, in.Account.Open[i+1:]...)
		if o.Side == Buy {
			amt := o.Price * float64(o.Volume)
			in.Account.Available += amt + p.Fee.Cost(amt, false)
			break
		}
		held := make(map[string]Holding, len(in.Account.Holdings))
		for s, h := range in.Account.Holdings {
			held[s] = h
		}
		if h, ok := held[o.Symbol]; ok {
			if h.FrozenSell -= o.Volume; h.FrozenSell < 0 {
				h.FrozenSell = 0
			}
			held[o.Symbol] = h
		}
		in.Account.Holdings = held
		break
	}
	return in
}

func ruleAuth(in *Input, p *Params, vol int) outcome {
	o := in.Order
	if o.Source == Manual && strings.TrimSpace(o.Operator) == "" {
		return reject("人工单缺少操作人")
	}
	manualSell := o.Source == Manual && o.Side == Sell
	if in.KillSwitch {
		if manualSell {
			return passNote(vol, "Kill Switch 已触发，人工卖出放行")
		}
		// 行情中断触发的急停只说明那段时间没有价格。行情恢复后（R02 仍要求新鲜）持仓还得有止损，
		// 所以放行急停前已授权账户的保护性卖单；人工、对账、终端触发的急停照旧全拦。
		if protective(o) && in.KillSource == KillFromMarket &&
			(o.Account == SIM && in.KillMode >= L1 || o.Account == LIVE && in.KillMode >= L2 && p.LiveAdmitted) {
			return passNote(vol, "行情中断急停期间，保护性卖出放行")
		}
		return reject("Kill Switch 已触发，只允许人工卖出")
	}
	if manualSell {
		return pass(vol)
	}
	switch o.Account {
	case SIM:
		if in.Mode < L1 {
			return reject("当前模式 %s 不允许下单", in.Mode)
		}
	case LIVE:
		if in.Mode < L2 {
			return reject("当前模式 %s 不允许实盘", in.Mode)
		}
		if !p.LiveAdmitted {
			return reject("实盘准入未通过")
		}
	}
	return pass(vol)
}

func ruleFresh(in *Input, p *Params, vol int) outcome {
	if !isAuto(in.Order) {
		return pass(vol)
	}
	if in.Quote == nil || in.Quote.Time.IsZero() {
		return reject("没有行情")
	}
	if age := in.Now.Sub(in.Quote.Time); age > p.QuoteMaxDelay {
		return reject("行情延迟 %d 毫秒，超过 %d", age.Milliseconds(), p.QuoteMaxDelay.Milliseconds())
	}
	return pass(vol)
}

func orderPhase(ph tradecal.Phase) bool {
	switch ph {
	case tradecal.CallAuction, tradecal.PreMatch, tradecal.AMTrading, tradecal.PMTrading:
		return true
	}
	return false
}

func ruleTradable(in *Input, p *Params, vol int) outcome {
	o, q := in.Order, in.Quote
	if !orderPhase(in.Session.Phase) {
		return reject("时段 %s 不接受委托", in.Session.Phase)
	}
	if q == nil || q.PrevClose <= 0 {
		return reject("没有行情或前收盘")
	}
	if q.Suspended {
		return reject("停牌")
	}
	if o.Side == Sell {
		return pass(vol)
	}
	sym, _ := symbol.Parse(o.Symbol)
	if p.Blacklist[sym.Tongdaxin()] {
		return reject("在黑名单")
	}
	if q.RefMissing {
		return reject("证券主数据缺失，ST、上市日期、停牌均未知，不买入")
	}
	if q.ST && !p.AllowSTBuy {
		return reject("ST 股不买入")
	}
	if q.ListedDays > 0 && q.ListedDays <= p.MinListDays {
		return reject("上市第 %d 个交易日，不满 %d 日不买入", q.ListedDays, p.MinListDays)
	}
	var missing []string
	if in.CorporateAction == nil {
		missing = append(missing, "公司行动")
	}
	if in.CorporateAction != nil {
		var quoteLow10D *float64
		if q != nil {
			quoteLow10D = q.Low10D
		}
		effPrice := o.Price
		if q != nil && q.Last > 0 {
			effPrice = q.Last
		}
		cd := CheckCorporateAction(in.CorporateAction, sym.Tongdaxin(), o.Side, effPrice, quoteLow10D, o.ExpectedHoldDays, in.Now, p.CorpAction, tradecal.Default)
		if !cd.Allowed {
			return reject("%s", cd.Message)
		}
	}
	if st, ok := lookupSevereAnomaly(p.SevereAnomaly, sym.Tongdaxin()); !ok || st.MinHeadroom() == nil && !st.Triggered {
		missing = append(missing, "严重异动")
	} else if okSA, reason := CheckSevereAnomaly(o.Side, st, p.MinSevereAnomalyHeadroom); !okSA {
		return reject("%s", reason)
	}
	var notes []string
	if len(missing) > 0 {
		notes = append(notes, Unchecked+"："+strings.Join(missing, "、"))
	}
	if q.ListedDays == 0 {
		notes = append(notes, "上市日期未知")
	}
	return passNote(vol, strings.Join(notes, "；"))
}

// SevereAnomalyState 表示 A 股严重异常波动（10 交易日 +100% / 30 交易日 +200%）监管余量快照。
// 严守「没取到 ≠ 0」：所有数值字段均为指针，nil 表示样本不足或缺失。
type SevereAnomalyState struct {
	CumDev10D   *float64 `json:"cum_dev_10d,omitempty"`
	CumDev30D   *float64 `json:"cum_dev_30d,omitempty"`
	Headroom10D *float64 `json:"headroom_10d,omitempty"`
	Headroom30D *float64 `json:"headroom_30d,omitempty"`
	Triggered   bool     `json:"triggered,omitempty"`
}

// MinHeadroom 返回 10 日与 30 日严重异动剩余空间的较小值；两者均缺失时返回 nil。
func (s SevereAnomalyState) MinHeadroom() *float64 {
	var minVal float64
	has := false
	for _, p := range []*float64{s.Headroom10D, s.Headroom30D} {
		if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
			continue
		}
		if !has || *p < minVal {
			minVal = *p
			has = true
		}
	}
	if !has {
		return nil
	}
	return &minVal
}

// ComputeSevereAnomalyState 基于等长按时间升序的个股与基准日收益率序列，
// 用复利累计偏离度 (∏(1+r_i)-1) - (∏(1+b_i)-1) 计算 10 日 +100% 与 30 日 +200% 严重异动余量。
// 样本不足 9 日时 10 日字段为 nil；不足 29 日时 30 日字段为 nil（严守「没取到 ≠ 0」）。
func ComputeSevereAnomalyState(stockReturns, benchReturns []float64) SevereAnomalyState {
	n := len(stockReturns)
	if len(benchReturns) < n {
		n = len(benchReturns)
	}
	if n == 0 {
		return SevereAnomalyState{}
	}
	// 仅取尾部等长片段并校验有限性。
	sr := stockReturns[len(stockReturns)-n:]
	br := benchReturns[len(benchReturns)-n:]
	compound := func(window int) (sFactor, bFactor float64, ok bool) {
		if n < window {
			return 0, 0, false
		}
		sFactor, bFactor = 1.0, 1.0
		for i := n - window; i < n; i++ {
			r, b := sr[i], br[i]
			if math.IsNaN(r) || math.IsInf(r, 0) || math.IsNaN(b) || math.IsInf(b, 0) || r <= -1.0 || b <= -1.0 {
				return 0, 0, false
			}
			sFactor *= 1.0 + r
			bFactor *= 1.0 + b
		}
		return sFactor, bFactor, true
	}

	var st SevereAnomalyState
	if s9, b9, ok := compound(9); ok && s9 > 0 {
		hr := (b9+1.0)/s9 - 1.0
		st.Headroom10D = &hr
	}
	if s10, b10, ok := compound(10); ok {
		dev := (s10 - 1.0) - (b10 - 1.0)
		st.CumDev10D = &dev
		if dev >= 1.0-1e-9 || dev <= -0.5+1e-9 {
			st.Triggered = true
		}
	}
	if s29, b29, ok := compound(29); ok && s29 > 0 {
		hr := (b29+2.0)/s29 - 1.0
		st.Headroom30D = &hr
	}
	if s30, b30, ok := compound(30); ok {
		dev := (s30 - 1.0) - (b30 - 1.0)
		st.CumDev30D = &dev
		if dev >= 2.0-1e-9 {
			st.Triggered = true
		}
	}
	return st
}

// CheckSevereAnomaly 校验严重异常波动买入红线（10 日 +100% / 30 日 +200%）。卖出永远放行。
func CheckSevereAnomaly(side Side, st SevereAnomalyState, minHeadroom float64) (bool, string) {
	if side != Buy {
		return true, ""
	}
	if st.Triggered {
		return false, "严重异动红线已触发（10日+100%/30日+200%），禁止买入"
	}
	if minHeadroom <= 0 {
		return true, ""
	}
	if st.Headroom10D != nil && !math.IsNaN(*st.Headroom10D) && !math.IsInf(*st.Headroom10D, 0) {
		if *st.Headroom10D < minHeadroom-1e-9 {
			return false, fmt.Sprintf("接近10日+100%%严重异动红线（剩余空间 %.2f%% < %.1f%%），禁止买入", *st.Headroom10D*100, minHeadroom*100)
		}
	} else if st.CumDev10D != nil && !math.IsNaN(*st.CumDev10D) && !math.IsInf(*st.CumDev10D, 0) {
		if 1.0-*st.CumDev10D < minHeadroom-1e-9 {
			return false, fmt.Sprintf("10日累计偏离 %.2f%% 逼近+100%%严重异动红线（余量不足 %.1f%%），禁止买入", *st.CumDev10D*100, minHeadroom*100)
		}
	}
	if st.Headroom30D != nil && !math.IsNaN(*st.Headroom30D) && !math.IsInf(*st.Headroom30D, 0) {
		if *st.Headroom30D < minHeadroom-1e-9 {
			return false, fmt.Sprintf("接近30日+200%%严重异动红线（剩余空间 %.2f%% < %.1f%%），禁止买入", *st.Headroom30D*100, minHeadroom*100)
		}
	} else if st.CumDev30D != nil && !math.IsNaN(*st.CumDev30D) && !math.IsInf(*st.CumDev30D, 0) {
		if 2.0-*st.CumDev30D < minHeadroom-1e-9 {
			return false, fmt.Sprintf("30日累计偏离 %.2f%% 逼近+200%%严重异动红线（余量不足 %.1f%%），禁止买入", *st.CumDev30D*100, minHeadroom*100)
		}
	}
	return true, ""
}

func lookupSevereAnomaly(m map[string]SevereAnomalyState, canonicalSym string) (SevereAnomalyState, bool) {
	if st, ok := m[canonicalSym]; ok {
		return st, true
	}
	for k, st := range m {
		if s, err := symbol.Parse(k); err == nil && s.Tongdaxin() == canonicalSym {
			return st, true
		}
	}
	return SevereAnomalyState{}, false
}

// LimitPrices 返回当日涨停价、跌停价。上市前 5 日不设涨跌幅时 ok 为 false。
func LimitPrices(in *Input) (up, down float64, ok bool, err error) {
	q := in.Quote
	if q.ListedDays > 0 && q.ListedDays <= ashare.NoLimitDays {
		// 天数随板块不同：北交所只有首日不设限，第 2 日起就要按 30% 校验。
		free, err := ashare.NoLimitDaysOn(in.Order.Symbol, in.Now.AddDate(0, 0, -q.ListedDays))
		if err != nil {
			return 0, 0, false, err
		}
		if q.ListedDays <= free {
			return 0, 0, false, nil
		}
	}
	ratio, err := ashare.RatioOn(in.Order.Symbol, q.ST, in.Now)
	if err != nil {
		return 0, 0, false, err
	}
	up, down = ashare.Limit(q.PrevClose, ratio)
	return up, down, true, nil
}

// Continuous 判断此刻是否在连续竞价。收盘集合竞价（14:57 起）不适用价格笼子。
func Continuous(in *Input) bool {
	switch in.Session.Phase {
	case tradecal.AMTrading:
		return true
	case tradecal.PMTrading:
		t := in.Now.In(tradecal.Shanghai())
		return t.Hour()*60+t.Minute() < 14*60+57
	}
	return false
}

func rulePrice(in *Input, p *Params, vol int) outcome {
	o, q := in.Order, in.Quote
	if o.Price <= 0 || !ashare.OnTick(o.Price) {
		return reject("价格 %v 不是有效的 0.01 元价位", o.Price)
	}
	if q == nil {
		return reject("缺少行情快照，无法校验涨跌停与价格笼子")
	}
	up, down, limited, err := LimitPrices(in)
	if err != nil {
		return reject("%v", err)
	}
	if limited && (o.Price > up+1e-9 || o.Price < down-1e-9) {
		return reject("价格 %.2f 超出涨跌停 [%.2f, %.2f]", o.Price, down, up)
	}
	if !Continuous(in) {
		return pass(vol)
	}
	sell := o.Side == Sell
	bench := ashare.CageBenchmark(sell, q.Bid1, q.Ask1, q.Last, q.PrevClose)
	if bench <= 0 || math.IsNaN(bench) || math.IsInf(bench, 0) {
		return reject("缺少价格笼子基准价（买一/卖一/最新价/前收盘均不可用，Fail-Closed）")
	}
	bound, err := ashare.Cage(o.Symbol, sell, bench)
	if err != nil {
		return reject("%v", err)
	}
	if bound <= 0 {
		return reject("缺少有效价格笼子边界（基准价 %.4f 无法形成合法价位，Fail-Closed）", bench)
	}
	if !sell && o.Price > bound+1e-9 {
		return reject("买价 %.2f 高于价格笼子上限 %.2f", o.Price, bound)
	}
	if sell && o.Price < bound-1e-9 {
		return reject("卖价 %.2f 低于价格笼子下限 %.2f", o.Price, bound)
	}
	return pass(vol)
}

func ruleLot(in *Input, p *Params, vol int) outcome {
	o := in.Order
	max, err := ashare.MaxOrderVolume(o.Symbol)
	if err != nil {
		return reject("%v", err)
	}
	if vol > max {
		return reject("单笔 %d 股超过上限 %d", vol, max)
	}
	if o.Side == Buy {
		n, err := ashare.RoundBuy(o.Symbol, vol)
		if err != nil {
			return reject("%v", err)
		}
		if n != vol {
			return reject("买入 %d 股不是合法手数", vol)
		}
	}
	return pass(vol)
}

func ruleSellable(in *Input, p *Params, vol int) outcome {
	if in.Order.Side != Sell {
		return pass(vol)
	}
	h := in.Account.Holdings[in.Order.Symbol]
	// 已放行但还没进账户快照的卖单同样占用可卖股数，否则两笔卖单能在同一个快照周期里各卖一遍。
	approved := pendingSells(in)
	can := h.Sellable() - approved
	if can < 0 {
		can = 0
	}
	if vol > can {
		return reject("可卖 %d 股（可用 %d、在途卖出 %d），申报 %d", can, h.Available, h.FrozenSell+approved, vol)
	}
	ok, err := ashare.CanSell(in.Order.Symbol, can, vol)
	if err != nil {
		return reject("%v", err)
	}
	if !ok {
		return reject("卖出 %d 股不符合余股规则（可卖 %d）", vol, can)
	}
	return pass(vol)
}

// pendingSells 是本票已放行、尚未进入快照的卖出股数。
func pendingSells(in *Input) int {
	seen := map[string]bool{}
	for _, o := range in.Account.Open {
		seen[o.ClientID] = true
	}
	n := 0
	for _, r := range in.Reservations {
		if r.Side == Sell && r.Symbol == in.Order.Symbol && !seen[r.ClientID] {
			n += r.Volume
		}
	}
	return n
}

// pending 汇总在途买单和尚未进入快照的预留。filter 为空时取全部。
func pending(in *Input, filter func(symbol, sector string) bool) float64 {
	seen := map[string]bool{}
	total := 0.0
	for _, o := range in.Account.Open {
		seen[o.ClientID] = true
		if o.Side == Buy && (filter == nil || filter(o.Symbol, o.Sector)) {
			total += o.Price * float64(o.Volume)
		}
	}
	for _, r := range in.Reservations {
		if seen[r.ClientID] {
			continue
		}
		if filter == nil || filter(r.Symbol, r.Sector) {
			total += r.Amount
		}
	}
	return total
}

func reserved(in *Input) float64 {
	seen := map[string]bool{}
	for _, o := range in.Account.Open {
		seen[o.ClientID] = true
	}
	total := 0.0
	for _, r := range in.Reservations {
		if !seen[r.ClientID] {
			total += r.Amount
		}
	}
	return total
}

// lotStep 是起买之后的递增股数：科创板、北交所逐股，其余 100 股。
func lotStep(sym string) int {
	if n, _ := ashare.RoundBuy(sym, 201); n == 201 {
		return 1
	}
	return 100
}

// shrink 把买入量缩到金额 room 以内并按板块取整。返回 0 表示一手都放不下。
func shrink(sym string, price float64, vol int, room float64) int {
	if room <= 0 || price <= 0 {
		return 0
	}
	max := int(math.Floor(room/price + 1e-9))
	if max >= vol {
		return vol
	}
	n, _ := ashare.RoundBuy(sym, max)
	return n
}

func capRule(in *Input, vol int, limit, used float64, label string) outcome {
	o := in.Order
	room := limit - used
	n := shrink(o.Symbol, o.Price, vol, room)
	if n == vol {
		return pass(vol)
	}
	if n <= 0 {
		return reject("%s已用 %.0f 元，上限 %.0f 元，放不下一手", label, used, limit)
	}
	return passNote(n, fmt.Sprintf("%s上限 %.0f 元，缩量 %d → %d", label, limit, vol, n))
}

func ruleSingle(in *Input, p *Params, vol int) outcome {
	if in.Order.Side != Buy {
		return pass(vol)
	}
	a := in.Account
	if a.AsOf.IsZero() || a.Equity <= 0 {
		return reject("没有账户快照")
	}
	if age := in.Now.Sub(a.AsOf); age > p.AccountMaxAge {
		return reject("账户快照已过 %d 秒", int(age.Seconds()))
	}
	sym := in.Order.Symbol
	used := a.Holdings[sym].MarketValue + pending(in, func(s, _ string) bool { return s == sym })
	return capRule(in, vol, a.Equity*p.MaxSinglePct*p.Scale(in.Market), used, "单票")
}

func ruleTotal(in *Input, p *Params, vol int) outcome {
	if in.Order.Side != Buy {
		return pass(vol)
	}
	used := pending(in, nil)
	for _, h := range in.Account.Holdings {
		used += h.MarketValue
	}
	return capRule(in, vol, in.Account.Equity*p.MaxTotalPct*p.Scale(in.Market), used, "总仓")
}

func ruleSector(in *Input, p *Params, vol int) outcome {
	if in.Order.Side != Buy {
		return pass(vol)
	}
	sec := in.Order.Sector
	if sec == "" {
		return passNote(vol, "订单没有板块信息，未检查")
	}
	used := pending(in, func(_, s string) bool { return s == sec })
	for _, h := range in.Account.Holdings {
		if h.Sector == sec {
			used += h.MarketValue
		}
	}
	return capRule(in, vol, in.Account.Equity*p.MaxSectorPct, used, "板块「"+sec+"」")
}

func ruleDailyBuys(in *Input, p *Params, vol int) outcome {
	if in.Order.Side != Buy {
		return pass(vol)
	}
	if in.Counters.BuysToday >= p.MaxDailyBuys {
		return reject("当日已放行 %d 笔买单，上限 %d", in.Counters.BuysToday, p.MaxDailyBuys)
	}
	return pass(vol)
}

func ruleLiquidity(in *Input, p *Params, vol int) outcome {
	if in.Order.Side != Buy {
		return pass(vol)
	}
	q := in.Quote
	base := math.Max(q.Amount, q.PrevAmount)
	if base < p.MinTurnover {
		return reject("成交额 %.0f 元低于下限 %.0f", base, p.MinTurnover)
	}
	return capRule(in, vol, base*p.MaxParticipation, 0, "流动性")
}

func ruleCash(in *Input, p *Params, vol int) outcome {
	o := in.Order
	if o.Side != Buy {
		return pass(vol)
	}
	avail := in.Account.Available - reserved(in)
	cost := func(n int) float64 {
		amt := o.Price * float64(n)
		return amt + p.Fee.Cost(amt, false)
	}
	if cost(vol) <= avail+1e-6 {
		return pass(vol)
	}
	n := shrink(o.Symbol, o.Price, vol, avail-p.Fee.Cost(avail, false))
	for n > 0 && cost(n) > avail+1e-6 {
		n, _ = ashare.RoundBuy(o.Symbol, n-lotStep(o.Symbol))
	}
	if n <= 0 {
		return reject("可用资金 %.2f 元（已预留 %.2f），不够一手", avail, reserved(in))
	}
	return passNote(n, fmt.Sprintf("可用资金 %.2f 元，缩量 %d → %d", avail, vol, n))
}

func ruleSelfTrade(in *Input, p *Params, vol int) outcome {
	o := in.Order
	opens := in.Account.Open[:len(in.Account.Open):len(in.Account.Open)]
	for _, r := range in.Reservations {
		if r.Price > 0 && r.Side != "" { // 已放行未入快照的委托同样可能与本单对敲
			opens = append(opens, OpenOrder{ClientID: r.ClientID, Symbol: r.Symbol, Side: r.Side, Price: r.Price, Volume: r.Volume})
		}
	}
	for _, open := range opens {
		if open.Symbol != o.Symbol || open.Side == o.Side {
			continue
		}
		if o.Side == Buy && o.Price >= open.Price-1e-9 {
			return reject("与在途卖单 %s（%.2f）可能自成交", open.ClientID, open.Price)
		}
		if o.Side == Sell && o.Price <= open.Price+1e-9 {
			return reject("与在途买单 %s（%.2f）可能自成交", open.ClientID, open.Price)
		}
	}
	return pass(vol)
}

// CancelInput 是独立撤单校验的入参（R14 2025.07 撤单率 + 最小挂单留存硬门禁）。
type CancelInput struct {
	Now            time.Time `json:"now"`
	PlacedAt       time.Time `json:"placed_at"`
	ProtectiveStop bool      `json:"protective_stop"`
	KillSwitch     bool      `json:"kill_switch"`
	Counters       Counters  `json:"counters"`
}

// CheckCancel 校验一笔撤单是否符合 R14（速度上限 + 撤单率 ≤40% + 最小挂单留存 ≥3s）。
// 保护性止损（ProtectiveStop）与 KillSwitch 显式豁免最小挂单留存时间与撤单率拦截。
func CheckCancel(in CancelInput, p Params) Decision {
	out := checkCancelCompliance(in, &p)
	res := Result{Rule: "R14", Name: RuleName("R14"), Pass: out.ok, Note: out.note}
	if !out.ok {
		return Decision{
			Approved: false,
			Rule:     "R14",
			Reason:   RuleName("R14") + "：" + out.note,
			Results:  []Result{res},
		}
	}
	return Decision{
		Approved: true,
		Results:  []Result{res},
	}
}

func checkCancelCompliance(in CancelInput, p *Params) outcome {
	c := in.Counters
	exempt := in.ProtectiveStop || in.KillSwitch

	// 1. 报撤频次硬线（300/s, 20000/day 以内的配置上限）。
	if c.LastSecond >= p.MaxOrdersPerSec {
		return reject("近 1 秒申报撤单 %d 笔，上限 %d", c.LastSecond, p.MaxOrdersPerSec)
	}
	if c.Today >= p.MaxOrdersPerDay {
		return reject("当日申报撤单 %d 笔，上限 %d", c.Today, p.MaxOrdersPerDay)
	}

	// 2. 最小挂单留存时间（防幌骗/瞬撤）：默认 >= 3s；保护性止损与 KillSwitch 显式豁免。
	minRestSec := p.MinOrderRestSec
	if minRestSec <= 0 {
		minRestSec = DefaultMinOrderRestSec
	}
	var notes []string
	if exempt {
		if in.KillSwitch {
			notes = append(notes, "Kill Switch 急停撤单豁免最小挂单留存限制")
		} else {
			notes = append(notes, "保护性止损撤单豁免最小挂单留存限制")
		}
	} else {
		if in.PlacedAt.IsZero() {
			return reject("撤单缺少原委托挂单时间（Fail-Closed），无法校验最小留存 %d 秒", minRestSec)
		}
		rest := in.Now.Sub(in.PlacedAt)
		minRest := time.Duration(minRestSec) * time.Second
		if rest < minRest {
			return reject("挂单留存 %.2f 秒，不满最小留存 %d 秒（本系统自设，防频繁瞬时撤单）", rest.Seconds(), minRestSec)
		}
	}

	// 3. 撤单率红线（当日申报 >= 20 笔时强制校验撤单后比例 <= MaxCancelRatio，默认 40%）。
	if !exempt {
		dailyOrders := c.OrdersToday
		if dailyOrders == 0 {
			dailyOrders = c.Today
		}
		if dailyOrders >= CancelRatioMinOrders {
			projectedRatio := float64(c.CancelsToday+1) / float64(dailyOrders)
			if projectedRatio > p.MaxCancelRatio+1e-9 {
				return reject("撤单后当日撤单率将达 %.1f%%（%d/%d），超过本系统自设上限 %.1f%%",
					projectedRatio*100, c.CancelsToday+1, dailyOrders, p.MaxCancelRatio*100)
			}
		}
	}

	if len(notes) > 0 {
		return passNote(0, strings.Join(notes, "；"))
	}
	return pass(0)
}

func ruleRate(in *Input, p *Params, vol int) outcome {
	c := in.Counters
	perSec, perDay := p.MaxOrdersPerSec, p.MaxOrdersPerDay
	// 用户配置的速度上限是内部限额，不能挡住止损和人工卖出（指数急跌时十几只持仓会同一秒触发）；
	// 交易所高频认定线是硬约束，照旧生效。
	if sell := in.Order.Side == Sell && !in.Order.IsCancel; sell && (protective(in.Order) || in.Order.Source == Manual) {
		perSec, perDay = HFTPerSecond-1, HFTPerDay-1
	}
	if c.LastSecond >= perSec {
		return reject("近 1 秒申报撤单 %d 笔，上限 %d", c.LastSecond, perSec)
	}
	if c.Today >= perDay {
		return reject("当日申报撤单 %d 笔，上限 %d", c.Today, perDay)
	}

	// 撤单率管的是「多报多撤」。一笔新卖单只增加分母、不增加撤单，拦它既降不了撤单率又堵住减仓，故豁免。
	emergencyExit := in.Order.Side == Sell && !in.Order.IsCancel
	exemptCancel := in.Order.ProtectiveStop || in.KillSwitch
	exemptCancelRatio := emergencyExit || (in.Order.IsCancel && exemptCancel)
	var notes []string

	// R14 2025.07 门禁 1：异常撤单率（当日申报笔数 >= 20 时强制校验，默认 <= 40%）。
	dailyOrders := c.OrdersToday
	if dailyOrders == 0 {
		dailyOrders = c.Today
	}
	if !exemptCancelRatio && dailyOrders >= CancelRatioMinOrders && (c.CancelsToday > 0 || in.Order.IsCancel) {
		cancels := c.CancelsToday
		if in.Order.IsCancel {
			cancels++
		}
		ratio := float64(cancels) / float64(dailyOrders)
		if ratio > p.MaxCancelRatio+1e-9 {
			return reject("当日撤单率 %.1f%%（%d/%d），超过本系统自设上限 %.1f%%",
				ratio*100, cancels, dailyOrders, p.MaxCancelRatio*100)
		}
	}

	// R14 2025.07 门禁 2：最小挂单留存时间（防幌骗瞬撤，默认 >= 3s；显式豁免保护性止损与 KillSwitch）。
	if in.Order.IsCancel || in.Order.CancelPlacedAt != nil {
		minRestSec := p.MinOrderRestSec
		if minRestSec <= 0 {
			minRestSec = DefaultMinOrderRestSec
		}
		if exemptCancel {
			if in.KillSwitch {
				notes = append(notes, "Kill Switch 急停撤单豁免最小挂单留存限制")
			} else {
				notes = append(notes, "保护性止损撤单豁免最小挂单留存限制")
			}
		} else {
			if in.Order.CancelPlacedAt == nil || in.Order.CancelPlacedAt.IsZero() {
				return reject("撤单缺少原委托挂单时间（Fail-Closed），无法校验最小留存 %d 秒", minRestSec)
			}
			rest := in.Now.Sub(*in.Order.CancelPlacedAt)
			minRest := time.Duration(minRestSec) * time.Second
			if rest < minRest {
				return reject("挂单留存 %.2f 秒，不满最小留存 %d 秒（本系统自设，防频繁瞬时撤单）", rest.Seconds(), minRestSec)
			}
		}
	}

	// R14 2025.07 门禁 3：1 分钟市场量比上限（防拉抬打压股价异常交易，默认 <= 5%）。
	// 仅在 1 分钟行情存在时校验（指针非 nil）；若显式为 0 则 Fail-Closed 拦截。
	if !in.Order.IsCancel && !(in.KillSwitch && in.Order.Side == Sell && in.Order.Source == Manual) && in.Quote != nil {
		q := in.Quote
		switch {
		case q.MinuteVolume != nil:
			if *q.MinuteVolume <= 0 {
				return reject("近 1 分钟市场成交量为 0（Fail-Closed），无法满足 1 分钟量比 ≤ %.1f%% 的自设上限", p.MaxMinuteParticipation*100)
			}
			totalVol := float64(vol + c.SymbolMinuteVolume)
			part := totalVol / float64(*q.MinuteVolume)
			if part > p.MaxMinuteParticipation+1e-9 {
				return reject("1 分钟成交量占比 %.2f%%（%d/%d 股），超过本系统自设上限 %.1f%%",
					part*100, vol+c.SymbolMinuteVolume, *q.MinuteVolume, p.MaxMinuteParticipation*100)
			}
		case q.MinuteAmount != nil:
			if *q.MinuteAmount <= 0 {
				return reject("近 1 分钟市场成交额为 0（Fail-Closed），无法满足 1 分钟量比 ≤ %.1f%% 的自设上限", p.MaxMinuteParticipation*100)
			}
			totalAmt := in.Order.Price*float64(vol) + c.SymbolMinuteAmount
			part := totalAmt / *q.MinuteAmount
			if part > p.MaxMinuteParticipation+1e-9 {
				return reject("1 分钟成交额占比 %.2f%%（%.0f/%.0f 元），超过本系统自设上限 %.1f%%",
					part*100, totalAmt, *q.MinuteAmount, p.MaxMinuteParticipation*100)
			}
		}
	}

	if len(notes) > 0 {
		return passNote(vol, strings.Join(notes, "；"))
	}
	return pass(vol)
}

// DailyLossHit 判断当日亏损是否达到熔断线。达到后由服务锁存到收盘。
func DailyLossHit(a Account, p Params) bool {
	if a.DayStartEquity <= 0 || a.Equity <= 0 {
		return false
	}
	return (a.Equity-a.DayStartEquity)/a.DayStartEquity <= -p.DailyLossPct
}

// MarketBreaker 返回市场类熔断原因：指数大跌、炸板率过高、风险度极高。没有触发时返回空。
func MarketBreaker(m Market, p Params) string {
	switch {
	case m.IndexChange <= -p.IndexDropPct:
		return fmt.Sprintf("指数跌 %.2f%%", -m.IndexChange*100)
	case m.BurstRate >= p.BurstRateMax:
		return fmt.Sprintf("炸板率 %.0f%%", m.BurstRate*100)
	case m.RiskLevel >= 3:
		return "风险度极高"
	}
	return ""
}

func ruleBreaker(in *Input, p *Params, vol int) outcome {
	if in.Order.Side != Buy {
		return pass(vol)
	}
	if in.Breaker != "" {
		return reject("已熔断（%s），收盘前只允许卖出", in.Breaker)
	}
	if DailyLossHit(in.Account, *p) {
		return reject("当日亏损达到 %.1f%%，收盘前只允许卖出", p.DailyLossPct*100)
	}
	if why := MarketBreaker(in.Market, *p); why != "" {
		return reject("%s，暂停开仓", why)
	}
	// 没有新鲜的市场状态就不知道有没有熔断，自动单不能当成「没有熔断」。竞价时段还没有当日状态，按缺失系数降仓。
	if in.Market.Stale && in.Session.Trading {
		if isAuto(in.Order) {
			return reject("市场状态缺失或过期，无法判断熔断，暂停自动开仓")
		}
		return passNote(vol, "市场状态缺失或过期，未能检查市场熔断")
	}
	return pass(vol)
}

// ruleProtection 只执行引擎算好的锁定可见状态（推导在 risk 服务 biz/protection.go）。
// 与 R01/R02 同口径：只挡自动买单；卖出与人工单永远放行。
func ruleProtection(in *Input, _ *Params, vol int) outcome {
	if !in.Protection.Locked || in.Order.Side != Buy || !isAuto(in.Order) {
		return pass(vol)
	}
	until := in.Protection.Until.In(tradecal.Shanghai()).Format("15:04")
	return reject("%s（锁至 %s）", in.Protection.Reason, until)
}

// PortfolioHHI 是 R18 组合集中度（赫芬达尔-赫希曼指数）测算结果。
// 严守「没取到 ≠ 0」：账户权益无效（<= 0）时所有指针字段为 nil。
// 权重以账户权益为分母（w_i = V_i / Equity），与 R07/R08/R09 仓位口径一致：
//   - StockHHI  = Σ w_i^2
//   - SectorHHI = Σ w_s^2（未归类板块标的各自独立成桶，保证 SectorHHI >= StockHHI）
type PortfolioHHI struct {
	StockHHI   *float64 `json:"stock_hhi,omitempty"`
	SectorHHI  *float64 `json:"sector_hhi,omitempty"`
	EffectiveN *float64 `json:"effective_n,omitempty"`
	GrossRatio *float64 `json:"gross_ratio,omitempty"`
}

func sectorBucket(sym, sector string) string {
	sec := strings.TrimSpace(sector)
	if sec != "" {
		return sec
	}
	return "__sym:" + sym
}

func collectExposures(acct Account, reservations []Reservation) (stockVal, sectorVal map[string]float64, total float64) {
	stockVal = map[string]float64{}
	sectorVal = map[string]float64{}
	symSector := map[string]string{}

	for sym, h := range acct.Holdings {
		if h.MarketValue <= 0 || math.IsNaN(h.MarketValue) || math.IsInf(h.MarketValue, 0) {
			continue
		}
		key := sym
		if parsed, err := symbol.Parse(sym); err == nil {
			key = parsed.Tongdaxin()
		}
		if h.Sector != "" {
			symSector[key] = h.Sector
		}
		stockVal[key] += h.MarketValue
		sectorVal[sectorBucket(key, symSector[key])] += h.MarketValue
		total += h.MarketValue
	}
	seen := map[string]bool{}
	for _, o := range acct.Open {
		seen[o.ClientID] = true
		if o.Side != Buy || o.Price <= 0 || o.Volume <= 0 {
			continue
		}
		key := o.Symbol
		if parsed, err := symbol.Parse(o.Symbol); err == nil {
			key = parsed.Tongdaxin()
		}
		sec := o.Sector
		if sec == "" {
			sec = symSector[key]
		}
		amt := o.Price * float64(o.Volume)
		stockVal[key] += amt
		sectorVal[sectorBucket(key, sec)] += amt
		total += amt
	}
	for _, r := range reservations {
		if seen[r.ClientID] || r.Amount <= 0 || math.IsNaN(r.Amount) || math.IsInf(r.Amount, 0) {
			continue
		}
		key := r.Symbol
		if parsed, err := symbol.Parse(r.Symbol); err == nil {
			key = parsed.Tongdaxin()
		}
		sec := r.Sector
		if sec == "" {
			sec = symSector[key]
		}
		stockVal[key] += r.Amount
		sectorVal[sectorBucket(key, sec)] += r.Amount
		total += r.Amount
	}
	return stockVal, sectorVal, total
}

// ComputePortfolioHHI 计算当前组合（可选叠加一笔拟买入委托）的个股与板块 HHI 集中度。
func ComputePortfolioHHI(acct Account, reservations []Reservation, addOrder *Order) PortfolioHHI {
	if acct.Equity <= 0 || math.IsNaN(acct.Equity) || math.IsInf(acct.Equity, 0) {
		return PortfolioHHI{}
	}
	stockVal, sectorVal, total := collectExposures(acct, reservations)
	if addOrder != nil && addOrder.Side == Buy && addOrder.Price > 0 && addOrder.Volume > 0 {
		key := addOrder.Symbol
		if parsed, err := symbol.Parse(addOrder.Symbol); err == nil {
			key = parsed.Tongdaxin()
		}
		amt := addOrder.Price * float64(addOrder.Volume)
		stockVal[key] += amt
		sec := addOrder.Sector
		if sec == "" {
			if h, ok := acct.Holdings[key]; ok {
				sec = h.Sector
			}
		}
		sectorVal[sectorBucket(key, sec)] += amt
		total += amt
	}

	var stockHHI, sectorHHI float64
	for _, v := range stockVal {
		w := v / acct.Equity
		stockHHI += w * w
	}
	for _, v := range sectorVal {
		w := v / acct.Equity
		sectorHHI += w * w
	}
	gross := total / acct.Equity
	out := PortfolioHHI{
		StockHHI:   &stockHHI,
		SectorHHI:  &sectorHHI,
		GrossRatio: &gross,
	}
	if stockHHI > 1e-12 {
		effN := 1.0 / stockHHI
		out.EffectiveN = &effN
	}
	return out
}

// CheckConcentrationHHI 独立执行 R18 组合集中度 HHI 校验，便于调用方与单测直接审计。
func CheckConcentrationHHI(in Input, p Params, vol int) Decision {
	if sym, err := symbol.Parse(in.Order.Symbol); err == nil {
		in.Order.Symbol = sym.Tongdaxin()
	}
	out := ruleConcentrationHHI(&in, &p, vol)
	res := Result{Rule: "R18", Name: RuleName("R18"), Pass: out.ok, Note: out.note, Volume: out.volume}
	if !out.ok {
		return Decision{
			Approved: false,
			Rule:     "R18",
			Reason:   RuleName("R18") + "：" + out.note,
			Results:  []Result{res},
		}
	}
	return Decision{
		Approved: true,
		Volume:   out.volume,
		Adjusted: out.volume != vol,
		Results:  []Result{res},
	}
}

func ruleConcentrationHHI(in *Input, p *Params, vol int) outcome {
	if in.Order.Side != Buy || vol <= 0 {
		return pass(vol)
	}
	if p.MaxStockHHI <= 0 && p.MaxSectorHHI <= 0 {
		return pass(vol)
	}
	equity := in.Account.Equity
	if equity <= 0 || math.IsNaN(equity) || math.IsInf(equity, 0) {
		return reject("缺少有效账户权益，无法校验组合集中度 HHI")
	}

	o := in.Order
	if o.Price <= 0 || math.IsNaN(o.Price) || math.IsInf(o.Price, 0) {
		return reject("缺少有效委托价格，无法校验组合集中度 HHI")
	}
	stockVal, sectorVal, _ := collectExposures(in.Account, in.Reservations)
	sec := o.Sector
	if sec == "" {
		if h, ok := in.Account.Holdings[o.Symbol]; ok {
			sec = h.Sector
		}
	}
	secKey := sectorBucket(o.Symbol, sec)

	curVol := vol
	var notes []string

	// 1. 个股集中度 HHI：Σ w_i^2 <= MaxStockHHI，支持解析二次方程缩量至最大合法手数。
	if p.MaxStockHHI > 0 {
		var otherHHI float64
		for k, v := range stockVal {
			if k == o.Symbol {
				continue
			}
			w := v / equity
			otherHHI += w * w
		}
		baseVal := stockVal[o.Symbol]
		postW := (baseVal + o.Price*float64(curVol)) / equity
		postHHI := otherHHI + postW*postW
		if postHHI > p.MaxStockHHI+1e-9 {
			rem := p.MaxStockHHI - otherHHI
			if rem <= 0 {
				return reject("组合个股 HHI 将达 %.4f（其余持仓已达 %.4f），超过上限 %.4f", postHHI, otherHHI, p.MaxStockHHI)
			}
			room := equity*math.Sqrt(rem) - baseVal
			n := shrink(o.Symbol, o.Price, curVol, room)
			if n <= 0 {
				return reject("组合个股 HHI 将达 %.4f，超过上限 %.4f，放不下一手", postHHI, p.MaxStockHHI)
			}
			notes = append(notes, fmt.Sprintf("个股 HHI 上限 %.4f（拟 %.4f），缩量 %d → %d", p.MaxStockHHI, postHHI, curVol, n))
			curVol = n
		}
	}

	// 2. 板块集中度 HHI：Σ w_s^2 <= MaxSectorHHI。
	if p.MaxSectorHHI > 0 {
		var otherHHI float64
		for k, v := range sectorVal {
			if k == secKey {
				continue
			}
			w := v / equity
			otherHHI += w * w
		}
		baseVal := sectorVal[secKey]
		postW := (baseVal + o.Price*float64(curVol)) / equity
		postHHI := otherHHI + postW*postW
		if postHHI > p.MaxSectorHHI+1e-9 {
			rem := p.MaxSectorHHI - otherHHI
			if rem <= 0 {
				return reject("组合板块 HHI 将达 %.4f（其余板块已达 %.4f），超过上限 %.4f", postHHI, otherHHI, p.MaxSectorHHI)
			}
			room := equity*math.Sqrt(rem) - baseVal
			n := shrink(o.Symbol, o.Price, curVol, room)
			if n <= 0 {
				return reject("组合板块 HHI 将达 %.4f，超过上限 %.4f，放不下一手", postHHI, p.MaxSectorHHI)
			}
			notes = append(notes, fmt.Sprintf("板块 HHI 上限 %.4f（拟 %.4f），缩量 %d → %d", p.MaxSectorHHI, postHHI, curVol, n))
			curVol = n
		}
	}

	if len(notes) > 0 {
		return passNote(curVol, strings.Join(notes, "；"))
	}
	return pass(curVol)
}
