// Package journal 把成交流水配对成「一笔交易」并计算复盘指标（业务深度方案第二期 N-01 / N-02 / N-03）。
//
// 口径（与 docs/NovaTrader/plan/2026-12-07-业务深度优化完善方案.md 第 10 节一致）：
//   - 一笔交易：同一标的持仓从 0 变为正数开始，回到 0 结束；卖出按先进先出抵扣买入。没回到 0 的是持仓中。
//   - 最大浮盈 / 最大浮亏（MFE / MAE）：持有期间按 K 线最高 / 最低价相对买入均价的最大有利 / 不利幅度，
//     有 1 分钟线用 1 分钟线；只有日线时用日线并标 Approx（入场日、离场日的高低点可能落在成交之外）。
//   - 风险倍数 R：实际盈亏 ÷（入场均价 − 信号止损）× 股数；没有信号止损或止损不在入场下方的不算。
//   - 退出效率：只对盈利交易算，实际盈亏 ÷ 持有期内最高价卖出时的盈亏；A 股 T+1，入场当天不可卖，
//     日线口径下从入场次日起找最高价。
//   - 执行滑点：买入均价相对信号入场价的偏离（正数表示买贵了）；延迟：首笔买入成交相对信号时间。
//   - 标签：模板、入场时段（竞价 / 早盘 / 午后）、持有期（日内不可能，A 股 T+1：1 日 / 2–3 日 / 4 日以上）、板块。
//
// 本包是纯计算，不碰数据库与网络；没取到的数值一律为 nil，不拿 0 冒充。
package journal

import (
	"math"
	"sort"
	"strings"
	"time"
)

var shanghai = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}()

// Fill 是一笔成交。
type Fill struct {
	Symbol   string
	Side     string // buy / sell
	Qty      int
	Price    float64
	Fee      float64
	SignalID string
	At       time.Time
}

// Signal 是成交关联的信号要点。
type Signal struct {
	ID       string
	Strategy string
	Entry    float64
	Stop     float64
	Take     float64
	At       time.Time
}

// Bar 是一根 K 线（日线或 1 分钟线）。
type Bar struct {
	At   time.Time
	High float64
	Low  float64
}

// Trip 是一笔交易（一次从空仓到清仓，或日内反 T 先卖后买回转）。
type Trip struct {
	Symbol    string
	Direction string // long（默认先买后卖）/ reverse_t（日内反 T 先卖后买）
	Strategy  string
	SignalID  string
	Status    string // closed / open
	OpenAt    time.Time
	CloseAt   time.Time
	Qty       int // 本次最大持仓股数
	AvgEntry  float64
	AvgExit   *float64
	Fees      float64
	PnL       *float64 // 已平仓的净盈亏（含费用）
	PnLPct    *float64 // 相对开仓名义金额
	HoldDays  *int     // 自然日差（普通 T+1 最少 1；日内反 T 为 0）
	MFE       *float64 // 最大浮盈幅度（相对入场均价，小数）
	MAE       *float64 // 最大浮亏幅度（负数）
	Approx    bool     // MFE / MAE 用的是日线
	R         *float64
	ExitEff   *float64
	Slippage  *float64 // 方向带符号的执行滑点（正数表示比信号价更差）
	DelaySec  *int64   // 首笔开仓成交相对信号时间
	Session   string   // auction / morning / afternoon
	HoldBand  string   // intraday_t0 / 1d / 2-3d / 4d+ / open
	Board     string   // main / chinext / star / bse
	Tags      []string
	// Manual 是人工补的标签（追高、扛单、计划外等），由调用方按 Key 从标签表填入
	Manual []string
}

// Key 是一笔交易的稳定身份：标的 + 首笔买入时刻。人工标签按它存取。
func (t Trip) Key() string {
	return t.Symbol + "@" + t.OpenAt.UTC().Format(time.RFC3339)
}

type lot struct {
	qty   int
	price float64
}

type revLot struct {
	qty      int
	price    float64
	fee      float64
	signalID string
	at       time.Time
	day      string
}

