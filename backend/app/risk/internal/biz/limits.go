package biz

import (
	"fmt"
	"strings"

	"server/pkg/risk"
)

// LimitItem 一条限额的上限与当前用量（监控驾驶舱 P1，只读）。
type LimitItem struct {
	Key   string
	Name  string
	Unit  string
	Limit float64 // -1 不适用
	Used  float64 // -1 不可得
	Ratio float64 // 任一为负则 -1
	Note  string
}

func ratio(used, limit float64) float64 {
	if used < 0 || limit <= 0 {
		return -1
	}
	return used / limit
}

// ResolveLimitsAccount 将外部传入的 accountType 解析为单一隔离账本（SIM 或 LIVE）。
// 严禁把 SIM 模拟盘权益与 LIVE 实盘资金混算：当 accountType 为空时，按当前运行模式与已就绪账本选定单一默认账本
// （L2/L3 优先 LIVE，L0/L1 优先 SIM；仅存在一本账时取该本账）。
func (e *Engine) ResolveLimitsAccount(accountType string) risk.AccountType {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.resolveLimitsAccountLocked(accountType)
}

func (e *Engine) resolveLimitsAccountLocked(accountType string) risk.AccountType {
	if t := risk.AccountType(strings.ToUpper(strings.TrimSpace(accountType))); t == risk.SIM || t == risk.LIVE {
		return t
	}
	_, hasSIM := e.accounts[risk.SIM]
	_, hasLIVE := e.accounts[risk.LIVE]
	if e.mode >= risk.L2 {
		if hasLIVE || !hasSIM {
			return risk.LIVE
		}
		return risk.SIM
	}
	if hasSIM || !hasLIVE {
		return risk.SIM
	}
	return risk.LIVE
}

// LimitsByBook 返回 SIM 与 LIVE 两本账各自完全隔离的限额视图，避免模拟盘权益污染实盘口径。
func (e *Engine) LimitsByBook() map[risk.AccountType][]LimitItem {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return map[risk.AccountType][]LimitItem{
		risk.SIM:  e.limitsForBookLocked(risk.SIM),
		risk.LIVE: e.limitsForBookLocked(risk.LIVE),
	}
}

// Limits 汇总单一隔离账本的各项限额上限与当前用量（含 R18 HHI 集中度与 R19 实时 CVaR 预算）。
// 当 accountType 为空时按 ResolveLimitsAccount 落到单一默认账本，绝不把 SIM 与 LIVE 混合相加。
// 用量全部来自引擎内存（账户快照、当日放行计数、速度计数、收益矩阵），不查库。
func (e *Engine) Limits(accountType string) []LimitItem {
	e.mu.RLock()
	defer e.mu.RUnlock()
	book := e.resolveLimitsAccountLocked(accountType)
	return e.limitsForBookLocked(book)
}

