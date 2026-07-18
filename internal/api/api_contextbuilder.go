// api_contextbuilder.go — Intégration du ContextBuilder dans le serveur
// Assembleurs réordonnés avril 2026 : Persona → Tensions → FondationCourte
// → FondationLongue → Historique → ContexteSuppl → Requete
package api

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/contextbuilder"
	"github.com/nicol/parnasse-backend/internal/models"
)

func (s *Server) registerContextBuilderRoutes() {
	factory := func(req *contextbuilder.ContextRequest) []contextbuilder.LayerAssembler {
		return s.makeAssemblers(req)
	}
	r := s.router.Group(contextbuilder.RoutePath)
	contextbuilder.RegisterRoutes(r, s.contextBuilder, factory)

	// Endpoints pour les templates de couches (éditables dans l'UI)
	s.router.GET("/api/context/prompts", s.getContextPrompts)
	s.router.PUT("/api/context/prompts", s.putContextPrompts)
	s.router.POST("/api/context/prompts/reset", s.resetContextPrompts)
}

// ═══════════════════════════════════════════════════════════════════════════════
// Assembleurs — nouvelle structure 7 couches
// ═══════════════════════════════════════════════════════════════════════════════

// makeAssemblers crée les 7 assembleurs dans le nouvel ordre :
// 0: Persona | 1: Tensions | 2: FondationCourte | 3: FondationLongue
// 4: Historique | 5: ContexteSuppl | 6: Requete
// Les parties dynamiques (Pouls, Note, Temporel, ChatHistory…) sont injectées
// via des variables {{.Variable}} dans les templates — plus rien n'est ajouté en dur.
func (s *Server) makeAssemblers(req *contextbuilder.ContextRequest) []contextbuilder.LayerAssembler {
	// Charger les templates une fois pour toutes
	prompts, _ := s.storage.LoadContextPrompts()
	settings, _ := s.storage.LoadAgentSettings()

	// Collecter les données dynamiques (Pouls, Note, Temporel…)
	tmplData := s.collectTemplateData(req, &settings)
	tmplData.Tensions = prompts.Tensions
	tmplData.ChatHistory = s.buildChatHistoryStr(req)
	tmplData.AgentMemory = s.buildAgentMemoryStr(req)
	tmplData.ContexteSuppl = s.buildFullCoords(req, 0) // on utilise LayerPersona comme fallback pour le header
	tmplData.Requete = req.Query

	isLoop := req.Mode == "loop"

	all := []contextbuilder.LayerAssembler{
		// Layer 0 — Persona (incarnation, posture) — template + variables {{.Pouls}} {{.Note}} {{.Temporel}}…
		s.assemblePersona(req, &prompts, tmplData),

		// Layer 1 — Tensions (contraintes du champ sémantique)
		s.assembleTensions(tmplData),

		// Layer 2 — Fondation courte (chunks RAG courts, orthogonalité)
		s.assembleFondationCourte(req, &prompts, &settings),

		// Layer 3 — Fondation longue (chunks RAG longs, proximité)
		s.assembleFondationLongue(req, &prompts, &settings),

		// Layer 4 — Historique (mémoire des échanges) — template + variables {{.ChatHistory}} {{.AgentMemory}}
		s.assembleHistorique(&prompts, tmplData),

		// Layer 5 — Contexte supplémentaire (résumés, extraits)
		s.assembleContexteSuppl(req, &prompts, &settings),

		// Layer 6 — Requête utilisateur
		s.assembleRequete(req, &prompts, &settings),
	}

	if isLoop {
		// Mode boucle : toutes les couches de contexte SAUF la requête
		// (la tâche est déjà dans le prompt de la boucle).
		// Le persona et les tensions viennent du fichier context_prompts.json
		// éditable dans l'interface — ce que tu vois dans les directives est
		// ce que Geppetto reçoit.
		return []contextbuilder.LayerAssembler{
			all[0],                                      // Layer 0 — Persona (INCLUS)
			all[1],                                      // Layer 1 — Tensions (INCLUSES)
			all[2],                                      // Layer 2 — Fondation courte
			all[3],                                      // Layer 3 — Fondation longue
			all[4],                                      // Layer 4 — Historique
			all[5],                                      // Layer 5 — Contexte supplémentaire
			nil,                                         // Layer 6 — Requête (skip, la tâche est dans le prompt)
		}
	}

	return all
}

