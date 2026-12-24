package biz

import (
	"math"
	"testing"
	"time"
)

func TestTaxonomy7x36Catalog(t *testing.T) {
	cat := TaxonomyCatalog()
	if len(cat) != 36 {
		t.Fatalf("expected 36 taxonomy subcategories, got %d", len(cat))
	}
	cats := map[string]int{}
	seenCodes := map[string]bool{}
	seedNodeKeys := map[string]bool{}
	for _, n := range SeedCausalNodes() {
		seedNodeKeys[n.NodeKey] = true
	}

	for _, d := range cat {
		if seenCodes[d.Code] {
			t.Fatalf("duplicate taxonomy code %s", d.Code)
		}
		seenCodes[d.Code] = true
		cats[d.Category]++
		if len(d.Keywords) == 0 {
			t.Errorf("taxonomy %s has empty keywords", d.Code)
		}
		if len(d.DefaultMechanisms) == 0 {
			t.Errorf("taxonomy %s has empty default mechanisms", d.Code)
		}
		for _, nk := range d.DefaultSeedNodes {
			if !seedNodeKeys[nk] {
				t.Errorf("taxonomy %s references unknown seed node %q", d.Code, nk)
			}
		}
	}
	if len(cats) != 7 {
		t.Fatalf("expected 7 taxonomy categories, got %d: %+v", len(cats), cats)
	}

	cases := []struct {
		title string
		want  string
	}{
		{"霍尔木兹海峡遭遇封锁，波斯湾油轮遇袭航道中断", "GEO_CHOKEPOINT_SHIPPING"},
		{"央行宣布下调LPR基准利率并降准50个基点", "MACRO_MONETARY_RATE"},
		{"政治局会议定调实施更加积极财政与适度宽松货币政策", "POLICY_CENTRAL_MEETING"},
		{"美国商务部将多家芯片企业列入实体清单并收紧出口管制", "GEO_TARIFF_SANCTION"},
		{"英伟达发布新一代GPU，AI算力与光模块液冷需求爆发", "INDUSTRY_AI_COMPUTE"},
		{"公司收到证监会立案告知书，面临退市风险警示", "CORP_COMPLIANCE_RISK"},
	}
	for _, tc := range cases {
		got := ClassifyTaxonomy(tc.title, "")
		if got.Code != tc.want {
			t.Errorf("ClassifyTaxonomy(%q) = %s, want %s", tc.title, got.Code, tc.want)
		}
	}
}

func TestActVsThreatDetector(t *testing.T) {
	if got := DetectActOrThreat("央行正式实施降准0.5个百分点，已签署落地", "", KindNews); got != ActTypeAct {
		t.Fatalf("expected ACT for enacted rate cut, got %s", got)
	}
	if got := DetectActOrThreat("美方威胁考虑拟对华加征关税，正在研究草案", "", KindNews); got != ActTypeThreat {
		t.Fatalf("expected THREAT for tariff threat, got %s", got)
	}
	if got := DetectActOrThreat("某公司关于签署重大合同的公告", "双方已签署合同", KindAnnouncement); got != ActTypeAct {
		t.Fatalf("expected ACT for official signed announcement, got %s", got)
	}
	if got := DetectActOrThreat("网传某龙头将获重大订单", "小作文传闻", KindSocial); got != ActTypeThreat {
		t.Fatalf("expected THREAT for social rumor, got %s", got)
	}
}

