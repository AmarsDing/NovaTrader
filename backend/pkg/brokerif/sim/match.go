package sim

import (
	"encoding/binary"
	"hash/fnv"
	"math"
	"math/rand"

	"server/pkg/ashare"
	"server/pkg/brokerif"
	"server/pkg/symbol"
)

// LimitFill 决定买单成交价落在涨停价（卖单落在跌停价）时怎么处理。
const (
	// LimitFillOpened：这根 K 线打开过（买：最低价低于涨停价），就按成交价成交。
	LimitFillOpened = "opened"
	// LimitFillNever：成交价等于涨停价（跌停价）就不成交，不假设能排到队。
	LimitFillNever = "never"
)

// QueueFillModel 模拟 A 股涨跌停炸板/打开时的确定性概率排队成交模型。
// 为 nil 时沿用原有确定性口径（完全向后兼容）。
type QueueFillModel struct {
	// SealToFloatMV 封单金额 / 流通市值（小数，如 0.05 表示 5%）。封单越厚，排队成交概率越低。
	SealToFloatMV float64 `json:"seal_to_float_mv"`
	// OpenCount 盘中炸板/打开次数（>= 0）。打开次数越多，成交概率越高。
	OpenCount int `json:"open_count"`
	// FirstSealMinute 首次封板距开盘的分钟数（0..240，0 表示未指定）。越早封板筹码越集中，排队越难成交。
	FirstSealMinute int `json:"first_seal_minute"`
	// Seed 确定性随机种子，确保同一任务/日期/标的回测 FillsHash 100% 可复现。
	Seed int64 `json:"seed"`
	// BaseRate 基准成交概率（<=0 时默认 0.65）。
	BaseRate float64 `json:"base_rate,omitempty"`
	// SealDecay 封单比指数衰减系数 k_seal（<=0 时默认 8.0）。
	SealDecay float64 `json:"seal_decay,omitempty"`
	// OpenBoost 炸板次数增益系数 k_open（<=0 时默认 0.25）。
	OpenBoost float64 `json:"open_boost,omitempty"`
	// DayKey 可选交易日/时刻标识，用于区分同标的跨日/跨分钟独立抽样。
	DayKey string `json:"day_key,omitempty"`
}

// FillProbability 计算涨跌停板打开时的理论排队成交概率 P_fill ∈ [0.05, 1.0]：
//
//	P_fill = clamp(base_rate * exp(-k_seal * seal_to_float_mv) * (1 + k_open * open_count) * time_factor, 0.05, 1.0)
func (m *QueueFillModel) FillProbability() float64 {
	if m == nil {
		return 1.0
	}
	base := m.BaseRate
	if base <= 0 || math.IsNaN(base) || math.IsInf(base, 0) {
		base = 0.65
	}
	kSeal := m.SealDecay
	if kSeal <= 0 || math.IsNaN(kSeal) || math.IsInf(kSeal, 0) {
		kSeal = 8.0
	}
	kOpen := m.OpenBoost
	if kOpen <= 0 || math.IsNaN(kOpen) || math.IsInf(kOpen, 0) {
		kOpen = 0.25
	}
	seal := m.SealToFloatMV
	if seal < 0 || math.IsNaN(seal) || math.IsInf(seal, 0) {
		seal = 0
	}
	opens := float64(m.OpenCount)
	if opens < 0 {
		opens = 0
	}
	timeFactor := 1.0
	if m.FirstSealMinute > 0 {
		mins := math.Min(240.0, float64(m.FirstSealMinute))
		// 越早封板（接近 1 分钟）封板强度越高、排队越难（~0.75）；尾盘封板（240 分钟）较松（~1.25）。
		timeFactor = 0.75 + 0.5*(mins/240.0)
	}
	p := base * math.Exp(-kSeal*seal) * (1.0 + kOpen*opens) * timeFactor
	if p < 0.05 {
		return 0.05
	}
	if p > 1.0 {
		return 1.0
	}
	return p
}

