package market

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/ashare"
	"server/pkg/tradecal"
)

// WOBIWeights 是 5 档加权盘口失衡（WOBI）与多档 OFI 的衰减权重，严格按买/卖 1..5 档递减且和为 1。
var WOBIWeights = [5]float64{0.40, 0.25, 0.15, 0.12, 0.08}

// Call-Auction 分类常量。
const (
	AuctionSuperExpectedWeakToStrong = "SuperExpectedWeakToStrong"
	AuctionUnderperformingTrap       = "UnderperformingTrap"
	AuctionFakeSpoofTrap             = "FakeSpoofTrap"
	AuctionNormal                    = "Normal"
)

// 板块四角色常量。
const (
	RoleSpaceLeader    = "SpaceLeader"    // 空间龙
	RoleTurnoverLeader = "TurnoverLeader" // 换手人气龙
	RoleCapacityCore   = "CapacityCore"   // 趋势中军（流通市值 >= 150亿 且 成交额 >= 30亿）
	RoleFollower       = "Follower"       // 跟风杂毛（退潮期禁入）
)

// CapacityCore 机构中军门槛（元）。
const (
	CapacityCoreMinFloatMV = 15e9 // 150 亿元流通市值
	CapacityCoreMinAmount  = 3e9  // 30 亿元日成交额
)

// 昨日封板形态常量，用于集合竞价预期差 ExpectedGap 计算。
const (
	SealTypeOneWord        = "one_word"        // 昨日一字板
	SealTypeTBoard         = "t_board"         // 昨日 T 字板
	SealTypeEarlySeal      = "early_seal"      // 昨日早盘强封
	SealTypeRotationalSeal = "rotational_seal" // 昨日换手回封板
	SealTypeTailSeal       = "tail_seal"       // 昨日尾盘偷袭板（14:00 后首封）
	SealTypeBrokenSeal     = "broken_seal"     // 昨日炸板/烂板
	SealTypeNone           = "none"            // 昨日未涨停
)

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func roundMicro(v float64, digits int) float64 {
	if !isFinite(v) {
		return 0
	}
	pow := math.Pow10(digits)
	return math.Round(v*pow) / pow
}

func floatPtr(v float64, digits int) *float64 {
	if !isFinite(v) {
		return nil
	}
	r := roundMicro(v, digits)
	return &r
}