func TestSourceCredibilityT1ToT4(t *testing.T) {
	t1 := AssessCredibility(KindAnnouncement, "cninfo", "业绩预增公告", "")
	if t1.Tier != CredibilityT1 || t1.Weight != 1.0 || !t1.AutoBuyAllowed {
		t.Fatalf("unexpected T1: %+v", t1)
	}
	t2 := AssessCredibility(KindNews, "cls", "财联社电报", "")
	if t2.Tier != CredibilityT2 || t2.Weight != 0.85 || !t2.AutoBuyAllowed {
		t.Fatalf("unexpected T2: %+v", t2)
	}
	t3 := AssessCredibility(KindFlash, "eastmoney", "东财快讯", "")
	if t3.Tier != CredibilityT3 || t3.Weight != 0.65 || !t3.AutoBuyAllowed {
		t.Fatalf("unexpected T3: %+v", t3)
	}
	// T4 social source must be hard blocked from auto-buy.
	t4Social := AssessCredibility(KindSocial, "guba", "明天直接一字板", "")
	if t4Social.Tier != CredibilityT4 || t4Social.AutoBuyAllowed {
		t.Fatalf("T4 social must block auto-buy: %+v", t4Social)
	}
	// Non-T1 portal repeating a rumor must be downgraded to T4 and blocked.
	t4Rumor := AssessCredibility(KindNews, "eastmoney", "网传某芯片巨头停产，市场传闻未经证实", "")
	if t4Rumor.Tier != CredibilityT4 || t4Rumor.AutoBuyAllowed {
		t.Fatalf("rumor must be downgraded to T4 and block auto-buy: %+v", t4Rumor)
	}
}

func TestNoveltyDecayFormula(t *testing.T) {
	if _, ok := NoveltyScore(0); ok {
		t.Fatal("k=0 must report not-ok (missing != 0)")
	}
	if _, ok := NoveltyScore(-2); ok {
		t.Fatal("k<0 must report not-ok")
	}
	checks := []struct {
		k    int
		want float64
	}{
		{1, 100.0},
		{2, 70.7107},
		{4, 50.0},
		{9, 33.3333},
	}
	for _, c := range checks {
		got, ok := NoveltyScore(c.k)
		if !ok || math.Abs(got-c.want) > 0.001 {
			t.Errorf("NoveltyScore(%d) = (%v, %v), want %v", c.k, got, ok, c.want)
		}
	}
}

func TestPreEventLeakageDetector(t *testing.T) {
	// Missing data must never fabricate 0.
	miss := DetectPreEventLeakage(nil, floatPtr(0.08))
	if miss.Status != LeakageInsufficient || miss.PricedInRatio != nil || miss.LeakageDetected {
		t.Fatalf("expected insufficient_data with nil ratio, got %+v", miss)
	}

	// CAR_pre = 5.6% vs expected 8.0% => 70% > 60% threshold => leakage warning!
	high := DetectPreEventLeakage(floatPtr(0.056), floatPtr(0.08))
	if !high.LeakageDetected || high.Status != LeakageHighWarning || high.PricedInRatio == nil || math.Abs(*high.PricedInRatio-0.70) > 1e-4 {
		t.Fatalf("expected high_leakage_warning at 0.70, got %+v", high)
	}

	// CAR_pre = 4.0% vs expected 8.0% => 50% => partial priced-in, no high leakage alert.
	part := DetectPreEventLeakage(floatPtr(0.04), floatPtr(0.08))
	if part.LeakageDetected || part.Status != LeakagePartial {
		t.Fatalf("expected partial_priced_in, got %+v", part)
	}

	// CAR_pre = 1.2% vs expected 8.0% => 15% => clean.
	clean := DetectPreEventLeakage(floatPtr(0.012), floatPtr(0.08))
	if clean.LeakageDetected || clean.Status != LeakageClean {
		t.Fatalf("expected clean, got %+v", clean)
	}
}

