package biz

import (
	"context"
	"math"
	"sync"
	"time"

	"server/pkg/rules"
)

// upstream.go 是 M13-T01 与 V2 上游端口在 biz 的接线：情绪阶段、双轴 Overlay、
// 监管异动停牌剩余空间、事件衰减冲击与当日利空挂到 rules.Snapshot 上的唯一入口。
// 取不到一律显式缺失（标记/日志/省略键），绝不以 0 冒充。

// stageAt 经 SentimentSource 取 asOf 当日情绪阶段。端口未装配或源端缺失都返回
// ok=false；err 只表达取数故障（供日志），ok 才是「拿到了没有」。
func (uc *Usecase) stageAt(ctx context.Context, asOf time.Time) (rules.Stage, bool, error) {
	if uc.sentiment == nil {
		return "", false, nil
	}
	return uc.sentiment.Stage(ctx, asOf)
}

// attachStage 把当日情绪阶段写到快照上。取不到（!ok）时 Stage 一律留空：
// FuseV2 对未知阶段回落 1.0，rep 同时记 sentiment_missing——情绪系数=1.0 的
// 降级口径与 M13 设计一致，恒 WARM 的编造值不再出现。
func (uc *Usecase) attachStage(ctx context.Context, snaps []rules.Snapshot, asOf time.Time, rep *ScanReport) {
	stage, ok, err := uc.stageAt(ctx, asOf)
	switch {
	case err != nil:
		uc.warnf("sentiment fetch at %s: %v（本轮按缺失处理）", asOf.Format("2006-01-02 15:04"), err)
		ok = false
	case !ok:
		uc.warnf("sentiment missing at %s（本轮融合系数按 1.0）", asOf.Format("2006-01-02 15:04"))
	}
	if !ok && rep != nil {
		rep.Missing = append(rep.Missing, MissSentiment)
	}
	for i := range snaps {
		snaps[i].Stage = stage
	}
}

// attachOverlay 把双轴状态机的外盘/系统性冲击 Overlay 状态写到快照上。
// 若快照已由上游填充且端口未返回有效值，保留原值；取不到则留空（OverlayCoef=1.0）。
func (uc *Usecase) attachOverlay(ctx context.Context, snaps []rules.Snapshot, asOf time.Time) {
	if uc.overlay == nil || len(snaps) == 0 {
		return
	}
	octx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ov, ok, err := uc.overlay.Overlay(octx, asOf)
	if err != nil {
		uc.warnf("regime overlay fetch at %s: %v（本轮按缺失处理）", asOf.Format("2006-01-02 15:04"), err)
		return
	}
	if !ok || ov == "" {
		return
	}
	for i := range snaps {
		if snaps[i].Overlay == "" {
			snaps[i].Overlay = ov
		}
	}
}

// attachRegHeadroom 为已入围候选补充严重异动停牌剩余空间（reg_next_up_headroom）。
// 已有值的候选不重复请求；取不到或非有限数严格省略，绝不填 0。
func (uc *Usecase) attachRegHeadroom(ctx context.Context, ranked []rules.Candidate) {
	if uc.regRisk == nil || len(ranked) == 0 {
		return
	}
	var need []int
	for i := range ranked {
		if _, ok := ranked[i].Snapshot.Factor(rules.FactorRegNextUpHeadroom); !ok {
			need = append(need, i)
		}
	}
	if len(need) == 0 {
		return
	}
	const maxConc = 6
	sem := make(chan struct{}, maxConc)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, idx := range need {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			hr, ok, err := uc.regRisk.RegHeadroom(rctx, ranked[i].Snapshot.Symbol)
			if err != nil {
				uc.log.Warnf("reg-risk %s: %v", ranked[i].Snapshot.Symbol, err)
				return
			}
			if !ok || math.IsNaN(hr) || math.IsInf(hr, 0) {
				return
			}
			mu.Lock()
			ensureFactors(&ranked[i].Snapshot)
			ranked[i].Snapshot.Factors[rules.FactorRegNextUpHeadroom] = hr
			ensureShortline(&ranked[i].Snapshot)
			ranked[i].Snapshot.Shortline.RegNextUpHeadroom = rules.Float64Ptr(hr)
			mu.Unlock()
		}(idx)
	}
	wg.Wait()
}

