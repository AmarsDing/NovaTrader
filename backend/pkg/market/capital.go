package market

// Seat 标签，与 seat_tag.tag 一致。
const (
	SeatInstitution = "INSTITUTION"
	SeatHotMoney    = "HOT_MONEY"
	SeatQuant       = "QUANT"
	SeatNorth       = "NORTH"
)

// Flow 是一天的资金流向，金额单位元。
type Flow struct {
	MainNet      float64
	SuperNet     float64
	BigNet       float64
	MidNet       float64
	SmallNet     float64
	HasBreakdown bool // 为真表示 super/big/mid/small 分档明细已采集（区分真实 0 与未提供）
}

// FlowFactors 计算资金因子。flows 按日期升序，最后一个是当天；amount 是当天成交额。
func FlowFactors(amount float64, flows []Flow) Values {
	out := Values{}
	if len(flows) == 0 {
		return out
	}
	today := flows[len(flows)-1]
	out["main_net"] = today.MainNet
	if amount > 0 {
		out["main_net_ratio"] = today.MainNet / amount
	}
	hasDetail := today.HasBreakdown || today.SuperNet != 0 || today.BigNet != 0 || today.MidNet != 0 || today.SmallNet != 0
	if hasDetail {
		out["super_net"] = today.SuperNet
		out["big_net"] = today.BigNet
		out["mid_net"] = today.MidNet
		out["small_net"] = today.SmallNet
		if amount > 0 {
			superBig := today.SuperNet + today.BigNet
			out["super_big_ratio"] = superBig / amount
			out["super_net_ratio"] = today.SuperNet / amount
			out["small_net_ratio"] = today.SmallNet / amount
			// 主力-散户分歧度：(超大单 + 大单 - 小单) / 成交额；正值表示主力吸筹散户离场，负值表示主力派发散户接盘
			out["main_retail_divergence"] = (superBig - today.SmallNet) / amount
		}
	}
	start := len(flows) - 5
	if start < 0 {
		start = 0
	}
	var sum float64
	for _, f := range flows[start:] {
		sum += f.MainNet
	}
	out["main_net_5d"] = sum
	return out
}

// Seat 是龙虎榜上一个席位的买卖额。
type Seat struct {
	Name string
	Buy  float64
	Sell float64
}

// LhbFactors 计算龙虎榜因子。tags 为席位名 → 标签；没有标签的席位只计入 lhb_net。
func LhbFactors(seats []Seat, tags map[string]string) Values {
	out := Values{}
	if len(seats) == 0 {
		return out
	}
	var net, inst, quant, north float64
	hot := 0
	for _, s := range seats {
		n := s.Buy - s.Sell
		net += n
		switch tags[s.Name] {
		case SeatInstitution:
			inst += n
		case SeatQuant:
			quant += n
		case SeatNorth:
			north += n
		case SeatHotMoney:
			if n > 0 {
				hot++
			}
		}
	}
	out["lhb_net"] = net
	out["lhb_inst_net"] = inst
	out["lhb_quant_net"] = quant
	out["lhb_north_net"] = north
	out["lhb_hot_buyers"] = float64(hot)
	return out
}
