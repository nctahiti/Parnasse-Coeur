package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nicol/parnasse-backend/internal/models"
)

// ============================================================================
// FileStorage - Hiérarchie: libraries/libraryID/etageres/etagereID/blocID/noteID.txt
// ============================================================================

type FileStorage struct {
	basePath   string
	instanceID string // UUID persistant de cette installation
}

func NewFileStorage(dataPath string) *FileStorage {
	// Toujours absolu — filepath.Rel() échoue si basePath est relatif
	if abs, err := filepath.Abs(dataPath); err == nil {
		dataPath = abs
	}
	os.MkdirAll(dataPath, 0755)
	instanceID, err := loadOrCreateInstanceID(dataPath)
	if err != nil {
		instanceID = "unknown"
	}
	return &FileStorage{basePath: dataPath, instanceID: instanceID}
}

// ============================================================================
// Helpers de chemins
// ============================================================================

func (fs *FileStorage) libraryDir(libraryID string) string {
	return filepath.Join(fs.basePath, "libraries", libraryID)
}

func (fs *FileStorage) etagereDir(libraryID, etagereID string) string {
	return filepath.Join(fs.libraryDir(libraryID), "etageres", etagereID)
}

func (fs *FileStorage) blocDir(libraryID, etagereID, blocID string) string {
	return filepath.Join(fs.etagereDir(libraryID, etagereID), blocID)
}

// BlocDir — exporté pour api_attach.go
func (fs *FileStorage) BlocDir(libraryID, etagereID, blocID string) string {
	return fs.blocDir(libraryID, etagereID, blocID)
}

// FilesDir — dossier plat des fichiers sources attachés pour une bibliothèque.
// Chemin : {basePath}/libraries/{libraryID}/files/
// UUID stable — le chemin ne change jamais même si la note est déplacée.
func (fs *FileStorage) FilesDir(libraryID string) string {
	return filepath.Join(fs.libraryDir(libraryID), "files")
}

// ============================================================================
// LIBRARIES (Level 0)
// ============================================================================

func (fs *FileStorage) ListLibraries() ([]models.Library, error) {
	dir := filepath.Join(fs.basePath, "libraries")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []models.Library{}, nil
		}
		return nil, err
	}

	var libraries []models.Library
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		// Ignorer les dossiers supprimés (.deleted) et les sauvegardes (BKP_)
		if strings.HasSuffix(entry.Name(), ".deleted") {
			continue
		}
		lib, err := fs.LoadLibraryMetadata(entry.Name())
		if err == nil {
			libraries = append(libraries, lib)
		}
	}
	if libraries == nil {
		libraries = []models.Library{}
	}
	return libraries, nil
}

func (fs *FileStorage) CreateLibrary(name, description string) (*models.Library, error) {
	return fs.CreateLibraryWithOwner(name, description, models.LibraryOwnerUser)
}

func (fs *FileStorage) CreateLibraryWithOwner(name, description string, owner models.LibraryOwner) (*models.Library, error) {
	id := uuid.New().String()
	lib := models.Library{
		ID:          id,
		Name:        name,
		Description: description,
		CreatedDate: time.Now(),
		UpdatedDate: time.Now(),
		InstanceID:  fs.instanceID,
		Owner:       owner,
	}

	os.MkdirAll(fs.libraryDir(id), 0755)
	if err := fs.SaveLibraryMetadata(lib); err != nil {
		return nil, err
	}
	// Initialiser les étagères système (Bureau, Miroir, Blocs perdus)
	if err := fs.EnsureSystemShelves(id); err != nil {
		return nil, fmt.Errorf("étagères système : %w", err)
	}
	return &lib, nil
}

func (fs *FileStorage) LoadLibraryMetadata(libraryID string) (models.Library, error) {
	metaPath := filepath.Join(fs.libraryDir(libraryID), ".metadata.json")
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return models.Library{}, err
	}
	var lib models.Library
	json.Unmarshal(data, &lib)
	return lib, nil
}

