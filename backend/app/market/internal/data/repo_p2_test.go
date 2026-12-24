package data

import "testing"

// 负溢价必须落库，只有价格缺失才是 NULL。
func TestPremiumPtrKeepsLosses(t *testing.T) {
	if p := premiumPtr(9.5, 10, -0.05); p == nil || *p != -0.05 {
		t.Fatalf("%v", p)
	}
	if p := premiumPtr(10, 10, 0); p == nil || *p != 0 {
		t.Fatal("平开是真实的 0")
	}
	if premiumPtr(0, 10, 0) != nil || premiumPtr(9, 0, 0) != nil {
		t.Fatal("没有价格时应为 NULL")
	}
}
