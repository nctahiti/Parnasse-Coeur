package api

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/agent"
	"github.com/nicol/parnasse-backend/internal/agent/tools"
	"github.com/nicol/parnasse-backend/internal/contextbuilder"
	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/rag"
	"github.com/nicol/parnasse-backend/internal/storage"
)

// ============================================================================
// AGENT CONTEXT API - Endpoint enrichi pour Frontend
// ============================================================================

type AgentContextRequest struct {
	View             string `json:"view"` // "note", "bloc", "etagere", "library"
	ContextLibraryID string `json:"context_library_id"`
	ContextNoteID    string `json:"context_note_id"`
	ContextBlocID    string `json:"context_bloc_id"`
	ContextEtagereID string `json:"context_etagere_id"`
	IncludeMemory    bool   `json:"include_memory"`
	IncludeTimeline  bool   `json:"include_timeline"`
	MaxContextSize   int    `json:"max_context_size"`
}

type AgentContextResponse struct {
	View             string                 `json:"view"`
	Timestamp        time.Time              `json:"timestamp"`
	Context          models.ContextData     `json:"context"`
	SystemPrompt     string                 `json:"system_prompt"`
	AvailableActions []string               `json:"available_actions"`
	Stats            map[string]interface{} `json:"stats"`
}

type FrontendAgentRequest struct {
	UserMessage      string `json:"user_message"`
	View             string `json:"view"`
	ContextLibraryID string `json:"context_library_id"`
	ContextNoteID    string `json:"context_note_id"`
	ContextBlocID    string `json:"context_bloc_id"`
	ContextEtagereID string `json:"context_etagere_id"`
	UseMemory        bool   `json:"use_memory"`
	UseRag           bool   `json:"use_rag"`
	ScopeLevel       string `json:"scope"`
	WindowRatio      float32 `json:"window_ratio"`
	// History — historique filtré par context_key, fourni par Flutter.
	// Remplace l'usage du Timeline global (qui mélangeait tous les contextes).
	// Format : [{role:"user"|"assistant", content:"..."}]
	History []storage.ConversationMessage `json:"history"`
	// NotePageNumber — numéro de page affiché dans l'UI (1-based), pour l'ancre note.
	// Les notes n'ont pas de titre — la page est leur identité visuelle.
	NotePageNumber int `json:"note_page_number"`
	// Mode — "chat" (défaut) ou "loop".
	// En mode loop, user_message est interprété comme une tâche pour la boucle.
	Mode string `json:"mode"`
}

type FrontendAgentResponse struct {
	ID             string               `json:"id"`
	Response       string               `json:"response"`
	View           string               `json:"view"`
	TagsExtracted  []models.MemoryTag   `json:"tags_extracted"`
	ProcessingTime int64                `json:"processing_time_ms"`
	Timestamp      time.Time            `json:"timestamp"`
	// ContextUsed — stats de population du contexte (pour l'UI, pas le contenu)
	ContextUsed    agent.ContextSummary `json:"context_used"`
	// Sources — notes utilisées pour construire la réponse.
	// Cliquables dans Flutter → navigation directe vers la note.
	Sources        []agent.ContextSource `json:"sources"`
	// Budget — infos tokenaires pour affichage dans le curseur
	Budget         budgetInfo            `json:"budget"`
	// Loop — si mode loop, trace des étapes
	LoopSteps    []agent.LoopStep `json:"loop_steps,omitempty"`
	LoopSummary  string           `json:"loop_summary,omitempty"`
}

type budgetInfo struct {
	NCtx         int     `json:"n_ctx"`
	TargetTokens int     `json:"target_tokens"`
	WindowRatio  float32 `json:"window_ratio"`
	TopK         int     `json:"top_k"`
}

// legacyContextSummary (comptage global, inchangé pour l'endpoint /api/agent/context)
type legacyContextSummary struct {
	NotesCount    int `json:"notes_count"`
	BlocsCount    int `json:"blocs_count"`
	EtagereCount  int `json:"etagere_count"`
	MemoryTags    int `json:"memory_tags"`
	TimelineItems int `json:"timeline_items"`
}

// ============================================================================
// Handlers
// ============================================================================