func (fs *FileStorage) SaveLibraryMetadata(lib models.Library) error {
	metaPath := filepath.Join(fs.libraryDir(lib.ID), ".metadata.json")
	data, _ := json.MarshalIndent(lib, "", "  ")
	return os.WriteFile(metaPath, data, 0644)
}

func (fs *FileStorage) UpdateLibrary(libraryID, name, description string) (*models.Library, error) {
	lib, err := fs.LoadLibraryMetadata(libraryID)
	if err != nil {
		return nil, err
	}
	if name != "" {
		lib.Name = name
	}
	if description != "" {
		lib.Description = description
	}
	lib.UpdatedDate = time.Now()
	return &lib, fs.SaveLibraryMetadata(lib)
}

func (fs *FileStorage) DeleteLibrary(libraryID string) error {
	dir := fs.libraryDir(libraryID)
	deletedDir := dir + ".deleted"
	return os.Rename(dir, deletedDir)
}

// ============================================================================
// ETAGERES (Level 1)
// ============================================================================

func (fs *FileStorage) ListEtageres(libraryID string) ([]models.Etagere, error) {
	dir := filepath.Join(fs.libraryDir(libraryID), "etageres")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []models.Etagere{}, nil
		}
		return nil, err
	}

	var etageres []models.Etagere
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		etagere, err := fs.LoadEtagereMetadata(libraryID, entry.Name())
		if err == nil {
			etageres = append(etageres, etagere)
		}
	}
	if etageres == nil {
		etageres = []models.Etagere{}
	}
	return etageres, nil
}

// CleanOrphanEtagereDirs supprime les dossiers d'étagères sans .metadata.json.
// Ces dossiers orphelins sont créés par des opérations interrompues et
// provoquent des doublons quand ensureShelves les ignore puis recrée.
func (fs *FileStorage) CleanOrphanEtagereDirs(libraryID string) {
	dir := filepath.Join(fs.libraryDir(libraryID), "etageres")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		metaPath := filepath.Join(dir, entry.Name(), ".metadata.json")
		if _, err := os.Stat(metaPath); os.IsNotExist(err) {
			fmt.Printf("[Storage] Nettoyage dossier étagère orphelin: %s/%s\n", libraryID[:8], entry.Name()[:8])
			os.RemoveAll(filepath.Join(dir, entry.Name()))
		}
	}
}

func (fs *FileStorage) CreateEtagere(libraryID, title, categoryID string) (*models.Etagere, error) {
	id := uuid.New().String()
	etagere := models.Etagere{
		ID:          id,
		LibraryID:   libraryID,
		Title:       title,
		CategoryID:  categoryID,
		Order:       0,
		CreatedDate: time.Now(),
		UpdatedDate: time.Now(),
	}

	os.MkdirAll(fs.etagereDir(libraryID, id), 0755)
	return &etagere, fs.SaveEtagereMetadata(etagere)
}

func (fs *FileStorage) LoadEtagereMetadata(libraryID, etagereID string) (models.Etagere, error) {
	metaPath := filepath.Join(fs.etagereDir(libraryID, etagereID), ".metadata.json")
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return models.Etagere{}, err
	}
	var etagere models.Etagere
	json.Unmarshal(data, &etagere)
	return etagere, nil
}

func (fs *FileStorage) SaveEtagereMetadata(etagere models.Etagere) error {
	metaPath := filepath.Join(fs.etagereDir(etagere.LibraryID, etagere.ID), ".metadata.json")
	data, _ := json.MarshalIndent(etagere, "", "  ")
	return os.WriteFile(metaPath, data, 0644)
}

// ============================================================================
// BLOCS (Level 2)
// ============================================================================