func clamp(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func sanitizeFinitePtr(p *float64) *float64 {
	if p == nil || !isFinite(*p) {
		return nil
	}
	v := *p
	return &v
}

/* ==========================================================================
   1. 多档 OFI（Cont-Kukanov-Stoikov）与 WOBI（alpha=[0.40,0.25,0.15,0.12,0.08]）
   ========================================================================== */

// OFIWOBIResult 封装多档 OFI、WOBI 与 Top-5 OBI 结果。
// 遵循「没取到 != 0」：无有效盘口且无有效分钟线时字段为 nil；由 1m 量价近似时显式标 Degraded=true。
type OFIWOBIResult struct {
	OFI           *float64 `json:"ofi"`            // 归一化多档 OFI（近似 [-2, 2]；1m 降级时在 [-1, 1]）
	RawOFI        *float64 `json:"raw_ofi"`        // 原始加权订单流净增量（股）
	Level1OFI     *float64 `json:"level1_ofi"`     // 买一/卖一经典 CKS OFI（股）
	WOBI          *float64 `json:"wobi"`           // 5 档加权盘口失衡 [-1, 1]
	Top5OBI       *float64 `json:"top5_obi"`       // 5 档总量盘口失衡 [-1, 1]
	LevelsUsed    int      `json:"levels_used"`    // 有效参与计算的档位数（0..5）
	Degraded      bool     `json:"degraded"`       // true 表示由 1m K 线量价近似或单帧降级
	Source        string   `json:"source"`         // orderbook_5l / orderbook_single_plus_1m / 1m_bar_approx / unavailable
	DegradeReason string   `json:"degrade_reason"` // 降级原因说明，无降级为空
	Available     bool     `json:"available"`
}

// ofiMaxFrameGap：观察池里的股票约 3 秒一帧，未订阅的可能一分钟才一帧；再长就不再视为连续。
const ofiMaxFrameGap = 90 * time.Second

func hasValidBook(s Snapshot) bool {
	for i := 0; i < len(s.Bid) && i < 5; i++ {
		if s.Bid[i][0] > 0 && s.Bid[i][1] > 0 {
			return true
		}
	}
	for i := 0; i < len(s.Ask) && i < 5; i++ {
		if s.Ask[i][0] > 0 && s.Ask[i][1] > 0 {
			return true
		}
	}
	return false
}

func bookLevel(levels [][2]float64, idx int) (price, vol float64, ok bool) {
	if idx < 0 || idx >= len(levels) {
		return 0, 0, false
	}
	p, v := levels[idx][0], levels[idx][1]
	if !isFinite(p) || !isFinite(v) || p <= 0 || v <= 0 {
		return 0, 0, false
	}
	return p, v, true
}

// ComputeWOBI 计算单帧 5 档盘口的加权失衡 WOBI（alpha=[0.40,0.25,0.15,0.12,0.08]）与 Top-5 总量 OBI。
// 无有效盘口时返回 (nil, nil, 0)。
func ComputeWOBI(bid, ask [][2]float64) (wobi *float64, top5OBI *float64, levelsUsed int) {
	var weightedNum, weightSum float64
	var totalBid, totalAsk float64
	for k := 0; k < len(WOBIWeights); k++ {
		_, bv, bok := bookLevel(bid, k)
		_, av, aok := bookLevel(ask, k)
		if !bok && !aok {
			continue
		}
		levelsUsed++
		totalBid += bv
		totalAsk += av
		denom := bv + av
		if denom > 0 {
			obiK := (bv - av) / denom
			weightedNum += WOBIWeights[k] * obiK
			weightSum += WOBIWeights[k]
		}
	}
	if levelsUsed == 0 || weightSum <= 0 {
		return nil, nil, 0
	}
	wobi = floatPtr(weightedNum/weightSum, 4)
	if total := totalBid + totalAsk; total > 0 {
		top5OBI = floatPtr((totalBid-totalAsk)/total, 4)
	}
	return wobi, top5OBI, levelsUsed
}

// cksLevelFlow 计算单个档位在 prev -> curr 之间的 Cont-Kukanov-Stoikov 订单流增量 e_b - e_a。
func cksLevelFlow(prevP, prevV float64, prevOK bool, currP, currV float64, currOK bool, isBid bool) float64 {
	if !prevOK && !currOK {
		return 0
	}
	if !prevOK {
		if isBid {
			return currV
		}
		return currV
	}
	if !currOK {
		if isBid {
			return -prevV
		}
		return -prevV
	}
	if isBid {
		switch {
		case currP > prevP+priceEps:
			return currV
		case currP < prevP-priceEps:
			return -prevV
		default:
			return currV - prevV
		}
	}
	// Ask side: price moving UP means asks were lifted/cancelled (-prevV);
	// price moving DOWN means aggressive new ask supply (+currV).
	switch {
	case currP > prevP+priceEps:
		return -prevV
	case currP < prevP-priceEps:
		return currV
	default:
		return currV - prevV
	}
}

// ComputeMultiLevelOFI 计算相邻两帧 5 档快照的 Cont-Kukanov-Stoikov 多档 OFI。
// 返回归一化多档 OFI、原始加权 OFI（股）与 L1 OFI（股）。两帧均无盘口时返回全 nil。
func ComputeMultiLevelOFI(prev, curr Snapshot) (normOFI, rawOFI, l1OFI *float64, levelsUsed int) {
	if !hasValidBook(prev) && !hasValidBook(curr) {
		return nil, nil, nil, 0
	}
	var weightedFlow, weightedDepth float64
	var l1Val float64
	var hasL1 bool
	for k := 0; k < len(WOBIWeights); k++ {
		pbP, pbV, pbOK := bookLevel(prev.Bid, k)
		cbP, cbV, cbOK := bookLevel(curr.Bid, k)
		paP, paV, paOK := bookLevel(prev.Ask, k)
		caP, caV, caOK := bookLevel(curr.Ask, k)
		if !pbOK && !cbOK && !paOK && !caOK {
			continue
		}
		levelsUsed++
		eb := cksLevelFlow(pbP, pbV, pbOK, cbP, cbV, cbOK, true)
		ea := cksLevelFlow(paP, paV, paOK, caP, caV, caOK, false)
		ofiK := eb - ea
		if k == 0 {
			l1Val = ofiK
			hasL1 = true
		}
		weightedFlow += WOBIWeights[k] * ofiK
		avgDepth := 0.5 * (pbV + cbV + paV + caV)
		weightedDepth += WOBIWeights[k] * avgDepth
	}
	if levelsUsed == 0 {
		return nil, nil, nil, 0
	}
	rawOFI = floatPtr(weightedFlow, 2)
	if hasL1 {
		l1OFI = floatPtr(l1Val, 2)
	}
	if weightedDepth > 0 {
		normOFI = floatPtr(clamp(weightedFlow/weightedDepth, -2.0, 2.0), 4)
	}
	return normOFI, rawOFI, l1OFI, levelsUsed
}

// ComputeOFIWOBI 综合多帧 L2/五档快照与 1m K 线计算 OFI 与 WOBI。
// 优先采用 5 档订单簿；缺失 L2 时退化为 1m K 线 CLV（Close Location Value）量价主动流近似并显式设置 Degraded=true。
func ComputeOFIWOBI(snaps []Snapshot, bars []Bar) OFIWOBIResult {
	var validSnaps []Snapshot
	for _, s := range snaps {
		// 集合竞价帧的一档是虚拟匹配量，不是挂单，混进来会得到毫无意义的订单流。
		if _, auction := ParseAuctionBook(s); !auction && hasValidBook(s) {
			validSnaps = append(validSnaps, s)
		}
	}
	// 只保留末尾连续的一段。OFI 是相邻两帧之间的增量，隔着午休、断线或刚加入观察池的空档相减没有意义。
	for i := len(validSnaps) - 1; i > 0; i-- {
		if gap := validSnaps[i].Time.Sub(validSnaps[i-1].Time); gap > ofiMaxFrameGap || gap < 0 {
			validSnaps = validSnaps[i:]
			break
		}
	}

	// 情形 A：至少 2 帧有效五档盘口 -> 精确多档 CKS OFI + WOBI
	if len(validSnaps) >= 2 {
		// 聚合最近窗口（最多最近 10 对相邻快照）的衰减多档 OFI，平滑瞬时抖动
		start := len(validSnaps) - 10
		if start < 1 {
			start = 1
		}
		var decayedRaw, decayedL1, decayedNorm, decaySum, l1DecaySum, normDecaySum float64
		const decay = 0.72
		nPairs := len(validSnaps) - start
		for idx := start; idx < len(validSnaps); idx++ {
			norm, raw, l1, _ := ComputeMultiLevelOFI(validSnaps[idx-1], validSnaps[idx])
			age := nPairs - 1 - (idx - start)
			w := math.Pow(decay, float64(age))
			if raw != nil {
				decayedRaw += w * (*raw)
				decaySum += w
			}
			if l1 != nil {
				decayedL1 += w * (*l1)
				l1DecaySum += w
			}
			if norm != nil {
				decayedNorm += w * (*norm)
				normDecaySum += w
			}
		}
		latest := validSnaps[len(validSnaps)-1]
		wobi, top5, lvls := ComputeWOBI(latest.Bid, latest.Ask)
		res := OFIWOBIResult{
			WOBI:       wobi,
			Top5OBI:    top5,
			LevelsUsed: lvls,
			Degraded:   false,
			Source:     "orderbook_5l",
			Available:  wobi != nil || decaySum > 0,
		}
		if decaySum > 0 {
			res.RawOFI = floatPtr(decayedRaw/decaySum, 2)
		}
		if l1DecaySum > 0 {
			res.Level1OFI = floatPtr(decayedL1/l1DecaySum, 2)
		}
		if normDecaySum > 0 {
			res.OFI = floatPtr(clamp(decayedNorm/normDecaySum, -2.0, 2.0), 4)
		}
		return res
	}

	// 准备 1m K 线量价近似（CLV × Volume EWMA）
	approxOFI, approxRaw, approxWOBI, approxOK := approximateOFIWOBIFromBars(bars)

	// 情形 B：仅有 1 帧有效五档盘口 -> WOBI/Top5OBI 取真实盘口，OFI 降级为 1m 近似
	if len(validSnaps) == 1 {
		latest := validSnaps[0]
		wobi, top5, lvls := ComputeWOBI(latest.Bid, latest.Ask)
		res := OFIWOBIResult{
			WOBI:          wobi,
			Top5OBI:       top5,
			LevelsUsed:    lvls,
			Degraded:      true,
			Source:        "orderbook_single_plus_1m",
			DegradeReason: "single_snapshot_ofi_approximated_from_bars",
			Available:     wobi != nil || approxOK,
		}
		if approxOK {
			res.OFI = approxOFI
			res.RawOFI = approxRaw
		} else {
			res.DegradeReason = "single_snapshot_missing_ofi_history"
		}
		return res
	}

	// 情形 C：无有效 L2/五档盘口 -> 全量降级为 1m K 线量价近似
	if approxOK {
		return OFIWOBIResult{
			OFI:           approxOFI,
			RawOFI:        approxRaw,
			WOBI:          approxWOBI,
			Top5OBI:       approxWOBI,
			LevelsUsed:    0,
			Degraded:      true,
			Source:        "1m_bar_approx",
			DegradeReason: "no_l2_orderbook_using_1m_volume_price_approx",
			Available:     true,
		}
	}

	return OFIWOBIResult{
		Degraded:      true,
		Source:        "unavailable",
		DegradeReason: "no_orderbook_and_no_valid_bars",
		Available:     false,
	}
}

func approximateOFIWOBIFromBars(bars []Bar) (ofi *float64, raw *float64, wobi *float64, ok bool) {
	if len(bars) == 0 {
		return nil, nil, nil, false
	}
	// 取最近最多 20 根有效成交 K 线
	start := len(bars) - 20
	if start < 0 {
		start = 0
	}
	slice := bars[start:]
	var signedSum, volSum float64
	var shortSigned, shortVol float64
	const alpha = 0.25
	valid := 0
	for i, b := range slice {
		if b.Volume <= 0 || b.Close <= 0 {
			continue
		}
		valid++
		var clv float64
		if rng := b.High - b.Low; rng > priceEps {
			clv = clamp((2*b.Close-b.High-b.Low)/rng, -1, 1)
		} else if i > 0 && slice[i-1].Close > 0 {
			switch {
			case b.Close > slice[i-1].Close+priceEps:
				clv = 1
			case b.Close < slice[i-1].Close-priceEps:
				clv = -1
			}
		}
		w := math.Pow(1-alpha, float64(len(slice)-1-i))
		vol := float64(b.Volume)
		signedSum += w * clv * vol
		volSum += w * vol
		if i >= len(slice)-5 {
			sw := WOBIWeights[len(slice)-1-i]
			shortSigned += sw * clv * vol
			shortVol += sw * vol
		}
	}
	if valid == 0 || volSum <= 0 {
		return nil, nil, nil, false
	}
	ofiVal := clamp(signedSum/volSum, -1, 1)
	wobiVal := ofiVal
	if shortVol > 0 {
		wobiVal = clamp(shortSigned/shortVol, -1, 1)
	}
	return floatPtr(ofiVal, 4), floatPtr(signedSum, 2), floatPtr(wobiVal, 4), true
}

/* ==========================================================================
   2. Volume-Clock VPIN（毒性订单流概率与滚动分位排名）
   ========================================================================== */

// VPINConfig 控制成交量时钟 VPIN 参数。
type VPINConfig struct {
	BucketVolume  float64 // 单个成交量桶大小（股）；<=0 时按总成交量自动校准为约 50 桶
	WindowBuckets int     // 滚动计算 VPIN 的桶数（默认 20，常用 20..50）
	MinBuckets    int     // 最小有效桶数（默认 5），不足则 VPIN=nil
}

// VPINResult 封装成交量时钟 VPIN 与滚动历史分位。
type VPINResult struct {
	VPIN           *float64 `json:"vpin"`            // 当前毒性流概率 [0, 1]，样本不足为 nil
	PercentileRank *float64 `json:"percentile_rank"` // 当前 VPIN 在历史滚动序列中的百分位 [0, 100]，不足为 nil
	BucketVolume   *float64 `json:"bucket_volume"`   // 实际使用的桶容（股）
	BucketCount    int      `json:"bucket_count"`    // 已封口成交量桶总数
	WindowBuckets  int      `json:"window_buckets"`  // 滚动窗口桶数
	Series         []float64 `json:"series,omitempty"` // 滚动 VPIN 序列（用于诊断/前端曲线）
	Available      bool     `json:"available"`
	// SignedImbalance 是同一窗口内的净方向 [-1, 1]，正为主动买占优。VPIN 只度量失衡强度、不分方向，
	// 单边推升同样会把它顶到高位，要说「派发」必须看这个符号。
	SignedImbalance *float64 `json:"signed_imbalance"`
}

// vpinMinIndependent：滚动 VPIN 相邻值共用绝大部分桶，窗口内的点几乎不独立。
// 序列至少要覆盖这么多个互不重叠的窗口，分位才有意义。
const vpinMinIndependent = 3

func normalCDF(z float64) float64 {
	return 0.5 * (1.0 + math.Erf(z/math.Sqrt2))
}

// isIntradayBarSeries 判断 K 线序列是否为日内分钟线（存在同日多根或非零点交易时间）。
func isIntradayBarSeries(bars []Bar) bool {
	for i := 0; i < len(bars); i++ {
		if bars[i].Time.IsZero() {
			continue
		}
		d := bars[i].Time.In(tradecal.Shanghai())
		if d.Hour() != 0 || d.Minute() != 0 || d.Second() != 0 {
			return true
		}
		if i > 0 && !bars[i-1].Time.IsZero() && sameDay(bars[i-1].Time, bars[i].Time) {
			return true
		}
	}
	return false
}

// ComputeVPIN 基于 Bulk Volume Classification (BVC) 与等量成交量时钟计算 VPIN 及滚动百分位排名。
// 当有效成交量桶不足 MinBuckets 时返回 nil（严格遵循「没取到 != 0」）。
// 多日 1m 序列在跨交易日边界采用 Close - Open，避免隔夜跳空污染全局 sigma 与首分钟成交归属。
func ComputeVPIN(bars []Bar, cfg VPINConfig) VPINResult {
	window := cfg.WindowBuckets
	if window <= 0 {
		window = 20
	}
	minBuckets := cfg.MinBuckets
	if minBuckets <= 0 {
		minBuckets = 5
	}
	out := VPINResult{WindowBuckets: window}

	var valid []Bar
	var totalVol float64
	for _, b := range bars {
		if b.Volume > 0 && b.Close > 0 {
			valid = append(valid, b)
			totalVol += float64(b.Volume)
		}
	}
	if len(valid) < 2 || totalVol <= 0 {
		return out
	}
	intraday := isIntradayBarSeries(valid)

	// 1. 估计价格变动标准差 sigma（优先同日 close-to-close ΔP；跨交易日首根用 Close-Open 防隔夜跳空扭曲）
	diffs := make([]float64, 0, len(valid))
	var sumDiff, sumSq float64
	for i, b := range valid {
		var dp float64
		crossDay := i > 0 && intraday && !valid[i-1].Time.IsZero() && !b.Time.IsZero() && !sameDay(valid[i-1].Time, b.Time)
		if i == 0 || crossDay {
			if b.Open > 0 {
				dp = b.Close - b.Open
			}
		} else {
			dp = b.Close - valid[i-1].Close
		}
		diffs = append(diffs, dp)
		sumDiff += dp
		sumSq += dp * dp
	}
	mean := sumDiff / float64(len(diffs))
	variance := sumSq/float64(len(diffs)) - mean*mean
	if variance < 0 {
		variance = 0
	}
	sigma := math.Sqrt(variance)
	if sigma < 1e-8 {
		var rngSum float64
		for _, b := range valid {
			if b.High > b.Low {
				rngSum += b.High - b.Low
			}
		}
		if rngSum > 0 {
			sigma = (rngSum / float64(len(valid))) / (2 * math.Sqrt(math.Ln2))
		}
	}
	if sigma < 1e-8 {
		sigma = valid[len(valid)-1].Close * 0.001
		if sigma < 1e-6 {
			sigma = 0.01
		}
	}

	// 2. 自动校准桶容：目标 50 桶（至少保证能切出合理桶数）
	bucketVol := cfg.BucketVolume
	if bucketVol <= 0 {
		targetBuckets := math.Max(float64(window*2), 40)
		bucketVol = totalVol / targetBuckets
		if bucketVol < 1 {
			bucketVol = 1
		}
	}
	out.BucketVolume = floatPtr(bucketVol, 2)

	// 3. 按成交量时钟精确切片累积 BVC 买/卖量
	var imbalances, signed []float64
	var curBuy, curSell, curFill float64
	for i, b := range valid {
		rem := float64(b.Volume)
		z := diffs[i] / sigma
		buyProb := normalCDF(clamp(z, -6, 6))
		sellProb := 1.0 - buyProb

		for rem > 1e-9 {
			need := bucketVol - curFill
			take := math.Min(rem, need)
			curBuy += take * buyProb
			curSell += take * sellProb
			curFill += take
			rem -= take
			if curFill >= bucketVol-1e-9 {
				imbalances = append(imbalances, math.Abs(curBuy-curSell)/bucketVol)
				signed = append(signed, (curBuy-curSell)/bucketVol)
				curBuy, curSell, curFill = 0, 0, 0
			}
		}
	}
	out.BucketCount = len(imbalances)
	if len(imbalances) < minBuckets {
		return out
	}

	effWin := window
	if effWin > len(imbalances) {
		effWin = len(imbalances)
	}
	if effWin < minBuckets {
		effWin = minBuckets
	}

	// 4. 计算滚动 VPIN 序列
	series := make([]float64, 0, len(imbalances)-effWin+1)
	var runSum float64
	for i, imb := range imbalances {
		runSum += imb
		if i >= effWin {
			runSum -= imbalances[i-effWin]
		}
		if i >= effWin-1 {
			series = append(series, roundMicro(clamp(runSum/float64(effWin), 0, 1), 4))
		}
	}
	if len(series) == 0 {
		return out
	}
	latest := series[len(series)-1]
	out.VPIN = floatPtr(latest, 4)
	var net float64
	for _, v := range signed[len(signed)-effWin:] {
		net += v
	}
	out.SignedImbalance = floatPtr(net/float64(effWin), 4)
	out.Series = series
	out.Available = true

	// 5. 计算当前 VPIN 的经验累积分布百分位排名 [0, 100]。
	// 退化零方差分布（所有窗口值完全相同，如全平盘 VPIN=0.0000）无有效经验分位，保持 nil（「没取到 != 0」），
	// 避免把 0 毒性误报成 100% 分位触发假突破误警。
	// 桶数不足以覆盖 3 个互不重叠的窗口时也不给分位：随机游走下 40 桶、窗口 20 的序列有 23% 的时间落在 90 分位以上。
	if len(imbalances) < vpinMinIndependent*effWin {
		return out
	}
	rankSample := series
	targetVal := latest
	minV, maxV := rankSample[0], rankSample[0]
	for _, v := range rankSample[1:] {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	if maxV-minV >= 1e-9 {
		le := 0
		for _, v := range rankSample {
			if v <= targetVal+1e-12 {
				le++
			}
		}
		pct := float64(le) / float64(len(rankSample)) * 100.0
		out.PercentileRank = floatPtr(clamp(pct, 0, 100), 2)
	}
	return out
}

/* ==========================================================================
   3. 假突破微结构指纹（Fake-Breakout Microstructure Fingerprint）
   ========================================================================== */

// FakeBreakoutInput 是假突破微结构指纹的输入。
type FakeBreakoutInput struct {
	Bars                []Bar
	LookbackN           int      // 新高回看窗口（默认 20 根）
	Top5OBI             *float64 // Top-5 盘口失衡（< -0.25 视为买盘撤离/压单翻负）
	OFI                 *float64 // 可选多档 OFI
	CancelToTradeRatio  *float64 // 撤单/成交比（缺失保持 nil）
	CancelRatioBaseline *float64 // 撤单/成交比常态基线（默认 1.2）
	VPIN                *float64 // 可选 VPIN 绝对值 [0, 1]（提供时须 >= 0.30 方视为有效毒性流）
	VPINPercentile      *float64 // VPIN 滚动百分位 [0, 100]（> 90 视为毒性派发）
	VPINSigned          *float64 // VPIN 窗口净方向；提供且为正（主动买占优）时不算派发
	Degraded            bool     // 是否处于无 L2 降级模式
}

// FakeBreakoutSignal 是假突破微结构指纹输出。
type FakeBreakoutSignal struct {
	Detected           bool     `json:"detected"`
	Confidence         float64  `json:"confidence"` // [0, 1]
	Reasons            []string `json:"reasons"`
	NewHigh            bool     `json:"new_high"`
	Degraded           bool     `json:"degraded"`
	Top5OBI            *float64 `json:"top5_obi"`
	CancelToTradeRatio *float64 `json:"cancel_to_trade_ratio"`
	VPINPercentile     *float64 `json:"vpin_percentile"`
}

// visibleBidDrop 汇总上一帧各价位买单在这一帧减少的量，只看两帧都可见的价格区间。
func visibleBidDrop(prev, curr [][2]float64) float64 {
	now := map[int64]float64{}
	low, levels := math.Inf(1), 0
	for k := 0; k < 5; k++ {
		if p, v, ok := bookLevel(curr, k); ok {
			now[int64(math.Round(p*1000))] = v
			low = math.Min(low, p)
			levels++
		}
	}
	if levels < 5 {
		low = 0 // 买盘不足五档时整个买方都可见
	}
	var drop float64
	for k := 0; k < 5; k++ {
		p, v, ok := bookLevel(prev, k)
		if !ok || p < low-priceEps {
			continue
		}
		if d := v - now[int64(math.Round(p*1000))]; d > 0 {
			drop += d
		}
	}
	return drop
}

// EstimateCancelToTradeProxy 在缺少逐笔 L2 撤单流时，用连续盘口快照中未伴随等额成交的买盘骤减估算撤单/成交代理比。
// 按价位逐一比较，而不是比较五档总量：价格上移一档时最低一档只是移出视野，不是撤单。
// 若快照不足 2 帧或无成交，返回 nil（不编造 0）。
func EstimateCancelToTradeProxy(snaps []Snapshot) *float64 {
	if len(snaps) < 2 {
		return nil
	}
	var estCancel, traded float64
	pairs := 0
	for i := 1; i < len(snaps); i++ {
		prev, curr := snaps[i-1], snaps[i]
		_, pa := ParseAuctionBook(prev)
		_, ca := ParseAuctionBook(curr)
		if pa || ca || !hasValidBook(prev) || !hasValidBook(curr) || curr.Time.Sub(prev.Time) > ofiMaxFrameGap {
			continue
		}
		pairs++
		bidDrop := visibleBidDrop(prev.Bid, curr.Bid)
		dVol := float64(curr.Volume - prev.Volume)
		if dVol < 0 {
			dVol = 0
		}
		traded += dVol
		if bidDrop > dVol {
			estCancel += bidDrop - dVol
		}
	}
	if pairs == 0 || traded <= 0 {
		return nil
	}
	return floatPtr(estCancel/traded, 4)
}

// DetectFakeBreakout 检测 A 股假突破微结构指纹：
// 价格创 N 根新高 + Top-5 OBI 翻负（< -0.25）+ 撤单/成交比飙升 + VPIN > 90 分位。
func DetectFakeBreakout(in FakeBreakoutInput) FakeBreakoutSignal {
	sig := FakeBreakoutSignal{
		Reasons:            []string{},
		Degraded:           in.Degraded,
		Top5OBI:            in.Top5OBI,
		CancelToTradeRatio: in.CancelToTradeRatio,
		VPINPercentile:     in.VPINPercentile,
	}
	n := in.LookbackN
	if n <= 0 {
		n = 20
	}
	if len(in.Bars) < 3 {
		return sig
	}
	curr := in.Bars[len(in.Bars)-1]
	if curr.High <= 0 {
		return sig
	}
	start := len(in.Bars) - 1 - n
	if start < 0 {
		start = 0
	}
	prevMaxHigh := 0.0
	for i := start; i < len(in.Bars)-1; i++ {
		if in.Bars[i].High > prevMaxHigh {
			prevMaxHigh = in.Bars[i].High
		}
	}
	if prevMaxHigh <= 0 || curr.High <= prevMaxHigh+priceEps {
		return sig
	}
	sig.NewHigh = true

	obiFlipped := in.Top5OBI != nil && *in.Top5OBI < -0.25
	vpinAbsOK := in.VPIN == nil || *in.VPIN >= 0.30
	vpinSell := in.VPINSigned == nil || *in.VPINSigned < 0
	vpinToxic := in.VPINPercentile != nil && *in.VPINPercentile > 90.0 && vpinAbsOK && vpinSell

	baseline := 1.2
	if in.CancelRatioBaseline != nil && *in.CancelRatioBaseline > 0 {
		baseline = *in.CancelRatioBaseline
	}
	cancelThresh := math.Max(2.5, baseline*1.8)
	cancelSpiked := in.CancelToTradeRatio != nil && *in.CancelToTradeRatio >= cancelThresh

	ofiNegative := in.OFI != nil && *in.OFI < -0.15
	upperWick := false
	if rng := curr.High - curr.Low; rng > priceEps {
		wickRatio := (curr.High - math.Max(curr.Open, curr.Close)) / rng
		if wickRatio >= 0.45 {
			upperWick = true
		}
	}

	if obiFlipped {
		sig.Reasons = append(sig.Reasons, fmt.Sprintf("Top5 OBI翻负(%.2f < -0.25)，新高处买盘抽离", *in.Top5OBI))
	}
	if cancelSpiked {
		sig.Reasons = append(sig.Reasons, fmt.Sprintf("撤单成交比飙升(%.2f >= %.2f)，疑似诱多撤单", *in.CancelToTradeRatio, cancelThresh))
	}
	if vpinToxic {
		sig.Reasons = append(sig.Reasons, fmt.Sprintf("VPIN毒性订单流达%.1f分位(>90%%)，知情资金派发", *in.VPINPercentile))
	}
	if ofiNegative {
		sig.Reasons = append(sig.Reasons, fmt.Sprintf("多档OFI为负(%.2f)，主卖占优", *in.OFI))
	}
	if upperWick {
		sig.Reasons = append(sig.Reasons, "创出新高后留显著长上影回落")
	}

	// 核心判定：
	// 1. 完整三腿齐发（新高 + OBI<-0.25 + 撤单飙升 + VPIN>90%）-> 确定性假突破（高置信 0.80..0.99）
	// 2. 缺撤单流降级模式（CancelToTradeRatio==nil）且 OBI<-0.25 + VPIN>90% + (OFI负或长上影) -> 降级假突破（0.60..0.78）
	switch {
	case obiFlipped && cancelSpiked && vpinToxic:
		sig.Detected = true
		obiDepth := clamp((-*in.Top5OBI-0.25)/0.75, 0, 1)
		cancelDepth := clamp((*in.CancelToTradeRatio-cancelThresh)/cancelThresh, 0, 1)
		vpinDepth := clamp((*in.VPINPercentile-90.0)/10.0, 0, 1)
		conf := 0.80 + 0.07*obiDepth + 0.06*cancelDepth + 0.05*vpinDepth
		if upperWick || ofiNegative {
			conf += 0.01
		}
		sig.Confidence = roundMicro(clamp(conf, 0, 0.99), 4)
	case in.CancelToTradeRatio == nil && obiFlipped && vpinToxic && (ofiNegative || upperWick):
		sig.Detected = true
		sig.Degraded = true
		sig.Reasons = append(sig.Reasons, "缺少逐笔撤单比，基于OBI+VPIN+量价背离降级触发")
		obiDepth := clamp((-*in.Top5OBI-0.25)/0.75, 0, 1)
		vpinDepth := clamp((*in.VPINPercentile-90.0)/10.0, 0, 1)
		conf := 0.60 + 0.10*obiDepth + 0.08*vpinDepth
		sig.Confidence = roundMicro(clamp(conf, 0, 0.78), 4)
	default:
		// 未达触发门槛，仅计算参考警示强度
		hits := 0
		if obiFlipped {
			hits++
		}
		if cancelSpiked {
			hits++
		}
		if vpinToxic {
			hits++
		}
		sig.Confidence = roundMicro(float64(hits)*0.22, 4)
	}
	return sig
}

/* ==========================================================================
   4. EWMA-CUSUM 自适应漂移检测器 + BOCPD（贝叶斯在线变点检测）
   ========================================================================== */

// EWMACUSUMConfig 是自适应 EWMA-CUSUM 漂移检测器参数。
type EWMACUSUMConfig struct {
	Lambda    float64 // EWMA 遗忘因子（默认 0.15）
	SlackK    float64 // CUSUM 允许漂移松弛 k（默认 0.5）
	Threshold float64 // 告警阈值 h（默认 6.0）
	MinObs    int     // 最小观测数（默认 6）
}

// EWMACUSUMResult 是 EWMA-CUSUM 输出。
type EWMACUSUMResult struct {
	PosCUSUM      *float64 `json:"pos_cusum"`
	NegCUSUM      *float64 `json:"neg_cusum"`
	MaxCUSUM      *float64 `json:"max_cusum"`
	ZScore        *float64 `json:"z_score"`
	Threshold     float64  `json:"threshold"`
	DriftDetected bool     `json:"drift_detected"`
	Direction     string   `json:"direction"` // up / down / none
	Samples       int      `json:"samples"`
	Available     bool     `json:"available"`
}

// ComputeEWMACUSUM 对时间序列（如收益率序列）执行自适应均值/方差 EWMA-CUSUM 检测。
func ComputeEWMACUSUM(series []float64, cfg EWMACUSUMConfig) EWMACUSUMResult {
	lambda := cfg.Lambda
	if lambda <= 0 || lambda >= 1 {
		lambda = 0.15
	}
	k := cfg.SlackK
	if k <= 0 {
		k = 0.5
	}
	// h=4 对应的平均误报间隔约 170 个点，分钟线上等于平均每个交易日误报一次以上；
	// 加上方差用前 5 个点估计，实测 240 根独立噪声有 92% 会在某一刻报警。h 取 6 降到约 30%，2 倍标准差的漂移仍有 74% 在 30 根内检出、平均迟 6 根。
	h := cfg.Threshold
	if h <= 0 {
		h = 6.0
	}
	minObs := cfg.MinObs
	if minObs < 4 {
		minObs = 6
	}
	out := EWMACUSUMResult{Threshold: h, Direction: "none"}

	clean := make([]float64, 0, len(series))
	for _, v := range series {
		if isFinite(v) {
			clean = append(clean, v)
		}
	}
	out.Samples = len(clean)
	if len(clean) < minObs {
		return out
	}

	// 用前 warmup 点初始化基线均值与方差（防止首步除零）
	warmup := 30
	if warmup > len(clean)/2 {
		warmup = len(clean) / 2
	}
	if warmup < 3 {
		warmup = 3
	}
	var sum float64
	for i := 0; i < warmup; i++ {
		sum += clean[i]
	}
	mu := sum / float64(warmup)
	var sq float64
	for i := 0; i < warmup; i++ {
		d := clean[i] - mu
		sq += d * d
	}
	ewmaVar := sq / float64(warmup)
	if ewmaVar < 1e-10 {
		ewmaVar = 1e-10
	}

	var sPos, sNeg, lastZ float64
	for i := warmup; i < len(clean); i++ {
		x := clean[i]
		std := math.Sqrt(ewmaVar)
		z := clamp((x-mu)/std, -10, 10)
		lastZ = z
		sPos = math.Max(0, sPos+z-k)
		sNeg = math.Max(0, sNeg-z-k)

		// 仅在未大幅突破时缓慢跟踪基线，避免漂移瞬间被均值吞噬
		effLambda := lambda
		if math.Abs(z) > 2.5 {
			effLambda = lambda * 0.25
		}
		diff := x - mu
		mu = (1-effLambda)*mu + effLambda*x
		ewmaVar = math.Max(1e-10, (1-effLambda)*ewmaVar+effLambda*diff*diff)
	}

	maxC := math.Max(sPos, sNeg)
	out.PosCUSUM = floatPtr(sPos, 4)
	out.NegCUSUM = floatPtr(sNeg, 4)
	out.MaxCUSUM = floatPtr(maxC, 4)
	out.ZScore = floatPtr(lastZ, 4)
	out.Available = true
	if maxC >= h {
		out.DriftDetected = true
		if sPos >= sNeg {
			out.Direction = "up"
		} else {
			out.Direction = "down"
		}
	}
	return out
}

// BOCPDConfig 控制 Adams & MacKay (2007) 贝叶斯在线变点检测器参数。
type BOCPDConfig struct {
	HazardLambda float64 // 期望稳态持续长度 λ，恒定危险率 H = 1/λ（默认 30）
	PriorMu      float64 // NIG 先验均值 μ0（默认由前段样本估计）
	PriorKappa   float64 // NIG 先验精度权重 κ0（默认 0.5）
	PriorAlpha   float64 // NIG 先验形状 α0（默认 1.0）
	PriorBeta    float64 // NIG 先验尺度 β0（<=0 时自动从前段样本方差校准）
	AutoPrior    bool    // true（默认）时按前段样本自动标定 μ0 / β0
	MaxRunLength int     // 截断最大 run length（默认 200）
	RecentWindow int     // 连续变点概率聚合近端窗口 r <= RecentWindow（默认 2）
	MinObs       int     // 最少观测数（默认 6）
}

// BOCPDResult 封装贝叶斯在线变点检测输出。
type BOCPDResult struct {
	ChangePointProb   *float64  `json:"change_point_prob"`   // 连续近期变点后验 P(1 <= r_t <= K | x_{1:t}) ∈ [0, 1]
	InstantCPProb     *float64  `json:"instant_cp_prob"`     // 数据驱动的 1 步变点后验 P(r_t = 1 | x_{1:t}) ∈ [0, 1]
	MAPRunLength      *int      `json:"map_run_length"`      // 后验最大概率游程长度
	ExpectedRunLength *float64  `json:"expected_run_length"` // 期望游程长度 E[r_t | x_{1:t}]
	ProbSeries        []float64 `json:"prob_series,omitempty"`
	Samples           int       `json:"samples"`
	Available         bool      `json:"available"`
}

func logStudentTPDF(x, mu, kappa, alpha, beta float64) float64 {
	nu := 2.0 * alpha
	scale2 := beta * (kappa + 1.0) / (alpha * kappa)
	if scale2 < 1e-12 {
		scale2 = 1e-12
	}
	lg1, _ := math.Lgamma(0.5 * (nu + 1.0))
	lg2, _ := math.Lgamma(0.5 * nu)
	diff := x - mu
	return lg1 - lg2 - 0.5*math.Log(math.Pi*nu*scale2) - 0.5*(nu+1.0)*math.Log(1.0+(diff*diff)/(nu*scale2))
}

// ComputeBOCPD 实现共轭 Normal-Inverse-Gamma (Student-t 预测) 的精确贝叶斯在线变点检测。
// 严格因果无未来函数：先验仅由前段固定预热前缀标定；截断尾部概率质量折叠回 maxRun 桶防止 201 根幻影尖峰；
// 返回数据驱动的 1 步变点后验 InstantCPProb = P(r_t=1|x_{1:t}) 与近期变点后验 ChangePointProb = P(1<=r_t<=K|x_{1:t}) ∈ [0, 1]。
func ComputeBOCPD(series []float64, cfg BOCPDConfig) BOCPDResult {
	hazardLambda := cfg.HazardLambda
	if hazardLambda <= 1 {
		hazardLambda = 30.0
	}
	hazard := 1.0 / hazardLambda
	kappa0 := cfg.PriorKappa
	if kappa0 <= 0 {
		kappa0 = 0.5
	}
	alpha0 := cfg.PriorAlpha
	if alpha0 <= 0 {
		alpha0 = 1.0
	}
	maxRun := cfg.MaxRunLength
	if maxRun <= 0 {
		maxRun = 300
	}
	recentK := cfg.RecentWindow
	if recentK <= 0 {
		recentK = 3
	}
	minObs := cfg.MinObs
	if minObs < 4 {
		minObs = 6
	}

	clean := make([]float64, 0, len(series))
	for _, v := range series {
		if isFinite(v) {
			clean = append(clean, v)
		}
	}
	out := BOCPDResult{Samples: len(clean)}
	if len(clean) < minObs {
		return out
	}

	// 严格因果先验标定：仅查看最前段固定前缀 clean[:initN]，绝不窥探未来样本
	mu0 := cfg.PriorMu
	beta0 := cfg.PriorBeta
	autoPrior := cfg.AutoPrior || beta0 <= 0
	if autoPrior {
		initN := minInt(8, minObs)
		if initN > len(clean) {
			initN = len(clean)
		}
		var sum float64
		for i := 0; i < initN; i++ {
			sum += clean[i]
		}
		if cfg.PriorMu == 0 {
			mu0 = sum / float64(initN)
		}
		var sq float64
		for i := 0; i < initN; i++ {
			d := clean[i] - mu0
			sq += d * d
		}
		v0 := sq / float64(initN)
		if v0 < 1e-8 {
			// 纯因果下界（约 0.01% 收益波动地板），绝不回看未来样本
			v0 = 1e-8
		}
		if beta0 <= 0 {
			beta0 = alpha0 * v0
		}
	}
	if beta0 < 1e-10 {
		beta0 = 1e-10
	}

	// 运行时状态：runProbs[r] = P(r_t = r | x_{1:t})
	runProbs := []float64{1.0}
	mus := []float64{mu0}
	kappas := []float64{kappa0}
	alphas := []float64{alpha0}
	betas := []float64{beta0}

	probSeries := make([]float64, 0, len(clean))
	var lastInstant float64

	for _, x := range clean {
		n := len(runProbs)
		logPred := make([]float64, n)
		maxLog := math.Inf(-1)
		for r := 0; r < n; r++ {
			lp := logStudentTPDF(x, mus[r], kappas[r], alphas[r], betas[r])
			logPred[r] = lp
			if lp > maxLog {
				maxLog = lp
			}
		}

		nextLen := n + 1
		if nextLen > maxRun+1 {
			nextLen = maxRun + 1
		}
		nextProbs := make([]float64, nextLen)
		var cpMass float64
		var tailGrowW, tailStayW float64
		for r := 0; r < n; r++ {
			lik := math.Exp(logPred[r] - maxLog)
			joint := runProbs[r] * lik
			cpMass += joint * hazard
			surv := joint * (1.0 - hazard)
			if r+1 < nextLen {
				nextProbs[r+1] += surv
				if r+1 == maxRun {
					tailGrowW = surv
				}
			} else {
				// 尾部游程存活概率质量折叠并入 maxRun 桶，严防在 bar maxRun+1 处丢失存活质量制造幻影变点尖峰
				nextProbs[maxRun] += surv
				tailStayW += surv
			}
		}
		nextProbs[0] = cpMass

		var total float64
		for _, p := range nextProbs {
			total += p
		}
		if total <= 0 || !isFinite(total) {
			nextProbs = make([]float64, nextLen)
			nextProbs[0] = 1.0
		} else {
			for i := range nextProbs {
				nextProbs[i] /= total
			}
		}

		// 更新 NIG 共轭充分统计量（含尾部 maxRun 桶加权矩融合）
		nextMus := make([]float64, nextLen)
		nextKappas := make([]float64, nextLen)
		nextAlphas := make([]float64, nextLen)
		nextBetas := make([]float64, nextLen)
		nextMus[0], nextKappas[0], nextAlphas[0], nextBetas[0] = mu0, kappa0, alpha0, beta0

		updateNIG := func(mu, kappa, alpha, beta float64) (float64, float64, float64, float64) {
			kNew := kappa + 1.0
			diff := x - mu
			return (kappa*mu + x) / kNew, kNew, alpha + 0.5, beta + (kappa*diff*diff)/(2.0*kNew)
		}

		for r := 0; r < n && r+1 < nextLen; r++ {
			nextMus[r+1], nextKappas[r+1], nextAlphas[r+1], nextBetas[r+1] = updateNIG(mus[r], kappas[r], alphas[r], betas[r])
		}
		if n > maxRun && tailStayW > 0 {
			sMu, sK, sA, sB := updateNIG(mus[maxRun], kappas[maxRun], alphas[maxRun], betas[maxRun])
			wSum := tailGrowW + tailStayW
			if wSum > 0 && tailGrowW > 0 {
				w1, w2 := tailGrowW/wSum, tailStayW/wSum
				nextMus[maxRun] = w1*nextMus[maxRun] + w2*sMu
				nextKappas[maxRun] = w1*nextKappas[maxRun] + w2*sK
				nextAlphas[maxRun] = w1*nextAlphas[maxRun] + w2*sA
				nextBetas[maxRun] = w1*nextBetas[maxRun] + w2*sB
			} else {
				nextMus[maxRun], nextKappas[maxRun], nextAlphas[maxRun], nextBetas[maxRun] = sMu, sK, sA, sB
			}
		}

		runProbs = nextProbs
		mus, kappas, alphas, betas = nextMus, nextKappas, nextAlphas, nextBetas

		// 恒定危险率下 P(r_t=0|x_{1:t}) ≡ H（无数据信息量），
		// 数据驱动的 1 步变点后验是 P(r_t=1|x_{1:t})（即 x_t 为新体制第 1 根的概率）。
		if len(runProbs) > 1 {
			lastInstant = runProbs[1]
		} else {
			lastInstant = 0
		}
		var pcp float64
		for r := 1; r <= recentK && r < len(runProbs); r++ {
			pcp += runProbs[r]
		}
		probSeries = append(probSeries, roundMicro(clamp(pcp, 0, 1), 4))
	}

	mapR := 0
	mapP := -1.0
	var expR float64
	for r, p := range runProbs {
		expR += float64(r) * p
		if p > mapP {
			mapP = p
			mapR = r
		}
	}
	finalPCP := probSeries[len(probSeries)-1]
	out.ChangePointProb = floatPtr(finalPCP, 4)
	out.InstantCPProb = floatPtr(clamp(lastInstant, 0, 1), 4)
	out.MAPRunLength = &mapR
	out.ExpectedRunLength = floatPtr(expR, 2)
	out.ProbSeries = probSeries
	out.Available = true
	return out
}

// TimedReturn 是带精确时间戳的对数收益率点，用于严格按时间戳内连接对齐传递熵序列。
type TimedReturn struct {
	Time  time.Time
	Value float64
}

// LogReturnsFromBars 从 K 线收盘价提取对数收益率序列。
// 对多日日内分钟线（如跨多日 1m），在跨交易日首根采用 log(Close/Open) 防止隔夜跳空制造虚假变点。
func LogReturnsFromBars(bars []Bar) []float64 {
	timed := TimedLogReturnsFromBars(bars)
	if len(timed) == 0 {
		return nil
	}
	out := make([]float64, len(timed))
	for i, pt := range timed {
		out[i] = pt.Value
	}
	return out
}

// TimedLogReturnsFromBars 提取带时间戳的对数收益率序列，保持日内跨日连续性保护。
func TimedLogReturnsFromBars(bars []Bar) []TimedReturn {
	if len(bars) < 2 {
		return nil
	}
	intraday := isIntradayBarSeries(bars)
	out := make([]TimedReturn, 0, len(bars)-1)
	for i := 1; i < len(bars); i++ {
		prev, curr := bars[i-1], bars[i]
		if curr.Close <= 0 {
			continue
		}
		crossDay := intraday && !prev.Time.IsZero() && !curr.Time.IsZero() && !sameDay(prev.Time, curr.Time)
		var base float64
		if crossDay {
			if curr.Open > 0 {
				base = curr.Open
			} else {
				continue
			}
		} else {
			if prev.Close > 0 {
				base = prev.Close
			} else {
				continue
			}
		}
		val := math.Log(curr.Close / base)
		if isFinite(val) {
			ts := curr.Time
			if !intraday && !ts.IsZero() {
				ts = DateOf(ts)
			}
			out = append(out, TimedReturn{Time: ts, Value: val})
		}
	}
	return out
}

/* ==========================================================================
   5. 集合竞价微结构分析器（09:15–09:25 博弈与预期差分类）
   ========================================================================== */

// CallAuctionMicroInput 是单只股票 09:15–09:25 集合竞价微结构分析输入。
type CallAuctionMicroInput struct {
	Symbol          string
	Name            string
	PreClose        float64
	UpLimit         float64
	LimitRatio      float64  // 板块涨跌停幅度（0.05/0.10/0.20/0.30）；<=0 时由 UpLimit/PreClose 反推或默认 0.10
	PrevPhase       Phase    // 昨日收盘情绪周期（ICE/FADE 折价、HOT 溢价；空值表示中性）
	PrevAmount      float64  // 昨日全天成交额（元）；<=0 表示缺失
	PrevSealType    string   // one_word / t_board / early_seal / rotational_seal / tail_seal / broken_seal / none
	PrevTurnover    *float64 // 昨日换手率（%）；nil 表示缺失
	PrevConsecutive int      // 昨日连板数
	PrevOpenCount   int      // 昨日开板次数（用于弱转强前日分歧强弱评估）

	// 09:15–09:25 有序盘口快照序列（可选；若缺失则仅能基于 OpenSnapshot 或汇总因子降级计算）
	Snapshots    []Snapshot
	OpenSnapshot *Snapshot // 09:25 撮合结果快照（可为空）

	// 可选的已持久化 09:25 竞价因子回退输入（当原始逐帧快照未留存时使用）
	AuctionPct                     *float64
	AuctionAmount                  *float64
	AuctionTurnover                *float64
	AuctionVolRatio                *float64
	AuctionUnmatched               *float64
	PersistedWithdrawTrapRatio     *float64
	PersistedBidDepthWithdrawRatio *float64
	PersistedAskWithdrawRatio      *float64
	PersistedIndicativeGapDrop     *float64
	PersistedRampSlope             *float64
}

// CallAuctionAnalysis 是集合竞价微结构分析结果。所有缺失派生值保持 nil。
type CallAuctionAnalysis struct {
	Symbol                string    `json:"symbol"`
	Name                  string    `json:"name"`
	Classification        string    `json:"classification"`                    // SuperExpectedWeakToStrong / UnderperformingTrap / FakeSpoofTrap / Normal
	TodayGap              *float64  `json:"today_gap"`                         // 今日竞价涨跌幅（%）
	ExpectedGap           *float64  `json:"expected_gap"`                      // 市场共识预期开盘幅度（%）
	GapSurprise           *float64  `json:"gap_surprise"`                      // today_gap - expected_gap（百分点）
	WithdrawTrapRatio     *float64  `json:"withdraw_trap_ratio"`               // 09:15-09:20 峰值买一 vs 09:20:01+ 留存买一撤单率 [0,1]
	BidDepthWithdrawRatio *float64  `json:"bid_depth_withdraw_ratio,omitempty"` // 09:15-09:20 五档加权买盘峰值 vs 09:20:01+ 留存撤单率 [0,1]
	AskWithdrawRatio      *float64  `json:"ask_withdraw_ratio,omitempty"`      // 09:15-09:20 峰值卖一压单 vs 09:20:01+ 留存卖一撤单率 [0,1]（假压单洗盘识别）
	IndicativeGapDrop     *float64  `json:"indicative_gap_drop,omitempty"`     // 09:15-09:19:59 最高虚拟涨幅 - 09:20:01+ 留存虚拟涨幅（百分点）
	RampSlope             *float64  `json:"ramp_slope"`                        // 09:20->09:25 价格轨迹斜率（%/分钟）
	ExplosionRatio        *float64  `json:"explosion_ratio"`                   // 09:25 竞价成交额 / 昨日全天成交额
	WeakToStrongScore     *float64  `json:"weak_to_strong_score,omitempty"`    // 弱转强综合评分 [0, 100]，缺口缺失时为 nil
	LimitRatio            float64   `json:"limit_ratio,omitempty"`             // 生效的板块涨跌停幅度（0.05/0.10/0.20/0.30）
	AuctionAmount         *float64  `json:"auction_amount"`                    // 09:25 竞价成交额（元）
	AuctionTurnover       *float64  `json:"auction_turnover"`                  // 竞价换手率（%）
	AuctionVolRatio       *float64  `json:"auction_vol_ratio"`                 // 竞价量比
	AuctionUnmatched      *float64  `json:"auction_unmatched"`                 // 09:20-09:25 末帧未匹配量差（买一-卖一）
	PrevSealType          string    `json:"prev_seal_type"`
	PrevConsecutive       int       `json:"prev_consecutive"`
	PrevTurnover          *float64  `json:"prev_turnover"`
	LimitUp               bool      `json:"limit_up"`
	TrapFlags             []string  `json:"trap_flags"`
	Reasons               []string  `json:"reasons"`
	Degraded              bool      `json:"degraded"` // 缺少 09:15-09:25 逐帧快照且无持久化微结构因子时为 true
	AsOf                  time.Time `json:"as_of"`
}

// resolveCallAuctionLimitRatio 推断板块涨跌停幅度（0.05/0.10/0.20/0.30），无法判断时默认 0.10。
func resolveCallAuctionLimitRatio(explicit, preClose, upLimit float64) float64 {
	if explicit > 0 && isFinite(explicit) {
		return explicit
	}
	if preClose > 0 && upLimit > preClose {
		raw := (upLimit - preClose) / preClose
		switch {
		case raw >= 0.25:
			return 0.30
		case raw >= 0.15:
			return 0.20
		case raw <= 0.07:
			return 0.05
		}
	}
	return 0.10
}

// ExpectedCallAuctionGap 计算基于昨日封板形态、换手率与连板高度的次日竞价共识预期涨幅（%，10% 主板默认口径）。
// 如需按创业板 20%、北交所 30% 与前日情绪阶段缩放，请使用 ExpectedCallAuctionGapBoard。
func ExpectedCallAuctionGap(prevSealType string, prevTurnover *float64, prevConsecutive int) (float64, bool) {
	return ExpectedCallAuctionGapBoard(prevSealType, prevTurnover, prevConsecutive, 0.10, "")
}

// ExpectedCallAuctionGapBoard 计算板块幅度与前日情绪周期感知的次日竞价共识预期涨幅（%）。
// limitRatio 为板块涨跌停比例（0.05/0.10/0.20/0.30，<=0 默认 0.10）；prevPhase 为前日收盘情绪（ICE/FADE 折价、HOT 溢价）。
func ExpectedCallAuctionGapBoard(prevSealType string, prevTurnover *float64, prevConsecutive int, limitRatio float64, prevPhase Phase) (float64, bool) {
	seal := strings.ToLower(strings.TrimSpace(prevSealType))
	if seal == "unknown" {
		return 0, false
	}
	if seal == "" {
		if prevConsecutive > 0 {
			seal = SealTypeRotationalSeal
		} else {
			seal = SealTypeNone
		}
	}
	if limitRatio <= 0 || !isFinite(limitRatio) {
		limitRatio = 0.10
	}
	if prevTurnover != nil && !isFinite(*prevTurnover) {
		prevTurnover = nil
	}
	scale := limitRatio / 0.10

	var base float64
	switch seal {
	case SealTypeOneWord:
		base = 8.0
		if prevTurnover != nil {
			switch {
			case *prevTurnover < 2.0:
				base = 8.5
			case *prevTurnover > 8.0:
				base = 7.0
			}
		}
	case SealTypeTBoard:
		base = 6.0
		if prevTurnover != nil && *prevTurnover > 15.0 {
			base = 5.0
		}
	case SealTypeEarlySeal:
		base = 4.5
		if prevTurnover != nil {
			if *prevTurnover < 8.0 {
				base = 5.2
			} else if *prevTurnover > 25.0 {
				base = 3.5
			}
		}
	case SealTypeRotationalSeal:
		base = 2.5
		if prevTurnover != nil {
			if *prevTurnover > 25.0 {
				base = 1.2
			} else if *prevTurnover > 15.0 {
				base = 1.8
			}
		}
	case SealTypeTailSeal:
		// 14:00 后尾盘偷袭板次日溢价显著低于换手板，高换手尾盘板常被核按钮折价
		base = 0.5
		if prevTurnover != nil && *prevTurnover > 25.0 {
			base = -0.5
		}
	case SealTypeBrokenSeal:
		base = -2.0
		if prevTurnover != nil && *prevTurnover > 25.0 {
			base = -3.0
		}
	case SealTypeNone:
		base = 0.0
	default:
		return 0, false
	}
	if seal != SealTypeNone && seal != SealTypeBrokenSeal && seal != SealTypeTailSeal && prevConsecutive >= 2 {
		bonus := 0.30 * float64(minInt(prevConsecutive-1, 4))
		base += bonus
	}

	// 按板块涨跌停幅度（10%/20%/30%/5%ST）线性缩放共识预期涨幅
	base *= scale

	// 前日情绪阶段溢价/折价调节（仅对前日涨停/炸板博弈标的生效）
	if seal != SealTypeNone {
		switch prevPhase {
		case PhaseIce:
			base -= 1.5 * scale
		case PhaseFade:
			base -= 1.0 * scale
		case PhaseHot:
			if seal != SealTypeBrokenSeal {
				base += 0.8 * scale
			}
		}
	}

	maxPct := limitRatio * 100.0
	base = clamp(base, -maxPct, maxPct)
	return roundMicro(base, 2), true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func shanghaiSecOfDay(t time.Time) int {
	d := t.In(tradecal.Shanghai())
	return d.Hour()*3600 + d.Minute()*60 + d.Second()
}

func snapshotPrice(s Snapshot) float64 {
	// 竞价帧以虚拟参考价为准，此时的 Last 可能还是昨收。
	if b, ok := ParseAuctionBook(s); ok {
		return b.Price
	}
	if s.Open > 0 {
		return s.Open
	}
	if s.Last > 0 {
		return s.Last
	}
	bp, _ := s.Bid1()
	if bp > 0 {
		return bp
	}
	ap, _ := s.Ask1()
	return ap
}

func snapshotBid1Notional(s Snapshot) float64 {
	p, v := s.Bid1()
	if p <= 0 || v <= 0 {
		return 0
	}
	return p * float64(v)
}

func snapshotAsk1Notional(s Snapshot) float64 {
	p, v := s.Ask1()
	if p <= 0 || v <= 0 {
		return 0
	}
	return p * float64(v)
}

// snapshotWeightedBidNotional 计算五档加权买盘委买额（采用 WOBIWeights 衰减权重），
// 同时捕捉买一与买二~五深度诱多挂单撤离；无有效档位返回 0。
func snapshotWeightedBidNotional(s Snapshot) (weighted float64, hasDepth bool) {
	var sumW float64
	for k := 0; k < len(WOBIWeights) && k < len(s.Bid); k++ {
		p, v, ok := bookLevel(s.Bid, k)
		if !ok {
			continue
		}
		if k > 0 {
			hasDepth = true
		}
		weighted += WOBIWeights[k] * p * v
		sumW += WOBIWeights[k]
	}
	if sumW <= 0 {
		return 0, false
	}
	return weighted / sumW, hasDepth
}

// AnalyzeCallAuction 执行 09:15–09:25 集合竞价微结构博弈分析、多档撤单陷阱检测、弱转强评分与四分类识别。
func AnalyzeCallAuction(in CallAuctionMicroInput) CallAuctionAnalysis {
	seal := strings.ToLower(strings.TrimSpace(in.PrevSealType))
	if seal == "" {
		if in.PrevConsecutive > 0 {
			seal = SealTypeRotationalSeal
		} else {
			seal = SealTypeNone
		}
	}
	out := CallAuctionAnalysis{
		Symbol:           in.Symbol,
		Name:             in.Name,
		Classification:   AuctionNormal,
		PrevSealType:     seal,
		PrevConsecutive:  in.PrevConsecutive,
		PrevTurnover:     sanitizeFinitePtr(in.PrevTurnover),
		AuctionTurnover:  sanitizeFinitePtr(in.AuctionTurnover),
		AuctionVolRatio:  sanitizeFinitePtr(in.AuctionVolRatio),
		AuctionUnmatched: sanitizeFinitePtr(in.AuctionUnmatched),
		TrapFlags:        []string{},
		Reasons:          []string{},
	}

	// 按时间排序快照副本，避免修改调用方切片
	snaps := make([]Snapshot, len(in.Snapshots))
	copy(snaps, in.Snapshots)
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].Time.Before(snaps[j].Time) })

	// 1. 计算多档 WithdrawTrapRatio / AskWithdrawRatio / IndicativeGapDrop
	// 严格锚点选择：优先 [09:20:01, 09:20:30] 内距 09:20:05 最近帧，防止 09:20:00 未落稳旧帧覆盖 09:20:05+ 真实留存；
	// 仅当 [09:20:01, 09:20:30] 无帧时才回退至 09:20:00 帧。
	const (
		sec091500 = 9*3600 + 15*60
		sec092000 = 9*3600 + 20*60
		sec092001 = 9*3600 + 20*60 + 1
		sec092005 = 9*3600 + 20*60 + 5
		sec092030 = 9*3600 + 20*60 + 30
		sec092505 = 9*3600 + 25*60 + 5
	)
	var peakBid1, peakBidWeighted, peakAsk1 float64
	hasPre920Bid, hasPre920Depth, hasPre920Ask := false, false, false
	peakPre920Pct := math.Inf(-1)
	hasPre920Pct := false

	var retainedSnap *Snapshot
	var fallback92000 *Snapshot
	bestDist92005 := int(1 << 30)

	var rampPts []auctionRampPoint
	var lastPreMatch *Snapshot
	var latestSnap *Snapshot

	// 今天的昨收以行情为准：调用方给的常是昨日收盘价，除权除息日两者不同，10 送 10 会算出 −47% 的缺口。
	preClose := in.PreClose
	if in.OpenSnapshot != nil && in.OpenSnapshot.PreClose > 0 {
		preClose = in.OpenSnapshot.PreClose
	} else {
		for i := len(snaps) - 1; i >= 0; i-- {
			if snaps[i].PreClose > 0 {
				preClose = snaps[i].PreClose
				break
			}
		}
	}
	if preClose > 0 && in.PreClose > 0 && in.UpLimit > 0 && math.Abs(preClose-in.PreClose) >= 0.005 {
		// 涨停价随昨收一起重算；取不到幅度时不判涨停。
		if r := resolveCallAuctionLimitRatio(in.LimitRatio, in.PreClose, in.UpLimit); r > 0 {
			in.UpLimit, _ = ashare.Limit(preClose, r)
		}
	}
	for i := range snaps {
		s := snaps[i]
		if preClose <= 0 && s.PreClose > 0 {
			preClose = s.PreClose
		}
		if latestSnap == nil || !s.Time.Before(latestSnap.Time) {
			cp := s
			latestSnap = &cp
		}
		sec := shanghaiSecOfDay(s.Time)
		if sec >= sec091500 && sec < sec092000 {
			if n := snapshotBid1Notional(s); n > 0 {
				hasPre920Bid = true
				if n > peakBid1 {
					peakBid1 = n
				}
			}
			if wn, hasDepth := snapshotWeightedBidNotional(s); wn > 0 {
				if hasDepth {
					hasPre920Depth = true
				}
				if wn > peakBidWeighted {
					peakBidWeighted = wn
				}
			}
			if an := snapshotAsk1Notional(s); an > 0 {
				hasPre920Ask = true
				if an > peakAsk1 {
					peakAsk1 = an
				}
			}
			if px := snapshotPrice(s); px > 0 && preClose > 0 {
				pct := (px - preClose) / preClose * 100.0
				if pct > peakPre920Pct {
					peakPre920Pct = pct
					hasPre920Pct = true
				}
			}
		}
		if sec == sec092000 && fallback92000 == nil {
			cp := s
			fallback92000 = &cp
		}
		if sec >= sec092001 && sec <= sec092030 {
			dist := sec - sec092005
			if dist < 0 {
				dist = -dist
			}
			if retainedSnap == nil || dist < bestDist92005 {
				cp := s
				retainedSnap = &cp
				bestDist92005 = dist
			}
		}
		if sec >= sec092000 && sec <= sec092505 {
			if px := snapshotPrice(s); px > 0 && preClose > 0 {
				pct := (px - preClose) / preClose * 100.0
				rampPts = append(rampPts, auctionRampPoint{
					min: float64(sec-sec092000) / 60.0,
					pct: pct,
				})
			}
			if sec < 9*3600+25*60 {
				cp := s
				lastPreMatch = &cp
			}
		}
	}
	if retainedSnap == nil {
		retainedSnap = fallback92000
	}

	if hasPre920Bid && peakBid1 > 0 && retainedSnap != nil {
		retained := snapshotBid1Notional(*retainedSnap)
		ratio := clamp((peakBid1-retained)/peakBid1, 0, 1)
		out.WithdrawTrapRatio = floatPtr(ratio, 4)
	}
	if (hasPre920Depth || hasPre920Bid) && peakBidWeighted > 0 && retainedSnap != nil {
		retW, _ := snapshotWeightedBidNotional(*retainedSnap)
		ratio := clamp((peakBidWeighted-retW)/peakBidWeighted, 0, 1)
		out.BidDepthWithdrawRatio = floatPtr(ratio, 4)
	}
	if hasPre920Ask && peakAsk1 > 0 && retainedSnap != nil {
		retAsk := snapshotAsk1Notional(*retainedSnap)
		ratio := clamp((peakAsk1-retAsk)/peakAsk1, 0, 1)
		out.AskWithdrawRatio = floatPtr(ratio, 4)
	}
	// 标准竞价盘口（买一价 = 卖一价）有明确的匹配量与未匹配量，用需求/供给曲线口径替换上面的买一量口径。
	if retainedSnap != nil {
		var before []Snapshot
		for _, s := range snaps {
			if sec := shanghaiSecOfDay(s.Time); sec >= sec091500 && sec < sec092000 {
				before = append(before, s)
			}
		}
		if bid, ask := auctionWithdrawal(before, *retainedSnap); bid != nil {
			out.WithdrawTrapRatio, out.BidDepthWithdrawRatio, out.AskWithdrawRatio = bid, nil, ask
		}
	}
	if hasPre920Pct && retainedSnap != nil && preClose > 0 {
		if retPx := snapshotPrice(*retainedSnap); retPx > 0 {
			retPct := (retPx - preClose) / preClose * 100.0
			out.IndicativeGapDrop = floatPtr(peakPre920Pct-retPct, 2)
		}
	}

	// 持久化微结构因子回退（历史查询无原始 09:15-09:25 帧时免退化）
	if out.WithdrawTrapRatio == nil && in.PersistedWithdrawTrapRatio != nil {
		out.WithdrawTrapRatio = floatPtr(clamp(*in.PersistedWithdrawTrapRatio, 0, 1), 4)
	}
	if out.BidDepthWithdrawRatio == nil && in.PersistedBidDepthWithdrawRatio != nil {
		out.BidDepthWithdrawRatio = floatPtr(clamp(*in.PersistedBidDepthWithdrawRatio, 0, 1), 4)
	}
	if out.AskWithdrawRatio == nil && in.PersistedAskWithdrawRatio != nil {
		out.AskWithdrawRatio = floatPtr(clamp(*in.PersistedAskWithdrawRatio, 0, 1), 4)
	}
	if out.IndicativeGapDrop == nil && in.PersistedIndicativeGapDrop != nil {
		out.IndicativeGapDrop = floatPtr(*in.PersistedIndicativeGapDrop, 2)
	}

	// 2. 计算 RampSlope（09:20 -> 09:25 价格斜率，单位 %/min）
	if len(rampPts) >= 2 {
		if slope, ok := olsSlope(rampPts); ok {
			out.RampSlope = floatPtr(slope, 4)
		}
	}
	if out.RampSlope == nil && in.PersistedRampSlope != nil {
		out.RampSlope = floatPtr(*in.PersistedRampSlope, 4)
	}
	if out.WithdrawTrapRatio == nil || out.RampSlope == nil {
		out.Degraded = true
	}

	// 3. 确定 09:25 撮合结果（价格、成交额、涨跌幅、未匹配量、涨停）
	openSnap := in.OpenSnapshot
	if openSnap == nil {
		openSnap = latestSnap
	}
	if openSnap != nil {
		out.AsOf = openSnap.Time
		if preClose <= 0 && openSnap.PreClose > 0 {
			preClose = openSnap.PreClose
		}
		if px := snapshotPrice(*openSnap); px > 0 && preClose > 0 {
			out.TodayGap = floatPtr((px-preClose)/preClose*100.0, 2)
			if in.UpLimit > 0 && px >= in.UpLimit-priceEps {
				out.LimitUp = true
			}
		}
		if openSnap.Amount > 0 {
			out.AuctionAmount = floatPtr(openSnap.Amount, 2)
		}
	}
	if out.TodayGap == nil && in.AuctionPct != nil {
		out.TodayGap = floatPtr(*in.AuctionPct, 2)
	}
	if out.AuctionAmount == nil && in.AuctionAmount != nil && *in.AuctionAmount >= 0 {
		out.AuctionAmount = floatPtr(*in.AuctionAmount, 2)
	}
	if out.AuctionUnmatched == nil && lastPreMatch != nil {
		if v, ok := unmatchedVolume(*lastPreMatch); ok {
			out.AuctionUnmatched = floatPtr(v, 0)
		}
	}

	// 4. 计算 ExplosionRatio（09:25 竞价成交额 / 昨日全天成交额）
	if out.AuctionAmount != nil && in.PrevAmount > 0 {
		out.ExplosionRatio = floatPtr(*out.AuctionAmount/in.PrevAmount, 4)
	}

	// 5. 计算板块与情绪感知的 ExpectedGap 与 GapSurprise
	limitRatio := resolveCallAuctionLimitRatio(in.LimitRatio, preClose, in.UpLimit)
	out.LimitRatio = limitRatio
	scale := limitRatio / 0.10
	if expGap, ok := ExpectedCallAuctionGapBoard(seal, in.PrevTurnover, in.PrevConsecutive, limitRatio, in.PrevPhase); ok {
		out.ExpectedGap = floatPtr(expGap, 2)
		if out.TodayGap != nil {
			out.GapSurprise = floatPtr(*out.TodayGap-expGap, 2)
		}
	}

	// 6. 识别陷阱标记、计算 0-100 弱转强综合评分与四态分类
	effBidWithdraw := out.WithdrawTrapRatio
	if out.BidDepthWithdrawRatio != nil && (effBidWithdraw == nil || *out.BidDepthWithdrawRatio > *effBidWithdraw) {
		effBidWithdraw = out.BidDepthWithdrawRatio
	}
	withdrawTrap := effBidWithdraw != nil && *effBidWithdraw >= 0.55
	moderateWithdrawDump := effBidWithdraw != nil && *effBidWithdraw >= 0.40 && out.RampSlope != nil && *out.RampSlope <= -0.25*scale
	gapDropTrap := out.IndicativeGapDrop != nil && *out.IndicativeGapDrop >= 4.0*scale

	if withdrawTrap || moderateWithdrawDump {
		out.TrapFlags = append(out.TrapFlags, "withdraw_spoof_920")
		out.Reasons = append(out.Reasons, fmt.Sprintf("09:20撤单诱多率%.1f%%", *effBidWithdraw*100))
	}
	if gapDropTrap {
		out.TrapFlags = append(out.TrapFlags, "indicative_gap_drop_920")
		out.Reasons = append(out.Reasons, fmt.Sprintf("09:20虚拟涨幅回撤%.2f%%", *out.IndicativeGapDrop))
	}
	if out.AskWithdrawRatio != nil && *out.AskWithdrawRatio >= 0.55 {
		out.Reasons = append(out.Reasons, fmt.Sprintf("09:20卖一压单撤离%.1f%%（疑似假压单洗盘）", *out.AskWithdrawRatio*100))
	}
	if out.RampSlope != nil && *out.RampSlope <= -0.30*scale {
		out.TrapFlags = append(out.TrapFlags, "negative_ramp_dump")
		out.Reasons = append(out.Reasons, fmt.Sprintf("09:20-09:25竞价砸盘斜率%.2f%%/分", *out.RampSlope))
	}
	oneWordFloor := 4.5 * scale
	if seal == SealTypeOneWord && out.TodayGap != nil && *out.TodayGap < oneWordFloor {
		out.TrapFlags = append(out.TrapFlags, "one_word_underperform")
		out.Reasons = append(out.Reasons, fmt.Sprintf("昨日一字板今日高开仅%.2f%%显著不及预期", *out.TodayGap))
	}
	if out.ExplosionRatio != nil && *out.ExplosionRatio >= 0.08 {
		out.Reasons = append(out.Reasons, fmt.Sprintf("竞价爆量比%.1f%%（抢筹放量）", *out.ExplosionRatio*100))
	}
	if out.RampSlope != nil && *out.RampSlope >= 0.25*scale {
		out.Reasons = append(out.Reasons, fmt.Sprintf("09:20-09:25竞价抢筹斜率+%.2f%%/分", *out.RampSlope))
	}

	// 计算 0-100 弱转强综合评分 WeakToStrongScore（仅在 TodayGap & GapSurprise 可用时计算）
	if out.GapSurprise != nil {
		out.WeakToStrongScore = computeWeakToStrongScore(in, out, seal, scale, effBidWithdraw)
	}

	surpriseThresh := 2.0 * scale
	switch {
	case withdrawTrap || moderateWithdrawDump || (gapDropTrap && (out.RampSlope == nil || *out.RampSlope <= 0)):
		out.Classification = AuctionFakeSpoofTrap
	case out.GapSurprise != nil && *out.GapSurprise >= surpriseThresh &&
		(out.RampSlope == nil || *out.RampSlope >= -0.15*scale):
		out.Classification = AuctionSuperExpectedWeakToStrong
		out.Reasons = append(out.Reasons, fmt.Sprintf("超预期弱转强：预期差+%.2f%%", *out.GapSurprise))
	case (out.GapSurprise != nil && *out.GapSurprise <= -surpriseThresh) ||
		(seal == SealTypeOneWord && out.TodayGap != nil && *out.TodayGap < oneWordFloor) ||
		(out.RampSlope != nil && *out.RampSlope <= -0.35*scale && out.GapSurprise != nil && *out.GapSurprise < -0.5*scale):
		out.Classification = AuctionUnderperformingTrap
		if out.GapSurprise != nil {
			out.Reasons = append(out.Reasons, fmt.Sprintf("不及预期陷阱：预期差%.2f%%", *out.GapSurprise))
		}
	default:
		out.Classification = AuctionNormal
	}
	return out
}

