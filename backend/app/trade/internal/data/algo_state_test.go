package data

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSplitAlgoStateRoundTrip(t *testing.T) {
	raw := strings.Repeat("a", 499) + strings.Repeat("母单状态", 200)
	parts := splitAlgoState(raw)
	if strings.Join(parts, "") != raw {
		t.Fatal("chunks do not reassemble")
	}
	for _, p := range parts {
		if len(p) > 512 || !utf8.ValidString(p) {
			t.Fatalf("bad chunk: len=%d", len(p))
		}
	}
}
