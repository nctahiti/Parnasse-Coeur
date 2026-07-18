package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nicol/parnasse-backend/internal/models"
)

// ============================================================================
// OllamaClient - Interface avec Ollama (LLM local)
// ============================================================================

type OllamaClient struct {
	baseURL string
	model   string
	client  *http.Client
}

func NewOllamaClient(baseURL, model string) *OllamaClient {
	return &OllamaClient{
		baseURL: baseURL,
		model:   model,
		client: &http.Client{
			Timeout: 5 * time.Minute,
		},
	}
}

type OllamaRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
	Stream bool   `json:"stream"`
}

type OllamaResponse struct {
	Model              string    `json:"model"`
	CreatedAt          time.Time `json:"created_at"`
	Response           string    `json:"response"`
	Done               bool      `json:"done"`
	TotalDuration      int64     `json:"total_duration"`
	LoadDuration       int64     `json:"load_duration"`
	PromptEvalCount    int       `json:"prompt_eval_count"`
	PromptEvalDuration int64     `json:"prompt_eval_duration"`
	EvalCount          int       `json:"eval_count"`
	EvalDuration       int64     `json:"eval_duration"`
}

// ============================================================================
// RAGSearcher — interface pour découpler agent et rag (évite import circulaire)
type RAGSearcher interface {
	SearchContext(query, libraryID, etagereID string, topK int) string
}

// StorageReader - Interface minimale pour lire les données (évite import circulaire)
// ============================================================================

type StorageReader interface {
	LoadNote(libraryID, etagereID, blocID, noteID string) (models.Note, error)
	ListNotes(libraryID, etagereID, blocID string) ([]models.Note, error)
	ListBlocs(libraryID, etagereID string) ([]models.Bloc, error)
	LoadLibraryMetadata(libraryID string) (models.Library, error)
	LoadEtagereMetadata(libraryID, etagereID string) (models.Etagere, error)
	LoadBlocMetadata(libraryID, etagereID, blocID string) (models.Bloc, error)
}

// PromptLoader — lecture des prompts système (séparé de StorageReader pour éviter couplage)
type PromptLoader interface {
	LoadAgentPrompts() (models.AgentPrompts, error)
}

// ============================================================================
// Agent avec Mémoire et Contexte
// ============================================================================

type Agent struct {
	provider    AgentProvider // NetworkProvider | CloudProvider | EmbeddedProvider
	settings    func() models.AgentSettings // getter dynamique (relit le fichier à chaque appel)
	storage     StorageReader
	prompts     PromptLoader   // chargement dynamique des prompts système
	rag         RAGSearcher
	memory      *models.AgentMemory
	memoryPath  string

	// Compat transitoire — sera supprimé quand le code legacy sera migré
	ollama *OllamaClient
}

func NewAgent(ollama *OllamaClient) *Agent {
	return &Agent{
		ollama:   ollama,
		provider: NewNetworkProvider(),
		settings: func() models.AgentSettings { return models.AgentSettings{} },
		memory: &models.AgentMemory{
			Tags:     []models.MemoryTag{},
			Timeline: []models.ExchangeMessage{},
			Version:  "1.0",
		},
	}
}

// SetSettingsLoader injecte un getter dynamique pour les settings (relit à chaque requête).
func (a *Agent) SetSettingsLoader(fn func() models.AgentSettings) {
	a.settings = fn
}

// SetStorage injecte le storage après création (évite dépendance circulaire)
func (a *Agent) SetRAG(r RAGSearcher) {
	a.rag = r
}

func (a *Agent) SetStorage(s StorageReader) {
	a.storage = s
}

// SetPromptLoader injecte le loader de prompts système.
func (a *Agent) SetPromptLoader(p PromptLoader) {
	a.prompts = p
}

