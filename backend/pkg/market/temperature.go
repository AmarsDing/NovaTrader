package market

import (
	"math"
	"sort"
	"time"
)

// 市场温度：把涨跌广度、涨停质量、量能、波动、外围五个分项各自换算成
// 「在过去一段时间同一时刻里排第几」，再加权成 0–100 的读数。
//
// 与固定阈值相比解决三件事：
//  1. 时刻不可比。09:35 只有十几只涨停很正常，拿收盘口径的「少于 30 只」去套会每天早上报冰点。
//     这里只和历史上同一交易分钟比，历史日的取值用前后两个检查点插值。
//  2. 年代不可比。成交额、涨停家数的常态会随市场容量和涨跌停制度变化，滚动分位自动跟随。
//  3. 来回跳。读数先按经过的交易时间平滑，档位切换要越过缓冲带并连续确认，跨两档的急变才立即切。
//
// 因果性：某一时点只用更早交易日的历史和本时点的读数；状态由按时间顺序重放得到，
// 因此追加未来数据不会改变过去的结果（TestTemperaturePrefixInvariant）。

// TemperatureObs 是一个时点的原始读数。nil 表示没取到。
type TemperatureObs struct {
	TradeDate  time.Time
	AsOf       time.Time
	Breadth    *float64 // (涨−跌)/(涨+跌+平)
	LimitNet   *float64 // 涨停家数 − 跌停家数
	SealRate   *float64 // 1 − 炸板率
	Profit     *float64 // 昨日涨停今日平均涨幅，%
	Height     *float64 // 最高连板
	Amount     *float64 // 截至此刻的成交额
	Volatility *float64 // 指数已实现波动，越高越冷
	Overseas   *float64 // 外围风险偏好，越高越暖
	Stale      bool
}

// 截面少于这么多只股票，说明行情没拉全，不参与比较。
const temperatureMinUniverse = 1000

// ObsFromSentiment 从情绪截面取出温度读数。截面不完整时第二个返回值为 false。
func ObsFromSentiment(s Sentiment) (TemperatureObs, bool) {
	n := s.Advance + s.Decline + s.Flat
	if n < temperatureMinUniverse {
		return TemperatureObs{}, false
	}
	f := func(v float64) *float64 { return &v }
	o := TemperatureObs{
		TradeDate: s.TradeDate, AsOf: s.AsOf, Stale: s.Stale,
		Breadth:  f(float64(s.Advance-s.Decline) / float64(n)),
		LimitNet: f(float64(s.UpCount - s.DownCount)),
		Height:   f(float64(s.MaxHeight)),
	}
	if s.Amount > 0 {
		o.Amount = f(s.Amount)
	}
	if s.UpCount+s.BrokenCount >= 5 {
		o.SealRate = f(1 - s.BrokenRate)
	}
	// 库里没有样本数列，恰为 0 只可能是没有样本。
	if s.ProfitSample > 0 || s.ProfitEffect != 0 {
		o.Profit = f(s.ProfitEffect)
	}
	return o, true
}

// TemperatureLevel 是温度档位。
type TemperatureLevel string

const (
	LevelFreezing TemperatureLevel = "freezing"
	LevelCool     TemperatureLevel = "cool"
	LevelNeutral  TemperatureLevel = "neutral"
	LevelWarm     TemperatureLevel = "warm"
	LevelOverheat TemperatureLevel = "overheat"
)

var temperatureLevels = []TemperatureLevel{LevelFreezing, LevelCool, LevelNeutral, LevelWarm, LevelOverheat}

// TemperatureConfig 是温度算法参数，零值取默认。
type TemperatureConfig struct {
	LookbackDays int        // 滚动窗口，交易日，默认 120
	MinDays      int        // 某分项至少要有的历史天数，默认 20
	SmoothMin    float64    // 平滑时间常数，交易分钟，默认 45
	OvernightMin float64    // 隔夜折算成多少交易分钟，默认 60
	Bounds       [4]float64 // 档位边界，默认 20/40/60/80
	Band         float64    // 边界两侧的缓冲带，默认 4
	Confirm      int        // 切换所需的连续确认次数，默认 2
	MinConf      float64    // 置信度低于此值时只报温度、不切档，默认 0.3
	Weights      map[string]float64
}

// 分项键。
const (
	TempBreadth    = "breadth"
	TempLimit      = "limit_quality"
	TempVolume     = "volume"
	TempVolatility = "volatility"
	TempOverseas   = "overseas"
)

var temperatureParts = []struct{ key, name string }{
	{TempBreadth, "涨跌广度"}, {TempLimit, "涨停质量"}, {TempVolume, "量能"}, {TempVolatility, "波动"}, {TempOverseas, "外围"},
}