// BuildTrips 按标的把成交配对成交易（支持多头 FIFO 配对与同日反 T 先卖后买回转配对）。
// 无当日买回配对的孤立卖出（期初持仓减仓）仍不进日志。fills 不要求有序。
func BuildTrips(fills []Fill, signals map[string]Signal) []Trip {
	bySym := map[string][]Fill{}
	for _, f := range fills {
		if f.Qty <= 0 || f.Price <= 0 {
			continue
		}
		bySym[f.Symbol] = append(bySym[f.Symbol], f)
	}
	syms := make([]string, 0, len(bySym))
	for s := range bySym {
		syms = append(syms, s)
	}
	sort.Strings(syms)
	var out []Trip
	for _, sym := range syms {
		list := bySym[sym]
		sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
		var cur *Trip
		var lots []lot
		var revLots []revLot
		var buyQty, sellQty int
		var buyCost, sellAmt float64
		pos := 0
		for _, f := range list {
			side := strings.ToLower(f.Side)
			day := dayKey(f.At)
			// 跨交易日时清理未回补的反 T 挂起卖出（属于隔夜底仓减仓，不记为反 T）。
			if len(revLots) > 0 && revLots[0].day != day {
				revLots = nil
			}
			if side == "buy" {
				remBuy := f.Qty
				remFee := f.Fee
				// 优先与同日反 T 先卖队列配对（Reverse-T: 高位卖底仓 -> 同日低位买回）
				if pos == 0 && len(revLots) > 0 {
					var matchedQty int
					var matchedSellAmt, matchedSellFee float64
					var openAt time.Time
					var sigID string
					for remBuy > 0 && len(revLots) > 0 {
						rl := &revLots[0]
						take := rl.qty
						if take > remBuy {
							take = remBuy
						}
						if openAt.IsZero() {
							openAt = rl.at
						}
						if sigID == "" {
							sigID = rl.signalID
						}
						feeShare := rl.fee * float64(take) / float64(rl.qty)
						matchedQty += take
						matchedSellAmt += float64(take) * rl.price
						matchedSellFee += feeShare
						rl.qty -= take
						rl.fee -= feeShare
						remBuy -= take
						if rl.qty == 0 {
							revLots = revLots[1:]
						}
					}
					if matchedQty > 0 {
						buyFeeShare := remFee * float64(matchedQty) / float64(f.Qty)
						remFee -= buyFeeShare
						avgSell := matchedSellAmt / float64(matchedQty)
						avgBuy := f.Price
						totalFees := matchedSellFee + buyFeeShare
						pnl := matchedSellAmt - avgBuy*float64(matchedQty) - totalFees
						pct := pnl / matchedSellAmt
						d := 0
						if sigID == "" {
							sigID = f.SignalID
						}
						out = append(out, Trip{
							Symbol:    sym,
							Direction: "reverse_t",
							SignalID:  sigID,
							Status:    "closed",
							OpenAt:    openAt,
							CloseAt:   f.At,
							Qty:       matchedQty,
							AvgEntry:  avgSell,
							AvgExit:   &avgBuy,
							Fees:      totalFees,
							PnL:       &pnl,
							PnLPct:    &pct,
							HoldDays:  &d,
						})
					}
					if remBuy == 0 {
						continue
					}
				}
				if pos == 0 {
					cur = &Trip{Symbol: sym, Direction: "long", Status: "open", OpenAt: f.At, SignalID: f.SignalID}
					lots = nil
					buyQty, sellQty, buyCost, sellAmt = 0, 0, 0, 0
				}
				if cur.SignalID == "" {
					cur.SignalID = f.SignalID
				}
				lots = append(lots, lot{qty: remBuy, price: f.Price})
				pos += remBuy
				buyQty += remBuy
				buyCost += float64(remBuy) * f.Price
				cur.Fees += remFee
				if pos > cur.Qty {
					cur.Qty = pos
				}
				continue
			}
			if side != "sell" {
				continue
			}
			if cur == nil || pos <= 0 {
				// 空窗内先卖：暂存为同日反 T 候选，若同日有买回则配对成 reverse_t 交易；否则丢弃（期初持仓减仓）。
				revLots = append(revLots, revLot{
					qty: f.Qty, price: f.Price, fee: f.Fee, signalID: f.SignalID, at: f.At, day: day,
				})
				continue
			}
			q := f.Qty
			if q > pos {
				q = pos
			}
			remain := q
			for remain > 0 && len(lots) > 0 {
				take := lots[0].qty
				if take > remain {
					take = remain
				}
				lots[0].qty -= take
				remain -= take
				if lots[0].qty == 0 {
					lots = lots[1:]
				}
			}
			pos -= q
			sellQty += q
			sellAmt += float64(q) * f.Price
			sellFeeUsed := f.Fee * float64(q) / float64(f.Qty)
			cur.Fees += sellFeeUsed
			if pos == 0 {
				cur.Status = "closed"
				cur.CloseAt = f.At
				avgIn := buyCost / float64(buyQty)
				avgOut := sellAmt / float64(sellQty)
				pnl := sellAmt - avgIn*float64(sellQty) - cur.Fees
				pct := pnl / (avgIn * float64(sellQty))
				cur.AvgEntry = avgIn
				cur.AvgExit = &avgOut
				cur.PnL = &pnl
				cur.PnLPct = &pct
				d := holdDays(cur.OpenAt, cur.CloseAt)
				cur.HoldDays = &d
				out = append(out, *cur)
				cur = nil
			}
			// 若单笔卖出超过多头持仓，超出的底仓卖出部分进入同日反 T 候选队列。
			if extra := f.Qty - q; extra > 0 {
				revLots = append(revLots, revLot{
					qty: extra, price: f.Price, fee: f.Fee - sellFeeUsed, signalID: f.SignalID, at: f.At, day: day,
				})
			}
		}
		if cur != nil && buyQty > 0 {
			cur.AvgEntry = buyCost / float64(buyQty)
			out = append(out, *cur)
		}
	}
	for i := range out {
		enrichStatic(&out[i], signals)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].OpenAt.After(out[j].OpenAt) })
	return out
}