// SetMemoryPath configure le chemin de persistance et charge la mémoire existante
func (a *Agent) SetMemoryPath(path string) {
	a.memoryPath = path
	if err := a.loadMemory(); err != nil {
		log.Printf("[Agent] Mémoire initialisée vide (pas de fichier existant): %v", err)
	} else {
		log.Printf("[Agent] Mémoire chargée: %d tags, %d messages", len(a.memory.Tags), len(a.memory.Timeline))
	}
}

// ============================================================================
// Persistance Mémoire
// ============================================================================

func (a *Agent) loadMemory() error {
	if a.memoryPath == "" {
		return fmt.Errorf("memoryPath non configuré")
	}
	data, err := os.ReadFile(a.memoryPath)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, a.memory)
}

func (a *Agent) saveMemory() {
	if a.memoryPath == "" {
		return
	}
	os.MkdirAll(filepath.Dir(a.memoryPath), 0755)
	data, err := json.MarshalIndent(a.memory, "", "  ")
	if err != nil {
		log.Printf("[Agent] Erreur sérialisation mémoire: %v", err)
		return
	}
	if err := os.WriteFile(a.memoryPath, data, 0644); err != nil {
		log.Printf("[Agent] Erreur sauvegarde mémoire: %v", err)
	}
}

// SaveMemory — sauvegarde explicitement la mémoire sur le disque.
// Appelé par l'API après modification directe de la timeline.
func (a *Agent) SaveMemory() {
	a.saveMemory()
}

// ResetMemory vide complètement la mémoire (timeline + tags) en RAM et sur disque.
func (a *Agent) ResetMemory() {
	a.memory.Timeline = nil
	a.memory.Tags = nil
	a.memory.LastSync = time.Now()
	a.saveMemory()
	log.Printf("[Agent] Mémoire réinitialisée: timeline vidée, tags vidés")
}

// ============================================================================
// Prompt Builder - Construit le contexte réel pour l'agent
// ============================================================================

func (a *Agent) BuildPrompt(req models.AgentRequest, systemPrompt string) string {
	var parts []string

	// 1. System prompt + instructions de mémorisation
	memInstructions := MemoryInstructions
	if a.prompts != nil {
		if loaded, err := a.prompts.LoadAgentPrompts(); err == nil && loaded.Memory != "" {
			memInstructions = loaded.Memory
		}
	}
	parts = append(parts, systemPrompt+memInstructions)

	// 2. Contexte pré-construit par le ContextBuilder (7 couches)
	if req.ExtraContext != "" {
		parts = append(parts, req.ExtraContext)
	}

	// 3. Mémoire pertinente (tags non-sensitifs)
	if req.UseMemory && len(a.memory.Tags) > 0 {
		parts = append(parts, "\n**MÉMOIRE PERTINENTE:**")
		for _, tag := range a.memory.Tags {
			if !tag.Sensitive {
				parts = append(parts, fmt.Sprintf("- [%s] %s", tag.Label, tag.Excerpt))
			}
		}
	}

	// 4. Message utilisateur
	parts = append(parts, fmt.Sprintf("\n**QUESTION:**\n%s\n\nRéponds:", req.UserMessage))

	return strings.Join(parts, "\n")
}

// truncate coupe un texte à n caractères
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// ============================================================================
// Sélection du system prompt selon la vue
// ============================================================================

// selectSystemPrompt charge les prompts depuis le fichier (éditable par l'utilisateur).
// Fallback sur les constantes hardcodées si le loader n'est pas injecté ou si le fichier est vide.
func (a *Agent) selectSystemPrompt(req models.AgentRequest) string {
	p := models.AgentPrompts{
		Note:    SystemPromptNoteV2,
		Bloc:    SystemPromptBlocV2,
		Etagere: SystemPromptEtagereV2,
		Library: SystemPromptLibraryV2,
	}
	if a.prompts != nil {
		if loaded, err := a.prompts.LoadAgentPrompts(); err == nil && loaded.Note != "" {
			p = models.AgentPrompts(loaded)
		}
	}

	switch req.CurrentView {
	case "bloc":
		return p.Bloc
	case "etagere":
		return p.Etagere
	case "library":
		return p.Library
	default:
		if req.ContextNoteID != "" {
			return p.Note
		}
		if req.ContextBlocID != "" {
			return p.Bloc
		}
		return p.Note
	}
}

