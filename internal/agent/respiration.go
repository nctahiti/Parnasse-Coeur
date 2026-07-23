// ============================================================================
// respiration.go — La fenêtre qui respire
//
// Trois régimes, une seule décision. La fenêtre s'adapte à la densité
// du contenu comme un poumon s'adapte à l'effort.
//
// Régime 1 — Note trop longue : segmentation avec chevauchement
//   La note est trop grande pour la fenêtre → on la segmente.
//   Le chevauchement entre chunks est le pont sémantique.
//   Schéma : [Chunk N] → [résumé N] → chevauchement → [Chunk N+1] → [résumé N+1]
//
// Régime 2 — Note dans la fenêtre : direct
//   La note + les résumés adjacents tiennent → émergence directe.
//   Schéma : [résumé gauche] [Note] [résumé droit] → Résumé
//
// Régime 3 — Notes courtes : groupement
//   Plusieurs notes tiennent dans la fenêtre → groupe.
//   Schéma : [résumé G] [N1] [N2] [N3] [résumé D] → Résumé groupé
//
// Ces trois régimes s'appliquent à TOUS les niveaux :
//   notes → bloc, blocs → étagère, étagères → bibliothèque.
// ============================================================================

package agent

import (
	"fmt"
	"strings"
)

// ═══════════════════════════════════════════════════════════════════════════
// Fenêtre — la respiration du labour
// ═══════════════════════════════════════════════════════════════════════════

// CapaciteFenetre définit les seuils de la fenêtre (en tokens estimés).
// Une fenêtre est PERMISSIVE : elle accepte jusqu'à maxTokens, mais
// préfère rester autour de optimalTokens. La respiration est dans
// cet écart entre l'optimal et le maximal.
type CapaciteFenetre struct {
	OptimalTokens int // seuil de confort (ex: 2048 pour llama3.2)
	MaxTokens     int // seuil maximal avant segmentation forcée (ex: 3072)
}

// FenetreParDefaut retourne une capacité adaptée à llama3.2 (contexte 4096,
// mais on garde de la place pour le prompt système et la réponse).
func FenetreParDefaut() CapaciteFenetre {
	return CapaciteFenetre{
		OptimalTokens: 2048,
		MaxTokens:     3072,
	}
}

// estimerTokens estime le nombre de tokens d'un texte (approx : 1 token ≈ 4 chars).
func estimerTokens(texte string) int {
	return len(texte) / 4
}

// ═══════════════════════════════════════════════════════════════════════════
// Régime — la décision
// ═══════════════════════════════════════════════════════════════════════════

// Regime décrit comment traiter le contenu.
type Regime int

const (
	RegimeSegmenter Regime = iota // Régime 1 — note trop longue
	RegimeDirect                  // Régime 2 — note dans la fenêtre
	RegimeGrouper                 // Régime 3 — notes courtes groupées
)

func (r Regime) String() string {
	switch r {
	case RegimeSegmenter:
		return "segmenter"
	case RegimeDirect:
		return "direct"
	case RegimeGrouper:
		return "grouper"
	}
	return "?"
}

// Respire choisit le régime selon le contenu et les résumés adjacents.
//
// La décision est binaire :
//   - Note trop longue (dépasse maxTokens) → Régime 1 (segmenter)
//   - Note + contexte adjacent trop long → on segmente aussi la note
//     (la note est coupée à sa moitié, le reste va dans le chunk suivant)
//   - Sinon, tout tient → Régime 2 (direct)
//
// Le Régime 3 (grouper) est déclenché par l'appelant quand il a
// plusieurs notes courtes à traiter ensemble.
func (f CapaciteFenetre) Respire(contenu string, gauche string, droite string) Regime {
	tokensContenu := estimerTokens(contenu)
	tokensContexte := estimerTokens(gauche) + estimerTokens(droite)
	total := tokensContenu + tokensContexte

	if tokensContenu > f.MaxTokens {
		// La note seule dépasse la fenêtre maximale → segmentation obligatoire
		return RegimeSegmenter
	}

	if total > f.MaxTokens {
		// Note + contexte dépassent → on segmente la note pour libérer de l'espace
		// La note est coupée à sa moitié pour que le chunk tienne avec le contexte
		return RegimeSegmenter
	}

	// Tout tient dans la fenêtre → régime direct
	return RegimeDirect
}

