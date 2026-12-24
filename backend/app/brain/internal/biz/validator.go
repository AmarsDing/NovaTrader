package biz

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"server/pkg/ashare"
	"server/pkg/symbol"
)

// validator.go —— Dexter 风格确定性 Go Validator 与安全动态内联预填卡生成器。
//
// 职责（不可违背 AI 安全红线）：
// 1. 对 LLM 产出的每个价格、涨跌幅、入场/止损/止盈区间与数字声称，按权威行情快照与 A 股涨跌停规则做确定性校验；
// 2. 校验不通过时触发 1 次定向纠偏（Repair），纠偏后仍不通过则显式打标 degraded=true 并保留失败检查明细；
// 3. 仅由确定性 Go 规则生成动态内联预填卡片（prefill_order_trial / set_alert_rule / evidence_jump），
//    严格只读/预填，绝不自动下单。

// MarketSnapshot 是校验器与内联卡片使用的权威行情快照。
// 遵循「没取到≠0」：所有可能缺失的标量均使用指针，nil 表示缺失而非 0。
type MarketSnapshot struct {
	Symbol    string   `json:"symbol"`
	Name      string   `json:"name,omitempty"`
	LastPrice *float64 `json:"last_price,omitempty"`
	PrevClose *float64 `json:"prev_close,omitempty"`
	PctChg    *float64 `json:"pct_chg,omitempty"`
	LimitUp   *float64 `json:"limit_up,omitempty"`
	LimitDown *float64 `json:"limit_down,omitempty"`
	LimitPct  float64  `json:"limit_pct"` // 0.05 / 0.10 / 0.20 / 0.30
	ATR14     *float64 `json:"atr14,omitempty"`
	MA5       *float64 `json:"ma5,omitempty"`
	MA20      *float64 `json:"ma20,omitempty"`
	High20    *float64 `json:"high20,omitempty"`
	Low20     *float64 `json:"low20,omitempty"`
}

// LevelClaim 是待校验的入场/止损/止盈价位声称（来源于结构化字段或文本抽取）。
type LevelClaim struct {
	Entry      *float64 `json:"entry,omitempty"`
	StopLoss   *float64 `json:"stop_loss,omitempty"`
	TakeProfit *float64 `json:"take_profit,omitempty"`
}

