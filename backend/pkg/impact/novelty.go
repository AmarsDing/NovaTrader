package impact

import (
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Story 是一条待去重的情报。
type Story struct {
	ID        string
	Type      string // 事件类型
	Subject   string // 主体：股票代码、图谱节点等。不同主体互不影响新颖度
	Key       string // 公告编号、方案编号这类强标识；有就优先用
	Title     string
	At        time.Time
	Quality   float64 // 来源兑现概率 0..1
	Direction float64
}

// NoveltyConfig 是去重参数。
type NoveltyConfig struct {
	Window    time.Duration
	Duplicate float64 // 相似度达到即为同一件事的转载
}

func DefaultNoveltyConfig() NoveltyConfig {
	return NoveltyConfig{Window: 30 * 24 * time.Hour, Duplicate: 0.5}
}

// NoveltyResult 是一条情报的去重结论。
type NoveltyResult struct {
	ID        string  `json:"id"`
	Cluster   string  `json:"cluster"`    // 簇代表的 ID
	Canonical bool    `json:"canonical"`  // 是否簇内代表（来源最可信，其次最早）
	Novelty   float64 `json:"novelty"`    // 0..1
	NearestID string  `json:"nearest_id"` // 最像的旧消息
}

// Novelty 对一批情报去重并打新颖度。新颖度 = 1 − 与同一主体近 30 日旧消息的最大相似度；
// 同一件事从传闻变成官方公告时，来源可信度的提升也算新信息。
func Novelty(items []Story, cfg NoveltyConfig) []NoveltyResult {
	if cfg.Window <= 0 {
		cfg = DefaultNoveltyConfig()
	}
	order := make([]int, len(items))
	grams := make([]map[string]bool, len(items))
	for i, it := range items {
		order[i] = i
		grams[i] = titleGrams(it.Title)
	}
	sort.SliceStable(order, func(a, b int) bool { return items[order[a]].At.Before(items[order[b]].At) })
	out := make([]NoveltyResult, len(items))
	cluster := make([]int, len(items))
	members := map[int][]int{}
	for pos, i := range order {
		it := items[i]
		best, bestJ, known := 0.0, -1, 0.0
		for _, j := range order[:pos] {
			o := items[j]
			if o.Type != it.Type || o.Subject != it.Subject || it.At.Sub(o.At) > cfg.Window {
				continue
			}
			sim := similarity(grams[i], grams[j])
			if it.Key != "" && it.Key == o.Key {
				sim = 1
			}
			// 方向相反是另一件事：「终止减持」不是「拟减持」的转载。
			if it.Direction*o.Direction < 0 {
				sim = math.Min(sim, 0.3)
			}
			if sim > best {
				best, bestJ = sim, j
			}
			if sim >= cfg.Duplicate {
				known = math.Max(known, o.Quality)
			}
		}
		nov := 1 - best
		if known > 0 {
			nov = math.Max(nov, it.Quality-known)
		}
		out[i] = NoveltyResult{ID: it.ID, Novelty: clamp(nov, 0, 1)}
		cluster[i] = i
		if bestJ >= 0 {
			out[i].NearestID = items[bestJ].ID
			if best >= cfg.Duplicate && it.At.Sub(items[bestJ].At) <= cfg.Window {
				cluster[i] = cluster[bestJ]
			}
		}
		members[cluster[i]] = append(members[cluster[i]], i)
	}
	for _, ms := range members {
		rep := ms[0]
		for _, m := range ms[1:] {
			if items[m].Quality > items[rep].Quality {
				rep = m
			}
		}
		for _, m := range ms {
			out[m].Cluster, out[m].Canonical = items[rep].ID, m == rep
		}
	}
	return out
}

var unitWords = strings.NewReplacer("0.5个百分点", "50个基点", "0.25个百分点", "25个基点", "中国人民银行", "央行", "重磅", "", "突发", "", "快讯", "")

func titleGrams(s string) map[string]bool {
	var rs []rune
	for _, r := range strings.ToLower(unitWords.Replace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			rs = append(rs, r)
		}
	}
	g := make(map[string]bool, len(rs))
	for i := 0; i+1 < len(rs); i++ {
		g[string(rs[i:i+2])] = true
	}
	return g
}

// similarity 取 Jaccard 与包含度的平均：短快讯常是长公告标题的一段，只看 Jaccard 会漏。
func similarity(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if b[k] {
			inter++
		}
	}
	jac := float64(inter) / float64(len(a)+len(b)-inter)
	con := float64(inter) / float64(min(len(a), len(b)))
	return (jac + con) / 2
}
