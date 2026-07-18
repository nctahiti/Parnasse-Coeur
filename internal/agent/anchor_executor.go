package agent

// ============================================================================
// anchor_executor.go — Exécution des ancres d'action Parnasse
//
// Actions supportées :
//   tag_note    — ajouter des tags à une note
//   create_note — créer une note dans un bloc
//   search      — recherche sémantique (injecte dans contexte suivant)
//   navigate    — signale une navigation (interprété par le client Flutter)
// ============================================================================

import (
	"fmt"
	"strings"

	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/storage"
)

// AnchorExecutor exécute les actions extraites d'une réponse modèle
type AnchorExecutor struct {
	storage *storage.FileStorage
}

func NewAnchorExecutor(s *storage.FileStorage) *AnchorExecutor {
	return &AnchorExecutor{storage: s}
}

// ExecutionResult résultat d'une action
type ExecutionResult struct {
	Action  string `json:"action"`
	Status  string `json:"status"` // "ok" | "error" | "deferred"
	Detail  string `json:"detail,omitempty"`
}

// Execute exécute une liste d'actions et retourne les résultats
func (e *AnchorExecutor) Execute(actions []AnchorAction, ctx ExecutionContext) []ExecutionResult {
	var results []ExecutionResult
	for _, a := range actions {
		results = append(results, e.executeOne(a, ctx))
	}
	return results
}

// ExecutionContext — contexte courant pour les actions relatives
type ExecutionContext struct {
	LibraryID string
	EtagereID string
	BlocID    string
	NoteID    string
}

func (e *AnchorExecutor) executeOne(a AnchorAction, ctx ExecutionContext) ExecutionResult {
	switch strings.ToLower(a.Action) {

	case "tag_note":
		return e.execTagNote(a, ctx)

	case "create_note":
		return e.execCreateNote(a, ctx)

	case "navigate":
		// Différé — interprété côté Flutter via EventChannel
		return ExecutionResult{Action: a.Action, Status: "deferred",
			Detail: fmt.Sprintf("target=%s", a.Target)}

	case "search":
		// Différé — le résultat sera injecté dans le prochain tour de boucle
		return ExecutionResult{Action: a.Action, Status: "deferred",
			Detail: fmt.Sprintf("query=%q", a.Query)}

	default:
		return ExecutionResult{Action: a.Action, Status: "error",
			Detail: fmt.Sprintf("action inconnue: %q", a.Action)}
	}
}

// ── tag_note ─────────────────────────────────────────────────────────────────

func (e *AnchorExecutor) execTagNote(a AnchorAction, ctx ExecutionContext) ExecutionResult {
	noteID := a.NoteID
	if noteID == "" { noteID = ctx.NoteID }
	if noteID == "" {
		return ExecutionResult{Action: "tag_note", Status: "error", Detail: "note_id manquant"}
	}
	if len(a.Tags) == 0 {
		return ExecutionResult{Action: "tag_note", Status: "error", Detail: "tags vides"}
	}

	// Résoudre note via storage (cherche dans toutes les bibliothèques si nécessaire)
	note, libID, etID, blID, err := e.resolveNote(noteID, ctx)
	if err != nil {
		return ExecutionResult{Action: "tag_note", Status: "error", Detail: err.Error()}
	}

	// Fusionner les tags (pas de doublons)
	existing := make(map[string]bool)
	for _, t := range note.Tags { existing[t] = true }
	for _, t := range a.Tags {
		if !existing[t] { note.Tags = append(note.Tags, t) }
	}

	if err := e.storage.UpdateNote(libID, etID, blID, noteID, note.Title, note.Content, note.Tags); err != nil {
		return ExecutionResult{Action: "tag_note", Status: "error", Detail: err.Error()}
	}

	return ExecutionResult{Action: "tag_note", Status: "ok",
		Detail: fmt.Sprintf("note %s — tags ajoutés: %s", noteID[:8], strings.Join(a.Tags, ", "))}
}

// ── create_note ───────────────────────────────────────────────────────────────

func (e *AnchorExecutor) execCreateNote(a AnchorAction, ctx ExecutionContext) ExecutionResult {
	libID := ctx.LibraryID
	etID  := ctx.EtagereID
	blID  := ctx.BlocID

	if libID == "" || etID == "" || blID == "" {
		return ExecutionResult{Action: "create_note", Status: "error",
			Detail: "contexte incomplet (library/etagere/bloc requis)"}
	}

	title := a.Title
	if title == "" { title = "Note de Geppetto" }

	created, err := e.storage.CreateNote(libID, etID, blID, title, a.Content, -1)
	if err != nil {
		return ExecutionResult{Action: "create_note", Status: "error", Detail: err.Error()}
	}

	return ExecutionResult{Action: "create_note", Status: "ok",
		Detail: fmt.Sprintf("note %s créée: %q", created.ID[:8], title)}
}

// ── Helpers ───────────────────────────────────────────────────────────────────

// resolveNote cherche une note par ID dans le contexte courant, puis dans toutes les biblis
func (e *AnchorExecutor) resolveNote(noteID string, ctx ExecutionContext) (models.Note, string, string, string, error) {
	// D'abord dans le contexte courant
	if ctx.LibraryID != "" && ctx.EtagereID != "" && ctx.BlocID != "" {
		if note, err := e.storage.LoadNote(ctx.LibraryID, ctx.EtagereID, ctx.BlocID, noteID); err == nil {
			return note, ctx.LibraryID, ctx.EtagereID, ctx.BlocID, nil
		}
	}

	// Sinon scan complet
	libs, _ := e.storage.ListLibraries()
	for _, lib := range libs {
		ets, _ := e.storage.ListEtageres(lib.ID)
		for _, et := range ets {
			blocs, _ := e.storage.ListBlocs(lib.ID, et.ID)
			for _, bl := range blocs {
				if note, err := e.storage.LoadNote(lib.ID, et.ID, bl.ID, noteID); err == nil {
					return note, lib.ID, et.ID, bl.ID, nil
				}
			}
		}
	}
	return models.Note{}, "", "", "", fmt.Errorf("note %s introuvable", noteID)
}