func (c TemperatureConfig) withDefaults() TemperatureConfig {
	if c.LookbackDays <= 0 {
		c.LookbackDays = 120
	}
	if c.MinDays <= 0 {
		c.MinDays = 20
	}
	if c.SmoothMin <= 0 {
		c.SmoothMin = 45
	}
	if c.OvernightMin <= 0 {
		c.OvernightMin = 60
	}
	if c.Bounds == ([4]float64{}) {
		c.Bounds = [4]float64{20, 40, 60, 80}
	}
	if c.Band <= 0 {
		c.Band = 4
	}
	if c.Confirm <= 0 {
		c.Confirm = 2
	}
	if c.MinConf <= 0 {
		c.MinConf = 0.3
	}
	if len(c.Weights) == 0 {
		c.Weights = map[string]float64{TempBreadth: 0.25, TempLimit: 0.35, TempVolume: 0.15, TempVolatility: 0.10, TempOverseas: 0.15}
	}
	return c
}

// TemperatureComponent 是一个分项。Percentile 已统一成「越大越暖」。
type TemperatureComponent struct {
	Key          string   `json:"key"`
	Name         string   `json:"name"`
	Percentile   *float64 `json:"percentile"`   // 0–100，nil 表示没有读数或历史不足
	Contribution *float64 `json:"contribution"` // 对温度的贡献，各项之和 + 50 = Raw
	Weight       float64  `json:"weight"`       // 缺项剔除后重新归一的权重
	Samples      int      `json:"samples"`      // 参与比较的历史天数
}

// TemperaturePoint 是一个时点的温度。
type TemperaturePoint struct {
	TradeDate    time.Time              `json:"trade_date"`
	AsOf         time.Time              `json:"as_of"`
	Available    bool                   `json:"available"`
	Reason       string                 `json:"reason,omitempty"`
	Temperature  *float64               `json:"temperature"` // 平滑后的读数，0–100
	Raw          *float64               `json:"raw"`         // 未平滑
	Level        TemperatureLevel       `json:"level,omitempty"`
	LevelSince   time.Time              `json:"level_since,omitzero"`
	PendingLevel TemperatureLevel       `json:"pending_level,omitempty"` // 正在确认中的新档位
	Trend        string                 `json:"trend,omitempty"`         // rising / falling / flat，相对上一交易日最后读数
	Confidence   float64                `json:"confidence"`              // 0–1
	Components   []TemperatureComponent `json:"components"`
	HistoryDays  int                    `json:"history_days"`
	Stale        bool                   `json:"stale"`
}

// sessionMinute 把时刻换成当日第几个交易分钟（0–240），午休归 120，15:00 以后归 240。
func sessionMinute(t time.Time) float64 {
	sec := float64(shanghaiSecOfDay(t))
	am := (sec - (9*3600 + 30*60)) / 60
	if am <= 0 {
		return 0
	}
	if am <= 120 {
		return am
	}
	pm := (sec - 13*3600) / 60
	return 120 + clamp(pm, 0, 120)
}

type tempField func(*TemperatureObs) *float64

var (
	limitFields = []tempField{
		func(o *TemperatureObs) *float64 { return o.LimitNet },
		func(o *TemperatureObs) *float64 { return o.SealRate },
		func(o *TemperatureObs) *float64 { return o.Profit },
		func(o *TemperatureObs) *float64 { return o.Height },
	}
	breadthField    = func(o *TemperatureObs) *float64 { return o.Breadth }
	amountField     = func(o *TemperatureObs) *float64 { return o.Amount }
	volatilityField = func(o *TemperatureObs) *float64 { return o.Volatility }
	overseasField   = func(o *TemperatureObs) *float64 { return o.Overseas }
)

type tempDay struct {
	date time.Time
	obs  []TemperatureObs
}

// at 取这一天第 m 个交易分钟的读数：前后都有检查点就线性插值，否则只接受 5 分钟以内的邻近点。
// 只对已经过去的交易日调用，插值用到的「后一个检查点」同样早于当前时点。
func (d *tempDay) at(f tempField, m float64) (float64, bool) {
	const near = 5
	var loV, hiV float64
	loM, hiM := -1.0, -1.0
	for i := range d.obs {
		v := f(&d.obs[i])
		if v == nil || !isFinite(*v) {
			continue
		}
		x := sessionMinute(d.obs[i].AsOf)
		if x <= m {
			loM, loV = x, *v
		} else if hiM < 0 {
			hiM, hiV = x, *v
		}
	}
	switch {
	case loM >= 0 && loM == m:
		return loV, true
	case loM >= 0 && hiM >= 0:
		return loV + (hiV-loV)*(m-loM)/(hiM-loM), true
	case loM >= 0 && m-loM <= near:
		return loV, true
	case hiM >= 0 && hiM-m <= near:
		return hiV, true
	}
	return 0, false
}