func (fs *FileStorage) ListBlocs(libraryID, etagereID string) ([]models.Bloc, error) {
	dir := fs.etagereDir(libraryID, etagereID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []models.Bloc{}, nil
		}
		return nil, err
	}

	var blocs []models.Bloc
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		bloc, err := fs.LoadBlocMetadata(libraryID, etagereID, entry.Name())
		if err == nil {
			blocs = append(blocs, bloc)
		}
	}
	if blocs == nil {
		blocs = []models.Bloc{}
	}
	return blocs, nil
}

func (fs *FileStorage) CreateBloc(libraryID, etagereID, title, category string) (*models.Bloc, error) {
	id := uuid.New().String()
	bloc := models.Bloc{
		ID:               id,
		EtagereID:        etagereID,
		Title:            title,
		Category:         category,
		Order:            0,
		Pinned:           false,
		LastAccessedDate: time.Now(),
		CreatedDate:      time.Now(),
		UpdatedDate:      time.Now(),
	}

	os.MkdirAll(fs.blocDir(libraryID, etagereID, id), 0755)
	return &bloc, fs.SaveBlocMetadata(libraryID, bloc)
}

func (fs *FileStorage) LoadBlocMetadata(libraryID, etagereID, blocID string) (models.Bloc, error) {
	metaPath := filepath.Join(fs.blocDir(libraryID, etagereID, blocID), ".metadata.json")
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return models.Bloc{}, err
	}
	var bloc models.Bloc
	json.Unmarshal(data, &bloc)
	return bloc, nil
}

func (fs *FileStorage) SaveBlocMetadata(libraryID string, bloc models.Bloc) error {
	metaPath := filepath.Join(fs.blocDir(libraryID, bloc.EtagereID, bloc.ID), ".metadata.json")
	data, _ := json.MarshalIndent(bloc, "", "  ")
	return os.WriteFile(metaPath, data, 0644)
}

// ============================================================================
// NOTES (Level 3)
// ============================================================================

func (fs *FileStorage) ListNotes(libraryID, etagereID, blocID string) ([]models.Note, error) {
	dir := fs.blocDir(libraryID, etagereID, blocID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []models.Note{}, nil
		}
		return nil, err
	}

	var notes []models.Note
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		// Ignorer les fichiers cachés (métadonnées, .metadata.json, etc.)
		if strings.HasPrefix(name, ".") {
			continue
		}
		switch {
		case strings.HasSuffix(name, ".txt"):
			noteID := strings.TrimSuffix(name, ".txt")
			note, err := fs.LoadNote(libraryID, etagereID, blocID, noteID)
			if err == nil {
				notes = append(notes, note)
			}
		case strings.HasSuffix(name, ".json"):
			// Notes Miroir (ink) en format JSON — produites par CreateNoteWithMetadata
			notePath := filepath.Join(dir, name)
			note, err := fs.loadNoteFromFile(notePath)
			if err == nil {
				notes = append(notes, *note)
			}
		}
	}
	if notes == nil {
		notes = []models.Note{}
	}
	sort.Slice(notes, func(i, j int) bool {
		if notes[i].PageNumber != notes[j].PageNumber {
			return notes[i].PageNumber < notes[j].PageNumber
		}
		return notes[i].CreatedDate.Before(notes[j].CreatedDate) // tiebreaker
	})
	return notes, nil
}

