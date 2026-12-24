package impact

import (
	"math"
	"sort"
	"time"
)

// Bar 是个股日线。价格不复权；PreClose 用交易所前收（除权日已调整），据此算出的收益就是真实收益。
// 停牌日可以缺行，也可以 Volume 为 0，两种都按停牌处理。LimitUp、LimitDown 为 0 表示不知道。
type Bar struct {
	Date               time.Time
	Open, High, Low    float64
	Close, PreClose    float64
	Volume             int64
	LimitUp, LimitDown float64
}

// MarketDay 是基准指数的一天。日期序列即交易日历。Sector 为所属行业指数收益，没有时为 nil。
type MarketDay struct {
	Date   time.Time
	Return float64
	// Open 是当日开盘相对前收的收益；nil 时可成交口径退回用全天收益近似。
	Open   *float64
	Sector *float64
}

// 不能算出收益时的原因。
const (
	StatusOK          = "ok"
	StatusNoBars      = "no_bars"      // 没有行情
	StatusNotMature   = "not_mature"   // 窗口还没走完
	StatusSuspended   = "suspended"    // 窗口末仍停牌，价格没机会反应
	StatusLimitUp     = "limit_up"     // 开盘即涨停，买不进
	StatusLimitDown   = "limit_down"   // 跌停封死，卖不出
	StatusConfounded  = "confounded"   // 与另一事件重叠，由调用方标注
	BenchmarkMarket   = "market_model" // 市场模型（可带行业）
	BenchmarkFallback = "market_adjusted"
)

// StudyConfig 是事件研究的参数，零值用 DefaultStudyConfig。
type StudyConfig struct {
	EstFrom, EstTo int   // 估计窗相对事件日的交易日偏移，含端点
	MinEstDays     int   // 少于这么多有效日就退回「减大盘」
	Horizons       []int // 1 表示事件当日收盘，5 表示含当日共 5 个交易日
	PreDays        int   // 泄露窗长度
	MaxEntryDelay  int   // 一字板时最多顺延几天
	MaxExitDelay   int
	RoundTripCost  float64 // 双边总成本（佣金、印花税、滑点）
	// UseAlpha 为真时把估计窗的截距也减掉。默认不减：20 日窗口会把截距误差放大 20 倍，
	// 而且事件前刚涨过的股票截距偏高，会系统性压低事件后的收益。
	UseAlpha bool
}

func DefaultStudyConfig() StudyConfig {
	return StudyConfig{
		EstFrom: -250, EstTo: -21, MinEstDays: 120,
		Horizons: []int{1, 3, 5, 10, 20}, PreDays: 20,
		MaxEntryDelay: 3, MaxExitDelay: 10, RoundTripCost: 0.0020,
	}
}

// EventInput 是一次事件研究的输入。
type EventInput struct {
	AvailableAt time.Time // 市场最早能知道的时刻，不是源头写的发布日期
	// Side：+1 按「买入」看可成交收益；-1 按「持有者卖出避险」看，算的是卖出之后还会跌多少。
	Side int8
	// SectorNeutral 只给个股事件用。板块事件若再减去行业收益，会把影响自己减掉。
	SectorNeutral bool
}

// WindowReturn 是一个窗口的结果。Event 与 Tradable 任一算不出时为 nil，原因在 Status 里。
type WindowReturn struct {
	Horizon        int      `json:"horizon"`
	Event          *float64 `json:"car_event"`    // 从公开前收盘算起，含跳空，用来解释
	Tradable       *float64 `json:"car_tradable"` // 从第一个真能成交的价格算起，已扣成本，用来决策
	EventStatus    string   `json:"event_status"`
	TradableStatus string   `json:"tradable_status"`
}

