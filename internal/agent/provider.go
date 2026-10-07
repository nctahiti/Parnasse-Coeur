package agent

// ============================================================================
// provider.go — Interface AgentProvider + implémentations
//
// Trois providers prévus :
//   NetworkProvider  → Ollama (API native) + OpenAI-compatible (LM Studio, KoboldCpp)
//   CloudProvider    → Claude / OpenAI / Mistral API (stub, consent gate)
//   EmbeddedProvider → LLM on-device ARM (ForegroundService, non démarré automatiquement)
//
// Le choix du provider se fait via AgentSettings.Provider.
// Chaque Generate() reçoit le prompt complet + les settings courants.
// ============================================================================

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nicol/parnasse-backend/internal/models"
)

// ── Interface ─────────────────────────────────────────────────────────────────

// AgentProvider — contrat commun à tous les backends LLM.
// ChatMessage est un message structuré role/content pour les providers chat.
type ChatMessage struct {
	Role       string           // "system" | "user" | "assistant"
	Content    string
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	Name       string           `json:"name,omitempty"`
}

type AgentProvider interface {
	// Generate envoie le prompt et retourne la réponse complète.
	Generate(prompt string, s models.AgentSettings) (string, error)
	// GenerateMessages envoie des messages structurés (format chat natif).
	// Préférer cette méthode pour les endpoints OpenAI-compatibles.
	GenerateMessages(messages []ChatMessage, s models.AgentSettings) (string, error)
	// Name retourne le nom du provider (pour logs + UI).
	Name() string
	// Available vérifie que le backend est joignable (health check léger).
	Available() bool
}

// ── NetworkProvider ───────────────────────────────────────────────────────────

// NetworkProvider supporte deux formats d'API :
//   Ollama natif   : POST {endpoint}/api/generate
//   OpenAI-compat  : POST {endpoint}/v1/chat/completions
//                    (LM Studio, KoboldCpp, Mistral local, llama.cpp server)
//
// Détection automatique : si l'endpoint contient le port 11434 ou le path
// "/api/generate", on utilise le format Ollama. Sinon OpenAI-compat.
type NetworkProvider struct {
	client *http.Client
}

func NewNetworkProvider() *NetworkProvider {
	return &NetworkProvider{
		client: &http.Client{Timeout: 10 * time.Minute},
	}
}

func (p *NetworkProvider) Name() string { return "network" }

func (p *NetworkProvider) Available() bool {
	// Vérification rapide — on ne peut pas savoir l'endpoint sans settings ici.
	// Available() est appelé avec les settings courants via AvailableFor().
	return true
}

