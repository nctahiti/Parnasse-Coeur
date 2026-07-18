package hermes

// ============================================================================
// hermes.go — Le Messager
//
// Hermès voyage entre les environnements. Il porte la mémoire de l'agent
// d'un outil à l'autre sans jamais toucher à la bibliothèque personnelle
// de Nicolas.
//
// Structure dans Le Cœur :
//   Library  "{EnvName}"           ← ex: "Openclaw", "Cursor", "Terminal"
//   └── Étagère "ShelfParnasse"    ← présence de Parnasse dans cet env
//       └── Bloc "HermesBloc"      ← sessions + mémoires partagées
//           ├── Note turn-*        ← échanges de session
//           └── Note shared-*     ← mémoires explicitement partagées
//
// Règle fondamentale :
//   Hermès LIT la library Parnasse (RAG en lecture).
//   Hermès ÉCRIT uniquement dans la library de l'environnement cible.
// ============================================================================

import (
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/storage"
)

const (
	ShelfName = "ShelfParnasse" // nom de l'étagère dans la library env
	BlocName  = "HermesBloc"   // nom du bloc messager

	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleSystem    = "system"

	TagSharedMemory = "shared-memory"
	TagSession      = "hermes-session"
	TagTurn         = "hermes-turn"
)

// Hermes est le messager entre les environnements.
type Hermes struct {
	storage *storage.FileStorage
}

// New crée un Hermes attaché au storage du Cœur.
func New(s *storage.FileStorage) *Hermes {
	return &Hermes{storage: s}
}

// ── Structures ────────────────────────────────────────────────────────────────

// Env représente un environnement cible résolu (IDs prêts à l'emploi).
type Env struct {
	LibraryID  string
	EtagereID  string
	BlocID     string
	EnvName    string
}

// Turn est un échange dans une session.
type Turn struct {
	SessionID string
	TurnIndex int
	Role      string // user | assistant | system
	Content   string
	Surface   string    // parnasse | proxy | v1
	CreatedAt time.Time
}

