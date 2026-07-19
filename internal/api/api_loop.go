package api

// ============================================================================
// api_loop.go — Endpoint de la Boucle Agentique
//
// POST /api/agent/loop        → boucle complète, réponse JSON
// POST /api/agent/loop/stream → boucle avec SSE (streaming temps réel)
//
// Le stream utilise le ContextBuilder 7 couches + historique chat,
// identique au chat — les étapes arrivent en temps réel via SSE.
// ============================================================================

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/agent"
	"github.com/nicol/parnasse-backend/internal/agent/tools"
	"github.com/nicol/parnasse-backend/internal/contextbuilder"
	"github.com/nicol/parnasse-backend/internal/hermes"
	"github.com/nicol/parnasse-backend/internal/storage"
)

// ── Structures HTTP ───────────────────────────────────────────────────────────

type LoopRequest struct {
	Task      string `json:"task"`        // tâche en langage naturel
	LibraryID string `json:"library_id"`  // ancrage Parnasse
	EtagereID string `json:"etagere_id"`
	BlocID    string `json:"bloc_id"`
	NoteID    string `json:"note_id"`

	// Permissions explicites (optionnel — défaut = read+search)
	AllowWrite bool `json:"allow_write"`
	AllowMove  bool `json:"allow_move"`

	// Contexte enrichi (optionnel — quand le chat utilise la boucle)
	View            string                      `json:"view"`             // "note", "bloc", "etagere", "library"
	Scope           string                      `json:"scope"`            // niveau de scope
	WindowRatio     float64                     `json:"window_ratio"`     // ratio fenêtre contexte
	UseRag          bool                        `json:"use_rag"`          // activer RAG
	UseMemory       bool                        `json:"use_memory"`       // activer mémoire agent
	History         []storage.ConversationMessage `json:"history"`        // historique filtré par context_key
	NotePageNumber  int                         `json:"note_page_number"` // numéro de page affichée
	UserMessage     string                      `json:"user_message"`     // alias de Task pour compatibilité

	// Reprise d'une boucle en pause
	ResumeTaskID string `json:"resume_task_id,omitempty"`
	ResumeInput  string `json:"resume_input,omitempty"`
}

type LoopResponse struct {
	TaskID       string            `json:"task_id"`
	Summary      string            `json:"summary"`
	Steps        []agent.LoopStep  `json:"steps"`
	ActionsCount int               `json:"actions_count"`
	NeedsInput   bool              `json:"needs_input"`
	Question     string            `json:"question,omitempty"`
	Duration     string            `json:"duration_ms"`
	Error        string            `json:"error,omitempty"`
	Timestamp    time.Time         `json:"timestamp"`
}

// ── Handlers ──────────────────────────────────────────────────────────────────

// postAgentLoop — POST /api/agent/loop (réponse JSON complète, pas de streaming)
func (s *Server) postAgentLoop(c *gin.Context) {
	var req LoopRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "invalid request: " + err.Error()})
		return
	}
	if req.Task == "" {
		c.JSON(400, gin.H{"error": "task requis"})
		return
	}

	engine := s.buildLoopEngine(req)
	result := engine.Run(req.Task, nil) // nil = pas de streaming

	// Persister le tour dans Hermes
	if result.TaskID != "" && result.Summary != "" {
		s.persistLoopTurn(req, result)
	}

	c.JSON(200, LoopResponse{
		TaskID:       result.TaskID,
		Summary:      result.Summary,
		Steps:        result.Steps,
		ActionsCount: result.ActionsCount,
		NeedsInput:   result.NeedsInput,
		Question:     result.Question,
		Duration:     fmt.Sprintf("%d", result.Duration.Milliseconds()),
		Error:        result.Error,
		Timestamp:    time.Now(),
	})
}

