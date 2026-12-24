package events

import (
	"testing"

	"github.com/nats-io/nats.go"
)

// 默认只重连 60 次（约两分钟）就永久关闭连接。
func TestReconnectIsUnlimited(t *testing.T) {
	o := nats.GetDefaultOptions()
	for _, f := range connectOptions() {
		if err := f(&o); err != nil {
			t.Fatal(err)
		}
	}
	if o.MaxReconnect >= 0 {
		t.Fatalf("MaxReconnect = %d, connection would close for good", o.MaxReconnect)
	}
}
