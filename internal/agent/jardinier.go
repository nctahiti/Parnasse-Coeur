package agent

// ============================================================================
// jardinier.go — Le Jardinier
//
// Deux canaux d'enrichissement :
//   Interne  (notes)   — tags + résumé des notes de la bibliothèque
//   Externe  (code)    — tags + résumé des fichiers scannés (code, docs)
//
// Principe : indexer là où la pensée entre, pas seulement là où la réponse vit.
// Une note sans tags reste dans son vecteur étroit — le Jardinier l'ouvre.
//
// Intégration :
//   1. Server crée un Jardinier au démarrage
//   2. createNote() envoie un EnrichJob dans le canal (non bloquant)
//   3. FileScanner appelle SubmitScan() pour chaque fichier indexé
//   4. Le Jardinier tourne en goroutine et traite les jobs en arrière-plan
// ============================================================================

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/nicol/parnasse-backend/internal/agent/tools"
	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/rag"
	"github.com/nicol/parnasse-backend/internal/storage"
)

const (
	minTags         = 3    // en dessous de ce seuil, le Jardinier enrichit
	jardinierCap    = 64   // taille du canal (notes en attente max)
	maxSectionChars = 3500 // caractères max par section (adapté à n_ctx 8192 de llama3.2)
)

// EnrichJob décrit une note à enrichir.
type EnrichJob struct {
	LibraryID string
	EtagereID string
	BlocID    string
	NoteID    string
	Title     string
	Content   string
	Tags      []string // tags actuels (peut être vide)
}

// hierarchyJob déclenche l'enrichissement d'un bloc ou d'une étagère.
// Le niveau est "bloc" ou "etagere".
type hierarchyJob struct {
	Level     string // "bloc" | "etagere"
	LibraryID string
	EtagereID string
	BlocID    string // vide si Level == "etagere"
}

// ScanJob décrit un fichier scanné (code, doc, vstar) à enrichir.
type ScanJob struct {
	NoteID    string
	Title     string
	Content   string
	Tags      []string
	LibraryID string
	EtagereID string
	BlocID    string
	FilePath  string // chemin absolu, utilisé comme contexte
}

// Jardinier enrichit les notes pauvres en tags après insertion,
// puis propage l'enrichissement vers les niveaux supérieurs (bloc → étagère).
// Deux canaux : notes (interne) + fichiers scannés (externe).
type Jardinier struct {
	jobs           chan EnrichJob
	hierarchyJobs  chan hierarchyJob
	scanJobs       chan ScanJob
	storage        *storage.FileStorage
	indexer        *rag.Indexer
	provider       LLMProvider
	settings       func() models.AgentSettings

	// Contrôle d'activation
	enabled      bool
	enabledMu    sync.RWMutex

	// Anti-doublon : évite de soumettre plusieurs fois la même note
	inFlight   map[string]bool
	inFlightMu sync.Mutex

	// Parseur auto-adaptatif : le modèle apprend son format au Jardinier
	formatProfile *FormatProfile
	formatParser  *FormatParser
	formatOnce    sync.Once

	// IDs réels (UUIDs) de la Serre — résolus au démarrage
	serreLibraryID   string
	serreEtagereID   string
	serreIdeesBlocID string
}

// NewJardinier crée un Jardinier. Appeler Start() pour lancer la goroutine.
func NewJardinier(
	s *storage.FileStorage,
	idx *rag.Indexer,
	p LLMProvider,
	settingsFn func() models.AgentSettings,
) *Jardinier {
	return &Jardinier{
		jobs:          make(chan EnrichJob, jardinierCap),
		hierarchyJobs: make(chan hierarchyJob, jardinierCap),
		scanJobs:      make(chan ScanJob, jardinierCap),
		inFlight:      make(map[string]bool),
		storage:       s,
		indexer:       idx,
		provider:      p,
		settings:      settingsFn,
	}
}

// Submit envoie une note dans la queue. Non bloquant — si le canal est plein,
// on log et on passe (on ne pénalise pas le POST /notes).
func (j *Jardinier) Submit(job EnrichJob) {
	if len(job.Tags) >= minTags {
		return // déjà assez de tags, rien à faire
	}
	// Note vide — inutile d'appeler le LLM pour tagger du vide.
	if strings.TrimSpace(job.Content) == "" {
		log.Printf("[Jardinier] note %s vide — enrichissement différé", job.NoteID[:8])
		return
	}

	// Anti-doublon : ignorer si déjà en cours de traitement
	j.inFlightMu.Lock()
	if j.inFlight[job.NoteID] {
		j.inFlightMu.Unlock()
		return
	}
	j.inFlight[job.NoteID] = true
	j.inFlightMu.Unlock()

	select {
	case j.jobs <- job:
		log.Printf("[Jardinier] note %s (%q) en attente d'enrichissement", job.NoteID[:8], job.Title)
	default:
		// Queue pleine — libérer le slot inFlight
		j.inFlightMu.Lock()
		delete(j.inFlight, job.NoteID)
		j.inFlightMu.Unlock()
		log.Printf("[Jardinier] queue pleine — note %s ignorée", job.NoteID[:8])
	}
}

// GetProvider expose le provider LLM du Jardinier (pour l'Enricher manuel).
func (j *Jardinier) GetProvider() LLMProvider {
	return j.provider
}

// Settings retourne les settings actuels du Jardinier (lus depuis le registre).
func (j *Jardinier) Settings() models.AgentSettings {
	return j.settings()
}

// SetEnabled active ou désactive le Jardinier.
// Quand désactivé, les nouveaux jobs sont ignorés (files non vidées).
func (j *Jardinier) SetEnabled(enabled bool) {
	j.enabledMu.Lock()
	defer j.enabledMu.Unlock()
	j.enabled = enabled
	if enabled {
		log.Println("[Jardinier] activé")
	} else {
		log.Println("[Jardinier] désactivé — les nouveaux jobs sont ignorés")
	}
}

// FormatParser retourne le parseur Ficelle appris (peut être nil avant le 1er appel).
func (j *Jardinier) FormatParser() *FormatParser {
	return j.formatParser
}

// IsEnabled retourne l'état d'activation.
func (j *Jardinier) IsEnabled() bool {
	j.enabledMu.RLock()
	defer j.enabledMu.RUnlock()
	return j.enabled
}

