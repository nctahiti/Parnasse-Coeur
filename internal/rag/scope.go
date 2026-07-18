package rag

// ============================================================================
// scope.go — Filtre de scope contextuel pour le RAG
//
// Le scope traduit les icônes de la fenêtre de discussion en contraintes
// de pré-filtrage sur l'index vectoriel.
//
// Comportement par niveau :
//   ScopeNote     → uniquement le NoteID spécifié
//   ScopeBloc     → tous les vecteurs du BlocID spécifié
//   ScopeEtagere  → tous les vecteurs de l'EtagereID spécifié
//   ScopeLibrary  → toute la library (pas de filtre strict — gravité seule)
//
// Différence avec la gravité contextuelle existante (contextScores) :
//   Gravité   = bonus de score — une note externe peut apparaître si très similaire
//   Scope     = filtre dur    — une note hors scope est exclue, score infini ne suffit pas
//
// Les deux coexistent :
//   - Scope filtre les candidats
//   - Gravité pondère les résultats restants
// ============================================================================

// ScopeLevel correspond aux icônes de la fenêtre de discussion.
type ScopeLevel string

const (
	ScopeNote    ScopeLevel = "note"
	ScopeBloc    ScopeLevel = "bloc"
	ScopeEtagere ScopeLevel = "etagere"
	ScopeLibrary ScopeLevel = "library" // pas de filtre strict
)

// ScopeFilter encapsule les contraintes de périmètre actives.
type ScopeFilter struct {
	Level     ScopeLevel
	LibraryID string
	EtagereID string // requis si Level >= ScopeEtagere
	BlocID    string // requis si Level >= ScopeBloc
	NoteID    string // requis si Level == ScopeNote
}

// NoScope retourne un filtre sans contrainte (niveau library par défaut).
func NoScope(libraryID string) ScopeFilter {
	return ScopeFilter{Level: ScopeLibrary, LibraryID: libraryID}
}

// Matches retourne true si un NoteVector est dans le périmètre du filtre.
func (f ScopeFilter) Matches(nv NoteVector) bool {
	// Library = toujours true (gravité seule s'applique)
	if f.Level == ScopeLibrary || f.Level == "" {
		return nv.LibraryID == f.LibraryID || f.LibraryID == ""
	}
	// Filtre library d'abord — jamais de fuite inter-library
	if f.LibraryID != "" && nv.LibraryID != f.LibraryID {
		return false
	}
	switch f.Level {
	case ScopeNote:
		return nv.NoteID == f.NoteID
	case ScopeBloc:
		return nv.BlocID == f.BlocID
	case ScopeEtagere:
		return nv.EtagereID == f.EtagereID
	default:
		return true
	}
}

// IsStrict retourne true si le filtre exclut activement des résultats.
// Utilisé pour décider si on avertit l'utilisateur d'un contexte restreint.
func (f ScopeFilter) IsStrict() bool {
	return f.Level == ScopeNote || f.Level == ScopeBloc
}
