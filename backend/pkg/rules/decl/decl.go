// Package decl 是 B4 声明式策略：用户策略以 JSON 表达式树描述，存
// strategy_library.code（status=active 的行被策略扫描装载）。解释器是
// 白名单求值器——内存执行、禁 SQL/反射/任意代码，算子集合封闭；解析期
// 拒绝未知字段、未知算子、非数字周期、深度/规模炸弹并给出路径定位。
// 数据纪律：取值缺失沿表达式一路显式传播（ok=false），绝不以 0 冒充；
// Filter 缺失视为不通过，Score 满足条件但取值缺失的加分项按 0 计
// （分数是评优序而非观测值），Entry 参考价取不到则不出计划。
package decl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// FormatVersion 是 code 字段 JSON 的格式版本（「并版本化」合同）：
// 只接受 1，未知版本显式拒绝，不猜测语义。
const FormatVersion = 1

const (
	// MaxCodeSize 限制单个 code JSON 的体积，挡住体积炸弹与误粘贴的二进制。
	MaxCodeSize = 256 * 1024
	// maxDepth / maxNodes 限制表达式树形（深度/节点数），求值是递归的。
	maxDepth  = 24
	maxNodes  = 512
	maxParams = 32
	maxAdds   = 16
	maxHold   = 15
)

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)

// Definition 是一份声明式策略定义 v1。
//
//	{
//	  "version": 1,
//	  "name": "dsl_momo",
//	  "title": "动量示例",
//	  "hold_days": 3,
//	  "params": [{"name":"dd_min","default":0.05,"min":0,"max":0.2}],
//	  "filter": <bool-expr>,
//	  "score": {"base": 40, "adds": [{"when": <bool-expr>, "num": <num-expr>, "cap": 15}]},
//	  "entry": {"price": <num-expr>}   // 缺省 = 现价
//	}
type Definition struct {
	Version  int         `json:"version"`
	Name     string      `json:"name"`
	Title    string      `json:"title,omitempty"`
	HoldDays int         `json:"hold_days"`
	Params   []DeclParam `json:"params,omitempty"`
	Filter   *Expr       `json:"filter"`
	Score    ScoreBlock  `json:"score"`
	Entry    EntryBlock  `json:"entry,omitempty"`

	params map[string]DeclParam
}

type DeclParam struct {
	Name    string  `json:"name"`
	Default float64 `json:"default"`
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
}

type ScoreBlock struct {
	Base float64    `json:"base"`
	Adds []ScoreAdd `json:"adds,omitempty"`
}

type ScoreAdd struct {
	// When 缺失（nil）= 无条件加分。求值 missing 视为不满足（不惩罚不冒充）。
	When *Expr `json:"when,omitempty"`
	// Num 是加分值表达式；必填。求值 missing → 该加分项按 0 计（见包注释口径）。
	Num *Expr `json:"num"`
	// Cap 上限，0 = 不封顶。负值解析期拒绝。
	Cap float64 `json:"cap,omitempty"`
}

type EntryBlock struct {
	// Price 是参考价表达式；缺省 = 现价（field last）。
	Price *Expr `json:"price,omitempty"`
}

// Expr 是类型化表达式节点。Op 决定类型与操作数：
//
//	数值：num（字面量，Num 字段）/ field / param（Name 字段）
//	      add sub mul div min max clamp(x,lo,hi) abs
//	      ma_close ma_amount high_n low_n（args[0] 必须是 num 字面量周期 1..250）
//	布尔：bool（字面量，Bool 字段）/ and or not / gt gte lt lte eq neq
type Expr struct {
	Op   string   `json:"op"`
	Args []*Expr  `json:"args,omitempty"`
	Num  *float64 `json:"num,omitempty"`
	Bool *bool    `json:"bool,omitempty"`
	Name string   `json:"name,omitempty"`
}

