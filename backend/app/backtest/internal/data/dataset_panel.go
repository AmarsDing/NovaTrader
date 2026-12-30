package data

import (
	"context"
	"fmt"
	"math"
	"time"

	"server/ent/marketdata"
	"server/pkg/backtest"
	"server/pkg/dataset"
	"server/pkg/tradecal"
)

const (
	// maxPanelBytes 是压缩后的上限。清单存 JSONB，单个字符串不能超过 256MB，base64 后约为原长的 4/3。
	maxPanelBytes = 160 << 20
	// maxPanelMinuteBars 限制分钟线读入内存的规模。
	maxPanelMinuteBars = 12_000_000
)

// freezePanel 把当前入库版本冻结成面板。历史回填的行情没有逐条发布时间证据，逐条留痕口径会把它们全部剔除，
// 导致回测没有数据；这里改用规则推断可得时间，并把由此带来的偏差写进报告警告。
func (s *Source) freezePanel(ctx context.Context, cfg backtest.Config, from, start, end, cutoff time.Time) (*dataset.Manifest, error) {
	mem := &backtest.Memory{Minute: map[string]map[string][]backtest.MinBar{}}
	var err error
	if mem.Days, err = s.TradingDays(ctx, start, end); err != nil {
		return nil, err
	}
	if mem.Daily, err = s.DailyBars(ctx, from, end); err != nil {
		return nil, err
	}
	if mem.NameMap, err = s.Names(ctx); err != nil {
		return nil, err
	}
	if mem.Lists, err = s.ListDates(ctx); err != nil {
		return nil, err
	}
	if mem.Delists, err = s.DelistDates(ctx); err != nil {
		return nil, err
	}
	if mem.Phase, err = s.Phases(ctx, from, end.AddDate(0, 0, 1)); err != nil {
		return nil, err
	}
	if mem.Seals, err = s.SealRatios(ctx, start, end); err != nil {
		return nil, err
	}
	info := dataset.PanelInfo{Dropped: map[string]int{}}
	cleanDaily(mem, cutoff, info.Dropped)
	if len(mem.Daily) == 0 {
		return nil, fmt.Errorf("dataset: %s 至 %s 没有日线，先在数据中心回填行情", from.Format("2006-01-02"), end.Format("2006-01-02"))
	}
	if cfg.Freq == backtest.Freq1m {
		n, err := s.client.MarketData.Query().Where(marketdata.Freq(backtest.Freq1m), marketdata.BarTimeGTE(start), marketdata.BarTimeLT(end.AddDate(0, 0, 1))).Count(ctx)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, fmt.Errorf("dataset: 区间内没有 1 分钟线，改用 1d 或先采集分钟行情")
		}
		if n > maxPanelMinuteBars {
			return nil, fmt.Errorf("dataset: 区间内有 %d 根分钟线，超过单次上限 %d，请缩短区间", n, maxPanelMinuteBars)
		}
		for _, d := range mem.Days {
			bars, err := s.allMinuteBars(ctx, d, cutoff)
			if err != nil {
				return nil, err
			}
			if !cutoff.Before(d.Add(15 * time.Hour)) {
				if err := s.checkMinuteTotals(ctx, d, nil, bars); err != nil {
					return nil, err
				}
			}
			stripNonTrades(bars)
			if len(bars) > 0 {
				mem.Minute[d.Format("2006-01-02")] = bars
			}
			for _, b := range bars {
				info.MinuteBars += len(b)
			}
		}
	}
	for _, b := range mem.Daily {
		info.DayBars += len(b)
	}
	info.Symbols = len(mem.Daily)
	info.Assumptions = panelAssumptions(mem, info.Dropped)
	mem.Remarks = info.Assumptions
	p, err := backtest.EncodePanel(mem)
	if err != nil {
		return nil, err
	}
	if len(p) > maxPanelBytes {
		return nil, fmt.Errorf("dataset: 数据快照 %dMB 超过上限 %dMB，请缩短区间", len(p)>>20, maxPanelBytes>>20)
	}
	return dataset.FreezePanel(dataset.Request{From: from, To: end.AddDate(0, 0, 1).Add(-time.Nanosecond), Cutoff: cutoff, Freq: cfg.Freq}, mem.Days, p, info)
}

