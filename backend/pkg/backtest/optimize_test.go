package backtest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"server/pkg/rules"
)

// 设计文档 §8 参数搜索/样本外/前推口径的包级钉死。engine_test.go 的
// TestOptimizeAndWalkForward 已钉 Optimize 点数/并发一致/样本内外不重叠、前推窗数与拼接长度、
// 网格超 max_runs 报错；本文件补：默认参数与目标映射、空间边界、网格边界与枚举序、
// 随机去重与种子确定、best 的有效性门槛、稳健性邻域中位数、三种 flag 的触发边界、
// min_trades 无效点的端到端语义、前推无有效点回退与拼接衰减、样本外衰减「不足一半」支
// （准入下游逐字消费）、前推拼接跨窗缩放与基准清零。

func flagSet(flags []string, want string) bool {
	for _, f := range flags {
		if f == want {
			return true
		}
	}
	return false
}

func TestSearchConfigNormalizeDefaults(t *testing.T) {
	// 设计 :208-211 的默认口径：max_runs 200（:208）、目标 sharpe 与 min_trades 20（:209）、
	// 样本内 70%（:210）、训练 120 / 测试 40（:211）——网格枚举/有效性/切分全部吃这一组默认值。
	sc := SearchConfig{}
	if err := sc.normalize(); err != nil {
		t.Fatal(err)
	}
	if sc.Method != "grid" || sc.Objective != "sharpe" || sc.MaxRuns != 200 || sc.MinTrades != 20 {
		t.Fatalf("defaults: %+v", sc)
	}
	if sc.ISRatio != 0.7 || sc.TrainDays != 120 || sc.TestDays != 40 || sc.Workers != 1 {
		t.Fatalf("defaults2: %+v", sc)
	}
	// 非正值一律回退默认，不是报错。
	sc2 := SearchConfig{MaxRuns: -3, MinTrades: -1}
	if err := sc2.normalize(); err != nil || sc2.MaxRuns != 200 || sc2.MinTrades != 20 {
		t.Fatalf("negative falls back to defaults: %+v %v", sc2, err)
	}
	// 显式值原样保留。
	sc3 := SearchConfig{Method: "random", Objective: "annual", MaxRuns: 5, MinTrades: 7, ISRatio: 0.5, TrainDays: 10, TestDays: 5, Workers: 4}
	if err := sc3.normalize(); err != nil {
		t.Fatal(err)
	}
	if sc3.Method != "random" || sc3.Objective != "annual" || sc3.MaxRuns != 5 || sc3.MinTrades != 7 {
		t.Fatalf("explicit values must survive: %+v", sc3)
	}
	for _, bad := range []SearchConfig{{Method: "anneal"}, {Objective: "sharpe2"}} {
		if err := bad.normalize(); err == nil || !strings.Contains(err.Error(), "backtest:") {
			t.Fatalf("bad config must error: %+v", bad)
		}
	}
}

func TestObjectiveMapping(t *testing.T) {
	m := Metrics{Sharpe: 1, AnnualReturn: 2, Calmar: 3}
	if objective("sharpe", m) != 1 || objective("annual", m) != 2 || objective("calmar", m) != 3 {
		t.Fatal("three named objectives")
	}
	// 未知目标落到 sharpe 分支（normalize 已拒掉非法值，这里是双保险）。
	if objective("", m) != 1 || objective("weird", m) != 1 {
		t.Fatal("unknown objective falls back to sharpe")
	}
}

func TestSpaceRangeValidation(t *testing.T) {
	spec, ok := rules.Find("breakout_ref")
	if !ok {
		t.Fatal("breakout_ref must be registered (refstrat)")
	}
	// 子范围按步长取格点，含两端（设计 :168 范围 5–60 / 5 内取 10–20 / 5）。
	dims, err := space(spec, map[string]Range{"lookback": {Min: 10, Max: 20, Step: 5}})
	if err != nil || len(dims) != 1 {
		t.Fatalf("subrange: %v %+v", err, dims)
	}
	if !reflect.DeepEqual(dims[0].values, []float64{10, 15, 20}) {
		t.Fatalf("grid values: %v", dims[0].values)
	}
	// Step 缺省回退策略注册的步长。
	dims2, err := space(spec, map[string]Range{"lookback": {Min: 10, Max: 20}})
	if err != nil || !reflect.DeepEqual(dims2[0].values, []float64{10, 15, 20}) {
		t.Fatalf("zero step falls back to spec step: %v %+v", err, dims2)
	}
	// 不存在的参数、越界、反向范围都报错。
	if _, err := space(spec, map[string]Range{"nope": {Min: 1, Max: 2, Step: 1}}); err == nil || !strings.Contains(err.Error(), "no parameter") {
		t.Fatalf("unknown param: %v", err)
	}
	if _, err := space(spec, map[string]Range{"lookback": {Min: 1, Max: 20, Step: 5}}); err == nil || !strings.Contains(err.Error(), "must be within") {
		t.Fatalf("out of spec bounds: %v", err)
	}
	if _, err := space(spec, map[string]Range{"lookback": {Min: 30, Max: 20, Step: 5}}); err == nil {
		t.Fatal("reversed range must error")
	}
	// 不给 Ranges：用策略注册的全部参数范围。
	dims3, err := space(spec, nil)
	if err != nil || len(dims3) != 5 {
		t.Fatalf("full space: %v %d", err, len(dims3))
	}
}

