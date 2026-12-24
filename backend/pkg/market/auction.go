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
		_, bv := in.PreMatch.Bid1()
		_, av := in.PreMatch.Ask1()
		out["auction_unmatched"] = float64(bv - av)
	}
	limitUp := 0.0
	if in.UpLimit > 0 && open >= in.UpLimit-priceEps {
		limitUp = 1
	}
	out["auction_limit_up"] = limitUp
	return out
}

// AuctionMicroFactors 把集合竞价微结构分析结果中已取到的派生指标转成可落库因子键值对。
// 严格遵循「没取到 ≠ 0」：nil 指针不写入 map，避免落库伪 0。
func AuctionMicroFactors(a CallAuctionAnalysis) Values {
	out := Values{}
	if a.WithdrawTrapRatio != nil {
		out["withdraw_trap_ratio"] = *a.WithdrawTrapRatio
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