// shouldFill 基于 (Seed, DayKey, sym, side) 确定性伪随机抽样决定是否排到队。
func (m *QueueFillModel) shouldFill(sym string, side brokerif.Side) (bool, float64) {
	p := m.FillProbability()
	h := fnv.New64a()
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(m.Seed))
	_, _ = h.Write(buf[:])
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(m.DayKey))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(sym))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(string(side)))
	rng := rand.New(rand.NewSource(int64(h.Sum64())))
	return rng.Float64() <= p, p
}

// SquareRootImpact 机构级平方根市场冲击模型：
//
//	DeltaP / P = Y * sigma_20d * sqrt(notional / adv_yuan) + half_spread_pct
//
// 为 nil 或 ADVYuan <= 0 时自动退回固定 SlippageTicks * ashare.Tick（向后兼容）。
type SquareRootImpact struct {
	// ImpactCoeff 冲击系数 Y（<=0 时默认 0.7）。
	ImpactCoeff float64 `json:"impact_coeff"`
	// ADVYuan 20 日日均成交额（人民币元）。<=0 时不启用。
	ADVYuan float64 `json:"adv_yuan"`
	// DailyVol 20 日日收益率波动率 sigma_20d（小数，<=0 时默认 0.02）。
	DailyVol float64 `json:"daily_vol"`
	// HalfSpreadPct 半买卖价差占比（小数，如 0.0005 表示 5 bps）。
	HalfSpreadPct float64 `json:"half_spread_pct"`
}

// ImpactPct 返回单笔名义金额 notional（人民币元）对应的相对价格冲击比例 DeltaP / P。
func (s *SquareRootImpact) ImpactPct(notional float64) (float64, bool) {
	if s == nil || s.ADVYuan <= 0 || notional <= 0 ||
		math.IsNaN(s.ADVYuan) || math.IsInf(s.ADVYuan, 0) ||
		math.IsNaN(notional) || math.IsInf(notional, 0) {
		return 0, false
	}
	y := s.ImpactCoeff
	if y <= 0 || math.IsNaN(y) || math.IsInf(y, 0) {
		y = 0.7
	}
	sigma := s.DailyVol
	if sigma <= 0 || math.IsNaN(sigma) || math.IsInf(sigma, 0) {
		sigma = 0.02
	}
	halfSpread := s.HalfSpreadPct
	if halfSpread < 0 || math.IsNaN(halfSpread) || math.IsInf(halfSpread, 0) {
		halfSpread = 0
	}
	pct := y*sigma*math.Sqrt(notional/s.ADVYuan) + halfSpread
	if math.IsNaN(pct) || math.IsInf(pct, 0) || pct < 0 {
		return 0, false
	}
	return pct, true
}

// MatchRule 是撮合参数。回测和模拟盘读同一份配置。
type MatchRule struct {
	SlippageTicks int
	VolumeCap     float64
	LimitFill     string
	QueueFill     *QueueFillModel
	Impact        *SquareRootImpact
}

// DefaultMatchRule 滑点 1 个最小价位，单笔不超过该 K 线成交量的 10%。
func DefaultMatchRule() MatchRule {
	return MatchRule{SlippageTicks: 1, VolumeCap: 0.1, LimitFill: LimitFillOpened}
}

// Quote 是用来撮合的那一根 K 线和当日涨跌停价，全部不复权。
type Quote struct {
	Open, High, Low float64
	Volume          int64
	LimitUp         float64
	LimitDown       float64
}

// Fill 是撮合结果。Qty 为 0 时 Reason 写明为什么不成交。
type Fill struct {
	Qty       int
	Price     float64
	Reason    string
	ImpactBps float64
	FillProb  float64
}