func (s *Server) getAgentContext(c *gin.Context) {
	var req AgentContextRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}

	if req.View == "" {
		req.View = "library"
	}
	if req.MaxContextSize == 0 {
		req.MaxContextSize = 8000
	}

	contextData := s.buildContextForView(req.ContextLibraryID, req.View, req.ContextNoteID, req.ContextBlocID, req.ContextEtagereID)

	mem := s.agent.GetMemory()
	if req.IncludeMemory {
		contextData.RelevantMemory = s.agent.GetRecentMemory(10)
	}
	if req.IncludeTimeline {
		start := len(mem.Timeline) - 10
		if start < 0 {
			start = 0
		}
		contextData.RecentExchanges = mem.Timeline[start:]
	}

	etageres, _ := s.storage.ListEtageres(req.ContextLibraryID)
	totalBlocs, totalNotes := 0, 0
	for _, etagere := range etageres {
		blocs, _ := s.storage.ListBlocs(req.ContextLibraryID, etagere.ID)
		totalBlocs += len(blocs)
		for _, bloc := range blocs {
			notes, _ := s.storage.ListNotes(req.ContextLibraryID, etagere.ID, bloc.ID)
			totalNotes += len(notes)
		}
	}

	c.JSON(200, AgentContextResponse{
		View:             req.View,
		Timestamp:        time.Now(),
		Context:          contextData,
		SystemPrompt:     s.getSystemPromptForView(req.View),
		AvailableActions: s.getAvailableActionsForView(req.View),
		Stats: map[string]interface{}{
			"total_etageres": len(etageres),
			"total_blocs":    totalBlocs,
			"total_notes":    totalNotes,
			"memory_tags":    len(mem.Tags),
			"timeline_items": len(mem.Timeline),
		},
	})
}

func (s *Server) frontendAgentChat(c *gin.Context) {
	var req FrontendAgentRequest
	if err := c.BindJSON(&req); err != nil {
		log.Printf("[CHAT] BindJSON error: %v", err)
		c.JSON(400, gin.H{"error": fmt.Sprintf("Invalid request: %v", err)})
		return
	}
	if req.View == "" {
		req.View = "library"
	}
	// Scope = view par défaut (les icônes peuvent surcharger)
	if req.ScopeLevel == "" {
		req.ScopeLevel = req.View
	}

	requestTime := time.Now()

	// ── 1. Construire le scope RAG ──────────────────────────────────────────
	scope := rag.ScopeFilter{
		Level:     rag.ScopeLevel(req.ScopeLevel),
		LibraryID: req.ContextLibraryID,
		EtagereID: req.ContextEtagereID,
		BlocID:    req.ContextBlocID,
		NoteID:    req.ContextNoteID,
	}

	// ── 2. Budget tokenaire adaptatif ──────────────────────────────────────
	windowRatio := req.WindowRatio
	if windowRatio <= 0 {
		windowRatio = 0.8 // défaut confortable
	}
	settings, _ := s.storage.LoadAgentSettings()
	histTokens := agent.EstimateHistoryTokens(10) // 10 tours d'historique max
	budget := agent.ComputeBudget(settings.NCtx, windowRatio, len(req.UserMessage), histTokens)

	// ── 3. Construire le contexte RAG orienté par la vue ────────────────
	extraContext := s.buildAgentContext(req)

	// ── 3b. ContextBuilder — métadonnées UI (stats + sources) ──────────────
	ragCtx := rag.NewRAGContext(s.indexer)
	cb := agent.NewContextBuilder(ragCtx)
	builtCtx, err := cb.Build(req.UserMessage, scope, &budget, requestTime)
	if err != nil {
		log.Printf("[Agent] ContextBuilder error: %v", err)
		builtCtx = &agent.BuiltContext{
			Summary: agent.ContextSummary{ScopeLevel: req.ScopeLevel},
		}
	} else {
		_ = builtCtx // conservé pour métadonnées UI si besoin futur
	}

	// ── 4. Historique filtré par contexte ───────────────────────────────
	var historyBlock string
	if len(req.History) > 0 {
		var lines []string
		history := req.History
		if len(history) > 10 {
			history = history[len(history)-10:]
		}
		for _, m := range history {
			role := "Utilisateur"
			if m.Role == "assistant" {
				role = "Geppetto"
			}
			lines = append(lines, fmt.Sprintf("**%s :** %s", role, m.Content))
		}
		historyBlock = "**HISTORIQUE DE CETTE CONVERSATION :**\n" + strings.Join(lines, "\n\n")
	}
	if historyBlock != "" {
		extraContext = historyBlock + "\n\n---\n\n" + extraContext
	}

	// ── 4b. Scanner — injecter les résultats du scanner dans le contexte ──
	scannerBody := fmt.Sprintf(`{"query":%q,"top_k":5,"mode":"keyword"}`, req.UserMessage)
	scannerResp, err := http.Post("http://localhost:9999/search", "application/json", strings.NewReader(scannerBody))
	if err == nil {
		defer scannerResp.Body.Close()
		raw, _ := io.ReadAll(scannerResp.Body)
		type scanRes struct {
			Title string  `json:"title"`
			Chunk string  `json:"chunk"`
			Score float64 `json:"score"`
		}
		type scanResp struct {
			Results []scanRes `json:"results"`
		}
		var r scanResp
		if uerr := json.Unmarshal(raw, &r); uerr != nil {
			log.Printf("[Scanner] unmarshal error: %v", uerr)
		} else if len(r.Results) > 0 {
			var sb strings.Builder
			sb.WriteString(fmt.Sprintf("\n\n[Scanner — fichiers workspace pour : %s]\n", req.UserMessage))
			for i, res := range r.Results {
				chunk := res.Chunk
				if len(chunk) > 300 {
					chunk = chunk[:300] + "..."
				}
				sb.WriteString(fmt.Sprintf("%d. [%s] score=%.2f\n   %s\n\n", i+1, res.Title, res.Score, chunk))
			}
			extraContext += sb.String()
		}
	} else {
		log.Printf("[Scanner] injoignable: %v", err)
	}

	// ── 5. UNIFICATION : TOUJOURS boucle agentique avec outils ─────────
	// Contexte RAG + historique injectés → Geppetto décide s'il utilise
	// ses outils (read_file, search_scanner, etc.) ou répond directement.
	// Max 3 itérations = pas de boucle infinie.
	s.handleAgentLoop(c, req, requestTime, extraContext)
}