func computeWeakToStrongScore(in CallAuctionMicroInput, out CallAuctionAnalysis, seal string, scale float64, effBidWithdraw *float64) *float64 {
	if out.GapSurprise == nil || scale <= 0 {
		return nil
	}
	// 1) 前日弱势程度（0..25 分）
	var weakPts float64
	switch seal {
	case SealTypeBrokenSeal:
		weakPts = 25
	case SealTypeTailSeal:
		weakPts = 20
	case SealTypeRotationalSeal:
		weakPts = 12
		if in.PrevOpenCount >= 2 {
			weakPts += 6
		}
		if in.PrevTurnover != nil && *in.PrevTurnover >= 20 {
			weakPts += 4
		}
	case SealTypeTBoard:
		weakPts = 8
		if in.PrevTurnover != nil && *in.PrevTurnover >= 15 {
			weakPts += 4
		}
	case SealTypeEarlySeal:
		weakPts = 5
	case SealTypeNone:
		weakPts = 6
	case SealTypeOneWord:
		weakPts = 0
	}
	weakPts = clamp(weakPts, 0, 25)

	// 2) 预期差强度（0..35 分，按板块幅度归一化）
	surpNorm := *out.GapSurprise / scale
	surpPts := clamp((surpNorm+1.0)/7.0, 0, 1) * 35.0

	// 3) 竞价爆量 / 量比确认（0..20 分）
	var volPts float64
	if out.ExplosionRatio != nil {
		volPts += clamp((*out.ExplosionRatio-0.02)/0.13, 0, 1) * 15.0
	}
	if out.AuctionVolRatio != nil {
		volPts += clamp((*out.AuctionVolRatio-2.0)/10.0, 0, 1) * 5.0
	}

	// 4) 09:20-09:25 抢筹斜率（-15..+12 分）
	var rampPts float64
	if out.RampSlope != nil {
		normSlope := *out.RampSlope / scale
		if normSlope >= 0 {
			rampPts = 3.0 + clamp(normSlope/0.40, 0, 1)*9.0
		} else {
			rampPts = -clamp((-normSlope)/0.40, 0, 1) * 15.0
		}
	}

	// 5) 卖一压单撤离加分（0..8 分，确认早盘假压单撤除）
	var askBonus float64
	if out.AskWithdrawRatio != nil && *out.AskWithdrawRatio >= 0.35 {
		askBonus = clamp((*out.AskWithdrawRatio-0.35)/0.55, 0, 1) * 8.0
	}

	// 6) 买盘撤单诱多与虚拟涨幅回撤惩罚
	var penalty float64
	if effBidWithdraw != nil && *effBidWithdraw >= 0.35 {
		penalty += clamp((*effBidWithdraw-0.35)/0.50, 0, 1) * 35.0
	}
	if out.IndicativeGapDrop != nil && *out.IndicativeGapDrop >= 3.0*scale {
		penalty += clamp((*out.IndicativeGapDrop-3.0*scale)/(5.0*scale), 0, 1) * 25.0
	}

	total := clamp(weakPts+surpPts+volPts+rampPts+askBonus-penalty, 0, 100)
	return floatPtr(total, 2)
}

