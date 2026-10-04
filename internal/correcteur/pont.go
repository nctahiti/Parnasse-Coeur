package correcteur

// ============================================================================
// pont.go — LE PONT (la voix du corrigé)
//
// Il monte la clé (cle.go), le coffre (coffre.go) et le tri (tri.go) derrière
// le contrat de api_correcteur.go : le Miroir demande, le pont propose, le
// Miroir sanctionne.
//
// ⚠️ CE QU'IL NE FAIT PAS : il n'écrit rien, nulle part. Ni la page, ni la
// note, ni la V★. Proposer n'est pas corriger — le nominal ne bouge que par
// les verbes de la sentinelle (Relecture.kt), sur le geste du Capitaine.
//
// Le chargement (coffre + sa langue) se fait en goroutine au boot : tant qu'il
// n'est pas prêt, la voix se TAIT (le silence est une réponse honnête).
// ============================================================================

import (
	"log"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/nicol/parnasse-backend/internal/models"
)

// Seuil — le seuil de confiance déclaré. ⚠️ DÉCLARÉ, pas encore APPLIQUÉ : la
// voix propose dès qu'elle a un candidat ; c'est la MESURE (les puces du Miroir,
// le banc sur ses pages) qui le fixera. Le silence ne vient pour l'instant que
// de l'absence de candidat ou d'un mot déjà juste.
const Seuil = 0.60

// Pont — la voix.
type Pont struct {
	cheminCoffre string
	motsFn       func() []string

	coffre *Coffre

	mu   sync.RWMutex
	uni  map[string]int
	bi   map[paire]int
	pret atomic.Bool
}

// New — la voix, sans l'avoir encore chargée.
func New(motsFn func() []string, cheminCoffre string) *Pont {
	return &Pont{
		cheminCoffre: cheminCoffre,
		motsFn:       motsFn,
		uni:          map[string]int{},
		bi:           map[paire]int{},
	}
}

// Nom — pour le bloc `moteur` de la réponse.
func (p *Pont) Nom() string { return "pont v2 · lexique383" }

// Mode — l'étage : « pont » (la voix hors ligne).
func (p *Pont) Mode() string { return "pont" }

// SeuilDe — le seuil en vigueur (une seule source : la voix elle-même).
func (p *Pont) SeuilDe() float64 { return Seuil }

// Pret — le coffre porte-t-il ?
func (p *Pont) Pret() bool { return p.pret.Load() }

// Charger — le coffre, puis sa langue. À lancer au boot, en goroutine.
func (p *Pont) Charger() {
	// 1. le coffre
	c, err := ChargerCoffre(p.cheminCoffre)
	if err != nil {
		log.Printf("[Correcteur] le coffre ne s'ouvre pas : %v", err)
		return
	}
	p.coffre = c

	// 2. sa langue — DÉRIVÉE du registre (ses notes), jamais un extrait figé
	if p.motsFn == nil {
		log.Printf("[Correcteur] pas de source de mots — le pont proposera sans « chez lui »")
		p.pret.Store(true)
		return
	}
	mots := p.motsFn()
	uni := make(map[string]int, len(mots))
	bi := make(map[paire]int, len(mots))
	prec := ""
	for _, m := range mots {
		if m == "" { // frontière de note : les bigrammes ne la franchissent pas
			prec = ""
			continue
		}
		w := SansAccents(m)
		if len([]rune(w)) < 2 {
			continue
		}
		uni[w]++
		if prec != "" {
			bi[paire{prec, w}]++
		}
		prec = w
	}
	p.mu.Lock()
	p.uni, p.bi = uni, bi
	p.mu.Unlock()
	p.pret.Store(true)
	log.Printf("[Correcteur] la langue du Capitaine : %d formes, %d bigrammes", len(uni), len(bi))
}

// Proposer — les propositions, dans l'ordre des groupes reçus.
func (p *Pont) Proposer(req *models.ProposerRequest, contexte string) []models.Proposition {
	out := make([]models.Proposition, 0, len(req.Groupes))
	for i, g := range req.Groupes {
		out = append(out, p.proposerUn(i, req.Groupes, g))
	}
	return out
}