// postAgentLoopStream — POST /api/agent/loop/stream (SSE temps réel)
//
// Flutter ouvre cette connexion et reçoit les étapes au fil de l'eau.
// Format SSE : data: {json}\n\n
func (s *Server) postAgentLoopStream(c *gin.Context) {
	var req LoopRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "invalid request: " + err.Error()})
		return
	}
	if req.Task == "" {
		c.JSON(400, gin.H{"error": "task requis"})
		return
	}

	// Headers SSE
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	w := c.Writer
	flusher, ok := w.(interface{ Flush() })
	if !ok {
		c.JSON(500, gin.H{"error": "streaming non supporté"})
		return
	}

	sendEvent := func(eventType string, data interface{}) {
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "data: %s\n\n", string(b))
		flusher.Flush()
	}

	engine := s.buildLoopEngine(req)

	// Lancer la boucle avec callback streaming
	result := engine.Run(req.Task, func(step agent.LoopStep) {
		sendEvent("step", step)
	})

	// Persister le tour dans Hermes (résiste à la fermeture de fenêtre)
	if result.TaskID != "" && result.Summary != "" {
		s.persistLoopTurn(req, result)
	}

	// Événement final
	sendEvent("done", LoopResponse{
		TaskID:       result.TaskID,
		Summary:      result.Summary,
		Steps:        result.Steps,
		ActionsCount: result.ActionsCount,
		NeedsInput:   result.NeedsInput,
		Question:     result.Question,
		Duration:     fmt.Sprintf("%d", result.Duration.Milliseconds()),
		Error:        result.Error,
		Timestamp:    time.Now(),
	})

	log.Printf("[LoopStream] done task=%s actions=%d duration=%s",
		result.TaskID[:8], result.ActionsCount, result.Duration)
}

// ── Builder ───────────────────────────────────────────────────────────────────

// buildLoopEngine construit le moteur selon la requête.
// Utilise le ContextBuilder 7 couches + historique chat, comme handleAgentLoop.
// Conserve le SetContextBuilder itératif pour le RAG réflexif.
func (s *Server) buildLoopEngine(req LoopRequest) *agent.LoopEngine {
	libID := req.LibraryID
	if libID == "" {
		libID = s.getParnasseLibraryID()
	}

	task := req.Task
	if task == "" {
		task = req.UserMessage
	}

	perms := tools.Permissions{
		Search:  true,
		Read:    true,
		Write:   req.AllowWrite,
		Move:    req.AllowMove,
		Scanner: true,
	}

	config := agent.LoopConfig{
		MaxIterations: 15,
		Permissions:   perms,
		LibraryID:     libID,
		EtagereID:     req.EtagereID,
		BlocID:        req.BlocID,
		NoteID:        req.NoteID,
		Surface:       "parnasse",
	}

	engine := agent.NewLoopEngine(s.agent, s.storage, s.indexer, config).
		WithContext(libID, req.NoteID).
		WithPouls(s.buildPouls)

	// ── Contexte enrichi (7 couches du ContextBuilder) ────────────────────
	// Comme handleAgentLoop : assemblers → Build → SetSystemContext
	view := req.View
	if view == "" {
		view = "library"
	}
	ctxReq := &contextbuilder.ContextRequest{
		Query:     task,
		Mode:      "loop",
		View:      view,
		LibraryID: libID,
		EtagereID: req.EtagereID,
		BlocID:    req.BlocID,
		NoteID:    req.NoteID,
	}

	// Injecter l'historique chat dans le ContextBuilder (couche 4)
	if len(req.History) > 0 {
		var chatHistory []string
		for _, m := range req.History {
			role := "Utilisateur"
			if m.Role == "assistant" {
				role = "Geppetto"
			}
			chatHistory = append(chatHistory, role+": "+m.Content)
		}
		ctxReq.ChatHistory = chatHistory
		engine.SetHistory(chatHistory)
	}
	assemblers := s.makeAssemblers(ctxReq)
	budget := s.contextBudgetOrDefault()
	cbResp := s.contextBuilder.Build(assemblers, budget)
	fullContext := cbResp.Context
	engine.SetSystemContext(fullContext)

	// ── Historique chat ── déjà injecté dans ctxReq.ChatHistory ci-dessus

	// ── Mode réflexif : ContextBuilder itéré à chaque tour ────────────────
	// La requête RAG du tour N+1 est guidée par la pensée du tour N
	engine.SetContextBuilder(func(iter int, lastThought string) string {
		query := task
		if lastThought != "" && iter > 1 {
			query = lastThought
			if len(query) > 200 {
				query = query[:200]
			}
		}

		// Vue : large au tour 1, ciblée ensuite
		v := view
		if iter > 1 && req.EtagereID != "" {
			v = "etagere"
		}

		iterReq := &contextbuilder.ContextRequest{
			Query:     query,
			View:      v,
			Mode:      "loop",
			LibraryID: libID,
			EtagereID: req.EtagereID,
			BlocID:    req.BlocID,
			NoteID:    req.NoteID,
			ChatHistory: ctxReq.ChatHistory,
		}
		iterAsm := s.makeAssemblers(iterReq)

		// Budget modulé : riche au démarrage, substantiel ensuite
		// Les couches fixes (persona, tensions) doivent tenir dans tous les cas
		layersCfg := s.loadContextLayersOrDefault()
		var budgetTokens int
		switch {
		case iter == 1:
			budgetTokens = layersCfg.BudgetTokens
			if budgetTokens < 2048 {
				budgetTokens = 2048
			}
		case iter == 2:
			budgetTokens = 4096
		default:
			budgetTokens = 2048
		}
		iterBudget := contextbuilder.ComputeBudgetFromRatios(budgetTokens, layersCfg.Ratios)
		resp := s.contextBuilder.Build(iterAsm, iterBudget)

		log.Printf("[Loop] CB itéré iter=%d query=%.40s tok=%d", iter, query, resp.Tokens)
		return resp.Context
	})

	return engine
}

