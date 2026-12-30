package biz

import (
	"context"
	"sort"
	"time"

	"server/pkg/market"
)

// AuctionRow 是一只股票的集合竞价截面（stock_factor kind=auction，09:25 落库）。
// 「没取到≠0」（P3-10c）：源端缺键的推导值用 *float64 保留缺失（新股无昨收、
// 无 5 日均量、无股本、无未匹配快照），禁止折叠成 0 冒充读数；Amount 键恒在，0=无成交真值。
type AuctionRow struct {
	Symbol    string
	Pct       *float64
	Amount    float64
	VolRatio  *float64
	Turnover  *float64
	LimitUp   bool
	Unmatched *float64
}

// AuctionCross 是某日集合竞价汇总。Found 为假表示该日还没有竞价因子。
type AuctionCross struct {
	Day          time.Time
	Found        bool
	AsOf         time.Time
	TotalAmount  float64
	LimitUpCount int
	LimitUps     []AuctionRow
	TopRush      []AuctionRow
}

// auctionFloatPtr 取键：values 为 nil 或键缺（源端没写）返回 nil，缺失向 wire 贯通。
func auctionFloatPtr(values map[string]float64, key string) *float64 {
	if values == nil {
		return nil
	}
	v, ok := values[key]
	if !ok {
		return nil
	}
	return &v
}

// AuctionCross 汇总某日集合竞价截面：竞价总额、竞价涨停、抢筹前 N（默认 10，上限 50）。
// 数据来自 09:25 落库的 stock_factor(kind=auction)；没有行时 Found=false，前端写「当日无竞价截面」，不编数。
func (u *Usecase) AuctionCross(ctx context.Context, day time.Time, top int) (*AuctionCross, error) {
	if top <= 0 {
		top = 10
	}
	if top > 50 {
		top = 50
	}
	// 竞价行 as_of=09:25；用当日 09:26 作为上限，避免拿到盘中重写的同 kind 行
	asOf := time.Date(day.Year(), day.Month(), day.Day(), 9, 26, 0, 0, day.Location())
	rows, err := u.repo.FactorsAt(ctx, day, KindAuction, asOf, nil)
	if err != nil {
		return nil, err
	}
	summary := &AuctionCross{Day: day}
	if len(rows) == 0 {
		return summary, nil
	}
	summary.Found = true
	all := make([]AuctionRow, 0, len(rows))
	for _, r := range rows {
		row := AuctionRow{
			Symbol: r.Symbol,
			Pct:    auctionFloatPtr(r.Values, "auction_pct"),
			// auction_amount/limit_up 键恒在（采集无条件落键），map 直读零值即「无成交/未涨停」真值
			Amount:    r.Values["auction_amount"],
			VolRatio:  auctionFloatPtr(r.Values, "auction_vol_ratio"),
			Turnover:  auctionFloatPtr(r.Values, "auction_turnover"),
			LimitUp:   r.Values["auction_limit_up"] > 0.5,
			Unmatched: auctionFloatPtr(r.Values, "auction_unmatched"),
		}
		if row.Amount > 0 {
			summary.TotalAmount += row.Amount
		}
		if row.LimitUp {
			summary.LimitUpCount++
			summary.LimitUps = append(summary.LimitUps, row)
		}
		if r.AsOf.After(summary.AsOf) {
			summary.AsOf = r.AsOf
		}
		all = append(all, row)
	}
	byAmount := func(list []AuctionRow) {
		sort.Slice(list, func(i, j int) bool { return list[i].Amount > list[j].Amount })
	}
	byAmount(summary.LimitUps)
	byAmount(all)
	if len(all) > top {
		all = all[:top]
	}
	summary.TopRush = all
	return summary, nil
}

// EmotionPoint 盘中情绪路径的一个时点。
type EmotionPoint struct {
	Time         string // HH:MM（as_of）
	Auction      bool   // true 表示 09:25 竞价点（此时只填竞价字段）
	Up           int
	Down         int
	Broken       int
	BrokenRate   float64
	MaxHeight    int
	ProfitEffect float64
	Advance      int
	Decline      int
	Amount       float64
	Phase        string
	ScoreCoef    float64
	Stale        bool
}

// EmotionPath 一日盘中情绪路径：09:25 竞价头 + 当日全部情绪截面。
// 竞价强度 = 昨涨停池在今日竞价截面的平均涨幅；没取到为 nil（「没取到 ≠ 0」）。
type EmotionPath struct {
	Day                 time.Time
	AuctionFound        bool
	AuctionTotalAmount  float64
	AuctionLimitUpCount int
	PrevTierAuctionPct  *float64
	PrevTierSample      int
	Points              []EmotionPoint
	Partial             bool
	Missing             []string
}

