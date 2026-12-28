package biz

import (
	"context"
	"math"
	"sort"
	"time"

	"server/pkg/impact"
)

const (
	AlertReasonImportance = "importance"
	AlertReasonShift      = "sentiment_shift"

	AlertWarn     = "warn"
	AlertCritical = "critical"

	criticalShift = 0.8
	// 综合情感只看近 72 小时。
	CompositeWindow = 72 * time.Hour
)

// Shift 是某只股票在本条情报入库前后的综合情感。
type Shift struct {
	Stock  string  `json:"stock"`
	Before float64 `json:"before"`
	After  float64 `json:"after"`
}

func (s Shift) Delta() float64 { return math.Abs(s.After - s.Before) }

// Alert 是 intel.alert 的载荷。
type Alert struct {
	NewsID     int      `json:"news_id"`
	ClusterID  int      `json:"cluster_id"`
	Reason     string   `json:"reason"`
	Level      string   `json:"level"`
	Title      string   `json:"title"`
	Stocks     []string `json:"stocks"`
	EventType  string   `json:"event_type"`
	Sentiment  float64  `json:"sentiment"`
	Importance int      `json:"importance"`
	Shift      *Shift   `json:"shift,omitempty"`
	// 以下由 fillAlertImpact 填写。没有历史样本支持就不带这些字段，接收方据此写「没有可靠的幅度估计」。
	ImpactLowBP  *float64 `json:"impact_low_bp,omitempty"`  // 单次实际走势 80% 区间下沿，基点
	ImpactHighBP *float64 `json:"impact_high_bp,omitempty"` // 上沿
	Samples      int      `json:"samples,omitempty"`        // 同类历史事件数
	Action       string   `json:"action,omitempty"`         // 只在规则明确要求限制开仓或降仓时给出
}

// DecideAlert 按重要度或情绪突变判定是否告警。两者都命中时报重要度，并带上突变信息。
func DecideAlert(it *Item, s Score, links []Link, shifts []Shift, importanceAt int, shiftAt float64) *Alert {
	var biggest *Shift
	for i := range shifts {
		if biggest == nil || shifts[i].Delta() > biggest.Delta() {
			biggest = &shifts[i]
		}
	}
	a := &Alert{
		NewsID: it.ID, ClusterID: it.ClusterID, Title: it.Title,
		Stocks: stockTargets(links), EventType: s.EventType, Sentiment: s.Sentiment, Importance: s.Importance,
	}
	switch {
	case s.Importance >= importanceAt:
		a.Reason, a.Level = AlertReasonImportance, AlertWarn
		if s.Importance >= 5 {
			a.Level = AlertCritical
		}
		if biggest != nil && biggest.Delta() >= shiftAt {
			sh := *biggest
			a.Shift = &sh
		}
	case biggest != nil && biggest.Delta() >= shiftAt:
		a.Reason, a.Level = AlertReasonShift, AlertWarn
		if biggest.Delta() >= criticalShift {
			a.Level = AlertCritical
		}
		sh := *biggest
		a.Shift = &sh
	default:
		return nil
	}
	return a
}

// alertImpactTimeout 限制取行情和系数的时间，告警不能为等估计而延迟。
const alertImpactTimeout = 3 * time.Second

// fillAlertImpact 给只点名一只股票的公司事件补上影响区间、样本数和动作。
// 提到多只股票时分不清主次；行业、市场级事件的估计是对指数的，套到个股上会误导，两种都不填。
func (u *Usecase) fillAlertImpact(ctx context.Context, a *Alert, it *Item, s Score) {
	store, ok := u.repo.(EventImpactStore)
	if !ok || u.historyStore() == nil || len(a.Stocks) != 1 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, alertImpactTimeout)
	defer cancel()
	tax := ClassifyTaxonomy(it.Title, it.Content)
	if tax.Category != "CORP" {
		return
	}
	now := u.Now()
	in := EventAnalyzeInput{
		ClusterID: it.ClusterID, Title: it.Title, Content: it.Content, Kind: it.Kind, Source: it.Source,
		Sentiment: s.Sentiment, Importance: s.Importance, PublishTime: it.PublishTime, Subjects: a.Stocks,
	}
	at := in.PublishTime
	if at.IsZero() {
		at = now
	}
	// 同一件事说过几次，新颖度就要打几次折，否则旧闻重发会显示成全新的冲击。
	key := defaultThreadKey(tax, SelectSeedNodeKeys(it.Title, it.Content, tax), a.Stocks, it.ClusterID, at)
	if th, err := store.GetNarrativeThreadByKey(ctx, key); err == nil && th != nil {
		n, err := store.CountThreadEvents(ctx, th.ID)
		if err != nil {
			return
		}
		in.MentionRank = n + 1
	}
	prof := BuildEventImpactProfile(in, now)
	got := u.assessProfile(ctx, &prof, s.EventType, a.Stocks, false, nil, now)
	if e := got.Remaining; e != nil && got.NEvents > 0 {
		lo, hi := round4(e.PredLo80), round4(e.PredHi80)
		a.ImpactLowBP, a.ImpactHighBP, a.Samples = &lo, &hi, got.NEvents
	}
	a.Action = alertAction(got.Decision)
}

// alertAction 把限制性结论写成一句话。告警发出时不知道用户是否持有，所以两种情况都交代；「只提示」和加分不写。
func alertAction(d impact.Decision) string {
	head := ""
	switch d.Action {
	case impact.ActionBlock:
		head = "先不要新开仓或加仓；已持有的核对止损线"
	case impact.ActionReduce:
		head = "考虑降低仓位，由你确认"
	default:
		return ""
	}
	if len(d.Reasons) > 0 {
		head += "。依据：" + d.Reasons[0]
	}
	return head
}

func stockTargets(links []Link) []string {
	out := []string{}
	for _, l := range links {
		if l.TargetType == TargetStock {
			out = append(out, l.Target)
		}
	}
	return out
}

// topStock 返回置信度最高的个股，写回 news_sentiment.stock_code。
func topStock(links []Link) string {
	best, conf := "", -1.0
	for _, l := range links {
		if l.TargetType == TargetStock && l.Confidence > conf {
			best, conf = l.Target, l.Confidence
		}
	}
	return best
}

// HotWord 是热词排行的一项。
type HotWord struct {
	Type      string
	Target    string
	Count     int
	PrevCount int
	Score     float64
	// Series 是当前窗口等分后由早到晚每段的簇数（E-07）；没要时序为空。
	Series []int
}

// RankHotWords 得分 = 本窗口簇数 × log2(1 + (本窗口 + 1) / (上一窗口 + 1))。
func RankHotWords(now, prev map[[2]string]int, limit int) []HotWord {
	out := make([]HotWord, 0, len(now))
	for k, c := range now {
		p := prev[k]
		out = append(out, HotWord{
			Type: k[0], Target: k[1], Count: c, PrevCount: p,
			Score: round4(float64(c) * math.Log2(1+float64(c+1)/float64(p+1))),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Type+out[i].Target < out[j].Type+out[j].Target
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}
