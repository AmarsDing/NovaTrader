package biz

import "strings"

// 情报来源等级（业务深度方案 E-07）。只看条目类型和来源，不看内容：
//   - A 法定披露：公告（不论从哪个渠道转来），以及交易所、巨潮、证监会这类一手披露源；
//   - B 媒体与研报：新闻、研报；
//   - C 快讯与社交：7×24 快讯、社交平台，以及认不出的来源。
const (
	TierOfficial = "A"
	TierMedia    = "B"
	TierFlash    = "C"
)

var officialSources = map[string]bool{"cninfo": true, "sse": true, "szse": true, "bse": true, "csrc": true}

// SourceTier 返回条目的来源等级。
func SourceTier(kind, source string) string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	source = strings.ToLower(strings.TrimSpace(source))
	switch {
	case kind == "announcement" || officialSources[source]:
		return TierOfficial
	case kind == "news" || kind == "report":
		return TierMedia
	default:
		return TierFlash
	}
}
