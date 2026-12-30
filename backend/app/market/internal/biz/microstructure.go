package biz

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"server/pkg/ashare"
	"server/pkg/market"
	"server/pkg/tradecal"
)

const (
	maxMicroSnapsPerSym   = 40
	maxAuctionSnapsPerSym = 300 // 覆盖 09:15-09:29 全部 3 秒快照（~300 帧），绝不淘汰 09:15-09:20 诱多锚点
	defaultAuctionTop     = 50
	maxAuctionTop         = 200
	defaultSectorTop      = 10
	maxSectorTop          = 30
)

// microRingCache 保存每个 Usecase 当日观察到的 L2/竞价快照环形缓存，支持并发安全读写。
// 不侵入 Usecase 结构体字段，同时保证多帧 OFI、撤单代理比与 09:15-09:25 竞价微结构可跨轮累积。
type microRingCache struct {
	mu      sync.RWMutex
	day     time.Time
	snaps   map[string][]market.Snapshot
	auction map[string][]market.Snapshot
}

var microCaches sync.Map // *Usecase -> *microRingCache

func microCacheFor(u *Usecase) *microRingCache {
	if v, ok := microCaches.Load(u); ok {
		return v.(*microRingCache)
	}
	c := &microRingCache{
		snaps:   map[string][]market.Snapshot{},
		auction: map[string][]market.Snapshot{},
	}
	actual, _ := microCaches.LoadOrStore(u, c)
	return actual.(*microRingCache)
}

func (c *microRingCache) resetIfDayChangedLocked(day time.Time) {
	d := market.DateOf(day)
	if !c.day.IsZero() && !c.day.Equal(d) {
		c.snaps = map[string][]market.Snapshot{}
		c.auction = map[string][]market.Snapshot{}
	}
	c.day = d
}

// RecordMicroSnapshot 将一条实时/竞价快照写入该 Usecase 的当日微结构缓存（按时间戳去重，按上限截断）。
func (u *Usecase) RecordMicroSnapshot(s market.Snapshot) {
	if u == nil || s.Symbol == "" || s.Time.IsZero() {
		return
	}
	c := microCacheFor(u)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resetIfDayChangedLocked(s.Time)

	appendDedup := func(m map[string][]market.Snapshot, sym string, snap market.Snapshot, capLimit int, preserveAuctionAnchors bool) {
		list := m[sym]
		for i := len(list) - 1; i >= 0; i-- {
			if list[i].Time.Equal(snap.Time) {
				// 同时间戳更新覆盖，避免重复帧扭曲 OLS 斜率
				list[i] = snap
				m[sym] = list
				return
			}
			if list[i].Time.Before(snap.Time) {
				break
			}
		}
		list = append(list, snap)
		if len(list) > capLimit {
			if preserveAuctionAnchors {
				list = trimAuctionSnapshotsPreservingAnchors(list, capLimit)
			} else {
				list = list[len(list)-capLimit:]
			}
		}
		m[sym] = list
	}

	appendDedup(c.snaps, s.Symbol, s, maxMicroSnapsPerSym, false)
	sh := s.Time.In(tradecal.Shanghai())
	sec := sh.Hour()*3600 + sh.Minute()*60 + sh.Second()
	if sec >= 9*3600+15*60 && sec <= 9*3600+29*60+59 {
		appendDedup(c.auction, s.Symbol, s, maxAuctionSnapsPerSym, true)
	}
}

// trimAuctionSnapshotsPreservingAnchors 在极端高频（如 1 秒频 >300 帧）下裁切竞价缓存时，
// 强制保留 09:15-09:20 峰值买一帧与最接近 09:20:05 的锚点帧，保证 WithdrawTrapRatio 永不因淘汰退化。
func trimAuctionSnapshotsPreservingAnchors(list []market.Snapshot, capLimit int) []market.Snapshot {
	if len(list) <= capLimit {
		return list
	}
	const (
		sec091500 = 9*3600 + 15*60
		sec092000 = 9*3600 + 20*60
		sec092005 = 9*3600 + 20*60 + 5
		sec092030 = 9*3600 + 20*60 + 30
	)
	peakIdx := -1
	peakNotional := -1.0
	anchorIdx := -1
	bestDist := int(1 << 30)
	for i, s := range list {
		sh := s.Time.In(tradecal.Shanghai())
		sec := sh.Hour()*3600 + sh.Minute()*60 + sh.Second()
		if sec >= sec091500 && sec < sec092000 {
			p, v := s.Bid1()
			n := p * float64(v)
			if n > peakNotional {
				peakNotional = n
				peakIdx = i
			}
		}
		if sec >= sec092000 && sec <= sec092030 {
			dist := sec - sec092005
			if dist < 0 {
				dist = -dist
			}
			if dist < bestDist {
				bestDist = dist
				anchorIdx = i
			}
		}
	}
	keepHead := make([]market.Snapshot, 0, 2)
	tailStart := len(list) - capLimit
	if peakIdx >= 0 && peakIdx < tailStart {
		keepHead = append(keepHead, list[peakIdx])
	}
	if anchorIdx >= 0 && anchorIdx < tailStart && anchorIdx != peakIdx {
		keepHead = append(keepHead, list[anchorIdx])
	}
	tailStart = len(list) - (capLimit - len(keepHead))
	if tailStart < 0 {
		tailStart = 0
	}
	out := make([]market.Snapshot, 0, capLimit)
	out = append(out, keepHead...)
	out = append(out, list[tailStart:]...)
	return out
}

