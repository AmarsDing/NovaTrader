package data

import (
	"context"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"server/app/strategy/internal/biz"
	"server/ent"
	"server/ent/causalgraphnode"
	"server/ent/emotiondayfrozen"
	"server/ent/equityunlock"
	"server/ent/eventimpactprofile"
	"server/ent/eventpropagationhit"
	"server/ent/lhbseat"
	"server/ent/limitpool"
	"server/ent/sectorheat"
	"server/ent/sectormember"
	"server/ent/stockfactor"
	"server/pkg/ashare"
	"server/pkg/market"
	"server/pkg/rules"
	"server/pkg/tradecal"

	"entgo.io/ent/dialect/sql"
)

// enrichFactors 为扫描/退出快照装配 W1-B / W2 全部 14+ 组高价值 A 股短线因子：
//   - 情绪梯队晋级率（promo_12/23/high, prev_tier_red_rate, prev_tier_avg_ret, ladder_has_gap）
//   - 题材位阶与涨停质量（sector_limit_count, is_sector_leader, leader_broken, first_seal_minute, prev_open_count, seal_to_float_mv）
//   - 板块拥挤度（sector_crowding_pct）
//   - 龙虎榜席位毒性（lhb_quant_ratio, lhb_lasa_ratio）
//   - 集合竞价与预期差（auction_withdraw_ratio, auction_to_prev_amt, auction_unmatched_buy_mv, gap_surprise）
//   - 高频微结构与 Kronos（ofi_z, vpin_pct, turnover_rate, vwap, kronos_up_prob, kronos_vol_amp）
//   - 事件衰减冲击与半衰期（event_decayed_impact, event_elapsed_hours, event_half_life_hours）
//   - 公司治理避雷（delist_risk, lockup_ratio）
//
// 严格遵守「没取到 ≠ 0」：任一上游表为空、查不到或数值为 NaN/Inf 时，绝不写入 0，直接省略键。
func (m *marketSource) enrichFactors(
	ctx context.Context,
	basics []*ent.StockBasic,
	snaps []rules.Snapshot,
	rawQuotes map[string]market.Snapshot,
	asOf time.Time,
) {
	if len(snaps) == 0 {
		return
	}
	day := dayStart(asOf)
	byIdx := make(map[string]int, len(snaps))
	basicBySym := make(map[string]*ent.StockBasic, len(basics))
	codes := make([]string, len(snaps))
	for i := range snaps {
		byIdx[snaps[i].Symbol] = i
		codes[i] = snaps[i].Symbol
	}
	for _, b := range basics {
		basicBySym[b.StockCode] = b
	}

	// 1. 基础字典与 Redis 实时盘口微结构（面值退市/流通市值/VWAP/换手/五档 OBI->OFI/封单比/竞价爆量比）
	for i := range snaps {
		sym := snaps[i].Symbol
		b := basicBySym[sym]
		if b != nil {
			if strings.Contains(b.StockName, "退") {
				snaps[i].DelistRisk = true
			}
			if b.CircMv != nil && *b.CircMv > 0 {
				setSnapFactor(&snaps[i], biz.FactorFloatMV, *b.CircMv)
			}
		}
		if snaps[i].Today != nil && snaps[i].Today.Close > 0 && snaps[i].Today.Close < 1.20 {
			snaps[i].DelistRisk = true
		}
		if q, ok := rawQuotes[sym]; ok {
			enrichFromLiveQuote(&snaps[i], b, q, asOf)
		}
	}

	if m == nil || m.d == nil || m.d.client == nil {
		for i := range snaps {
			PopulateShortlineFromFactors(&snaps[i])
		}
		return
	}

	// 2. 情绪定稿表 emotion_day_frozen（市场级晋级率与昨涨停红盘/溢价 + 当日题材天梯）
	m.enrichFromEmotionFrozen(ctx, snaps, byIdx, day, asOf)

	// 3. 涨跌停/炸板池 limit_pool（题材涨停数/龙头/封板与炸板状态/首封分钟/昨日开板次数/封单比/开盘预期差）
	m.enrichFromLimitPool(ctx, snaps, byIdx, basicBySym, day, asOf)

	// 4. 板块热度与成分 sector_heat + sector_member（板块涨停数/龙头/板块成交拥挤度分位）
	m.enrichFromSectorHeat(ctx, snaps, byIdx, codes, day, asOf)

	// 5. 龙虎榜席位毒性 lhb_seat × (lhb_seat_profiles + seat_tag)
	m.enrichFromLHB(ctx, snaps, byIdx, codes, day)

	// 6. 未来 30 日限售解禁 equity_unlock（lockup_ratio）
	m.enrichFromEquityUnlock(ctx, snaps, byIdx, codes, day)

	// 7. 因果图谱事件衰减冲击 I(t) 与半衰期（event_impact_profile + event_propagation_hit）
	if impacts, err := m.EventImpacts(ctx, codes, asOf); err == nil {
		for sym, imp := range impacts {
			idx, ok := byIdx[sym]
			if !ok {
				continue
			}
			if imp.DecayedImpact != nil {
				setSnapFactor(&snaps[idx], biz.FactorEventDecayedImpact, *imp.DecayedImpact)
			}
			if imp.ElapsedHours != nil {
				setSnapFactor(&snaps[idx], biz.FactorEventElapsedHours, *imp.ElapsedHours)
			}
			if imp.HalfLifeHours != nil && *imp.HalfLifeHours > 0 {
				setSnapFactor(&snaps[idx], biz.FactorEventHalfLifeHours, *imp.HalfLifeHours)
			}
		}
	}

	// 8. stock_factor 截面（最高优先级覆写：V2 预计算因子、Kronos 先验、高频 OFI/VPIN、竞价撤单率等）
	m.enrichFromStockFactor(ctx, snaps, byIdx, codes, day, asOf)

	// 9. 同步镜像到强类型 ShortlineFactors（指针字段，缺失保持 nil）
	for i := range snaps {
		PopulateShortlineFromFactors(&snaps[i])
	}
}