// SubmitScan envoie un fichier scanné dans la queue d'enrichissement.
// Non bloquant — si le canal est plein, le fichier est indexé sans enrichissement LLM.
// Les fichiers au contenu vide sont ignorés (comme Submit).
// Vérifie aussi que le Jardinier est activé.
func (j *Jardinier) SubmitScan(job ScanJob) {
	if strings.TrimSpace(job.Content) == "" {
		return // fichier vide — pas besoin d'enrichir
	}
	if !j.IsEnabled() {
		return // Jardinier désactivé — pas d'enrichissement
	}
	select {
	case j.scanJobs <- job:
	default:
		log.Printf("[Jardinier] scan queue pleine — fichier %s ignoré", job.Title)
	}
}

// Start lance les goroutines de traitement en arrière-plan.
func (j *Jardinier) Start() {
	// Initialiser la Serre (bibliothèque du Jardinier)
	if err := j.InitSerre(); err != nil {
		log.Printf("[Jardinier] Serre non initialisée: %v", err)
	} else {
		log.Println("[Jardinier] Serre prête — les récoltes seront déposées dans /Idées oubliées")
	}

	go j.loop()          // enrichissement des notes
	go j.hierarchyLoop() // enrichissement blocs + étagères (propagation vers le haut)
	go j.scanLoop()      // enrichissement des fichiers scannés (externe)
	log.Println("[Jardinier] démarré — enrichissement sémantique automatique actif")
}

// loop traite les jobs notes un à un.
func (j *Jardinier) loop() {
	for job := range j.jobs {
		time.Sleep(500 * time.Millisecond)
		j.enrich(job)
		// Libérer le slot inFlight après traitement
		j.inFlightMu.Lock()
		delete(j.inFlight, job.NoteID)
		j.inFlightMu.Unlock()
	}
}

// submitHierarchy enfile un job hiérarchique. Non bloquant.
func (j *Jardinier) submitHierarchy(job hierarchyJob) {
	select {
	case j.hierarchyJobs <- job:
		log.Printf("[Jardinier] %s '%s/%s' en attente d'enrichissement",
			job.Level, shorter(job.EtagereID), shorter(job.BlocID))
	default:
		log.Printf("[Jardinier] queue hiérarchie pleine — %s %s/%s ignoré",
			job.Level, shorter(job.EtagereID), shorter(job.BlocID))
	}
}

func shorter(s string) string {
	if len(s) > 8 { return s[:8] }
	return s
}

// hierarchyLoop traite les jobs blocs et étagères.
func (j *Jardinier) hierarchyLoop() {
	for job := range j.hierarchyJobs {
		time.Sleep(1 * time.Second) // priorité aux notes — les blocs peuvent attendre
		switch job.Level {
		case "bloc":
			j.enrichBloc(job)
		case "etagere":
			j.enrichEtagere(job)
		case "bibliotheque":
			j.enrichBibliotheque(job)
		}
	}
}

// enrichBloc lit tous les condensed_desc des notes du bloc, choisit le régime
// selon la respiration de la fenêtre, appelle le LLM, puis sauvegarde.
func (j *Jardinier) enrichBloc(job hierarchyJob) {
	libID, etID, blID := job.LibraryID, job.EtagereID, job.BlocID

	// 1. Charger le bloc pour récupérer les tags actuels et le titre
	bloc, err := j.storage.LoadBlocMetadata(libID, etID, blID)
	if err != nil {
		log.Printf("[Jardinier] bloc %s introuvable: %v", shorter(blID), err)
		return
	}

	// Vérifier l'état d'enrichissement
	if enrichissable, ok := bloc.Metadata["enrichissable"].(bool); ok && !enrichissable {
		log.Printf("[Jardinier] bloc %s exclu de l'enrichissement", shorter(blID))
		return
	}

	// 2. Lire toutes les notes du bloc
	notes, err := j.storage.ListNotes(libID, etID, blID)
	if err != nil {
		log.Printf("[Jardinier] list notes bloc %s: %v", shorter(blID), err)
		return
	}
	if len(notes) == 0 {
		return
	}

	// 3. Collecter les condensed_desc
	var summaries []string
	var titles []string
	for _, n := range notes {
		titles = append(titles, n.Title)
		if cd, ok := n.Metadata["condensed_desc"].(string); ok && strings.TrimSpace(cd) != "" {
			summaries = append(summaries, cd)
		}
	}
	if len(summaries) == 0 {
		log.Printf("[Jardinier] bloc %s — pas de condensed_desc, skip", shorter(blID))
		return
	}

	// 4. Assembler le contenu à résumer
	contenu := strings.Join(summaries, "\n")
	fenetre := FenetreParDefaut()

	// 5. Résumés adjacents (blocs voisins dans l'étagère)
	adjacents := j.blocsVoisins(libID, etID, blID)

	// 6. Choisir le régime
	regime := fenetre.Respire(contenu, adjacents.Gauche, adjacents.Droite)
	log.Printf("[Jardinier] bloc %s — régime=%s (%d notes, %d tokens estimés)",
		shorter(blID), regime.String(), len(summaries), estimerTokens(contenu))

	// 7. Appliquer le régime
	var allTags []string
	var allResumes []string
	seenTag := make(map[string]bool)
	settings := j.settings()

	switch regime {
	case RegimeSegmenter:
		// Régime 1 — segmentation avec chevauchement
		chunks := fenetre.Morceler(contenu)
		log.Printf("[Jardinier] bloc %s — morcelé en %d chunks", shorter(blID), len(chunks))
		for i, chunk := range chunks {
			ctxGauche := adjacents.Gauche
			if i > 0 && len(allResumes) > 0 {
				ctxGauche = allResumes[len(allResumes)-1] // résumé du chunk précédent = pont
			}
			prompt := j.buildBlocPromptAvecResumes(bloc.Title, titles, []string{chunk.Contenu}, ctxGauche, adjacents.Droite)
			raw, err := j.provider.Generate(prompt, settings)
			if err != nil {
				log.Printf("[Jardinier] LLM error chunk %d bloc %s: %v", i, shorter(blID), err)
				continue
			}
			tags, summary := j.parseResponse(raw)
			for _, t := range tags {
				k := strings.ToLower(t)
				if !seenTag[k] { seenTag[k] = true; allTags = append(allTags, t) }
			}
			if summary != "" {
				allResumes = append(allResumes, summary)
			}
		}

	case RegimeDirect:
		// Régime 2 — tout tient dans la fenêtre (comportement actuel)
		prompt := j.buildBlocPromptAvecResumes(bloc.Title, titles, summaries, adjacents.Gauche, adjacents.Droite)
		raw, err := j.provider.Generate(prompt, settings)
		if err != nil {
			log.Printf("[Jardinier] LLM error pour bloc %s: %v", shorter(blID), err)
			return
		}
		tags, summary := j.parseResponse(raw)
		for _, t := range tags {
			k := strings.ToLower(t)
			if !seenTag[k] { seenTag[k] = true; allTags = append(allTags, t) }
		}
		if summary != "" {
			allResumes = append(allResumes, summary)
		}

	case RegimeGrouper:
		// Régime 3 — notes courtes groupées (utilisé pour les blocs à nombreuses petites notes)
		groupes := fenetre.GrouperPourFenetre(summaries, adjacents.Gauche, adjacents.Droite)
		log.Printf("[Jardinier] bloc %s — %d groupes de notes", shorter(blID), len(groupes))
		for gi, groupe := range groupes {
			ctxGauche := adjacents.Gauche
			if gi > 0 && len(allResumes) > 0 {
				ctxGauche = allResumes[len(allResumes)-1]
			}
			prompt := j.buildBlocPromptAvecResumes(bloc.Title, titles, groupe, ctxGauche, adjacents.Droite)
			raw, err := j.provider.Generate(prompt, settings)
			if err != nil {
				log.Printf("[Jardinier] LLM error groupe %d bloc %s: %v", gi, shorter(blID), err)
				continue
			}
			tags, summary := j.parseResponse(raw)
			for _, t := range tags {
				k := strings.ToLower(t)
				if !seenTag[k] { seenTag[k] = true; allTags = append(allTags, t) }
			}
			if summary != "" {
				allResumes = append(allResumes, summary)
			}
		}
	}

	if len(allTags) == 0 {
		log.Printf("[Jardinier] aucun tag généré pour bloc %s", shorter(blID))
		return
	}

	// 8. Fusionner avec tags existants
	seen := make(map[string]bool)
	var merged []string
	for _, t := range bloc.Tags {
		k := strings.ToLower(strings.TrimSpace(t))
		if k != "" && !seen[k] { seen[k] = true; merged = append(merged, t) }
	}
	for _, t := range allTags {
		k := strings.ToLower(strings.TrimSpace(t))
		if k != "" && !seen[k] { seen[k] = true; merged = append(merged, t) }
	}

	// 9. Résumé final = concaténation des résumés partiels
	summary := strings.Join(allResumes, " | ")

	// 10. Sauvegarder
	bloc.Tags = merged
	bloc.Summary = summary
	if err := j.storage.SaveBlocMetadata(libID, bloc); err != nil {
		log.Printf("[Jardinier] save bloc %s: %v", shorter(blID), err)
		return
	}

	log.Printf("[Jardinier] bloc %s enrichi (régime=%s): %d tags, résumé %d chars",
		bloc.Title, regime.String(), len(merged), len(summary))

	// 11. Déclencher l'enrichissement de l'étagère parente
	j.submitHierarchy(hierarchyJob{
		Level:     "etagere",
		LibraryID: libID,
		EtagereID: etID,
	})
}