// SharedMemory est une mémoire explicitement partagée entre Nicolas et l'agent.
type SharedMemory struct {
	Key       string
	Content   string
	Author    string // "user" | "agent"
	EnvName   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ── EnsureEnv — crée ou retrouve la structure pour un environnement ──────────

// EnsureEnv garantit que la library/étagère/bloc existent pour cet environnement.
// Idempotent — safe à appeler à chaque démarrage de session.
func (h *Hermes) EnsureEnv(envName string) (*Env, error) {
	// 1. Library
	libID, err := h.ensureLibrary(envName)
	if err != nil {
		return nil, fmt.Errorf("hermes ensureLibrary(%q): %w", envName, err)
	}

	// 2. Étagère ShelfParnasse
	etID, err := h.ensureEtagere(libID, ShelfName)
	if err != nil {
		return nil, fmt.Errorf("hermes ensureEtagere(%q): %w", ShelfName, err)
	}

	// 3. Bloc HermesBloc
	blocID, err := h.ensureBloc(libID, etID, BlocName)
	if err != nil {
		return nil, fmt.Errorf("hermes ensureBloc(%q): %w", BlocName, err)
	}

	env := &Env{
		LibraryID: libID,
		EtagereID: etID,
		BlocID:    blocID,
		EnvName:   envName,
	}
	log.Printf("[Hermes] env=%q ready lib=%s et=%s bloc=%s", envName, libID[:8], etID[:8], blocID[:8])
	return env, nil
}

func (h *Hermes) ensureLibrary(name string) (string, error) {
	libs, err := h.storage.ListLibraries()
	if err != nil {
		return "", err
	}
	for _, l := range libs {
		if strings.EqualFold(l.Name, name) {
			return l.ID, nil
		}
	}
	// Créer avec owner=agent — jamais synchronisée
	lib, err := h.storage.CreateLibraryWithOwner(
		name,
		fmt.Sprintf("Environnement Hermès — %s", name),
		models.LibraryOwnerAgent,
	)
	if err != nil {
		return "", err
	}
	log.Printf("[Hermes] library créée: %q (%s)", name, lib.ID[:8])
	return lib.ID, nil
}

func (h *Hermes) ensureEtagere(libraryID, title string) (string, error) {
	etageres, err := h.storage.ListEtageres(libraryID)
	if err != nil {
		return "", err
	}
	for _, e := range etageres {
		if e.Title == title {
			return e.ID, nil
		}
	}
	et, err := h.storage.CreateEtagere(libraryID, title, "hermes")
	if err != nil {
		return "", err
	}
	log.Printf("[Hermes] étagère créée: %q (%s)", title, et.ID[:8])
	return et.ID, nil
}

func (h *Hermes) ensureBloc(libraryID, etagereID, title string) (string, error) {
	blocs, err := h.storage.ListBlocs(libraryID, etagereID)
	if err != nil {
		return "", err
	}
	for _, b := range blocs {
		if b.Title == title {
			return b.ID, nil
		}
	}
	bloc, err := h.storage.CreateBloc(libraryID, etagereID, title, "hermes")
	if err != nil {
		return "", err
	}
	log.Printf("[Hermes] bloc créé: %q (%s)", title, bloc.ID[:8])
	return bloc.ID, nil
}

// ── Sessions ──────────────────────────────────────────────────────────────────

// NewSessionID génère un ID de session unique.
func NewSessionID() string {
	return uuid.New().String()
}

// WriteTurn persiste un tour de conversation dans HermesBloc.
func (h *Hermes) WriteTurn(env *Env, turn Turn) error {
	if turn.SessionID == "" {
		return fmt.Errorf("hermes WriteTurn: sessionID vide")
	}

	noteTitle := fmt.Sprintf("turn-%s-%03d-%s",
		turn.SessionID[:8], turn.TurnIndex, turn.Role)

	note := models.Note{
		ID:          uuid.New().String(),
		BlocID:      env.BlocID,
		Title:       noteTitle,
		Content:     turn.Content,
		PageNumber:  turn.TurnIndex,
		Tags:        []string{TagTurn, TagSession, "session:" + turn.SessionID, "role:" + turn.Role},
		CreatedDate: turn.CreatedAt,
		UpdatedDate: turn.CreatedAt,
		Metadata: map[string]interface{}{
			"hermes_type":  "turn",
			"session_id":   turn.SessionID,
			"turn_index":   turn.TurnIndex,
			"role":         turn.Role,
			"surface":      turn.Surface,
			"env":          env.EnvName,
		},
	}

	return h.storage.SaveNote(env.LibraryID, env.EtagereID, env.BlocID, note)
}

// ReadSession reconstruit l'historique d'une session dans l'ordre des tours.
func (h *Hermes) ReadSession(env *Env, sessionID string) ([]Turn, error) {
	notes, err := h.storage.ListNotes(env.LibraryID, env.EtagereID, env.BlocID)
	if err != nil {
		return nil, err
	}

	var turns []Turn
	for _, n := range notes {
		if n.Metadata == nil {
			continue
		}
		if n.Metadata["hermes_type"] != "turn" {
			continue
		}
		if n.Metadata["session_id"] != sessionID {
			continue
		}

		idx, _ := n.Metadata["turn_index"].(float64)
		role, _ := n.Metadata["role"].(string)
		surface, _ := n.Metadata["surface"].(string)

		turns = append(turns, Turn{
			SessionID: sessionID,
			TurnIndex: int(idx),
			Role:      role,
			Content:   n.Content,
			Surface:   surface,
			CreatedAt: n.CreatedDate,
		})
	}

	// Tri par index
	sort.Slice(turns, func(i, j int) bool {
		return turns[i].TurnIndex < turns[j].TurnIndex
	})

	return turns, nil
}

// ListSessions retourne les IDs de sessions actives dans un environnement.
func (h *Hermes) ListSessions(env *Env) ([]string, error) {
	notes, err := h.storage.ListNotes(env.LibraryID, env.EtagereID, env.BlocID)
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	var ids []string
	for _, n := range notes {
		if n.Metadata == nil || n.Metadata["hermes_type"] != "turn" {
			continue
		}
		sid, _ := n.Metadata["session_id"].(string)
		if sid != "" && !seen[sid] {
			seen[sid] = true
			ids = append(ids, sid)
		}
	}
	return ids, nil
}

// ── Mémoires partagées ────────────────────────────────────────────────────────

// WriteSharedMemory écrit ou met à jour une mémoire partagée.
// key = identifiant sémantique court, ex: "pref-offline-first", "decision-sandwich"
func (h *Hermes) WriteSharedMemory(env *Env, mem SharedMemory) error {
	if mem.Key == "" {
		mem.Key = uuid.New().String()[:8]
	}

	noteTitle := fmt.Sprintf("shared-%s", mem.Key)

	// Chercher si elle existe déjà (update)
	notes, _ := h.storage.ListNotes(env.LibraryID, env.EtagereID, env.BlocID)
	for _, n := range notes {
		if n.Title == noteTitle {
			n.Content = mem.Content
			n.UpdatedDate = time.Now()
			if n.Metadata == nil {
				n.Metadata = map[string]interface{}{}
			}
			n.Metadata["author"] = mem.Author
			n.Metadata["updated_at"] = time.Now().Format(time.RFC3339)
			return h.storage.SaveNote(env.LibraryID, env.EtagereID, env.BlocID, n)
		}
	}

	// Créer
	now := time.Now()
	note := models.Note{
		ID:          uuid.New().String(),
		BlocID:      env.BlocID,
		Title:       noteTitle,
		Content:     mem.Content,
		PageNumber:  9000, // mémoires partagées après les turns
		Tags:        []string{TagSharedMemory, "author:" + mem.Author, "key:" + mem.Key},
		CreatedDate: now,
		UpdatedDate: now,
		Metadata: map[string]interface{}{
			"hermes_type": "shared-memory",
			"key":         mem.Key,
			"author":      mem.Author,
			"env":         env.EnvName,
		},
	}
	return h.storage.SaveNote(env.LibraryID, env.EtagereID, env.BlocID, note)
}

// ReadSharedMemories retourne toutes les mémoires partagées d'un environnement.
func (h *Hermes) ReadSharedMemories(env *Env) ([]SharedMemory, error) {
	notes, err := h.storage.ListNotes(env.LibraryID, env.EtagereID, env.BlocID)
	if err != nil {
		return nil, err
	}

	var mems []SharedMemory
	for _, n := range notes {
		if n.Metadata == nil || n.Metadata["hermes_type"] != "shared-memory" {
			continue
		}
		key, _ := n.Metadata["key"].(string)
		author, _ := n.Metadata["author"].(string)
		mems = append(mems, SharedMemory{
			Key:       key,
			Content:   n.Content,
			Author:    author,
			EnvName:   env.EnvName,
			CreatedAt: n.CreatedDate,
			UpdatedAt: n.UpdatedDate,
		})
	}
	return mems, nil
}

// ── Helpers pour le proxy /v1 ─────────────────────────────────────────────────

// TurnsToMessages convertit les tours Hermès en format messages LLM.
// Compatible avec le format OpenAI (role + content).
func TurnsToMessages(turns []Turn) []map[string]string {
	msgs := make([]map[string]string, 0, len(turns))
	for _, t := range turns {
		msgs = append(msgs, map[string]string{
			"role":    t.Role,
			"content": t.Content,
		})
	}
	return msgs
}

// SharedMemoriesToBlock formate les mémoires partagées pour injection dans le prompt.
func SharedMemoriesToBlock(mems []SharedMemory) string {
	if len(mems) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("<hermes_memory>\n")
	for _, m := range mems {
		sb.WriteString(fmt.Sprintf("- [%s] %s\n", m.Author, m.Content))
	}
	sb.WriteString("</hermes_memory>")
	return sb.String()
}