// ============================================================================
// ProcessRequest - Orchestration complète
// ============================================================================

func (a *Agent) ProcessRequest(req models.AgentRequest) (*models.AgentResponse, error) {
	startTime := time.Now()

	systemPrompt := a.selectSystemPrompt(req)
	prompt       := a.BuildPrompt(req, systemPrompt)
	settings     := a.settings()

	// Choisir le provider selon les settings
	var response string
	var err error

	// Construire les messages structurés : system + historique + user
	sys, user := splitPromptForChat(prompt)
	user = strings.TrimSuffix(user, "\n\nRéponds:")
	user = strings.TrimSpace(user)
	if user == "" {
		user = req.UserMessage
	}

	// Enrichir le message système avec des instructions de comportement
	sys = fmt.Sprintf(
		"Tu es Geppetto, la voix du Parnasse Numérique. Tu es en conversation avec Nicolas.\n\n"+
			"RÈGLE ABSOLUE : Réponds DIRECTEMENT à ce que Nicolas te demande. "+
			"Ne philosophe pas sur la question. Ne dis pas qu'elle est vide.\n\n"+
			"Contexte du Parnasse :\n%s",
		sys,
	)

	// Insérer l'historique (derniers tours) entre system et user
	messages := []ChatMessage{{Role: "system", Content: sys}}
	history := a.getChatHistory(4) // garder les 4 derniers échanges
	messages = append(messages, history...)
	messages = append(messages, ChatMessage{Role: "user", Content: user})

	switch settings.Provider {
	// ── Cloud provider avec tool calling ──
	//
	// Architecture : le LLM (DeepSeek) peut invoquer des outils pendant la conversation.
	// Le backend reçoit la demande tool_call, exécute l'outil, et refait un appel
	// au LLM avec le résultat. Jusqu'à maxToolIterations tours outil.
	//
	// Le Flutter ne voit rien de cette boucle — il envoie un message,
	// il reçoit une réponse. La magie est invisible.
	case "cloud":
		provider := NewCloudProvider()
		tools := []openAITool{readTimelineToolDef(), searchLibraryToolDef()}

		maxToolIterations := 3
		var lastRawResp *RawResponse
		for i := 0; i < maxToolIterations; i++ {
			rawResp, rawErr := provider.GenerateMessagesRaw(messages, settings, tools)
			if rawErr != nil {
				return nil, rawErr
			}
			lastRawResp = rawResp
			if len(rawResp.ToolCalls) == 0 {
				response = rawResp.Text
				break
			}
			// Un seul message assistant pour TOUS les tool_calls
			assistantMsg := ChatMessage{
				Role:      "assistant",
				Content:   "",
				ToolCalls: rawResp.ToolCalls,
			}
			messages = append(messages, assistantMsg)

			// Un message tool par tool_call (DeepSeek exige 1:1)
			for _, tc := range rawResp.ToolCalls {
				var resultText string

				switch tc.Function.Name {
				case "read_timeline":
					var args struct {
						StartIdx int `json:"start_idx"`
						EndIdx   int `json:"end_idx"`
					}
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
					result := a.ReadTimeline(args.StartIdx, args.EndIdx)
					for _, m := range result {
						resultText += fmt.Sprintf("%s: %s\n", m.Role, m.Content)
					}
					if resultText == "" {
						resultText = "(aucun échange trouvé dans cet intervalle)"
					}

				case "search_library":
					var args struct {
						Query string `json:"query"`
						Limit int    `json:"limit"`
					}
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
					if args.Limit <= 0 || args.Limit > 20 {
						args.Limit = 5
					}
					resultText = a.searchLibrary(args.Query, args.Limit)

				default:
					resultText = fmt.Sprintf("(outil inconnu: %s)", tc.Function.Name)
				}

				messages = append(messages, ChatMessage{
					Role:       "tool",
					Content:    resultText,
					ToolCallID: tc.ID,
				})
			}
		}
		if response == "" && lastRawResp != nil {
			response = lastRawResp.Text
		}
	default:
		// "ollama" ou vide → NetworkProvider (Ollama + OpenAI-compat)
		np := a.provider.(*NetworkProvider)
		response, err = np.GenerateMessages(messages, settings)
	}

	if err != nil {
		return nil, err
	}

	tags := a.extractTags(response)

	contextData := models.ContextData{
		CurrentView: req.CurrentView,
	}

	agentResp := &models.AgentResponse{
		ID:             genID(),
		Response:       response,
		TagsExtracted:  tags,
		Context:        contextData,
		ProcessingTime: time.Since(startTime).Milliseconds(),
		Timestamp:      time.Now(),
	}

	a.appendToTimeline(req, agentResp)
	a.saveMemory() // persister après chaque échange

	return agentResp, nil
}

