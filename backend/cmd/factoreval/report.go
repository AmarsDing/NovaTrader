package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func pct(v num) string {
	if math.IsNaN(float64(v)) {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", 100*float64(v))
}

func f2(v num) string {
	if math.IsNaN(float64(v)) {
		return "—"
	}
	return fmt.Sprintf("%.2f", float64(v))
}

func statHead(b *strings.Builder, first string) {
	fmt.Fprintf(b, "| %s | 成本 | 年化 | 波动 | Sharpe | 最大回撤 | 年化超额 | 超额95%%区间 | IR | 年换手(单边) | DSR |\n|---|---|---|---|---|---|---|---|---|---|---|\n", first)
}

func statRow(b *strings.Builder, name string, cost float64, s stat) {
	to := "—"
	if !math.IsNaN(float64(s.AnnTurnover)) {
		to = fmt.Sprintf("%.1f 倍", float64(s.AnnTurnover))
	}
	fmt.Fprintf(b, "| %s | %.0fbp | %s | %s | %s | %s | %s | %s ~ %s | %s | %s | %s |\n", name, cost*1e4, pct(s.Annual), pct(s.Vol), f2(s.Sharpe), pct(s.MaxDD), pct(s.Excess), pct(s.ExcessLo), pct(s.ExcessHi), f2(s.IR), to, f2(s.DSR))
}

// writeReport 从 JSON 结果生成数字表。解读写在 REPORT.md，不由程序生成，避免覆盖。
func writeReport(out string, sel selection, r testResult) error {
	b := &strings.Builder{}
	fmt.Fprintf(b, "# 评测数字表（程序生成，勿手改）\n\n测试段打开时间：%s；样本 %d 只 × %d 日（%s ~ %s）；登记试验 %d 组。\n\n**判定：%s**\n\n", r.OpenedAt, r.Data.Symbols, r.Data.Days, r.Data.From, r.Data.To, r.Trials, r.Verdict)
	for _, seg := range []string{"测试段", "验证段", "选择段", "全程"} {
		fmt.Fprintf(b, "## %s\n", seg)
		statHead(b, "方案")
		for _, x := range append(append([]segStats{}, r.Portfolio...), r.Rules...) {
			statRow(b, x.Name, x.Cost, x.Segments[seg])
		}
		b.WriteString("\n")
	}
	b.WriteString("## 测试段：新算法 − 规则基线（40bp，日收益差年化）\n| 对比 | 年化差 | 95% 区间 |\n|---|---|---|\n")
	for _, k := range keysOf(r.VsRules) {
		s := r.VsRules[k]
		fmt.Fprintf(b, "| 新算法 − %s | %s | %s ~ %s |\n", k, pct(s.Excess), pct(s.ExcessLo), pct(s.ExcessHi))
	}
	b.WriteString("\n## 测试段：不同调仓相位（40bp）\n| 相位 | 年化 | Sharpe | 最大回撤 | 年化超额 |\n|---|---|---|---|---|\n")
	for i, s := range r.Offsets {
		fmt.Fprintf(b, "| %d | %s | %s | %s | %s |\n", i, pct(s.Annual), f2(s.Sharpe), pct(s.MaxDD), pct(s.Excess))
	}
	b.WriteString("\n## 专项区间累计收益\n| 方案 | 成本 |")
	for _, s := range special {
		fmt.Fprintf(b, " %s |", s[0])
	}
	b.WriteString("\n|---|---|" + strings.Repeat("---|", len(special)) + "\n")
	for _, x := range append(append([]segStats{}, r.Portfolio...), r.Rules...) {
		if x.Cost != mainCost && x.Cost != 0 {
			continue
		}
		fmt.Fprintf(b, "| %s | %.0fbp |", x.Name, x.Cost*1e4)
		for _, s := range special {
			fmt.Fprintf(b, " %s |", pct(x.Special[s[0]]))
		}
		b.WriteString("\n")
	}
	years := keysOf(r.Portfolio[0].Segments["全程"].Yearly)
	b.WriteString("\n## 逐年收益\n| 方案 | 成本 | " + strings.Join(years, " | ") + " |\n|---|---|" + strings.Repeat("---|", len(years)) + "\n")
	for _, x := range append(append([]segStats{}, r.Portfolio...), r.Rules...) {
		if x.Cost != mainCost && x.Cost != 0 {
			continue
		}
		fmt.Fprintf(b, "| %s | %.0fbp |", x.Name, x.Cost*1e4)
		for _, y := range years {
			fmt.Fprintf(b, " %s |", pct(x.Segments["全程"].Yearly[y]))
		}
		b.WriteString("\n")
	}
	b.WriteString("\n## 可成交性（新算法 40bp）\n")
	for _, x := range r.Portfolio {
		if x.Cost == mainCost && x.Name == "新算法 "+r.Picked.Name {
			for _, k := range keysOf(x.Fill) {
				v := x.Fill[k]
				if strings.Contains(k, "不") {
					fmt.Fprintf(b, "- %s：%s\n", k, pct(v))
				} else {
					fmt.Fprintf(b, "- %s：%.0f\n", k, float64(v))
				}
			}
		}
	}
	b.WriteString("\n## 稳健性（40bp，测试段 / 全程）\n")
	statHead(b, "口径")
	for _, k := range keysOf(r.Robust) {
		statRow(b, k+"（测试段）", r.Robust[k].Cost, r.Robust[k].Segments["测试段"])
		statRow(b, k+"（全程）", r.Robust[k].Cost, r.Robust[k].Segments["全程"])
	}
	for _, lb := range []string{"5日开到开", "1日开到开", "次日日内", "次夜隔夜"} {
		fmt.Fprintf(b, "\n## RankIC：%s（均值 / Newey-West t）\n| 因子 | 选择段 | 验证段 | 测试段 | 全程 | 备注 |\n|---|---|---|---|---|---|\n", lb)
		for _, row := range r.IC {
			fmt.Fprintf(b, "| %s %s |", row.Factor, row.Label)
			for _, s := range segNames {
				x := row.ByLabel[lb][s]
				fmt.Fprintf(b, " %+.3f / %+.1f |", x.Mean, x.T)
			}
			fmt.Fprintf(b, " %s |\n", row.Proxy)
		}
	}
	b.WriteString("\n## 配置选择过程（选择段 40bp，按 IR 排序；验证段只看前 4）\n| 配置 | 选择段超额 | 选择段 IR | 选择段 Sharpe | 选择段回撤 | 年换手 | 验证段超额 | 验证段 IR |\n|---|---|---|---|---|---|---|---|\n")
	for _, g := range sel.Grid {
		v1, v2 := "", ""
		if g.Valid != nil {
			v1, v2 = pct(g.Valid.Excess), f2(g.Valid.IR)
		}
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %s | %s | %s |\n", g.Config.Name, pct(g.Select.Excess), f2(g.Select.IR), f2(g.Select.Sharpe), pct(g.Select.MaxDD), f2(g.Select.AnnTurnover), v1, v2)
	}
	b.WriteString("\n### 仓位闸门（选择段 + 验证段）\n| 闸门 | 年化 | 最大回撤 | 平均仓位 | 得分 |\n|---|---|---|---|---|\n")
	for _, g := range sel.Gates {
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s |\n", g.Name, pct(g.Stat.Annual), pct(g.Stat.MaxDD), pct(g.Stat.Exposure), f2(g.Score))
	}
	return os.WriteFile(filepath.Join(out, "TABLES.md"), []byte(b.String()), 0o644)
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
