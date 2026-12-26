package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/tradecal"
)

// 正反证据：一条信号固定给「支持 ≤3 条、反对 ≤3 条、什么情况说明判断错了」。
// 全部由已落库的字段和固定阈值得出，不经过大模型；每条带来源编号，查不到就说没找到。

const (
	caseMaxItems   = 3
	caseMinSamples = 30
	// CaseWinSample 是胜率取最近多少笔已平仓信号；同期基准要逐笔回看全市场，太多会拖慢页面。
	CaseWinSample = 60

	NoOpposeText = "没有找到反对的证据。这只说明现有数据里没有查到，不等于没有风险"
	NoSupportTxt = "没有找到支持的证据"
)

type CaseForecast struct {
	ID, Title, Grade, Action string
	Horizon                  int
	PointBp, LowBp, HighBp   float64
	ProbUp                   float64
}

type CaseRegime struct {
	AsOf             time.Time
	Stage, Overlay   string
	BrokenRate       *float64 // 0–1
	PrevLimitPremium *float64
}

type CaseOutcome struct {
	Win bool
	// Base 是同一买入日、同样天数，全市场上涨股票的占比；nil=行情不全算不出来。
	Base *float64
}

type SignalCaseFacts struct {
	SignalID                     int
	Symbol, Side, Strategy       string
	Entry, EntryHigh, Stop, Take float64
	RuleScore                    float64
	AIScore                      *float64
	AIDegraded                   bool
	Dims                         map[string]float64
	ValidUntil                   time.Time
	HoldDaysMax                  int
	Forecasts                    []CaseForecast
	Regime                       *CaseRegime
	Outcomes                     []CaseOutcome
	LastPrice                    *float64
	Missing                      []string
}

type CaseItem struct {
	Text   string `json:"text"`
	Source string `json:"source"`
	weight float64
}

// CaseWinRate 的胜率和基准必须成对展示，样本数随行。
type CaseWinRate struct {
	Samples     int      `json:"samples"`
	WinRate     *float64 `json:"win_rate"`
	Baseline    *float64 `json:"baseline"`
	BaseSamples int      `json:"baseline_samples"`
	Enough      bool     `json:"enough"`
	Text        string   `json:"text"`
}

type SignalCase struct {
	SignalID    int         `json:"signal_id"`
	Symbol      string      `json:"symbol"`
	Side        string      `json:"side"`
	Support     []CaseItem  `json:"support"`
	Oppose      []CaseItem  `json:"oppose"`
	SupportNote string      `json:"support_note,omitempty"`
	OpposeNote  string      `json:"oppose_note,omitempty"`
	WrongIf     []string    `json:"wrong_if"`
	WinRate     CaseWinRate `json:"win_rate"`
	Missing     []string    `json:"missing"`
}

var dimNames = map[string]string{"technical": "技术面", "news": "消息面", "capital": "资金面", "external": "外围"}

func buildWinRate(rows []CaseOutcome) CaseWinRate {
	out := CaseWinRate{Samples: len(rows), Enough: len(rows) >= caseMinSamples}
	if len(rows) == 0 {
		out.Text = "这套策略还没有已平仓的信号，没有胜率"
		return out
	}
	win, base := 0, 0.0
	for _, r := range rows {
		if r.Win {
			win++
		}
		if r.Base != nil {
			base += *r.Base
			out.BaseSamples++
		}
	}
	w := float64(win) / float64(len(rows))
	out.WinRate = &w
	baseText := "同期基准算不出来（缺全市场行情）"
	if out.BaseSamples > 0 {
		b := base / float64(out.BaseSamples)
		out.Baseline = &b
		baseText = fmt.Sprintf("同期随便买一只、拿同样天数，上涨的占 %.0f%%", b*100)
		if out.BaseSamples < len(rows) {
			baseText += fmt.Sprintf("（只覆盖 %d 笔）", out.BaseSamples)
		}
	}
	out.Text = fmt.Sprintf("最近 %d 笔胜率 %.0f%%；%s", len(rows), w*100, baseText)
	if !out.Enough {
		out.Text += fmt.Sprintf("。样本不足 %d 笔，不能据此判断", caseMinSamples)
	}
	return out
}