// EventImpacts 实现 biz.EventImpactSource：从 PG 双时态因果图谱落地表计算每只标的在 asOf 时刻的衰减事件冲击 I(t)。
func (m *marketSource) EventImpacts(ctx context.Context, symbols []string, asOf time.Time) (map[string]biz.EventImpactSnapshot, error) {
	out := map[string]biz.EventImpactSnapshot{}
	if m == nil || m.d == nil || m.d.client == nil || len(symbols) == 0 {
		return out, nil
	}
	// 双时态过滤：仅查在 asOf 时刻生效的个股图谱节点
	nodes, err := m.d.client.CausalGraphNode.Query().
		Where(
			causalgraphnode.NodeTypeEQ("stock"),
			causalgraphnode.NodeKeyIn(symbols...),
			causalgraphnode.ValidFromLTE(asOf),
			causalgraphnode.Or(causalgraphnode.ValidToIsNil(), causalgraphnode.ValidToGT(asOf)),
		).
		All(ctx)
	if err != nil {
		m.log.Warnf("enrich event nodes: %v", err)
		return out, nil
	}
	if len(nodes) == 0 {
		return out, nil
	}
	nodeToSym := make(map[int]string, len(nodes))
	nodeIDs := make([]int, 0, len(nodes))
	for _, n := range nodes {
		nodeToSym[n.ID] = n.NodeKey
		nodeIDs = append(nodeIDs, n.ID)
	}

	since := asOf.Add(-7 * 24 * time.Hour)
	hits, err := m.d.client.EventPropagationHit.Query().
		Where(
			eventpropagationhit.TargetNodeIDIn(nodeIDs...),
			eventpropagationhit.CreatedAtGTE(since),
			eventpropagationhit.CreatedAtLTE(asOf),
		).
		Order(eventpropagationhit.ByCreatedAt(sql.OrderDesc())).
		Limit(500).
		All(ctx)
	if err != nil || len(hits) == 0 {
		return out, nil
	}

	profileIDSet := make(map[int]struct{}, len(hits))
	profileIDs := make([]int, 0, len(hits))
	for _, h := range hits {
		if _, ok := profileIDSet[h.ProfileID]; !ok {
			profileIDSet[h.ProfileID] = struct{}{}
			profileIDs = append(profileIDs, h.ProfileID)
		}
	}
	profiles, err := m.d.client.EventImpactProfile.Query().
		Where(
			eventimpactprofile.IDIn(profileIDs...),
			eventimpactprofile.CreatedAtLTE(asOf),
		).
		All(ctx)
	if err != nil || len(profiles) == 0 {
		return out, nil
	}
	profByID := make(map[int]*ent.EventImpactProfile, len(profiles))
	for _, p := range profiles {
		profByID[p.ID] = p
	}

	type acc struct {
		netImpact    float64
		count        int
		topAbs       float64
		elapsedHours *float64
		halfLife     *float64
	}
	bySym := map[string]*acc{}
	for _, h := range hits {
		sym := nodeToSym[h.TargetNodeID]
		prof := profByID[h.ProfileID]
		if sym == "" || prof == nil || prof.HalfLifeHours == nil || *prof.HalfLifeHours <= 0 {
			continue
		}
		elapsed := asOf.Sub(prof.CreatedAt).Hours()
		if elapsed < 0 {
			elapsed = 0
		}
		m0 := h.PropagatedScore
		if m0 == 0 && prof.InitialMagnitude != nil {
			m0 = *prof.InitialMagnitude
		}
		if m0 == 0 {
			continue
		}
		pricedIn := 0.0
		if prof.PricedInRatio != nil && isFiniteFloat64(*prof.PricedInRatio) {
			pricedIn = math.Max(0, math.Min(1, *prof.PricedInRatio))
		}
		decayed := ComputeEventDecay(m0, float64(h.Direction), prof.DecayModel, *prof.HalfLifeHours, elapsed, pricedIn)
		if !isFiniteFloat64(decayed) {
			continue
		}
		a := bySym[sym]
		if a == nil {
			a = &acc{}
			bySym[sym] = a
		}
		a.netImpact += decayed
		a.count++
		if math.Abs(decayed) > a.topAbs {
			a.topAbs = math.Abs(decayed)
			el := elapsed
			hl := *prof.HalfLifeHours
			a.elapsedHours = &el
			a.halfLife = &hl
		}
	}

	for sym, a := range bySym {
		if a.count == 0 {
			continue
		}
		imp := a.netImpact
		out[sym] = biz.EventImpactSnapshot{
			DecayedImpact: &imp,
			ElapsedHours:  a.elapsedHours,
			HalfLifeHours: a.halfLife,
		}
	}
	return out, nil
}

// ComputeEventDecay 按综合升级总方案 §2.2 计算单条事件在 elapsedHours 时刻的衰减冲击 I(t)：
//   - exponential（PULSE/SWING）：dir * M0 * exp(-ln2/τ * t) * (1 - 0.6 * pricedIn)
//   - power_law（CYCLE/STRUCTURAL）：dir * M0 / (1 + 0.1 * t/τ)^1.2 * (1 - 0.6 * pricedIn)
func ComputeEventDecay(m0, direction float64, decayModel string, halfLifeHours, elapsedHours, pricedInRatio float64) float64 {
	if halfLifeHours <= 0 || !isFiniteFloat64(m0) || !isFiniteFloat64(elapsedHours) {
		return math.NaN()
	}
	if elapsedHours < 0 {
		elapsedHours = 0
	}
	if pricedInRatio < 0 {
		pricedInRatio = 0
	} else if pricedInRatio > 1 {
		pricedInRatio = 1
	}
	var decay float64
	if strings.EqualFold(strings.TrimSpace(decayModel), "power_law") {
		decay = math.Pow(1.0+0.1*(elapsedHours/halfLifeHours), -1.2)
	} else {
		decay = math.Exp(-math.Ln2 * (elapsedHours / halfLifeHours))
	}
	dir := 1.0
	if direction < 0 {
		dir = -1.0
	}
	return dir * math.Abs(m0) * decay * (1.0 - 0.6*pricedInRatio)
}

