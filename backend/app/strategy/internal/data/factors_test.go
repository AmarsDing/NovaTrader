package data

import (
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	marketv1 "server/api/market/v1"
	"server/app/strategy/internal/biz"
	"server/conf"
	"server/pkg/rules"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestMarketClientOverlayAndRegHeadroom(t *testing.T) {
	var ovHits atomic.Int32
	overlayPayload := `{"found":true,"snapshot":{"overlay_state":"crisis_shock"}}`
	var nextUp *float64
	v := 3.5
	nextUp = &v

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/market/regime/latest", func(w http.ResponseWriter, _ *http.Request) {
		ovHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(overlayPayload))
	})
	mux.HandleFunc("/v1/market/reg-risk", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("symbol") == "999999.SH" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var reply marketv1.RegRiskReply
		if r.URL.Query().Get("symbol") == "600000.SH" {
			reply.Symbol = "600000.SH"
			reply.NextUp = nextUp
		} else {
			reply.Symbol = r.URL.Query().Get("symbol")
			// NextUp nil → 显式缺失
		}
		raw, _ := protojson.Marshal(&reply)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewMarketClient(&conf.Strategy{MarketAddr: srv.URL}, log.DefaultLogger)

	// 1. Overlay CrisisShock + 60s 缓存
	ov, ok, err := c.Overlay(ctx, newsAsOf)
	if err != nil || !ok || ov != rules.OverlayCrisisShock {
		t.Fatalf("Overlay=(%q,%v,%v), want CRISIS_SHOCK", ov, ok, err)
	}
	if _, _, _ = c.Overlay(ctx, newsAsOf); ovHits.Load() != 1 {
		t.Fatalf("Overlay must cache within 60s, hits=%d", ovHits.Load())
	}

	// 2. RegHeadroom：3.5% → 0.035；nil NextUp 与 404 均返回 ok=false（绝不填 0）
	hr, ok, err := c.RegHeadroom(ctx, "600000.SH")
	if err != nil || !ok || math.Abs(hr-0.035) > 1e-9 {
		t.Fatalf("RegHeadroom=(%v,%v,%v), want 0.035", hr, ok, err)
	}
	if hr, ok, err := c.RegHeadroom(ctx, "000001.SZ"); err != nil || ok || hr != 0 {
		t.Fatalf("nil NextUp must be missing, got (%v,%v,%v)", hr, ok, err)
	}
	if hr, ok, err := c.RegHeadroom(ctx, "999999.SH"); err != nil || ok || hr != 0 {
		t.Fatalf("404 must be missing, got (%v,%v,%v)", hr, ok, err)
	}
}

