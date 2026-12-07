package biz

import (
	"context"
	"errors"
	"fmt"
	"time"

	"server/pkg/market"
)

// 回补（replay）只允许这三种可从已入库真实数据重建的截面。
// 涨跌停池由 datahub 按交易日从源头重取，不在此列。
const (
	ReplaySectorHeat   = "sector_heat"
	ReplayStockFactor  = "stock_factor"
	ReplayLimitPremium = "limit_premium"
)

// 回补错误：由服务层映射成 HTTP 状态码，避免把「输入不全」当成 500。
var (
	ErrReplayNotTradingDay = errors.New("目标日期不是交易日")
	ErrReplayMissingInput  = errors.New("缺少重建所需的已入库数据")
	ErrReplayUnsupported   = errors.New("不支持回补该数据集")
)

// ReplayRequest 是一次回补请求。Day 必须是显式交易日，绝不取 now。
type ReplayRequest struct {
	Dataset string
	Day     time.Time
	DryRun  bool
}

// ReplayResult 是回补结果（也用于 dry-run 预检）。
type ReplayResult struct {
	Dataset  string         `json:"dataset"`
	Date     string         `json:"date"`
	DryRun   bool           `json:"dry_run"`
	Rows     int            `json:"rows"`
	Inputs   map[string]int `json:"inputs"`
	Source   string         `json:"source"`
	AsOf     time.Time      `json:"as_of"`
	Stale    bool           `json:"stale"`
	Rebuilt  bool           `json:"rebuilt"`
	Warnings []string       `json:"warnings,omitempty"`
}

// replayCounter 是可选的计数能力（data.Repo 实现）；不放进 Repo 接口以免测试替身全量改。
type replayCounter interface {
	CountDay(ctx context.Context, dataset string, day time.Time) (int, error)
}

// CountReplayRows 返回某数据集在指定交易日已落库的行数（写前污染检查）。
func (u *Usecase) CountReplayRows(ctx context.Context, dataset string, day time.Time) (int, error) {
	c, ok := u.repo.(replayCounter)
	if !ok {
		return 0, fmt.Errorf("repo 不支持回补计数")
	}
	return c.CountDay(ctx, dataset, day)
}

// Replay 用「当日已入库日线 + 板块成分 + 前一日涨停板」重建收盘截面。
// 不采集实时行情、不猜日期、不造行：任一必需输入为空就返回 ErrReplayMissingInput。
func (u *Usecase) Replay(ctx context.Context, req ReplayRequest) (ReplayResult, error) {
	day := market.DateOf(req.Day)
	open, err := u.cal.Open(day)
	if err != nil {
		return ReplayResult{}, fmt.Errorf("交易日历不可用: %w", err)
	}
	if !open {
		return ReplayResult{}, ErrReplayNotTradingDay
	}
	out := ReplayResult{
		Dataset: req.Dataset, Date: day.Format("2006-01-02"), DryRun: req.DryRun,
		Inputs: map[string]int{}, AsOf: market.CloseTime(day), Rebuilt: true,
	}
	var rows int
	switch req.Dataset {
	case ReplaySectorHeat:
		rows, err = u.replaySectorHeat(ctx, day, &out)
	case ReplayStockFactor:
		rows, err = u.replayStockFactor(ctx, day, &out)
	case ReplayLimitPremium:
		rows, err = u.replayLimitPremium(ctx, day, &out)
	default:
		return out, ErrReplayUnsupported
	}
	if err != nil {
		return out, err
	}
	out.Rows = rows
	if rows == 0 {
		return out, fmt.Errorf("%w：重建结果为空", ErrReplayMissingInput)
	}
	return out, nil
}

// replaySectorHeat 用当日日线 + 当日有效成分 + 涨停池重建板块热度（as_of=15:00）。
// 外围冲击没有历史留档，置 0 并在 warnings 里说明，避免拿今天的值回填历史。
func (u *Usecase) replaySectorHeat(ctx context.Context, day time.Time, out *ReplayResult) (int, error) {
	members, _, err := u.repo.SectorMembers(ctx, day)
	if err != nil {
		return 0, err
	}
	bars, err := u.repo.DailyBarsOn(ctx, day)
	if err != nil {
		return 0, err
	}
	sealed, err := u.repo.SealedOn(ctx, day)
	if err != nil {
		return 0, err
	}
	out.Inputs["sectors"] = len(members)
	out.Inputs["daily_bars"] = len(bars)
	out.Inputs["limit_pool"] = len(sealed)
	if len(members) == 0 || len(bars) == 0 {
		// 成分按 in_date<=目标日 且 out_date 为空/未到统计；为 0 通常说明成分表最早采集日
		// （in_date）晚于目标日——拿今天的成分回填更早的历史属于编造，直接拒绝。
		out.Warnings = append(out.Warnings, "板块成分按「in_date<=目标日且未退板」统计；为 0 说明成分表最早采集日不早于目标日，不能回填")
		return 0, fmt.Errorf("%w：板块成分 %d / 当日日线 %d（成分表 in_date 需不晚于目标日）", ErrReplayMissingInput, len(members), len(bars))
	}
	dayMap := make(map[string]market.MemberDay, len(bars))
	for sym, bar := range bars {
		m := market.MemberDay{Symbol: sym, Amount: bar.Amount}
		if bar.PreClose > 0 && bar.Close > 0 {
			m.PctChg = (bar.Close/bar.PreClose - 1) * 100
		}
		if bar.Close <= 0 {
			m.Suspended = true
		}
		if consecutive, ok := sealed[sym]; ok {
			m.UpStatus = market.StatusSealed
			m.Consecutive = consecutive
		}
		dayMap[sym] = m
	}
	u.mu.RLock()
	weights := u.weights
	u.mu.RUnlock()
	heat := market.RankSectors(members, dayMap, nil, weights)
	out.Inputs["sectors_ranked"] = len(heat)
	out.Source = "sector_members.client+daily_bars.1d+limit_pool"
	out.Stale = false
	out.Warnings = append(out.Warnings, "外围冲击（overseas_impulse）无历史留档，按 0 计算；封板时刻/封单额不参与重建")
	if out.DryRun {
		return len(heat), nil
	}
	if err := u.repo.SaveSectorHeat(ctx, day, market.CloseTime(day), heat); err != nil {
		return 0, err
	}
	return len(heat), nil
}

