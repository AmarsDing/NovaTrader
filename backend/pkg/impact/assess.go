package impact

import (
	"fmt"
	"math"
)

// Action 是建议动作。只有降低风险的动作允许自动执行；加分永远不能单独触发买入。
type Action string

const (
	ActionNotify Action = "notify"     // 只提示
	ActionBlock  Action = "block_open" // 禁止新开仓
	ActionReduce Action = "reduce"     // 降仓
	ActionBoost  Action = "boost"      // 有限加分
)

func (a Action) Label() string {
	switch a {
	case ActionBlock:
		return "禁买"
	case ActionReduce:
		return "降仓"
	case ActionBoost:
		return "有限加分"
	}
	return "只提示"
}

// MaxBoost 是加分的上限：仓位最多乘以 1.2。
const MaxBoost = 0.20

// Decision 是动作与理由。
type Decision struct {
	Action  Action   `json:"action"`
	Label   string   `json:"action_label"`
	Reasons []string `json:"reasons"`
	// PositionScale 是仓位系数：1 不变，0.5~0.67 降仓，1~1.2 加分，禁买为 0（只作用于新开仓）。
	PositionScale float64 `json:"position_scale"`
	NeedConfirm   bool    `json:"need_confirm"` // 是否必须人工确认
}

// DecisionInput 是决策需要的全部条件。拿不到的填 nil，不要填默认值。
type DecisionInput struct {
	Remaining *Estimate // 剩余影响；nil 表示没有幅度
	Grade     Grade
	Dates     int
	CostBP    float64
	Quality   float64
	Official  bool // 来源为法定披露或权威一手信源
	Rumor     bool // 来源为社交或未证实传闻
	HardRisk  bool // 立案、ST、退市、无法表示意见这类事件，且方向确为利空
	Holding   bool
	// UnlockRatio 为未来 10 日内解禁占流通的比例。
	UnlockRatio *float64
	// PriceMoved 表示消息未核实而价格已经异动。
	PriceMoved bool
	// RealizedShare 是已兑现比例；nil 表示不知道，此时不允许加分。
	RealizedShare *float64
	Tradable      bool // 开盘真能成交
	Calibration   *Calibration
}

// Decide 按「硬风险 > 降仓 > 只提示 > 加分」给出动作。利好利空不互相抵消来解除禁买。
func Decide(in DecisionInput) Decision {
	out := func(a Action, scale float64, confirm bool, why ...string) Decision {
		return Decision{Action: a, Label: a.Label(), Reasons: why, PositionScale: scale, NeedConfirm: confirm}
	}
	if in.HardRisk && in.Official {
		if in.Holding {
			return out(ActionReduce, 0.5, true, "官方确认的硬风险，且你持有该股：建议人工确认减仓", "同时禁止加仓")
		}
		return out(ActionBlock, 0, false, "官方确认的硬风险，错过的代价小于踩雷，不需要统计显著")
	}
	if in.UnlockRatio != nil && *in.UnlockRatio >= 0.05 {
		return out(ActionBlock, 0, false, fmt.Sprintf("10 日内解禁占流通 %.1f%%", *in.UnlockRatio*100))
	}
	if in.PriceMoved && !in.Official {
		return out(ActionBlock, 0, false, "消息未核实而价格已经异动")
	}
	if in.HardRisk {
		return out(ActionNotify, 1, true, "疑似硬风险，来源尚未经官方确认")
	}
	if in.Remaining == nil {
		return out(ActionNotify, 1, false, "方向为专家假设，幅度尚未用历史数据验证")
	}
	if in.Calibration != nil && in.Calibration.Demote {
		return out(ActionNotify, 1, false, append([]string{"这一类预测近期对账不合格，退回只提示"}, in.Calibration.Reasons...)...)
	}
	r := *in.Remaining
	if in.Grade != GradeA && in.Grade != GradeB {
		return out(ActionNotify, 1, false, "历史样本不足，区间只供参考")
	}
	if in.Rumor {
		return out(ActionNotify, 1, false, "来源未经证实")
	}
	if r.Lo80 <= 0 && r.Hi80 >= 0 {
		return out(ActionNotify, 1, false, "80% 区间跨 0，方向没有把握")
	}
	if r.Hi80 < 0 {
		if in.Dates < minDatesB || -r.MeanBP <= 2*in.CostBP {
			return out(ActionNotify, 1, false, "预计损失不足以覆盖换手成本")
		}
		if !in.Holding {
			return out(ActionBlock, 0, false, "预计剩余影响为负，暂不新开仓")
		}
		// 预计损失越大减得越多，1/3 到 1/2。
		cut := 1.0/3 + (0.5-1.0/3)*clamp((-r.MeanBP-2*in.CostBP)/200, 0, 1)
		return out(ActionReduce, 1-cut, true, fmt.Sprintf("预计剩余影响 %.0f bp，超过双边成本的 2 倍", r.MeanBP))
	}
	var block []string
	if in.Dates < minDatesA {
		block = append(block, fmt.Sprintf("独立日期 %d 天，不足 %d 天", in.Dates, minDatesA))
	}
	if r.Lo80 <= in.CostBP {
		block = append(block, "区间下限没有超过双边成本")
	}
	if in.Calibration == nil || !in.Calibration.Passed {
		block = append(block, "该类别还没通过到期校准")
	}
	switch {
	case in.RealizedShare == nil:
		block = append(block, "不知道已兑现多少")
	case *in.RealizedShare >= 0.5:
		block = append(block, "已兑现过半")
	}
	if !in.Tradable {
		block = append(block, "开盘买不进")
	}
	if len(block) > 0 {
		return out(ActionNotify, 1, false, append([]string{"偏利好，但不满足加分条件"}, block...)...)
	}
	return out(ActionBoost, 1+MaxBoost*clamp((r.Lo80-in.CostBP)/100, 0.25, 1), false, "多项条件同时满足；只调整已有信号的仓位，不单独触发买入")
}

