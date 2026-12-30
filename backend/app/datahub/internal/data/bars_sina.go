package data

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"

	"server/app/datahub/internal/biz"
	"server/pkg/ashare"
	"server/pkg/market"
	"server/pkg/tradecal"
)

// DailyBars 只能读取已经收盘的当日，不用当前快照回答历史请求。
// 收盘后分小批取数，避免长 URL 整批超时。盘中的 Snapshot 保持原有节奏。
func (s *Sina) DailyBars(ctx context.Context, q biz.BarQuery) (biz.BarBatch, error) {
	now := time.Now().In(shanghaiLoc())
	d := day(now)
	if now.Before(d.Add(15*time.Hour+30*time.Minute)) || ymd(q.Start) != ymd(d) || ymd(q.End) != ymd(d) || ymd(q.Expect) != ymd(d) {
		return biz.BarBatch{}, biz.ErrUnsupported
	}
	if ok, err := tradecal.Default.Open(d); err != nil || !ok {
		return biz.BarBatch{}, biz.ErrUnsupported
	}
	list, err := symbols(ctx, q.Symbols, s.all, biz.SourceSina)
	if err != nil {
		return biz.BarBatch{}, err
	}
	snaps, err := batchQuotes(ctx, list, 70, s.fetch)
	if err != nil {
		return biz.BarBatch{}, err
	}
	wanted := make(map[string]bool)
	for _, sym := range list {
		if ashare.IsAStock(sym) {
			wanted[sym] = true
		}
	}
	var out []biz.Bar
	seen := make(map[string]bool)
	for _, p := range snaps {
		if !wanted[p.Symbol] {
			continue
		}
		if seen[p.Symbol] || p.Time.Before(d.Add(15*time.Hour)) || p.Time.After(now.Add(time.Minute)) || p.PreClose <= 0 || math.IsNaN(p.PreClose) || math.IsInf(p.PreClose, 0) || !market.ValidTradedBar([]float64{p.Open, p.High, p.Low, p.Last, float64(p.Volume), p.Amount}) {
			return biz.BarBatch{}, fmt.Errorf("收盘快照无效 %s", p.Symbol)
		}
		seen[p.Symbol] = true
		b := biz.Bar{Symbol: p.Symbol, Time: d, Freq: "1d", Open: p.Open, High: p.High, Low: p.Low, Close: p.Last, PreClose: &p.PreClose, Volume: p.Volume, Amount: p.Amount}
		b.AvailableAt = &p.Time
		b.Evidence = "sina:hq:close"
		out = append(out, b)
	}
	if len(out) == 0 || len(out) != len(wanted) {
		return biz.BarBatch{}, fmt.Errorf("收盘覆盖不全 %d/%d", len(out), len(wanted))
	}
	return biz.BarBatch{Bars: out, LastDate: ymd(d), Expect: ymd(d)}, nil
}

type sinaRow struct {
	Day, Open, High, Low, Close, Volume, Amount string
}

