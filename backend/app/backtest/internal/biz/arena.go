package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/backtest"
	"server/pkg/rules"
)

// SimAdmissionProgress 表示 20 真实交易日模拟盘准入进度（综合升级总方案 §3.3.3 & §5.1）。
type SimAdmissionProgress struct {
	CompletedDays int      `json:"completed_days"`
	RequiredDays  int      `json:"required_days"`
	ProgressPct   float64  `json:"progress_pct"`
	Ready         bool     `json:"ready"`
	Stage         string   `json:"stage"` // S1_BACKTEST_ONLY | S3_SIM_IN_PROGRESS | S3_SIM_READY
	Blockers      []string `json:"blockers,omitempty"`
}

// ArenaEntry 是 Live Arena 多策略/多模型赛马榜的一行。
// 缺失指标一律用 nil（JSON null），严守「没取到 ≠ 0」。
type ArenaEntry struct {
	ID               string               `json:"id"`
	Kind             string               `json:"kind"` // strategy | model
	Name             string               `json:"name"`
	Title            string               `json:"title"`
	Rank             int                  `json:"rank"`
	TotalReturn      *float64             `json:"total_return"`
	AnnualReturn     *float64             `json:"annual_return"`
	Sharpe           *float64             `json:"sharpe"`
	Calmar           *float64             `json:"calmar"`
	MaxDrawdown      *float64             `json:"max_drawdown"`
	WinRate          *float64             `json:"win_rate"`
	AvgReturnT1      *float64             `json:"avg_return_t1"`
	AvgReturnT5      *float64             `json:"avg_return_t5"`
	TradeCount       int                  `json:"trade_count"`
	SimAdmission     SimAdmissionProgress `json:"sim_admission"`
	LatestDecisionID *int                 `json:"latest_decision_id"`
	UpdatedAt        string               `json:"updated_at,omitempty"`
}

type ArenaCurvePoint struct {
	Date      string  `json:"date"`
	Equity    float64 `json:"equity"`
	CumReturn float64 `json:"cum_return"`
}

// ArenaDrillRecord 是 Live Arena 二级钻取的单笔决策/交易明细，携带可点击直跳 AI 快照的 decision_id。
type ArenaDrillRecord struct {
	DecisionID *int     `json:"decision_id"`
	SignalID   *int     `json:"signal_id"`
	Symbol     string   `json:"symbol"`
	Side       string   `json:"side,omitempty"`
	DecidedAt  string   `json:"decided_at"`
	Score      *float64 `json:"score"`
	RefPrice   *float64 `json:"ref_price"`
	RetT1      *float64 `json:"ret_t1"`
	RetT3      *float64 `json:"ret_t3"`
	RetT5      *float64 `json:"ret_t5"`
	PnL        *float64 `json:"pnl"`
	Reason     string   `json:"reason,omitempty"`
	Status     string   `json:"status,omitempty"`
}

// ArenaEntryDetail 是 Live Arena 两级钻取的完整返回（一级概况/净值曲线/准入项 + 二级明细记录）。
type ArenaEntryDetail struct {
	Entry          ArenaEntry         `json:"entry"`
	AdmissionItems []AdmissionItem    `json:"admission_items,omitempty"`
	Curve          []ArenaCurvePoint  `json:"curve"`
	HorizonStats   []HorizonStat      `json:"horizon_stats,omitempty"`
	Records        []ArenaDrillRecord `json:"records"`
}

type ArenaLeaderboard struct {
	AsOf         string       `json:"as_of"`
	RequiredDays int          `json:"required_days"`
	PaperDays    int          `json:"paper_days"`
	Entries      []ArenaEntry `json:"entries"`
}

// ArenaSignalRecord 是 data 层按策略提供的信号-决策关联投影（可选扩展接口）。
type ArenaSignalRecord struct {
	SignalID   int
	DecisionID *int
	Symbol     string
	Side       string
	Time       time.Time
	Score      *float64
	EntryPrice *float64
	PnlPct     *float64
	Reason     string
	Status     string
}

