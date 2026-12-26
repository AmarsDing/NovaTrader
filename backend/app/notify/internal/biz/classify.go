package biz

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	"server/pkg/events"
)

// Classify 把一条事件变成通知。第二返回值为 false 时忽略，不落库。
func Classify(env events.Envelope) (Message, bool) {
	m := object(env.Payload)
	var msg Message
	var ok bool
	switch env.Subject {
	case events.SubjectSignal:
		msg, ok = fromSignal(m)
	case events.SubjectRiskAlert:
		msg, ok = fromRisk(m)
	case events.SubjectIntelAlert:
		msg, ok = fromIntel(m)
	case events.SubjectMarketAlert:
		msg, ok = fromMarket(m)
	case events.SubjectTradeFill:
		msg, ok = fromFill(m)
	case events.SubjectBriefing:
		msg, ok = fromBriefing(m)
	case events.SubjectStrategyReview:
		msg, ok = fromReview(m)
	case events.SubjectNotifyRequest:
		msg, ok = fromRequest(m)
	default:
		return Message{}, false
	}
	if !ok {
		return Message{}, false
	}
	msg.EventID = env.EventID
	msg.TraceID = clip(env.TraceID, 64)
	msg.Source = clip(env.Source, 64)
	msg.Subject = clip(env.Subject, 128)
	msg.Category = clip(msg.Category, 32)
	msg.Title = clip(msg.Title, 200)
	msg.Body = clip(msg.Body, 4000)
	if msg.DedupKey == "" {
		msg.DedupKey = msg.EventID
	}
	msg.DedupKey = clip(msg.DedupKey, 256)
	msg.Status = StatusPending
	return msg, true
}

func fromSignal(m map[string]any) (Message, bool) {
	if str(m, "status") != "pending" {
		return Message{}, false
	}
	id := str(m, "signal_id")
	code := str(m, "stock_code", "symbol")
	name := str(m, "stock_name")
	title := name
	if title == "" {
		title = code
	}
	if title == "" {
		title = "交易信号"
	}
	side := str(m, "signal_type", "side")
	body := str(m, "reasoning", "body")
	return Message{
		Category: "signal", Priority: PriCritical, Title: title, Body: body,
		DedupKey: "signal:" + id,
		Fields:   map[string]string{"symbol": code, "side": side, "strategy": str(m, "strategy")},
	}, true
}

func fromRisk(m map[string]any) (Message, bool) {
	kind := str(m, "kind")
	title := kind
	if title == "" {
		title = "风险告警"
	}
	acct := str(m, "account_type")
	body := str(m, "message", "body")
	// 合并键带上正文摘要：风控告警只有内容相同才算重复。只按类别合并时，一分钟内
	// 「停机 → 解除 → 再停机」会吞掉后两条，另一只股票的保护锁定也会悄悄消失。
	sum := sha256.Sum256([]byte(body))
	return Message{
		Category: "risk", Priority: PriCritical, Title: title, Body: body,
		DedupKey: "risk:" + kind + ":" + acct + ":" + hex.EncodeToString(sum[:8]),
		Fields:   map[string]string{"kind": kind, "account": acct},
	}, true
}

func fromIntel(m map[string]any) (Message, bool) {
	level := strings.ToLower(str(m, "level"))
	pri := PriHigh
	if level == "critical" || level == "error" {
		pri = PriCritical
	}
	cluster := str(m, "cluster_id")
	key := "intel:" + cluster
	if cluster == "" || cluster == "0" {
		key = "intel:" + str(m, "title")
	}
	return Message{
		Category: "intel", Priority: pri, Title: str(m, "title"), Body: str(m, "reason", "body"),
		DedupKey: key,
		Fields:   impactFields(m, map[string]string{"level": level, "symbol": firstStock(m), "kind": str(m, "event_type"), "direction": sentimentDirection(m)}),
	}, true
}

func marketPriority(kind, severity string) string {
	switch severity {
	case "critical", "error":
		return PriCritical
	case "high", "warn", "warning":
		return PriHigh
	case "medium", "info", "low":
		return PriMedium
	}
	// 缺分时按类别：价崩、闪崩这类下砸异动抬到 critical，其余盘中异动默认 high。
	switch kind {
	case "flash_crash", "crash", "plunge", "limit_down", "limit_break_down", "break_down":
		return PriCritical
	default:
		return PriHigh
	}
}

// market.alert 载荷 {"symbol","kind","time","price","pct","name"?}（M02 §6 / pkg/market.Alert），
// 引擎侧同票同种异动已有 5 分钟去重窗；notify 合并窗口由 Windows["market"]=300s 对齐。
func fromMarket(m map[string]any) (Message, bool) {
	kind := str(m, "kind")
	sym := str(m, "symbol")
	if kind == "" || sym == "" {
		return Message{}, false
	}
	title := str(m, "name")
	if title == "" {
		title = sym
	}
	title = strings.TrimSpace(title + " " + marketKindLabel(kind))
	body := strings.TrimSpace(strings.Join(nonEmpty(str(m, "reason", "message", "body"), marketStat(m)), " "))
	return Message{
		Category: "market", Priority: marketPriority(kind, strings.ToLower(str(m, "severity", "level"))),
		Title: title, Body: body,
		DedupKey: "market:" + sym + ":" + kind,
		Fields:   map[string]string{"symbol": sym, "kind": kind, "level": strings.ToLower(str(m, "severity", "level")), "pct": num(m, "pct"), "magnitude": num(m, "pct")},
	}, true
}

