package factor

import (
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"sort"
)

//go:embed weights/*.json
var weightFiles embed.FS

// WeightTable 是一张带证据的权重表。改权重 = 新增一个版本文件并改 Current，旧文件保留，历史结果才能复现。
type WeightTable struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Title   string `json:"title"`
	// Sample 说明证据来自哪段数据，没有证据时为空。
	Sample struct {
		From     string `json:"from"`
		To       string `json:"to"`
		Universe string `json:"universe"`
		Source   string `json:"source"`
	} `json:"sample"`
	Label string `json:"label"` // IC 对应的标签
	// Headline 是样本外结论的一句话，凡是展示这张表的分数都要带上。
	Headline string `json:"headline,omitempty"`
	// Verdict 是样本外结论的原话，界面要和权重一起显示。
	Verdict string        `json:"verdict"`
	Factors []WeightEntry `json:"factors"`
}

// WeightEntry 是一个因子的权重与证据。ICMean、NWT 为空表示没有证据，此时 Weight 必须为 0。
type WeightEntry struct {
	Key    string   `json:"key"`
	Weight float64  `json:"weight"`
	ICMean *float64 `json:"ic_mean"`
	NWT    *float64 `json:"nw_t"`
	Days   int      `json:"days"`
	// Prior 是没有证据时的人工先验权重，默认不启用。
	Prior float64 `json:"prior,omitempty"`
	Note  string  `json:"note,omitempty"`
}

// 当前生效的权重表文件名（不含扩展名）。
const (
	DailyComposite = "daily_composite_v1"
	Shortline      = "shortline_v1"
)

// LoadWeights 读取并校验一张内置权重表。
func LoadWeights(id string) (*WeightTable, error) {
	b, err := weightFiles.ReadFile(path.Join("weights", id+".json"))
	if err != nil {
		return nil, fmt.Errorf("factor: weight table %q: %w", id, err)
	}
	return ParseWeights(b)
}

// ListWeights 列出全部内置权重表。
func ListWeights() []string {
	es, _ := weightFiles.ReadDir("weights")
	var out []string
	for _, e := range es {
		out = append(out, e.Name()[:len(e.Name())-len(".json")])
	}
	sort.Strings(out)
	return out
}

// ParseWeights 解析权重表。没有 IC 证据却给了权重的表直接拒绝：这正是把拍脑袋的数写成“IC 权重”的口子。
func ParseWeights(b []byte) (*WeightTable, error) {
	var t WeightTable
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, fmt.Errorf("factor: weight table: %w", err)
	}
	if t.Name == "" || t.Version == "" || len(t.Factors) == 0 {
		return nil, fmt.Errorf("factor: weight table needs name, version and factors")
	}
	sum, seen := 0.0, map[string]bool{}
	for _, f := range t.Factors {
		if f.Key == "" || seen[f.Key] {
			return nil, fmt.Errorf("factor: weight table %s: empty or duplicate key %q", t.Name, f.Key)
		}
		seen[f.Key] = true
		if !ok(f.Weight) || f.Weight < 0 || !ok(f.Prior) || f.Prior < 0 {
			return nil, fmt.Errorf("factor: weight table %s: %s has a bad weight", t.Name, f.Key)
		}
		if f.Weight > 0 && (f.ICMean == nil || f.NWT == nil || f.Days < MinCross || t.Sample.From == "" || t.Sample.To == "") {
			return nil, fmt.Errorf("factor: weight table %s: %s has weight %v but no IC evidence", t.Name, f.Key, f.Weight)
		}
		sum += f.Weight
	}
	if sum != 0 && math.Abs(sum-1) > 1e-6 {
		return nil, fmt.Errorf("factor: weight table %s: weights add up to %v", t.Name, sum)
	}
	return &t, nil
}

// Map 返回 键 → 权重。
func (t *WeightTable) Map() map[string]float64 {
	out := make(map[string]float64, len(t.Factors))
	for _, f := range t.Factors {
		out[f.Key] = f.Weight
	}
	return out
}