// Target 是受影响的标的。
type Target struct {
	Kind       string  `json:"kind"` // stock / sector / commodity / theme / market …
	Code       string  `json:"code"`
	Name       string  `json:"name"`
	Direction  int8    `json:"direction"` // 0 表示不明
	Path       string  `json:"path"`      // 传导路径的文字说明
	Verified   bool    `json:"verified"`  // 传导关系是否经本地数据验证；假为专家假设
	Exposure   float64 `json:"exposure"`
	ExposureSD float64 `json:"-"`
	// 剩余影响。专家假设的边只进解释，幅度恒为 nil。
	Remaining *Estimate `json:"remaining"`
}

// AssessInput 汇集一条事件的全部输入。
type AssessInput struct {
	EventID  string
	Path     []string // 类型路径，从粗到细
	TypeName string
	Scope    string // stock / subsector / sector / market / global
	// Direction 为 nil 表示没判断出方向：此时不给幅度也不给动作。
	Direction *int8
	Surprise  *float64 // 标准化意外度的绝对值；nil 时按 1（只知道方向）
	Quality   float64
	Official  bool
	Rumor     bool
	Novelty   float64
	Elapsed   float64 // 公开后经过的交易日
	Horizon   int     // 0 用先验里的窗口
	NoiseDays int     // 单次走势区间按几个交易日的波动算；0 与 Horizon 相同
	// Explain 用含跳空的口径，Act 用可成交口径；都可为 nil。
	Explain, Act *Tree
	Decay        *DecayFit
	DailyVol     float64 // 标的日特质波动，小数；0 表示不知道
	CostBP       float64
	RealizedBP   *float64 // 公开后已经实现的超额收益
	Targets      []Target
	Holding      bool
	Tradable     bool
	UnlockRatio  *float64
	PriceMoved   bool
	HardRisk     bool // 由调用方按事件类型和文本判断
	Calibration  *Calibration
}

