package rules

import "testing"

// 没有 IC 证据的因子默认只展示不计分；启用人工先验后才影响 MetaScore。
func TestUnprovenFactorsDoNotScoreByDefault(t *testing.T) {
	s := firstBoardSnap()
	s.Factors = map[string]float64{FactorOFIZ: 2.2, FactorKronosUpProb: 0.9}
	in := FuseInput{Snapshot: s, Strategy: NameFirstBoard, RuleScore: 70}
	p := DefaultFuse()
	r := p.FuseV2(in)
	if r.FactorDelta != 0 || r.CompositeScore != nil || r.MetaScore != 70 {
		t.Fatalf("unproven factors moved the score: %+v", r)
	}
	if !r.FactorContributions[0].Observed || r.FactorContributions[0].Prior != 0.22 {
		t.Fatalf("factor must stay visible with its prior: %+v", r.FactorContributions[0])
	}
	p.FactorPrior = 0.5
	half := p.FuseV2(in).FactorDelta
	p.FactorPrior = 1
	full := p.FuseV2(in)
	near(t, "half prior", half, full.FactorDelta/2, 1e-9)
	if full.FactorDelta <= 0 || full.CompositeScore == nil {
		t.Fatalf("prior not applied: %+v", full)
	}
	// Screen 先算好的合成结果也按同一口径重新加权。
	in.Composite = EvaluateMultiFactorSnapshot(s, nil)
	near(t, "precomputed composite", p.FuseV2(in).FactorDelta, full.FactorDelta, 1e-9)
}

func TestLoadFuseComplementsSingleWeight(t *testing.T) {
	load := func(m map[string]float64) FuseParams {
		return LoadFuse(func(k string) (float64, bool) { v, ok := m[k]; return v, ok })
	}
	for _, c := range []struct {
		in       map[string]float64
		rule, ai float64
	}{
		{nil, 0.8, 0.2},
		{map[string]float64{"m06.rule_weight": 0.4}, 0.4, 0.6},
		{map[string]float64{"m06.ai_weight": 0.5}, 0.5, 0.5},
		{map[string]float64{"m06.rule_weight": 0.4, "m06.ai_weight": 0.6}, 0.4, 0.6},
	} {
		p := load(c.in)
		near(t, "rule", p.RuleWeight, c.rule, 1e-12)
		near(t, "ai", p.AIWeight, c.ai, 1e-12)
	}
}

func TestFuseV2MultiFactorMetaScoreIntegration(t *testing.T) {
	p := DefaultFuse()
	p.FactorPrior = 1
	ai := 75.0

	// 1. 无多因子时：CompositeScore=nil, FactorDelta=0, MetaScore 精确等于 BaseMetaScore
	bare := firstBoardSnap()
	rBare := p.FuseV2(FuseInput{Snapshot: bare, Strategy: NameFirstBoard, RuleScore: 70, AIScore: &ai})
	if rBare.CompositeScore != nil || rBare.FactorDelta != 0 {
		t.Fatalf("bare snapshot must have nil CompositeScore and 0 FactorDelta: %+v", rBare)
	}
	near(t, "bare baseMeta", rBare.BaseMetaScore, 0.8*70+0.2*75, 1e-9)
	near(t, "bare meta", rBare.MetaScore, rBare.BaseMetaScore, 1e-9)
	near(t, "bare aiDelta", rBare.AIDelta, rBare.BaseMetaScore-70, 1e-9)

	// 2. 六大核心因子全正向共振：MetaScore 显著高于 BaseMetaScore，且 FactorDelta == Σ Contributions.Points
	bull := firstBoardSnap()
	bull.Factors = map[string]float64{
		FactorOFIZ:               2.2,
		FactorVPINPct:            0.20,
		FactorKronosUpProb:       0.78,
		FactorEventDecayedImpact: 0.75,
		FactorChanBeichiScore:    0.70,
		FactorSealToFloatMV:      0.035,
	}
	rBull := p.FuseV2(FuseInput{Snapshot: bull, Strategy: NameFirstBoard, RuleScore: 70, AIScore: &ai})
	if rBull.CompositeScore == nil || *rBull.CompositeScore <= 50 || rBull.FactorDelta <= 0 {
		t.Fatalf("bullish 6-factor composite should lift MetaScore: %+v", rBull)
	}
	sumPts := 0.0
	for _, fc := range rBull.FactorContributions {
		if !fc.Observed || fc.Value == nil || fc.ZScore == nil {
			t.Fatalf("expected all 6 factors observed, missing %+v", fc)
		}
		sumPts += fc.Points
	}
	near(t, "factor delta sum", rBull.FactorDelta, sumPts, 1e-9)
	near(t, "bull meta exact", rBull.MetaScore, clamp(rBull.BaseMetaScore+rBull.FactorDelta, 0, 100), 1e-9)

	// 3. 六大核心因子全负向（高 VPIN 毒性 + 负 OFI + 顶背驰 + 利空事件）：拉低 MetaScore
	bear := firstBoardSnap()
	bear.Factors = map[string]float64{
		FactorOFIZ:               -2.2,
		FactorVPINPct:            94.0, // 兼容 0..100
		FactorKronosUpProb:       0.22,
		FactorEventDecayedImpact: -0.75,
		FactorChanBeichiScore:    -0.80,
		FactorSealToFloatMV:      0.002,
	}
	rBear := p.FuseV2(FuseInput{Snapshot: bear, Strategy: NameFirstBoard, RuleScore: 70, AIScore: &ai})
	if rBear.FactorDelta >= 0 || rBear.MetaScore >= rBare.MetaScore {
		t.Fatalf("bearish 6-factor composite must reduce MetaScore: bear=%+v bare=%+v", rBear, rBare)
	}

	// 4. 硬 Veto 仍凌驾于最强六因子共振之上（FinalScore=0）
	vetoed := firstBoardSnap()
	vetoed.Factors = map[string]float64{
		FactorOFIZ:               2.5,
		FactorVPINPct:            0.15,
		FactorKronosUpProb:       0.90,
		FactorEventDecayedImpact: 1.0,
		FactorChanBeichiScore:    0.95,
		FactorSealToFloatMV:      0.05,
		FactorLHBQuantRatio:      0.65, // 席位毒性 Veto
	}
	rVeto := p.FuseV2(FuseInput{Snapshot: vetoed, Strategy: NameFirstBoard, RuleScore: 95, AIScore: &ai})
	if rVeto.VetoPassed || rVeto.FinalScore != 0 || rVeto.Selected {
		t.Fatalf("hard veto must still force FinalScore=0 despite bullish composite: %+v", rVeto)
	}
}

// 开启「只减分」后，AI 高分不能把没过线的候选抬进来，低分仍能拦下。
func TestAIDownOnly(t *testing.T) {
	p := DefaultFuse()
	snap := Snapshot{Symbol: "600001.SH", Stage: StageWarm}
	run := func(rule, ai float64) FuseResult {
		return p.FuseV2(FuseInput{Snapshot: snap, RuleScore: rule, AIScore: &ai})
	}
	if r := run(60, 90); r.BaseMetaScore != 66 || r.Selected {
		t.Fatalf("默认权重下模型 90 分不能单独把 60 分抬过入选线: %v", r.BaseMetaScore)
	}
	p.AIDownOnly = true
	if r := run(60, 90); r.BaseMetaScore != 60 || r.Selected {
		t.Fatalf("AI 不能抬分: %+v", r)
	}
	if r := run(80, 40); r.BaseMetaScore != 72 || r.Selected {
		t.Fatalf("AI 仍能减分: %v", r.BaseMetaScore)
	}
}
