package storage

// conversations.go — Persistance des conversations Geppetto
//
// Chaque conversation est une note dans l'étagère système conversations.
// context_key = identifiant stable dérivé du contexte Flutter (lib+note|bloc|etagere).
// Une note = un fil de conversation complet, format JSON.
//
// Hiérarchie :
//   __conversations__/
//     __tas__/               ← bloc unique
//       {context_key}.txt    ← note = historique JSON

import (
	"encoding/json"
	"fmt"
	"time"
)

const SysTitleConversations = "conversations"

// ConversationMessage — un tour de conversation
type ConversationMessage struct {
	Role      string          `json:"role"`                // "user" | "assistant"
	Content   string          `json:"content"`
	Timestamp time.Time       `json:"ts"`
	Steps     json.RawMessage `json:"steps,omitempty"`     // étapes de boucle (conservées brutes)
}

// EnsureConversationsShelf garantit l'existence de l'étagère conversations.
func (fs *FileStorage) EnsureConversationsShelf(libraryID string) (string, error) {
	id, err := fs.FindSystemShelf(libraryID, SysTitleConversations)
	if err != nil {
		return "", err
	}
	if id != "" {
		return id, nil
	}
	if err := fs.createSystemShelf(libraryID, SysTitleConversations, SysOrderMiroir+1); err != nil {
		return "", err
	}
	return fs.FindSystemShelf(libraryID, SysTitleConversations)
}

// LoadConversation charge l'historique d'une conversation par context_key.
// Retourne une liste vide si la conversation n'existe pas encore.
func (fs *FileStorage) LoadConversation(libraryID, contextKey string) ([]ConversationMessage, error) {
	etagereID, err := fs.EnsureConversationsShelf(libraryID)
	if err != nil {
		return nil, err
	}
	tasID, err := fs.EnsureTas(libraryID, etagereID)
	if err != nil {
		return nil, err
	}

	notes, err := fs.ListNotes(libraryID, etagereID, tasID)
	if err != nil {
		return nil, err
	}

	noteID := ""
	for _, n := range notes {
		if n.Title == contextKey {
			noteID = n.ID
			break
		}
	}
	if noteID == "" {
		return []ConversationMessage{}, nil // pas encore de conversation
	}

	note, err := fs.LoadNote(libraryID, etagereID, tasID, noteID)
	if err != nil {
		return nil, err
	}
	if note.Content == "" {
		return []ConversationMessage{}, nil
	}

	var msgs []ConversationMessage
	if err := json.Unmarshal([]byte(note.Content), &msgs); err != nil {
		return nil, fmt.Errorf("parse conversation: %w", err)
	}
	return msgs, nil
}

// SaveConversation persiste l'historique complet d'une conversation.
// Crée la note si elle n'existe pas, la met à jour sinon.
func (fs *FileStorage) SaveConversation(libraryID, contextKey string, msgs []ConversationMessage) error {
	etagereID, err := fs.EnsureConversationsShelf(libraryID)
	if err != nil {
		return err
	}
	tasID, err := fs.EnsureTas(libraryID, etagereID)
	if err != nil {
		return err
	}

	content, err := json.Marshal(msgs)
	if err != nil {
		return err
	}

	// Chercher note existante
	notes, err := fs.ListNotes(libraryID, etagereID, tasID)
	if err != nil {
		return err
	}
	for _, n := range notes {
		if n.Title == contextKey {
			return fs.UpdateNote(libraryID, etagereID, tasID, n.ID,
				contextKey, string(content), []string{"conversation", "geppetto"})
		}
	}

	// Créer
	_, err = fs.CreateNote(libraryID, etagereID, tasID, contextKey, string(content), -1)
	return err
}