func TestShortlineFactorCalculatorsMissingNotZero(t *testing.T) {
	// 1. L1 五档盘口 OBI / OFI-Z
	if _, _, ok := ComputeL1OrderbookOFI(nil, nil); ok {
		t.Fatal("empty orderbook must return ok=false")
	}
	obi, ofiZ, ok := ComputeL1OrderbookOFI(
		[][2]float64{{10.0, 5000}, {9.99, 2000}},
		[][2]float64{{10.01, 1000}, {10.02, 500}},
	)
	if !ok || obi <= 0.5 || ofiZ <= 1.2 {
		t.Fatalf("strong bid book should yield positive OBI/OFI: obi=%v ofiZ=%v ok=%v", obi, ofiZ, ok)
	}

	// 2. 龙虎榜席位量化/拉萨占比
	if _, _, ok := ComputeLHBSeatRatios(nil, nil); ok {
		t.Fatal("empty LHB seats must return ok=false")
	}
	qr, lr, ok := ComputeLHBSeatRatios([]SeatAmount{
		{SeatName: "华鑫证券上海分公司", BuyAmount: 6e7},
		{SeatName: "东方财富证券股份有限公司拉萨东环路第二证券营业部", BuyAmount: 2e7},
		{SeatName: "机构专用", BuyAmount: 2e7},
	}, map[string]string{"华鑫证券上海分公司": "quant", "机构专用": "institution"})
	if !ok || math.Abs(qr-0.60) > 1e-9 || math.Abs(lr-0.20) > 1e-9 {
		t.Fatalf("LHB ratios=(%v,%v,%v), want (0.60,0.20,true)", qr, lr, ok)
	}

	// 3. 开盘预期差 gap_surprise
	early := 10.0
	gsOneWord, ok := ComputeGapSurprise(11.11, 11.00, true, &early, 0)
	if !ok || gsOneWord >= 0 {
		t.Fatalf("prev one-word with +1%% open must have negative gap_surprise: %v %v", gsOneWord, ok)
	}
	gsMessy, ok := ComputeGapSurprise(11.22, 11.00, false, nil, 2)
	if !ok || gsMessy <= 0.02 {
		t.Fatalf("prev messy board with +2%% open must have positive gap_surprise (+3%%): %v %v", gsMessy, ok)
	}

	// 4. 事件双模式衰减（指数 vs 幂律 + Priced-in 折价）
	exp0 := ComputeEventDecay(1.0, 1, "exponential", 24, 0, 0)
	expHalf := ComputeEventDecay(1.0, 1, "exponential", 24, 24, 0)
	expPriced := ComputeEventDecay(1.0, 1, "exponential", 24, 0, 0.5)
	powTail := ComputeEventDecay(1.0, -1, "power_law", 24, 72, 0)
	if math.Abs(exp0-1.0) > 1e-9 || math.Abs(expHalf-0.5) > 1e-9 || math.Abs(expPriced-0.7) > 1e-9 || powTail >= 0 {
		t.Fatalf("event decay mismatch: exp0=%v expHalf=%v expPriced=%v powTail=%v", exp0, expHalf, expPriced, powTail)
	}

	// 5. PopulateShortlineFromFactors 严守缺失为 nil
	s := rules.Snapshot{
		Factors: map[string]float64{
			rules.FactorPromo12:       0.35,
			rules.FactorIsSectorLeader: 1,
		},
	}
	PopulateShortlineFromFactors(&s)
	if s.Shortline == nil || s.Shortline.Promo12 == nil || *s.Shortline.Promo12 != 0.35 {
		t.Fatalf("expected Promo12 mirrored: %+v", s.Shortline)
	}
	if s.Shortline.IsSectorLeader == nil || !*s.Shortline.IsSectorLeader {
		t.Fatalf("expected IsSectorLeader=true: %+v", s.Shortline)
	}
	if s.Shortline.RegNextUpHeadroom != nil || s.Shortline.OFIZ != nil || s.Shortline.KronosUpProb != nil {
		t.Fatalf("missing factors must remain nil in ShortlineFactors: %+v", s.Shortline)
	}
}

