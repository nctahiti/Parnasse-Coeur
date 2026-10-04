package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/models"
)

// ============================================================================
// api_settings.go — Endpoints paramètres agent
//
// GET  /api/agent/settings          → lire les paramètres actuels
// PUT  /api/agent/settings          → modifier (human-only fields inclus)
// POST /api/agent/settings/adjust   → modifier via l'agent (champs restreints)
// GET  /api/agent/settings/profiles → liste des profils prédéfinis
// POST /api/agent/settings/reset    → remettre les valeurs par défaut
// ============================================================================

func (s *Server) registerSettingsRoutes() {
	s.router.GET("/api/agent/settings", s.getSettings)
	s.router.PUT("/api/agent/settings", s.putSettings)
	s.router.POST("/api/agent/settings/adjust", s.agentAdjustSettings)
	s.router.GET("/api/agent/settings/profiles", s.listProfiles)
	s.router.POST("/api/agent/settings/reset", s.resetSettings)
	s.router.GET("/api/agent/settings/context-layers", s.getContextLayers)
	s.router.PUT("/api/agent/settings/context-layers", s.putContextLayers)
}

// GET /api/agent/settings
func (s *Server) getSettings(c *gin.Context) {
	settings, err := s.storage.LoadAgentSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, settings)
}

// AgentSettings — les settings courants, lus du disque (la clé cloud incluse,
// mergée depuis secrets.json). Pour le montage des voix qui en ont besoin
// (le Proposeur-Geppetto) — la route, elle, ne s'en sert pas.
func (s *Server) AgentSettings() models.AgentSettings {
	settings, err := s.storage.LoadAgentSettings()
	if err != nil {
		return models.DefaultSettings()
	}
	return settings
}

// PUT /api/agent/settings — modification complète (utilisateur)
func (s *Server) putSettings(c *gin.Context) {
	// Charger les settings actuels — le PUT merge les champs non-vides
	current, err := s.storage.LoadAgentSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var incoming models.AgentSettings
	if err := c.ShouldBindJSON(&incoming); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// Merger — on ne remplace que les champs explicitement fournis
	if incoming.Provider != ""    { current.Provider    = incoming.Provider }
	if incoming.Model != ""       { current.Model       = incoming.Model }
	if incoming.EndpointURL != "" { current.EndpointURL = incoming.EndpointURL }
	if incoming.Temperature != 0  { current.Temperature = incoming.Temperature }
	if incoming.MaxTokens != 0    { current.MaxTokens   = incoming.MaxTokens }
	if incoming.TopP != 0         { current.TopP        = incoming.TopP }
	if incoming.TopK != 0         { current.TopK        = incoming.TopK }
	if incoming.RepeatPenalty != 0 { current.RepeatPenalty = incoming.RepeatPenalty }
	if incoming.NCtx != 0         { current.NCtx        = incoming.NCtx }
	if incoming.NGPULayers != 0   { current.NGPULayers  = incoming.NGPULayers }
	if incoming.NThreads != 0     { current.NThreads    = incoming.NThreads }
	if incoming.Seed != 0         { current.Seed        = incoming.Seed }
	if incoming.ContextDepth != "" { current.ContextDepth = incoming.ContextDepth }
	if incoming.ResponseLanguage != "" { current.ResponseLanguage = incoming.ResponseLanguage }
	if incoming.MaxIterations != 0  { current.MaxIterations   = incoming.MaxIterations }
	// Champs cloud — manquants dans le merge original (corrigé juin 2026)
	if incoming.CloudBackend != "" { current.CloudBackend = incoming.CloudBackend }
	if incoming.CloudAPIKey != ""  { current.CloudAPIKey  = incoming.CloudAPIKey }
	if incoming.RAGThreshold != 0  { current.RAGThreshold = incoming.RAGThreshold }
	if incoming.EnrichTimerMinutes != 0 { current.EnrichTimerMinutes = incoming.EnrichTimerMinutes }
	// Booléens — toujours mergés (l'UI envoie toujours ces champs)
	current.CloudConsent = incoming.CloudConsent
	current.Streaming = incoming.Streaming
	current.CondensedRAG = incoming.CondensedRAG
	current.AutoEnrich = incoming.AutoEnrich

	modelChanged := incoming.Model != "" && incoming.Model != current.Model

	if err := s.storage.SaveAgentSettings(current); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// Auto-bootstrap : si le modèle a changé et qu'aucun prompt n'existe encore,
	// on lance le bootstrap en arrière-plan — la réponse settings n'attend pas.
	if modelChanged {
		go s.autoBootstrap(current)
	}

	c.JSON(http.StatusOK, current)
}

// POST /api/agent/settings/adjust — modification restreinte (agent)
//
// Geppetto ne peut modifier que les champs AgentWritable.
// HumanOnly (Provider, CloudConsent, EndpointURL, SystemPromptOverride,
// NCtx, NGPULayers, NThreads, Seed) sont ignorés silencieusement.
func (s *Server) agentAdjustSettings(c *gin.Context) {
	var req models.AgentAdjustRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	current, err := s.storage.LoadAgentSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	changed := current.Apply(req)

	if err := s.storage.SaveAgentSettings(current); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"settings": current,
		"changed":  changed,
		"reason":   req.Reason,
	})
}

// GET /api/agent/settings/profiles
func (s *Server) listProfiles(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"profiles": models.BuiltinProfiles,
	})
}

// POST /api/agent/settings/reset
func (s *Server) resetSettings(c *gin.Context) {
	defaults := models.DefaultSettings()
	if err := s.storage.SaveAgentSettings(defaults); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, defaults)
}

// GET /api/agent/settings/context-layers
func (s *Server) getContextLayers(c *gin.Context) {
	settings, err := s.storage.LoadAgentSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, settings.ContextLayers)
}

// PUT /api/agent/settings/context-layers
func (s *Server) putContextLayers(c *gin.Context) {
	settings, err := s.storage.LoadAgentSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var incoming models.ContextLayerConfig
	if err := c.ShouldBindJSON(&incoming); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Valider les ratios — doivent être 7 floats
	if len(incoming.Ratios) != 7 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "exactly 7 ratios required"})
		return
	}

	// Valider les seuils — ordre logique
	if incoming.MarkedFrom >= incoming.BoundedFrom {
		c.JSON(http.StatusBadRequest, gin.H{"error": "marked_from must be < bounded_from"})
		return
	}
	if incoming.BoundedFrom > 7 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bounded_from must be <= 7"})
		return
	}
	if incoming.MarkedFrom < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "marked_from must be >= 0"})
		return
	}

	settings.ContextLayers = incoming

	if err := s.storage.SaveAgentSettings(settings); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, settings.ContextLayers)
}
