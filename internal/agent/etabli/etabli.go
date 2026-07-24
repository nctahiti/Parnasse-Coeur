package etabli

// ============================================================================
// etabli.go — L'Établi de Geppetto
//
// L'Établi est une bibliothèque Parnasse comme les autres, avec une
// organisation fixe en étagères. Geppetto y pose, range, cherche et
// réorganise ses notes et instruments.
//
// Le Bureau existant dans le système (__bureau__, épinglé en tête) sert
// de surface de travail immédiate — le tas où l'on pose avant de ranger.
//
// Relations :
//   Établi Library  → "etabli-de-geppetto"
//   ├── 🎯 Objectif  → étagère (tâche et avancement)
//   ├── 📜 Chronologie → étagère (trace des actions)
//   ├── 🧠 Mémoire   → étagère (notes de synthèse de Geppetto)
//   ├── 💡 Idées     → étagère (questions, doutes, tensions)
//   ├── 🔍 Résultats → étagère (harvests RAG, découvertes)
//   ├── 🧰 Outils    → étagère (instruments disponibles, généré)
//   └── ✋ Interaction → étagère (messages de Nicolas, protégée)
//
// Chaque étagère a un bloc tas par défaut, et peut avoir des blocs
// supplémentaires que Geppetto crée pour organiser son travail.
// ============================================================================

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nicol/parnasse-backend/internal/contextbuilder"
	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/storage"
)

// ── Constantes ─────────────────────────────────────────────────────────────

const (
	LibraryName = "Établi de Geppetto"

	// Noms des étagères (utilisés par FindSystemShelf)
	ShelfObjectif    = "objectif"
	ShelfChronologie = "chronologie"
	ShelfMemoire     = "memoire"
	ShelfIdees       = "idees"
	ShelfResultats   = "resultats"
	ShelfOutils      = "outils"
	ShelfInteraction = "interaction"

	// Ordre d'affichage des étagères
	OrderObjectif    = 0
	OrderChronologie = 1
	OrderMemoire     = 2
	OrderIdees       = 3
	OrderResultats   = 4
	OrderOutils      = 5
	OrderInteraction = 6

	// Tags système
	TagPenseeGeppetto = "geppetto:pensee"
	TagQuestion       = "geppetto:question"
	TagDecision       = "geppetto:decision"
	TagAction         = "geppetto:action"
	TagNoteNicolas    = "nicolas:note"

	// Métadonnée persistée pour retrouver l'ID de la bibliothèque Établi
	etabliIDFile = ".etabli_library_id"
)

// ── UUID déterministe ─────────────────────────────────────────────────────

var etabliNamespace = uuid.MustParse("6ba7b810-9dad-11d1-80b4-00c04fd430c8")

func etabliUUID() string {
	return uuid.NewSHA1(etabliNamespace, []byte("etabli-de-geppetto")).String()
}

// ── Établi ─────────────────────────────────────────────────────────────────

// Établi est l'espace de travail persistant de Geppetto.
// Thread-safe (mutex pour les accès concurrents depuis la boucle).
type Établi struct {
	fs   *storage.FileStorage
	lib  *models.Library // chargé au init
	mu   sync.Mutex

	// ID résolus (set une fois à l'init)
	etagereIDs map[string]string // shelf name → etagere ID
	tasIDs     map[string]string // shelf name → bloc __tas__ ID
}

// NoteRésumée est une vue légère d'une note sur l'Établi.
type NoteRésumée struct {
	ID        string    `json:"id"`
	Titre     string    `json:"titre"`
	Contenu   string    `json:"contenu,omitempty"`
	Étagère   string    `json:"etagere"`
	Bloc      string    `json:"bloc"`
	BlocID    string    `json:"bloc_id,omitempty"`
	Tags      []string  `json:"tags,omitempty"`
	Créée     time.Time `json:"creee"`
	Modifiée  time.Time `json:"modifiee"`
}

