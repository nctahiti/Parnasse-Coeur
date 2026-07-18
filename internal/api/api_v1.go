package api

// ============================================================================
// api_v1.go — La Voie d'Hermès
//
// Endpoint OpenAI-compatible. N'importe quelle app (Cursor, Continue.dev,
// un terminal) pointe vers /v1 et croit parler à OpenAI.
// Elle parle à Geppetto — qui a le contexte Parnasse de Nicolas avec lui.
//
// Routes :
//   GET  /v1/models
//   POST /v1/chat/completions
//
// Auth : header X-Parnasse-Key (optionnel en local, obligatoire si exposé)
// ============================================================================

import (
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/nicol/parnasse-backend/internal/agent"
	"github.com/nicol/parnasse-backend/internal/contextbuilder"
	"github.com/nicol/parnasse-backend/internal/hermes"
	"github.com/nicol/parnasse-backend/internal/rag"
)

// ── Structures OpenAI-compatibles ────────────────────────────────────────────

type V1Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type V1ChatRequest struct {
	Model    string      `json:"model"`
	Messages []V1Message `json:"messages"`
	Stream   bool        `json:"stream"`

	// Extensions Hermès (optionnelles — ignorées par les apps tierces)
	SessionID string `json:"session_id,omitempty"` // continuer une session existante
	EnvName   string `json:"env_name,omitempty"`   // ex: "Cursor", "Openclaw"
}

type V1Choice struct {
	Index        int       `json:"index"`
	Message      V1Message `json:"message"`
	FinishReason string    `json:"finish_reason"`
}

type V1Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type V1ChatResponse struct {
	ID      string     `json:"id"`
	Object  string     `json:"object"`
	Created int64      `json:"created"`
	Model   string     `json:"model"`
	Choices []V1Choice `json:"choices"`
	Usage   V1Usage    `json:"usage"`

	// Extensions Hermès (transparentes pour les apps tierces)
	SessionID string   `json:"session_id,omitempty"`
	Sources   []string `json:"parnasse_sources,omitempty"`
}

type V1Model struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

type V1ModelList struct {
	Object string    `json:"object"`
	Data   []V1Model `json:"data"`
}

// ── Profils d'adaptation ──────────────────────────────────────────────────────

// Profile détermine comment Hermès adapte le contexte Parnasse selon l'app.
type Profile struct {
	Name         string   // identifiant
	RagQuery     string   // query RAG de base pour ce profil
	SystemSuffix string   // ajout au system prompt
	ReinjEvery   int      // ré-injection contexte tous les N tours (0 = jamais)
	Scopes       []string // étagères Parnasse à prioriser
}

var profiles = map[string]Profile{
	"geppetto": {
		Name:       "geppetto",
		RagQuery:   "architecture décisions notes récentes",
		SystemSuffix: "Tu es Geppetto, l'agent du Parnasse Numérique. Tu connais Nicolas et son projet.",
		ReinjEvery: 4,
	},
	"geppetto-code": {
		Name:       "geppetto-code",
		RagQuery:   "architecture Go Flutter build erreurs décisions code",
		SystemSuffix: "Tu es Geppetto. Tu aides Nicolas sur Le Parnasse Numérique (Go+Flutter). Cite les décisions d'architecture quand pertinent.",
		ReinjEvery: 3,
		Scopes:     []string{"code", "architecture", "build"},
	},
	"geppetto-writing": {
		Name:       "geppetto-writing",
		RagQuery:   "poésie écriture notes littérature",
		SystemSuffix: "Tu es Geppetto. Tu accompagnes Nicolas dans son écriture et sa poésie.",
		ReinjEvery: 6,
		Scopes:     []string{"poésie", "écriture"},
	},
	"geppetto-deep": {
		Name:       "geppetto-deep",
		RagQuery:   "contexte général notes récentes décisions",
		SystemSuffix: "Tu es Geppetto en mode approfondi. Tu peux faire plusieurs recherches avant de répondre.",
		ReinjEvery: 2,
	},
}

func profileFor(model string) Profile {
	if p, ok := profiles[model]; ok {
		return p
	}
	return profiles["geppetto"]
}

// ── Handlers ──────────────────────────────────────────────────────────────────

// getV1Models — GET /v1/models
func (s *Server) getV1Models(c *gin.Context) {
	now := time.Now().Unix()
	models := V1ModelList{
		Object: "list",
		Data: []V1Model{
			{ID: "geppetto",         Object: "model", Created: now, OwnedBy: "parnasse"},
			{ID: "geppetto-code",    Object: "model", Created: now, OwnedBy: "parnasse"},
			{ID: "geppetto-writing", Object: "model", Created: now, OwnedBy: "parnasse"},
			{ID: "geppetto-deep",    Object: "model", Created: now, OwnedBy: "parnasse"},
		},
	}
	c.JSON(200, models)
}