// ValidationCheck 是一条确定性核验记录。
type ValidationCheck struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`               // price_match / pct_change_match / level_ordering / price_limit / fact_grounding
	Field    string `json:"field"`              // 字段归属，如 summary / debate.bull[0] / levels
	Claim    string `json:"claim"`              // 抽取到的原始声称
	Expected string `json:"expected,omitempty"` // 权威快照对照值或规则约束
	Passed   bool   `json:"passed"`
	Severity string `json:"severity"` // error / warn
	Message  string `json:"message"`
}

// ValidationReport 汇总 Dexter 确定性自验证的完整结论。
type ValidationReport struct {
	Passed          bool              `json:"passed"`
	Degraded        bool              `json:"degraded"`
	RepairAttempted bool              `json:"repair_attempted"`
	RepairSucceeded bool              `json:"repair_succeeded"`
	Checks          []ValidationCheck `json:"checks"`
	FailedCount     int               `json:"failed_count"`
	Summary         string            `json:"summary"`
}

// InlineCard 是随行 AI 抽屉的安全动态内联卡片（严格只读/预填，严禁自动执行）。
type InlineCard struct {
	ID              string         `json:"id"`
	Type            string         `json:"type"` // prefill_order_trial / set_alert_rule / evidence_jump
	Title           string         `json:"title"`
	Subtitle        string         `json:"subtitle,omitempty"`
	Symbol          string         `json:"symbol,omitempty"`
	ReadOnlyPrefill bool           `json:"read_only_prefill"`
	AutoExecute     bool           `json:"auto_execute"` // 恒为 false
	Payload         map[string]any `json:"payload"`
}

// AShareLimitPct 返回某交易日的涨跌停幅度（0.05/0.10/0.20/0.30）。规则唯一出处是 pkg/ashare：
// 自己维护代码前缀曾漏掉 302 创业板（按 10% 算），也没跟上主板 ST 2026-07-06 起放宽到 10%。
func AShareLimitPct(sym, name string, day time.Time) float64 {
	raw := strings.TrimSpace(sym)
	if p, err := symbol.ParseAShare(raw); err == nil {
		raw = p.Tongdaxin()
	}
	if day.IsZero() {
		day = time.Now()
	}
	st := strings.Contains(strings.ToUpper(name), "ST")
	pct, err := ashare.RatioOn(raw, st, day)
	if err != nil {
		return 0.10
	}
	return pct
}

// BuildMarketSnapshot 从事实包与原始日线组装权威行情快照；缺失项严格保持 nil。
func BuildMarketSnapshot(pack *FactPack, bars []Bar) MarketSnapshot {
	snap := MarketSnapshot{
		Symbol:   pack.Symbol,
		Name:     pack.Name,
		LimitPct: AShareLimitPct(pack.Symbol, pack.Name, pack.AsOf),
	}
	for _, f := range pack.Facts {
		if f.Text != "" {
			continue
		}
		v := f.Value
		switch f.ID {
		case "F:close":
			if snap.LastPrice == nil {
				snap.LastPrice = f64Ptr(round(v, 2))
			}
		case "F:m06_last": // 盘中现价优先于上一根日线收盘
			snap.LastPrice = f64Ptr(round(v, 2))
		case "F:prev_close", "F:m06_prev_close":
			snap.PrevClose = f64Ptr(round(v, 2))
		case "F:pct_chg":
			snap.PctChg = f64Ptr(round(v, 2))
		case "F:atr14":
			snap.ATR14 = f64Ptr(round(v, 2))
		case "F:ma5":
			snap.MA5 = f64Ptr(round(v, 2))
		case "F:ma20":
			snap.MA20 = f64Ptr(round(v, 2))
		case "F:high20":
			snap.High20 = f64Ptr(round(v, 2))
		case "F:low20":
			snap.Low20 = f64Ptr(round(v, 2))
		}
	}
	if len(bars) >= 1 && snap.LastPrice == nil && bars[len(bars)-1].Close > 0 {
		snap.LastPrice = f64Ptr(round(bars[len(bars)-1].Close, 2))
	}
	if len(bars) >= 2 && snap.PrevClose == nil && bars[len(bars)-2].Close > 0 {
		snap.PrevClose = f64Ptr(round(bars[len(bars)-2].Close, 2))
	}
	if snap.PrevClose == nil && snap.LastPrice != nil && snap.PctChg != nil {
		denom := 1.0 + (*snap.PctChg / 100.0)
		if denom > 0.01 {
			snap.PrevClose = f64Ptr(round(*snap.LastPrice/denom, 2))
		}
	}
	if snap.PrevClose != nil && *snap.PrevClose > 0 {
		up, dn := ashare.Limit(*snap.PrevClose, snap.LimitPct)
		snap.LimitUp = &up
		snap.LimitDown = &dn
	}
	return snap
}

// DeterministicValidator 执行无模型参与的纯 Go 确定性数值核验。
type DeterministicValidator struct {
	PriceRelTol  float64 // 默认 0.005 (0.5%)
	PriceAbsTol  float64 // 默认 0.02 元
	PctAbsTol    float64 // 默认 0.15 个百分点
}

func NewDeterministicValidator() *DeterministicValidator {
	return &DeterministicValidator{
		PriceRelTol: 0.005,
		PriceAbsTol: 0.02,
		PctAbsTol:   0.15,
	}
}

var (
	// 抽取「现价/收盘价/最新价/股价」价格声称（通过前缀组排除入场/止损/止盈/目标/均价）
	spotPriceRe = regexp.MustCompile(`(入场|买入|止损|止盈|目标|均|昨)?(最新收盘价|最新价|收盘价|当前价格|当前价|现价|股价|现报)\s*[:：为约]?\s*(\d+(?:\.\d+)?)\s*元?`)
	// 抽取入场/止损/止盈价位声称
	entryLevelRe = regexp.MustCompile(`(?:入场价?|买入价?|买点|建仓价?)\s*[:：为约]?\s*(\d+(?:\.\d+)?)\s*元?`)
	stopLevelRe  = regexp.MustCompile(`(?:止损价?|防守位|止损位)\s*[:：为约]?\s*(\d+(?:\.\d+)?)\s*元?`)
	tpLevelRe    = regexp.MustCompile(`(?:止盈价?|目标价?|止盈位)\s*[:：为约]?\s*(\d+(?:\.\d+)?)\s*元?`)
	// 抽取当日涨跌幅声称（通过前缀组显式区分 5日/竞价/板块 等非个股当日涨跌幅）
	pctClaimRe = regexp.MustCompile(`(近?\d+日|竞价|板块平均|板块|离岸人民币|黄金|今日|当日)?(涨跌幅|收涨|收跌|上涨|下跌|涨幅|跌幅)\s*[:：为约]?\s*([+-]?\d+(?:\.\d+)?)%`)
)

// stockSubject 判断涨跌幅前文的主语是不是这只股票：句首、标点后，或明写股价、该股。
func stockSubject(before string) bool {
	t := strings.TrimSpace(before)
	if t == "" {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(t)
	if unicode.IsPunct(r) || unicode.IsSymbol(r) {
		return true
	}
	for _, s := range []string{"股价", "该股", "个股", "收盘", "现价", "全天"} {
		if strings.HasSuffix(t, s) {
			return true
		}
	}
	return false
}

// ExtractLevelClaims 从文本中抽取入场/止损/止盈价位，并与显式传入的 LevelClaim 合并（显式优先）。
func ExtractLevelClaims(explicit *LevelClaim, texts ...string) LevelClaim {
	var out LevelClaim
	if explicit != nil {
		out = *explicit
	}
	joined := strings.Join(texts, "\n")
	if out.Entry == nil {
		if m := entryLevelRe.FindStringSubmatch(joined); len(m) == 2 {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				out.Entry = &v
			}
		}
	}
	if out.StopLoss == nil {
		if m := stopLevelRe.FindStringSubmatch(joined); len(m) == 2 {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				out.StopLoss = &v
			}
		}
	}
	if out.TakeProfit == nil {
		if m := tpLevelRe.FindStringSubmatch(joined); len(m) == 2 {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				out.TakeProfit = &v
			}
		}
	}
	return out
}

// ValidateField 是待核验的一个具名文本字段。
type ValidateField struct {
	Name string
	Text string
}

// Validate 对一组输出字段与可选交易价位做全量确定性校验。
func (v *DeterministicValidator) Validate(pack *FactPack, snap MarketSnapshot, fields []ValidateField, explicitLevels *LevelClaim) ValidationReport {
	var checks []ValidationCheck
	seq := 0
	nextID := func(prefix string) string {
		seq++
		return fmt.Sprintf("chk-%s-%d", prefix, seq)
	}

	var allTexts []string
	for _, f := range fields {
		if strings.TrimSpace(f.Text) != "" {
			allTexts = append(allTexts, f.Text)
		}
	}
	levels := ExtractLevelClaims(explicitLevels, allTexts...)

	// 1. 核验文本中显式提及的现价/收盘价是否匹配权威快照 + 涨跌停笼子
	for _, f := range fields {
		for _, m := range spotPriceRe.FindAllStringSubmatch(f.Text, -1) {
			if len(m) < 4 || m[1] != "" {
				continue
			}
			claimed, err := strconv.ParseFloat(m[3], 64)
			if err != nil {
				continue
			}
			if snap.LastPrice != nil {
				ok := v.priceMatches(claimed, *snap.LastPrice)
				msg := fmt.Sprintf("价格声称 %.2f 匹配权威快照 %.2f", claimed, *snap.LastPrice)
				if !ok {
					msg = fmt.Sprintf("价格声称 %.2f 偏离权威快照 %.2f（超出容差）", claimed, *snap.LastPrice)
				}
				checks = append(checks, ValidationCheck{
					ID: nextID("price"), Kind: "price_match", Field: f.Name,
					Claim: m[0], Expected: fmt.Sprintf("%.2f", *snap.LastPrice),
					Passed: ok, Severity: "error", Message: msg,
				})
			}
			if snap.LimitDown != nil && snap.LimitUp != nil {
				inBand := claimed >= *snap.LimitDown-1e-6 && claimed <= *snap.LimitUp+1e-6
				msg := fmt.Sprintf("价格 %.2f 位于 A 股涨跌停区间 [%.2f, %.2f]", claimed, *snap.LimitDown, *snap.LimitUp)
				if !inBand {
					msg = fmt.Sprintf("价格 %.2f 超出 A 股涨跌停区间 [%.2f, %.2f]", claimed, *snap.LimitDown, *snap.LimitUp)
				}
				checks = append(checks, ValidationCheck{
					ID: nextID("limit"), Kind: "price_limit", Field: f.Name,
					Claim: m[0], Expected: fmt.Sprintf("[%.2f, %.2f]", *snap.LimitDown, *snap.LimitUp),
					Passed: inBand, Severity: "error", Message: msg,
				})
			}
		}
	}

	// 2. 核验文本中显式提及的涨跌幅是否匹配权威快照且未超 A 股涨跌停幅度
	for _, f := range fields {
		for _, loc := range pctClaimRe.FindAllStringSubmatchIndex(f.Text, -1) {
			m := make([]string, 4)
			for i := range m {
				if loc[2*i] >= 0 {
					m[i] = f.Text[loc[2*i]:loc[2*i+1]]
				}
			}
			prefix, kw, rawNum := m[1], m[2], m[3]
			if prefix != "" && prefix != "今日" && prefix != "当日" {
				continue
			}
			// 「营收上涨 12.4%」「行业涨幅 3%」的主语不是股价，不能拿个股涨跌停去卡，
			// 否则正确的句子被判越界，再被纠偏改掉。
			if prefix == "" && !stockSubject(f.Text[:loc[0]]) {
				continue
			}
			claimed, err := strconv.ParseFloat(rawNum, 64)
			if err != nil {
				continue
			}
			if (kw == "收跌" || kw == "下跌" || kw == "跌幅") && claimed > 0 {
				claimed = -claimed
			}
			maxLimitPct := snap.LimitPct*100.0 + 0.25
			if math.Abs(claimed) > maxLimitPct {
				checks = append(checks, ValidationCheck{
					ID: nextID("pctlimit"), Kind: "price_limit", Field: f.Name,
					Claim: strings.TrimSpace(m[0]), Expected: fmt.Sprintf("±%.0f%%", snap.LimitPct*100),
					Passed: false, Severity: "error",
					Message: fmt.Sprintf("涨跌幅声称 %.2f%% 超出该板块涨跌停幅度 ±%.0f%%", claimed, snap.LimitPct*100),
				})
			}
			if snap.PctChg != nil {
				ok := math.Abs(claimed-*snap.PctChg) <= v.PctAbsTol
				msg := fmt.Sprintf("涨跌幅 %.2f%% 匹配权威快照 %.2f%%", claimed, *snap.PctChg)
				if !ok {
					msg = fmt.Sprintf("涨跌幅 %.2f%% 偏离权威快照 %.2f%%", claimed, *snap.PctChg)
				}
				checks = append(checks, ValidationCheck{
					ID: nextID("pct"), Kind: "pct_change_match", Field: f.Name,
					Claim: strings.TrimSpace(m[0]), Expected: fmt.Sprintf("%.2f%%", *snap.PctChg),
					Passed: ok, Severity: "error", Message: msg,
				})
			}
		}
	}

	// 3. 核验入场/止损/止盈单调顺序（严格 stop < entry < take_profit）及 A 股涨跌停界限
	if levels.Entry != nil || levels.StopLoss != nil || levels.TakeProfit != nil {
		checks = append(checks, v.validateLevels(levels, snap, nextID)...)
	}

	// 4. 事实包全量数字出处核验（复用 numberSet 真实量纲校验 + 算式重算）
	if pack != nil {
		nums := packNumbers(pack)
		// 同时允许经过前面校验合法的 levels 数值本身通过，避免合法推导出的参考位被误伤
		for _, f := range fields {
			if strings.TrimSpace(f.Text) == "" {
				continue
			}
			_, evItems, omitted := nums.scrubText(f.Text)
			if omitted > 0 {
				for _, it := range evItems {
					if it.Verdict != "omitted" && it.Verdict != "magnitude" {
						continue
					}
					if v.isValidatedLevelToken(it.Span, levels) {
						continue
					}
					msg := fmt.Sprintf("数字 %s 在权威事实包中无出处", it.Span)
					if it.Verdict == "omitted" && it.Match != "" {
						msg = it.Match
					}
					if it.Verdict == "magnitude" {
						msg = fmt.Sprintf("数字 %s 发生量级畸变（%s）", it.Span, it.Match)
					}
					checks = append(checks, ValidationCheck{
						ID: nextID("fact"), Kind: "fact_grounding", Field: f.Name,
						Claim: it.Span, Expected: it.Match,
						Passed: false, Severity: "error", Message: msg,
					})
				}
			} else {
				checks = append(checks, ValidationCheck{
					ID: nextID("fact"), Kind: "fact_grounding", Field: f.Name,
					Claim: "all_numbers", Passed: true, Severity: "error",
					Message: fmt.Sprintf("%s 内所有数字均命中事实包或算式重算", f.Name),
				})
			}
		}
	}

	failed := 0
	for _, c := range checks {
		if !c.Passed && c.Severity == "error" {
			failed++
		}
	}
	rep := ValidationReport{
		Passed:      failed == 0,
		Degraded:    failed > 0,
		Checks:      checks,
		FailedCount: failed,
	}
	if rep.Passed {
		rep.Summary = fmt.Sprintf("确定性校验通过（共 %d 项）", len(checks))
	} else {
		rep.Summary = fmt.Sprintf("确定性校验未通过（%d/%d 项失败）", failed, len(checks))
	}
	return rep
}

func (v *DeterministicValidator) validateLevels(lv LevelClaim, snap MarketSnapshot, nextID func(string) string) []ValidationCheck {
	var checks []ValidationCheck
	if lv.StopLoss != nil && lv.Entry != nil {
		ok := *lv.StopLoss > 0 && *lv.StopLoss < *lv.Entry
		msg := fmt.Sprintf("止损 %.2f < 入场 %.2f", *lv.StopLoss, *lv.Entry)
		if !ok {
			msg = fmt.Sprintf("价位顺序非法：止损 %.2f 必须严格小于入场 %.2f", *lv.StopLoss, *lv.Entry)
		}
		checks = append(checks, ValidationCheck{
			ID: nextID("ord"), Kind: "level_ordering", Field: "levels",
			Claim: fmt.Sprintf("stop=%.2f, entry=%.2f", *lv.StopLoss, *lv.Entry),
			Expected: "stop < entry", Passed: ok, Severity: "error", Message: msg,
		})
	}
	if lv.Entry != nil && lv.TakeProfit != nil {
		ok := *lv.Entry > 0 && *lv.Entry < *lv.TakeProfit
		msg := fmt.Sprintf("入场 %.2f < 止盈 %.2f", *lv.Entry, *lv.TakeProfit)
		if !ok {
			msg = fmt.Sprintf("价位顺序非法：入场 %.2f 必须严格小于止盈 %.2f", *lv.Entry, *lv.TakeProfit)
		}
		checks = append(checks, ValidationCheck{
			ID: nextID("ord"), Kind: "level_ordering", Field: "levels",
			Claim: fmt.Sprintf("entry=%.2f, take_profit=%.2f", *lv.Entry, *lv.TakeProfit),
			Expected: "entry < take_profit", Passed: ok, Severity: "error", Message: msg,
		})
	}
	if lv.StopLoss != nil && lv.TakeProfit != nil && lv.Entry == nil {
		ok := *lv.StopLoss > 0 && *lv.StopLoss < *lv.TakeProfit
		msg := fmt.Sprintf("止损 %.2f < 止盈 %.2f", *lv.StopLoss, *lv.TakeProfit)
		if !ok {
			msg = fmt.Sprintf("价位顺序非法：止损 %.2f 必须严格小于止盈 %.2f", *lv.StopLoss, *lv.TakeProfit)
		}
		checks = append(checks, ValidationCheck{
			ID: nextID("ord"), Kind: "level_ordering", Field: "levels",
			Claim: fmt.Sprintf("stop=%.2f, take_profit=%.2f", *lv.StopLoss, *lv.TakeProfit),
			Expected: "stop < take_profit", Passed: ok, Severity: "error", Message: msg,
		})
	}

	// A 股当日涨跌停约束：入场价与止损价须位于 [LimitDown, LimitUp]；
	// 止盈为跨日目标价（按总方案 §3.1 严禁截断到当日涨停），仅校验须大于跌停且不超过合理跨日上限（5×单日涨停幅度）。
	if snap.LimitDown != nil && snap.LimitUp != nil {
		if lv.Entry != nil {
			ok := *lv.Entry >= *snap.LimitDown-1e-6 && *lv.Entry <= *snap.LimitUp+1e-6
			msg := fmt.Sprintf("入场价 %.2f 在当日涨跌停区间 [%.2f, %.2f] 内", *lv.Entry, *snap.LimitDown, *snap.LimitUp)
			if !ok {
				msg = fmt.Sprintf("入场价 %.2f 超出当日涨跌停区间 [%.2f, %.2f]", *lv.Entry, *snap.LimitDown, *snap.LimitUp)
			}
			checks = append(checks, ValidationCheck{
				ID: nextID("lim"), Kind: "price_limit", Field: "levels.entry",
				Claim: fmt.Sprintf("%.2f", *lv.Entry), Expected: fmt.Sprintf("[%.2f, %.2f]", *snap.LimitDown, *snap.LimitUp),
				Passed: ok, Severity: "error", Message: msg,
			})
		}
		if lv.StopLoss != nil {
			ok := *lv.StopLoss >= *snap.LimitDown-1e-6 && *lv.StopLoss <= *snap.LimitUp+1e-6
			msg := fmt.Sprintf("止损价 %.2f 在当日涨跌停区间 [%.2f, %.2f] 内", *lv.StopLoss, *snap.LimitDown, *snap.LimitUp)
			if !ok {
				msg = fmt.Sprintf("止损价 %.2f 超出当日涨跌停区间 [%.2f, %.2f]", *lv.StopLoss, *snap.LimitDown, *snap.LimitUp)
			}
			checks = append(checks, ValidationCheck{
				ID: nextID("lim"), Kind: "price_limit", Field: "levels.stop_loss",
				Claim: fmt.Sprintf("%.2f", *lv.StopLoss), Expected: fmt.Sprintf("[%.2f, %.2f]", *snap.LimitDown, *snap.LimitUp),
				Passed: ok, Severity: "error", Message: msg,
			})
		}
		if lv.TakeProfit != nil && snap.LastPrice != nil && *snap.LastPrice > 0 {
			maxReasonableTP := round(*snap.LastPrice*(1.0+5.0*snap.LimitPct), 2)
			ok := *lv.TakeProfit > *snap.LimitDown && *lv.TakeProfit <= maxReasonableTP
			msg := fmt.Sprintf("跨日止盈目标 %.2f 处于合理区间 (%.2f, %.2f]", *lv.TakeProfit, *snap.LimitDown, maxReasonableTP)
			if !ok {
				msg = fmt.Sprintf("止盈目标 %.2f 超出合理区间 (%.2f, %.2f]", *lv.TakeProfit, *snap.LimitDown, maxReasonableTP)
			}
			checks = append(checks, ValidationCheck{
				ID: nextID("lim"), Kind: "price_limit", Field: "levels.take_profit",
				Claim: fmt.Sprintf("%.2f", *lv.TakeProfit), Expected: fmt.Sprintf("(%.2f, %.2f]", *snap.LimitDown, maxReasonableTP),
				Passed: ok, Severity: "error", Message: msg,
			})
		}
	}
	return checks
}

func (v *DeterministicValidator) priceMatches(claimed, authoritative float64) bool {
	diff := math.Abs(claimed - authoritative)
	if diff <= v.PriceAbsTol {
		return true
	}
	if authoritative == 0 {
		return false
	}
	return diff <= v.PriceRelTol*math.Abs(authoritative)
}

func (v *DeterministicValidator) isValidatedLevelToken(tok string, lv LevelClaim) bool {
	t, ok := parseToken(tok)
	if !ok || t.unit == unitPct || t.scale > 1 {
		return false
	}
	for _, p := range []*float64{lv.Entry, lv.StopLoss, lv.TakeProfit} {
		if p != nil && math.Abs(t.v-*p) <= 1e-4 {
			return true
		}
	}
	return false
}

// ValidateAndRepair 先执行确定性校验；若失败则触发最多 1 次定向修复并二次校验；
// 仍失败则显式标记 Degraded=true 并保留所有失败检查项。
func (v *DeterministicValidator) ValidateAndRepair(
	ctx context.Context,
	pack *FactPack,
	snap MarketSnapshot,
	fields []ValidateField,
	levels *LevelClaim,
	repairFn func(ctx context.Context, failed []ValidationCheck) ([]ValidateField, *LevelClaim, error),
) ValidationReport {
	first := v.Validate(pack, snap, fields, levels)
	if first.Passed {
		return first
	}
	var failed []ValidationCheck
	for _, c := range first.Checks {
		if !c.Passed && c.Severity == "error" {
			failed = append(failed, c)
		}
	}
	if repairFn == nil {
		first.Degraded = true
		return first
	}
	repairedFields, repairedLevels, err := repairFn(ctx, failed)
	if err != nil {
		first.RepairAttempted = true
		first.RepairSucceeded = false
		first.Degraded = true
		first.Summary = fmt.Sprintf("确定性校验失败且定向纠偏失败：%v", err)
		return first
	}
	second := v.Validate(pack, snap, repairedFields, repairedLevels)
	second.RepairAttempted = true
	second.RepairSucceeded = second.Passed
	if !second.Passed {
		second.Degraded = true
		second.Summary = fmt.Sprintf("定向纠偏后仍有 %d 项校验失败，已降级标记", second.FailedCount)
	} else {
		second.Degraded = false
		second.Summary = fmt.Sprintf("经 1 次定向纠偏后确定性校验通过（共 %d 项）", len(second.Checks))
	}
	return second
}

// buyCardMinScore 是预填「买入」的最低综合分。50 是中性分，不能当成买入依据。
const buyCardMinScore = 60

// buyable 判断预填卡能不能带买入方向：要有未降级的研判、分数过线、风险审查做过且没有否决。
// 追问（没有研判）和证据不足时一律给「观察」，由用户自己改方向。
func buyable(a *Analysis, d *DebateResult) bool {
	if a == nil || a.Degraded || a.Discarded || a.Composite < buyCardMinScore {
		return false
	}
	return d == nil || (!d.RiskVetoTriggered && !d.RiskReviewMissing)
}

// BuildInlineCards 纯确定性 Go 规则构造动态内联卡片（严格只读/预填，AutoExecute 恒为 false）。
func BuildInlineCards(pack *FactPack, snap MarketSnapshot, analysis *Analysis, debate *DebateResult) []InlineCard {
	var cards []InlineCard

	// 1. prefill_order_trial：仅当存在权威现价且非丢弃态时由确定性规则计算参考试算价位（绝不用 LLM 编造价）
	if snap.LastPrice != nil && *snap.LastPrice > 0 && (analysis == nil || (!analysis.Discarded && !analysis.Replay)) {
		entry := *snap.LastPrice
		if snap.LimitDown != nil && entry < *snap.LimitDown {
			entry = *snap.LimitDown
		}
		if snap.LimitUp != nil && entry > *snap.LimitUp {
			entry = *snap.LimitUp
		}
		stopDist := entry * 0.03
		tpDist := entry * 0.06
		if snap.ATR14 != nil && *snap.ATR14 > 0 {
			stopDist = math.Max(stopDist, 1.5*(*snap.ATR14))
			tpDist = math.Max(tpDist, 2.5*(*snap.ATR14))
		}
		stopLoss := round(entry-stopDist, 2)
		if snap.LimitDown != nil && stopLoss < *snap.LimitDown {
			stopLoss = *snap.LimitDown
		}
		if stopLoss >= entry {
			stopLoss = round(entry*0.97, 2)
		}
		takeProfit := round(entry+tpDist, 2)
		if takeProfit <= entry {
			takeProfit = round(entry*1.06, 2)
		}
		side := "watch"
		if buyable(analysis, debate) {
			side = "buy"
		}
		payload := map[string]any{
			"action":              "prefill_order_trial",
			"symbol":              snap.Symbol,
			"name":                snap.Name,
			"side":                side,
			"entry_price":         round(entry, 2),
			"stop_loss":           stopLoss,
			"take_profit":         takeProfit,
			"requires_risk_check": true,
			"auto_execute":        false,
		}
		if snap.LimitUp != nil {
			payload["limit_up"] = *snap.LimitUp
		}
		if snap.LimitDown != nil {
			payload["limit_down"] = *snap.LimitDown
		}
		cards = append(cards, InlineCard{
			ID:              "card-order-trial-" + snap.Symbol,
			Type:            "prefill_order_trial",
			Title:           fmt.Sprintf("预填下单试算 · %s", snap.Symbol),
			Subtitle:        fmt.Sprintf("规则参考 入场 %.2f / 止损 %.2f / 止盈 %.2f（仅预填，须过 R01-R17 风控）", entry, stopLoss, takeProfit),
			Symbol:          snap.Symbol,
			ReadOnlyPrefill: true,
			AutoExecute:     false,
			Payload:         payload,
		})
	}

	// 2. set_alert_rule：基于红蓝对抗证伪红线或确定性防守位生成预填告警规则
	if snap.Symbol != "" && (snap.LastPrice != nil || (debate != nil && debate.InvalidationRedline != "")) {
		var triggerPrice *float64
		if snap.Low20 != nil && *snap.Low20 > 0 {
			triggerPrice = snap.Low20
		} else if snap.LastPrice != nil && *snap.LastPrice > 0 {
			p := round(*snap.LastPrice*0.97, 2)
			if snap.LimitDown != nil && p < *snap.LimitDown {
				p = *snap.LimitDown
			}
			triggerPrice = &p
		}
		redline := "跌破规则防守位触发风险复核"
		if debate != nil && strings.TrimSpace(debate.InvalidationRedline) != "" {
			redline = debate.InvalidationRedline
		}
		payload := map[string]any{
			"action":       "set_alert_rule",
			"symbol":       snap.Symbol,
			"name":         snap.Name,
			"condition":    "price_below",
			"redline_text": redline,
			"severity":     "warning",
			"auto_execute": false,
		}
		if triggerPrice != nil {
			payload["trigger_price"] = *triggerPrice
		}
		cards = append(cards, InlineCard{
			ID:              "card-alert-rule-" + snap.Symbol,
			Type:            "set_alert_rule",
			Title:           fmt.Sprintf("一键设置证伪告警 · %s", snap.Symbol),
			Subtitle:        redline,
			Symbol:          snap.Symbol,
			ReadOnlyPrefill: true,
			AutoExecute:     false,
			Payload:         payload,
		})
	}

	// 3. evidence_jump：汇总已引用或权威事实包关键证据，供前端一键跳转到源面板
	if pack != nil && (len(pack.Facts) > 0 || len(pack.Intel) > 0) {
		evidenceIDs := collectEvidenceIDs(pack, analysis, debate)
		if len(evidenceIDs) > 0 {
			items := make([]map[string]any, 0, len(evidenceIDs))
			factIdx := map[string]Fact{}
			for _, f := range pack.Facts {
				factIdx[f.ID] = f
			}
			intelIdx := map[string]Intel{}
			for _, n := range pack.Intel {
				intelIdx[n.ID] = n
			}
			for _, id := range evidenceIDs {
				if f, ok := factIdx[id]; ok {
					valDisp := f.Text
					if valDisp == "" {
						valDisp = formatValue(f.Value) + unitSuffix(f.Unit)
					}
					items = append(items, map[string]any{
						"id":          id,
						"label":       f.Label,
						"target_pane": paneForEvidence(id),
						"value":       valDisp,
					})
				} else if n, ok := intelIdx[id]; ok {
					items = append(items, map[string]any{
						"id":          id,
						"label":       n.Title,
						"target_pane": "intel-radar",
						"source":      n.Source,
					})
				}
			}
			if len(items) > 0 {
				cards = append(cards, InlineCard{
					ID:              "card-evidence-jump-" + pack.Symbol,
					Type:            "evidence_jump",
					Title:           fmt.Sprintf("证据溯源跳板（%d 条）", len(items)),
					Subtitle:        "点击直达对应行情因子、新闻情报或历史案例源头",
					Symbol:          pack.Symbol,
					ReadOnlyPrefill: true,
					AutoExecute:     false,
					Payload: map[string]any{
						"action":       "evidence_jump",
						"symbol":       pack.Symbol,
						"evidence_ids": evidenceIDs,
						"items":        items,
						"auto_execute": false,
					},
				})
			}
		}
	}

	return cards
}

func collectEvidenceIDs(pack *FactPack, analysis *Analysis, debate *DebateResult) []string {
	seen := map[string]bool{}
	var out []string
	add := func(ids ...string) {
		for _, id := range ids {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	if analysis != nil {
		add(analysis.SummaryEvidence...)
		for _, d := range analysis.Dims {
			for _, r := range d.Reasons {
				add(r.Evidence...)
			}
		}
	}
	if debate != nil {
		add(debate.JudgeEvidence...)
		for _, b := range debate.BullThesis {
			add(b.Evidence...)
		}
		for _, b := range debate.BearPreMortem {
			add(b.Evidence...)
		}
	}
	if len(out) == 0 && pack != nil {
		for _, f := range pack.Facts {
			add(f.ID)
			if len(out) >= 5 {
				break
			}
		}
		for _, n := range pack.Intel {
			add(n.ID)
			if len(out) >= 8 {
				break
			}
		}
	}
	if len(out) > 10 {
		out = out[:10]
	}
	return out
}

func paneForEvidence(id string) string {
	switch {
	case strings.HasPrefix(id, "N:"):
		return "intel-radar"
	case strings.HasPrefix(id, "C:[kb_case]"):
		return "knowledge-cases"
	case strings.HasPrefix(id, "F:capital."), strings.HasPrefix(id, "F:lhb_"), strings.HasPrefix(id, "F:main_net"):
		return "capital-flow"
	case strings.HasPrefix(id, "F:sector."), strings.HasPrefix(id, "F:external."), strings.HasPrefix(id, "F:sentiment."):
		return "regime-pulse"
	default:
		return "kline-desk"
	}
}
