package agent

// ============================================================================
// context_builder.go — ContextBuilder : cœur sémantique de Geppetto
//
// Rôle :
//   1. Cherche dans le RAG scopé selon le périmètre actif (icônes discussion)
//   2. Construit un bloc de contexte injecté dans le prompt LLM
//   3. Détecte si le scope est trop étroit → directive d'élargissement
//   4. Retourne les métadonnées sources pour l'UI (stats + liens + fraîcheur)
//
// Séparation des responsabilités :
//   ContextBuilder  → prépare le contexte
//   Agent.BuildPrompt → assemble le prompt final
//   api_agent.go    → sérialise BuiltContext vers Flutter
// ============================================================================

import (
	"fmt"
	"strings"
	"time"

	"github.com/nicol/parnasse-backend/internal/rag"
)

// ScopedResult — copie locale de rag.RawScopedResult avec UpdatedAt typé.
// Évite l'import de models dans rag (cycle) tout en gardant les types corrects ici.

// ── Types exportés (utilisés par api_agent.go pour la réponse JSON) ─────────

// ContextSource représente une note utilisée pour construire la réponse.
// Envoyé au frontend — l'utilisateur voit titre + chemin, jamais le contenu.
type ContextSource struct {
	NoteID       string    `json:"note_id"`
	NoteTitle    string    `json:"note_title"`
	BlocID       string    `json:"bloc_id"`
	BlocTitle    string    `json:"bloc_title"`
	EtagereID    string    `json:"etagere_id"`
	EtagereTitle string    `json:"etagere_title"`
	UpdatedAt    time.Time `json:"updated_at"`
	Score        float32   `json:"score"`
	// Stale = la source a été modifiée APRÈS la requête.
	// Signal à l'utilisateur : "la réponse était juste au moment T, la note a changé depuis."
	Stale        bool      `json:"stale"`
}

// ContextSummary — stats de population du contexte, visible dans l'UI.
// L'utilisateur voit les chiffres, pas le contenu des sources.
type ContextSummary struct {
	NotesCount    int    `json:"notes_count"`
	BlocsCount    int    `json:"blocs_count"`
	EtageresCount int    `json:"etageres_count"`
	ScopeLevel    string `json:"scope"`
	// ScopeTooNarrow = Geppetto a trouvé moins de MinSourcesForScope sources.
	// → Directive incluse dans le prompt : Geppetto propose l'élargissement.
	ScopeTooNarrow bool   `json:"scope_too_narrow"`
	NextScope      string `json:"next_scope,omitempty"` // niveau suggéré si trop étroit
}

// BuiltContext — résultat complet du ContextBuilder.
type BuiltContext struct {
	// Bloc de texte prêt à injecter dans le prompt LLM
	PromptBlock string

	// Métadonnées pour le frontend
	Summary     ContextSummary
	Sources     []ContextSource
	RequestTime time.Time
}

// ── Seuils ──────────────────────────────────────────────────────────────────

const (
	// MinSourcesForScope : en dessous de ce seuil, le scope est jugé trop étroit.
	MinSourcesForScope = 2

	// TopKDefault : fallback si pas de budget fourni.
	TopKDefault = 6
)

// ── Interface RAG scopé ──────────────────────────────────────────────────────

// ScopedRAG implémenté par rag.RAGContext (étendu).
// Retourne des résultats structurés, pas un string — le ContextBuilder formate.
type ScopedRAG interface {
	SearchContextScoped(query string, scope rag.ScopeFilter, topK int) ([]rag.RawScopedResult, error)
}

// ── ContextBuilder ───────────────────────────────────────────────────────────

type ContextBuilder struct {
	rag ScopedRAG
}

func NewContextBuilder(r ScopedRAG) *ContextBuilder {
	return &ContextBuilder{rag: r}
}