func TestPointsGridBoundaryOrderAndMessage(t *testing.T) {
	dims := []dim{{name: "a", values: []float64{1, 2}}, {name: "b", values: []float64{10, 20}}}
	// 边界：total == MaxRuns 放行（设计 :208 是「超过」才拒绝）。
	pts, err := points(dims, map[string]float64{"keep": 7}, SearchConfig{Method: "grid", MaxRuns: 4}, 0)
	if err != nil || len(pts) != 4 {
		t.Fatalf("total == max_runs must pass: %v %d", err, len(pts))
	}
	// 网格枚举序：最后一维走得最快；base 参数并进每个点。
	wantIdx := [][]int{{0, 0}, {0, 1}, {1, 0}, {1, 1}}
	for i, w := range wantIdx {
		if !reflect.DeepEqual(pts[i].index, w) {
			t.Fatalf("grid order %d: %v", i, pts[i].index)
		}
		if pts[i].Params["keep"] != 7 {
			t.Fatalf("base params must merge: %+v", pts[i].Params)
		}
	}
	// 超限报错的口径：给出总点数和上限，引导收窄范围或换随机。
	_, err = points(dims, nil, SearchConfig{Method: "grid", MaxRuns: 3}, 0)
	if err == nil || !strings.Contains(err.Error(), "grid has 4 points") || !strings.Contains(err.Error(), "max_runs 3") {
		t.Fatalf("overflow message: %v", err)
	}
}

func TestPointsRandomDedupAndDeterminism(t *testing.T) {
	tiny := []dim{{name: "a", values: []float64{1, 2}}, {name: "b", values: []float64{10, 20}}}
	// 设计 :208 随机去重：空间只有 4 点时要 10 个也只能给 4 个，且互不重复。
	pts, err := points(tiny, nil, SearchConfig{Method: "random", MaxRuns: 10}, 42)
	if err != nil || len(pts) != 4 {
		t.Fatalf("random floors to total space: %v %d", err, len(pts))
	}
	seen := map[string]bool{}
	for _, p := range pts {
		key := fmt.Sprintf("%v/%v", p.Params["a"], p.Params["b"])
		if seen[key] {
			t.Fatalf("duplicate draw: %v", key)
		}
		seen[key] = true
	}
	// 大空间按种子抽满 max_runs，去重后恰好 max_runs 个。
	var a, b []float64
	for i := 0; i < 10; i++ {
		a = append(a, float64(i))
		b = append(b, float64(i))
	}
	big := []dim{{name: "a", values: a}, {name: "b", values: b}}
	pts2, err := points(big, nil, SearchConfig{Method: "random", MaxRuns: 25}, 42)
	if err != nil || len(pts2) != 25 {
		t.Fatalf("random draws max_runs: %v %d", err, len(pts2))
	}
	seen2 := map[string]bool{}
	for _, p := range pts2 {
		key := fmt.Sprintf("%v/%v", p.Params["a"], p.Params["b"])
		if seen2[key] {
			t.Fatalf("duplicate in big space: %v", key)
		}
		seen2[key] = true
	}
	// 同一种子两次抽取序列完全一致（种子随任务固定，复现靠它）。
	again, _ := points(big, nil, SearchConfig{Method: "random", MaxRuns: 25}, 42)
	for i := range pts2 {
		if !reflect.DeepEqual(pts2[i].index, again[i].index) {
			t.Fatalf("seed must reproduce the draw sequence at %d", i)
		}
	}
	// 不同种子 42/7 实测序列不同：math/rand 种子源对编译期常量种子的输出是冻结事实
	// （非 §8 承诺的规格），钉它防种子混线重构。
	other, _ := points(big, nil, SearchConfig{Method: "random", MaxRuns: 25}, 7)
	same := true
	for i := range pts2 {
		if !reflect.DeepEqual(pts2[i].index, other[i].index) {
			same = false
			break
		}
	}
	if same {
		t.Fatal("seeds 42/7 must differ in practice on this frozen fixture")
	}
}