func (s *Server) countContextUsed(libraryID string) legacyContextSummary {
	mem := s.agent.GetMemory()
	etageres, _ := s.storage.ListEtageres(libraryID)
	totalBlocs, totalNotes := 0, 0

	for _, etagere := range etageres {
		blocs, _ := s.storage.ListBlocs(libraryID, etagere.ID)
		totalBlocs += len(blocs)
		for _, bloc := range blocs {
			notes, _ := s.storage.ListNotes(libraryID, etagere.ID, bloc.ID)
			totalNotes += len(notes)
		}
	}

	return legacyContextSummary{
		NotesCount:    totalNotes,
		BlocsCount:    totalBlocs,
		EtagereCount:  len(etageres),
		MemoryTags:    len(mem.Tags),
		TimelineItems: len(mem.Timeline),
	}
}

func (s *Server) getSystemPromptForView(view string) string {
	// Lire depuis agent_prompts.json — fallback sur les constantes si absent
	if p, err := s.storage.LoadAgentPrompts(); err == nil && p.Note != "" {
		switch view {
		case "note":    return p.Note
		case "bloc":    return p.Bloc
		case "etagere": return p.Etagere
		default:        return p.Library
		}
	}
	// Fallback hardcodé
	switch view {
	case "note":    return agent.SystemPromptNoteV2
	case "bloc":    return agent.SystemPromptBlocV2
	case "etagere": return agent.SystemPromptEtagereV2
	default:        return agent.SystemPromptLibraryV2
	}
}

func (s *Server) getAvailableActionsForView(view string) []string {
	actions := map[string][]string{
		"note":    {"Analyser cette note", "Modifier le texte", "Tagger automatiquement"},
		"bloc":    {"Lister notes", "Créer note", "Identifier thèmes"},
		"etagere": {"Lister blocs", "Créer bloc", "Macro-thèmes"},
		"library": {"Vue complète", "Créer partout", "Patterns globaux", "Mémoire"},
	}
	if a, ok := actions[view]; ok {
		return a
	}
	return actions["library"]
}

// ============================================================================
// Mode Loop — boucle agentique dans le flux de chat
// ============================================================================

