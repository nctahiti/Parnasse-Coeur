// test_cloud — test rapide du CloudProvider
// Usage : set CLOUD_API_KEY=sk-... && set CLOUD_BACKEND=deepseek && go run ./cmd/test_cloud
package main

import (
	"fmt"
	"os"

	"github.com/nicol/parnasse-backend/internal/agent"
	"github.com/nicol/parnasse-backend/internal/models"
)

func main() {
	apiKey := os.Getenv("CLOUD_API_KEY")
	backend := os.Getenv("CLOUD_BACKEND")
	if apiKey == "" {
		fmt.Println("❌ CLOUD_API_KEY non définie")
		fmt.Println("   set CLOUD_API_KEY=sk-... && go run ./cmd/test_cloud")
		os.Exit(1)
	}
	if backend == "" {
		backend = "deepseek"
	}

	var cloudBackend models.CloudBackend
	var label string
	switch backend {
	case "claude":
		cloudBackend = models.CloudClaude
		label = "Anthropic Claude"
	case "openai":
		cloudBackend = models.CloudOpenAI
		label = "OpenAI"
	case "mistral":
		cloudBackend = models.CloudMistral
		label = "Mistral"
	case "deepseek":
		cloudBackend = models.CloudDeepSeek
		label = "DeepSeek"
	default:
		fmt.Printf("❌ backend inconnu: %s (claude|openai|mistral|deepseek)\n", backend)
		os.Exit(1)
	}

	settings := models.AgentSettings{
		Provider:     models.ProviderCloud,
		CloudBackend: cloudBackend,
		CloudConsent: true,
		CloudAPIKey:  apiKey,
		Model:        "",
		Temperature:  0.7,
		MaxTokens:    1024,
	}

	p := agent.NewCloudProvider()
	fmt.Printf("🔌 Test CloudProvider — %s\n", label)
	fmt.Printf("   Provider disponible: %v\n\n", p.AvailableFor(settings))

	// --- Test 1: message simple ---
	fmt.Println("─── Test 1: Salutation simple ───")
	resp, err := p.Generate(
		"Tu es un assistant utile et concis.\n\n**QUESTION:**\nDis bonjour en une phrase, puis dis quel modèle tu es.\n\nRéponds:",
		settings,
	)
	if err != nil {
		fmt.Printf("❌ Erreur: %v\n", err)
	} else {
		fmt.Printf("✅ (%d car): %s\n\n", len(resp), resp)
	}

	// --- Test 2: style enrichissement (résumé + tags) ---
	fmt.Println("─── Test 2: Style enrichissement ───")
	resp2, err := p.Generate(
		"Tu es un assistant qui analyse des notes de pensée. Génère un résumé court et 3 tags.\n\n"+
			"**NOTE:**\n"+
			"Je réfléchis à la structure de Parnasse. L'atome de pensée est l'unité irréductible. "+
			"La hiérarchie bibliothèque > étagère > bloc > atome permet une navigation qui respecte "+
			"la densité sémantique plutôt que la chronologie. Le résumé hiérarchique est un outil "+
			"de navigation, pas de compression.\n\n"+
			"**QUESTION:**\n"+
			"Résumé (2 lignes) et 3 tags.\n\nRéponds:",
		settings,
	)
	if err != nil {
		fmt.Printf("❌ Erreur: %v\n", err)
	} else {
		fmt.Printf("✅ (%d car): %s\n\n", len(resp2), resp2)
	}

	// --- Test 3: GenerateMessages avec roles system+user ---
	fmt.Println("─── Test 3: Messages structurés ───")
	resp3, err := p.GenerateMessages(
		[]agent.ChatMessage{
			{Role: "system", Content: "Tu es Geppetto, l'architecte du Parnasse. Réponds toujours en français."},
			{Role: "user", Content: "Quelle est la différence entre un bloc et une étagère ?"},
		},
		settings,
	)
	if err != nil {
		fmt.Printf("❌ Erreur: %v\n", err)
	} else {
		fmt.Printf("✅ (%d car): %s\n", len(resp3), resp3)
	}
}
