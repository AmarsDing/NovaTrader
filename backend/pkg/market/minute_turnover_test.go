package market

import (
	"math"
	"testing"
	"time"
)

func TestAmountInRangeInclusiveYuanBoundary(t *testing.T) {
	for _, tc := range []struct {
		shares int64
		price  float64
		yuan   float64
	}{
		{1900, 1.07, 2033},
		{100, 4.10, 410},
		{12_450_000_000, 20.01, 249_124_500_000},
	} {
		for _, sign := range []float64{-1, 1} {
			if !amountInRange(tc.shares, tc.yuan+sign, tc.price, tc.price) {
				t.Errorf("整元边界被误拒 %+v %+.2f", tc, sign)
			}
			if amountInRange(tc.shares, tc.yuan+sign*1.01, tc.price, tc.price) {
				t.Errorf("超出一分钱未被隔离 %+v %+.2f", tc, sign*1.01)
			}
		}
	}
	if amountInRange(1900, 2032, math.NaN(), 1.07) || amountInRange(1900, math.Inf(1), 1.07, 1.07) {
		t.Fatal("非有限金额或价格不得参与量额校验")
	}
}

// 920001.BJ 的历史累计量额端点。帧内时刻及来源用于重放切源场景。
func TestMinuteImpossibleRangeQuarantined(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{})
	s := Snapshot{Symbol: "920001.BJ", Source: "sina", Time: at("13:02:59"), Open: 8.64,
		High: 8.82, Low: 8.59, Last: 8.80, Volume: 596891, Amount: 5196976.36}
	e.Process([]Snapshot{s}, s.Time)
	s.Time, s.Volume, s.Amount, s.Last, s.Source = at("13:03:59"), 600500, 5228970, 8.74, "tencent"
	e.Process([]Snapshot{s}, s.Time)
	s.Time, s.Volume, s.Amount = at("13:04:59"), 601500, 5237710
	up := e.Process([]Snapshot{s}, s.Time)
	if len(up.Bars) != 0 || len(up.RejectedMinutes) != 1 || up.RejectedMinutes[0].Bar.Volume != 3609 {
		t.Fatalf("高于当日最高成交价的分钟漏过校验 %+v", up)
	}
	b := e.Flush(at("13:05:06"))
	if len(b) != 1 || b[0].Volume != 1000 || b[0].Amount != 8740 {
		t.Fatalf("上一分钟污染下一分钟 %+v", b)
	}
	s.Time, s.Volume, s.Amount, s.Last, s.Source = at("13:05:59"), 603047, 5250822.42, 8.75, "sina"
	e.Process([]Snapshot{s}, s.Time)
	f := e.FlushUpdate(at("13:06:06"))
	if len(f.Bars) != 0 || len(f.RejectedMinutes) != 1 || f.RejectedMinutes[0].Bar.Volume != 1547 {
		t.Fatalf("低于当日最低成交价的分钟漏过校验 %+v", f)
	}
	s.Time = at("15:00:00")
	e.Process([]Snapshot{s}, s.Time)
	daily, _ := e.CloseDay()
	if len(daily) != 1 || daily[0].Volume != s.Volume || daily[0].Amount != s.Amount || daily[0].Incomplete {
		t.Fatalf("隔离不能修改日累计 %+v", daily)
	}
}

func TestCallAuctionFirstTradeAfterFlatQuote(t *testing.T) {
	for _, late := range []bool{true, false} {
		e := NewEngine(engineDay(), EngineConfig{})
		s := Snapshot{Symbol: "920055.BJ", Time: at("14:58:59"), Source: "sina", Open: 24.88, High: 24.88, Low: 24.07, Last: 24.27, Volume: 190549, Amount: 4665354.75}
		e.Process([]Snapshot{s}, s.Time)
		s.Time = at("14:59:59")
		e.Process([]Snapshot{s}, s.Time)
		if late {
			e.Flush(at("15:01:00"))
		}
		s.Time, s.Volume, s.Amount, s.Last = at("15:00:00"), 190649, 4667804.75, 24.5
		b := e.Process([]Snapshot{s}, s.Time.Add(time.Minute)).Bars
		b = append(b, e.Flush(at("15:01:00"))...)
		if len(b) != 1 || b[0].Open != 24.5 || b[0].Low != 24.5 || b[0].High != 24.5 || b[0].Close != 24.5 || b[0].Volume != 100 || b[0].Amount != 2450 {
			t.Fatalf("late=%t 竞价混入前一分钟报价 %+v", late, b)
		}
	}
}
