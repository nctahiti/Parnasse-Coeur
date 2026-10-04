package api

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/correcteur"
	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/storage"
)

// ============================================================================
// api_correcteur.go — LA VOIX DU CORRIGÉ (le contrat, la route)
//
// POST /api/correcteur/proposer
//
//	→ { note_id, page_n, propositions: [ { groupe, label, corrige, confiance,
//	       provenance, candidats[], silence, raison } ], moteur { … } }
//
// Le contrat est posé dans models/correcteur.go (les formes ET les invariants :
// lecture seule · aucune invention · le nominal reste gravé · le silence est
// réponse · hors ligne). Ici, il n'y a QUE la route et le branchement :
//   • le MIROIR demande (les labels d'une page + leur contexte) ;
//   • le CŒUR propose — et tant que le pont n'est pas monté, il se TAIT
//     (mode « silence »), en le disant. Une voix qui n'a rien à dire doit
//     pouvoir le dire sans mentir.
//
// Le pont (clé phonétique + coffre Lexique + le re-rank) viendra se brancher
// par SetProposeur : ni la route ni la forme ne bougeront.
// ============================================================================

// seuilConfiance — en dessous, la voix se tait. Valeur provisoire : elle sera
// MESURÉE au banc (les pages du Capitaine), jamais choisie à l'aveugle.
const seuilConfiance = 0.60

// maxGroupesParPage — garde-fou de la route (une page n'a pas 5000 mots).
const maxGroupesParPage = 500

// Proposeur — la voix. Une implémentation lit les groupes et le contexte,
// et rend des propositions. Elle ne touche RIEN (invariant n°1).
type Proposeur interface {
	// Nom — pour le bloc `moteur` (ex. « pont v2 · lexique383 »).
	Nom() string
	// Mode — l'étage : « pont » (hors ligne) ou « geppetto » (l'oracle).
	// La route lit la voix, jamais un flag.
	Mode() string
	// SeuilDe — le seuil de confiance en vigueur (une seule source : la voix).
	SeuilDe() float64
	// Proposer — les propositions, dans l'ordre des groupes reçus.
	Proposer(req *models.ProposerRequest, contexte string) []models.Proposition
}

// leProposeur — la voix branchée sur la route. Nulle = le pont n'est pas monté
// (le silence, honnêtement nommé).
var leProposeur Proposeur

// leProposeurArbitre — l'étage au-dessus, facultatif : l'oracle (la voie LLM).
// La demande le nomme (« voix » : « arbitre ») ; sinon la voix montée répond.
var leProposeurArbitre Proposeur

// SetProposeur — branche la voix. Appelé par le montage du pont (cmd/main.go),
// jamais par la route : la route ne se connaît pas d'implémentation.
func SetProposeur(p Proposeur) { leProposeur = p }

// SetProposeurArbitre — branche l'étage au-dessus (l'oracle), sans défaire la
// voix montée : les puces gardent le pont, la coche appelle l'arbitre.
func SetProposeurArbitre(p Proposeur) { leProposeurArbitre = p }

// registerCorrecteurRoutes enregistre la route. Appelé depuis server.go.
func (s *Server) registerCorrecteurRoutes() {
	s.router.POST("/api/correcteur/proposer", s.correcteurProposer)
}

// ── POST /api/correcteur/proposer ───────────────────────────────────────────