func TestDualModeDecayEngine(t *testing.T) {
	// 1. Exponential decay (PULSE/SWING): at t = tau_1/2, decay_factor == 0.50.
	expOut := ComputeDecayedImpact(DecayParams{
		InitialMagnitude: 80,
		HorizonType:      HorizonSwing,
		HalfLifeHours:    24,
		PricedInRatio:    floatPtr(0.50),
		Phi:              0.80,
	}, 24)
	if expOut.DecayModel != DecayModelExponential {
		t.Fatalf("SWING must use exponential decay, got %s", expOut.DecayModel)
	}
	if math.Abs(expOut.DecayFactor-0.5) > 1e-4 {
		t.Fatalf("exponential at half-life expected 0.5, got %v", expOut.DecayFactor)
	}
	// Effective = 80 * 0.5 * (1 - 0.80 * 0.50) = 40 * 0.60 = 24.0
	if math.Abs(expOut.EffectiveImpact-24.0) > 1e-3 {
		t.Fatalf("expected effective impact 24.0, got %v", expOut.EffectiveImpact)
	}

	// 2. Power-Law heavy-tail decay (CYCLE/STRUCTURAL): at t = tau_1/2, decay_factor == 0.50,
	// and at t = 4 * tau_1/2, power-law retains strictly more weight than exponential!
	plHalf := ComputeDecayedImpact(DecayParams{
		InitialMagnitude: 100,
		HorizonType:      HorizonStructural,
		HalfLifeHours:    100,
	}, 100)
	if plHalf.DecayModel != DecayModelPowerLaw {
		t.Fatalf("STRUCTURAL must use power_law decay, got %s", plHalf.DecayModel)
	}
	if !plHalf.PricedInMissing {
		t.Fatal("nil PricedInRatio must set PricedInMissing=true")
	}
	if math.Abs(plHalf.DecayFactor-0.5) > 1e-4 {
		t.Fatalf("power_law calibrated at half-life expected 0.5, got %v", plHalf.DecayFactor)
	}

	plTail := ComputeDecayedImpact(DecayParams{
		InitialMagnitude: 100,
		HorizonType:      HorizonStructural,
		HalfLifeHours:    100,
	}, 500)
	expTail := ComputeDecayedImpact(DecayParams{
		InitialMagnitude: 100,
		HorizonType:      HorizonPulse,
		HalfLifeHours:    100,
	}, 500)
	if plTail.DecayFactor <= expTail.DecayFactor*3 {
		t.Fatalf("power-law heavy tail (%v) should decay much slower than exponential (%v) at 5x half-life", plTail.DecayFactor, expTail.DecayFactor)
	}

	// 3. Regime multiplier: hot regime extends half-life vs ice regime.
	hotOut := ComputeDecayedImpact(DecayParams{
		InitialMagnitude: 100, HorizonType: HorizonSwing, HalfLifeHours: 24, Regime: "hot",
	}, 24)
	iceOut := ComputeDecayedImpact(DecayParams{
		InitialMagnitude: 100, HorizonType: HorizonSwing, HalfLifeHours: 24, Regime: "ice",
	}, 24)
	if hotOut.DecayFactor <= iceOut.DecayFactor {
		t.Fatalf("hot regime (%v) should decay slower than ice regime (%v)", hotOut.DecayFactor, iceOut.DecayFactor)
	}
}

