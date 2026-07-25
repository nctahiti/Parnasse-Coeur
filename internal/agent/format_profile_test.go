// internal/agent/format_profile_test.go
package agent

import (
	"strings"
	"testing"
)

func TestExtractMistralFormat(t *testing.T) {
	// Réponse réelle de Mistral avec le préambule MDM
	mistralResponse := `Intention précise : navigation poétique à travers les mots
Tension sémantique : fermeture et ouverture du sens
Thème traversant : le mot comme miroir de la pensée

Résumé en deux phrases : Le sujet ferme un mot, ce qui pourrait suggérer une volonté de cacher ou de protéger quelque chose. Cette action est mise en relation avec un miroir, symbole de réflexion et d'introspection.`

	extractor := &FormatExtractor{}
	profile, err := extractor.Extract("mistral", mistralResponse)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}

	// Vérifier les marqueurs appris
	if len(profile.TagMarkers) < 3 {
		t.Errorf("TagMarkers attendus ≥3, reçu %d: %v", len(profile.TagMarkers), profile.TagMarkers)
	}
	if len(profile.SummaryMarkers) == 0 {
		t.Error("Aucun SummaryMarker appris")
	}

	// Parser avec le profil appris
	parser := &FormatParser{Profile: profile}
	tags, summary := parser.Parse(mistralResponse)

	if len(tags) == 0 {
		t.Error("Aucun tag extrait")
	}
	if summary == "" {
		t.Error("Aucun résumé extrait")
	}

	t.Logf("Tags (%d): %v", len(tags), tags)
	t.Logf("Summary: %s", summary[:min(80, len(summary))])

	// Vérifier que le résumé a du sens
	if strings.Contains(summary, "Theorem") || strings.Contains(summary, "Brain") {
		t.Error("Résumé contient une hallucination")
	}
}

func TestExtractFallbackFormat(t *testing.T) {
	// Format || (llama3.2 ancien prompt)
	llamaResponse := "poésie manuelle, exploration du geste, traces d'encre || Le poète explore la matérialité de l'écriture manuscrite comme une forme de résistance à l'immatériel numérique."

	extractor := &FormatExtractor{}
	_, err := extractor.Extract("llama3.2", llamaResponse)
	if err != nil {
		// Format || sans marqueurs → l'extracteur échoue, c'est normal
		// On utilisera ParseJardinierResponse en fallback
		t.Logf("Fallback attendu: %v", err)
	}
}

func TestRoundTrip(t *testing.T) {
	// Simuler une réponse structurée, extraire, re-parser
	response := `TAGS: poésie, écriture, introspection
RÉSUMÉ: L'auteur explore le thème du geste créatif à travers l'écriture.`

	extractor := &FormatExtractor{}
	profile, err := extractor.Extract("test-model", response)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}

	parser := &FormatParser{Profile: profile}
	tags, summary := parser.Parse(response)

	if len(tags) != 3 {
		t.Errorf("Attendu 3 tags, reçu %d: %v", len(tags), tags)
	}
	if summary == "" {
		t.Error("Résumé vide")
	}

	t.Logf("✓ Tags: %v", tags)
	t.Logf("✓ Summary: %s", summary)
}
