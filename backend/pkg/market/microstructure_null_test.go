package market

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

func noiseBars(r *rand.Rand, n int) []Bar {
	px := 10.0
	var bs []Bar
	for i := 0; i < n; i++ {
		o := px
		px *= math.Exp(r.NormFloat64() * 0.001)
		bs = append(bs, Bar{Time: at("09:30:00").Add(time.Duration(i%240) * time.Minute).AddDate(0, 0, i/240), Open: o, High: math.Max(o, px), Low: math.Min(o, px), Close: px, Volume: int64(1000 + r.Intn(9000))})
	}
	return bs
}

// 纯噪声下各指标的误报率。这些数进了交易理由，没有信号时必须安静。
func TestIndicatorsQuietUnderNoise(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	const m = 400
	te, vp, vpN, cu := 0.0, 0, 0, 0
	for k := 0; k < m; k++ {
		x, y := make([]float64, 20), make([]float64, 20)
		for i := range x {
			x[i], y[i] = r.NormFloat64(), r.NormFloat64()
		}
		te += *ComputeTransferEntropy(x, y, 3).TE
		v := ComputeVPIN(noiseBars(r, 240), VPINConfig{WindowBuckets: 20, MinBuckets: 5})
		if v.PercentileRank != nil {
			t.Fatal("单日 40 桶、窗口 20 不足以给分位")
		}
		if k%8 == 0 { // 五日样本，按每日 50 桶
			v = ComputeVPIN(noiseBars(r, 1200), VPINConfig{BucketVolume: 5500 * 240 / 50, WindowBuckets: 20, MinBuckets: 5})
			vpN++
			if *v.PercentileRank > 90 {
				vp++
			}
		}
		z := make([]float64, 240)
		for i := range z {
			z[i] = r.NormFloat64() * 0.001
		}
		for j := 10; j <= 240; j += 5 {
			if ComputeEWMACUSUM(z[:j], EWMACUSUMConfig{}).DriftDetected {
				cu++
				break
			}
		}
	}
	t.Logf("TE 均值 %.3f；VPIN>90 分位 %.2f；CUSUM 全天误报 %.2f", te/m, float64(vp)/float64(vpN), float64(cu)/m)
	if te/m > 0.12 {
		t.Fatalf("20 点独立序列的有效传递熵均值 %.3f", te/m)
	}
	if float64(vp)/float64(vpN) > 0.2 || float64(cu)/m > 0.35 {
		t.Fatal("误报过多")
	}
}

func TestTransferEntropyStillDetectsLead(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	x, y := make([]float64, 60), make([]float64, 60)
	for i := range x {
		x[i] = r.NormFloat64()
		if i > 0 {
			y[i] = 0.9*x[i-1] + 0.3*r.NormFloat64()
		}
	}
	res := ComputeTransferEntropy(x, y, 3)
	if *res.TE < 0.2 || *res.NetTE < 0.15 || *res.PValue > 0.05 {
		t.Fatalf("te=%v net=%v p=%v", *res.TE, *res.NetTE, *res.PValue)
	}
}

// VPIN 不分方向：主动买入推升也会把它顶到高位，不能据此说「派发」。
func TestVPINBuyDrivenIsNotDistribution(t *testing.T) {
	r := rand.New(rand.NewSource(5))
	bs := noiseBars(r, 1200)
	px := bs[len(bs)-1].Close
	for i := 0; i < 60; i++ {
		o := px
		px *= 1.003
		bs = append(bs, Bar{Time: at("09:30:00").AddDate(0, 0, 5).Add(time.Duration(i) * time.Minute), Open: o, High: px, Low: o, Close: px, Volume: 9000})
	}
	v := ComputeVPIN(bs, VPINConfig{BucketVolume: 26400, WindowBuckets: 20, MinBuckets: 5})
	if *v.PercentileRank < 95 || *v.SignedImbalance <= 0 {
		t.Fatalf("pct=%v signed=%v", *v.PercentileRank, *v.SignedImbalance)
	}
	f := DetectFakeBreakout(FakeBreakoutInput{Bars: bs, VPIN: v.VPIN, VPINPercentile: v.PercentileRank, VPINSigned: v.SignedImbalance})
	if !f.NewHigh || len(f.Reasons) != 0 {
		t.Fatalf("%+v", f)
	}
}

// 价格上移一档、最低一档移出视野，没有人撤单。
func TestCancelProxyIgnoresBookShift(t *testing.T) {
	mk := func(s string, best float64, vol int64) Snapshot {
		var b, a [][2]float64
		for i := 0; i < 5; i++ {
			p, q := best-0.01*float64(i), 10000.0
			if math.Abs(p-10) < 1e-9 {
				q = 500000 // 整数关口的大买单
			}
			b = append(b, [2]float64{p, q})
			a = append(a, [2]float64{best + 0.01*float64(i+1), 10000})
		}
		return Snapshot{Time: at(s), Last: best, Volume: vol, Bid: b, Ask: a}
	}
	if v := EstimateCancelToTradeProxy([]Snapshot{mk("10:00:00", 10.04, 1000000), mk("10:00:03", 10.05, 1010000)}); v == nil || *v != 0 {
		t.Fatalf("%v", v)
	}
	// 同一价位上真撤了 49 万股。
	a, b := mk("10:00:00", 10.04, 1000000), mk("10:00:03", 10.04, 1010000)
	b.Bid[4][1] = 10000
	if v := EstimateCancelToTradeProxy([]Snapshot{a, b}); v == nil || *v != 48 {
		t.Fatalf("%v", v)
	}
}

// 隔着午休的两帧不能相减，竞价帧不能参与。
func TestOFIOnlyUsesContiguousContinuousFrames(t *testing.T) {
	mk := func(s string, bid, ask float64) Snapshot {
		return Snapshot{Time: at(s), Last: 10, Bid: lvl(10, bid, 9.99, 100), Ask: lvl(10.01, ask, 10.02, 100)}
	}
	r := ComputeOFIWOBI([]Snapshot{mk("11:29:57", 1e6, 100), mk("13:00:03", 100, 1e6)}, nil)
	if r.OFI != nil || !r.Degraded || r.WOBI == nil {
		t.Fatalf("%+v", r)
	}
	r = ComputeOFIWOBI([]Snapshot{mk("14:56:54", 100, 100), mk("14:56:57", 200, 100), aucFrame("14:57:03", 10, 1e6, 0, 5e6)}, nil)
	if r.OFI == nil || *r.OFI <= 0 {
		t.Fatalf("%+v", r)
	}
}