func holdDays(a, b time.Time) int {
	da := time.Date(a.In(shanghai).Year(), a.In(shanghai).Month(), a.In(shanghai).Day(), 0, 0, 0, 0, shanghai)
	db := time.Date(b.In(shanghai).Year(), b.In(shanghai).Month(), b.In(shanghai).Day(), 0, 0, 0, 0, shanghai)
	d := int(db.Sub(da).Hours() / 24)
	if d < 1 {
		d = 1
	}
	return d
}

// enrichStatic 填与 K 线无关的字段：信号、R、滑点、延迟、标签。
func enrichStatic(t *Trip, signals map[string]Signal) {
	if t.Direction == "" {
		t.Direction = "long"
	}
	t.Session = sessionOf(t.OpenAt)
	t.Board = boardOf(t.Symbol)
	if sig, ok := signals[t.SignalID]; ok && t.SignalID != "" {
		t.Strategy = sig.Strategy
		if sig.Entry > 0 {
			sign := 1.0
			if t.Direction == "reverse_t" {
				sign = -1.0
			}
			s := sign * (t.AvgEntry/sig.Entry - 1)
			t.Slippage = &s
		}
		if !sig.At.IsZero() && !t.OpenAt.IsZero() {
			d := int64(t.OpenAt.Sub(sig.At).Seconds())
			t.DelaySec = &d
		}
		if t.PnL != nil && sig.Stop > 0 {
			var risk float64
			if t.Direction == "reverse_t" && sig.Stop > t.AvgEntry {
				risk = (sig.Stop - t.AvgEntry) * float64(t.Qty)
			} else if t.Direction != "reverse_t" && sig.Stop < t.AvgEntry {
				risk = (t.AvgEntry - sig.Stop) * float64(t.Qty)
			}
			if risk > 0 {
				r := *t.PnL / risk
				t.R = &r
			}
		}
	}
	switch {
	case t.Status == "open" || t.HoldDays == nil:
		t.HoldBand = "open"
	case t.Direction == "reverse_t" && *t.HoldDays == 0:
		t.HoldBand = "intraday_t0"
	case *t.HoldDays <= 1:
		t.HoldBand = "1d"
	case *t.HoldDays <= 3:
		t.HoldBand = "2-3d"
	default:
		t.HoldBand = "4d+"
	}
	t.Tags = []string{}
	if t.Strategy != "" {
		t.Tags = append(t.Tags, "strategy:"+t.Strategy)
	} else {
		t.Tags = append(t.Tags, "manual")
	}
	if t.Direction == "reverse_t" {
		t.Tags = append(t.Tags, "direction:reverse_t")
	}
	t.Tags = append(t.Tags, "session:"+t.Session, "hold:"+t.HoldBand, "board:"+t.Board)
}

