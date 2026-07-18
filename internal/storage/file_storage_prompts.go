package storage

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/nicol/parnasse-backend/internal/models"
)

func (fs *FileStorage) promptsPath() string {
	return filepath.Join(fs.basePath, "agent_prompts.json")
}

func (fs *FileStorage) LoadAgentPrompts() (models.AgentPrompts, error) {
	data, err := os.ReadFile(fs.promptsPath())
	if os.IsNotExist(err) {
		return models.AgentPrompts{}, nil
	}
	if err != nil {
		return models.AgentPrompts{}, err
	}
	var p models.AgentPrompts
	return p, json.Unmarshal(data, &p)
}

func (fs *FileStorage) SaveAgentPrompts(p models.AgentPrompts) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(fs.promptsPath(), data, 0644)
}
