package models

// ── Profiles ──────────────────────────────────────────────────────────────────

// AgentProvider identifie le fournisseur LLM actif.
type AgentProvider string

const (
	ProviderOllama AgentProvider = "ollama"
	ProviderCloud  AgentProvider = "cloud"
)

// CloudBackend identifie le backend cloud utilisé quand Provider == cloud.
type CloudBackend string

const (
	CloudClaude   CloudBackend = "claude"
	CloudOpenAI   CloudBackend = "openai"
	CloudMistral  CloudBackend = "mistral"
	CloudDeepSeek CloudBackend = "deepseek"
	CloudXAI      CloudBackend = "xai"
)

// ContextDepth représente la profondeur de contexte Parnasse.
type ContextDepth string

const (
	DepthNote    ContextDepth = "note"
	DepthBloc    ContextDepth = "bloc"
	DepthEtagere ContextDepth = "etagere"
	DepthLibrary ContextDepth = "library"
)

// ── Context Layer Config ──────────────────────────────────────────────────────

// ContextLayerConfig configure les 7 couches du ContextBuilder.
type ContextLayerConfig struct {
	Ratios       []float64 `json:"ratios"`        // 7 ratios (un par couche), somme ≈ 1.0
	MarkedFrom   int       `json:"marked_from"`   // Index de début des ⚠ marqueurs
	BoundedFrom  int       `json:"bounded_from"`  // Index de début des ⚠...⚠ bornes
	BudgetTokens int       `json:"budget_tokens"` // Budget total en tokens
}

func DefaultContextLayerConfig() ContextLayerConfig {
	return ContextLayerConfig{
		Ratios:       []float64{0.05, 0.05, 0.15, 0.15, 0.25, 0.15, 0.2},
		MarkedFrom:   3,
		BoundedFrom:  5,
		BudgetTokens: 16384,
	}
}

// ── Settings ──────────────────────────────────────────────────────────────────