// ÉtatÉtabli est un résumé complet de l'Établi pour le prompt et l'UI.
type ÉtatÉtabli struct {
	NotesTotales   int                    `json:"notes_totales"`
	ParÉtagère     map[string]int         `json:"par_etagere"`
	Questions      []NoteRésumée          `json:"questions,omitempty"`      // notes avec tag geppetto:question
	DernièresActions []NoteRésumée         `json:"dernieres_actions,omitempty"` // 5 dernières entrées chronologie
	TâcheCourante  string                 `json:"tache_courante,omitempty"`
	MessageNicolas string                 `json:"message_nicolas,omitempty"`
	Étagères       []string               `json:"etageres"`
}

// ── Construction ───────────────────────────────────────────────────────────

// New crée ou retrouve l'Établi de Geppetto.
// Idempotent — appelé à chaque démarrage du Cœur.
// L'ID de la bibliothèque est déterministe (SHA1), toujours le même.
// Les étagères sont créées si absentes.
func New(fs *storage.FileStorage) (*Établi, error) {
	e := &Établi{
		fs:         fs,
		etagereIDs: make(map[string]string),
		tasIDs:     make(map[string]string),
	}

	libID := etabliUUID()
	dataPath := fs.DataPath()

	// Persister l'ID pour retrouver la bibliothèque
	idFilePath := filepath.Join(dataPath, etabliIDFile)
	if _, err := os.Stat(idFilePath); os.IsNotExist(err) {
		os.WriteFile(idFilePath, []byte(libID), 0644)
	}

	// Charger ou créer la bibliothèque
	lib, err := fs.LoadLibraryMetadata(libID)
	if err != nil {
		// Créer avec l'ID spécifique (via écriture directe du .metadata.json)
		libDir := filepath.Join(dataPath, "libraries", libID)
		os.MkdirAll(libDir, 0755)
		libMeta := models.Library{
			ID:          libID,
			Name:        LibraryName,
			Description: "Atelier de Geppetto — espace de travail persistant",
			CreatedDate: time.Now(),
			UpdatedDate: time.Now(),
			InstanceID:  fs.BasePath(), // fallback — assez pour identifier
			Owner:       models.LibraryOwnerUser,
		}
		metaBytes, _ := json.MarshalIndent(libMeta, "", "  ")
		os.WriteFile(filepath.Join(libDir, ".metadata.json"), metaBytes, 0644)
		if err := fs.EnsureSystemShelves(libID); err != nil {
			return nil, fmt.Errorf("etabli: étagères système: %w", err)
		}
		lib = libMeta
		log.Printf("[Établi] Nouvelle bibliothèque créée: %s", libID[:8])
	} // else: lib already loaded from LoadLibraryMetadata
	e.lib = &lib

	// Créer les étagères de l'Établi
	if err := e.ensureShelves(); err != nil {
		return nil, fmt.Errorf("etabli: étagères: %w", err)
	}

	log.Printf("[Établi] Prêt — %d étagères, bibliothèque %s", len(e.etagereIDs), e.lib.ID[:8])
	return e, nil
}

func (e *Établi) ensureShelves() error {
	// Lister les étagères existantes
	existing, err := e.fs.ListEtageres(e.lib.ID)
	if err != nil {
		return err
	}
	existingMap := make(map[string]string) // title → id
	for _, et := range existing {
		existingMap[et.Title] = et.ID
	}

	// Nettoyer les dossiers orphelins (sans .metadata.json) qui polluent
	// le répertoire et provoquent des doublons au redémarrage.
	e.fs.CleanOrphanEtagereDirs(e.lib.ID)

	// Créer les étagères manquantes dans l'ordre
	for _, name := range []string{
		ShelfObjectif, ShelfChronologie, ShelfMemoire,
		ShelfIdees, ShelfResultats, ShelfOutils, ShelfInteraction,
	} {
		id, ok := existingMap[name]
		if !ok {
			// Créer l'étagère
			et, err := e.fs.CreateEtagere(e.lib.ID, name, "")
			if err != nil {
				// Peut-être collision de création — re-lister
				existing, err := e.fs.ListEtageres(e.lib.ID)
				if err != nil {
					return fmt.Errorf("création étagère %s: %w", name, err)
				}
				for _, et := range existing {
					if et.Title == name {
						id = et.ID
						break
					}
				}
				if id == "" {
					return fmt.Errorf("création étagère %s: étagère introuvable après création", name)
				}
			} else {
				id = et.ID
			}
			log.Printf("[Établi] Nouvelle étagère: %s (%s)", name, id[:8])
		}
		e.etagereIDs[name] = id

		// 3. Créer le tas dans chaque étagère
		tasID, err := e.fs.EnsureTas(e.lib.ID, id)
		if err != nil {
			return fmt.Errorf("création tas pour %s: %w", name, err)
		}
		e.tasIDs[name] = tasID
	}

	return nil
}