func (p *NetworkProvider) AvailableFor(s models.AgentSettings) bool {
	url := strings.TrimRight(s.EndpointURL, "/")
	if p.isOllamaEndpoint(url) {
		resp, err := p.client.Get(url + "/api/tags")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == 200
	}
	// OpenAI-compat : ping /v1/models
	resp, err := p.client.Get(url + "/v1/models")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

func (p *NetworkProvider) Generate(prompt string, s models.AgentSettings) (string, error) {
	url := strings.TrimRight(s.EndpointURL, "/")
	if p.isOllamaEndpoint(url) {
		return p.generateOllama(url, prompt, s)
	}
	return p.generateOpenAICompat(url, prompt, s)
}

// GenerateMessages envoie des messages structurés directement au provider.
// Pour Ollama natif : convertit en prompt texte (limitation API).
// Pour OpenAI-compat (LM Studio, KoboldCpp, etc.) : envoie le format natif.
func (p *NetworkProvider) GenerateMessages(messages []ChatMessage, s models.AgentSettings) (string, error) {
	url := strings.TrimRight(s.EndpointURL, "/")
	if p.isOllamaEndpoint(url) {
		// Ollama /api/generate ne supporte pas le format messages —
		// on convertit en prompt texte avec les balises de rôle
		var sb strings.Builder
		for _, m := range messages {
			switch m.Role {
			case "system":
				sb.WriteString(m.Content + "\n\n")
			case "user":
				sb.WriteString("Nicolas: " + m.Content + "\n\n")
			case "assistant":
				sb.WriteString("Geppetto: " + m.Content + "\n\n")
			}
		}
		sb.WriteString("Geppetto: ")
		return p.generateOllama(url, sb.String(), s)
	}

	// OpenAI-compat : passer les messages tels quels
	oaiMessages := make([]openAIMessage, len(messages))
	for i, m := range messages {
		oaiMessages[i] = openAIMessage{Role: m.Role, Content: m.Content}
	}
	_, text, err := p.tryOpenAIChat(url, s, oaiMessages)
	return text, err
}

// ── Ollama natif ─────────────────────────────────────────────────────────────

type ollamaGenerateReq struct {
	Model  string       `json:"model"`
	Prompt string       `json:"prompt"`
	Stream bool         `json:"stream"`
	Options ollamaOpts  `json:"options"`
}

type ollamaOpts struct {
	Temperature   float32  `json:"temperature"`
	TopP          *float32 `json:"top_p,omitempty"`
	TopK          *int     `json:"top_k,omitempty"`
	RepeatPenalty *float32 `json:"repeat_penalty,omitempty"`
	NumPredict    int      `json:"num_predict"`
	NumCtx        int      `json:"num_ctx"`
}

type ollamaGenerateResp struct {
	Response string `json:"response"`
	Done     bool   `json:"done"`
}

func (p *NetworkProvider) generateOllama(endpoint, prompt string, s models.AgentSettings) (string, error) {
	opts := ollamaOpts{
		Temperature: float32(s.Temperature),
		NumPredict:  s.MaxTokens,
		NumCtx:      s.NCtx,
	}
	if s.TopP > 0 {
		v := float32(s.TopP)
		opts.TopP = &v
	}
	if s.TopK > 0 {
		v := s.TopK
		opts.TopK = &v
	}
	if s.RepeatPenalty > 0 {
		v := float32(s.RepeatPenalty)
		opts.RepeatPenalty = &v
	}
	body, _ := json.Marshal(ollamaGenerateReq{
		Model:   s.Model,
		Prompt:  prompt,
		Stream:  false,
		Options: opts,
	})

	startTime := time.Now()
	log.Printf("[Provider] Ollama → %s (model=%s, %d chars prompt)", endpoint, s.Model, len(prompt))

	resp, err := p.client.Post(endpoint+"/api/generate", "application/json", bytes.NewBuffer(body))
	elapsed := time.Since(startTime)
	if err != nil {
		log.Printf("[Provider] Ollama ✗ échec après %v: %v", elapsed, err)
		return "", fmt.Errorf("ollama inaccessible (%s): %w", endpoint, err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		log.Printf("[Provider] Ollama ✗ %d après %v: %s", resp.StatusCode, elapsed, string(raw[:min(200, len(raw))]))
		return "", fmt.Errorf("ollama %d: %s", resp.StatusCode, string(raw[:min(200, len(raw))]))
	}

	var r ollamaGenerateResp
	if err := json.Unmarshal(raw, &r); err != nil {
		log.Printf("[Provider] Ollama ✗ JSON invalide après %v: %s", elapsed, string(raw[:min(200, len(raw))]))
		return "", fmt.Errorf("ollama réponse invalide: %w", err)
	}
	if r.Response == "" {
		log.Printf("[Provider] Ollama ✗ réponse vide après %v (modèle=%s)", elapsed, s.Model)
		return "", fmt.Errorf("ollama réponse vide — modèle '%s' chargé?", s.Model)
	}

	// Aperçu de la réponse pour diagnostic
	respPreview := r.Response
	if len(respPreview) > 150 {
		respPreview = respPreview[:150] + "…"
	}
	log.Printf("[Provider] Ollama ✓ %v — %d chars réponse: %q", elapsed, len(r.Response), respPreview)
	return r.Response, nil
}

// ── OpenAI-compatible ─────────────────────────────────────────────────────────

type openAIChatReq struct {
	Model       string          `json:"model"`
	Messages    []openAIMessage `json:"messages"`
	Temperature float32         `json:"temperature"`
	TopP        *float32        `json:"top_p,omitempty"`
	MaxTokens   int             `json:"max_tokens,omitempty"`
	Stream      bool            `json:"stream"`
	Tools       []openAITool    `json:"tools,omitempty"`
	Thinking    *openAIThinking `json:"thinking,omitempty"`
}

// openAIThinking — le mode pensée du modèle (DeepSeek V4). « disabled » =
// la réponse arrive sans raisonnement (la tâche fermée) ; « enabled » =
// le raisonnement précède la réponse (la tâche ouverte).
type openAIThinking struct {
	Type string `json:"type"`
}

// ── OpenAI-compatible — tool calling (function calling) ─────────────────────
//
// Ces types implémentent le protocole OpenAI de function calling.
// Utilisé par CloudProvider.GenerateMessagesRaw() pour DeepSeek.
//
// openAITool      : déclaration d'un outil (nom + description + schéma JSON)
// openAIToolCall  : invocation d'un outil par l'assistant (ID + arguments)

type openAITool struct {
	Type     string         `json:"type"`
	Function openAIToolFunc `json:"function"`
}

type openAIToolFunc struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}

type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIToolCallFunc `json:"function"`
}