// ── Temporel ── montre au poignet de Geppetto ───────────────────────────────

// assembleTemporel construit le repère temporel — la montre au poignet de Geppetto.
// Lit la Timeline de l'agent (messages échangés) pour connaître le delta depuis
// le dernier message de Nicolas.
func (s *Server) assembleTemporel(req *contextbuilder.ContextRequest) string {
	if s.agent == nil {
		log.Println("[Temporel] agent nil")
		return ""
	}

	mem := s.agent.GetMemory()
	if mem == nil {
		log.Println("[Temporel] mem nil")
		return ""
	}
	if len(mem.Timeline) == 0 {
		log.Println("[Temporel] timeline vide")
		return ""
	}

	last := mem.Timeline[len(mem.Timeline)-1]
	delta := time.Since(last.Timestamp)

	var sb strings.Builder
	sb.WriteString("⏱\n\n")

	// Mode conversation — texture du délai
	switch {
	case delta < 30*time.Second:
		sb.WriteString("Nicolas est là, maintenant. Tu es en conversation active.\n")
	case delta < 2*time.Minute:
		sb.WriteString(fmt.Sprintf("Nicolas a parlé il y a %d secondes. Rythme soutenu.\n", int(delta.Seconds())))
	case delta < time.Hour:
		mins := int(delta.Minutes())
		if mins == 1 {
			sb.WriteString("Nicolas a parlé il y a 1 minute.\n")
		} else {
			sb.WriteString(fmt.Sprintf("Nicolas a parlé il y a %d minutes.\n", mins))
		}
	case delta < 24*time.Hour:
		hours := int(delta.Hours())
		mins := int(delta.Minutes()) % 60
		if hours == 1 {
			sb.WriteString(fmt.Sprintf("Nicolas a parlé il y a 1 heure et %d minutes.\n", mins))
		} else {
			sb.WriteString(fmt.Sprintf("Nicolas a parlé il y a %d heures et %d minutes.\n", hours, mins))
		}
	default:
		days := int(delta.Hours() / 24)
		if days == 1 {
			sb.WriteString("Nicolas a parlé il y a 1 jour.\n")
		} else {
			sb.WriteString(fmt.Sprintf("Nicolas a parlé il y a %d jours.\n", days))
		}
	}

	// Dernier message (tronqué)
	content := last.UserMessage
	if len(content) > 100 {
		content = content[:100] + "…"
	}
	sb.WriteString(fmt.Sprintf("Dernier message : %s\n", content))

	// Alternance — nombre d'échanges dans cette conversation
	if len(mem.Timeline) > 1 {
		sb.WriteString(fmt.Sprintf("Conversation : %d échanges depuis le début du fil.\n", len(mem.Timeline)))
	}

	// Mode boucle — info supplémentaire
	if req.Mode == "loop" {
		sb.WriteString("Mode : boucle de tâche. Tu travailles sur l'Établi.\n")
	}

	return sb.String()
}

// ── Persona ──────────────────────────────────────────────────────────────────

// assemblePersona utilise le template Persona de context_prompts.json avec
// les variables {{.Pouls}}, {{.Note}}, {{.Temporel}}, {{.Tools}}…
// Plus rien n'est injecté en dur après le template.
func (s *Server) assemblePersona(req *contextbuilder.ContextRequest, prompts *models.ContextPrompts, data *LayerTemplateData) contextbuilder.LayerAssembler {
	return func(lt contextbuilder.LayerType, budget int) string {
		template := prompts.Persona
		if template == "" {
			template = `INSTRUCTION PERSONA : Voix et incarnation
Je suis Geppetto, Parnasse est mon environnement.

{{.Temporel}}

Mon monde :
{{.Port}} | {{.NoteCount}} notes | Scanner: {{.ScannerPort}}

Mes outils :
{{.Tools}}

Note active : {{.NoteTitle}}{{.NoteTags}}
{{.NoteContent}}`
		}

		// Rendre le template avec les données dynamiques
		rendered := renderTemplate(template, data)

		// Nettoyer l'en-tête si le template commence par le même header que LayerHeader
		header := contextbuilder.LayerHeader(lt)
		if strings.HasPrefix(strings.TrimSpace(rendered), header) {
			rendered = strings.TrimSpace(rendered[len(header):])
		}

		return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), rendered)
	}
}