func (p *Pont) proposerUn(i int, groupes []models.GroupePropose, g models.GroupePropose) (prop models.Proposition) {
	prop = models.Proposition{Groupe: g.ID, Label: g.Label}

	avant, apres := "", ""
	if i > 0 {
		avant = groupes[i-1].Label
	}
	if i+1 < len(groupes) {
		apres = groupes[i+1].Label
	}
	// ⛪ MARÉE 20/09 — le sématogramme du pont : UNE ligne par mot, pour lire le
	// ranking sur la note affichée (label · clé · sommet · corrigé · confiance · raison).
	defer p.tracer(g.Label, avant, apres, &prop)

	if strings.TrimSpace(g.Label) == "" {
		prop.Silence = true
		prop.Raison = "label vide"
		return prop
	}
	// La main a parlé : le pont se tait aussi. Le courant est l'ancre — les
	// puces ne re-proposent jamais un mot que le Capitaine a déjà corrigé.
	if g.Courant != "" && g.Courant != g.Label {
		prop.Silence = true
		prop.Raison = "la main a parlé"
		return prop
	}
	if p.coffre == nil || !p.pret.Load() {
		prop.Silence = true
		prop.Raison = "le coffre n'est pas encore chargé"
		return prop
	}

	cands := p.classer(g.Label, avant, apres, 5)
	if len(cands) == 0 {
		prop.Silence = true
		prop.Raison = "rien au coffre pour ce mot"
		return prop
	}

	for k, c := range cands {
		prop.Candidats = append(prop.Candidats, models.Candidat{
			Mot:        c.mot,
			Score:      math.Round(c.score*100) / 100,
			Provenance: c.provenance,
			Rang:       k + 1,
			Frequence:  int64(c.freq),
			ChezLui:    int64(p.chezLui(c.mot)),
		})
	}

	sommet := cands[0]

	// L'APOSTROPHE : le label peut porter un préfixe (l', n', c', d', qu'…).
	// La proposition doit le PORTER AUSSI — sinon on remplacerait « n'est » par
	// « est », et « l'inocence » par « innocence » (bel orthographe, mot perdu).
	// C'est la leçon du banc que le Capitaine avait dictée : « le fix des élisions
	// garde le préfixe : l'oprob → l'opprobre ».
	prefixe, base := decouperPrefixe(g.Label)

	// Le label est-il déjà le meilleur ? Alors il n'y a rien à proposer.
	if strings.ReplaceAll(SansAccents(base), "'", "") == strings.ReplaceAll(SansAccents(sommet.mot), "'", "") {
		prop.Silence = true
		prop.Raison = "le label est déjà le meilleur"
		return prop
	}

	// L'ÉLISION SOUDÉE : quand la proposition sort de la variante DÉLIÉE (« mest » →
	// le candidat « est »), c'est que sa main a soudé la consonne élidée — la
	// proposition doit la RENDRE (« m’est », « c’est », « s’égare », « qu’il »).
	// C'est la provenance qui le dit : là se SITUE le doute.
	corrige := prefixe + sommet.mot
	if sommet.provenance == "élision" || sommet.provenance == "d1élision" {
		if ap := prefixeElision(base, sommet.mot); ap != "" {
			corrige = ap + sommet.mot
		}
	}

	prop.Corrige = corrige
	prop.Provenance = sommet.provenance
	prop.Confiance = confiance(cands)
	if prop.Confiance < Seuil {
		prop.Raison = "marge faible — à ratifier d'un œil"
	}
	return prop
}

// tracer — le sématogramme du pont : UNE ligne par mot, pour lire le ranking sur
// la note affichée. La clé phonétique, le sommet et son score, la décision.
func (p *Pont) tracer(label, avant, apres string, prop *models.Proposition) {
	if prop.Silence {
		log.Printf("[Sema] %-20s | SILENCE | %s", label, prop.Raison)
		return
	}
	if len(prop.Candidats) == 0 {
		log.Printf("[Sema] %-20s | PROPOSE « %s » (conf=%.2f) | sans candidat | %s", label, prop.Corrige, prop.Confiance, prop.Raison)
		return
	}
	c := prop.Candidats[0]
	log.Printf("[Sema] %-20s [%s|%s] | clé=%s | sommet=%-16s (%.2f) | → « %s » | conf=%.2f | %s",
		label, avant, apres, Cle(label), c.Mot, c.Score, prop.Corrige, prop.Confiance, prop.Raison)
}

// prefixeElision — la consonne que sa main a soudée, rendue avec son apostrophe.
// On ne la DEVINE pas : on la vérifie sur la clé du candidat — la variante déliée
// du label doit donner exactement la clé du mot proposé.
//
//	« mest »   → déliée « est »  → clé « est »  = clé(est)   → m’
//	« cest »   → déliée « est »  → clé « est »  = clé(est)   → c’
//	« segard » → déliée « egard »→ clé « egar » = clé(égare) → s’
//	« quil »   → déliée « il »   (le « qu »)                 → qu’
//
// Si aucune ne vérifie (l'élision à distance 1), on rend la première lettre quand
// elle est une consonne d'élision plausible — la provenance « d1élision » porte
// alors le doute, et c'est au Capitaine de trancher.
func prefixeElision(base, candidat string) string {
	r := []rune(base)
	c := cle(candidat)
	if len(r) >= 4 && strings.IndexByte(elisions, byte(r[0])) >= 0 && strings.IndexRune(voyelles, r[1]) >= 0 {
		if cle(string(r[1:])) == c {
			return string(r[0]) + "\u2019"
		}
	}
	if len(r) >= 5 && r[0] == 'q' && r[1] == 'u' && strings.IndexRune(voyelles, r[2]) >= 0 {
		if cle(string(r[2:])) == c {
			return "qu\u2019"
		}
	}
	if len(r) >= 2 && strings.IndexByte(elisions, byte(r[0])) >= 0 {
		return string(r[0]) + "\u2019"
	}
	return ""
}

// decouperPrefixe — sépare le préfixe d'élision (l', n', c', d', qu'…) de la
// base du mot. Sans apostrophe : pas de préfixe, tout est base.
func decouperPrefixe(label string) (prefixe, base string) {
	i := strings.LastIndexAny(label, "'\u2019")
	if i < 0 {
		return "", label
	}
	_, taille := utf8.DecodeRuneInString(label[i:])
	if i+taille >= len(label) {
		return "", label // l'apostrophe est le dernier signe : rien après
	}
	return label[:i+taille], label[i+taille:]
}

// chezLui — la fréquence du mot dans SA langue.
func (p *Pont) chezLui(mot string) int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.uni[SansAccents(mot)]
}

// confiance — la marge entre le premier et le second, ramenée à une lettre
// (une lettre d'avance = 1.0). ⚠️ Valeur PROVISOIRE : elle sera mesurée au banc.
// Un mot seul au coffre vaut 0,5 — ni preuve, ni rien.
func confiance(cands []candidat) float64 {
	if len(cands) == 1 {
		return 0.5
	}
	marge := cands[0].score - cands[1].score
	if marge <= 0 {
		return 0
	}
	c := marge / PoidsDistance
	if c > 1 {
		c = 1
	}
	return math.Round(c*100) / 100
}
