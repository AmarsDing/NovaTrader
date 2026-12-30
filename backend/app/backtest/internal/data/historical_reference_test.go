package data

import (
	"server/ent"
	"server/pkg/tradecal"
	"testing"
	"time"
)

func TestSecurityObservedAfterAuctionNeverBackdates(t *testing.T) {
	d := time.Date(2026, 12, 22, 0, 0, 0, 0, tradecal.Shanghai())
	r := &ent.DatasetRecord{BusinessKey: "600519.SH", EventTime: d, ObservedAt: d.Add(8 * time.Hour), Payload: []byte("{\"name\":\"ST示例\",\"symbol\":\"600519.SH\",\"st\":true}")}
	if sp, ok := observedSpan(r); !ok || !sp.Start.Equal(d) || !sp.Observed {
		t.Fatal(sp)
	}
	r.ObservedAt = d.Add(9*time.Hour + 15*time.Minute)
	if sp, ok := observedSpan(r); !ok || !sp.Start.Equal(d.AddDate(0, 0, 1)) {
		t.Fatal(sp)
	}
	r.BusinessKey = "000001.SZ"
	if _, ok := observedSpan(r); ok {
		t.Fatal("symbol mismatch")
	}
}