type auctionRampPoint struct {
	min float64
	pct float64
}

func olsSlope(pts []auctionRampPoint) (float64, bool) {
	n := float64(len(pts))
	if n < 2 {
		return 0, false
	}
	var sumX, sumY float64
	for _, p := range pts {
		sumX += p.min
		sumY += p.pct
	}
	mx, my := sumX/n, sumY/n
	var num, den float64
	for _, p := range pts {
		dx := p.min - mx
		num += dx * (p.pct - my)
		den += dx * dx
	}
	if den < 1e-9 {
		return 0, false
	}
	return num / den, true
}

/* ==========================================================================
   6. 传递熵（Transfer Entropy: Leader → Follower）
   ========================================================================== */

// TransferEntropyResult 量化龙头到跟风股的有向信息传递（bits）。
type TransferEntropyResult struct {
	TE           *float64 `json:"te"`            // T_{Leader -> Follower} (bits)
	ReverseTE    *float64 `json:"reverse_te"`    // T_{Follower -> Leader} (bits)
	NetTE        *float64 `json:"net_te"`        // TE - ReverseTE（正值确认龙头领涨传导）
	NormalizedTE *float64 `json:"normalized_te"` // TE / H(Y_{t+1}|Y_t) ∈ [0, 1]
	RawTE        *float64 `json:"raw_te"`        // 未扣除有限样本偏差的估计
	PValue       *float64 `json:"p_value"`       // 相对循环错位替代样本的单侧 p 值，越小越可信
	Bins         int      `json:"bins"`
	Samples      int      `json:"samples"`
	Available    bool     `json:"available"`
}