// ── Instruments — Lecture ──────────────────────────────────────────────────

// Lire retourne le contenu d'une étagère (toutes les notes de tous les blocs).
// Si bloc est spécifié, seulement les notes de ce bloc.
func (e *Établi) Lire(etagere, blocID string) ([]NoteRésumée, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	shelfID, ok := e.etagereIDs[etagere]
	if !ok {
		return nil, fmt.Errorf("etagère %q inconnue", etagere)
	}

	blocs, err := e.fs.ListBlocs(e.lib.ID, shelfID)
	if err != nil {
		return nil, fmt.Errorf("lecture %s: %w", etagere, err)
	}

	var notes []NoteRésumée
	for _, b := range blocs {
		if blocID != "" && b.ID != blocID {
			continue
		}
		ns, err := e.fs.ListNotes(e.lib.ID, shelfID, b.ID)
		if err != nil {
			continue
		}
		for _, n := range ns {
			notes = append(notes, NoteRésumée{
				ID:       n.ID,
				Titre:    n.Title,
				Contenu:  n.Content,
				Étagère:  etagere,
				Bloc:     b.Title,
				BlocID:   b.ID,
				Tags:     n.Tags,
				Créée:    n.CreatedDate,
				Modifiée: n.UpdatedDate,
			})
		}
	}

	if notes == nil {
		notes = []NoteRésumée{}
	}
	return notes, nil
}

// Chercher cherche dans toutes les notes de l'Établi par contenu.
// Simple containement (la recherche sémantique est déléguée au Scanner/RAG).
func (e *Établi) Chercher(terme string) ([]NoteRésumée, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	terme = strings.ToLower(terme)
	var résultats []NoteRésumée

	for shelfName, shelfID := range e.etagereIDs {
		if shelfName == ShelfOutils {
			continue // outils = généré, pas de recherche
		}
		blocs, err := e.fs.ListBlocs(e.lib.ID, shelfID)
		if err != nil {
			continue
		}
		for _, b := range blocs {
			ns, err := e.fs.ListNotes(e.lib.ID, shelfID, b.ID)
			if err != nil {
				continue
			}
			for _, n := range ns {
				if strings.Contains(strings.ToLower(n.Title), terme) ||
					strings.Contains(strings.ToLower(n.Content), terme) {
					résultats = append(résultats, NoteRésumée{
						ID:       n.ID,
						Titre:    n.Title,
						Contenu:  n.Content,
						Étagère:  shelfName,
						Bloc:     b.Title,
						BlocID:   b.ID,
						Tags:     n.Tags,
						Créée:    n.CreatedDate,
						Modifiée: n.UpdatedDate,
					})
				}
			}
		}
	}

	return résultats, nil
}