// enrichEtagere lit tous les Bloc.Summary de l'étagère, contextualise avec
// les étagères voisines, appelle le LLM, puis sauvegarde.
func (j *Jardinier) enrichEtagere(job hierarchyJob) {
	libID, etID := job.LibraryID, job.EtagereID

	etagere, err := j.storage.LoadEtagereMetadata(libID, etID)
	if err != nil {
		log.Printf("[Jardinier] étagère %s introuvable: %v", shorter(etID), err)
		return
	}

	blocs, err := j.storage.ListBlocs(libID, etID)
	if err != nil {
		log.Printf("[Jardinier] list blocs étagère %s: %v", shorter(etID), err)
		return
	}
	if len(blocs) == 0 { return }

	var summaries []string
	var names []string
	for _, b := range blocs {
		names = append(names, b.Title)
		if strings.TrimSpace(b.Summary) != "" {
			summaries = append(summaries, fmt.Sprintf("%s: %s", b.Title, b.Summary))
		}
	}
	if len(summaries) == 0 {
		log.Printf("[Jardinier] étagère %s — pas de résumés de blocs, skip", shorter(etID))
		return
	}

	// Résumés adjacents (étagères voisines)
	adjacents := j.etageresVoisines(libID, etID)

	prompt := j.buildEtagerePromptAvecResumes(etagere.Title, names, summaries, adjacents.Gauche, adjacents.Droite)
	settings := j.settings()
	raw, err := j.provider.Generate(prompt, settings)
	if err != nil {
		log.Printf("[Jardinier] LLM error pour étagère %s: %v", shorter(etID), err)
		return
	}

	tags, summary := ParseJardinierResponse(raw)
	if len(tags) == 0 {
		log.Printf("[Jardinier] aucun tag parsé pour étagère %s — réponse: %q", shorter(etID), raw[:min(80, len(raw))])
		return
	}

	seen := make(map[string]bool)
	var merged []string
	for _, t := range etagere.Tags {
		k := strings.ToLower(strings.TrimSpace(t))
		if k != "" && !seen[k] { seen[k] = true; merged = append(merged, t) }
	}
	for _, t := range tags {
		k := strings.ToLower(strings.TrimSpace(t))
		if k != "" && !seen[k] { seen[k] = true; merged = append(merged, t) }
	}

	etagere.Tags = merged
	etagere.Summary = summary
	if err := j.storage.SaveEtagereMetadata(etagere); err != nil {
		log.Printf("[Jardinier] save étagère %s: %v", shorter(etID), err)
		return
	}

	log.Printf("[Jardinier] étagère %s enrichie (contexte=%t/%t): %d tags, résumé %d chars",
		etagere.Title, adjacents.Gauche != "", adjacents.Droite != "", len(merged), len(summary))

	// Déclencher l'enrichissement de la bibliothèque parente
	j.submitHierarchy(hierarchyJob{
		Level:     "bibliotheque",
		LibraryID: libID,
	})
}

