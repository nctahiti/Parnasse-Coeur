// contextbuilder/types.go — Types fondamentaux du ContextBuilder
package contextbuilder

// LayerType identifie chaque couche du contexte.
type LayerType int

const (
	LayerPersona     LayerType = iota // 0 — Persona / incarnation
	LayerTensions                     // 1 — Tensions sémantiques
	LayerFondationCourte              // 2 — Chunks RAG courts, orthogonalité
	LayerFondationLongue              // 3 — Chunks RAG longs, proximité
	LayerHistorique                   // 4 — Mémoire des échanges
	LayerContexteSuppl                // 5 — Résumés, extraits additionnels
	LayerRequete                      // 6 — Question utilisateur
	LayerCount                        // Nombre total de couches (7)
)

func (l LayerType) String() string {
	switch l {
	case LayerPersona:         return "persona"
	case LayerTensions:        return "tensions"
	case LayerFondationCourte: return "fondation-courte"
	case LayerFondationLongue: return "fondation-longue"
	case LayerHistorique:      return "historique"
	case LayerContexteSuppl:   return "contexte-suppl"
	case LayerRequete:         return "requete"
	default:                   return "unknown"
	}
}

// Gradation définit le niveau de signalement d'une couche.
type Gradation int

const (
	GradationSilent  Gradation = iota // Aucun marqueur — primacy suffit
	GradationMarked                    // ⚠ préfixe
	GradationBounded                   // ⚠ ... ⚠ borné
)

// Layer représente une couche de contexte assemblée.
type Layer struct {
	Type      LayerType
	Gradation Gradation
	Content   string        // Texte formaté de la couche
	Tokens    int           // Estimation du nombre de tokens
}

// ContextRequest est la requête API pour construire le contexte.
type ContextRequest struct {
	Query       string `json:"query"`
	View        string `json:"view,omitempty"`        // note / bloc / etagere / library
	Mode        string `json:"mode,omitempty"`        // "chat" (full) ou "loop" (tools only, pas de persona/tensions)
	LibraryID   string `json:"library_id,omitempty"`
	EtagereID   string `json:"etagere_id,omitempty"`
	BlocID      string `json:"bloc_id,omitempty"`
	NoteID      string `json:"note_id,omitempty"`
	BudgetTokens int   `json:"budget_tokens,omitempty"` // 0 = auto (2048)
	ChatHistory  []string `json:"chat_history,omitempty"` // historique de la conversation courante
}

// ContextResponse est la réponse API complète.
type ContextResponse struct {
	Context  string     `json:"context"`
	Layers   []LayerInfo `json:"layers"`
	Tokens   int        `json:"tokens"`
	Budget   int        `json:"budget"`
}

// LayerInfo est une version sérialisable de Layer pour la réponse API.
type LayerInfo struct {
	Type      string `json:"type"`
	Gradation string `json:"gradation"`
	Tokens    int    `json:"tokens"`
}

// Config est la configuration du ContextBuilder.
type Config struct {
	// Marqueurs
	MarkerMarked  string // ⚠
	MarkerBounded string // █
	
	// Budget par défaut
	DefaultBudgetTokens int
	
	// Seuils de gradation
	// Silent : couches < MarkedFrom
	// Marked : couches >= MarkedFrom et < BoundedFrom
	// Bounded : couches >= BoundedFrom
	MarkedFrom   int // index de début des couches marquées (3 = layer 4)
	BoundedFrom  int // index de début des couches bornées (5 = layer 6)
}

// DefaultConfig retourne la configuration par défaut — nouvelle structure avril 2026.
// Persona, Tensions, FondationCourte : silent (primacy porte)
// FondationLongue, Historique : marked
// ContexteSuppl, Requete : bounded
func DefaultConfig() Config {
	return Config{
		MarkerMarked:        "⚠",
		MarkerBounded:       "█",
		DefaultBudgetTokens: 2048,
		MarkedFrom:          3,  // Layer 3 (FondationLongue) commence les marqueurs
		BoundedFrom:         5,  // Layer 5 (ContexteSuppl) commence les bornes
	}
}

// ── Budget ───────────────────────────────────────────────────────────────────

// Budget distribue les tokens entre les couches.
type Budget struct {
	Total       int
	PerLayer    []int      // tokens par couche (index = LayerType)
}

// ConfigFromLayerConfig convertit une configuration externe (ex: des settings)
// en Config du ContextBuilder. Les marqueurs restent ceux par défaut.
func ConfigFromLayerConfig(ratios []float64, markedFrom, boundedFrom, budgetTokens int) Config {
	cfg := DefaultConfig()
	if budgetTokens > 0 {
		cfg.DefaultBudgetTokens = budgetTokens
	}
	if markedFrom >= 0 && markedFrom <= boundedFrom {
		cfg.MarkedFrom = markedFrom
	}
	if boundedFrom > markedFrom && boundedFrom <= int(LayerCount) {
		cfg.BoundedFrom = boundedFrom
	}
	return cfg
}

// ComputeBudget calcule la répartition des tokens — ratios par défaut.
func ComputeBudget(total int) *Budget {
	defaultRatios := []float64{0.25, 0.08, 0.20, 0.20, 0.10, 0.10, 0.07}
	return ComputeBudgetFromRatios(total, defaultRatios)
}

// ComputeBudgetFromRatios calcule la répartition des tokens avec des ratios
// personnalisés. Ratios doit avoir 7 éléments (une par couche).
func ComputeBudgetFromRatios(total int, ratios []float64) *Budget {
	if len(ratios) != int(LayerCount) {
		// Fallback sur les ratios par défaut si invalide
		return ComputeBudget(total)
	}
	perLayer := make([]int, LayerCount)
	allocated := 0
	for i, r := range ratios {
		n := int(float64(total) * r)
		if n < 50 && total > 200 {
			n = 50
		}
		perLayer[i] = n
		allocated += n
	}
	// Ajuster le dernier si dépassement
	if allocated > total && perLayer[LayerRequete] > (allocated-total) {
		perLayer[LayerRequete] -= (allocated - total)
	}
	return &Budget{Total: total, PerLayer: perLayer}
}