// État retourne un résumé complet de l'Établi.
// Utilisé par :
//   - Le prompt LLM (format texte)
//   - L'API REST (format JSON pour Flutter)
func (e *Établi) État() (*ÉtatÉtabli, error) {
	// NOTE : ne PAS prendre le lock ici — les appels à Lire() gèrent leur propre lock.
	// Prendre le lock causerait un deadlock (sync.Mutex n'est pas réentrant).

	état := &ÉtatÉtabli{
		ParÉtagère: make(map[string]int),
	}

	total := 0
	for name, shelfID := range e.etagereIDs {
		blocs, err := e.fs.ListBlocs(e.lib.ID, shelfID)
		if err != nil {
			continue
		}
		count := 0
		for _, b := range blocs {
			ns, err := e.fs.ListNotes(e.lib.ID, shelfID, b.ID)
			if err != nil {
				continue
			}
			count += len(ns)
		}
		état.ParÉtagère[name] = count
		total += count
		état.Étagères = append(état.Étagères, name)
	}
	état.NotesTotales = total

	// Récupérer les questions en suspens
	questions, _ := e.Lire(ShelfIdees, "")
	for _, q := range questions {
		for _, tag := range q.Tags {
			if tag == TagQuestion {
				état.Questions = append(état.Questions, q)
				break
			}
		}
	}

	// Récupérer la tâche courante
	tâcheNotes, _ := e.Lire(ShelfObjectif, "")
	if len(tâcheNotes) > 0 {
		état.TâcheCourante = tâcheNotes[0].Contenu
		// On pourrait chercher la dernière note avec TagDecision pour le statut
	}

	// Récupérer le dernier message de Nicolas
	interactions, _ := e.Lire(ShelfInteraction, "")
	if len(interactions) > 0 {
		état.MessageNicolas = interactions[len(interactions)-1].Contenu
	}

	return état, nil
}

