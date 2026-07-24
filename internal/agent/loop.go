package agent



// ============================================================================

// loop.go — La Boucle Agentique (version impérative)

//

// Geppetto explore via des actions, pas de la narration.

//

// Flux :

//   LoopEngine.Run(task) → []LoopStep → LoopResult

//

// Chaque itération reconstruit le contexte (ContextBuilder) à partir

// de la pensée du tour précédent. La trace des pensées est injectée

// comme « réflexion en cours » pour que le modèle sache qu'il itère.

//

// Format de réponse LLM (impératif, shell-like) :

//   >> outil arg1="val1" arg2="val2"   → appel d'outil

//   ✓ résumé de ce qui a été fait       → complétion (certitude)
//   ? expression du doute résiduel      → complétion (incertitude)

//   ... texte libre (réflexion/compréhension) ...

//   [ASK] question à Nicolas               → pause

//

// Règles :

//   - >> = exécution immédiate de l'outil.

//   - ✓  = signale que la tâche est terminée. Le texte après ✓ devient le résumé.

//   - Le modèle choisit entre >> et ✓ à chaque tour.

//   - Si ni >> ni ✓ : conclusion implicite.

//

// Exit conditions :

//   - ✓ dans la réponse               → succès (explicit done)

//   - Pas de >> dans la réponse        → succès (implicit done)

//   - [ASK] dans la réponse            → pause, attente input Nicolas

//   - iter >= MaxIterations            → sécurité

//   - 3 erreurs d'outil consécutives   → abort

// ============================================================================



import (

	"fmt"

	"log"

	"regexp"

	"sort"

	"strings"

	"time"



	"github.com/nicol/parnasse-backend/internal/agent/tools"

	"github.com/nicol/parnasse-backend/internal/models"

	"github.com/nicol/parnasse-backend/internal/rag"

	"github.com/nicol/parnasse-backend/internal/storage"

)



// ── Config ────────────────────────────────────────────────────────────────────



// LoopConfig paramètre le comportement de la boucle.

type LoopConfig struct {

	MaxIterations int             // sécurité absolue — défaut 8

	Permissions   tools.Permissions

	LibraryID     string          // ancrage Parnasse

	EtagereID     string          // optionnel

	BlocID        string          // optionnel

	NoteID        string          // optionnel

	Surface       string          // "parnasse" | "v1"

}



// DefaultLoopConfig — lecture + recherche, 8 itérations max.

func DefaultLoopConfig(libraryID string) LoopConfig {

	return LoopConfig{

		MaxIterations: 5,

		Permissions:   tools.DefaultPermissions(),

		LibraryID:     libraryID,

		Surface:       "parnasse",

	}

}



// FullLoopConfig — tous les droits (chat natif Parnasse).

func FullLoopConfig(libraryID string) LoopConfig {

	return LoopConfig{

		MaxIterations: 5,

		Permissions:   tools.FullPermissions(),

		LibraryID:     libraryID,

		Surface:       "parnasse",

	}

}



// ── Steps & Result ────────────────────────────────────────────────────────────



// StepType identifie le type d'étape dans la trace.

type StepType string



const (

	StepThought    StepType = "thought"     // pensée interne de l'agent

	StepToolCall   StepType = "tool_call"   // appel d'outil

	StepToolResult StepType = "tool_result" // résultat d'outil

	StepAsk        StepType = "ask"         // pause — demander à Nicolas

	StepDone       StepType = "done"        // tâche accomplie

)

// ═══ INDEX DES PARAMÈTRES — boucle agentique ═══
// Ces constantes contrôlent la profondeur et la surface de recherche.
// Ajuster avec parcimonie : plus de contexte = plus de tokens = plus de latence.
const (
	MaxThoughtTrace    = 4   // nombre de pensées gardées dans la trace
	MaxToolTrace       = 8   // nombre d'outils gardés dans la trace
	ToolResultMaxChars = 250 // taille max d'un résumé d'outil dans la trace
	ToolContextLines   = 3   // nombre de résultats d'outils réinjectés comme contexte frais
)



// LoopStep est une étape dans la trace de la boucle.

// Serialisable → envoyé en SSE à Flutter et stocké dans FrontendAgentResponse.

type LoopStep struct {

	Iter    int      `json:"iter"`

	Type    StepType `json:"type"`

	Content string   `json:"content"`           // pensée ou question

	Tool    string   `json:"tool,omitempty"`    // si tool_call ou tool_result

	Args    string   `json:"args,omitempty"`    // args de l'appel

	Success bool     `json:"success,omitempty"` // si tool_result

	Error   string   `json:"error,omitempty"`   // si tool_result en erreur

}



// LoopResult est le résultat final de la boucle.

type LoopResult struct {

	TaskID        string

	Summary       string     // réponse finale pour Nicolas

	Steps         []LoopStep // trace complète

	ActionsCount  int        // nombre d'outils appelés avec succès

	NeedsInput    bool       // true si [ASK] — attente input

	Question      string     // si NeedsInput

	Error         string     // si erreur fatale

	Duration      time.Duration

}



// ContextBuilderFn est appelée à chaque itération pour reconstruire le contexte.

// Paramètres : iter (1-based), lastThought (la dernière pensée du modèle).

// Retourne : le texte du contexte ContextBuilder pour cette itération.

type ContextBuilderFn func(iter int, lastThought string) string



// ── Engine ────────────────────────────────────────────────────────────────────



// LoopEngine orchestre la boucle agentique.

