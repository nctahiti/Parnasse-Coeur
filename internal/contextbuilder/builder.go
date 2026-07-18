// contextbuilder/builder.go — Assemble les 7 couches avec leur gradation
package contextbuilder

import (
	"fmt"
	"strings"
)

// Builder assemble les 7 couches de contexte selon leur gradation.
type Builder struct {
	config Config
}

// NewBuilder crée un Builder avec la configuration donnée.
func NewBuilder(cfg Config) *Builder {
	return &Builder{config: cfg}
}

// ── Assembleurs de couches ─────────────────────────────────────────────────

// LayerAssembler est une fonction qui produit le contenu textuel d'une couche.
// Le Builder appelle chaque assembleur dans l'ordre (index = LayerType).
type LayerAssembler func(lt LayerType, budget int) string

// Build assemble les 7 couches en un bloc formaté.
//
//   assemblers : 7 fonctions (index=LayerType) qui produisent chaque contenu
//   budget     : répartition tokenaire
//
// Retourne le contexte formaté + les métadonnées de chaque couche.
func (b *Builder) Build(assemblers []LayerAssembler, budget *Budget) *ContextResponse {
	if budget == nil {
		budget = ComputeBudget(b.config.DefaultBudgetTokens)
	}

	layers := make([]Layer, LayerCount)
	var parts []string
	totalTokens := 0

	for i := 0; i < int(LayerCount); i++ {
		lt := LayerType(i)
		assm := assemblers[i]
		bgt := budget.PerLayer[i]

		// 1. Obtenir le contenu brut
		content := ""
		if assm != nil {
			content = assm(lt, bgt)
		}

		// 2. Déterminer la gradation
		grad := b.gradationFor(i)

		// 3. Appliquer le formatage selon la gradation
		formatted := b.formatLayer(content, grad, lt)

		// 4. Estimer les tokens
		tokens := estimateTokens(formatted)
		if tokens > bgt && len(content) > 50 {
			// Troncature simple — coupe au dernier mot
			maxChars := bgt * 4 // ~4 chars/token
			if maxChars < len(content) {
				content = truncateAtWord(content, maxChars)
				formatted = b.formatLayer(content, grad, lt)
				tokens = estimateTokens(formatted)
			}
		}

		layer := Layer{
			Type:      lt,
			Gradation: grad,
			Content:   formatted,
			Tokens:    tokens,
		}
		layers[i] = layer
		parts = append(parts, formatted)
		totalTokens += tokens
	}

	// Assemblage final — filtrer les couches vides
	var nonEmpty []string
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}
	context := strings.Join(nonEmpty, "\n")

	// Métadonnées
	layerInfos := make([]LayerInfo, LayerCount)
	for i, l := range layers {
		gradStr := "silent"
		switch l.Gradation {
		case GradationMarked:
			gradStr = "marked"
		case GradationBounded:
			gradStr = "bounded"
		}
		layerInfos[i] = LayerInfo{
			Type:      l.Type.String(),
			Gradation: gradStr,
			Tokens:    l.Tokens,
		}
	}

	return &ContextResponse{
		Context: context,
		Layers:  layerInfos,
		Tokens:  totalTokens,
		Budget:  budget.Total,
	}
}

// gradationFor retourne la gradation appropriée pour l'index de couche.
func (b *Builder) gradationFor(index int) Gradation {
	if index < b.config.MarkedFrom {
		return GradationSilent
	}
	if index < b.config.BoundedFrom {
		return GradationMarked
	}
	return GradationBounded
}

// formatLayer applique le marquage selon la gradation.
func (b *Builder) formatLayer(content string, grad Gradation, lt LayerType) string {
	if content == "" {
		return ""
	}

	switch grad {
	case GradationSilent:
		// Aucun marqueur — juste le contenu
		return content

	case GradationMarked:
		// ⚠ préfixe + label automatique
		return fmt.Sprintf("%s %s", b.config.MarkerMarked, content)

	case GradationBounded:
		// ⚠ INSTRUCTION : contenu ⚠
		return fmt.Sprintf("%s %s %s", b.config.MarkerMarked, content, b.config.MarkerMarked)
	}

	return content
}

// ── Utilitaires ──────────────────────────────────────────────────────────────

// estimateTokens estime le nombre de tokens (~3.5 chars/token en français).
func estimateTokens(s string) int {
	if len(s) == 0 {
		return 0
	}
	n := len(s) / 4
	if n < 1 {
		return 1
	}
	return n
}

// truncateAtWord coupe au dernier espace avant maxChars.
func truncateAtWord(s string, maxChars int) string {
	if len(s) <= maxChars {
		return s
	}
	cut := strings.LastIndex(s[:maxChars], " ")
	if cut < maxChars/2 {
		cut = maxChars
	}
	return s[:cut] + "\n[...]"
}

// ── Formatage des labels ────────────────────────────────────────────────────

// LayerHeader produit l'en-tête descriptif d'une couche — nouvelle structure.
func LayerHeader(lt LayerType) string {
	headers := map[LayerType]string{
		LayerPersona:         "INSTRUCTION PERSONA : Voix et incarnation",
		LayerTensions:        "INSTRUCTION TENSIONS : Contraintes du champ",
		LayerFondationCourte: "FONDATION COURTE : Chocs sémantiques, chemins orthogonaux",
		LayerFondationLongue: "FONDATION LONGUE : Contexte rapproché, notes similaires",
		LayerHistorique:      "MÉMOIRE : Échanges récents",
		LayerContexteSuppl:   "CONTEXTE SUPPLÉMENTAIRE : Résumés, extraits distants",
		LayerRequete:         "REQUÊTE UTILISATEUR",
	}
	if h, ok := headers[lt]; ok {
		return h
	}
	return fmt.Sprintf("COUCHE %s", lt.String())
}

// ── Fonctions assembleur par défaut ────────────────────────────────────────

// NewDefaultAssemblers crée les 7 assembleurs vides — nouvelle structure.
func NewDefaultAssemblers() []LayerAssembler {
	return []LayerAssembler{
		// LayerPersona
		func(lt LayerType, budget int) string {
			return fmt.Sprintf("%s\n[Persona — incarnation, posture, identité]", LayerHeader(lt))
		},
		// LayerTensions
		func(lt LayerType, budget int) string {
			return fmt.Sprintf("%s\n[Tensions — proses, antipodes, segmentation]", LayerHeader(lt))
		},
		// LayerFondationCourte
		func(lt LayerType, budget int) string {
			return fmt.Sprintf("%s\n[Chunks RAG courts — dispersion orthogonale]", LayerHeader(lt))
		},
		// LayerFondationLongue
		func(lt LayerType, budget int) string {
			return fmt.Sprintf("%s\n[Chunks RAG longs — proximité sémantique]", LayerHeader(lt))
		},
		// LayerHistorique
		func(lt LayerType, budget int) string {
			return fmt.Sprintf("%s\n[Historique — échanges récents de la conversation]", LayerHeader(lt))
		},
		// LayerContexteSuppl
		func(lt LayerType, budget int) string {
			return fmt.Sprintf("%s\n[Contexte supplémentaire — résumés, extraits distants]", LayerHeader(lt))
		},
		// LayerRequete
		func(lt LayerType, budget int) string {
			return fmt.Sprintf("%s\n[Requête utilisateur]", LayerHeader(lt))
		},
	}
}