func (u *Usecase) recentSnapshots(sym string, day time.Time) []market.Snapshot {
	c := microCacheFor(u)
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.day.IsZero() && !sameDate(c.day, day) {
		return nil
	}
	src := c.snaps[sym]
	if len(src) == 0 {
		return nil
	}
	out := make([]market.Snapshot, len(src))
	copy(out, src)
	return out
}

func (u *Usecase) auctionSnapshotsOn(day time.Time) map[string][]market.Snapshot {
	c := microCacheFor(u)
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.day.IsZero() || !sameDate(c.day, day) || len(c.auction) == 0 {
		return nil
	}
	out := make(map[string][]market.Snapshot, len(c.auction))
	for sym, list := range c.auction {
		cp := make([]market.Snapshot, len(list))
		copy(cp, list)
		out[sym] = cp
	}
	return out
}

/* ==========================================================================
   1. GET /api/market/auction/board — 09:15–09:29 集合竞价博弈看板
   ========================================================================== */

// CallAuctionBoardReport 是集合竞价微结构博弈看板的完整回包。
type CallAuctionBoardReport struct {
	TradeDate                string                       `json:"trade_date"`
	AsOf                     time.Time                    `json:"as_of"`
	Found                    bool                         `json:"found"`
	Stale                    bool                         `json:"stale"`
	Degraded                 bool                         `json:"degraded"`
	Window                   market.IntradayWindow        `json:"window"`
	TotalCount               int                          `json:"total_count"`
	SuperExpectedCount       int                          `json:"super_expected_count"`
	UnderperformingTrapCount int                          `json:"underperforming_trap_count"`
	FakeSpoofTrapCount       int                          `json:"fake_spoof_trap_count"`
	Items                    []market.CallAuctionAnalysis `json:"items"`
}