// enrichBibliotheque lit tous les Etagere.Summary de la bibliothèque, appelle le LLM,
// puis sauvegarde dans Library.Tags / Library.Summary.
func (j *Jardinier) enrichBibliotheque(job hierarchyJob) {
	libID := job.LibraryID

	library, err := j.storage.LoadLibraryMetadata(libID)
	if err != nil {
		log.Printf("[Jardinier] bibliothèque %s introuvable: %v", shorter(libID), err)
		return
	}

	etageres, err := j.storage.ListEtageres(libID)
	if err != nil {
		log.Printf("[Jardinier] list étagères bibliothèque %s: %v", shorter(libID), err)
		return
	}
	if len(etageres) == 0 { return }

	var summaries []string
	for _, e := range etageres {
		if strings.TrimSpace(e.Summary) != "" {
			summaries = append(summaries, fmt.Sprintf("%s: %s", e.Title, e.Summary))
		}
	}
	if len(summaries) == 0 {
		log.Printf("[Jardinier] bibliothèque %s — pas de résumés d'étagères, skip", shorter(libID))
		return
	}

	prompt := j.buildBibliothequePrompt(library.Name, summaries)
	settings := j.settings()
	raw, err := j.provider.Generate(prompt, settings)
	if err != nil {
		log.Printf("[Jardinier] LLM error pour bibliothèque %s: %v", shorter(libID), err)
		return
	}

	tags, summary := ParseJardinierResponse(raw)
	if len(tags) == 0 {
		log.Printf("[Jardinier] aucun tag parsé pour bibliothèque %s — réponse: %q", shorter(libID), raw[:min(80, len(raw))])
		return
	}

	seen := make(map[string]bool)
	var merged []string
	for _, t := range library.Tags {
		k := strings.ToLower(strings.TrimSpace(t))
		if k != "" && !seen[k] { seen[k] = true; merged = append(merged, t) }
	}
	for _, t := range tags {
		k := strings.ToLower(strings.TrimSpace(t))
		if k != "" && !seen[k] { seen[k] = true; merged = append(merged, t) }
	}

	library.Tags = merged
	library.Summary = summary
	if err := j.storage.SaveLibraryMetadata(library); err != nil {
		log.Printf("[Jardinier] save bibliothèque %s: %v", shorter(libID), err)
		return
	}

	log.Printf("[Jardinier] bibliothèque %s enrichie: %d tags, résumé %d chars",
		library.Name, len(merged), len(summary))
}

// buildBlocPrompt construit le prompt pour enrichir un bloc.
func (j *Jardinier) buildBlocPrompt(title string, titles, summaries []string) string {
	s := fmt.Sprintf("Bloc: %s\nNotes (%d):\n", title, len(titles))
	for i, t := range titles {
		s += fmt.Sprintf("  %d. %s\n", i+1, t)
	}
	s += fmt.Sprintf("\nRésumés des notes:\n")
	for i, cd := range summaries {
		if len(cd) > 200 { cd = cd[:200] + "…" }
		s += fmt.Sprintf("  %d. %s\n", i+1, cd)
	}
	s += `
@tag Une connexion sémantique transversale entre ces notes (3-6 mots)
@tag Une autre connexion transversale
@tag Encore une autre
@resume Le thème central du bloc en une phrase (max 300 caractères)

Écris UNIQUEMENT des lignes commençant par @tag ou @resume.
Pas d'autre texte. Pas de commentaire.
`
	return s
}

// buildEtagerePrompt construit le prompt pour enrichir une étagère.
func (j *Jardinier) buildEtagerePrompt(title string, names, summaries []string) string {
	s := fmt.Sprintf("Étagère: %s\nBlocs (%d):\n", title, len(names))
	for i, sm := range summaries {
		if len(sm) > 300 { sm = sm[:300] + "…" }
		s += fmt.Sprintf("  %d. %s\n", i+1, sm)
	}
	s += `
@tag Une connexion thématique entre ces blocs (3-6 mots)
@tag Une autre connexion
@tag Encore une autre
@resume Le thème de l'étagère en une phrase (max 300 caractères)

Écris UNIQUEMENT des lignes commençant par @tag ou @resume.
Pas d'autre texte. Pas de commentaire.
`
	return s
}

// buildBibliothequePrompt construit le prompt pour enrichir une bibliothèque.
func (j *Jardinier) buildBibliothequePrompt(title string, etageres []string) string {
	s := fmt.Sprintf("Bibliothèque: %s\nÉtagères:\n", title)
	for i, sm := range etageres {
		if len(sm) > 300 { sm = sm[:300] + "…" }
		s += fmt.Sprintf("  %d. %s\n", i+1, sm)
	}
	s += `
@tag Une connexion entre les thèmes des étagères (3-6 mots)
@tag Une autre connexion
@tag Encore une autre
@resume L'intention unificatrice de la bibliothèque en une phrase (max 300 caractères)

Écris UNIQUEMENT des lignes commençant par @tag ou @resume.
Pas d'autre texte. Pas de commentaire.
`
	return s
}

// ── Découpage des notes longues ──────────────────────────────────────────────

// section représente un fragment de texte avec son titre contextuel.
type section struct {
	Title   string
	Content string
}