// StudyResult 是单个事件、单只股票的事件研究结果。
type StudyResult struct {
	Day0       time.Time      `json:"day0"` // 价格第一次能反应的交易日
	Benchmark  string         `json:"benchmark"`
	Degraded   bool           `json:"degraded"` // 估计窗不够，用了 beta=1
	Beta       float64        `json:"beta"`
	SectorBeta float64        `json:"sector_beta,omitempty"`
	Sigma      float64        `json:"sigma"` // 日特质波动
	EstDays    int            `json:"est_days"`
	Pre        *float64       `json:"pre_car"` // 事件前泄露窗的超额收益
	Daily      []float64      `json:"daily"`   // 事件日起逐日超额收益；停牌日填 0 且 DailyOK 为假
	DailyOK    []bool         `json:"daily_ok"`
	Windows    []WindowReturn `json:"windows"`
	EntryDate  time.Time      `json:"entry_date,omitzero"`
	Status     string         `json:"status"`
}

// Window 返回某个窗口的结果。
func (r StudyResult) Window(h int) (WindowReturn, bool) {
	for _, w := range r.Windows {
		if w.Horizon == h {
			return w, true
		}
	}
	return WindowReturn{}, false
}

func dayKey(t time.Time) int { y, m, d := t.Date(); return y*10000 + int(m)*100 + d }

// Study 计算一次事件的超额收益。bars、market 须按日期升序；市场日期即交易日历，时区取 AvailableAt 的时区。
//
// 停牌：停牌期间价格没机会反应，那几天的大盘涨跌累计到复牌日一并扣除；窗口末仍停牌则该窗口为空，不记 0。
// T+1：当天买入最早次日卖出。涨停开盘买不进则顺延，跌停封死卖不出则顺延；顺延超限该样本不计可成交收益。
func Study(ev EventInput, bars []Bar, market []MarketDay, cfg StudyConfig) StudyResult {
	if len(cfg.Horizons) == 0 {
		cfg = DefaultStudyConfig()
	}
	if len(bars) == 0 || len(market) == 0 {
		return StudyResult{Status: StatusNoBars}
	}
	day0 := firstReactDay(ev.AvailableAt, market)
	if day0 < 0 {
		return StudyResult{Status: StatusNotMature}
	}
	byDay := make(map[int]*Bar, len(bars))
	for i := range bars {
		b := &bars[i]
		if b.Volume > 0 && b.Close > 0 && b.PreClose > 0 {
			byDay[dayKey(b.Date)] = b
		}
	}
	bar := func(i int) *Bar {
		if i < 0 || i >= len(market) {
			return nil
		}
		return byDay[dayKey(market[i].Date)]
	}
	res := StudyResult{Day0: market[day0].Date, Status: StatusOK}
	fit := fitMarketModel(bar, market, day0, cfg, ev.SectorNeutral)
	res.Benchmark, res.Degraded, res.Beta, res.SectorBeta, res.Sigma, res.EstDays =
		fit.name, fit.degraded, fit.beta, fit.sectorBeta, fit.sigma, fit.days

	maxH := 0
	for _, h := range cfg.Horizons {
		maxH = max(maxH, h)
	}
	last := min(day0+maxH, len(market)) - 1
	pendingExp, pendingN := 0.0, 0
	for i := day0 - 1; i >= 0 && bar(i) == nil; i-- {
		// 事件前就在停牌：大盘从停牌起算到复牌日。
		pendingExp += fit.expected(market[i])
	}
	cum := 0.0
	cumAt := make([]float64, 0, maxH)
	okAt := make([]bool, 0, maxH)
	for i := day0; i <= last; i++ {
		b := bar(i)
		exp := fit.expected(market[i])
		if b == nil {
			pendingExp += exp
			pendingN++
			res.Daily, res.DailyOK = append(res.Daily, 0), append(res.DailyOK, false)
			cumAt, okAt = append(cumAt, cum), append(okAt, false)
			continue
		}
		ar := b.Close/b.PreClose - 1 - exp - pendingExp
		clean := pendingN == 0
		pendingExp, pendingN = 0, 0
		cum += ar
		res.Daily, res.DailyOK = append(res.Daily, ar), append(res.DailyOK, clean)
		cumAt, okAt = append(cumAt, cum), append(okAt, true)
	}
	res.Pre = preCAR(bar, market, day0, cfg.PreDays, fit)

	entry, entryPx, entryStatus := findEntry(ev, bar, market, day0, cfg.MaxEntryDelay)
	if entryStatus == StatusOK {
		res.EntryDate = market[entry].Date
	}
	for _, h := range cfg.Horizons {
		w := WindowReturn{Horizon: h, EventStatus: StatusOK, TradableStatus: StatusOK}
		switch {
		case day0+h-1 >= len(market):
			w.EventStatus = StatusNotMature
		case !okAt[h-1]:
			w.EventStatus = StatusSuspended
		default:
			w.Event = ptr(cumAt[h-1])
		}
		if entryStatus != StatusOK {
			w.TradableStatus = entryStatus
		} else {
			w.Tradable, w.TradableStatus = tradable(ev, bar, market, fit, day0, entry, entryPx, h, cfg)
		}
		res.Windows = append(res.Windows, w)
	}
	return res
}

