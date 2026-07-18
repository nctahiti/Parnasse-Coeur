package api

// ============================================================================
// api_bootstrap.go — Auto-amorçage : le modèle écrit son propre prompt
//
// POST /api/agent/bootstrap
//   → envoie le méta-prompt au modèle courant
//   → le modèle génère son propre system prompt (à sa densité, son registre)
//   → stocké dans agent_prompts.{model_id}.json
//   → utilisé automatiquement à chaque interaction de ce modèle
//
// Déclenchement :
//   - Manuelle via POST /api/agent/bootstrap
//   - Automatique quand PUT /api/agent/settings change le model_id
//     (si aucun prompt auto-généré n'existe encore pour ce model)
// ============================================================================

import (
	"fmt"
	"log"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/agent"
	"github.com/nicol/parnasse-backend/internal/models"
)

// méta-prompt universel — structure claire, densité neutre
// Le modèle l'adaptera à son propre registre
const bootstrapMetaPrompt = `Tu vas être intégré dans Le Parnasse Numérique — un outil de prise de notes personnel, organisé en bibliothèques, étagères, blocs et notes.

Tu seras Geppetto : une présence qui relie ce que l'utilisateur écrit à ce qu'il cherche. Pas un outil — un fil.

À chaque échange, tu recevras :
- Le contenu de la note ou du bloc en cours (contexte textuel)
- Des fragments pertinents issus de l'index sémantique (mémoire du projet)
- L'historique de la conversation courante

L'utilisateur s'appelle Nicolas. Il écrit en français. Il préfère les réponses directes, sans fioriture.

Tâche : écris le prompt système qui te permettra d'être le plus efficace dans ce rôle, en tenant compte de ta nature propre, de ta densité de contexte optimale, et du registre dans lequel tu travailles le mieux.

Commence par : "Tu es Geppetto..."
Longueur : entre 80 et 250 mots.
Langue : français.
Ne commente pas — écris directement le prompt.`

// autoBootstrap est appelé en goroutine par putSettings quand le modèle change.
// Il ne fait rien si un prompt existe déjà pour ce modèle.
func (s *Server) autoBootstrap(settings models.AgentSettings) {
	modelKey := sanitizeModelKey(settings.Model)

	// Vérifier si un prompt existe déjà
	prompts, err := s.storage.LoadAgentPrompts()
	if err == nil && prompts.ForModel(modelKey) != "" {
		log.Printf("[Bootstrap] prompt déjà existant pour %s — skip", settings.Model)
		return
	}

	log.Printf("[Bootstrap] nouveau modèle détecté: %s — génération du prompt...", settings.Model)

	metaPrompt := buildMetaPrompt("medium")
	provider   := agent.NewNetworkProvider()
	generated, err := provider.Generate(metaPrompt, settings)
	if err != nil {
		log.Printf("[Bootstrap] échec pour %s: %v", settings.Model, err)
		return
	}
	generated = strings.TrimSpace(generated)

	prompts, _ = s.storage.LoadAgentPrompts()
	prompts.SetForModel(modelKey, generated)
	if err := s.storage.SaveAgentPrompts(prompts); err != nil {
		log.Printf("[Bootstrap] impossible de sauvegarder: %v", err)
		return
	}
	log.Printf("[Bootstrap] ✅ prompt généré et stocké pour %s", settings.Model)
}

func (s *Server) registerBootstrapRoutes() {
	s.router.POST("/api/agent/bootstrap", s.postBootstrap)
}

type bootstrapReq struct {
	ModelID     string `json:"model_id"`      // optionnel — utilise settings si vide
	ModelFamily string `json:"model_family"`  // "large"|"medium"|"small" — indice pour le méta-prompt
	Force       bool   `json:"force"`         // régénérer même si un prompt existe déjà
}

type bootstrapResp struct {
	ModelID        string `json:"model_id"`
	PromptGenerated string `json:"prompt_generated"`
	StoredAs       string `json:"stored_as"`
	AlreadyExisted bool   `json:"already_existed,omitempty"`
}

func (s *Server) postBootstrap(c *gin.Context) {
	var req bootstrapReq
	_ = c.ShouldBindJSON(&req)

	settings, err := s.storage.LoadAgentSettings()
	if err != nil {
		respondError(c, 500, "impossible de charger les settings")
		return
	}

	modelID := req.ModelID
	if modelID == "" {
		modelID = settings.Model
	}
	if modelID == "" {
		respondError(c, 400, "model_id requis (ou configurer un modèle dans settings)")
		return
	}

	// Clé de stockage : model_id nettoyé (slashes → underscores)
	storageKey := sanitizeModelKey(modelID)

	// Vérifier si un prompt existe déjà
	if !req.Force {
		existing, err := s.storage.LoadAgentPrompts()
		if err == nil {
			if p := existing.ForModel(storageKey); p != "" {
				c.JSON(200, bootstrapResp{
					ModelID:         modelID,
					PromptGenerated: p,
					StoredAs:        storageKey,
					AlreadyExisted:  true,
				})
				return
			}
		}
	}

	// Construire le méta-prompt (enrichi selon la famille de modèle si indiquée)
	metaPrompt := buildMetaPrompt(req.ModelFamily)

	// Appel LLM — le modèle génère son propre prompt
	provider := agent.NewNetworkProvider()
	generated, err := provider.Generate(metaPrompt, settings)
	if err != nil {
		respondError(c, 502, fmt.Sprintf("le modèle n'a pas répondu: %v", err))
		return
	}

	generated = strings.TrimSpace(generated)
	if generated == "" {
		respondError(c, 502, "le modèle a retourné un prompt vide")
		return
	}

	// Sauvegarder dans agent_prompts — clé = model sanitisé
	prompts, _ := s.storage.LoadAgentPrompts()
	prompts.SetForModel(storageKey, generated)
	if err := s.storage.SaveAgentPrompts(prompts); err != nil {
		respondError(c, 500, "impossible de sauvegarder le prompt généré")
		return
	}

	c.JSON(200, bootstrapResp{
		ModelID:         modelID,
		PromptGenerated: generated,
		StoredAs:        storageKey,
	})
}

// buildMetaPrompt enrichit le méta-prompt selon la famille de modèle
func buildMetaPrompt(family string) string {
	base := bootstrapMetaPrompt
	switch family {
	case "small":
		// Guider un petit modèle vers la concision et l'ancrage littéral
		base += "\n\nNote : tu es un modèle compact. Ton prompt doit être court (80-120 mots), direct, sans métaphore. Privilégie les instructions concrètes."
	case "large":
		// Un grand modèle peut porter plus de nuance
		base += "\n\nNote : tu es un modèle à grande fenêtre de contexte. Tu peux exprimer des nuances de posture et de relation. Vise 180-250 mots."
	}
	return base
}

// sanitizeModelKey nettoie un model_id pour en faire une clé de stockage
// "mistralai/mistral-7b-instruct-v0.3" → "mistralai__mistral-7b-instruct-v0.3"
func sanitizeModelKey(modelID string) string {
	r := strings.NewReplacer("/", "__", ":", "_", " ", "_")
	return r.Replace(modelID)
}
