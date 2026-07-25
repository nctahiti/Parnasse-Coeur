package agent

// ============================================================================
// enricher.go — Enrichissement sémantique bottom-up
//
// Stratégie par strates (gravité contextuelle) :
//
//   Note     → tags spécifiques   ("fable du corbeau, ruse, morale animale")
//      ↓ agrège
//   Bloc     → tags + résumé      ("fables, La Fontaine, poésie morale")
//      ↓ agrège
//   Étagère  → tags + résumé      ("littérature classique, poésie française")
//      ↓ agrège
//   Library  → carte sémantique   (log seulement)
//
// Chaque note est re-embeddée avec le contextPrefix enrichi :
//   [Étagère: lit. classique] [Bloc: fables] [Note: Le Corbeau]
//   [tags: fable, La Fontaine, morale, poésie] contenu...
//
// → Nomic encode la hiérarchie sémantique complète dans un seul vecteur.
// ============================================================================

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/rag"
	"github.com/nicol/parnasse-backend/internal/storage"
)

// EnrichProgress — état courant de l'enrichissement (pour SSE / polling)
type EnrichProgress struct {
	LibraryID    string    `json:"library_id"`
	Status       string    `json:"status"` // "running" | "done" | "error"
	NotesTotal   int       `json:"notes_total"`
	NotesDone    int       `json:"notes_done"`
	CurrentBloc  string    `json:"current_bloc,omitempty"`
	CurrentStrat string    `json:"current_strat,omitempty"` // "note"|"bloc"|"etagere"
	StartedAt    time.Time `json:"started_at"`
	Error        string    `json:"error,omitempty"`
}

// Enricher orchestre l'enrichissement sémantique bottom-up d'une library.
type Enricher struct {
	storage  *storage.FileStorage
	indexer  *rag.Indexer
	provider LLMProvider
	formatParser *FormatParser // Ficelle — parseur adaptatif pour synthèses
}

// LLMProvider — interface minimale pour appeler le LLM (implémentée par agent.Provider)
type LLMProvider interface {
	Generate(prompt string, settings models.AgentSettings) (string, error)
}

func NewEnricher(s *storage.FileStorage, idx *rag.Indexer, p LLMProvider) *Enricher {
	return &Enricher{storage: s, indexer: idx, provider: p}
}

// SetFormatParser injecte un parseur Ficelle pour les synthèses bloc/étagère.
func (e *Enricher) SetFormatParser(fp *FormatParser) {
	e.formatParser = fp
}

