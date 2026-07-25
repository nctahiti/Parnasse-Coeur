package api

// api_summary.go — Sommaire hiérarchique d'une bibliothèque
//
// GET /api/libraries/:library_id/summary
//
// Retourne l'arbre complet : étagères > blocs > notes (title + id + updated_date).
// Léger (~50Ko max), chargé en début de session agent pour résoudre les noms
// mentionnés dans la conversation sans traverser 8 appels API.
//
// Filtre : les étagères/blocs système (__bureau__, __miroir__...) sont inclus
// mais marqués system:true — l'agent peut les ignorer pour la navigation humaine.

import (
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/models"
)

// condensedDesc extrait le condensed_desc des métadonnées d'une note.
func condensedDesc(n models.Note) string {
	if n.Metadata == nil {
		return ""
	}
	if cd, ok := n.Metadata["condensed_desc"].(string); ok {
		return cd
	}
	return ""
}

// ── Structures ────────────────────────────────────────────────────────────────

type SummaryNote struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	UpdatedDate   time.Time `json:"updated_date"`
	HasContent    bool      `json:"has_content"`
	Tags          []string  `json:"tags,omitempty"`
	CondensedDesc string    `json:"condensed_desc,omitempty"`
}

type SummaryBloc struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	UpdatedDate time.Time     `json:"updated_date"`
	System      bool          `json:"system,omitempty"`
	Tags        []string      `json:"tags,omitempty"`
	Summary     string        `json:"summary,omitempty"`
	Notes       []SummaryNote `json:"notes"`
}

type SummaryEtagere struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	UpdatedDate time.Time     `json:"updated_date"`
	System      bool          `json:"system,omitempty"`
	Tags        []string      `json:"tags,omitempty"`
	Summary     string        `json:"summary,omitempty"`
	Blocs       []SummaryBloc `json:"blocs"`
}

type LibrarySummary struct {
	LibraryID   string           `json:"library_id"`
	LibraryName string           `json:"library_name"`
	TotalNotes  int              `json:"total_notes"`
	Tags        []string         `json:"tags,omitempty"`
	Summary     string           `json:"summary,omitempty"`
	Etageres    []SummaryEtagere `json:"etageres"`
}

// ── Handler ───────────────────────────────────────────────────────────────────

// getLibrarySummary — GET /api/libraries/:library_id/summary
func (s *Server) getLibrarySummary(c *gin.Context) {
	libraryID := c.Param("library_id")

	lib, err := s.storage.LoadLibraryMetadata(libraryID)
	if err != nil {
		c.JSON(404, gin.H{"error": "library not found"})
		return
	}

	etageres, err := s.storage.ListEtageres(libraryID)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	totalNotes := 0
	summaryEtageres := make([]SummaryEtagere, 0, len(etageres))

	for _, et := range etageres {
		isSystemEtag := strings.HasPrefix(et.Title, "__")

		blocs, _ := s.storage.ListBlocs(libraryID, et.ID)
		summaryBlocs := make([]SummaryBloc, 0, len(blocs))

		for _, bl := range blocs {
			isSystemBloc := strings.HasPrefix(bl.Title, "__")

			notes, _ := s.storage.ListNotes(libraryID, et.ID, bl.ID)
			summaryNotes := make([]SummaryNote, 0, len(notes))

			for _, n := range notes {
				summaryNotes = append(summaryNotes, SummaryNote{
					ID:            n.ID,
					Title:         n.Title,
					UpdatedDate:   n.UpdatedDate,
					HasContent:    len(n.Content) > 0,
					Tags:          n.Tags,
					CondensedDesc: condensedDesc(n),
				})
				totalNotes++
			}

			summaryBlocs = append(summaryBlocs, SummaryBloc{
				ID:          bl.ID,
				Title:       bl.Title,
				UpdatedDate: bl.UpdatedDate,
				System:      isSystemBloc,
				Tags:        bl.Tags,
				Summary:     bl.Summary,
				Notes:       summaryNotes,
			})
		}

		summaryEtageres = append(summaryEtageres, SummaryEtagere{
			ID:          et.ID,
			Title:       et.Title,
			UpdatedDate: et.UpdatedDate,
			System:      isSystemEtag,
			Tags:        et.Tags,
			Summary:     et.Summary,
			Blocs:       summaryBlocs,
		})
	}

	c.JSON(200, LibrarySummary{
		LibraryID:   libraryID,
		LibraryName: lib.Name,
		TotalNotes:  totalNotes,
		Tags:        lib.Tags,
		Summary:     lib.Summary,
		Etageres:    summaryEtageres,
	})
}
