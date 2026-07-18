package api

// api_reorder.go — Réorganisation par glisser-déposer
//
// PATCH /api/libraries/:library_id/etageres/reorder
//   body: {"ids": ["id1","id2","id3"...]}  — ordre désiré des étagères
//
// PATCH /api/libraries/:library_id/etageres/:etagere_id/blocs/reorder
//   body: {"ids": ["id1","id2","id3"...]}  — ordre désiré des blocs

import (
	"time"

	"github.com/gin-gonic/gin"
)

type ReorderRequest struct {
	IDs []string `json:"ids"`
}

// reorderEtageres — PATCH /api/libraries/:library_id/etageres/reorder
func (s *Server) reorderEtageres(c *gin.Context) {
	libraryID := c.Param("library_id")
	var req ReorderRequest
	if err := c.BindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(400, gin.H{"error": "ids requis"})
		return
	}

	etageres, err := s.storage.ListEtageres(libraryID)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	// Indexer par ID
	byID := make(map[string]int)
	for i, id := range req.IDs {
		byID[id] = i
	}

	for _, et := range etageres {
		if newOrder, ok := byID[et.ID]; ok {
			et.Order = newOrder
			et.UpdatedDate = time.Now()
			if err := s.storage.SaveEtagereMetadata(et); err != nil {
				c.JSON(500, gin.H{"error": err.Error()})
				return
			}
		}
	}

	c.JSON(200, gin.H{"ok": true, "reordered": len(req.IDs)})
}

// reorderBlocs — PATCH /api/libraries/:library_id/etageres/:etagere_id/blocs/reorder
func (s *Server) reorderBlocs(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	var req ReorderRequest
	if err := c.BindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(400, gin.H{"error": "ids requis"})
		return
	}

	blocs, err := s.storage.ListBlocs(libraryID, etagereID)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	byID := make(map[string]int)
	for i, id := range req.IDs {
		byID[id] = i
	}

	for _, bl := range blocs {
		if newOrder, ok := byID[bl.ID]; ok {
			bl.Order = newOrder
			bl.UpdatedDate = time.Now()
			if err := s.storage.SaveBlocMetadata(libraryID, bl); err != nil {
				c.JSON(500, gin.H{"error": err.Error()})
				return
			}
		}
	}

	c.JSON(200, gin.H{"ok": true, "reordered": len(req.IDs)})
}
