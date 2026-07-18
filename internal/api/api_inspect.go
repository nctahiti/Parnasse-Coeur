package api

// ============================================================================
// api_inspect.go — La Porte : introspection du contexte agent
//
// Endpoints :
//   POST /api/agent/inspect  → voir exactement ce que Geppetto verrait
//                              sans appel LLM (pas de tokens consommés)
//
// Usage principal : Parnasse (l'agent-développeur) teste le contexte depuis
// son terminal, ressent l'ergonomie, itère sur la qualité du prompt.
// ============================================================================

import (
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/agent"
	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/rag"
)

type InspectRequest struct {
	Query    string  `json:"query" binding:"required"`
	Scope    string  `json:"scope"`    // "note"|"bloc"|"etagere"|"library"
	LibraryID string `json:"library_id"`
	EtagereID string `json:"etagere_id"`
	BlocID    string `json:"bloc_id"`
	NoteID    string `json:"note_id"`
	WindowRatio float32 `json:"window_ratio"` // [0.2–1.0], défaut 0.8
	View        string  `json:"view"`
}

type InspectResponse struct {
	// Le prompt complet qui serait envoyé au LLM
	PromptBuilt string `json:"prompt_built"`

	// Bloc de contexte RAG seul (extrait du prompt)
	ContextBlock string `json:"context_block"`

	// Sources sélectionnées
	Sources []agent.ContextSource `json:"sources"`

	// Stats de population
	Summary agent.ContextSummary `json:"summary"`

	// Budget tokenaire calculé
	Budget struct {
		NCtx             int     `json:"n_ctx"`
		OverheadTokens   int     `json:"overhead_tokens"`
		RawBudgetTokens  int     `json:"raw_budget_tokens"`
		TargetTokens     int     `json:"target_tokens"`
		TopK             int     `json:"top_k"`
		MaxCharsPerChunk int     `json:"max_chars_per_chunk"`
		WindowRatio      float32 `json:"window_ratio"`
	} `json:"budget"`

	// Estimation tokens du prompt complet
	EstimatedPromptTokens int `json:"estimated_prompt_tokens"`

	// Scope actif + avertissement si trop étroit
	ScopeLevel     string `json:"scope_level"`
	ScopeTooNarrow bool   `json:"scope_too_narrow"`
	NextScope      string `json:"next_scope,omitempty"`

	// Temps de construction (sans LLM)
	BuildMs int64 `json:"build_ms"`
}

func (s *Server) agentInspect(c *gin.Context) {
	var req InspectRequest
	if err := c.BindJSON(&req); err != nil {
		respondError(c, 400, "query required")
		return
	}
	if req.View == "" {
		req.View = "library"
	}
	if req.Scope == "" {
		req.Scope = req.View
	}
	if req.WindowRatio <= 0 {
		req.WindowRatio = 0.8
	}

	t0 := time.Now()

	// ── Budget ───────────────────────────────────────────────────────────────
	settings, _ := s.storage.LoadAgentSettings()
	histTokens  := agent.EstimateHistoryTokens(0) // inspection = pas d'historique
	budget      := agent.ComputeBudget(settings.NCtx, req.WindowRatio, len(req.Query), histTokens)

	// ── Scope ─────────────────────────────────────────────────────────────────
	scope := rag.ScopeFilter{
		Level:     rag.ScopeLevel(req.Scope),
		LibraryID: req.LibraryID,
		EtagereID: req.EtagereID,
		BlocID:    req.BlocID,
		NoteID:    req.NoteID,
	}

	// ── ContextBuilder ────────────────────────────────────────────────────────
	ragCtx   := rag.NewRAGContext(s.indexer)
	cb       := agent.NewContextBuilder(ragCtx)
	built, err := cb.Build(req.Query, scope, &budget, t0)
	if err != nil {
		respondError(c, 500, "context build: "+err.Error())
		return
	}

	// ── Prompt complet (sans appel LLM) ───────────────────────────────────────
	agentReq := agentReqFromInspect(req, built.PromptBlock)
	promptBuilt := s.agent.BuildPrompt(agentReq, s.getSystemPromptForView(req.View))

	buildMs := time.Since(t0).Milliseconds()

	resp := InspectResponse{
		PromptBuilt:           promptBuilt,
		ContextBlock:          built.PromptBlock,
		Sources:               built.Sources,
		Summary:               built.Summary,
		EstimatedPromptTokens: len(promptBuilt) / 4,
		ScopeLevel:            built.Summary.ScopeLevel,
		ScopeTooNarrow:        built.Summary.ScopeTooNarrow,
		NextScope:             built.Summary.NextScope,
		BuildMs:               buildMs,
	}
	resp.Budget.NCtx             = budget.NCtx
	resp.Budget.OverheadTokens   = budget.OverheadTokens
	resp.Budget.RawBudgetTokens  = budget.RawBudgetTokens
	resp.Budget.TargetTokens     = budget.TargetTokens
	resp.Budget.TopK             = budget.TopK
	resp.Budget.MaxCharsPerChunk = budget.MaxCharsPerChunk
	resp.Budget.WindowRatio      = budget.WindowRatio

	c.JSON(200, resp)
}

