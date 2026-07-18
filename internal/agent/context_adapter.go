package agent

// ============================================================================
// context_adapter.go — ContextAdapter : budget tokenaire adaptatif
//
// Rôle :
//   Calculer combien de tokens sont disponibles pour le contexte RAG,
//   puis adapter le nombre de sources et la longueur des chunks en conséquence.
//
// Pipeline :
//   n_ctx (modèle)
//     − overhead fixe (system prompt + historique + message)
//     × ratio curseur utilisateur [0.2 – 1.0]
//     = budget contexte cible
//     → choisir topK + maxCharsPerChunk pour ne pas dépasser ce budget
//
// Estimation tokens : ~4 chars/token (heuristique conservative).
// ============================================================================

const (
	charsPerToken = 4 // 1 token ≈ 4 caractères (latin)

	// Overhead incompressible (system prompt + directives + historique moyen)
	// Estimé conservativement — mieux vaut sous-utiliser que déborder.
	overheadTokensDefault = 1200

	// Plages limites
	minContextTokens = 256  // en dessous = pas utile
	maxContextTokens = 8000 // plafond de sécurité même si n_ctx > 8k
)

// ContextBudget décrit les capacités calculées pour une requête.
type ContextBudget struct {
	// Tokens totaux du modèle
	NCtx int
	// Overhead estimé (system + history + message)
	OverheadTokens int
	// Budget brut disponible pour le contexte RAG
	RawBudgetTokens int
	// Budget après application du ratio curseur utilisateur [0.2–1.0]
	TargetTokens int
	// Nombre de sources à demander au RAG
	TopK int
	// Longueur max par chunk (chars)
	MaxCharsPerChunk int
	// Ratio curseur [0.2–1.0]
	WindowRatio float32
}

// ComputeBudget calcule le budget contexte pour une requête.
//
//   nCtx          = taille fenêtre du modèle (AgentSettings.NCtx)
//   windowRatio   = ratio curseur utilisateur [0.2–1.0] (1.0 = max)
//   msgLen        = longueur du message utilisateur (chars)
//   historyTokens = tokens estimés de l'historique de conversation
func ComputeBudget(nCtx int, windowRatio float32, msgLen int, historyTokens int) ContextBudget {
	if nCtx <= 0 {
		nCtx = 4096
	}
	if windowRatio < 0.2 {
		windowRatio = 0.2
	}
	if windowRatio > 1.0 {
		windowRatio = 1.0
	}

	// Overhead = system prompt fixe + historique + message courant
	msgTokens := msgLen / charsPerToken
	overhead  := overheadTokensDefault + historyTokens + msgTokens

	// Budget brut = ce qui reste après overhead
	raw := nCtx - overhead
	if raw < minContextTokens {
		raw = minContextTokens
	}
	if raw > maxContextTokens {
		raw = maxContextTokens
	}

	// Budget cible = raw × ratio curseur
	target := int(float32(raw) * windowRatio)
	if target < minContextTokens {
		target = minContextTokens
	}

	// Répartition : topK sources × maxCharsPerChunk
	//   On vise des chunks courts pour maximiser la diversité des sources.
	//   Budget petit → chunks courts + peu de sources.
	//   Budget grand → chunks longs + plus de sources.
	topK, maxChars := allocateBudget(target)

	return ContextBudget{
		NCtx:             nCtx,
		OverheadTokens:   overhead,
		RawBudgetTokens:  raw,
		TargetTokens:     target,
		TopK:             topK,
		MaxCharsPerChunk: maxChars,
		WindowRatio:      windowRatio,
	}
}

// allocateBudget distribue les tokens cibles entre topK et maxCharsPerChunk.
// Stratégie : diversité > profondeur (plus de sources courtes vaut mieux qu'une longue).
func allocateBudget(targetTokens int) (topK, maxCharsPerChunk int) {
	switch {
	case targetTokens < 512:
		return 2, 300 // ~150 tokens/chunk × 2 = 300 tokens
	case targetTokens < 1024:
		return 3, 500 // ~125 tokens/chunk × 3 = 375 tokens (marge confort)
	case targetTokens < 2048:
		return 4, 700 // ~175 tokens/chunk × 4 = 700 tokens
	case targetTokens < 4096:
		return 6, 900 // ~225 tokens/chunk × 6 = 1350 tokens
	default:
		return 8, 1200 // ~300 tokens/chunk × 8 = 2400 tokens
	}
}

// TruncateChunk coupe un chunk à maxChars en coupant sur un espace.
func TruncateChunk(s string, maxChars int) string {
	if len(s) <= maxChars {
		return s
	}
	cut := s[:maxChars]
	// Couper proprement sur le dernier espace
	for i := len(cut) - 1; i > maxChars/2; i-- {
		if cut[i] == ' ' || cut[i] == '\n' {
			return cut[:i] + "…"
		}
	}
	return cut + "…"
}

// EstimateHistoryTokens estime les tokens de l'historique de conversation.
// nbMessages = nombre de tours (user+agent) × longueur moyenne estimée.
func EstimateHistoryTokens(nbMessages int) int {
	const avgCharsPerTurn = 400 // ~100 tokens/tour (question + réponse courte)
	return (nbMessages * avgCharsPerTurn) / charsPerToken
}
