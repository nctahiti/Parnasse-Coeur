package api

// ============================================================================
// api_glossaire.go — LE GLOSSAIRE PERSONNEL (la trace qui remonte)
//
// GET  /api/glossaire          — la table (couples de lettres + paires), pour la vigie
// POST /api/glossaire/ratifier — la ratification remonte : le Miroir envoie
//                                les paires jugées (nominal → courant), le
//                                Cœur les couche dans le fichier et la table
//                                en mémoire reste à jour — la prédiction lit
//                                la paire dès le geste suivant.
//
// Le contrat de la ratification :
//   • le MIROIR demande à l'inférence un label (le nominal) ;
//   • la main juge (corrige, tient) — le geste est la sanction ;
//   • la paire ratifiée {lu: nominal, ecrit: courant} REMONTE ici.
//
// LECTURE SEULE pour tout le reste : la route ne touche ni page, ni note, ni
// V★. Elle écrit un seul bien : le fichier du glossaire (data/coffres/), la
// source de la table. Jamais deux fois la même paire.
// ============================================================================

import (
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/correcteur"
)

// leGlossaireChemin — où la table se couche (posé par le montage avec la
// table elle-même ; SetGlossaire reste la seule porte).
var leGlossaireChemin string

// ratifierRequest — les paires que la main a jugées.
type ratifierRequest struct {
	Paires []ratifierPaire `json:"paires"`
}

type ratifierPaire struct {
	Lu      string `json:"lu"`
	Ecrit   string `json:"ecrit"`
	Famille string `json:"famille,omitempty"`
	Source  string `json:"source,omitempty"`
	Note    string `json:"note,omitempty"`
}

// registerGlossaireRoutes enregistre les routes. Appelé depuis server.go.
func (s *Server) registerGlossaireRoutes() {
	s.router.GET("/api/glossaire", s.glossaireLire)
	s.router.POST("/api/glossaire/ratifier", s.glossaireRatifier)
}

// ── GET /api/glossaire ─────────────────────────────────────────────────────

func (s *Server) glossaireLire(c *gin.Context) {
	if leGlossaire == nil {
		c.JSON(http.StatusOK, gin.H{"couples": []correcteur.Couple{}, "paires": []correcteur.Paire{}, "monté": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"version": leGlossaire.Version,
		"couples": leGlossaire.Couples,
		"paires":  leGlossaire.Paires,
		"monté":   true,
	})
}

// ── POST /api/glossaire/ratifier ──────────────────────────────────────────

func (s *Server) glossaireRatifier(c *gin.Context) {
	if leGlossaire == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "le glossaire n'est pas monté — rien à ratifier"})
		return
	}
	var req ratifierRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "requête invalide : " + err.Error()})
		return
	}

	ajoutees := 0
	for _, p := range req.Paires {
		lu := strings.TrimSpace(p.Lu)
		ecrit := strings.TrimSpace(p.Ecrit)
		if lu == "" || ecrit == "" {
			continue // le silence : une paire sans matière n'entre pas
		}
		if leGlossaire.AjouterPaire(correcteur.Paire{
			Lu:      lu,
			Ecrit:   ecrit,
			Famille: p.Famille,
			Source:  p.Source,
			Note:    p.Note,
		}) {
			ajoutees++
		}
	}

	if ajoutees > 0 && leGlossaireChemin != "" {
		if err := correcteur.SauverGlossaire(leGlossaireChemin, leGlossaire); err != nil {
			log.Printf("[Glossaire] la table ne se couche pas : %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "la table ne se couche pas : " + err.Error()})
			return
		}
	}

	log.Printf("[Glossaire] ratification : %d paire(s) nouvelle(s), %d en table", ajoutees, len(leGlossaire.Paires))
	c.JSON(http.StatusOK, gin.H{"ajoutees": ajoutees, "total": len(leGlossaire.Paires)})
}
