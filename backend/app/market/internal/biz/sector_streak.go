package biz

import (
	"context"
	"math"
	"sync"
	"time"

	"server/pkg/market"
)

// 板块持续天数（业务深度方案 E-02）：板块连续几个交易日收盘排进热度前 10，
// 并扩展多日排名变化（RankDelta）与 Top-10 Jaccard 轮动速度指数（JaccardChurnRate）。
// 读时从 sector_heat 历史截面算，不落表。

const (
	sectorStreakTop     = 10
	sectorStreakMaxDays = 20
	sectorChurnWindow   = 5
)

// SectorTopSource 是算持续天数要读的历史：某天最后一个截面的前 top 名（按 Rank 升序）。data.Repo 实现它。
type SectorTopSource interface {
	SectorTopOn(ctx context.Context, day time.Time, top int) (codes []string, found bool, err error)
}

// SectorStreak 是一个板块的持续天数。Capped 为真表示历史读到头（缺截面或到了回看上限），
// 实际天数可能更长，前端应显示为「至少 N 天」。
type SectorStreak struct {
	Days   int
	Capped bool
}

// SectorStreakDetail 在持续天数基础上附加相对前一交易日收盘排名的变化（RankDelta = PrevRank - CurrRank）。
type SectorStreakDetail struct {
	Days      int  `json:"days"`
	Capped    bool `json:"capped"`
	PrevRank  *int `json:"prev_rank,omitempty"`  // 前一交易日 Top-10 内名次（1..10），未进前 10 或缺历史为 nil
	RankDelta *int `json:"rank_delta,omitempty"` // 正值表示排名上升（PrevRank - CurrRank）
}

// SectorRotationReport 汇总当日板块主线持续度与跨日 Top-10 Jaccard 轮动速度指数。
type SectorRotationReport struct {
	TradeDate         string                        `json:"trade_date"`
	Streaks           map[string]SectorStreakDetail `json:"streaks"`
	JaccardChurnRate  *float64                      `json:"jaccard_churn_rate,omitempty"`  // 当日 vs 前一日 Top-10 Jaccard 换手率 [0,1]
	AvgJaccardChurn5d *float64                      `json:"avg_jaccard_churn_5d,omitempty"` // 近 5 个连续交易日转移平均 Jaccard 换手率 [0,1]
	RotationRegime    string                        `json:"rotation_regime"`                // persistent_theme / moderate_rotation / electric_fan / unknown
}

// sectorTopCache 缓存已收盘交易日的前 10 名集合。过去的截面不会再变，只缓存找到的日子。
var sectorTopCache sync.Map // "2006-01-02" → map[string]bool

// sectorTopOrderCache 缓存已收盘交易日按排名升序排列的前 10 名列表，供 RankDelta 与 JaccardChurnRate 使用。
var sectorTopOrderCache sync.Map // "2006-01-02" → []string

// SectorStreaks 给 rows 里的每个板块算持续天数。rows 是 day 当天的排名；当天排名在前 10 之外的为 0 天。
// 读历史失败或没有交易日历时返回 nil，表示未知。
func (u *Usecase) SectorStreaks(ctx context.Context, day time.Time, rows []market.SectorHeat) map[string]SectorStreak {
	src, ok := u.repo.(SectorTopSource)
	if !ok || u.cal == nil || len(rows) == 0 {
		return nil
	}
	if day.IsZero() {
		day = market.DateOf(time.Now())
	}
	out := make(map[string]SectorStreak, len(rows))
	active := map[string]bool{}
	for _, h := range rows {
		if h.Rank > 0 && h.Rank <= sectorStreakTop {
			out[h.SectorCode] = SectorStreak{Days: 1}
			active[h.SectorCode] = true
		} else {
			out[h.SectorCode] = SectorStreak{}
		}
	}
	d := day
	for i := 0; i < sectorStreakMaxDays && len(active) > 0; i++ {
		prev, err := u.cal.PrevOpen(d)
		if err != nil {
			u.log.Warnf("sector streak calendar: %v", err)
			return nil
		}
		d = prev
		top, found, err := topOn(ctx, src, d)
		if err != nil {
			u.log.Warnf("sector streak history %s: %v", d.Format("2006-01-02"), err)
			return nil
		}
		if !found {
			break
		}
		for code := range active {
			if top[code] {
				s := out[code]
				s.Days++
				out[code] = s
			} else {
				delete(active, code)
			}
		}
	}
	// 还在连续中的板块说明历史读到了头
	for code := range active {
		s := out[code]
		s.Capped = true
		out[code] = s
	}
	return out
}

