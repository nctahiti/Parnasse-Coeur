package models

import (
	"time"
)

// ============================================================================
// Core Models - Hiérarchie Bibliothèque → Étagère → Bloc → Note
// ============================================================================

// LibraryOwner identifie qui est responsable d'une Library.
//
// "user"  → notes de l'utilisateur humain — synchronisées entre instances.
// "agent" → mémoire opérationnelle de l'agent IA — locale à l'instance,
//            régénérée par l'agent présent sur chaque appareil, jamais synchronisée.
type LibraryOwner string

const (
	LibraryOwnerUser  LibraryOwner = "user"
	LibraryOwnerAgent LibraryOwner = "agent"
)

// Library représente une bibliothèque (niveau 0 de la hiérarchie)
type Library struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	CreatedDate time.Time    `json:"created_date"`
	UpdatedDate time.Time    `json:"updated_date"`

	// InstanceID : UUID de l'instance Cœur qui a créé cette Library.
	// Permet d'identifier l'origine des données lors d'une fusion multi-instances.
	InstanceID  string       `json:"instance_id,omitempty"`

	// Owner : "user" (sync) ou "agent" (local uniquement, jamais synchronisé).
	// Défaut "user" pour rétrocompatibilité (champ absent dans les anciennes Libraries).
	Owner       LibraryOwner `json:"owner,omitempty"`

	// Enrichissement semantique — alimente par le Jardinier (bottom-up)
	Tags    []string `json:"tags,omitempty"`
	Summary string   `json:"summary,omitempty"`
}

// Etagere représente une étagère (collection de blocs)
type Etagere struct {
	ID          string    `json:"id"`
	LibraryID   string    `json:"library_id"`
	Title       string    `json:"title"`
	CategoryID  string    `json:"category_id"`
	Order       int       `json:"order"`
	CreatedDate time.Time `json:"created_date"`
	UpdatedDate time.Time `json:"updated_date"`
	// Enrichissement sémantique — alimenté par l'enrichisseur bottom-up
	Tags    []string `json:"tags,omitempty"`
	Summary string   `json:"summary,omitempty"`
}

// Bloc représente un bloc-notes (collection de notes)
type Bloc struct {
	ID               string    `json:"id"`
	EtagereID        string    `json:"etagere_id"`
	Title            string    `json:"title"`
	Category         string    `json:"category"` // 'poetry', 'journal', 'research', etc.
	Order            int       `json:"order"`
	Pinned           bool      `json:"pinned"`
	LastViewedNoteID string    `json:"last_viewed_note_id"`
	LastAccessedDate time.Time `json:"last_accessed_date"`
	CreatedDate      time.Time `json:"created_date"`
	UpdatedDate      time.Time `json:"updated_date"`
	Description      string                 `json:"description"`
	Metadata         map[string]interface{} `json:"metadata,omitempty"`
	// Enrichissement sémantique — alimenté par l'enrichisseur bottom-up
	Tags    []string `json:"tags,omitempty"`
	Summary string   `json:"summary,omitempty"`
}

// Note représente une note (texte brut minimal)
type Note struct {
	ID             string                 `json:"id"`
	BlocID         string                 `json:"bloc_id"`
	Title          string                 `json:"title"`
	Content        string                 `json:"content"` // Texte brut ASCII
	PageNumber     int                    `json:"page_number"` // Ordre de tri
	SourceFileType string                 `json:"source_file_type"` // 'none', 'image', 'pdf', 'html'
	Tags           []string               `json:"tags"`
	CreatedDate    time.Time              `json:"created_date"`
	UpdatedDate    time.Time              `json:"updated_date"`
	Metadata       map[string]interface{} `json:"metadata"`
}

// ============================================================================
// Agent Memory Models
// ============================================================================

// MemoryTag représente une info taguée par l'agent
type MemoryTag struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"` // ex: "amour:thème", "symbolisme:eau"
	NoteID    string    `json:"note_id"`
	Excerpt   string    `json:"excerpt"` // Fragment du texte
	Context   string    `json:"context"` // Contexte complet de la phrase
	Sensitive bool      `json:"sensitive"` // Masqué à l'agent si true
	CreatedAt time.Time `json:"created_at"`
}

// ExchangeMessage représente un message dans la timeline
type ExchangeMessage struct {
	ID               string      `json:"id"`
	ExchangeIndex    int         `json:"exchange_index"`
	UserMessage      string      `json:"user_message"`
	AgentResponse    string      `json:"agent_response"`
	ContextBlocID    string      `json:"context_bloc_id"`
	ContextEtagereID string      `json:"context_etagere_id"`
	ContextLibraryID string      `json:"context_library_id"`
	ContextNoteID    string      `json:"context_note_id"`
	TagsExtracted    []MemoryTag `json:"tags_extracted"`
	Timestamp        time.Time   `json:"timestamp"`
}

// AgentMemory représente la mémoire globale de l'agent
type AgentMemory struct {
	Tags     []MemoryTag       `json:"tags"`
	Timeline []ExchangeMessage `json:"timeline"`
	LastSync time.Time         `json:"last_sync"`
	Version  string            `json:"version"`
}

// ============================================================================
// Agent Request/Response
// ============================================================================

// AgentRequest modélise une requête au système agent
type AgentRequest struct {
	UserMessage    string `json:"user_message"`
	ContextNoteID  string `json:"context_note_id"`
	ContextBlocID  string `json:"context_bloc_id"`
	ContextEtagere string `json:"context_etagere_id"`
	ContextLibrary string `json:"context_library_id"`
	CurrentView    string `json:"current_view"` // "note", "bloc", "etagere", "library"
	MaxMessages    int    `json:"max_messages"`
	UseMemory      bool   `json:"use_memory"`
	InternetMode   bool   `json:"internet_mode"`
	// ExtraContext — bloc de contexte pré-construit par le ContextBuilder.
	// Injecté dans le prompt avant le message utilisateur.
	ExtraContext   string `json:"-"`
}

// AgentAction représente une action exécutable proposée par l'agent.
// Flutter l'interprète et propose un bouton de confirmation avant d'agir.
type AgentAction struct {
	Type   string                 `json:"type"`   // "move_note", "create_note", "delete_note", ...
	Params map[string]interface{} `json:"params"` // paramètres spécifiques à l'action
	Label  string                 `json:"label"`  // texte du bouton de confirmation
}

// AgentResponse modélise la réponse de l'agent
type AgentResponse struct {
	ID             string       `json:"id"`
	Response       string       `json:"response"`
	Action         *AgentAction `json:"action,omitempty"` // nil = réponse texte pure
	TagsExtracted  []MemoryTag  `json:"tags_extracted"`
	Context        ContextData  `json:"context"`
	ProcessingTime int64        `json:"processing_time_ms"`
	Timestamp      time.Time    `json:"timestamp"`
}

// ContextData représente le contexte complet envoyé à l'agent
type ContextData struct {
	CurrentView     string            `json:"current_view"` // 'note', 'bloc', 'etagere', 'library'
	CurrentNote     *Note             `json:"current_note"`
	CurrentBloc     *Bloc             `json:"current_bloc"`
	RecentExchanges []ExchangeMessage `json:"recent_exchanges"`
	RelevantMemory  []MemoryTag       `json:"relevant_memory"`
}

// ============================================================================
// Markdown metadata pour files texte brut
// ============================================================================

type NoteMetadata struct {
	Title          string
	Tags           []string
	SourceFileType string
	CreatedDate    time.Time
	UpdatedDate    time.Time
}
