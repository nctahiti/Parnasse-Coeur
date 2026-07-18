package storage

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/nicol/parnasse-backend/internal/models"
)

func (fs *FileStorage) contextPromptsPath() string {
	return filepath.Join(fs.basePath, "context_prompts.json")
}

// LoadContextPrompts charge les 7 templates de contexte.
// Retourne les defaults si le fichier n'existe pas.
func (fs *FileStorage) LoadContextPrompts() (models.ContextPrompts, error) {
	data, err := os.ReadFile(fs.contextPromptsPath())
	if os.IsNotExist(err) {
		return models.DefaultContextPrompts(), nil
	}
	if err != nil {
		return models.DefaultContextPrompts(), err
	}
	p := models.DefaultContextPrompts()
	if err := json.Unmarshal(data, &p); err != nil {
		return models.DefaultContextPrompts(), err
	}
	return p, nil
}

// SaveContextPrompts persiste les 7 templates sur le disque.
func (fs *FileStorage) SaveContextPrompts(p models.ContextPrompts) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(fs.contextPromptsPath(), data, 0644)
}