// agentReqFromInspect construit un AgentRequest minimal pour BuildPrompt.
func agentReqFromInspect(req InspectRequest, extraContext string) models.AgentRequest {
	return models.AgentRequest{
		UserMessage:    req.Query,
		CurrentView:    req.View,
		ContextLibrary: req.LibraryID,
		ContextEtagere: req.EtagereID,
		ContextNoteID:  req.NoteID,
		ContextBlocID:  req.BlocID,
		MaxMessages:    0,
		UseMemory:      false,
		ExtraContext:   extraContext,
	}
}

// registerInspectRoutes enregistre l'endpoint La Porte.
func (s *Server) registerInspectRoutes() {
	s.router.POST("/api/agent/inspect", s.agentInspect)
}

// ── Helper : résumé console lisible (pour scripts/la-porte.sh) ──────────────

func FormatInspectConsole(resp InspectResponse) string {
	var sb strings.Builder

	sb.WriteString("╔══ CONTEXTE GEPPETTO ══════════════════════════════════════\n")
	sb.WriteString("║\n")
	sb.WriteString("║  BUDGET\n")
	sb.WriteString("╠── ")
	sb.WriteString("n_ctx=" + itoa(resp.Budget.NCtx))
	sb.WriteString("  overhead=" + itoa(resp.Budget.OverheadTokens))
	sb.WriteString("  target=" + itoa(resp.Budget.TargetTokens) + "t")
	sb.WriteString("  top_k=" + itoa(resp.Budget.TopK))
	sb.WriteString("  max_chars=" + itoa(resp.Budget.MaxCharsPerChunk) + "\n")
	sb.WriteString("║\n")
	sb.WriteString("║  SCOPE : " + resp.ScopeLevel)
	if resp.ScopeTooNarrow {
		sb.WriteString("  ⚠ trop étroit → suggère " + resp.NextScope)
	}
	sb.WriteString("\n")
	sb.WriteString("║\n")
	sb.WriteString("║  SOURCES (" + itoa(resp.Summary.NotesCount) + " notes · ")
	sb.WriteString(itoa(resp.Summary.BlocsCount) + " blocs · ")
	sb.WriteString(itoa(resp.Summary.EtageresCount) + " étagères)\n")
	for i, src := range resp.Sources {
		stale := ""
		if src.Stale {
			stale = "  ⚠ STALE"
		}
		sb.WriteString("║  [" + itoa(i+1) + "] " + src.NoteTitle)
		sb.WriteString("  score=" + fmtScore(src.Score) + stale + "\n")
	}
	sb.WriteString("║\n")
	sb.WriteString("║  PROMPT (" + itoa(resp.EstimatedPromptTokens) + "t estimés, construit en ")
	sb.WriteString(itoa(int(resp.BuildMs)) + "ms)\n")
	sb.WriteString("╚══════════════════════════════════════════════════════════\n")
	sb.WriteString("\n")
	sb.WriteString(resp.PromptBuilt)
	return sb.String()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	if neg {
		s = "-" + s
	}
	return s
}

func fmtScore(f float32) string {
	// Affichage simple 2 décimales
	i := int(f * 100)
	return itoa(i/100) + "." + itoa(i%100/10) + itoa(i%10)
}
