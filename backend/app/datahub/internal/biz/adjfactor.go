package biz

import (
	"fmt"
	"math"
	"sort"
	"time"

	"server/pkg/ashare"
)

// impliedRatio 由交易所前收推出当日除权比例：上一日收盘 / 今日前收。交易所在除权日会把前收调成除权参考价，
// 没有除权时两者相等。这是与数据源无关的口径，用来接续缺失的因子并复核源头给出的因子。
func impliedRatio(prev AdjBase, today Bar) (float64, bool) {
	if prev.Close <= 0 || today.PreClose == nil || *today.PreClose <= 0 {
		return 0, false
	}
	return prev.Close / *today.PreClose, true
}

// ratioTolerance 是前收四舍五入到分带来的误差，低价股更大。
func ratioTolerance(preClose float64) float64 { return math.Max(0.01, 0.011/preClose) }

// sourcePreClose 是由交易所前收推算因子时记的来源名。
const sourcePreClose = "pre_close"

// resolveAdjFactors 把一日的源头因子整理成可以直接入库的累计因子：
//   - 比例源：接上一根日线的因子相乘；
//   - 当日有日线而源头没给：由前收推算并接续。留着库里的默认值 1 会让后复权价凭空跌掉几成；
//   - 累计源：原样采用，但和前收推出的比例对不上时记问题，不静默放过。
func resolveAdjFactors(day time.Time, items []AdjFactor, prev map[string]AdjBase, today map[string]Bar) (out []AdjFactor, issues []Issue, unresolved []string) {
	out = make([]AdjFactor, 0, len(today))
	given := make(map[string]bool, len(items))
	filled := 0
	for _, it := range items {
		base, hasBase := prev[it.Symbol]
		bar, hasBar := today[it.Symbol]
		if it.Ratio != nil {
			if !hasBase || base.Factor <= 0 {
				continue // 没有可接续的因子，交给下面按缺失处理
			}
			it.Factor, it.Ratio = base.Factor**it.Ratio, nil
		}
		given[it.Symbol] = true
		out = append(out, it)
		if !hasBase || !hasBar || base.Factor <= 0 {
			continue
		}
		if want, ok := impliedRatio(base, bar); ok {
			got := it.Factor / base.Factor
			if math.Abs(got/want-1) > ratioTolerance(*bar.PreClose) {
				issues = append(issues, Issue{Check: CheckReconcile, Symbol: it.Symbol, Severity: "warn",
					Message: fmt.Sprintf("复权因子变化 %.4f 倍，按交易所前收应为 %.4f 倍", got, want),
					Detail:  map[string]any{"factor": it.Factor, "prev_factor": base.Factor, "prev_close": base.Close, "pre_close": *bar.PreClose}})
			}
		}
	}
	symbols := make([]string, 0, len(today))
	for sym := range today {
		symbols = append(symbols, sym)
	}
	sort.Strings(symbols)
	for _, sym := range symbols {
		if given[sym] || !ashare.IsAStock(sym) {
			continue
		}
		base, ok := prev[sym]
		if !ok || base.Factor <= 0 {
			continue // 上市首日，因子就是默认值 1
		}
		ratio, ok := impliedRatio(base, today[sym])
		if !ok {
			ratio = 1
			unresolved = append(unresolved, sym)
		}
		out = append(out, AdjFactor{Symbol: sym, Date: day, Factor: base.Factor * ratio})
		filled++
	}
	if filled > 0 {
		issues = append(issues, Issue{Check: CheckCompleteness, Severity: "warn",
			Message: fmt.Sprintf("%d 只股票源头没有当日复权因子，已按交易所前收接续", filled)})
	}
	if len(unresolved) > 0 {
		issues = append(issues, Issue{Check: CheckCompleteness, Severity: "warn",
			Message: fmt.Sprintf("%d 只股票既没有因子也没有前收，暂按无除权接续，请补数", len(unresolved)),
			Detail:  map[string]any{"symbols": head(unresolved, 50)}})
	}
	return out, issues, unresolved
}