// ArenaRepo 是可选的扩展数据端口；data.Repo 直接实现，老单测 mock 无需改动。
type ArenaRepo interface {
	StrategySignals(ctx context.Context, strategy string, limit int) ([]ArenaSignalRecord, error)
	Positions(ctx context.Context, book string) ([]WhatIfPosition, error)
}

func (uc *Usecase) arenaPaperDays() int {
	if uc.cfg.PaperDays > 0 {
		return uc.cfg.PaperDays
	}
	return 20
}

// resolveStrategyPaperEquity 按策略名隔离获取模拟盘净值曲线与信号明细：
//  1) 若 repo 实现 StrategyScopedRepo，直接按 (strategy, "paper") 读取独立曲线；
//  2) 若 repo 实现 ArenaRepo，优先由该策略自身已实现 PnlPct 信号合成独立曲线；
//     若该策略确有活跃信号但尚未结出 PnlPct，则仅对该活跃策略回退至全局 paperEq；
//     零信号策略绝不借用其他策略的全局 paper 净值；
//  3) 极简旧 mock（未实现上述两接口）仅在存在成功回测时回退。
func (uc *Usecase) resolveStrategyPaperEquity(
	ctx context.Context,
	strategy string,
	limit int,
	globalPaperEq []backtest.EquityPoint,
	hasBacktest bool,
) ([]backtest.EquityPoint, []ArenaSignalRecord, error) {
	var sigs []ArenaSignalRecord
	arenaRepo, hasArena := uc.repo.(ArenaRepo)
	if hasArena {
		if s, serr := arenaRepo.StrategySignals(ctx, strategy, limit); serr == nil {
			sigs = s
		}
	}
	if scopedRepo, ok := uc.repo.(StrategyScopedRepo); ok {
		eq, err := scopedRepo.StrategyEquity(ctx, strategy, "paper", time.Time{}, uc.now())
		if err != nil {
			return nil, sigs, err
		}
		return eq, sigs, nil
	}
	if hasArena {
		if sigEq := buildStrategySignalEquity(sigs); len(sigEq) > 0 {
			return sigEq, sigs, nil
		}
		if len(sigs) > 0 {
			return globalPaperEq, sigs, nil
		}
		return nil, sigs, nil
	}
	if hasBacktest {
		return globalPaperEq, nil, nil
	}
	return nil, nil, nil
}