func (e *Engine) limitsForBookLocked(book risk.AccountType) []LimitItem {
	p := e.params
	scale := p.Scale(e.marketView(e.now()))
	now := e.now()

	a, ok := e.accounts[book]
	accountReady := ok && e.accountStates[book].Ready(now, p.AccountMaxAge)

	var equity, usedTotal, usedSingleMax float64
	var buysToday, lastSecond, actionsToday, ordersToday, cancelsToday int
	sectorUsed := map[string]float64{}

	buysToday = e.buys[book]
	if r := e.rates[book]; r != nil {
		lastSecond, actionsToday, ordersToday, cancelsToday = r.ComplianceCounts(now)
	}
	// 撤单率与 R14 同口径：撤单笔数 / 申报笔数。没有申报时算不出，不显示 0%。
	cancelRatio := -1.0
	if ordersToday > 0 {
		cancelRatio = float64(cancelsToday) / float64(ordersToday)
	}

	var bookReservations []risk.Reservation
	if ok {
		equity = a.Equity
		for _, h := range a.Holdings {
			usedTotal += h.MarketValue
			if h.MarketValue > usedSingleMax {
				usedSingleMax = h.MarketValue
			}
			if h.Sector != "" {
				sectorUsed[h.Sector] += h.MarketValue
			}
		}
		// 在途买单与未落地预约也占额度（与 ruleTotal 同口径）
		observed := map[string]bool{}
		for _, o := range a.Open {
			observed[o.ClientID] = true
			if o.Side == risk.Buy {
				usedTotal += o.Price * float64(o.Volume)
			}
		}
		for id, res := range e.reservations {
			if res.account != book {
				continue
			}
			bookReservations = append(bookReservations, res.Reservation)
			if !observed[id] {
				usedTotal += res.Amount
			}
		}
	}

	usedSectorMax := 0.0
	for _, v := range sectorUsed {
		if v > usedSectorMax {
			usedSectorMax = v
		}
	}

	lossUsed := -1.0
	if ok && a.DayStartEquity > 0 && equity > 0 {
		lossUsed = (a.DayStartEquity - equity) / a.DayStartEquity // 负值表示当日是赚的
	}

	// R18 组合集中度 HHI（个股 + 板块，严格单账本口径）。
	stockHHIUsed, sectorHHIUsed := -1.0, -1.0
	stockHHILimit, sectorHHILimit := -1.0, -1.0
	if p.MaxStockHHI > 0 {
		stockHHILimit = p.MaxStockHHI
	}
	if p.MaxSectorHHI > 0 {
		sectorHHILimit = p.MaxSectorHHI
	}
	if accountReady {
		hhi := risk.ComputePortfolioHHI(a, bookReservations, nil)
		if hhi.StockHHI != nil {
			stockHHIUsed = *hhi.StockHHI
		}
		if hhi.SectorHHI != nil {
			sectorHHIUsed = *hhi.SectorHHI
		}
	}

	// R19 实时组合日度 95% VaR / CVaR 预算（严守「没取到 ≠ 0」：无收益/波动率数据时 Used=-1）。
	cvarLimit := -1.0
	if p.MaxPortfolioCVaR > 0 {
		cvarLimit = p.MaxPortfolioCVaR
	}
	cvarUsed := -1.0
	cvarNote := fmt.Sprintf("R19 组合日度 CVaR(95%%) 预算（%s 独立账本）", book)
	if accountReady && equity > 0 {
		weights := map[string]float64{}
		for sym, h := range a.Holdings {
			if h.MarketValue > 0 {
				weights[sym] += h.MarketValue / equity
			}
		}
		tail := risk.ComputePortfolioVaRCVaR(risk.PortfolioTailInput{
			Weights:             weights,
			Returns:             e.assetReturns,
			VolatilityOverrides: e.assetVol,
			Alpha:               0.05,
		})
		if tail.CVaR != nil {
			cvarUsed = *tail.CVaR
			if tail.VaR != nil {
				cvarNote = fmt.Sprintf("R19 组合日度 CVaR(95%%) 预算（%s 独立账本，method=%s, VaR=%.2f%%, N=%d）",
					book, tail.Method, *tail.VaR*100, tail.SampleDays)
			}
		} else {
			cvarNote += "；" + risk.Unchecked + "：持仓历史收益与波动率"
		}
	}

	bookTag := fmt.Sprintf("%s 独立账本", book)
	items := []LimitItem{
		{Key: "risk.max_daily_buys", Name: "当日开仓笔数", Unit: "笔",
			Limit: float64(p.MaxDailyBuys), Used: float64(buysToday),
			Note: fmt.Sprintf("R10 当日开仓笔数（%s）", bookTag)},
		{Key: "risk.max_single_pct", Name: "单票仓位", Unit: "元",
			Limit: equity * p.MaxSinglePct * scale, Used: usedSingleMax,
			Note: fmt.Sprintf("R07 单票仓位（含情绪系数，%s）；金额为市值口径", bookTag)},
		{Key: "risk.max_total_pct", Name: "总仓", Unit: "元",
			Limit: equity * p.MaxTotalPct * scale, Used: usedTotal,
			Note: fmt.Sprintf("R08 总仓（持仓市值 + 在途买单 + 未落地预约，含情绪系数，%s）", bookTag)},
		{Key: "risk.max_sector_pct", Name: "板块集中", Unit: "元",
			Limit: equity * p.MaxSectorPct, Used: usedSectorMax,
			Note: fmt.Sprintf("R09 板块集中（最大单板块市值，%s）", bookTag)},
		{Key: "risk.daily_loss_pct", Name: "当日亏损", Unit: "%",
			Limit: p.DailyLossPct, Used: lossUsed,
			Note: fmt.Sprintf("R15 熔断·当日亏损（%s；负值表示当日盈利）", bookTag)},
		{Key: "risk.max_orders_per_sec", Name: "每秒下单", Unit: "笔每秒",
			Limit: float64(p.MaxOrdersPerSec), Used: float64(lastSecond),
			Note: fmt.Sprintf("R14 速度上限·每秒（%s）", bookTag)},
		{Key: "risk.max_orders_per_day", Name: "当日下单", Unit: "笔",
			Limit: float64(p.MaxOrdersPerDay), Used: float64(actionsToday),
			Note: fmt.Sprintf("R14 速度上限·当日（%s）", bookTag)},
		{Key: "risk.max_cancel_ratio", Name: "当日撤单率", Unit: "%",
			Limit: p.MaxCancelRatio, Used: cancelRatio,
			Note: fmt.Sprintf("R14 撤单率（撤 %d / 报 %d，满 %d 笔才校验；上限为本系统自设，%s）", cancelsToday, ordersToday, risk.CancelRatioMinOrders, bookTag)},
		{Key: "risk.max_stock_hhi", Name: "个股集中度 HHI", Unit: "HHI",
			Limit: stockHHILimit, Used: stockHHIUsed,
			Note: fmt.Sprintf("R18 个股集中度 HHI（Σw_i^2，%s）", bookTag)},
		{Key: "risk.max_sector_hhi", Name: "板块集中度 HHI", Unit: "HHI",
			Limit: sectorHHILimit, Used: sectorHHIUsed,
			Note: fmt.Sprintf("R18 板块集中度 HHI（Σw_s^2，%s）", bookTag)},
		{Key: "risk.max_portfolio_cvar", Name: "组合日度 CVaR(95%)", Unit: "%",
			Limit: cvarLimit, Used: cvarUsed,
			Note: cvarNote},
	}
	for i := range items {
		switch items[i].Key {
		case "risk.max_single_pct", "risk.max_total_pct", "risk.max_sector_pct", "risk.daily_loss_pct",
			"risk.max_stock_hhi", "risk.max_sector_hhi", "risk.max_portfolio_cvar":
			if !accountReady {
				items[i].Used = -1
				items[i].Ratio = -1
				items[i].Note += "；账户完整快照缺失、陈旧、日初未知或未对账"
				if items[i].Key == "risk.max_single_pct" || items[i].Key == "risk.max_total_pct" || items[i].Key == "risk.max_sector_pct" {
					items[i].Limit = -1
				}
			}
		}
		items[i].Ratio = ratio(items[i].Used, items[i].Limit)
	}
	return items
}