// CallAuctionBoard 生成按 GapSurprise 降序排列的 09:15–09:29 集合竞价博弈看板，带撤单诱多/不及预期陷阱标记。
func (u *Usecase) CallAuctionBoard(ctx context.Context, day time.Time, top int, now time.Time) (*CallAuctionBoardReport, error) {
	if now.IsZero() {
		now = time.Now()
	}
	if top <= 0 {
		top = defaultAuctionTop
	}
	if top > maxAuctionTop {
		top = maxAuctionTop
	}

	explicitDay := !day.IsZero()
	if !explicitDay {
		day = market.DateOf(now)
	} else {
		day = market.DateOf(day)
	}

	report := &CallAuctionBoardReport{
		TradeDate: day.Format("2006-01-02"),
		AsOf:      now,
		Window:    market.IntradayWindowTag(now),
		Items:     []market.CallAuctionAnalysis{},
	}

	// 1. 采集实时竞价快照（若查询当日）并先写入去重缓存，再统一读取 cachedAuction（杜绝重复帧污染 OLS）
	liveOpen := map[string]market.Snapshot{}
	if sameDate(day, now) && u.snaps != nil {
		if all, err := u.snaps.All(ctx); err == nil {
			for _, sp := range all {
				if !ashare.IsAStock(sp.Symbol) || !sameDate(sp.Time, day) {
					continue
				}
				sh := sp.Time.In(tradecal.Shanghai())
				sec := sh.Hour()*3600 + sh.Minute()*60 + sh.Second()
				if sec >= 9*3600+15*60 && sec <= 9*3600+29*60+59 {
					u.RecordMicroSnapshot(sp)
					liveOpen[sp.Symbol] = sp
				}
			}
		} else {
			u.log.Warnf("call auction board live snaps failed: %v", err)
		}
	}
	cachedAuction := u.auctionSnapshotsOn(day)
	if cachedAuction == nil {
		cachedAuction = map[string][]market.Snapshot{}
	}

	asOfCut := time.Date(day.Year(), day.Month(), day.Day(), 9, 26, 0, 0, tradecal.Shanghai())
	factorRows, err := u.repo.FactorsAt(ctx, day, KindAuction, asOfCut, nil)
	if err != nil {
		return nil, err
	}

	// 未显式指定日期且当日既无竞价快照也无落库竞价因子时，回退至最近已收盘交易日并标 stale
	if !explicitDay && len(cachedAuction) == 0 && len(factorRows) == 0 && u.cal != nil {
		if last, err := u.cal.LastClosedDay(now); err == nil && !sameDate(last, day) {
			day = last
			report.TradeDate = day.Format("2006-01-02")
			report.Stale = true
			asOfCut = time.Date(day.Year(), day.Month(), day.Day(), 9, 26, 0, 0, tradecal.Shanghai())
			factorRows, err = u.repo.FactorsAt(ctx, day, KindAuction, asOfCut, nil)
			if err != nil {
				return nil, err
			}
			cachedAuction = u.auctionSnapshotsOn(day)
			if cachedAuction == nil {
				cachedAuction = map[string][]market.Snapshot{}
			}
		}
	}

	factorMap := make(map[string]FactorRecord, len(factorRows))
	symSet := map[string]struct{}{}
	for _, r := range factorRows {
		factorMap[r.Symbol] = r
		symSet[r.Symbol] = struct{}{}
		if r.AsOf.After(report.AsOf) || !report.Found {
			report.AsOf = r.AsOf
		}
	}
	for sym, list := range cachedAuction {
		symSet[sym] = struct{}{}
		for _, s := range list {
			if s.Time.After(report.AsOf) || !report.Found {
				report.AsOf = s.Time
			}
		}
	}

	if len(symSet) == 0 {
		return report, nil
	}
	report.Found = true

	// 2. 加载前一日涨停板形态、连板高度、前一日情绪阶段、前一日日线及名称/流通股本静态
	var prevSealed map[string]int
	var prevBoards map[string]market.LimitBoard
	var prevBars map[string]market.DayBar
	var prevPhase market.Phase
	if eng := u.Engine(); eng != nil && sameDate(eng.Day(), day) {
		prevPhase = eng.PrevPhase()
	}
	if u.cal != nil {
		if prevDay, perr := u.cal.PrevOpen(day); perr == nil {
			if s, err := u.repo.SealedOn(ctx, prevDay); err == nil {
				prevSealed = s
			}
			if bs, err := u.repo.Boards(ctx, prevDay, market.DirUp, ""); err == nil {
				prevBoards = make(map[string]market.LimitBoard, len(bs))
				for _, b := range bs {
					prevBoards[b.Symbol] = b
				}
			}
			if db, err := u.repo.DailyBarsOn(ctx, prevDay); err == nil {
				prevBars = db
			}
			if prevPhase == "" {
				if ph, err := u.repo.ClosePhase(ctx, prevDay); err == nil {
					prevPhase = ph
				}
			}
		}
	}

	syms := make([]string, 0, len(symSet))
	for s := range symSet {
		syms = append(syms, s)
	}
	sort.Strings(syms)

	basicsMap := map[string]SecurityBasicRow{}
	if basics, _, err := u.repo.SecurityBasics(ctx, syms); err == nil {
		for _, b := range basics {
			basicsMap[b.Code] = b
		}
	}
	floatShareMap := map[string]int64{}
	if stocks, err := u.repo.LoadStocks(ctx); err == nil {
		for _, st := range stocks {
			if st.FloatShare > 0 {
				floatShareMap[st.Symbol] = st.FloatShare
			}
		}
	}

	// 3. 逐票执行集合竞价微结构分析
	items := make([]market.CallAuctionAnalysis, 0, len(syms))
	anyDegraded := false
	for _, sym := range syms {
		basic := basicsMap[sym]
		prevBar, hasPrevBar := prevBars[sym]
		prevBoard, hasPrevBoard := prevBoards[sym]
		prevCon := prevSealed[sym]
		if prevCon == 0 && hasPrevBoard && prevBoard.Status == market.StatusSealed {
			prevCon = prevBoard.Consecutive
		}

		sealType := inferPrevSealType(prevBoard, hasPrevBoard, prevBar, hasPrevBar, prevCon)
		var prevTurnover *float64
		if hasPrevBar {
			if fs := floatShareMap[sym]; fs > 0 && prevBar.Volume > 0 {
				tr := float64(prevBar.Volume) / float64(fs) * 100.0
				prevTurnover = &tr
			} else if basic.CircMv > 0 && prevBar.Amount > 0 {
				tr := prevBar.Amount / basic.CircMv * 100.0
				prevTurnover = &tr
			}
		}

		var preClose, prevAmt, upLimit, limitRatio float64
		if hasPrevBar {
			preClose = prevBar.Close
			prevAmt = prevBar.Amount
		}
		var openSnap *market.Snapshot
		if s, ok := liveOpen[sym]; ok {
			cp := s
			openSnap = &cp
			if preClose <= 0 && s.PreClose > 0 {
				preClose = s.PreClose
			}
		}
		if ratio, rerr := ashare.RatioOn(sym, basic.ST, day); rerr == nil && ratio > 0 {
			limitRatio = ratio
			if preClose > 0 {
				upLimit, _ = ashare.Limit(preClose, ratio)
			}
		}

		in := market.CallAuctionMicroInput{
			Symbol:          sym,
			Name:            basic.Name,
			PreClose:        preClose,
			UpLimit:         upLimit,
			LimitRatio:      limitRatio,
			PrevPhase:       prevPhase,
			PrevAmount:      prevAmt,
			PrevSealType:    sealType,
			PrevTurnover:    prevTurnover,
			PrevConsecutive: prevCon,
			PrevOpenCount:   prevBoard.OpenCount,
			Snapshots:       cachedAuction[sym],
			OpenSnapshot:    openSnap,
		}
		if fr, ok := factorMap[sym]; ok {
			in.AuctionPct = auctionFloatPtr(fr.Values, "auction_pct")
			if v, exists := fr.Values["auction_amount"]; exists {
				cp := v
				in.AuctionAmount = &cp
			}
			in.AuctionTurnover = auctionFloatPtr(fr.Values, "auction_turnover")
			in.AuctionVolRatio = auctionFloatPtr(fr.Values, "auction_vol_ratio")
			in.AuctionUnmatched = auctionFloatPtr(fr.Values, "auction_unmatched")
			in.PersistedWithdrawTrapRatio = auctionFloatPtr(fr.Values, "withdraw_trap_ratio")
			in.PersistedBidDepthWithdrawRatio = auctionFloatPtr(fr.Values, "bid_depth_withdraw_ratio")
			in.PersistedAskWithdrawRatio = auctionFloatPtr(fr.Values, "ask_withdraw_ratio")
			in.PersistedIndicativeGapDrop = auctionFloatPtr(fr.Values, "indicative_gap_drop")
			in.PersistedRampSlope = auctionFloatPtr(fr.Values, "ramp_slope")
			// 若未取到昨日全天成交额，但存在 auction_amount_prev（%），可反推 PrevAmount 补齐 ExplosionRatio
			if in.PrevAmount <= 0 && in.AuctionAmount != nil && *in.AuctionAmount > 0 {
				if pctPrev, exists := fr.Values["auction_amount_prev"]; exists && pctPrev > 0 {
					in.PrevAmount = *in.AuctionAmount / (pctPrev / 100.0)
				}
			}
		}

		analysis := market.AnalyzeCallAuction(in)
		if fr, ok := factorMap[sym]; ok && analysis.AsOf.IsZero() {
			analysis.AsOf = fr.AsOf
		}
		if fr, ok := factorMap[sym]; ok && !analysis.LimitUp && fr.Values["auction_limit_up"] > 0.5 {
			analysis.LimitUp = true
		}
		if analysis.Degraded {
			anyDegraded = true
		}
		switch analysis.Classification {
		case market.AuctionSuperExpectedWeakToStrong:
			report.SuperExpectedCount++
		case market.AuctionUnderperformingTrap:
			report.UnderperformingTrapCount++
		case market.AuctionFakeSpoofTrap:
			report.FakeSpoofTrapCount++
		}
		items = append(items, analysis)
	}

	// 4. 按 GapSurprise 降序排名（缺失 GapSurprise 排在后方，按竞价金额降序、代码升序保稳定）
	sort.Slice(items, func(i, j int) bool {
		gi, gj := items[i].GapSurprise, items[j].GapSurprise
		if (gi != nil) != (gj != nil) {
			return gi != nil
		}
		if gi != nil && gj != nil && *gi != *gj {
			return *gi > *gj
		}
		ai, aj := 0.0, 0.0
		if items[i].AuctionAmount != nil {
			ai = *items[i].AuctionAmount
		}
		if items[j].AuctionAmount != nil {
			aj = *items[j].AuctionAmount
		}
		if ai != aj {
			return ai > aj
		}
		return items[i].Symbol < items[j].Symbol
	})

	report.TotalCount = len(items)
	report.Degraded = anyDegraded
	if len(items) > top {
		items = items[:top]
	}
	report.Items = items
	return report, nil
}