type LoopEngine struct {

	agent            *Agent

	registry         *tools.Registry

	loopReg          *LoopRegistry      // registre de boucle (alias, RAG)

	config           LoopConfig

	indexer          *rag.Indexer

	fileStorage      *storage.FileStorage

	libraryID        string

	noteID           string

	systemContext    string          // contexte 7 couches du ContextBuilder (statique — optionnel)

	contextBuilderFn ContextBuilderFn // dynamique — reconstruit à chaque itération

	chatHistory      []string        // historique chat pour injection dans le prompt de boucle

	// Pouls du Parnasse — callback qui retourne l'état vivant (Scanner, RAG, Pénélope)
	poulsFn func() string

	// Tracking de répétition pour guider le modèle hors des boucles

	calledTools      []calledTool   // tous les appels d'outils réussis

	discoveredBlocs  []blocRef      // UUIDs des blocs découverts via list_blocs
	discoveredEtageres []blocRef    // UUIDs des étagères découvertes via list_blocs
	aliasTable       *aliasTable    // table d'alias numériques/noms pour le LLM

	lastError        string         // derniere erreur d'outil (pour reflexion)

	lastToolIter     int            // derniere iteration avec erreur

}



type calledTool struct {
	Tool    string
	ArgsKey string // hash simple des arguments pour détection redondance
	Result  string // résumé du résultat (pour trace)
	Iter    int
}



type blocRef struct {
	Name string
	ID   string
}

// aliasEntry represents an ID with a short numeric alias for the LLM.
type aliasEntry struct {
	Index int    // numeric alias (1, 2, 3...)
	Name  string // display name (with _2 suffix if collision)
	Kind  string // "bloc", "etagere", "note"
	ID    string // the real UUID
}

// aliasTable maps user-visible aliases to UUIDs for the LLM.
type aliasTable struct {
	Entries []aliasEntry
	ByIndex map[string]string // "1"       -> UUID
	ByName  map[string]string // "Jardin"   -> UUID (first occurrence)
}

func buildAliasTable(blocs []blocRef, etageres []blocRef) *aliasTable {
	t := &aliasTable{
		ByIndex: make(map[string]string),
		ByName:  make(map[string]string),
	}
	idx := 1
	nameCount := make(map[string]int)
	for _, e := range etageres { nameCount[e.Name]++ }
	seen := make(map[string]int)
	for _, e := range etageres {
		seen[e.Name]++
		dn := e.Name
		if nameCount[e.Name] > 1 {
			dn = e.Name + "_" + fmt.Sprint(seen[e.Name])
		}
		if e.ID == "" { continue }
		sid := fmt.Sprint(idx)
		t.Entries = append(t.Entries, aliasEntry{Index: idx, Name: dn, Kind: "etagere", ID: e.ID})
		t.ByIndex[sid] = e.ID
		if _, ok := t.ByName[dn]; !ok { t.ByName[dn] = e.ID }
		if _, ok := t.ByName[e.Name]; !ok { t.ByName[e.Name] = e.ID }
		idx++
	}
	nameCount = make(map[string]int)
	for _, b := range blocs { nameCount[b.Name]++ }
	seen = make(map[string]int)
	for _, b := range blocs {
		seen[b.Name]++
		dn := b.Name
		if nameCount[b.Name] > 1 {
			dn = b.Name + "_" + fmt.Sprint(seen[b.Name])
		}
		if b.ID == "" { continue }
		sid := fmt.Sprint(idx)
		t.Entries = append(t.Entries, aliasEntry{Index: idx, Name: dn, Kind: "bloc", ID: b.ID})
		t.ByIndex[sid] = b.ID
		if _, ok := t.ByName[dn]; !ok { t.ByName[dn] = b.ID }
		if _, ok := t.ByName[b.Name]; !ok { t.ByName[b.Name] = b.ID }
		idx++
	}
	return t
}

func (t *aliasTable) Format() string {
	var sb strings.Builder
	for _, e := range t.Entries {
		sb.WriteString(fmt.Sprintf("    [%d] %s (%s)\n", e.Index, e.Name, e.Kind))
	}
	return sb.String()
}

func (t *aliasTable) Resolve(args map[string]string) {
	// Les alias sont scopes par type : bloc_id ne resout que les blocs, etc.
	kindForField := map[string]string{
		"bloc_id":     "bloc",
		"etagere_id":  "etagere",
		"note_id":     "note",
		"library_id":  "", // pas de scope — toutes les entites
	}
	for field, kind := range kindForField {
		v, ok := args[field]
		if !ok || v == "" { continue }
		// Le modele peut ecrire "[1]" ou "1" ou "Jardin"
		clean := strings.Trim(v, "[] ")
		// Chercher dans tous les entrees (pas juste ByIndex/ByName) pour verifier le kind
		for _, e := range t.Entries {
			if kind != "" && e.Kind != kind { continue }
			sid := fmt.Sprint(e.Index)
			if clean == sid || clean == e.Name || clean == e.ID {
				args[field] = e.ID
				break
			}
		}
	}
}



// NewLoopEngine crée un moteur de boucle.

func NewLoopEngine(a *Agent, fs *storage.FileStorage, idx *rag.Indexer, config LoopConfig) *LoopEngine {

	exec := tools.NewParnasseExecutor(fs, idx)

	reg  := tools.New(exec, config.Permissions)

	return &LoopEngine{

		agent:       a,

		registry:    reg,

		loopReg:     NewLoopRegistry(),

		config:      config,

		indexer:     idx,

		fileStorage: fs,

	}

}



// WithContext enrichit le moteur avec le contexte note courant (pour les ancres)

func (e *LoopEngine) WithContext(libraryID, noteID string) *LoopEngine {

	e.libraryID = libraryID

	e.noteID    = noteID

	return e

}



// LoopReg retourne le registre de boucle (pour enrichissement externe).
func (e *LoopEngine) LoopReg() *LoopRegistry {
	return e.loopReg
}

// SetSystemContext injecte le contexte 7 couches du ContextBuilder dans la boucle.