// AlignTimedReturns 按精确时间戳内连接两条收益率序列，仅保留双方均存在的共同时间点（升序），
// 防止因停牌日或缺失分钟线造成整体索引错位从而污染领滞方向。
func AlignTimedReturns(leader, follower []TimedReturn) ([]float64, []float64) {
	if len(leader) == 0 || len(follower) == 0 {
		return nil, nil
	}
	fMap := make(map[int64]float64, len(follower))
	for _, pt := range follower {
		if !pt.Time.IsZero() && isFinite(pt.Value) {
			fMap[pt.Time.UnixNano()] = pt.Value
		}
	}
	type pair struct {
		ts int64
		x  float64
		y  float64
	}
	seen := make(map[int64]struct{}, len(leader))
	pairs := make([]pair, 0, minInt(len(leader), len(follower)))
	for _, pt := range leader {
		if pt.Time.IsZero() || !isFinite(pt.Value) {
			continue
		}
		k := pt.Time.UnixNano()
		if _, dup := seen[k]; dup {
			continue
		}
		if y, ok := fMap[k]; ok {
			seen[k] = struct{}{}
			pairs = append(pairs, pair{ts: k, x: pt.Value, y: y})
		}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].ts < pairs[j].ts })
	xs := make([]float64, len(pairs))
	ys := make([]float64, len(pairs))
	for i, p := range pairs {
		xs[i], ys[i] = p.x, p.y
	}
	return xs, ys
}

