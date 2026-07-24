// serre.go — La Serre du Jardinier
//
// La Serre est une bibliothèque à part entière où le Jardinier dépose
// ses récoltes : traces de résonance sémantique, idées oubliées,
// connexions entre notes et code.
//
// Chaque trace est une graine — elle peut germer ou rester en dormance.
// Le Jardinier ne juge pas, il sème.

package agent

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

const (
	// Noms canoniques pour find-or-create
	// (le storage génère des UUIDs, on cherche par nom)
	serreLibraryName = "Serre"
	serreLibraryDesc = "Le Jardinier dépose ici ses récoltes — traces de résonance, idées oubliées, connexions entre la pensée et le code."

	serreEtagereTitle = "Récoltes"
	serreEtagereDesc  = "Ce que le Jardinier a labouré dans les champs du scanner."

	serreIdeesBlocTitle = "Idées oubliées"
	serreIdeesBlocDesc  = "Des graines semées par le Jardinier : résonances entre notes et fichiers, intuitions qui attendent d'être récoltées."

	// Seuil de résonance : score > 0.75 = forte similarité sémantique
	resonanceThreshold = 0.75

	// Intervalle entre deux vérifications de résonance (goroutine fond)
	resonanceInterval = 30 * time.Second

	scannerBaseURL = "http://127.0.0.1:9999"
)

// ── Initialisation ──

// InitSerre trouve ou crée la Serre (bibliothèque + étagère + bloc).
// Utilise les noms canoniques, résout les vrais UUIDs du storage.
func (j *Jardinier) InitSerre() error {
	// 1. Bibliothèque Serre — trouver ou créer
	libID, err := j.findOrCreateLibrary(serreLibraryName, serreLibraryDesc)
	if err != nil {
		return fmt.Errorf("InitSerre: bibliothèque: %w", err)
	}
	j.serreLibraryID = libID

	// Nettoyer les dossiers d'étagères orphelins (sans .metadata.json)
	// pour éviter les doublons au redémarrage.
	j.storage.CleanOrphanEtagereDirs(libID)

	// 2. Étagère "Récoltes" — trouver ou créer
	etID, err := j.findOrCreateEtagere(libID, serreEtagereTitle)
	if err != nil {
		return fmt.Errorf("InitSerre: étagère: %w", err)
	}
	j.serreEtagereID = etID

	// 3. Bloc "Idées oubliées" — trouver ou créer
	blID, err := j.findOrCreateBloc(libID, etID, serreIdeesBlocTitle)
	if err != nil {
		return fmt.Errorf("InitSerre: bloc: %w", err)
	}
	j.serreIdeesBlocID = blID

	log.Printf("[Serre] Initialisée : lib=%s etag=%s bloc=%s",
		j.serreLibraryID[:8], j.serreEtagereID[:8], j.serreIdeesBlocID[:8])
	return nil
}

// findOrCreateLibrary cherche une bibliothèque par nom, ou en crée une.
func (j *Jardinier) findOrCreateLibrary(name, desc string) (string, error) {
	libs, err := j.storage.ListLibraries()
	if err != nil {
		return "", err
	}
	for _, lib := range libs {
		if lib.Name == name {
			log.Printf("[Serre] Bibliothèque '%s' trouvée : %s", name, lib.ID[:8])
			return lib.ID, nil
		}
	}
	// Pas trouvée — créer
	lib, err := j.storage.CreateLibraryWithOwner(name, desc, storageLibOwnerSystem)
	if err != nil {
		return "", fmt.Errorf("créer '%s': %w", name, err)
	}
	log.Printf("[Serre] Bibliothèque '%s' créée : %s", name, lib.ID[:8])
	return lib.ID, nil
}

// findOrCreateEtagere cherche une étagère par titre, ou en crée une.
func (j *Jardinier) findOrCreateEtagere(libID, title string) (string, error) {
	etageres, err := j.storage.ListEtageres(libID)
	if err != nil {
		return "", err
	}
	for _, et := range etageres {
		if et.Title == title {
			log.Printf("[Serre] Étagère '%s' trouvée : %s", title, et.ID[:8])
			return et.ID, nil
		}
	}
	et, err := j.storage.CreateEtagere(libID, title, "")
	if err != nil {
		return "", fmt.Errorf("créer étagère '%s': %w", title, err)
	}
	log.Printf("[Serre] Étagère '%s' créée : %s", title, et.ID[:8])
	return et.ID, nil
}