func (s *Server) correcteurProposer(c *gin.Context) {
	var req models.ProposerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "requête invalide : " + err.Error()})
		return
	}
	if len(req.Groupes) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "groupes requis — il n'y a rien à proposer"})
		return
	}
	if len(req.Groupes) > maxGroupesParPage {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("trop de groupes (%d > %d)", len(req.Groupes), maxGroupesParPage)})
		return
	}

	// Le contexte : celui qu'on donne, sinon celui de la note (le Cœur est la
	// source du texte ; le Miroir reste la source de l'encre).
	contexte := req.Contexte
	if contexte == "" && req.BlockID != "" && req.NoteID != "" {
		contexte = s.contexteDeLaNote(req.BlockID, req.NoteID)
	}

	// ⛪ LA SENTINELLE DU NŒUD — la demande telle qu'elle arrive (la matière,
	// pas les comptes) : les groupes dans l'ordre de la page.
	correcteur.TracerDemande(&req)

	// La voix : celle que la demande nomme (l'arbitre — l'oracle), sinon la
	// voix montée (le pont). La route lit la demande, jamais un état global.
	voix := leProposeur
	if req.Voix == "arbitre" && leProposeurArbitre != nil {
		voix = leProposeurArbitre
	}

	// Sans voix branchée : le silence — mais un silence qui dit ce qu'il est.
	if voix == nil {
		props := make([]models.Proposition, 0, len(req.Groupes))
		for _, g := range req.Groupes {
			raison := "le pont n'est pas monté"
			if g.Label == "" {
				raison = "label vide"
			}
			props = append(props, models.Proposition{
				Groupe:  g.ID,
				Label:   g.Label,
				Silence: true,
				Raison:  raison,
			})
		}
		log.Printf("[Correcteur] proposer : %d groupes, silence (pont non monté), contexte %d car., page %s",
			len(req.Groupes), len(contexte), req.NoteID[:min(8, len(req.NoteID))])
		correcteur.TracerEtage("", seuilConfiance, "", 0, len(req.Groupes), len(contexte))
		c.JSON(http.StatusOK, models.ProposerResponse{
			NoteID:       req.NoteID,
			PageN:        req.PageN,
			Propositions: props,
			Moteur: models.MoteurEtat{
				Mode:     "silence",
				Contexte: len(contexte),
				Seuil:    seuilConfiance,
			},
		})
		return
	}

	props := voix.Proposer(&req, contexte)
	parlantes := 0
	for _, p := range props {
		if !p.Silence {
			parlantes++
		}
	}
	log.Printf("[Correcteur] proposer : %d groupes, %d propositions sur %d entrées (les silences ne sont pas des avaries), contexte %d car., voix=%s",
		len(req.Groupes), parlantes, len(props), len(contexte), voix.Nom())
	correcteur.TracerEtage(voix.Nom(), voix.SeuilDe(), arbitreDe(voix), parlantes, len(req.Groupes), len(contexte))

	// ⛪ LE FIL DE DISCUSSION — la note est une conversation entre la plume et
	// le modèle : quand la voix PARLE, l'échange rejoint le chat de la note
	// (l'organe existe déjà — la conversation Geppetto, clé lib+note). Le
	// silence ne s'écrit pas, ici comme dans la réponse.
	s.consignerEchange(&req, voix.Nom(), props, contexte)

	c.JSON(http.StatusOK, models.ProposerResponse{
		NoteID:       req.NoteID,
		PageN:        req.PageN,
		Propositions: props,
		Moteur: models.MoteurEtat{
			Mode:     voix.Mode(),
			Corpus:   "sa langue (dérivée du registre)",
			Contexte: len(contexte),
			Seuil:    voix.SeuilDe(),
			Cle:      voix.Nom(),
			Arbitre:  arbitreDe(voix),
		},
	})
}

// arbitreDe — le profil qui arbitre, si la voix en porte un (le pont n'en a
// pas : muet). L'assertion optionnelle ne connaît pas l'implémentation —
// seulement la forme.
func arbitreDe(p Proposeur) string {
	if v, ok := p.(interface{ Arbitre() string }); ok {
		return v.Arbitre()
	}
	return ""
}