func enrichFromLiveQuote(s *rules.Snapshot, b *ent.StockBasic, q market.Snapshot, asOf time.Time) {
	if len(q.Bid) > 0 && q.Bid[0][0] > 0 && isFiniteFloat64(q.Bid[0][0]) {
		setSnapFactor(s, rules.FactorBid1, q.Bid[0][0])
	}
	if len(q.Ask) > 0 && q.Ask[0][0] > 0 && isFiniteFloat64(q.Ask[0][0]) {
		setSnapFactor(s, rules.FactorAsk1, q.Ask[0][0])
	}
	if q.Volume > 0 && q.Amount > 0 {
		vwap := q.Amount / float64(q.Volume)
		if isFiniteFloat64(vwap) && vwap > 0 {
			setSnapFactor(s, rules.FactorVWAP, vwap)
		}
	}
	if b != nil && b.FloatShare != nil && *b.FloatShare > 0 && q.Volume > 0 {
		setSnapFactor(s, rules.FactorTurnoverRate, float64(q.Volume)/float64(*b.FloatShare))
	}
	if obi, ofiZ, ok := ComputeL1OrderbookOFI(q.Bid, q.Ask); ok {
		setSnapFactor(s, biz.FactorOBITop5, obi)
		setSnapFactor(s, rules.FactorOFIZ, ofiZ)
	}
	// 封死涨停时从买一封单估算 seal_to_float_mv，并同步更新盘中微结构环形缓存
	var (
		sealAmt   float64
		isSealed  bool
		touchedUp bool
	)
	if s.PrevClose() > 0 {
		if ratio, err := ashare.RatioOn(s.Symbol, s.ST, asOf); err == nil && ratio > 0 {
			up, _ := ashare.Limit(s.PrevClose(), ratio)
			if up > 0 {
				touchedUp = q.High >= up-1e-4
				noAsk := len(q.Ask) == 0 || q.Ask[0][1] <= 0
				if len(q.Bid) > 0 && q.Bid[0][0] >= up-1e-4 && q.Bid[0][1] > 0 && noAsk {
					isSealed = true
					sealAmt = q.Bid[0][0] * q.Bid[0][1]
					if b != nil && b.CircMv != nil && *b.CircMv > 0 {
						setSnapFactor(s, rules.FactorSealToFloatMV, sealAmt/(*b.CircMv))
					}
				}
			}
		}
	}
	if q.Last > 0 {
		sampleAt := q.Time
		if sampleAt.IsZero() {
			sampleAt = asOf
		}
		micro := defaultMicroTracker.Observe(s.Symbol, sampleAt, q.Last, sealAmt, isSealed, touchedUp)
		if micro.SealDrop10sPct != nil {
			setSnapFactorIfMissing(s, biz.FactorSealDrop10sPct, *micro.SealDrop10sPct)
		}
		if micro.BrokenMinutes != nil {
			setSnapFactorIfMissing(s, biz.FactorBrokenMinutes, *micro.BrokenMinutes)
		}
		if micro.Drop30sPct != nil {
			setSnapFactorIfMissing(s, biz.FactorDrop30sPct, *micro.Drop30sPct)
		}
	}
	// 09:20-09:35 集合竞价/刚开盘阶段用当日累计额与昨成交额估算竞价爆量比
	sh := asOf.In(tradecal.Shanghai())
	minOfDay := sh.Hour()*60 + sh.Minute()
	if minOfDay >= 9*60+20 && minOfDay <= 9*60+35 && q.Amount > 0 && len(s.Bars) > 0 {
		prevAmt := s.Bars[len(s.Bars)-1].Amount
		if prevAmt > 0 {
			setSnapFactor(s, rules.FactorAuctionToPrevAmt, q.Amount/prevAmt)
		}
	}
}

// MicroMetrics 是盘中短窗口实时微结构观测结果（严格「没取到 ≠ 0」：样本不足时指针保持 nil）。
type MicroMetrics struct {
	SealDrop10sPct *float64 // 近 10s 封单骤降比例 [0, 1]
	BrokenMinutes  *float64 // 炸板未回封持续分钟数
	Drop30sPct     *float64 // 近 30s 滚动涨跌幅
}

type microSample struct {
	at       time.Time
	price    float64
	sealAmt  float64
	isSealed bool
}

type symMicroState struct {
	day         string
	samples     []microSample
	wasSealed   bool
	brokenSince time.Time
}

// IntradayMicroTracker 维护按标的隔离的盘中滚动微结构缓存（10s 封单衰减 / 炸板持续分钟 / 30s 急跌），
// 仅依赖真实观测到的历史采样，缺失样本时绝不编造 0。
type IntradayMicroTracker struct {
	mu      sync.Mutex
	bySym   map[string]*symMicroState
	maxKeep time.Duration
}

var defaultMicroTracker = NewIntradayMicroTracker()

func NewIntradayMicroTracker() *IntradayMicroTracker {
	return &IntradayMicroTracker{
		bySym:   make(map[string]*symMicroState),
		maxKeep: 2 * time.Minute,
	}
}