// ComputeAlignedTransferEntropy 在严格时间戳内连接对齐后计算 Leader -> Follower 传递熵。
func ComputeAlignedTransferEntropy(leader, follower []TimedReturn, bins int) TransferEntropyResult {
	xs, ys := AlignTimedReturns(leader, follower)
	return ComputeTransferEntropy(xs, ys, bins)
}

// ComputeTransferEntropy 用离散分箱香农传递熵估计器计算 leader -> follower 的有向领滞传染强度。
// 对齐后样本不足 minSamples（默认 12）或零方差时返回全 nil（没取到 != 0）。
func ComputeTransferEntropy(leader, follower []float64, bins int) TransferEntropyResult {
	if bins < 2 {
		bins = 3
	}
	if bins > 8 {
		bins = 8
	}
	const minSamples = 12
	n := minInt(len(leader), len(follower))
	out := TransferEntropyResult{Bins: bins}
	if n < minSamples {
		return out
	}
	// 对齐过滤非有限值
	xs := make([]float64, 0, n)
	ys := make([]float64, 0, n)
	for i := 0; i < n; i++ {
		if isFinite(leader[i]) && isFinite(follower[i]) {
			xs = append(xs, leader[i])
			ys = append(ys, follower[i])
		}
	}
	out.Samples = len(xs)
	if len(xs) < minSamples {
		return out
	}

	bx, okX := discretizeSeries(xs, bins)
	by, okY := discretizeSeries(ys, bins)
	if !okX || !okY {
		return out
	}

	// 插件式估计在小样本下恒为正：两条互不相关的 20 点序列平均也有 0.57 bit，会把任何跟风股都说成被龙头带动。
	// 扣掉替代样本的均值得到有效传递熵（Marschinski & Kantz 2002）。替代样本用领先序列的循环错位，
	// 保留两条序列各自的自相关，只打断先后关系，且结果确定可复现。
	rawXY, condHY := discreteTE(bx, by, bins)
	rawYX, _ := discreteTE(by, bx, bins)
	meanXY, pXY := surrogateTE(bx, by, bins, rawXY)
	meanYX, _ := surrogateTE(by, bx, bins, rawYX)
	teXY, teYX := math.Max(0, rawXY-meanXY), math.Max(0, rawYX-meanYX)

	out.TE = floatPtr(teXY, 4)
	out.RawTE = floatPtr(rawXY, 4)
	out.PValue = floatPtr(pXY, 4)
	out.ReverseTE = floatPtr(teYX, 4)
	out.NetTE = floatPtr(teXY-teYX, 4)
	if condHY > 1e-12 {
		out.NormalizedTE = floatPtr(clamp(teXY/condHY, 0, 1), 4)
	}
	out.Available = true
	return out
}

// surrogateTE 返回替代样本的平均传递熵，以及原值的单侧 p 值。最多取 64 个错位，均匀分布在整个长度上，
// 避开 0 附近的小错位，那里仍残留真实的先后关系。
func surrogateTE(x, y []int, bins int, raw float64) (mean, p float64) {
	n := len(x)
	const guard, most = 3, 64
	span := n - 2*guard
	if span < 1 {
		return 0, 1
	}
	cnt := minInt(span, most)
	sh := make([]int, n)
	var sum float64
	ge := 0
	for i := 0; i < cnt; i++ {
		k := guard + i*span/cnt
		copy(sh, x[k:])
		copy(sh[n-k:], x[:k])
		te, _ := discreteTE(sh, y, bins)
		sum += te
		if te >= raw-1e-12 {
			ge++
		}
	}
	return sum / float64(cnt), float64(ge+1) / float64(cnt+1)
}

func discretizeSeries(vals []float64, bins int) ([]int, bool) {
	sorted := make([]float64, len(vals))
	copy(sorted, vals)
	sort.Float64s(sorted)
	if sorted[len(sorted)-1]-sorted[0] < 1e-12 {
		return nil, false
	}
	// 用分位数切分；若存在大量重复值导致切点重合，退化为均分切点
	edges := make([]float64, 0, bins-1)
	for b := 1; b < bins; b++ {
		pos := float64(b) * float64(len(sorted)-1) / float64(bins)
		lo := int(math.Floor(pos))
		hi := int(math.Ceil(pos))
		frac := pos - float64(lo)
		e := sorted[lo]*(1-frac) + sorted[hi]*frac
		edges = append(edges, e)
	}
	collapsed := false
	for i := 1; i < len(edges); i++ {
		if edges[i] <= edges[i-1]+1e-12 {
			collapsed = true
			break
		}
	}
	if collapsed {
		lo, hi := sorted[0], sorted[len(sorted)-1]
		step := (hi - lo) / float64(bins)
		for b := 1; b < bins; b++ {
			edges[b-1] = lo + float64(b)*step
		}
	}
	out := make([]int, len(vals))
	for i, v := range vals {
		bin := 0
		for _, e := range edges {
			if v > e {
				bin++
			}
		}
		if bin >= bins {
			bin = bins - 1
		}
		out[i] = bin
	}
	return out, true
}

func discreteTE(x, y []int, bins int) (te float64, condHY float64) {
	n := len(x) - 1
	if n <= 0 {
		return 0, 0
	}
	cYNextYX := make([]int, bins*bins*bins)
	cYNextY := make([]int, bins*bins)
	cYX := make([]int, bins*bins)
	cY := make([]int, bins)

	for t := 0; t < n; t++ {
		yn, yt, xt := y[t+1], y[t], x[t]
		cYNextYX[(yn*bins+yt)*bins+xt]++
		cYNextY[yn*bins+yt]++
		cYX[yt*bins+xt]++
		cY[yt]++
	}
	nf := float64(n)
	for yn := 0; yn < bins; yn++ {
		for yt := 0; yt < bins; yt++ {
			cyny := cYNextY[yn*bins+yt]
			if cyny > 0 && cY[yt] > 0 {
				pYNextY := float64(cyny) / nf
				pCond := float64(cyny) / float64(cY[yt])
				condHY -= pYNextY * math.Log2(pCond)
			}
			for xt := 0; xt < bins; xt++ {
				c3 := cYNextYX[(yn*bins+yt)*bins+xt]
				if c3 == 0 {
					continue
				}
				p3 := float64(c3) / nf
				// p(yn|yt,xt) / p(yn|yt) = (c3 / cYX) / (cyny / cY)
				num := float64(c3) * float64(cY[yt])
				den := float64(cYX[yt*bins+xt]) * float64(cyny)
				if num > 0 && den > 0 {
					te += p3 * math.Log2(num/den)
				}
			}
		}
	}
	if te < 0 && te > -1e-12 {
		te = 0
	}
	if condHY < 0 && condHY > -1e-12 {
		condHY = 0
	}
	return te, condHY
}

