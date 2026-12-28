package market

// Seat 标签，与 seat_tag.tag 一致。
const (
	SeatInstitution = "INSTITUTION"
	SeatHotMoney    = "HOT_MONEY"
	SeatQuant       = "QUANT"
	SeatNorth       = "NORTH"
)

// Flow 是一天的资金流向，金额单位元。没取到的列为 nil。
type Flow struct {
	MainNet  *float64
	SuperNet *float64
	BigNet   *float64
	MidNet   *float64
	SmallNet *float64
	Source   string // 数据源。各源的大小单分档口径不同，不同源的行不能相加或相减
}

// FlowFactors 计算资金因子。flows 按日期升序，最后一个是当天；amount 是当天成交额。
// 近 5 日累计只在窗口内全部同源且都有值时给出：换源当天混加两种口径，差额不是资金变化。
func FlowFactors(amount float64, flows []Flow) Values {
	out := Values{}
	if len(flows) == 0 {
		return out
	}
	today := flows[len(flows)-1]
	set := func(key string, v *float64, ratio string) {
		if v == nil {
			return
		}
		out[key] = *v
		if ratio != "" && amount > 0 {
			out[ratio] = *v / amount
		}
	}
	set("main_net", today.MainNet, "main_net_ratio")
	set("super_net", today.SuperNet, "super_net_ratio")
	set("big_net", today.BigNet, "")
	set("mid_net", today.MidNet, "")
	set("small_net", today.SmallNet, "small_net_ratio")
	if amount > 0 && today.SuperNet != nil && today.BigNet != nil {
		superBig := *today.SuperNet + *today.BigNet
		out["super_big_ratio"] = superBig / amount
		if today.SmallNet != nil {
			// 主力-散户分歧度：(超大单 + 大单 - 小单) / 成交额；正值表示主力吸筹散户离场，负值表示主力派发散户接盘
			out["main_retail_divergence"] = (superBig - *today.SmallNet) / amount
		}
	}
	start := len(flows) - 5
	if start < 0 {
		start = 0
	}
	var sum float64
	for _, f := range flows[start:] {
		if f.MainNet == nil || f.Source != today.Source {
			return out
		}
		sum += *f.MainNet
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
