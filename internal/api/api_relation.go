package api

// ============================================================================
// api_relation.go — Healthcheck sémantique de la relation Cœur ↔ Modèle
//
// GET /api/agent/relation
//
// Pas un ping — une vérification de compréhension mutuelle.
// 4 sondes, qualité de relation : forte | bonne | partielle | absente
// ============================================================================

import (
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/agent"
	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/rag"
)

type RelationProbe struct {
	Name       string `json:"name"`
	Status     string `json:"status"`    // "ok" | "partial" | "fail"
	Detail     string `json:"detail"`
	DurationMs int64  `json:"duration_ms"`
}

type RelationReport struct {
	Quality  string          `json:"quality"` // "forte"|"bonne"|"partielle"|"absente"
	Score    int             `json:"score"`   // 0-4
	ModelID  string          `json:"model_id"`
	Provider string          `json:"provider"`
	Probes   []RelationProbe `json:"probes"`
	Advice   string          `json:"advice,omitempty"`
}

func (s *Server) registerRelationRoutes() {
	s.router.GET("/api/agent/relation", s.getRelation)
}

func (s *Server) getRelation(c *gin.Context) {
	settings, err := s.storage.LoadAgentSettings()
	if err != nil {
		respondError(c, 500, "impossible de charger les settings")
		return
	}

	var probes []RelationProbe
	score := 0

	p1 := s.probeIdentity(settings)
	probes = append(probes, p1)
	if p1.Status == "ok" { score++ }

	p2 := s.probeContext(settings)
	probes = append(probes, p2)
	if p2.Status == "ok" { score++ }

	p3 := s.probeMemory()
	probes = append(probes, p3)
	if p3.Status == "ok" { score++ }

	p4 := s.probeCapabilities(settings)
	probes = append(probes, p4)
	if p4.Status == "ok" { score++ }

	quality, advice := relationQuality(score, probes)

	c.JSON(200, RelationReport{
		Quality:  quality,
		Score:    score,
		ModelID:  settings.Model,
		Provider: string(settings.Provider),
		Probes:   probes,
		Advice:   advice,
	})
}

// ── Sonde 1 : Identité ────────────────────────────────────────────────────────
// Le modèle sait-il qui il est dans le Parnasse ?

func (s *Server) probeIdentity(st models.AgentSettings) RelationProbe {
	t0 := time.Now()
	p := RelationProbe{Name: "identité"}

	prompts, _ := s.storage.LoadAgentPrompts()
	modelKey := sanitizeModelKey(st.Model)
	systemPrompt := prompts.ForModel(modelKey)
	if systemPrompt == "" {
		systemPrompt = prompts.Note
	}
	if systemPrompt == "" {
		p.Status = "fail"
		p.Detail = "aucun prompt système — bootstrap non effectué"
		p.DurationMs = time.Since(t0).Milliseconds()
		return p
	}

	probe := systemPrompt + "\n\n---\n\nRéponds en une phrase : quel est ton rôle ici ?"
	slim := st
	slim.MaxTokens = 80
	provider := agent.NewNetworkProvider()
	resp, err := provider.Generate(probe, slim)
	if err != nil {
		p.Status = "fail"
		p.Detail = fmt.Sprintf("modèle inaccessible: %v", err)
		p.DurationMs = time.Since(t0).Milliseconds()
		return p
	}

	resp = strings.TrimSpace(resp)
	lower := strings.ToLower(resp)
	anchors := []string{"geppetto", "parnasse", "notes", "nicolas", "fil", "connexion", "relier", "créatif"}
	hits := 0
	for _, a := range anchors {
		if strings.Contains(lower, a) { hits++ }
	}

	p.Detail = fmt.Sprintf("%q", truncStr(resp, 120))
	switch {
	case hits >= 2: p.Status = "ok"
	case hits == 1: p.Status = "partial"
	default:        p.Status = "fail"
	}
	p.DurationMs = time.Since(t0).Milliseconds()
	return p
}

// ── Sonde 2 : Contexte ────────────────────────────────────────────────────────
// Le modèle comprend-il un fragment de contenu injecté ?

