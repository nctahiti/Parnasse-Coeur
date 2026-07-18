// api_serre.go — API REST pour la Serre du Jardinier
//
// Endpoints exposés sur le Cœur (port 8008) :
//   GET  /api/serre/stats       — résumé de la Serre
//   GET  /api/serre/traces      — lister les traces déposées
//   POST /api/serre/resonance   — tester une résonance manuellement
//
// La Serre elle-même est une bibliothèque standard — ses notes sont
// accessibles via /api/libraries/serre-calliope-jardinier/...

package api

import (
	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/agent"
)

func (s *Server) registerSerreRoutes() {
	s.router.GET("/api/serre/stats", s.serreStats)
	s.router.GET("/api/serre/traces", s.serreTraces)
	s.router.POST("/api/serre/resonance", s.serreTestResonance)
}

// ── GET /api/serre/stats — résumé de la Serre ──

func (s *Server) serreStats(c *gin.Context) {
	j := s.jardinier
	if j == nil {
		c.JSON(503, gin.H{"error": "Jardinier non initialisé"})
		return
	}

	libID := j.SerreLibraryID()
	etID := j.SerreEtagereID()
	blID := j.SerreIdeesBlocID()

	// Compter les traces
	notes, _ := s.storage.ListNotes(libID, etID, blID)

	c.JSON(200, gin.H{
		"library_id":    libID,
		"etagere_id":    etID,
		"idees_bloc_id": blID,
		"traces_count":  len(notes),
		"enabled":       true,
		"description":   "La Serre du Jardinier — les récoltes de résonance sémantique",
	})
}

// ── GET /api/serre/traces — lister les traces ──

func (s *Server) serreTraces(c *gin.Context) {
	j := s.jardinier
	if j == nil {
		c.JSON(503, gin.H{"error": "Jardinier non initialisé"})
		return
	}

	notes, err := s.storage.ListNotes(j.SerreLibraryID(), j.SerreEtagereID(), j.SerreIdeesBlocID())
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	// Inverser pour avoir les plus récentes en premier
	for i, j := 0, len(notes)-1; i < j; i, j = i+1, j-1 {
		notes[i], notes[j] = notes[j], notes[i]
	}

	c.JSON(200, gin.H{
		"count":  len(notes),
		"traces": notes,
	})
}

// ── POST /api/serre/resonance — tester une résonance manuellement ──

type serreResonanceReq struct {
	Query    string  `json:"query" binding:"required"`
	Gravity  float64 `json:"gravity"`
	TopK     int     `json:"top_k"`
}

func (s *Server) serreTestResonance(c *gin.Context) {
	var req serreResonanceReq
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "query requis"})
		return
	}
	if req.Gravity <= 0 {
		req.Gravity = 0.0
	}
	if req.TopK <= 0 || req.TopK > 20 {
		req.TopK = 5
	}

	results, err := agent.SearchResonance(req.Query, req.Gravity, req.TopK)
	if err != nil {
		c.JSON(502, gin.H{"error": err.Error()})
		return
	}

	c.JSON(200, gin.H{
		"query":   req.Query,
		"gravity": req.Gravity,
		"results": results,
		"count":   len(results),
	})
}
