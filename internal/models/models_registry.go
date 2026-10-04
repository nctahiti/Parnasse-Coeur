// models_registry.go — Registre central des profils de modèles
// Chaque profil contient tous les paramètres LLM (provider, modèle, top_k...)
// et est associé à un rôle : chat-llm, summarizer, embedder, vision...
// Les agents (Geppetto, Jardinier, Indexeur) piochent leur configuration ici.
package models

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

// ModelProfile décrit la configuration complète d'un modèle, quel que soit
// son rôle (chat, résumé, embedding) ou son backend (cloud, ollama, openai-compat).
type ModelProfile struct {
	// Identité
	Name    string `json:"name"`               // clé unique : "geppetto", "jardinier", "indexer"
	Role    string `json:"role"`               // "chat-llm", "summarizer", "embedder", "vision"
	Label   string `json:"label,omitempty"`    // nom lisible : "Geppetto (DeepSeek V4)"
	Enabled bool   `json:"enabled"`            // désactivable sans supprimer le profil

	// Backend
	Provider    string `json:"provider"`               // "cloud", "ollama", "openai-compat"
	Model       string `json:"model"`                  // "deepseek-v4-flash", "mistral", "nomic-embed-text"
	EndpointURL string `json:"endpoint_url,omitempty"` // pour Ollama / OpenAI-compat local

	// Authentification cloud
	CloudBackend string `json:"cloud_backend,omitempty"` // "deepseek", "claude", "openai", "mistral"
	APIKey       string `json:"api_key,omitempty"`       // clé API cloud
	APIToken     string `json:"api_token,omitempty"`     // token alternatif

	// Paramètres d'échantillonnage
	Temperature   float64 `json:"temperature"`
	TopP          float64 `json:"top_p"`
	TopK          int     `json:"top_k"`
	RepeatPenalty float64 `json:"repeat_penalty"`
	MaxTokens     int     `json:"max_tokens"`
	NCtx          int     `json:"n_ctx"`
	NGPULayers    int     `json:"n_gpu_layers"`    // -1 = tout GPU, 0 = CPU
	NThreads      int     `json:"n_threads"`
	Seed          int     `json:"seed"`            // -1 = aléatoire

	// Streaming — activation du streaming pour ce profil
	Streaming bool `json:"streaming"`

	// Métadonnées
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// ModelsRegistry est le fichier central qui référence tous les profils
// de modèles disponibles et désigne le profil actif pour chaque rôle.
type ModelsRegistry struct {
	Version  int                     `json:"version"`
	Profiles map[string]ModelProfile `json:"profiles"` // key = profile name

	// Profil actif pour chaque rôle
	Defaults struct {
		ChatLLM    string `json:"chat_llm"`    // profile name pour Geppetto
		Summarizer string `json:"summarizer"`  // profile name pour le Jardinier
		Embedder   string `json:"embedder"`    // profile name pour l'indexeur NOMIC
		Correcteur string `json:"correcteur"`  // profile name pour le Proposeur-Geppetto (la coche)
		Vision     string `json:"vision"`      // profile name pour l'OCR/vision (futur)
	} `json:"defaults"`
}

// ── Defaults ─────────────────────────────────────────────────────────────────

// DefaultModelsRegistry retourne la configuration initiale du registre.
// Les valeurs par défaut correspondent aux réglages actuels de l'application.
func DefaultModelsRegistry() ModelsRegistry {
	r := ModelsRegistry{
		Version:  1,
		Profiles: make(map[string]ModelProfile),
	}
	r.Profiles["geppetto"] = ModelProfile{
		Name:          "geppetto",
		Role:          "chat-llm",
		Label:         "Geppetto (DeepSeek V4)",
		Enabled:       true,
		Provider:      "cloud",
		Model:         "deepseek-v4-flash",
		CloudBackend:  "deepseek",
		Temperature:   0.2,
		TopP:          0.9,
		TopK:          40,
		RepeatPenalty: 1.1,
		MaxTokens:     8192,
		NCtx:          16384,
		NGPULayers:    -1,
		NThreads:      4,
		Seed:          -1,
		Streaming:     true,
		CreatedAt:     time.Now().Format(time.RFC3339),
	}
	r.Profiles["jardinier"] = ModelProfile{
		Name:          "jardinier",
		Role:          "summarizer",
		Label:         "Jardinier (Ollama local)",
		Enabled:       true,
		Provider:      "ollama",
		Model:         "mistral",
		EndpointURL:   "http://localhost:11434",
		Temperature:   0.3,
		TopP:          0.9,
		TopK:          40,
		RepeatPenalty: 1.1,
		MaxTokens:     1024,
		NCtx:          4096,
		NGPULayers:    0,
		NThreads:      4,
		Seed:          -1,
		Streaming:     false,
		CreatedAt:     time.Now().Format(time.RFC3339),
	}
	r.Profiles["indexer"] = ModelProfile{
		Name:          "indexer",
		Role:          "embedder",
		Label:         "Embedder NOMIC (Ollama)",
		Enabled:       true,
		Provider:      "ollama",
		Model:         "nomic-embed-text",
		EndpointURL:   "http://localhost:11434",
		Temperature:   0.0,
		TopP:          1.0,
		TopK:          0,
		RepeatPenalty: 1.0,
		MaxTokens:     512,
		NCtx:          2048,
		NGPULayers:    0,
		NThreads:      4,
		Seed:          -1,
		Streaming:     false,
		CreatedAt:     time.Now().Format(time.RFC3339),
	}
	// Le correcteur — la coche : un exercice FERMÉ. Le profil ne choisit que
	// le modèle (flash en courant, pro en arbitre des cas durs) ; la recette
	// du banc (T=0, pas de budget, pensée coupée) est le métier de l'oracle.
	r.Profiles["correcteur"] = ModelProfile{
		Name:        "correcteur",
		Role:        "correcteur",
		Label:       "Le correcteur (la coche)",
		Enabled:     true,
		Provider:    "cloud",
		Model:       "deepseek-v4-flash",
		Temperature: 0,
		MaxTokens:   0,
		Streaming:   false,
		CreatedAt:   time.Now().Format(time.RFC3339),
	}
	r.Defaults.ChatLLM = "geppetto"
	r.Defaults.Summarizer = "jardinier"
	r.Defaults.Embedder = "indexer"
	r.Defaults.Correcteur = "correcteur"
	return r
}

// ── File I/O ──────────────────────────────────────────────────────────────────

// ModelsRegistryPath retourne le chemin du fichier de registre dans dataPath.
func ModelsRegistryPath(dataPath string) string {
	return filepath.Join(dataPath, "models_registry.json")
}

// LoadModelsRegistry charge le registre depuis le disque.
// Crée les defaults si le fichier n'existe pas.
func LoadModelsRegistry(dataPath string) (ModelsRegistry, error) {
	path := ModelsRegistryPath(dataPath)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			def := DefaultModelsRegistry()
			if saveErr := SaveModelsRegistry(dataPath, def); saveErr != nil {
				log.Printf("[Registry] Impossible de créer le fichier par défaut: %v", saveErr)
			}
			return def, nil
		}
		return ModelsRegistry{}, fmt.Errorf("lecture registre: %w", err)
	}

	var reg ModelsRegistry
	if err := json.Unmarshal(data, &reg); err != nil {
		return ModelsRegistry{}, fmt.Errorf("parse registre: %w", err)
	}
	return reg, nil
}

