package biz

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// FeishuBotCommandResult 是飞书只读查询指令的执行回执。
// 硬红线：飞书机器人严格只读，架构上不持有任何交易执行客户端，显式拒绝一切买入/卖出/下单/撤单指令。
type FeishuBotCommandResult struct {
	Command  string         `json:"command"`
	Symbol   string         `json:"symbol,omitempty"`
	Allowed  bool           `json:"allowed"`
	Rejected bool           `json:"rejected"`
	Reason   string         `json:"reason,omitempty"`
	Reply    string         `json:"reply"`
	Data     map[string]any `json:"data,omitempty"`
}

// BotStatusSnapshot 供 /status 只读查询使用；缺失字段保持 nil 展示为 "—"，严禁填 0。
type BotStatusSnapshot struct {
	RegimeStage   string
	OverlayState  string
	GRAIZScore    *float64
	KillSwitchOn  *bool
	ActiveAlerts  *int
	ServicesUp    *int
	ServicesTotal *int
	UpdatedAt     time.Time
}

// BotQuoteSnapshot 供 /quote <symbol> 只读查询使用。
type BotQuoteSnapshot struct {
	Symbol    string
	Name      string
	Last      *float64
	ChangePct *float64
	Turnover  *float64
	LimitUp   *float64
	LimitDown *float64
	OBITop5   *float64
	AsOf      time.Time
}

// BotAnalysisSnapshot 供 /analyze <symbol> 只读查询使用。
type BotAnalysisSnapshot struct {
	Symbol           string
	Strategy         string
	RegimeStage      string
	VetoPassed       *bool
	VetoReasons      []string
	FinalProb        *float64
	RoleTag          string
	Summary          string
	InvalidationCond string
	AsOf             time.Time
}

// BotReadOnlyProvider 仅暴露只读查询端口（无任何写/下单方法）。
type BotReadOnlyProvider interface {
	GetStatus(ctx context.Context) (BotStatusSnapshot, error)
	GetQuote(ctx context.Context, symbol string) (BotQuoteSnapshot, error)
	GetAnalysis(ctx context.Context, symbol string) (BotAnalysisSnapshot, error)
}

// FeishuBot 处理飞书只读指令（/status、/quote <symbol>、/analyze <symbol>）。
type FeishuBot struct {
	provider BotReadOnlyProvider
}

func NewFeishuBot(provider BotReadOnlyProvider) *FeishuBot {
	return &FeishuBot{provider: provider}
}

// 严格禁止的交易/下单动词集合（覆盖中英文及常见别名）。
var forbiddenTradingCommands = map[string]struct{}{
	"/buy": {}, "/sell": {}, "/order": {}, "/trade": {}, "/cancel": {}, "/close": {},
	"/liquidate": {}, "/short": {}, "/cover": {}, "/chase": {}, "/submit": {}, "/exec": {}, "/execute": {},
	"/rebalance": {}, "/clear": {}, "/position": {}, "/killswitch": {},
	"/买入": {}, "/卖出": {}, "/买": {}, "/卖": {}, "/下单": {}, "/报单": {}, "/撤单": {},
	"/清仓": {}, "/平仓": {}, "/减仓": {}, "/加仓": {}, "/交易": {}, "/执行": {},
}

var forbiddenTradingKeywords = []string{
	"买入", "卖出", "下单", "报单", "撤单", "清仓", "平仓", "市价买", "市价卖",
	"buy ", "sell ", "place order", "submit order", "cancel order",
}

const forbiddenTradingReply = "飞书机器人严格只读，严禁任何买入/卖出/下单/撤单指令；交易执行必须通过桌面端风控审批流程。"