// AgentSettings regroupe tous les paramètres de l'agent.
//
// Convention :
//   - HumanOnly    → champ non modifiable par Geppetto (API /adjust)
//   - AgentWritable → champ modifiable par Geppetto via /adjust
type AgentSettings struct {

	// ── Section visible ───────────────────────────────────────────────────────
	// AgentWritable : oui (sauf Provider et CloudConsent)

	// Provider actif — HumanOnly
	Provider AgentProvider `json:"provider"`

	// Modèle sélectionné (ex: "mistral", "llama3", "phi3", "claude-sonnet-4")
	// AgentWritable : oui
	Model string `json:"model"`

	// Température [0.0 – 2.0] — "Créativité"
	// 0.1 = précis/factuel  |  0.7 = équilibré  |  1.2 = inventif
	// AgentWritable : oui
	Temperature float64 `json:"temperature"`

	// Profondeur de contexte Parnasse injecté dans chaque échange
	// AgentWritable : oui
	ContextDepth ContextDepth `json:"context_depth"`

	// Consentement cloud — HumanOnly — jamais modifiable par l'agent
	CloudConsent bool `json:"cloud_consent"`

	// Langue de réponse préférée ("auto", "fr", "en")
	// AgentWritable : oui
	ResponseLanguage string `json:"response_language"`

	// ── Section avancée ───────────────────────────────────────────────────────

	// URL du serveur Ollama/KoboldCpp — HumanOnly
	EndpointURL string `json:"endpoint_url"`

	// Backend cloud si Provider == cloud — HumanOnly
	CloudBackend CloudBackend `json:"cloud_backend,omitempty"`

	// CloudAPIKey — clé API pour le backend cloud (Anthropic / OpenAI / Mistral)
	// HumanOnly — jamais exposée dans les logs, jamais transmise à l'agent
	CloudAPIKey string `json:"cloud_api_key,omitempty"`

	// CloudXAIKey — la clé de la voix xAI (grok), backend « xai ».
	// HumanOnly — même secret que la précédente, jamais logguée.
	CloudXAIKey string `json:"cloud_xai_key,omitempty"`

	// Top-p [0.0 – 1.0] — nucleus sampling
	// AgentWritable : oui
	TopP float64 `json:"top_p"`

	// Top-k [0 – 100] — 0 = désactivé
	// AgentWritable : oui
	TopK int `json:"top_k"`

	// Repeat penalty [1.0 – 1.5] — pénalité de répétition
	// AgentWritable : oui
	RepeatPenalty float64 `json:"repeat_penalty"`

	// Max tokens par réponse [64 – 8192]
	// AgentWritable : oui
	MaxTokens int `json:"max_tokens"`

	// ThinkingDisabled — coupe la pensée du modèle (DeepSeek V4 : thinking
	// mode par défaut, effort high). Pour les tâches fermées (le correcteur,
	// une opération par ligne), la pensée ne fait que brûler le budget de
	// sortie sans rien ajouter au format. Le banc a mesuré la recette.
	// AgentWritable : oui
	ThinkingDisabled bool `json:"thinking_disabled,omitempty"`

	// Taille de contexte LLM en tokens [512 – 131072]
	// Dépend du modèle — dépasser la limite = crash ou troncature silencieuse
	// AgentWritable : non (infrastructure)
	NCtx int `json:"n_ctx"`

	// Couches GPU pour llama.cpp [-1 = tout sur GPU, 0 = CPU seul]
	// AgentWritable : non
	NGPULayers int `json:"n_gpu_layers"`

	// Threads CPU [1 – 16] — embarqué uniquement
	// AgentWritable : non
	NThreads int `json:"n_threads"`

	// Override du system prompt — HumanOnly
	// Vide = Geppetto utilise son prompt par défaut
	SystemPromptOverride string `json:"system_prompt_override,omitempty"`

	// Seed [-1 = aléatoire] — reproducibilité
	// AgentWritable : non (debug uniquement)
	Seed int `json:"seed"`

	// Streaming — affichage mot par mot
	// AgentWritable : oui
	Streaming bool `json:"streaming"`

	// Seuil de gravité RAG [0.0 – 1.0] — sensibilité de la recherche sémantique
	// AgentWritable : oui
	RAGThreshold float64 `json:"rag_threshold"`

	// Contexte RAG condensé — utilise le condensed_desc du Jardinier au lieu
	// des chunks bruts. Recommandé pour les modèles <4B (tier 3).
	// AgentWritable : oui
	CondensedRAG bool `json:"condensed_rag"`

	// ── Enrichissement Jardinier ───────────────────────────────────────────────
	// AgentWritable : oui

	// AutoEnrich — enrichissement automatique à la création d'une note
	AutoEnrich bool `json:"auto_enrich"`

	// EnrichTimerMinutes — délai avant enrichissement automatique après inactivité
	// 0 = pas de timer
	EnrichTimerMinutes int `json:"enrich_timer_minutes"`

	// ── Boucle agentique ──────────────────────────────────────────────────────
	// AgentWritable : oui

	// MaxIterations — nombre max d'iterations de la boucle agentique
	// Modifiable depuis l'interface sans recompilation
	MaxIterations int `json:"max_iterations"`

	// ── Couches du contexte ──────────────────────────────────────────────
	// AgentWritable : oui (ajustement fin de la mémoire de session)

	// ContextLayers — allocation tokenaire et gradation des 7 couches
	// HumanOnly (structure complexe)
	ContextLayers ContextLayerConfig `json:"context_layers"`
}

// DefaultSettings retourne les paramètres par défaut — équilibrés pour Ollama local.
func DefaultSettings() AgentSettings {
	return AgentSettings{
		Provider:         ProviderOllama,
		Model:            "mistral",
		Temperature:      0.7,
		ContextDepth:     DepthBloc,
		CloudConsent:     true,
		ResponseLanguage: "auto",
		EndpointURL:      "http://localhost:11434",
		TopP:             0.9,
		TopK:             40,
		RepeatPenalty:    1.1,
		MaxTokens:        2048,
		NCtx:             8192,
		NGPULayers:       -1,
		NThreads:         4,
		Seed:             -1,
		Streaming:        true,
		RAGThreshold:     0.5,
		CondensedRAG:     false,
		CloudAPIKey:      "",
		AutoEnrich:          true,
		EnrichTimerMinutes:  30,
		MaxIterations:       10,
		ContextLayers:       DefaultContextLayerConfig(),
	}
}