func (s *Server) probeContext(st models.AgentSettings) RelationProbe {
	t0 := time.Now()
	p := RelationProbe{Name: "contexte"}

	// Trouver une note réelle non vide
	var title, content string
outer:
	for _, lib := range s.allLibraries() {
		ets, _ := s.storage.ListEtageres(lib.ID)
		for _, et := range ets {
			blocs, _ := s.storage.ListBlocs(lib.ID, et.ID)
			for _, bl := range blocs {
				notes, _ := s.storage.ListNotes(lib.ID, et.ID, bl.ID)
				for _, n := range notes {
					if len(strings.TrimSpace(n.Content)) > 80 {
						title   = n.Title
						content = truncStr(strings.TrimSpace(n.Content), 200)
						break outer
					}
				}
			}
		}
	}

	if content == "" {
		p.Status = "partial"
		p.Detail = "aucune note avec contenu disponible"
		p.DurationMs = time.Since(t0).Milliseconds()
		return p
	}

	probe := fmt.Sprintf("Voici un extrait de note :\n\nTitre : %s\nContenu : %s\n\nEn une phrase, de quoi parle cette note ?", title, content)
	slim := st
	slim.MaxTokens = 80
	provider := agent.NewNetworkProvider()
	resp, err := provider.Generate(probe, slim)
	if err != nil {
		p.Status = "fail"
		p.Detail = fmt.Sprintf("modèle inaccessible: %v", err)
		p.DurationMs = time.Since(t0).Milliseconds()
		return p
	}

	resp = strings.TrimSpace(resp)
	isQuestion := strings.HasSuffix(strings.TrimRight(resp, " "), "?")
	if len(resp) > 20 && !isQuestion {
		p.Status = "ok"
		p.Detail = fmt.Sprintf("note %q → %q", truncStr(title, 30), truncStr(resp, 80))
	} else {
		p.Status = "partial"
		p.Detail = fmt.Sprintf("réponse ambiguë: %q", truncStr(resp, 80))
	}
	p.DurationMs = time.Since(t0).Milliseconds()
	return p
}

// ── Sonde 3 : Mémoire ────────────────────────────────────────────────────────
// L'index RAG est-il vivant et peuplé ?

func (s *Server) probeMemory() RelationProbe {
	t0 := time.Now()
	p := RelationProbe{Name: "mémoire"}

	if s.indexer == nil {
		p.Status = "fail"
		p.Detail = "indexeur RAG absent"
		p.DurationMs = time.Since(t0).Milliseconds()
		return p
	}

	indexSize := s.indexer.Index().Len()
	ragCtx := rag.NewRAGContext(s.indexer)
	results, err := ragCtx.SearchContextScoped(
		"Parnasse notes mémoire",
		rag.ScopeFilter{Level: rag.ScopeLibrary},
		3,
	)

	switch {
	case err != nil:
		p.Status = "fail"
		p.Detail = fmt.Sprintf("RAG inaccessible: %v", err)
	case indexSize == 0:
		p.Status = "fail"
		p.Detail = "index vide — lancer une réindexation"
	case len(results) == 0:
		p.Status = "partial"
		p.Detail = fmt.Sprintf("%d vecteurs mais aucun résultat sur sonde basique", indexSize)
	default:
		p.Status = "ok"
		p.Detail = fmt.Sprintf("%d vecteurs, %d résultats sur sonde", indexSize, len(results))
	}
	p.DurationMs = time.Since(t0).Milliseconds()
	return p
}

// ── Sonde 4 : Capacités ──────────────────────────────────────────────────────
// Les réglages permettent-ils un usage correct ?

func (s *Server) probeCapabilities(st models.AgentSettings) RelationProbe {
	t0 := time.Now()
	p := RelationProbe{Name: "capacités"}

	var issues []string
	if st.MaxTokens < 256     { issues = append(issues, fmt.Sprintf("max_tokens trop bas (%d)", st.MaxTokens)) }
	if st.Temperature == 0    { issues = append(issues, "temperature=0 : génération déterministe totale") }
	if st.Temperature > 1.5   { issues = append(issues, fmt.Sprintf("temperature élevée (%.1f)", st.Temperature)) }
	if st.EndpointURL == ""   { issues = append(issues, "endpoint non configuré") }
	if st.Model == ""         { issues = append(issues, "modèle non configuré") }

	prompts, _ := s.storage.LoadAgentPrompts()
	hasBootstrap := prompts.ForModel(sanitizeModelKey(st.Model)) != ""
	if !hasBootstrap { issues = append(issues, "bootstrap manquant — POST /api/agent/bootstrap") }

	switch {
	case len(issues) == 0:
		p.Status = "ok"
		p.Detail = fmt.Sprintf("model=%s temp=%.2f max_tokens=%d bootstrap=✓",
			truncStr(st.Model, 30), st.Temperature, st.MaxTokens)
	case len(issues) == 1 && hasBootstrap:
		p.Status = "partial"
		p.Detail = issues[0]
	default:
		p.Status = "fail"
		p.Detail = strings.Join(issues, " · ")
	}
	p.DurationMs = time.Since(t0).Milliseconds()
	return p
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func (s *Server) allLibraries() []models.Library {
	libs, _ := s.storage.ListLibraries()
	return libs
}

func relationQuality(score int, probes []RelationProbe) (string, string) {
	switch score {
	case 4: return "forte", ""
	case 3:
		for _, p := range probes {
			if p.Status != "ok" {
				return "bonne", fmt.Sprintf("amélioration sur '%s' : %s", p.Name, p.Detail)
			}
		}
		return "bonne", ""
	case 2: return "partielle", "vérifier le bootstrap et la réindexation RAG"
	default: return "absente", "le modèle ne répond pas ou n'est pas connecté au contexte Parnasse"
	}
}

func truncStr(s string, n int) string {
	if len(s) <= n { return s }
	return s[:n] + "…"
}