// Assessment 是给接口和界面用的完整结论。所有幅度字段为 nil 时，界面写「先验、无幅度」。
type Assessment struct {
	EventID    string   `json:"event_id"`
	Path       []string `json:"type_path"`
	TypeName   string   `json:"type_name"`
	Scope      string   `json:"scope"`
	ScopeLabel string   `json:"scope_label"`
	Targets    []Target `json:"targets"`
	Mechanism  string   `json:"mechanism"` // 为什么影响
	Affects    string   `json:"affects"`   // 影响哪类、哪些

	Direction       *int8  `json:"direction"`
	DirectionSource string `json:"direction_source"` // text：只来自文本；measured：历史数据支持；none

	MagnitudeBP *float64  `json:"magnitude_bp"` // 从公开前算起的平均总影响（解释用）
	Magnitude80 []float64 `json:"magnitude_80"` // 平均影响的 80% 区间 [lo, hi]
	Remaining   *Estimate `json:"remaining"`    // 现在还能碰到的部分（决策用）
	HorizonDays int       `json:"horizon_days"`

	HalfLifeDays   *float64 `json:"half_life_days"`
	HalfLifeLo     *float64 `json:"half_life_lo"`
	HalfLifeHi     *float64 `json:"half_life_hi"`
	HalfLifeSource string   `json:"half_life_source"` // measured / prior / uncertain
	RemainingShare float64  `json:"remaining_share"`
	RealizedShare  *float64 `json:"realized_share"`

	Grade      Grade   `json:"evidence_grade"`
	GradeLabel string  `json:"evidence_label"`
	Borrowed   bool    `json:"borrowed"` // 用的是上级类别的系数
	NEvents    int     `json:"n_events"`
	NDates     int     `json:"n_dates"`
	NEff       float64 `json:"n_eff"`
	UpRatio    float64 `json:"up_ratio"`
	Novelty    float64 `json:"novelty"`
	Literature string  `json:"literature,omitempty"`

	Decision Decision `json:"decision"`
	Missing  []string `json:"missing"` // 缺哪些输入
	Note     string   `json:"note"`
}

var scopeLabels = map[string]string{"stock": "个股", "subsector": "细分行业", "sector": "行业", "market": "全市场", "global": "全球与跨市场"}

// NoMagnitudeNote 是没有实测样本时的统一文案。
const NoMagnitudeNote = "方向为专家假设，幅度尚未用历史数据验证"