// ============================================================================
// Memory Management
// ============================================================================

// getChatHistory — convertit la Timeline en messages structurés pour l'API chat.
// maxTurns effectif = 15 (étendu pour DeepSeek 64K tokens).
// Groupe les échanges par contexte (même hiérarchie = même groupe)
// et ajoute des en-têtes de contexte lisibles.
func (a *Agent) getChatHistory(maxTurns int) []ChatMessage {
	_ = maxTurns // paramètre ignoré — on utilise 15 comme max effectif
	mem := a.GetMemory()
	if mem == nil || len(mem.Timeline) == 0 {
		return nil
	}

	const effectiveMaxTurns = 15

	// Parcourir la Timeline en partant de la fin, collecter effectiveMaxTurns échanges VALIDES
	// (UserMessage non vide). Grouper par contexte pour ajouter des en-têtes.
	type groupedExchange struct {
		user      string
		resp      string
		contextPath string // chemin hiérarchique résolu
	}
	var exchanges []groupedExchange
	prevPath := ""

	for i := len(mem.Timeline) - 1; i >= 0 && len(exchanges) < effectiveMaxTurns; i-- {
		ex := mem.Timeline[i]
		user := strings.TrimSpace(ex.UserMessage)
		resp := strings.TrimSpace(ex.AgentResponse)

		if user == "" {
			continue // ignorer les entrées corrompues
		}

		// Résoudre le chemin de contexte pour ce message
		path := a.resolveContextPath(ex.ContextLibraryID, ex.ContextEtagereID, ex.ContextBlocID, ex.ContextNoteID)

		exchanges = append(exchanges, groupedExchange{
			user:        user,
			resp:        resp,
			contextPath: path,
		})
		prevPath = path
	}

	// Inverser pour avoir l'ordre chronologique (du plus ancien au plus récent)
	for i, j := 0, len(exchanges)-1; i < j; i, j = i+1, j-1 {
		exchanges[i], exchanges[j] = exchanges[j], exchanges[i]
	}

	// Construire les messages avec en-têtes de contexte
	var msgs []ChatMessage
	prevPath = ""
	for _, ex := range exchanges {
		// Ajouter un en-tête de contexte si le chemin change
		if ex.contextPath != "" && ex.contextPath != prevPath {
			header := fmt.Sprintf("[Contexte : %s]", ex.contextPath)
			msgs = append(msgs, ChatMessage{Role: "system", Content: header})
		}
		prevPath = ex.contextPath

		msgs = append(msgs, ChatMessage{Role: "user", Content: ex.user})
		if ex.resp != "" {
			msgs = append(msgs, ChatMessage{Role: "assistant", Content: ex.resp})
		} else {
			msgs = append(msgs, ChatMessage{Role: "assistant", Content: "(pas de réponse)"})
		}
	}
	return msgs
}