func marketKindLabel(kind string) string {
	switch kind {
	case "limit_up":
		return "封板"
	case "break":
		return "炸板"
	case "surge":
		return "急拉"
	default:
		return kind
	}
}

func marketStat(m map[string]any) string {
	var parts []string
	if price := num(m, "price"); price != "" {
		parts = append(parts, "@"+price)
	}
	if pct := num(m, "pct"); pct != "" {
		parts = append(parts, pct+"%")
	}
	return strings.Join(parts, " ")
}

func nonEmpty(vals ...string) []string {
	out := vals[:0]
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}

func fromFill(m map[string]any) (Message, bool) {
	qty := num(m, "Qty", "qty")
	if qty == "" || qty == "0" {
		return Message{}, false
	}
	sym := str(m, "Symbol", "symbol")
	side := str(m, "Side", "side")
	price := num(m, "Price", "price")
	oid := str(m, "ClientOrderID", "client_order_id")
	title := "成交 " + sym
	body := strings.TrimSpace(side + " " + qty + "股 @ " + price)
	return Message{
		Category: "fill", Priority: PriHigh, Title: title, Body: body,
		DedupKey: "fill:" + oid + ":" + sym + ":" + side + ":" + qty + ":" + price,
		Fields:   map[string]string{"symbol": sym, "side": side, "qty": qty, "price": price},
	}, true
}

func fromBriefing(m map[string]any) (Message, bool) {
	date := str(m, "date")
	return Message{
		Category: "briefing", Priority: PriHigh, Title: strings.TrimSpace("晨报 " + date),
		Body: str(m, "headline", "body"), DedupKey: "briefing:" + date,
		Fields: map[string]string{"date": date},
	}, true
}

func fromReview(m map[string]any) (Message, bool) {
	date := str(m, "date")
	title := str(m, "title")
	if title == "" {
		title = strings.TrimSpace("复盘 " + date)
	}
	return Message{
		Category: "review", Priority: PriMedium, Title: title,
		Body: str(m, "body", "summary", "headline"), DedupKey: "review:" + date,
		Fields: map[string]string{"date": date},
	}, true
}

func fromRequest(m map[string]any) (Message, bool) {
	cat := str(m, "category")
	if cat == "" {
		cat = "system"
	}
	level := strings.ToLower(str(m, "level"))
	title := str(m, "title")
	key := str(m, "dedup_key")
	if key == "" {
		key = cat + ":" + title
	}
	return Message{
		Category: cat, Priority: priorityForRequest(cat, level),
		Title: title, Body: str(m, "body"), DedupKey: key,
		Fields: impactFields(m, map[string]string{"level": level, "symbol": str(m, "symbol"), "kind": str(m, "kind")}),
	}, title != "" || str(m, "body") != ""
}

// impactFields 透传生产方已有的影响估计；没给就不写，由五句话说明「没有估计」。
func impactFields(m map[string]any, out map[string]string) map[string]string {
	for _, k := range []string{"impact_low_bp", "impact_high_bp", "samples"} {
		if v := num(m, k); v != "" {
			out[k] = v
		}
	}
	if v := num(m, "magnitude", "importance"); v != "" {
		out["magnitude"] = v
	}
	if v := str(m, "action"); v != "" {
		out["action"] = clip(v, 120)
	}
	if v := strings.ToLower(str(m, "direction")); v != "" {
		out["direction"] = v
	}
	for k, v := range out {
		if v == "" {
			delete(out, k)
		}
	}
	return out
}

func sentimentDirection(m map[string]any) string {
	v, ok := m["sentiment"].(float64)
	switch {
	case !ok || v == 0:
		return ""
	case v > 0:
		return "up"
	}
	return "down"
}

func priorityForRequest(cat, level string) string {
	switch cat {
	case "signal", "risk":
		return PriCritical
	case "intel":
		if level == "critical" || level == "error" {
			return PriCritical
		}
		return PriHigh
	case "briefing", "fill":
		return PriHigh
	case "review":
		return PriMedium
	}
	switch level {
	case "info", "medium":
		return PriMedium
	default:
		return PriCritical
	}
}

func firstStock(m map[string]any) string {
	switch v := m["stocks"].(type) {
	case []any:
		if len(v) == 0 {
			return ""
		}
		s, _ := v[0].(string)
		return s
	default:
		return ""
	}
}

func object(raw json.RawMessage) map[string]any {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

func str(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		case float64:
			if v != 0 {
				return strconv.FormatInt(int64(v), 10)
			}
		}
	}
	return ""
}

func num(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		}
	}
	return ""
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}