// BuildSignalCase 是纯函数：同样的事实永远得到同样的正反两栏。
func BuildSignalCase(f SignalCaseFacts) SignalCase {
	out := SignalCase{SignalID: f.SignalID, Symbol: f.Symbol, Side: f.Side, Support: []CaseItem{}, Oppose: []CaseItem{}, WrongIf: []string{}, Missing: append([]string{}, f.Missing...), WinRate: buildWinRate(f.Outcomes)}
	buy := f.Side == "buy"
	add := func(support bool, weight float64, source, format string, args ...any) {
		it := CaseItem{Text: fmt.Sprintf(format, args...), Source: source, weight: weight}
		if support {
			out.Support = append(out.Support, it)
		} else {
			out.Oppose = append(out.Oppose, it)
		}
	}
	for _, fc := range f.Forecasts {
		src := "forecast:" + fc.ID
		if fc.Action == "block_open" || fc.Action == "reduce" {
			add(!buy, 5, src, "「%s」触发了风险规则，建议动作：%s", fc.Title, caseAction(fc.Action))
			continue
		}
		// C/D 级只有方向先验，A/B 级但涨跌各半，都不能算证据。
		if (fc.Grade != "A" && fc.Grade != "B") || math.Abs(fc.ProbUp-0.5) < 0.1 {
			continue
		}
		add((fc.ProbUp > 0.5) == buy, 3+math.Abs(fc.ProbUp-0.5)*2, src, "「%s」：历史上同类事件 %d 日平均超额 %+.1f%%，跑赢概率 %.0f%%，单次可能 %+.1f%% 到 %+.1f%%（证据 %s 级）",
			fc.Title, fc.Horizon, fc.PointBp/100, fc.ProbUp*100, fc.LowBp/100, fc.HighBp/100, fc.Grade)
	}
	if buy {
		keys := make([]string, 0, len(f.Dims))
		for k := range f.Dims {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v, name := f.Dims[k], dimNames[k]
			if name == "" || math.IsNaN(v) {
				continue
			}
			if v >= 70 {
				add(true, 1+(v-70)/30, "signal.dims."+k, "%s评分 %.0f 分，达到 70 分", name, v)
			} else if v <= 40 {
				add(false, 1+(40-v)/40, "signal.dims."+k, "%s评分只有 %.0f 分，不到 40 分", name, v)
			}
		}
		if r := f.Regime; r != nil {
			src := "regime:" + r.AsOf.UTC().Format("2006-01-02T15:04")
			if r.BrokenRate != nil && *r.BrokenRate >= 0.35 {
				add(false, 2.5, src, "全市场炸板率 %.0f%%，追强势股容易被套", *r.BrokenRate*100)
			}
			if r.PrevLimitPremium != nil {
				// 字段是小数，0.02 表示 2%。
				if *r.PrevLimitPremium < 0 {
					add(false, 2, src, "昨日涨停股今天平均亏 %.1f%%，接力环境差", -*r.PrevLimitPremium*100)
				} else if *r.PrevLimitPremium >= 0.02 {
					add(true, 1.5, src, "昨日涨停股今天平均赚 %.1f%%，接力环境较好", *r.PrevLimitPremium*100)
				}
			}
			switch r.Stage {
			case "ice":
				add(false, 1.8, src, "市场情绪处于冰点")
			case "fade":
				add(false, 1.8, src, "市场情绪正在退潮")
			case "recover", "warm":
				add(true, 1.2, src, "市场情绪在回暖")
			}
			if r.Overlay != "" && r.Overlay != "normal" {
				add(false, 2.2, src, "外围处于异常状态（%s）", r.Overlay)
			}
		}
		if f.Entry > f.Stop && f.Stop > 0 && f.Take > f.Entry {
			rr := (f.Take - f.Entry) / (f.Entry - f.Stop)
			if rr >= 2 {
				add(true, 1.1, "signal.prices", "到目标价赚的是到止损价亏的 %.1f 倍", rr)
			} else if rr < 1 {
				add(false, 2, "signal.prices", "到目标价赚的只有到止损价亏的 %.1f 倍，不划算", rr)
			}
		}
		if f.LastPrice != nil && f.EntryHigh > 0 && *f.LastPrice > f.EntryHigh {
			add(false, 3, "quote", "现价 %.2f 已高过入场区间上沿 %.2f，追高会压缩赔率", *f.LastPrice, f.EntryHigh)
		}
	}
	if f.RuleScore >= 80 {
		add(true, 1.6, "signal.rule_score", "策略规则得分 %.0f 分", f.RuleScore)
	}
	if f.AIDegraded {
		add(false, 1.7, "signal.ai_degraded", "出信号时模型研判不完整，只有规则在起作用")
	} else if f.AIScore != nil && *f.AIScore < 50 {
		add(false, 1.6, "signal.ai_score", "模型研判只给了 %.0f 分，和规则意见不一致", *f.AIScore)
	}
	// 胜率只有样本够、又有同期基准时才能当证据。
	if w := out.WinRate; w.Enough && w.WinRate != nil && w.Baseline != nil && w.BaseSamples >= caseMinSamples {
		diff := *w.WinRate - *w.Baseline
		if diff < 0 {
			add(false, 2.8, "signals.closed", "这套策略最近 %d 笔胜率 %.0f%%，还不如同期随便买的 %.0f%%", w.Samples, *w.WinRate*100, *w.Baseline*100)
		} else if diff >= 0.05 {
			add(true, 1.9, "signals.closed", "这套策略最近 %d 笔胜率 %.0f%%，高于同期随便买的 %.0f%%", w.Samples, *w.WinRate*100, *w.Baseline*100)
		}
	}
	trim := func(items []CaseItem) []CaseItem {
		sort.SliceStable(items, func(i, j int) bool { return items[i].weight > items[j].weight })
		if len(items) > caseMaxItems {
			items = items[:caseMaxItems]
		}
		return items
	}
	out.Support, out.Oppose = trim(out.Support), trim(out.Oppose)
	if len(out.Support) == 0 {
		out.SupportNote = NoSupportTxt
	}
	if len(out.Oppose) == 0 {
		out.OpposeNote = NoOpposeText
	}
	if buy && f.Stop > 0 {
		out.WrongIf = append(out.WrongIf, fmt.Sprintf("价格跌到止损价 %.2f", f.Stop))
	}
	if !buy && f.EntryHigh > 0 {
		out.WrongIf = append(out.WrongIf, fmt.Sprintf("价格重新站上 %.2f", f.EntryHigh))
	}
	if f.HoldDaysMax > 0 && buy {
		out.WrongIf = append(out.WrongIf, fmt.Sprintf("买入后 %d 个交易日还没有到目标价 %.2f", f.HoldDaysMax, f.Take))
	}
	if !f.ValidUntil.IsZero() {
		out.WrongIf = append(out.WrongIf, "到 "+f.ValidUntil.In(tradecal.Shanghai()).Format("01-02 15:04")+" 仍没有进入入场区间，信号作废")
	}
	return out
}

func caseAction(a string) string {
	switch strings.ToLower(a) {
	case "block_open":
		return "不要新开仓"
	case "reduce":
		return "减仓"
	}
	return "先核实风险"
}

// SignalCaseSource 读一条信号的全部事实；读不到的项写进 Missing，不编。
type SignalCaseSource interface {
	SignalCaseFacts(ctx context.Context, signalID int, now time.Time) (SignalCaseFacts, error)
}

func (e *Engine) SignalCase(ctx context.Context, signalID int) (SignalCase, error) {
	src, ok := e.store.(SignalCaseSource)
	if !ok || signalID <= 0 {
		return SignalCase{}, fmt.Errorf("%w: 信号编号无效", ErrInvalid)
	}
	f, err := src.SignalCaseFacts(ctx, signalID, e.clock())
	if err != nil {
		return SignalCase{}, err
	}
	return BuildSignalCase(f), nil
}