// splitSections découpe un texte long en sections de max maxSectionChars.
// Stratégie :
//   1. Par titre markdown (## ou ###)
//   2. Par paragraphe (double \n)
//   3. Forcer la coupe au dernier espace.
// Chaque section garde son contexte : son titre (si headers) ou "section N".
func splitSections(content string) []section {
	if len(content) <= maxSectionChars {
		return []section{{Title: "", Content: content}}
	}

	// 1. Essayer les titres markdown
	var sections []section
	lines := strings.Split(content, "\n")
	var current section
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") || strings.HasPrefix(trimmed, "### ") {
			if current.Content != "" {
				sections = append(sections, current)
			}
			current = section{Title: trimmed, Content: ""}
		} else {
			if current.Content != "" {
				current.Content += "\n"
			}
			current.Content += line
		}
	}
	if current.Content != "" {
		sections = append(sections, current)
	}

	// 2. Si pas de titres, découper par paragraphes
	if len(sections) <= 1 {
		sections = nil
		paras := strings.Split(content, "\n\n")
		var buf strings.Builder
		secN := 0
		for _, p := range paras {
			if buf.Len()+len(p) > maxSectionChars && buf.Len() > 0 {
				secN++
				sections = append(sections, section{
					Title:   fmt.Sprintf("section %d", secN),
					Content: buf.String(),
				})
				buf.Reset()
			}
			if buf.Len() > 0 {
				buf.WriteString("\n\n")
			}
			buf.WriteString(p)
		}
		if buf.Len() > 0 {
			secN++
			sections = append(sections, section{
				Title:   fmt.Sprintf("section %d", secN),
				Content: buf.String(),
			})
		}
	}

	// 3. Si encore trop long, forcer la coupe au dernier espace avant maxSectionChars
	var final []section
	for _, s := range sections {
		if len(s.Content) <= maxSectionChars {
			final = append(final, s)
			continue
		}
		rest := s.Content
		secN := 0
		for len(rest) > maxSectionChars {
			cut := maxSectionChars
			for cut > maxSectionChars/2 && rest[cut] != ' ' {
				cut--
			}
			secN++
			t := s.Title
			if t != "" {
				t = fmt.Sprintf("%s (partie %d)", t, secN)
			}
			final = append(final, section{
				Title:   t,
				Content: rest[:cut],
			})
			rest = rest[cut:]
		}
		if len(rest) > 0 {
			final = append(final, section{
				Title:   s.Title,
				Content: rest,
			})
		}
	}

	return final
}

// ── Enrichissement avec découpage et prompt unique ─────────────────────────

// enrich demande au LLM des tags + résumé en un seul appel.
// Si la note est au format Clio (@question / @reponse), ne tagge que le dialogue.
func (j *Jardinier) enrich(job EnrichJob) {
	// ── 0. Recharger les tags actuels depuis le disque ────────────────────────
	if notes, err := j.storage.ListNotes(job.LibraryID, job.EtagereID, job.BlocID); err == nil {
		for _, n := range notes {
			if n.ID == job.NoteID {
				job.Tags = n.Tags
				break
			}
		}
	}
	if len(job.Tags) >= minTags {
		log.Printf("[Jardinier] note %s déjà enrichie (%d tags) — skip", job.NoteID[:8], len(job.Tags))
		return
	}

	// Détection format Clio : ne garder que @question + @reponse pour le LLM
	isClio := strings.HasPrefix(strings.TrimSpace(job.Content), "@question")
	content := job.Content
	if isClio {
		content = filterClioContent(job.Content)
		if strings.TrimSpace(content) == "" {
			log.Printf("[Jardinier] note %s — chronique sans dialogue, skip", job.NoteID[:8])
			return
		}
	}

	settings := j.settings()
	sections := splitSections(content)

	var allTags []string
	var allSummaries []string
	seenTag := make(map[string]bool)

	for idx, sec := range sections {
		secTitle := sec.Title
		sectionLabel := job.Title
		if secTitle != "" {
			sectionLabel = fmt.Sprintf("%s › %s", job.Title, secTitle)
		}
		if len(sections) > 1 {
			log.Printf("[Jardinier] note %s — section %d/%d: %s",
				job.NoteID[:8], idx+1, len(sections), secTitle)
		}

		// ── 1. Prompt adapté au format ────────────────────────────────────
		var prompt string
		if isClio {
			prompt = j.buildClioPrompt(sectionLabel, sec.Content, job.Tags)
		} else {
			prompt = j.buildTagPrompt(sectionLabel, sec.Content, job.Tags)
		}

		// ── 2. Appeler le LLM ───────────────────────────────────────────────
		raw, err := j.provider.Generate(prompt, settings)
		if err != nil {
			log.Printf("[Jardinier] LLM error section %d note %s: %v", idx, job.NoteID[:8], err)
			continue
		}

		// ── 3. Parser tags + résumé ─────────────────────────────────────────
		tags, summary := j.parseResponse(raw)
		if len(tags) == 0 {
			log.Printf("[Jardinier] aucun tag parsé section %d note %s — réponse: %q",
				idx, job.NoteID[:8], raw[:min(80, len(raw))])
			continue
		}

		for _, t := range tags {
			k := strings.ToLower(t)
			if !seenTag[k] {
				seenTag[k] = true
				allTags = append(allTags, t)
			}
		}
		if summary != "" {
			allSummaries = append(allSummaries, summary)
		}
	}

	if len(allTags) == 0 {
		log.Printf("[Jardinier] aucun tag généré pour note %s — abandon", job.NoteID[:8])
		return
	}

	log.Printf("[Jardinier] note %s (%q): %d tags, %d sections résumées",
		job.NoteID[:8], job.Title, len(allTags), len(allSummaries))

	// ── 4. Appliquer les tags via tag_note ──────────────────────────────────
	exec := tools.NewParnasseExecutor(j.storage, j.indexer)
	result := exec.Execute(tools.ToolCall{
		Tool: "tag_note",
		Args: map[string]string{
			"note_id":    job.NoteID,
			"library_id": job.LibraryID,
			"etagere_id": job.EtagereID,
			"bloc_id":    job.BlocID,
			"tags":       strings.Join(allTags, ", "),
		},
	})
	if !result.Success {
		log.Printf("[Jardinier] tag_note échoué pour note %s: %s", job.NoteID[:8], result.Error)
		// On continue — le condensed_desc et la propagation sont indépendants
	}

	// ── 5. Construire et sauvegarder condensed_desc ────────────────────────
	var condensed string
	if len(allSummaries) > 0 {
		condensed = strings.Join(allSummaries, " | ")
		if len(condensed) > 500 {
			condensed = condensed[:500]
		}
	}

	if condensed != "" {
		note, err := j.storage.LoadNote(job.LibraryID, job.EtagereID, job.BlocID, job.NoteID)
		if err != nil {
			log.Printf("[Jardinier] load note %s pour condensed_desc: %v", job.NoteID[:8], err)
		} else {
			if note.Metadata == nil {
				note.Metadata = make(map[string]interface{})
			}
			note.Metadata["condensed_desc"] = condensed
			if err := j.storage.SaveNote(job.LibraryID, job.EtagereID, job.BlocID, note); err != nil {
				log.Printf("[Jardinier] save condensed_desc pour note %s: %v", job.NoteID[:8], err)
			}
		}
	}

	// ── 6. Re-indexer avec contenu enrichi ──────────────────────────────────
	// Le contenu enrichi combine tags + condensed + original pour que
	// l'embedding capture la sémantique enrichie.
	enrichedContent := job.Content
	enrichmentPrefix := ""
	if len(allTags) > 0 {
		enrichmentPrefix += "[tags: " + strings.Join(allTags, ", ") + "]\n"
	}
	if condensed != "" {
		enrichmentPrefix += "[résumé: " + condensed + "]\n"
	}
	if enrichmentPrefix != "" {
		enrichedContent = enrichmentPrefix + "\n" + job.Content
	}

	j.indexer.Submit(rag.IndexJob{
		NoteID:    job.NoteID,
		LibraryID: job.LibraryID,
		EtagereID: job.EtagereID,
		BlocID:    job.BlocID,
		Title:     job.Title,
		Content:   enrichedContent,
		Tags:      allTags,
		UpdatedAt: time.Now(),
	})

	// ── 7. Propager vers le haut — déclencher l'enrichissement du bloc parent
	j.submitHierarchy(hierarchyJob{
		Level:     "bloc",
		LibraryID: job.LibraryID,
		EtagereID: job.EtagereID,
		BlocID:    job.BlocID,
	})

	// ── 8. Résonance — interroger le scanner pour des fichiers sémantiquement proches
	// Si trouvé, une trace est déposée dans Serre / Idées oubliées
	j.checkResonance(job)
}