// HandleCommand 解析并执行一条飞书消息。默认拒绝（Fail-Closed），只放行白名单只读命令。
func (b *FeishuBot) HandleCommand(ctx context.Context, rawText string) FeishuBotCommandResult {
	text := strings.TrimSpace(rawText)
	if text == "" {
		return FeishuBotCommandResult{
			Allowed:  false,
			Rejected: true,
			Reason:   "empty_command",
			Reply:    "指令为空。仅支持只读指令：/status、/quote <代码>、/analyze <代码>。",
		}
	}
	// 去除飞书群聊 @机器人 前缀（如 "@NovaTrader /quote 600519"）。
	fields := stripMentions(strings.Fields(text))
	if len(fields) == 0 {
		return FeishuBotCommandResult{
			Allowed:  false,
			Rejected: true,
			Reason:   "empty_command",
			Reply:    "指令为空。仅支持只读指令：/status、/quote <代码>、/analyze <代码>。",
		}
	}
	cmd := strings.ToLower(fields[0])
	lowerFull := strings.ToLower(strings.Join(fields, " "))

	if _, bad := forbiddenTradingCommands[cmd]; bad || containsTradingIntent(lowerFull) {
		return FeishuBotCommandResult{
			Command:  cmd,
			Allowed:  false,
			Rejected: true,
			Reason:   "trading_forbidden",
			Reply:    forbiddenTradingReply,
		}
	}

	switch cmd {
	case "/help":
		return FeishuBotCommandResult{
			Command: "/help",
			Allowed: true,
			Reply:   "NovaTrader 飞书只读助手：\n• /status — 查看市场状态与系统健康\n• /quote <股票代码> — 查询实时行情与五档失衡\n• /analyze <股票代码> — 查询最新策略归因与研判摘要\n注意：严禁通过飞书执行任何买入/卖出/撤单操作。",
		}
	case "/status":
		return b.handleStatus(ctx)
	case "/quote":
		if len(fields) < 2 {
			return FeishuBotCommandResult{
				Command:  "/quote",
				Allowed:  false,
				Rejected: true,
				Reason:   "missing_symbol",
				Reply:    "用法：/quote <股票代码>（例如 /quote 600519.SH 或 /quote 600519）",
			}
		}
		sym, ok := normalizeAShareSymbol(fields[1])
		if !ok {
			return FeishuBotCommandResult{
				Command:  "/quote",
				Allowed:  false,
				Rejected: true,
				Reason:   "invalid_symbol",
				Reply:    fmt.Sprintf("股票代码 %q 格式无效，请输入 6 位 A 股代码（如 600519.SH）。", fields[1]),
			}
		}
		return b.handleQuote(ctx, sym)
	case "/analyze":
		if len(fields) < 2 {
			return FeishuBotCommandResult{
				Command:  "/analyze",
				Allowed:  false,
				Rejected: true,
				Reason:   "missing_symbol",
				Reply:    "用法：/analyze <股票代码>（例如 /analyze 600519.SH）",
			}
		}
		sym, ok := normalizeAShareSymbol(fields[1])
		if !ok {
			return FeishuBotCommandResult{
				Command:  "/analyze",
				Allowed:  false,
				Rejected: true,
				Reason:   "invalid_symbol",
				Reply:    fmt.Sprintf("股票代码 %q 格式无效，请输入 6 位 A 股代码（如 600519.SH）。", fields[1]),
			}
		}
		return b.handleAnalyze(ctx, sym)
	default:
		return FeishuBotCommandResult{
			Command:  cmd,
			Allowed:  false,
			Rejected: true,
			Reason:   "unsupported_command",
			Reply:    fmt.Sprintf("不支持的指令 %q。飞书机器人严格只读，仅支持 /status、/quote <代码>、/analyze <代码>。", cmd),
		}
	}
}

func (b *FeishuBot) handleStatus(ctx context.Context) FeishuBotCommandResult {
	if b == nil || b.provider == nil {
		return FeishuBotCommandResult{
			Command: "/status",
			Allowed: true,
			Reply:   "[系统状态] 只读数据提供器未就绪（内盘情绪：— | 外盘 Overlay：— | GRAI：—）",
			Data:    map[string]any{"degraded": true},
		}
	}
	st, err := b.provider.GetStatus(ctx)
	if err != nil {
		return FeishuBotCommandResult{
			Command: "/status",
			Allowed: true,
			Reply:   fmt.Sprintf("[系统状态] 查询降级（%v），缺失项以 — 表示。", err),
			Data:    map[string]any{"degraded": true},
		}
	}
	stage := orDash(st.RegimeStage)
	overlay := orDash(st.OverlayState)
	grai := fmtOptFloat(st.GRAIZScore, "%.2fσ")
	ks := "—"
	if st.KillSwitchOn != nil {
		if *st.KillSwitchOn {
			ks = "已触发"
		} else {
			ks = "正常"
		}
	}
	svc := "—"
	if st.ServicesUp != nil && st.ServicesTotal != nil {
		svc = fmt.Sprintf("%d/%d", *st.ServicesUp, *st.ServicesTotal)
	}
	alerts := "—"
	if st.ActiveAlerts != nil {
		alerts = fmt.Sprintf("%d", *st.ActiveAlerts)
	}
	reply := fmt.Sprintf("[NovaTrader 只读状态]\n内盘情绪：%s | 外盘 Overlay：%s | GRAI：%s\nKillSwitch：%s | 活跃告警：%s | 服务在线：%s",
		stage, overlay, grai, ks, alerts, svc)
	return FeishuBotCommandResult{
		Command: "/status",
		Allowed: true,
		Reply:   reply,
		Data: map[string]any{
			"regime_stage":   st.RegimeStage,
			"overlay_state":  st.OverlayState,
			"grai_zscore":    st.GRAIZScore,
			"kill_switch_on": st.KillSwitchOn,
			"active_alerts":  st.ActiveAlerts,
		},
	}
}