func TestBayesianBeliefUpdateAndLifecycle(t *testing.T) {
	p0 := 0.50
	// Single T4 rumor threat should move belief smoothly, not jump to 0.99.
	pRumor := UpdateBayesianBelief(p0, BayesianEvidence{
		Direction: +1, CredibilityTier: CredibilityT4, ActOrThreat: ActTypeThreat, Strength: 0.6, MentionRank: 1,
	})
	if pRumor <= p0 || pRumor > 0.60 {
		t.Fatalf("T4 threat should cause small smooth bump from 0.50, got %v", pRumor)
	}

	// T1 ACT confirmation moves belief significantly higher than T4 THREAT.
	pAct := UpdateBayesianBelief(p0, BayesianEvidence{
		Direction: +1, CredibilityTier: CredibilityT1, ActOrThreat: ActTypeAct, Strength: 0.9, MentionRank: 1,
	})
	if pAct <= pRumor+0.15 {
		t.Fatalf("T1 ACT (%v) should move posterior substantially more than T4 THREAT (%v)", pAct, pRumor)
	}

	// Repeated mentions (k=9) have smaller incremental shift than first mention (k=1).
	pFirst := UpdateBayesianBelief(0.50, BayesianEvidence{
		Direction: +1, CredibilityTier: CredibilityT2, ActOrThreat: ActTypeAct, Strength: 0.8, MentionRank: 1,
	})
	pRepeat := UpdateBayesianBelief(0.50, BayesianEvidence{
		Direction: +1, CredibilityTier: CredibilityT2, ActOrThreat: ActTypeAct, Strength: 0.8, MentionRank: 9,
	})
	if (pRepeat - 0.50) >= (pFirst - 0.50) {
		t.Fatalf("novelty dampening failed: k=9 delta=%v >= k=1 delta=%v", pRepeat-0.50, pFirst-0.50)
	}

	// Refuting evidence decreases posterior probability.
	pRefute := UpdateBayesianBelief(pAct, BayesianEvidence{
		Direction: -1, CredibilityTier: CredibilityT1, ActOrThreat: ActTypeAct, Strength: 0.8, MentionRank: 2,
	})
	if pRefute >= pAct {
		t.Fatalf("refuting evidence should decrease posterior: before=%v after=%v", pAct, pRefute)
	}

	// 5-stage lifecycle transitions.
	if got := ClassifyNarrativeLifecycle(LifecycleMetrics{EventCount: 1, ViralVelocity: nil, PosteriorProb: 0.40}); got != StageBudding {
		t.Errorf("expected budding, got %s", got)
	}
	if got := ClassifyNarrativeLifecycle(LifecycleMetrics{EventCount: 3, ViralVelocity: floatPtr(0.8), PosteriorProb: 0.58}); got != StageAccelerating {
		t.Errorf("expected accelerating, got %s", got)
	}
	if got := ClassifyNarrativeLifecycle(LifecycleMetrics{EventCount: 6, ViralVelocity: floatPtr(0.2), PosteriorProb: 0.72}); got != StageConsensus {
		t.Errorf("expected consensus, got %s", got)
	}
	if got := ClassifyNarrativeLifecycle(LifecycleMetrics{EventCount: 8, ViralVelocity: floatPtr(0.1), PosteriorProb: 0.80, AvgPricedInRatio: floatPtr(0.78)}); got != StageCrowded {
		t.Errorf("expected crowded, got %s", got)
	}
	if got := ClassifyNarrativeLifecycle(LifecycleMetrics{EventCount: 6, ViralVelocity: floatPtr(-0.4), PosteriorProb: 0.50, HoursSinceLastEvent: 80}); got != StageFading {
		t.Errorf("expected fading, got %s", got)
	}
	if NormalizeLifecycleStage("emerging") != StageBudding {
		t.Fatal("emerging alias must normalize to budding")
	}
}