// buildTagPrompt construit le prompt tags + résumé.
// Format minimal : tag1, tag2, tag3 || résumé
// Le LLM n'a qu'à lister des intentions, séparées par des virgules, puis un résumé après ||.
func (j *Jardinier) buildTagPrompt(sectionLabel, content string, existingTags []string) string {
	if len(content) > maxSectionChars {
		content = content[:maxSectionChars] + "…"
	}

	et := ""
	if len(existingTags) > 0 {
		et = fmt.Sprintf("\nDéjà nommé (ne pas répéter) : %s", strings.Join(existingTags, ", "))
	}

	return fmt.Sprintf(`Tu analyses des notes produites par reconnaissance d'écriture manuscrite (ML Kit).
Le contenu peut prendre trois formes. Adapte-toi :

1. TEXTE LIBRE — phrases normales.
   → Analyse sémantique classique.

2. ANCRES MDM — @mot ou @'mot{5s/120p} où :
   @ = ancre sémantique, le mot reconnu par ML Kit
   ' = l'apostrophe fait partie du mot (@'écrit = "écrit")
   {5s/120p} optionnel = 5 strokes, 120 points (métadonnées du geste d'écriture)
   Plusieurs ancres forment un CHAMP SÉMANTIQUE — une esquisse de pensée, pas une phrase.
   → Cherche l'intention derrière le groupe de mots. Les mots sont des balises de sens.

3. SIGNAL FAIBLE — très court, fragments, références à des fichiers.
   → Observe les répétitions, les motifs, la densité du geste (strokes/points).
   Formule une hypothèse minimale sans inventer de faits.

RÈGLE ABSOLUE : ne JAMAIS inventer de contenu externe. Ne pas citer de théorèmes,
d'événements historiques, de noms propres inconnus du texte. Reste dans le champ
sémantique SUGGÉRÉ par les ancres. Une esquisse ne devient pas un traité.

Circonscris cette note en trois intentions, de la plus précise à la plus générale,
suivies d'un résumé.

Format EXACT: intention précise, tension sémantique, thème traversant || résumé en deux ou trois phrases

Rien d'autre.%s

%s`, et, content)
}

// filterClioContent extrait uniquement @question et @reponse d'une chronique.
// Les @exploration / 🍞 (tours de boucle techniques) sont exclus du taggage.
func filterClioContent(content string) string {
	var out strings.Builder
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "@question ") || strings.HasPrefix(trimmed, "@reponse ") {
			out.WriteString(line)
			out.WriteByte('\n')
		}
	}
	return out.String()
}

// buildClioPrompt construit le prompt pour une chronique (dialogue).
// Ne tagge que l'intention (@question) et la réponse (@reponse).
func (j *Jardinier) buildClioPrompt(sectionLabel, content string, existingTags []string) string {
	if len(content) > maxSectionChars {
		content = content[:maxSectionChars] + "…"
	}

	et := ""
	if len(existingTags) > 0 {
		et = fmt.Sprintf("\nDéjà nommé (ne pas répéter) : %s", strings.Join(existingTags, ", "))
	}

	return fmt.Sprintf(`Voici un fil de discussion. L'intention exprimée et la réponse apportée forment un dialogue.

Circonscris l'échange en trois intentions, de la plus précise à la plus générale, suivies d'un résumé.

Format EXACT: intention précise, tension du dialogue, thème traversant || résumé en deux ou trois phrases

Rien d'autre.%s

%s`, et, content)
}

// ParseJardinierResponse extrait tags + résumé de la réponse LLM.
// Format attendu :
//   tags: tag1, tag2, tag3
//   resume: Une phrase de résumé.
// ── Canal externe : enrichissement des fichiers scannés ─────────────────────

// scanLoop traite les jobs de fichiers scannés un par un.
func (j *Jardinier) scanLoop() {
	for job := range j.scanJobs {
		time.Sleep(300 * time.Millisecond) // priorité moins forte que les notes
		j.enrichScan(job)
	}
}

