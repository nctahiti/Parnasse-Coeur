package rag

import (
	"testing"
)

// =============================================================================
// Tests — tags inclusifs (+mot)
// =============================================================================

func TestExtractInclusiveTags(t *testing.T) {
	tests := []struct {
		query     string
		wantCount int    // nombre de tags inclusifs attendus
		wantBoost bool   // au moins un boost > 1.0 ?
	}{
		{query: "cancer +treatment", wantCount: 1, wantBoost: true},
		{query: "+cancer treatment", wantCount: 1, wantBoost: true},
		{query: "normal query without inclusive", wantCount: 0, wantBoost: false},
		{query: "maladie +cardiaque sans chirurgie", wantCount: 1, wantBoost: true},
	}

	for _, tt := range tests {
		res := ExtractQueryOpticsResult(tt.query)
		if len(res.Inclusive) != tt.wantCount {
			t.Errorf("query=%q : attendu %d tags inclusifs, got %d : %v", tt.query, tt.wantCount, len(res.Inclusive), res.Inclusive)
		}
		if tt.wantBoost {
			for _, coeff := range res.Inclusive {
				if coeff <= 1.0 {
					t.Errorf("query=%q : coefficient inclusif devrait être > 1.0, got %.4f", tt.query, coeff)
				}
			}
		}
	}
}

func TestApplyOpticsInclusive_NonDestructif(t *testing.T) {
	res := ExtractQueryOpticsResult("+treatment cancer")
	base := float32(0.7)

	// Présent → boost
	scorePresent := ApplyOpticsInclusive(base, "The treatment of cancer includes chemotherapy", res, false)
	if scorePresent <= base {
		t.Errorf("Run A présent : attendu > %.4f, got %.4f", base, scorePresent)
	}

	// Absent → neutre (chunk sans "treatment" NI "cancer" → pas de ray-tracing non plus)
	scoreAbsent := ApplyOpticsInclusive(base, "The prognosis depends on the stage of the disease", res, false)
	if scoreAbsent != base {
		t.Errorf("Run A absent : attendu %.4f (neutre), got %.4f", base, scoreAbsent)
	}
}

func TestApplyOpticsInclusive_Destructif(t *testing.T) {
	res := ExtractQueryOpticsResult("+treatment cancer")
	base := float32(0.7)

	// Présent → boost
	scorePresent := ApplyOpticsInclusive(base, "The treatment of cancer includes chemotherapy", res, true)
	if scorePresent <= base {
		t.Errorf("Run B présent : attendu > %.4f, got %.4f", base, scorePresent)
	}

	// Absent → pénalité
	scoreAbsent := ApplyOpticsInclusive(base, "Cancer is a serious disease affecting many people", res, true)
	if scoreAbsent >= base {
		t.Errorf("Run B absent : attendu < %.4f (pénalité), got %.4f", base, scoreAbsent)
	}
}

func TestApplyOpticsInclusive_NoTagsIsNoop(t *testing.T) {
	res := ExtractQueryOpticsResult("cancer treatment")
	base := float32(0.8)
	chunk := "cancer treatment options"

	scoreInclusive := ApplyOpticsInclusive(base, chunk, res, false)
	scoreClassic := ApplyOptics(base, chunk, res.Coeffs)

	if scoreInclusive != scoreClassic {
		t.Errorf("Sans tags : %.4f != %.4f", scoreInclusive, scoreClassic)
	}
}