// CreateNote crée une note dans un bloc.
// insertAfterIndex = -1 → append en fin de bloc (comportement permissif par défaut)
// insertAfterIndex >= 0 → index visuel (0-based) de la note après laquelle insérer
// Les pageNumbers sont normalisés 0,1,2,… avant l'insertion (élimine les doublons hérités).
func (fs *FileStorage) CreateNote(libraryID, etagereID, blocID, title, content string, insertAfterIndex int) (*models.Note, error) {
	existing, _ := fs.ListNotes(libraryID, etagereID, blocID) // déjà trié par PageNumber

	// Normalise les pageNumbers existants en séquence propre 0,1,2,…
	for i, n := range existing {
		if n.PageNumber != i {
			existing[i].PageNumber = i
			_ = fs.SaveNote(libraryID, etagereID, blocID, existing[i])
		}
	}

	var newPage int
	if insertAfterIndex < 0 || len(existing) == 0 {
		// Append : position = nombre de notes existantes
		newPage = len(existing)
	} else {
		// Insertion à l'index visuel : décale toutes les notes après la position
		insertIdx := insertAfterIndex
		if insertIdx >= len(existing) {
			insertIdx = len(existing) - 1
		}
		newPage = insertIdx + 1
		for i := insertIdx + 1; i < len(existing); i++ {
			existing[i].PageNumber = i + 1
			_ = fs.SaveNote(libraryID, etagereID, blocID, existing[i])
		}
	}

	id := uuid.New().String()
	note := models.Note{
		ID:             id,
		BlocID:         blocID,
		Title:          title,
		Content:        content,
		PageNumber:     newPage,
		SourceFileType: "none",
		Tags:           []string{},
		CreatedDate:    time.Now(),
		UpdatedDate:    time.Now(),
		Metadata:       make(map[string]interface{}),
	}
	if err := fs.SaveNote(libraryID, etagereID, blocID, note); err != nil {
		return nil, err
	}
	fs.appendChangelog(libraryID, "note", id, ChangelogCreate)
	return &note, nil
}

func (fs *FileStorage) LoadNote(libraryID, etagereID, blocID, noteID string) (models.Note, error) {
	noteFile := filepath.Join(fs.blocDir(libraryID, etagereID, blocID), noteID+".txt")
	data, err := os.ReadFile(noteFile)
	if err != nil {
		return models.Note{}, err
	}

	content := string(data)
	fileInfo, _ := os.Stat(filepath.Join(fs.blocDir(libraryID, etagereID, blocID), noteID+".txt"))
	modTime := time.Now()
	if fileInfo != nil {
		modTime = fileInfo.ModTime()
	}
	note := models.Note{
		ID:             noteID,
		BlocID:         blocID,
		Title:          noteID,
		Content:        content,
		SourceFileType: "none",
		CreatedDate:    modTime, // sera écrasé si header présent
		UpdatedDate:    modTime,
		Metadata:       make(map[string]interface{}),
	}

	lines := strings.Split(content, "\n")
	contentStart := 0
	for i, line := range lines {
		if strings.HasPrefix(line, "# TITLE:") {
			note.Title = strings.TrimSpace(strings.TrimPrefix(line, "# TITLE:"))
		} else if strings.HasPrefix(line, "# TAGS:") {
			tags := strings.TrimSpace(strings.TrimPrefix(line, "# TAGS:"))
			if tags != "" {
				note.Tags = strings.Split(tags, ",")
				for j := range note.Tags {
					note.Tags[j] = strings.TrimSpace(note.Tags[j])
				}
			}
		} else if strings.HasPrefix(line, "# CREATED:") {
			dateStr := strings.TrimSpace(strings.TrimPrefix(line, "# CREATED:"))
			if t, err := time.Parse(time.RFC3339, dateStr); err == nil {
				note.CreatedDate = t
			}
		} else if strings.HasPrefix(line, "# UPDATED:") {
			dateStr := strings.TrimSpace(strings.TrimPrefix(line, "# UPDATED:"))
			if t, err := time.Parse(time.RFC3339, dateStr); err == nil {
				note.UpdatedDate = t
			}
		} else if strings.HasPrefix(line, "# PAGE:") {
			if n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "# PAGE:"))); err == nil {
				note.PageNumber = n
			}
		} else if strings.HasPrefix(line, "# SOURCE:") {
			note.SourceFileType = strings.TrimSpace(strings.TrimPrefix(line, "# SOURCE:"))
		} else if strings.HasPrefix(line, "# META:") {
			metaStr := strings.TrimSpace(strings.TrimPrefix(line, "# META:"))
			var meta map[string]interface{}
			if err := json.Unmarshal([]byte(metaStr), &meta); err == nil {
				note.Metadata = meta
			}
		} else if line == "---" {
			contentStart = i + 1
			break
		}
	}

	if contentStart > 0 {
		note.Content = strings.Join(lines[contentStart:], "\n")
	}

	return note, nil
}

