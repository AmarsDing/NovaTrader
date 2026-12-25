package rules

import (
	"math"
	"testing"
)

func TestHardFilterDelistAndUnderInvestigation(t *testing.T) {
	p := DefaultFunnel()

	cases := []struct {
		name   string
		want   string
		mutate func(*Snapshot)
	}{
		{
			name:   "struct DelistRisk",
			want:   DropDelistRisk,
			mutate: func(s *Snapshot) { s.DelistRisk = true },
		},
		{
			name:   "factor delist_risk",
			want:   DropDelistRisk,
			mutate: func(s *Snapshot) { s.Factors = map[string]float64{FactorDelistRisk: 1} },
		},
		{
			name:   "struct UnderInvestigation",
			want:   DropUnderInvestigation,
			mutate: func(s *Snapshot) { s.UnderInvestigation = true },
		},
		{
			name:   "factor under_investigation",
			want:   DropUnderInvestigation,
			mutate: func(s *Snapshot) { s.Factors = map[string]float64{FactorUnderInvestigation: 1} },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := firstBoardSnap()
			tc.mutate(&s)
			if got := HardFilter(s, p, nil); got != tc.want {
				t.Fatalf("HardFilter = %q, want %q", got, tc.want)
			}
		})
	}

	// 显式 0 值（无风险）必须通过
	clean := firstBoardSnap()
	clean.Factors = map[string]float64{FactorDelistRisk: 0, FactorUnderInvestigation: 0}
	if got := HardFilter(clean, p, nil); got != "" {
		t.Fatalf("explicit 0 hazard flags must pass HardFilter, got %q", got)
	}
}

func TestWinsorizeMAD(t *testing.T) {
	// 正常样本 [1, 2, 3, 4, 5, 100] + NaN/Inf：med=3.5, deviations=[2.5,1.5,0.5,0.5,1.5,96.5],
	// MAD=1.5, sigmaMAD=1.4826*1.5=2.2239, 3*sigmaMAD=6.6717 → hi=10.1717
	in := map[string]float64{
		"A": 1, "B": 2, "C": 3, "D": 4, "E": 5, "OUTLIER": 100,
		"NAN": math.NaN(), "INF": math.Inf(1),
	}
	out := WinsorizeMAD(in, 3.0)
	if _, ok := out["NAN"]; ok {
		t.Fatal("NaN must be omitted from WinsorizeMAD output")
	}
	if _, ok := out["INF"]; ok {
		t.Fatal("Inf must be omitted from WinsorizeMAD output")
	}
	wantHi := 3.5 + 3.0*1.4826*1.5
	near(t, "clipped outlier", out["OUTLIER"], wantHi, 1e-6)
	near(t, "unclipped normal", out["C"], 3.0, 1e-9)

	// 全相同值（MAD == 0）不得产生 NaN
	flatOut := WinsorizeMAD(map[string]float64{"A": 5, "B": 5, "C": 5}, 3.0)
	if flatOut["A"] != 5 || flatOut["B"] != 5 || flatOut["C"] != 5 {
		t.Fatalf("zero-MAD output corrupted: %+v", flatOut)
	}
}

func TestZScoreAndNeutralizeByGroup(t *testing.T) {
	in := map[string]float64{"A": 10, "B": 20, "C": 30, "NAN": math.NaN()}
	z := ZScore(in)
	if len(z) != 3 {
		t.Fatalf("expected 3 finite z-scores, got %+v", z)
	}
	mean := (z["A"] + z["B"] + z["C"]) / 3.0
	near(t, "z mean", mean, 0, 1e-9)
	varSum := z["A"]*z["A"] + z["B"]*z["B"] + z["C"]*z["C"]
	near(t, "z sample std", math.Sqrt(varSum/2.0), 1.0, 1e-9)
	near(t, "z A", z["A"], -1.0, 1e-9)
	near(t, "z C", z["C"], +1.0, 1e-9)

	// 零方差安全返回 0，绝无 NaN
	zFlat := ZScore(map[string]float64{"A": 7, "B": 7})
	if zFlat["A"] != 0 || zFlat["B"] != 0 {
		t.Fatalf("zero-std ZScore should be 0, got %+v", zFlat)
	}

	// 行业组内中性化
	neut := NeutralizeByGroup(
		map[string]float64{"T1": 10, "T2": 20, "F1": 100, "F2": 120},
		map[string]string{"T1": "tech", "T2": "tech", "F1": "fin", "F2": "fin"},
	)
	near(t, "T1", neut["T1"], -5, 1e-9)
	near(t, "T2", neut["T2"], +5, 1e-9)
	near(t, "F1", neut["F1"], -10, 1e-9)
	near(t, "F2", neut["F2"], +10, 1e-9)
}