// EmotionPath 汇总某日情绪路径。截面来自 checkpoint/close/auction job 的落库，
// 没存的时点不会在 points 出现（诚实呈现实际截面，不补零值点）。
func (u *Usecase) EmotionPath(ctx context.Context, day time.Time) (*EmotionPath, error) {
	p := &EmotionPath{Day: day}
	auc, err := u.AuctionCross(ctx, day, 0)
	if err != nil {
		return nil, err
	}
	if auc.Found {
		p.AuctionFound = true
		p.AuctionTotalAmount = auc.TotalAmount
		p.AuctionLimitUpCount = auc.LimitUpCount
	} else {
		p.Missing = append(p.Missing, "auction")
	}
	// 昨日涨停竞价强度
	prev, err := u.cal.PrevOpen(day)
	if err == nil {
		sealed, err2 := u.repo.SealedOn(ctx, prev)
		if err2 != nil {
			return nil, err2
		}
		if len(sealed) > 0 && auc.Found {
			asOf := time.Date(day.Year(), day.Month(), day.Day(), 9, 26, 0, 0, day.Location())
			rows, err3 := u.repo.FactorsAt(ctx, day, KindAuction, asOf, sealedSymbols(sealed))
			if err3 != nil {
				return nil, err3
			}
			sum, n := 0.0, 0
			for _, r := range rows {
				// 「没取到≠0」：缺 auction_pct 键（如新股无前收）只能记 partial，
				// 不得以 0 入均值把昨涨停竞价强度拉低——伪 0 会稀释真实读数
				if v, ok := r.Values["auction_pct"]; ok {
					sum += v
					n++
				}
			}
			if n > 0 {
				avg := r2x(sum / float64(n))
				p.PrevTierAuctionPct = &avg
				p.PrevTierSample = n
				if n < len(sealed) {
					p.Missing = append(p.Missing, "auction_prev_tier_partial")
				}
			}
		}
	}
	trail, err := u.repo.SentimentTrail(ctx, day)
	if err != nil {
		return nil, err
	}
	if len(trail) == 0 {
		p.Missing = append(p.Missing, "market_sentiment")
	}
	if auc.Found {
		p.Points = append(p.Points, EmotionPoint{Time: "09:25", Auction: true})
	}
	for _, s := range trail {
		p.Points = append(p.Points, EmotionPoint{
			Time: s.AsOf.Format("15:04"),
			Up:   s.UpCount, Down: s.DownCount, Broken: s.BrokenCount,
			BrokenRate: r2x(s.BrokenRate), MaxHeight: s.MaxHeight, ProfitEffect: r2x(s.ProfitEffect),
			Advance: s.Advance, Decline: s.Decline, Amount: s.Amount,
			Phase: string(s.Phase), ScoreCoef: r2x(s.ScoreCoef), Stale: s.Stale,
		})
	}
	if len(p.Missing) > 0 {
		p.Partial = true
	}
	return p, nil
}

func sealedSymbols(sealed map[string]int) []string {
	out := make([]string, 0, len(sealed))
	for s := range sealed {
		out = append(out, s)
	}
	return out
}

func r2x(v float64) float64 {
	return float64(int(v*100+0.5)) / 100
}

// IntradayAlertRow 盘中异动流水的一行（intraday_alerts 表）。
type IntradayAlertRow struct {
	Symbol string
	Name   string
	Kind   string
	Time   time.Time
	Pct    *float64
	Price  *float64
}

