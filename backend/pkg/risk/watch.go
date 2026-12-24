package risk

import (
	"fmt"
	"math"

	"server/pkg/ashare"
)

// 盯盘触发类型，按优先级从高到低。
const (
	ExitStopLoss    = "stop_loss"
	ExitIndexPlunge = "index_plunge"
	ExitBadNews     = "bad_news"
	ExitTrailing    = "trailing_stop"
	ExitTakeProfit  = "take_profit"
	ExitTimeStop    = "time_stop"
)

// 与 rules.ExitV2 P1 涨停锁仓豁免对齐的微结构阈值。
const (
	watchHealthySealRatio = 0.015 // 1.5% 封单额 / 流通市值
	watchSealCollapsePct  = 0.70  // 10 秒封单骤降 > 70% 视为封单衰减，解除 P1 豁免
)

// WatchInput 是一只持仓在某一时刻的盯盘输入。High 是持仓以来见过的最高价。
// 可选微结构字段均为指针，严守「没取到 ≠ 0」：nil 表示未知，绝不用 0 冒充。
type WatchInput struct {
	Input
	Holding      Holding
	High         float64
	NegativeNews bool

	// SealToFloatMV 当前涨停封单额 / 流通市值（>= 0.015 触发 P1 涨停锁仓豁免）。
	SealToFloatMV *float64
	// SealDrop10sPct 近 10 秒封单骤降比例（> 0.70 解除 P1 豁免）。
	SealDrop10sPct *float64
	// LeaderSealed 板块龙头是否封死涨停（用于抑制大盘急跌引发的指数误杀 ExitIndexPlunge）。
	LeaderSealed *bool
}

// Exit 是盯盘给出的卖出建议，由 trade 生成卖单后仍走 Check。
type Exit struct {
	Symbol  string      `json:"symbol"`
	Account AccountType `json:"account_type"`
	Trigger string      `json:"trigger"`
	Volume  int         `json:"volume"`
	Price   float64     `json:"price"`
	Note    string      `json:"note"`
}

// isStronglySealedLimitUp 判断标的此刻是否处于 P1 涨停锁仓豁免态（与 rules.ExitV2 P1 对齐）：
//  1. 现价封在涨停价（Last >= LimitUp），且未发生 10 秒封单骤降 > 70%；
//  2. 若提供 SealToFloatMV，要求封单额/流通市值 >= 1.5%；
//  3. 若未提供 SealToFloatMV（纯 L1 盘口行情），要求买一封死涨停价且卖一为空（Bid1 >= up && Ask1 == 0）。
func isStronglySealedLimitUp(w *WatchInput) bool {
	q := w.Quote
	if q == nil || q.PrevClose <= 0 {
		return false
	}
	up, _, limited, err := LimitPrices(&w.Input)
	if err != nil || !limited || up <= 0 || q.Last < up-1e-9 {
		return false
	}
	if w.SealDrop10sPct != nil {
		drop := *w.SealDrop10sPct
		if !math.IsNaN(drop) && !math.IsInf(drop, 0) && drop > watchSealCollapsePct+1e-9 {
			return false
		}
	}
	if w.SealToFloatMV != nil {
		ratio := *w.SealToFloatMV
		if math.IsNaN(ratio) || math.IsInf(ratio, 0) {
			return false
		}
		return ratio >= watchHealthySealRatio-1e-9
	}
	// 纯 L1 盘口兜底：买一封在涨停价且卖一为 0（无抛压封死）。
	return q.Bid1 >= up-1e-9 && q.Ask1 <= 1e-9
}

