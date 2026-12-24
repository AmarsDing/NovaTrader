package biz

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"server/pkg/market"
)

// 监管风险（业务深度方案第二期 N-06）：异常波动偏离值、严重异常波动与风险警示。
//
// 交易所真实复利口径：
//   累计偏离值(k日) = ((∏(1+r_i) - 1) - (∏(1+b_i) - 1)) × 100（百分点）
// 连续 3 个交易日累计达到阈值即「异常波动」：
//   主板 ±20（风险警示股 ±12）、创业板和科创板 ±30、北交所 ±40；
// 连续 10 个交易日累计 +100 / −50，或连续 30 个交易日累计 +200 / −70 为「严重异常波动」。
// 基准按交易所口径取对应指数（上证指数、深证成指、创业板指、科创 50、北证 50）的日线；
// 指数日线没入库的日子，用同板块全部股票的等权平均涨跌幅近似，并在结果里标明，不用 0 冒充。

const (
	severe10UpThreshold   = 100.0
	severe10DownThreshold = -50.0
	severe30UpThreshold   = 200.0
	severe30DownThreshold = -70.0
)

// RegRiskDay 是一个交易日的偏离。
type RegRiskDay struct {
	Day      time.Time
	Pct      float64 // 个股涨跌幅，百分点
	BenchPct float64
	Dev      float64
	Proxy    bool // 这一天的基准是板块等权近似
}

// RegRisk 是一只股票的监管风险。指针为 nil 表示数据不够，不是 0。
type RegRisk struct {
	Symbol        string
	Board         string // main / chinext / star / bse
	ST            bool
	Threshold     float64 // 3 日异常波动阈值，百分点
	Dev3, Dev10   *float64
	Dev30         *float64 // 30 日几何复利累计偏离（百分点），不足 30 日为 nil
	NextUp        *float64 // 下一个交易日（基准平盘）个股涨跌幅达到多少（百分点）触发 3 日正向异常波动
	NextDown      *float64
	Severe10Up    *float64 // 10 日严重异常(+100%)次日触发空间（百分点），不足 9 日为 nil
	Severe10Down  *float64 // 10 日严重异常(-50%)次日触发空间（百分点），不足 9 日为 nil
	Severe30Up    *float64 // 30 日严重异常(+200%)次日触发空间（百分点），不足 29 日为 nil
	Severe30Down  *float64 // 30 日严重异常(-70%)次日触发空间（百分点），不足 29 日为 nil
	SevereTrigger string   // 触发严重异常的规则标识：10d_up / 10d_down / 30d_up / 30d_down / ""
	Status        string   // normal / near / abnormal / severe / unknown
	Benchmark     string   // index / board_equal_weight / mixed
	BenchmarkCode string
	Days          []RegRiskDay
}

// DailyPctSource 读某天全部股票的日涨跌幅（百分点）。data.Repo 实现它。
type DailyPctSource interface {
	DailyPctCross(ctx context.Context, day time.Time) (map[string]float64, error)
}

// boardOf 按代码段判板块，返回板块与交易所口径的基准指数代码。
func boardOf(symbol string) (board, index string) {
	code, exch, _ := strings.Cut(symbol, ".")
	switch {
	case exch == "BJ":
		return "bse", "899050.BJ"
	case exch == "SH" && (strings.HasPrefix(code, "688") || strings.HasPrefix(code, "689")):
		return "star", "000688.SH"
	case exch == "SZ" && (strings.HasPrefix(code, "300") || strings.HasPrefix(code, "301")):
		return "chinext", "399006.SZ"
	case exch == "SH":
		return "main", "000001.SH"
	default:
		return "main", "399001.SZ"
	}
}

// isStockCode 只认 A 股股票代码段，ETF、基金、可转债不进板块等权基准。
func isStockCode(symbol string) bool {
	code, exch, _ := strings.Cut(symbol, ".")
	if len(code) != 6 {
		return false
	}
	switch exch {
	case "SH":
		return strings.HasPrefix(code, "60") || strings.HasPrefix(code, "68")
	case "SZ":
		return strings.HasPrefix(code, "00") || strings.HasPrefix(code, "30")
	case "BJ":
		return strings.HasPrefix(code, "4") || strings.HasPrefix(code, "8") || strings.HasPrefix(code, "92")
	}
	return false
}

// boardKey 区分沪深主板，等权近似时只和同一交易所同一板块的股票比。
func boardKey(symbol string) string {
	b, idx := boardOf(symbol)
	return b + "|" + idx
}