// numFields 是 field 算子可取的白名单字段（今日/昨日量价 + 短线情绪/连板 + 14 组短线特征 + Kronos + 缠波结构）。
// 所有扩展因子取不到时一律返回 ok=false（「没取到≠0」），绝不以 0 冒充。
var numFields = map[string]bool{
	// 基础量价
	"last": true, "prev_close": true,
	"open": true, "high": true, "low": true, "close": true,
	"amount": true, "volume": true, "dev_ma10": true,
	// 派生短线量价与情绪特征
	"pct_chg": true, "gap_pct": true, "amp_pct": true, "intraday_gain": true,
	"prev_pct_chg": true, "prev_amount": true, "prev_volume": true,
	"stage_num": true, "limit_streak": true,
	// 存量 Snapshot.Factors 扩展因子白名单
	"turnover_rate": true, "vol_ratio": true,
	"sector_pct": true, "sector_rank": true,
	"lhb_net_buy": true, "chip_profit_ratio": true,
	"main_net_inflow": true, "seal_amount": true,
	"emotion_score": true, "auction_pct": true, "auction_vol_ratio": true,
	// 14 组高价值 A 股短线核心因子
	"promo_12": true, "promo_23": true, "promo_high": true,
	"prev_tier_red_rate": true, "prev_tier_avg_ret": true, "ladder_has_gap": true,
	"sector_limit_count": true, "is_sector_leader": true,
	"first_seal_minute": true, "prev_open_count": true, "seal_to_float_mv": true,
	"chip_resistance_dist": true, "lhb_quant_ratio": true, "lhb_lasa_ratio": true,
	"reg_next_up_headroom": true,
	"auction_withdraw_ratio": true, "auction_to_prev_amt": true, "auction_unmatched_buy_mv": true,
	"gap_surprise": true,
	"ofi_z": true, "vpin_pct": true, "sector_crowding_pct": true,
	"novelty_score": true, "lockup_ratio": true, "leader_broken": true, "prev_one_word": true, "vwap": true,
	// Kronos 时序基础模型先验因子
	"kronos_up_prob": true, "kronos_vol_amp": true,
	// 缠论 / 波浪结构因子
	"chan_bi_dir": true, "chan_pivot_pos": true, "chan_beichi_score": true, "chan_buy_point": true,
	"wave_stage": true, "wave_ret_ratio": true,
}

var errSyntax = func(path, format string, args ...any) error {
	return fmt.Errorf("decl: %s: %s", path, fmt.Sprintf(format, args...))
}