// ═══════════════════════════════════════════════════════════════════════════
// Morcellement avec chevauchement
// ═══════════════════════════════════════════════════════════════════════════

// Chunk représente un fragment de contenu avec son contexte de chevauchement.
type Chunk struct {
	Contenu      string // le contenu du chunk
	ChevaucheGauche string // chevauchement avec le chunk précédent (vide pour le 1er)
}

// Morceler découpe un contenu en chunks avec chevauchement.
//
// Principe : quand la note est trop longue, on la coupe en deux (ou plus).
// Chaque chunk suivant reçoit le chevauchement du chunk précédent.
// Le chevauchement est le PONT entre deux mondes qui ne se touchent pas.
//
// La découpe se fait à la moitié du contenu (pas à maxSectionChars fixe).
// C'est la respiration : on ne segmente que si nécessaire, et on segmente
// en deux pour minimiser le nombre d'appels LLM.
func (f CapaciteFenetre) Morceler(contenu string) []Chunk {
	tokens := estimerTokens(contenu)
	if tokens <= f.MaxTokens {
		// Pas besoin de morceler
		return []Chunk{{Contenu: contenu}}
	}

	// La note dépasse la fenêtre → on coupe en deux
	// Le point de coupe est au milieu, ajusté au dernier espace
	milieu := len(contenu) / 2
	for milieu > 0 && contenu[milieu] != ' ' && contenu[milieu] != '\n' {
		milieu--
	}
	if milieu == 0 {
		milieu = len(contenu) / 2 // fallback : coupe franche
	}

	// Chevauchement = 10% de la taille du chunk (pont sémantique)
	chevauchement := milieu / 10
	if chevauchement < 50 {
		chevauchement = 50 // minimum 50 chars de pont
	}

	part1 := contenu[:milieu]
	// Le deuxième chunk inclut le chevauchement (fin du chunk 1)
	debutPart2 := milieu - chevauchement
	if debutPart2 < 0 {
		debutPart2 = 0
	}
	part2 := contenu[debutPart2:]

	chunks := []Chunk{
		{Contenu: part1},
		{Contenu: part2, ChevaucheGauche: contenu[debutPart2:milieu]},
	}

	// Récursion : si un chunk est encore trop long, on le remorcel
	var final []Chunk
	for _, c := range chunks {
		if estimerTokens(c.Contenu) > f.MaxTokens {
			sub := f.Morceler(c.Contenu)
			// Propager le chevauchement gauche au premier sous-chunk
			if len(sub) > 0 && c.ChevaucheGauche != "" {
				sub[0].ChevaucheGauche = c.ChevaucheGauche
			}
			final = append(final, sub...)
		} else {
			final = append(final, c)
		}
	}

	return final
}

// ═══════════════════════════════════════════════════════════════════════════
// Grouper — assembler les notes courtes
// ═══════════════════════════════════════════════════════════════════════════

