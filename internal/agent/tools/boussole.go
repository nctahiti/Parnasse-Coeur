// =============================================================================
// boussole.go – Boussole de Geppetto : repères nommés pour naviguer l'Établi
// =============================================================================
//
// La boussole est une collection de repères nommés (bookmarks) qui associent
// des noms lisibles à des coordonnées (etagere_id, bloc_id) dans l'Établi.
//
// Résolution automatique : quand le modèle passe bloc_ref="nom" ou
// etagere_ref="nom" à un outil, le système résout le nom via la boussole
// et injecte l'UUID correspondant avant exécution.
//
// La persistance est déléguée via des callbacks (saveFn/loadFn) fournis
// par le constructeur (LoopEngine).
// =============================================================================

package tools

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// ── Types ────────────────────────────────────────────────────────────────────

// BoussoleEntry est un repère nommé dans la boussole de Geppetto.
type BoussoleEntry struct {
	Name        string `json:"nom"`
	EtagereID   string `json:"etagere_id,omitempty"`
	EtagereName string `json:"etagere,omitempty"`
	BlocID      string `json:"bloc_id,omitempty"`
	BlocName    string `json:"bloc,omitempty"`
	Description string `json:"description,omitempty"`
	CreatedAt   string `json:"cree_le,omitempty"`
}

// BoussoleData est la structure JSON pour la sérialisation.
type BoussoleData struct {
	Version   int                      `json:"version"`
	UpdatedAt string                   `json:"mise_a_jour"`
	Entries   map[string]BoussoleEntry `json:"entrees"`
}

// Boussole gère les repères nommés de Geppetto.
type Boussole struct {
	mu      sync.RWMutex
	entries map[string]BoussoleEntry
	dirty   bool

	saveFn func(string) error // sérialise et persiste le JSON
	loadFn func() (string, error) // charge et retourne le JSON
}

// ── Constructeur ─────────────────────────────────────────────────────────────

// NewBoussole crée une boussole vide.
// saveFn/loadFn sont fournis par le constructeur (LoopEngine) pour la persistance.
func NewBoussole(saveFn func(string) error, loadFn func() (string, error)) *Boussole {
	return &Boussole{
		entries: make(map[string]BoussoleEntry),
		dirty:   false,
		saveFn:  saveFn,
		loadFn:  loadFn,
	}
}

// ── Accès ─────────────────────────────────────────────────────────────────────

// Add ajoute ou met à jour un repère.
func (b *Boussole) Add(name, etagereID, etagereName, blocID, blocName, description string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.entries[name] = BoussoleEntry{
		Name:        name,
		EtagereID:   etagereID,
		EtagereName: etagereName,
		BlocID:      blocID,
		BlocName:    blocName,
		Description: description,
		CreatedAt:   time.Now().Format(time.RFC3339),
	}
	b.dirty = true
}

// Remove supprime un repère. Retourne false si introuvable.
func (b *Boussole) Remove(name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	_, ok := b.entries[name]
	if ok {
		delete(b.entries, name)
		b.dirty = true
	}
	return ok
}

// Get retourne un repère par son nom.
func (b *Boussole) Get(name string) (BoussoleEntry, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	e, ok := b.entries[name]
	return e, ok
}

// List retourne tous les repères (triés par nom).
func (b *Boussole) List() []BoussoleEntry {
	b.mu.RLock()
	defer b.mu.RUnlock()

	result := make([]BoussoleEntry, 0, len(b.entries))
	for _, e := range b.entries {
		result = append(result, e)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	return result
}

// Count retourne le nombre de repères.
func (b *Boussole) Count() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.entries)
}

// ── Résolution ───────────────────────────────────────────────────────────────

// ResolveRefs parcourt les arguments d'un appel outil et résout les *_ref
// en *_id via la boussole. Modifie args en place.
// Retourne une liste de résolutions effectuées (pour logging).
func (b *Boussole) ResolveRefs(args map[string]string) []string {
	b.mu.RLock()
	defer b.mu.RUnlock()

	var resolutions []string

	for k, v := range args {
		if !strings.HasSuffix(k, "_ref") {
			continue
		}
		base := strings.TrimSuffix(k, "_ref")
		targetKey := base + "_id"

		entry, ok := b.entries[v]
		if !ok {
			resolutions = append(resolutions, fmt.Sprintf("ref %q introuvable", v))
			continue
		}

		switch base {
		case "bloc":
			if entry.BlocID != "" {
				args[targetKey] = entry.BlocID
				delete(args, k)
				resolutions = append(resolutions, fmt.Sprintf("bloc_ref=%q → %s", v, entry.BlocID[:8]))
			}
		case "etagere":
			if entry.EtagereID != "" {
				args[targetKey] = entry.EtagereID
				delete(args, k)
				resolutions = append(resolutions, fmt.Sprintf("etagere_ref=%q → %s", v, entry.EtagereID[:8]))
			}
		default:
			// Résolution libre : priorité bloc puis étagère
			if entry.BlocID != "" {
				args[targetKey] = entry.BlocID
				delete(args, k)
				resolutions = append(resolutions, fmt.Sprintf("%s_ref=%q → bloc %s", base, v, entry.BlocID[:8]))
			} else if entry.EtagereID != "" {
				args[targetKey] = entry.EtagereID
				delete(args, k)
				resolutions = append(resolutions, fmt.Sprintf("%s_ref=%q → etagere %s", base, v, entry.EtagereID[:8]))
			}
		}
	}

	return resolutions
}

// ── Persistance ───────────────────────────────────────────────────────────────

// Serialize produit le JSON de toutes les entrées.
func (b *Boussole) Serialize() string {
	b.mu.RLock()
	defer b.mu.RUnlock()

	data := BoussoleData{
		Version:   1,
		UpdatedAt: time.Now().Format(time.RFC3339),
		Entries:   b.entries,
	}
	jsonBytes, _ := json.MarshalIndent(data, "", "  ")
	return string(jsonBytes)
}

// Deserialize charge le JSON dans les entrées.
func (b *Boussole) Deserialize(jsonStr string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	var data BoussoleData
	if err := json.Unmarshal([]byte(jsonStr), &data); err != nil {
		return fmt.Errorf("boussole: parse: %w", err)
	}
	if data.Entries != nil {
		b.entries = data.Entries
	}
	b.dirty = false
	return nil
}

// Sauvegarder écrit la boussole via saveFn si modifiée.
func (b *Boussole) Sauvegarder() error {
	b.mu.Lock()
	if !b.dirty {
		b.mu.Unlock()
		return nil
	}
	b.mu.Unlock()

	jsonStr := b.Serialize()
	return b.saveFn(jsonStr)
}

// Charger lit la boussole via loadFn.
func (b *Boussole) Charger() error {
	jsonStr, err := b.loadFn()
	if err != nil {
		return err
	}
	if jsonStr == "" {
		return nil // première utilisation
	}
	return b.Deserialize(jsonStr)
}