func TestScreenMultiFactorCrossSectionComposite(t *testing.T) {
	makeStock := func(sym string, factors map[string]float64) Snapshot {
		s := firstBoardSnap()
		s.Symbol = sym
		s.Factors = factors
		return s
	}

	strong := makeStock("600001.SH", map[string]float64{
		FactorOFIZ:               2.4,
		FactorVPINPct:            0.20, // 低毒性 → 正向
		FactorKronosUpProb:       0.82,
		FactorEventDecayedImpact: 0.90,
		FactorChanBeichiScore:    0.80,
		FactorSealToFloatMV:      0.040,
	})
	mid := makeStock("600002.SH", map[string]float64{
		FactorOFIZ:               0.1,
		FactorVPINPct:            0.50,
		FactorKronosUpProb:       0.55,
		FactorEventDecayedImpact: 0.10,
		FactorChanBeichiScore:    0.0,
		FactorSealToFloatMV:      0.015,
	})
	weak := makeStock("600003.SH", map[string]float64{
		FactorOFIZ:               -2.2,
		FactorVPINPct:            0.95, // 高毒性 → 负向
		FactorKronosUpProb:       0.25,
		FactorEventDecayedImpact: -0.70,
		FactorChanBeichiScore:    -0.85,
		FactorSealToFloatMV:      0.003,
	})
	sparse := makeStock("600004.SH", map[string]float64{
		FactorOFIZ: 0.5,
		// 其余 5 因子缺失，严守「没取到 ≠ 0」
	})
	delist := makeStock("600005.SH", map[string]float64{FactorOFIZ: 9.0})
	delist.DelistRisk = true
	invest := makeStock("600006.SH", map[string]float64{FactorOFIZ: 9.0})
	invest.UnderInvestigation = true

	res := Screen(ctx, []Snapshot{strong, mid, weak, sparse, delist, invest}, Templates(nil), DefaultFunnel(), nil)
	if res.Dropped[DropDelistRisk] != 1 || res.Dropped[DropUnderInvestigation] != 1 {
		t.Fatalf("delist/investigation must be dropped in HardFilter: %+v", res.Dropped)
	}
	if len(res.Ranked) != 4 {
		t.Fatalf("expected 4 ranked candidates, got %d", len(res.Ranked))
	}

	for _, c := range res.Ranked {
		if c.Composite.AlphaPoints != 0 {
			t.Fatalf("factors without IC evidence must not score: %+v", c.Composite)
		}
	}
	// 合成口径本身用人工先验权重检验。
	comps := ComputeMultiFactorCrossSection([]Snapshot{strong, mid, weak, sparse}, WithPrior(DefaultMultiFactorSpecs(), 1))
	csStrong := comps["600001.SH"]
	csWeak := comps["600003.SH"]
	csSparse := comps["600004.SH"]
	if csStrong == nil || !csStrong.CrossSection || csStrong.ObservedCount != 6 || csStrong.AlphaPoints <= 0 || csStrong.Score <= 50 {
		t.Fatalf("strong composite unexpected: %+v", csStrong)
	}
	if csWeak == nil || !csWeak.CrossSection || csWeak.ObservedCount != 6 || csWeak.AlphaPoints >= 0 || csWeak.Score >= 50 {
		t.Fatalf("weak composite unexpected: %+v", csWeak)
	}
	if csStrong.Score <= csWeak.Score {
		t.Fatalf("strong score %.2f must exceed weak score %.2f", csStrong.Score, csWeak.Score)
	}
	if csSparse == nil || csSparse.ObservedCount != 1 {
		t.Fatalf("sparse candidate should observe exactly 1 factor: %+v", csSparse)
	}
	for _, fc := range csSparse.Contributions {
		if fc.Key != FactorOFIZ && (fc.Observed || fc.Value != nil || fc.ZScore != nil || fc.Points != 0) {
			t.Fatalf("missing factor %s must have nil value/zscore and 0 points: %+v", fc.Key, fc)
		}
	}
}