const (
	openMinute  = 9*60 + 30
	closeMinute = 15 * 60
)

// firstReactDay 返回价格第一次能反应的交易日下标：15:00 前算当天，之后算下一交易日。还没到返回 -1。
func firstReactDay(at time.Time, market []MarketDay) int {
	key := dayKey(at)
	afterClose := at.Hour()*60+at.Minute() >= closeMinute
	i := sort.Search(len(market), func(i int) bool { return dayKey(market[i].Date) >= key })
	if i < len(market) && dayKey(market[i].Date) == key && afterClose {
		i++
	}
	if i >= len(market) {
		return -1
	}
	return i
}

type marketModel struct {
	name                    string
	degraded                bool
	alpha, beta, sectorBeta float64
	sigma                   float64
	days                    int
}

func (m marketModel) expected(d MarketDay) float64 {
	e := m.alpha + m.beta*d.Return
	if m.sectorBeta != 0 && d.Sector != nil {
		e += m.sectorBeta * (*d.Sector - d.Return)
	}
	return e
}

func fitMarketModel(bar func(int) *Bar, market []MarketDay, day0 int, cfg StudyConfig, sector bool) marketModel {
	var x1, x2 [][]float64
	var y1, y2 []float64
	for i := max(0, day0+cfg.EstFrom); i <= day0+cfg.EstTo && i < len(market); i++ {
		b := bar(i)
		if b == nil || !finite(market[i].Return) {
			continue
		}
		r := b.Close/b.PreClose - 1
		// 上市初期、重组复牌这类极端日会左右 beta，剔除。
		if math.Abs(r) > 0.25 {
			continue
		}
		x1, y1 = append(x1, []float64{market[i].Return}), append(y1, r)
		if sector && market[i].Sector != nil {
			x2, y2 = append(x2, []float64{market[i].Return, *market[i].Sector - market[i].Return}), append(y2, r)
		}
	}
	m := marketModel{name: BenchmarkMarket, days: len(y1)}
	if len(y1) >= cfg.MinEstDays {
		if len(y2) >= cfg.MinEstDays {
			if c, s, ok := ols(x2, y2, true); ok {
				m.alpha, m.beta, m.sectorBeta, m.sigma, m.days = c[0], clamp(c[1], -1, 3), clamp(c[2], -1, 3), s, len(y2)
				return m.dropAlpha(cfg)
			}
		}
		if c, s, ok := ols(x1, y1, true); ok {
			m.alpha, m.beta, m.sigma = c[0], clamp(c[1], -1, 3), s
			return m.dropAlpha(cfg)
		}
	}
	// 估计窗不够：beta 取 1，波动用现有样本，不足 20 天时给一个偏保守的 3%。
	m.name, m.degraded, m.alpha, m.beta, m.sigma = BenchmarkFallback, true, 0, 1, 0.03
	if len(y1) >= 20 {
		sum := 0.0
		for i, r := range y1 {
			e := r - x1[i][0]
			sum += e * e
		}
		m.sigma = math.Sqrt(sum / float64(len(y1)))
	}
	return m
}

