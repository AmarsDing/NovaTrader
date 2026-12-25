package impact

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Forecast 是发出时就冻结的一次预测。任何字段事后改动，Verify 都会失败。
type Forecast struct {
	ID           string    `json:"id"`
	EventID      string    `json:"event_id"`
	Symbol       string    `json:"symbol"`
	Type         string    `json:"type"`
	CoefVersion  string    `json:"coef_version"`
	IssuedAt     time.Time `json:"issued_at"`
	Horizon      int       `json:"horizon_days"`
	DueAt        time.Time `json:"due_at"`
	PointBP      float64   `json:"point_bp"`
	Lo80         float64   `json:"pred_lo80_bp"`
	Hi80         float64   `json:"pred_hi80_bp"`
	ProbPositive float64   `json:"prob_positive"`
	Action       Action    `json:"action"`
	Digest       string    `json:"digest"`
}

func (f Forecast) digest() string {
	s := fmt.Sprintf("%s|%s|%s|%s|%s|%d|%d|%d|%.6f|%.6f|%.6f|%.8f|%s", f.ID, f.EventID, f.Symbol, f.Type, f.CoefVersion,
		f.IssuedAt.UnixNano(), f.Horizon, f.DueAt.UnixNano(), f.PointBP, f.Lo80, f.Hi80, f.ProbPositive, f.Action)
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Freeze 校验并封存预测。
func Freeze(f Forecast) (Forecast, error) {
	switch {
	case f.ID == "" || f.EventID == "" || f.Symbol == "":
		return f, errors.New("impact: forecast needs id, event and symbol")
	case f.Horizon <= 0 || !f.DueAt.After(f.IssuedAt):
		return f, errors.New("impact: forecast due time must be after issue time")
	case !finite(f.PointBP) || !finite(f.Lo80) || !finite(f.Hi80) || f.Lo80 > f.PointBP || f.Hi80 < f.PointBP:
		return f, errors.New("impact: forecast interval must contain the point")
	case !(f.ProbPositive >= 0 && f.ProbPositive <= 1):
		return f, errors.New("impact: probability out of range")
	}
	f.Digest = f.digest()
	return f, nil
}

// Verify 检查预测自冻结后有没有被改过。
func (f Forecast) Verify() bool { return f.Digest != "" && f.Digest == f.digest() }

// Settlement 是到期对账的结果，另存一行，不回写预测。
type Settlement struct {
	Forecast   Forecast  `json:"forecast"`
	RealizedBP float64   `json:"realized_bp"`
	SettledAt  time.Time `json:"settled_at"`
}

// Settle 到期对账。没到期、被改过、或实际收益缺失都拒绝。
func Settle(f Forecast, realizedBP *float64, at time.Time) (Settlement, error) {
	if !f.Verify() {
		return Settlement{}, errors.New("impact: forecast was modified after it was frozen")
	}
	if at.Before(f.DueAt) {
		return Settlement{}, errors.New("impact: forecast is not due yet")
	}
	if realizedBP == nil || !finite(*realizedBP) {
		return Settlement{}, errors.New("impact: realized return is missing")
	}
	return Settlement{Forecast: f, RealizedBP: *realizedBP, SettledAt: at}, nil
}

// Bucket 是可靠性曲线的一格。
type Bucket struct {
	Lo        float64 `json:"lo"`
	Hi        float64 `json:"hi"`
	N         int     `json:"n"`
	Predicted float64 `json:"predicted"`
	Observed  float64 `json:"observed"`
}

// Calibration 是一组已对账预测的体检结果。
type Calibration struct {
	N          int      `json:"n"`
	Dates      int      `json:"n_dates"`
	Coverage80 float64  `json:"coverage80"`
	CoverageLo float64  `json:"coverage_lo"` // 覆盖率自身的 90% 区间（按独立日期数）
	CoverageHi float64  `json:"coverage_hi"`
	HitRate    float64  `json:"hit_rate"`
	Brier      float64  `json:"brier"`
	BrierSkill float64  `json:"brier_skill"` // 相对「永远猜 50%」的改善，≤0 表示没用
	RankIC     float64  `json:"rank_ic"`
	RecentGain float64  `json:"recent_gain_bp"` // 最近 60 个独立日期按预测方向的平均收益
	Buckets    []Bucket `json:"buckets"`
	// Ready 为假表示样本还不够下结论；Passed 为真才允许加分；Demote 为真时该类别退回只提示。
	Ready   bool     `json:"ready"`
	Passed  bool     `json:"passed"`
	Demote  bool     `json:"demote"`
	Reasons []string `json:"reasons"`
}

const (
	calibMinDates   = 30
	calibRecentDays = 60
)

// Calibrate 统计覆盖率、方向命中与 Brier 分，并按规则决定是否降级。同日多条只按独立日期计样本量。
func Calibrate(rows []Settlement) Calibration {
	var c Calibration
	rows = append([]Settlement(nil), rows...)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Forecast.IssuedAt.Before(rows[j].Forecast.IssuedAt) })
	c.N = len(rows)
	if c.N == 0 {
		c.Reasons = []string{"还没有到期的预测"}
		return c
	}
	covered, hits, dirs := 0, 0, 0
	buckets := make([]Bucket, 5)
	for i := range buckets {
		buckets[i].Lo, buckets[i].Hi = float64(i)/5, float64(i+1)/5
	}
	gain := map[int][]float64{}
	var days []int
	pred, real := make([]float64, c.N), make([]float64, c.N)
	for i, r := range rows {
		f := r.Forecast
		pred[i], real[i] = f.PointBP, r.RealizedBP
		if r.RealizedBP >= f.Lo80 && r.RealizedBP <= f.Hi80 {
			covered++
		}
		if f.PointBP != 0 && r.RealizedBP != 0 {
			dirs++
			if f.PointBP*r.RealizedBP > 0 {
				hits++
			}
		}
		y := 0.0
		if r.RealizedBP > 0 {
			y = 1
		}
		c.Brier += (f.ProbPositive - y) * (f.ProbPositive - y)
		b := &buckets[min(4, int(f.ProbPositive*5))]
		b.N++
		b.Predicted += f.ProbPositive
		b.Observed += y
		k := dayKey(f.IssuedAt)
		if _, ok := gain[k]; !ok {
			days = append(days, k)
		}
		gain[k] = append(gain[k], r.RealizedBP*sign(f.PointBP))
	}
	n := float64(c.N)
	c.Dates = len(days)
	c.Coverage80 = float64(covered) / n
	c.CoverageLo, c.CoverageHi = wilson(c.Coverage80, float64(c.Dates), 1.645)
	if dirs > 0 {
		c.HitRate = float64(hits) / float64(dirs)
	}
	c.Brier /= n
	c.BrierSkill = 1 - c.Brier/0.25
	for i := range buckets {
		if buckets[i].N > 0 {
			buckets[i].Predicted /= float64(buckets[i].N)
			buckets[i].Observed /= float64(buckets[i].N)
			c.Buckets = append(c.Buckets, buckets[i])
		}
	}
	c.RankIC = spearman(pred, real)
	recent := days[max(0, len(days)-calibRecentDays):]
	for _, d := range recent {
		s := 0.0
		for _, g := range gain[d] {
			s += g
		}
		c.RecentGain += s / float64(len(gain[d]))
	}
	c.RecentGain /= float64(len(recent))

	c.Ready = c.Dates >= calibMinDates
	if !c.Ready {
		c.Reasons = append(c.Reasons, fmt.Sprintf("独立日期只有 %d 天，不足 %d 天，暂不评价", c.Dates, calibMinDates))
		return c
	}
	if c.Coverage80 < 0.70 {
		c.Reasons = append(c.Reasons, fmt.Sprintf("80%% 区间实际只覆盖 %.0f%%，区间给窄了", c.Coverage80*100))
	}
	if c.Brier > 0.25 {
		c.Reasons = append(c.Reasons, fmt.Sprintf("Brier %.3f，比永远猜五五开还差", c.Brier))
	}
	if c.RecentGain <= 0 {
		c.Reasons = append(c.Reasons, "近期按预测方向的平均收益不为正")
	}
	c.Demote = len(c.Reasons) > 0
	c.Passed = !c.Demote && c.Dates >= minDatesA
	if c.Coverage80 > 0.90 {
		c.Reasons = append(c.Reasons, fmt.Sprintf("80%% 区间实际覆盖 %.0f%%，区间偏宽，可以收窄", c.Coverage80*100))
	}
	if !c.Demote && !c.Passed {
		c.Reasons = append(c.Reasons, fmt.Sprintf("合格，但独立日期 %d 天，满 %d 天才允许加分", c.Dates, minDatesA))
	}
	return c
}

