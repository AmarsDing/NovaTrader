package biz

import (
	"server/ent/dailyreview"
	"strings"
	"testing"
)

func TestReviewModelStorage(t *testing.T) {
	id := strings.Repeat("m", 26)
	for _, v := range [][]string{{id, id, id, id, id, id}, {id, id + "-b", id + "-c"}, {strings.Repeat("模", 50)}} {
		label := reviewModelID(v)
		if err := dailyreview.ModelValidator(label); err != nil || len(label) > 64 {
			t.Fatalf("bad model id %q: %v", label, err)
		}
	}
	if reviewModelID([]string{id, id, id}) != id || reviewQuality(6, 6, 0) != "degraded" || reviewQuality(6, 1, 0) != "partial" {
		t.Fatal("review evidence semantics")
	}
}
