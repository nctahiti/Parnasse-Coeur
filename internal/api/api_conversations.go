package api

// api_conversations.go — Persistance des conversations Geppetto
//
// GET  /api/agent/conversation/:context_key          → charger l'historique
// POST /api/agent/conversation/:context_key          → sauvegarder l'historique
//
// context_key = clé stable côté Flutter, ex: "lib_{libId}_note_{noteId}"
// Le library_id est passé en query param ou header X-Library-ID.

import (
	"fmt"
	"log"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/storage"
)

// getConversation — GET /api/agent/conversation/:context_key
// Paramètres optionnels :
//   ?library_id=...  — bibliothèque cible
//   ?limit=N         — ne retourner que les N derniers messages (défaut = tous)
func (s *Server) getConversation(c *gin.Context) {
	contextKey := c.Param("context_key")
	libraryID := c.Query("library_id")
	if libraryID == "" {
		libraryID = s.getParnasseLibraryID()
	}

	msgs, err := s.storage.LoadConversation(libraryID, contextKey)
	if err != nil {
		log.Printf("[Conv] load error key=%s: %v", contextKey, err)
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	total := len(msgs)

	// Appliquer limit si demandé
	limitStr := c.Query("limit")
	if limitStr != "" {
		var limit int
		if _, err := fmt.Sscanf(limitStr, "%d", &limit); err == nil && limit > 0 && limit < total {
			msgs = msgs[total-limit:] // garder les N derniers
		}
	}

	c.JSON(200, gin.H{
		"context_key": contextKey,
		"messages":    msgs,
		"count":       len(msgs),
		"total":       total,
		"truncated":   len(msgs) < total,
	})
}

// postConversation — POST /api/agent/conversation/:context_key
func (s *Server) postConversation(c *gin.Context) {
	contextKey := c.Param("context_key")
	libraryID := c.Query("library_id")
	if libraryID == "" {
		libraryID = s.getParnasseLibraryID()
	}

	var body struct {
		Messages []storage.ConversationMessage `json:"messages"`
	}
	if err := c.BindJSON(&body); err != nil {
		c.JSON(400, gin.H{"error": "invalid body: " + err.Error()})
		return
	}

	// ⛪ La conversation s'écrit d'un seul geste — le chat et la coche
	// peuvent coucher en même temps, la serrure les accorde.
	s.convMu.Lock()
	defer s.convMu.Unlock()
	if err := s.storage.SaveConversation(libraryID, contextKey, body.Messages); err != nil {
		log.Printf("[Conv] save error key=%s: %v", contextKey, err)
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	c.JSON(200, gin.H{"ok": true, "count": len(body.Messages)})
}

func (s *Server) registerConversationRoutes() {
	s.router.GET("/api/agent/conversation/:context_key",  s.getConversation)
	s.router.POST("/api/agent/conversation/:context_key", s.postConversation)
	s.router.GET("/api/agent/conversations",              s.listConversations)
	s.router.GET("/api/agent/memory/tags",                s.listMemoryTags)
}

// listConversations — GET /api/agent/conversations
// Liste toutes les conversations persistées (toutes libraries).
func (s *Server) listConversations(c *gin.Context) {
	libraryID := c.Query("library_id")

	type convSummary struct {
		ContextKey string `json:"context_key"`
		Count      int    `json:"count"`
	}

	var results []convSummary

	libs := []string{}
	if libraryID != "" {
		libs = append(libs, libraryID)
	} else {
		// Chercher dans toutes les libraries
		allLibs, err := s.storage.ListLibraries()
		if err == nil {
			for _, l := range allLibs {
				libs = append(libs, l.ID)
			}
		}
	}

	for _, libID := range libs {
		etagereID, err := s.storage.FindSystemShelf(libID, storage.SysTitleConversations)
		if err != nil || etagereID == "" {
			continue
		}
		tasID, err := s.storage.EnsureTas(libID, etagereID)
		if err != nil {
			continue
		}
		notes, err := s.storage.ListNotes(libID, etagereID, tasID)
		if err != nil {
			continue
		}
		for _, n := range notes {
			msgs, err := s.storage.LoadConversation(libID, n.Title)
			count := 0
			if err == nil {
				count = len(msgs)
			}
			results = append(results, convSummary{
				ContextKey: n.Title,
				Count:      count,
			})
		}
	}

	if results == nil {
		results = []convSummary{}
	}
	c.JSON(200, gin.H{"conversations": results})
}

// listMemoryTags — GET /api/agent/memory/tags
// Retourne les tags extraits des réponses Geppetto (mémoire agent).
func (s *Server) listMemoryTags(c *gin.Context) {
	mem := s.agent.GetMemory()
	tags := mem.Tags
	if tags == nil {
		tags = []models.MemoryTag{}
	}
	c.JSON(200, gin.H{"tags": tags, "count": len(tags)})
}