// handleAgentLoop exécute la boucle agentique et retourne le résultat
// comme une réponse de chat avec la trace des étapes.
func (s *Server) handleAgentLoop(c *gin.Context, req FrontendAgentRequest, requestTime time.Time, extraContext string) {
	// 1. Contexte ContextBuilder 2 en mode loop (pas de persona/tensions/requete)
	ctxReq := &contextbuilder.ContextRequest{
		Query:     req.UserMessage,
		Mode:      "loop",
		View:      req.View,
		LibraryID: req.ContextLibraryID,
		EtagereID: req.ContextEtagereID,
		BlocID:    req.ContextBlocID,
		NoteID:    req.ContextNoteID,
	}
	assemblers := s.makeAssemblers(ctxReq)
	budget := s.contextBudgetOrDefault()
	cbResp := s.contextBuilder.Build(assemblers, budget)

	// 2. Injecter le contexte RAG pré-construit (vue, historique, scanner)
	fullContext := cbResp.Context
	if extraContext != "" {
		fullContext += "\n\n" + extraContext
	}

	// 3. Créer le LoopEngine — MaxIterations depuis les settings (modifiable dans l'interface)
	settings, _ := s.storage.LoadAgentSettings()
	maxIter := settings.MaxIterations
	if maxIter <= 0 {
		maxIter = 10
	}
	config := agent.LoopConfig{
		MaxIterations: maxIter,
		Permissions:   tools.FullPermissions(),
		LibraryID:     req.ContextLibraryID,
		EtagereID:     req.ContextEtagereID,
		BlocID:        req.ContextBlocID,
		NoteID:        req.ContextNoteID,
		Surface:       "parnasse",
	}

	e := agent.NewLoopEngine(s.agent, s.storage, s.indexer, config)
	e.SetSystemContext(fullContext)

	// Enregistrer la bibliothèque dans le registre de boucle
	if req.ContextLibraryID != "" {
		if lib, err := s.storage.LoadLibraryMetadata(req.ContextLibraryID); err == nil {
			e.LoopReg().Register("library", lib.Name, lib.ID, -1, "")
		}
	}
	if req.ContextEtagereID != "" {
		if etag, err := s.storage.LoadEtagereMetadata(req.ContextLibraryID, req.ContextEtagereID); err == nil {
			e.LoopReg().Register("etagere", etag.Title, etag.ID, 0, "")
		}
	}

	// 3. Injecter l'historique chat dans la boucle
	if len(req.History) > 0 {
		var chatHistory []string
		for _, m := range req.History {
			role := "Utilisateur"
			if m.Role == "assistant" {
				role = "Geppetto"
			}
			chatHistory = append(chatHistory, role+": "+m.Content)
		}
		e.SetHistory(chatHistory)
	}

	// 4. Exécuter la boucle
	var steps []agent.LoopStep
	result := e.Run(req.UserMessage, func(step agent.LoopStep) {
		steps = append(steps, step)
	})

	// 5. Sauvegarder la conversation dans la mémoire de Geppetto
	summary := result.Summary
	if summary == "" {
		summary = "Tâche terminée."
	}
	mem := s.agent.GetMemory()
	exchange := models.ExchangeMessage{
		ID:               result.TaskID[:8],
		ExchangeIndex:    len(mem.Timeline),
		UserMessage:      req.UserMessage,
		AgentResponse:    summary,
		ContextBlocID:    req.ContextBlocID,
		ContextEtagereID: req.ContextEtagereID,
		ContextLibraryID: req.ContextLibraryID,
		ContextNoteID:    req.ContextNoteID,
		Timestamp:        requestTime,
	}
	mem.Timeline = append(mem.Timeline, exchange)
	mem.LastSync = time.Now()
	s.agent.SaveMemory()

	// 6. Construire la réponse — avec loop_steps (affichées dans l'interface)
	c.JSON(200, FrontendAgentResponse{
		ID:             result.TaskID,
		Response:       summary,
		View:           req.View,
		ProcessingTime: result.Duration.Milliseconds(),
		Timestamp:      requestTime,
		LoopSteps:      steps,
		LoopSummary:    summary,
		Budget: budgetInfo{
			NCtx:         budget.Total,
			TargetTokens: budget.Total,
			WindowRatio:  0.8,
			TopK:         5,
		},
	})
}

// buildContextForView construit les métadonnées de contexte pour l'UI.
func (s *Server) buildContextForView(libraryID, view, noteID, blocID, etagereID string) models.ContextData {
	ctx := models.ContextData{CurrentView: view}
	switch view {
	case "note":
		if noteID != "" && blocID != "" && etagereID != "" && libraryID != "" {
			note, _ := s.storage.LoadNote(libraryID, etagereID, blocID, noteID)
			ctx.CurrentNote = &note
		}
	case "bloc":
		if blocID != "" && etagereID != "" && libraryID != "" {
			bloc, _ := s.storage.LoadBlocMetadata(libraryID, etagereID, blocID)
			ctx.CurrentBloc = &bloc
			notes, _ := s.storage.ListNotes(libraryID, etagereID, blocID)
			if len(notes) > 0 {
				ctx.CurrentNote = &notes[0]
			}
		}
	case "etagere":
	case "library":
	}
	return ctx
}

