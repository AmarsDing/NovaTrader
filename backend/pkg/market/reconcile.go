package market

import (
	"fmt"
	"math"
)

// ValidTradedBar 以元、股核对单根有成交 K 线的均价。四位小数的源允许每股十万分之一元的舍入。
func ValidTradedBar(p []float64) bool { return ValidPriceVolume(p, false) }
func ValidPriceVolume(p []float64, separateTurnover bool) bool {
	if len(p) != 6 {
		return false
	}
	for _, v := range p {
		if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	o, h, l, c, q, a := p[0], p[1], p[2], p[3], p[4], p[5]
	tol := math.Max(1, q*0.00001)
	return q == math.Trunc(q) && q < 1e12 && l <= math.Min(o, c) && h >= math.Max(o, c) && (separateTurnover || a >= q*l-tol && a <= q*h+tol)
}

// CheckSession 约定日线为开、高、低、收、股、元。分钟线在相同六列前加从 0 起的时段序号。
// 无成交时段仅在全天四价、股数和金额核平后才可做空标记。
func CheckSession(p []float64, bars [][]float64) error {
	if len(p) < 6 || !ValidTradedBar(p[:6]) {
		return fmt.Errorf("日线无效")
	}
	if len(bars) == 0 || len(bars) > 240 {
		return fmt.Errorf("分钟数无效")
	}
	last, hi, lo, q, a := -1, 0., math.Inf(1), 0., 0.
	for _, b := range bars {
		if len(b) != 7 || b[0] != math.Trunc(b[0]) || b[0] <= float64(last) || b[0] >= 240 || !ValidTradedBar(b[1:]) {
			return fmt.Errorf("分钟或均价无效")
		}
		last = int(b[0])
		hi = math.Max(hi, b[2])
		lo = math.Min(lo, b[3])
		q += b[5]
		a += b[6]
	}
	if bars[0][1] != p[0] || hi != p[1] || lo != p[2] || bars[len(bars)-1][4] != p[3] || q != p[4] || math.Abs(a-p[5]) > math.Max(1, p[5]*1e-6) {
		return fmt.Errorf("全天价量未核平")
	}
	return nil
}
