// Package market 是 M02 的纯计算部分：1 分钟 K 线、指标、涨停生态、情绪、板块、资金、外围、竞价。
// 不读库、不连网，实盘服务和 M07 回测共用同一份实现。口径见 doc/开发文档/M02-行情与因子。
package market

import (
	"encoding/json"
	"fmt"
	"time"
)

// SnapshotKey 是 datahub 写最新快照的 Redis Hash。field 为证券代码。
const SnapshotKey = "snap:latest"

// Snapshot 是 M01 写入的单只股票快照。Volume（股）和 Amount（元）是当日累计值。
// Bid、Ask 每档为 [价格, 股数]。
type Snapshot struct {
	Symbol   string       `json:"symbol"`
	Time     time.Time    `json:"time"`
	AsOf     time.Time    `json:"as_of"`
	Source   string       `json:"source"`
	Stale    bool         `json:"stale"`
	PreClose float64      `json:"pre_close"`
	Open     float64      `json:"open"`
	High     float64      `json:"high"`
	Low      float64      `json:"low"`
	Last     float64      `json:"last"`
	Volume   int64        `json:"volume"`
	Amount   float64      `json:"amount"`
	Bid      [][2]float64 `json:"bid"`
	Ask      [][2]float64 `json:"ask"`
}

// ParseSnapshot 解析一条快照。缺代码或时间的快照无法归入 K 线，直接拒绝。
func ParseSnapshot(b []byte) (Snapshot, error) {
	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		return Snapshot{}, fmt.Errorf("market: snapshot: %w", err)
	}
	if s.Symbol == "" || s.Time.IsZero() {
		return Snapshot{}, fmt.Errorf("market: snapshot missing symbol or time")
	}
	return s, nil
}

// Bid1 返回买一价和买一量。没有买盘时量为 0。
func (s Snapshot) Bid1() (float64, int64) { return level(s.Bid) }

// Ask1 返回卖一价和卖一量。没有卖盘时量为 0。
func (s Snapshot) Ask1() (float64, int64) { return level(s.Ask) }

func level(book [][2]float64) (float64, int64) {
	if len(book) == 0 {
		return 0, 0
	}
	return book[0][0], int64(book[0][1])
}

// FreshnessTime 返回行情和写入时间中较早的一个。写入新批次不能更新源行情的年龄。
// 源时间缺失时返回零值；没有写入时间的旧格式快照仍使用其源时间。
func (s Snapshot) FreshnessTime() time.Time {
	if s.Time.IsZero() {
		return time.Time{}
	}
	if !s.AsOf.IsZero() && s.AsOf.Before(s.Time) {
		return s.AsOf
	}
	return s.Time
}

// Expired 判断快照是否不能用于计算。源行情时间和写入时间都须有效，
// 未成交/停牌的旧价可供展示，但不能通过刷新 AsOf 获得新的计算或交易资格。
func (s Snapshot) Expired(now time.Time, maxAge time.Duration) bool {
	if s.Stale || s.Time.IsZero() {
		return true
	}
	if s.Time.After(now.Add(time.Minute)) || s.AsOf.After(now.Add(time.Minute)) {
		return true
	}
	if maxAge <= 0 {
		return false
	}
	return now.Sub(s.FreshnessTime()) > maxAge
}

// tradingSpans 是快照会持续刷新的时段（当日零点起的秒数）：开盘竞价、上午、下午（含收盘竞价）。
// 09:25–09:30、午休、15:00 以后交易所不再发布新行情，快照时间停在边界上是正常的，不是断流。
var tradingSpans = [][2]int{
	{9*3600 + 15*60, 9*3600 + 25*60},
	{9*3600 + 30*60, 11*3600 + 30*60},
	{13 * 3600, 15 * 3600},
}

// sessionAge 返回 from 到 to 之间经过的交易时间。两者不同日时退回自然时长。
func sessionAge(from, to time.Time) time.Duration {
	if !to.After(from) {
		return 0
	}
	if !sameDay(from, to) {
		return to.Sub(from)
	}
	day := dateOf(to)
	a, b := from.Sub(day), to.Sub(day)
	var sum time.Duration
	for _, sp := range tradingSpans {
		lo, hi := time.Duration(sp[0])*time.Second, time.Duration(sp[1])*time.Second
		if a > lo {
			lo = a
		}
		if b < hi {
			hi = b
		}
		if hi > lo {
			sum += hi - lo
		}
	}
	return sum
}