// postV1Chat — POST /v1/chat/completions
func (s *Server) postV1Chat(c *gin.Context) {
	var req V1ChatRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "invalid request: " + err.Error()})
		return
	}
	if len(req.Messages) == 0 {
		c.JSON(400, gin.H{"error": "messages vide"})
		return
	}

	// ── 1. Résoudre l'environnement ──────────────────────────────────────────
	envName := req.EnvName
	if envName == "" {
		envName = detectEnvFromHeader(c)
	}
	if envName == "" {
		envName = "default"
	}

	h := hermes.New(s.storage)
	env, err := h.EnsureEnv(envName)
	if err != nil {
		log.Printf("[V1] EnsureEnv error: %v", err)
		// Non bloquant — on continue sans persistance
	}

	// ── 2. Session ───────────────────────────────────────────────────────────
	sessionID := req.SessionID
	if sessionID == "" {
		sessionID = hermes.NewSessionID()
	}

	// ── 3. Profil ────────────────────────────────────────────────────────────
	profile := profileFor(req.Model)

	// ── 4. Historique de session ─────────────────────────────────────────────
	var history []hermes.Turn
	if env != nil {
		history, _ = h.ReadSession(env, sessionID)
	}

	// ── 5. Contexte Parnasse (RAG) ───────────────────────────────────────────
	userMessage := lastUserMessage(req.Messages)
	parnasseCtx := s.buildParnasseContext(userMessage, profile, len(history))

	// ── 6. Mémoires partagées ────────────────────────────────────────────────
	var sharedMemBlock string
	if env != nil {
		mems, _ := h.ReadSharedMemories(env)
		sharedMemBlock = hermes.SharedMemoriesToBlock(mems)
	}

	// ── 7. Construire les messages enrichis pour le LLM ──────────────────────
	enriched := s.enrichMessages(req.Messages, history, parnasseCtx, sharedMemBlock, profile)

	// ── 8. Appeler le LLM via le provider existant ───────────────────────────
	responseText, err := s.callLLM(enriched, req.Model)
	if err != nil {
		c.JSON(500, gin.H{"error": "LLM error: " + err.Error()})
		return
	}

	// ── 9. Persister les turns dans Hermès ───────────────────────────────────
	if env != nil {
		turnIdx := len(history)
		_ = h.WriteTurn(env, hermes.Turn{
			SessionID: sessionID,
			TurnIndex: turnIdx,
			Role:      hermes.RoleUser,
			Content:   userMessage,
			Surface:   "v1",
			CreatedAt: time.Now(),
		})
		_ = h.WriteTurn(env, hermes.Turn{
			SessionID: sessionID,
			TurnIndex: turnIdx + 1,
			Role:      hermes.RoleAssistant,
			Content:   responseText,
			Surface:   "v1",
			CreatedAt: time.Now(),
		})
	}

	// ── 10. Réponse OpenAI-compatible ────────────────────────────────────────
	c.JSON(200, V1ChatResponse{
		ID:      "chatcmpl-" + uuid.New().String()[:8],
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   req.Model,
		Choices: []V1Choice{{
			Index:        0,
			Message:      V1Message{Role: "assistant", Content: responseText},
			FinishReason: "stop",
		}},
		Usage: V1Usage{
			PromptTokens:     estimateTokens(enriched),
			CompletionTokens: len(strings.Fields(responseText)),
			TotalTokens:      estimateTokens(enriched) + len(strings.Fields(responseText)),
		},
		SessionID: sessionID,
	})
}

// ── Enrichissement des messages ───────────────────────────────────────────────