// Observe 记录一条实时行情采样并返回可推导的短窗微结构指标。
func (t *IntradayMicroTracker) Observe(symbol string, at time.Time, price, sealAmt float64, isSealed, touchedUp bool) MicroMetrics {
	if t == nil || symbol == "" || at.IsZero() || !isFiniteFloat64(price) || price <= 0 {
		return MicroMetrics{}
	}
	day := at.In(tradecal.Shanghai()).Format("2006-01-02")

	t.mu.Lock()
	defer t.mu.Unlock()

	st := t.bySym[symbol]
	if st == nil || st.day != day {
		st = &symMicroState{day: day}
		t.bySym[symbol] = st
	}
	// 丢弃乱序旧采样，防止回放/乱序污染窗口
	if n := len(st.samples); n > 0 && at.Before(st.samples[n-1].at) {
		return MicroMetrics{}
	}

	var out MicroMetrics

	// 1. 10s 封单骤降（在 [5s, 25s] 窗口内找距当前最接近 10s 的有封单参考样本）
	if isSealed && sealAmt > 0 {
		var bestRef *microSample
		bestDiff := time.Duration(math.MaxInt64)
		for i := range st.samples {
			sm := &st.samples[i]
			if sm.sealAmt <= 0 {
				continue
			}
			dt := at.Sub(sm.at)
			if dt < 5*time.Second || dt > 25*time.Second {
				continue
			}
			diff := dt - 10*time.Second
			if diff < 0 {
				diff = -diff
			}
			if diff < bestDiff {
				bestDiff = diff
				bestRef = sm
			}
		}
		if bestRef != nil && bestRef.sealAmt > 0 {
			drop := (bestRef.sealAmt - sealAmt) / bestRef.sealAmt
			if drop < 0 {
				drop = 0
			}
			if isFiniteFloat64(drop) {
				d := drop
				out.SealDrop10sPct = &d
			}
		}
	}

	// 2. 30s 滚动涨跌幅（在 [15s, 45s] 窗口内找距当前最接近 30s 的价格参考样本）
	{
		var bestRef *microSample
		bestDiff := time.Duration(math.MaxInt64)
		for i := range st.samples {
			sm := &st.samples[i]
			if sm.price <= 0 {
				continue
			}
			dt := at.Sub(sm.at)
			if dt < 15*time.Second || dt > 45*time.Second {
				continue
			}
			diff := dt - 30*time.Second
			if diff < 0 {
				diff = -diff
			}
			if diff < bestDiff {
				bestDiff = diff
				bestRef = sm
			}
		}
		if bestRef != nil && bestRef.price > 0 {
			ret := price/bestRef.price - 1.0
			if isFiniteFloat64(ret) {
				r := ret
				out.Drop30sPct = &r
			}
		}
	}

	// 3. 炸板未回封持续分钟数
	switch {
	case isSealed:
		st.wasSealed = true
		st.brokenSince = time.Time{}
	case touchedUp && !isSealed:
		if st.wasSealed || !st.brokenSince.IsZero() {
			if st.brokenSince.IsZero() {
				st.brokenSince = at
			}
			mins := at.Sub(st.brokenSince).Minutes()
			if mins >= 0 && isFiniteFloat64(mins) {
				m := mins
				out.BrokenMinutes = &m
			}
		}
	}

	// 追加新采样并裁剪过期窗口
	if n := len(st.samples); n > 0 && st.samples[n-1].at.Equal(at) {
		st.samples[n-1] = microSample{at: at, price: price, sealAmt: sealAmt, isSealed: isSealed}
	} else {
		st.samples = append(st.samples, microSample{at: at, price: price, sealAmt: sealAmt, isSealed: isSealed})
	}
	cutoff := at.Add(-t.maxKeep)
	keepFrom := 0
	for keepFrom < len(st.samples) && st.samples[keepFrom].at.Before(cutoff) {
		keepFrom++
	}
	if keepFrom > 0 {
		st.samples = append([]microSample(nil), st.samples[keepFrom:]...)
	}
	return out
}

// ComputeL1OrderbookOFI 基于五档盘口（Bid/Ask）计算加权订单簿失衡 OBI 与近似 OFI-Z。
// 严格遵守「没取到 ≠ 0」：缺少有效买卖盘深度时返回 ok=false。
func ComputeL1OrderbookOFI(bid, ask [][2]float64) (obi, ofiZ float64, ok bool) {
	weights := [5]float64{1.0, 0.8, 0.6, 0.4, 0.2}
	var wBid, wAsk float64
	for i := 0; i < len(bid) && i < len(weights); i++ {
		if bid[i][0] > 0 && bid[i][1] > 0 {
			wBid += bid[i][1] * weights[i]
		}
	}
	for i := 0; i < len(ask) && i < len(weights); i++ {
		if ask[i][0] > 0 && ask[i][1] > 0 {
			wAsk += ask[i][1] * weights[i]
		}
	}
	total := wBid + wAsk
	if total <= 0 {
		return 0, 0, false
	}
	obi = (wBid - wAsk) / total
	ofiZ = obi * 2.5
	return obi, ofiZ, true
}

func (m *marketSource) enrichFromEmotionFrozen(ctx context.Context, snaps []rules.Snapshot, byIdx map[string]int, day, asOf time.Time) {
	row, err := m.d.client.EmotionDayFrozen.Query().
		Where(
			emotiondayfrozen.TradeDateLTE(day),
			emotiondayfrozen.CapturedAtLTE(asOf),
		).
		Order(emotiondayfrozen.ByTradeDate(sql.OrderDesc())).
		First(ctx)
	if err != nil {
		return
	}
	for i := range snaps {
		if row.Promo12 != nil {
			setSnapFactor(&snaps[i], rules.FactorPromo12, *row.Promo12/100.0)
		}
		if row.Promo23 != nil {
			setSnapFactor(&snaps[i], rules.FactorPromo23, *row.Promo23/100.0)
		}
		if row.PromoHigh != nil {
			setSnapFactor(&snaps[i], rules.FactorPromoHigh, *row.PromoHigh/100.0)
		}
		if row.TierRedRate != nil {
			setSnapFactor(&snaps[i], rules.FactorPrevTierRedRate, *row.TierRedRate/100.0)
		}
		if row.TierAvg != nil {
			setSnapFactor(&snaps[i], rules.FactorPrevTierAvgRet, *row.TierAvg/100.0)
		}
		if len(row.StructureGaps) > 0 {
			setSnapFactor(&snaps[i], rules.FactorLadderHasGap, 1)
		} else if row.MaxHeight != nil && *row.MaxHeight > 0 {
			setSnapFactor(&snaps[i], rules.FactorLadderHasGap, 0)
		}
	}

	// 仅当日已冻结的 theme_tree 才写入今日题材涨停家数；盘中命中昨日冻结行时绝不污染今日 SectorHeat/LimitPool。
	if !localDate(row.TradeDate).Equal(day) {
		return
	}
	for _, raw := range row.ThemeTree {
		mp, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		cnt, hasCnt := asFloat(mp["count"])
		syms, _ := mp["symbols"].([]any)
		if !hasCnt || cnt <= 0 || len(syms) == 0 {
			continue
		}
		for _, item := range syms {
			sym, ok := item.(string)
			if !ok {
				continue
			}
			if idx, found := byIdx[sym]; found {
				setSnapFactor(&snaps[idx], rules.FactorSectorLimitCount, cnt)
			}
		}
	}
}

// LimitPoolRow 是涨跌停/炸板池的纯值投影，便于无库单元测试龙头识别与封/炸态切换。
type LimitPoolRow struct {
	Symbol      string
	Pool        string // "up" / "broken" / "down"
	Reason      string
	Consecutive int
	FirstSealAt *time.Time
	LastSealAt  *time.Time
	SealAmount  float64
	AsOf        time.Time
}