// Assess 把类型先验、历史系数、衰减和决策规则合成一份结论。
func Assess(in AssessInput) Assessment {
	prior := LookupPrior(in.Path)
	h := in.Horizon
	if h <= 0 {
		h = prior.Horizon
	}
	a := Assessment{
		EventID: in.EventID, Path: in.Path, TypeName: in.TypeName, Scope: in.Scope, ScopeLabel: scopeLabels[in.Scope],
		Targets: append([]Target{}, in.Targets...), Mechanism: prior.Mechanism, Affects: prior.Affects, Direction: in.Direction,
		DirectionSource: "none", HorizonDays: h, Grade: GradeD, Novelty: in.Novelty, Literature: prior.Literature, Missing: []string{},
	}
	a.halfLife(in, prior, float64(h))
	if in.Direction == nil || *in.Direction == 0 {
		a.Direction = nil
		a.Missing = append(a.Missing, "事件方向")
		a.Note = "没有判断出方向，只作信息展示"
		a.GradeLabel = a.Grade.Label()
		a.Decision = Decide(DecisionInput{UnlockRatio: in.UnlockRatio, PriceMoved: in.PriceMoved, Official: in.Official, Holding: in.Holding})
		return a
	}
	a.DirectionSource = "text"
	strength := 1.0
	if in.Surprise != nil && finite(*in.Surprise) {
		strength = math.Abs(*in.Surprise)
	} else {
		a.Missing = append(a.Missing, "意外度（只知道方向，按平均强度计）")
	}
	signed := strength * float64(*in.Direction)

	if c, _, ok := in.Explain.Lookup(in.Path); ok {
		lo, hi := c.Interval(0.8)
		m := c.Post * signed * 1e4
		lo, hi = lo*signed*1e4, hi*signed*1e4
		a.MagnitudeBP = ptr(round1(m))
		a.Magnitude80 = []float64{round1(math.Min(lo, hi)), round1(math.Max(lo, hi))}
	}
	coef, borrowed, ok := in.Act.Lookup(in.Path)
	if !ok && a.MagnitudeBP == nil {
		a.Missing = append(a.Missing, "同类历史样本（独立日期不足 10 天）")
		a.Note = NoMagnitudeNote
	}
	if ok {
		a.Grade, a.Borrowed = coef.Grade, borrowed
		a.NEvents, a.NDates, a.NEff, a.UpRatio = coef.N, coef.Dates, round1(coef.NEff), coef.UpRatio
		if coef.Discovered && coef.Post > 0 {
			a.DirectionSource = "measured"
		}
		full := coef.Post * signed * 1e4
		share := a.RemainingShare
		if in.RealizedBP != nil && full != 0 {
			done := clamp(*in.RealizedBP/(full*math.Max(in.Quality, 0.01)), 0, 1)
			a.RealizedShare = ptr(done)
			share = math.Min(share, 1-done)
		} else if in.RealizedBP == nil {
			a.Missing = append(a.Missing, "已兑现幅度")
		}
		vol := in.DailyVol
		if vol <= 0 {
			a.Missing = append(a.Missing, "个股特质波动（按同类事件离散度计）")
			vol = coef.EventSD / math.Sqrt(float64(h))
		}
		days := h
		if in.NoiseDays > 0 {
			days = in.NoiseDays
		}
		noise := vol * math.Sqrt(float64(days)) * 1e4
		base := Effect{
			ID: in.EventID, Type: pathKey(in.Path), Theta: full * share, SE: coef.PostSE * strength * share * 1e4, NEff: coef.NEff,
			Quality: in.Quality, Novelty: in.Novelty, Exposure: 1,
		}
		est := Combine([]Effect{base}, noise, in.CostBP, nil)
		a.Remaining = &est
		for i := range a.Targets {
			t := &a.Targets[i]
			if !t.Verified || t.Exposure == 0 {
				continue
			}
			e := base
			e.Exposure, e.ExposureSD = math.Abs(t.Exposure), t.ExposureSD
			if t.Direction != 0 && t.Direction != *in.Direction {
				e.Theta = -e.Theta
			}
			te := Combine([]Effect{e}, noise, in.CostBP, nil)
			t.Remaining = &te
		}
		if borrowed {
			a.Note = "本类样本不足，借用上级类别的平均影响"
		}
		if coef.Discovered && coef.Post < 0 {
			a.Note = "历史上这类事件的平均走势与字面方向相反，以历史为准"
		}
	}
	a.GradeLabel = a.Grade.Label()
	a.Decision = Decide(DecisionInput{
		Remaining: a.Remaining, Grade: a.Grade, Dates: a.NDates, CostBP: in.CostBP, Quality: in.Quality, Official: in.Official, Rumor: in.Rumor,
		HardRisk: in.HardRisk && *in.Direction < 0, Holding: in.Holding, UnlockRatio: in.UnlockRatio, PriceMoved: in.PriceMoved,
		RealizedShare: a.RealizedShare, Tradable: in.Tradable, Calibration: in.Calibration,
	})
	return a
}

func (a *Assessment) halfLife(in AssessInput, prior TypePrior, horizon float64) {
	switch {
	case in.Decay != nil && in.Decay.HalfLife != nil:
		a.HalfLifeDays, a.HalfLifeLo, a.HalfLifeHi, a.HalfLifeSource = in.Decay.HalfLife, in.Decay.Lo, in.Decay.Hi, "measured"
		a.RemainingShare = in.Decay.RemainingShare(in.Elapsed, horizon)
	case in.Decay != nil && in.Decay.Lo != nil:
		a.HalfLifeLo, a.HalfLifeHi, a.HalfLifeSource = in.Decay.Lo, in.Decay.Hi, "uncertain"
		a.RemainingShare = in.Decay.RemainingShare(in.Elapsed, horizon)
	default:
		a.HalfLifeDays, a.HalfLifeSource = ptr(prior.HalfLife), "prior"
		a.RemainingShare = RemainingShare(in.Elapsed, prior.HalfLife, horizon)
	}
}
