package api

// api_prompts.go — Endpoints pour les prompts système de Geppetto
//
// GET  /api/agent/prompts           → lire les 4 prompts + mémoire
// PUT  /api/agent/prompts           → écraser tous les prompts
// PUT  /api/agent/prompts/:level    → modifier un seul niveau (note|bloc|etagere|library|memory)
// POST /api/agent/prompts/reset     → remettre les valeurs par défaut

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/agent"
	"github.com/nicol/parnasse-backend/internal/models"
)

func (s *Server) registerPromptRoutes() {
	s.router.GET("/api/agent/prompts",        s.getPrompts)
	s.router.PUT("/api/agent/prompts",        s.putPrompts)
	s.router.PUT("/api/agent/prompts/:level", s.putPromptLevel)
	s.router.POST("/api/agent/prompts/reset", s.resetPrompts)
}

func (s *Server) getPrompts(c *gin.Context) {
	p, err := s.storage.LoadAgentPrompts()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if p.Note == "" {
		p = defaultPrompts()
	}
	c.JSON(http.StatusOK, p)
}

func (s *Server) putPrompts(c *gin.Context) {
	var p models.AgentPrompts
	if err := c.ShouldBindJSON(&p); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := s.storage.SaveAgentPrompts(p); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, p)
}

func (s *Server) putPromptLevel(c *gin.Context) {
	level := c.Param("level")
	var body struct {
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	p, err := s.storage.LoadAgentPrompts()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if p.Note == "" {
		p = defaultPrompts()
	}
	switch level {
	case "note":      p.Note      = body.Content
	case "bloc":      p.Bloc      = body.Content
	case "etagere":   p.Etagere   = body.Content
	case "library":   p.Library   = body.Content
	case "memory":    p.Memory    = body.Content
	case "jardinier": p.Jardinier = body.Content
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "niveau inconnu: " + level})
		return
	}
	if err := s.storage.SaveAgentPrompts(p); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"level": level, "content": body.Content})
}

func (s *Server) resetPrompts(c *gin.Context) {
	p := defaultPrompts()
	if err := s.storage.SaveAgentPrompts(p); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, p)
}

func defaultPrompts() models.AgentPrompts {
	return models.AgentPrompts{
		Note:      agent.SystemPromptNoteV2,
		Bloc:      agent.SystemPromptBlocV2,
		Etagere:   agent.SystemPromptEtagereV2,
		Library:   agent.SystemPromptLibraryV2,
		Memory:    agent.MemoryInstructions,
		Jardinier: agent.SystemPromptJardinier,
	}
}