func TestResolveLimitPoolLeadersBrokenAndReseal(t *testing.T) {
	sh := tradecal.Shanghai()
	t0935 := time.Date(2026, 10, 9, 9, 35, 0, 0, sh)
	t1015 := time.Date(2026, 10, 9, 10, 15, 0, 0, sh)
	t1100 := time.Date(2026, 10, 9, 11, 0, 0, 0, sh)

	t.Run("broken highest-board true leader sets leader_broken=1 and leader_sealed=0 for theme", func(t *testing.T) {
		res := ResolveLimitPoolLeaders([]LimitPoolRow{
			// 5 板真龙头炸板（仅在 broken 池）
			{Symbol: "600001.SH", Pool: "broken", Reason: "算力", Consecutive: 5, FirstSealAt: &t0935, AsOf: t1015},
			// 2 板跟风仍封板
			{Symbol: "600002.SH", Pool: "up", Reason: "算力", Consecutive: 2, FirstSealAt: &t1015, SealAmount: 5e7, AsOf: t1015},
		})
		leader := res["600001.SH"]
		follower := res["600002.SH"]
		if leader.IsSectorLeader == nil || !*leader.IsSectorLeader {
			t.Fatalf("5-board broken stock must still be recognized as leader: %+v", leader)
		}
		if follower.IsSectorLeader == nil || *follower.IsSectorLeader {
			t.Fatalf("2-board follower must NOT replace broken 5-board leader: %+v", follower)
		}
		if follower.LeaderBroken == nil || !*follower.LeaderBroken || follower.LeaderSealed == nil || *follower.LeaderSealed {
			t.Fatalf("follower must see leader_broken=true leader_sealed=false: %+v", follower)
		}
		if follower.SectorLimitCount == nil || *follower.SectorLimitCount != 1 {
			t.Fatalf("only currently sealed up members count toward sector_limit_count: %+v", follower)
		}
		if leader.SealAmount != nil {
			t.Fatalf("broken leader must not report seal amount: %+v", leader)
		}
	})

	t.Run("leader breaks at 10:15 then reseals at 11:00 resolves to sealed", func(t *testing.T) {
		res := ResolveLimitPoolLeaders([]LimitPoolRow{
			{Symbol: "600001.SH", Pool: "broken", Reason: "AI芯片", Consecutive: 4, FirstSealAt: &t0935, AsOf: t1015},
			{Symbol: "600001.SH", Pool: "up", Reason: "AI芯片", Consecutive: 4, FirstSealAt: &t0935, LastSealAt: &t1100, SealAmount: 1.2e8, AsOf: t1100},
			{Symbol: "600002.SH", Pool: "up", Reason: "AI芯片", Consecutive: 1, FirstSealAt: &t1015, SealAmount: 3e7, AsOf: t1100},
		})
		follower := res["600002.SH"]
		if follower.LeaderBroken == nil || *follower.LeaderBroken {
			t.Fatalf("resealed leader at 11:00 must clear leader_broken: %+v", follower)
		}
		if follower.LeaderSealed == nil || !*follower.LeaderSealed {
			t.Fatalf("resealed leader at 11:00 must set leader_sealed=true: %+v", follower)
		}
		if res["600001.SH"].SealAmount == nil || *res["600001.SH"].SealAmount != 1.2e8 {
			t.Fatalf("resealed leader must preserve seal amount: %+v", res["600001.SH"])
		}
	})

	t.Run("leader seals at 09:35 then breaks at 10:15 resolves to broken", func(t *testing.T) {
		res := ResolveLimitPoolLeaders([]LimitPoolRow{
			{Symbol: "600001.SH", Pool: "up", Reason: "机器人", Consecutive: 3, FirstSealAt: &t0935, SealAmount: 8e7, AsOf: t0935},
			{Symbol: "600001.SH", Pool: "broken", Reason: "机器人", Consecutive: 3, FirstSealAt: &t0935, AsOf: t1015},
			{Symbol: "600002.SH", Pool: "up", Reason: "机器人", Consecutive: 1, FirstSealAt: &t0935, AsOf: t1015},
		})
		follower := res["600002.SH"]
		if follower.LeaderBroken == nil || !*follower.LeaderBroken || follower.LeaderSealed == nil || *follower.LeaderSealed {
			t.Fatalf("newly broken leader at 10:15 must set leader_broken=true leader_sealed=false: %+v", follower)
		}
	})
}

func TestPreserveV2SignalFieldsForOutbox(t *testing.T) {
	src := &biz.Signal{
		ID:         1,
		Symbol:     "600000.SH",
		ExitTier:   string(rules.ExitTierP0),
		OrderStyle: rules.OrderStyleBest5Cancel,
		RoleTag:    biz.RoleSpaceLeader,
	}
	dst := &biz.Signal{ID: 1, Symbol: "600000.SH"}
	preserveV2SignalFields(dst, src)
	if dst.ExitTier != string(rules.ExitTierP0) || dst.OrderStyle != rules.OrderStyleBest5Cancel || dst.RoleTag != biz.RoleSpaceLeader {
		t.Fatalf("V2 transient fields lost before outbox write: %+v", dst)
	}
}