// Utilisé en mode statique (une fois). En mode dynamique, utiliser SetContextBuilder.

func (e *LoopEngine) SetSystemContext(ctx string) {

	e.systemContext = ctx

}



// SetContextBuilder enregistre une fonction qui reconstruit le contexte à chaque itération.

// Remplace SetSystemContext pour le mode réflexif.

func (e *LoopEngine) SetContextBuilder(fn ContextBuilderFn) {

	e.contextBuilderFn = fn

}

// SetHistory injecte l'historique de chat dans le moteur.
func (e *LoopEngine) SetHistory(history []string) {
	e.chatHistory = history
}

// WithPouls définit un callback qui retourne l'état vivant du Parnasse.
// Injecté dans le prompt à chaque itération (Scanner, RAG, Pénélope, Jardinier).
func (e *LoopEngine) WithPouls(fn func() string) *LoopEngine {
	e.poulsFn = fn
	return e
}



// ── Run ───────────────────────────────────────────────────────────────────────



// Run exécute la boucle agentique pour une tâche donnée.

// Chaque itération reconstruit le contexte et injecte la trace des pensées.

// onStep est appelé à chaque étape (pour le streaming SSE).

func (e *LoopEngine) Run(task string, onStep func(LoopStep)) LoopResult {

	start := time.Now()

	taskID := genID()



	log.Printf("[Loop] START task=%s iter_max=%d", taskID[:8], e.config.MaxIterations)



	result := LoopResult{TaskID: taskID}

	steps  := []LoopStep{}

	consecutiveErrors := 0



	// Trace des pensées — accumulée entre les itérations

	// Chaque entrée : résumé de ce que le modèle a fait à ce tour

	var thoughtTrace []string

	lastThought := ""



	emit := func(s LoopStep) {

		steps = append(steps, s)

		if onStep != nil {

			onStep(s)

		}

		log.Printf("[Loop] iter=%d type=%s content=%.60s", s.Iter, s.Type, s.Content)

	}



	for iter := 1; iter <= e.config.MaxIterations; iter++ {

		// ── 1. Reconstruire le contexte (dynamique) ─────────────────────

		// Si un ContextBuilderFn est défini, on l'appelle à CHAQUE itération.

		// La dernière pensée du modèle guide le RAG et les tensions.

		if e.contextBuilderFn != nil {

			ctx := e.contextBuilderFn(iter, lastThought)

			e.systemContext = ctx

		}



		// ── 2. Construire le prompt de cette itération ──────────────────

		prompt := e.buildIterationPrompt(task, thoughtTrace, iter)

		settings := e.agent.settings()

		// La boucle a besoin de plus de tokens pour raisonner correctement

		if settings.MaxTokens < 1024 {

			settings.MaxTokens = 1024

		}

		// Tagger le log LLM avec le numéro de tour
		LLMLogTag = fmt.Sprintf("tour %d/%d", iter, e.config.MaxIterations)

		response, err := e.agent.GenerateWithSettings(prompt, settings)

		if err != nil {

			result.Error = fmt.Sprintf("LLM error iter %d: %v", iter, err)

			log.Printf("[Loop] LLM error: %v", err)

			break

		}

		response = strings.TrimSpace(response)

		rawLen := len(response); if rawLen > 200 { rawLen = 200 }

		log.Printf("[Loop] RAW iter=%d: %q", iter, response[:rawLen])



		// ── 3. Ancres d'action ⟦parnasse⟧ ──────────────────────────────

		anchorCtx := ExecutionContext{

			LibraryID: e.libraryID,

			NoteID:    e.noteID,

		}

		parsed := ParseAnchors(response, "", "")

		if len(parsed.Actions) > 0 {

			executor := NewAnchorExecutor(e.fileStorage)

			anchorResults := executor.Execute(parsed.Actions, anchorCtx)

			for _, ar := range anchorResults {

				log.Printf("[Loop] anchor %s → %s: %s", ar.Action, ar.Status, ar.Detail)

				ok := ar.Status == "ok" || ar.Status == "deferred"

				emit(LoopStep{Iter: iter, Type: StepToolResult, Tool: "anchor:" + ar.Action,

					Content: ar.Detail, Success: ok})

				if ok {

					result.ActionsCount++

				}

				if !ok {

					consecutiveErrors++

				}

			}

			response = parsed.Text // texte épuré des blocs d'action

		}



		// ── 4. Parser la réponse ────────────────────────────────────────

		lines := strings.Split(response, "\n")

		hadAction := false

		hadCompletion := false

		var iterThought string

		var iterActions []string

		var responseSummary string // accumulate le texte libre pour la conclusion implicite



		for _, line := range lines {

			line = strings.TrimSpace(line)

			if line == "" {

				responseSummary += "\n"

				continue

			}



			// ✓ = complétion explicite — le modèle signale que la tâche est finie
			// Le texte après ✓ devient le résumé de ce qui a été fait.
			// ✓ = complet, ? = doute residuel. Les deux arretent la boucle.
			//
			// Normalisation des marqueurs de complétion :
			// DeepSeek corrompt ✓ (U+2713) en ✔️�� → on normalise en amont.
			isCompletionLine := func(line string) bool {
				// Vérifier les préfixes normalisés
				if strings.HasPrefix(line, "\u2713") || strings.HasPrefix(line, "\u2714") ||
				   strings.HasPrefix(line, "✅") || strings.HasPrefix(line, "✔") ||
				   strings.HasPrefix(line, "[DONE]") {
					return true
				}
				// Cas corrompu : la ligne commence par un caractère de remplacement U+FFFD
				// suivi de texte → on la considère comme une complétion si elle contient du contenu
				if strings.HasPrefix(line, "\ufffd") && len(strings.TrimSpace(line)) > 3 {
					return true
				}
				// Cas "✓" noyé dans du bruit : si la ligne contient un checkmark connu
				if strings.Contains(line, "\u2713") || strings.Contains(line, "✓") {
					return true
				}
				return false
			}

			if isCompletionLine(line) {

				// Extraire le texte après le marqueur (rune-aware, pas byte-level)
				doneText := extractCompletionText(line)

				if doneText == "" {
					doneText = "(tâche accomplie)"
				}

				emit(LoopStep{Iter: iter, Type: StepDone, Content: doneText})

				if result.Summary == "" {
					result.Summary = doneText
				}

				// ✓ est terminal: on sort de la boucle d'itérations
				hadCompletion = true
				responseSummary += "\n" + line
				continue
			}



			// >> ou > = outil (shell-like, impératif)

			// Le modèle produit parfois > (mono) au lieu de >> (double)

			// Si une complétion a déjà été émise, ignorer les >> suivants

			if strings.HasPrefix(line, ">>") || strings.HasPrefix(line, "> ") {

				if hadCompletion {

					// Déjà terminé, ignorer l'action résiduelle

					continue

				}

				// Normaliser en [CALL] pour le parser existant

				callLine := line

				callLine = strings.TrimLeft(callLine, ">")

				callLine = strings.TrimSpace(callLine)

				callLine = "[CALL] " + callLine

			// Substituer tout placeholder "{...}" par l'UUID du bloc decouvert correspondant
			// Format modele : {id du bloc X}, {decouvre_avec_list_notes}, {uuid}, etc.
			// On cherche le nom du bloc dans la chaine, et si match -> UUID
			placeholderRe := regexp.MustCompile(`\{[^}]+\}`)
			callLine = placeholderRe.ReplaceAllStringFunc(callLine, func(match string) string {
				// D'abord essayer un match exact par nom
				for _, b := range e.discoveredBlocs {
					if strings.Contains(strings.ToLower(match), strings.ToLower(b.Name)) {
						return b.ID
					}
				}
				// Fallback : si un seul bloc est decouvert, l'utiliser
				if len(e.discoveredBlocs) == 1 {
					return e.discoveredBlocs[0].ID
				}
				// Si plusieurs : prendre le dernier (le plus recemment cree)
				if len(e.discoveredBlocs) > 1 {
					last := e.discoveredBlocs[len(e.discoveredBlocs)-1]
					return last.ID
				}
				return match // inchangé si aucun bloc connu
			})

				tc, ok := tools.ParseToolCall(callLine)

				if !ok {

					continue

				}

				hadAction = true

				actionDesc := e.executeToolCall(tc, iter, &result, &consecutiveErrors, emit)

				iterActions = append(iterActions, actionDesc)

				continue

			}



			// [ASK] pause — demander à Nicolas

			if strings.HasPrefix(line, "[ASK]") {

				question := strings.TrimSpace(strings.TrimPrefix(line, "[ASK]"))

				emit(LoopStep{Iter: iter, Type: StepAsk, Content: question})

				result.NeedsInput = true

				result.Question = question

				result.Steps = steps

				result.Duration = time.Since(start)

				log.Printf("[Loop] ASK iter=%d question=%.60s", iter, question)

				return result

			}



			// Texte libre = réflexion + accumulation pour la conclusion implicite

			if iterThought == "" {

				iterThought = line

			} else {

				iterThought += " " + line

			}

			responseSummary += "\n" + line

		}



		// Enregistrer la pensée comme step

		if iterThought != "" {

			emit(LoopStep{Iter: iter, Type: StepThought, Content: iterThought})

		}



		// ── 5. Conclusion implicite ou explicite ─────────────────────

		if hadCompletion || !hadAction {

			// ✓ trouvé = conclusion explicite

			// Pas de >> = conclusion implicite

			if !hadCompletion && result.Summary == "" {

				result.Summary = strings.TrimSpace(responseSummary)

				if result.Summary == "" && result.Error == "" {

					result.Summary = "(pas de conclusion produite)"

				}

			}

			// Si ✓ a été trouvé, utiliser responseSummary (texte complet, pas juste la 1ère ligne)
			if hadCompletion {
				fullSummary := strings.TrimSpace(responseSummary)
				if fullSummary != "" && len(fullSummary) > len(result.Summary) {
					result.Summary = fullSummary
				}
			}

			if !hadCompletion {

				emit(LoopStep{Iter: iter, Type: StepDone, Content: result.Summary})

			}

			result.Steps = steps

			result.Duration = time.Since(start)

			log.Printf("[Loop] DONE iter=%d actions=%d (completion=%v)", iter, result.ActionsCount, hadCompletion)

			return result

		}

		// Auto-completion : arreter quand le modele tourne en rond
		// Si toutes les dernieres actions du modele sont des repetitions : stop

		isStuck := false
		if iter >= 2 && !e.config.Permissions.Write && result.ActionsCount > 0 {
			isStuck = true
		} else if iter >= 2 && e.config.Permissions.Write && result.ActionsCount > 0 {
			// Verifier si le modele a cree quelque chose
			hasCreated := false
			for _, ct := range e.calledTools {
				if ct.Tool == "create_note" || ct.Tool == "create_bloc" {
					hasCreated = true
					break
				}
			}
			if hasCreated {
				// Verifier si les dernieres actions du tour courant sont toutes repetees
				allRepeats := true
				checkCount := 0
				for i := len(e.calledTools) - 1; i >= 0 && checkCount < 3; i-- {
					ct := e.calledTools[i]
					if ct.Iter < iter {
						isRepeat := false
						for j := len(e.calledTools) - 1; j >= 0; j-- {
							if e.calledTools[j].Iter >= iter && e.calledTools[j].ArgsKey == ct.ArgsKey && j != i {
								isRepeat = true
								break
							}
						}
						if !isRepeat {
									allRepeats = false
									break
								}
						checkCount++
					}
				}
				if allRepeats {
					isStuck = true
				}
			}
		}

		if isStuck {
			// Construire un resume automatique
			summary := ""
			parts := []string{}
			for _, ct := range e.calledTools {
				if ct.Result != "" && !strings.HasPrefix(ct.Result, "(deja") && !strings.HasPrefix(ct.Result, "ERREUR") {
					parts = append(parts, ct.Result)
				}
			}
			if len(parts) > 0 {
				start := 0
				if len(parts) > 3 { start = len(parts) - 3 }
				summary = strings.Join(parts[start:], " ; ")
			}
			if summary == "" {
				summary = "Tache accomplie."
			}
			if len(summary) > 200 {
				summary = summary[:200] + "..."
			}

			result.Summary = summary
			result.Error = ""
			// Success omit - not on LoopResult

			log.Printf("[Loop] AUTO DONE iter=%d actions=%d: %s", iter, result.ActionsCount, summary)

			return result
		}



		// ── 6. Mettre à jour la trace pour le prochain tour ───────────

		lastThought = iterThought

		traceLine := fmt.Sprintf("Tour %d", iter)

		if iterThought != "" {

			if len(iterThought) > 120 {

				traceLine += " : " + iterThought[:120] + "..."

			} else {

				traceLine += " : " + iterThought

			}

		}

		if len(iterActions) > 0 {

			traceLine += " → " + strings.Join(iterActions, ", ")

		}

		thoughtTrace = append(thoughtTrace, traceLine)



		// Sécurité : trop d'erreurs consécutives

		if consecutiveErrors >= 3 {

			result.Error = "3 erreurs d'outil consécutives — arrêt"

			log.Printf("[Loop] ABORT consecutive errors")

			break

		}

	}



	// MaxIterations atteint sans [DONE]

	if result.Summary == "" && result.Error == "" {

		result.Summary = "Tâche interrompue après " +

			fmt.Sprintf("%d", e.config.MaxIterations) + " itérations."

		if result.Error == "" {

			result.Error = "max iterations atteint"

		}

	}

	result.Steps = steps

	result.Duration = time.Since(start)

	log.Printf("[Loop] END iter_max actions=%d err=%s", result.ActionsCount, result.Error)

	return result

}



