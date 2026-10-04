package models

// ============================================================================
// correcteur.go — LE CONTRAT DE LA PROPOSITION
//
// La sentinelle (Relecture.kt, dans le Miroir) sait corriger, tenir, rendre.
// Mais personne ne lui propose rien : `corriger` n'est appelé que par la main.
// Ce contrat est la VOIX — l'étage qui propose, sans jamais écrire.
//
// Deux rives, un contrat :
//   • le MIROIR détient l'encre et le geste (le groupe, l'ancre, les puces)
//   • le CŒUR détient la langue (le coffre, ses fréquences, l'arbitrage)
//
// Le Miroir DEMANDE (les labels d'une page + leur contexte),
// le Cœur PROPOSE (candidats classés + confiance),
// le Miroir SANCTIONNE (la puce), la ratification REMONTE (le glossaire).
//
// LES INVARIANTS (à ne pas franchir en montant le pont) :
//   1. LECTURE SEULE — ni la page, ni la note, ni la V★ ne sont touchées.
//      La route ne fait que proposer ; écrire est le métier du Miroir.
//   2. AUCUNE INVENTION — pas de candidat, pas de proposition. La liste est
//      FERMÉE : ce qui n'est pas dans le coffre ou sa langue ne peut pas sortir.
//   3. LE NOMINAL RESTE GRAVÉ — proposer n'est pas corriger. Le nominal ne
//      bouge que par les verbes de la sentinelle, sur le geste du Capitaine.
//   4. LE SILENCE EST RÉPONSE — sous le seuil, la voix se taît et le DIT
//      (`silence` + `raison`). Le bruit est pire que la faute.
//   5. HORS LIGNE — aucun modèle n'est requis pour répondre : l'arbitre est un
//      étage au-dessus, facultatif (sur la tablette, il est muet).
// ============================================================================

// GroupePropose — un groupe (un mot) soumis à la voix.
// Le groupe EST un mot : on ne sous-découpe pas le label.
type GroupePropose struct {
	ID      string `json:"id"`                // identité du groupe DANS la page (détenue par le Miroir)
	Label   string `json:"label"`             // le label NOMINAL — ce que l'inférence a entendu
	Courant string `json:"courant,omitempty"` // le label courant s'il a déjà été corrigé
	Ancre   string `json:"ancre,omitempty"`   // réservé — l'ancre du groupe (ignorée par le pont)
	Rang    int    `json:"rang,omitempty"`    // sa place dans la page (informative, jamais une clé)
	Ligne   int    `json:"ligne,omitempty"`   // son interligne (0 = la première ; -1/absent = inconnu)
}

// ProposerRequest — ce que le Miroir demande.
type ProposerRequest struct {
	BlockID  string          `json:"block_id,omitempty"` // la maison (facultatif)
	NoteID   string          `json:"note_id,omitempty"`  // le CAP — l'identité de la page
	PageN    int             `json:"page_n,omitempty"`   // la position (informative)
	Voix     string          `json:"voix,omitempty"`     // « arbitre » = l'étage au-dessus (l'oracle) ; vide = la voix montée
	Contexte string          `json:"contexte,omitempty"` // le texte de la page ; vide → le Cœur lit la note
	Groupes  []GroupePropose `json:"groupes"`            // les mots à examiner, dans l'ordre de la page
}

// Candidat — un mot possible, avec sa provenance et son score de tri.
type Candidat struct {
	Mot        string  `json:"mot"`
	Score      float64 `json:"score"`
	Provenance string  `json:"provenance"`          // clé | élision | d1 | écriture | glossaire
	Rang       int     `json:"rang"`                // 1 = premier
	Frequence  int64   `json:"frequence,omitempty"` // fréquence du français (Lexique)
	ChezLui    int64   `json:"chez_lui,omitempty"`  // fréquence dans sa langue (dérivée du registre)
}

// Proposition — la réponse pour UN groupe.
type Proposition struct {
	Groupe     string     `json:"groupe"`            // l'identité du groupe (le Miroir le retrouve ainsi)
	Label      string     `json:"label"`             // ce qu'on a lu (le nominal, recopié tel quel)
	Corrige    string     `json:"corrige,omitempty"` // ce qu'on propose — VIDE = silence
	Confiance  float64    `json:"confiance"`         // 0..1 — c'est elle qui décide de parler
	Provenance string     `json:"provenance,omitempty"`
	Candidats  []Candidat `json:"candidats,omitempty"` // la liste FERMÉE — le juge n'arbitre que là
	Silence    bool       `json:"silence"`             // vrai = la voix se tait
	Raison     string     `json:"raison,omitempty"`    // pourquoi elle se tait (ou pourquoi elle parle)
}

// MoteurEtat — d'où vient la voix (la traçabilité de l'étage).
type MoteurEtat struct {
	Mode     string  `json:"mode"`                   // silence | pont
	Cle      string  `json:"cle,omitempty"`          // la version de la clé phonétique (v2…)
	Coffre   string  `json:"coffre,omitempty"`       // le lexique (lexique383…)
	Corpus   string  `json:"corpus,omitempty"`       // sa langue — DÉRIVÉE du registre, jamais un extrait figé
	Arbitre  string  `json:"arbitre,omitempty"`      // le profil du registre qui arbitre (vide = muet)
	Contexte int     `json:"contexte_car,omitempty"` // les caractères de contexte réellement lus
	Seuil    float64 `json:"seuil"`                  // le seuil de confiance en vigueur
}

// ProposerResponse — ce que le Cœur rend.
type ProposerResponse struct {
	NoteID       string        `json:"note_id,omitempty"` // le cap, rendu tel qu'il a été reçu
	PageN        int           `json:"page_n,omitempty"`
	Propositions []Proposition `json:"propositions"`
	Moteur       MoteurEtat    `json:"moteur"`
}
