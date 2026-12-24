package impact

import (
	"math"
	"sort"
	"strings"
)

// Obs 是一条用于估计系数的历史样本。
type Obs struct {
	EventID string
	Date    string // 事件日（YYYY-MM-DD）。同一天的事件彼此相关，按日期聚合
	// Path 从粗到细，如 {"CORP", "CORP_CAPITAL_ACTION", "buyback", "small_cap"}。
	Path []string
	// Surprise 是带方向的强度：只知道方向时取 ±1；有标准化意外度时用它。系数的含义是「每 1 单位强度的超额收益」。
	Surprise float64
	Return   float64 // 某一窗口的超额收益，小数
	Sigma    float64 // 该窗口的特质波动（日波动 × √天数）；0 表示不知道
	AgeYears float64 // 距今几年，旧样本降权
}

// Prior 是最顶层的先验。没有可靠文献时 Mean 必须为 0，只放宽 SD；不许把「我觉得利好」写成正均值。
type Prior struct {
	Mean   float64
	SD     float64 // 大类真实影响的离散程度
	Source string
}

// TreeConfig 是分层估计的参数。
type TreeConfig struct {
	Prior Prior
	// ChildSD 是下级围绕上级波动的默认标准差；兄弟节点不足 3 个、估不出 τ 时使用。
	ChildSD     float64
	SameDayCorr float64 // 同日事件相关系数的默认值
	AgeHalfLife float64 // 年；0 表示不降权
	FDR         float64 // Benjamini–Hochberg 控制的假发现率
}

// DefaultTreeConfig 给某个窗口长度的默认参数：20 日影响的合理范围比 1 日大，按 √天数放大。
func DefaultTreeConfig(horizon int) TreeConfig {
	k := math.Sqrt(math.Max(1, float64(horizon)))
	return TreeConfig{
		Prior:   Prior{Mean: 0, SD: 0.01 * k, Source: "无文献数值，均值取 0"},
		ChildSD: 0.006 * k, SameDayCorr: 0.1, AgeHalfLife: 2.5, FDR: 0.10,
	}
}

// Grade 是证据等级。
type Grade string

const (
	GradeA Grade = "A" // 本地独立日期 ≥ 60，通过多重检验
	GradeB Grade = "B" // 本地独立日期 ≥ 30
	GradeC Grade = "C" // 有样本但不够，或借用了上级的系数
	GradeD Grade = "D" // 先验、无幅度
)

func (g Grade) Label() string {
	switch g {
	case GradeA:
		return "样本充足"
	case GradeB:
		return "样本尚可"
	case GradeC:
		return "样本偏少"
	}
	return "先验、无幅度"
}

const (
	minDatesA = 60
	minDatesB = 30
	minDatesC = 10
)

// Coef 是一个节点的估计结果，单位与 Obs.Return 相同（小数）。
type Coef struct {
	Key        string   `json:"key"`
	Path       []string `json:"path"`
	N          int      `json:"n_events"`
	Dates      int      `json:"n_dates"`
	NEff       float64  `json:"n_eff"`
	Raw        float64  `json:"theta_raw"` // 本组自己的估计
	RawSE      float64  `json:"raw_se"`
	Post       float64  `json:"theta_post"` // 收缩后
	PostSE     float64  `json:"se_post"`
	Weight     float64  `json:"shrink_w"` // 本组数据占的权重，其余来自上级
	EventSD    float64  `json:"event_sd"` // 单个事件围绕平均影响的离散度，用来给单次预测的区间
	UpRatio    float64  `json:"up_ratio"` // 与事件方向一致的占比
	Median     float64  `json:"median"`
	PValue     float64  `json:"p_value"`
	Discovered bool     `json:"discovered"` // 通过 BH 多重检验
	Grade      Grade    `json:"grade"`
}

// Interval 返回平均影响的可信区间。
func (c Coef) Interval(level float64) (lo, hi float64) {
	q := tQuantile(0.5+level/2, c.df())
	return c.Post - q*c.PostSE, c.Post + q*c.PostSE
}