// injectContextArgs remplit les arguments manquants depuis le contexte de boucle.
// Si Geppetto omet library_id/etagere_id/bloc_id/note_id, on les fournit.
func (e *LoopEngine) injectContextArgs(tc tools.ToolCall) {
	if tc.Args == nil {
		tc.Args = make(map[string]string)
	}
	if e.config.LibraryID != "" && tc.Args["library_id"] == "" {
		tc.Args["library_id"] = e.config.LibraryID
	}
	if e.config.EtagereID != "" && tc.Args["etagere_id"] == "" {
		tc.Args["etagere_id"] = e.config.EtagereID
	}
	if e.config.BlocID != "" && tc.Args["bloc_id"] == "" {
		tc.Args["bloc_id"] = e.config.BlocID
	}
	if e.config.NoteID != "" && tc.Args["note_id"] == "" {
		tc.Args["note_id"] = e.config.NoteID
	}
}

// injectContextArgs remplit les arguments manquants depuis le contexte de boucle.

func (e *LoopEngine) executeToolCall(tc tools.ToolCall, iter int, result *LoopResult, consecutiveErrors *int, emit func(LoopStep)) string {

	// Résoudre les alias numériques/noms avant validation
	// Priorité : nouveau LoopRegistry, fallback sur aliasTable
	if e.loopReg != nil {
		tc.Args = ResolveToolCall(e.loopReg, tc.Tool, tc.Args)
	} else if e.aliasTable != nil {
		e.aliasTable.Resolve(tc.Args)
	}

	// Injecter le contexte de boucle dans les arguments manquants
	// Si Geppetto omet library_id / etagere_id, on les fournit depuis le LoopConfig
	e.injectContextArgs(tc)

	// Valider les arguments avant execution
	if err := tools.ValidateArgs(tc.Tool, tc.Args); err != nil {

		e.lastError = err.Error()

		e.lastToolIter = iter

		*consecutiveErrors++

		argsStr := formatArgs(tc.Args)

		emit(LoopStep{Iter: iter, Type: StepToolCall, Tool: tc.Tool, Args: argsStr})

		emit(LoopStep{

			Iter:    iter,

			Type:    StepToolResult,

			Tool:    tc.Tool,

			Content: err.Error(),

			Success: false,

			Error:   err.Error(),

		})

		return tc.Tool + " -> VALIDATION: " + err.Error()

	}



	// Verifier si cet outil+args a deja ete appele

	argsKey := tc.Tool + "|" + argsHash(tc.Args)

	isRepeat := false

	for _, prev := range e.calledTools {

		if prev.ArgsKey == argsKey {

			log.Printf("[Loop] detection repetition: %s (deja fait a iter %d)", argsKey, prev.Iter)

			isRepeat = true

			break

		}

	}



	argsStr := formatArgs(tc.Args)

	emit(LoopStep{Iter: iter, Type: StepToolCall, Tool: tc.Tool, Args: argsStr})



	if isRepeat {

		emit(LoopStep{

			Iter:    iter,

			Type:    StepToolResult,

			Tool:    tc.Tool,

			Content: "(deja execute - passe a autre chose)",

			Success: true,

		})

		return tc.Tool + " (deja fait)"

	}



	// Verifier les permissions

	if !e.config.Permissions.Write && isWriteTool(tc.Tool) {
		emit(LoopStep{
			Iter:    iter,
			Type:    StepToolResult,
			Tool:    tc.Tool,
			Content: "PERMISSION REFUSEE : ecriture non autorisee sur cette surface",
			Success: false,
			Error:   "permission refusee: outil d'ecriture non autorise",
		})
		return tc.Tool + " -> PERMISSION DENIED"
	}

	// Executer l'outil

	tr := e.registry.Call(tc)

	actionDesc := tc.Tool

	if tr.Success {

		*consecutiveErrors = 0

		e.lastError = ""

		e.lastToolIter = 0

		result.ActionsCount++

		// Enrichir le registre de boucle avec les entités découvertes
		e.enrichRegistry(tc.Tool, tc.Args, tr.Output)

		resultSummary := tr.Output
		if len(resultSummary) > 120 {
			resultSummary = resultSummary[:120] + "..."
		}
		if tr.Error != "" {
			resultSummary = "ERREUR: " + tr.Error
			if len(resultSummary) > 120 {
				resultSummary = resultSummary[:120] + "..."
			}
		}
		e.calledTools = append(e.calledTools, calledTool{
			Tool:    tc.Tool,
			ArgsKey: argsKey,
			Result:  resultSummary,
			Iter:    iter,
		})

		// Decouvrir automatiquement les blocs listes OU crees

		if tc.Tool == "list_blocs" {
			// Extract blocs
			reBloc := regexp.MustCompile(`"([^"]+)"\\s+bloc_id=([0-9a-f-]+)`)
			for _, m := range reBloc.FindAllStringSubmatch(tr.Output, -1) {
				name := m[1]; id := m[2]
				found := false
				for _, b := range e.discoveredBlocs {
					if b.ID == id { found = true; break }
				}
				if !found { e.discoveredBlocs = append(e.discoveredBlocs, blocRef{Name: name, ID: id}) }
			}
			// Extract etageres
			reEtag := regexp.MustCompile(`"([^"]+)"\\s+etagere_id=([0-9a-f-]+)`)
			for _, m := range reEtag.FindAllStringSubmatch(tr.Output, -1) {
				name := m[1]; id := m[2]
				found := false
				for _, et := range e.discoveredEtageres {
					if et.ID == id { found = true; break }
				}
				if !found { e.discoveredEtageres = append(e.discoveredEtageres, blocRef{Name: name, ID: id}) }
			}
		}

		if tc.Tool == "create_bloc" && tr.Success {

			// Extraire l'UUID du bloc cr<e9><e9> depuis la sortie

			re := regexp.MustCompile(`id=([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)

			m := re.FindStringSubmatch(tr.Output)

			if m != nil {

				id := m[1]

				titleRe := regexp.MustCompile(`"([^"]+)"`)

				tm := titleRe.FindStringSubmatch(tr.Output)

				name := "(bloc cree)"

				if tm != nil {

					name = tm[1]

				}

				found := false

				for _, b := range e.discoveredBlocs {

					if b.ID == id {

						found = true

						break

					}

				}

				if !found {

					e.discoveredBlocs = append(e.discoveredBlocs, blocRef{Name: name, ID: id})

					log.Printf("[Loop] Bloc decouvert automatiquement: %q (id=%s)", name, id)

				}

			}

		}

		actionDesc = fmt.Sprintf("%s -> %d resultats", tc.Tool, 1)

		emit(LoopStep{

			Iter:    iter,

			Type:    StepToolResult,

			Tool:    tr.Tool,

			Content: tr.Output,

			Success: true,

		})

	} else {

		*consecutiveErrors++

		e.lastError = tr.Error

		e.lastToolIter = iter

		actionDesc = fmt.Sprintf("%s -> ERREUR: %s", tc.Tool, tr.Error)

		emit(LoopStep{

			Iter:    iter,

			Type:    StepToolResult,

			Tool:    tr.Tool,

			Content: tr.Error,

			Success: false,

			Error:   tr.Error,

		})

	}

	return actionDesc

}