// ── Routes ────────────────────────────────────────────────────────────────────

func (s *Server) registerLoopRoutes() {
	s.router.POST("/api/agent/loop",        s.postAgentLoop)
	s.router.POST("/api/agent/loop/stream", s.postAgentLoopStream)
}

// buildPouls construit le POULS DU PARNASSE — état vivant des services.
// Injecté dans le prompt de Geppetto à chaque itération.
func (s *Server) buildPouls() string {
	var sb strings.Builder

	// RAG
	embedder := s.indexer.Embedder()
	ragStats := s.indexer.GetStats()
	idx := s.indexer.Index()
	sb.WriteString(fmt.Sprintf("🧠 RAG : %d vecteurs, embedder=%s @ %s, openai=%v\n",
		idx.Len(), embedder.Model(), embedder.BaseURL(), embedder.OpenAIMode()))
	sb.WriteString(fmt.Sprintf("   buffer=%d/%d, workers=%d embed, %d tagger\n",
		ragStats.BufferUsage, ragStats.BufferCapacity, ragStats.EmbedWorkers, ragStats.TaggerWorkers))

	return sb.String()
}

// persistLoopTurn sauvegarde le tour de boucle dans Hermes.
// Même si Flutter ferme la fenêtre, la conversation est préservée.
func (s *Server) persistLoopTurn(req LoopRequest, result agent.LoopResult) {
	h := hermes.New(s.storage)
	envName := "default"
	if req.LibraryID != "" {
		envName = "lib:" + req.LibraryID
	}
	env, err := h.EnsureEnv(envName)
	if err != nil {
		log.Printf("[Loop] Hermes EnsureEnv error: %v", err)
		return
	}

	sessionID := result.TaskID
	// Persister le message utilisateur
	_ = h.WriteTurn(env, hermes.Turn{
		SessionID: sessionID,
		TurnIndex: 0,
		Role:      hermes.RoleUser,
		Content:   req.Task,
		Surface:   "loop",
		CreatedAt: time.Now(),
	})
	// Persister la réponse de l'assistant
	_ = h.WriteTurn(env, hermes.Turn{
		SessionID: sessionID,
		TurnIndex: 1,
		Role:      hermes.RoleAssistant,
		Content:   result.Summary,
		Surface:   "loop",
		CreatedAt: time.Now(),
	})
	log.Printf("[Loop] Hermes persisted session=%s summary=%.60s", sessionID[:8], result.Summary)
}

func init() {
	log.Println("[LOOP] Routes boucle agentique registered")
}
