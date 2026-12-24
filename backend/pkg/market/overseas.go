package market

import (
	"sort"
	"time"
)

// Quote 是一条外围收盘。TradeDate 为当地交易日。Close 为源端收盘价（可空——
// 部分源只报涨跌幅）；PctChg 为源端涨跌幅%（可空——M01 上游对汇率取不到即缺键，
// T12c 落 NULL，不再写 0 冒充）。涨跌幅应以 Close 相邻两日实算；PctChg 仅作
// 源端附带数据，nil 即缺失，消费侧不得按 0 继承。
type Quote struct {
	Code      string
	TradeDate time.Time
	Close     *float64
	PctChg    *float64
	AsOf      time.Time
}

// Mapping 是外围标的到板块的映射。
type Mapping struct {
	Asset  string
	Sector string
	Weight float64
}

// Impulse 计算板块外围冲击：Σ 权重 × 涨跌幅%。
// 每个标的取 TradeDate 不早于 A 股上一交易日、且 AsOf 早于 cutoff 的全部交易日，按复利合并：
// 平时只有一天；长假休市期间外盘走了好几天，只取最后一天会漏掉大部分涨跌。
// 其中任何一天既无涨跌幅又推不出来，该标的整体缺失，不拿残缺的累计冒充。
func Impulse(quotes []Quote, mappings []Mapping, prevTradeDay, cutoff time.Time) map[string]float64 {
	floor := dateOf(prevTradeDay)
	byCode := map[string]map[time.Time]Quote{}
	for _, q := range quotes {
		if !q.AsOf.Before(cutoff) {
			continue
		}
		days := byCode[q.Code]
		if days == nil {
			days = map[time.Time]Quote{}
			byCode[q.Code] = days
		}
		d := dateOf(q.TradeDate)
		if cur, ok := days[d]; !ok || q.AsOf.After(cur.AsOf) {
			days[d] = q
		}
	}
	out := map[string]float64{}
	for _, m := range mappings {
		if pct, ok := cumulativePct(byCode[m.Asset], floor); ok {
			out[m.Sector] += m.Weight * pct
		}
	}
	return out
}

func cumulativePct(days map[time.Time]Quote, floor time.Time) (float64, bool) {
	order := make([]time.Time, 0, len(days))
	for d := range days {
		order = append(order, d)
	}
	sort.Slice(order, func(i, j int) bool { return order[i].Before(order[j]) })
	var pcts []float64
	for i, d := range order {
		if d.Before(floor) {
			continue
		}
		q := days[d]
		switch {
		case q.PctChg != nil:
			pcts = append(pcts, *q.PctChg)
		case i > 0 && q.Close != nil && *q.Close > 0 && days[order[i-1]].Close != nil && *days[order[i-1]].Close > 0:
			pcts = append(pcts, (*q.Close / *days[order[i-1]].Close - 1)*100)
		default:
			return 0, false // 没取到，不以 0 冒充
		}
	}
	switch len(pcts) {
	case 0:
		return 0, false
	case 1:
		return pcts[0], true
	}
	cum := 1.0
	for _, p := range pcts {
		cum *= 1 + p/100
	}
	return (cum - 1) * 100, true
}