func (c Coef) df() float64 { return math.Max(3, c.NEff-1) }

// Tree 是一个窗口上全部节点的系数。
type Tree struct {
	Config TreeConfig
	nodes  map[string]*node
	root   *node
}

type node struct {
	coef     Coef
	obs      []int
	children []*node
	parent   *node
	estMean  float64 // 汇总子节点后的本级估计
	estVar   float64
	tau2     float64 // 子节点围绕本级的方差
}

func pathKey(path []string) string { return strings.Join(path, "|") }

// EstimateTree 估计每个节点的影响系数。
//
//  1. 每个节点用自己的样本做过原点的加权回归，标准误按事件日期聚合；
//  2. 自下而上合并兄弟节点，用 DerSimonian–Laird 矩估计得到组间方差 τ²；
//  3. 自上而下收缩：θ_post = w·θ_本组 + (1−w)·θ_上级，w = τ²/(τ²+SE²)。
//
// 单独看，多数「事件类型 × 行业」格子只有几个样本，原始均值的方向错误率可达四成，必须收缩。
func EstimateTree(obs []Obs, cfg TreeConfig) *Tree {
	if cfg.Prior.SD <= 0 || cfg.ChildSD <= 0 {
		d := DefaultTreeConfig(5)
		if cfg.Prior.SD <= 0 {
			cfg.Prior.SD = d.Prior.SD
		}
		if cfg.ChildSD <= 0 {
			cfg.ChildSD = d.ChildSD
		}
	}
	t := &Tree{Config: cfg, nodes: map[string]*node{}}
	t.root = &node{}
	t.nodes[""] = t.root
	clean := make([]Obs, 0, len(obs))
	for _, o := range obs {
		if !finite(o.Return) || !finite(o.Surprise) || o.Surprise == 0 || o.Date == "" || len(o.Path) == 0 {
			continue
		}
		clean = append(clean, o)
	}
	winsorize(clean)
	for i, o := range clean {
		t.root.obs = append(t.root.obs, i)
		for l := 1; l <= len(o.Path); l++ {
			k := pathKey(o.Path[:l])
			n, ok := t.nodes[k]
			if !ok {
				p := t.nodes[pathKey(o.Path[:l-1])]
				n = &node{parent: p, coef: Coef{Key: k, Path: append([]string(nil), o.Path[:l]...)}}
				t.nodes[k] = n
				p.children = append(p.children, n)
			}
			n.obs = append(n.obs, i)
		}
	}
	for _, n := range t.nodes {
		n.fit(clean, cfg)
	}
	t.pool(t.root)
	// 顶层向先验收缩。
	pv := cfg.Prior.SD * cfg.Prior.SD
	t.root.coef.shrink(cfg.Prior.Mean, 0, pv, t.root.estMean, t.root.estVar)
	t.descend(t.root)
	t.test()
	return t
}

// winsorize 把超过 5 倍预期波动的极端收益截断，防止一只妖股决定整类系数。
func winsorize(obs []Obs) {
	abs := make([]float64, 0, len(obs))
	for _, o := range obs {
		abs = append(abs, math.Abs(o.Return))
	}
	typical := Median(abs) / 0.6745
	for i := range obs {
		s := obs[i].Sigma
		if s <= 0 {
			s = typical
		}
		if s > 0 {
			obs[i].Return = clamp(obs[i].Return, -5*s, 5*s)
		}
	}
}