// cleanDaily 剔除不能用于撮合的日线：价格关系不成立、成交量为负、截至 cutoff 尚未收盘的当日线、摘牌之后的行。
func cleanDaily(m *backtest.Memory, cutoff time.Time, dropped map[string]int) {
	for sym, bars := range m.Daily {
		kept := bars[:0]
		for _, b := range bars {
			delist, gone := m.Delists[sym]
			switch {
			case !validBar(b.Open, b.High, b.Low, b.Close) || b.Volume < 0 || b.Amount < 0:
				dropped["invalid_bar"]++
			case b.Day.Add(15 * time.Hour).After(cutoff):
				dropped["bar_not_completed"]++
			case gone && !b.Day.Before(delist):
				dropped["delisted"]++
			default:
				kept = append(kept, b)
			}
		}
		if len(kept) == 0 {
			delete(m.Daily, sym)
			continue
		}
		m.Daily[sym] = kept
	}
}

func validBar(open, high, low, cls float64) bool {
	const eps = 1e-9
	for _, v := range []float64{open, high, low, cls} {
		if !(v > 0) || math.IsInf(v, 0) {
			return false
		}
	}
	return low <= math.Min(open, cls)+eps && high >= math.Max(open, cls)-eps
}

func panelAssumptions(m *backtest.Memory, dropped map[string]int) []string {
	out := []string{"数据为当前入库版本的快照，不是逐条留痕的历史版本：日线按收盘后可见，复权因子、名称按当日盘前可见；事后修正过的数据会带入"}
	n := 0
	for sym := range m.Delists {
		if len(m.Daily[sym]) > 0 {
			n++
		}
	}
	if n == 0 {
		out = append(out, "股票池里没有已退市股票的行情，存在幸存者偏差，结果偏乐观")
	}
	total := 0
	for _, v := range dropped {
		total += v
	}
	if total > 0 {
		out = append(out, fmt.Sprintf("剔除 %d 条不可用日线（价格关系不成立、当日未收盘或摘牌之后）", total))
	}
	return out
}

func (s *Source) allMinuteBars(ctx context.Context, day, cutoff time.Time) (map[string][]backtest.MinBar, error) {
	var rows []barRow
	if err := s.client.MarketData.Query().
		Where(marketdata.Freq(backtest.Freq1m), marketdata.BarTimeGTE(day), marketdata.BarTimeLT(day.AddDate(0, 0, 1))).
		Order(marketdata.BySymbol(), marketdata.ByBarTime()).
		Select(barFields...).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	out := map[string][]backtest.MinBar{}
	for _, r := range rows {
		if r.BarTime.Add(time.Minute).After(cutoff) {
			continue
		}
		if r.nonTrade() {
			out[r.Symbol] = append(out[r.Symbol], backtest.MinBar{Time: r.BarTime.In(tradecal.Shanghai())})
			continue
		}
		if !r.ok() || !validBar(*r.Open, *r.High, *r.Low, *r.Close) || r.Volume == nil || r.Amount == nil || *r.Volume < 0 || *r.Amount < 0 {
			continue
		}
		out[r.Symbol] = append(out[r.Symbol], backtest.MinBar{
			Time: r.BarTime.In(tradecal.Shanghai()), Open: *r.Open, High: *r.High, Low: *r.Low, Close: *r.Close,
			Volume: val(r.Volume), Amount: val(r.Amount),
		})
	}
	for sym, bars := range out {
		if !continuousBars(day, bars, cutoff) {
			return nil, fmt.Errorf("%s %s 分钟断档，不能用于回测", sym, day.Format("2006-01-02"))
		}
	}
	return out, nil
}
