package biz

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"server/pkg/events"
	"server/pkg/tradecal"
)

// Pipeline 做分级、合并、免打扰和双渠道发送。
type Pipeline struct {
	cfg       Config
	store     Store
	desktop   Desktop
	feishu    Feishu
	incidents *IncidentEngine
	bot       *FeishuBot
	now       func() time.Time
	session   func(time.Time) (tradecal.Session, error)
	sleep     func(time.Duration)
	flushMu   sync.Mutex
	mu        sync.Mutex
	today     tierDay // 当天已推条数与同因状态，见 tiering.go
}

func NewPipeline(cfg Config, store Store, desktop Desktop, feishu Feishu) *Pipeline {
	p := &Pipeline{
		cfg: cfg, store: store, desktop: desktop, feishu: feishu,
		now:     time.Now,
		session: tradecal.Default.SessionAt,
		sleep:   time.Sleep,
	}
	if is, ok := store.(IncidentStore); ok && is != nil {
		p.incidents = NewIncidentEngine(is)
	}
	if bp, ok := store.(BotReadOnlyProvider); ok && bp != nil {
		p.bot = NewFeishuBot(bp)
	} else {
		p.bot = NewFeishuBot(nil)
	}
	return p
}

func (p *Pipeline) Incidents() *IncidentEngine {
	if p == nil {
		return nil
	}
	return p.incidents
}

func (p *Pipeline) SetIncidents(e *IncidentEngine) {
	if p != nil {
		p.incidents = e
	}
}

func (p *Pipeline) FeishuBot() *FeishuBot {
	if p == nil {
		return NewFeishuBot(nil)
	}
	if p.bot == nil {
		return NewFeishuBot(nil)
	}
	return p.bot
}

func (p *Pipeline) SetFeishuBot(b *FeishuBot) {
	if p != nil {
		p.bot = b
	}
}

