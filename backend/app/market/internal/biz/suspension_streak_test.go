package biz

import (
	"context"
	"fmt"
	"testing"
	"time"

	"server/pkg/market"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

type streakRepo struct {
	*fakeRepo
	byDay map[string]map[string]int
}

func (r *streakRepo) SealedOn(_ context.Context, day time.Time) (map[string]int, error) {
	return r.byDay[day.Format("0102")], nil
}

// 周五 3 连板后停牌周一、周二，周三复牌再封板应为 4 连板；停牌前没封板的仍是首板。
func TestStreakContinuesAcrossSuspension(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 16, 0, 0, 0, 0, sh)
	last := map[string]int{"600000.SH": 5, "600001.SH": 5, "600002.SH": 1} // 距 day 的自然日数：5=上周五，1=昨日
	for i := 10; i < 20; i++ {
		last[fmt.Sprintf("6000%d.SH", i)] = 1
	}
	base := &fakeRepo{hist: map[string][]market.DayBar{}, factors: map[string][]market.FactorRow{}, boards: map[string]market.LimitBoard{}}
	for sym, back := range last {
		base.stocks = append(base.stocks, market.StockInfo{Symbol: sym, Name: sym, FloatShare: 1e9, ListDate: day.AddDate(-10, 0, 0)})
		for i := 30; i >= 1; i-- {
			b := market.DayBar{Symbol: sym, Time: day.AddDate(0, 0, -i), Open: 10, High: 10, Low: 10, Close: 10, PreClose: 10, Volume: 1e6, Amount: 1e7, Adj: 1}
			if i < back {
				b.Volume, b.Amount = 0, 0 // 有的源给停牌日补 0 量行
			}
			base.hist[sym] = append(base.hist[sym], b)
		}
	}
	repo := &streakRepo{fakeRepo: base, byDay: map[string]map[string]int{
		"0911": {"600000.SH": 3, "600002.SH": 7}, // 600002 之后有成交，周五的板不再算
		"0915": {},
	}}
	uc := NewUsecase(repo, &fakeSnaps{}, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)
	if err := uc.Warmup(context.Background(), day.Add(8*time.Hour+40*time.Minute)); err != nil {
		t.Fatal(err)
	}
	for sym, want := range map[string]int{"600000.SH": 3, "600001.SH": 0, "600002.SH": 0} {
		if info, _ := uc.Engine().StockInfoOf(sym); info.PrevConsecutive != want {
			t.Fatalf("%s prev = %d, want %d", sym, info.PrevConsecutive, want)
		}
	}
	at := day.Add(9*time.Hour + 32*time.Minute)
	seal := market.Snapshot{Symbol: "600000.SH", Time: at, AsOf: at, PreClose: 10, Open: 10.5, High: 11, Low: 10.4, Last: 11, Volume: 1e5, Amount: 1.1e6, Bid: [][2]float64{{11, 5e5}}}
	uc.Engine().Process([]market.Snapshot{seal}, at)
	boards := uc.Engine().Boards()
	if len(boards) != 1 || boards[0].Consecutive != 4 {
		t.Fatalf("boards = %+v", boards)
	}
	if s := uc.Engine().Sentiment(at); s.ProfitSample != 0 {
		t.Fatalf("停牌前的涨停进了「昨日涨停」样本: %+v", s)
	}

	// 昨日日线没采全：分不清停牌和漏采，不接续
	for sym := range base.hist {
		if sym != "600002.SH" {
			base.hist[sym] = base.hist[sym][:26]
		}
	}
	got, err := uc.streaksBeforeSuspension(context.Background(), base.hist, day.AddDate(0, 0, -1))
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
}