// enrichScan enrichit un fichier scanné (code, doc) via un prompt adapté.
// Tags + résumé sont injectés dans le contenu et le fichier est ré-indexé.
func (j *Jardinier) enrichScan(job ScanJob) {
	if strings.TrimSpace(job.Content) == "" {
		return
	}

	// Découper si le fichier est long
	sections := splitSections(job.Content)
	settings := j.settings()

	var allTags []string
	var allSummaries []string
	seenTag := make(map[string]bool)

	for idx, sec := range sections {
		secLabel := job.Title
		if sec.Title != "" {
			secLabel = fmt.Sprintf("%s › %s", job.Title, sec.Title)
		}

		prompt := j.buildCodeTagPrompt(secLabel, sec.Content, job.FilePath)
		raw, err := j.provider.Generate(prompt, settings)
		if err != nil {
			log.Printf("[Jardinier] scan LLM error section %d fichier %s: %v", idx, job.Title, err)
			continue
		}

		tags, summary := j.parseResponse(raw)
		if len(tags) == 0 && summary == "" {
			log.Printf("[Jardinier] scan aucune réponse valide pour %s — skip", job.Title)
			continue
		}

		for _, t := range tags {
			k := strings.ToLower(t)
			if !seenTag[k] {
				seenTag[k] = true
				allTags = append(allTags, t)
			}
		}
		if summary != "" {
			allSummaries = append(allSummaries, summary)
		}
	}

	if len(allTags) == 0 && len(allSummaries) == 0 {
		return
	}

	// Re-indexer avec contenu enrichi (comme pour les notes)
	enrichedContent := job.Content
	prefix := ""
	if len(allTags) > 0 {
		prefix += "[tags: " + strings.Join(allTags, ", ") + "]\n"
	}
	if len(allSummaries) > 0 {
		prefix += "[file: " + strings.Join(allSummaries, " | ") + "]\n"
	}
	if prefix != "" {
		enrichedContent = prefix + "\n" + job.Content
	}

	j.indexer.Submit(rag.IndexJob{
		NoteID:    job.NoteID,
		LibraryID: job.LibraryID,
		EtagereID: job.EtagereID,
		BlocID:    job.BlocID,
		Title:     job.Title,
		Content:   enrichedContent,
		Tags:      allTags,
		UpdatedAt: time.Now(),
	})

	log.Printf("[Jardinier] fichier %s enrichi: %d tags, %d chars résumé",
		job.Title, len(allTags), len(allSummaries))
}

// buildCodeTagPrompt construit le prompt pour un fichier scanné (code/doc).
// Demande le rôle du fichier, les patterns, les décisions techniques.
func (j *Jardinier) buildCodeTagPrompt(sectionLabel, content, filePath string) string {
	if len(content) > maxSectionChars {
		content = content[:maxSectionChars] + "…"
	}

	return fmt.Sprintf(`Analyse cet extrait de code ou documentation.

@tag Le rôle ou la responsabilité de ce code (3-6 mots)
@tag Un pattern ou décision technique visible
@tag Le problème qu'il résout (pas comment il le fait)
@resume Rôle et intention de ce code en une phrase.

Écris UNIQUEMENT des lignes commençant par @tag ou @resume.
Pas d'autre texte. Pas de commentaire.

Fichier : %s
Section : %s

Contenu :
%s`, filePath, sectionLabel, content)
}

func ParseJardinierResponse(raw string) (tags []string, summary string) {
	// Parseur universel — accepte les formats natifs de Mistral et llama3.2,
	// le format ||, et le format @tag/@resume.

	cleaned := raw

	// 1. Format ligne par ligne (Mistral, llama3.2 natif)
	//    Intention précise : X / Tension sémantique : Y / Résumé : Z
	inTagSection := false
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)

		// Capturer @tag ou @resume (fallback)
		if strings.HasPrefix(line, "@tag ") {
			tag := strings.TrimSpace(line[5:])
			tag = strings.Trim(tag, `"'.,;:!?*`)
			if len(tag) > 2 {
				tags = append(tags, tag)
			}
			continue
		}
		if strings.HasPrefix(line, "@resume ") {
			summary = strings.TrimSpace(line[8:])
			summary = strings.Trim(summary, `"'*`)
			continue
		}

		// Détecter section tags (intention, tension, thème)
		if strings.Contains(lower, "intention") || strings.Contains(lower, "tension") || strings.Contains(lower, "thème") || strings.Contains(lower, "theme") {
			inTagSection = true
			// Extraire le tag après ":" — mais pas la phrase entière
			if idx := strings.Index(line, ":"); idx >= 0 {
				after := strings.TrimSpace(line[idx+1:])
				after = strings.Trim(after, `*"'.,;:!? `)
				// Prendre les 6 premiers mots comme tag, pas la phrase entière
				words := strings.Fields(after)
				if len(words) > 6 {
					after = strings.Join(words[:6], " ")
				}
				if len(after) > 2 {
					tags = append(tags, after)
				}
			}
			continue
		}

		// Détecter section résumé
		if strings.Contains(lower, "résumé") || strings.Contains(lower, "resume") {
			inTagSection = false
			if idx := strings.Index(line, ":"); idx >= 0 {
				summary = strings.TrimSpace(line[idx+1:])
				summary = strings.Trim(summary, `*"'`)
			}
			continue
		}

		// En mode capture tags : lignes après les sections d'intention
		if inTagSection {
			tag := strings.TrimLeft(line, "*-•1234567890. )	")
			tag = strings.TrimSpace(tag)
			tag = strings.Trim(tag, `*"'.,;:!? `)
			if len(tag) > 2 {
				tags = append(tags, tag)
			}
		}
	}

	// Si on a déjà un résumé, on a fini
	if summary != "" {
		return
	}

	// 2. Fallback : format || (prompt format EXACT)
	singleLine := strings.ReplaceAll(strings.ReplaceAll(cleaned, "\n", " "), "  ", " ")
	if idx := strings.Index(singleLine, "||"); idx >= 0 {
		left := strings.TrimSpace(singleLine[:idx])
		summary = strings.TrimSpace(singleLine[idx+2:])
		for _, t := range strings.Split(left, ",") {
			t = strings.TrimSpace(t)
			t = strings.Trim(t, `*"'.,;:!?- `)
			if len(t) > 2 {
				tags = append(tags, t)
			}
		}
	}

	return
}

// ── Parseur auto-adaptatif ─────────────────────────────────────────────────

