package rag

import (
	"fmt"
	"strings"
)

// ============================================================================
// context.go — Adaptateurs RAG → Agent
//
// RAGContext implémente deux interfaces :
//   agent.RAGSearcher      → compat ancien (retourne string)
//   agent.ScopedRAG        → nouveau (retourne []ScopedResult structurés)
// ============================================================================

// RAGContext adapte l'Indexer pour satisfaire les interfaces agent.
type RAGContext struct {
	indexer *Indexer
}

func NewRAGContext(ix *Indexer) *RAGContext {
	return &RAGContext{indexer: ix}
}

// ── agent.RAGSearcher (compat) ───────────────────────────────────────────────

// SearchContext — retourne les top-K chunks formatés pour le prompt (ancien comportement).
func (r *RAGContext) SearchContext(query, libraryID, etagereID string, topK int) string {
	if r.indexer.Index().Len() == 0 {
		return ""
	}

	opticsRes := ExtractQueryOpticsResult(query)

	vec, err := r.indexer.Embedder().Embed(query)
	if err != nil {
		return ""
	}

	results := r.indexer.Index().Search(vec, topK, libraryID, etagereID)

	hasOptics := len(opticsRes.Coeffs) > 0 || len(opticsRes.Inclusive) > 0
	if hasOptics {
		for i := range results {
			results[i].Score = ApplyOpticsInclusive(results[i].Score, results[i].Chunk, opticsRes, false)
		}
		for i := 1; i < len(results); i++ {
			for j := i; j > 0 && results[j].Score > results[j-1].Score; j-- {
				results[j], results[j-1] = results[j-1], results[j]
			}
		}
	}
	if len(results) == 0 {
		return ""
	}

	var sb strings.Builder
	for i, r := range results {
		sb.WriteString(fmt.Sprintf(
			"[%d] note:%s (score:%.2f sem:%.2f hier:%.2f fresh:%.2f)\n%s\n\n",
			i+1, r.NoteID, r.Score, r.ScoreSem, r.ScoreHier, r.ScoreFresh, r.Chunk,
		))
	}
	return sb.String()
}

// ── agent.ScopedRAG ──────────────────────────────────────────────────────────

// ScopedResult est défini dans agent/ — on importe ici via une interface locale
// pour éviter l'import circulaire. RAGContext retourne les données brutes via
// RawScopedResult, le ContextBuilder les convertit.

// RawScopedResult — données brutes sortant de l'index, sans logique agent.
type RawScopedResult struct {
	NoteID    string
	NoteTitle string
	BlocID    string
	EtagereID string
	Chunk     string
	Score     float32
	UpdatedAt interface{} // time.Time — évite import cycle avec models
}

// SearchContextScoped — implémente agent.ScopedRAG via le proxy ci-dessous.
// Retourne les résultats avec scope strict appliqué.
func (r *RAGContext) SearchContextScoped(query string, scope ScopeFilter, topK int) ([]RawScopedResult, error) {
	if r.indexer.Index().Len() == 0 {
		return nil, nil
	}

	opticsRes := ExtractQueryOpticsResult(query)

	vec, err := r.indexer.Embedder().Embed(query)
	if err != nil {
		return nil, fmt.Errorf("embed: %w", err)
	}

	gravity := float32(0.5)
	var results []SearchResult
	if scope.IsStrict() {
		results = r.indexer.Index().SearchScoped(vec, query, topK, scope, gravity)
	} else {
		results = r.indexer.Index().Search(vec, topK, scope.LibraryID, scope.EtagereID)
	}

	hasOptics := len(opticsRes.Coeffs) > 0 || len(opticsRes.Inclusive) > 0
	if hasOptics {
		for i := range results {
			results[i].Score = ApplyOpticsInclusive(results[i].Score, results[i].Chunk, opticsRes, false)
		}
		for i := 1; i < len(results); i++ {
			for j := i; j > 0 && results[j].Score > results[j-1].Score; j-- {
				results[j], results[j-1] = results[j-1], results[j]
			}
		}
	}

	out := make([]RawScopedResult, 0, len(results))
	for _, res := range results {
		out = append(out, RawScopedResult{
			NoteID:    res.NoteID,
			NoteTitle: res.Title,
			BlocID:    res.BlocID,
			EtagereID: res.EtagereID,
			Chunk:     res.Chunk,
			Score:     res.Score,
			UpdatedAt: res.UpdatedAt,
		})
	}
	return out, nil
}
