package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// moveBlocRequest — body pour déplacer un bloc entre étagères
type moveBlocRequest struct {
	DstEtagereID string `json:"dst_etagere_id"`
}

// moveBloc — PATCH /api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/move
func (s *Server) moveBloc(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID    := c.Param("bloc_id")

	var req moveBlocRequest
	if err := c.BindJSON(&req); err != nil || req.DstEtagereID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "dst_etagere_id requis"})
		return
	}

	// Vérifier que la destination est différente
	if req.DstEtagereID == etagereID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "destination identique à la source"})
		return
	}

	// Déplacer via la storage
	if err := s.storage.MoveBloc(libraryID, etagereID, blocID, req.DstEtagereID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// Recharger le bloc déplacé pour le retour
	movedBloc, err := s.storage.LoadBlocMetadata(libraryID, req.DstEtagereID, blocID)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": true, "message": "bloc déplacé mais rechargement impossible"})
		return
	}
	movedBloc.UpdatedDate = time.Now()

	c.JSON(http.StatusOK, gin.H{"ok": true, "bloc": movedBloc})
}
