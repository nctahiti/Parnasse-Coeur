package api

// ============================================================================
// api_constellation.go — la constellation d'une note (le premier vivant du graphe)
//
// GET /api/constellation/:note_id?bloc_id=&top_k=&voisins_temps=
//
// La projection lisible d'une note et de ses voisins — jamais le graphe global.
// Trois axes d'arêtes, chacun nourri par un organe existant :
//   - fil   : la note précédente/suivante du bloc (l'écriture est un fil) ;
//   - temps : les notes nées dans la même rafale (Chronos, ±10 min) ;
//   - sens  : les voisins par embedding (Pénélope, via ragSimilar).
// La correction (la coche/la cerise) viendra se greffer comme famille d'arêtes
// quand le registre écrira — le contrat est typé dès la naissance.
//
// Règles du graphe : arêtes typées à poids, permissif, identité jamais position.
// ============================================================================

import (
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/rag"
)

// ── Les formes de la projection ────────────────────────────────────────────

// ConstellationNoeud — un nœud lisible : l'identité, la maison, la matière légère.
type ConstellationNoeud struct {
	NoteID      string `json:"note_id"`
	Title       string `json:"title"`
	PageNumber  int    `json:"page_number"`
	CreatedDate int64  `json:"created_date"` // UnixMilli — Chronos
	UpdatedDate int64  `json:"updated_date"`
	Source      string `json:"source"` // none | image | pdf | html
	Capture     string `json:"capture,omitempty"`
	Preview     string `json:"preview,omitempty"` // les premiers mots
	BlocID      string `json:"bloc_id"`
	EtagereID   string `json:"etagere_id,omitempty"`
	LibraryID   string `json:"library_id,omitempty"`
	DansBloc    bool   `json:"dans_bloc"` // le voisin est-il déjà un nœud du bloc ?
}

// ConstellationArete — une arête typée à poids, du centre vers un voisin.
type ConstellationArete struct {
	Type  string  `json:"type"`  // fil | temps | sens
	De    string  `json:"de"`    // note_id du centre
	Vers  string  `json:"vers"`  // note_id du voisin
	Poids float64 `json:"poids"` // 0..1
	Sens  string  `json:"sens,omitempty"` // fil : precedente | suivante
}

type constellationResponse struct {
	Centre  ConstellationNoeud   `json:"centre"`
	Noeuds  []ConstellationNoeud `json:"noeuds"`
	Voisins []ConstellationNoeud `json:"voisins"`
	Aretes  []ConstellationArete `json:"aretes"`
}

// ── Route ───────────────────────────────────────────────────────────────────

func (s *Server) registerConstellationRoutes() {
	s.router.GET("/api/constellation/:note_id", s.constellation)
}

const (
	constellationFenetreRafale = 10 * time.Minute
	constellationPreviewRunes  = 80
)

func (s *Server) constellation(c *gin.Context) {
	noteID := c.Param("note_id")
	if noteID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "note_id requis"})
		return
	}
	topK := parseTopK(c, "top_k", 5, 20)
	tempsMax := parseTopK(c, "voisins_temps", 3, 10)

	// ═══ Résolution par IDENTITÉ : la maison de la note ═══
	libID, etagereID, blocID, centre, ok := s.findNoteLocation(noteID, c.Query("bloc_id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "note introuvable"})
		return
	}

	notes, err := s.storage.ListNotes(libID, etagereID, blocID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("liste notes: %v", err)})
		return
	}

	// ── Les nœuds du bloc (la berge locale, dans l'ordre du fil) ──
	noeuds := make([]ConstellationNoeud, 0, len(notes))
	posCentre := -1
	for i, n := range notes {
		noeuds = append(noeuds, noeudDepuisNote(n, libID, etagereID, true))
		if n.ID == noteID {
			posCentre = i
		}
	}

	resp := constellationResponse{
		Centre:  noeudDepuisNote(centre, libID, etagereID, true),
		Noeuds:  noeuds,
		Voisins: []ConstellationNoeud{},
		Aretes:  []ConstellationArete{},
	}

	// ── Arêtes fil : la précédente et la suivante (par identité) ──
	if posCentre >= 0 {
		if posCentre > 0 {
			prev := notes[posCentre-1]
			resp.Aretes = append(resp.Aretes, ConstellationArete{
				Type: "fil", De: noteID, Vers: prev.ID, Poids: 1.0, Sens: "precedente",
			})
		}
		if posCentre < len(notes)-1 {
			next := notes[posCentre+1]
			resp.Aretes = append(resp.Aretes, ConstellationArete{
				Type: "fil", De: noteID, Vers: next.ID, Poids: 1.0, Sens: "suivante",
			})
		}
	}

	// ── Arêtes temps : la rafale (±10 min), hors fil immédiat ──
	type proche struct {
		note  models.Note
		delta time.Duration
	}
	var proches []proche
	for _, n := range notes {
		if n.ID == noteID {
			continue
		}
		// Les voisines du fil portent déjà leur arête — pas de doublon.
		if posCentre > 0 && n.ID == notes[posCentre-1].ID {
			continue
		}
		if posCentre < len(notes)-1 && n.ID == notes[posCentre+1].ID {
			continue
		}
		delta := centre.CreatedDate.Sub(n.CreatedDate)
		if delta < 0 {
			delta = -delta
		}
		// delta == 0 (la même seconde — la rafale parfaite) est le cas le
		// plus fort, pas le plus faible : poids 1.0.
		if delta <= constellationFenetreRafale {
			proches = append(proches, proche{note: n, delta: delta})
		}
	}
	sort.Slice(proches, func(i, j int) bool { return proches[i].delta < proches[j].delta })
	for i, p := range proches {
		if i >= tempsMax {
			break
		}
		poids := 1.0 - float64(p.delta)/float64(constellationFenetreRafale)
		poids = math.Round(poids*100) / 100
		resp.Aretes = append(resp.Aretes, ConstellationArete{
			Type: "temps", De: noteID, Vers: p.note.ID, Poids: poids,
		})
	}

	// ── Arêtes sens : les voisins par embedding (Pénélope) ──
	if vec := s.indexer.Index().GetVector(noteID); vec != nil {
		results := s.indexer.Index().Search(vec, topK+2, "", "")
		// Déduplication par note (une note longue = plusieurs chunks) : on
		// garde le meilleur score de chaque foyer.
		meilleur := map[string]rag.SearchResult{}
		ordre := []string{}
		for _, r := range results {
			if r.NoteID == noteID {
				continue
			}
			// ═══ LA GARDE DU FOYER (11/10/2026) ═══
			// Les vecteurs du scanner de fichiers (SourcePath posé, maison de
			// fichier) sont des résonances de recherche, pas des pages : un
			// tap dessus ne doit jamais ouvrir un tiroir. L'orbite ne porte
			// que les notes qui ont un foyer Parnasse.
			if r.SourcePath != "" || r.LibraryID == "" || r.EtagereID == "" || r.BlocID == "" {
				continue
			}
			if prev, ok := meilleur[r.NoteID]; !ok {
				meilleur[r.NoteID] = r
				ordre = append(ordre, r.NoteID)
			} else if r.Score > prev.Score {
				meilleur[r.NoteID] = r
			}
		}
		for _, id := range ordre {
			r := meilleur[id]
			poids := math.Round(float64(r.Score)*100) / 100
			if r.BlocID == blocID {
				// Déjà un nœud local — l'arête suffit.
				resp.Aretes = append(resp.Aretes, ConstellationArete{
					Type: "sens", De: noteID, Vers: r.NoteID, Poids: poids,
				})
				continue
			}
			if len(resp.Voisins) >= topK {
				break
			}
			resp.Voisins = append(resp.Voisins, ConstellationNoeud{
				NoteID:    r.NoteID,
				Title:     r.Title,
				Preview:   previewNote(r.Chunk, r.Title),
				BlocID:    r.BlocID,
				EtagereID: r.EtagereID,
				LibraryID: r.LibraryID,
				DansBloc:  false,
			})
			resp.Aretes = append(resp.Aretes, ConstellationArete{
				Type: "sens", De: noteID, Vers: r.NoteID, Poids: poids,
			})
		}
	}
	// Sans vecteur (note fraîche non indexée) : la constellation du fil et du
	// temps suffit — pas d'erreur, le graphe ne casse jamais la fenêtre.

	c.JSON(http.StatusOK, resp)
}

