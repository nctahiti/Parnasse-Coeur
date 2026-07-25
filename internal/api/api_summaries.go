// internal/api/api_summaries.go
// ── API de consultation des résumés par niveau ──
//
// GET /api/summaries/:library_id
// GET /api/summaries/:library_id/:etagere_id
// GET /api/summaries/:library_id/:etagere_id/:bloc_id
//
// ?debug=true → inclut les résumés sources (notes/blocs/étagères)
// qui ont alimenté le résumé du niveau demandé.
//
// Niveaux :
//   bibliothèque → résumé + étagères (avec leurs résumés)
//   étagère      → résumé + blocs (avec leurs résumés)
//   bloc         → résumé + notes (avec leurs condensed_desc)

package api

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/models"
)

func (s *Server) registerSummaryRoutes() {
	s.router.GET("/api/summaries/:library_id", s.getLibrarySummary2)
	s.router.GET("/api/summaries/:library_id/:etagere_id", s.getEtagereSummary)
	s.router.GET("/api/summaries/:library_id/:etagere_id/:bloc_id", s.getBlocSummary)
}

// ── Structures de réponse ──────────────────────────────────────────────────

type NoteSummaryItem struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Tags          []string `json:"tags,omitempty"`
	CondensedDesc string   `json:"condensed_desc,omitempty"`
}

type BlocSummaryItem struct {
	ID      string            `json:"id"`
	Title   string            `json:"title"`
	Tags    []string          `json:"tags,omitempty"`
	Summary string            `json:"summary,omitempty"`
	Notes   []NoteSummaryItem `json:"notes,omitempty"` // debug only
}

type EtagereSummaryItem struct {
	ID      string            `json:"id"`
	Title   string            `json:"title"`
	Tags    []string          `json:"tags,omitempty"`
	Summary string            `json:"summary,omitempty"`
	Blocs   []BlocSummaryItem `json:"blocs,omitempty"` // debug only
}

type LibrarySummaryResponse struct {
	ID       string               `json:"id"`
	Name     string               `json:"name"`
	Tags     []string             `json:"tags,omitempty"`
	Summary  string               `json:"summary,omitempty"`
	Etageres []EtagereSummaryItem `json:"etageres,omitempty"`
}

// ── Handlers ───────────────────────────────────────────────────────────────

// GET /api/summaries/:library_id
func (s *Server) getLibrarySummary2(c *gin.Context) {
	libraryID := c.Param("library_id")
	debug := c.Query("debug") == "true"

	lib, err := s.storage.LoadLibraryMetadata(libraryID)
	if err != nil {
		c.JSON(404, gin.H{"error": "library not found"})
		return
	}

	resp := LibrarySummaryResponse{
		ID:      lib.ID,
		Name:    lib.Name,
		Tags:    lib.Tags,
		Summary: lib.Summary,
	}

	if debug {
		etageres, _ := s.storage.ListEtageres(libraryID)
		for _, et := range etageres {
			item := EtagereSummaryItem{
				ID:      et.ID,
				Title:   et.Title,
				Tags:    et.Tags,
				Summary: et.Summary,
			}
			// Niveau bloc en debug
			blocs, _ := s.storage.ListBlocs(libraryID, et.ID)
			for _, bl := range blocs {
				bitem := BlocSummaryItem{
					ID:      bl.ID,
					Title:   bl.Title,
					Tags:    bl.Tags,
					Summary: bl.Summary,
				}
				// Niveau note en debug
				notes, _ := s.storage.ListNotes(libraryID, et.ID, bl.ID)
				for _, n := range notes {
					cd := condensedDescStr(n)
					if cd != "" || len(n.Tags) > 0 {
						bitem.Notes = append(bitem.Notes, NoteSummaryItem{
							ID:            n.ID,
							Title:         n.Title,
							Tags:          n.Tags,
							CondensedDesc: cd,
						})
					}
				}
				item.Blocs = append(item.Blocs, bitem)
			}
			resp.Etageres = append(resp.Etageres, item)
		}
	}

	c.JSON(200, resp)
}

// GET /api/summaries/:library_id/:etagere_id
func (s *Server) getEtagereSummary(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	debug := c.Query("debug") == "true"

	et, err := s.storage.LoadEtagereMetadata(libraryID, etagereID)
	if err != nil {
		c.JSON(404, gin.H{"error": "etagere not found"})
		return
	}

	resp := EtagereSummaryItem{
		ID:      et.ID,
		Title:   et.Title,
		Tags:    et.Tags,
		Summary: et.Summary,
	}

	if debug {
		blocs, _ := s.storage.ListBlocs(libraryID, etagereID)
		for _, bl := range blocs {
			bitem := BlocSummaryItem{
				ID:      bl.ID,
				Title:   bl.Title,
				Tags:    bl.Tags,
				Summary: bl.Summary,
			}
			notes, _ := s.storage.ListNotes(libraryID, etagereID, bl.ID)
			for _, n := range notes {
				cd := condensedDescStr(n)
				if cd != "" || len(n.Tags) > 0 {
					bitem.Notes = append(bitem.Notes, NoteSummaryItem{
						ID:            n.ID,
						Title:         n.Title,
						Tags:          n.Tags,
						CondensedDesc: cd,
					})
				}
			}
			resp.Blocs = append(resp.Blocs, bitem)
		}
	}

	c.JSON(200, resp)
}

// GET /api/summaries/:library_id/:etagere_id/:bloc_id
func (s *Server) getBlocSummary(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	debug := c.Query("debug") == "true"

	bl, err := s.storage.LoadBlocMetadata(libraryID, etagereID, blocID)
	if err != nil {
		c.JSON(404, gin.H{"error": "bloc not found"})
		return
	}

	resp := BlocSummaryItem{
		ID:      bl.ID,
		Title:   bl.Title,
		Tags:    bl.Tags,
		Summary: bl.Summary,
	}

	notes, _ := s.storage.ListNotes(libraryID, etagereID, blocID)
	for _, n := range notes {
		cd := condensedDescStr(n)
		if cd != "" || len(n.Tags) > 0 || debug {
			resp.Notes = append(resp.Notes, NoteSummaryItem{
				ID:            n.ID,
				Title:         n.Title,
				Tags:          n.Tags,
				CondensedDesc: cd,
			})
		}
	}

	c.JSON(200, resp)
}

// ── Helpers ────────────────────────────────────────────────────────────────

// condensedDescStr extrait le condensed_desc des métadonnées d'une note.
func condensedDescStr(n models.Note) string {
	if n.Metadata == nil {
		return ""
	}
	// Chercher condensed_desc (Jardinier) ou condensed (Enricher)
	if cd, ok := n.Metadata["condensed_desc"].(string); ok && strings.TrimSpace(cd) != "" {
		return cd
	}
	if cd, ok := n.Metadata["condensed"].(string); ok && strings.TrimSpace(cd) != "" {
		return cd
	}
	return ""
}