/* ==========================================================================
   7. 板块四角色分类器（SpaceLeader / TurnoverLeader / CapacityCore / Follower）
   ========================================================================== */

// SectorRoleInput 是板块内单只成分股的输入特征。
type SectorRoleInput struct {
	Symbol       string
	Name         string
	PctChg       *float64 // 当日涨跌幅（%）
	Amount       *float64 // 当日成交额（元）
	FloatMV      *float64 // 流通市值（元）
	TurnoverRate *float64 // 换手率（%）
	Consecutive  int      // 当前连板数
	UpStatus     string   // SEALED / BROKEN / ""
	OneWord      bool     // 是否一字涨停
	FirstSealAt  time.Time
	SealAmount   float64
	Suspended    bool
	Returns      []float64     // 已对齐的升序收益率序列（回退用）
	TimedReturns []TimedReturn // 带精确时间戳的升序收益率序列（优先按时间戳内连接对齐计算传递熵）
}

// SectorRoleMember 是分类后的板块成分股角色与传染得分。
type SectorRoleMember struct {
	Symbol         string   `json:"symbol"`
	Name           string   `json:"name"`
	Role           string   `json:"role"`    // SpaceLeader / TurnoverLeader / CapacityCore / Follower
	RoleCN         string   `json:"role_cn"` // 空间龙 / 换手人气龙 / 趋势中军 / 跟风杂毛
	Score          float64  `json:"score"`
	PctChg         *float64 `json:"pct_chg"`
	Amount         *float64 `json:"amount"`
	FloatMV        *float64 `json:"float_mv"`
	TurnoverRate   *float64 `json:"turnover_rate"`
	Consecutive    int      `json:"consecutive"`
	UpStatus       string   `json:"up_status"`
	OneWord        bool     `json:"one_word"`
	ContagionTE    *float64 `json:"contagion_te"`     // Leader -> This 传递熵（bits）
	NetContagionTE *float64 `json:"net_contagion_te"` // 净传递熵（正值确认龙头领涨）
	NormalizedTE   *float64 `json:"normalized_te"`    // 归一化传递熵 [0, 1]
	Reasons        []string `json:"reasons"`
	Warnings       []string `json:"warnings"`
}

// SectorRoleClassification 是一个板块的完整四角色层级结构。
type SectorRoleClassification struct {
	SectorCode        string             `json:"sector_code"`
	SectorName        string             `json:"sector_name"`
	SpaceLeaderSymbol string             `json:"space_leader_symbol"`
	AvgContagionTE    *float64           `json:"avg_contagion_te"`
	MemberCount       int                `json:"member_count"`
	SpaceLeaders      []SectorRoleMember `json:"space_leaders"`
	TurnoverLeaders   []SectorRoleMember `json:"turnover_leaders"`
	CapacityCores     []SectorRoleMember `json:"capacity_cores"`
	Followers         []SectorRoleMember `json:"followers"`
	Members           []SectorRoleMember `json:"members"`
}

func roleCN(role string) string {
	switch role {
	case RoleSpaceLeader:
		return "空间龙"
	case RoleTurnoverLeader:
		return "换手人气龙"
	case RoleCapacityCore:
		return "趋势中军"
	default:
		return "跟风杂毛"
	}
}

func floatOrNegInf(p *float64) float64 {
	if p == nil || !isFinite(*p) {
		return math.Inf(-1)
	}
	return *p
}

func floatOrZero(p *float64) float64 {
	if p == nil || !isFinite(*p) {
		return 0
	}
	return *p
}

// ClassifySectorRoles 将一个板块内所有成分股划分为 SpaceLeader / TurnoverLeader / CapacityCore / Follower，
// 并计算空间龙到其余个股的 Transfer Entropy 领滞传染得分；对 Follower 强制挂载「退潮期禁入」警示。
func ClassifySectorRoles(sectorCode, sectorName string, inputs []SectorRoleInput) SectorRoleClassification {
	res := SectorRoleClassification{
		SectorCode:      sectorCode,
		SectorName:      sectorName,
		SpaceLeaders:    []SectorRoleMember{},
		TurnoverLeaders: []SectorRoleMember{},
		CapacityCores:   []SectorRoleMember{},
		Followers:       []SectorRoleMember{},
		Members:         []SectorRoleMember{},
	}

	active := make([]SectorRoleInput, 0, len(inputs))
	for _, in := range inputs {
		if in.Symbol == "" || in.Suspended {
			continue
		}
		active = append(active, in)
	}
	res.MemberCount = len(active)
	if len(active) == 0 {
		return res
	}

	// 1. 识别 SpaceLeader（空间龙）：优先最高连板封板，次早封，次封单额，无封板取涨幅最高且活跃者
	spaceIdx := -1
	var sealedIdxs []int
	for i, m := range active {
		if m.UpStatus == StatusSealed || m.Consecutive > 0 {
			sealedIdxs = append(sealedIdxs, i)
		}
	}
	if len(sealedIdxs) > 0 {
		sort.Slice(sealedIdxs, func(i, j int) bool {
			a, b := active[sealedIdxs[i]], active[sealedIdxs[j]]
			if a.Consecutive != b.Consecutive {
				return a.Consecutive > b.Consecutive
			}
			aSealed := a.UpStatus == StatusSealed
			bSealed := b.UpStatus == StatusSealed
			if aSealed != bSealed {
				return aSealed
			}
			if !a.FirstSealAt.Equal(b.FirstSealAt) {
				if a.FirstSealAt.IsZero() {
					return false
				}
				if b.FirstSealAt.IsZero() {
					return true
				}
				return a.FirstSealAt.Before(b.FirstSealAt)
			}
			if a.SealAmount != b.SealAmount {
				return a.SealAmount > b.SealAmount
			}
			if floatOrNegInf(a.PctChg) != floatOrNegInf(b.PctChg) {
				return floatOrNegInf(a.PctChg) > floatOrNegInf(b.PctChg)
			}
			return a.Symbol < b.Symbol
		})
		spaceIdx = sealedIdxs[0]
	} else {
		// 无封板股：找涨幅最高（且上涨）的领涨股
		bestIdx := -1
		for i, m := range active {
			if m.PctChg == nil || *m.PctChg <= 0 {
				continue
			}
			if bestIdx < 0 || *m.PctChg > *active[bestIdx].PctChg ||
				(*m.PctChg == *active[bestIdx].PctChg && floatOrZero(m.Amount) > floatOrZero(active[bestIdx].Amount)) {
				bestIdx = i
			}
		}
		spaceIdx = bestIdx
	}

	assigned := make(map[int]string, len(active))
	var leaderReturns []float64
	var leaderTimed []TimedReturn
	if spaceIdx >= 0 {
		assigned[spaceIdx] = RoleSpaceLeader
		res.SpaceLeaderSymbol = active[spaceIdx].Symbol
		leaderReturns = active[spaceIdx].Returns
		leaderTimed = active[spaceIdx].TimedReturns
	}

	// 2. 识别 CapacityCore（趋势中军）：流通市值 >= 150 亿 且 日成交额 >= 30 亿
	for i, m := range active {
		if _, taken := assigned[i]; taken {
			continue
		}
		if m.FloatMV != nil && *m.FloatMV >= CapacityCoreMinFloatMV &&
			m.Amount != nil && *m.Amount >= CapacityCoreMinAmount {
			assigned[i] = RoleCapacityCore
		}
	}

	// 3. 识别 TurnoverLeader（换手人气龙）：非一字锁死、真实高换手与高成交人气最旺的一只
	turnoverIdx := -1
	bestTurnoverScore := math.Inf(-1)
	for i, m := range active {
		if _, taken := assigned[i]; taken {
			continue
		}
		if m.OneWord {
			continue
		}
		pct := floatOrNegInf(m.PctChg)
		if pct < 2.0 && m.UpStatus != StatusSealed {
			continue
		}
		tr := floatOrZero(m.TurnoverRate)
		amt := floatOrZero(m.Amount)
		if tr <= 0 && amt <= 0 {
			continue
		}
		// 综合换手人气得分：换手率（封顶 35% 防死亡换手过度加权）+ 成交额对数 + 涨幅/封板加成
		effTR := math.Min(tr, 35.0)
		logAmt := 0.0
		if amt > 0 {
			logAmt = math.Log10(amt / 1e7) // 以 1000 万为基准
			if logAmt < 0 {
				logAmt = 0
			}
		}
		sealBonus := 0.0
		if m.UpStatus == StatusSealed {
			sealBonus = 15.0 + float64(m.Consecutive)*5.0
		}
		score := effTR*1.8 + logAmt*12.0 + math.Max(0, pct)*2.0 + sealBonus
		if score > bestTurnoverScore || (score == bestTurnoverScore && turnoverIdx >= 0 && m.Symbol < active[turnoverIdx].Symbol) {
			bestTurnoverScore = score
			turnoverIdx = i
		}
	}
	if turnoverIdx >= 0 {
		assigned[turnoverIdx] = RoleTurnoverLeader
	}

	// 4. 组装全部成员并计算 Leader -> Member Transfer Entropy
	var teSum float64
	var teCount int

	for i, m := range active {
		role, ok := assigned[i]
		if !ok {
			role = RoleFollower
		}
		mem := SectorRoleMember{
			Symbol:       m.Symbol,
			Name:         m.Name,
			Role:         role,
			RoleCN:       roleCN(role),
			PctChg:       m.PctChg,
			Amount:       m.Amount,
			FloatMV:      m.FloatMV,
			TurnoverRate: m.TurnoverRate,
			Consecutive:  m.Consecutive,
			UpStatus:     m.UpStatus,
			OneWord:      m.OneWord,
			Reasons:      []string{},
			Warnings:     []string{},
		}

		switch role {
		case RoleSpaceLeader:
			mem.Score = roundMicro(80+float64(m.Consecutive)*8+math.Max(0, floatOrZero(m.PctChg)), 2)
			if m.Consecutive > 0 {
				mem.Reasons = append(mem.Reasons, fmt.Sprintf("板块最高%d连板空间标杆", m.Consecutive))
			} else {
				mem.Reasons = append(mem.Reasons, "板块涨幅领涨空间龙")
			}
			if m.OneWord {
				mem.Warnings = append(mem.Warnings, "一字缩量封板，次日开板承接未充分检验")
			}
		case RoleTurnoverLeader:
			mem.Score = roundMicro(bestTurnoverScore, 2)
			mem.Reasons = append(mem.Reasons, "非一字真实换手人气核心")
			if m.TurnoverRate != nil {
				mem.Reasons = append(mem.Reasons, fmt.Sprintf("换手率%.2f%%", *m.TurnoverRate))
				if *m.TurnoverRate >= 45.0 {
					mem.Warnings = append(mem.Warnings, "高位死亡换手风险(>45%)")
				}
			}
		case RoleCapacityCore:
			mem.Score = roundMicro(60+math.Log10(floatOrZero(m.Amount)/1e8)*15+math.Max(0, floatOrZero(m.PctChg)), 2)
			mem.Reasons = append(mem.Reasons, fmt.Sprintf("趋势中军：流通市值%.1f亿、成交额%.1f亿", floatOrZero(m.FloatMV)/1e8, floatOrZero(m.Amount)/1e8))
		default:
			mem.Score = roundMicro(math.Max(0, 30+floatOrZero(m.PctChg)*2), 2)
			mem.Reasons = append(mem.Reasons, "板块跟风弹性标的")
			mem.Warnings = append(mem.Warnings, "退潮期禁入")
			if m.PctChg != nil && *m.PctChg < 0 {
				mem.Warnings = append(mem.Warnings, "弱势掉队，警惕板块分歧杀跌")
			}
		}

		// 计算空间龙 -> 当前股的 Transfer Entropy 领滞传染度（优先精确时间戳内连接对齐）
		if i != spaceIdx {
			var te TransferEntropyResult
			if len(leaderTimed) > 0 && len(m.TimedReturns) > 0 {
				te = ComputeAlignedTransferEntropy(leaderTimed, m.TimedReturns, 3)
			} else if len(leaderReturns) > 0 && len(m.Returns) > 0 {
				te = ComputeTransferEntropy(leaderReturns, m.Returns, 3)
			}
			if te.Available {
				mem.ContagionTE = te.TE
				mem.NetContagionTE = te.NetTE
				mem.NormalizedTE = te.NormalizedTE
				if te.TE != nil {
					teSum += *te.TE
					teCount++
				}
			}
		}

		res.Members = append(res.Members, mem)
		switch role {
		case RoleSpaceLeader:
			res.SpaceLeaders = append(res.SpaceLeaders, mem)
		case RoleTurnoverLeader:
			res.TurnoverLeaders = append(res.TurnoverLeaders, mem)
		case RoleCapacityCore:
			res.CapacityCores = append(res.CapacityCores, mem)
		default:
			res.Followers = append(res.Followers, mem)
		}
	}

	if teCount > 0 {
		res.AvgContagionTE = floatPtr(teSum/float64(teCount), 4)
	}

	sortMembers := func(list []SectorRoleMember) {
		sort.Slice(list, func(i, j int) bool {
			if list[i].Score != list[j].Score {
				return list[i].Score > list[j].Score
			}
			return list[i].Symbol < list[j].Symbol
		})
	}
	sortMembers(res.CapacityCores)
	sortMembers(res.Followers)
	sortMembers(res.Members)
	return res
}

/* ==========================================================================
   8. A 股日内 7 大时间窗语义标签（Intraday 7-Window Semantics）
   ========================================================================== */

// IntradayWindow 描述 A 股盘中 7 大博弈时间窗语义。
type IntradayWindow struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	TimeRange   string `json:"time_range"`
	Semantics   string `json:"semantics"`
	RiskBias    string `json:"risk_bias"`    // high_alpha / trap_watch / divergence / defensive / off_hours
	WindowIndex int    `json:"window_index"` // 1..7 为 7 大核心交易时间窗；0 为非连续博弈时段
}