func TestBestValidOnly(t *testing.T) {
	// 设计 :209 回合数少于 min_trades 的点记为无效：best 只在 Valid 里挑最大目标值。
	pts := []Point{
		{Objective: 100, Valid: false}, // 无效点目标值再高也不算
		{Objective: 2, Valid: true},
		{Objective: 3, Valid: true},
		{Objective: 3, Valid: true}, // 同值取靠前的
	}
	if b := best(pts); b != 2 {
		t.Fatalf("best = %d", b)
	}
	for i := range pts {
		pts[i].Valid = false
	}
	if best(pts) != -1 {
		t.Fatal("no valid point -> -1")
	}
}

// gridDims3x3 / gridPtsCenter 构造 3×3 网格的纯层夹具。
func gridDims3x3() []dim {
	return []dim{{name: "a", values: []float64{0, 1, 2}}, {name: "b", values: []float64{0, 1, 2}}}
}

// centerGrid 九个点的 index 全给，中心 (1,1) 在切片位置 4。
func centerGrid() []Point {
	pts := make([]Point, 0, 9)
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			pts = append(pts, Point{Valid: true, index: []int{i, j}})
		}
	}
	return pts
}

func TestRobustnessGridMedianAndExclusions(t *testing.T) {
	dims := gridDims3x3()
	pts := centerGrid()
	// 设计 :212 过尖的中位数口径：相邻点（恰好一维差一格）目标值中位数 / 最优值。
	// 四个相邻点 {8,6,4,2}，中位数 (4+6)/2=5，rob = 5/10 = 0.5 —— 恰好在边界上。
	// 四个对角点给 100 做诱饵：若误算进邻域，中位数立即变样——同时钉住对角排除。
	pts[0].Objective = 100 // (0,0) 对角
	pts[1].Objective = 8   // (0,1) 相邻
	pts[2].Objective = 100 // (0,2) 对角
	pts[3].Objective = 4   // (1,0) 相邻
	pts[4].Objective = 10  // (1,1) 最优
	pts[5].Objective = 6   // (1,2) 相邻
	pts[6].Objective = 100 // (2,0) 对角
	pts[7].Objective = 2   // (2,1) 相邻
	pts[8].Objective = 100 // (2,2) 对角
	if r := robustness(pts, 4, dims, true); !near(r, 0.5) {
		t.Fatalf("rob = %v, want 0.5（对角不得计入）", r)
	}
	// 无效相邻点按 0 计入（validObj）：{8,6,4,0} 的中位数仍是 (4+6)/2=5。
	pts[7].Valid = false
	if r := robustness(pts, 4, dims, true); !near(r, 0.5) {
		t.Fatalf("invalid neighbor counts as 0: rob = %v", r)
	}

	// 角落最优只有两个相邻点，偶数个取中间两值的均值：(6+2)/2 / 10 = 0.4。
	corner := centerGrid()
	corner[0].Objective = 10 // (0,0) 最优
	corner[1].Objective = 6  // (0,1) 相邻
	corner[3].Objective = 2  // (1,0) 相邻
	corner[2].Objective, corner[4].Objective = 100, 100
	corner[5].Objective, corner[6].Objective = 100, 100
	corner[7].Objective, corner[8].Objective = 100, 100
	if r := robustness(corner, 0, dims, true); !near(r, 0.4) {
		t.Fatalf("corner rob = %v, want 0.4", r)
	}
	// 最优点目标值不为正：稳健性直接是 0，不拿负数中位数凑数。
	corner[0].Objective = -3
	if r := robustness(corner, 0, dims, true); r != 0 {
		t.Fatalf("non-positive best rob = %v", r)
	}
	// 独点空间没有邻域：稳健性按 1 算（无邻域证据不退化为 0）。
	one := []Point{{Valid: true, Objective: 5, index: []int{0}}}
	if r := robustness(one, 0, []dim{{name: "a", values: []float64{0}}}, true); r != 1 {
		t.Fatalf("singleton rob = %v", r)
	}
}

func TestRobustnessRandomNearestByDistance(t *testing.T) {
	// 随机搜索的邻域：归一化距离最近的 2×维数个点（设计 :212）。
	dims := []dim{{name: "a", values: []float64{0, 1, 2, 3, 4}}}
	pts := []Point{
		{Valid: true, Objective: 100, index: []int{0}}, // 距离 2 格 → 不得入选
		{Valid: true, Objective: 6, index: []int{1}},   // 距离 1 格 → 入选
		{Valid: true, Objective: 10, index: []int{2}},  // 最优
		{Valid: true, Objective: 4, index: []int{3}},   // 距离 1 格 → 入选
		{Valid: true, Objective: 100, index: []int{4}}, // 距离 2 格 → 不得入选
	}
	// 最近的 2 个 {6,4}，中位数 5 → rob 0.5；两端 100 是诱饵。
	if r := robustness(pts, 2, dims, false); !near(r, 0.5) {
		t.Fatalf("random rob = %v, want 0.5（远端不得计入）", r)
	}
}

