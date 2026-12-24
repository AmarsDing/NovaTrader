package biz

import (
	"context"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
)

type scriptedIntel struct {
	items []Intel
	since time.Time
}

func (s *scriptedIntel) Name() string { return "scripted" }
func (s *scriptedIntel) Intel(_ context.Context, _ string, q IntelQuery) ([]Intel, error) {
	s.since = q.Since
	return s.items, nil
}

// 傍晚披露的公告常标成次日零点。水位不能跟着跳到未来，否则当晚后续公告全部被丢。
func TestAnnouncementCursorDoesNotJumpToFuture(t *testing.T) {
	now := time.Date(2026, 12, 23, 19, 0, 0, 0, shanghai())
	src := &scriptedIntel{items: []Intel{
		{Source: "scripted", SourceID: "cur-1", Title: "次日公告", PublishTime: "2026-12-24T00:00:00+08:00"},
		{Source: "scripted", SourceID: "cur-2", Title: "今日公告", PublishTime: "2026-12-23T18:50:00+08:00"},
	}}
	p, warn := NewPipeline(Config{Sources: map[string]SourceConfig{"scripted": {Enabled: true, Official: true, Timeout: time.Second}},
		Domains: map[string]DomainConfig{DomainAnnouncement: {Enabled: true, Sources: []string{"scripted"}}}}, []Source{src}, nil)
	if len(warn) > 0 {
		t.Fatal(warn)
	}
	repo, bus := &intelCursorRepo{cursors: map[string]string{}}, &captureBus{}
	c := NewCollector(p, repo, nil, bus, nil, nil, Options{}, log.DefaultLogger)
	c.now = func() time.Time { return now }
	if r, err := c.CollectIntel(context.Background(), DomainAnnouncement); err != nil || r.Rows != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	at, err := time.Parse(time.RFC3339, repo.cursors["intel:"+DomainAnnouncement])
	if err != nil || !at.Equal(time.Date(2026, 12, 23, 18, 50, 0, 0, shanghai())) {
		t.Fatalf("cursor %v %v", at, err)
	}
	// 只有日期的公告标当天零点，二十分钟后才出现也要收到。
	now = now.Add(20 * time.Minute)
	src.items = []Intel{{Source: "scripted", SourceID: "cur-3", Title: "晚到的今日公告", PublishTime: "2026-12-23T00:00:00+08:00"}}
	if r, err := c.CollectIntel(context.Background(), DomainAnnouncement); err != nil || r.Rows != 1 {
		t.Fatalf("late date-only announcement lost: %+v %v", r, err)
	}
	if src.since.After(dateOf(now)) {
		t.Fatalf("query since %v", src.since)
	}
}
