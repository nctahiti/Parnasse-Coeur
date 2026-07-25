// internal/agent/format_profile.go
// ── FormatProfile : parseur auto-adaptatif ──
//
// Intention : le modèle choisit son propre format de réponse.
// Le parseur apprend ce format une fois, puis l'utilise pour tous les appels.
//
// Architecture en couches :
//   1. FormatProfile   → structure apprise (les marqueurs que le modèle utilise)
//   2. FormatExtractor → extrait le profil depuis un exemple de réponse
//   3. FormatParser    → parse les réponses futures avec le profil appris
//
// Généralisable à tout rôle : Jardinier (tags+résumé), Geppetto (outils), Scanner.

package agent

import (
	"fmt"
	"strings"
)

// ── Couche 1 : FormatProfile ──────────────────────────────────────────────

// FormatProfile décrit comment un modèle structure ses réponses.
// Appris une fois par modèle, réutilisé pour tous les appels.
type FormatProfile struct {
	// Identité
	ModelName string `json:"model_name"`

	// Marqueurs de section
	TagMarkers     []string `json:"tag_markers"`     // ex: ["TAGS:", "Tags:", "@tag"]
	SummaryMarkers []string `json:"summary_markers"` // ex: ["RÉSUMÉ:", "Résumé:", "@resume"]

	// Structure des tags
	TagDelimiter  string `json:"tag_delimiter"`  // ex: ",", " | ", "\n"
	TagMultiline  bool   `json:"tag_multiline"`  // true si un tag par ligne
	TagStripChars string `json:"tag_strip_chars"` // ex: "*\"'-•"

	// Position
	SummaryAfterTags bool `json:"summary_after_tags"` // true si résumé après les tags
}

// ── Couche 2 : FormatExtractor ────────────────────────────────────────────

// FormatExtractor apprend le profil d'un modèle à partir d'un exemple de réponse.
type FormatExtractor struct{}

// Extract analyse une réponse pour en extraire le format.
// Retourne le profil appris.
func (e *FormatExtractor) Extract(modelName string, exampleResponse string) (*FormatProfile, error) {
	p := &FormatProfile{
		ModelName:        modelName,
		TagDelimiter:     ",",
		SummaryAfterTags: true,
		TagStripChars:    `*"'•-`,
	}

	lines := strings.Split(exampleResponse, "\n")

	// Chercher les marqueurs de tags
	tagLines := []int{}
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		// Détecter les marqueurs par mot-clé
		lower := strings.ToLower(line)
		if strings.Contains(lower, "tag") || strings.Contains(lower, "intention") ||
			strings.Contains(lower, "tension") || strings.Contains(lower, "thème") ||
			strings.Contains(lower, "theme") {
			tagLines = append(tagLines, i)
			if idx := strings.Index(line, ":"); idx >= 0 {
				marker := strings.TrimSpace(line[:idx+1])
				if !contains(p.TagMarkers, marker) {
					p.TagMarkers = append(p.TagMarkers, marker)
				}
			}
		}

		// Détecter les marqueurs de résumé
		if strings.Contains(lower, "résumé") || strings.Contains(lower, "resume") ||
			strings.Contains(lower, "summary") {
			if idx := strings.Index(line, ":"); idx >= 0 {
				marker := strings.TrimSpace(line[:idx+1])
				if !contains(p.SummaryMarkers, marker) {
					p.SummaryMarkers = append(p.SummaryMarkers, marker)
				}
			}
			// Le résumé est-il avant ou après les tags ?
			if len(tagLines) > 0 && i > tagLines[0] {
				p.SummaryAfterTags = true
			} else if len(tagLines) > 0 {
				p.SummaryAfterTags = false
			}
		}
	}

	// Détecter le délimiteur de tags
	if len(tagLines) >= 2 {
		// Si tags sur des lignes séparées → multiligne
		p.TagMultiline = true
		p.TagDelimiter = "\n"
	} else if len(tagLines) == 1 {
		// Si tags sur une seule ligne, chercher le délimiteur
		line := strings.TrimSpace(lines[tagLines[0]])
		if idx := strings.Index(line, ":"); idx >= 0 {
			after := strings.TrimSpace(line[idx+1:])
			for _, delim := range []string{",", " | ", ";", " - "} {
				if strings.Contains(after, delim) {
					p.TagDelimiter = delim
					p.TagMultiline = false
					break
				}
			}
		}
	}

	if len(p.TagMarkers) == 0 && len(p.SummaryMarkers) == 0 {
		return nil, fmt.Errorf("impossible d'extraire le format de la réponse")
	}

	return p, nil
}

// ── Couche 3 : FormatParser ───────────────────────────────────────────────

// FormatParser parse les réponses futures avec le profil appris.
type FormatParser struct {
	Profile *FormatProfile
}

// Parse extrait les tags et le résumé d'une réponse selon le profil appris.
func (p *FormatParser) Parse(raw string) (tags []string, summary string) {
	if p.Profile == nil {
		return
	}

	lines := strings.Split(raw, "\n")
	inTags := false

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		matched := false

		// Chercher un marqueur de résumé
		for _, m := range p.Profile.SummaryMarkers {
			if idx := strings.Index(strings.ToLower(line), strings.ToLower(
				strings.TrimRight(m, ":"))); idx >= 0 {
				inTags = false
				matched = true
				if colonIdx := strings.Index(line, ":"); colonIdx >= 0 {
					summary = strings.TrimSpace(line[colonIdx+1:])
					summary = strings.Trim(summary, `*"'`)
				}
				break
			}
		}

		// Chercher un marqueur de tag
		if !matched {
			for _, m := range p.Profile.TagMarkers {
				if idx := strings.Index(strings.ToLower(line), strings.ToLower(
					strings.TrimRight(m, ":"))); idx >= 0 {
					inTags = true
					matched = true
					if colonIdx := strings.Index(line, ":"); colonIdx >= 0 {
						after := strings.TrimSpace(line[colonIdx+1:])
						if p.Profile.TagMultiline {
							// Un tag par ligne → extraire le tag
							t := strings.TrimSpace(after)
							t = strings.Trim(t, p.Profile.TagStripChars)
							if len(t) > 2 {
								tags = append(tags, t)
							}
						} else {
							// Tags séparés par délimiteur
							for _, t := range strings.Split(after, p.Profile.TagDelimiter) {
								t = strings.TrimSpace(t)
								t = strings.Trim(t, p.Profile.TagStripChars)
								if len(t) > 2 {
									tags = append(tags, t)
								}
							}
						}
					}
					break
				}
			}
		}

		// En mode capture tags : lignes suivantes après un marqueur
		if !matched && inTags && p.Profile.TagMultiline {
			t := strings.TrimLeft(line, "*-•1234567890. )	")
			t = strings.TrimSpace(t)
			t = strings.Trim(t, p.Profile.TagStripChars)
			if len(t) > 2 {
				tags = append(tags, t)
			}
		}
	}

	return
}

// ── Helpers ────────────────────────────────────────────────────────────────

func contains(slice []string, s string) bool {
	for _, item := range slice {
		if item == s {
			return true
		}
	}
	return false
}