// percentileRank 是中位秩分位，(0,1)。相同取值各算一半，避免大量并列时偏向一端。
func percentileRank(hist []float64, v float64) float64 {
	var less, eq float64
	for _, h := range hist {
		switch {
		case h < v-1e-12:
			less++
		case h <= v+1e-12:
			eq++
		}
	}
	return (less + 0.5*eq + 0.5) / (float64(len(hist)) + 1)
}

// ComputeTemperature 按时间顺序重放 obs，返回每个时点的温度。obs 不要求有序；同一 as_of 只取最后一条。
// 重放使结果不依赖任何落库状态：同样的历史必然得到同样的档位。
func ComputeTemperature(obs []TemperatureObs, cfg TemperatureConfig) []TemperaturePoint {
	cfg = cfg.withDefaults()
	rows := append([]TemperatureObs(nil), obs...)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].AsOf.Before(rows[j].AsOf) })

	var past []tempDay // 已经过去的交易日
	var today tempDay
	var out []TemperaturePoint
	st := temperatureState{level: -1}
	for i := range rows {
		if i+1 < len(rows) && rows[i+1].AsOf.Equal(rows[i].AsOf) {
			continue
		}
		o := rows[i]
		day := dateOf(o.AsOf)
		if !today.date.Equal(day) {
			if len(today.obs) > 0 {
				past = append(past, today)
				if len(past) > cfg.LookbackDays {
					past = past[len(past)-cfg.LookbackDays:]
				}
			}
			today = tempDay{date: day}
		}
		p := temperatureAt(&o, past, cfg)
		st.apply(&p, cfg)
		out = append(out, p)
		today.obs = append(today.obs, o)
	}
	return out
}

func temperatureAt(o *TemperatureObs, past []tempDay, cfg TemperatureConfig) TemperaturePoint {
	p := TemperaturePoint{TradeDate: dateOf(o.AsOf), AsOf: o.AsOf, Stale: o.Stale, HistoryDays: len(past)}
	m := sessionMinute(o.AsOf)
	rank := func(f tempField) (float64, int, bool) {
		cur := f(o)
		if cur == nil || !isFinite(*cur) {
			return 0, 0, false
		}
		hist := make([]float64, 0, len(past))
		for i := range past {
			if v, ok := past[i].at(f, m); ok {
				hist = append(hist, v)
			}
		}
		if len(hist) < cfg.MinDays {
			return 0, len(hist), false
		}
		return percentileRank(hist, *cur), len(hist), true
	}

	pct := map[string]float64{}
	samples := map[string]int{}
	put := func(key string, v float64, n int, ok bool) {
		samples[key] = n
		if ok {
			pct[key] = v
		}
	}
	b, n, ok := rank(breadthField)
	put(TempBreadth, b, n, ok)

	var sum float64
	var cnt, minN int
	for _, f := range limitFields {
		if v, k, fok := rank(f); fok {
			sum += v
			cnt++
			if minN == 0 || k < minN {
				minN = k
			}
		}
	}
	if cnt >= 2 { // 只剩一个子项时不足以称为「质量」
		put(TempLimit, sum/float64(cnt), minN, true)
	}

	if v, k, vok := rank(amountField); vok {
		// 放量上涨是热，放量下跌是恐慌：广度落到中位以下时，放量的加分逐渐减到零再变成减分。
		if hb, has := pct[TempBreadth]; has && v > 0.5 && hb < 0.5 {
			v = 0.5 + (v-0.5)*clamp(4*hb-1, -1, 1)
		}
		put(TempVolume, v, k, true)
	} else {
		put(TempVolume, 0, k, false)
	}
	v, n, ok := rank(volatilityField)
	put(TempVolatility, 1-v, n, ok)
	v, n, ok = rank(overseasField)
	put(TempOverseas, v, n, ok)

	var total, avail float64
	for _, part := range temperatureParts {
		total += cfg.Weights[part.key]
		if _, has := pct[part.key]; has {
			avail += cfg.Weights[part.key]
		}
	}
	var mean, disp float64
	minSample := cfg.LookbackDays
	for _, part := range temperatureParts {
		c := TemperatureComponent{Key: part.key, Name: part.name, Samples: samples[part.key]}
		if q, has := pct[part.key]; has && avail > 0 {
			c.Weight = roundMicro(cfg.Weights[part.key]/avail, 4)
			w := cfg.Weights[part.key] / avail
			mean += w * q
			c.Percentile = floatPtr(q*100, 1)
			c.Contribution = floatPtr(w*(q-0.5)*100, 2)
			if c.Samples < minSample {
				minSample = c.Samples
			}
		}
		p.Components = append(p.Components, c)
	}
	// 广度和涨停质量都没有时，剩下的分项说明不了内盘情绪。
	_, hasB := pct[TempBreadth]
	_, hasL := pct[TempLimit]
	if avail <= 0 || total <= 0 || (!hasB && !hasL) {
		p.Reason = "insufficient_history"
		if o.Breadth == nil {
			p.Reason = "no_breadth"
		}
		return p
	}
	for _, part := range temperatureParts {
		if q, has := pct[part.key]; has {
			disp += cfg.Weights[part.key] / avail * (q - mean) * (q - mean)
		}
	}
	p.Available = true
	p.Raw = floatPtr(mean*100, 2)
	// 置信度 = 分项覆盖 × 历史长度 × 分项一致性 × 新鲜度。
	conf := avail / total
	conf *= math.Sqrt(clamp(float64(minSample)/60, 0, 1))
	conf *= 0.5 + 0.5*(1-clamp(math.Sqrt(disp)/0.5, 0, 1))
	if o.Stale {
		conf *= 0.5
	}
	p.Confidence = roundMicro(conf, 3)
	return p
}