// IntradayWindowTag 按上海时区返回时刻 t 对应的 A 股日内 7 大时间窗语义标签。
func IntradayWindowTag(t time.Time) IntradayWindow {
	if t.IsZero() {
		t = time.Now()
	}
	d := t.In(tradecal.Shanghai())
	m := d.Hour()*60 + d.Minute()
	switch {
	case m >= 9*60+15 && m < 9*60+25:
		return IntradayWindow{
			Code:        "call_auction",
			Name:        "集合竞价博弈窗",
			TimeRange:   "09:15-09:25",
			Semantics:   "09:15-09:20可撤单严防诱多，09:20-09:25真实挂单定预期差",
			RiskBias:    "trap_watch",
			WindowIndex: 1,
		}
	case m >= 9*60+25 && m < 9*60+30:
		return IntradayWindow{
			Code:        "auction_lock",
			Name:        "竞价定盘观察窗",
			TimeRange:   "09:25-09:30",
			Semantics:   "开盘价已定，核对竞价爆量比、弱转强超预期与一字不及预期陷阱",
			RiskBias:    "high_alpha",
			WindowIndex: 2,
		}
	case m >= 9*60+30 && m < 10*60:
		return IntradayWindow{
			Code:        "open_rush",
			Name:        "早盘黄金30分钟",
			TimeRange:   "09:30-10:00",
			Semantics:   "全天流动性与情绪最集中主战场，真龙头首封与弱转强换手确认窗口",
			RiskBias:    "high_alpha",
			WindowIndex: 3,
		}
	case m >= 10*60 && m < 11*60+30:
		return IntradayWindow{
			Code:        "morning_relay",
			Name:        "上午承接分歧窗",
			TimeRange:   "10:00-11:30",
			Semantics:   "获利盘消化与板块梯队发酵期，重点识别真承接与假突破微结构背离",
			RiskBias:    "divergence",
			WindowIndex: 4,
		}
	case m >= 13*60 && m < 14*60:
		return IntradayWindow{
			Code:        "afternoon_reopen",
			Name:        "午后情绪再定价窗",
			TimeRange:   "13:00-14:00",
			Semantics:   "午间消息发酵与先手资金回流窗口，警惕无板块共振的孤立偷袭",
			RiskBias:    "divergence",
			WindowIndex: 5,
		}
	case m >= 14*60 && m < 14*60+30:
		return IntradayWindow{
			Code:        "tail_divergence",
			Name:        "尾盘前分歧炸板窗",
			TimeRange:   "14:00-14:30",
			Semantics:   "日内资金兑现与弱势封板炸板高发期，监控封单骤降与传递熵传染",
			RiskBias:    "trap_watch",
			WindowIndex: 6,
		}
	case m >= 14*60+30 && m <= 15*60:
		return IntradayWindow{
			Code:        "closing_game",
			Name:        "尾盘抢筹/逆回购窗",
			TimeRange:   "14:30-15:00",
			Semantics:   "尾盘偷袭板次日溢价偏低严防核按钮；机构调仓、底仓T+0平仓与逆回购窗口",
			RiskBias:    "defensive",
			WindowIndex: 7,
		}
	case m >= 11*60+30 && m < 13*60:
		return IntradayWindow{
			Code:        "midday_break",
			Name:        "午间休市窗",
			TimeRange:   "11:30-13:00",
			Semantics:   "午间公告与港股/期指联动评估窗口",
			RiskBias:    "off_hours",
			WindowIndex: 0,
		}
	case m < 9*60+15:
		return IntradayWindow{
			Code:        "pre_market",
			Name:        "盘前准备窗",
			TimeRange:   "00:00-09:15",
			Semantics:   "外围GRAI、公告排雷与竞价前预案准备",
			RiskBias:    "off_hours",
			WindowIndex: 0,
		}
	default:
		return IntradayWindow{
			Code:        "after_hours",
			Name:        "盘后复盘窗",
			TimeRange:   "15:00-24:00",
			Semantics:   "收盘定稿、龙虎榜席位画像、策略归因与夜间因子研究",
			RiskBias:    "off_hours",
			WindowIndex: 0,
		}
	}
}

/* ==========================================================================
   9. 盘中主力资金-价格背离与涨停封单衰减引擎（Intraday Capital Divergence）
   ========================================================================== */

// IntradayCapitalDivergenceInput 是盘中主力资金背离与封单衰减分析输入。
type IntradayCapitalDivergenceInput struct {
	Bars      []Bar
	Snapshots []Snapshot
	UpLimit   float64 // 今日涨停价（<=0 表示无涨停限制或未知）
	LookbackN int     // 价格与累计 OFI 背离回看窗口（默认 20 根 1m K 线）
}

// IntradayCapitalDivergenceResult 封装盘中量价背离、脉冲/散户流拆解与涨停封单衰减预警。
// 严格遵循「没取到 ≠ 0」：样本不足或未触及涨停时对应指针保持 nil。
type IntradayCapitalDivergenceResult struct {
	Available          bool     `json:"available"`
	PriceReturnPct     *float64 `json:"price_return_pct"`
	VWAP               *float64 `json:"vwap"`
	VWAPSpreadPct      *float64 `json:"vwap_spread_pct"`
	CumOFINorm         *float64 `json:"cum_ofi_norm"`
	DivergenceScore    *float64 `json:"divergence_score"`     // [-1, 1]：正=顶背离(拉高出货)，负=底背离(洗盘吸筹)
	BearishDivergence  bool     `json:"bearish_divergence"`   // 价格走强且站上 VWAP 但累计 OFI 走弱/转负
	BullishDivergence  bool     `json:"bullish_divergence"`   // 价格走弱但累计 OFI 持续净流入
	BlockImpulseFlow   *float64 `json:"block_impulse_flow"`   // 放量脉冲柱（>=2x 中位数成交额）有符号净流入占比 [-1, 1]
	RetailBaselineFlow *float64 `json:"retail_baseline_flow"` // 常态基准柱有符号净流入占比 [-1, 1]
	BlockRetailSpread  *float64 `json:"block_retail_spread"`  // BlockImpulseFlow - RetailBaselineFlow
	AtLimitUp          bool     `json:"at_limit_up"`          // 最新快照处于涨停价
	SealDecayRate      *float64 `json:"seal_decay_rate"`      // 涨停封单衰减速度（%/分钟，正=封单快速萎缩）
	ImminentBreakWarn  bool     `json:"imminent_break_warn"`  // 封单剧烈萎缩炸板预警
	Reasons            []string `json:"reasons"`
}

// ComputeIntradayCapitalDivergence 计算盘中累计 CLV/OFI 与价格收益背离、1m 脉冲大单 vs 基准散户流分解，
// 以及涨停板连续快照的封单衰减率（炸板前瞻预警）。
func ComputeIntradayCapitalDivergence(in IntradayCapitalDivergenceInput) IntradayCapitalDivergenceResult {
	out := IntradayCapitalDivergenceResult{
		Reasons: []string{},
	}
	nLook := in.LookbackN
	if nLook <= 0 {
		nLook = 20
	}

	// 1. 累计 CLV/OFI vs 价格收益背离 + 1m 放量脉冲 vs 常态基准流拆解
	var valid []Bar
	for _, b := range in.Bars {
		if b.Volume > 0 && isFinite(b.Close) && b.Close > 0 &&
			isFinite(b.Open) && isFinite(b.High) && isFinite(b.Low) {
			valid = append(valid, b)
		}
	}
	if len(valid) > nLook {
		valid = valid[len(valid)-nLook:]
	}
	if len(valid) >= 5 {
		n := len(valid)
		mid := n / 2
		var totalVol, totalAmt, cumFlow, firstHalfFlow, secondHalfFlow, secondHalfVol float64
		maxHigh := 0.0
		maxHighIdx := -1
		amts := make([]float64, n)
		clvs := make([]float64, n)

		for i, b := range valid {
			var clv float64
			if rng := b.High - b.Low; rng > priceEps {
				clv = clamp((2*b.Close-b.High-b.Low)/rng, -1, 1)
			} else if i > 0 && valid[i-1].Close > 0 {
				switch {
				case b.Close > valid[i-1].Close+priceEps:
					clv = 1
				case b.Close < valid[i-1].Close-priceEps:
					clv = -1
				}
			}
			clvs[i] = clv
			vol := float64(b.Volume)
			amt := b.Amount
			if !isFinite(amt) || amt <= 0 {
				amt = b.Close * vol
			}
			amts[i] = amt
			totalVol += vol
			totalAmt += amt
			signed := clv * vol
			cumFlow += signed
			if i < mid {
				firstHalfFlow += signed
			} else {
				secondHalfFlow += signed
				secondHalfVol += vol
			}
			if b.High > maxHigh {
				maxHigh = b.High
				maxHighIdx = i
			}
		}

		firstPx := valid[0].Open
		if firstPx <= 0 {
			firstPx = valid[0].Close
		}
		lastClose := valid[n-1].Close
		if totalVol > 0 && firstPx > 0 {
			out.Available = true
			retPct := (lastClose - firstPx) / firstPx * 100.0
			vwap := totalAmt / totalVol
			vwapSpread := 0.0
			if vwap > 0 {
				vwapSpread = (lastClose - vwap) / vwap * 100.0
			}
			cumOFINorm := clamp(cumFlow/totalVol, -1, 1)
			secondHalfNorm := cumOFINorm
			if secondHalfVol > 0 {
				secondHalfNorm = clamp(secondHalfFlow/secondHalfVol, -1, 1)
			}
			// 兼顾全窗累计流与后半段动量变化，捕捉「前半段拉升吸引跟风、后半段悄悄派发」
			effFlow := 0.5*cumOFINorm + 0.5*secondHalfNorm
			pNorm := clamp(retPct/5.0, -1, 1)
			divScore := clamp(0.5*(pNorm-effFlow), -1, 1)

			out.PriceReturnPct = floatPtr(retPct, 2)
			out.VWAP = floatPtr(vwap, 4)
			out.VWAPSpreadPct = floatPtr(vwapSpread, 2)
			out.CumOFINorm = floatPtr(cumOFINorm, 4)
			out.DivergenceScore = floatPtr(divScore, 4)

			recentHigh := maxHighIdx >= n-3
			if (recentHigh || retPct >= 1.0) && lastClose >= vwap-priceEps && (effFlow < -0.15 || (secondHalfFlow < 0 && secondHalfFlow < firstHalfFlow && cumOFINorm < 0.05)) && divScore >= 0.30 {
				out.BearishDivergence = true
				out.Reasons = append(out.Reasons, fmt.Sprintf("价升量流顶背离：涨幅+%.2f%%站上VWAP但累计OFI走弱(%.2f)", retPct, cumOFINorm))
			} else if retPct <= -1.0 && effFlow >= 0.20 && divScore <= -0.30 {
				out.BullishDivergence = true
				out.Reasons = append(out.Reasons, fmt.Sprintf("价跌流强底背离：跌幅%.2f%%但累计OFI持续净流入(+%.2f)", retPct, cumOFINorm))
			}

			// 1m 放量脉冲柱（>=2x 基线中位成交额）vs 常态散户基准柱拆解
			sortedAmt := append([]float64(nil), amts...)
			sort.Float64s(sortedAmt)
			medAmt := sortedAmt[(len(sortedAmt)-1)/2]
			if medAmt > 0 {
				thresh := 2.0 * medAmt
				var blkSigned, blkAmt, retSigned, retAmt float64
				for i := range valid {
					if amts[i] >= thresh {
						blkSigned += clvs[i] * amts[i]
						blkAmt += amts[i]
					} else {
						retSigned += clvs[i] * amts[i]
						retAmt += amts[i]
					}
				}
				if blkAmt > 0 {
					out.BlockImpulseFlow = floatPtr(clamp(blkSigned/blkAmt, -1, 1), 4)
				}
				if retAmt > 0 {
					out.RetailBaselineFlow = floatPtr(clamp(retSigned/retAmt, -1, 1), 4)
				}
				if out.BlockImpulseFlow != nil && out.RetailBaselineFlow != nil {
					spread := *out.BlockImpulseFlow - *out.RetailBaselineFlow
					out.BlockRetailSpread = floatPtr(spread, 4)
					if spread <= -0.45 && *out.BlockImpulseFlow < -0.20 {
						out.Reasons = append(out.Reasons, fmt.Sprintf("大单脉冲派发与散户背离(spread=%.2f)", spread))
					} else if spread >= 0.45 && *out.BlockImpulseFlow > 0.20 {
						out.Reasons = append(out.Reasons, fmt.Sprintf("大单脉冲吸筹领跑常态流(spread=+%.2f)", spread))
					}
				}
			}
		}
	}

	// 2. 涨停封单衰减率（连续涨停快照中买一封单额由峰值的衰减速度 %/分钟）
	if isFinite(in.UpLimit) && in.UpLimit > 0 && len(in.Snapshots) >= 2 {
		snaps := make([]Snapshot, len(in.Snapshots))
		copy(snaps, in.Snapshots)
		sort.Slice(snaps, func(i, j int) bool { return snaps[i].Time.Before(snaps[j].Time) })

		latest := snaps[len(snaps)-1]
		latestBidPx, latestBidVol := latest.Bid1()
		_, latestAskVol := latest.Ask1()
		if latest.Last >= in.UpLimit-priceEps && latestBidPx >= in.UpLimit-priceEps && latestAskVol == 0 {
			out.AtLimitUp = true
			out.Available = true
			currSeal := latestBidPx * float64(latestBidVol)

			// 回溯连续封板尾段（最多 10 分钟窗口），寻找峰值封单
			cutoff := latest.Time.Add(-10 * time.Minute)
			peakSeal := currSeal
			peakTime := latest.Time
			foundEarlier := false
			for i := len(snaps) - 2; i >= 0; i-- {
				s := snaps[i]
				if s.Time.Before(cutoff) {
					break
				}
				bp, bv := s.Bid1()
				_, av := s.Ask1()
				if s.Last < in.UpLimit-priceEps || bp < in.UpLimit-priceEps || av != 0 {
					break
				}
				seal := bp * float64(bv)
				if seal >= peakSeal {
					peakSeal = seal
					peakTime = s.Time
					foundEarlier = true
				}
			}
			if foundEarlier && peakSeal > 0 {
				dtMin := latest.Time.Sub(peakTime).Minutes()
				if dtMin > 1e-4 {
					totalDecay := clamp((peakSeal-currSeal)/peakSeal, -1, 1)
					ratePerMin := (totalDecay / dtMin) * 100.0
					out.SealDecayRate = floatPtr(ratePerMin, 2)
					if totalDecay >= 0.45 || (totalDecay >= 0.25 && ratePerMin >= 15.0) {
						out.ImminentBreakWarn = true
						out.Reasons = append(out.Reasons, fmt.Sprintf("涨停封单急剧衰减：累计回落%.1f%%（%.1f%%/分），预警即将炸板", totalDecay*100, ratePerMin))
					}
				}
			}
		}
	}

	return out
}
