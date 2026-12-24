package market

import (
	"math"
	"testing"
)

// L1 竞价帧：买一价 = 卖一价 = 虚拟参考价，一档量 = 匹配量，二档量 = 未匹配量。
func aucFrame(hms string, px, match, unBid, unAsk float64) Snapshot {
	return Snapshot{Symbol: "600000.SH", Time: at(hms), PreClose: 10, Last: 10, Bid: lvl(px, match, 0, unBid), Ask: lvl(px, match, 0, unAsk)}
}

// 涨停价上 5000 万股虚假买单在 09:19 后撤掉，匹配量几乎没变。按买一量看不出来，按总需求看得一清二楚。
func TestAuctionSpoofWithdrawalDetected(t *testing.T) {
	a := AnalyzeCallAuction(CallAuctionMicroInput{Symbol: "x", PreClose: 10, UpLimit: 11, LimitRatio: 0.1, Snapshots: []Snapshot{
		aucFrame("09:16:00", 10.8, 100000, 5e7, 0), aucFrame("09:19:30", 10.8, 200000, 5e7, 0),
		aucFrame("09:20:05", 10.8, 210000, 1000, 0), aucFrame("09:24:50", 10.8, 300000, 1000, 0),
	}})
	if a.WithdrawTrapRatio == nil || *a.WithdrawTrapRatio < 0.99 || a.Classification != AuctionFakeSpoofTrap {
		t.Fatalf("%v %s", a.WithdrawTrapRatio, a.Classification)
	}
	if a.AuctionUnmatched == nil || *a.AuctionUnmatched != 1000 {
		t.Fatalf("unmatched %v", a.AuctionUnmatched)
	}
}

// 买盘增强把参考价推高，匹配量随之下降。这不是撤单。
func TestAuctionPriceRiseIsNotWithdrawal(t *testing.T) {
	a := AnalyzeCallAuction(CallAuctionMicroInput{Symbol: "x", PreClose: 10, UpLimit: 11, LimitRatio: 0.1, Snapshots: []Snapshot{
		aucFrame("09:16:00", 10, 1e6, 0, 0), aucFrame("09:20:05", 10.2, 4e5, 3e6, 0), aucFrame("09:24:50", 10.3, 9e5, 3e6, 0),
	}})
	if *a.WithdrawTrapRatio != 0 || a.Classification == AuctionFakeSpoofTrap {
		t.Fatalf("%v %s %v", *a.WithdrawTrapRatio, a.Classification, a.Reasons)
	}
	if a.TodayGap == nil || *a.TodayGap != 3 {
		t.Fatalf("虚拟涨幅应取参考价：%v", a.TodayGap)
	}
}

func TestAuctionUnmatchedFactor(t *testing.T) {
	pre := aucFrame("09:24:57", 10.5, 200000, 300000, 0)
	v := AuctionFactors(AuctionInput{Open: Snapshot{PreClose: 10, Open: 10.5, Volume: 200000, Amount: 2.1e6}, PreMatch: &pre, FloatShare: 1e8})
	if v["auction_unmatched"] != 300000 || v["auction_unmatched_buy_mv"] != 0.003 {
		t.Fatalf("%v", v)
	}
	none := Snapshot{}
	if _, ok := AuctionFactors(AuctionInput{PreMatch: &none})["auction_unmatched"]; ok {
		t.Fatal("没有盘口时不应给 0")
	}
}

// 10 送 10 当天，昨日收盘 20、今日昨收 10、开 10.5：高开 5%，不是低开 47.5%。
func TestAuctionGapOnExRightsDay(t *testing.T) {
	a := AnalyzeCallAuction(CallAuctionMicroInput{Symbol: "x", PreClose: 20, UpLimit: 22, LimitRatio: 0.1, PrevConsecutive: 1,
		OpenSnapshot: &Snapshot{Time: at("09:25:03"), PreClose: 10, Open: 11, Amount: 1e7}})
	if math.Abs(*a.TodayGap-10) > 1e-9 || !a.LimitUp {
		t.Fatalf("gap=%v limitUp=%v", *a.TodayGap, a.LimitUp)
	}
}
