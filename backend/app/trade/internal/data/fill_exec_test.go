package data

import (
	"strings"
	"testing"
)

func TestFillExecKeyScopesToOrder(t *testing.T) {
	a, b := fillExecKey("order-a", "10000123"), fillExecKey("order-b", "10000123")
	if a == b {
		t.Fatal("same exec id on different orders must not collide")
	}
	if got := fillExecFrom("order-a", a); got != "10000123" {
		t.Fatalf("round trip = %q", got)
	}
	if got := fillExecFrom("order-a", "10000123"); got != "10000123" {
		t.Fatalf("legacy bare id = %q", got)
	}
	if long := fillExecKey(strings.Repeat("s", 64), strings.Repeat("9", 64)); len(long) > 96 {
		t.Fatalf("key exceeds column width: %d", len(long))
	}
}