func (n *node) fit(obs []Obs, cfg TreeConfig) {
	c := &n.coef
	c.N = len(n.obs)
	if c.N == 0 {
		return
	}
	var sxx, sxy, sw, sw2 float64
	byDate := map[string][]int{}
	aligned := make([]float64, 0, c.N)
	up := 0
	w := make([]float64, len(n.obs))
	for k, i := range n.obs {
		o := obs[i]
		w[k] = 1
		if o.Sigma > 0 {
			w[k] /= o.Sigma * o.Sigma
		}
		if cfg.AgeHalfLife > 0 && o.AgeYears > 0 {
			w[k] *= math.Exp2(-o.AgeYears / cfg.AgeHalfLife)
		}
	}
	for k, i := range n.obs {
		o := obs[i]
		sxx += w[k] * o.Surprise * o.Surprise
		sxy += w[k] * o.Surprise * o.Return
		sw += w[k]
		sw2 += w[k] * w[k]
		byDate[o.Date] = append(byDate[o.Date], k)
		a := o.Return * sign(o.Surprise)
		aligned = append(aligned, a)
		if a > 0 {
			up++
		}
	}
	c.Dates = len(byDate)
	c.UpRatio = float64(up) / float64(c.N)
	c.Median = Median(aligned)
	c.Raw = sxy / sxx

	// 残差：单个事件围绕平均影响的离散度。
	sse, cluster := 0.0, 0.0
	for _, ks := range byDate {
		s := 0.0
		for _, k := range ks {
			o := obs[n.obs[k]]
			e := o.Return - c.Raw*o.Surprise
			sse += w[k] * e * e
			s += w[k] * o.Surprise * e
		}
		cluster += s * s
	}
	// 两三个样本碰巧挨得近，算出来的离散度会接近 0，权重就虚高。和个股自身的波动按自由度合并。
	expect, nSigma := 0.0, 0
	for _, i := range n.obs {
		if s := obs[i].Sigma; s > 0 {
			expect += s * s
			nSigma++
		}
	}
	if nSigma > 0 {
		expect /= float64(nSigma)
	} else {
		expect = math.Pow(math.Abs(c.Raw)+cfg.Prior.SD, 2)
	}
	const sigmaDF = 5
	df := float64(c.N - 1)
	seen := 0.0
	if c.N > 1 {
		seen = sse / sw * float64(c.N) / df
	}
	c.EventSD = math.Sqrt((df*seen + sigmaDF*expect) / (df + sigmaDF))
	kish := sw * sw / sw2 // 降权之后还剩多少条
	m := float64(c.N) / float64(c.Dates)
	deff := 1 + (m-1)*clamp(cfg.SameDayCorr, 0, 1)
	c.NEff = math.Min(kish/deff, float64(c.Dates))
	// 两种标准误取大：按日期聚合的稳健误差在日期少时偏小，按设计效应折算的在相关性高时偏小。
	model := c.EventSD * math.Sqrt(sw/sxx) / math.Sqrt(math.Max(1, c.NEff))
	c.RawSE = model
	if g := float64(c.Dates); g >= 2 {
		c.RawSE = math.Max(model, math.Sqrt(cluster*g/(g-1))/sxx)
	}
}

// pool 自下而上：由子节点得到本级均值与 τ²。样本停在本级、没有更细分类的，当作一个虚拟子节点。
func (t *Tree) pool(n *node) {
	for _, c := range n.children {
		t.pool(c)
	}
	own := n.coef.RawSE * n.coef.RawSE
	n.estMean, n.estVar = n.coef.Raw, own
	if n.coef.N == 0 {
		n.estVar = math.Inf(1)
	}
	def := t.Config.ChildSD * t.Config.ChildSD
	n.tau2 = def
	if len(n.children) < 3 {
		// 兄弟太少，估不出组间方差；本级均值就用合并样本，但承认组间差异带来的不确定。
		if len(n.children) > 0 && n.coef.N > 0 {
			n.estVar += def / float64(len(n.children))
		}
		return
	}
	var sw, sw2, swy float64
	for _, c := range n.children {
		w := 1 / c.estVar
		sw += w
		sw2 += w * w
		swy += w * c.estMean
	}
	mu := swy / sw
	q := 0.0
	for _, c := range n.children {
		d := c.estMean - mu
		q += d * d / c.estVar
	}
	k := float64(len(n.children) - 1)
	tau2 := math.Max(0, (q-k)/(sw-sw2/sw))
	// 兄弟节点不多时 DL 估计很抖，和默认值按自由度加权。
	const priorDF = 4
	n.tau2 = (k*tau2 + priorDF*def) / (k + priorDF)
	sw, swy = 0, 0
	for _, c := range n.children {
		w := 1 / (c.estVar + n.tau2)
		sw += w
		swy += w * c.estMean
	}
	n.estMean, n.estVar = swy/sw, 1/sw
}