// Resume reprend une boucle en pause ([ASK]) avec l'input de Nicolas.

func (e *LoopEngine) Resume(task, userInput string, previousHistory []string, onStep func(LoopStep)) LoopResult {

	// Injecter la réponse de Nicolas dans l'historique et relancer

	_ = task

	return e.runWithHistory(previousHistory, userInput, onStep)

}



func (e *LoopEngine) runWithHistory(history []string, userInput string, onStep func(LoopStep)) LoopResult {

	// Relance une boucle après [ASK] avec la réponse de Nicolas

	_ = userInput

	combined := strings.Join(history, "\n")

	return e.Run(combined, onStep)

}



// ── Prompt d'itération réflexif ──────────────────────────────────────────────



// buildIterationPrompt construit le prompt pour une itération donnée.

// Appelé à CHAQUE tour — le modèle reçoit un contexte frais + la trace.

//

// Structure :

//   1. Bannière OUTILS (>> ) — visible, impératif, en premier

//   2. Bannière CONTEXTE — ContextBuilder (modulé si iter > 1)

//   3. TENSION DOUTE/CERTITUDE — pousse à l'exploration outillée

//   4. TRACE + BLOCS DÉCOUVERTS

//   5. TÂCHE

//   6. Ancre >>  (force une action immédiate)

