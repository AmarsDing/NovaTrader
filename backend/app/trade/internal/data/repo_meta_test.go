package data

import (
	"strings"
	"testing"
	"time"

	"server/app/trade/internal/biz"
)

func TestOrderAndPositionMetaRoundTrip(t *testing.T) {
	decAt := time.Date(2026, 12, 24, 1, 30, 15, 0, time.UTC)
	orig := biz.Order{
		ClientOrderID:     "ord-meta-1",
		IntentID:          "intent-xyz-99",
		ReferencePrice:    100.25,
		PriceType:         "best5_cancel",
		Algo:              "LIMIT_SWEEP",
		ParentOrderID:     "algo-sweep-1",
		DecisionPrice:     100.20,
		DecisionTime:      decAt,
		ArrivalPrice:      100.25,
		ArrivalBid1:       100.24,
		ArrivalAsk1:       100.26,
		IntervalVWAP:      100.30,
		MarketIntervalVol: 120_000,
		ClosePrice:        100.80,
	}
	if !hasOrderMeta(orig) {
		t.Fatal("hasOrderMeta must be true")
	}
	raw, err := encodeOrderMeta(orig)
	if err != nil {
		t.Fatalf("encodeOrderMeta: %v", err)
	}
	if len(raw) > 512 {
		t.Fatalf("encoded meta len %d exceeds trade_tag.note 512 cap: %s", len(raw), raw)
	}
	var restored biz.Order
	applyOrderMeta(&restored, raw)
	if restored.IntentID != orig.IntentID || restored.ReferencePrice != orig.ReferencePrice ||
		restored.PriceType != orig.PriceType || restored.Algo != orig.Algo ||
		restored.ParentOrderID != orig.ParentOrderID || restored.DecisionPrice != orig.DecisionPrice ||
		!restored.DecisionTime.Equal(orig.DecisionTime) || restored.ArrivalPrice != orig.ArrivalPrice ||
		restored.ArrivalBid1 != orig.ArrivalBid1 || restored.ArrivalAsk1 != orig.ArrivalAsk1 ||
		restored.IntervalVWAP != orig.IntervalVWAP || restored.MarketIntervalVol != orig.MarketIntervalVol ||
		restored.ClosePrice != orig.ClosePrice {
		t.Fatalf("order meta mismatch:\n got: %+v\nwant: %+v", restored, orig)
	}

	posOrig := biz.Position{Book: biz.BookPaper, Symbol: "600519.SH", BaseLockedQty: 1200, T0ReservedQty: 400}
	posRaw, err := encodePosMeta(posOrig)
	if err != nil {
		t.Fatalf("encodePosMeta: %v", err)
	}
	var posRestored biz.Position
	applyPosMeta(&posRestored, posRaw)
	if posRestored.BaseLockedQty != 1200 || posRestored.T0ReservedQty != 400 {
		t.Fatalf("position meta mismatch: %+v", posRestored)
	}
}

// 附加信息超过旧上限 512 字节时曾被截成坏 JSON，读回来算法母子关系与 TCA 基准全部丢失。
func TestLongOrderMetaIsNeverTruncated(t *testing.T) {
	orig := biz.Order{ClientOrderID: "c1", IntentID: strings.Repeat("意图", 80), PriceType: "best5_cancel", Algo: "UVWAP",
		ParentOrderID: strings.Repeat("p", 64), DecisionPrice: 10.123456789012345, ArrivalPrice: 10.123456789012345, IntervalVWAP: 10.123456789012345}
	raw, err := encodeOrderMeta(orig)
	if err != nil || len(raw) <= 512 {
		t.Fatalf("%d %v", len(raw), err)
	}
	var got biz.Order
	applyOrderMeta(&got, raw)
	if got.ParentOrderID != orig.ParentOrderID || got.IntentID != orig.IntentID || got.IntervalVWAP != orig.IntervalVWAP {
		t.Fatalf("%+v", got)
	}
	orig.IntentID = strings.Repeat("意图", 2000)
	if _, err := encodeOrderMeta(orig); err == nil {
		t.Fatal("装不下时必须报错，不能写半截 JSON")
	}
}