func (fs *FileStorage) SaveNote(libraryID, etagereID, blocID string, note models.Note) error {
	noteFile := filepath.Join(fs.blocDir(libraryID, etagereID, blocID), note.ID+".txt")

	header := []string{
		fmt.Sprintf("# TITLE: %s", note.Title),
		fmt.Sprintf("# PAGE: %d", note.PageNumber),
		fmt.Sprintf("# TAGS: %s", strings.Join(note.Tags, ", ")),
		fmt.Sprintf("# CREATED: %s", note.CreatedDate.Format(time.RFC3339)),
		fmt.Sprintf("# UPDATED: %s", note.UpdatedDate.Format(time.RFC3339)),
		fmt.Sprintf("# SOURCE: %s", note.SourceFileType),
	}

	// Persister les métadonnées importantes en JSON sur une ligne
	if len(note.Metadata) > 0 {
		if metaJSON, err := json.Marshal(note.Metadata); err == nil {
			header = append(header, fmt.Sprintf("# META: %s", metaJSON))
		}
	}

	header = append(header, "---")
	fullContent := strings.Join(header, "\n") + "\n" + note.Content
	return os.WriteFile(noteFile, []byte(fullContent), 0644)
}

func (fs *FileStorage) UpdateNote(libraryID, etagereID, blocID, noteID, newTitle, newContent string, newTags []string) error {
	note, err := fs.LoadNote(libraryID, etagereID, blocID, noteID)
	if err != nil {
		return err
	}
	if newTitle != "" {
		note.Title = newTitle
	}
	if newContent != "" {
		note.Content = newContent
	}
	if newTags != nil {
		note.Tags = newTags
	}
	note.UpdatedDate = time.Now()
	if err := fs.SaveNote(libraryID, etagereID, blocID, note); err != nil {
		return err
	}
	fs.appendChangelog(libraryID, "note", noteID, ChangelogUpdate)
	return nil
}

func (fs *FileStorage) DeleteNote(libraryID, etagereID, blocID, noteID string) error {
	noteFile := filepath.Join(fs.blocDir(libraryID, etagereID, blocID), noteID+".txt")
	if err := os.Rename(noteFile, noteFile+".deleted"); err != nil {
		return err
	}
	fs.appendChangelog(libraryID, "note", noteID, ChangelogDelete)
	return nil
}