func (s *Server) registerAgentFrontendRoutes() {
	s.router.POST("/api/agent/context", s.getAgentContext)
	s.router.POST("/api/agent/chat", s.frontendAgentChat)
	s.router.GET("/api/agent/timeline/index", s.timelineIndex)
	s.router.POST("/api/agent/timeline/read", s.timelineRead)
}

func init() {
	log.Println("[AGENT FRONTEND] Routes registered")
}

// ============================================================================
// Timeline API Endpoints
// ============================================================================

type TimelineReadRequest struct {
	StartIdx int `json:"start_idx"`
	EndIdx   int `json:"end_idx"`
}

// timelineIndex expose l'index temporel groupé par (date + chemin hiérarchique).
func (s *Server) timelineIndex(c *gin.Context) {
	index := s.agent.TimelineIndex()
	c.JSON(200, index)
}

// timelineRead retourne les échanges entre deux indices sous forme de messages.
func (s *Server) timelineRead(c *gin.Context) {
	var req TimelineReadRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	msgs := s.agent.ReadTimeline(req.StartIdx, req.EndIdx)
	c.JSON(200, msgs)
}

// ============================================================================
// buildEnrichmentSummary — résumé hiérarchique non-destructeur
//
// Agrège les tags des notes enfants par fréquence d'occurrence.
// Injecté automatiquement dans toutes les vues (sauf note, qui a son ancre).
// Aucun contenu — seulement l'identité sémantique du niveau actif.
// ============================================================================

func (s *Server) buildEnrichmentSummary(req FrontendAgentRequest) string {
	libID := req.ContextLibraryID
	if libID == "" {
		return ""
	}

	// ── 1. Chemin hiérarchique — limité au niveau de la vue active ────────────
	// Flutter garde les IDs résiduels des niveaux inférieurs dans le nav state.
	// On ne descend que jusqu'au niveau demandé pour éviter un breadcrumb faux.
	var path []string
	if lib, err := s.storage.LoadLibraryMetadata(libID); err == nil {
		path = append(path, lib.Name)
	}
	if req.View != "library" && req.ContextEtagereID != "" {
		if et, err := s.storage.LoadEtagereMetadata(libID, req.ContextEtagereID); err == nil {
			path = append(path, et.Title)
		}
	}
	if (req.View == "bloc" || req.View == "note") && req.ContextBlocID != "" {
		if bl, err := s.storage.LoadBlocMetadata(libID, req.ContextEtagereID, req.ContextBlocID); err == nil {
			path = append(path, bl.Title)
		}
	}

	// ── 2. Agréger les tags des notes enfants par fréquence ─────────────────
	tagCount := map[string]int{}

	collectTags := func(lID, eID, bID string) {
		notes, err := s.storage.ListNotes(lID, eID, bID)
		if err != nil {
			return
		}
		for _, n := range notes {
			for _, t := range n.Tags {
				if t != "" {
					tagCount[t]++
				}
			}
		}
	}

	switch req.View {
	case "bloc":
		if req.ContextEtagereID != "" && req.ContextBlocID != "" {
			collectTags(libID, req.ContextEtagereID, req.ContextBlocID)
		}
	case "etagere":
		if req.ContextEtagereID != "" {
			blocs, _ := s.storage.ListBlocs(libID, req.ContextEtagereID)
			for _, bl := range blocs {
				collectTags(libID, req.ContextEtagereID, bl.ID)
			}
		}
	case "library":
		etageres, _ := s.storage.ListEtageres(libID)
		for _, et := range etageres {
			blocs, _ := s.storage.ListBlocs(libID, et.ID)
			for _, bl := range blocs {
				collectTags(libID, et.ID, bl.ID)
			}
		}
	}

	if len(tagCount) == 0 && len(path) == 0 {
		return ""
	}

	// ── 3. Trier les tags par fréquence décroissante, top 10 ────────────────
	type tagFreq struct {
		tag   string
		count int
	}
	var sorted []tagFreq
	for t, c := range tagCount {
		sorted = append(sorted, tagFreq{t, c})
	}
	// Tri simple — pas d'import sort nécessaire (insertion sort inline)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j].count > sorted[j-1].count; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	if len(sorted) > 10 {
		sorted = sorted[:10]
	}

	var tagParts []string
	for _, tf := range sorted {
		if tf.count > 1 {
			tagParts = append(tagParts, fmt.Sprintf("%s×%d", tf.tag, tf.count))
		} else {
			tagParts = append(tagParts, tf.tag)
		}
	}

	// ── 4. Formater ──────────────────────────────────────────────────────────
	hierarchy := strings.Join(path, " › ")
	result := fmt.Sprintf("[Contexte : %s]", hierarchy)
	if len(tagParts) > 0 {
		result += fmt.Sprintf("\n[Thèmes : %s]", strings.Join(tagParts, ", "))
	}
	return result
}