// Build construit le contexte complet pour une requête.
//
//   query       = message utilisateur (utilisé pour la recherche sémantique)
//   scope       = périmètre actif (icônes fenêtre discussion)
//   budget      = budget tokenaire calculé par ComputeBudget (nil = defaults)
//   requestTime = horodatage de la requête (pour détection fraîcheur des sources)
func (cb *ContextBuilder) Build(query string, scope rag.ScopeFilter, budget *ContextBudget, requestTime time.Time) (*BuiltContext, error) {
	topK := TopKDefault
	maxChars := 800
	if budget != nil {
		topK     = budget.TopK
		maxChars = budget.MaxCharsPerChunk
	}

	raw, err := cb.rag.SearchContextScoped(query, scope, topK)
	if err != nil {
		return nil, fmt.Errorf("RAG search: %w", err)
	}

	ctx := &BuiltContext{RequestTime: requestTime}

	// ── Conversion RawScopedResult → ContextSource ──────────────────────────
	notesSeen    := map[string]bool{}
	blocsSeen    := map[string]bool{}
	etageresSeen := map[string]bool{}

	// Reconstruction résultats typés (UpdatedAt est stocké en interface{} dans raw)
	type typedResult struct {
		rag.RawScopedResult
		updatedAt time.Time
	}
	typed := make([]typedResult, 0, len(raw))
	for _, r := range raw {
		t, _ := r.UpdatedAt.(time.Time)
		typed = append(typed, typedResult{r, t})
	}

	for _, r := range typed {
		notesSeen[r.NoteID]       = true
		blocsSeen[r.BlocID]       = true
		etageresSeen[r.EtagereID] = true

		src := ContextSource{
			NoteID:    r.NoteID,
			NoteTitle: r.NoteTitle,
			BlocID:    r.BlocID,
			EtagereID: r.EtagereID,
			UpdatedAt: r.updatedAt,
			Score:     r.Score,
			Stale:     r.updatedAt.After(requestTime),
		}
		ctx.Sources = append(ctx.Sources, src)
	}

	ctx.Summary = ContextSummary{
		NotesCount:    len(notesSeen),
		BlocsCount:    len(blocsSeen),
		EtageresCount: len(etageresSeen),
		ScopeLevel:    string(scope.Level),
	}

	// ── Détection scope trop étroit ─────────────────────────────────────────
	if len(raw) < MinSourcesForScope && scope.Level != rag.ScopeLibrary {
		ctx.Summary.ScopeTooNarrow = true
		ctx.Summary.NextScope      = nextScopeLevel(scope.Level)
	}

	// ── Construction du bloc prompt ─────────────────────────────────────────
	ctx.PromptBlock = cb.buildPromptBlock(raw, ctx.Summary, scope, maxChars)

	return ctx, nil
}

// buildPromptBlock formate le contexte RAG pour injection dans le prompt LLM.
// Geppetto reçoit le contenu + la directive d'élargissement si nécessaire.
func (cb *ContextBuilder) buildPromptBlock(
	results  []rag.RawScopedResult,
	summary  ContextSummary,
	scope    rag.ScopeFilter,
	maxCharsPerChunk int,
) string {
	var sb strings.Builder

	// En-tête de contexte — Geppetto sait d'où vient l'information
	sb.WriteString(fmt.Sprintf(
		"**CONTEXTE PARNASSE (scope: %s — %d note(s) · %d bloc(s) · %d étagère(s)):**\n\n",
		summary.ScopeLevel, summary.NotesCount, summary.BlocsCount, summary.EtageresCount,
	))

	if len(results) == 0 {
		sb.WriteString("_Aucune source trouvée dans ce périmètre._\n")
	} else {
		for i, r := range results {
			path  := formatPath("", "", r.NoteTitle)
			chunk := TruncateChunk(r.Chunk, maxCharsPerChunk)
			sb.WriteString(fmt.Sprintf("[%d] %s (score:%.2f)\n%s\n\n", i+1, path, r.Score, chunk))
		}
	}

	// ── Directive d'élargissement ────────────────────────────────────────────
	// Geppetto est guide, pas exécutant. S'il voit peu de contexte, il le dit.
	if summary.ScopeTooNarrow {
		sb.WriteString(fmt.Sprintf(
			"\n**[DIRECTIVE SCOPE]** Tu n'as trouvé que %d source(s) dans ce %s. "+
				"Si ta réponse est incomplète ou imprécise, dis-le à l'utilisateur "+
				"avec cette formulation exacte : "+
				"\"Je vois peu de contexte ici. Veux-tu que j'élargisse à %s ?\". "+
				"Ne saute pas directement à bibliothèque — propose uniquement le niveau supérieur immédiat. "+
				"N'invente pas de contenu pour compenser le manque de contexte.\n",
			len(results), summary.ScopeLevel, summary.NextScope,
		))
	}

	return sb.String()
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func nextScopeLevel(current rag.ScopeLevel) string {
	switch current {
	case rag.ScopeNote:
		return "le bloc"
	case rag.ScopeBloc:
		return "l'étagère"
	case rag.ScopeEtagere:
		return "la bibliothèque"
	default:
		return "un périmètre plus large"
	}
}

func formatPath(etagere, bloc, note string) string {
	parts := []string{}
	if etagere != "" {
		parts = append(parts, etagere)
	}
	if bloc != "" {
		parts = append(parts, bloc)
	}
	if note != "" {
		parts = append(parts, note)
	}
	return strings.Join(parts, " › ")
}