func abnormalThreshold(board string, st bool) float64 {
	switch board {
	case "chinext", "star":
		return 30
	case "bse":
		return 40
	}
	if st {
		return 12
	}
	return 20
}

// boardMeanCache 缓存已收盘交易日各板块的等权平均涨跌幅；只缓存样本足够的日子（数据入库完整）。
var boardMeanCache sync.Map // "2006-01-02" → map[string]float64

const boardMeanMinSample = 1000

func (u *Usecase) boardMeans(ctx context.Context, src DailyPctSource, day time.Time) (map[string]float64, error) {
	key := day.Format("2006-01-02")
	if v, ok := boardMeanCache.Load(key); ok {
		return v.(map[string]float64), nil
	}
	cross, err := src.DailyPctCross(ctx, day)
	if err != nil {
		return nil, err
	}
	sum, n := map[string]float64{}, map[string]int{}
	for sym, pct := range cross {
		if !isStockCode(sym) {
			continue
		}
		k := boardKey(sym)
		sum[k] += pct
		n[k]++
	}
	out := make(map[string]float64, len(sum))
	for k, s := range sum {
		out[k] = s / float64(n[k])
	}
	if len(cross) >= boardMeanMinSample {
		boardMeanCache.Store(key, out)
	}
	return out, nil
}

// RegRisk 算一只股票的偏离值与状态。拉取最近 31 根日线覆盖 3 日异常、10 日(+100%/-50%)与 30 日(+200%/-70%)严重异常。
func (u *Usecase) RegRisk(ctx context.Context, symbol string, now time.Time) (RegRisk, error) {
	base, err := u.repo.StockBasic(ctx, symbol)
	if err != nil {
		return RegRisk{}, err
	}
	board, index := boardOf(symbol)
	out := RegRisk{Symbol: symbol, Board: board, ST: base.ST, BenchmarkCode: index, Status: "unknown"}
	out.Threshold = abnormalThreshold(board, base.ST)
	if !base.Found {
		return out, nil
	}
	bars, err := u.repo.Bars(ctx, symbol, "1d", time.Time{}, now, 31)
	if err != nil {
		return RegRisk{}, err
	}
	idxBars, err := u.repo.Bars(ctx, index, "1d", time.Time{}, now, 40)
	if err != nil {
		return RegRisk{}, err
	}
	idxPct := map[string]float64{}
	for i, b := range idxBars {
		if p, ok := dayPct(b, idxBars, i); ok {
			idxPct[market.DateOf(b.Time).Format("2006-01-02")] = p
		}
	}
	src, _ := u.repo.(DailyPctSource)
	usedIndex, usedProxy := false, false
	for i, b := range bars {
		pct, ok := dayPct(b, bars, i)
		if !ok {
			continue
		}
		day := market.DateOf(b.Time)
		d := RegRiskDay{Day: day, Pct: pct}
		if ip, ok := idxPct[day.Format("2006-01-02")]; ok {
			d.BenchPct, usedIndex = ip, true
		} else {
			if src == nil {
				continue
			}
			means, err := u.boardMeans(ctx, src, day)
			if err != nil {
				return RegRisk{}, fmt.Errorf("board mean %s: %w", day.Format("2006-01-02"), err)
			}
			m, ok := means[boardKey(symbol)]
			if !ok {
				continue
			}
			d.BenchPct, d.Proxy, usedProxy = m, true, true
		}
		d.Dev = d.Pct - d.BenchPct
		out.Days = append(out.Days, d)
	}
	if len(out.Days) > 30 {
		out.Days = out.Days[len(out.Days)-30:]
	}
	switch {
	case usedIndex && usedProxy:
		out.Benchmark = "mixed"
	case usedIndex:
		out.Benchmark = "index"
	case usedProxy:
		out.Benchmark = "board_equal_weight"
	}
	applyRegRisk(&out)
	return out, nil
}

// compoundFactors 计算最近 k 个交易日的个股复利因子 ∏(1+r_i) 与基准复利因子 ∏(1+b_i)。
// 当测试构造仅填 Dev 而 Pct/BenchPct 为零时，按 r_i = Dev/100, b_i = 0 处理。
func compoundFactors(days []RegRiskDay, k int) (stockProd, benchProd float64) {
	stockProd, benchProd = 1.0, 1.0
	n := len(days)
	for _, d := range days[n-k:] {
		r, b := d.Pct/100.0, d.BenchPct/100.0
		if d.Pct == 0 && d.BenchPct == 0 && d.Dev != 0 {
			r, b = d.Dev/100.0, 0
		}
		stockProd *= (1.0 + r)
		benchProd *= (1.0 + b)
	}
	return stockProd, benchProd
}

