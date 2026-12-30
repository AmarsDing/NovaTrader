package biz

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"server/pkg/tradecal"
)

// 提醒分级：先判断「要不要打扰人」，再决定怎么送。
//
//	must   必须处理：弹窗出声，不受每日上限和免打扰影响
//	today  今天要看：桌面推送，占每日上限，超出进汇总
//	fyi    顺带知道：不单独推，只进盘前/午间/盘后汇总
//	ledger 只记账：只留记录
const (
	TierMust   = "must"
	TierToday  = "today"
	TierFYI    = "fyi"
	TierLedger = "ledger"

	DefaultDailyCap = 12
	maxDailyCap     = 100
	// sameCauseWindow 内同一原因直接并进上一条；之后同一天内，只有升级、反转或影响翻倍才再推。
	sameCauseWindow = 10 * time.Minute
	// ignoredStreak 是建议降级的连续忽略次数；最近两小时的提醒还来不及看，不算忽略。
	ignoredStreak = 20
	ignoredGrace  = 2 * time.Hour

	StatusRecorded = "recorded" // 只记账
	StatusQueued   = "queued"   // 等汇总
	StatusDigested = "digested" // 已进汇总

	prefGlobal = "*"
)

// 折叠原因，写进 Fields["fold"]，界面据此解释「为什么没有单独提醒我」。
const (
	FoldCap       = "daily_cap"
	FoldSameCause = "same_cause"
	FoldTier      = "tier"
	FoldQuiet     = "quiet"
)

func tierRank(t string) int {
	switch t {
	case TierMust:
		return 4
	case TierToday:
		return 3
	case TierFYI:
		return 2
	case TierLedger:
		return 1
	}
	return 0
}

// Holding 是提醒里要回答的「影响我哪只持仓」。Value 为 nil 表示没有现价，不用 0 冒充。
type Holding struct {
	Symbol string
	Qty    int
	Live   bool
	Value  *float64
}

