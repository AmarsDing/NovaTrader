package biz

import (
	"context"
	"math"
	"time"

	"server/pkg/rules"
)

// 触发重新研判的「事实有实质变化」阈值。
const (
	rejudgePriceMove = 0.02 // 现价相对上次研判变动 2%
	rejudgeRuleMove  = 8.0  // 规则分变动 8 分
)

// verdict 是某只票某个策略当日最近一次有效研判及其当时的事实。
type verdict struct {
	out   AnalyzeOutput
	at    time.Time
	price float64
	rule  float64
	stage rules.Stage
	n     int
}

// judgeAll 返回与 idx 一一对应的研判（nil 表示模型不可用）和真正发出的调用数。
//
// 模型打分带噪声：同一份事实每分钟重问一次、谁先过线就入选，等于一天取两百多次抽样的最大值
// （均值 50、标准差 4 的票全天入选率约 42%，单次只有 0.2%）。因此当日研判落定后沿用，只有事实
// 发生实质变化、且距上次够久、且没到当日次数上限时才重问。
func (uc *Usecase) judgeAll(ctx context.Context, ranked []rules.Candidate, idx []int, trace string, asOf time.Time, p Params) ([]*AnalyzeOutput, int) {
	outs := make([]*AnalyzeOutput, len(idx))
	if uc.analyzer == nil || len(idx) == 0 {
		return outs, 0
	}
	day := tradeDay(asOf)
	uc.aiMu.Lock()
	if uc.aiMemo == nil || !uc.aiDay.Equal(day) {
		uc.aiDay, uc.aiMemo = day, map[string]*verdict{}
	}
	var ask, pos []int
	for k, i := range idx {
		if v := uc.aiMemo[verdictKey(ranked[i])]; v != nil && !v.stale(ranked[i], asOf, p) {
			out := v.out
			outs[k] = &out
			continue
		}
		ask, pos = append(ask, i), append(pos, k)
	}
	uc.aiMu.Unlock()

	fresh := uc.analyzeAll(ctx, ranked, ask, trace, asOf)
	uc.aiMu.Lock()
	defer uc.aiMu.Unlock()
	for j, out := range fresh {
		outs[pos[j]] = out
		if out == nil || out.Degraded {
			continue // 模型不可用不是研判，下一轮照常再问
		}
		c := ranked[ask[j]]
		n := 1
		if prev := uc.aiMemo[verdictKey(c)]; prev != nil {
			n = prev.n + 1
		}
		uc.aiMemo[verdictKey(c)] = &verdict{
			out: *out, at: asOf, price: c.Snapshot.Last(), rule: c.Score, stage: c.Snapshot.Stage, n: n,
		}
	}
	return outs, len(ask)
}

func verdictKey(c rules.Candidate) string { return c.Snapshot.Symbol + "|" + c.Strategy.Name() }

func (v *verdict) stale(c rules.Candidate, now time.Time, p Params) bool {
	if v.n >= p.AIDailyMax || now.Sub(v.at) < p.AIRescoreGap {
		return false
	}
	if v.out.Discarded { // 输出不合格不代表看空，间隔够了允许重试
		return true
	}
	return v.stage != c.Snapshot.Stage ||
		math.Abs(c.Score-v.rule) >= rejudgeRuleMove ||
		(v.price > 0 && math.Abs(c.Snapshot.Last()/v.price-1) >= rejudgePriceMove)
}
