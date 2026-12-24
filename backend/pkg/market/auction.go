package market

// AuctionInput 是一只股票的竞价数据。
type AuctionInput struct {
	Open       Snapshot  // 09:25 撮合后的第一条快照
	PreMatch   *Snapshot // 09:20～09:25 最后一条快照，可为空
	MA5Volume  float64   // 前 5 日日均成交量，股
	FloatShare int64
	PrevAmount float64 // 昨日成交额，元
	UpLimit    float64 // 今日涨停价，0 表示无限制
}

// AuctionFactors 计算竞价因子，键见 M02 设计文档 7 节。
func AuctionFactors(in AuctionInput) Values {
	out := Values{}
	s := in.Open
	open := s.Open
	if open <= 0 {
		open = s.Last
	}
	if s.PreClose > 0 && open > 0 {
		out["auction_pct"] = (open - s.PreClose) / s.PreClose * 100
	}
	out["auction_amount"] = s.Amount
	if in.MA5Volume > 0 {
		out["auction_vol_ratio"] = float64(s.Volume) / (in.MA5Volume / BarsPerDay)
	}
	if in.FloatShare > 0 {
		out["auction_turnover"] = float64(s.Volume) / float64(in.FloatShare) * 100
	}
	if in.PrevAmount > 0 {
		out["auction_amount_prev"] = s.Amount / in.PrevAmount * 100
	}
	if in.PreMatch != nil {
		if v, ok := unmatchedVolume(*in.PreMatch); ok {
			out["auction_unmatched"] = v
			if in.FloatShare > 0 && v >= 0 {
				// 策略侧读的键：未匹配买单占流通股本的比例（与占流通市值相同），小数。
				out["auction_unmatched_buy_mv"] = v / float64(in.FloatShare)
			}
		}
	}
	limitUp := 0.0
	if in.UpLimit > 0 && open >= in.UpLimit-priceEps {
		limitUp = 1
	}
	out["auction_limit_up"] = limitUp
	return out
}

// unmatchedVolume 是虚拟未匹配净买量（买 − 卖），股。竞价帧的买一量与卖一量都等于匹配量，
// 直接相减恒为 0，真正的未匹配量在买二、卖二。只有一边有申报时，那一边的全部申报都未匹配。
func unmatchedVolume(s Snapshot) (float64, bool) {
	if b, ok := ParseAuctionBook(s); ok {
		return b.UnmatchedBid - b.UnmatchedAsk, true
	}
	_, bv := s.Bid1()
	_, av := s.Ask1()
	if bv <= 0 && av <= 0 {
		return 0, false
	}
	return float64(bv - av), true
}

// auctionWithdrawal 比较 09:20 前后同一只股票的买方需求与卖方供给，返回撤单率下界（0..1）。
//
// 只看买一量会两头出错：撤掉的虚假买单挂在未匹配量里，匹配量几乎不变，抓不到；
// 而参考价上移时匹配量自然变小，又会被误报。这里用需求曲线的单调性：
// 参考价没有上移，买方需求却变少，差额只能来自撤单；参考价上移造成的减少不可归因，不计。
// 卖方同理，只比较参考价没有下移的帧。
func auctionWithdrawal(before []Snapshot, after Snapshot) (bid, ask *float64) {
	ret, ok := ParseAuctionBook(after)
	if !ok {
		return nil, nil
	}
	var peakBid, peakAsk float64
	seen := false
	for _, s := range before {
		b, ok := ParseAuctionBook(s)
		if !ok {
			continue
		}
		seen = true
		if b.Price >= ret.Price-priceEps && b.BidDemand() > peakBid {
			peakBid = b.BidDemand()
		}
		if b.Price <= ret.Price+priceEps && b.AskSupply() > peakAsk {
			peakAsk = b.AskSupply()
		}
	}
	if !seen {
		return nil, nil
	}
	drop := func(peak, now float64) *float64 {
		if peak <= 0 {
			return floatPtr(0, 4)
		}
		return floatPtr(clamp((peak-now)/peak, 0, 1), 4)
	}
	return drop(peakBid, ret.BidDemand()), drop(peakAsk, ret.AskSupply())
}

// AuctionMicroFactors 把集合竞价微结构分析结果中已取到的派生指标转成可落库因子键值对。
// 严格遵循「没取到 ≠ 0」：nil 指针不写入 map，避免落库伪 0。
func AuctionMicroFactors(a CallAuctionAnalysis) Values {
	out := Values{}
	if a.WithdrawTrapRatio != nil {
		out["withdraw_trap_ratio"] = *a.WithdrawTrapRatio
		out["auction_withdraw_ratio"] = *a.WithdrawTrapRatio // pkg/rules 使用的键名
	}
	if a.BidDepthWithdrawRatio != nil {
		out["bid_depth_withdraw_ratio"] = *a.BidDepthWithdrawRatio
	}
	if a.AskWithdrawRatio != nil {
		out["ask_withdraw_ratio"] = *a.AskWithdrawRatio
	}
	if a.IndicativeGapDrop != nil {
		out["indicative_gap_drop"] = *a.IndicativeGapDrop
	}
	if a.RampSlope != nil {
		out["ramp_slope"] = *a.RampSlope
	}
	if a.GapSurprise != nil {
		out["gap_surprise"] = *a.GapSurprise
	}
	if a.WeakToStrongScore != nil {
		out["weak_to_strong_score"] = *a.WeakToStrongScore
	}
	return out
}