func TestSpreadFlagsBoundaries(t *testing.T) {
	const (
		fNoValid = "没有回合数达标的参数点"
		fNotPos  = "最优点目标值不为正"
		fSpiky   = "过尖：相邻参数表现明显变差"
		fFlat    = "不敏感：参数基本不影响结果"
	)
	positive := []Point{{Objective: 1.0, Valid: true}, {Objective: 0.4, Valid: true}, {Objective: 0.2, Valid: true}}
	// 无有效点：只带这一个 flag（提前返回，不再看不敏感/过尖）。
	if fs := spreadFlags(positive, -1, 0.1); len(fs) != 1 || fs[0] != fNoValid {
		t.Fatalf("b<0 flags: %v", fs)
	}
	// 过尖边界：rob 0.49 标，0.5 恰好不标，0.51 不标。
	if fs := spreadFlags(positive, 0, 0.49); !flagSet(fs, fSpiky) {
		t.Fatalf("rob 0.49 must flag spiky: %v", fs)
	}
	if fs := spreadFlags(positive, 0, 0.5); flagSet(fs, fSpiky) {
		t.Fatalf("rob 0.5 boundary must not flag: %v", fs)
	}
	// 最优点目标值不为正：取代过尖判断（else-if，rob 再低也不标过尖）。
	neg := []Point{{Objective: 0, Valid: true}, {Objective: -2, Valid: true}, {Objective: -1, Valid: true}}
	fs := spreadFlags(neg, 0, 0.1)
	if !flagSet(fs, fNotPos) || flagSet(fs, fSpiky) {
		t.Fatalf("non-positive best: %v", fs)
	}
	// 不敏感：有效点目标值极差 < 最大绝对值的 5%。{1.0, 0.99, 1.0} 极差 0.01 → 标。
	flat := []Point{{Objective: 1.0, Valid: true}, {Objective: 0.99, Valid: true}, {Objective: 1.0, Valid: true}}
	if fs := spreadFlags(flat, 0, 1); !flagSet(fs, fFlat) {
		t.Fatalf("flat objectives must flag: %v", fs)
	}
	// 无效点的极端目标值不可左右极差（再加一个无效 100 仍是扁平）。
	flatDecoy := append(append([]Point{}, flat...), Point{Objective: 100, Valid: false})
	if fs := spreadFlags(flatDecoy, 0, 1); !flagSet(fs, fFlat) {
		t.Fatalf("invalid points must not widen the range: %v", fs)
	}
	// 边界：极差恰等于 5% 不标（严格小于）；有效点不足 3 个也不标。
	edge := []Point{{Objective: 1.0, Valid: true}, {Objective: 0.95, Valid: true}, {Objective: 1.0, Valid: true}}
	if fs := spreadFlags(edge, 0, 1); flagSet(fs, fFlat) {
		t.Fatalf("<5%% strict boundary: %v", fs)
	}
	two := []Point{{Objective: 1.0, Valid: true}, {Objective: 0.99, Valid: true}}
	if fs := spreadFlags(two, 0, 1); flagSet(fs, fFlat) {
		t.Fatalf("insensitive needs >= 3 valid points: %v", fs)
	}
}

// scriptOptimizeCfg 让 t_script 在 market(…, false) 上跑 Optimize/WalkForward。
func scriptOptimizeCfg(m *Memory) Config {
	c := DefaultConfig()
	c.Strategy, c.Freq, c.Start, c.End = "t_script", Freq1d, dayKey(m.Days[0]), dayKey(m.Days[len(m.Days)-1])
	return c
}