// consignerEchange — ⛪ LE FIL DE DISCUSSION (04/10) : chaque note est une
// conversation entre la plume et le modèle. Quand la voix PARLE, l'échange
// rejoint le chat de la note — la conversation Geppetto existante
// (context_key = lib+note). Le silence ne s'écrit pas, ici comme dans la
// réponse. Le clic long, lui, distillera les paires ratifiées.
func (s *Server) consignerEchange(req *models.ProposerRequest, nomVoix string, props []models.Proposition, contexte string) {
	if req.BlockID == "" || req.NoteID == "" {
		return
	}
	libID, _, ok := s.findBlocLocation(req.BlockID)
	if !ok {
		return // la note est sans maison — le fil ne se couche pas
	}
	var sb strings.Builder
	parlantes := 0
	for _, p := range props {
		if p.Silence {
			continue
		}
		parlantes++
		fmt.Fprintf(&sb, "CORRIGER [%s] → %q confiance=%.2f", p.Groupe, p.Corrige, p.Confiance)
		if p.Raison != "" {
			fmt.Fprintf(&sb, " — %s", p.Raison)
		}
		sb.WriteString("\n")
	}
	if parlantes == 0 {
		return
	}
	demande := strings.TrimSpace(contexte)
	key := fmt.Sprintf("lib_%s_note_%s", libID, req.NoteID)
	now := time.Now()

	// Le chat Flutter et la coche peuvent coucher en même temps : la
	// conversation s'écrit d'un seul geste (lecture + ajout + coucher).
	s.convMu.Lock()
	defer s.convMu.Unlock()
	msgs, err := s.storage.LoadConversation(libID, key)
	if err != nil {
		log.Printf("[Correcteur] fil : lecture impossible (%v)", err)
		return
	}
	msgs = append(msgs,
		storage.ConversationMessage{Role: "user", Content: "🖋️ la plume (la coche, voix " + nomVoix + ") — la page : " + demande, Timestamp: now},
		storage.ConversationMessage{Role: "assistant", Content: "🧭 le correcteur :\n" + sb.String(), Timestamp: now},
	)
	if err := s.storage.SaveConversation(libID, key, msgs); err != nil {
		log.Printf("[Correcteur] fil : écriture impossible (%v)", err)
		return
	}
	log.Printf("[Correcteur] fil : %d paroles couchées dans la conversation de la note %.8s", parlantes, req.NoteID)
}

// contexteDeLaNote — le texte de la page, lu par l'identité (jamais par la
// position). Rend "" si la maison ou la note est inconnue — le pont saura
// proposer sans contexte plutôt que d'inventer.
func (s *Server) contexteDeLaNote(blockID, noteID string) string {
	libID, etagereID, ok := s.findBlocLocation(blockID)
	if !ok {
		return ""
	}
	notes, err := s.storage.ListNotes(libID, etagereID, blockID)
	if err != nil {
		return ""
	}
	for _, n := range notes {
		if n.ID == noteID {
			return n.Content
		}
	}
	return ""
}

// MotsDuParnasse — les mots de ses notes, dans l'ordre, note par note (une
// chaîne vide sépare deux notes : les bigrammes ne franchissent pas une page).
//
// C'est la LANGUE DU CAPITAINE, dérivée du registre : le pont la reçoit, il ne
// la possède pas. Rien n'est figé — le jour où ses notes changent, sa langue
// change (le pont, lui, la relira au prochain boot).
func (s *Server) MotsDuParnasse() []string {
	libs, err := s.storage.ListLibraries()
	if err != nil {
		log.Printf("[Correcteur] langue : bibliothèques illisibles (%v)", err)
		return nil
	}
	var mots []string
	for _, l := range libs {
		ets, err := s.storage.ListEtageres(l.ID)
		if err != nil {
			continue
		}
		for _, e := range ets {
			blocs, err := s.storage.ListBlocs(l.ID, e.ID)
			if err != nil {
				continue
			}
			for _, b := range blocs {
				notes, err := s.storage.ListNotes(l.ID, e.ID, b.ID)
				if err != nil {
					continue
				}
				for _, n := range notes {
					mots = append(mots, correcteur.Mots(n.Content)...)
					mots = append(mots, "") // frontière de page
				}
			}
		}
	}
	return mots
}
