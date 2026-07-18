package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nicol/parnasse-backend/internal/models"
)

// ============================================================================
// file_storage_miroir.go — Extensions storage pour le pipeline Miroir
//
// Méthodes ajoutées sans toucher au file_storage.go existant :
//   - CreateNoteWithMetadata  : crée une note avec métadonnées Miroir
//   - FindEtagereForBloc      : résout l'étagère parente d'un bloc
//   - FindNotesByMetadata     : cherche les notes par clé/valeur dans Metadata
// ============================================================================

// CreateNoteWithMetadata crée une note avec un Metadata initial.
//
// Étend CreateNote sans le modifier — même pattern de fichier texte,
// métadonnées JSON dans Note.Metadata sérialisé à la fin.
//
// Les notes Miroir utilisent SourceFileType = "ink" pour que
// BlockView sache quel renderer utiliser.
func (fs *FileStorage) CreateNoteWithMetadata(
	libraryID, etagereID, blocID string,
	title, content string,
	tags []string,
	metadata map[string]interface{},
) (*models.Note, error) {

	blocs, err := fs.ListBlocs(libraryID, etagereID)
	if err != nil {
		return nil, err
	}
	// Vérifier que le bloc existe
	var blocFound bool
	for _, b := range blocs {
		if b.ID == blocID {
			blocFound = true
			break
		}
	}
	if !blocFound {
		return nil, os.ErrNotExist
	}

	// Compter les notes existantes pour le PageNumber
	existing, _ := fs.ListNotes(libraryID, etagereID, blocID)

	// Normalise les pageNumbers existants en séquence propre 0,1,2,…
	for i, n := range existing {
		if n.PageNumber != i {
			existing[i].PageNumber = i
			_ = fs.SaveNote(libraryID, etagereID, blocID, existing[i])
		}
	}

	now := time.Now()
	noteID := uuid.New().String()

	note := &models.Note{
		ID:             noteID,
		BlocID:         blocID,
		Title:          title,
		Content:        content,
		PageNumber:     len(existing), // 0-based, cohérent avec CreateNote
		SourceFileType: "ink", // renderer multi-source Flutter
		Tags:           tags,
		CreatedDate:    now,
		UpdatedDate:    now,
		Metadata:       metadata,
	}

	// Sérialiser et écrire le fichier
	noteDir := fs.blocDir(libraryID, etagereID, blocID)
	if err := os.MkdirAll(noteDir, 0755); err != nil {
		return nil, err
	}

	data, err := json.MarshalIndent(note, "", "  ")
	if err != nil {
		return nil, err
	}

	filePath := filepath.Join(noteDir, noteID+".json")
	if err := os.WriteFile(filePath, data, 0644); err != nil {
		return nil, err
	}

	return note, nil
}

// FindEtagereForBloc cherche l'étagère qui contient un bloc donné.
//
// Scan linéaire — acceptable pour la taille des bibliothèques Parnasse.
// [FUTURE] Si les bibliothèques grandissent : index bloc→étagère en mémoire.
func (fs *FileStorage) FindEtagereForBloc(libraryID, blocID string) (string, error) {
	etageres, err := fs.ListEtageres(libraryID)
	if err != nil {
		return "", err
	}
	for _, et := range etageres {
		blocs, err := fs.ListBlocs(libraryID, et.ID)
		if err != nil {
			continue
		}
		for _, b := range blocs {
			if b.ID == blocID {
				return et.ID, nil
			}
		}
	}
	return "", os.ErrNotExist
}

// FindNotesByMetadata retourne toutes les notes d'une bibliothèque
// dont Metadata[key] == value.
//
// Utilisé par GET /api/miroir/pending pour lister les notes en attente.
// Scan complet — appelé rarement (à la demande de la Singularité).
func (fs *FileStorage) FindNotesByMetadata(
	libraryID, key, value string,
) ([]NoteWithCoords, error) {

	var results []NoteWithCoords

	etageres, err := fs.ListEtageres(libraryID)
	if err != nil {
		return nil, err
	}

	for _, et := range etageres {
		blocs, _ := fs.ListBlocs(libraryID, et.ID)
		for _, bl := range blocs {
			notes, _ := fs.ListNotes(libraryID, et.ID, bl.ID)
			for _, note := range notes {
				if v, ok := note.Metadata[key]; ok {
					if sv, ok := v.(string); ok && sv == value {
						results = append(results, NoteWithCoords{
							Note:      note,
							LibraryID: libraryID,
							EtagereID: et.ID,
							BlocID:    bl.ID,
						})
					}
				}
			}
		}
	}

	return results, nil
}

// NoteWithCoords est une note accompagnée de ses coordonnées hiérarchiques.
// Nécessaire pour les opérations qui reçoivent un noteID sans contexte.
type NoteWithCoords struct {
	models.Note
	LibraryID string `json:"library_id"`
	EtagereID string `json:"etagere_id"`
	BlocID    string `json:"bloc_id"`
}

// noteFilesInBloc liste les fichiers .json d'un bloc.
// Utilisé en interne pour le scan de métadonnées.
func (fs *FileStorage) noteFilesInBloc(libraryID, etagereID, blocID string) ([]string, error) {
	dir := fs.blocDir(libraryID, etagereID, blocID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") &&
			!strings.HasPrefix(e.Name(), ".") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	return files, nil
}

// loadNoteFromFile lit et désérialise une note depuis son fichier JSON.
func (fs *FileStorage) loadNoteFromFile(path string) (*models.Note, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var note models.Note
	if err := json.Unmarshal(data, &note); err != nil {
		return nil, err
	}
	return &note, nil
}