// ParseSinaSession 将供应商的分钟终点换算为系统使用的开始时刻，同时检查整日量价。
func ParseSinaSession(raw []byte, ref biz.Bar) ([]biz.Bar, error) {
	var response struct {
		Result struct {
			Status struct{ Code int }
			Data   []sinaRow
		}
	}
	if err := json.Unmarshal(raw, &response); err != nil || response.Result.Status.Code != 0 {
		return nil, fmt.Errorf("分钟回包无效")
	}
	var bars []biz.Bar
	var evidence [][]float64
	for _, r := range response.Result.Data {
		stamp, err := time.ParseInLocation(time.DateTime, r.Day, shanghaiLoc())
		if err != nil {
			return nil, err
		}
		if !day(stamp).Equal(ref.Time) {
			continue
		}
		at := stamp.Add(-time.Minute)
		slot, ok := market.Slot(at)
		if !ok || !slot.Equal(at) || !day(slot).Equal(ref.Time) {
			return nil, fmt.Errorf("非交易时点 %s", r.Day)
		}
		v, err := strconv.ParseInt(r.Volume, 10, 64)
		if err != nil {
			return nil, err
		}
		b := biz.Bar{Symbol: ref.Symbol, Time: slot, Freq: "1m", Open: pf(r.Open), High: pf(r.High), Low: pf(r.Low), Close: pf(r.Close), Volume: v, Amount: pf(r.Amount)}
		b.AvailableAt = ref.AvailableAt
		b.Evidence = "sina:1m+hq:close"
		bars = append(bars, b)
		evidence = append(evidence, []float64{float64(market.SlotIndex(slot) - 1), b.Open, b.High, b.Low, b.Close, float64(v), b.Amount})
	}
	if err := market.CheckSession([]float64{ref.Open, ref.High, ref.Low, ref.Close, float64(ref.Volume), ref.Amount}, evidence); err != nil {
		return nil, err
	}
	return bars, nil
}
func fiveMinuteBars(bars []biz.Bar) []biz.Bar {
	var out []biz.Bar
	for _, b := range bars {
		at := b.Time.Truncate(5 * time.Minute)
		if len(out) == 0 || !out[len(out)-1].Time.Equal(at) {
			b.Freq = "5m"
			b.Time = at
			out = append(out, b)
			continue
		}
		last := &out[len(out)-1]
		last.High = math.Max(last.High, b.High)
		last.Low = math.Min(last.Low, b.Low)
		last.Close = b.Close
		last.Volume += b.Volume
		last.Amount += b.Amount
	}
	return out
}

// MinuteBars 只返回能独立与收盘值核平的证券。失败的证券交由覆盖率检查处理，不能把近似手数扩成股数。
func (s *Sina) MinuteBars(ctx context.Context, q biz.BarQuery) (biz.BarBatch, error) {
	if len(q.Symbols) == 0 || len(q.Symbols) > 200 || q.Freq != "1m" && q.Freq != "5m" {
		return biz.BarBatch{}, biz.ErrUnsupported
	}
	daily, err := s.DailyBars(ctx, q)
	if err != nil {
		return biz.BarBatch{}, err
	}
	parts := make([][]biz.Bar, len(daily.Bars))
	errs := make([]error, len(parts))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, b := range daily.Bars {
		if err := ctx.Err(); err != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			code, ok := lowerCode(b.Symbol)
			if !ok {
				errs[i] = fmt.Errorf("代码无效")
				return
			}
			raw, err := s.hc.get(ctx, "https://quotes.sina.cn/cn/api/openapi.php/CN_MarketDataService.getKLineData?symbol="+code+"&scale=1&ma=no&datalen=480")
			if err != nil {
				errs[i] = err
				return
			}
			bars, err := ParseSinaSession(raw, b)
			if err != nil {
				errs[i] = err
				return
			}
			if q.Freq == "5m" {
				bars = fiveMinuteBars(bars)
			}
			parts[i] = bars
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return biz.BarBatch{}, err
	}
	out := biz.BarBatch{LastDate: daily.LastDate, Expect: daily.Expect}
	for _, part := range parts {
		out.Bars = append(out.Bars, part...)
	}
	if len(out.Bars) == 0 {
		return out, fmt.Errorf("无可核平序列 %s: %w", daily.Bars[0].Symbol, errs[0])
	}
	return out, nil
}

// BJMinuteEvidence 只读取分钟原文。完整性与日线核对在保存层单独执行，
// 未通过的原文只用于调查，不能作为 BarBatch 发布。
func (s *Sina) BJMinuteEvidence(ctx context.Context, sym string) ([]byte, error) {
	code, ok := lowerCode(sym)
	if !ok || len(code) != 8 || code[:2] != "bj" || !ashare.IsAStock(sym) {
		return nil, biz.ErrUnsupported
	}
	raw, err := s.hc.get(ctx, "https://quotes.sina.cn/cn/api/openapi.php/CN_MarketDataService.getKLineData?symbol="+code+"&scale=1&ma=no&datalen=480")
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || len(raw) > 256<<10 || !json.Valid(raw) {
		return nil, fmt.Errorf("无效北交所分钟文件")
	}
	return raw, nil
}