// ── Lecture de fichiers depuis le chat ─────────────────────────────────────────

// resolveFileRead détecte si l'utilisateur demande à lire un fichier
// et retourne son contenu. Formats reconnus :
//   "lis le fichier HEARTBEAT.md"
//   "fichier: C:\...\fichier.txt"
//   "read_file path=\"...\""
func (s *Server) resolveFileRead(msg string) (content, filePath string) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return "", ""
	}

	// Dossiers autorisés
	allowedRoots := []string{
		`C:\Users\nicol\Desktop\Projet Parnasse`,
		`C:\Users\nicol\.openclaw\workspace`,
		`C:\Users\nicol\parnasse-data`,
	}

	// Extraire le chemin du fichier du message
	var candidate string

	// Format: read_file path="..."
	if strings.Contains(msg, "read_file") && strings.Contains(msg, "path=") {
		start := strings.Index(msg, "path=") + 5
		if start > 5 && start < len(msg) {
			rest := msg[start:]
			if strings.HasPrefix(rest, `"`) {
				rest = rest[1:]
				if end := strings.Index(rest, `"`); end > 0 {
					candidate = rest[:end]
				}
			}
		}
	}

	// Format: "fichier: <path>" ou "file: <path>"
	if candidate == "" {
		for _, prefix := range []string{"fichier:", "file:", "fichier :", "file :"} {
			if strings.HasPrefix(strings.ToLower(msg), prefix) {
				candidate = strings.TrimSpace(strings.TrimPrefix(msg, prefix))
				break
			}
		}
	}

	// Format: "lis le fichier <nom>" — extraire le dernier mot/ligne
	if candidate == "" {
		lower := strings.ToLower(msg)
		for _, trigger := range []string{"lis le fichier", "lit le fichier", "read file", "ouvre le fichier", "contenu du fichier"} {
			if idx := strings.Index(lower, trigger); idx >= 0 {
				after := strings.TrimSpace(msg[idx+len(trigger):])
				// Prendre le premier mot (nom de fichier) ou chemin
				if after != "" {
					parts := strings.Fields(after)
					candidate = parts[0]
					break
				}
			}
		}
	}

	if candidate == "" {
		return "", ""
	}

	// Nettoyer le chemin
	candidate = strings.ReplaceAll(candidate, "/", `\`)
	if !strings.Contains(candidate, `:\`) {
		// Chemin relatif — chercher dans chaque racine
		for _, root := range allowedRoots {
			tryPath := filepath.Join(root, candidate)
			if _, err := os.Stat(tryPath); err == nil {
				candidate = tryPath
				break
			}
		}
	}

	// Vérifier que le chemin est autorisé
	allowed := false
	candidateLower := strings.ToLower(candidate)
	for _, root := range allowedRoots {
		if strings.HasPrefix(candidateLower, strings.ToLower(root)) {
			allowed = true
			break
		}
	}
	if !allowed {
		log.Printf("[Agent] Lecture refusée (hors projet): %s", candidate)
		return "", ""
	}

	// Lire le fichier
	data, err := os.ReadFile(candidate)
	if err != nil {
		log.Printf("[Agent] Erreur lecture fichier %s: %v", candidate, err)
		return "", ""
	}

	// Limiter à 8000 caractères
	contentStr := string(data)
	if len(contentStr) > 8000 {
		contentStr = contentStr[:8000] + "\n... [tronqué à 8000 caractères]"
	}

	return contentStr, candidate
}

// isFileRequest détecte si le message utilisateur concerne une lecture de fichier.
func isFileRequest(msg string) bool {
	lower := strings.ToLower(strings.TrimSpace(msg))
	// Log de débogage
	log.Printf("[isFileRequest] msg=%q lower=%q", msg, lower)
	triggers := []string{
		"fichier", "heartbeat", "agents.md", "read_file", "readme",
		"workspace", ".md", "fichiers",
	}
	for _, t := range triggers {
		if strings.Contains(lower, t) {
			return true
		}
	}
	return false
}