// WatchPosition 检查一只持仓是否该卖。只在连续交易时段、有可卖数量时触发。
// 与 rules.ExitV2 保持 P0/P1 一致性：
//   - P0（硬止损 ExitStopLoss、突发利空 ExitBadNews）永不豁免；
//   - P1（强封涨停锁仓）豁免 ExitIndexPlunge、ExitTrailing、ExitTakeProfit、ExitTimeStop；
//   - 板块龙头封死（LeaderSealed=true）时抑制大盘急跌误杀 ExitIndexPlunge。
func WatchPosition(w WatchInput, p Params) (Exit, bool) {
	h, q := w.Holding, w.Quote
	if !w.Session.Trading || q == nil || q.Last <= 0 || q.Suspended || h.AvgCost <= 0 {
		return Exit{}, false
	}
	vol := h.Sellable()
	if vol <= 0 {
		return Exit{}, false
	}
	// 单笔申报有上限（科创板 10 万股、创业板 30 万股）。整仓一次报会被 R05 拒掉，止损永远出不去，
	// 所以先卖一笔上限量，余下的由下一轮盯盘继续。
	if max, err := ashare.MaxOrderVolume(h.Symbol); err == nil && vol > max {
		vol = max
	}
	w.Order = Order{Symbol: h.Symbol, Side: Sell, Account: w.Account.Type, Source: Watch}

	last := q.Last
	high := math.Max(w.High, math.Max(last, h.AvgCost))
	gain := (last - h.AvgCost) / h.AvgCost
	stop := h.StopPrice
	if stop <= 0 {
		stop = h.AvgCost * (1 - p.StopPct)
	}

	sealedUp := isStronglySealedLimitUp(&w)
	leaderSealed := w.LeaderSealed != nil && *w.LeaderSealed

	trigger, note := "", ""
	switch {
	case last <= stop+1e-9:
		trigger, note = ExitStopLoss, fmt.Sprintf("现价 %.2f ≤ 止损 %.2f", last, stop)
	case !sealedUp && !leaderSealed && w.Market.Index5mChange <= p.IndexPlunge5m:
		trigger, note = ExitIndexPlunge, fmt.Sprintf("指数 5 分钟跌 %.2f%%", -w.Market.Index5mChange*100)
	case w.NegativeNews:
		trigger, note = ExitBadNews, "突发利空"
	case sealedUp:
		// P1 涨停锁仓豁免：强封涨停期间绝不误触发移动止盈/指数急跌/常规止盈/时间止损。
		return Exit{}, false
	case (high-h.AvgCost)/h.AvgCost >= p.TrailStartPct && (high-last)/high >= p.TrailDrawdownPct:
		trigger, note = ExitTrailing, fmt.Sprintf("最高 %.2f 回撤到 %.2f", high, last)
	case h.TakePrice > 0 && last >= h.TakePrice-1e-9:
		trigger, note = ExitTakeProfit, fmt.Sprintf("现价 %.2f ≥ 止盈 %.2f", last, h.TakePrice)
	case w.Session.Late && h.HeldDays >= p.TimeStopDays && gain < p.TimeStopMinGain:
		trigger, note = ExitTimeStop, fmt.Sprintf("持有 %d 日，浮盈 %.2f%%", h.HeldDays, gain*100)
	default:
		return Exit{}, false
	}
	return Exit{
		Symbol:  h.Symbol,
		Account: w.Account.Type,
		Trigger: trigger,
		Volume:  vol,
		Price:   ExitPrice(&w.Input, p),
		Note:    note,
	}, true
}

// ExitPrice 是盯盘卖出的限价：买一减 N 个价位，不低于价格笼子下限和跌停价。没有买一时挂跌停价。
func ExitPrice(in *Input, p Params) float64 {
	q := in.Quote
	floor := 0.0
	_, down, limited, err := LimitPrices(in)
	if err == nil && limited {
		floor = down
	}
	if Continuous(in) {
		bench := ashare.CageBenchmark(true, q.Bid1, q.Ask1, q.Last, q.PrevClose)
		if cage, err := ashare.Cage(in.Order.Symbol, true, bench); err == nil && cage > floor {
			floor = cage
		}
	}
	if q.Bid1 <= 0 {
		if floor > 0 {
			return floor
		}
		return q.Last
	}
	price := math.Round((q.Bid1-float64(p.ExitSlipTicks)*ashare.Tick)*100) / 100
	if price < floor {
		price = floor
	}
	return price
}