// LimitPoolFactorSet 是单个标的从当日涨停/炸板池解析出的题材位阶与龙头封炸状态。
type LimitPoolFactorSet struct {
	SectorLimitCount *float64
	IsSectorLeader   *bool
	LeaderBroken     *bool
	LeaderSealed     *bool
	SealAmount       *float64
}

type limitPoolSymState struct {
	symbol      string
	latestPool  string
	latestAsOf  time.Time
	lastSealAt  *time.Time
	reason      string
	consecutive int
	firstSealAt *time.Time
	sealAmount  float64
}

// ResolveLimitPoolLeaders 基于当日全部 "up"/"broken" 记录，按每只股票最新 AsOf 裁决当前封板/炸板态，
// 在同题材全部涨停/炸板成员（含已炸板的最高板真龙头）中按最高连板数（次取最早首封时间）识别真龙头，
// 并一致产出 sector_limit_count / is_sector_leader / leader_broken / leader_sealed / seal_amount。
func ResolveLimitPoolLeaders(rows []LimitPoolRow) map[string]LimitPoolFactorSet {
	bySym := make(map[string]*limitPoolSymState, len(rows))
	for _, r := range rows {
		if r.Symbol == "" || (r.Pool != "up" && r.Pool != "broken") {
			continue
		}
		st := bySym[r.Symbol]
		if st == nil {
			st = &limitPoolSymState{
				symbol:      r.Symbol,
				latestPool:  r.Pool,
				latestAsOf:  r.AsOf,
				lastSealAt:  r.LastSealAt,
				reason:      strings.TrimSpace(r.Reason),
				consecutive: r.Consecutive,
				firstSealAt: r.FirstSealAt,
			}
			if r.Pool == "up" && r.SealAmount > 0 {
				st.sealAmount = r.SealAmount
			}
			bySym[r.Symbol] = st
			continue
		}
		// 保留更高的连板高度、更早的首封时间与非空题材原因
		if r.Consecutive > st.consecutive {
			st.consecutive = r.Consecutive
		}
		if r.FirstSealAt != nil && (st.firstSealAt == nil || r.FirstSealAt.Before(*st.firstSealAt)) {
			st.firstSealAt = r.FirstSealAt
		}
		if reason := strings.TrimSpace(r.Reason); reason != "" && st.reason == "" {
			st.reason = reason
		}
		// 比较 AsOf 决定最新封板/炸板状态（处理 10:15 炸板 -> 11:00 回封，以及 09:35 封板 -> 10:20 炸板）
		newer := r.AsOf.After(st.latestAsOf)
		if !newer && r.AsOf.Equal(st.latestAsOf) {
			if r.Pool == "up" && r.LastSealAt != nil && (st.lastSealAt == nil || r.LastSealAt.After(*st.lastSealAt)) {
				newer = true
			}
		}
		if newer {
			st.latestPool = r.Pool
			st.latestAsOf = r.AsOf
			st.lastSealAt = r.LastSealAt
			if reason := strings.TrimSpace(r.Reason); reason != "" {
				st.reason = reason
			}
			if r.Pool == "up" && r.SealAmount > 0 {
				st.sealAmount = r.SealAmount
			} else if r.Pool == "broken" {
				st.sealAmount = 0
			}
		}
	}

	type themeAgg struct {
		upCount int
		leader  *limitPoolSymState
		members []*limitPoolSymState
	}
	themes := map[string]*themeAgg{}
	out := make(map[string]LimitPoolFactorSet, len(bySym))
	for _, st := range bySym {
		var fs LimitPoolFactorSet
		if st.latestPool == "up" && st.sealAmount > 0 {
			amt := st.sealAmount
			fs.SealAmount = &amt
		}
		out[st.symbol] = fs
		if st.reason == "" {
			continue
		}
		ag := themes[st.reason]
		if ag == nil {
			ag = &themeAgg{}
			themes[st.reason] = ag
		}
		ag.members = append(ag.members, st)
		if st.latestPool == "up" {
			ag.upCount++
		}
		if ag.leader == nil || isBetterLeader(st, ag.leader) {
			ag.leader = st
		}
	}

	for _, ag := range themes {
		leaderSym := ""
		leaderBroken := false
		leaderSealed := false
		if ag.leader != nil {
			leaderSym = ag.leader.symbol
			leaderBroken = ag.leader.latestPool == "broken"
			leaderSealed = ag.leader.latestPool == "up"
		}
		for _, m := range ag.members {
			fs := out[m.symbol]
			if ag.upCount > 0 {
				cnt := float64(ag.upCount)
				fs.SectorLimitCount = &cnt
			}
			if leaderSym != "" {
				isL := m.symbol == leaderSym
				lb := leaderBroken
				ls := leaderSealed
				fs.IsSectorLeader = &isL
				fs.LeaderBroken = &lb
				fs.LeaderSealed = &ls
			}
			out[m.symbol] = fs
		}
	}
	return out
}

func isBetterLeader(cand, cur *limitPoolSymState) bool {
	if cand.consecutive != cur.consecutive {
		return cand.consecutive > cur.consecutive
	}
	if cand.firstSealAt != nil && cur.firstSealAt != nil && !cand.firstSealAt.Equal(*cur.firstSealAt) {
		return cand.firstSealAt.Before(*cur.firstSealAt)
	}
	if cand.firstSealAt != nil && cur.firstSealAt == nil {
		return true
	}
	if cand.firstSealAt == nil && cur.firstSealAt != nil {
		return false
	}
	return cand.symbol < cur.symbol
}