// buildToolSuggestions génère "Ce que tu peux faire maintenant" basé sur les derniers outils.
// Suggère les prochaines actions possibles selon le contexte découvert.
func (e *LoopEngine) buildToolSuggestions() string {
	if len(e.calledTools) == 0 {
		return ""
	}
	
	// Analyser le dernier outil appelé
	lastTool := e.calledTools[len(e.calledTools)-1]
	
	var sb strings.Builder
	sb.WriteString("Ce que tu peux faire maintenant :\n")
	
	switch lastTool.Tool {
	case "list_scanner":
		sb.WriteString("  - list_scanner path=\"...\" pour explorer un dossier\n")
		sb.WriteString("  - search_scanner query=\"...\" pour chercher dans les fichiers\n")
		sb.WriteString("  - read_file path=\"...\" pour lire un fichier\n")
		
	case "list_blocs":
		sb.WriteString("  - list_notes bloc_id=[N] pour voir les notes d'un bloc\n")
		sb.WriteString("  - search_rag query=\"...\" pour chercher dans les notes\n")
		sb.WriteString("  - create_bloc title=\"...\" pour créer un nouveau bloc dans cette étagère\n")
		sb.WriteString("  - create_note title=\"...\" bloc_id=\"...\" content=\"...\" pour écrire une note\n")
		if len(e.discoveredBlocs) > 0 {
			sb.WriteString(fmt.Sprintf("  - read_note title=\"...\" pour lire une note specifique\n"))
		}

	case "list_notes":
		sb.WriteString("  - read_note title=\"...\" pour lire une note par son titre\n")
		sb.WriteString("  - search_rag query=\"...\" pour chercher dans les notes\n")
		sb.WriteString("  - create_note title=\"...\" bloc_id=\"...\" content=\"...\" pour écrire une nouvelle note\n")

	case "search_rag":
		sb.WriteString("  - read_note title=\"...\" pour lire une note trouvee (utilise son titre)\n")
		sb.WriteString("  - search_rag query=\"...\" pour affiner la recherche\n")
		sb.WriteString("  - create_note title=\"...\" bloc_id=\"...\" content=\"...\" pour planter une note\n")
		sb.WriteString("  - create_bloc title=\"...\" pour créer un nouveau bloc (etagere)\n")
		
	case "search_scanner":
		sb.WriteString("  - read_file path=\"...\" pour lire un fichier trouve\n")
		sb.WriteString("  - loupe path=\"...\" pour inspecter un fichier\n")
		
	case "read_note", "read_file":
		sb.WriteString("  - La note est lue. Tu peux repondre a la tache.\n")
		sb.WriteString("  - search_rag query=\"...\" pour approfondir\n")
		
	default:
		// Suggestion générique
		if len(e.discoveredBlocs) > 0 {
			sb.WriteString("  - list_notes bloc_id=[1] pour explorer un bloc\n")
		}
		sb.WriteString("  - search_rag query=\"...\" pour chercher dans les notes\n")
	}
	
	return sb.String()
}