// Enrich lance l'enrichissement bottom-up pour une library.
// onProgress est appelé à chaque étape (peut être nil).
func (e *Enricher) Enrich(libraryID string, settings models.AgentSettings,
	onProgress func(EnrichProgress)) EnrichProgress {

	prog := EnrichProgress{
		LibraryID: libraryID,
		Status:    "running",
		StartedAt: time.Now(),
	}
	emit := func() {
		if onProgress != nil {
			onProgress(prog)
		}
	}

	etageres, err := e.storage.ListEtageres(libraryID)
	if err != nil {
		prog.Status = "error"
		prog.Error = err.Error()
		emit()
		return prog
	}

	// Compter les notes totales
	for _, et := range etageres {
		blocs, _ := e.storage.ListBlocs(libraryID, et.ID)
		for _, bl := range blocs {
			notes, _ := e.storage.ListNotes(libraryID, et.ID, bl.ID)
			prog.NotesTotal += len(notes)
		}
	}
	emit()

	// ── Strate 1 : Notes + Blocs ─────────────────────────────────────────
	for _, et := range etageres {
		blocs, _ := e.storage.ListBlocs(libraryID, et.ID)

		for _, bl := range blocs {
			prog.CurrentBloc = bl.Title
			prog.CurrentStrat = "note"
			emit()

			notes, _ := e.storage.ListNotes(libraryID, et.ID, bl.ID)
			if len(notes) == 0 {
				continue
			}

			// Taguer chaque note
			allNoteTags := []string{}
			noteSummaries := []string{}

			for _, n := range notes {
				prog.CurrentStrat = "note"
				emit()

				// Ignorer les notes sans contenu textuel exploitable :
				// - contenu vide
				// - contenu trop court pour être sémantique (< 10 chars)
				// - notes fantômes (source PDF/EPUB en attente de transcription)
				trimmed := strings.TrimSpace(n.Content)
				isPhantom := n.SourceFileType == "pdf" || n.SourceFileType == "epub" ||
					n.SourceFileType == "ink"
				if trimmed == "" || len(trimmed) < 10 || isPhantom {
					prog.NotesDone++
					emit()
					continue
				}

				// Taguer ET condenser en un seul appel LLM — format structuré anti-hallucination
				tags, condensed := e.tagAndCondense(n.Title, n.Content, settings)
				time.Sleep(500 * time.Millisecond) // throttle GPU
				if len(tags) > 0 {
					// Sauvegarder les tags de la note
					_ = e.storage.UpdateNote(libraryID, et.ID, bl.ID, n.ID,
						n.Title, n.Content, tags)
					allNoteTags = append(allNoteTags, tags...)

					// Re-soumettre à l'indexeur avec contexte enrichi
					e.indexer.Submit(rag.IndexJob{
						LibraryID:    libraryID,
						EtagereID:    et.ID,
						BlocID:       bl.ID,
						NoteID:       n.ID,
						Title:        n.Title,
						Content:      n.Content,
						Tags:         tags,
						BlocTitle:    bl.Title,
						EtagereTitle: et.Title,
					})
				}

				// Sauvegarder le condensed_desc — toujours, même sans tags
				if len(condensed) >= 10 {
					e.saveCondensedDesc(libraryID, et.ID, bl.ID, n.ID, condensed)
					// Alimenter la synthèse de bloc avec le résumé condensé
					noteSummaries = append(noteSummaries,
						fmt.Sprintf("%s: %s", n.Title, condensed))
				}
				prog.NotesDone++
				emit()
			}

			// ── Strate 2 : Bloc ──────────────────────────────────────────
			prog.CurrentStrat = "bloc"
			emit()

			blocTags, blocSummary := e.synthesizeBloc(bl.Title, noteSummaries,
				dedupe(allNoteTags), settings)

			if len(blocTags) > 0 {
				bl.Tags    = blocTags
				bl.Summary = blocSummary
				_ = e.storage.SaveBlocMetadata(libraryID, bl)
				log.Printf("[Enricher] Bloc %q → tags: %v", bl.Title, blocTags)
			}
		}

		// ── Strate 3 : Étagère ───────────────────────────────────────────
		prog.CurrentStrat = "etagere"
		emit()

		blocsEt, _ := e.storage.ListBlocs(libraryID, et.ID)
		blocSummaries := []string{}
		allBlocTags := []string{}
		for _, bl := range blocsEt {
			if len(bl.Tags) > 0 {
				allBlocTags = append(allBlocTags, bl.Tags...)
				blocSummaries = append(blocSummaries,
					fmt.Sprintf("%s [%s]", bl.Title, strings.Join(bl.Tags[:min3(len(bl.Tags), 3)], ", ")))
			}
		}

		if len(blocSummaries) > 0 {
			etTags, etSummary := e.synthesizeEtagere(et.Title, blocSummaries,
				dedupe(allBlocTags), settings)
			if len(etTags) > 0 {
				et.Tags    = etTags
				et.Summary = etSummary
				_ = e.storage.SaveEtagereMetadata(et)
				log.Printf("[Enricher] Étagère %q → tags: %v", et.Title, etTags)
			}
		}
	}

	prog.Status = "done"
	emit()
	log.Printf("[Enricher] DONE library=%s notes=%d/%d",
		libraryID[:8], prog.NotesDone, prog.NotesTotal)
	return prog
}