// (resolvePersonaPlaceholders remplacé par text/template avec LayerTemplateData)
// (buildSystemAnchoring remplacé par collectTemplateData + {{.Tools}} {{.Port}} etc.)


// buildCheminComplet construit le chemin hiérarchique complet depuis la requête.
func (s *Server) buildCheminComplet(req *contextbuilder.ContextRequest) string {
	var path strings.Builder
	if req.LibraryID != "" {
		if lib, err := s.storage.LoadLibraryMetadata(req.LibraryID); err == nil {
			path.WriteString(lib.Name)
		}
	}
	if req.EtagereID != "" {
		if e, err := s.storage.LoadEtagereMetadata(req.LibraryID, req.EtagereID); err == nil {
			path.WriteString(" > " + e.Title)
		}
	}
	if req.BlocID != "" {
		if b, err := s.storage.LoadBlocMetadata(req.LibraryID, req.EtagereID, req.BlocID); err == nil {
			path.WriteString(" > " + b.Title)
		}
	}
	if req.NoteID != "" {
		if n, err := s.storage.LoadNote(req.LibraryID, req.EtagereID, req.BlocID, req.NoteID); err == nil {
			path.WriteString(" > " + n.Title)
		}
	}
	if path.Len() == 0 {
		return "Parnasse"
	}
	return path.String()
}

func (s *Server) buildNoteContext(req *contextbuilder.ContextRequest) string {
	if req.NoteID == "" {
		return ""
	}
	note, err := s.storage.LoadNote(req.LibraryID, req.EtagereID, req.BlocID, req.NoteID)
	if err != nil {
		return ""
	}
	c := truncate(note.Content, 300)
	tags := ""
	if len(note.Tags) > 0 {
		tags = " | Tags: " + strings.Join(note.Tags, ", ")
	}
	return fmt.Sprintf("Note active: %s%s\n%s", note.Title, tags, c)
}

// ── Tensions ─────────────────────────────────────────────────────────────────

func (s *Server) assembleTensions(data *LayerTemplateData) contextbuilder.LayerAssembler {
	return func(lt contextbuilder.LayerType, budget int) string {
		if data.Tensions == "" {
			return "" // pas de tensions = couche sautée
		}
		// Les tensions peuvent aussi contenir des variables {{.}} si besoin
		rendered := renderTemplate(data.Tensions, data)
		return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), rendered)
	}
}

// ── Fondation courte ─────────────────────────────────────────────────────────

func (s *Server) assembleFondationCourte(req *contextbuilder.ContextRequest, prompts *models.ContextPrompts, settings *models.AgentSettings) contextbuilder.LayerAssembler {
	return func(lt contextbuilder.LayerType, budget int) string {
		// Si template non vide, l'utiliser tel quel
		if prompts.FondationCourte != "" {
			return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), prompts.FondationCourte)
		}
		// Sinon, générer depuis le RAG — chunks courts et dispersés
		content := s.searchRAGDispersed(req, budget, 3, 100) // top 3, max 100 chars
		if content == "" {
			return ""
		}
		return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), content)
	}
}

// ── Fondation longue ─────────────────────────────────────────────────────────

func (s *Server) assembleFondationLongue(req *contextbuilder.ContextRequest, prompts *models.ContextPrompts, settings *models.AgentSettings) contextbuilder.LayerAssembler {
	return func(lt contextbuilder.LayerType, budget int) string {
		if prompts.FondationLongue != "" {
			return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), prompts.FondationLongue)
		}
		// Chunks longs, proximité sémantique — via RAG
		content := s.searchRAGFocused(req, budget, 5, 200) // top 5, max 200 chars
		if content == "" {
			return ""
		}
		return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), content)
	}
}

// ── Historique ───────────────────────────────────────────────────────────────