func TestOptimizeMinTradesAndDecayFlag(t *testing.T) {
	m := market(5, 140, 5, false)

	// A. 边界：回合数恰等于 min_trades 记为有效（>=）；样本外零成交零收益也标「样本外衰减」。
	// buys 预算是全局的：样本内评估消耗唯一 1 笔后，样本外颗粒无收——t_script 是单例策略，
	// 这个「耗尽在样本内、样本外零回合」恰是衰减的确定见证。
	cur = &script{buy: map[string]bool{"600000.SH": true}, shares: 1000, buys: 1}
	cfg := scriptOptimizeCfg(m)
	got, oos, err := Optimize(context.Background(), cfg, SearchConfig{Method: "grid", MinTrades: 1, Workers: 2}, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Best == nil || oos == nil {
		t.Fatalf("valid boundary must pick a best and run OOS: %+v", got)
	}
	if len(got.Points) != 1 || !got.Points[0].Valid || got.Points[0].Rounds != 1 {
		t.Fatalf("rounds == min_trades must be valid: %+v", got.Points[0])
	}
	if got.OOS.Rounds != 0 || got.OOS.TotalReturn != 0 {
		t.Fatalf("budget exhausted before OOS: %+v", got.OOS)
	}
	// 设计 :210 样本外收益 ≤ 0 → 样本外衰减（零收益同样标，不只是亏损）。
	if !flagSet(got.Flags, "样本外衰减") {
		t.Fatalf("decay flag: %v", got.Flags)
	}

	// B. 回合数 < min_trades：点记为无效（Valid=false 但 Rounds 如实保留 1），
	// 没有任何有效点 → 无 Best、不跑样本外（返回的 *Result 为 nil）、唯一 flag。
	cur = &script{buy: map[string]bool{"600000.SH": true}, shares: 1000, buys: 1}
	got2, oos2, err := Optimize(context.Background(), cfg, SearchConfig{Method: "grid", MinTrades: 2}, m, nil)
	if !errors.Is(err, ErrNoValidPoint) {
		t.Fatalf("没有达标点必须报错，否则报告以零值冒充结果: %v", err)
	}
	if got2.Best != nil || oos2 != nil {
		t.Fatalf("all-invalid must skip OOS: %+v", got2)
	}
	if got2.Points[0].Valid || got2.Points[0].Rounds != 1 {
		t.Fatalf("invalid must not erase the round count: %+v", got2.Points[0])
	}
	if len(got2.Flags) != 1 || got2.Flags[0] != "没有回合数达标的参数点" || got2.Robustness != 0 {
		t.Fatalf("no-valid flags: %v rob %v", got2.Flags, got2.Robustness)
	}
}

// 「样本外衰减」是双条件判定（设计 :210：OOS 收益 ≤ 0 ‖ OOS 目标值 < 样本内一半），
// 决策本体 decayedByOOS 在此钉死；下游 app/backtest task.go :394 逐字消费该 flag
// 出具准入 Pass/Fail，0.5 阈值与 isObj 守卫漂移必须红灯（端到端的收益≤0 支由
// TestOptimizeMinTradesAndDecayFlag 的 A 例覆盖）。
func TestDecayByOOSBothBranches(t *testing.T) {
	// 收益支：OOS 累计 ≤ 0 直接标，不看目标值——盈利目标放在一边。
	if !decayedByOOS("sharpe", Metrics{Sharpe: 100}, Metrics{TotalReturn: -0.01, Sharpe: 100}) {
		t.Fatal("negative OOS return must decay regardless of objectives")
	}
	// 零收益同样标（≤ 的边界），与 case A 的端到端钉互证。
	if !decayedByOOS("sharpe", Metrics{Sharpe: 100}, Metrics{}) {
		t.Fatal("zero OOS return must decay (boundary of <=)")
	}
	// 一半支：OOS 收益 > 0 才看它；恰好一半不标（严格小于）。
	if !decayedByOOS("sharpe", Metrics{Sharpe: 2}, Metrics{TotalReturn: 0.01, Sharpe: 0.9}) {
		t.Fatal("oos below half of IS must decay")
	}
	if decayedByOOS("sharpe", Metrics{Sharpe: 2}, Metrics{TotalReturn: 0.01, Sharpe: 1}) {
		t.Fatal("oos at exactly half must not decay (strict <)")
	}
	if decayedByOOS("sharpe", Metrics{Sharpe: 2}, Metrics{TotalReturn: 0.01, Sharpe: 1.1}) {
		t.Fatal("oos above half must not decay")
	}
	// 守卫：样本内目标值不为正时一半支不成立（与 0/负基数比一半没有意义）。
	if decayedByOOS("sharpe", Metrics{}, Metrics{TotalReturn: 0.01}) {
		t.Fatal("zero IS objective must not trigger the half branch")
	}
	if decayedByOOS("sharpe", Metrics{Sharpe: -1}, Metrics{TotalReturn: 0.01, Sharpe: -2}) {
		t.Fatal("negative IS objective must not trigger the half branch")
	}
	// 目标值随 objective 切换：annual 口径看 AnnualReturn，不看 Sharpe。
	if !decayedByOOS("annual", Metrics{AnnualReturn: 2}, Metrics{TotalReturn: 0.01, AnnualReturn: 0.9}) {
		t.Fatal("annual objective must read AnnualReturn")
	}
}

// 设计 :211「拼接测试窗权益得到前推指标」的承重语义，S7 新口径（optimize.go :542-547）：
// 各窗引擎先把基准按窗首日前收归一到初始资金（fillBenchmark，engine.go :790-814），拼接时
// 与净值同链按 scale 续乘——不再清零。本钉注入确定性基准线（收 +2/日），并用三窗布局钉死
// 「累计 scale 接力」：窗 0 的 scale 恒为 1（恒等盲区），「接力链读拼接累计而非未缩放窗末」
// 只在第三窗可被钉死——raw-relay 突变（relay 取 res.Equity 原值）在 w2 断言必红。
// 断言与实现同表达式序（round2 后再乘 scale；scale 直读实现落盘的 combined.Equity 槽位），
// 浮点等式合法而非运气；r0≠0 ⟺ scale1≠1（metrics.go TotalReturn 与 scale 同一次 IEEE 除法），
// 故三窗接力见证真正有牙齿。
func TestWalkForwardStitchScalesWindowsAndBenchmarkRelay(t *testing.T) {
	m := market(5, 150, 5, false)
	// 确定性基准线：000300.SH 每交易日收 +2，锚点（窗首日前收）与比值可精确手算。
	bench := make([]DayBar, len(m.Days))
	for i, dd := range m.Days {
		c := 4000 + float64(i+1)*2
		bench[i] = DayBar{Day: dd, Adj: 1, PreClose: 4000 + float64(i)*2, Open: c, High: c, Low: c, Close: c, Volume: 1, Amount: c}
	}
	m.Daily["000300.SH"] = bench
	cur = &script{buy: map[string]bool{sym: true}, shares: 1000, buys: 100000}
	cfg := scriptOptimizeCfg(m)
	sc := SearchConfig{MinTrades: 1, TrainDays: 60, TestDays: 30}
	wf, combined, err := WalkForward(context.Background(), cfg, sc, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(wf.Windows) != 3 {
		t.Fatalf("windows = %d, want 3（三窗布局是累计接力的必需见证）", len(wf.Windows))
	}
	for w, win := range wf.Windows {
		if win.Test.Rounds == 0 {
			t.Fatalf("window %d must trade: %+v", w, win.Test)
		}
	}
	if wf.Windows[0].Test.TotalReturn == 0 {
		t.Fatalf("window0 return must be non-zero for the scale witness to bite: %+v", wf.Windows[0].Test)
	}
	comp := 1.0
	for _, win := range wf.Windows {
		comp *= 1 + win.Test.TotalReturn
	}
	if want := comp - 1; !near(wf.Combined.TotalReturn, want) {
		t.Fatalf("stitched total return = %v, want compounded %v", wf.Combined.TotalReturn, want)
	}
	if len(combined.Equity) != 3*sc.TestDays {
		t.Fatalf("combined equity len = %d, want %d", len(combined.Equity), 3*sc.TestDays)
	}
	cash := cfg.InitialCash
	// 窗 0（scale=1）：基准逐点跟基准序列，锚 = 窗首日前收（days[59]）。
	tr0, base0 := sc.TrainDays, bench[sc.TrainDays-1].Close
	for i := 0; i < sc.TestDays; i++ {
		if want := round2(cash * bench[tr0+i].Close / base0); combined.Equity[i].Benchmark != want {
			t.Fatalf("w0 equity[%d].Benchmark = %v, want %v（基准未逐点跟序列）", i, combined.Equity[i].Benchmark, want)
		}
	}
	// 窗 1：局部基准（锚 days[89]）× bench1；bench1 = 窗 0 拼接末基准 / 初始资金。
	// 基准只能接自己的累计净值，接策略的净值会把策略盈亏算进基准。
	tr1, base1 := sc.TrainDays+sc.TestDays, bench[sc.TrainDays+sc.TestDays-1].Close
	scale1 := combined.Equity[sc.TestDays-1].Benchmark / cash
	if scale1 == 1.0 {
		t.Fatal("scale1 exact 1：窗 0 基准收益为零导致接力见证失明")
	}
	for i := 0; i < sc.TestDays; i++ {
		p := combined.Equity[sc.TestDays+i]
		if want := round2(cash*bench[tr1+i].Close/base1) * scale1; p.Benchmark != want {
			t.Fatalf("w1 equity[%d].Benchmark = %v, want %v（接力续乘断链）", i, p.Benchmark, want)
		}
	}
	// 窗 2：累计接力的真见证——scale2 必须含 scale1 折叠（读拼接累计净值）；
	// 若实现接力链读未缩放窗末（raw-relay 突变），因 scale1≠1 此处必红。
	tr2, base2 := sc.TrainDays+2*sc.TestDays, bench[sc.TrainDays+2*sc.TestDays-1].Close
	scale2 := combined.Equity[2*sc.TestDays-1].Benchmark / cash
	for i := 0; i < sc.TestDays; i++ {
		p := combined.Equity[2*sc.TestDays+i]
		if want := round2(cash*bench[tr2+i].Close/base2) * scale2; p.Benchmark != want {
			t.Fatalf("w2 equity[%d].Benchmark = %v, want %v（累计接力断链）", i, p.Benchmark, want)
		}
	}
}

// 缺基准 = 显式缺失（没取到≠0）：夹具没有该代码时，各窗局部基准与拼接结果全程保持 0，
// 不得凭空续乘出读数、不得拿别的序列顶上（metrics 消费端同款口径见 metrics_test.go）。
func TestWalkForwardStitchBenchmarkMissingStaysZero(t *testing.T) {
	m := market(5, 140, 5, false)
	cur = &script{buy: map[string]bool{sym: true}, shares: 1000, buys: 100000}
	cfg := scriptOptimizeCfg(m)
	cfg.Benchmark = "399006.SZ" // 夹具未注入该代码
	_, combined, err := WalkForward(context.Background(), cfg, SearchConfig{MinTrades: 1, TrainDays: 60, TestDays: 30}, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(combined.Equity) == 0 {
		t.Fatal("combined equity empty")
	}
	for i, p := range combined.Equity {
		if p.Benchmark != 0 {
			t.Fatalf("combined equity[%d].Benchmark = %v, 缺基准必须保持 0（显式缺失）", i, p.Benchmark)
		}
	}
}

func TestWalkForwardFallbackAndDecayFlag(t *testing.T) {
	m := market(5, 140, 5, false)
	// t_script 全程不买：每个训练窗的唯一点无效。b < 0 时前推窗回退到任务参数
	// （optimize.go :516-518 的承载分支，设计文档未单列，属代码口径）。
	// t_script 零注册参数 ⇒ Normalize→Resolve 产出空但非 nil 的新 map；回退赋值
	// win.Best = cfg.Params 拿到的必非 nil——断言 w.Best != nil 且 len==0 才能区分
	// 「回退分支执行」与「把输入原样透传」。
	cur = &script{}
	cfg := scriptOptimizeCfg(m)
	cfg.Params = map[string]float64{}
	wf, combined, err := WalkForward(context.Background(), cfg, SearchConfig{MinTrades: 1, TrainDays: 60, TestDays: 30}, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(wf.Windows) != 2 {
		t.Fatalf("windows = %d", len(wf.Windows))
	}
	for i, w := range wf.Windows {
		if w.Best == nil || len(w.Best) != 0 || w.Robustness != 0 || w.Train != (Metrics{}) {
			t.Fatalf("window %d must fall back to task params with zero train metrics: %+v", i, w)
		}
	}
	// 拼接区间零成交，拼接指标的累计收益为 0 → 样本外衰减（optimize.go :557-559
	// 与单次 Optimize 同口径）。
	if combined == nil || len(combined.Trades) != 0 || wf.Combined.TotalReturn != 0 {
		t.Fatalf("combined must be flat: %+v", wf.Combined)
	}
	if !flagSet(wf.Flags, "样本外衰减") || !flagSet(wf.Flags, "没有回合数达标的参数点") || len(wf.Flags) != 4 {
		t.Fatalf("walkforward flags（两窗回退各一条 + 全程无达标点 + 衰减）: %v", wf.Flags)
	}
}

func TestWalkForwardPurgeAndEmbargoEliminatesLeakage(t *testing.T) {
	m := market(5, 160, 7, false)
	cur = &script{buy: map[string]bool{sym: true}, shares: 1000, buys: 100000}
	cfg := scriptOptimizeCfg(m)
	sc := SearchConfig{
		MinTrades:   1,
		TrainDays:   60,
		TestDays:    25,
		PurgeDays:   5,
		EmbargoDays: 3,
	}
	wf, comb, err := WalkForward(context.Background(), cfg, sc, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	gap := sc.PurgeDays + sc.EmbargoDays // 8 trading days
	wantWindows := (len(m.Days) - sc.TrainDays - gap) / sc.TestDays
	if len(wf.Windows) != wantWindows || wantWindows < 2 {
		t.Fatalf("windows = %d, want %d", len(wf.Windows), wantWindows)
	}
	if wf.PurgeDays != 5 || wf.EmbargoDays != 3 {
		t.Fatalf("purge/embargo metadata mismatch: %+v", wf)
	}
	dayIdx := make(map[string]int, len(m.Days))
	for i, d := range m.Days {
		dayIdx[dayKey(d)] = i
	}
	for i, w := range wf.Windows {
		trEndIdx := dayIdx[w.TrainEnd]
		teStartIdx := dayIdx[w.TestStart]
		if gotGap := teStartIdx - trEndIdx - 1; gotGap != gap {
			t.Fatalf("window %d: gap between TrainEnd(%s) and TestStart(%s) = %d, want %d", i, w.TrainEnd, w.TestStart, gotGap, gap)
		}
		if i > 0 && w.TestStart <= wf.Windows[i-1].TestEnd {
			t.Fatalf("window %d test window overlaps previous window", i)
		}
	}
	if len(comb.Equity) != wantWindows*sc.TestDays {
		t.Fatalf("combined equity len = %d, want %d", len(comb.Equity), wantWindows*sc.TestDays)
	}
	if wf.MeanISSharpe == nil {
		t.Fatal("expected MeanISSharpe populated when training windows have valid candidates")
	}
}

func TestWalkForwardSharpeDecayFlag(t *testing.T) {
	isPos := 2.0
	isZero := 0.0
	isNeg := -1.5

	// Positive OOS return, but OOS Sharpe / IS Sharpe = 0.8 / 2.0 = 0.4 < 0.5 -> MUST flag decay!
	if !walkForwardDecayed(Metrics{TotalReturn: 0.05, Sharpe: 0.8}, &isPos) {
		t.Fatal("OOS/IS Sharpe < 0.5 must flag OOSDecay even with positive TotalReturn")
	}
	// Exact boundary 0.5 -> strict < 0.5, does NOT flag
	if walkForwardDecayed(Metrics{TotalReturn: 0.05, Sharpe: 1.0}, &isPos) {
		t.Fatal("OOS/IS Sharpe == 0.5 must not flag OOSDecay (strict <)")
	}
	// Healthy OOS Sharpe ratio > 0.5 -> does NOT flag
	if walkForwardDecayed(Metrics{TotalReturn: 0.05, Sharpe: 1.4}, &isPos) {
		t.Fatal("OOS/IS Sharpe > 0.5 with positive return must not flag OOSDecay")
	}
	// Non-positive TotalReturn -> ALWAYS flags regardless of Sharpe
	if !walkForwardDecayed(Metrics{TotalReturn: 0, Sharpe: 3.0}, &isPos) {
		t.Fatal("zero TotalReturn must flag OOSDecay")
	}
	if !walkForwardDecayed(Metrics{TotalReturn: -0.02, Sharpe: 3.0}, &isPos) {
		t.Fatal("negative TotalReturn must flag OOSDecay")
	}
	// Zero or negative IS Sharpe guard: ratio branch does not fire when return is positive
	if walkForwardDecayed(Metrics{TotalReturn: 0.05, Sharpe: 0.1}, &isZero) {
		t.Fatal("zero IS Sharpe must not trigger ratio branch")
	}
	if walkForwardDecayed(Metrics{TotalReturn: 0.05, Sharpe: -0.2}, &isNeg) {
		t.Fatal("negative IS Sharpe must not trigger ratio branch")
	}
}

// 基准走平时，无论策略盈亏，拼接后的基准收益必须是 0；回合号跨窗不重复，成交能对回自己的回合。
func TestWalkForwardFlatBenchmarkAndUniqueRounds(t *testing.T) {
	m := market(5, 150, 5, false)
	bench := make([]DayBar, len(m.Days))
	for i, d := range m.Days {
		bench[i] = DayBar{Day: d, Adj: 1, PreClose: 4000, Open: 4000, High: 4000, Low: 4000, Close: 4000, Volume: 1, Amount: 1}
	}
	m.Daily["000300.SH"] = bench
	cur = &script{buy: map[string]bool{sym: true}, shares: 20000, buys: 100000}
	wf, comb, err := WalkForward(context.Background(), scriptOptimizeCfg(m), SearchConfig{MinTrades: 1, TrainDays: 60, TestDays: 30}, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if wf.Combined.TotalReturn == 0 || wf.Combined.BenchmarkReturn != 0 || !near(wf.Combined.Excess, wf.Combined.TotalReturn) {
		t.Fatalf("combined = %+v", wf.Combined)
	}
	byID := map[int]Round{}
	for _, r := range comb.Rounds {
		if _, dup := byID[r.ID]; dup {
			t.Fatalf("回合号 %d 重复", r.ID)
		}
		byID[r.ID] = r
	}
	for _, tr := range comb.Trades {
		if r, ok := byID[tr.RoundID]; tr.Side == "sell" && (!ok || !r.CloseTime.Equal(tr.Time)) {
			t.Fatalf("成交 %d 对不上回合 %d", tr.Seq, tr.RoundID)
		}
	}
}