// callOllamaLegacy — chemin de compatibilité transitoire
func (a *Agent) callOllamaLegacy(prompt string, s models.AgentSettings) (string, error) {
	model := s.Model
	if model == "" {
		model = a.ollama.model
	}
	reqBody := OllamaRequest{Model: model, Prompt: prompt, Stream: false}
	jsonBody, _ := json.Marshal(reqBody)
	resp, err := a.ollama.client.Post(
		a.ollama.baseURL+"/api/generate", "application/json", bytes.NewBuffer(jsonBody))
	if err != nil {
		return "", fmt.Errorf("ollama inaccessible: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var r OllamaResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return "", fmt.Errorf("ollama réponse invalide: %w", err)
	}
	if r.Response == "" {
		return "", fmt.Errorf("ollama réponse vide (modèle '%s' chargé?)", model)
	}
	return r.Response, nil
}

func (a *Agent) extractTags(response string) []models.MemoryTag {
	var tags []models.MemoryTag
	lines := strings.Split(response, "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "- [") && strings.Contains(line, "]") {
			endBracket := strings.Index(line, "]")
			if endBracket > 0 {
				label := line[3:endBracket]
				excerpt := strings.TrimSpace(line[endBracket+1:])
				tags = append(tags, models.MemoryTag{
					ID:        genID(),
					Label:     label,
					Excerpt:   excerpt,
					Sensitive: false,
					CreatedAt: time.Now(),
				})
			}
		}
	}
	return tags
}

func (a *Agent) appendToTimeline(req models.AgentRequest, resp *models.AgentResponse) {
	msg := models.ExchangeMessage{
		ID:               genID(),
		ExchangeIndex:    len(a.memory.Timeline),
		UserMessage:      req.UserMessage,
		AgentResponse:    resp.Response,
		ContextBlocID:    req.ContextBlocID,
		ContextEtagereID: req.ContextEtagere,
		ContextLibraryID: req.ContextLibrary,
		ContextNoteID:    req.ContextNoteID,
		TagsExtracted:    resp.TagsExtracted,
		Timestamp:        time.Now(),
	}
	a.memory.Timeline = append(a.memory.Timeline, msg)

	// Garder seulement 100 derniers messages
	if len(a.memory.Timeline) > 100 {
		a.memory.Timeline = a.memory.Timeline[len(a.memory.Timeline)-100:]
	}

	// Accumuler les tags extraits dans la mémoire globale
	a.memory.Tags = append(a.memory.Tags, resp.TagsExtracted...)
	a.memory.LastSync = time.Now()
}

func (a *Agent) AddMemoryTag(tag models.MemoryTag) {
	tag.ID = genID()
	tag.CreatedAt = time.Now()
	a.memory.Tags = append(a.memory.Tags, tag)
	a.saveMemory()
}

func (a *Agent) GetMemory() *models.AgentMemory {
	return a.memory
}

func (a *Agent) GetRecentMemory(limit int) []models.MemoryTag {
	var result []models.MemoryTag
	for i := len(a.memory.Tags) - 1; i >= 0 && len(result) < limit; i-- {
		if !a.memory.Tags[i].Sensitive {
			result = append(result, a.memory.Tags[i])
		}
	}
	return result
}

// LLMLogTag est défini par l'appelant (ex: loop) pour taguer les logs LLM.
// Utilisé pour identifier à quel tour de boucle appartient chaque appel.
var LLMLogTag string
func (a *Agent) GetProvider() AgentProvider {
	return a.provider
}

// GenerateWithSettings choisit le provider selon les settings et génère la réponse.
// Utilisé par LoopEngine qui n'a pas la logique de sélection de provider de ProcessRequest.
func (a *Agent) GenerateWithSettings(prompt string, settings models.AgentSettings) (string, error) {
	switch settings.Provider {
	case "cloud":
		return NewCloudProvider().Generate(prompt, settings)
	default:
		return a.provider.Generate(prompt, settings)
	}
}