// SaveModelsRegistry écrit le registre sur le disque.
func SaveModelsRegistry(dataPath string, reg ModelsRegistry) error {
	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return fmt.Errorf("sérialisation registre: %w", err)
	}
	if err := os.MkdirAll(dataPath, 0755); err != nil {
		return fmt.Errorf("création dossier: %w", err)
	}
	return os.WriteFile(ModelsRegistryPath(dataPath), data, 0644)
}

// GetProfile retourne le profil d'un modèle par son nom, ou une erreur.
func (r *ModelsRegistry) GetProfile(name string) (ModelProfile, error) {
	p, ok := r.Profiles[name]
	if !ok {
		return ModelProfile{}, fmt.Errorf("profil '%s' introuvable", name)
	}
	return p, nil
}

// GetDefaultProfile retourne le profil actif pour un rôle donné.
func (r *ModelsRegistry) GetDefaultProfile(role string) (ModelProfile, error) {
	var name string
	switch role {
	case "chat-llm":
		name = r.Defaults.ChatLLM
	case "summarizer":
		name = r.Defaults.Summarizer
	case "embedder":
		name = r.Defaults.Embedder
	case "correcteur":
		name = r.Defaults.Correcteur
	case "vision":
		name = r.Defaults.Vision
	default:
		return ModelProfile{}, fmt.Errorf("rôle inconnu: %s", role)
	}
	if name == "" {
		return ModelProfile{}, fmt.Errorf("aucun profil par défaut pour le rôle '%s'", role)
	}
	return r.GetProfile(name)
}

// AgentSettingsFromProfile convertit un ModelProfile en AgentSettings
// pour la rétrocompatibilité avec le code existant qui utilise AgentSettings.
func AgentSettingsFromProfile(p ModelProfile) AgentSettings {
	return AgentSettings{
		Provider:       AgentProvider(p.Provider),
		Model:          p.Model,
		Temperature:    p.Temperature,
		EndpointURL:    p.EndpointURL,
		CloudBackend:   CloudBackend(p.CloudBackend),
		CloudAPIKey:    p.APIKey,
		TopP:           p.TopP,
		TopK:           p.TopK,
		RepeatPenalty:  p.RepeatPenalty,
		MaxTokens:      p.MaxTokens,
		NCtx:           p.NCtx,
		NGPULayers:     p.NGPULayers,
		NThreads:       p.NThreads,
		Seed:           p.Seed,
		Streaming:      p.Streaming,
	}
}

// UpdateFromAgentSettings met à jour les champs du profil depuis
// les réglages actuels de l'agent (pour synchronisation).
func (p *ModelProfile) UpdateFromAgentSettings(s AgentSettings) {
	p.Provider = string(s.Provider)
	p.Model = s.Model
	p.Temperature = s.Temperature
	p.EndpointURL = s.EndpointURL
	p.CloudBackend = string(s.CloudBackend)
	p.APIKey = s.CloudAPIKey
	p.TopP = s.TopP
	p.TopK = s.TopK
	p.RepeatPenalty = s.RepeatPenalty
	p.MaxTokens = s.MaxTokens
	p.NCtx = s.NCtx
	p.NGPULayers = s.NGPULayers
	p.NThreads = s.NThreads
	p.Seed = s.Seed
	p.Streaming = s.Streaming
	p.UpdatedAt = time.Now().Format(time.RFC3339)
}