// GrouperPourFenetre prend une liste de textes et les groupe pour
// remplir la fenêtre de façon optimale, encadrés par les résumés adjacents.
//
// Retourne des groupes où chaque groupe :
//   - tient dans maxTokens (avec gauche + droite)
//   - contient autant de textes que possible (remplissage optimal)
func (f CapaciteFenetre) GrouperPourFenetre(
	textes []string,
	gauche string,
	droite string,
) [][]string {
	if len(textes) == 0 {
		return nil
	}

	baseTokens := estimerTokens(gauche) + estimerTokens(droite)
	disponible := f.MaxTokens - baseTokens
	if disponible <= 0 {
		// Même sans contenu, le contexte remplit la fenêtre
		// → on segmente les résumés (cas rare)
		return [][]string{textes}
	}

	var groupes [][]string
	var courant []string
	courantTokens := 0

	for _, t := range textes {
		tk := estimerTokens(t)
		if courantTokens+tk > disponible && len(courant) > 0 {
			// Le groupe courant est plein → nouveau groupe
			groupes = append(groupes, courant)
			courant = nil
			courantTokens = 0
		}
		courant = append(courant, t)
		courantTokens += tk
	}

	if len(courant) > 0 {
		groupes = append(groupes, courant)
	}

	return groupes
}

// ═══════════════════════════════════════════════════════════════════════════
// Niveau enrichissable — état d'enrichissement
// ═══════════════════════════════════════════════════════════════════════════

// EtatEnrichissement décrit si un niveau doit être enrichi.
// Par défaut, tous les niveaux sont enrichissables.
// L'exclusion permet de désactiver l'enrichissement pour un niveau spécifique.
type EtatEnrichissement struct {
	Enrichissable bool // true par défaut — le niveau accepte l'enrichissement
	Exclu         bool // true si l'utilisateur a explicitement exclu ce niveau
}

// EnrichissableParDefaut retourne l'état par défaut : tout est enrichissable.
func EnrichissableParDefaut() EtatEnrichissement {
	return EtatEnrichissement{Enrichissable: true, Exclu: false}
}

// Exclure marque ce niveau comme non enrichissable.
func (e *EtatEnrichissement) Exclure() {
	e.Enrichissable = false
	e.Exclu = true
}

// Inclure marque ce niveau comme enrichissable.
func (e *EtatEnrichissement) Inclure() {
	e.Enrichissable = true
	e.Exclu = false
}

// PeutEtreEnrichi retourne true si le niveau a du contenu ET n'est pas exclu.
func (e EtatEnrichissement) PeutEtreEnrichi(aDuContenu bool) bool {
	return e.Enrichissable && aDuContenu
}

// ═══════════════════════════════════════════════════════════════════════════
// Résumé adjacent — contexte pour l'émergence
// ═══════════════════════════════════════════════════════════════════════════

// ResumesAdjacents porte les résumés voisins pour contextualiser le labour.
// Au niveau bloc : résumés des blocs précédent et suivant dans l'étagère.
// Au niveau étagère : résumés des étagères précédente et suivante dans la biblio.
type ResumesAdjacents struct {
	Gauche string // résumé du voisin de gauche (vide si premier)
	Droite string // résumé du voisin de droite (vide si dernier)
}

// String retourne une représentation pour le prompt.
func (r ResumesAdjacents) String() string {
	var sb strings.Builder
	if r.Gauche != "" {
		sb.WriteString(fmt.Sprintf("Contexte gauche: %s\n", r.Gauche))
	}
	if r.Droite != "" {
		sb.WriteString(fmt.Sprintf("Contexte droit: %s\n", r.Droite))
	}
	return sb.String()
}

// ═══════════════════════════════════════════════════════════════════════════
// Niveau — interface pour l'escalade hiérarchique
// ═══════════════════════════════════════════════════════════════════════════

// NiveauEnrichissable représente un niveau de la hiérarchie qui peut
// être labouré. Le même geste s'applique à tous les niveaux.
type NiveauEnrichissable interface {
	// Entrees retourne les textes à résumer (notes, résumés de blocs, etc.)
	Entrees() []string
	// Titre du niveau (pour le prompt)
	Titre() string
	// ResumesVoisins retourne les résumés adjacents pour contexte
	ResumesVoisins() ResumesAdjacents
	// Etat retourne l'état d'enrichissement de ce niveau
	Etat() EtatEnrichissement
}