func TestSelectSeedNodeKeysAndRootPolarity(t *testing.T) {
	// 1. Specific seed-node selection prevents cross-contamination across sibling seed nodes.
	taxChoke, _ := LookupTaxonomy("GEO_CHOKEPOINT_SHIPPING")
	gotChoke := SelectSeedNodeKeys("霍尔木兹海峡遭遇封锁，油轮遇袭", "", taxChoke)
	if len(gotChoke) != 1 || gotChoke[0] != "geo:hormuz_strait" {
		t.Fatalf("Hormuz event must match ONLY geo:hormuz_strait, got %v", gotChoke)
	}

	taxRate, _ := LookupTaxonomy("MACRO_MONETARY_RATE")
	gotRate := SelectSeedNodeKeys("央行宣布下调5年期LPR基准利率10个基点", "", taxRate)
	if len(gotRate) != 1 || gotRate[0] != "macro:cn_lpr" {
		t.Fatalf("LPR event must match ONLY macro:cn_lpr, got %v", gotRate)
	}

	taxMetal, _ := LookupTaxonomy("COMMODITY_INDUSTRIAL_METAL")
	gotCopper := SelectSeedNodeKeys("智利矿山停产，LME铜价与沪铜大涨", "", taxMetal)
	if len(gotCopper) != 1 || gotCopper[0] != "cmdty:copper" {
		t.Fatalf("Copper event must match ONLY cmdty:copper, got %v", gotCopper)
	}

	// 2. Node-semantic root polarity prevents bearish geo/sanction sentiment from inverting edges.
	if pol := ResolveRootShockPolarity("geo:hormuz_strait", "霍尔木兹海峡遭遇封锁，冲突升级", "", -0.85); pol != +1 {
		t.Fatalf("Hormuz blockade escalation with negative sentiment must resolve to +1, got %d", pol)
	}
	if pol := ResolveRootShockPolarity("geo:us_tech_sanction", "美国将多家芯片企业列入实体清单实施出口管制", "", -0.90); pol != +1 {
		t.Fatalf("US tech sanction escalation with negative sentiment must resolve to +1, got %d", pol)
	}
	if pol := ResolveRootShockPolarity("geo:hormuz_strait", "中东达成停火协议，霍尔木兹海峡解除封锁恢复通航", "", 0.80); pol != -1 {
		t.Fatalf("Hormuz de-escalation/reopening must resolve to -1, got %d", pol)
	}
	if pol := ResolveRootShockPolarity("macro:cn_lpr", "央行下调LPR利率10bp释放宽松信号", "", 0.70); pol != -1 {
		t.Fatalf("LPR rate cut must resolve to -1 (rate down => bullish property/tech), got %d", pol)
	}
	if pol := ResolveRootShockPolarity("macro:us_fed_rate", "美联储宣布加息25个基点并维持鹰派紧缩", "", -0.60); pol != +1 {
		t.Fatalf("Fed rate hike must resolve to +1 (rate up => bearish gold/growth), got %d", pol)
	}
}

func TestBuildEventImpactProfileEndToEnd(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	prof := BuildEventImpactProfile(EventAnalyzeInput{
		ClusterID:        42,
		Title:            "霍尔木兹海峡遭遇封锁，国际原油暴涨",
		Content:          "消息证实海峡航道中断，油运运价飙升，资金流入黄金避险",
		Kind:             KindNews,
		Source:           "reuters",
		Sentiment:        0.8,
		Importance:       5,
		PublishTime:      now.Add(-2 * time.Hour),
		Regime:           "crisis_shock",
		PreEventCAR:      floatPtr(0.065),
		ExpectedTotalCAR: floatPtr(0.09),
		MentionRank:      1,
	}, now)

	if prof.TaxonomyCode != "GEO_CHOKEPOINT_SHIPPING" {
		t.Fatalf("taxonomy = %s", prof.TaxonomyCode)
	}
	if prof.ActOrThreat != ActTypeAct {
		t.Fatalf("expected ACT, got %s", prof.ActOrThreat)
	}
	if prof.CredibilityTier != CredibilityT1 || !prof.AutoBuyAllowed {
		t.Fatalf("expected T1 auto-buy allowed, got %s/%v", prof.CredibilityTier, prof.AutoBuyAllowed)
	}
	if prof.Leakage == nil || !prof.Leakage.LeakageDetected {
		t.Fatalf("expected pre-event leakage warning (0.065/0.09 = 72.2%%), got %+v", prof.Leakage)
	}
	if prof.CurrentDecay == nil || prof.CurrentDecay.EffectiveImpact <= 0 {
		t.Fatalf("expected positive decayed impact, got %+v", prof.CurrentDecay)
	}
	hasChokepoint := false
	for _, ch := range prof.Mechanisms {
		if ch == ChannelSupplyChokepoint {
			hasChokepoint = true
		}
	}
	if !hasChokepoint {
		t.Fatalf("expected SUPPLY_CHOKEPOINT channel in %+v", prof.Mechanisms)
	}
}

func floatPtr(v float64) *float64 { return &v }