// buildIterationPrompt construit le prompt complet pour une itération.
func (e *LoopEngine) buildIterationPrompt(task string, thoughtTrace []string, iter int) string {
	var sb strings.Builder

	// 1. CONTEXTE (indicatif) — ContextBuilder, seule source de vérité (persona, outils, pouls)
	sb.WriteString("CONTEXTE (indicatif) :\n\n")
	if e.systemContext != "" {
		// Nettoyer le bruit : supprimer la section UUIDs + Horodatage
		// (redondante avec le REGISTRE DE BOUCLE)
		cleanCtx := stripSuppContext(e.systemContext)
		sb.WriteString(cleanCtx)
		sb.WriteString("\n")
	} else {
		if e.config.LibraryID != "" {
			sb.WriteString(fmt.Sprintf("Bibliotheque : %s", e.config.LibraryID))
			if e.config.EtagereID != "" {
				sb.WriteString(fmt.Sprintf(" | Etagere : %s", e.config.EtagereID))
			}
			sb.WriteString("\n")
		}
		sb.WriteString("Aucune note chargee - utilise search_rag pour explorer.\n")
	}
	sb.WriteString("\n")

	// 1b. REGISTRE DE BOUCLE — alias, RAG, entités découvertes
	if e.loopReg != nil {
		regStr := e.loopReg.Format()
		if regStr != "" {
			sb.WriteString("REGISTRE DE BOUCLE :\n")
			sb.WriteString(regStr)
			sb.WriteString("\n\n")
		}
	}

	// 1c. POULS DU PARNASSE — état vivant des services (tour 1 uniquement)
	if e.poulsFn != nil && iter == 1 {
		pouls := e.poulsFn()
		if pouls != "" {
			sb.WriteString("POULS DU PARNASSE :\n")
			sb.WriteString(pouls)
			sb.WriteString("\n\n")
		}
	}

	// 3. REFLEXION (si erreur au tour precedent)
	if e.lastError != "" && iter > 1 {
		sb.WriteString("ERREUR au tour precedent :\n")
		sb.WriteString(e.lastError)
		sb.WriteString("\nNe refais pas la meme chose. Verifie les UUIDs, change de strategie.\n\n")
	}

	// 4. TRACE + BLOCS DECOUVERTS — limitée aux 4 dernières pensées
	if len(thoughtTrace) > 0 || len(e.discoveredBlocs) > 0 || len(e.calledTools) > 0 {
		sb.WriteString("--- Tour ")
		sb.WriteString(fmt.Sprintf("%d", iter))
		if iter < e.config.MaxIterations {
			sb.WriteString(fmt.Sprintf(" / %d", e.config.MaxIterations))
		} else {
			sb.WriteString(" (dernier)")
		}
		sb.WriteString(" ---\n")
		// Garder les MaxThoughtTrace dernières pensées seulement
		traceWindow := thoughtTrace
		if len(traceWindow) > MaxThoughtTrace {
			traceWindow = traceWindow[len(traceWindow)-MaxThoughtTrace:]
		}
		for _, t := range traceWindow {
			sb.WriteString(fmt.Sprintf("  %s\n", t))
		}
		if len(e.calledTools) > 0 {
			sb.WriteString("\n  Deja fait :\n")
			seen := make(map[string]bool)
			// Garder les MaxToolTrace derniers outils uniques seulement
			toolWindow := e.calledTools
			if len(toolWindow) > MaxToolTrace {
				toolWindow = toolWindow[len(toolWindow)-MaxToolTrace:]
			}
			for _, ct := range toolWindow {
				if !seen[ct.ArgsKey] {
					seen[ct.ArgsKey] = true
					if ct.Result != "" {
							// Résultat tronqué à ToolResultMaxChars dans la trace
							result := ct.Result
							if len(result) > ToolResultMaxChars {
								result = result[:ToolResultMaxChars] + "..."
							}
						sb.WriteString(fmt.Sprintf("    - %s (tour %d) → %s\n", ct.Tool, ct.Iter, result))
					} else {
						sb.WriteString(fmt.Sprintf("    - %s (tour %d)\n", ct.Tool, ct.Iter))
					}
				}
			}
		}
		// Afficher la table d'alias si des entites sont connues
		if len(e.discoveredBlocs) > 0 || len(e.discoveredEtageres) > 0 {
			t := buildAliasTable(e.discoveredBlocs, e.discoveredEtageres)
			e.aliasTable = t
			sb.WriteString("\n  IDs disponibles (utilise le numero ou le nom) :\n")
			sb.WriteString(t.Format())
		}
		sb.WriteString("--- Fin trace ---\n\n")
	}

	// 5. TACHE
	sb.WriteString("Tache : ")
	sb.WriteString(task)
	sb.WriteString("\n\n")

	// 5b. CE QUE TU PEUX FAIRE MAINTENANT — suggestions post-outils
	if len(e.calledTools) > 0 {
		suggestions := e.buildToolSuggestions()
		if suggestions != "" {
			sb.WriteString(suggestions)
			sb.WriteString("\n")
		}
	}

	// 6. L'ancre >> invite le modele a repondre par une action ou ✓
	// Les règles et les exemples sont maintenant dans le template Persona
	// (éditable dans context_prompts.json).
	sb.WriteString(">> ")

	return sb.String()
}