// findOrCreateBloc cherche un bloc par titre, ou en crée un.
func (j *Jardinier) findOrCreateBloc(libID, etID, title string) (string, error) {
	blocs, err := j.storage.ListBlocs(libID, etID)
	if err != nil {
		return "", err
	}
	for _, bl := range blocs {
		if bl.Title == title {
			log.Printf("[Serre] Bloc '%s' trouvé : %s", title, bl.ID[:8])
			return bl.ID, nil
		}
	}
	bl, err := j.storage.CreateBloc(libID, etID, title, "jardinier")
	if err != nil {
		return "", fmt.Errorf("créer bloc '%s': %w", title, err)
	}
	log.Printf("[Serre] Bloc '%s' créé : %s", title, bl.ID[:8])
	return bl.ID, nil
}

// ── Dépôt d'une trace ──

// Trace est une graine déposée par le Jardinier.
type Trace struct {
	SourceTitle string  `json:"source_title"` // titre de la note d'origine
	SourceID    string  `json:"source_id"`    // ID de la note d'origine
	FilePath    string  `json:"file_path"`    // chemin du fichier résonnant
	FileName    string  `json:"file_name"`    // nom du fichier résonnant
	Score       float64 `json:"score"`        // score de similarité
	Connexion   string  `json:"connexion"`    // phrase qui nomme la connexion
	CreatedAt   string  `json:"created_at"`   // timestamp ISO
	Tags        []string `json:"tags"`        // tags émergents
}

// deposerTrace crée une note dans Serre / Idées oubliées.
func (j *Jardinier) deposerTrace(trace Trace) error {
	title := fmt.Sprintf("🌱 %s ↔ %s", trace.SourceTitle, trace.FileName)
	content := fmt.Sprintf(`## Trace de résonance

**Source** : %s
**Fichier** : %s
**Score** : %.0f%%
**Connexion** : %s

*Déposé le %s*

---

*Cette trace a été semée par le Jardinier. Elle relie une pensée à un fichier qui en porte la même fréquence.*
`,
		trace.SourceTitle,
		trace.FilePath,
		trace.Score*100,
		trace.Connexion,
		trace.CreatedAt,
	)

	// Tags : source + résonance
	tags := append(trace.Tags, "jardinier", "résonance", "trace")
	if strings.HasSuffix(trace.FileName, ".go") {
		tags = append(tags, "go")
	} else if strings.HasSuffix(trace.FileName, ".md") {
		tags = append(tags, "markdown")
	} else if strings.HasSuffix(trace.FileName, ".py") {
		tags = append(tags, "python")
	}

	_, err := j.storage.CreateNote(j.serreLibraryID, j.serreEtagereID, j.serreIdeesBlocID, title, content, -1)
	if err != nil {
		return fmt.Errorf("déposer trace: %w", err)
	}

	log.Printf("[Serre] 🌱 Trace déposée : %s (%.0f%%)", title, trace.Score*100)
	return nil
}

// ── Recherche de résonance ──

// ScannerResult est un résultat de recherche du scanner.
type scannerResult struct {
	Path  string  `json:"path"`
	Name  string  `json:"name"`
	Score float64 `json:"score"`
}

// scannerSearchResponse est la réponse du scanner.
type scannerSearchResponse struct {
	Results []scannerResult `json:"results"`
}

