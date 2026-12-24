package backtest

import (
	"fmt"
	"math"
)

// SegMoment 是一段日收益（已扣无风险利率）的天数、和、平方和。合并任意几段后可以精确算出拼接序列的 Sharpe。
type SegMoment [3]float64

// segmentMoments 与 segmentSharpe 用同样的切段方式。净值出现非有限值或爆仓时返回 nil。
func segmentMoments(eq []EquityPoint, initial float64, seg int, riskFree float64) []SegMoment {
	if seg < 4 || seg%2 != 0 || initial <= 0 || len(eq) < seg*2 {
		return nil
	}
	n := len(eq)
	out := make([]SegMoment, seg)
	for j := range out {
		for i := j * n / seg; i < (j+1)*n/seg; i++ {
			prev := initial
			if i > 0 {
				prev = eq[i-1].Equity
			}
			if prev <= 0 {
				return nil
			}
			r := eq[i].Equity/prev - 1 - riskFree/tradingDaysPerYear
			if !isFinite(r) {
				return nil
			}
			out[j][0]++
			out[j][1] += r
			out[j][2] += r * r
		}
	}
	return out
}

// joinedSharpe 是若干段拼接后的日频 Sharpe。没有波动（始终空仓）记 0：不赚不亏，可以参与排名。
func joinedSharpe(row []SegMoment, pick []bool, want bool) float64 {
	var n, sum, sq float64
	for j, m := range row {
		if pick[j] == want {
			n, sum, sq = n+m[0], sum+m[1], sq+m[2]
		}
	}
	if n < 2 {
		return 0
	}
	mean := sum / n
	sd := math.Sqrt(math.Max(0, (sq-n*mean*mean)/(n-1)))
	if sd < 1e-6 {
		return 0
	}
	return mean / sd
}

// CSCVMoments 按 CSCV 原文计算 PBO：每个切分把入选的段拼成一条收益序列再算 Sharpe。
// 对各段 Sharpe 取平均（CSCV 的旧矩阵口径）会让低波动段的比值主导排名，独立算例里 PBO 0.13 被算成 0.04。
func CSCVMoments(rows [][]SegMoment) (*PboResult, error) {
	if len(rows) == 0 {
		return nil, fmt.Errorf("%w: no rows", ErrPBOInvalid)
	}
	s := len(rows[0])
	for c, row := range rows {
		if len(row) != s {
			return nil, fmt.Errorf("%w: row %d has %d segments, want %d", ErrPBOInvalid, c, len(row), s)
		}
	}
	return cscv(len(rows), s, func(c int, pick []bool) (float64, float64) {
		return joinedSharpe(rows[c], pick, true), joinedSharpe(rows[c], pick, false)
	})
}

// PointsPBO 计算一次参数搜索的 PBO，候选池只含有效点。
// 旧报告没有 SegMoments，退回段 Sharpe 矩阵；两种口径不混用。
func PointsPBO(pts []Point) (*PboResult, error) {
	var moments [][]SegMoment
	var legacy [][]float64
	valid := 0
	for _, p := range pts {
		if !p.Valid {
			continue
		}
		valid++
		if len(p.SegMoments) >= 4 && (len(moments) == 0 || len(p.SegMoments) == len(moments[0])) {
			moments = append(moments, p.SegMoments)
		}
		if len(p.Segments) >= 4 && (len(legacy) == 0 || len(p.Segments) == len(legacy[0])) {
			legacy = append(legacy, p.Segments)
		}
	}
	if len(moments) > 0 {
		return CSCVMoments(moments)
	}
	if len(legacy) > 0 {
		return CSCV(legacy)
	}
	return nil, fmt.Errorf("%w: %d valid points, none with segments", ErrPBOInsufficient, valid)
}