func inferPrevSealType(board market.LimitBoard, hasBoard bool, prevBar market.DayBar, hasBar bool, prevCon int) string {
	if hasBoard {
		if board.Status == market.StatusBroken {
			return market.SealTypeBrokenSeal
		}
		if board.Status == market.StatusSealed {
			if hasBar && board.LimitPrice > 0 {
				const eps = 1e-4
				if prevBar.Open >= board.LimitPrice-eps && prevBar.Low >= board.LimitPrice-eps && board.OpenCount == 0 {
					return market.SealTypeOneWord
				}
				if prevBar.Open >= board.LimitPrice-eps && prevBar.Low < board.LimitPrice-eps {
					return market.SealTypeTBoard
				}
			}
			if !board.FirstSealAt.IsZero() {
				sh := board.FirstSealAt.In(tradecal.Shanghai())
				mins := sh.Hour()*60 + sh.Minute()
				if board.OpenCount == 0 && mins < 10*60 {
					return market.SealTypeEarlySeal
				}
				if mins >= 14*60 {
					return market.SealTypeTailSeal
				}
			}
			return market.SealTypeRotationalSeal
		}
	}
	if prevCon > 0 {
		return market.SealTypeRotationalSeal
	}
	return market.SealTypeNone
}

/* ==========================================================================
   2. GET /api/market/microstructure/:symbol — 单券高频微结构诊断
   ========================================================================== */

// SymbolMicrostructureReport 汇总单只股票的 OFI/WOBI、VPIN、假突破指纹、盘中资金背离、EWMA-CUSUM、BOCPD 与日内 7 窗语义。
type SymbolMicrostructureReport struct {
	Symbol            string                                `json:"symbol"`
	Name              string                                `json:"name"`
	Found             bool                                  `json:"found"`
	AsOf              time.Time                             `json:"as_of"`
	Stale             bool                                  `json:"stale"`
	BarFreq           string                                `json:"bar_freq"` // 1m / 1d / ""
	BarCount          int                                   `json:"bar_count"`
	SnapshotCount     int                                   `json:"snapshot_count"`
	Degraded          bool                                  `json:"degraded"`
	DegradeReasons    []string                              `json:"degrade_reasons"`
	Window            market.IntradayWindow                 `json:"window"`
	OFIWOBI           market.OFIWOBIResult                  `json:"ofi_wobi"`
	VPIN              market.VPINResult                     `json:"vpin"`
	FakeBreakout      market.FakeBreakoutSignal             `json:"fake_breakout"`
	CapitalDivergence market.IntradayCapitalDivergenceResult `json:"capital_divergence"`
	EWMACUSUM         market.EWMACUSUMResult                `json:"ewma_cusum"`
	BOCPD             market.BOCPDResult                    `json:"bocpd"`
}

