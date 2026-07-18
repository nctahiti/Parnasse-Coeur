package api

import (
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/models"
)

// NoteFlat : note avec sa localisation hiérarchique complète
type NoteFlat struct {
	models.Note
	LibraryID  string `json:"library_id"`
	EtagereID  string `json:"etagere_id"`
	EtagereTitle string `json:"etagere_title"`
	BlocTitle  string `json:"bloc_title"`
}

// getAllNotesFlat — GET /api/libraries/:library_id/all-notes
// Retourne toutes les notes en un seul appel (résout le N+1)
// Paramètres optionnels : ?limit=100&offset=0
func (s *Server) getAllNotesFlat(c *gin.Context) {
	libraryID := c.Param("library_id")
	limit := 100
	offset := 0
	if l := c.Query("limit"); l != "" {
		if n, err := parseInt(l); err == nil && n > 0 {
			limit = n
		}
	}
	if o := c.Query("offset"); o != "" {
		if n, err := parseInt(o); err == nil && n >= 0 {
			offset = n
		}
	}

	etageres, err := s.storage.ListEtageres(libraryID)
	if err != nil {
		respondError(c, 404, "Library not found")
		return
	}

	var all []NoteFlat
	for _, etagere := range etageres {
		blocs, _ := s.storage.ListBlocs(libraryID, etagere.ID)
		for _, bloc := range blocs {
			notes, _ := s.storage.ListNotes(libraryID, etagere.ID, bloc.ID)
			for _, note := range notes {
				all = append(all, NoteFlat{
					Note:         note,
					LibraryID:    libraryID,
					EtagereID:    etagere.ID,
					EtagereTitle: etagere.Title,
					BlocTitle:    bloc.Title,
				})
			}
		}
	}

	total := len(all)
	// Pagination
	if offset >= total {
		c.JSON(200, gin.H{"total": total, "offset": offset, "limit": limit, "notes": []NoteFlat{}})
		return
	}
	end := offset + limit
	if end > total {
		end = total
	}

	c.JSON(200, gin.H{
		"total":  total,
		"offset": offset,
		"limit":  limit,
		"notes":  all[offset:end],
	})
}

func parseInt(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(s, "%d", &n)
	return n, err
}