// ── Appels LLM par strate ─────────────────────────────────────────────────

// tagAndCondense : un seul appel LLM qui génère à la fois les tags ET le résumé condensé.
// Le préambule MDM apprend au modèle à lire les ancres de reconnaissance d'écriture
// sans modifier le contenu brut de la note.
func (e *Enricher) tagAndCondense(title, content string, s models.AgentSettings) ([]string, string) {
	excerpt := content
	if len(excerpt) > 1500 {
		excerpt = excerpt[:1500] + "…"
	}

	prompt := fmt.Sprintf(`Tu analyses des notes produites par reconnaissance d'écriture manuscrite (ML Kit).
Le contenu peut prendre trois formes. Adapte-toi :

1. TEXTE LIBRE — phrases normales.
   → Analyse sémantique classique.

2. ANCRES MDM — @mot ou @'mot{5s/120p} où :
   @ = ancre sémantique, le mot reconnu par ML Kit
   ' = l'apostrophe fait partie du mot (@'écrit = "écrit")
   {5s/120p} optionnel = 5 strokes, 120 points (métadonnées du geste d'écriture)
   Plusieurs ancres forment un CHAMP SÉMANTIQUE — une esquisse de pensée, pas une phrase grammaticale.
   → Cherche l'intention derrière le groupe de mots. Les mots sont des balises de sens.

3. SIGNAL FAIBLE — très court, fragments, références à des fichiers.
   → Observe les répétitions, les motifs, la densité du geste (strokes/points).
   Formule une hypothèse minimale sans inventer de faits.

RÈGLE ABSOLUE : ne JAMAIS inventer de contenu externe. Ne pas citer de théorèmes,
d'événements historiques, de noms propres inconnus du texte. Reste dans le champ
sémantique SUGGÉRÉ par les ancres — si le texte dit "miroir", "fermer", "mot",
reste dans cet univers. Une esquisse ne devient pas un traité.

Circonscris cette note en trois intentions, de la plus précise à la plus générale,
suivies d'un résumé.

Format EXACT: intention précise, tension sémantique, thème traversant || résumé en deux ou trois phrases

Rien d'autre.

%s`, excerpt)

	resp, err := e.provider.Generate(prompt, s)
	if err != nil {
		log.Printf("[Enricher] tagAndCondense LLM error: %v", err)
		return nil, ""
	}
	tags, summary := ParseJardinierResponse(resp)
	return tags, summary
}

// saveCondensedDesc sauvegarde le résumé condensé dans les métadonnées de la note.
func (e *Enricher) saveCondensedDesc(libraryID, etagereID, blocID, noteID, condensed string) {
	note, err := e.storage.LoadNote(libraryID, etagereID, blocID, noteID)
	if err != nil {
		log.Printf("[Enricher] load note %s pour condense: %v", noteID[:8], err)
		return
	}
	if note.Metadata == nil {
		note.Metadata = make(map[string]interface{})
	}
	note.Metadata["condensed_desc"] = condensed
	if err := e.storage.SaveNote(libraryID, etagereID, blocID, note); err != nil {
		log.Printf("[Enricher] save condensed_desc pour note %s: %v", noteID[:8], err)
		return
	}
	log.Printf("[Enricher] note %s condensee : %d chars", noteID[:8], len(condensed))
}