func (b *FeishuBot) handleQuote(ctx context.Context, symbol string) FeishuBotCommandResult {
	if b == nil || b.provider == nil {
		return FeishuBotCommandResult{
			Command: "/quote",
			Symbol:  symbol,
			Allowed: true,
			Reply:   fmt.Sprintf("[%s] 行情服务未就绪（最新价：— | 涨跌幅：—）", symbol),
			Data:    map[string]any{"symbol": symbol, "degraded": true},
		}
	}
	q, err := b.provider.GetQuote(ctx, symbol)
	if err != nil {
		return FeishuBotCommandResult{
			Command: "/quote",
			Symbol:  symbol,
			Allowed: true,
			Reply:   fmt.Sprintf("[%s] 行情查询失败（%v），缺失项显示为 —。", symbol, err),
			Data:    map[string]any{"symbol": symbol, "degraded": true},
		}
	}
	reply := fmt.Sprintf("[%s %s 只读行情]\n最新价：%s | 涨跌幅：%s | 换手率：%s\n涨停：%s | 跌停：%s | 五档 OBI：%s",
		symbol, strings.TrimSpace(q.Name),
		fmtOptFloat(q.Last, "%.2f"),
		fmtOptPct(q.ChangePct),
		fmtOptPct(q.Turnover),
		fmtOptFloat(q.LimitUp, "%.2f"),
		fmtOptFloat(q.LimitDown, "%.2f"),
		fmtOptFloat(q.OBITop5, "%.3f"),
	)
	return FeishuBotCommandResult{
		Command: "/quote",
		Symbol:  symbol,
		Allowed: true,
		Reply:   reply,
		Data: map[string]any{
			"symbol":     symbol,
			"name":       q.Name,
			"last":       q.Last,
			"change_pct": q.ChangePct,
			"turnover":   q.Turnover,
			"limit_up":   q.LimitUp,
			"limit_down": q.LimitDown,
			"obi_top5":   q.OBITop5,
		},
	}
}

func (b *FeishuBot) handleAnalyze(ctx context.Context, symbol string) FeishuBotCommandResult {
	if b == nil || b.provider == nil {
		return FeishuBotCommandResult{
			Command: "/analyze",
			Symbol:  symbol,
			Allowed: true,
			Reply:   fmt.Sprintf("[%s] 研判归因服务未就绪（胜率概率：— | 角色位阶：—）", symbol),
			Data:    map[string]any{"symbol": symbol, "degraded": true},
		}
	}
	a, err := b.provider.GetAnalysis(ctx, symbol)
	if err != nil {
		return FeishuBotCommandResult{
			Command: "/analyze",
			Symbol:  symbol,
			Allowed: true,
			Reply:   fmt.Sprintf("[%s] 研判查询失败（%v），缺失项显示为 —。", symbol, err),
			Data:    map[string]any{"symbol": symbol, "degraded": true},
		}
	}
	veto := "—"
	if a.VetoPassed != nil {
		if *a.VetoPassed {
			veto = "通过"
		} else {
			veto = "拦截(" + strings.Join(a.VetoReasons, ",") + ")"
		}
	}
	reply := fmt.Sprintf("[%s 只读研判摘要]\n策略：%s | 情绪：%s | 角色：%s\nVeto 闸门：%s | 校准概率：%s\n证伪红线：%s\n摘要：%s",
		symbol, orDash(a.Strategy), orDash(a.RegimeStage), orDash(a.RoleTag),
		veto, fmtOptPct(a.FinalProb), orDash(a.InvalidationCond), orDash(a.Summary),
	)
	return FeishuBotCommandResult{
		Command: "/analyze",
		Symbol:  symbol,
		Allowed: true,
		Reply:   reply,
		Data: map[string]any{
			"symbol":            symbol,
			"strategy":          a.Strategy,
			"regime_stage":      a.RegimeStage,
			"veto_passed":       a.VetoPassed,
			"veto_reasons":      a.VetoReasons,
			"final_prob":        a.FinalProb,
			"role_tag":          a.RoleTag,
			"invalidation_cond": a.InvalidationCond,
			"summary":           a.Summary,
		},
	}
}

func stripMentions(fields []string) []string {
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if strings.HasPrefix(f, "@") {
			continue
		}
		out = append(out, f)
	}
	return out
}

func containsTradingIntent(lower string) bool {
	for _, kw := range forbiddenTradingKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func normalizeAShareSymbol(raw string) (string, bool) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return "", false
	}
	if strings.Contains(s, ".") {
		parts := strings.Split(s, ".")
		if len(parts) != 2 || len(parts[0]) != 6 || !allDigits(parts[0]) {
			return "", false
		}
		switch parts[1] {
		case "SH", "SZ", "BJ":
			return parts[0] + "." + parts[1], true
		default:
			return "", false
		}
	}
	if len(s) != 6 || !allDigits(s) {
		return "", false
	}
	switch s[0] {
	case '6', '5':
		return s + ".SH", true
	case '0', '1', '2', '3':
		return s + ".SZ", true
	case '4', '8', '9':
		return s + ".BJ", true
	default:
		return "", false
	}
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func orDash(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "—"
	}
	return s
}

func fmtOptFloat(v *float64, layout string) string {
	if v == nil {
		return "—"
	}
	return fmt.Sprintf(layout, *v)
}

func fmtOptPct(v *float64) string {
	if v == nil {
		return "—"
	}
	return fmt.Sprintf("%.2f%%", *v*100)
}