// Match 用一根 K 线撮合一张委托。limit 为 0 表示不限价。available 只对卖单有意义，用来判断能否一次卖完余股。
func Match(sym string, side brokerif.Side, qty, available int, limit float64, q Quote, r MatchRule) Fill {
	if qty <= 0 {
		return Fill{Reason: "数量为 0"}
	}
	if q.Volume <= 0 || q.Open <= 0 {
		return Fill{Reason: "停牌或无成交"}
	}

	// 预先计算截断后的可成交数量用于估算名义金额（不改变既有量能截断与取整逻辑）。
	estQty := qty
	if r.VolumeCap > 0 {
		capQty := int(math.Floor(float64(q.Volume) * r.VolumeCap))
		if capQty < estQty {
			estQty = capQty
		}
	}

	delta := float64(r.SlippageTicks) * ashare.Tick
	useImpact := false
	if r.Impact != nil && estQty > 0 {
		if pct, ok := r.Impact.ImpactPct(float64(estQty) * q.Open); ok {
			delta = q.Open * pct
			useImpact = true
		}
	}

	var price float64
	var fillProb float64
	switch side {
	case brokerif.Buy:
		if q.LimitUp > 0 && q.Low >= q.LimitUp {
			return Fill{Reason: "涨停封板"}
		}
		if useImpact {
			price = clampImpactPrice(q.Open+delta, q.LimitUp, q.LimitDown)
		} else {
			price = ashare.Clamp(q.Open+delta, q.LimitUp, q.LimitDown)
		}
		if r.LimitFill == LimitFillNever && q.LimitUp > 0 && price >= q.LimitUp {
			return Fill{Reason: "涨停不排队"}
		}
		if limit > 0 && price > limit+1e-9 {
			return Fill{Reason: "价格未到"}
		}
		if r.QueueFill != nil && q.LimitUp > 0 && q.Low < q.LimitUp && price >= q.LimitUp-1e-9 {
			ok, p := r.QueueFill.shouldFill(sym, side)
			fillProb = p
			if !ok {
				return Fill{Reason: "涨停排队未成交", FillProb: p}
			}
		}
	case brokerif.Sell:
		if q.LimitDown > 0 && q.High <= q.LimitDown {
			return Fill{Reason: "跌停封板"}
		}
		if useImpact {
			price = clampImpactPrice(q.Open-delta, q.LimitUp, q.LimitDown)
		} else {
			price = ashare.Clamp(q.Open-delta, q.LimitUp, q.LimitDown)
		}
		if r.LimitFill == LimitFillNever && q.LimitDown > 0 && price <= q.LimitDown {
			return Fill{Reason: "跌停不排队"}
		}
		if limit > 0 && price < limit-1e-9 {
			return Fill{Reason: "价格未到"}
		}
		if r.QueueFill != nil && q.LimitDown > 0 && q.High > q.LimitDown && price <= q.LimitDown+1e-9 {
			ok, p := r.QueueFill.shouldFill(sym, side)
			fillProb = p
			if !ok {
				return Fill{Reason: "跌停排队未成交", FillProb: p}
			}
		}
	default:
		return Fill{Reason: "未知方向"}
	}
	n := estQty
	n = roundLot(sym, side, n, qty, available)
	if n > 0 && side == brokerif.Sell {
		if ok, _ := ashare.CanSell(sym, available, n); !ok {
			n = 0
		}
	}
	if n <= 0 {
		return Fill{Reason: "量能不足"}
	}
	impactBps := math.Abs(price-q.Open) / q.Open * 10000.0
	return Fill{Qty: n, Price: price, ImpactBps: impactBps, FillProb: fillProb}
}

// clampImpactPrice 将平方根市场冲击后的母单均价限制在涨跌停边界内，保留亚分精度以避免抹平低价股平方根冲击。
func clampImpactPrice(price, up, down float64) float64 {
	if up > 0 && price > up {
		return up
	}
	if down > 0 && price < down {
		return down
	}
	return price
}

// roundLot 把成交量上限截断后的数量取整到合法手数。
func roundLot(raw string, side brokerif.Side, n, want, available int) int {
	if n <= 0 {
		return 0
	}
	if side == brokerif.Buy {
		v, err := ashare.RoundBuy(raw, n)
		if err != nil {
			return 0
		}
		return v
	}
	sym, err := symbol.Parse(raw)
	if err != nil {
		return 0
	}
	if ashare.IsSTAR(sym.Code) || (n == want && n == available) {
		return n
	}
	return n / 100 * 100
}