// SymbolMicrostructure 计算单只股票的完整高频微结构指标套件。
// 严格区分实时查询与历史回放（asOf 落在历史日期或早于当前 5 分钟以上）：
// 历史查询绝不调用读取 wall-clock 的 u.Quote 或混入当日实时 Redis 快照，保持 AsOf <= asOf 且 Window 与请求时点一致。
func (u *Usecase) SymbolMicrostructure(ctx context.Context, sym string, asOf time.Time) (*SymbolMicrostructureReport, error) {
	wallNow := time.Now()
	isHistorical := false
	if asOf.IsZero() {
		asOf = wallNow
	} else if !sameDate(asOf, wallNow) || asOf.Before(wallNow.Add(-5*time.Minute)) {
		isHistorical = true
	}
	day := market.DateOf(asOf)

	report := &SymbolMicrostructureReport{
		Symbol:         sym,
		AsOf:           asOf,
		DegradeReasons: []string{},
	}

	var snaps []market.Snapshot
	if isHistorical {
		// 历史时点：仅读静态基础信息 + 截至 asOf 的当日缓存快照，绝不泄漏当下 Redis 实时快照或 1d 零点时间戳
		base, err := u.repo.StockBasic(ctx, sym)
		if err != nil {
			return nil, err
		}
		report.Name = base.Name
		report.Found = base.Found
		for _, s := range u.recentSnapshots(sym, day) {
			if !s.Time.After(asOf) {
				snaps = append(snaps, s)
			}
		}
	} else {
		q, err := u.Quote(ctx, sym)
		if err != nil {
			return nil, err
		}
		report.Name = q.Name
		report.Found = q.Found
		report.Stale = q.Stale
		// 仅当 Quote 来自真实盘口快照（q.Source == "snap"）时才采用 q.AsOf；
		// 1d 收盘行时间戳为 00:00:00，禁止用它覆盖盘中时点把 Window 误标成 pre_market。
		if q.Source == "snap" && !q.AsOf.IsZero() && !q.AsOf.After(asOf.Add(time.Minute)) {
			report.AsOf = q.AsOf
		}
		if u.snaps != nil {
			if snap, serr := u.snaps.GetOne(ctx, sym); serr == nil && snap != nil && snap.Last > 0 && sameDate(snap.Time, day) {
				u.RecordMicroSnapshot(*snap)
				if snap.Time.After(report.AsOf) && !snap.Time.After(wallNow.Add(time.Minute)) {
					report.AsOf = snap.Time
				}
				report.Found = true
			}
		}
		snaps = u.recentSnapshots(sym, day)
		if len(snaps) == 0 && (len(q.Bid) > 0 || len(q.Ask) > 0) {
			snaps = []market.Snapshot{{
				Symbol: sym, Time: report.AsOf, PreClose: q.PreClose,
				Open: q.Open, High: q.High, Low: q.Low, Last: q.Last,
				Volume: q.Volume, Amount: q.Amount, Bid: q.Bid, Ask: q.Ask,
			}}
		}
	}
	report.SnapshotCount = len(snaps)

	// 2. 拉取截至 asOf 的 1m 分钟线；若缺 1m 线则降级至近 60 根 1d 日线并显式标注。
	// VPIN 的分位要和前几天比，取 5 个交易日；其余指标只用最近 240 根。
	var bars, vpinBars []market.Bar
	rows1m, err := u.repo.Bars(ctx, sym, "1m", asOf.AddDate(0, 0, -12), asOf, 5*market.BarsPerDay)
	if err != nil {
		return nil, err
	}
	if len(rows1m) > 0 {
		report.BarFreq = "1m"
		bars = make([]market.Bar, 0, len(rows1m))
		for _, r := range rows1m {
			// Time 是这根线的开始时刻。历史查询只能用已经走完的线，否则会看到 asOf 之后一分钟内的成交。
			end := r.Time
			if isHistorical {
				end = end.Add(time.Minute)
			}
			if !end.After(asOf) {
				bars = append(bars, r.Bar)
			}
		}
		vpinBars = bars
		if len(bars) > market.BarsPerDay {
			bars = bars[len(bars)-market.BarsPerDay:]
		}
		if len(bars) > 0 {
			report.Found = true
			// 若处于实时查询且尚未拿到 snap 时间戳，取同日最新 1m K 线时刻；历史查询保持请求 asOf 不越界
			lastBarT := bars[len(bars)-1].Time
			if !isHistorical && len(snaps) == 0 && sameDate(lastBarT, day) && lastBarT.After(day) {
				report.AsOf = lastBarT
			}
		}
	}
	if len(bars) == 0 {
		rows1d, derr := u.repo.Bars(ctx, sym, "1d", asOf.AddDate(0, 0, -120), asOf, 60)
		if derr != nil {
			return nil, derr
		}
		if len(rows1d) > 0 {
			report.BarFreq = "1d"
			report.Degraded = true
			report.DegradeReasons = append(report.DegradeReasons, "missing_1m_bars_fallback_to_1d")
			bars = make([]market.Bar, 0, len(rows1d))
			for _, r := range rows1d {
				if !r.Time.After(asOf) {
					bars = append(bars, r.Bar)
				}
			}
			if len(bars) > 0 {
				report.Found = true
			}
		}
	}
	if vpinBars == nil {
		vpinBars = bars
	}
	report.BarCount = len(bars)
	report.Window = market.IntradayWindowTag(report.AsOf)

	// 3. OFI & WOBI（显式标记 L2 vs 1m 降级）
	ofiRes := market.ComputeOFIWOBI(snaps, bars)
	report.OFIWOBI = ofiRes
	if ofiRes.Degraded {
		report.Degraded = true
		if ofiRes.DegradeReason != "" {
			report.DegradeReasons = append(report.DegradeReasons, ofiRes.DegradeReason)
		}
	}

	// 4. Volume-Clock VPIN（支持基于 MA5Volume/50 的跨日可比 ADV 桶容校准；早盘成交不足 5 桶时自动回退自适应桶容）
	vpinCfg := market.VPINConfig{WindowBuckets: 20, MinBuckets: 5}
	var upLimit float64
	if eng := u.Engine(); eng != nil && sameDate(eng.Day(), day) {
		if info, ok := eng.StockInfoOf(sym); ok && report.BarFreq == "1m" && info.MA5Volume > 0 {
			advBucket := info.MA5Volume / 50.0
			var totalBarVol float64
			for _, b := range vpinBars {
				if b.Volume > 0 {
					totalBarVol += float64(b.Volume)
				}
			}
			if advBucket >= 1 && totalBarVol/advBucket >= float64(vpinCfg.MinBuckets) {
				vpinCfg.BucketVolume = advBucket
			}
		}
		if vals, _, ok := eng.Factors(sym); ok {
			if up, exists := vals["limit_up_price"]; exists && up > 0 {
				upLimit = up
			}
		}
	}
	if upLimit <= 0 && len(snaps) > 0 {
		lastSnap := snaps[len(snaps)-1]
		if lastSnap.PreClose > 0 {
			stFlag := false
			if base, berr := u.repo.StockBasic(ctx, sym); berr == nil {
				stFlag = base.ST
			}
			if ratio, rerr := ashare.RatioOn(sym, stFlag, day); rerr == nil && ratio > 0 {
				upLimit, _ = ashare.Limit(lastSnap.PreClose, ratio)
			}
		}
	}
	if vpinCfg.BucketVolume <= 0 && report.BarFreq == "1m" {
		// 没有 5 日均量时按样本自身的日均量折算，仍是每天 50 桶，不让桶容随取到的天数变。
		vpinCfg.BucketVolume = averageDayVolume(vpinBars) / 50
	}
	vpinRes := market.ComputeVPIN(vpinBars, vpinCfg)
	report.VPIN = vpinRes

	// 5. 撤单/成交代理比 + 假突破微结构指纹（传入绝对 VPIN 与百分位，双门禁防低毒误报）
	cancelProxy := market.EstimateCancelToTradeProxy(snaps)
	report.FakeBreakout = market.DetectFakeBreakout(market.FakeBreakoutInput{
		Bars:               bars,
		LookbackN:          20,
		Top5OBI:            ofiRes.Top5OBI,
		OFI:                ofiRes.OFI,
		CancelToTradeRatio: cancelProxy,
		VPIN:               vpinRes.VPIN,
		VPINPercentile:     vpinRes.PercentileRank,
		VPINSigned:         vpinRes.SignedImbalance,
		Degraded:           ofiRes.Degraded || cancelProxy == nil,
	})

	// 5b. 盘中主力资金-价格背离 + 1m 脉冲大单流拆解 + 涨停封单衰减预警
	report.CapitalDivergence = market.ComputeIntradayCapitalDivergence(market.IntradayCapitalDivergenceInput{
		Bars:      bars,
		Snapshots: snaps,
		UpLimit:   upLimit,
		LookbackN: 20,
	})

	// 6. EWMA-CUSUM + BOCPD 变点检测
	returns := market.LogReturnsFromBars(bars)
	report.EWMACUSUM = market.ComputeEWMACUSUM(returns, market.EWMACUSUMConfig{})
	report.BOCPD = market.ComputeBOCPD(returns, market.BOCPDConfig{HazardLambda: 30, AutoPrior: true})

	return report, nil
}

