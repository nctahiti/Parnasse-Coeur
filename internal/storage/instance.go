package storage

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

const instanceFile = "_instance.json"

type instanceMeta struct {
	InstanceID string `json:"instance_id"`
}

// loadOrCreateInstanceID lit l'UUID de cette installation depuis _instance.json.
// Si le fichier n'existe pas (première exécution), génère un UUID v4 et le persiste.
//
// L'instance_id identifie une installation physique du Cœur — pas un utilisateur,
// pas une session. Il survit aux redémarrages et aux mises à jour.
// Utilisé lors de la synchronisation pour tracer l'origine des données.
func loadOrCreateInstanceID(dataPath string) (string, error) {
	path := filepath.Join(dataPath, instanceFile)

	data, err := os.ReadFile(path)
	if err == nil {
		var meta instanceMeta
		if json.Unmarshal(data, &meta) == nil && meta.InstanceID != "" {
			return meta.InstanceID, nil
		}
	}

	// Première exécution ou fichier corrompu → générer
	id := uuid.New().String()
	meta := instanceMeta{InstanceID: id}
	out, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(path, out, 0644); err != nil {
		return "", err
	}
	return id, nil
}