func formatArgs(args map[string]string) string {

	parts := make([]string, 0, len(args))

	for k, v := range args {

		parts = append(parts, fmt.Sprintf("%s=%q", k, v))

	}

	return strings.Join(parts, " ")

}



// argsHash crée une clé simple pour détecter les appels redondants.

// On ignore l'ordre des clés. On tronque les valeurs longues.

func argsHash(args map[string]string) string {

	parts := make([]string, 0, len(args))

	for k, v := range args {

		if len(v) > 40 {

			v = v[:40]

		}

		parts = append(parts, k+":"+v)

	}

	sort.Strings(parts)

	return strings.Join(parts, "&")

}



// isWriteTool retourne true si l'outil necessite la permission d'ecriture.

func isWriteTool(name string) bool {

	switch name {

	case "create_note", "update_note", "create_bloc", "move_note", "tag_note":

		return true

	}

	return false

}


func (e *LoopEngine) extractBlocsFromOutput(output string) {
	re := regexp.MustCompile(`"([^"]+)"\s+bloc_id=([0-9a-f-]+)`)
	for _, m := range re.FindAllStringSubmatch(output, -1) {
		name := m[1]
		id := m[2]
		found := false
		for _, b := range e.discoveredBlocs {
			if b.ID == id {
				found = true
				break
			}
		}
		if !found {
			e.discoveredBlocs = append(e.discoveredBlocs, blocRef{Name: name, ID: id})
		}
	}
}

// parsePlan extrait les étapes numérotées d'une réponse [PLAN].

func parsePlan(response string) []string {

	steps := []string{}

	re := regexp.MustCompile(`(?m)^\s*\d+[.)]\s*(.+)$`)

	for _, m := range re.FindAllStringSubmatch(response, 10) {

		step := strings.TrimSpace(m[1])

		step = strings.TrimPrefix(step, "[THOUGHT]")

		step = strings.TrimPrefix(step, "[CALL]")

		step = strings.TrimSpace(step)

		if step != "" {

			steps = append(steps, step)

		}

	}

	return steps

}



// LoopResultToAgentResponse convertit un LoopResult en AgentResponse standard.

func LoopResultToAgentResponse(r LoopResult) *models.AgentResponse {

	return &models.AgentResponse{

		ID:             r.TaskID,

		Response:       r.Summary,

		ProcessingTime: r.Duration.Milliseconds(),

		Timestamp:      time.Now(),

	}

}

// stripSuppContext supprime la section « UUIDs: » avec les IDs bruts
// du contexte système. En mode loop, le REGISTRE DE BOUCLE fournit les alias.
func stripSuppContext(ctx string) string {
	idx := strings.Index(ctx, "UUIDs:")
	if idx < 0 {
		return ctx
	}
	// Trouver la fin du bloc UUIDs (ligne vide ou fin de section)
	end := strings.Index(ctx[idx:], "\n\n")
	if end < 0 {
		return ctx[:idx]
	}
	return ctx[:idx] + ctx[idx+end:]
}

// extractCompletionText extrait le texte après un marqueur de complétion.
// Gère les cas corrompus (DeepSeek transforme ✓ en ✔️��).
func extractCompletionText(line string) string {
	if idx := strings.Index(line, "[DONE]"); idx >= 0 {
		return strings.TrimSpace(line[idx+6:])
	}
	runes := []rune(line)
	for i, r := range runes {
		if r == '\u2713' || r == '\u2714' || r == '\u2705' || r == '\u2611' ||
		   r == '✓' || r == '✔' || r == '✅' || r == '\ufffd' || r == '\ufe0f' {
			continue
		}
		if r == ' ' && i < 3 {
			continue
		}
		return strings.TrimSpace(string(runes[i:]))
	}
	return strings.TrimSpace(line)
}

