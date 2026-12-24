package data

import (
	"strings"
	"testing"

	"server/ent/eventdisposition"
	"server/ent/ordertrail"
	_ "server/ent/runtime"
	"server/ent/tradecash"
	"server/ent/tradeorder"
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

func TestLongChineseReasonsFitColumnValidators(t *testing.T) {
	long := "出口失败：" + strings.Repeat("失", 180)
	if err := tradeorder.ReasonValidator(long); err == nil {
		t.Fatal("setup: ent length validator is expected to count bytes")
	}
	for name, err := range map[string]error{
		"order reason": tradeorder.ReasonValidator(clipBytes(long, 200)),
		"trail note":   ordertrail.NoteValidator(clipBytes(long, 200)),
		"halt reason":  tradecash.HaltReasonValidator(clipBytes(long, 200)),
		"disposition":  eventdisposition.NoteValidator(clipBytes(long, 280)),
	} {
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if got := clipBytes("失败", 4); got != "失" {
		t.Fatalf("clip must keep whole runes: %q", got)
	}
}