// enrichMessages construit le tableau de messages final envoyé au LLM.
//
// Principe : le ContextBuilder gouverne TOUT le system prompt.
// Le system message que le client envoie est IGNORÉ — le client peut
// formater l'historique comme il veut, le serveur a le sien (Hermès).
// Si le ContextBuilder est vide (fichier absent ou corrompu), on
// tombe dans le fallback profile.SystemSuffix.
func (s *Server) enrichMessages(
	appMessages []V1Message,
	history []hermes.Turn,
	parnasseCtx string,
	sharedMem string,
	profile Profile,
) []V1Message {

	var result []V1Message

	// ── Ancrage 1 : system (ContextBuilder maître) ───────────────────────────
	// Le system message du client est IGNORÉ. Le ContextBuilder définit seul
	// l'identité, la voix et l'incarnation de Geppetto.
	personaText := ""
	prompts, err := s.storage.LoadContextPrompts()
	if err == nil && prompts.Persona != "" {
		// En-tête de couche + contenu éditable du ContextBuilder
		personaText = contextbuilder.LayerHeader(contextbuilder.LayerPersona)
		personaText += "\n" + s.resolvePersonaPlaceholdersV1(prompts.Persona, profile.Name)
		// Ajouter les tensions si présentes
		if prompts.Tensions != "" {
			personaText += "\n\n" + contextbuilder.LayerHeader(contextbuilder.LayerTensions)
			personaText += "\n" + prompts.Tensions
		}
	}

	if personaText != "" {
		result = append(result, V1Message{Role: "system", Content: personaText})
	} else {
		// Fallback : identité Geppetto hardcodée (si fichier absent)
		result = append(result, V1Message{Role: "system", Content: profile.SystemSuffix})
	}

	// ── Historique de session (turns précédents d'Hermès) ────────────────────
	// On utilise NOTRE historique (Hermès), pas celui formaté par le client.
	// Les rôles sont préservés pour que le LLM ait une conversation structurée.
	for _, t := range history {
		role := t.Role
		if role != "user" && role != "assistant" {
			role = "user" // sécurité : Hermès peut avoir d'autres rôles
		}
		result = append(result, V1Message{Role: role, Content: t.Content})
	}

	// ── Ancrage 2 : injection RAG + mémoires dans le corps ───────────────────
	// On injecte le contexte Parnasse dans le premier message user.
	// Le system message du client est IGNORÉ ; on ne garde que ses messages
	// user/assistant (traité comme historique additionnel, après Hermès).
	var contextBlock strings.Builder
	if parnasseCtx != "" {
		contextBlock.WriteString("<parnasse_context>\n")
		contextBlock.WriteString(parnasseCtx)
		contextBlock.WriteString("\n</parnasse_context>\n\n")
	}
	if sharedMem != "" {
		contextBlock.WriteString(sharedMem)
		contextBlock.WriteString("\n\n")
	}

	// Messages du client (user/assistant seulement, system ignoré)
	contextInjected := false
	for _, m := range appMessages {
		if m.Role == "system" {
			continue // system client ignoré — le ContextBuilder est maître
		}
		if m.Role == "user" && !contextInjected && contextBlock.Len() > 0 {
			// Injecter le contexte RAG dans le premier message user
			result = append(result, V1Message{
				Role:    "user",
				Content: contextBlock.String() + m.Content,
			})
			contextInjected = true
			continue
		}
		result = append(result, m)
	}

	return result
}

// ── Helpers ───────────────────────────────────────────────────────────────────

// buildParnasseContext construit le bloc de contexte RAG à injecter.
func (s *Server) buildParnasseContext(userMessage string, profile Profile, historyLen int) string {
	// Ré-injection glissante : si l'historique est court ou si c'est le moment
	if historyLen > 0 && profile.ReinjEvery > 0 && historyLen%profile.ReinjEvery != 0 {
		return "" // pas le moment de ré-injecter
	}

	// Query RAG : le message utilisateur seul — la question parle d'elle-même.
	// Le RagQuery du profil est ajouté uniquement si le message est court (<15 mots),
	// pour éviter de polluer la recherche avec des termes hors-sujet.
	query := userMessage
	if userMessage == "" {
		query = profile.RagQuery
	} else if len(strings.Fields(userMessage)) < 15 {
		query = userMessage + " " + profile.RagQuery
	}

	// Chercher dans la library Parnasse principale
	parnasseLibID := s.getParnasseLibraryID()
	if parnasseLibID == "" {
		return ""
	}

	scope := rag.ScopeFilter{
		Level:     rag.ScopeLibrary,
		LibraryID: parnasseLibID,
	}

	ragCtx := rag.NewRAGContext(s.indexer)
	results, err := ragCtx.SearchContextScoped(query, scope, 4)
	if err != nil || len(results) == 0 {
		return ""
	}

	// Seuil de pertinence : si le meilleur résultat est trop éloigné de la question,
	// ne pas injecter — mieux vaut silence que contexte trompeur.
	const minRelevanceScore float32 = 0.3
	if results[0].Score < minRelevanceScore {
		log.Printf("[RAG] contexte écarté — score max %.2f < %.2f (query: %q)",
			results[0].Score, minRelevanceScore, query)
		return ""
	}

	var sb strings.Builder
	for _, r := range results {
		// Filtrer les résultats individuels peu pertinents
		if r.Score < minRelevanceScore*0.7 {
			break
		}
		if r.NoteTitle != "" {
			sb.WriteString(fmt.Sprintf("## %s\n", r.NoteTitle))
		}
		if r.Chunk != "" {
			chunk := r.Chunk
			if len(chunk) > 400 {
				chunk = chunk[:400] + "…"
			}
			sb.WriteString(chunk)
			sb.WriteString("\n\n")
		}
	}
	context := strings.TrimSpace(sb.String())
	// Log du contexte injecté
	logFile := s.dataPath + "/coeur-context.log"
	f, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err == nil {
		defer f.Close()
		fmt.Fprintf(f, "[%s] PROFILE=%s QUERY=%q RESULTS=%d\n",
			time.Now().Format(time.RFC3339), profile.Name, query, len(results))
		fmt.Fprintf(f, "%s\n---\n", context)
	} else {
		log.Printf("[RAG] impossible d'écrire dans %s: %v", logFile, err)
	}
	return context
}