// Parse 解析并校验一份定义。所有失败都带路径（如 filter.args[1]），
// 供 strategy_library 行级错误提示与「绝不半激活」的装载裁决。
func Parse(data []byte) (*Definition, error) {
	if len(data) == 0 {
		return nil, errSyntax("$", "empty definition")
	}
	if len(data) > MaxCodeSize {
		return nil, errSyntax("$", "definition too large (%d > %d bytes)", len(data), MaxCodeSize)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var d Definition
	if err := dec.Decode(&d); err != nil {
		return nil, errSyntax("$", "invalid json: %v", err)
	}
	// Decode 只读第一个 JSON 值；后面还有内容说明定义粘坏了或拼了两份，按哪份执行都是猜。
	if _, err := dec.Token(); err != io.EOF {
		return nil, errSyntax("$", "unexpected content after definition")
	}
	if d.Version != FormatVersion {
		return nil, errSyntax("version", "unsupported version %d (want %d)", d.Version, FormatVersion)
	}
	if !nameRe.MatchString(d.Name) {
		return nil, errSyntax("name", "must match %s (got %q)", nameRe.String(), d.Name)
	}
	if d.HoldDays < 1 || d.HoldDays > maxHold {
		return nil, errSyntax("hold_days", "must be in [1, %d] (got %d)", maxHold, d.HoldDays)
	}
	if len(d.Params) > maxParams {
		return nil, errSyntax("params", "too many (%d > %d)", len(d.Params), maxParams)
	}
	d.params = make(map[string]DeclParam, len(d.Params))
	for i, p := range d.Params {
		path := fmt.Sprintf("params[%d]", i)
		if !nameRe.MatchString(p.Name) {
			return nil, errSyntax(path+".name", "must match %s (got %q)", nameRe.String(), p.Name)
		}
		if _, dup := d.params[p.Name]; dup {
			return nil, errSyntax(path+".name", "duplicate param %q", p.Name)
		}
		if !(p.Min <= p.Max) {
			return nil, errSyntax(path, "min %v > max %v", p.Min, p.Max)
		}
		if p.Default < p.Min || p.Default > p.Max {
			return nil, errSyntax(path+".default", "%v outside [%v, %v]", p.Default, p.Min, p.Max)
		}
		d.params[p.Name] = p
	}
	if d.Filter == nil {
		return nil, errSyntax("filter", "required")
	}
	budget := &budget{nodes: maxNodes}
	if err := d.checkExpr(d.Filter, "filter", wantBool, 0, budget); err != nil {
		return nil, err
	}
	if len(d.Score.Adds) > maxAdds {
		return nil, errSyntax("score.adds", "too many (%d > %d)", len(d.Score.Adds), maxAdds)
	}
	for i, a := range d.Score.Adds {
		path := fmt.Sprintf("score.adds[%d]", i)
		if a.When != nil {
			if err := d.checkExpr(a.When, path+".when", wantBool, 0, budget); err != nil {
				return nil, err
			}
		}
		if a.Num == nil {
			return nil, errSyntax(path+".num", "required")
		}
		if err := d.checkExpr(a.Num, path+".num", wantNum, 0, budget); err != nil {
			return nil, err
		}
		if a.Cap < 0 {
			return nil, errSyntax(path+".cap", "must be >= 0")
		}
	}
	if d.Entry.Price != nil {
		if err := d.checkExpr(d.Entry.Price, "entry.price", wantNum, 0, budget); err != nil {
			return nil, err
		}
	}
	return &d, nil
}

// MinBars 是求值所需的最少日线根数（窗口算子的最大周期；rsi/atr/涨停计数还要多一根做前收）。
// 快照根数低于它时相应条件永远取不到数，策略会静默地一只票都选不出来，装载方应据此拒绝。
func (d *Definition) MinBars() int {
	n := 0
	var walk func(*Expr)
	walk = func(e *Expr) {
		if e == nil {
			return
		}
		switch e.Op {
		case "ma_close", "ma_amount", "high_n", "low_n", "ema_close":
			n = max(n, int(*e.Args[0].Num))
		case "rsi_n", "atr_n", "limit_up_count_n":
			n = max(n, int(*e.Args[0].Num)+1)
		}
		for _, a := range e.Args {
			walk(a)
		}
	}
	walk(d.Filter)
	for _, a := range d.Score.Adds {
		walk(a.When)
		walk(a.Num)
	}
	walk(d.Entry.Price)
	return n
}

type budget struct{ nodes int }

type exprType int

const (
	wantNum exprType = iota
	wantBool
)

// checkExpr 递归校验：未知算子/字段、操作数数量与类型、字面量完整性、
// 周期常量与界、深度与节点预算。命名引用只许已声明 params / 白名单字段。
func (d *Definition) checkExpr(e *Expr, path string, want exprType, depth int, b *budget) error {
	if e == nil {
		return errSyntax(path, "null expression")
	}
	b.nodes--
	if b.nodes < 0 {
		return errSyntax(path, "expression too large (> %d nodes)", maxNodes)
	}
	if depth > maxDepth {
		return errSyntax(path, "expression too deep (> %d)", maxDepth)
	}
	switch e.Op {
	case "num":
		if e.Num == nil {
			return errSyntax(path, "num literal missing value")
		}
		return d.wantType(path, want, wantNum, e.Op)
	case "bool":
		if e.Bool == nil {
			return errSyntax(path, "bool literal missing value")
		}
		return d.wantType(path, want, wantBool, e.Op)
	case "field":
		if !numFields[e.Name] {
			return nilUnknown(path, "field", e.Name, numFields)
		}
		return d.wantType(path, want, wantNum, e.Op)
	case "param":
		if _, ok := d.params[e.Name]; !ok {
			return errSyntax(path, "unknown param %q", e.Name)
		}
		return d.wantType(path, want, wantNum, e.Op)
	case "add", "sub", "mul", "div", "min", "max":
		if err := d.wantType(path, want, wantNum, e.Op); err != nil {
			return err
		}
		return d.checkChildren(e, path, 2, 2, wantNum, depth, b)
	case "clamp":
		if err := d.wantType(path, want, wantNum, e.Op); err != nil {
			return err
		}
		return d.checkChildren(e, path, 3, 3, wantNum, depth, b)
	case "abs":
		if err := d.wantType(path, want, wantNum, e.Op); err != nil {
			return err
		}
		return d.checkChildren(e, path, 1, 1, wantNum, depth, b)
	case "ma_close", "ma_amount", "high_n", "low_n", "ema_close", "rsi_n", "atr_n", "limit_up_count_n":
		if err := d.wantType(path, want, wantNum, e.Op); err != nil {
			return err
		}
		if len(e.Args) != 1 {
			return errSyntax(path, "%s takes exactly 1 arg (period), got %d", e.Op, len(e.Args))
		}
		p := e.Args[0]
		if p == nil || p.Op != "num" || p.Num == nil {
			return errSyntax(path+".args[0]", "period must be a num literal")
		}
		n := *p.Num
		if n != float64(int(n)) || n < 1 || n > 250 {
			return errSyntax(path+".args[0]", "period must be an integer in [1, 250] (got %v)", n)
		}
		return nil
	case "gt", "gte", "lt", "lte", "eq", "neq":
		if err := d.wantType(path, want, wantBool, e.Op); err != nil {
			return err
		}
		return d.checkChildren(e, path, 2, 2, wantNum, depth, b)
	case "and", "or":
		if err := d.wantType(path, want, wantBool, e.Op); err != nil {
			return err
		}
		return d.checkChildren(e, path, 2, -1, wantBool, depth, b)
	case "not":
		if err := d.wantType(path, want, wantBool, e.Op); err != nil {
			return err
		}
		return d.checkChildren(e, path, 1, 1, wantBool, depth, b)
	default:
		return errSyntax(path, "unknown op %q", e.Op)
	}
}

func (d *Definition) wantType(path string, want, got exprType, op string) error {
	if want != got {
		return errSyntax(path, "op %s yields %s, want %s", op, typeName(got), typeName(want))
	}
	return nil
}

func (d *Definition) checkChildren(e *Expr, path string, minArgs, maxArgs int, child exprType, depth int, b *budget) error {
	if len(e.Args) < minArgs || (maxArgs >= 0 && len(e.Args) > maxArgs) {
		return errSyntax(path, "op %s takes %s args, got %d", e.Op, arity(minArgs, maxArgs), len(e.Args))
	}
	for i, a := range e.Args {
		if err := d.checkExpr(a, fmt.Sprintf("%s.args[%d]", path, i), child, depth+1, b); err != nil {
			return err
		}
	}
	return nil
}

func arity(min, max int) string {
	if max < 0 {
		return fmt.Sprintf("at least %d", min)
	}
	if min == max {
		return fmt.Sprintf("%d", min)
	}
	return fmt.Sprintf("%d..%d", min, max)
}

func typeName(t exprType) string {
	if t == wantBool {
		return "bool"
	}
	return "num"
}

func nilUnknown(path, kind, name string, allowed map[string]bool) error {
	keys := make([]string, 0, len(allowed))
	for k := range allowed {
		keys = append(keys, k)
	}
	return errSyntax(path, "unknown %s %q (allowed: %s)", kind, name, strings.Join(keys, " "))
}