// AgentAdjustRequest est la requête de modification partielle (agent seulement).
type AgentAdjustRequest struct {
	Temperature      *float64      `json:"temperature,omitempty"`
	TopP             *float64      `json:"top_p,omitempty"`
	TopK             *int          `json:"top_k,omitempty"`
	RepeatPenalty    *float64      `json:"repeat_penalty,omitempty"`
	MaxTokens        *int          `json:"max_tokens,omitempty"`
	ResponseLanguage *string       `json:"response_language,omitempty"`
	ContextDepth     *ContextDepth `json:"context_depth,omitempty"`
	RAGThreshold     *float64      `json:"rag_threshold,omitempty"`
	CondensedRAG     *bool         `json:"condensed_rag,omitempty"`
	MaxIterations    *int          `json:"max_iterations,omitempty"`
	Reason           string        `json:"reason"`
}

// Apply applique les modifications de AgentAdjustRequest sur les settings.
// Retourne true si au moins un champ a été modifié.
func (s *AgentSettings) Apply(req AgentAdjustRequest) bool {
	changed := false
	if req.Temperature      != nil { s.Temperature      = *req.Temperature; changed = true }
	if req.TopP             != nil { s.TopP             = *req.TopP; changed = true }
	if req.TopK             != nil { s.TopK             = *req.TopK; changed = true }
	if req.RepeatPenalty    != nil { s.RepeatPenalty    = *req.RepeatPenalty; changed = true }
	if req.MaxTokens        != nil { s.MaxTokens        = *req.MaxTokens; changed = true }
	if req.ResponseLanguage != nil { s.ResponseLanguage = *req.ResponseLanguage; changed = true }
	if req.ContextDepth     != nil { s.ContextDepth     = *req.ContextDepth; changed = true }
	if req.RAGThreshold     != nil { s.RAGThreshold     = *req.RAGThreshold; changed = true }
	if req.CondensedRAG     != nil { s.CondensedRAG     = *req.CondensedRAG; changed = true }
	if req.MaxIterations    != nil { s.MaxIterations    = *req.MaxIterations; changed = true }
	return changed
}

// ── Profils prédéfinis — Geppetto peut les appliquer à la demande ─────────────

// SettingsProfile est un profil nommé que Geppetto peut suggérer ou appliquer.
type SettingsProfile struct {
	Name        string       `json:"name"`
	Description string       `json:"description"` // explication en langage simple
	Temperature float64      `json:"temperature"`
	TopP        float64      `json:"top_p"`
	RepeatPenalty float64    `json:"repeat_penalty"`
	MaxTokens   int          `json:"max_tokens"`
	RAGThreshold float64     `json:"rag_threshold"`
	ContextDepth ContextDepth `json:"context_depth"`
}

// BuiltinProfiles — profils prédéfinis accessibles depuis l'interface.
var BuiltinProfiles = []SettingsProfile{
	{
		Name:        "Équilibré",
		Description: "Valeurs par défaut, bon équilibre précision/créativité",
		Temperature: 0.7, TopP: 0.9, RepeatPenalty: 1.1,
		MaxTokens: 2048, RAGThreshold: 0.5, ContextDepth: DepthBloc,
	},
	{
		Name:        "Précis",
		Description: "Réponses factuelles, moins de créativité",
		Temperature: 0.3, TopP: 0.5, RepeatPenalty: 1.2,
		MaxTokens: 1024, RAGThreshold: 0.7, ContextDepth: DepthNote,
	},
	{
		Name:        "Créatif",
		Description: "Plus de liberté, exploration sémantique large",
		Temperature: 1.0, TopP: 0.95, RepeatPenalty: 1.0,
		MaxTokens: 4096, RAGThreshold: 0.3, ContextDepth: DepthLibrary,
	},
}