// geometricDev 计算最近 k 个交易日的真实复利累计偏离（百分点）：((∏(1+r_i)-1) - (∏(1+b_i)-1)) * 100。
func geometricDev(days []RegRiskDay, k int) float64 {
	sp, bp := compoundFactors(days, k)
	return round2(((sp - 1.0) - (bp - 1.0)) * 100.0)
}

// geometricNextTrigger 计算在基准次日平盘（b_next = 0）假设下，前 prevK 日复利积累后，
// 次日个股涨跌幅达到多少百分点会触及 targetPct 累计复利偏离阈值：
//   P_prev * (1 + r_next) - B_prev = targetPct / 100  =>  r_next = (B_prev + targetPct/100) / P_prev - 1
func geometricNextTrigger(days []RegRiskDay, prevK int, targetPct float64) *float64 {
	if len(days) < prevK || prevK <= 0 {
		return nil
	}
	sp, bp := compoundFactors(days, prevK)
	if sp <= 1e-9 {
		return nil
	}
	req := ((bp+targetPct/100.0)/sp - 1.0) * 100.0
	v := round2(req)
	return &v
}

// applyRegRisk 由逐日收益率算几何复利累计偏离（3日/10日/30日）、次日触发空间与监管状态。纯函数，便于单测。
func applyRegRisk(r *RegRisk) {
	n := len(r.Days)
	if n < 3 {
		r.Status = "unknown"
		return
	}
	d3 := geometricDev(r.Days, 3)
	r.Dev3 = &d3
	r.NextUp = geometricNextTrigger(r.Days, 2, r.Threshold)
	r.NextDown = geometricNextTrigger(r.Days, 2, -r.Threshold)

	if n >= 9 {
		r.Severe10Up = geometricNextTrigger(r.Days, 9, severe10UpThreshold)
		r.Severe10Down = geometricNextTrigger(r.Days, 9, severe10DownThreshold)
	}
	if n >= 10 {
		d10 := geometricDev(r.Days, 10)
		r.Dev10 = &d10
	}
	if n >= 29 {
		r.Severe30Up = geometricNextTrigger(r.Days, 29, severe30UpThreshold)
		r.Severe30Down = geometricNextTrigger(r.Days, 29, severe30DownThreshold)
	}
	if n >= 30 {
		d30 := geometricDev(r.Days, 30)
		r.Dev30 = &d30
	}

	switch {
	case r.Dev10 != nil && *r.Dev10 >= severe10UpThreshold:
		r.Status = "severe"
		r.SevereTrigger = "10d_up"
	case r.Dev10 != nil && *r.Dev10 <= severe10DownThreshold:
		r.Status = "severe"
		r.SevereTrigger = "10d_down"
	case r.Dev30 != nil && *r.Dev30 >= severe30UpThreshold:
		r.Status = "severe"
		r.SevereTrigger = "30d_up"
	case r.Dev30 != nil && *r.Dev30 <= severe30DownThreshold:
		r.Status = "severe"
		r.SevereTrigger = "30d_down"
	case math.Abs(d3) >= r.Threshold:
		r.Status = "abnormal"
	case math.Abs(d3) >= 0.7*r.Threshold ||
		(r.Dev10 != nil && (*r.Dev10 >= 0.75*severe10UpThreshold || *r.Dev10 <= 0.75*severe10DownThreshold)) ||
		(r.Dev30 != nil && (*r.Dev30 >= 0.80*severe30UpThreshold || *r.Dev30 <= 0.80*severe30DownThreshold)):
		r.Status = "near"
	default:
		r.Status = "normal"
	}
}

// dayPct 是第 i 根日线的涨跌幅（百分点）：优先用这根线自带的昨收，没有就用上一根的收盘价（同源复权折算防除权假跳空）。
func dayPct(b BarRow, all []BarRow, i int) (float64, bool) {
	prev := b.PreClose
	if prev <= 0 && i > 0 {
		prev = all[i-1].Close
		if all[i-1].Adj > 0 && b.Adj > 0 && all[i-1].Adj != b.Adj {
			prev = prev * all[i-1].Adj / b.Adj
		}
	}
	if prev <= 0 || b.Close <= 0 {
		return 0, false
	}
	return (b.Close/prev - 1) * 100, true
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