// ArenaLeaderboard 汇总多策略（回测 + 按策略隔离的模拟盘准入进度）与多 AI 模型（影子单实绩）的统一赛马榜。
func (uc *Usecase) ArenaLeaderboard(ctx context.Context, kindFilter string) (*ArenaLeaderboard, error) {
	kindFilter = strings.ToLower(strings.TrimSpace(kindFilter))
	if kindFilter != "" && kindFilter != "strategy" && kindFilter != "model" {
		return nil, fmt.Errorf("%w: kind must be strategy or model", ErrBadRequest)
	}
	reqDays := uc.arenaPaperDays()
	globalPaperEq, err := uc.repo.Equity(ctx, "paper", time.Time{}, uc.now())
	if err != nil {
		return nil, err
	}
	paperDays := len(globalPaperEq)

	var entries []ArenaEntry

	// 1. 策略维度条目（结合最新单次回测、按策略隔离的模拟盘曲线与 20 日 SIM 进度）
	if kindFilter == "" || kindFilter == "strategy" {
		for _, spec := range rules.List() {
			if len(spec.Name) > 2 && spec.Name[:2] == "t_" {
				continue
			}
			single, err := uc.repo.LatestSucceeded(ctx, spec.Name, KindSingle)
			if err != nil {
				return nil, err
			}
			stratEq, sigs, err := uc.resolveStrategyPaperEquity(ctx, spec.Name, 200, globalPaperEq, single != nil && single.Summary != nil)
			if err != nil {
				return nil, err
			}
			if len(stratEq) > paperDays {
				paperDays = len(stratEq)
			}
			entry := ArenaEntry{
				ID:           "strategy:" + spec.Name,
				Kind:         "strategy",
				Name:         spec.Name,
				Title:        spec.Title,
				SimAdmission: uc.buildSimProgress(len(stratEq), reqDays, drawdown(stratEq), single),
			}
			if single != nil && single.Summary != nil {
				s := single.Summary
				tr, ar, sh, mdd, wr := s.TotalReturn, s.AnnualReturn, s.Sharpe, s.MaxDrawdown, s.WinRate
				entry.TotalReturn = &tr
				entry.AnnualReturn = &ar
				entry.Sharpe = &sh
				entry.MaxDrawdown = &mdd
				entry.WinRate = &wr
				entry.TradeCount = s.Rounds
				if mdd > 1e-9 {
					cal := ar / mdd
					entry.Calmar = &cal
				}
				if single.FinishedAt != nil {
					entry.UpdatedAt = single.FinishedAt.UTC().Format(time.RFC3339)
				}
			}
			for _, sg := range sigs {
				if sg.DecisionID != nil && *sg.DecisionID > 0 {
					id := *sg.DecisionID
					entry.LatestDecisionID = &id
					break
				}
			}
			entries = append(entries, entry)
		}
	}

	// 2. AI 模型维度条目（按 shadow_signal 分组统计 T+1 / T+5 实绩 + 20 日 SIM 观察进度）
	if kindFilter == "" || kindFilter == "model" {
		shadows, err := uc.repo.Shadows(ctx, ShadowFilter{})
		if err != nil {
			return nil, err
		}
		byModel := map[string][]Shadow{}
		for _, sh := range shadows {
			name := strings.TrimSpace(sh.Model)
			if name == "" {
				name = "unknown_model"
			}
			byModel[name] = append(byModel[name], sh)
		}
		modelNames := make([]string, 0, len(byModel))
		for m := range byModel {
			modelNames = append(modelNames, m)
		}
		sort.Strings(modelNames)
		for _, m := range modelNames {
			rows := byModel[m]
			entries = append(entries, buildModelArenaEntry(m, rows, reqDays))
		}
	}

	sortArenaEntries(entries)
	for i := range entries {
		entries[i].Rank = i + 1
	}

	return &ArenaLeaderboard{
		AsOf:         uc.now().UTC().Format(time.RFC3339),
		RequiredDays: reqDays,
		PaperDays:    paperDays,
		Entries:      entries,
	}, nil
}