// ApplyBars 用持有期内的 K 线补最大浮盈、最大浮亏与退出效率。
// minute 为空时用 daily，并把 Approx 置真。两者都空就保持 nil。
func ApplyBars(t *Trip, minute, daily []Bar, now time.Time) {
	end := t.CloseAt
	if t.Status == "open" || end.IsZero() {
		end = now
	}
	bars := within(minute, t.OpenAt, end)
	approx := false
	if len(bars) == 0 {
		bars = withinDays(daily, t.OpenAt, end)
		approx = true
	}
	if len(bars) == 0 || t.AvgEntry <= 0 {
		return
	}
	hi, lo := math.Inf(-1), math.Inf(1)
	sellHi := math.Inf(-1)
	openDay := dayKey(t.OpenAt)
	for _, b := range bars {
		if b.High > 0 && b.High > hi {
			hi = b.High
		}
		if b.Low > 0 && b.Low < lo {
			lo = b.Low
		}
		// T+1：入场当天卖不出
		if dayKey(b.At) != openDay && b.High > sellHi {
			sellHi = b.High
		}
	}
	if !math.IsInf(hi, -1) {
		v := hi/t.AvgEntry - 1
		t.MFE = &v
	}
	if !math.IsInf(lo, 1) {
		v := lo/t.AvgEntry - 1
		t.MAE = &v
	}
	if t.Direction == "reverse_t" {
		// 反 T 先卖后买：价格下跌才是浮盈，上涨是浮亏，方向与做多相反。
		t.MFE, t.MAE = nil, nil
		if !math.IsInf(lo, 1) {
			v := 1 - lo/t.AvgEntry
			t.MFE = &v
		}
		if !math.IsInf(hi, -1) {
			v := 1 - hi/t.AvgEntry
			t.MAE = &v
		}
	}
	t.Approx = approx
	if t.PnL != nil && *t.PnL > 0 && !math.IsInf(sellHi, -1) && sellHi > t.AvgEntry {
		best := (sellHi-t.AvgEntry)*float64(t.Qty) - t.Fees
		if best > 0 {
			e := *t.PnL / best
			if e > 1 {
				e = 1
			}
			t.ExitEff = &e
		}
	}
}

func within(bars []Bar, from, to time.Time) []Bar {
	var out []Bar
	for _, b := range bars {
		if !b.At.Before(from) && !b.At.After(to) {
			out = append(out, b)
		}
	}
	return out
}

func withinDays(bars []Bar, from, to time.Time) []Bar {
	a, b := dayKey(from), dayKey(to)
	var out []Bar
	for _, bar := range bars {
		k := dayKey(bar.At)
		if k >= a && k <= b {
			out = append(out, bar)
		}
	}
	return out
}

func dayKey(t time.Time) string { return t.In(shanghai).Format("2006-01-02") }

func sessionOf(t time.Time) string {
	l := t.In(shanghai)
	m := l.Hour()*60 + l.Minute()
	switch {
	case m < 9*60+30:
		return "auction"
	case m < 12*60:
		return "morning"
	default:
		return "afternoon"
	}
}

func boardOf(sym string) string {
	code := strings.ToUpper(sym)
	mkt := ""
	if i := strings.Index(code, "."); i >= 0 {
		mkt = code[i+1:]
		code = code[:i]
	}
	switch {
	case mkt == "BJ" || strings.HasPrefix(code, "4") || strings.HasPrefix(code, "8") || strings.HasPrefix(code, "92"):
		return "bse"
	case strings.HasPrefix(code, "688") || strings.HasPrefix(code, "689"):
		return "star"
	case strings.HasPrefix(code, "30"):
		return "chinext"
	default:
		return "main"
	}
}