// ── Helpers ─────────────────────────────────────────────────────────────────

// findNoteLocation résout l'identité d'une note vers (lib, étagère, bloc).
// bloc_id en indice (le Miroir le porte toujours) ; sinon scan des maisons —
// acceptable pour la taille du Parnasse, même esprit que findBlocLocation.
func (s *Server) findNoteLocation(noteID, blocHint string) (string, string, string, models.Note, bool) {
	if blocHint != "" {
		if libID, etagereID, ok := s.findBlocLocation(blocHint); ok {
			if notes, err := s.storage.ListNotes(libID, etagereID, blocHint); err == nil {
				for _, n := range notes {
					if n.ID == noteID {
						return libID, etagereID, blocHint, n, true
					}
				}
			}
		}
		return "", "", "", models.Note{}, false
	}
	libs, err := s.storage.ListLibraries()
	if err != nil {
		return "", "", "", models.Note{}, false
	}
	for _, lib := range libs {
		ets, err := s.storage.ListEtageres(lib.ID)
		if err != nil {
			continue
		}
		for _, et := range ets {
			blocs, err := s.storage.ListBlocs(lib.ID, et.ID)
			if err != nil {
				continue
			}
			for _, bl := range blocs {
				notes, err := s.storage.ListNotes(lib.ID, et.ID, bl.ID)
				if err != nil {
					continue
				}
				for _, n := range notes {
					if n.ID == noteID {
						return lib.ID, et.ID, bl.ID, n, true
					}
				}
			}
		}
	}
	return "", "", "", models.Note{}, false
}

func noeudDepuisNote(n models.Note, libID, etagereID string, dansBloc bool) ConstellationNoeud {
	return ConstellationNoeud{
		NoteID:      n.ID,
		Title:       n.Title,
		PageNumber:  n.PageNumber,
		CreatedDate: n.CreatedDate.UnixMilli(),
		UpdatedDate: n.UpdatedDate.UnixMilli(),
		Source:      n.SourceFileType,
		Capture:     capturePath(&n),
		Preview:     previewNote(n.Content, n.Title),
		BlocID:      n.BlocID,
		EtagereID:   etagereID,
		LibraryID:   libID,
		DansBloc:    dansBloc,
	}
}

func previewNote(contenu, titre string) string {
	texte := strings.TrimSpace(contenu)
	if texte == "" {
		return truncStr(strings.TrimSpace(titre), constellationPreviewRunes)
	}
	return truncStr(texte, constellationPreviewRunes)
}

// parseTopK lit un paramètre de query entier, borné entre défaut et plafond.
func parseTopK(c *gin.Context, nom string, defaut, plafond int) int {
	v := defaut
	if _, err := fmt.Sscanf(c.Query(nom), "%d", &v); err != nil || v <= 0 {
		v = defaut
	}
	if v > plafond {
		v = plafond
	}
	return v
}