/* ==========================================================================
   3. GET /api/market/sector-roles — 板块四角色层级与传递熵传染看板
   ========================================================================== */

// SectorRolesReport 是板块四角色分类（空间龙/换手人气龙/趋势中军/跟风杂毛）与传递熵传染回包。
type SectorRolesReport struct {
	TradeDate string                            `json:"trade_date"`
	AsOf      time.Time                         `json:"as_of"`
	Found     bool                              `json:"found"`
	Stale     bool                              `json:"stale"`
	Count     int                               `json:"count"`
	Sectors   []market.SectorRoleClassification `json:"sectors"`
}

// SectorRoles 对指定板块（或当日热度前 top 个板块）执行四角色分类，并计算空间龙向板块成员的 Transfer Entropy 传染度。
func (u *Usecase) SectorRoles(ctx context.Context, day time.Time, sectorCode string, top int, now time.Time) (*SectorRolesReport, error) {
	return u.sectorRoles(ctx, day, sectorCode, top, now, true)
}

// ScreenerRoles 选股仅用截面角色、分数和风险提示，不需要逐分钟的传递熵与重复分组。
func (u *Usecase) ScreenerRoles(ctx context.Context, day time.Time, sectorCode string, top int, now time.Time) (*SectorRolesReport, error) {
	return u.sectorRoles(ctx, day, sectorCode, top, now, false)
}