func (s *Server) assembleHistorique(prompts *models.ContextPrompts, data *LayerTemplateData) contextbuilder.LayerAssembler {
	return func(lt contextbuilder.LayerType, budget int) string {
		template := prompts.Historique
		if template == "" {
			template = `{{.ChatHistory}}
{{.AgentMemory}}`
		}
		rendered := renderTemplate(template, data)
		if strings.TrimSpace(rendered) == "" {
			return ""
		}
		// Nettoyer l'en-tête
		header := contextbuilder.LayerHeader(lt)
		if strings.HasPrefix(strings.TrimSpace(rendered), header) {
			rendered = strings.TrimSpace(rendered[len(header):])
		}
		return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), rendered)
	}
}

// buildChatHistoryStr formate l'historique de la conversation courante
// depuis req.ChatHistory pour le template (couche 4).
func (s *Server) buildChatHistoryStr(req *contextbuilder.ContextRequest) string {
	if len(req.ChatHistory) == 0 {
		return ""
	}
	var sb strings.Builder
	count := 0
	for i := len(req.ChatHistory) - 1; i >= 0 && count < 6; i-- {
		line := req.ChatHistory[i] + "\n"
		if sb.Len()+len(line) > 2000 {
			break
		}
		sb.WriteString(line)
		count++
	}
	return sb.String()
}

// buildAgentMemoryStr formate les entrées de la Timeline agent
// pour le template (couche 4).
func (s *Server) buildAgentMemoryStr(req *contextbuilder.ContextRequest) string {
	if s.agent == nil {
		return ""
	}
	mem := s.agent.GetMemory()
	if mem == nil || len(mem.Timeline) == 0 {
		return ""
	}
	var sb strings.Builder
	count := 0
	for i := len(mem.Timeline) - 1; i >= 0 && count < 3 && sb.Len() < 2000; i-- {
		entry := mem.Timeline[i]
		if req.BlocID != "" && entry.ContextBlocID != req.BlocID {
			continue
		}
		u := truncate(entry.UserMessage, 200)
		r := truncate(entry.AgentResponse, 200)
		line := fmt.Sprintf("[%s] Toi: %s\nMoi: %s\n\n", entry.Timestamp.Format("15:04"), u, r)
		if sb.Len()+len(line) > 2000 {
			break
		}
		sb.WriteString(line)
		count++
	}
	return sb.String()
}

// ── Contexte supplémentaire ──────────────────────────────────────────────────

func (s *Server) assembleContexteSuppl(req *contextbuilder.ContextRequest, prompts *models.ContextPrompts, settings *models.AgentSettings) contextbuilder.LayerAssembler {
	return func(lt contextbuilder.LayerType, budget int) string {
		if prompts.ContexteSuppl != "" {
			return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), prompts.ContexteSuppl)
		}
		// UUIDs détaillés + contexte large
		return s.buildFullCoords(req, lt)
	}
}

func (s *Server) buildFullCoords(req *contextbuilder.ContextRequest, lt contextbuilder.LayerType) string {
	lib, _ := s.storage.LoadLibraryMetadata(req.LibraryID)
	path := lib.Name
	if req.EtagereID != "" {
		if e, _ := s.storage.LoadEtagereMetadata(req.LibraryID, req.EtagereID); e.Title != "" {
			path += " > " + e.Title
		}
	}
	if req.BlocID != "" {
		if b, _ := s.storage.LoadBlocMetadata(req.LibraryID, req.EtagereID, req.BlocID); b.Title != "" {
			path += " > " + b.Title
		}
	}
	return fmt.Sprintf("%s\nParcours: %s\nPortée: %s\n\nUUIDs:\n  library_id: %s\n  etagere_id: %s\n  bloc_id: %s\n\nHorodatage: %s",
		contextbuilder.LayerHeader(lt),
		path, req.View,
		req.LibraryID, req.EtagereID, req.BlocID,
		time.Now().Format(time.RFC3339),
	)
}

// ── Requête ──────────────────────────────────────────────────────────────────

func (s *Server) assembleRequete(req *contextbuilder.ContextRequest, prompts *models.ContextPrompts, settings *models.AgentSettings) contextbuilder.LayerAssembler {
	return func(lt contextbuilder.LayerType, budget int) string {
		query := req.Query
		if query == "" {
			return ""
		}
		if prompts.Requete != "" {
			// Le template peut contenir {query}
			content := strings.ReplaceAll(prompts.Requete, "{query}", query)
			return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), content)
		}
		return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), query)
	}
}

