package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
)

const secretsFilename = "secrets.json"

// LoadSecrets charge le fichier secrets.json depuis le dataPath.
// Retourne un map vide si le fichier n'existe pas encore.
func (fs *FileStorage) LoadSecrets() (map[string]string, error) {
	path := filepath.Join(fs.basePath, secretsFilename)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	var secrets map[string]string
	if err := json.Unmarshal(data, &secrets); err != nil {
		return map[string]string{}, err
	}
	return secrets, nil
}

// SaveSecrets persiste le map dans secrets.json avec permissions 0600.
func (fs *FileStorage) SaveSecrets(secrets map[string]string) error {
	path := filepath.Join(fs.basePath, secretsFilename)
	data, err := json.MarshalIndent(secrets, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// SaveSecret écrit une clé unique dans secrets.json (merge partiel).
func (fs *FileStorage) SaveSecret(key, value string) error {
	secrets, err := fs.LoadSecrets()
	if err != nil {
		return err
	}
	secrets[key] = value
	return fs.SaveSecrets(secrets)
}

// DeleteSecret supprime une clé des secrets.
func (fs *FileStorage) DeleteSecret(key string) error {
	secrets, err := fs.LoadSecrets()
	if err != nil {
		return err
	}
	delete(secrets, key)
	return fs.SaveSecrets(secrets)
}
