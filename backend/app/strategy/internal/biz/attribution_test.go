package biz

import (
	"context"
	"math"
	"testing"
	"time"

	"server/pkg/rules"
)

type memAttributionRepo struct {
	rows []DriverAttribution
}

func (m *memAttributionRepo) SaveAttribution(_ context.Context, attr DriverAttribution) (DriverAttribution, error) {
	attr.ID = len(m.rows) + 1
	attr.CreatedAt = time.Now().UTC()
	m.rows = append([]DriverAttribution{attr}, m.rows...)
	return attr, nil
}

func (m *memAttributionRepo) ListAttributionsBySymbol(_ context.Context, symbol string, limit int) ([]DriverAttribution, error) {
	var out []DriverAttribution
	for _, r := range m.rows {
		if r.Symbol == symbol {
			out = append(out, r)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func TestSaveAndListDriverAttributions(t *testing.T) {
	repo := &memAttributionRepo{}
	uc := &Usecase{attributions: repo}

	bp := 0.52
	fp := 0.71
	val := 0.18
	saved, err := uc.SaveAttribution(context.Background(), DriverAttribution{
		Symbol:      "600519.sh",
		Strategy:    "firstboard",
		RegimeStage: "warm",
		VetoPassed:  true,
		BaseProb:    &bp,
		FinalProb:   &fp,
		ShapDrivers: []ShapDriver{
			{Feature: "turnover_rate", Label: "换手率", Value: &val, Contribution: 0.05},
			{Feature: "kronos_up_prob", Label: "Kronos上涨概率", Value: &fp, Contribution: 0.14},
		},
		RoleTag:          RoleSpaceLeader,
		InvalidationCond: "跌破分时均线且OBI翻负",
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Symbol != "600519.SH" {
		t.Fatalf("symbol not normalized: %s", saved.Symbol)
	}
	// Drivers should be sorted by descending |contribution|.
	if len(saved.ShapDrivers) != 2 || saved.ShapDrivers[0].Feature != "kronos_up_prob" || saved.ShapDrivers[0].Direction != "positive" {
		t.Fatalf("unexpected shap driver ordering: %+v", saved.ShapDrivers)
	}

	// Reject out-of-range probability and invalid role_tag.
	badProb := 1.5
	if _, err := uc.SaveAttribution(context.Background(), DriverAttribution{Symbol: "600519.SH", Strategy: "s", FinalProb: &badProb}); err == nil {
		t.Fatal("expected error for prob > 1")
	}
	if _, err := uc.SaveAttribution(context.Background(), DriverAttribution{Symbol: "600519.SH", Strategy: "s", RoleTag: "unknown_role"}); err == nil {
		t.Fatal("expected error for invalid role_tag")
	}

	rows, err := uc.AttributionsBySymbol(context.Background(), "600519.SH", 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("list failed: %+v %v", rows, err)
	}
}

func TestBuildAttributionFromFuseReconcilesWithMetaScore(t *testing.T) {
	snap := firstBoard("600519.SH")
	snap.Stage = rules.StageWarm
	snap.Overlay = rules.OverlayNormal
	snap.Factors = map[string]float64{
		rules.FactorOFIZ:             1.8,
		rules.FactorVPINPct:          0.25,
		rules.FactorKronosUpProb:     0.72,
		FactorEventDecayedImpact:     0.60,
		rules.FactorChanBeichiScore:  0.50,
		rules.FactorSealToFloatMV:    0.030,
	}
	st := rules.NewFirstBoard(rules.DefaultFirstBoard(), rules.DefaultPrice())
	cand := rules.Candidate{
		Snapshot: snap,
		Strategy: st,
		Score:    72.0,
	}
	aiScore := 80.0
	fuseRes := rules.DefaultFuse().FuseV2(rules.FuseInput{
		Snapshot:  snap,
		Strategy:  st.Name(),
		RuleScore: cand.Score,
		AIScore:   &aiScore,
		Overlay:   snap.Overlay,
	})
	attr := BuildAttributionFromFuse(cand, fuseRes, &AnalyzeOutput{Score: aiScore}, asOf)

	if attr.BaseProb == nil || attr.FinalProb == nil {
		t.Fatalf("BaseProb and FinalProb must be set: %+v", attr)
	}
	// 1. 验证每个出现在 ShapDrivers 里的多因子贡献与 FuseResult.FactorContributions 数学精确一致
	byKey := map[string]rules.FactorContribution{}
	for _, fc := range fuseRes.FactorContributions {
		byKey[fc.Key] = fc
	}
	for _, d := range attr.ShapDrivers {
		if fc, ok := byKey[d.Feature]; ok {
			want := math.Round((fc.Points/100.0)*1e4) / 1e4
			if math.Abs(d.Contribution-want) > 1e-6 {
				t.Fatalf("driver %s contribution=%.6f != MetaScore exact %.6f", d.Feature, d.Contribution, want)
			}
			if d.Value == nil || fc.Value == nil || math.Abs(*d.Value-*fc.Value) > 1e-9 {
				t.Fatalf("driver %s value mismatch: %v vs %v", d.Feature, d.Value, fc.Value)
			}
		}
	}

	// 2. 验证全量分解严格收敛到 FinalProb（无截断饱和时：BaseProb + aiDelta + ΣfactorPoints + multDelta == FinalProb）
	totalContrib := fuseRes.AIDelta/100.0 + fuseRes.FactorDelta/100.0 + (fuseRes.CombinedMult-1.0)*fuseRes.MetaScore/100.0
	reconstructed := *attr.BaseProb + totalContrib
	if math.Abs(reconstructed-*attr.FinalProb) > 1e-3 {
		t.Fatalf("reconstructed=%.4f != FinalProb=%.4f (base=%.4f totalContrib=%.4f)",
			reconstructed, *attr.FinalProb, *attr.BaseProb, totalContrib)
	}
}