// finalFrameTolerance：休市后重新拉到的快照，源时间距休市时刻在此以内就视为终态。
const finalFrameTolerance = 5 * time.Minute

// inBreak 判断 t 是否处于当日的休市间隙，并返回刚结束的那个时段的结束时刻。
func inBreak(t time.Time) (time.Time, bool) {
	day := dateOf(t)
	off := t.Sub(day)
	for i := len(tradingSpans) - 1; i >= 0; i-- {
		end := time.Duration(tradingSpans[i][1]) * time.Second
		if off >= end {
			next := 24 * time.Hour
			if i+1 < len(tradingSpans) {
				next = time.Duration(tradingSpans[i+1][0]) * time.Second
			}
			return day.Add(end), off < next
		}
	}
	return time.Time{}, false
}

// ExpiredInSession 与 Expired 相同，但年龄按交易时间计。用自然时间计会把午休和收盘后的整个截面
// 都判成过期：11:31 检查点与 15:05 定稿永远 stale，收盘价晚到十几秒就被丢掉。
// 休市后重新拉到、且源时间贴近休市时刻的快照就是终态，不再要求源时间继续前进。
// 只用于截面计算；下单前的新鲜度检查仍用 Expired。
func (s Snapshot) ExpiredInSession(now time.Time, maxAge time.Duration) bool {
	if s.Expired(now, 0) {
		return true
	}
	if maxAge <= 0 {
		return false
	}
	if end, ok := inBreak(now); ok && sameDay(s.Time, now) && !s.AsOf.Before(end) && end.Sub(s.Time) <= finalFrameTolerance {
		return false
	}
	return sessionAge(s.FreshnessTime(), now) > maxAge
}

// AuctionBook 是集合竞价阶段的盘口。
type AuctionBook struct {
	Price        float64 // 虚拟参考价
	Matched      float64 // 虚拟匹配量，股
	UnmatchedBid float64 // 虚拟未匹配买量，股
	UnmatchedAsk float64
}

// BidDemand 是虚拟参考价上的买方总申报量。
func (b AuctionBook) BidDemand() float64 { return b.Matched + b.UnmatchedBid }

// AskSupply 是虚拟参考价上的卖方总申报量。
func (b AuctionBook) AskSupply() float64 { return b.Matched + b.UnmatchedAsk }

// ParseAuctionBook 识别集合竞价帧。沪深 L1 在集合竞价期间买一价 = 卖一价 = 虚拟参考价，买一量 = 卖一量 = 虚拟匹配量，
// 未匹配量放在买二或卖二（价格为 0）。连续竞价的盘口不可能锁定，因此买一价等于卖一价就是竞价帧。
func ParseAuctionBook(s Snapshot) (AuctionBook, bool) {
	bp, bv := s.Bid1()
	ap, av := s.Ask1()
	if bp <= 0 || ap <= 0 || bv <= 0 || av <= 0 || bp < ap-priceEps || bp > ap+priceEps {
		return AuctionBook{}, false
	}
	m := float64(bv)
	if av < bv {
		m = float64(av)
	}
	b := AuctionBook{Price: bp, Matched: m}
	// 个别源把未匹配量并进买一/卖一，此时两边一量不等，差额就是未匹配量。
	b.UnmatchedBid, b.UnmatchedAsk = float64(bv)-m, float64(av)-m
	if len(s.Bid) > 1 && s.Bid[1][0] <= 0 && s.Bid[1][1] > 0 {
		b.UnmatchedBid += s.Bid[1][1]
	}
	if len(s.Ask) > 1 && s.Ask[1][0] <= 0 && s.Ask[1][1] > 0 {
		b.UnmatchedAsk += s.Ask[1][1]
	}
	return b, true
}

// inClosingAuction 判断是否处于 14:57–15:00 收盘集合竞价。沪、深、北三市时段相同。
func inClosingAuction(t time.Time) bool {
	sec := shanghaiSecOfDay(t)
	return sec >= 14*3600+57*60 && sec < 15*3600
}