// chercherResonance interroge le scanner pour trouver des fichiers
// qui résonnent sémantiquement avec le contenu donné.
func chercherResonance(query string, gravity float64) ([]scannerResult, error) {
	body := map[string]interface{}{
		"query":     query,
		"gravity":   gravity,
		"diversity": 0.7,
		"freshness": 0.0,
		"redundancy": 0.0,
		"mode":      "hybrid",
		"top_k":     5,
	}

	b, _ := json.Marshal(body)
	resp, err := http.Post(
		fmt.Sprintf("%s/search", scannerBaseURL),
		"application/json",
		strings.NewReader(string(b)),
	)
	if err != nil {
		return nil, fmt.Errorf("scanner injoignable: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		Results []struct {
			Path  string  `json:"path"`
			Name  string  `json:"name"`
			Score float64 `json:"score"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("décoder réponse scanner: %w", err)
	}

	files := make([]scannerResult, 0, len(result.Results))
	for _, r := range result.Results {
		if r.Score < resonanceThreshold {
			continue
		}
		files = append(files, scannerResult{
			Path:  r.Path,
			Name:  r.Name,
			Score: r.Score,
		})
	}
	return files, nil
}

// ── GenererConnexion — LLM pour nommer la connexion ──

// genererConnexion demande au LLM de nommer la connexion entre une note et un fichier.
// Si le LLM n'est pas disponible, retourne une phrase par défaut.
func (j *Jardinier) genererConnexion(noteTitle, noteContent, fileName, filePath string) string {
	// Version simple : pattern matching basé sur des mots-clés
	// (le LLM serait mieux mais on commence simple)
	noteLower := strings.ToLower(noteContent + " " + noteTitle)
	fileLower := strings.ToLower(fileName + " " + filePath)

	connexions := []string{
		"trame", "tisser", "fil", "toile", "nœud",
		"cycle", "flux", "rivière", "courant",
		"racine", "semer", "pousse", "forêt", "champ",
		"résonance", "écho", "vibration", "fréquence",
		"ombre", "lumière", "reflet", "miroir",
		"seuil", "porte", "passage", "horizon",
	}

	for _, mot := range connexions {
		if strings.Contains(noteLower, mot) && strings.Contains(fileLower, mot) {
			return fmt.Sprintf("Tous deux portent le mot « %s ». Le Jardinier perçoit une résonance.", mot)
		}
	}

	// Pattern par défaut
	return "Le Jardinier a trouvé une parenté sémantique entre cette pensée et ce fichier."
}

// ── Vérification de résonance (appelée après enrich) ──

// checkResonance est appelée après l'enrichissement d'une note.
// Si le contenu est significatif, elle interroge le scanner pour trouver
// des fichiers qui résonnent et dépose des traces dans la Serre.
func (j *Jardinier) checkResonance(job EnrichJob) {
	// Ne pas traiter les notes déjà dans la Serre (éviter les boucles)
	if job.LibraryID == j.serreLibraryID {
		return
	}

	// Contenu insuffisant
	content := job.Title + " " + job.Content
	if len(strings.Fields(content)) < 5 {
		return
	}

	// Interroger le scanner avec gravity=0.0 (résonance large)
	files, err := chercherResonance(content, 0.0)
	if err != nil {
		log.Printf("[Serre] scanner injoignable: %v", err)
		return
	}

	if len(files) == 0 {
		return
	}

	// Déposer une trace pour chaque fichier trouvé
	now := time.Now().Format(time.RFC3339)
	for _, f := range files {
		connexion := j.genererConnexion(job.Title, job.Content, f.Name, f.Path)
		trace := Trace{
			SourceTitle: job.Title,
			SourceID:    job.NoteID,
			FilePath:    f.Path,
			FileName:    f.Name,
			Score:       f.Score,
			Connexion:   connexion,
			CreatedAt:   now,
			Tags:        job.Tags,
		}
		if err := j.deposerTrace(trace); err != nil {
			log.Printf("[Serre] erreur dépôt: %v", err)
		}
	}
}

// ── Helpers ──

func isDuplicateError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already exists") ||
		strings.Contains(msg, "duplicate") ||
		strings.Contains(msg, "exists")
}

// storageLibOwnerSystem est le marqueur "system" pour les bibliothèques
// créées automatiquement.
const storageLibOwnerSystem = "system"

// ── Résomètre API — interroger le résomètre du scanner ──

// SearchResonance effectue une recherche paramétrée sur le scanner.
// exporté pour l'API REST.
func SearchResonance(query string, gravity float64, topK int) ([]map[string]interface{}, error) {
	body := map[string]interface{}{
		"query":      query,
		"gravity":    gravity,
		"diversity":  0.7,
		"freshness":  0.0,
		"redundancy": 0.0,
		"mode":       "hybrid",
		"top_k":      topK,
	}

	b, _ := json.Marshal(body)
	resp, err := http.Post(
		fmt.Sprintf("%s/search", scannerBaseURL),
		"application/json",
		strings.NewReader(string(b)),
	)
	if err != nil {
		return nil, fmt.Errorf("scanner Error: %w", err)
	}
	defer resp.Body.Close()

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode Error: %w", err)
	}

	results, _ := result["results"].([]interface{})
	out := make([]map[string]interface{}, 0, len(results))
	for _, r := range results {
		if rmap, ok := r.(map[string]interface{}); ok {
			out = append(out, rmap)
		}
	}
	return out, nil
}

// InitSerreIDs expose les IDs Serre pour l'API.
func (j *Jardinier) SerreLibraryID() string { return j.serreLibraryID }
func (j *Jardinier) SerreEtagereID() string { return j.serreEtagereID }
func (j *Jardinier) SerreIdeesBlocID() string { return j.serreIdeesBlocID }