// learnFormat demande au modèle un exemple de réponse, en extrait le format,
// et configure le parseur pour tous les appels futurs. Appelé une seule fois
// (sync.Once), au premier enrichissement.
func (j *Jardinier) learnFormat() {
	settings := j.settings()
	modelName := settings.Model
	if modelName == "" {
		modelName = "unknown"
	}

	// Prompt IDENTIQUE à buildTagPrompt mais avec un exemple concret.
	// Pour que le modèle produise le MÊME format que lors de l'enrichissement.
	discoveryPrompt := fmt.Sprintf(`Tu analyses des notes produites par reconnaissance d'écriture manuscrite (ML Kit).
Le contenu peut prendre trois formes. Adapte-toi :

1. TEXTE LIBRE — phrases normales.
   → Analyse sémantique classique.

2. ANCRES MDM — @mot ou @'mot{5s/120p} où :
   @ = ancre sémantique, le mot reconnu par ML Kit
   Plusieurs ancres forment un CHAMP SÉMANTIQUE — une esquisse de pensée.

3. SIGNAL FAIBLE — très court, fragments.
   → Formule une hypothèse minimale sans inventer.

RÈGLE ABSOLUE : ne JAMAIS inventer de contenu externe.

Circonscris cette note en trois intentions, de la plus précise à la plus générale,
suivies d'un résumé.

Format EXACT: intention précise, tension sémantique, thème traversant || résumé en deux ou trois phrases

Rien d'autre.

le geste de l'écriture manuscrite comme une trace poétique entre la pensée et le papier`)

	resp, err := j.provider.Generate(discoveryPrompt, settings)
	if err != nil {
		log.Printf("[Jardinier] learnFormat: échec appel LLM: %v", err)
		return
	}

	extractor := &FormatExtractor{}
	profile, err := extractor.Extract(modelName, resp)
	if err != nil {
		log.Printf("[Jardinier] learnFormat: échec extraction: %v — fallback ParseJardinierResponse", err)
		return
	}

	j.formatProfile = profile
	j.formatParser = &FormatParser{Profile: profile}
	log.Printf("[Jardinier] format appris de %s: tags=%v résumé=%v multiligne=%v",
		modelName, profile.TagMarkers, profile.SummaryMarkers, profile.TagMultiline)
}

// parseResponse parse une réponse LLM avec le parseur adaptatif si disponible,
// sinon utilise le parseur universel ParseJardinierResponse.
func (j *Jardinier) parseResponse(raw string) (tags []string, summary string) {
	j.formatOnce.Do(j.learnFormat)

	if j.formatParser != nil {
		tags, summary = j.formatParser.Parse(raw)
		if len(tags) > 0 || summary != "" {
			return
		}
	}

	// Fallback : parseur universel
	return ParseJardinierResponse(raw)
}

// ═══════════════════════════════════════════════════════════════════════════
// Fonctions de respiration — intégration au Jardinier
// ═══════════════════════════════════════════════════════════════════════════

// blocsVoisins retourne les résumés des blocs adjacents (gauche/droite)
// dans la même étagère. Utilisé pour contextualiser le labour.
func (j *Jardinier) blocsVoisins(libID, etID, blID string) ResumesAdjacents {
	blocs, err := j.storage.ListBlocs(libID, etID)
	if err != nil || len(blocs) <= 1 {
		return ResumesAdjacents{}
	}

	var adjacents ResumesAdjacents
	for i, b := range blocs {
		if b.ID == blID {
			if i > 0 && blocs[i-1].Summary != "" {
				adjacents.Gauche = blocs[i-1].Summary
			}
			if i < len(blocs)-1 && blocs[i+1].Summary != "" {
				adjacents.Droite = blocs[i+1].Summary
			}
			break
		}
	}
	return adjacents
}

// etageresVoisines retourne les résumés des étagères adjacentes.
func (j *Jardinier) etageresVoisines(libID, etID string) ResumesAdjacents {
	etageres, err := j.storage.ListEtageres(libID)
	if err != nil || len(etageres) <= 1 {
		return ResumesAdjacents{}
	}

	var adjacents ResumesAdjacents
	for i, e := range etageres {
		if e.ID == etID {
			if i > 0 && etageres[i-1].Summary != "" {
				adjacents.Gauche = etageres[i-1].Summary
			}
			if i < len(etageres)-1 && etageres[i+1].Summary != "" {
				adjacents.Droite = etageres[i+1].Summary
			}
			break
		}
	}
	return adjacents
}

// buildBlocPromptAvecResumes construit le prompt pour enrichir un bloc,
// avec les résumés adjacents comme contexte.
func (j *Jardinier) buildBlocPromptAvecResumes(title string, titles, summaries []string, resumeGauche, resumeDroit string) string {
	var sb strings.Builder

	// Contexte gauche (bloc précédent)
	if resumeGauche != "" {
		sb.WriteString(fmt.Sprintf("Bloc précédent: %s\n\n", resumeGauche))
	}

	sb.WriteString(fmt.Sprintf("Bloc: %s\nNotes (%d):\n", title, len(titles)))
	for i, t := range titles {
		sb.WriteString(fmt.Sprintf("  %d. %s\n", i+1, t))
	}
	sb.WriteString(fmt.Sprintf("\nRésumés des notes:\n"))
	for i, cd := range summaries {
		if len(cd) > 200 {
			cd = cd[:200] + "…"
		}
		sb.WriteString(fmt.Sprintf("  %d. %s\n", i+1, cd))
	}

	// Contexte droit (bloc suivant)
	if resumeDroit != "" {
		sb.WriteString(fmt.Sprintf("\nBloc suivant: %s\n", resumeDroit))
	}

	sb.WriteString(`
@tag Une connexion sémantique transversale entre ces notes (3-6 mots)
@tag Une autre connexion transversale
@tag Encore une autre
@resume Le thème central du bloc en une phrase (max 300 caractères)

Écris UNIQUEMENT des lignes commençant par @tag ou @resume.
Pas d'autre texte. Pas de commentaire.
`)
	return sb.String()
}

// buildEtagerePromptAvecResumes construit le prompt pour enrichir une étagère,
// avec les résumés des étagères voisines comme contexte.
func (j *Jardinier) buildEtagerePromptAvecResumes(title string, names, summaries []string, resumeGauche, resumeDroit string) string {
	var sb strings.Builder

	if resumeGauche != "" {
		sb.WriteString(fmt.Sprintf("Étagère précédente: %s\n\n", resumeGauche))
	}

	sb.WriteString(fmt.Sprintf("Étagère: %s\nBlocs (%d):\n", title, len(names)))
	for i, sm := range summaries {
		if len(sm) > 300 { sm = sm[:300] + "…" }
		sb.WriteString(fmt.Sprintf("  %d. %s\n", i+1, sm))
	}

	if resumeDroit != "" {
		sb.WriteString(fmt.Sprintf("\nÉtagère suivante: %s\n", resumeDroit))
	}

	sb.WriteString(`
@tag Une connexion thématique entre ces blocs (3-6 mots)
@tag Une autre connexion
@tag Encore une autre
@resume Le thème de l'étagère en une phrase (max 300 caractères)

Écris UNIQUEMENT des lignes commençant par @tag ou @resume.
Pas d'autre texte. Pas de commentaire.
`)
	return sb.String()
}