func (u *Usecase) sectorRoles(ctx context.Context, day time.Time, sectorCode string, top int, now time.Time, includeEntropy bool) (*SectorRolesReport, error) {
	if now.IsZero() {
		now = time.Now()
	}
	if top <= 0 {
		top = defaultSectorTop
	}
	if top > maxSectorTop {
		top = maxSectorTop
	}
	sectorCode = strings.TrimSpace(sectorCode)

	explicitDay := !day.IsZero()
	if !explicitDay {
		day = market.DateOf(now)
	} else {
		day = market.DateOf(day)
	}

	report := &SectorRolesReport{
		TradeDate: day.Format("2006-01-02"),
		AsOf:      now,
		Sectors:   []market.SectorRoleClassification{},
	}

	// 1. 获取板块成分表（优先实时缓存，否则读库；未显式指定日期且当日空则回退最近已收盘交易日）
	members, names, err := u.sectorMembersOn(ctx, day)
	if err != nil {
		return nil, err
	}
	if len(members) == 0 && !explicitDay && u.cal != nil {
		if last, lerr := u.cal.LastClosedDay(now); lerr == nil && !sameDate(last, day) {
			day = last
			report.TradeDate = day.Format("2006-01-02")
			report.Stale = true
			members, names, err = u.sectorMembersOn(ctx, day)
			if err != nil {
				return nil, err
			}
		}
	}
	if len(members) == 0 {
		return report, nil
	}

	// 2. 确定目标板块顺序
	var targetCodes []string
	if sectorCode != "" {
		for code := range members {
			if strings.EqualFold(code, sectorCode) {
				targetCodes = append(targetCodes, code)
				break
			}
		}
		if len(targetCodes) == 0 {
			return report, nil
		}
	} else {
		heatRows, heatAt, herr := u.SectorHeat(ctx, day, time.Time{}, top)
		if herr == nil && len(heatRows) > 0 {
			if !heatAt.IsZero() {
				report.AsOf = heatAt
			}
			for _, h := range heatRows {
				if len(members[h.SectorCode]) > 0 {
					targetCodes = append(targetCodes, h.SectorCode)
				}
			}
		}
		// 若无热度排名，按有效成分数降序 + 代码升序稳定选取前 top 个板块
		if len(targetCodes) == 0 {
			allCodes := make([]string, 0, len(members))
			for code, syms := range members {
				if len(syms) > 0 {
					allCodes = append(allCodes, code)
				}
			}
			sort.Slice(allCodes, func(i, j int) bool {
				li, lj := len(members[allCodes[i]]), len(members[allCodes[j]])
				if li != lj {
					return li > lj
				}
				return allCodes[i] < allCodes[j]
			})
			if len(allCodes) > top {
				allCodes = allCodes[:top]
			}
			targetCodes = allCodes
		}
	}

	// 3. 批量收集所选板块全部成分股代码
	symSet := map[string]struct{}{}
	for _, code := range targetCodes {
		for _, sym := range members[code] {
			symSet[sym] = struct{}{}
		}
	}
	allSyms := make([]string, 0, len(symSet))
	for sym := range symSet {
		allSyms = append(allSyms, sym)
	}
	sort.Strings(allSyms)
	if len(allSyms) == 0 {
		return report, nil
	}

	// 4. 聚合当日截面状态：实时引擎优先，缺项由库中日线与涨停表补齐
	var liveDays map[string]market.MemberDay
	if eng, ok := u.live(day, time.Time{}); ok {
		liveDays = eng.MemberDays()
	}
	dailyBars, _ := u.repo.DailyBarsOn(ctx, day)
	boardsList, _ := u.repo.Boards(ctx, day, market.DirUp, "")
	boardMap := make(map[string]market.LimitBoard, len(boardsList))
	for _, b := range boardsList {
		boardMap[b.Symbol] = b
	}
	basicsList, _, _ := u.repo.SecurityBasics(ctx, allSyms)
	basicsMap := make(map[string]SecurityBasicRow, len(basicsList))
	for _, b := range basicsList {
		basicsMap[b.Code] = b
	}
	floatShares := map[string]int64{}
	if stocks, serr := u.repo.LoadStocks(ctx); serr == nil {
		for _, st := range stocks {
			if st.FloatShare > 0 {
				floatShares[st.Symbol] = st.FloatShare
			}
		}
	}

	// 5. 按频率分别加载带时间戳的对数收益序列（绝不在同一板块内混用 1m 与 1d）
	var ret1m, ret1d map[string][]market.TimedReturn
	if includeEntropy {
		ret1m, ret1d = u.loadMemberTimedReturnSeries(ctx, allSyms, day)
	}

	// 6. 逐板块执行四角色分类与 Transfer Entropy 领滞传染评分（同板块统一频率 + 精确时间戳内连接）
	sectors := make([]market.SectorRoleClassification, 0, len(targetCodes))
	for _, code := range targetCodes {
		syms := members[code]
		// 仅当本板块存在至少两只成分股（含候选领涨核心）在当日 1m 上拥有 >=12 个完全重合时间戳时统一用 1m，
		// 否则本板块全部成分股统一用 1d，确保绝不发生 Leader(1m) 与 Follower(1d) 跨频错配。
		inputs := make([]market.SectorRoleInput, 0, len(syms))
		for _, sym := range syms {
			basic := basicsMap[sym]
			in := market.SectorRoleInput{
				Symbol:    sym,
				Name:      basic.Name,
				Suspended: basic.Suspended,
			}
			var lastClose float64
			var vol int64
			if md, ok := liveDays[sym]; ok {
				pct := md.PctChg
				in.PctChg = &pct
				if md.Amount > 0 {
					amt := md.Amount
					in.Amount = &amt
				}
				in.Suspended = md.Suspended
				in.UpStatus = md.UpStatus
				in.Consecutive = md.Consecutive
				in.FirstSealAt = md.FirstSealAt
				in.SealAmount = md.SealAmount
			}
			if db, ok := dailyBars[sym]; ok {
				lastClose = db.Close
				vol = db.Volume
				if in.PctChg == nil && db.PreClose > 0 && db.Close > 0 {
					pct := (db.Close - db.PreClose) / db.PreClose * 100.0
					in.PctChg = &pct
				}
				if in.Amount == nil && db.Amount > 0 {
					amt := db.Amount
					in.Amount = &amt
				}
				if db.Volume == 0 && in.Amount == nil {
					in.Suspended = true
				}
			}
			if b, ok := boardMap[sym]; ok {
				if in.UpStatus == "" {
					in.UpStatus = b.Status
				}
				if in.Consecutive == 0 {
					in.Consecutive = b.Consecutive
				}
				if in.FirstSealAt.IsZero() {
					in.FirstSealAt = b.FirstSealAt
				}
				if in.SealAmount == 0 {
					in.SealAmount = b.SealAmount
				}
				if db, okBar := dailyBars[sym]; okBar && b.LimitPrice > 0 && b.Status == market.StatusSealed {
					if db.Open >= b.LimitPrice-1e-4 && db.Low >= b.LimitPrice-1e-4 && b.OpenCount == 0 {
						in.OneWord = true
					}
				}
			}
			if basic.CircMv > 0 {
				mv := basic.CircMv
				in.FloatMV = &mv
			} else if fs := floatShares[sym]; fs > 0 && lastClose > 0 {
				mv := float64(fs) * lastClose
				in.FloatMV = &mv
			}
			if fs := floatShares[sym]; fs > 0 && vol > 0 {
				tr := float64(vol) / float64(fs) * 100.0
				in.TurnoverRate = &tr
			} else if in.FloatMV != nil && *in.FloatMV > 0 && in.Amount != nil && *in.Amount > 0 {
				tr := (*in.Amount) / (*in.FloatMV) * 100.0
				in.TurnoverRate = &tr
			}

			// 仅在有有效行情或板位时纳入成分分类
			if in.PctChg == nil && in.Amount == nil && in.UpStatus == "" {
				continue
			}
			inputs = append(inputs, in)
		}
		if len(inputs) == 0 {
			continue
		}
		// 先识别本板块 SpaceLeader，再基于「SpaceLeader 是否与至少 1 只同板块成员共享 >=12 个 1m 时间戳」
		// 统一为全板块选定单一频率（1m 或 1d），杜绝跨频混算与龙头缺频。
		name := names[code]
		if name == "" {
			name = u.SectorName(code)
		}
		if !includeEntropy {
			section := market.ClassifySectorRoles(code, name, inputs)
			section.Followers, section.SpaceLeaders, section.CapacityCores, section.TurnoverLeaders = nil, nil, nil, nil
			sectors = append(sectors, section)
			continue
		}
		preview := market.ClassifySectorRoles(code, "", inputs)
		use1m := leaderCanUse1m(preview.SpaceLeaderSymbol, inputs, ret1m)
		for idx := range inputs {
			if use1m {
				inputs[idx].TimedReturns = ret1m[inputs[idx].Symbol]
			} else {
				inputs[idx].TimedReturns = ret1d[inputs[idx].Symbol]
			}
		}
		sectors = append(sectors, market.ClassifySectorRoles(code, name, inputs))
	}

	report.Found = len(sectors) > 0
	report.Count = len(sectors)
	report.Sectors = sectors
	return report, nil
}

