package models

// ============================================================================
// prediction.go — LE CONTRAT DE LA PRÉDICTION (la graine de la cerise)
//
// La note du Capitaine (18/10/2026) spécifie l'organe prédictif : l'IME
// fonctionnerait comme un clavier classique qui réagit au type de champs,
// rappelle des contenus similaires et propose des notes, des mots, des
// éléments déjà validés et la capture — la candidate choisie est celle qui
// a la plus forte valeur de confiance ; une liste de textes candidats,
// affichés sur une interligne, exposés en attendant la ratification de la
// main pour le commit du texte sélectionné.
//
// Les familles sont TYPÉES DÈS LA NAISSANCE (comme la constellation) :
//
//   • glossaire — les éléments déjà validés : les paires ratifiées
//     (ML Kit → main). Seule famille branchée à la naissance ;
//   • rag      — les contenus similaires : le moteur hybride (search_rag) ;
//   • fil      — la note précédente du bloc (l'écriture est un fil) ;
//   • capture  — la page en cours (l'encre déjà posée).
//
// Les invariants du correcteur valent ici : LECTURE SEULE (proposer n'écrit
// rien — le commit est le métier du Miroir) · AUCUNE INVENTION (liste
// fermée : ce qui n'est pas dans une famille ne sort pas) · HORS LIGNE (la
// famille glossaire ne demande aucun modèle).
// ============================================================================

// PredictionCandidat — un texte proposé, avec sa provenance et sa confiance.
type PredictionCandidat struct {
	Texte      string  `json:"texte"`
	Provenance string  `json:"provenance"`          // glossaire | rag | fil | capture
	Confiance  float64 `json:"confiance"`           // 0..1
	Rang       int     `json:"rang"`                // 1 = premier
	Source     string  `json:"source,omitempty"`    // glossaire : la forme lue qui a déclenché la paire
	Note       string  `json:"note,omitempty"`      // glossaire : la note de la paire (pourquoi elle existe)
}

// PredireRequest — ce que la main demande (le champ en cours).
type PredireRequest struct {
	BlockID  string `json:"block_id,omitempty"` // la maison (facultatif)
	NoteID   string `json:"note_id,omitempty"`  // le CAP — l'identité de la page
	Contexte string `json:"contexte,omitempty"` // le texte du champ ; vide → le Cœur lit la note
	TopK     int    `json:"top_k,omitempty"`    // la coupe (défaut 5)
}

// PredictionMoteur — la traçabilité des familles : lesquelles sont branchées.
type PredictionMoteur struct {
	Familles map[string]bool `json:"familles"` // glossaire | rag | fil | capture
	Mode     string          `json:"mode"`     // « glossaire-seul » à la naissance
}

// PredictionResponse — ce que le Cœur rend : la liste fermée, jamais un texte.
type PredictionResponse struct {
	NoteID    string               `json:"note_id,omitempty"`
	Candidats []PredictionCandidat `json:"candidats"`
	Moteur    PredictionMoteur     `json:"moteur"`
}
