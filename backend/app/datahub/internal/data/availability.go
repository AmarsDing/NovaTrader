package data

import (
	"time"

	"server/app/datahub/internal/biz"
	"server/pkg/dataset"
)

// 多数源不给发布时刻，available_at 若一律留空，严格时点回测会把全部数据当成「可得时间未知」剔除。
// 这里只对公开时刻由交易制度决定的数据按规则推断，依据写进 evidence（rule: 前缀），与源头给出的证据可以区分：
//   - K 线：该根结束时刻，日线为 15:00；
//   - 复权因子：除权参考价由交易所盘前公布，取 09:20；
//   - 证券名称、ST、停牌：当日零点起生效；
//   - 财务公告：只知道公告日，当天早晚不明，保守取公告日最后一秒，即下一交易日才可用。
//
// 其余域（大宗、宏观、板块成分）没有可靠规则，保持未知。推断值绝不取采集时钟。
const (
	evidenceBar      = "rule:bar_close"
	evidenceAdj      = "rule:ex_right_price_published_preopen"
	evidenceSecurity = "rule:effective_from_trading_day"
	evidenceFinance  = "rule:end_of_announcement_date"
	// evidenceCorrection 标在同一业务键的后续修订上：修订晚于首版，何时公开不得而知，不能沿用首版的时刻。
	evidenceCorrection = "rule:later_revision_publication_unknown"
)

// ruleAvailability 按规则推断可得时刻。观察时刻早于推断值说明规则不适用（例如盘中提前拿到），保持未知。
func ruleAvailability(event, observed time.Time, payload any) (time.Time, string, bool) {
	var at time.Time
	var evidence string
	switch p := payload.(type) {
	case dataset.Bar:
		span, ok := barSpan(p.Freq)
		if !ok {
			return time.Time{}, "", false
		}
		at, evidence = p.Time.Add(span), evidenceBar
		if p.Freq == "1d" {
			at = day(p.Time).Add(15 * time.Hour)
		}
	case dataset.AdjFactor:
		at, evidence = day(p.Date).Add(9*time.Hour+20*time.Minute), evidenceAdj
	case dataset.Security:
		at, evidence = day(event), evidenceSecurity
	case biz.FinanceItem:
		if p.AnnDate.IsZero() {
			return time.Time{}, "", false
		}
		at, evidence = day(p.AnnDate).AddDate(0, 0, 1).Add(-time.Second), evidenceFinance
	default:
		return time.Time{}, "", false
	}
	if observed.Before(at) {
		return time.Time{}, "", false
	}
	return at, evidence, true
}

func barSpan(freq string) (time.Duration, bool) {
	switch freq {
	case "1d":
		return 0, true
	case "1m":
		return time.Minute, true
	case "5m":
		return 5 * time.Minute, true
	}
	return 0, false
}
