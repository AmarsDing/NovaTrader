package params

import (
	"testing"

	"server/pkg/rules"
)

// 规则包读取的每个 m06 键都必须登记，否则界面改不了、直接改库会让整组参数失效。
func TestEveryRuleKeyIsRegistered(t *testing.T) {
	keys := map[string]bool{}
	get := func(k string) (float64, bool) { keys[k] = true; return 0, false }
	rules.AllTemplates(get)
	rules.LoadFuse(get)
	rules.LoadPrice(get)
	rules.LoadFunnel(get)
	rules.LoadShape(get)
	if len(keys) < 40 {
		t.Fatalf("只收集到 %d 个键", len(keys))
	}
	for k := range keys {
		if _, ok := numericRules[k]; !ok {
			t.Errorf("%s 未登记", k)
		}
	}
}