// synthesizeBloc : agrège les résumés des notes en tags de bloc + résumé.
// Prompt Markdown naturel + Ficelle (parseur adaptatif) + fallback TAGS:/RÉSUMÉ:.
func (e *Enricher) synthesizeBloc(blocTitle string, noteSummaries, noteTags []string,
	s models.AgentSettings) ([]string, string) {

	if len(noteSummaries) == 0 {
		return nil, ""
	}
	notes := strings.Join(noteSummaries, "\n")
	prompt := fmt.Sprintf(`Analyse ces résumés de notes dans un bloc.

Bloc : "%s"

%s

Réponds naturellement, avec ta propre structure. L'important est d'identifier
les thèmes principaux et de résumer le contenu du bloc.`, blocTitle, notes)

	resp, err := e.provider.Generate(prompt, s)
	if err != nil {
		// Résilience : fallback avec les tags de notes
		if len(noteTags) > 0 {
			return noteTags[:min3(len(noteTags), 5)], strings.Join(noteSummaries[:min3(len(noteSummaries), 3)], " | ")
		}
		return nil, ""
	}

	// Ficelle d'abord, puis fallback TAGS:/RÉSUMÉ:
	tags, summary := e.parseWithFicelle(resp)
	if len(tags) > 0 || summary != "" {
		return tags, summary
	}
	return parseTagsAndSummary(resp)
}

// synthesizeEtagere : agrège les blocs en tags d'étagère + résumé.
func (e *Enricher) synthesizeEtagere(etTitle string, blocSummaries, blocTags []string,
	s models.AgentSettings) ([]string, string) {

	if len(blocSummaries) == 0 {
		return nil, ""
	}
	blocs := strings.Join(blocSummaries, "\n")
	prompt := fmt.Sprintf(`Analyse ces blocs dans une section.

Section : "%s"

%s

Réponds naturellement, avec ta propre structure. L'important est d'identifier
la thématique générale et de résumer.`, etTitle, blocs)

	resp, err := e.provider.Generate(prompt, s)
	if err != nil {
		if len(blocTags) > 0 {
			return blocTags[:min3(len(blocTags), 4)], strings.Join(blocSummaries[:min3(len(blocSummaries), 2)], " | ")
		}
		return nil, ""
	}

	tags, summary := e.parseWithFicelle(resp)
	if len(tags) > 0 || summary != "" {
		return tags, summary
	}
	return parseTagsAndSummary(resp)
}

// parseWithFicelle utilise le parseur adaptatif si disponible, sinon ParseJardinierResponse.
func (e *Enricher) parseWithFicelle(raw string) ([]string, string) {
	if e.formatParser != nil {
		tags, summary := e.formatParser.Parse(raw)
		if len(tags) > 0 || summary != "" {
			return tags, summary
		}
	}
	return ParseJardinierResponse(raw)
}

// ── Parsers ───────────────────────────────────────────────────────────────

func parseTags(s string) []string {
	// Prendre la première ligne non vide, splitter par virgule
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "TAGS:")
		line = strings.TrimPrefix(line, "Tags:")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		tags := make([]string, 0, len(parts))
		for _, p := range parts {
			if t := strings.TrimSpace(p); t != "" && len(t) > 2 {
				tags = append(tags, t)
			}
		}
		if len(tags) > 0 {
			return tags
		}
	}
	return nil
}

func parseTagsAndSummary(s string) ([]string, string) {
	var tags []string
	var summary string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "TAGS:") || strings.HasPrefix(line, "Tags:") {
			t := strings.TrimPrefix(line, "TAGS:")
			t = strings.TrimPrefix(t, "Tags:")
			tags = parseTags(t)
		} else if strings.HasPrefix(line, "RÉSUMÉ:") || strings.HasPrefix(line, "Résumé:") || strings.HasPrefix(line, "RESUME:") {
			summary = strings.TrimSpace(strings.TrimPrefix(
				strings.TrimPrefix(
					strings.TrimPrefix(line, "RÉSUMÉ:"), "Résumé:"), "RESUME:"))
		}
	}
	return tags, summary
}

// dedupe retire les doublons d'une liste de tags (insensible à la casse).
func dedupe(tags []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range tags {
		k := strings.ToLower(t)
		if !seen[k] {
			seen[k] = true
			out = append(out, t)
		}
	}
	return out
}

func min3(a, b int) int {
	if a < b {
		return a
	}
	return b
}