// attachEventImpacts 批量挂载事件衰减冲击 I(t) 与半衰期字段到快照上。
// 严格遵守「没取到 ≠ 0」：nil 或非有限字段一律不写入 Factors；
// 已在 data 层装配过事件因子的标的自动跳过，避免全市场二次查库。
func (uc *Usecase) attachEventImpacts(ctx context.Context, snaps []rules.Snapshot, asOf time.Time) {
	if uc.eventImpact == nil || len(snaps) == 0 {
		return
	}
	syms := make([]string, 0, len(snaps))
	for i := range snaps {
		if snaps[i].Symbol == "" {
			continue
		}
		_, hasImp := snaps[i].Factor(FactorEventDecayedImpact)
		_, hasHL := snaps[i].Factor(FactorEventHalfLifeHours)
		if hasImp || hasHL {
			continue
		}
		syms = append(syms, snaps[i].Symbol)
	}
	if len(syms) == 0 {
		return
	}
	ectx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	impacts, err := uc.eventImpact.EventImpacts(ectx, syms, asOf)
	if err != nil {
		uc.warnf("event impacts at %s: %v", asOf.Format("2006-01-02 15:04"), err)
		return
	}
	for i := range snaps {
		imp, ok := impacts[snaps[i].Symbol]
		if !ok {
			continue
		}
		if imp.DecayedImpact != nil && isFiniteNum(*imp.DecayedImpact) {
			if _, exists := snaps[i].Factor(FactorEventDecayedImpact); !exists {
				ensureFactors(&snaps[i])
				snaps[i].Factors[FactorEventDecayedImpact] = *imp.DecayedImpact
			}
		}
		if imp.ElapsedHours != nil && isFiniteNum(*imp.ElapsedHours) {
			if _, exists := snaps[i].Factor(FactorEventElapsedHours); !exists {
				ensureFactors(&snaps[i])
				snaps[i].Factors[FactorEventElapsedHours] = *imp.ElapsedHours
			}
		}
		if imp.HalfLifeHours != nil && isFiniteNum(*imp.HalfLifeHours) && *imp.HalfLifeHours > 0 {
			if _, exists := snaps[i].Factor(FactorEventHalfLifeHours); !exists {
				ensureFactors(&snaps[i])
				snaps[i].Factors[FactorEventHalfLifeHours] = *imp.HalfLifeHours
			}
		}
		if imp.CARReached75P != nil {
			if _, exists := snaps[i].Factor(FactorEventCAR75P); !exists {
				ensureFactors(&snaps[i])
				if *imp.CARReached75P {
					snaps[i].Factors[FactorEventCAR75P] = 1
				} else {
					snaps[i].Factors[FactorEventCAR75P] = 0
				}
			}
		}
	}
}

func ensureFactors(s *rules.Snapshot) {
	if s.Factors == nil {
		s.Factors = map[string]float64{}
	}
}

func ensureShortline(s *rules.Snapshot) {
	if s.Shortline == nil {
		s.Shortline = &rules.ShortlineFactors{}
	}
}

func isFiniteNum(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// negativeNews 经 NewsSource 取当日利空。端口未装配或整体失败时全部代码进
// missing；单只失败只影响该只。set 交集外的代码是「确无利空」，missing 交集内
// 的是「没查成」，两者不得混用。
func (uc *Usecase) negativeNews(ctx context.Context, symbols []string, asOf time.Time) (set, missing map[string]bool) {
	if uc.news == nil {
		return map[string]bool{}, symbolSet(symbols)
	}
	set, missing, err := uc.news.Negative(ctx, symbols, asOf)
	if err != nil {
		uc.warnf("negative news fetch at %s: %v（全部代码按缺失处理）", asOf.Format("2006-01-02 15:04"), err)
		return map[string]bool{}, symbolSet(symbols)
	}
	return set, missing
}

// attachNews 把当日利空挂到出口扫描的快照上。missing 的代码 NegativeNews 保持
// false 但记录到 rep/log：本轮利空出口对它们抑制（缺失不当「无利空」）。
func (uc *Usecase) attachNews(ctx context.Context, snaps []rules.Snapshot, symbols []string, asOf time.Time, rep *ScanReport) {
	set, missing := uc.negativeNews(ctx, symbols, asOf)
	for i := range snaps {
		if missing[snaps[i].Symbol] {
			continue
		}
		snaps[i].NegativeNews = set[snaps[i].Symbol]
	}
	if len(missing) > 0 {
		uc.warnf("negative news missing for %d symbols at %s（利空出口本轮对这些代码抑制）",
			len(missing), asOf.Format("2006-01-02 15:04"))
		if rep != nil {
			rep.Missing = append(rep.Missing, MissNegativeNews)
		}
	}
}

func (uc *Usecase) warnf(format string, args ...any) {
	if uc != nil && uc.log != nil {
		uc.log.Warnf(format, args...)
	}
}

func (uc *Usecase) infof(format string, args ...any) {
	if uc != nil && uc.log != nil {
		uc.log.Infof(format, args...)
	}
}

func symbolSet(symbols []string) map[string]bool {
	out := make(map[string]bool, len(symbols))
	for _, s := range symbols {
		out[s] = true
	}
	return out
}
