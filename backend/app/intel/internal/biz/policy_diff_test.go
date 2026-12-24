package biz

import (
	"strings"
	"testing"
)

func TestPolicySemanticDiffChineseDovishShift(t *testing.T) {
	prev := `会议强调，要坚持稳中求进工作总基调。实施稳健的货币政策，注重跨周期调节，防止资金空转。坚持房住不炒，严控地方债务风险。`
	curr := `会议强调，要坚持稳中求进工作总基调。明年要实施更加积极的财政政策和适度宽松的货币政策，加强超常规逆周期调节。大力提振消费，稳住楼市股市，择机降准降息。`

	diff := ComputePolicyDiff(prev, curr)
	if diff.HawkishDovishDelta == nil {
		t.Fatal("expected non-nil hawkish_dovish_delta when prevText is provided")
	}
	if *diff.HawkishDovishDelta >= -3.0 {
		t.Fatalf("expected strong dovish shift (delta < -3.0), got %v", *diff.HawkishDovishDelta)
	}
	if len(diff.AddedPhrases) == 0 || len(diff.RemovedPhrases) == 0 {
		t.Fatalf("expected non-empty added/removed phrases, got added=%v removed=%v", diff.AddedPhrases, diff.RemovedPhrases)
	}
	// Unchanged sentence ("会议强调，要坚持稳中求进工作总基调") must NOT appear in added or removed.
	for _, a := range diff.AddedPhrases {
		if strings.Contains(a, "稳中求进") {
			t.Errorf("unchanged sentence leaked into added_phrases: %s", a)
		}
	}
	if !strings.Contains(diff.PathSurpriseNote, "显著转鸽") {
		t.Errorf("expected PathSurpriseNote to identify strong dovish shift, got %q", diff.PathSurpriseNote)
	}
	if !strings.Contains(diff.PathSurpriseNote, "适度宽松") {
		t.Errorf("expected PathSurpriseNote to highlight added forward guidance cue 适度宽松, got %q", diff.PathSurpriseNote)
	}
}

func TestPolicySemanticDiffEnglishFOMCHawkishShift(t *testing.T) {
	prev := `The Committee seeks to achieve maximum employment and inflation at the rate of 2 percent. Recent indicators suggest disinflation and further progress on inflation. The Committee judges it appropriate to maintain an accommodative stance with downside risks to employment.`
	curr := `The Committee seeks to achieve maximum employment and inflation at the rate of 2 percent. Inflation remains elevated with upside risks to inflation. The Committee judges it appropriate to keep policy restrictive and higher for longer with no rush to cut.`

	diff := ComputePolicyDiff(prev, curr)
	if diff.HawkishDovishDelta == nil || *diff.HawkishDovishDelta <= 3.0 {
		t.Fatalf("expected strong hawkish shift (> 3.0), got %+v", diff.HawkishDovishDelta)
	}
	if !strings.Contains(diff.PathSurpriseNote, "显著转鹰") {
		t.Errorf("expected hawkish PathSurpriseNote, got %q", diff.PathSurpriseNote)
	}
	if len(diff.ChangedPairs) == 0 {
		t.Errorf("expected sentence replacement pairs to be detected")
	}
}

func TestPolicySemanticDiffFirstDocumentNoPrev(t *testing.T) {
	diff := ComputePolicyDiff("", "实施适度宽松的货币政策。大力提振消费。")
	if diff.HawkishDovishDelta != nil {
		t.Fatalf("first document without prevText must keep HawkishDovishDelta=nil (missing != 0), got %v", *diff.HawkishDovishDelta)
	}
	if diff.PrevStanceScore != nil {
		t.Fatalf("PrevStanceScore must be nil without prevText")
	}
	if len(diff.AddedPhrases) != 2 {
		t.Fatalf("expected 2 phrases in first document, got %v", diff.AddedPhrases)
	}
}
