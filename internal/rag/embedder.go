package rag

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// Embedding représente un vecteur de dimension fixe
type Embedding []float32

// embedderConfig stocke la configuration atomique de l'Embedder
type embedderConfig struct {
	baseURL    string
	model      string
	apiKey     string
	openAIMode bool
}

// Embedder supporte Ollama (/api/embeddings) et OpenAI-compatible (/v1/embeddings)
// La configuration est stockée atomiquement pour permettre les changements à chaud
type Embedder struct {
	config      atomic.Pointer[embedderConfig]
	client      *http.Client
	ensureReady func() // réveilleur de Pénélope (optionnel, appelé avant Embed)
}

// NewEmbedder détecte automatiquement le mode via EMBED_URL / EMBED_MODEL (ou fallback Ollama)
func NewEmbedder(ollamaURL, model string) *Embedder {
	baseURL := ollamaURL
	openAIMode := false
	apiKey := os.Getenv("EMBED_API_KEY")

	// Override via EMBED_URL (LM Studio, OpenAI, etc.)
	if envURL := os.Getenv("EMBED_URL"); envURL != "" {
		baseURL = envURL
		openAIMode = true
	}
	if envModel := os.Getenv("EMBED_MODEL"); envModel != "" {
		model = envModel
	}
	if model == "" {
		model = "nomic-embed-text"
	}

	e := &Embedder{
		client: &http.Client{Timeout: 30 * time.Second},
	}
	e.config.Store(&embedderConfig{
		baseURL:    baseURL,
		model:      model,
		apiKey:     apiKey,
		openAIMode: openAIMode,
	})
	return e
}

// SetEnsureReady enregistre une fonction appelée avant chaque Embed().
// Typiquement utilisée pour réveiller Pénélope (lazy load).
func (e *Embedder) SetEnsureReady(fn func()) {
	e.ensureReady = fn
}

// SetConfig met à jour la configuration de l'embedder à chaud (thread-safe).
// Les champs vides ne sont pas modifiés, sauf si explicitement fournis.
func (e *Embedder) SetConfig(url, model string, openAIMode *bool) {
	cfg := e.config.Load()
	newCfg := &embedderConfig{
		baseURL:    cfg.baseURL,
		model:      cfg.model,
		apiKey:     cfg.apiKey,
		openAIMode: cfg.openAIMode,
	}
	if url != "" {
		newCfg.baseURL = url
	}
	if model != "" {
		newCfg.model = model
	}
	if openAIMode != nil {
		newCfg.openAIMode = *openAIMode
	}
	e.config.Store(newCfg)
	log.Printf("[Embedder] config updated: url=%s model=%s openai=%v", newCfg.baseURL, newCfg.model, newCfg.openAIMode)
}

// Embed calcule l'embedding d'un texte.
// Si un lazyLoader est configuré, il réveille le worker (Pénélope)
// avant d'envoyer la requête — transparence totale pour l'appelant.
func (e *Embedder) Embed(text string) (Embedding, error) {
	if e.ensureReady != nil {
		e.ensureReady()
	}
	cfg := e.config.Load()
	if cfg.openAIMode {
		return e.embedOpenAI(text, cfg)
	}
	return e.embedOllama(text, cfg)
}

// embedOllama : format natif Ollama
func (e *Embedder) embedOllama(text string, cfg *embedderConfig) (Embedding, error) {
	body, _ := json.Marshal(map[string]string{
		"model":  cfg.model,
		"prompt": text,
	})
	resp, err := e.client.Post(
		cfg.baseURL+"/api/embeddings",
		"application/json",
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, fmt.Errorf("embed ollama: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		Embedding Embedding `json:"embedding"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("embed ollama decode: %w", err)
	}
	return result.Embedding, nil
}

// embedOpenAI : format OpenAI-compatible (LM Studio, OpenAI, etc.)
func (e *Embedder) embedOpenAI(text string, cfg *embedderConfig) (Embedding, error) {
	// Préfixe nomic si nécessaire
	input := text
	if strings.Contains(cfg.model, "nomic") && !strings.HasPrefix(text, "search_") {
		input = "search_document: " + text
	}

	body, _ := json.Marshal(map[string]any{
		"model": cfg.model,
		"input": input,
	})

	req, _ := http.NewRequest("POST", cfg.baseURL+"/v1/embeddings", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if cfg.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.apiKey)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embed openai: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		Data []struct {
			Embedding Embedding `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("embed openai decode: %w", err)
	}
	if len(result.Data) == 0 {
		return nil, fmt.Errorf("embed openai: réponse vide")
	}
	return result.Data[0].Embedding, nil
}

// CosineSimilarity entre deux vecteurs — score 0.0 à 1.0
func CosineSimilarity(a, b Embedding) float32 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, normA, normB float32
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	sqrtA := approximateSqrt(normA)
	sqrtB := approximateSqrt(normB)
	return dot / (sqrtA * sqrtB)
}

func approximateSqrt(x float32) float32 {
	if x <= 0 {
		return 0
	}
	z := x / 2
	for i := 0; i < 3; i++ {
		z -= (z*z - x) / (2 * z)
	}
	return z
}

func (e *Embedder) Model() string     { return e.config.Load().model }
func (e *Embedder) BaseURL() string    { return e.config.Load().baseURL }
func (e *Embedder) OpenAIMode() bool   { return e.config.Load().openAIMode }

// EmbedQuery : préfixe search_query pour nomic (optimise la recherche)
func (e *Embedder) EmbedQuery(text string) (Embedding, error) {
	cfg := e.config.Load()
	if cfg.openAIMode && strings.Contains(cfg.model, "nomic") {
		// Bypass le préfixe document, utilise query
		body, _ := json.Marshal(map[string]any{
			"model": cfg.model,
			"input": "search_query: " + text,
		})
		req, _ := http.NewRequest("POST", cfg.baseURL+"/v1/embeddings", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		if cfg.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+cfg.apiKey)
		}
		resp, err := e.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("embed query: %w", err)
		}
		defer resp.Body.Close()
		var result struct {
			Data []struct {
				Embedding Embedding `json:"embedding"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || len(result.Data) == 0 {
			return nil, fmt.Errorf("embed query decode")
		}
		return result.Data[0].Embedding, nil
	}
	// Ollama ou non-nomic : Embed standard
	return e.Embed(text)
}