func (c *Coef) shrink(parent, parentVar, tau2, est, estVar float64) {
	if math.IsInf(estVar, 1) {
		c.Post, c.PostSE, c.Weight = parent, math.Sqrt(tau2+parentVar), 0
		return
	}
	w := tau2 / (tau2 + estVar)
	c.Weight = w
	c.Post = w*est + (1-w)*parent
	c.PostSE = math.Sqrt(w*estVar + (1-w)*(1-w)*parentVar)
}

func (t *Tree) descend(n *node) {
	for _, c := range n.children {
		c.coef.shrink(n.coef.Post, n.coef.PostSE*n.coef.PostSE, n.tau2, c.estMean, c.estVar)
		t.descend(c)
	}
}

// test 给每个节点算 p 值并做 BH 校正，再定证据等级。
func (t *Tree) test() {
	var all []*node
	for k, n := range t.nodes {
		if k == "" {
			continue
		}
		c := &n.coef
		c.PValue = 1
		if c.Dates >= minDatesC && c.RawSE > 0 {
			c.PValue = 2 * tCDF(-math.Abs(c.Raw/c.RawSE), float64(c.Dates-1))
			all = append(all, n)
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].coef.PValue != all[j].coef.PValue {
			return all[i].coef.PValue < all[j].coef.PValue
		}
		return all[i].coef.Key < all[j].coef.Key
	})
	fdr := t.Config.FDR
	if fdr <= 0 {
		fdr = 0.10
	}
	cut := -1
	for i, n := range all {
		if n.coef.PValue <= fdr*float64(i+1)/float64(len(all)) {
			cut = i
		}
	}
	for i := 0; i <= cut; i++ {
		// 收缩后方向反了，说明本组信号主要来自噪声，不算发现。
		c := &all[i].coef
		c.Discovered = c.Raw*c.Post > 0
	}
	for _, n := range t.nodes {
		c := &n.coef
		switch {
		case c.Dates >= minDatesA && c.Discovered:
			c.Grade = GradeA
		case c.Dates >= minDatesB:
			c.Grade = GradeB
		case c.Dates >= minDatesC:
			c.Grade = GradeC
		default:
			c.Grade = GradeD
		}
	}
}

// Lookup 取最细的可用节点。本级独立日期不足 10 天时退到上级，Borrowed 为真，等级最高为 C。
// 一路退到顶都不够时返回 ok=false：只能说「先验、无幅度」。
func (t *Tree) Lookup(path []string) (c Coef, borrowed, ok bool) {
	if t == nil {
		return Coef{Grade: GradeD}, false, false
	}
	for l := len(path); l >= 1; l-- {
		n := t.nodes[pathKey(path[:l])]
		if n == nil || n.coef.Dates < minDatesC {
			continue
		}
		c = n.coef
		if l < len(path) {
			borrowed = true
			// 上级代表的是「这类事件平均如何」，用到更细的一类上要加上组间差异。
			c.PostSE = math.Sqrt(c.PostSE*c.PostSE + float64(len(path)-l)*t.Config.ChildSD*t.Config.ChildSD)
			c.Grade = GradeC
		}
		return c, borrowed, true
	}
	return Coef{Grade: GradeD, Path: path, Key: pathKey(path)}, false, false
}

// Nodes 按键排序返回全部节点，供落表。
func (t *Tree) Nodes() []Coef {
	keys := make([]string, 0, len(t.nodes))
	for k := range t.nodes {
		if k != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]Coef, len(keys))
	for i, k := range keys {
		out[i] = t.nodes[k].coef
	}
	return out
}
