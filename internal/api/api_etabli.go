package api

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
)

// ── Routes ────────────────────────────────────────────────────────────────────

func (s *Server) registerEtabliRoutes() {
	s.router.GET("/api/agent/etabli", s.getEtabli)
	s.router.GET("/api/agent/etabli/:etagere", s.getEtabliShelf)
	s.router.DELETE("/api/agent/etabli/:etagere/:note", s.deleteEtabliNote)
}

// ── Helpers ──────────────────────────────────────────────────────────────────

// resolveShelf normalise le nom d'étagère (accepte avec ou sans __).
func (s *Server) resolveShelf(name string) string {
	if name == "" {
		return ""
	}
	if s.etabli == nil {
		return ""
	}
	if id := s.etabli.ShelfID(name); id != "" {
		return name // déjà canonique
	}
	prefixed := "__" + name + "__"
	if id := s.etabli.ShelfID(prefixed); id != "" {
		return prefixed
	}
	return ""
}

// ── Handlers ──────────────────────────────────────────────────────────────────

// GET /api/agent/etabli — état complet de l'Établi (résumé pour Flutter)
func (s *Server) getEtabli(c *gin.Context) {
	if s.etabli == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Établi non initialisé"})
		return
	}

	état, err := s.etabli.État()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, état)
}

// GET /api/agent/etabli/:etagere — contenu d'une étagère (notes)
func (s *Server) getEtabliShelf(c *gin.Context) {
	if s.etabli == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Établi non initialisé"})
		return
	}

	etagere := s.resolveShelf(c.Param("etagere"))
	if etagere == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "étagère inconnue: " + c.Param("etagere")})
		return
	}

	notes, err := s.etabli.Lire(etagere, "")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"etagere": etagere,
		"notes":   notes,
	})
}

// DELETE /api/agent/etabli/:etagere/:note — supprime une note de l'Établi
func (s *Server) deleteEtabliNote(c *gin.Context) {
	if s.etabli == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Établi non initialisé"})
		return
	}

	etagere := s.resolveShelf(c.Param("etagere"))
	noteID := c.Param("note")
	if etagere == "" || noteID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "étagère et note requis"})
		return
	}

	// Trouver le bloc contenant la note
	notes, err := s.etabli.Lire(etagere, "")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var blocID string
	for _, n := range notes {
		if n.ID == noteID {
			blocID = n.BlocID
			break
		}
	}
	if blocID == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "note introuvable"})
		return
	}

	shelfID := s.etabli.ShelfID(etagere)
	libID := s.etabli.LibraryID()
	if err := s.etabli.FileStorage().DeleteNote(libID, shelfID, blocID, noteID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	log.Printf("[API Établi] Note supprimée: %s/%s", etagere, noteID[:8])
	c.JSON(http.StatusOK, gin.H{"status": "ok", "note": noteID})
}

func init() {
	log.Println("[ÉTABLI] Routes API registered")
}