func (m *marketSource) enrichFromLimitPool(
	ctx context.Context,
	snaps []rules.Snapshot,
	byIdx map[string]int,
	basicBySym map[string]*ent.StockBasic,
	day, asOf time.Time,
) {
	// 14 个自然日回看窗：完整覆盖国庆（8天）与春节（9-10天）长假后的前一交易日涨停池，且严格限制 AsOf<=asOf 防未来函数。
	rows, err := m.d.client.LimitPool.Query().
		Where(
			limitpool.TradeDateGTE(day.AddDate(0, 0, -14)),
			limitpool.TradeDateLTE(day),
			limitpool.AsOfLTE(asOf),
		).
		Order(limitpool.ByTradeDate(sql.OrderDesc())).
		All(ctx)
	if err != nil || len(rows) == 0 {
		return
	}

	var todayRows []LimitPoolRow
	var prevRows []*ent.LimitPool
	var prevDay time.Time
	for _, r := range rows {
		d := localDate(r.TradeDate)
		if d.Equal(day) {
			todayRows = append(todayRows, LimitPoolRow{
				Symbol:      r.Symbol,
				Pool:        r.Pool,
				Reason:      r.Reason,
				Consecutive: r.Consecutive,
				FirstSealAt: r.FirstSealAt,
				LastSealAt:  r.LastSealAt,
				SealAmount:  r.SealAmount,
				AsOf:        r.AsOf,
			})
		} else if prevDay.IsZero() || d.Equal(prevDay) {
			prevDay = d
			prevRows = append(prevRows, r)
		}
	}

	// 当日涨停/炸板池：按最新 AsOf 裁决封板/炸板态，并纳入已炸板真龙头防止 Veto #6 与传导判断失明
	if len(todayRows) > 0 {
		resolved := ResolveLimitPoolLeaders(todayRows)
		for sym, fs := range resolved {
			idx, ok := byIdx[sym]
			if !ok {
				continue
			}
			if fs.SectorLimitCount != nil {
				setSnapFactor(&snaps[idx], rules.FactorSectorLimitCount, *fs.SectorLimitCount)
			}
			if fs.IsSectorLeader != nil {
				if *fs.IsSectorLeader {
					setSnapFactor(&snaps[idx], rules.FactorIsSectorLeader, 1)
				} else {
					setSnapFactor(&snaps[idx], rules.FactorIsSectorLeader, 0)
				}
			}
			if fs.LeaderBroken != nil {
				if *fs.LeaderBroken {
					setSnapFactor(&snaps[idx], rules.FactorLeaderBroken, 1)
				} else {
					setSnapFactor(&snaps[idx], rules.FactorLeaderBroken, 0)
				}
			}
			if fs.LeaderSealed != nil {
				if *fs.LeaderSealed {
					setSnapFactor(&snaps[idx], biz.FactorLeaderSealed, 1)
				} else {
					setSnapFactor(&snaps[idx], biz.FactorLeaderSealed, 0)
				}
			}
			if fs.SealAmount != nil && *fs.SealAmount > 0 {
				if b := basicBySym[sym]; b != nil && b.CircMv != nil && *b.CircMv > 0 {
					setSnapFactor(&snaps[idx], rules.FactorSealToFloatMV, *fs.SealAmount/(*b.CircMv))
				}
			}
		}
	}

	// 前一交易日涨停池：昨日首封分钟、昨日炸板次数、开盘预期差 gap_surprise
	for _, r := range prevRows {
		if r.Pool != "up" {
			continue
		}
		idx, ok := byIdx[r.Symbol]
		if !ok {
			continue
		}
		var firstSealMin *float64
		if r.FirstSealAt != nil {
			sh := r.FirstSealAt.In(tradecal.Shanghai())
			mins := float64((sh.Hour()*60 + sh.Minute()) - (9*60 + 30))
			if mins < 0 {
				mins = 0
			}
			setSnapFactor(&snaps[idx], rules.FactorFirstSealMinute, mins)
			firstSealMin = &mins
		}
		openCnt := float64(r.OpenCount)
		setSnapFactor(&snaps[idx], rules.FactorPrevOpenCount, openCnt)

		if snaps[idx].Today != nil && snaps[idx].PrevClose() > 0 && snaps[idx].Today.Open > 0 {
			oneWord := isOneWordBar(snaps[idx])
			if gs, gok := ComputeGapSurprise(snaps[idx].Today.Open, snaps[idx].PrevClose(), oneWord, firstSealMin, r.OpenCount); gok {
				setSnapFactor(&snaps[idx], rules.FactorGapSurprise, gs)
			}
		}
	}
}

// ComputeGapSurprise 根据昨日涨停质量（是否一字板/首封时间/炸板次数）与今日开盘价计算开盘预期差：
// gap_surprise = today_gap - expected_gap(prev_seal_type)。
func ComputeGapSurprise(todayOpen, prevClose float64, prevOneWord bool, firstSealMinute *float64, prevOpenCount int) (float64, bool) {
	if todayOpen <= 0 || prevClose <= 0 || !isFiniteFloat64(todayOpen) || !isFiniteFloat64(prevClose) {
		return 0, false
	}
	todayGap := todayOpen/prevClose - 1.0
	var expected float64
	switch {
	case prevOneWord:
		expected = 0.05
	case prevOpenCount >= 1:
		expected = -0.01
	case firstSealMinute != nil && *firstSealMinute <= 30:
		expected = 0.03
	default:
		expected = 0.015
	}
	return todayGap - expected, true
}

func isOneWordBar(s rules.Snapshot) bool {
	if len(s.Bars) == 0 {
		return false
	}
	b := s.Bars[len(s.Bars)-1]
	return b.Open > 0 && math.Abs(b.Open-b.High) < 1e-4 && math.Abs(b.Open-b.Low) < 1e-4 && math.Abs(b.Open-b.Close) < 1e-4
}