// replayStockFactor 用日线历史重算 close 因子。用的是同一套 market.Series 指标实现，
// 结果与当日收盘截面一致；不写 intraday/auction（那两类需要盘中数据，无法事后重建）。
func (u *Usecase) replayStockFactor(ctx context.Context, day time.Time, out *ReplayResult) (int, error) {
	hist, err := u.repo.DailyHistory(ctx, day.AddDate(0, 0, 1), 70)
	if err != nil {
		return 0, err
	}
	out.Inputs["symbols_with_history"] = len(hist)
	asOf := market.CloseTime(day)
	rows := make([]market.FactorRow, 0, len(hist))
	for sym, bars := range hist {
		if len(bars) == 0 {
			continue
		}
		last := bars[len(bars)-1]
		if !market.DateOf(last.Time).Equal(day) {
			continue
		}
		vals := market.Series(bars, market.AdjustNone)
		if len(vals) == 0 || len(vals[len(vals)-1]) == 0 {
			continue
		}
		rows = append(rows, market.FactorRow{Symbol: sym, AsOf: asOf, Values: vals[len(vals)-1], Stale: false})
	}
	out.Inputs["factor_rows"] = len(rows)
	out.Source = "daily_bars.1d(market.Series)"
	out.Stale = false
	if len(rows) == 0 {
		return 0, fmt.Errorf("%w：没有该交易日的日线历史", ErrReplayMissingInput)
	}
	if out.DryRun {
		return len(rows), nil
	}
	if err := u.repo.SaveFactors(ctx, day, KindClose, rows); err != nil {
		return 0, err
	}
	return len(rows), nil
}

// replayLimitPremium 用前一日涨停板 + 当日日线重建收盘溢价（as_of=15:00）。
// 前一日涨停板缺失时 Boards 会回落到 M01 的 limit_pool（datahub 已按日回补）。
func (u *Usecase) replayLimitPremium(ctx context.Context, day time.Time, out *ReplayResult) (int, error) {
	base, err := u.cal.PrevOpen(day)
	if err != nil {
		return 0, err
	}
	boards, err := u.repo.Boards(ctx, base, market.DirUp, market.StatusSealed)
	if err != nil {
		return 0, err
	}
	bars, err := u.repo.DailyBarsOn(ctx, day)
	if err != nil {
		return 0, err
	}
	sealed, err := u.repo.SealedOn(ctx, day)
	if err != nil {
		return 0, err
	}
	names, err := u.stockNames(ctx)
	if err != nil {
		return 0, err
	}
	out.Inputs["base_boards"] = len(boards)
	out.Inputs["daily_bars"] = len(bars)
	out.Inputs["limit_pool_today"] = len(sealed)
	if len(boards) == 0 || len(bars) == 0 {
		return 0, fmt.Errorf("%w：前一日涨停板 %d / 当日日线 %d", ErrReplayMissingInput, len(boards), len(bars))
	}
	asOf := market.CloseTime(day)
	rows := make([]PremiumRow, 0, len(boards))
	for _, b := range boards {
		row := PremiumRow{
			Symbol: b.Symbol, Name: names[b.Symbol],
			TradeDate: day, BaseDate: base, Consecutive: b.Consecutive,
			BaseClose: b.LimitPrice, Source: SourceMarketAgg, AsOf: asOf,
		}
		if bar, ok := bars[b.Symbol]; ok {
			row.Open, row.High, row.Close = bar.Open, bar.High, bar.Close
			if row.BaseClose <= 0 {
				row.BaseClose = bar.PreClose
			}
		}
		if _, ok := sealed[b.Symbol]; ok {
			row.LimitAgain = true
		}
		rows = append(rows, premiumRow(row))
	}
	out.Inputs["premium_rows"] = len(rows)
	out.Source = fmt.Sprintf("limit_pool(base=%s)+daily_bars.1d", base.Format("2006-01-02"))
	out.Stale = false
	if out.DryRun {
		return len(rows), nil
	}
	if err := u.repo.SavePremiums(ctx, rows); err != nil {
		return 0, err
	}
	return len(rows), nil
}