func (u *Usecase) sectorMembersOn(ctx context.Context, day time.Time) (map[string][]string, map[string]string, error) {
	if _, ok := u.live(day, time.Time{}); ok {
		u.mu.RLock()
		if len(u.members) > 0 {
			m, n := u.members, u.names
			u.mu.RUnlock()
			return m, n, nil
		}
		u.mu.RUnlock()
	}
	return u.repo.SectorMembers(ctx, day)
}

func (u *Usecase) loadMemberTimedReturnSeries(ctx context.Context, syms []string, day time.Time) (map[string][]market.TimedReturn, map[string][]market.TimedReturn) {
	out1m := make(map[string][]market.TimedReturn, len(syms))
	out1d := make(map[string][]market.TimedReturn, len(syms))
	if len(syms) == 0 {
		return out1m, out1d
	}
	end := day.Add(24*time.Hour - time.Nanosecond)
	if m1, err := u.repo.BarsMulti(ctx, syms, "1m", day, end); err == nil {
		for sym, rows := range m1 {
			if tr := timedReturnsFromRows(rows, true); len(tr) >= 12 {
				out1m[sym] = tr
			}
		}
	}
	if d1, err := u.repo.BarsMulti(ctx, syms, "1d", day.AddDate(0, 0, -60), end); err == nil {
		for sym, rows := range d1 {
			if tr := timedReturnsFromRows(rows, false); len(tr) >= 12 {
				out1d[sym] = tr
			}
		}
	}
	return out1m, out1d
}

// leaderCanUse1m 仅当 SpaceLeader 本身与至少一只同板块成员在当日 1m 上共享 >=12 个完全重合的时间戳时
// 才为全板块统一启用 1m；否则全板块统一回退至 1d，绝不发生跨频混算。
func leaderCanUse1m(leaderSym string, inputs []market.SectorRoleInput, ret1m map[string][]market.TimedReturn) bool {
	if leaderSym == "" {
		return false
	}
	lead := ret1m[leaderSym]
	if len(lead) < 12 {
		return false
	}
	for _, in := range inputs {
		if in.Symbol == leaderSym {
			continue
		}
		if peer := ret1m[in.Symbol]; len(peer) >= 12 {
			xs, _ := market.AlignTimedReturns(lead, peer)
			if len(xs) >= 12 {
				return true
			}
		}
	}
	return false
}

func timedReturnsFromRows(rows []BarRow, intraday bool) []market.TimedReturn {
	if len(rows) < 2 {
		return nil
	}
	var latestAdj float64
	if !intraday {
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i].Adj > 0 {
				latestAdj = rows[i].Adj
				break
			}
		}
	}
	bars := make([]market.Bar, len(rows))
	for i, r := range rows {
		b := r.Bar
		if !intraday {
			if !b.Time.IsZero() {
				b.Time = market.DateOf(b.Time)
			}
			// 1d 日线采用前复权（r.Adj / latestAdj）消除除权除息跳空，防止伪冲击污染 Transfer Entropy
			if latestAdj > 0 && r.Adj > 0 {
				b = market.AdjustBar(b, r.Adj, latestAdj, market.AdjustForward)
			}
		}
		bars[i] = b
	}
	return market.TimedLogReturnsFromBars(bars)
}

// averageDayVolume 是样本里完整交易日的日均成交量；没有完整日时返回 0，由算法自行定桶容。
func averageDayVolume(bars []market.Bar) float64 {
	var sum float64
	days := 0
	for lo := 0; lo < len(bars); {
		hi := lo
		var v float64
		for hi < len(bars) && sameDate(bars[hi].Time, bars[lo].Time) {
			v += float64(bars[hi].Volume)
			hi++
		}
		if hi-lo >= market.BarsPerDay*9/10 {
			sum += v
			days++
		}
		lo = hi
	}
	if days == 0 {
		return 0
	}
	return sum / float64(days)
}
