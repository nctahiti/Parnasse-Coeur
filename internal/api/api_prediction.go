package api

// ============================================================================
// api_prediction.go — LA GRAINE DE LA PRÉDICTION (la cerise)
//
// POST /api/prediction/proposer
//
//	→ { note_id, candidats: [ { texte, provenance, confiance, rang,
//	     source, note } ], moteur { familles, mode } }
//
// Le contrat est posé dans models/prediction.go : quatre familles TYPÉES dès
// la naissance (glossaire · rag · fil · capture). À la naissance, seule la
// famille GLOSSAIRE est branchée — les éléments déjà validés, les paires
// ratifiées par la main. Les trois autres familles répondent « non branchée »
// honnêtement : le moteur le dit, il ne ment pas.
//
// Les invariants du correcteur valent ici : LECTURE SEULE (proposer n'écrit
// rien — le commit du texte sélectionné est le métier du Miroir) · AUCUNE
// INVENTION (liste fermée) · HORS LIGNE (le glossaire ne demande aucun
// modèle).
// ============================================================================

import (
	"net/http"
	"sort"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/correcteur"
	"github.com/nicol/parnasse-backend/internal/models"
)

// leGlossaire — la table des paires ratifiées. Nulle = le glossaire n'est pas
// monté (aucune paire : la famille se dit non branchée, sans mentir).
var leGlossaire *correcteur.Glossaire

// SetGlossaire — branche le glossaire et sa maison (le fichier où la table
// se couche). Appelé par le montage (cmd/main.go), jamais par les routes :
// les routes ne se connaissent pas de fichier.
func SetGlossaire(g *correcteur.Glossaire, chemin string) {
	leGlossaire = g
	leGlossaireChemin = chemin
}

const (
	predictionTopKDefaut = 5
	predictionTopKMax    = 20
)

// registerPredictionRoutes enregistre la route. Appelé depuis server.go.
func (s *Server) registerPredictionRoutes() {
	s.router.POST("/api/prediction/proposer", s.predictionProposer)
}

// ── POST /api/prediction/proposer ──────────────────────────────────────────

func (s *Server) predictionProposer(c *gin.Context) {
	var req models.PredireRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "requête invalide : " + err.Error()})
		return
	}
	topK := req.TopK
	if topK <= 0 {
		topK = predictionTopKDefaut
	}
	if topK > predictionTopKMax {
		topK = predictionTopKMax
	}

	// Le contexte : celui qu'on donne, sinon celui de la note (le Cœur est la
	// source du texte ; le Miroir restera la source de l'encre).
	contexte := req.Contexte
	if contexte == "" && req.BlockID != "" && req.NoteID != "" {
		contexte = s.contexteDeLaNote(req.BlockID, req.NoteID)
	}

	// Les familles, honnêtement nommées : glossaire branché si la table est
	// montée ; les trois autres attendent leur branchement.
	familles := map[string]bool{
		"glossaire": leGlossaire != nil,
		"rag":       false,
		"fil":       false,
		"capture":   false,
	}

	candidats := []models.PredictionCandidat{}
	if leGlossaire != nil && strings.TrimSpace(contexte) != "" {
		// LA FAMILLE GLOSSAIRE — les éléments déjà validés : chaque mot du
		// contexte qui est une forme lue connue d'une paire ratifiée fait
		// monter le mot de la main, confiance pleine (la main a parlé).
		// CÔTÉ IME, LA SOURCE EST LE TEXTE : pas de clé phonétique, pas de
		// coffre, pas de distance — la route découpe pour elle-même, en
		// gardant les élisions (l'une reste l'une), et compare du texte à
		// du texte. Le déchiffrage de l'encre est le métier du Parnasse,
		// jamais celui du tiroir.
		vus := map[string]bool{}
		formes := []string{}
		for _, m := range strings.FieldsFunc(contexte, func(r rune) bool {
			return !unicode.IsLetter(r) && r != '\''
		}) {
			if len([]rune(m)) > 1 {
				formes = append(formes, m)
			}
		}
		for _, forme := range formes {
			p, ok := leGlossaire.EcritDe(forme)
			if !ok {
				continue
			}
			cle := correcteur.SansAccents(strings.ToLower(p.Ecrit))
			if vus[cle] {
				continue
			}
			vus[cle] = true
			candidats = append(candidats, models.PredictionCandidat{
				Texte:      p.Ecrit,
				Provenance: "glossaire",
				Confiance:  1.0,
				Source:     forme,
				Note:       p.Note,
			})
		}
	}

	// La coupe : la plus forte confiance d'abord (stable : l'ordre de la
	// matière départage les égales).
	sort.SliceStable(candidats, func(a, b int) bool { return candidats[a].Confiance > candidats[b].Confiance })
	for i := range candidats {
		candidats[i].Rang = i + 1
	}
	if len(candidats) > topK {
		candidats = candidats[:topK]
	}

	c.JSON(http.StatusOK, models.PredictionResponse{
		NoteID:    req.NoteID,
		Candidats: candidats,
		Moteur: models.PredictionMoteur{
			Familles: familles,
			Mode:     predictionMode(familles),
		},
	})
}

// predictionMode — le nom honnête du moteur : les familles branchées, ou le
// silence nommé.
func predictionMode(familles map[string]bool) string {
	var branchees []string
	for _, f := range []string{"glossaire", "rag", "fil", "capture"} {
		if familles[f] {
			branchees = append(branchees, f)
		}
	}
	if len(branchees) == 0 {
		return "muet"
	}
	return strings.Join(branchees, "+")
}
