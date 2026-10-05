package storage

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/nicol/parnasse-backend/internal/models"
)

const settingsFilename = "agent_settings.json"

// LoadAgentSettings charge les paramètres depuis le disque.
// Retourne les valeurs par défaut si le fichier n'existe pas encore.
// Merge également les secrets (secrets.json) dans le champ CloudAPIKey.
func (fs *FileStorage) LoadAgentSettings() (models.AgentSettings, error) {
	path := filepath.Join(fs.basePath, settingsFilename)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			s := models.DefaultSettings()
			fs.injectSecrets(&s)
			return s, nil
		}
		return models.DefaultSettings(), err
	}
	// Partir des defaults pour que les nouveaux champs soient initialisés
	s := models.DefaultSettings()
	if err := json.Unmarshal(data, &s); err != nil {
		return models.DefaultSettings(), err
	}
	// Injecter les secrets (priorité au fichier secrets.json sur le settings)
	fs.injectSecrets(&s)
	return s, nil
}

// injectSecrets merge les secrets stockés dans secrets.json vers AgentSettings.
// Si cloud_api_key est déjà définie dans settings, elle est remplacée par la valeur des secrets.
func (fs *FileStorage) injectSecrets(s *models.AgentSettings) {
	secrets, err := fs.LoadSecrets()
	if err != nil || secrets == nil {
		return
	}
	// Mapping des clés secrets → champs AgentSettings
	if key, ok := secrets["deepseek_api_key"]; ok && key != "" {
		s.CloudAPIKey = key
	}
	// xAI — la voix alternative du correcteur (grok)
	if key, ok := secrets["xai_api_key"]; ok && key != "" {
		s.CloudXAIKey = key
	}
	// Extensible : ajouter d'autres mappings ici (ollama_token, etc.)
}

// SaveAgentSettings persiste les paramètres sur le disque.
func (fs *FileStorage) SaveAgentSettings(s models.AgentSettings) error {
	path := filepath.Join(fs.basePath, settingsFilename)
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}
