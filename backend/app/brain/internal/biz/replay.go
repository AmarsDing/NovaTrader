package biz

import "time"

// replay.go —— 历史回放的隔离。
//
// 对过去的时点做研判时，行情和情报按 asOf 截断，但模型自己可能在训练语料里见过后来的走势，
// 这种事后知识截不掉。回放结果要打标记、单独归类，不进影子榜和校准样本，也不出下单卡。

// replayAge 早于此的时点按回放处理。盘中和当天补跑不算。
const replayAge = 24 * time.Hour

// decisionReplay 是回放研判在 agent_decisions 里的类型。
const decisionReplay = "analyze_replay"

func isReplay(asOf, now time.Time) bool { return !asOf.IsZero() && now.Sub(asOf) > replayAge }

// leakageRisk 按模型知识截止日判断回放分数的可信程度。
func leakageRisk(asOf, cutoff time.Time) string {
	switch {
	case cutoff.IsZero():
		return "unknown"
	case asOf.After(cutoff):
		return "low"
	default:
		return "high"
	}
}

func (uc *Usecase) markReplay(a *Analysis, asOf time.Time) {
	if !isReplay(asOf, uc.now()) {
		return
	}
	a.Replay = true
	a.LeakageRisk = leakageRisk(asOf, uc.settings().ModelCutoff)
}

// pointInTime 去掉股票档案里只有当前值的字段：stock_basic 不存历史，回放时的流通市值、市盈率是今天的。
func pointInTime(info *StockInfo, replay bool) *StockInfo {
	if info == nil || !replay {
		return info
	}
	c := *info
	c.CircMV, c.PE = nil, nil
	return &c
}

// decisionScore 决定落库的 kind 和分数。降级时的综合分其实是规则分，回放分含事后知识，
// 两者记成 AI 置信度会污染影子榜和校准，所以只留在 content 里。
func decisionScore(a *Analysis) (kind string, score *float64) {
	if a.Replay {
		return decisionReplay, nil
	}
	if a.Degraded || a.Discarded {
		return "analyze", nil
	}
	v := a.Composite
	return "analyze", &v
}