func (m marketModel) dropAlpha(cfg StudyConfig) marketModel {
	if !cfg.UseAlpha {
		m.alpha = 0
	}
	return m
}

func preCAR(bar func(int) *Bar, market []MarketDay, day0, days int, fit marketModel) *float64 {
	sum, n := 0.0, 0
	for i := day0 - days; i < day0; i++ {
		if b := bar(i); b != nil {
			sum += b.Close/b.PreClose - 1 - fit.expected(market[i])
			n++
		}
	}
	if days <= 0 || n < days/2 {
		return nil
	}
	return ptr(sum)
}

const priceTick = 0.005

func atLimitUp(b *Bar, px float64) bool   { return b.LimitUp > 0 && px >= b.LimitUp-priceTick }
func atLimitDown(b *Bar, px float64) bool { return b.LimitDown > 0 && px <= b.LimitDown+priceTick }

// findEntry 找第一个真能成交的价格。开盘前就知道的用当日开盘价，盘中知道的用当日收盘价。
func findEntry(ev EventInput, bar func(int) *Bar, market []MarketDay, day0, maxDelay int) (int, float64, string) {
	at := ev.AvailableAt
	intraday := dayKey(at) == dayKey(market[day0].Date) && at.Hour()*60+at.Minute() >= openMinute
	status := StatusNotMature
	for i := day0; i < len(market) && i <= day0+maxDelay; i++ {
		b := bar(i)
		if b == nil {
			status = StatusSuspended
			continue
		}
		px := b.Open
		if i == day0 && intraday || px <= 0 {
			px = b.Close
		}
		if ev.Side >= 0 && atLimitUp(b, px) {
			status = StatusLimitUp
			continue
		}
		if ev.Side < 0 && atLimitDown(b, px) {
			status = StatusLimitDown
			continue
		}
		return i, px, StatusOK
	}
	return 0, 0, status
}

func tradable(ev EventInput, bar func(int) *Bar, market []MarketDay, fit marketModel, day0, entry int, entryPx float64, h int, cfg StudyConfig) (*float64, string) {
	exit := day0 + h - 1
	if ev.Side >= 0 {
		exit = max(exit, entry+1) // T+1
	} else {
		exit = max(exit, entry)
	}
	status := StatusNotMature
	for i := exit; i < len(market) && i <= exit+cfg.MaxExitDelay; i++ {
		b := bar(i)
		if b == nil {
			status = StatusSuspended
			continue
		}
		if ev.Side >= 0 && atLimitDown(b, b.Close) {
			status = StatusLimitDown
			continue
		}
		// 持有收益逐日连乘，除权日用交易所前收，不会把分红算成下跌。
		eb := bar(entry)
		gross := eb.Close / entryPx
		for j := entry + 1; j <= i; j++ {
			if jb := bar(j); jb != nil {
				gross *= jb.Close / jb.PreClose
			}
		}
		exp := 0.0
		for j := entry; j <= i; j++ {
			d := market[j]
			if j == entry {
				if entryPx == eb.Close {
					continue
				}
				if d.Open != nil {
					d.Return = (1+d.Return)/(1+*d.Open) - 1
				}
			}
			exp += fit.expected(d)
		}
		cost := cfg.RoundTripCost
		if ev.Side < 0 {
			cost = 0 // 避险卖出算的是之后还会跌多少，卖出成本由决策端单独比较
		}
		return ptr(gross - 1 - exp - cost), StatusOK
	}
	return nil, status
}