// TierPref 是用户对一类提醒的设定。
type TierPref struct {
	Kind        string    `json:"kind"`
	Tier        string    `json:"tier"`
	Value       *int      `json:"-"`
	DismissedAt time.Time `json:"-"`
	UpdatedBy   string    `json:"updated_by"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// TierStore 是分级需要的读写。未实现时分级仍按默认规则工作，只是没有持仓与用户设定。
type TierStore interface {
	ListSince(ctx context.Context, since time.Time, limit int) ([]Message, error)
	SetFold(ctx context.Context, id int, status string, fields map[string]string) error
	MarkDigested(ctx context.Context, ids []int, digestID int) error
	TierPrefs(ctx context.Context) ([]TierPref, error)
	SaveTierPref(ctx context.Context, p TierPref) error
	Holdings(ctx context.Context) ([]Holding, error)
}

// tierKind 是分级与「连续忽略」统计的单位。
func tierKind(m Message) string {
	if k := m.Fields["tier_kind"]; k != "" {
		return k
	}
	if k := strings.TrimSpace(m.Fields["kind"]); k != "" {
		return clip(m.Category+":"+k, 96)
	}
	return clip(m.Category, 96)
}

// safetyAlert 是资金安全与急停：不能降级、不占上限、不合并进汇总。
func safetyAlert(m Message) bool {
	return m.Category == "risk" || (m.Category == "trade" && m.Priority == PriCritical)
}

func safetyKind(kind string) bool {
	cat, _, _ := strings.Cut(kind, ":")
	return cat == "risk" || cat == "trade"
}

func defaultTier(m Message, held bool) string {
	switch {
	case safetyAlert(m):
		return TierMust
	case m.Category == "digest":
		return TierToday
	case m.Category == "signal", m.Category == "fill", m.Category == "briefing", m.Category == "review":
		return TierToday
	case m.Category == "market" || m.Category == "intel":
		switch {
		case held && m.Priority == PriCritical:
			return TierMust
		case held && m.Priority == PriHigh:
			return TierToday
		case m.Priority == PriCritical && m.Fields["symbol"] == "":
			return TierToday // 没指明股票的重大消息可能关系全市场
		case m.Priority == PriCritical:
			return TierFYI
		case held || m.Priority == PriHigh:
			return TierFYI
		}
		return TierLedger
	case m.Priority == PriCritical:
		return TierMust
	case m.Priority == PriHigh:
		return TierToday
	}
	return TierLedger
}

// topicOf 是「同一原因」的键。盘中异动按股票合并：急拉之后封板是同一件事，炸板则是反转。
func topicOf(m Message) string {
	if m.Category == "market" && m.Fields["symbol"] != "" {
		return "market:" + m.Fields["symbol"]
	}
	return m.DedupKey
}

func directionOf(m Message) string {
	if d := strings.ToLower(m.Fields["direction"]); d == "up" || d == "down" {
		return d
	}
	if m.Category != "market" {
		return ""
	}
	switch m.Fields["kind"] {
	case "surge", "limit_up":
		return "up"
	case "break", "flash_crash", "crash", "plunge", "limit_down", "limit_break_down", "break_down":
		return "down"
	}
	return ""
}

func fieldNum(m Message, key string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(m.Fields[key]), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// repushReason 判断同一原因要不要再打扰一次；空串表示没有实质变化。
func repushReason(last, now Message) string {
	if tierRank(now.Fields["tier"]) > tierRank(last.Fields["tier"]) || priorityRank(now.Priority) > priorityRank(last.Priority) {
		return "级别升高"
	}
	if a, b := directionOf(last), directionOf(now); a != "" && b != "" && a != b {
		return "方向反转"
	}
	a, okA := fieldNum(last, "magnitude")
	b, okB := fieldNum(now, "magnitude")
	if okA && okB && math.Abs(a) > 0 && math.Abs(b) >= 2*math.Abs(a) {
		return "影响翻倍"
	}
	return ""
}

// Brief 是每条提醒固定回答的五句话。缺依据就直说没有，不留空、不猜。
type Brief struct {
	What       string `json:"what"`
	Holding    string `json:"holding"`
	Size       string `json:"size"`
	Confidence string `json:"confidence"`
	Action     string `json:"action"`
}

func (b Brief) Text() string {
	return strings.Join([]string{"发生了什么：" + b.What, "影响哪只持仓：" + b.Holding, "大概多大：" + b.Size, "把握多少：" + b.Confidence, "现在能做什么：" + b.Action}, "\n")
}

func BriefOf(m Message) *Brief {
	if m.Fields["brief_what"] == "" {
		return nil
	}
	return &Brief{What: m.Fields["brief_what"], Holding: m.Fields["brief_holding"], Size: m.Fields["brief_size"], Confidence: m.Fields["brief_confidence"], Action: m.Fields["brief_action"]}
}

func buildBrief(m Message, held []Holding, holdingsKnown bool) Brief {
	b := Brief{}
	b.What = strings.TrimSpace(m.Title)
	if body := strings.TrimSpace(strings.ReplaceAll(m.Body, "\n", " ")); body != "" && body != b.What {
		b.What = clip(b.What+"。"+body, 160)
	}
	sym := m.Fields["symbol"]
	total, valueKnown := 0.0, len(held) > 0
	switch {
	case sym == "" && safetyAlert(m):
		b.Holding = "账户层面，关系到全部持仓"
	case sym == "":
		b.Holding = "没有指明具体股票"
	case !holdingsKnown:
		b.Holding = "持仓没有查到，暂时不能判断是否影响你"
	case len(held) == 0:
		b.Holding = "你目前没有持有 " + sym
	default:
		var parts []string
		for _, h := range held {
			book := "模拟盘"
			if h.Live {
				book = "实盘"
			}
			parts = append(parts, fmt.Sprintf("%s %d 股", book, h.Qty))
			if h.Value == nil {
				valueKnown = false
			} else {
				total += *h.Value
			}
		}
		b.Holding = sym + "（" + strings.Join(parts, "，") + "）"
		if valueKnown {
			b.Holding += fmt.Sprintf("，市值约 %.0f 元", total)
		}
	}
	lo, okLo := fieldNum(m, "impact_low_bp")
	hi, okHi := fieldNum(m, "impact_high_bp")
	pct, okPct := fieldNum(m, "pct")
	switch {
	case okLo && okHi:
		b.Size = fmt.Sprintf("预计影响 %+.1f%% 到 %+.1f%%", lo/100, hi/100)
		if valueKnown {
			b.Size += fmt.Sprintf("，约 %+.0f 到 %+.0f 元", total*lo/10000, total*hi/10000)
		}
	case okPct:
		b.Size = fmt.Sprintf("目前已变动 %+.2f%%；后续影响没有估计", pct)
	default:
		b.Size = "没有可靠的幅度估计"
	}
	if n, ok := fieldNum(m, "samples"); ok && n > 0 {
		b.Confidence = fmt.Sprintf("依据 %.0f 个历史样本", n)
		if n < 30 {
			b.Confidence += "，样本少，把握低"
		}
	} else if safetyAlert(m) || m.Category == "fill" {
		b.Confidence = "系统内的确定事实，不是预测"
	} else {
		b.Confidence = "没有历史样本，只是规则触发"
	}
	b.Action = strings.TrimSpace(m.Fields["action"])
	if b.Action == "" {
		b.Action = defaultAction(m, len(held) > 0)
	}
	return b
}

func defaultAction(m Message, held bool) string {
	switch m.Category {
	case "risk":
		return "打开风控页核对原因；停机状态需要你手动解除"
	case "trade":
		return "到交易页核对委托和持仓，不要重复下单"
	case "signal":
		return "到驾驶舱看正反理由，再决定批准、改小或否决"
	case "fill":
		return "核对成交价和数量，确认止损条件已经挂好"
	case "market", "intel":
		if held {
			return "看这只持仓的止损线和卖出条件，决定是否减仓"
		}
		return "没有持仓，不需要操作"
	case "briefing", "review", "digest":
		return "有空时通读一遍，不需要立即操作"
	}
	if m.Priority == PriCritical {
		return "到运维页查看状态，恢复前不要依赖这部分数据"
	}
	return "不需要操作"
}

type tierDay struct {
	day    string
	pushed int
	last   map[string]Message
}

func tierable(status string) bool {
	return status == StatusSent || status == StatusPartial || status == StatusFailed
}

func (p *Pipeline) tierStore() TierStore {
	ts, _ := p.store.(TierStore)
	return ts
}

func dayStart(t time.Time) time.Time {
	n := t.In(tradecal.Shanghai())
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, tradecal.Shanghai())
}

// loadDay 恢复当天已推条数与每个原因的上一条；重启后不能把上限清零。
func (p *Pipeline) loadDay(ctx context.Context, now time.Time) error {
	day := dayStart(now).Format("2006-01-02")
	if p.today.day == day {
		return nil
	}
	next := tierDay{day: day, last: map[string]Message{}}
	if ts := p.tierStore(); ts != nil {
		rows, err := ts.ListSince(ctx, dayStart(now), 5000)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if tierable(r.Status) {
				next.note(r)
			}
		}
	}
	p.today = next
	return nil
}

func (d *tierDay) note(m Message) {
	if m.Fields["tier"] == TierToday && m.Category != "digest" {
		d.pushed++
	}
	key := topicOf(m)
	if old, ok := d.last[key]; !ok || m.ID > old.ID {
		d.last[key] = m
	}
}

func prefsByKind(rows []TierPref) map[string]TierPref {
	out := map[string]TierPref{}
	for _, r := range rows {
		out[r.Kind] = r
	}
	return out
}

func capOf(prefs map[string]TierPref) int {
	if g, ok := prefs[prefGlobal]; ok && g.Value != nil {
		return *g.Value
	}
	return DefaultDailyCap
}

// enrich 定级并写好五句话。读持仓或设定失败时照样发，只在句子里说明没查到。
func (p *Pipeline) enrich(ctx context.Context, msg *Message) {
	if msg.Fields == nil {
		msg.Fields = map[string]string{}
	}
	var held []Holding
	known := false
	prefs := map[string]TierPref{}
	if ts := p.tierStore(); ts != nil {
		if rows, err := ts.Holdings(ctx); err == nil {
			known = true
			for _, h := range rows {
				if sym := msg.Fields["symbol"]; sym != "" && h.Qty > 0 && sameSymbol(h.Symbol, sym) {
					held = append(held, h)
				}
			}
		}
		if rows, err := ts.TierPrefs(ctx); err == nil {
			prefs = prefsByKind(rows)
		}
	}
	msg.Fields["tier_kind"] = tierKind(*msg)
	// 持仓没查到不等于没有持仓：按可能持有处理，宁可多提醒一次。
	tier := defaultTier(*msg, len(held) > 0 || (!known && msg.Fields["symbol"] != ""))
	if pr, ok := prefs[msg.Fields["tier_kind"]]; ok && tierRank(pr.Tier) > 0 && !safetyAlert(*msg) {
		tier = pr.Tier
	}
	msg.Fields["tier"] = tier
	b := buildBrief(*msg, held, known)
	if len(held) > 0 {
		msg.Fields["held"] = "1"
	}
	msg.Fields["brief_what"], msg.Fields["brief_holding"], msg.Fields["brief_size"], msg.Fields["brief_confidence"], msg.Fields["brief_action"] = b.What, b.Holding, b.Size, b.Confidence, b.Action
}

func sameSymbol(a, b string) bool {
	x, _, _ := strings.Cut(strings.ToUpper(strings.TrimSpace(a)), ".")
	y, _, _ := strings.Cut(strings.ToUpper(strings.TrimSpace(b)), ".")
	return x != "" && x == y
}

func (p *Pipeline) fold(ctx context.Context, row Message, status, why string) error {
	row.Fields["fold"] = why
	if ts := p.tierStore(); ts != nil {
		return ts.SetFold(ctx, row.ID, status, row.Fields)
	}
	return p.store.MarkHeld(ctx, row.ID)
}

// routeTier 决定一条非安全提醒的去向；push=true 才单独推送。
func (p *Pipeline) routeTier(ctx context.Context, row *Message, quiet bool) (push bool, err error) {
	tier := row.Fields["tier"]
	if safetyAlert(*row) {
		return true, nil
	}
	if last, ok := p.today.last[topicOf(*row)]; ok && row.Category != "digest" {
		why := repushReason(last, *row)
		if why == "" {
			return false, p.fold(ctx, *row, StatusQueued, FoldSameCause)
		}
		row.Fields["repush"] = why
	}
	switch tier {
	case TierMust:
		return true, nil
	case TierLedger:
		return false, p.fold(ctx, *row, StatusRecorded, FoldTier)
	case TierFYI:
		return false, p.fold(ctx, *row, StatusQueued, FoldTier)
	}
	if quiet {
		return false, p.fold(ctx, *row, StatusQueued, FoldQuiet)
	}
	limit := DefaultDailyCap
	if ts := p.tierStore(); ts != nil {
		if rows, err := ts.TierPrefs(ctx); err == nil {
			limit = capOf(prefsByKind(rows))
		}
	}
	if p.today.pushed >= limit {
		return false, p.fold(ctx, *row, StatusQueued, FoldCap)
	}
	return true, nil
}

type digestSlot struct {
	key, name string
	minute    int
}

var digestSlots = []digestSlot{{"pre", "盘前汇总", 8*60 + 40}, {"noon", "午间汇总", 11*60 + 35}, {"close", "盘后汇总", 15*60 + 10}}

const (
	digestLate  = 90 * time.Minute // 错过这么久就并进下一次，不补发过时的汇总
	digestLines = 12
)

type digestQueue interface {
	QueueCount(context.Context) (int, error)
	QueueWindow(context.Context) ([]Message, error)
	SealDigest(context.Context, Message, []int) (Message, bool, error)
}

// digest 在盘前、午间、盘后各把攒下的提醒合成一条。没有内容就不发。
func (p *Pipeline) digest(ctx context.Context, now time.Time) error {
	ts := p.tierStore()
	if ts == nil {
		return nil
	}
	if s, err := p.session(now); err != nil || s.Phase == "" {
		return err
	}
	if open, err := tradecal.Default.Open(now); err != nil || !open {
		return err
	}
	start := dayStart(now)
	for _, slot := range digestSlots {
		at := start.Add(time.Duration(slot.minute) * time.Minute)
		if now.Before(at) || now.Sub(at) > digestLate {
			continue
		}
		q, durable := p.store.(digestQueue)
		var rows []Message
		var err error
		if durable {
			rows, err = q.QueueWindow(ctx)
		} else {
			rows, err = p.store.ListStatus(ctx, StatusQueued)
		}
		if err != nil || len(rows) == 0 {
			return err
		}
		id := "digest:" + start.Format("2006-01-02") + ":" + slot.key
		msg := buildDigest(id, slot.name, rows)
		msg.CreatedAt = now
		msg.Fields["tier"], msg.Fields["tier_kind"] = TierToday, "digest"
		if durable {
			ids := make([]int, 0, len(rows))
			for _, r := range rows {
				ids = append(ids, r.ID)
			}
			msg.Fields["watermark"] = strconv.Itoa(ids[len(ids)-1])
			msg.Fields["queued_count"] = strconv.Itoa(len(ids))
			row, dup, err := q.SealDigest(ctx, msg, ids)
			if err != nil || dup {
				return err
			}
			return p.deliver(ctx, row)
		}
		row, dup, err := p.store.Insert(ctx, msg)
		if err != nil {
			return err
		}
		if dup {
			continue // 这一档已经发过；之后攒下的进下一次
		}
		ids := make([]int, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		if err := ts.MarkDigested(ctx, ids, row.ID); err != nil {
			return err
		}
		return p.deliver(ctx, row)
	}
	return nil
}

func buildDigest(id, name string, rows []Message) Message {
	type item struct {
		m Message
		n int
	}
	byTopic := map[string]*item{}
	var list []*item
	for _, r := range rows { // 同一原因只列最新一条
		k := topicOf(r)
		if it, ok := byTopic[k]; ok {
			it.n += 1 + r.MergeCount
			if r.ID > it.m.ID {
				it.m = r
			}
			continue
		}
		it := &item{m: r, n: 1 + r.MergeCount}
		byTopic[k] = it
		list = append(list, it)
	}
	score := func(m Message) int {
		s := tierRank(m.Fields["tier"])*10 + priorityRank(m.Priority)
		if m.Fields["held"] == "1" {
			s += 100
		}
		return s
	}
	sort.SliceStable(list, func(i, j int) bool {
		if a, b := score(list[i].m), score(list[j].m); a != b {
			return a > b
		}
		return list[i].m.ID > list[j].m.ID
	})
	held, capped := 0, 0
	var lines []string
	for i, it := range list {
		if it.m.Fields["held"] == "1" {
			held++
		}
		if it.m.Fields["fold"] == FoldCap {
			capped++
		}
		if i >= digestLines {
			continue
		}
		line := "· " + clip(it.m.Title, 60)
		if it.m.Fields["held"] == "1" {
			line = "· [持仓] " + clip(it.m.Title, 60)
		}
		if it.n > 1 {
			line += fmt.Sprintf("（%d 次）", it.n)
		}
		lines = append(lines, line)
	}
	if n := len(list) - digestLines; n > 0 {
		lines = append(lines, fmt.Sprintf("另有 %d 件，见通知中心", n))
	}
	holding := "都与你的持仓无关"
	if held > 0 {
		holding = fmt.Sprintf("其中 %d 件涉及你的持仓，排在最前", held)
	}
	what := fmt.Sprintf("攒下 %d 件不急的事", len(list))
	if capped > 0 {
		what += fmt.Sprintf("，其中 %d 件是超过每日上限转来的", capped)
	}
	b := Brief{What: what, Holding: holding, Size: "逐条见下", Confidence: "只做归并，没有新的判断", Action: "有空时通读一遍，不需要立即操作"}
	return Message{
		EventID: id, Source: "notify", Subject: "notify.digest", Category: "digest", Priority: PriHigh,
		Title: fmt.Sprintf("%s：%d 件", name, len(list)), Body: strings.Join(lines, "\n"), DedupKey: id, Status: StatusPending,
		Fields: map[string]string{"brief_what": b.What, "brief_holding": b.Holding, "brief_size": b.Size, "brief_confidence": b.Confidence, "brief_action": b.Action},
	}
}

// DemoteHint 是「这类提醒你一直没看，要不要降级」的建议。只建议，不自动改。
type DemoteHint struct {
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	From    string `json:"from"`
	To      string `json:"to"`
	Ignored int    `json:"ignored"`
}

func demoteHints(rows []Message, prefs map[string]TierPref, now time.Time) []DemoteHint {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].CreatedAt.After(rows[j].CreatedAt) })
	streak, broken, sample := map[string]int{}, map[string]bool{}, map[string]Message{}
	for _, r := range rows {
		kind := r.Fields["tier_kind"]
		if kind == "" || kind == "digest" || safetyAlert(r) || !tierable(r.Status) || broken[kind] || now.Sub(r.CreatedAt) < ignoredGrace {
			continue
		}
		if !r.ReadAt.IsZero() || (!prefs[kind].DismissedAt.IsZero() && !r.CreatedAt.After(prefs[kind].DismissedAt)) {
			broken[kind] = true
			continue
		}
		if _, ok := sample[kind]; !ok {
			sample[kind] = r
		}
		streak[kind]++
	}
	out := []DemoteHint{}
	for kind, n := range streak {
		if n < ignoredStreak {
			continue
		}
		from := sample[kind].Fields["tier"]
		if p := prefs[kind].Tier; tierRank(p) > 0 {
			from = p
		}
		to := map[string]string{TierMust: TierToday, TierToday: TierFYI, TierFYI: TierLedger}[from]
		if to == "" {
			continue
		}
		out = append(out, DemoteHint{Kind: kind, Label: kindLabel(kind), From: from, To: to, Ignored: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}

func kindLabel(kind string) string {
	cat, sub, _ := strings.Cut(kind, ":")
	name := map[string]string{"signal": "交易信号", "fill": "成交回报", "intel": "消息", "market": "盘中异动", "briefing": "晨报", "review": "复盘", "risk": "风控", "trade": "交易通道", "system": "系统", "datahub": "数据源"}[cat]
	if name == "" {
		name = cat
	}
	if sub != "" {
		if cat == "market" {
			sub = marketKindLabel(sub)
		}
		name += "·" + sub
	}
	return name
}

// TierStatus 是设置页与通知中心要的分级现状。
type TierStatus struct {
	DailyCap    int          `json:"daily_cap"`
	PushedToday int          `json:"pushed_today"`
	Queued      int          `json:"queued"`
	Overrides   []TierPref   `json:"overrides"`
	Hints       []DemoteHint `json:"hints"`
}

var ErrTierInvalid = errors.New("notify: tier setting invalid")

func (p *Pipeline) TierStatus(ctx context.Context) (TierStatus, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := TierStatus{DailyCap: DefaultDailyCap, Overrides: []TierPref{}, Hints: []DemoteHint{}}
	ts := p.tierStore()
	if ts == nil {
		return out, nil
	}
	now := p.now()
	if err := p.loadDay(ctx, now); err != nil {
		return out, err
	}
	rows, err := ts.TierPrefs(ctx)
	if err != nil {
		return out, err
	}
	prefs := prefsByKind(rows)
	out.DailyCap, out.PushedToday = capOf(prefs), p.today.pushed
	for _, r := range rows {
		if r.Kind != prefGlobal && tierRank(r.Tier) > 0 {
			out.Overrides = append(out.Overrides, r)
		}
	}
	if q, ok := p.store.(digestQueue); ok {
		count, err := q.QueueCount(ctx)
		if err != nil {
			return out, err
		}
		out.Queued = count
	} else {
		queued, err := p.store.ListStatus(ctx, StatusQueued)
		if err != nil {
			return out, err
		}
		out.Queued = len(queued)
	}
	recent, err := ts.ListSince(ctx, now.AddDate(0, 0, -30), 5000)
	if err != nil {
		return out, err
	}
	out.Hints = demoteHints(recent, prefs, now)
	return out, nil
}

// TierUpdate 是一次设定。Tier 为 "default" 时恢复默认；Dismiss 表示用户不接受降级建议。
type TierUpdate struct {
	DailyCap *int   `json:"daily_cap"`
	Kind     string `json:"kind"`
	Tier     string `json:"tier"`
	Dismiss  bool   `json:"dismiss"`
	Actor    string `json:"actor"`
}

func (p *Pipeline) UpdateTier(ctx context.Context, in TierUpdate) error {
	ts := p.tierStore()
	if ts == nil {
		return ErrTierInvalid
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	actor := clip(strings.TrimSpace(in.Actor), 64)
	if in.DailyCap != nil {
		if *in.DailyCap < 0 || *in.DailyCap > maxDailyCap {
			return fmt.Errorf("%w: 每日上限必须在 0 到 %d 之间", ErrTierInvalid, maxDailyCap)
		}
		if err := ts.SaveTierPref(ctx, TierPref{Kind: prefGlobal, Value: in.DailyCap, UpdatedBy: actor}); err != nil {
			return err
		}
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		if in.DailyCap == nil {
			return fmt.Errorf("%w: 没有要修改的内容", ErrTierInvalid)
		}
		return nil
	}
	if kind == prefGlobal || kind == "digest" || len(kind) > 96 {
		return fmt.Errorf("%w: 提醒类别无效", ErrTierInvalid)
	}
	if safetyKind(kind) {
		return fmt.Errorf("%w: 资金安全和急停提醒不能降级", ErrTierInvalid)
	}
	rows, err := ts.TierPrefs(ctx)
	if err != nil {
		return err
	}
	pref := prefsByKind(rows)[kind]
	pref.Kind, pref.UpdatedBy = kind, actor
	switch {
	case in.Dismiss:
		pref.DismissedAt = p.now()
	case in.Tier == "default":
		pref.Tier = ""
	case tierRank(in.Tier) > 0:
		// 改了级别就从现在重新数忽略次数，否则会马上又建议再降一级。
		pref.Tier, pref.DismissedAt = in.Tier, p.now()
	default:
		return fmt.Errorf("%w: 级别只能是 must / today / fyi / ledger / default", ErrTierInvalid)
	}
	return ts.SaveTierPref(ctx, pref)
}
