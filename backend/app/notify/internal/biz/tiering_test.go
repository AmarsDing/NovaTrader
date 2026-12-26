package biz

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"server/pkg/events"
	"server/pkg/tradecal"
)

type tierFake struct {
	*fakeStore
	held  []Holding
	prefs map[string]TierPref
}

func (s *tierFake) ListSince(_ context.Context, since time.Time, _ int) ([]Message, error) {
	var out []Message
	for _, r := range s.rows {
		if !r.CreatedAt.Before(since) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *tierFake) SetFold(_ context.Context, id int, status string, fields map[string]string) error {
	for i := range s.rows {
		if s.rows[i].ID == id {
			s.rows[i].Status, s.rows[i].Fields = status, fields
		}
	}
	return nil
}

func (s *tierFake) MarkDigested(_ context.Context, ids []int, digestID int) error {
	for _, id := range ids {
		for i := range s.rows {
			if s.rows[i].ID == id {
				s.rows[i].Status, s.rows[i].MergedInto = StatusDigested, digestID
			}
		}
	}
	return nil
}

func (s *tierFake) TierPrefs(context.Context) ([]TierPref, error) {
	var out []TierPref
	for _, p := range s.prefs {
		out = append(out, p)
	}
	return out, nil
}

func (s *tierFake) SaveTierPref(_ context.Context, p TierPref) error { s.prefs[p.Kind] = p; return nil }
func (s *tierFake) Holdings(context.Context) ([]Holding, error)      { return s.held, nil }

func tierPipe(at *time.Time) (*Pipeline, *tierFake, *fakeDesk) {
	value := 10_000.0
	st := &tierFake{fakeStore: &fakeStore{}, prefs: map[string]TierPref{}, held: []Holding{{Symbol: "600519.SH", Qty: 100, Value: &value}}}
	d := &fakeDesk{}
	p := NewPipeline(Config{RetryMax: 1}, st, d, &fakeFei{skip: true})
	p.now = func() time.Time { return *at }
	return p, st, d
}

func at1012(h, m int) time.Time { return time.Date(2026, 10, 12, h, m, 0, 0, tradecal.Shanghai()) }

func send(t *testing.T, p *Pipeline, subject string, payload map[string]any) {
	t.Helper()
	if err := p.Handle(context.Background(), mustEnv(t, "test", subject, payload)); err != nil {
		t.Fatal(err)
	}
}

func surge(sym, kind string, pct float64) map[string]any {
	return map[string]any{"symbol": sym, "kind": kind, "pct": pct}
}

func TestTierDependsOnHolding(t *testing.T) {
	now := at1012(10, 0)
	p, st, d := tierPipe(&now)
	send(t, p, events.SubjectMarketAlert, surge("600519.SH", "plunge", -6))
	send(t, p, events.SubjectMarketAlert, surge("000001.SZ", "plunge", -6))
	if d.n.Load() != 1 || st.rows[0].Fields["tier"] != TierMust || st.rows[1].Fields["tier"] != TierFYI || st.rows[1].Status != StatusQueued {
		t.Fatalf("%d %+v", d.n.Load(), st.rows)
	}
	b := BriefOf(st.rows[0])
	if b == nil || !strings.Contains(b.Holding, "模拟盘 100 股") || !strings.Contains(b.Size, "-6.00%") || !strings.Contains(b.Confidence, "没有历史样本") {
		t.Fatalf("%+v", b)
	}
	text := Render("", st.rows[1])
	for _, head := range []string{"发生了什么：", "影响哪只持仓：你目前没有持有", "大概多大：", "把握多少：", "现在能做什么：没有持仓"} {
		if !strings.Contains(text, head) {
			t.Fatalf("缺「%s」：%s", head, text)
		}
	}
	// 有影响估计时换算成钱；样本少要直说。
	send(t, p, events.SubjectIntelAlert, map[string]any{"cluster_id": 3, "level": "high", "title": "解禁", "stocks": []string{"600519.SH"}, "impact_low_bp": -200, "impact_high_bp": -50, "samples": 12})
	b = BriefOf(st.rows[2])
	if !strings.Contains(b.Size, "-2.0% 到 -0.5%") || !strings.Contains(b.Size, "-200 到 -50 元") || !strings.Contains(b.Confidence, "把握低") {
		t.Fatalf("%+v", b)
	}
}

func TestDailyCapSparesSafety(t *testing.T) {
	now := at1012(10, 0)
	p, st, d := tierPipe(&now)
	for i := 0; i < 20; i++ {
		send(t, p, events.SubjectTradeFill, map[string]any{"Symbol": "600519.SH", "Side": "buy", "Qty": 100 + i, "Price": 10, "ClientOrderID": fmt.Sprint(i)})
	}
	if d.n.Load() != DefaultDailyCap {
		t.Fatalf("普通提醒应停在 12 条：%d", d.n.Load())
	}
	if last := st.rows[19]; last.Status != StatusQueued || last.Fields["fold"] != FoldCap {
		t.Fatalf("%+v", last)
	}
	for i := 0; i < 3; i++ {
		send(t, p, events.SubjectRiskAlert, map[string]any{"kind": "killswitch", "message": fmt.Sprint("急停 ", i)})
	}
	if d.n.Load() != DefaultDailyCap+3 {
		t.Fatalf("急停必须全部送达：%d", d.n.Load())
	}
	// 重启后上限不能清零；免打扰时段急停照样送达。
	p2 := NewPipeline(Config{RetryMax: 1}, st, d, &fakeFei{skip: true})
	now = at1012(15, 5)
	p2.now = func() time.Time { return now }
	send(t, p2, events.SubjectTradeFill, map[string]any{"Symbol": "600519.SH", "Side": "sell", "Qty": 9, "Price": 10, "ClientOrderID": "z"})
	send(t, p2, events.SubjectRiskAlert, map[string]any{"kind": "killswitch", "message": "盘后急停"})
	if d.n.Load() != DefaultDailyCap+4 {
		t.Fatalf("%d", d.n.Load())
	}
}

func TestSameCauseRepushOnlyOnChange(t *testing.T) {
	now := at1012(10, 0)
	p, st, d := tierPipe(&now)
	step := func(min int, kind string, pct float64, want int32, status string) {
		t.Helper()
		now = at1012(10, min)
		send(t, p, events.SubjectMarketAlert, surge("600519.SH", kind, pct))
		if d.n.Load() != want || st.rows[len(st.rows)-1].Status != status {
			t.Fatalf("%s %.1f at %d: pushed %d status %s", kind, pct, min, d.n.Load(), st.rows[len(st.rows)-1].Status)
		}
	}
	step(0, "surge", 4, 1, StatusSent)
	step(5, "surge", 5, 1, StatusMerged)      // 十分钟内同因合并
	step(30, "surge", 5, 1, StatusQueued)     // 出窗但没有实质变化
	step(31, "limit_up", 10, 2, StatusSent)   // 影响翻倍
	step(32, "break", 7, 3, StatusSent)       // 方向反转
	step(50, "plunge", -7, 4, StatusSent)     // 级别升高（持仓急跌）
	step(55, "plunge", -7.5, 4, StatusMerged) // 必须处理的同因也合并
	if st.rows[4].Fields["repush"] != "方向反转" {
		t.Fatalf("%+v", st.rows[4].Fields)
	}
}

func TestDigestThreeTimesADay(t *testing.T) {
	ctx := context.Background()
	now := at1012(10, 0)
	p, st, d := tierPipe(&now)
	for i := 0; i < 15; i++ {
		send(t, p, events.SubjectMarketAlert, surge(fmt.Sprintf("0000%02d.SZ", i), "surge", 5))
	}
	if d.n.Load() != 0 {
		t.Fatalf("与持仓无关的异动不单独推：%d", d.n.Load())
	}
	now = at1012(11, 40)
	for i := 0; i < 2; i++ {
		if err := p.Flush(ctx); err != nil {
			t.Fatal(err)
		}
	}
	row := st.rows[15]
	if d.n.Load() != 1 || row.Category != "digest" || !strings.Contains(row.Title, "午间汇总：15 件") || !strings.Contains(row.Body, "另有 3 件") {
		t.Fatalf("%d %+v", d.n.Load(), row)
	}
	if st.rows[0].Status != StatusDigested || st.rows[0].MergedInto != row.ID {
		t.Fatalf("%+v", st.rows[0])
	}
	// 盘后没有新内容就不发；周六不发。
	now = at1012(15, 12)
	if err := p.Flush(ctx); err != nil || d.n.Load() != 1 {
		t.Fatalf("%v %d", err, d.n.Load())
	}
	now = time.Date(2026, 10, 17, 11, 0, 0, 0, tradecal.Shanghai())
	send(t, p, events.SubjectMarketAlert, surge("000001.SZ", "surge", 5))
	now = now.Add(40 * time.Minute)
	if err := p.Flush(ctx); err != nil || d.n.Load() != 1 {
		t.Fatalf("%v %d", err, d.n.Load())
	}
}

func TestDemoteHintNeedsTwentyIgnoredAndUserConfirm(t *testing.T) {
	ctx := context.Background()
	now := at1012(14, 0)
	p, st, _ := tierPipe(&now)
	for i := 0; i < 20; i++ {
		st.next++
		st.rows = append(st.rows, Message{ID: st.next, Category: "fill", Status: StatusSent, Priority: PriHigh, CreatedAt: now.AddDate(0, 0, -3).Add(time.Duration(i) * time.Minute),
			Fields: map[string]string{"tier": TierToday, "tier_kind": "fill"}})
		st.next++
		st.rows = append(st.rows, Message{ID: st.next, Category: "risk", Status: StatusSent, Priority: PriCritical, CreatedAt: now.AddDate(0, 0, -3), Fields: map[string]string{"tier": TierMust, "tier_kind": "risk:killswitch"}})
	}
	got, err := p.TierStatus(ctx)
	if err != nil || len(got.Hints) != 1 || got.Hints[0].Kind != "fill" || got.Hints[0].To != TierFYI {
		t.Fatalf("%+v %v", got, err)
	}
	if len(st.prefs) != 0 {
		t.Fatal("只能建议，不能自动降级")
	}
	st.rows[10].ReadAt = now // 中间看过一条，连续次数就断了
	if got, _ = p.TierStatus(ctx); len(got.Hints) != 0 {
		t.Fatalf("%+v", got.Hints)
	}
	st.rows[10].ReadAt = time.Time{}
	if err = p.UpdateTier(ctx, TierUpdate{Kind: "fill", Tier: TierFYI, Actor: "ada"}); err != nil {
		t.Fatal(err)
	}
	if got, _ = p.TierStatus(ctx); len(got.Hints) != 0 || len(got.Overrides) != 1 {
		t.Fatalf("%+v", got)
	}
	for _, bad := range []TierUpdate{{Kind: "risk:killswitch", Tier: TierLedger}, {Kind: "trade", Tier: TierFYI}, {Kind: "fill", Tier: "nope"}, {}} {
		if err := p.UpdateTier(ctx, bad); err == nil {
			t.Fatalf("应拒绝 %+v", bad)
		}
	}
	zero := 0
	if err := p.UpdateTier(ctx, TierUpdate{DailyCap: &zero}); err != nil {
		t.Fatal(err)
	}
	if got, _ = p.TierStatus(ctx); got.DailyCap != 0 {
		t.Fatalf("%+v", got)
	}
}