// IntradayAlerts 读某日盘中异动流水。minPct>0 时按触发幅度过滤；symbols 非空按代码过滤；
// watchOnly 把当前盯盘候选池（watch 租约，含 web 自选与 trade 进程租约；strategy 从未登记——FR-02-10 欠账）并入过滤集。
func (u *Usecase) IntradayAlerts(ctx context.Context, day time.Time, minPct float64, symbols []string, watchOnly bool, now time.Time) ([]IntradayAlertRow, error) {
	if watchOnly {
		seen := make(map[string]bool, len(symbols))
		out := make([]string, 0, len(symbols))
		for _, s := range symbols {
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		for _, s := range u.watch.Symbols(now) {
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		// 仓储将空代码列表解释为全市场。只看候选时空池应直接返回空结果。
		if len(out) == 0 {
			return []IntradayAlertRow{}, nil
		}
		symbols = out
	}
	return u.repo.IntradayAlertsOn(ctx, day, minPct, symbols)
}

// LadderStep 是一档晋级统计：前一日 N 连板、次日封住 N+1 的比例。
type LadderStep struct {
	From      int
	Sample    int
	Succeeded int
	Rate      float64
}

// LadderDay 是一个「次日」的梯队表现。
type LadderDay struct {
	Day   time.Time
	Steps []LadderStep
}

// Ladder 统计最近 days 个交易日（默认 5，上限 20）的连板晋级率：1进2、2进3、3进4、4+进5+。
// 每个交易日 t：取 t-1 收盘连板表（SealedOn），其中连板数=h 的股票，若 t 日仍封板且连板数精确等于 h+1（4+ 档对应 >=5），记晋级。
// 盘中实时模式：若 t 为引擎当前交易日且引擎已有实时封板数据，直接以 eng.Boards() 对比 t-1 SealedOn。
// 样本为 0 的档 Rate=0，由前端写「无样本」。
//
// 回溯有界（D-01）：days 只约束「统计出的天数」，不能约束回溯深度。
// 连板池整段为空时循环会一路退到日历覆盖范围之外（2024 年无放假表）并让接口 500，
// 因此这里额外限制最多尝试 maxLadderLookback 个交易日、连续 maxLadderIdle 个缺数据日就停，
// 返回已收集结果；日历越界视为「无法继续回溯」而终止，不作为接口错误。
// 缺数据日 = 基准日连板池为空，或基准日有、次日连板池为空（后者若按失败计入会把缺数据误报成 0%）。
func (u *Usecase) Ladder(ctx context.Context, to time.Time, days int) ([]LadderDay, []LadderStep, error) {
	const (
		maxLadderLookback = 40 // 最多尝试回溯的交易日数（5 天窗口 + 长假期冗余）
		maxLadderIdle     = 5  // 连续缺数据日上限（视为连板池未采集）
	)
	if days <= 0 {
		days = 5
	}
	if days > 20 {
		days = 20
	}
	buckets := []int{1, 2, 3, 4}
	out := make([]LadderDay, 0, days)
	total := map[int]*LadderStep{1: {From: 1}, 2: {From: 2}, 3: {From: 3}, 4: {From: 4}}
	cur := to
	attempts, idle := 0, 0
	for len(out) < days && attempts < maxLadderLookback {
		prev, err := u.cal.PrevOpen(cur)
		if err != nil {
			// 日历没有该年份的放假表（回溯越界）或已无更早交易日：停止回溯，不报错。
			break
		}
		prevSealed, err := u.repo.SealedOn(ctx, prev)
		if err != nil {
			return nil, nil, err
		}
		var curSealed map[string]int
		if eng, ok := u.live(cur, time.Time{}); ok {
			liveBoards := eng.Boards()
			if len(liveBoards) > 0 {
				liveMap := make(map[string]int, len(liveBoards))
				for _, b := range liveBoards {
					if b.Direction == market.DirUp && b.Status == market.StatusSealed && b.Consecutive > 0 {
						liveMap[b.Symbol] = b.Consecutive
					}
				}
				if len(liveMap) > 0 {
					curSealed = liveMap
				}
			}
		}
		if len(curSealed) == 0 {
			curSealed, err = u.repo.SealedOn(ctx, cur)
			if err != nil {
				return nil, nil, err
			}
		}
		attempts++
		if len(prevSealed) == 0 {
			// 基准日没有连板数据（没采集/没收盘）：这一天不纳入统计，继续往前。
			cur = prev
			idle++
			if idle >= maxLadderIdle {
				break
			}
			continue
		}
		if len(curSealed) == 0 {
			// 基准日有连板、次日连板池却为空：A 股正常交易日不可能一只封板都没有，
			// 按采集缺失处理，整日剔除。若计入「全部未晋级」，会把数据缺失误报成 0% 晋级率。
			cur = prev
			idle++
			if idle >= maxLadderIdle {
				break
			}
			continue
		}
		idle = 0
		steps := map[int]*LadderStep{1: {From: 1}, 2: {From: 2}, 3: {From: 3}, 4: {From: 4}}
		for sym, h := range prevSealed {
			if h <= 0 {
				continue
			}
			bucket := h
			if bucket > 4 {
				bucket = 4
			}
			step := steps[bucket]
			step.Sample++
			total[bucket].Sample++
			next := curSealed[sym]
			// 严格校验精确晋级 next == h+1（4+ 档自然满足 next >= 5 且杜绝 5 板停留在 5 或掉到 4 被误算为晋级）
			if next == h+1 && (h < 4 || next >= 5) {
				step.Succeeded++
				total[bucket].Succeeded++
			}
		}
		day := LadderDay{Day: cur}
		for _, k := range buckets {
			s := steps[k]
			if s.Sample > 0 {
				s.Rate = float64(s.Succeeded) / float64(s.Sample)
			}
			day.Steps = append(day.Steps, *s)
		}
		out = append(out, day)
		cur = prev
	}
	totals := make([]LadderStep, 0, len(buckets))
	for _, k := range buckets {
		s := total[k]
		if s.Sample > 0 {
			s.Rate = float64(s.Succeeded) / float64(s.Sample)
		}
		totals = append(totals, *s)
	}
	return out, totals, nil
}
