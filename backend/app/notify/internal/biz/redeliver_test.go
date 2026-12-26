package biz

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"server/pkg/events"
)

func riskEvent(t *testing.T, message string) events.Envelope {
	return mustEnv(t, "risk", events.SubjectRiskAlert, map[string]any{"kind": "killswitch", "message": message})
}

// 一分钟内「停机、解除、再停机」三条内容不同，都必须送达；完全相同的才合并。
func TestRiskAlertsMergeOnlyIdenticalContent(t *testing.T) {
	p, _, desk, _ := newPipe(false)
	at := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)
	for i, msg := range []string{"已停机：回撤", "已解除停机", "已停机：断流", "已停机：断流"} {
		p.now = func() time.Time { return at.Add(time.Duration(i) * 10 * time.Second) }
		if err := p.Handle(context.Background(), riskEvent(t, msg)); err != nil {
			t.Fatal(err)
		}
	}
	if len(desk.notes) != 3 {
		t.Fatalf("应送达 3 条，实际 %d", len(desk.notes))
	}
}

func TestEscalatedPriorityIsNotMerged(t *testing.T) {
	p, _, desk, _ := newPipe(false)
	at := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)
	for i, level := range []string{"warning", "critical", "critical"} {
		env := mustEnv(t, "intel", events.SubjectIntelAlert, map[string]any{"cluster_id": 9, "level": level, "title": "立案调查", "stocks": []string{"600519.SH"}})
		p.now = func() time.Time { return at.Add(time.Duration(i) * time.Second) }
		if err := p.Handle(context.Background(), env); err != nil {
			t.Fatal(err)
		}
	}
	if len(desk.notes) != 2 || desk.notes[1].Priority != PriCritical {
		t.Fatalf("升级为严重的一条必须单独送达：%+v", desk.notes)
	}
}

// 飞书断线超过首次重试后，后台要补投，且不重复已送达的桌面端。
func TestFailedChannelIsRedelivered(t *testing.T) {
	p, store, desk, fei := newPipe(true) // 免打扰时段：严重级仍要补
	at := time.Date(2026, 10, 9, 15, 10, 0, 0, time.UTC)
	p.now = func() time.Time { return at }
	fei.err = errors.New("offline")
	if err := p.Handle(context.Background(), riskEvent(t, "已停机")); err != nil {
		t.Fatal(err)
	}
	if store.rows[0].Status != StatusPartial {
		t.Fatalf("status %s", store.rows[0].Status)
	}
	sent := fei.n.Load()
	flush := func(after time.Duration) {
		t.Helper()
		p.now = func() time.Time { return at.Add(after) }
		if err := p.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	flush(15 * time.Second)
	if fei.n.Load() != sent {
		t.Fatal("刚失败就补投会打满限流")
	}
	flush(31 * time.Second)
	if fei.n.Load() != sent+1 {
		t.Fatalf("应补投一次，实际 %d", fei.n.Load()-sent)
	}
	fei.err = nil
	flush(2 * time.Minute)
	if store.rows[0].Status != StatusSent || desk.n.Load() != 1 {
		t.Fatalf("补投后应全部送达且桌面只发一次：%s desk=%d", store.rows[0].Status, desk.n.Load())
	}
	n := fei.n.Load()
	flush(10 * time.Minute)
	if fei.n.Load() != n {
		t.Fatal("已送达的不应再发")
	}
}

func TestFeishuBodyDefusesAtTag(t *testing.T) {
	raw, err := FeishuBody(`标题 <at user_id="all">所有人</at>`, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `u003cat`) || strings.Contains(string(raw), "<at") {
		t.Fatalf("外部文本不应能 @所有人：%s", raw)
	}
}