func (m *marketSource) enrichFromSectorHeat(
	ctx context.Context,
	snaps []rules.Snapshot,
	byIdx map[string]int,
	codes []string,
	day, asOf time.Time,
) {
	heats, err := m.d.client.SectorHeat.Query().
		Where(sectorheat.TradeDateEQ(day), sectorheat.AsOfLTE(asOf)).
		Order(sectorheat.ByAsOf(sql.OrderDesc())).
		All(ctx)
	if err != nil || len(heats) == 0 {
		return
	}
	// 每个板块只取 asOf 前最新一行
	latestBySector := make(map[string]*ent.SectorHeat, len(heats))
	for _, h := range heats {
		if _, ok := latestBySector[h.SectorCode]; !ok {
			latestBySector[h.SectorCode] = h
		}
	}
	// 计算各板块成交额在全板块中的拥挤度分位 [0, 1]
	amounts := make([]float64, 0, len(latestBySector))
	for _, h := range latestBySector {
		if h.Amount > 0 {
			amounts = append(amounts, h.Amount)
		}
	}
	sort.Float64s(amounts)
	crowdPct := func(amt float64) (float64, bool) {
		if amt <= 0 || len(amounts) < 2 {
			return 0, false
		}
		pos := sort.SearchFloat64s(amounts, amt)
		return float64(pos) / float64(len(amounts)-1), true
	}

	// 查成员映射（限定到当前 codes 列表）
	members, err := m.d.client.SectorMember.Query().
		Where(
			sectormember.SymbolIn(codes...),
			sectormember.InDateLTE(day),
			sectormember.Or(sectormember.OutDateIsNil(), sectormember.OutDateGT(day)),
		).
		All(ctx)
	if err != nil || len(members) == 0 {
		return
	}
	// 每只股票取热度最高（UpLimitCount 最高，次取 Heat）的所属板块
	bestHeat := make(map[string]*ent.SectorHeat, len(members))
	for _, mem := range members {
		h, ok := latestBySector[mem.SectorCode]
		if !ok {
			continue
		}
		cur := bestHeat[mem.Symbol]
		if cur == nil || h.UpLimitCount > cur.UpLimitCount || (h.UpLimitCount == cur.UpLimitCount && h.Heat > cur.Heat) {
			bestHeat[mem.Symbol] = h
		}
	}
	for sym, h := range bestHeat {
		idx, ok := byIdx[sym]
		if !ok {
			continue
		}
		if h.UpLimitCount > 0 {
			setSnapFactorIfMissing(&snaps[idx], rules.FactorSectorLimitCount, float64(h.UpLimitCount))
		}
		if h.LeaderSymbol != "" {
			if sym == h.LeaderSymbol {
				setSnapFactorIfMissing(&snaps[idx], rules.FactorIsSectorLeader, 1)
			} else {
				setSnapFactorIfMissing(&snaps[idx], rules.FactorIsSectorLeader, 0)
			}
		}
		if pct, pok := crowdPct(h.Amount); pok {
			setSnapFactor(&snaps[idx], rules.FactorSectorCrowdingPct, pct)
		}
	}
}

func (m *marketSource) enrichFromLHB(
	ctx context.Context,
	snaps []rules.Snapshot,
	byIdx map[string]int,
	codes []string,
	day time.Time,
) {
	// 14 个自然日回看窗：覆盖国庆/春节长假，单票按交易日倒序最多汇总最近 3 个上榜日。
	seats, err := m.d.client.LhbSeat.Query().
		Where(
			lhbseat.SymbolIn(codes...),
			lhbseat.TradeDateGTE(day.AddDate(0, 0, -14)),
			lhbseat.TradeDateLTE(day),
		).
		Order(lhbseat.ByTradeDate(sql.OrderDesc())).
		All(ctx)
	if err != nil || len(seats) == 0 {
		return
	}
	seatTags := map[string]string{}
	if profs, perr := m.d.client.LhbSeatProfile.Query().All(ctx); perr == nil {
		for _, p := range profs {
			seatTags[p.SeatName] = strings.ToLower(strings.TrimSpace(p.SeatTag))
		}
	}
	if tags, terr := m.d.client.SeatTag.Query().All(ctx); terr == nil {
		for _, t := range tags {
			if _, exists := seatTags[t.SeatName]; !exists {
				seatTags[t.SeatName] = strings.ToLower(strings.TrimSpace(t.Tag))
			}
		}
	}

	bySym := make(map[string][]SeatAmount)
	symDays := make(map[string]map[string]struct{})
	for _, s := range seats {
		dKey := localDate(s.TradeDate).Format("2006-01-02")
		days := symDays[s.Symbol]
		if days == nil {
			days = map[string]struct{}{}
			symDays[s.Symbol] = days
		}
		if _, seen := days[dKey]; !seen {
			if len(days) >= 3 {
				continue
			}
			days[dKey] = struct{}{}
		}
		bySym[s.Symbol] = append(bySym[s.Symbol], SeatAmount{
			SeatName:   s.SeatName,
			BuyAmount:  s.BuyAmount,
			SellAmount: s.SellAmount,
		})
	}
	for sym, list := range bySym {
		idx, ok := byIdx[sym]
		if !ok {
			continue
		}
		if qr, lr, rok := ComputeLHBSeatRatios(list, seatTags); rok {
			setSnapFactor(&snaps[idx], rules.FactorLHBQuantRatio, qr)
			setSnapFactor(&snaps[idx], rules.FactorLHBLasaRatio, lr)
		}
	}
}

// SeatAmount 描述单条龙虎榜席位成交金额。
type SeatAmount struct {
	SeatName   string
	BuyAmount  float64
	SellAmount float64
}

// ComputeLHBSeatRatios 按四维席位画像（quant / lasa）计算龙虎榜量化占比与拉萨系占比。
// 严格遵守「没取到 ≠ 0」：无有效成交额时返回 ok=false。
func ComputeLHBSeatRatios(seats []SeatAmount, tagBySeat map[string]string) (quantRatio, lasaRatio float64, ok bool) {
	var total, quantAmt, lasaAmt float64
	for _, s := range seats {
		amt := math.Abs(s.BuyAmount) + math.Abs(s.SellAmount)
		if amt <= 0 || !isFiniteFloat64(amt) {
			continue
		}
		total += amt
		tag := strings.ToLower(strings.TrimSpace(tagBySeat[s.SeatName]))
		switch {
		case tag == "quant":
			quantAmt += amt
		case tag == "lasa" || strings.Contains(s.SeatName, "拉萨"):
			lasaAmt += amt
		}
	}
	if total <= 0 {
		return 0, 0, false
	}
	return quantAmt / total, lasaAmt / total, true
}

