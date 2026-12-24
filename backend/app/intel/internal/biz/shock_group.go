package biz

import (
	"math"
	"sort"
	"strings"
)

// 相关事件的合并规则。同一件事被 20 家媒体转载、或同一公司连发 5 条同类公告，都不是 20 倍、5 倍的冲击。
const (
	sameStoryJaccard = 0.30 // 标题二元组相似度，达到即视为同一件事的转载
	relatedDamping   = 0.30 // 同类但不是转载：第 k 条只计 0.3^(k-1)
)

// normalizeStory 统一「降准 0.5 个百分点」与「降准 50 个基点」这类写法，便于比标题。
func normalizeStory(title string) string {
	r := strings.NewReplacer("0.5个百分点", "50个基点", "0.25个百分点", "25个基点", "1个百分点", "100个基点", "中国人民银行", "央行", "重磅", "", "突发", "", "快讯", "")
	return r.Replace(title)
}

func sameStory(a, b string) bool {
	return bigramJaccard(normalizeStory(a), normalizeStory(b)) >= sameStoryJaccard
}

// combineDrivers 把一只持仓的多条冲击合成净冲击，并给每条驱动写上计入比例。
// 同类别、同目标、同方向为一组：组内最强的全额计入，转载记 0，相关的按 0.3 的幂递减；
// 组间相加后用 100·tanh(x/100) 饱和，净分不会超过 ±100。
func combineDrivers(drivers []HoldingShockDriver) float64 {
	order := make([]int, len(drivers))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return math.Abs(drivers[order[a]].DecayedShock) > math.Abs(drivers[order[b]].DecayedShock)
	})
	type member struct{ idx int }
	groups := map[string][]member{}
	sum := 0.0
	for _, i := range order {
		d := &drivers[i]
		key := d.TaxonomyCode + "|" + d.TargetNodeName + "|" + string(rune('1'+d.Direction))
		weight, counted := 1.0, 0
		for _, m := range groups[key] {
			if drivers[m.idx].CountedWeight == 0 {
				continue
			}
			counted++
			if sameStory(drivers[m.idx].EventTitle, d.EventTitle) {
				weight = 0
				dup := drivers[m.idx].ProfileID
				d.DuplicateOf = &dup
				break
			}
		}
		if weight > 0 {
			weight = math.Pow(relatedDamping, float64(counted))
		}
		d.CountedWeight = round4(weight)
		groups[key] = append(groups[key], member{i})
		sum += d.DecayedShock * weight
	}
	return round4(100 * math.Tanh(sum/100))
}