// SectorRotationStats 计算板块持续天数、跨日排名变动（RankDelta）以及 Top-10 Jaccard 轮动速度指数（JaccardChurnRate），
// 识别「主线持续（persistent_theme）」vs「电风扇轮动（electric_fan）」。历史缺失时对应指针保持 nil（「没取到 ≠ 0」）。
func (u *Usecase) SectorRotationStats(ctx context.Context, day time.Time, rows []market.SectorHeat) *SectorRotationReport {
	src, ok := u.repo.(SectorTopSource)
	if !ok || u.cal == nil || len(rows) == 0 {
		return nil
	}
	if day.IsZero() {
		day = market.DateOf(time.Now())
	}
	streaks := u.SectorStreaks(ctx, day, rows)
	if streaks == nil {
		return nil
	}

	rep := &SectorRotationReport{
		TradeDate:      day.Format("2006-01-02"),
		Streaks:        make(map[string]SectorStreakDetail, len(rows)),
		RotationRegime: "unknown",
	}

	currTop := make([]string, 0, sectorStreakTop)
	for _, h := range rows {
		st := streaks[h.SectorCode]
		rep.Streaks[h.SectorCode] = SectorStreakDetail{Days: st.Days, Capped: st.Capped}
		if h.Rank > 0 && h.Rank <= sectorStreakTop {
			currTop = append(currTop, h.SectorCode)
		}
	}

	// 读取前一交易日 Top-10 有序列表，计算 RankDelta 与 1 日 JaccardChurnRate
	prevDay, err := u.cal.PrevOpen(day)
	if err != nil {
		return rep
	}
	prevCodes, found, err := topOrderOn(ctx, src, prevDay)
	if err != nil || !found || len(prevCodes) == 0 {
		return rep
	}
	prevRank := make(map[string]int, len(prevCodes))
	for i, code := range prevCodes {
		prevRank[code] = i + 1
	}
	for _, h := range rows {
		if pr, ok := prevRank[h.SectorCode]; ok && h.Rank > 0 {
			det := rep.Streaks[h.SectorCode]
			p := pr
			rd := pr - h.Rank
			det.PrevRank = &p
			det.RankDelta = &rd
			rep.Streaks[h.SectorCode] = det
		}
	}

	rep.JaccardChurnRate = market.ComputeJaccardChurn(prevCodes, currTop)

	// 汇总最多近 5 次连续交易日转移的平均 Jaccard 轮动速度
	var churnSum float64
	var churnN int
	if rep.JaccardChurnRate != nil {
		churnSum += *rep.JaccardChurnRate
		churnN++
	}
	newer := prevCodes
	d := prevDay
	for step := 1; step < sectorChurnWindow; step++ {
		olderDay, perr := u.cal.PrevOpen(d)
		if perr != nil {
			break
		}
		olderCodes, okOld, herr := topOrderOn(ctx, src, olderDay)
		if herr != nil || !okOld || len(olderCodes) == 0 {
			break
		}
		if ch := market.ComputeJaccardChurn(olderCodes, newer); ch != nil {
			churnSum += *ch
			churnN++
		}
		newer = olderCodes
		d = olderDay
	}
	if churnN > 0 {
		avg := math.Round((churnSum/float64(churnN))*1e4) / 1e4
		rep.AvgJaccardChurn5d = &avg
	}

	ref := rep.JaccardChurnRate
	if rep.AvgJaccardChurn5d != nil && churnN >= 2 {
		ref = rep.AvgJaccardChurn5d
	}
	if ref != nil {
		switch {
		case *ref <= 0.30:
			rep.RotationRegime = "persistent_theme"
		case *ref <= 0.60:
			rep.RotationRegime = "moderate_rotation"
		default:
			rep.RotationRegime = "electric_fan"
		}
	}
	return rep
}

func topOn(ctx context.Context, src SectorTopSource, day time.Time) (map[string]bool, bool, error) {
	key := day.Format("2006-01-02")
	if v, ok := sectorTopCache.Load(key); ok {
		return v.(map[string]bool), true, nil
	}
	codes, found, err := src.SectorTopOn(ctx, day, sectorStreakTop)
	if err != nil || !found {
		return nil, found, err
	}
	set := make(map[string]bool, len(codes))
	for _, c := range codes {
		set[c] = true
	}
	sectorTopCache.Store(key, set)
	order := append([]string(nil), codes...)
	sectorTopOrderCache.Store(key, order)
	return set, true, nil
}

func topOrderOn(ctx context.Context, src SectorTopSource, day time.Time) ([]string, bool, error) {
	key := day.Format("2006-01-02")
	if v, ok := sectorTopOrderCache.Load(key); ok {
		return v.([]string), true, nil
	}
	codes, found, err := src.SectorTopOn(ctx, day, sectorStreakTop)
	if err != nil || !found {
		return nil, found, err
	}
	order := append([]string(nil), codes...)
	sectorTopOrderCache.Store(key, order)
	set := make(map[string]bool, len(codes))
	for _, c := range codes {
		set[c] = true
	}
	sectorTopCache.Store(key, set)
	return order, true, nil
}