// MoveNote déplace une note vers un autre bloc (ou à une autre position dans le même bloc).
// insertAfterIndex : index visuel 0-based dans le bloc cible (-1 = append).
// Le bloc source est renormalisé après retrait. Le bloc cible est renormalisé avant insertion.
func (fs *FileStorage) MoveNote(
	srcLibID, srcEtgID, srcBlocID, noteID string,
	dstLibID, dstEtgID, dstBlocID string,
	insertAfterIndex int,
) (*models.Note, error) {
	// 1. Charger la note source
	note, err := fs.LoadNote(srcLibID, srcEtgID, srcBlocID, noteID)
	if err != nil {
		return nil, fmt.Errorf("note introuvable: %w", err)
	}

	sameBloc := srcBlocID == dstBlocID && srcEtgID == dstEtgID && srcLibID == dstLibID

	if sameBloc {
		// Réordonnancement dans le même bloc
		notes, _ := fs.ListNotes(srcLibID, srcEtgID, srcBlocID)
		// Normalise d'abord
		for i, n := range notes {
			notes[i].PageNumber = i
			_ = fs.SaveNote(srcLibID, srcEtgID, srcBlocID, notes[i])
			if n.ID == noteID {
				notes[i].PageNumber = i // maj locale
			}
		}
		// Retire la note de la liste
		var filtered []models.Note
		for _, n := range notes {
			if n.ID != noteID {
				filtered = append(filtered, n)
			}
		}
		// Calcule la nouvelle position
		// -2 = prepend (position 0), -1 = append, >= 0 = après cet index
		var target int
		switch {
		case insertAfterIndex == -2:
			target = 0
		case insertAfterIndex < 0 || insertAfterIndex+1 > len(filtered):
			target = len(filtered)
		default:
			target = insertAfterIndex + 1
		}
		// Insère à la bonne position et renormalise
		result := make([]models.Note, 0, len(filtered)+1)
		result = append(result, filtered[:target]...)
		note.PageNumber = target
		result = append(result, note)
		result = append(result, filtered[target:]...)
		for i := range result {
			result[i].PageNumber = i
			_ = fs.SaveNote(srcLibID, srcEtgID, srcBlocID, result[i])
		}
		note.PageNumber = target
		return &note, nil
	}

	// Blocs différents
	// 2. Déplacer le fichier physiquement
	srcFile := filepath.Join(fs.blocDir(srcLibID, srcEtgID, srcBlocID), noteID+".txt")
	dstDir := fs.blocDir(dstLibID, dstEtgID, dstBlocID)
	if err := os.MkdirAll(dstDir, 0755); err != nil {
		return nil, err
	}
	dstFile := filepath.Join(dstDir, noteID+".txt")
	if err := os.Rename(srcFile, dstFile); err != nil {
		return nil, fmt.Errorf("déplacement fichier échoué: %w", err)
	}

	// 3. Renormaliser le bloc source
	srcNotes, _ := fs.ListNotes(srcLibID, srcEtgID, srcBlocID)
	for i := range srcNotes {
		srcNotes[i].PageNumber = i
		_ = fs.SaveNote(srcLibID, srcEtgID, srcBlocID, srcNotes[i])
	}

	// 4. Insérer à la bonne position dans le bloc cible
	dstNotes, _ := fs.ListNotes(dstLibID, dstEtgID, dstBlocID)
	// Renormalise le bloc cible (la note est déjà présente via Rename, on la retire du calcul)
	var withoutMoved []models.Note
	for _, n := range dstNotes {
		if n.ID != noteID {
			withoutMoved = append(withoutMoved, n)
		}
	}
	var target int
	switch {
	case insertAfterIndex == -2:
		target = 0
	case insertAfterIndex < 0 || insertAfterIndex+1 > len(withoutMoved):
		target = len(withoutMoved)
	default:
		target = insertAfterIndex + 1
	}
	result := make([]models.Note, 0, len(withoutMoved)+1)
	result = append(result, withoutMoved[:target]...)
	note.BlocID = dstBlocID
	note.PageNumber = target
	note.UpdatedDate = time.Now()
	result = append(result, note)
	result = append(result, withoutMoved[target:]...)
	for i := range result {
		result[i].PageNumber = i
		_ = fs.SaveNote(dstLibID, dstEtgID, dstBlocID, result[i])
	}

	return &note, nil
}

// ============================================================================
// Index et Cache
// ============================================================================

func (fs *FileStorage) SaveIndex(filename string, data interface{}) error {
	indexPath := filepath.Join(fs.basePath, ".cache", filename)
	os.MkdirAll(filepath.Dir(indexPath), 0755)
	jsonData, _ := json.MarshalIndent(data, "", "  ")
	return os.WriteFile(indexPath, jsonData, 0644)
}

func (fs *FileStorage) LoadIndex(filename string, dest interface{}) error {
	indexPath := filepath.Join(fs.basePath, ".cache", filename)
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dest)
}

// BasePath retourne le chemin de base du storage (pour introspection)
func (fs *FileStorage) BasePath() string {
	return fs.basePath
}

// DataPath retourne le chemin racine du stockage.
func (fs *FileStorage) DataPath() string {
	return fs.basePath
}