type temperatureState struct {
	has       bool
	value     float64
	asOf      time.Time
	prevClose float64 // 上一交易日最后读数
	hasClose  bool
	level     int
	since     time.Time
	pendDir   int
	pendCount int
}

func (st *temperatureState) apply(p *TemperaturePoint, cfg TemperatureConfig) {
	if p.Raw == nil {
		return
	}
	raw := *p.Raw
	if !st.has {
		st.value, st.has = raw, true
	} else {
		dt := sessionMinute(p.AsOf) - sessionMinute(st.asOf)
		if !sameDay(p.AsOf, st.asOf) {
			st.prevClose, st.hasClose = st.value, true
			dt = 240 - sessionMinute(st.asOf) + cfg.OvernightMin + sessionMinute(p.AsOf)
		}
		st.value += (1 - math.Exp(-math.Max(dt, 0)/cfg.SmoothMin)) * (raw - st.value)
	}
	st.asOf = p.AsOf
	p.Temperature = floatPtr(st.value, 2)
	if st.hasClose {
		switch d := st.value - st.prevClose; {
		case d >= 5:
			p.Trend = "rising"
		case d <= -5:
			p.Trend = "falling"
		default:
			p.Trend = "flat"
		}
	}
	st.step(p, cfg)
	if st.level >= 0 {
		p.Level, p.LevelSince = temperatureLevels[st.level], st.since
	}
}

// step 更新档位：越过边界外的缓冲带才算有效信号，连续 Confirm 次同向才切换；跨两档以上视为急变，立即切换。
func (st *temperatureState) step(p *TemperaturePoint, cfg TemperatureConfig) {
	if st.level < 0 {
		st.level, st.since = 0, p.AsOf
		for st.level < 4 && st.value >= cfg.Bounds[st.level] {
			st.level++
		}
		return
	}
	target := st.level
	for target < 4 && st.value >= cfg.Bounds[target]+cfg.Band {
		target++
	}
	for target > 0 && st.value < cfg.Bounds[target-1]-cfg.Band {
		target--
	}
	if target == st.level {
		st.pendDir, st.pendCount = 0, 0
		return
	}
	if p.Confidence < cfg.MinConf {
		p.PendingLevel = temperatureLevels[target]
		return
	}
	dir := 1
	if target < st.level {
		dir = -1
	}
	if dir != st.pendDir {
		st.pendDir, st.pendCount = dir, 0
	}
	st.pendCount++
	if jump := (target - st.level) * dir; jump >= 2 || st.pendCount >= cfg.Confirm {
		st.level, st.since = target, p.AsOf
		st.pendDir, st.pendCount = 0, 0
		return
	}
	p.PendingLevel = temperatureLevels[target]
}

// RealizedVol 由升序日收盘算最近 n 日对数收益的标准差（%）。不足 n+1 个收盘返回 nil。
func RealizedVol(closes []float64, n int) *float64 {
	if n < 2 || len(closes) < n+1 {
		return nil
	}
	c := closes[len(closes)-n-1:]
	r := make([]float64, 0, n)
	var sum float64
	for i := 1; i < len(c); i++ {
		if c[i] <= 0 || c[i-1] <= 0 {
			return nil
		}
		x := math.Log(c[i]/c[i-1]) * 100
		r = append(r, x)
		sum += x
	}
	mean := sum / float64(n)
	var ss float64
	for _, x := range r {
		ss += (x - mean) * (x - mean)
	}
	return floatPtr(math.Sqrt(ss/float64(n-1)), 4)
}