func TestIntradayMicroTrackerLiveMetrics(t *testing.T) {
	tr := NewIntradayMicroTracker()
	sh := tradecal.Shanghai()
	t0 := time.Date(2026, 10, 9, 10, 0, 0, 0, sh)

	// 首帧样本：无历史，所有窗口指标必须为 nil（「没取到 ≠ 0」）
	m0 := tr.Observe("600000.SH", t0, 11.00, 1.0e8, true, true)
	if m0.SealDrop10sPct != nil || m0.BrokenMinutes != nil || m0.Drop30sPct != nil {
		t.Fatalf("first observation must leave window metrics nil: %+v", m0)
	}

	// +10s：仍封板但封单从 1.0e8 骤降至 0.20e8 → seal_drop_10s_pct = 0.80
	m1 := tr.Observe("600000.SH", t0.Add(10*time.Second), 11.00, 0.20e8, true, true)
	if m1.SealDrop10sPct == nil || math.Abs(*m1.SealDrop10sPct-0.80) > 1e-9 {
		t.Fatalf("expected 80%% 10s seal drop, got %+v", m1.SealDrop10sPct)
	}

	// +30s：炸板跌至 10.67（-3%）→ drop_30s_pct = -0.03, broken_minutes = 0
	m2 := tr.Observe("600000.SH", t0.Add(30*time.Second), 10.67, 0, false, true)
	if m2.Drop30sPct == nil || math.Abs(*m2.Drop30sPct-(-0.03)) > 1e-9 {
		t.Fatalf("expected -3%% 30s drop, got %+v", m2.Drop30sPct)
	}
	if m2.BrokenMinutes == nil || *m2.BrokenMinutes != 0 {
		t.Fatalf("expected broken_minutes=0 at break onset, got %+v", m2.BrokenMinutes)
	}

	// +3m30s 后仍未回封 → broken_minutes = 3.5
	m3 := tr.Observe("600000.SH", t0.Add(30*time.Second+3*time.Minute+30*time.Second), 10.60, 0, false, true)
	if m3.BrokenMinutes == nil || math.Abs(*m3.BrokenMinutes-3.5) > 1e-9 {
		t.Fatalf("expected broken_minutes=3.5, got %+v", m3.BrokenMinutes)
	}
}

func TestComputeSevereRegHeadroomCompounded(t *testing.T) {
	// 1. 正常二板股：3 日 NextUp 仅 2%（接近 3 日 20% 普通异动），但近 9 日复利累计偏离仅约 +21% → 严重异动空间约 79%（绝不误杀！）
	days2Board := make([]*marketv1.RegRiskDay, 9)
	for i := 0; i < 7; i++ {
		days2Board[i] = &marketv1.RegRiskDay{Pct: 0, BenchPct: 0}
	}
	days2Board[7] = &marketv1.RegRiskDay{Pct: 10, BenchPct: 0}
	days2Board[8] = &marketv1.RegRiskDay{Pct: 10, BenchPct: 0}
	nextUpLow := 2.0
	hr, ok := ComputeSevereRegHeadroom(&marketv1.RegRiskReply{
		Symbol: "600000.SH",
		NextUp: &nextUpLow,
		Days:   days2Board,
	})
	if !ok || math.Abs(hr-(1.0-0.21)) > 1e-6 {
		t.Fatalf("normal 2-board severe headroom = (%v, %v), want ~0.79", hr, ok)
	}

	// 2. 10 日严重异动边缘：9 日复利累计偏离约 +97.5% → 剩余空间 ~2.5% < 4%
	days10d := make([]*marketv1.RegRiskDay, 9)
	for i := range days10d {
		days10d[i] = &marketv1.RegRiskDay{Pct: 7.85, BenchPct: 0}
	}
	hr10, ok := ComputeSevereRegHeadroom(&marketv1.RegRiskReply{Symbol: "600000.SH", Days: days10d})
	if !ok || hr10 >= 0.04 || hr10 <= 0 {
		t.Fatalf("near 10d+100%% severe headroom = (%v, %v), want in (0, 0.04)", hr10, ok)
	}

	// 3. 30 日慢牛 +200% 严重异动边缘：近 9 日温和，但 29 日复利累计偏离约 +197% → 剩余空间 ~3% < 4%
	days30d := make([]*marketv1.RegRiskDay, 29)
	for i := range days30d {
		days30d[i] = &marketv1.RegRiskDay{Pct: 3.825, BenchPct: 0}
	}
	hr30, ok := ComputeSevereRegHeadroom(&marketv1.RegRiskReply{Symbol: "600000.SH", Days: days30d})
	if !ok || hr30 >= 0.04 {
		t.Fatalf("near 30d+200%% severe headroom = (%v, %v), want < 0.04", hr30, ok)
	}

	// 4. Status == "severe" → 0 空间；全缺 → ok=false
	if hrS, okS := ComputeSevereRegHeadroom(&marketv1.RegRiskReply{Status: "severe"}); !okS || hrS != 0 {
		t.Fatalf("severe status must yield (0, true), got (%v, %v)", hrS, okS)
	}
	if hrM, okM := ComputeSevereRegHeadroom(&marketv1.RegRiskReply{Symbol: "600000.SH"}); okM || hrM != 0 {
		t.Fatalf("empty reply must yield (0, false), got (%v, %v)", hrM, okM)
	}
}
