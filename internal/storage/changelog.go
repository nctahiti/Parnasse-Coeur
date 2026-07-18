package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

const changelogFile = "_changelog.jsonl"

// ChangelogOp représente le type d'opération enregistrée.
type ChangelogOp string

const (
	ChangelogCreate ChangelogOp = "create"
	ChangelogUpdate ChangelogOp = "update"
	ChangelogDelete ChangelogOp = "delete"
)

// ChangelogEntry est une ligne du changelog (format JSONL — une ligne par entrée).
//
// Le changelog sert de delta entre deux syncs :
//   "donne-moi les entries après ce timestamp" → liste minimale à transférer.
//
// Il n'est jamais relu par le Cœur lui-même — c'est un artefact pour la sync.
// Taille typique : ~120 octets/ligne. 10 000 modifications ≈ 1.2 MB.
type ChangelogEntry struct {
	Op         ChangelogOp `json:"op"`
	EntityType string      `json:"entity_type"` // "note", "bloc", "etagere"
	EntityID   string      `json:"entity_id"`
	LibraryID  string      `json:"library_id"`
	InstanceID string      `json:"instance_id"`
	Timestamp  time.Time   `json:"ts"`
}

// appendChangelog ajoute une entrée au changelog de la Library.
// Non-bloquant en cas d'erreur — la sync est best-effort, pas critique.
func (fs *FileStorage) appendChangelog(libraryID, entityType, entityID string, op ChangelogOp) {
	entry := ChangelogEntry{
		Op:         op,
		EntityType: entityType,
		EntityID:   entityID,
		LibraryID:  libraryID,
		InstanceID: fs.instanceID,
		Timestamp:  time.Now().UTC(),
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	line = append(line, '\n')

	path := filepath.Join(fs.libraryDir(libraryID), changelogFile)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(line) //nolint:errcheck — best-effort
}
