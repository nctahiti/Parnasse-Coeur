package api

// ============================================================================
// api_enrich.go — Enrichissement sémantique bottom-up
//
// POST /api/agent/enrich          → lance l'enrichissement (bloquant, JSON)
// POST /api/agent/enrich/stream   → SSE, progress en temps réel
//
// Stratégie : Note → Bloc → Étagère
// Chaque strate hérite et agrège la sémantique de la strate inférieure.
// ============================================================================

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/agent"
)

func (s *Server) registerEnrichRoutes() {
	s.router.POST("/api/agent/enrich",        s.postEnrich)
	s.router.POST("/api/agent/enrich/stream", s.postEnrichStream)
	s.router.GET("/api/enrich/config",        s.enrichGetConfig)
	s.router.POST("/api/enrich/config",       s.enrichSetConfig)
	s.router.POST("/api/enrich/trigger",      s.enrichTrigger)
}

// POST /api/agent/enrich — bloquant, retourne le résultat final en JSON
func (s *Server) postEnrich(c *gin.Context) {
	libID := c.Query("library_id")
	// Fallback sur le body JSON si pas dans la query string
	if libID == "" {
		var body struct {
			LibraryID string `json:"library_id"`
		}
		if err := c.ShouldBindJSON(&body); err == nil && body.LibraryID != "" {
			libID = body.LibraryID
		}
	}
	if libID == "" {
		libID = s.firstUserLibrary()
	}
	if libID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "library_id requis"})
		return
	}

	// Utiliser les settings du Jardinier (local Ollama), pas ceux de Geppetto (cloud).
	// Le provider du Jardinier a besoin de l'URL Ollama pour fonctionner.
	jardSettings := s.jardinier.Settings()
	jardSettings.Temperature = 0.2
	jardSettings.MaxTokens = 200
	jardProvider := s.jardinier.GetProvider()
	enricher := agent.NewEnricher(s.storage, s.indexer, jardProvider)
	enricher.SetFormatParser(s.jardinier.FormatParser())
	prog := enricher.Enrich(libID, jardSettings, nil)
	c.JSON(http.StatusOK, prog)
}

// POST /api/agent/enrich/stream — SSE, progress en temps réel
func (s *Server) postEnrichStream(c *gin.Context) {
	libID := c.Query("library_id")
	// Fallback sur le body JSON si pas dans la query string
	if libID == "" {
		var body struct {
			LibraryID string `json:"library_id"`
		}
		if err := c.ShouldBindJSON(&body); err == nil && body.LibraryID != "" {
			libID = body.LibraryID
		}
	}
	if libID == "" {
		libID = s.firstUserLibrary()
	}
	if libID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "library_id requis"})
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "streaming non supporté"})
		return
	}

	// Utiliser les settings du Jardinier (local Ollama), pas ceux de Geppetto (cloud).
	// Le provider du Jardinier a besoin de l'URL Ollama pour fonctionner.
	jardSettings := s.jardinier.Settings()
	jardSettings.Temperature = 0.2
	jardSettings.MaxTokens = 200
	jardProvider := s.jardinier.GetProvider()
	enricher := agent.NewEnricher(s.storage, s.indexer, jardProvider)

	enricher.Enrich(libID, jardSettings, func(prog agent.EnrichProgress) {
		data, _ := json.Marshal(prog)
		fmt.Fprintf(c.Writer, "data: %s\n\n", data)
		flusher.Flush()
	})
}

// firstUserLibrary retourne la première library utilisateur (non-agent).
func (s *Server) firstUserLibrary() string {
	libs, err := s.storage.ListLibraries()
	if err != nil {
		return ""
	}
	for _, l := range libs {
		if l.Owner != "agent" {
			return l.ID
		}
	}
	return ""
}

// ── Endpoints enrich/config (pour la page Jardinier Flutter) ─────────────

// enrichGetConfig retourne la configuration d'enrichissement
// (auto_enrich, enrich_timer_minutes), extraite des AgentSettings.
// GET /api/enrich/config
func (s *Server) enrichGetConfig(c *gin.Context) {
	settings, err := s.storage.LoadAgentSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"auto_enrich":          settings.AutoEnrich,
		"enrich_timer_minutes": settings.EnrichTimerMinutes,
	})
}

// enrichSetConfig met à jour la configuration d'enrichissement
// (auto_enrich, enrich_timer_minutes) dans les AgentSettings.
// POST /api/enrich/config
func (s *Server) enrichSetConfig(c *gin.Context) {
	var incoming struct {
		AutoEnrich         *bool `json:"auto_enrich"`
		EnrichTimerMinutes *int  `json:"enrich_timer_minutes"`
	}
	if err := c.ShouldBindJSON(&incoming); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	settings, err := s.storage.LoadAgentSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if incoming.AutoEnrich != nil {
		settings.AutoEnrich = *incoming.AutoEnrich
	}
	if incoming.EnrichTimerMinutes != nil {
		settings.EnrichTimerMinutes = *incoming.EnrichTimerMinutes
	}
	if err := s.storage.SaveAgentSettings(settings); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"auto_enrich":          settings.AutoEnrich,
		"enrich_timer_minutes": settings.EnrichTimerMinutes,
	})
}

// enrichTrigger déclenche l'enrichissement — alias vers /api/agent/enrich.
// POST /api/enrich/trigger
func (s *Server) enrichTrigger(c *gin.Context) {
	s.postEnrich(c)
}