// ArenaEntryDetail 返回赛马榜单个条目的两级钻取详情（含 20 日 SIM 准入项与可点击 decision_id 记录）。
func (uc *Usecase) ArenaEntryDetail(ctx context.Context, entryID string, limit int) (*ArenaEntryDetail, error) {
	entryID = strings.TrimSpace(entryID)
	if entryID == "" {
		return nil, fmt.Errorf("%w: entry id required", ErrBadRequest)
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	kind, name, ok := strings.Cut(entryID, ":")
	if !ok || name == "" {
		return nil, fmt.Errorf("%w: entry id must be strategy:<name> or model:<name>", ErrBadRequest)
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	name = strings.TrimSpace(name)

	reqDays := uc.arenaPaperDays()
	switch kind {
	case "strategy":
		spec, found := rules.Find(name)
		if !found {
			return nil, fmt.Errorf("%w: strategy %q not found", ErrNotFound, name)
		}
		items, ready, err := uc.Admission(ctx, name)
		if err != nil {
			return nil, err
		}
		globalPaperEq, err := uc.repo.Equity(ctx, "paper", time.Time{}, uc.now())
		if err != nil {
			return nil, err
		}
		single, err := uc.repo.LatestSucceeded(ctx, name, KindSingle)
		if err != nil {
			return nil, err
		}
		paperEq, sigs, err := uc.resolveStrategyPaperEquity(ctx, name, limit, globalPaperEq, single != nil && single.Summary != nil)
		if err != nil {
			return nil, err
		}
		simProg := uc.buildSimProgress(len(paperEq), reqDays, drawdown(paperEq), single)
		simProg.Ready = ready
		if ready {
			simProg.Stage = "S3_SIM_READY"
			simProg.Blockers = nil
		}

		entry := ArenaEntry{
			ID:           "strategy:" + name,
			Kind:         "strategy",
			Name:         name,
			Title:        spec.Title,
			SimAdmission: simProg,
		}
		if single != nil && single.Summary != nil {
			s := single.Summary
			tr, ar, sh, mdd, wr := s.TotalReturn, s.AnnualReturn, s.Sharpe, s.MaxDrawdown, s.WinRate
			entry.TotalReturn = &tr
			entry.AnnualReturn = &ar
			entry.Sharpe = &sh
			entry.MaxDrawdown = &mdd
			entry.WinRate = &wr
			entry.TradeCount = s.Rounds
			if mdd > 1e-9 {
				cal := ar / mdd
				entry.Calmar = &cal
			}
			if single.FinishedAt != nil {
				entry.UpdatedAt = single.FinishedAt.UTC().Format(time.RFC3339)
			}
		}

		curve := equityToCurve(paperEq)
		records := make([]ArenaDrillRecord, 0, limit)
		for _, sg := range sigs {
			sid := sg.SignalID
			if entry.LatestDecisionID == nil && sg.DecisionID != nil && *sg.DecisionID > 0 {
				did := *sg.DecisionID
				entry.LatestDecisionID = &did
			}
			records = append(records, ArenaDrillRecord{
				DecisionID: sg.DecisionID,
				SignalID:   &sid,
				Symbol:     sg.Symbol,
				Side:       sg.Side,
				DecidedAt:  sg.Time.UTC().Format(time.RFC3339),
				Score:      sg.Score,
				RefPrice:   sg.EntryPrice,
				PnL:        sg.PnlPct,
				Reason:     sg.Reason,
				Status:     sg.Status,
			})
		}
		// 若无实盘/模拟信号记录，补充最新回测成交记录作为二级钻取。
		if len(records) == 0 && single != nil {
			if trades, _, terr := uc.repo.Trades(ctx, TradeFilter{TaskID: single.ID, Limit: limit}); terr == nil {
				for _, tr := range trades {
					px := tr.Price
					pnl := tr.PnL
					records = append(records, ArenaDrillRecord{
						Symbol:    tr.Symbol,
						Side:      tr.Side,
						DecidedAt: tr.Time.UTC().Format(time.RFC3339),
						RefPrice:  &px,
						PnL:       &pnl,
						Reason:    tr.Reason,
						Status:    "backtest_fill",
					})
				}
			}
		}

		return &ArenaEntryDetail{
			Entry:          entry,
			AdmissionItems: items,
			Curve:          curve,
			Records:        records,
		}, nil

	case "model":
		rows, err := uc.repo.Shadows(ctx, ShadowFilter{Model: name})
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return nil, fmt.Errorf("%w: model %q has no shadow records", ErrNotFound, name)
		}
		entry := buildModelArenaEntry(name, rows, reqDays)
		st := shadowStats(rows)
		curve := buildModelCurve(rows)

		// 二级钻取明细按最新时间倒序，每条带 decision_id 供点击直跳历史 AI 研判快照。
		records := make([]ArenaDrillRecord, 0, minInt(len(rows), limit))
		for i := len(rows) - 1; i >= 0 && len(records) < limit; i-- {
			r := rows[i]
			did := r.DecisionID
			records = append(records, ArenaDrillRecord{
				DecisionID: &did,
				Symbol:     r.Symbol,
				Side:       r.DecisionType,
				DecidedAt:  r.DecidedAt.UTC().Format(time.RFC3339),
				Score:      r.Score,
				RefPrice:   r.RefPrice,
				RetT1:      r.RetT1,
				RetT3:      r.RetT3,
				RetT5:      r.RetT5,
				Status:     r.Status,
			})
		}

		return &ArenaEntryDetail{
			Entry:        entry,
			Curve:        curve,
			HorizonStats: st.Horizons,
			Records:      records,
		}, nil
	default:
		return nil, fmt.Errorf("%w: unsupported arena kind %q", ErrBadRequest, kind)
	}
}

func (uc *Usecase) buildSimProgress(completedDays, reqDays int, paperDD float64, single *Task) SimAdmissionProgress {
	if reqDays <= 0 {
		reqDays = 20
	}
	pct := math.Min(100.0, math.Round(float64(completedDays)/float64(reqDays)*1000.0)/10.0)
	var blockers []string
	if single == nil || single.Summary == nil {
		blockers = append(blockers, "缺少成功的基准回测报告")
	}
	if completedDays < reqDays {
		blockers = append(blockers, fmt.Sprintf("模拟盘进度 %d/%d 交易日", completedDays, reqDays))
	}
	if completedDays > 0 && paperDD > uc.cfg.PaperMaxDrawdown {
		blockers = append(blockers, fmt.Sprintf("模拟盘回撤 %.1f%% 超过 %.0f%% 闸门", paperDD*100, uc.cfg.PaperMaxDrawdown*100))
	}
	stage := "S1_BACKTEST_ONLY"
	if completedDays >= reqDays && len(blockers) == 0 {
		stage = "S3_SIM_READY"
	} else if completedDays > 0 {
		stage = "S3_SIM_IN_PROGRESS"
	}
	return SimAdmissionProgress{
		CompletedDays: completedDays,
		RequiredDays:  reqDays,
		ProgressPct:   pct,
		Ready:         len(blockers) == 0 && completedDays >= reqDays,
		Stage:         stage,
		Blockers:      blockers,
	}
}

func buildModelArenaEntry(model string, rows []Shadow, reqDays int) ArenaEntry {
	st := shadowStats(rows)
	days := map[string]struct{}{}
	var latestID *int
	var latestAt time.Time
	for _, r := range rows {
		days[r.DecidedAt.Format("2006-01-02")] = struct{}{}
		if r.DecisionID > 0 && (latestID == nil || r.DecisionID > *latestID) {
			id := r.DecisionID
			latestID = &id
		}
		if r.DecidedAt.After(latestAt) {
			latestAt = r.DecidedAt
		}
	}
	_, rets := modelDailyReturns(rows)
	entry := ArenaEntry{
		ID:               "model:" + model,
		Kind:             "model",
		Name:             model,
		Title:            "AI 模型 · " + model,
		TradeCount:       len(rows),
		LatestDecisionID: latestID,
	}
	if !latestAt.IsZero() {
		entry.UpdatedAt = latestAt.UTC().Format(time.RFC3339)
	}
	for _, h := range st.Horizons {
		if h.Count == 0 {
			continue
		}
		avg := h.AvgReturn
		wr := h.WinRate
		if h.Horizon == 1 {
			entry.AvgReturnT1 = &avg
			if entry.WinRate == nil {
				entry.WinRate = &wr
			}
		}
		if h.Horizon == 5 {
			entry.AvgReturnT5 = &avg
			entry.WinRate = &wr
		}
	}
	if len(rets) > 0 {
		eq := 1.0
		peak := 1.0
		mdd := 0.0
		var sum, sumSq float64
		for _, r := range rets {
			eq *= (1.0 + r)
			if eq > peak {
				peak = eq
			}
			if dd := (peak - eq) / peak; dd > mdd {
				mdd = dd
			}
			sum += r
			sumSq += r * r
		}
		tot := eq - 1.0
		entry.TotalReturn = &tot
		entry.MaxDrawdown = &mdd
		if len(rets) >= 2 {
			mean := sum / float64(len(rets))
			variance := (sumSq - float64(len(rets))*mean*mean) / float64(len(rets)-1)
			if variance > 1e-12 {
				sh := (mean / math.Sqrt(variance)) * math.Sqrt(252.0)
				entry.Sharpe = &sh
			}
		}
	}

	completed := len(days)
	pct := math.Min(100.0, math.Round(float64(completed)/float64(reqDays)*1000.0)/10.0)
	var blockers []string
	if completed < reqDays {
		blockers = append(blockers, fmt.Sprintf("影子观察进度 %d/%d 交易日", completed, reqDays))
	}
	if !st.Monotonic {
		blockers = append(blockers, "置信度分桶收益未满足单调性")
	}
	stage := "S3_SIM_IN_PROGRESS"
	if completed >= reqDays && len(blockers) == 0 {
		stage = "S3_SIM_READY"
	} else if completed == 0 {
		stage = "S1_BACKTEST_ONLY"
	}
	entry.SimAdmission = SimAdmissionProgress{
		CompletedDays: completed,
		RequiredDays:  reqDays,
		ProgressPct:   pct,
		Ready:         len(blockers) == 0 && completed >= reqDays,
		Stage:         stage,
		Blockers:      blockers,
	}
	return entry
}

func sortArenaEntries(entries []ArenaEntry) {
	scoreOf := func(e ArenaEntry) float64 {
		if e.Sharpe != nil {
			return *e.Sharpe
		}
		if e.TotalReturn != nil {
			return *e.TotalReturn * 10.0
		}
		return -1e9
	}
	sort.SliceStable(entries, func(i, j int) bool {
		si, sj := scoreOf(entries[i]), scoreOf(entries[j])
		if si != sj {
			return si > sj
		}
		return entries[i].ID < entries[j].ID
	})
}

func equityToCurve(eq []backtest.EquityPoint) []ArenaCurvePoint {
	if len(eq) == 0 {
		return []ArenaCurvePoint{}
	}
	base := eq[0].Equity
	out := make([]ArenaCurvePoint, 0, len(eq))
	for _, p := range eq {
		cum := 0.0
		if base > 0 {
			cum = p.Equity/base - 1.0
		}
		out = append(out, ArenaCurvePoint{
			Date:      p.Day.Format("2006-01-02"),
			Equity:    p.Equity,
			CumReturn: math.Round(cum*1e6) / 1e6,
		})
	}
	return out
}

// modelDailyReturns 把影子信号折成可复利的日收益：同日信号等权，T+N 收益按持有 N 日
// 摊到 1/N 仓位（每天新开一批、同时持有 N 批）。逐笔连乘会把同一天的 10 个信号当成
// 先后全仓做了 10 次，榜单总收益会比净值曲线大一个数量级。
func modelDailyReturns(rows []Shadow) (days []string, rets []float64) {
	byDay := map[string][]float64{}
	for _, r := range rows {
		var v float64
		switch {
		case r.RetT5 != nil:
			v = *r.RetT5 / 5
		case r.RetT1 != nil:
			v = *r.RetT1
		default:
			continue
		}
		d := r.DecidedAt.Format("2006-01-02")
		byDay[d] = append(byDay[d], v)
	}
	for d := range byDay {
		days = append(days, d)
	}
	sort.Strings(days)
	for _, d := range days {
		sum := 0.0
		for _, v := range byDay[d] {
			sum += v
		}
		rets = append(rets, sum/float64(len(byDay[d])))
	}
	return days, rets
}

func buildModelCurve(rows []Shadow) []ArenaCurvePoint {
	days, rets := modelDailyReturns(rows)
	eq := 1.0
	out := make([]ArenaCurvePoint, 0, len(days))
	for i, d := range days {
		eq *= 1.0 + rets[i]
		out = append(out, ArenaCurvePoint{
			Date:      d,
			Equity:    math.Round(eq*1e6) / 1e6,
			CumReturn: math.Round((eq-1.0)*1e6) / 1e6,
		})
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