// FormatPrompt retourne l'Établi formaté pour injection dans le prompt LLM.
func (e *Établi) FormatPrompt() string {
	état, err := e.État()
	if err != nil {
		return "(Établi indisponible)"
	}

	var sb strings.Builder
	sb.WriteString("📋 **ÉTABLI**\n\n")

	for _, name := range []string{
		ShelfObjectif, ShelfChronologie, ShelfMemoire,
		ShelfIdees, ShelfResultats, ShelfInteraction,
	} {
		count := état.ParÉtagère[name]
		if count == 0 {
			continue
		}
		notes, _ := e.Lire(name, "")
		title := name
		switch name {
		case ShelfObjectif:    title = "🎯 Objectif"
		case ShelfChronologie: title = "📜 Chronologie"
		case ShelfMemoire:     title = "🧠 Mémoire"
		case ShelfIdees:       title = "💡 Idées"
		case ShelfResultats:   title = "🔍 Résultats"
		case ShelfInteraction: title = "✋ Nicolas a dit"
		}
		sb.WriteString(fmt.Sprintf("%s (%d note(s)):\n", title, count))
		for i, n := range notes {
			if i >= 3 { // max 3 par étagère dans le prompt
				sb.WriteString(fmt.Sprintf("  ... et %d autre(s)\n", count-3))
				break
			}
			contenu := n.Contenu
			if len(contenu) > 150 {
				contenu = contenu[:150] + "..."
			}
			sb.WriteString(fmt.Sprintf("  • %s", n.Titre))
			if contenu != "" {
				sb.WriteString(fmt.Sprintf(": %s", contenu))
			}
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}

	return sb.String()
}

// ── Instruments — Écriture ─────────────────────────────────────────────────

// Écrire crée une note dans l'étagère et le bloc spécifiés.
// Si blocID est vide, utilise le tas de l'étagère.
// Retourne l'ID de la note créée.
func (e *Établi) Écrire(etagere, blocID, titre, contenu string, tags []string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	shelfID, ok := e.etagereIDs[etagere]
	if !ok {
		return "", fmt.Errorf("etagère %q inconnue", etagere)
	}

	if blocID == "" {
		var err error
		blocID, err = e.fs.EnsureTas(e.lib.ID, shelfID)
		if err != nil {
			return "", fmt.Errorf("écrire %s: tas: %w", etagere, err)
		}
	}

	if tags == nil {
		tags = []string{}
	}

	note, err := e.fs.CreateNote(e.lib.ID, shelfID, blocID, titre, contenu, -1)
	if err != nil {
		return "", fmt.Errorf("écrire %s: %w", etagere, err)
	}

	// Ajouter les tags (mise à jour après création)
	if len(tags) > 0 || len(note.Tags) > 0 {
		newTags := append(note.Tags, tags...)
		if err := e.fs.UpdateNote(e.lib.ID, shelfID, blocID, note.ID, note.Title, note.Content, newTags); err != nil {
			log.Printf("[Établi] avertissement: tags non sauvegardés: %v", err)
		}
	}

	log.Printf("[Établi] Note créée — %s/%s: %s", etagere, blocID[:8], titre)
	return note.ID, nil
}

// Réorganiser déplace une note d'une étagère/bloc à un autre.
// Permet à Geppetto de ranger : une question résolue → Idées → Mémoire.
func (e *Établi) Réorganiser(noteID, sourceEtagere, sourceBloc, cibleEtagere, cibleBloc string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	srcShelf, ok := e.etagereIDs[sourceEtagere]
	if !ok {
		return fmt.Errorf("étagère source %q inconnue", sourceEtagere)
	}
	dstShelf, ok := e.etagereIDs[cibleEtagere]
	if !ok {
		return fmt.Errorf("étagère cible %q inconnue", cibleEtagere)
	}

	if cibleBloc == "" {
		var err error
		cibleBloc, err = e.fs.EnsureTas(e.lib.ID, dstShelf)
		if err != nil {
			return fmt.Errorf("réorganiser: tas cible: %w", err)
		}
	}

	if _, err := e.fs.MoveNote(e.lib.ID, srcShelf, sourceBloc, noteID, e.lib.ID, dstShelf, cibleBloc, -1); err != nil {
		return fmt.Errorf("réorganiser: %w", err)
	}

	log.Printf("[Établi] Note déplacée — %s/%s → %s/%s", noteID[:8], sourceEtagere, cibleEtagere, cibleBloc[:8])
	return nil
}

// Résumer produit un résumé textuel d'une étagère pour le prompt.
// Utilisé quand une étagère devient trop longue — le résumé remplace
// le détail dans le prompt, mais le détail reste consultable.
func (e *Établi) Résumer(etagere string) (string, error) {
	notes, err := e.Lire(etagere, "")
	if err != nil {
		return "", err
	}

	if len(notes) == 0 {
		return fmt.Sprintf("Étagère %s: vide", etagere), nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Étagère %s — %d notes:\n", etagere, len(notes)))
	for i, n := range notes {
		if i >= 10 {
			sb.WriteString(fmt.Sprintf("… et %d autres\n", len(notes)-10))
			break
		}
		contenu := n.Contenu
		if len(contenu) > 80 {
			contenu = contenu[:80] + "…"
		}
		sb.WriteString(fmt.Sprintf("  • %s", n.Titre))
		if contenu != "" {
			sb.WriteString(fmt.Sprintf(" — %s", contenu))
		}
		sb.WriteString("\n")
	}

	return sb.String(), nil
}

// ── BuildAssemblers — pont vers le ContextBuilder ────────────────────────

// RAGSearchFn définit la signature d'une fonction de recherche RAG utilisée
// pour peupler les couches Fondation depuis Parnasse.
type RAGSearchFn func(query string, budget int, count int, maxChunk int, dispersed bool) string

// BuildAssemblers produit les 7 assembleurs du ContextBuilder alimentés par
// les étagères de l'Établi. Conçu pour le mode boucle — les couches 0, 1 et 6
// sont conservées (Idées → Tensions, Interaction+Objectif → Requete).
//
// Paramètres :
//   lt            → index de la couche (0-6)
//   query         → requête en cours (tâche ou dernière pensée)
//   searchRAG     → fonction de recherche RAG (si nulle, RAG désactivé)
//   prompts       → templates éditables (peuvent être nil)
//   view          → portée de la vue (library/etagere/bloc)
func (e *Établi) BuildAssemblers(
	query string,
	searchRAG RAGSearchFn,
	prompts *models.ContextPrompts,
	view string,
) []contextbuilder.LayerAssembler {
	if prompts == nil {
		prompts = &models.ContextPrompts{}
	}

	return []contextbuilder.LayerAssembler{
		// Layer 0 — Persona (système, pas d'Établi)
		func(lt contextbuilder.LayerType, budget int) string {
			tpl := prompts.Persona
			if tpl == "" {
				tpl = "Tu es Geppetto, artisan du Parnasse Numérique."
			}
			return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), tpl)
		},

		// Layer 1 — Tensions → Établi 💡 Idées (questions en suspens)
		func(lt contextbuilder.LayerType, budget int) string {
			content, _ := e.Résumer(ShelfIdees)
			if content == "" {
				if prompts.Tensions != "" {
					content = prompts.Tensions
				} else {
					return ""
				}
			}
			return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), content)
		},

		// Layer 2 — Fondation courte → 🔍 Résultats (harvests RAG)
		func(lt contextbuilder.LayerType, budget int) string {
			content, _ := e.Résumer(ShelfResultats)
			if content == "" && searchRAG != nil && query != "" {
				content = searchRAG(query, budget, 3, 100, true)
			}
			if content == "" {
				return ""
			}
			return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), content)
		},

		// Layer 3 — Fondation longue → 🧠 Mémoire (synthèses)
		func(lt contextbuilder.LayerType, budget int) string {
			content, _ := e.Résumer(ShelfMemoire)
			if len(content) < 20 && searchRAG != nil && query != "" {
				rng := searchRAG(query, budget, 5, 200, false)
				if rng != "" {
					if content == "" {
						content = rng
					} else {
						content += "\n\n--- Recherche Parnasse ---\n" + rng
					}
				}
			}
			if content == "" {
				return ""
			}
			return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), content)
		},

		// Layer 4 — Historique → 📜 Chronologie (trace des actions)
		func(lt contextbuilder.LayerType, budget int) string {
			content, _ := e.Résumer(ShelfChronologie)
			if content == "" {
				return ""
			}
			return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), content)
		},

		// Layer 5 — Contexte supplémentaire → résumé Établi + extra
		func(lt contextbuilder.LayerType, budget int) string {
			content := e.FormatPrompt()
			if content == "" && prompts.ContexteSuppl != "" {
				content = prompts.ContexteSuppl
			}
			if content == "" {
				return ""
			}
			return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), content)
		},

		// Layer 6 — Requête → ✋ Interaction + 🎯 Objectif
		func(lt contextbuilder.LayerType, budget int) string {
			interactions, _ := e.Lire(ShelfInteraction, "")
			objectifs, _ := e.Lire(ShelfObjectif, "")

			var sb strings.Builder
			// Message de Nicolas
			if len(interactions) > 0 {
				last := interactions[len(interactions)-1]
				sb.WriteString(fmt.Sprintf("Message de Nicolas: %s", last.Contenu))
			}
			// Tâche courante
			if len(objectifs) > 0 {
				lastObj := objectifs[len(objectifs)-1]
				if sb.Len() > 0 {
					sb.WriteString("\n\n")
				}
				sb.WriteString(fmt.Sprintf("Tâche: %s", lastObj.Contenu))
			}
			// Fallback : la requête directe
			if sb.Len() == 0 {
				if query != "" {
					sb.WriteString(query)
				} else {
					return ""
				}
			}
			return fmt.Sprintf("%s\n%s", contextbuilder.LayerHeader(lt), sb.String())
		},
	}
}

// ── Accès aux IDs (pour le reste du système) ───────────────────────────────

func (e *Établi) LibraryID() string            { return e.lib.ID }
func (e *Établi) ShelfID(name string) string    { return e.etagereIDs[name] }
func (e *Établi) TasID(name string) string      { return e.tasIDs[name] }
func (e *Établi) FileStorage() *storage.FileStorage { return e.fs }
