package rag

import (
	"fmt"
	"testing"
)

func TestOpticsLanguageDetection(t *testing.T) {
	cases := []struct {
		query    string
		wantLang string
	}{
		{"notes sans titre avec contexte",           "fr"},
		{"notes without title but with context",     "en"},
		{"e-ink performance",                        "unknown"},
		{"+ de contexte",                            "fr"},
		{"including performance but without lag",    "en"},
		{"sans titre but readable",                  "mixed"},
	}
	for _, c := range cases {
		lang := DetectOpticsLanguage(c.query)
		status := "✓"
		if lang.Lang != c.wantLang {
			status = "✗"
			t.Errorf("Q: %q → got %q, want %q", c.query, lang.Lang, c.wantLang)
		}
		fmt.Printf("%s %-45s → %-8s (conf:%.2f FR:%.1f EN:%.1f)\n",
			status, c.query, lang.Lang, lang.Confidence, lang.ScoreFR, lang.ScoreEN)
	}
}

func TestOpticsBilingualPanel(t *testing.T) {
	cases := []struct{ query, chunk string }{
		// Français
		{"e-ink + autonomie",            "autonomie et performance sur e-ink"},
		{"notes sans titre",             "note avec un titre bien défini"},
		{"sans aucun contexte",          "note sans contexte ni hiérarchie"},
		{"peu de contexte",              "note avec peu de contexte disponible"},
		{"Go plutôt que Python",         "comparaison Go et Python pour le backend"},
		// Anglais
		{"e-ink + performance",          "performance and stability on e-ink device"},
		{"notes without title",          "note with a well defined title"},
		{"without any context",          "note without context or hierarchy"},
		{"Go rather than Python",        "comparison between Go and Python backend"},
		{"including performance but without lag", "performance results without lag on device"},
		// Neutre
		{"e-ink performance",            "performance sur dispositif e-ink stable"},
	}

	base := float32(0.42)
	fmt.Printf("\n%-50s  %-8s  %s\n", "Query", "Lang", "Effect")
	fmt.Println(string(make([]byte, 75)))
	for _, c := range cases {
		coeffs, lang := ExtractQueryOpticsWithLang(c.query)
		final := ApplyOptics(base, c.chunk, coeffs)
		delta := final / base
		marker := "→"
		if delta > 1.01 { marker = "▲" }
		if delta < 0.99 { marker = "▼" }
		fmt.Printf("%-50s  %-8s  %s ×%.3f (%.3f→%.3f)\n",
			c.query, lang.Lang, marker, delta, base, final)
	}
}