func (m *marketSource) enrichFromEquityUnlock(
	ctx context.Context,
	snaps []rules.Snapshot,
	byIdx map[string]int,
	codes []string,
	day time.Time,
) {
	rows, err := m.d.client.EquityUnlock.Query().
		Where(
			equityunlock.SymbolIn(codes...),
			equityunlock.FreeDateGTE(day),
			equityunlock.FreeDateLTE(day.AddDate(0, 0, 30)),
		).
		All(ctx)
	if err != nil || len(rows) == 0 {
		return
	}
	sums := map[string]float64{}
	hasVal := map[string]bool{}
	for _, r := range rows {
		if r.RatioPct != nil && *r.RatioPct > 0 && isFiniteFloat64(*r.RatioPct) {
			sums[r.Symbol] += *r.RatioPct / 100.0
			hasVal[r.Symbol] = true
		}
	}
	for sym, ratio := range sums {
		if !hasVal[sym] {
			continue
		}
		if idx, ok := byIdx[sym]; ok {
			setSnapFactor(&snaps[idx], rules.FactorLockupRatio, ratio)
		}
	}
}

func (m *marketSource) enrichFromStockFactor(
	ctx context.Context,
	snaps []rules.Snapshot,
	byIdx map[string]int,
	codes []string,
	day, asOf time.Time,
) {
	rows, err := m.d.client.StockFactor.Query().
		Where(
			stockfactor.TradeDateEQ(day),
			stockfactor.AsOfLTE(asOf),
			stockfactor.StaleEQ(false),
			stockfactor.SymbolIn(codes...),
		).
		Order(stockfactor.ByAsOf(sql.OrderAsc())).
		All(ctx)
	if err != nil || len(rows) == 0 {
		return
	}
	for _, r := range rows {
		idx, ok := byIdx[r.Symbol]
		if !ok || len(r.Factors) == 0 {
			continue
		}
		for k, v := range r.Factors {
			if !isFiniteFloat64(v) {
				continue
			}
			switch k {
			case "turnover":
				// pkg/market/indicator.go 存百分数（如 15 表示 15%），规整为小数比例
				if _, exists := snaps[idx].Factor(rules.FactorTurnoverRate); !exists {
					setSnapFactor(&snaps[idx], rules.FactorTurnoverRate, v/100.0)
				}
			case "auction_amount_prev":
				// pkg/market/auction.go 存百分数，规整为小数比例
				if _, exists := snaps[idx].Factor(rules.FactorAuctionToPrevAmt); !exists {
					setSnapFactor(&snaps[idx], rules.FactorAuctionToPrevAmt, v/100.0)
				}
			case "main_net":
				setSnapFactorIfMissing(&snaps[idx], biz.FactorMainNetInflow, v)
			default:
				setSnapFactor(&snaps[idx], k, v)
			}
		}
	}
}

// PopulateShortlineFromFactors 将 Snapshot.Factors 中已观测到的短线因子镜像到强类型 ShortlineFactors。
// 严格遵守「没取到 ≠ 0」：缺失因子对应的指针保持 nil，绝不填 0。
func PopulateShortlineFromFactors(s *rules.Snapshot) {
	if s == nil || len(s.Factors) == 0 {
		return
	}
	sf := s.Shortline
	if sf == nil {
		sf = &rules.ShortlineFactors{}
	}
	setF := func(key string, dst **float64) {
		if v, ok := s.Factor(key); ok && *dst == nil {
			*dst = rules.Float64Ptr(v)
		}
	}
	setB := func(key string, dst **bool) {
		if b, ok := s.FactorBool(key); ok && *dst == nil {
			*dst = rules.BoolPtr(b)
		}
	}

	setF(rules.FactorPromo12, &sf.Promo12)
	setF(rules.FactorPromo23, &sf.Promo23)
	setF(rules.FactorPromoHigh, &sf.PromoHigh)
	setF(rules.FactorPrevTierRedRate, &sf.PrevTierRedRate)
	setF(rules.FactorPrevTierAvgRet, &sf.PrevTierAvgRet)
	setB(rules.FactorLadderHasGap, &sf.LadderHasGap)

	setF(rules.FactorSectorLimitCount, &sf.SectorLimitCount)
	setB(rules.FactorIsSectorLeader, &sf.IsSectorLeader)
	setF(rules.FactorFirstSealMinute, &sf.FirstSealMinute)
	setF(rules.FactorPrevOpenCount, &sf.PrevOpenCount)
	setF(rules.FactorSealToFloatMV, &sf.SealToFloatMV)

	setF(rules.FactorChipProfitRatio, &sf.ChipProfitRatio)
	setF(rules.FactorChipResistanceDist, &sf.ChipResistanceDist)
	setF(rules.FactorLHBQuantRatio, &sf.LHBQuantRatio)
	setF(rules.FactorLHBLasaRatio, &sf.LHBLasaRatio)

	setF(rules.FactorRegNextUpHeadroom, &sf.RegNextUpHeadroom)

	setF(rules.FactorAuctionWithdrawRatio, &sf.AuctionWithdrawRatio)
	setF(rules.FactorAuctionToPrevAmt, &sf.AuctionToPrevAmt)
	setF(rules.FactorAuctionUnmatchedBuyMV, &sf.AuctionUnmatchedBuyMV)
	setF(rules.FactorGapSurprise, &sf.GapSurprise)

	setF(rules.FactorKronosUpProb, &sf.KronosUpProb)
	setF(rules.FactorKronosVolAmp, &sf.KronosVolAmp)

	setF(rules.FactorOFIZ, &sf.OFIZ)
	setF(rules.FactorVPINPct, &sf.VPINPct)
	setF(rules.FactorSectorCrowdingPct, &sf.SectorCrowdingPct)

	setF(rules.FactorLockupRatio, &sf.LockupRatio)
	setB(rules.FactorLeaderBroken, &sf.LeaderBroken)
	setB(rules.FactorPrevOneWord, &sf.PrevOneWord)
	setF(rules.FactorNoveltyScore, &sf.NoveltyScore)
	setF(rules.FactorVWAP, &sf.VWAP)

	s.Shortline = sf
}

func setSnapFactor(s *rules.Snapshot, key string, val float64) {
	if !isFiniteFloat64(val) {
		return
	}
	if s.Factors == nil {
		s.Factors = map[string]float64{}
	}
	s.Factors[key] = val
}

func setSnapFactorIfMissing(s *rules.Snapshot, key string, val float64) {
	if !isFiniteFloat64(val) {
		return
	}
	if _, ok := s.Factor(key); ok {
		return
	}
	setSnapFactor(s, key, val)
}

func isFiniteFloat64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func asFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, isFiniteFloat64(x)
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	default:
		return 0, false
	}
}
