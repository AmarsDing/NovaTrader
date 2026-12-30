package core

import (
	"testing"
	"time"

	"server/pkg/tradecal"
)

func TestClosingSnapshotWindow(t *testing.T) {
	closeAt := time.Date(2026, 12, 29, 15, 0, 0, 0, tradecal.Shanghai()).UTC()
	for _, tc := range []struct {
		offset time.Duration
		want   bool
	}{
		{-3 * time.Hour, false}, {-time.Second, true}, {0, true},
		{179 * time.Second, true}, {3 * time.Minute, false}, {4 * 24 * time.Hour, false},
	} {
		now := closeAt.Add(tc.offset)
		sess, err := tradecal.Default.SessionAt(now)
		if err != nil || snapshotDue(sess, now, time.Time{}) != tc.want {
			t.Fatalf("now=%v sess=%v err=%v", now, sess, err)
		}
	}
	sess, _ := tradecal.Default.SessionAt(closeAt)
	if sess.Trading || snapshotDue(sess, closeAt.Add(14*time.Second), closeAt) || !snapshotDue(sess, closeAt.Add(15*time.Second), closeAt) {
		t.Fatal("收盘补采应单独限频，不能延长交易时段")
	}
}