// Group 是按某个维度汇总的已平仓交易表现。
type Group struct {
	Dim        string
	Key        string
	Trades     int
	Wins       int
	WinRate    *float64
	AvgPnLPct  *float64
	Expectancy *float64 // 胜率 × 平均盈利率 − 败率 × 平均亏损率（小数）
	TotalPnL   float64
	AvgR       *float64
}

// Summarize 按模板、入场时段、持有期、板块四个维度汇总已平仓交易；有人工标签时再加「label」维度，
// 一笔交易打了几个标签就算进几组。
func Summarize(trips []Trip) []Group {
	type acc struct {
		n, wins           int
		sumPct, winPct    float64
		lossPct, totalPnL float64
		sumR              float64
		nR                int
	}
	one := func(f func(Trip) string) func(Trip) []string { return func(t Trip) []string { return []string{f(t)} } }
	dims := []struct {
		name string
		keys func(Trip) []string
	}{
		{"strategy", one(func(t Trip) string {
			if t.Strategy == "" {
				return "manual"
			}
			return t.Strategy
		})},
		{"session", one(func(t Trip) string { return t.Session })},
		{"hold", one(func(t Trip) string { return t.HoldBand })},
		{"board", one(func(t Trip) string { return t.Board })},
		{"label", func(t Trip) []string { return t.Manual }},
	}
	var out []Group
	for _, d := range dims {
		m := map[string]*acc{}
		var keys []string
		for _, t := range trips {
			if t.Status != "closed" || t.PnLPct == nil || t.PnL == nil {
				continue
			}
			for _, k := range d.keys(t) {
				a, ok := m[k]
				if !ok {
					a = &acc{}
					m[k] = a
					keys = append(keys, k)
				}
				a.n++
				a.sumPct += *t.PnLPct
				a.totalPnL += *t.PnL
				if *t.PnL > 0 {
					a.wins++
					a.winPct += *t.PnLPct
				} else {
					a.lossPct += *t.PnLPct
				}
				if t.R != nil {
					a.sumR += *t.R
					a.nR++
				}
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			a := m[k]
			g := Group{Dim: d.name, Key: k, Trades: a.n, Wins: a.wins, TotalPnL: a.totalPnL}
			wr := float64(a.wins) / float64(a.n)
			avg := a.sumPct / float64(a.n)
			g.WinRate = &wr
			g.AvgPnLPct = &avg
			var avgWin, avgLoss float64
			if a.wins > 0 {
				avgWin = a.winPct / float64(a.wins)
			}
			if a.n-a.wins > 0 {
				avgLoss = a.lossPct / float64(a.n-a.wins)
			}
			exp := wr*avgWin + (1-wr)*avgLoss
			g.Expectancy = &exp
			if a.nR > 0 {
				r := a.sumR / float64(a.nR)
				g.AvgR = &r
			}
			out = append(out, g)
		}
	}
	return out
}

// Execution 是执行质量汇总（只统计关联到信号、有信号入场价的交易）。
type Execution struct {
	Trades       int
	AvgSlippage  *float64
	MaxSlippage  *float64
	AvgDelaySec  *float64
	WorseThanSig int // 买入均价高于信号入场价的笔数
}

// SummarizeExecution 汇总滑点与延迟。
func SummarizeExecution(trips []Trip) Execution {
	var ex Execution
	var sumS, sumD float64
	var nD int
	for _, t := range trips {
		if t.Slippage == nil {
			continue
		}
		ex.Trades++
		sumS += *t.Slippage
		if ex.MaxSlippage == nil || *t.Slippage > *ex.MaxSlippage {
			v := *t.Slippage
			ex.MaxSlippage = &v
		}
		if *t.Slippage > 0 {
			ex.WorseThanSig++
		}
		if t.DelaySec != nil {
			sumD += float64(*t.DelaySec)
			nD++
		}
	}
	if ex.Trades > 0 {
		v := sumS / float64(ex.Trades)
		ex.AvgSlippage = &v
	}
	if nD > 0 {
		v := sumD / float64(nD)
		ex.AvgDelaySec = &v
	}
	return ex
}