// getParnasseLibraryID retourne l'ID de la library principale de Nicolas.
func (s *Server) getParnasseLibraryID() string {
	libs, err := s.storage.ListLibraries()
	if err != nil {
		return ""
	}
	// Chercher la library avec owner=user (première trouvée)
	for _, l := range libs {
		if l.Owner == "user" || l.Owner == "" {
			return l.ID
		}
	}
	if len(libs) > 0 {
		return libs[0].ID
	}
	return ""
}

// detectEnvFromHeader tente de deviner l'environnement depuis les headers.
func detectEnvFromHeader(c *gin.Context) string {
	// Certaines apps envoient leur nom dans User-Agent
	ua := c.GetHeader("User-Agent")
	switch {
	case strings.Contains(strings.ToLower(ua), "cursor"):
		return "Cursor"
	case strings.Contains(strings.ToLower(ua), "vscode"):
		return "VSCode"
	case strings.Contains(strings.ToLower(ua), "openclaw"):
		return "Openclaw"
	case strings.Contains(strings.ToLower(ua), "continue"):
		return "Continue"
	}
	// Header custom optionnel
	if env := c.GetHeader("X-Parnasse-Env"); env != "" {
		return env
	}
	return ""
}

// lastUserMessage retourne le dernier message de rôle "user".
func lastUserMessage(msgs []V1Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return msgs[i].Content
		}
	}
	return ""
}

// estimateTokens — estimation grossière du nombre de tokens.
func estimateTokens(msgs []V1Message) int {
	total := 0
	for _, m := range msgs {
		total += len(strings.Fields(m.Content))
	}
	return total * 4 / 3 // ~1.33 tokens/mot en moyenne
}

// callLLM délègue au pipeline agent existant (ProcessRequest).
// Le contexte Parnasse est déjà injecté dans les messages enrichis —
// on extrait le system et le dernier message user pour ProcessRequest.
func (s *Server) callLLM(messages []V1Message, model string) (string, error) {
	settings, err := s.storage.LoadAgentSettings()
	if err != nil {
		return "", fmt.Errorf("callLLM: LoadAgentSettings: %w", err)
	}

	// Convertir V1Message → agent.ChatMessage et envoyer en format natif.
	// GenerateMessages choisit automatiquement le bon format selon l'endpoint :
	//   - Ollama natif  → prompt texte concatené
	//   - OpenAI-compat → messages structurés (LM Studio, KoboldCpp, etc.)
	chatMessages := make([]agent.ChatMessage, len(messages))
	for i, m := range messages {
		chatMessages[i] = agent.ChatMessage{Role: m.Role, Content: m.Content}
	}

	resp, err := s.agent.GetProvider().GenerateMessages(chatMessages, settings)
	if err != nil {
		return "", fmt.Errorf("callLLM: GenerateMessages: %w", err)
	}
	return resp, nil
}

// resolvePersonaPlaceholdersV1 résout les placeholders {model}, {temp}, {lang}, {depth}
// dans le template persona du ContextBuilder. Version simplifiée pour la voie V1.
func (s *Server) resolvePersonaPlaceholdersV1(template string, modelName string) string {
	// Charger les settings pour temp/lang/depth
	settings, err := s.storage.LoadAgentSettings()
	temp := "0.7"
	lang := "fr"
	depth := "medium"
	if err == nil {
		temp = fmt.Sprintf("%.1f", settings.Temperature)
		lang = settings.ResponseLanguage
		depth = string(settings.ContextDepth)
	}
	return strings.NewReplacer(
		"{model}", modelName,
		"{temp}", temp,
		"{lang}", lang,
		"{depth}", depth,
	).Replace(template)
}

// ── Enregistrement des routes ─────────────────────────────────────────────────

func (s *Server) registerV1Routes() {
	v1 := s.router.Group("/v1")
	v1.GET("/models", s.getV1Models)
	v1.POST("/chat/completions", s.postV1Chat)
}

func init() {
	log.Println("[V1] Routes La Voie d'Hermès registered")
}