type openAIToolCallFunc struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// RawResponse contient soit du texte soit des tool_calls (pas les deux en concurrence).
type RawResponse struct {
	Text      string
	ToolCalls []openAIToolCall
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	Name       string           `json:"name,omitempty"`
}

type openAIChatResp struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message struct {
			Role      string           `json:"role"`
			Content   string           `json:"content"`
			ToolCalls []openAIToolCall `json:"tool_calls,omitempty"`
		} `json:"message"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage,omitempty"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (p *NetworkProvider) generateOpenAICompat(endpoint, prompt string, s models.AgentSettings) (string, error) {
	system, user := splitPromptForChat(prompt)

	// Première tentative : roles system + user séparés
	resp, text, err := p.tryOpenAIChat(endpoint, s, []openAIMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	})
	if err == nil {
		return text, nil
	}

	// Fallback : certains modèles (Mistral instruct) refusent le rôle system
	// → on fusionne system + user dans un seul message user
	if resp != nil && resp.StatusCode == 400 {
		merged := system + "\n\n" + user
		_, text, err2 := p.tryOpenAIChat(endpoint, s, []openAIMessage{
			{Role: "user", Content: merged},
		})
		if err2 == nil {
			return text, nil
		}
		return "", err2
	}
	return "", err
}

func (p *NetworkProvider) tryOpenAIChat(endpoint string, s models.AgentSettings, messages []openAIMessage) (*http.Response, string, error) {
	req := openAIChatReq{
		Model:       s.Model,
		Messages:    messages,
		Temperature: float32(s.Temperature),
		MaxTokens:   s.MaxTokens,
		Stream:      false,
	}
	// N'envoyer top_p que si explicitement > 0 (0 = glouton = comportement singulier)
	if s.TopP > 0 {
		v := float32(s.TopP)
		req.TopP = &v
	}
	body, _ := json.Marshal(req)

	resp, err := p.client.Post(endpoint+"/v1/chat/completions", "application/json", bytes.NewBuffer(body))
	if err != nil {
		return nil, "", fmt.Errorf("endpoint inaccessible (%s): %w", endpoint, err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return resp, "", fmt.Errorf("endpoint %d: %s", resp.StatusCode, string(raw[:min(200, len(raw))]))
	}

	var r openAIChatResp
	if err := json.Unmarshal(raw, &r); err != nil {
		return resp, "", fmt.Errorf("réponse invalide: %w", err)
	}
	if r.Error != nil {
		return resp, "", fmt.Errorf("erreur LLM: %s", r.Error.Message)
	}
	if len(r.Choices) == 0 || r.Choices[0].Message.Content == "" {
		return resp, "", fmt.Errorf("réponse vide du modèle '%s'", s.Model)
	}
	return resp, r.Choices[0].Message.Content, nil
}

// ── CloudProvider — Anthropic / OpenAI / Mistral / DeepSeek ───────────────

type CloudProvider struct {
	client *http.Client
}

func NewCloudProvider() *CloudProvider {
	customDialer := &net.Dialer{
		Timeout: 30 * time.Second,
		Resolver: &net.Resolver{
			Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
				d := &net.Dialer{Timeout: 5 * time.Second}
				// Utiliser Google DNS directement (contourne le DNS local Android)
				return d.DialContext(ctx, "udp", "8.8.8.8:53")
			},
		},
	}

	// ⛪ MARÉE 07/10 — la coque clapote : quand la route IPv6 de la tablette
	// meurt, le dial IPv6 s'établit puis avorte (« software caused connection
	// abort », 50-97 s d'attente) et le client ne re-bascule pas de famille.
	// La tablette vit en IPv4, DeepSeek et xAI répondent en IPv4 : forcer
	// tcp4 — une famille, une route, jamais de famille morte qui pendouille.
	dialContextV4 := func(ctx context.Context, network, address string) (net.Conn, error) {
		return customDialer.DialContext(ctx, "tcp4", address)
	}

	// Config TLS : charger les CA Android si possible
	tlsConfig := &tls.Config{}
	if pool, err := loadAndroidCAs(); err == nil && pool != nil {
		tlsConfig.RootCAs = pool
	} else {
		// Fallback: utiliser les CA système (Go bundle)
		tlsConfig.InsecureSkipVerify = true
	}

	return &CloudProvider{
		client: &http.Client{
			Timeout: 10 * time.Minute,
			Transport: &http.Transport{
				DialContext: dialContextV4,
				TLSClientConfig: tlsConfig,
			},
		},
	}
}

// loadAndroidCAs tente de charger les certificats CA Android
func loadAndroidCAs() (*x509.CertPool, error) {
	paths := []string{
		"/system/etc/security/cacerts/",
		"/apex/com.android.conscrypt/cacerts/",
		"/data/misc/user/0/cacerts-added/",
	}
	for _, dir := range paths {
		pool := x509.NewCertPool()
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			pemData, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				continue
			}
			pool.AppendCertsFromPEM(pemData)
		}
		// Vérifier si on a des certificats (évite Subjects() déprécié)
		if len(entries) > 0 && pool != nil {
			return pool, nil
		}
	}
	return nil, fmt.Errorf("aucun certificat CA Android trouvé")
}

func (p *CloudProvider) Name() string    { return "cloud" }

func (p *CloudProvider) Available() bool { return false }

func (p *CloudProvider) AvailableFor(s models.AgentSettings) bool {
	if !s.CloudConsent { return false }
	if s.CloudAPIKey == "" { return false }
	return true
}

// cloudKey — la clé du backend demandé : chaque voix a SON secret
// (xAI ≠ DeepSeek), jamais croisés ni loggués.
func cloudKey(s models.AgentSettings) string {
	if s.CloudBackend == models.CloudXAI {
		return s.CloudXAIKey
	}
	return s.CloudAPIKey
}

// Generate envoie un prompt monolithique en le découpant system/user.
func (p *CloudProvider) Generate(prompt string, s models.AgentSettings) (string, error) {
	if !s.CloudConsent {
		return "", fmt.Errorf("le provider cloud requiert le consentement explicite de l'utilisateur")
	}
	if cloudKey(s) == "" {
		return "", fmt.Errorf("clé API manquante")
	}
	system, user := splitPromptForChat(prompt)
	msgs := []ChatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	}
	return p.GenerateMessages(msgs, s)
}

// GenerateMessages dispatche vers les différents backends (DeepSeek, xAI, etc.).
func (p *CloudProvider) GenerateMessages(messages []ChatMessage, s models.AgentSettings) (string, error) {
	if !s.CloudConsent { return "", fmt.Errorf("consentement cloud requis") }
	if cloudKey(s) == "" { return "", fmt.Errorf("clé API manquante") }

	switch s.CloudBackend {
	case models.CloudClaude:
		return p.generateAnthropic(messages, s)
	case models.CloudOpenAI:
		return p.generateOpenAI("https://api.openai.com", "gpt-4o", s.CloudAPIKey, messages, s)
	case models.CloudMistral:
		return p.generateOpenAI("https://api.mistral.ai", "mistral-large-latest", s.CloudAPIKey, messages, s)
	case models.CloudDeepSeek:
		return p.generateOpenAI("https://api.deepseek.com", "deepseek-chat", s.CloudAPIKey, messages, s)
	case models.CloudXAI:
		// ⛪ xAI — la voix alternative du correcteur : grok sans raisonnement,
		// la pensée née coupée (la recette du banc, sans réglage thinking).
		return p.generateOpenAI("https://api.x.ai", "grok-4.20-0309-non-reasoning", s.CloudXAIKey, messages, s)
	default:
		return "", fmt.Errorf("backend cloud non supporté: %s", s.CloudBackend)
	}
}

// ── Anthropic / Claude ───────────────────────────────────────────────────────

type anthropicReq struct {
	Model     string         `json:"model"`
	MaxTokens int            `json:"max_tokens"`
	Messages  []anthropicMsg `json:"messages"`
	System    string         `json:"system,omitempty"`
}

type anthropicMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicResp struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (p *CloudProvider) generateAnthropic(messages []ChatMessage, s models.AgentSettings) (string, error) {
	model := s.Model
	if model == "" { model = "claude-sonnet-4-20250514" }

	var system string
	apiMsgs := make([]anthropicMsg, 0, len(messages))
	for _, m := range messages {
		switch m.Role {
		case "system": system += m.Content + "\n\n"
		default: apiMsgs = append(apiMsgs, anthropicMsg{Role: m.Role, Content: m.Content})
		}
	}
	maxTokens := s.MaxTokens
	if maxTokens < 256 { maxTokens = 4096 }

	body, _ := json.Marshal(anthropicReq{
		Model: model, MaxTokens: maxTokens, Messages: apiMsgs, System: strings.TrimSpace(system),
	})

	req, err := http.NewRequest("POST", "https://api.anthropic.com/v1/messages", bytes.NewBuffer(body))
	if err != nil { return "", fmt.Errorf("échec création requête Anthropic: %w", err) }
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", s.CloudAPIKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := p.client.Do(req)
	if err != nil { return "", fmt.Errorf("Anthropic inaccessible: %w", err) }
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 { return "", fmt.Errorf("Anthropic %d: %s", resp.StatusCode, string(raw[:min(300, len(raw))])) }

	var r anthropicResp
	if err := json.Unmarshal(raw, &r); err != nil { return "", fmt.Errorf("réponse Anthropic invalide: %w", err) }
	if r.Error != nil { return "", fmt.Errorf("Anthropic error: %s", r.Error.Message) }
	if len(r.Content) == 0 { return "", fmt.Errorf("Anthropic réponse vide") }
	return r.Content[0].Text, nil
}

// ── OpenAI / Mistral / DeepSeek (format chat completions compatible) ─────────

func (p *CloudProvider) generateOpenAI(baseURL string, defaultModel string, apiKey string, messages []ChatMessage, s models.AgentSettings) (string, error) {
	model := s.Model
	if model == "" { model = defaultModel }

	oaiMsgs := make([]openAIMessage, len(messages))
	for i, m := range messages {
		oaiMsgs[i] = openAIMessage{
			Role: m.Role, Content: m.Content,
			ToolCallID: m.ToolCallID, ToolCalls: m.ToolCalls, Name: m.Name,
		}
	}

	maxTokens := s.MaxTokens
	// MaxTokens = 0 exprime « laisse le modèle respirer » : le champ est omis,
	// le budget revient au service (la recette du banc — un raisonneur doit
	// pouvoir finir sa pensée ET répondre). Les petites valeurs non nulles
	// restent protégées du silence par le plancher.
	if maxTokens > 0 && maxTokens < 256 {
		maxTokens = 4096
	}

	req := openAIChatReq{
		Model: model, Messages: oaiMsgs, MaxTokens: maxTokens, Stream: false,
	}
	// La température est TOUJOURS dite, même T=0 : le silence créatif est une
	// expression, pas une absence (le banc l'a mesuré — 0 est la recette).
	req.Temperature = float32(s.Temperature)
	// La pensée peut être coupée (ThinkingDisabled) : les tâches fermées
	// répondent sans raisonnement — la pensée ne brûle plus le budget.
	// ⛪ La coupure est la recette DEEPSEEK (il pense par défaut) ; les autres
	// backends ne reçoivent pas le champ (xAI non-reasoning est né sans pensée).
	if s.ThinkingDisabled && s.CloudBackend == models.CloudDeepSeek {
		req.Thinking = &openAIThinking{Type: "disabled"}
	}

	body, _ := json.Marshal(req)
	startTime := time.Now()

	httpReq, err := http.NewRequest("POST", baseURL+"/v1/chat/completions", bytes.NewBuffer(body))
	if err != nil {
		GlobalLLMLog.Add(LLMLogEntry{Timestamp: time.Now(), Provider: "cloud:openai", Model: model,
			Prompt: string(body), DurationMs: time.Since(startTime).Milliseconds(),
			Error: fmt.Sprintf("échec création requête: %v", err), Endpoint: baseURL + "/v1/chat/completions"})
		return "", fmt.Errorf("échec création requête: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		GlobalLLMLog.Add(LLMLogEntry{Timestamp: time.Now(), Provider: "cloud:openai", Model: model,
			Prompt: string(body), DurationMs: time.Since(startTime).Milliseconds(),
			Error: fmt.Sprintf("backend inaccessible: %v", err), Endpoint: baseURL + "/v1/chat/completions"})
		return "", fmt.Errorf("backend inaccessible (%s): %w", baseURL, err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		errMsg := fmt.Sprintf("API %d: %s", resp.StatusCode, string(raw[:min(300, len(raw))]))
		GlobalLLMLog.Add(LLMLogEntry{Timestamp: time.Now(), Provider: "cloud:openai", Model: model,
			Prompt: string(body), Response: string(raw[:min(500, len(raw))]),
			DurationMs: time.Since(startTime).Milliseconds(), Error: errMsg, Endpoint: baseURL + "/v1/chat/completions"})
		return "", fmt.Errorf(errMsg)
	}

	var r openAIChatResp
	if err := json.Unmarshal(raw, &r); err != nil {
		GlobalLLMLog.Add(LLMLogEntry{Timestamp: time.Now(), Provider: "cloud:openai", Model: model,
			Prompt: string(body), Response: string(raw[:min(500, len(raw))]),
			DurationMs: time.Since(startTime).Milliseconds(), Error: fmt.Sprintf("json invalide: %v", err),
			Endpoint: baseURL + "/v1/chat/completions"})
		return "", fmt.Errorf("réponse invalide: %w", err)
	}
	if r.Error != nil {
		GlobalLLMLog.Add(LLMLogEntry{Timestamp: time.Now(), Provider: "cloud:openai", Model: model,
			Prompt: string(body), Response: string(raw[:min(500, len(raw))]),
			DurationMs: time.Since(startTime).Milliseconds(), Error: "API error: " + r.Error.Message,
			Endpoint: baseURL + "/v1/chat/completions"})
		return "", fmt.Errorf("API error: %s", r.Error.Message)
	}
	if len(r.Choices) == 0 || r.Choices[0].Message.Content == "" {
		GlobalLLMLog.Add(LLMLogEntry{Timestamp: time.Now(), Provider: "cloud:openai", Model: model,
			Prompt: string(body), Response: string(raw[:min(500, len(raw))]),
			DurationMs: time.Since(startTime).Milliseconds(), Error: "réponse vide",
			Endpoint: baseURL + "/v1/chat/completions"})
		return "", fmt.Errorf("réponse vide")
	}

	choice := r.Choices[0]
	durationMs := time.Since(startTime).Milliseconds()
	var promptTokens, completionTokens int
	if r.Usage != nil {
		promptTokens = r.Usage.PromptTokens
		completionTokens = r.Usage.CompletionTokens
	}
	GlobalLLMLog.Add(LLMLogEntry{
		Timestamp: time.Now(), Provider: "cloud:openai", Model: model,
		Prompt: string(body), Response: choice.Message.Content,
		FinishReason: choice.FinishReason, PromptTokens: promptTokens,
		CompletionTokens: completionTokens, DurationMs: durationMs,
		Endpoint: baseURL + "/v1/chat/completions",
	})
	return choice.Message.Content, nil
}

// ── RawResponse + GenerateMessagesRaw (tool calling support) ─────────────────

// GenerateMessagesRaw envoie des messages structurés AVEC tools et retourne la réponse brute.
func (p *CloudProvider) GenerateMessagesRaw(messages []ChatMessage, s models.AgentSettings, tools []openAITool) (*RawResponse, error) {
	if !s.CloudConsent { return nil, fmt.Errorf("consentement cloud requis") }
	if cloudKey(s) == "" { return nil, fmt.Errorf("clé API manquante") }

	var baseURL, defaultModel string
	switch s.CloudBackend {
	case models.CloudClaude:
		return nil, fmt.Errorf("Claude ne supporte pas encore le tool calling natif via cette méthode")
	case models.CloudOpenAI:
		baseURL = "https://api.openai.com"; defaultModel = "gpt-4o"
	case models.CloudMistral:
		baseURL = "https://api.mistral.ai"; defaultModel = "mistral-large-latest"
	case models.CloudDeepSeek:
		baseURL = "https://api.deepseek.com"; defaultModel = "deepseek-chat"
	case models.CloudXAI:
		baseURL = "https://api.x.ai"; defaultModel = "grok-4.20-0309-non-reasoning"
	default:
		return nil, fmt.Errorf("backend cloud non supporté: %s", s.CloudBackend)
	}

	model := s.Model
	if model == "" { model = defaultModel }

	oaiMsgs := make([]openAIMessage, len(messages))
	for i, m := range messages {
		oaiMsgs[i] = openAIMessage{
			Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID,
			ToolCalls: m.ToolCalls, Name: m.Name,
		}
	}
	maxTokens := s.MaxTokens
	if maxTokens < 256 { maxTokens = 4096 }

	req := openAIChatReq{
		Model: model, Messages: oaiMsgs, MaxTokens: maxTokens, Stream: false, Tools: tools,
	}
	if s.Temperature > 0 { req.Temperature = float32(s.Temperature) }

	promptJSON, _ := json.Marshal(req)
	startTime := time.Now()

	httpReq, err := http.NewRequest("POST", baseURL+"/v1/chat/completions", bytes.NewBuffer(promptJSON))
	if err != nil {
		GlobalLLMLog.Add(LLMLogEntry{Timestamp: time.Now(), Provider: "cloud:" + string(s.CloudBackend),
			Model: model, Prompt: string(promptJSON), DurationMs: time.Since(startTime).Milliseconds(),
			Error: fmt.Sprintf("échec création requête: %v", err), Endpoint: baseURL + "/v1/chat/completions"})
		return nil, fmt.Errorf("échec création requête: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+cloudKey(s))

	resp, err := p.client.Do(httpReq)
	if err != nil {
		GlobalLLMLog.Add(LLMLogEntry{Timestamp: time.Now(), Provider: "cloud:" + string(s.CloudBackend),
			Model: model, Prompt: string(promptJSON), DurationMs: time.Since(startTime).Milliseconds(),
			Error: fmt.Sprintf("backend inaccessible: %v", err), Endpoint: baseURL + "/v1/chat/completions"})
		return nil, fmt.Errorf("backend inaccessible (%s): %w", baseURL, err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		errMsg := fmt.Sprintf("API %d: %s", resp.StatusCode, string(raw[:min(300, len(raw))]))
		GlobalLLMLog.Add(LLMLogEntry{Timestamp: time.Now(), Provider: "cloud:" + string(s.CloudBackend),
			Model: model, Prompt: string(promptJSON), Response: string(raw[:min(500, len(raw))]),
			DurationMs: time.Since(startTime).Milliseconds(), Error: errMsg, Endpoint: baseURL + "/v1/chat/completions"})
		return nil, fmt.Errorf(errMsg)
	}

	var r openAIChatResp
	if err := json.Unmarshal(raw, &r); err != nil {
		GlobalLLMLog.Add(LLMLogEntry{Timestamp: time.Now(), Provider: "cloud:" + string(s.CloudBackend),
			Model: model, Prompt: string(promptJSON), Response: string(raw[:min(500, len(raw))]),
			DurationMs: time.Since(startTime).Milliseconds(), Error: fmt.Sprintf("json invalide: %v", err),
			Endpoint: baseURL + "/v1/chat/completions"})
		return nil, fmt.Errorf("réponse invalide: %w", err)
	}
	if r.Error != nil {
		GlobalLLMLog.Add(LLMLogEntry{Timestamp: time.Now(), Provider: "cloud:" + string(s.CloudBackend),
			Model: model, Prompt: string(promptJSON), Response: string(raw[:min(500, len(raw))]),
			DurationMs: time.Since(startTime).Milliseconds(), Error: "API error: " + r.Error.Message,
			Endpoint: baseURL + "/v1/chat/completions"})
		return nil, fmt.Errorf("API error: %s", r.Error.Message)
	}
	if len(r.Choices) == 0 {
		GlobalLLMLog.Add(LLMLogEntry{Timestamp: time.Now(), Provider: "cloud:" + string(s.CloudBackend),
			Model: model, Prompt: string(promptJSON), Response: string(raw[:min(500, len(raw))]),
			DurationMs: time.Since(startTime).Milliseconds(), Error: "réponse vide (0 choices)",
			Endpoint: baseURL + "/v1/chat/completions"})
		return nil, fmt.Errorf("réponse vide")
	}

	choice := r.Choices[0]
	durationMs := time.Since(startTime).Milliseconds()
	var promptTokens, completionTokens int
	if r.Usage != nil {
		promptTokens = r.Usage.PromptTokens; completionTokens = r.Usage.CompletionTokens
	}

	var resultText string
	var resultErr error
	switch choice.FinishReason {
	case "tool_calls":
		if len(choice.Message.ToolCalls) == 0 {
			resultErr = fmt.Errorf("finish_reason=tool_calls mais aucune tool_call retournée")
		} else {
			resultText = choice.Message.Content
		}
	case "stop":
		resultText = choice.Message.Content
	default:
		if choice.Message.Content != "" { resultText = choice.Message.Content } else {
			resultErr = fmt.Errorf("finish_reason inattendu: %s", choice.FinishReason)
		}
	}

	errMsg := ""
	if resultErr != nil { errMsg = resultErr.Error() }
	GlobalLLMLog.Add(LLMLogEntry{
		Timestamp: time.Now(), Provider: "cloud:" + string(s.CloudBackend), Model: model,
		Prompt: string(promptJSON), Response: resultText, FinishReason: choice.FinishReason,
		PromptTokens: promptTokens, CompletionTokens: completionTokens,
		DurationMs: durationMs, Error: errMsg, Endpoint: baseURL + "/v1/chat/completions",
	})

	if resultErr != nil { return nil, resultErr }
	return &RawResponse{Text: resultText, ToolCalls: choice.Message.ToolCalls}, nil
}

// ── Helpers ───────────────────────────────────────────────────────────────────

// isOllamaEndpoint détecte si l'URL cible l'API Ollama native.
func (p *NetworkProvider) isOllamaEndpoint(url string) bool {
	return strings.Contains(url, "11434") ||
		strings.Contains(url, "ollama") ||
		strings.HasSuffix(url, "/api")
}

// splitPromptForChat découpe le prompt monolithique en (system, user).
// Convention : la dernière ligne "Réponds:" (ou "**QUESTION:**") marque la frontière.
// Fallback : system vide — le ContextBuilder est l'unique source de vérité.
func splitPromptForChat(prompt string) (system, user string) {
	markers := []string{"\n**QUESTION:**\n", "\nRéponds:", "\n\nUser:"}
	for _, m := range markers {
		if idx := strings.LastIndex(prompt, m); idx >= 0 {
			system = strings.TrimSpace(prompt[:idx])
			user   = strings.TrimSpace(prompt[idx+len(m):])
			return
		}
	}
	// Fallback : system vide — pas de doublon avec le ContextBuilder
	return "", strings.TrimSpace(prompt)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