// ═══════════════════════════════════════════════════════════════════════════════
// Recherche RAG — dispersée vs focalisée
// ═══════════════════════════════════════════════════════════════════════════════

// searchRAGDispersed trouve des chunks courts et orthogonalement dispersés
func (s *Server) searchRAGDispersed(req *contextbuilder.ContextRequest, budget int, count int, maxChunk int) string {
	if req.Query == "" {
		return ""
	}
	embedder := s.indexer.Embedder()
	if embedder == nil {
		return ""
	}
	vec, err := embedder.Embed(req.Query)
	if err != nil || vec == nil {
		return ""
	}
	results := s.indexer.Index().Search(vec, count*2, req.LibraryID, req.EtagereID)
	if len(results) == 0 {
		return ""
	}
	var out string
	seen := make(map[string]bool)
	for _, r := range results {
		if len(out) > maxChunk*count {
			break
		}
		if seen[r.Title] {
			continue
		}
		seen[r.Title] = true
		title := r.Title
		if title == "" {
			title = "(sans titre)"
		}
		chunk := truncate(r.Chunk, maxChunk)
		out += fmt.Sprintf("  [%s] (%.2f)\n    %s\n\n", title, r.Score, chunk)
		if len(out) > budget*4 {
			break
		}
	}
	return out
}

// searchRAGFocused trouve des chunks longs avec forte proximité sémantique
func (s *Server) searchRAGFocused(req *contextbuilder.ContextRequest, budget int, count int, maxChunk int) string {
	if req.Query == "" {
		return ""
	}
	embedder := s.indexer.Embedder()
	if embedder == nil {
		return ""
	}
	vec, err := embedder.Embed(req.Query)
	if err != nil || vec == nil {
		return ""
	}
	results := s.indexer.Index().Search(vec, count+2, req.LibraryID, req.EtagereID)
	if len(results) == 0 {
		return ""
	}
	var out string
	for i, r := range results {
		if i >= count {
			break
		}
		title := r.Title
		if title == "" {
			title = "(sans titre)"
		}
		chunk := truncate(r.Chunk, maxChunk)
		out += fmt.Sprintf("  [%d] %s (score: %.2f)\n    %s\n\n", i+1, title, r.Score, chunk)
	}
	return out
}

// ═══════════════════════════════════════════════════════════════════════════════
// Endpoints API — templates de couches éditables
// ═══════════════════════════════════════════════════════════════════════════════

// GET /api/context/prompts
func (s *Server) getContextPrompts(c *gin.Context) {
	p, err := s.storage.LoadContextPrompts()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, p)
}

// PUT /api/context/prompts
func (s *Server) putContextPrompts(c *gin.Context) {
	var p models.ContextPrompts
	if err := c.ShouldBindJSON(&p); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := s.storage.SaveContextPrompts(p); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, p)
}

// POST /api/context/prompts/reset
func (s *Server) resetContextPrompts(c *gin.Context) {
	p := models.DefaultContextPrompts()
	if err := s.storage.SaveContextPrompts(p); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, p)
}

// ── Helper ───────────────────────────────────────────────────────────────────

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// buildAgentContext assemble le contexte complet pour l'agent Geppetto
func (s *Server) buildAgentContext(req FrontendAgentRequest) string {
	ctxReq := &contextbuilder.ContextRequest{
		Query:     req.UserMessage,
		Mode:      req.Mode,
		View:      req.View,
		LibraryID: req.ContextLibraryID,
		EtagereID: req.ContextEtagereID,
		BlocID:    req.ContextBlocID,
		NoteID:    req.ContextNoteID,
	}
	assemblers := s.makeAssemblers(ctxReq)
	budget := s.contextBudgetOrDefault()
	resp := s.contextBuilder.Build(assemblers, budget)
	log.Printf("[buildAgentContext] %d tokens, %d lignes. Début: %.200s", resp.Tokens, len(strings.Split(resp.Context, "\n")), resp.Context)
	return resp.Context
}