func (c Calibration) String() string {
	return fmt.Sprintf("n=%d 日期=%d 覆盖=%.0f%% 命中=%.0f%% Brier=%.3f %s", c.N, c.Dates, c.Coverage80*100, c.HitRate*100, c.Brier, strings.Join(c.Reasons, "；"))
}

func wilson(p, n, z float64) (lo, hi float64) {
	if n <= 0 {
		return 0, 1
	}
	d := 1 + z*z/n
	mid := (p + z*z/(2*n)) / d
	half := z * math.Sqrt(p*(1-p)/n+z*z/(4*n*n)) / d
	return clamp(mid-half, 0, 1), clamp(mid+half, 0, 1)
}

func ranks(x []float64) []float64 {
	idx := make([]int, len(x))
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(a, b int) bool { return x[idx[a]] < x[idx[b]] })
	out := make([]float64, len(x))
	for i := 0; i < len(idx); {
		j := i
		for j+1 < len(idx) && x[idx[j+1]] == x[idx[i]] {
			j++
		}
		for k := i; k <= j; k++ {
			out[idx[k]] = float64(i+j) / 2
		}
		i = j + 1
	}
	return out
}

func spearman(a, b []float64) float64 {
	if len(a) < 3 {
		return 0
	}
	ra, rb := ranks(a), ranks(b)
	var ma, mb float64
	for i := range ra {
		ma += ra[i]
		mb += rb[i]
	}
	n := float64(len(ra))
	ma, mb = ma/n, mb/n
	var sab, saa, sbb float64
	for i := range ra {
		sab += (ra[i] - ma) * (rb[i] - mb)
		saa += (ra[i] - ma) * (ra[i] - ma)
		sbb += (rb[i] - mb) * (rb[i] - mb)
	}
	if saa == 0 || sbb == 0 {
		return 0
	}
	return sab / math.Sqrt(saa*sbb)
}