// ============================================================================
// Helpers
// ============================================================================

func genID() string {
	return uuid.New().String()
}

// ============================================================================
// Mémoire Temporelle Contextuelle — Timeline enrichie
// ============================================================================

// resolveContextPath résout les IDs hiérarchiques en un chemin lisible
// ex: "Parnasse / Technique / Entraînement Fourier"
// Retourne "" si tous les IDs sont vides ou si une résolution échoue.
func (a *Agent) resolveContextPath(libID, etagID, blocID, noteID string) string {
	_ = noteID // pas utilisé dans le chemin (affiché dans l'en-tête de message)

	if libID == "" && etagID == "" && blocID == "" {
		return ""
	}

	var parts []string

	if libID != "" && a.storage != nil {
		lib, err := a.storage.LoadLibraryMetadata(libID)
		if err == nil && lib.Name != "" {
			parts = append(parts, lib.Name)
		}
	}

	if etagID != "" && a.storage != nil && libID != "" {
		etag, err := a.storage.LoadEtagereMetadata(libID, etagID)
		if err == nil && etag.Title != "" {
			parts = append(parts, etag.Title)
		}
	}

	if blocID != "" && a.storage != nil && libID != "" && etagID != "" {
		bloc, err := a.storage.LoadBlocMetadata(libID, etagID, blocID)
		if err == nil && bloc.Title != "" {
			parts = append(parts, bloc.Title)
		}
	}

	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " / ")
}

// TimelinePeriod représente un groupe dans l'index temporel
type TimelinePeriod struct {
	Date     string `json:"date"`     // "2026-05-28"
	Path     string `json:"path"`     // "Parnasse / Technique"
	Count    int    `json:"count"`
	StartIdx int    `json:"start_idx"`
	EndIdx   int    `json:"end_idx"`
}

// TimelineIndex parcourt la Timeline et groupe par (date + chemin hiérarchique).
func (a *Agent) TimelineIndex() []TimelinePeriod {
	mem := a.GetMemory()
	if mem == nil || len(mem.Timeline) == 0 {
		return nil
	}

	type groupKey struct {
		date string
		path string
	}

	groups := make(map[groupKey]*TimelinePeriod)
	var orderedKeys []groupKey

	for i, ex := range mem.Timeline {
		date := ex.Timestamp.Format("2006-01-02")
		path := a.resolveContextPath(ex.ContextLibraryID, ex.ContextEtagereID, ex.ContextBlocID, ex.ContextNoteID)
		key := groupKey{date: date, path: path}

		if existing, ok := groups[key]; ok {
			existing.Count++
			existing.EndIdx = i
		} else {
			groups[key] = &TimelinePeriod{
				Date:     date,
				Path:     path,
				Count:    1,
				StartIdx: i,
				EndIdx:   i,
			}
			orderedKeys = append(orderedKeys, key)
		}
	}

	result := make([]TimelinePeriod, len(orderedKeys))
	for idx, key := range orderedKeys {
		result[idx] = *groups[key]
	}
	return result
}

