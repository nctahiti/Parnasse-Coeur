package agent

// ============================================================================
// llm_log.go — Buffer circulaire des appels LLM (DeepSeek, Ollama…)
//
// Utilisé par le debug panel du Flutter pour afficher les échanges bruts
// avec l'API LLM. Permet à Nicolas de voir ce que le modèle reçoit et
// produit sans accéder au terminal.
// ============================================================================

import (
	"sync"
	"time"
)

// LLMLogEntry capture un appel LLM complet (requête + réponse).
type LLMLogEntry struct {
	Timestamp        time.Time `json:"timestamp"`
	Provider         string    `json:"provider"`
	Model            string    `json:"model"`
	Tag              string    `json:"tag,omitempty"`        // contexte : "tour 1", "chat", "tool_call"
	Prompt           string    `json:"prompt"`
	Response         string    `json:"response"`
	FinishReason     string    `json:"finish_reason,omitempty"`
	PromptTokens     int       `json:"prompt_tokens,omitempty"`
	CompletionTokens int       `json:"completion_tokens,omitempty"`
	DurationMs       int64     `json:"duration_ms"`
	Error            string    `json:"error,omitempty"`
	Endpoint         string    `json:"endpoint,omitempty"`
}

// LLMLogBuffer est un buffer circulaire thread-safe.
type LLMLogBuffer struct {
	mu      sync.Mutex
	entries []LLMLogEntry
	maxSize int
}

// GlobalLLMLog est le buffer partagé — accessible depuis tous les providers.
var GlobalLLMLog = NewLLMLogBuffer(100)

// NewLLMLogBuffer crée un nouveau buffer avec une capacité max.
func NewLLMLogBuffer(maxSize int) *LLMLogBuffer {
	return &LLMLogBuffer{
		entries: make([]LLMLogEntry, 0, maxSize),
		maxSize: maxSize,
	}
}

// Add ajoute une entrée au buffer (thread-safe).
// Ajoute automatiquement le tag LLMLogTag si la case est vide.
func (b *LLMLogBuffer) Add(entry LLMLogEntry) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry.Tag == "" && LLMLogTag != "" {
		entry.Tag = LLMLogTag
	}
	b.entries = append(b.entries, entry)
	if len(b.entries) > b.maxSize {
		b.entries = b.entries[len(b.entries)-b.maxSize:]
	}
}

// GetAll retourne une copie de toutes les entrées (thread-safe).
func (b *LLMLogBuffer) GetAll() []LLMLogEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	result := make([]LLMLogEntry, len(b.entries))
	copy(result, b.entries)
	return result
}

// Clear vide le buffer (thread-safe).
func (b *LLMLogBuffer) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.entries = b.entries[:0]
}

// Size retourne le nombre d'entrées (thread-safe).
func (b *LLMLogBuffer) Size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.entries)
}

// truncatePrompt est conservé pour compatibilité — renvoie le texte intégral.
func truncatePrompt(prompt string) string {
	return prompt
}

// truncateResponse est conservé pour compatibilité — renvoie le texte intégral.
func truncateResponse(response string) string {
	return response
}