// Handle 处理一条上游事件。数据库失败返回错误，渠道失败只记在记录里。
func (p *Pipeline) Handle(ctx context.Context, env events.Envelope) error {
	msg, ok := Classify(env)
	if !ok {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.handle(ctx, msg)
}

func (p *Pipeline) handle(ctx context.Context, msg Message) error {
	msg.CreatedAt = p.now()
	if err := p.loadDay(ctx, msg.CreatedAt); err != nil {
		return err
	}
	p.enrich(ctx, &msg)
	row, dup, err := p.store.Insert(ctx, msg)
	if err != nil {
		return err
	}
	if dup {
		if row.Status == StatusPending {
			return p.deliver(ctx, row)
		}
		return nil
	}
	window := p.cfg.windowFor(msg.Category)
	if !safetyAlert(row) {
		window = max(window, sameCauseWindow)
	}
	since := msg.CreatedAt.Add(-window)
	anchor, err := p.store.Recent(ctx, row.DedupKey, since, row.ID)
	if err != nil {
		return err
	}
	// 更紧急的一条不并进较轻的那条里，否则升级为严重的告警永远不会弹出来。
	// 方向反转、影响翻倍同理：并进去就等于没告诉用户。
	if anchor != nil && repushReason(*anchor, row) == "" {
		return p.store.MarkMerged(ctx, row.ID, anchor.ID, msg)
	}
	quiet, err := p.quiet(msg.CreatedAt)
	push, rerr := p.routeTier(ctx, &row, quiet || err != nil)
	if rerr != nil || !push {
		return rerr
	}
	if err := p.deliver(ctx, row); err != nil {
		return err
	}
	p.today.note(row)
	return nil
}

// Flush 在放行时段把压住的通知发出去。同一 dedup_key 只发最新的一条。
func (p *Pipeline) Flush(ctx context.Context) error {
	// 扫描历史积压及外部补投不能占用新告警的实时处理锁。
	p.flushMu.Lock()
	defer p.flushMu.Unlock()
	if derr := p.digest(ctx, p.now()); derr != nil {
		return derr
	}
	quiet, err := p.quiet(p.now())
	if rerr := p.redeliver(ctx, err != nil || quiet); rerr != nil {
		return rerr
	}
	if err != nil || quiet {
		return nil
	}
	rows, err := p.store.ListStatus(ctx, StatusHeld)
	if err != nil {
		return err
	}
	groups := map[string][]Message{}
	var order []string
	for _, row := range rows {
		if _, ok := groups[row.DedupKey]; !ok {
			order = append(order, row.DedupKey)
		}
		groups[row.DedupKey] = append(groups[row.DedupKey], row)
	}
	for _, key := range order {
		g := groups[key]
		latest := g[len(g)-1]
		for _, old := range g[:len(g)-1] {
			if err := p.store.MarkMerged(ctx, old.ID, latest.ID, latest); err != nil {
				return err
			}
		}
		fresh, err := p.store.Get(ctx, latest.ID)
		if err != nil {
			return err
		}
		if err := p.deliver(ctx, fresh); err != nil {
			return err
		}
	}
	return nil
}

const (
	// redeliverWithin 之外的通知不再补投：半小时前的盘中告警已经没有操作意义。
	redeliverWithin = 30 * time.Minute
	redeliverBatch  = 3
	redeliverGap    = 30 * time.Second
)

// redeliver 补投送达失败的通知。首次投递只在几秒内重试，飞书限流或断网一分钟就会永久丢掉
// 一条停机告警；这里每轮挑最近几条、只补没送达的渠道。免打扰时段只补严重级。
func (p *Pipeline) redeliver(ctx context.Context, quiet bool) error {
	rows, err := p.store.ListUndelivered(ctx, p.now().Add(-redeliverWithin), 50)
	if err != nil {
		return err
	}
	sort.SliceStable(rows, func(i, j int) bool { return priorityRank(rows[i].Priority) > priorityRank(rows[j].Priority) })
	n := 0
	for _, row := range rows {
		if quiet && !urgent(row) && row.Category != "digest" {
			continue
		}
		// 越拖越久就隔得越开（距建立时间的一半），webhook 配错时半小时内也只多试十来次。
		gap := max(redeliverGap, p.now().Sub(row.CreatedAt)/2)
		if p.now().Sub(row.SentAt) < gap {
			continue
		}
		if n++; n > redeliverBatch {
			return nil
		}
		// 每个渠道只试一次：这里持有流水线的锁，不能让补投挡住新来的告警。
		if err := p.deliverTries(ctx, row, 1); err != nil {
			return err
		}
	}
	return nil
}

// urgent 是免打扰时段也要发的提醒。升级前写入的行没有级别，仍按优先级判断。
func urgent(m Message) bool {
	if t := m.Fields["tier"]; t != "" {
		return t == TierMust
	}
	return m.Priority == PriCritical
}

func priorityRank(p string) int {
	switch p {
	case PriCritical:
		return 3
	case PriHigh:
		return 2
	default:
		return 1
	}
}

// Recover 重投进程退出前没写完的 pending。
func (p *Pipeline) Recover(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	rows, err := p.store.ListStatus(ctx, StatusPending)
	if err != nil {
		return err
	}
	quiet, qerr := p.quiet(p.now())
	for _, row := range rows {
		if (qerr != nil || quiet) && !urgent(row) && row.Category != "digest" {
			if err := p.store.MarkHeld(ctx, row.ID); err != nil {
				return err
			}
			continue
		}
		if err := p.deliver(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

func (p *Pipeline) List(ctx context.Context, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	return p.store.List(ctx, limit)
}

func (p *Pipeline) Get(ctx context.Context, id int) (Message, error) {
	return p.store.Get(ctx, id)
}

// MarkRead 通知中心逐条已读回写。校验在 service 层，这里只做透传。
func (p *Pipeline) MarkRead(ctx context.Context, ids []int64, at time.Time) (int64, error) {
	return p.store.MarkRead(ctx, ids, at)
}

func (p *Pipeline) quiet(at time.Time) (bool, error) {
	s, err := p.session(at)
	if err != nil {
		return true, err
	}
	return Quiet(s), nil
}

func (p *Pipeline) deliver(ctx context.Context, row Message) error {
	return p.deliverTries(ctx, row, p.cfg.retries())
}

func (p *Pipeline) deliverTries(ctx context.Context, row Message, tries int) error {
	fresh := row
	if got, err := p.store.Get(ctx, row.ID); err == nil {
		fresh = got
	}
	text := Render(p.cfg.template(fresh.Category), fresh)
	note := DesktopNote{
		ID: fresh.ID, EventID: fresh.EventID, Priority: fresh.Priority,
		Category: fresh.Category, Level: fresh.Fields["level"], Symbol: fresh.Fields["symbol"],
		Title: fresh.Title, Body: text, At: p.now(), DedupKey: fresh.DedupKey, TraceID: fresh.TraceID,
		Tier: fresh.Fields["tier"], TierKind: fresh.Fields["tier_kind"], Brief: BriefOf(fresh), Repush: fresh.Fields["repush"],
	}
	var deskErr, feiErr error
	deskN, feiN := fresh.DesktopAttempts, fresh.FeishuAttempts
	var wg sync.WaitGroup
	wg.Add(2)
	// 补投时已送达的渠道不再发第二遍。
	go func() {
		defer wg.Done()
		if fresh.DesktopStatus == ChannelSent {
			return
		}
		deskN, deskErr = p.retry(ctx, tries, func() error { return p.desktop.Push(ctx, note) })
	}()
	go func() {
		defer wg.Done()
		if fresh.FeishuStatus == ChannelSent {
			return
		}
		feiN, feiErr = p.retry(ctx, tries, func() error { return p.feishu.Send(ctx, text) })
	}()
	wg.Wait()
	fresh.Rendered = text
	fresh.DesktopStatus = channelStatus(deskErr)
	fresh.DesktopAttempts = deskN
	fresh.DesktopError = errText(deskErr)
	fresh.FeishuStatus = channelStatus(feiErr)
	fresh.FeishuAttempts = feiN
	fresh.FeishuError = errText(feiErr)
	fresh.Status = messageStatus(fresh.DesktopStatus, fresh.FeishuStatus)
	fresh.SentAt = p.now()
	return p.store.SaveDelivery(ctx, fresh)
}

func (p *Pipeline) retry(ctx context.Context, n int, fn func() error) (int, error) {
	var err error
	for i := 1; i <= n; i++ {
		if ctx.Err() != nil {
			return i, ctx.Err()
		}
		err = fn()
		if err == nil || errors.Is(err, ErrSkipped) {
			return i, err
		}
		if i < n {
			p.sleep(p.cfg.base() << (i - 1))
		}
	}
	return n, err
}

func channelStatus(err error) string {
	switch {
	case err == nil:
		return ChannelSent
	case errors.Is(err, ErrSkipped):
		return ChannelSkipped
	default:
		return ChannelFailed
	}
}

func errText(err error) string {
	if err == nil || errors.Is(err, ErrSkipped) {
		return ""
	}
	return clip(err.Error(), 500)
}

func messageStatus(desktop, feishu string) string {
	sent := desktop == ChannelSent || feishu == ChannelSent
	bad := desktop == ChannelFailed || feishu == ChannelFailed
	if sent && bad {
		return StatusPartial
	}
	if sent {
		return StatusSent
	}
	return StatusFailed
}