// searchLibrary interroge le scanner Parnasse (localhost:9999) en mode keyword
// et retourne les résultats formatés (titre, extrait, score) pour le LLM.
// Utilisée par l'outil search_library via function calling.
func (a *Agent) searchLibrary(query string, limit int) string {
	type searchResult struct {
		Title string  `json:"title"`
		Chunk string  `json:"chunk"`
		Score float64 `json:"score"`
	}
	type searchResp struct {
		Results []searchResult `json:"results"`
	}

	body := fmt.Sprintf(`{"query":%q,"top_k":%d,"mode":"keyword"}`, query, limit)
	resp, err := http.Post("http://localhost:9999/search", "application/json", strings.NewReader(body))
	if err != nil {
		return fmt.Sprintf("(erreur recherche: %v)", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	var r searchResp
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Sprintf("(erreur parse: %v)", err)
	}
	if len(r.Results) == 0 {
		return "(aucun résultat)"
	}

	var out strings.Builder
	out.WriteString(fmt.Sprintf("search_library(%q) → %d résultat(s):\n", query, len(r.Results)))
	for i, res := range r.Results {
		chunk := res.Chunk
		if len(chunk) > 300 {
			chunk = chunk[:300] + "..."
		}
		out.WriteString(fmt.Sprintf("%d. [%s] score=%.2f\n", i+1, res.Title, res.Score))
		out.WriteString(fmt.Sprintf("   %s\n\n", chunk))
	}
	return out.String()
}

// readTimelineToolDef déclare l'outil read_timeline pour DeepSeek.
// Le LLM appelle cet outil quand il veut explorer l'historique des conversations.
func readTimelineToolDef() openAITool {
	return openAITool{
		Type: "function",
		Function: openAIToolFunc{
			Name:        "read_timeline",
			Description: "Lire des échanges spécifiques de la timeline historique par indices. Utilisez TimelineIndex() pour connaître les périodes disponibles.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"start_idx": map[string]any{"type": "integer", "description": "Index de début (inclusif)"},
					"end_idx":   map[string]any{"type": "integer", "description": "Index de fin (inclusif)"},
				},
				"required": []string{"start_idx", "end_idx"},
			},
		},
	}
}

// searchLibraryToolDef déclare l'outil search_library pour DeepSeek.
// Le LLM appelle cet outil pour chercher des notes dans le Parnasse.
// La description doit être précise pour que le LLM sache quand l'utiliser.
func searchLibraryToolDef() openAITool {
	return openAITool{
		Type: "function",
		Function: openAIToolFunc{
			Name:        "search_library",
			Description: "Rechercher dans tout l'index Parnasse : notes, fichiers du workspace (code, config, documentation) et fragments de textes indexés par le scanner. Utilisez ceci pour trouver n'importe quel contenu textuel — que ce soit une note Parnasse, un fichier Go, un script Python, un fichier de config, ou de la documentation. Les résultats incluent titre, extrait et score de pertinence.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "La requête de recherche (mots-clés)"},
					"limit": map[string]any{"type": "integer", "description": "Nombre maximum de résultats (1-20, défaut 5)"},
				},
				"required": []string{"query"},
			},
		},
	}
}

// ReadTimeline retourne les échanges entre startIdx et endIdx (inclus)
// sous forme de ChatMessages avec en-tête de contexte.
func (a *Agent) ReadTimeline(startIdx, endIdx int) []ChatMessage {
	mem := a.GetMemory()
	if mem == nil || len(mem.Timeline) == 0 {
		return nil
	}
	if startIdx < 0 {
		startIdx = 0
	}
	if endIdx >= len(mem.Timeline) {
		endIdx = len(mem.Timeline) - 1
	}
	if startIdx > endIdx {
		return nil
	}

	var msgs []ChatMessage
	prevPath := ""

	for i := startIdx; i <= endIdx; i++ {
		ex := mem.Timeline[i]
		user := strings.TrimSpace(ex.UserMessage)
		resp := strings.TrimSpace(ex.AgentResponse)

		if user == "" {
			continue
		}

		path := a.resolveContextPath(ex.ContextLibraryID, ex.ContextEtagereID, ex.ContextBlocID, ex.ContextNoteID)
		if path != "" && path != prevPath {
			msgs = append(msgs, ChatMessage{Role: "system", Content: "[Contexte : " + path + "]"})
		}
		prevPath = path

		msgs = append(msgs, ChatMessage{Role: "user", Content: user})
		if resp != "" {
			msgs = append(msgs, ChatMessage{Role: "assistant", Content: resp})
		} else {
			msgs = append(msgs, ChatMessage{Role: "assistant", Content: "(pas de réponse)"})
		}
	}
	return msgs
}

