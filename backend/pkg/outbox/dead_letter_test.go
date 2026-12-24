package outbox

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"server/ent"
	"server/pkg/events"

	"github.com/nats-io/nats.go"
)

func TestTransportFailureIsNotDeadLettered(t *testing.T) {
	now := time.Now()
	down := fmt.Errorf("publish: %w", events.ErrDisconnected)
	for _, c := range []struct {
		name     string
		attempts int
		age      time.Duration
		decode   error
		pub      error
		want     bool
	}{
		{"nats 停机半小时", 30, 30 * time.Minute, nil, down, false},
		{"刚积压一天但次数不够", 3, 25 * time.Hour, nil, down, false},
		{"连续失败超过一天", 300, 25 * time.Hour, nil, down, true},
		{"外壳损坏", 0, 0, errors.New("bad metadata"), errors.New("bad metadata"), true},
		{"超过最大报文", 0, 0, nil, fmt.Errorf("publish: %w", nats.ErrMaxPayload), true},
	} {
		row := &ent.Outbox{Attempts: c.attempts, CreatedAt: now.Add(-c.age)}
		if got := deadAfter(row, c.decode, c.pub, now); got != c.want {
			t.Errorf("%s: dead=%v want %v", c.name, got, c.want)
		}
	}
}
