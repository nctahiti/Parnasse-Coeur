package tools

// ============================================================================
// parnasse.go — Exécuteur des outils Parnasse
//
// Implémente ToolExecutor pour les 4 familles d'outils Parnasse :
//   search  → RAG + fulltext
//   read    → notes, blocs
//   write   → créer, modifier
//   move    → déplacer
//
// Le storage et l'indexer sont injectés à la création.
// ============================================================================

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"github.com/nicol/parnasse-backend/internal/rag"
	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/storage"
)

// normalize retire les accents et met en minuscules pour comparaison fulltext.
// "Poésie" → "poesie", "mémoire" → "memoire"
func normalize(s string) string {
	t := transform.Chain(norm.NFD, transform.RemoveFunc(func(r rune) bool {
		return unicode.Is(unicode.Mn, r) // Mn = non-spacing marks (accents)
	}), norm.NFC)
	result, _, _ := transform.String(t, strings.ToLower(s))
	return result
}

// ParnasseExecutor exécute les outils Parnasse.
type ParnasseExecutor struct {
	storage *storage.FileStorage
	indexer *rag.Indexer

	boussole *Boussole
}

// NewParnasseExecutor crée un exécuteur Parnasse.
func NewParnasseExecutor(s *storage.FileStorage, idx *rag.Indexer) *ParnasseExecutor {
	return &ParnasseExecutor{storage: s, indexer: idx}
}
// SetBoussole attache une boussole a l'executeur (injectee par le constructeur).
func (e *ParnasseExecutor) SetBoussole(b *Boussole) {
	e.boussole = b
}


// Execute dispatche vers le bon handler selon le nom de l'outil.
func (e *ParnasseExecutor) Execute(call ToolCall) ToolResult {
	switch call.Tool {
	case "search_rag":
		return e.searchRAG(call)
	case "search_fulltext":
		return e.searchFulltext(call)
	case "read_note":
		return e.readNote(call)
	case "list_notes":
		return e.listNotes(call)
	case "read_note_range":
		return e.readNoteRange(call)
	case "list_blocs":
		return e.listBlocs(call)
	case "read_file":
		return e.readFile(call)
	case "search_scanner":
		return e.searchScanner(call)
	case "create_note":
		return e.createNote(call)
	case "update_note":
		return e.updateNote(call)
	case "create_bloc":
		return e.createBloc(call)
	case "create_etagere":
		return e.createBloc(call) // alias — une étagère = un bloc dans Parnasse
	case "move_note":
		return e.moveNote(call)
	case "tag_note":
		return e.tagNote(call)
	case "patch_note":
		return e.patchNote(call)
	case "read_chunk":
		return e.readChunk(call)
	case "bookmark":
		return e.bookmarkTool(call)
	case "list_bookmarks":
		return e.listBookmarks(call)
	case "drop_bookmark":
		return e.dropBookmark(call)
	case "charger_skill":
		return e.chargerSkillTool(call)
	case "loupe":
		return e.loupeTool(call)
	case "loupe_query":
		return e.loupeQueryTool(call)
	case "loupe_content":
		return e.loupeContentTool(call)
	case "loupe_scope":
		return e.loupeScopeTool(call)
	case "loupe_session":
		return e.loupeSessionTool(call)
	case "loupe_jump":
		return e.loupeJumpTool(call)
	case "list_scanner":
		return e.listScanner(call)
	default:
		return ToolResult{Tool: call.Tool, Success: false, Error: "outil inconnu: " + call.Tool}
	}
}

// ── Search ────────────────────────────────────────────────────────────────────


// breadcrumb construit le chemin d'acces complet "Bibliotheque > Etagere > Bloc"
// Pour guider le modele dans la hierarchie sans renommer les donnees.
func (e *ParnasseExecutor) breadcrumb(libID, etID, blID string) string {
	parts := []string{}
	if libID != "" {
		lib, err := e.storage.LoadLibraryMetadata(libID)
		if err == nil && lib.Name != "" {
			parts = append(parts, lib.Name)
		}
	}
	if etID != "" {
		et, err := e.storage.LoadEtagereMetadata(libID, etID)
		if err == nil && et.Title != "" {
			parts = append(parts, et.Title)
		}
	}
	if blID != "" && etID != "" {
		blocs, err := e.storage.ListBlocs(libID, etID)
		if err == nil {
			for _, b := range blocs {
				if b.ID == blID && b.Title != "" {
					parts = append(parts, b.Title)
					break
				}
			}
		}
	}
	return strings.Join(parts, " > ")
}
func (e *ParnasseExecutor) searchRAG(call ToolCall) ToolResult {
	query := call.Args["query"]
	if query == "" {
		return errResult(call.Tool, "arg query requis")
	}
	limitStr := call.Args["limit"]
	limit := 5
	if limitStr != "" {
		fmt.Sscanf(limitStr, "%d", &limit)
	}

	libID := call.Args["library_id"]
	scope := call.Args["scope"]
	if scope == "" {
		scope = "library"
	}

	// Si pas de library_id : chercher dans toutes les libraries user
	if libID == "" {
		libID = e.firstUserLibrary()
	}

	ragCtx := rag.NewRAGContext(e.indexer)
	sf := rag.ScopeFilter{
		Level:     rag.ScopeLevel(scope),
		LibraryID: libID,
		EtagereID: call.Args["etagere_id"],
		BlocID:    call.Args["bloc_id"],
	}
	results, err := ragCtx.SearchContextScoped(query, sf, limit)
	if err != nil {
		return errResult(call.Tool, err.Error())
	}
	if len(results) == 0 {
		return ToolResult{
			Tool:    call.Tool,
			Success: true,
			Output:  "Aucun résultat trouvé pour: " + query,
		}
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("%d note(s) trouvée(s) pour %q :\n", len(results), query))
	for i, r := range results {
		bc := ""
		if r.BlocID != "" {
			bc = e.breadcrumb(libID, call.Args["etagere_id"], r.BlocID)
		}
		sb.WriteString(fmt.Sprintf("\n[%d] %q (score %.2f)\n", i+1, r.NoteTitle, r.Score))
		sb.WriteString(fmt.Sprintf("    chemin: %s  note_id=%s\n", bc, r.NoteID))
		chunk := r.Chunk
		if len(chunk) > 300 {
			chunk = chunk[:300] + "…"
		}
		sb.WriteString("    " + strings.ReplaceAll(chunk, "\n", "\n    ") + "\n")
	}

	data := map[string]string{}
	if len(results) > 0 {
		data["first_note_id"] = results[0].NoteID
		data["first_bloc_id"] = results[0].BlocID
		data["count"] = fmt.Sprintf("%d", len(results))
	}

	return ToolResult{Tool: call.Tool, Success: true, Output: sb.String(), Data: data}
}

// searchScanner interroge le Scanner Parnasse (port 9999) pour chercher
// dans TOUS les fichiers du projet (code, philosophie, configuration,
// documentation). Le Scanner est un index vectoriel + BM25 qui surveille
// coeur/, Chronos/, et .openclaw/workspace/.
func (e *ParnasseExecutor) searchScanner(call ToolCall) ToolResult {
	query := call.Args["query"]
	if query == "" {
		return errResult(call.Tool, "arg query requis")
	}

	limitStr := call.Args["limit"]
	limit := 5
	if limitStr != "" {
		fmt.Sscanf(limitStr, "%d", &limit)
	}
	if limit > 10 {
		limit = 10
	}

	mode := call.Args["mode"]
	if mode == "" || mode != "keyword" && mode != "semantic" {
		mode = "keyword"
	}

	reqBody, _ := json.Marshal(map[string]interface{}{
		"query": query,
		"mode":  mode,
		"top_k": limit,
	})

	resp, err := http.Post("http://localhost:9999/search",
		"application/json",
		bytes.NewReader(reqBody))
	if err != nil {
		return errResult(call.Tool, "scanner injoignable: "+err.Error())
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return errResult(call.Tool, fmt.Sprintf("scanner erreur %d", resp.StatusCode))
	}

	var scannerResp struct {
		Results []struct {
			NoteID string  `json:"note_id"`
			Title  string  `json:"title"`
			Chunk  string  `json:"chunk"`
			Score  float64 `json:"score"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&scannerResp); err != nil {
		return errResult(call.Tool, "reponse scanner invalide: "+err.Error())
	}

	if len(scannerResp.Results) == 0 {
		return ToolResult{
			Tool:    call.Tool,
			Success: true,
			Output:  "Aucun resultat trouve dans les fichiers du projet pour: " + query,
		}
	}

	var sb strings.Builder
	plural := "fichier"
	if len(scannerResp.Results) > 1 {
		plural += "s"
	}
	sb.WriteString(fmt.Sprintf("%d %s trouve(s) dans le projet pour %q :\n",
		len(scannerResp.Results), plural, query))
	for i, r := range scannerResp.Results {
		title := r.Title
		if title == "" {
			title = r.NoteID
		}
		sb.WriteString(fmt.Sprintf("\n[%d] %s (score %.2f)\n", i+1, title, r.Score))
		chunk := r.Chunk
		if len(chunk) > 300 {
			chunk = chunk[:300] + "…"
		}
		sb.WriteString("    " + strings.ReplaceAll(chunk, "\n", "\n    ") + "\n")
	}

	return ToolResult{Tool: call.Tool, Success: true, Output: sb.String()}
}

// ── Read File ──────────────────────────────────────────────────────────────────

// readFile lit un fichier du projet et retourne son contenu.
// Seuls les chemins dans les dossiers autorises sont accessibles.
func (e *ParnasseExecutor) readFile(call ToolCall) ToolResult {
	path := call.Args["path"]
	if path == "" {
		return errResult(call.Tool, "arg path requis")
	}

	// Dossiers racines autorises
	allowedRoots := []string{
		`C:\Users\nicol\Desktop\Projet Parnasse`,
		`C:\Users\nicol\.openclaw\workspace`,
		`C:\Users\nicol\parnasse-data`,
	}

	// Nettoyer le path : remplacer / par \, resoudre ~
	cleanPath := strings.ReplaceAll(strings.ReplaceAll(path, "/", "\\"), "~\\", `C:\Users\nicol\`)
	if !strings.Contains(cleanPath, ":\\") {
		// Chemin relatif → essayer chaque racine
		var found bool
		for _, root := range allowedRoots {
			try := root + "\\" + cleanPath
			if _, err := os.Stat(try); err == nil {
				cleanPath = try
				found = true
				break
			}
		}
		if !found {
			return errResult(call.Tool, "fichier introuvable: "+path+" (essaye chemin absolu)")
		}
	}

	// Verifier que le chemin est dans une racine autorisee
	allowed := false
	for _, root := range allowedRoots {
		if strings.HasPrefix(strings.ToLower(cleanPath), strings.ToLower(root)) {
			allowed = true
			break
		}
	}
	if !allowed {
		return errResult(call.Tool, "acces refuse: le chemin doit etre dans le projet Parnasse")
	}

	// Lire le fichier
	data, err := os.ReadFile(cleanPath)
	if err != nil {
		return errResult(call.Tool, "erreur lecture: "+err.Error())
	}

	content := string(data)

	// Limite optionnelle
	if limitStr := call.Args["limit"]; limitStr != "" {
		if limit, err := strconv.Atoi(limitStr); err == nil && limit > 0 && len(content) > limit {
			content = content[:limit] + "\n... [tronque a " + limitStr + " caracteres]"
		}
	}

	// Message de retour (pas de limite = fichier complet)
	prefix := fmt.Sprintf("Fichier: %s (%d caracteres)\n---\n", cleanPath, len(data))
	if limitStr := call.Args["limit"]; limitStr != "" {
		prefix = fmt.Sprintf("Fichier: %s (%d caracteres, affiche %s)\n---\n", cleanPath, len(data), limitStr)
	}

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  prefix + content,
	}
}

func (e *ParnasseExecutor) searchFulltext(call ToolCall) ToolResult {
	query := call.Args["query"]
	if query == "" {
		return errResult(call.Tool, "arg query requis")
	}
	field := call.Args["field"]
	if field == "" {
		field = "both"
	}

	libID := e.firstUserLibrary()
	etageres, _ := e.storage.ListEtageres(libID)

	var matches []string
	queryNorm := normalize(query)

	for _, et := range etageres {
		blocs, _ := e.storage.ListBlocs(libID, et.ID)
		for _, bl := range blocs {
			notes, _ := e.storage.ListNotes(libID, et.ID, bl.ID)
			for _, n := range notes {
				hit := false
				if field == "title" || field == "both" {
					hit = strings.Contains(normalize(n.Title), queryNorm)
				}
				if !hit && (field == "content" || field == "both") {
					hit = strings.Contains(normalize(n.Content), queryNorm)
				}
				// Chercher aussi dans les tags sémantiques
				if !hit {
					for _, tag := range n.Tags {
						if strings.Contains(normalize(tag), queryNorm) {
							hit = true
							break
						}
					}
				}
				if hit {
					bc := e.breadcrumb(libID, et.ID, bl.ID)
				matches = append(matches, fmt.Sprintf("- %q  [%s]  note_id=%s",
						bc, n.Title, n.ID, bl.ID))
				}
			}
		}
	}

	if len(matches) == 0 {
		return ToolResult{Tool: call.Tool, Success: true, Output: "Aucune note contenant: " + query}
	}
	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  fmt.Sprintf("%d résultat(s) :\n%s", len(matches), strings.Join(matches, "\n")),
		Data:    map[string]string{"count": fmt.Sprintf("%d", len(matches))},
	}
}

// ── Read ──────────────────────────────────────────────────────────────────────

// findNoteByTitle cherche une note par son titre dans une bibliothèque.
// Retourne les IDs (lib, etagere, bloc) et la note trouvée, ou nil.
// Comparaison insensible à la casse et aux accents.
func (e *ParnasseExecutor) findNoteByTitle(libID, title string) (string, string, string, *models.Note) {
	titleNorm := normalize(title)

	// Chercher dans une bibliothèque spécifique, ou toutes
	var libs []string
	if libID != "" {
		libs = []string{libID}
	} else {
		libraries, err := e.storage.ListLibraries()
		if err != nil {
			return "", "", "", nil
		}
		for _, l := range libraries {
			libs = append(libs, l.ID)
		}
	}

	for _, lid := range libs {
		etageres, err := e.storage.ListEtageres(lid)
		if err != nil {
			continue
		}
		for _, et := range etageres {
			blocs, err := e.storage.ListBlocs(lid, et.ID)
			if err != nil {
				continue
			}
			for _, bl := range blocs {
				notes, err := e.storage.ListNotes(lid, et.ID, bl.ID)
				if err != nil {
					continue
				}
				for _, n := range notes {
					if normalize(n.Title) == titleNorm {
						return lid, et.ID, bl.ID, &n
					}
				}
			}
		}
	}
	return "", "", "", nil
}

// readNote lit une note par son ID ou par son titre.
func (e *ParnasseExecutor) readNote(call ToolCall) ToolResult {
	libID := call.Args["library_id"]
	etID  := call.Args["etagere_id"]
	blID  := call.Args["bloc_id"]
	nID   := call.Args["note_id"]
	title := call.Args["title"]

	// Recherche par titre si pas de note_id
	if nID == "" && title != "" {
		foundLib, foundEt, foundBl, foundNote := e.findNoteByTitle(libID, title)
		if foundNote == nil {
			return errResult(call.Tool, "note introuvable par titre: "+title)
		}
		nID = foundNote.ID
		libID = foundLib
		etID = foundEt
		blID = foundBl
	}

	if nID == "" {
		return errResult(call.Tool, "arg note_id ou title requis")
	}
	// Si les IDs parents manquent, on cherche la note dans toutes les étagères
	if libID == "" || etID == "" || blID == "" {
		libID, etID, blID = e.findNoteLocationWithLib(libID, nID)
		if libID == "" {
			return errResult(call.Tool, "note introuvable: "+nID)
		}
	}

	note, err := e.storage.LoadNote(libID, etID, blID, nID)
	if err != nil {
		return errResult(call.Tool, err.Error())
	}

	bc := e.breadcrumb(libID, etID, blID)
	out := fmt.Sprintf("Note: %q\nChemin: %s\nContenu:\n%s", note.Title, bc, note.Content)
	if len(note.Tags) > 0 {
		out += "\nTags: " + strings.Join(note.Tags, ", ")
	}
	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  out,
		Data:    map[string]string{"note_id": note.ID, "title": note.Title},
	}
}

// readChunk lit un chunk specifique d'une note par son index (0-based).
// Le chunk provient de l'index RAG, pas du fichier brut — il suit le decoupage semantique.
// context=N affiche les N chunks voisins avant et apres.
func (e *ParnasseExecutor) readChunk(call ToolCall) ToolResult {
	nID := call.Args["note_id"]
	ciStr := call.Args["chunk_index"]

	if nID == "" || ciStr == "" {
		return errResult(call.Tool, "args requis: note_id, chunk_index")
	}

	ci, err := strconv.Atoi(ciStr)
	if err != nil || ci < 0 {
		return errResult(call.Tool, "chunk_index invalide: "+ciStr)
	}

	ctx := 0
	if ctxStr := call.Args["context"]; ctxStr != "" {
		if v, e := strconv.Atoi(ctxStr); e == nil && v >= 0 {
			ctx = v
		} else {
			return errResult(call.Tool, "context invalide: "+ctxStr)
		}
	}

	idx := e.indexer.Index()
	if idx == nil {
		return errResult(call.Tool, "index RAG non disponible")
	}

	// Si context > 0, lire les voisins aussi
	if ctx > 0 {
		var parts []string
		for i := ci - ctx; i <= ci+ctx; i++ {
			if i < 0 {
				continue
			}
			vec := idx.VectorByID(nID + ":" + strconv.Itoa(i))
			if vec == nil {
				continue
			}
			prefix := "  "
			if i == ci {
				prefix = "→ "
			}
			parts = append(parts, fmt.Sprintf("%s[chunk %d] %s", prefix, i, vec.Chunk))
		}
		if len(parts) == 0 {
			return errResult(call.Tool, "aucun chunk trouve pour note_id="+nID)
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("Chunks %d a %d (→ %d cible) de la note %s:\n\n", ci-ctx, ci+ctx, ci, nID))
		for _, p := range parts {
			sb.WriteString(p)
			sb.WriteString("\n")
		}
		return ToolResult{Tool: call.Tool, Success: true, Output: sb.String()}
	}

	// Lecture simple : un seul chunk
	vec := idx.VectorByID(nID + ":" + ciStr)
	if vec == nil {
		return errResult(call.Tool, fmt.Sprintf("chunk %d introuvable pour note_id=%s", ci, nID))
	}

	out := fmt.Sprintf("[chunk %d/%d] %s\n\n%s", ci, vec.ChunkIndex, vec.Title, vec.Chunk)
	return ToolResult{Tool: call.Tool, Success: true, Output: out}
}

func (e *ParnasseExecutor) listNotes(call ToolCall) ToolResult {
	libID := call.Args["library_id"]
	etID  := call.Args["etagere_id"]
	blID  := call.Args["bloc_id"]

	if blID == "" {
		return errResult(call.Tool, "arg bloc_id requis")
	}
	if libID == "" { libID = e.firstUserLibrary() }
	if etID == ""  { etID = e.findEtagereForBloc(libID, blID) }

	notes, err := e.storage.ListNotes(libID, etID, blID)
	if err != nil {
		return errResult(call.Tool, err.Error())
	}
	if len(notes) == 0 {
		return ToolResult{Tool: call.Tool, Success: true, Output: "Bloc vide."}
	}

	// Pagination optionnelle (limit/offset)
	offset := 0
	limit := len(notes)
	if o, ok := call.Args["offset"]; ok && o != "" {
		if v, err := strconv.Atoi(o); err == nil && v >= 0 {
			offset = v
		}
	}
	if l, ok := call.Args["limit"]; ok && l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 {
			limit = v
		}
	}
	if offset > len(notes) {
		offset = len(notes)
	}
	if offset+limit > len(notes) {
		limit = len(notes) - offset
	}
	slice := notes[offset : offset+limit]

	bc := e.breadcrumb(libID, etID, blID)
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("%d note(s) dans %s (page offset=%d limit=%d sur %d total) :\n", len(slice), bc, offset, limit, len(notes)))
	for _, n := range slice {
		preview := n.Content
		if len(preview) > 80 {
			preview = preview[:80] + "…"
		}
		sb.WriteString(fmt.Sprintf("  - %q  note_id=%s  %q\n", n.Title, n.ID, preview))
	}
	return ToolResult{Tool: call.Tool, Success: true, Output: sb.String(),
		Data: map[string]string{"count": fmt.Sprintf("%d", len(notes))}}
}

func (e *ParnasseExecutor) listBlocs(call ToolCall) ToolResult {
	libID := call.Args["library_id"]
	etID  := call.Args["etagere_id"]

	if libID == "" { libID = e.firstUserLibrary() }

	// Si pas d'etagere_id : lister TOUTES les etageres de la bibliotheque
	// (mode decouverte — utile pour le premier tour)
	if etID == "" {
		ets, err := e.storage.ListEtageres(libID)
		if err != nil {
			return errResult(call.Tool, err.Error())
		}
		if len(ets) == 0 {
			return ToolResult{Tool: call.Tool, Success: true, Output: "Bibliotheque vide."}
		}
		var sb strings.Builder
		if len(ets) == 1 {
			// Une seule etagere : lister directement ses blocs
			et := ets[0]
			blocs, err := e.storage.ListBlocs(libID, et.ID)
			if err != nil {
				return errResult(call.Tool, err.Error())
			}
			bc := e.breadcrumb(libID, et.ID, "")
			sb.WriteString(fmt.Sprintf("Etagere unique : %q  [%s]  (%s)\n", et.Title, bc, et.ID))
			sb.WriteString(fmt.Sprintf("%d bloc(s) :\n", len(blocs)))
			for _, b := range blocs {
				notes, _ := e.storage.ListNotes(libID, et.ID, b.ID)
				if len(notes) > 0 {
					sb.WriteString(fmt.Sprintf("  - %q  (%d notes)  bloc_id=%s\n", b.Title, len(notes), b.ID))
				} else {
					sb.WriteString(fmt.Sprintf("  - %q  (vide)  bloc_id=%s\n", b.Title, b.ID))
				}
			}
			// Piste : lire le contenu
			if len(blocs) > 0 {
				b := blocs[0]
				sb.WriteString(fmt.Sprintf("\n→ Lire dans %q : >> search_rag query=\"...\" etagere_id=%q bloc_id=%q\n", b.Title, et.ID, b.ID))
			}
		} else {
			// Compter les non-vides pour le message d'en-tete
			shown := 0
			for _, et := range ets {
				blocs, _ := e.storage.ListBlocs(libID, et.ID)
				hasNotes := false
				for _, b := range blocs {
					notes, _ := e.storage.ListNotes(libID, et.ID, b.ID)
					if len(notes) > 0 { hasNotes = true; break }
				}
				if hasNotes { shown++ }
			}
			sb.WriteString(fmt.Sprintf("%d etagere(s) avec contenu sur %d total :\n", shown, len(ets)))
			for _, et := range ets {
				blocs, _ := e.storage.ListBlocs(libID, et.ID)
				noteCount := 0
				for _, b := range blocs {
					notes, _ := e.storage.ListNotes(libID, et.ID, b.ID)
					noteCount += len(notes)
				}
				if noteCount == 0 { continue }
				sb.WriteString(fmt.Sprintf("  - %q  (%d notes, %d blocs)  etagere_id=%s\n", et.Title, noteCount, len(blocs), et.ID))
			}
			// Pistes dynamiques : la premiere etagere non-vide sert de porte d'entree
			for _, et := range ets {
				blocs, _ := e.storage.ListBlocs(libID, et.ID)
				has := false
				for _, b := range blocs {
					notes, _ := e.storage.ListNotes(libID, et.ID, b.ID)
					if len(notes) > 0 { has = true; break }
				}
				if has {
					sb.WriteString(fmt.Sprintf("\n→ Explorer %q : >> list_blocs etagere_id=%q\n", et.Title, et.ID))
					sb.WriteString(fmt.Sprintf("→ Lire dans %q : >> search_rag query=\"...\" etagere_id=%q\n", et.Title, et.ID))
					break
				}
			}
		}
		return ToolResult{Tool: call.Tool, Success: true, Output: sb.String()}
	}

	blocs, err := e.storage.ListBlocs(libID, etID)
	if err != nil {
		return errResult(call.Tool, err.Error())
	}
	if len(blocs) == 0 {
		return ToolResult{Tool: call.Tool, Success: true, Output: "Étagère vide."}
	}

	bc := e.breadcrumb(libID, etID, "")
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("%d bloc(s) dans %s :\n", len(blocs), bc))
	for _, b := range blocs {
		notes, _ := e.storage.ListNotes(libID, etID, b.ID)
		if len(notes) > 0 {
			sb.WriteString(fmt.Sprintf("  - %q  (%d notes)  bloc_id=%s\n", b.Title, len(notes), b.ID))
		} else {
			sb.WriteString(fmt.Sprintf("  - %q  (vide)  bloc_id=%s\n", b.Title, b.ID))
		}
	}
	// Pistes pour le bloc le plus prometteur
	for _, b := range blocs {
		notes, _ := e.storage.ListNotes(libID, etID, b.ID)
		if len(notes) > 0 {
			sb.WriteString(fmt.Sprintf("\n→ Lire dans %q : >> read_chunk note_id=%q\n", b.Title, notes[0].ID))
			if len(notes) >= 3 {
				sb.WriteString(fmt.Sprintf("→ Explorer %q : >> search_rag query=\"...\" bloc_id=%q\n", b.Title, b.ID))
			}
			break
		}
	}
	return ToolResult{Tool: call.Tool, Success: true, Output: sb.String()}
}

// ── Write ─────────────────────────────────────────────────────────────────────

func (e *ParnasseExecutor) createNote(call ToolCall) ToolResult {
	libID     := call.Args["library_id"]
	etID      := call.Args["etagere_id"]
	blID      := call.Args["bloc_id"]
	blocTitle := call.Args["bloc_title"]
	title     := call.Args["title"]
	content   := call.Args["content"]

	// Si le modele a donne un nom de bloc au lieu d'un UUID, le resoudre
	if blID == "" && blocTitle != "" {
		resolvedID := e.findBlocByTitle(libID, etID, blocTitle)
		if resolvedID != "" {
			blID = resolvedID
		}
	}
	// Alias: "bloc" = "bloc_title" (DeepSeek utilise le nom court)
	if blID == "" && blocTitle == "" {
		blocTitle = call.Args["bloc"]
		if blocTitle != "" {
			resolvedID := e.findBlocByTitle(libID, etID, blocTitle)
			if resolvedID != "" {
				blID = resolvedID
			}
		}
	}

	if blID == "" || title == "" {
		return errResult(call.Tool, "args bloc_id (ou bloc_title) et title requis")
	}
	if libID == "" { libID = e.firstUserLibrary() }
	if etID == ""  { etID = e.findEtagereForBloc(libID, blID) }
	if content == "" { content = "(note vide)" }

	// Si le titre est générique ("Note", vide), utiliser le début du contenu
	if title == "" || title == "Note" {
		if content != "" && content != "(note vide)" {
			// Prendre les premiers mots (max 60 chars, couper sur un espace)
			trimmed := strings.TrimSpace(content)
			if len(trimmed) > 60 {
				if idx := strings.LastIndex(trimmed[:60], " "); idx > 0 {
					trimmed = trimmed[:idx]
				} else {
					trimmed = trimmed[:60]
				}
			}
			if trimmed != "" {
				title = trimmed
			}
		}
	}

	note, err := e.storage.CreateNote(libID, etID, blID, title, content, -1)
	if err != nil {
		return errResult(call.Tool, err.Error())
	}
	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  fmt.Sprintf("Note créée: %q (id=%s)", note.Title, note.ID),
		Data:    map[string]string{"note_id": note.ID, "title": note.Title},
	}
}

func (e *ParnasseExecutor) updateNote(call ToolCall) ToolResult {
	libID   := call.Args["library_id"]
	etID    := call.Args["etagere_id"]
	blID    := call.Args["bloc_id"]
	nID     := call.Args["note_id"]
	title   := call.Args["title"]
	content := call.Args["content"]

	if nID == "" {
		return errResult(call.Tool, "arg note_id requis")
	}
	if libID == "" || etID == "" || blID == "" {
		libID, etID, blID = e.findNoteLocation(nID)
		if libID == "" {
			return errResult(call.Tool, "note introuvable: "+nID)
		}
	}

	note, err := e.storage.LoadNote(libID, etID, blID, nID)
	if err != nil {
		return errResult(call.Tool, err.Error())
	}
	if title != ""   { note.Title = title }
	if content != "" { note.Content = content }

	if err := e.storage.SaveNote(libID, etID, blID, note); err != nil {
		return errResult(call.Tool, err.Error())
	}
	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  fmt.Sprintf("Note mise à jour: %q", note.Title),
		Data:    map[string]string{"note_id": note.ID},
	}
}

func (e *ParnasseExecutor) patchNote(call ToolCall) ToolResult {
	nID     := call.Args["note_id"]
	content := call.Args["content"]
	title   := call.Args["title"]

	if nID == "" {
		return errResult(call.Tool, "arg note_id requis")
	}
	if content == "" && title == "" {
		return errResult(call.Tool, "au moins content ou title requis")
	}

	libID, etID, blID := e.findNoteLocation(nID)
	if libID == "" {
		return errResult(call.Tool, "note introuvable: "+nID)
	}

	note, err := e.storage.LoadNote(libID, etID, blID, nID)
	if err != nil {
		return errResult(call.Tool, err.Error())
	}
	if title != ""   { note.Title = title }
	if content != "" { note.Content = content }

	if err := e.storage.SaveNote(libID, etID, blID, note); err != nil {
		return errResult(call.Tool, err.Error())
	}

	e.indexer.Submit(rag.IndexJob{
		NoteID:    note.ID,
		LibraryID: libID,
		EtagereID: etID,
		BlocID:    blID,
		Title:     note.Title,
		Content:   note.Content,
		UpdatedAt: note.UpdatedDate,
	})
	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  fmt.Sprintf("Note patchée: %q (%d car.)", note.Title, len(note.Content)),
		Data:    map[string]string{"note_id": note.ID},
	}
}

func (e *ParnasseExecutor) createBloc(call ToolCall) ToolResult {
	libID := call.Args["library_id"]
	if libID == "" { libID = call.Args["library"] } // alias DeepSeek
	etID  := call.Args["etagere_id"]
	title := call.Args["title"]

	if title == "" {
		return errResult(call.Tool, "args title requis")
	}
	if libID == "" { libID = e.firstUserLibrary() }
	if etID == "" {
		etID = e.firstEtagereID(libID)
	}

	bloc, err := e.storage.CreateBloc(libID, etID, title, "agent")
	if err != nil {
		return errResult(call.Tool, err.Error())
	}
	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  fmt.Sprintf("Bloc créé: %q (id=%s)", bloc.Title, bloc.ID),
		Data:    map[string]string{"bloc_id": bloc.ID, "title": bloc.Title},
	}
}

// ── Move ──────────────────────────────────────────────────────────────────────

func (e *ParnasseExecutor) moveNote(call ToolCall) ToolResult {
	nID    := call.Args["note_id"]
	srcLib := call.Args["src_library_id"]
	srcEt  := call.Args["src_etagere_id"]
	srcBl  := call.Args["src_bloc_id"]
	dstLib := call.Args["dst_library_id"]
	dstEt  := call.Args["dst_etagere_id"]
	dstBl  := call.Args["dst_bloc_id"]

	if nID == "" || dstBl == "" {
		return errResult(call.Tool, "args note_id et dst_bloc_id requis")
	}
	// Résoudre source si manquante
	if srcLib == "" || srcEt == "" || srcBl == "" {
		srcLib, srcEt, srcBl = e.findNoteLocation(nID)
		if srcLib == "" {
			return errResult(call.Tool, "note source introuvable: "+nID)
		}
	}
	if dstLib == "" { dstLib = srcLib }
	if dstEt == ""  { dstEt = e.findEtagereForBloc(dstLib, dstBl) }

	// Charger, déplacer (re-sauver dans dest + supprimer source)
	note, err := e.storage.LoadNote(srcLib, srcEt, srcBl, nID)
	if err != nil {
		return errResult(call.Tool, "chargement source: "+err.Error())
	}
	note.BlocID = dstBl
	if err := e.storage.SaveNote(dstLib, dstEt, dstBl, note); err != nil {
		return errResult(call.Tool, "sauvegarde dest: "+err.Error())
	}
	_ = e.storage.DeleteNote(srcLib, srcEt, srcBl, nID)

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  fmt.Sprintf("Note %q déplacée vers bloc %s", note.Title, dstBl),
		Data:    map[string]string{"note_id": nID, "dst_bloc_id": dstBl},
	}
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func (e *ParnasseExecutor) firstUserLibrary() string {
	libs, _ := e.storage.ListLibraries()
	for _, l := range libs {
		if l.Owner == "user" || l.Owner == "" {
			return l.ID
		}
	}
	if len(libs) > 0 {
		return libs[0].ID
	}
	return ""
}

// findNoteLocation cherche une note dans toutes les libraries.
func (e *ParnasseExecutor) findNoteLocation(noteID string) (libID, etID, blID string) {
	libs, _ := e.storage.ListLibraries()
	for _, l := range libs {
		libID, etID, blID = e.searchInLib(l.ID, noteID)
		if libID != "" {
			return
		}
	}
	return "", "", ""
}

// findNoteLocationWithLib cherche d'abord dans la lib specifiee, puis dans toutes les autres.
func (e *ParnasseExecutor) findNoteLocationWithLib(preferredLib, noteID string) (libID, etID, blID string) {
	if preferredLib != "" {
		libID, etID, blID = e.searchInLib(preferredLib, noteID)
		if libID != "" {
			return
		}
	}
	return e.findNoteLocation(noteID)
}

// searchInLib cherche une note dans toutes les etageres et blocs d'une library.
func (e *ParnasseExecutor) searchInLib(libID, noteID string) (string, string, string) {
	etageres, _ := e.storage.ListEtageres(libID)
	for _, et := range etageres {
		blocs, _ := e.storage.ListBlocs(libID, et.ID)
		for _, bl := range blocs {
			notes, _ := e.storage.ListNotes(libID, et.ID, bl.ID)
			for _, n := range notes {
				if n.ID == noteID || strings.HasPrefix(n.ID, noteID) {
					return libID, et.ID, bl.ID
				}
			}
		}
	}
	return "", "", ""
}

// findEtagereForBloc cherche l'étagère parente d'un bloc.
func (e *ParnasseExecutor) findEtagereForBloc(libID, blocID string) string {
	etageres, _ := e.storage.ListEtageres(libID)
	for _, et := range etageres {
		blocs, _ := e.storage.ListBlocs(libID, et.ID)
		for _, bl := range blocs {
			if bl.ID == blocID {
				return et.ID
			}
		}
	}
	return ""
}


// ── Boussole ─────────────────────────────────────────────────────────────────

func (e *ParnasseExecutor) bookmarkTool(call ToolCall) ToolResult {
	nom         := call.Args["nom"]
	etagereName := call.Args["etagere"]
	blocName    := call.Args["bloc"]
	etagereID   := call.Args["etagere_id"]
	blocID      := call.Args["bloc_id"]
	description := call.Args["description"]

	if nom == "" {
		return errResult(call.Tool, "le parametre nom est requis")
	}

	// Resoudre les noms d'etagere/bloc en UUID si fournis
	if blocID == "" && blocName != "" {
		// Chercher le bloc dans la bibliotheque de l'etabli
		blocID = e.findBlocByTitle("", "", blocName)
	}

	// Pas de Boussole disponible — on ne peut pas persister
	if e.boussole == nil {
		return errResult(call.Tool, "boussole non initialisee")
	}

	e.boussole.Add(nom, etagereID, etagereName, blocID, blocName, description)

	// Persister
	if err := e.boussole.Sauvegarder(); err != nil {
		return ToolResult{
			Tool:    call.Tool,
			Success: true,
			Output:  fmt.Sprintf("Repere %q ajoute mais persistance impossible: %s", nom, err),
		}
	}

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  fmt.Sprintf("Repere %q enregistre (%d entree(s) dans la boussole)", nom, e.boussole.Count()),
	}
}

func (e *ParnasseExecutor) listBookmarks(call ToolCall) ToolResult {
	if e.boussole == nil {
		return errResult(call.Tool, "boussole non initialisee")
	}

	entries := e.boussole.List()
	if len(entries) == 0 {
		return ToolResult{
			Tool:    call.Tool,
			Success: true,
			Output:  "La boussole est vide. Utilise bookmark(nom=...) pour enregistrer un repere.",
		}
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Boussole de Geppetto — %d repere(s):\n", len(entries)))
	for i, entry := range entries {
		sb.WriteString(fmt.Sprintf("\n  %d. %s", i+1, entry.Name))
		if entry.Description != "" {
			sb.WriteString(fmt.Sprintf(" — %s", entry.Description))
		}
		if entry.EtagereName != "" {
			sb.WriteString(fmt.Sprintf("\n     etagere: %s", entry.EtagereName))
		}
		if entry.BlocName != "" {
			sb.WriteString(fmt.Sprintf("\n     bloc: %s", entry.BlocName))
		}
		if entry.BlocID != "" {
			sb.WriteString(fmt.Sprintf("\n     bloc_id: %s", entry.BlocID))
		}
	}

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  sb.String(),
	}
}

func (e *ParnasseExecutor) dropBookmark(call ToolCall) ToolResult {
	nom := call.Args["nom"]
	if nom == "" {
		return errResult(call.Tool, "le parametre nom est requis")
	}
	if e.boussole == nil {
		return errResult(call.Tool, "boussole non initialisee")
	}

	if !e.boussole.Remove(nom) {
		return errResult(call.Tool, fmt.Sprintf("repere %q introuvable", nom))
	}

	// Persister
	if err := e.boussole.Sauvegarder(); err != nil {
		return ToolResult{
			Tool:    call.Tool,
			Success: true,
			Output:  fmt.Sprintf("Repere %q supprime mais persistance impossible: %s", nom, err),
		}
	}

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  fmt.Sprintf("Repere %q supprime (%d entree(s) restante(s))", nom, e.boussole.Count()),
	}
}

// chargerSkillTool charge un skill depuis outils et retourne son contenu.
// Un skill est une note avec [SKILL] dans son titre, structuree en :
// - en-tete : nom, tags
// - reperes : noms → UUIDs
// - procedure : etapes a suivre
func (e *ParnasseExecutor) chargerSkillTool(call ToolCall) ToolResult {
	nom := call.Args["nom"]
	if nom == "" {
		return ToolResult{Tool: call.Tool, Success: false, Output: "Il faut un nom de skill."}
	}

	// Chercher dans la bibliotheque de l'etabli (f8416a2f)
	libID := ""
	libs, _ := e.storage.ListLibraries()
	for _, lib := range libs {
		if lib.Name == "Établi de Geppetto" || strings.Contains(lib.ID, "f8416a2f") {
			libID = lib.ID
			break
		}
	}
	if libID == "" {
		return ToolResult{Tool: call.Tool, Success: false, Output: "Bibliotheque Etabli introuvable."}
	}

	// Chercher le skill dans outils
	etageres, err := e.storage.ListEtageres(libID)
	if err != nil {
		return ToolResult{Tool: call.Tool, Success: false, Output: "Erreur: " + err.Error()}
	}

	outilsEtID := ""
	for _, et := range etageres {
		if et.Title == "outils" {
			outilsEtID = et.ID
			break
		}
	}
	if outilsEtID == "" {
		return ToolResult{Tool: call.Tool, Success: false, Output: "Etagere outils introuvable."}
	}

	blocs, err := e.storage.ListBlocs(libID, outilsEtID)
	if err != nil {
		return ToolResult{Tool: call.Tool, Success: false, Output: "Erreur: " + err.Error()}
	}

	// Chercher dans chaque bloc une note avec le bon titre
	for _, bloc := range blocs {
		notes, err := e.storage.ListNotes(libID, outilsEtID, bloc.ID)
		if err != nil {
			continue
		}
		for _, note := range notes {
			title := strings.TrimSpace(note.Title)
			// Chercher [SKILL] XXXX ou XXXX (selon nom)
			skillPrefix := "[SKILL] " + nom
			if strings.EqualFold(title, skillPrefix) || strings.EqualFold(title, "[SKILL]") || strings.Contains(strings.ToLower(title), strings.ToLower(nom)) {
				// Charger le contenu complet
				fullNote, err := e.storage.LoadNote(libID, outilsEtID, bloc.ID, note.ID)
				if err != nil {
					continue
				}
				return ToolResult{
					Tool:    call.Tool,
					Success: true,
					Output:  "Skill charge : " + fullNote.Title + "\n\n" + fullNote.Content,
				}
			}
		}
	}

	return ToolResult{
		Tool:    call.Tool,
		Success: false,
		Output:  fmt.Sprintf("Skill %q introuvable dans outils. Utilise list_notes(outils) pour voir les skills disponibles.", nom),
	}
}

// findBlocByTitle cherche un bloc par son titre (insensible a la casse).
// Utile quand le modele fournit un nom de bloc plutot qu'un UUID.
func (e *ParnasseExecutor) findBlocByTitle(libID, etID, title string) string {
	if libID == "" { libID = e.firstUserLibrary() }

	if etID != "" {
		// Chercher dans l'etagere specifique
		blocs, _ := e.storage.ListBlocs(libID, etID)
		for _, bl := range blocs {
			if strings.EqualFold(bl.Title, title) {
				return bl.ID
			}
		}
	} else {
		// Chercher dans toutes les etageres
		ets, _ := e.storage.ListEtageres(libID)
		for _, et := range ets {
			blocs, _ := e.storage.ListBlocs(libID, et.ID)
			for _, bl := range blocs {
				if strings.EqualFold(bl.Title, title) {
					return bl.ID
				}
			}
		}
	}
	return ""
}

// firstEtagereID retourne l'ID de la première étagère de la bibliothèque.
func (e *ParnasseExecutor) firstEtagereID(libID string) string {
	ets, _ := e.storage.ListEtageres(libID)
	if len(ets) > 0 {
		return ets[0].ID
	}
	return ""
}

// ── Tag ───────────────────────────────────────────────────────────────────────
//
// tag_note note_id="<id>" tags="poésie, mémoire, spirituel, lyrique"
//
// Enrichit une note avec des tags sémantiques inclusifs.
// Ces tags sont ajoutés au préfixe d'embedding → élargissent le champ gravitationnel
// de la note dans Nomic (principe : indexer là où la pensée entre, pas où la réponse vit).
//
// Après le tag, la note est re-soumise à l'indexeur pour ré-embedding immédiat.


func (e *ParnasseExecutor) readNoteRange(call ToolCall) ToolResult {
	libID := call.Args["library_id"]
	etID  := call.Args["etagere_id"]
	blID  := call.Args["bloc_id"]
	startStr := call.Args["start"]
	countStr := call.Args["count"]

	if blID == "" {
		return errResult(call.Tool, "arg bloc_id requis")
	}
	if libID == "" { libID = e.firstUserLibrary() }
	if etID == ""  { etID = e.findEtagereForBloc(libID, blID) }
	if startStr == "" { startStr = "0" }
	if countStr == "" { countStr = "5" }

	start, err := strconv.Atoi(startStr)
	if err != nil || start < 0 {
		return errResult(call.Tool, "arg start doit etre un nombre >= 0")
	}
	count, err := strconv.Atoi(countStr)
	if err != nil || count < 1 || count > 50 {
		count = 5
	}

	notes, err := e.storage.ListNotes(libID, etID, blID)
	if err != nil {
		return errResult(call.Tool, err.Error())
	}
	if start >= len(notes) {
		return ToolResult{Tool: call.Tool, Success: true, Output: fmt.Sprintf("Aucune note a l'index %d (total: %d)", start, len(notes))}
	}
	if start+count > len(notes) {
		count = len(notes) - start
	}

	slice := notes[start : start+count]
	bc := e.breadcrumb(libID, etID, blID)
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Notes %d a %d sur %d total -- %s :\n\n", start+1, start+count, len(notes), bc))
	for i, n := range slice {
		sb.WriteString(fmt.Sprintf("--- Note %d: %q (note_id=%s) ---\n", start+i+1, n.Title, n.ID))
		sb.WriteString(n.Content)
		sb.WriteString("\n")
		if len(n.Tags) > 0 {
			sb.WriteString("Tags: " + strings.Join(n.Tags, ", ") + "\n")
		}
		sb.WriteString("\n")
	}
	return ToolResult{Tool: call.Tool, Success: true, Output: sb.String(),
		Data: map[string]string{"count": fmt.Sprintf("%d", len(slice)), "total": fmt.Sprintf("%d", len(notes))}}
}

func (e *ParnasseExecutor) tagNote(call ToolCall) ToolResult {
	noteID   := call.Args["note_id"]
	tagsRaw  := call.Args["tags"]

	if noteID == "" {
		return errResult(call.Tool, "arg note_id requis")
	}
	if tagsRaw == "" {
		return errResult(call.Tool, "arg tags requis (ex: tags=\"poésie, mémoire, lyrique\")")
	}

	// Parser les tags — séparés par virgule ou point-virgule
	rawParts := strings.FieldsFunc(tagsRaw, func(r rune) bool {
		return r == ',' || r == ';'
	})
	tags := make([]string, 0, len(rawParts))
	for _, t := range rawParts {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, t)
		}
	}
	if len(tags) == 0 {
		return errResult(call.Tool, "aucun tag valide fourni")
	}

	// Utiliser les IDs passés directement si disponibles — sinon chercher
	libID := call.Args["library_id"]
	etID  := call.Args["etagere_id"]
	blID  := call.Args["bloc_id"]
	if libID == "" || etID == "" || blID == "" {
		libID, etID, blID = e.findNoteLocation(noteID)
	}
	if libID == "" {
		return errResult(call.Tool, "note introuvable: "+noteID)
	}
	notes, err := e.storage.ListNotes(libID, etID, blID)
	if err != nil {
		return errResult(call.Tool, "erreur chargement notes: "+err.Error())
	}
	var note *struct{ ID, Title, Content string; Tags []string }
	for _, n := range notes {
		if n.ID == noteID {
			note = &struct{ ID, Title, Content string; Tags []string }{n.ID, n.Title, n.Content, n.Tags}
			break
		}
	}
	if note == nil {
		return errResult(call.Tool, "note introuvable dans le bloc: "+noteID)
	}

	// Merger les nouveaux tags avec les existants — déduplication stricte
	seen := make(map[string]struct{}, len(note.Tags)+len(tags))
	merged := make([]string, 0, len(note.Tags)+len(tags))
	for _, t := range note.Tags {
		k := strings.ToLower(strings.TrimSpace(t))
		if k != "" {
			if _, ok := seen[k]; !ok {
				seen[k] = struct{}{}
				merged = append(merged, t)
			}
		}
	}
	for _, t := range tags {
		k := strings.ToLower(strings.TrimSpace(t))
		if k != "" {
			if _, ok := seen[k]; !ok {
				seen[k] = struct{}{}
				merged = append(merged, t)
			}
		}
	}
	tags = merged

	// Mettre à jour les tags (sans changer titre/contenu)
	if err := e.storage.UpdateNote(libID, etID, blID, noteID,
		note.Title, note.Content, tags); err != nil {
		return errResult(call.Tool, "erreur sauvegarde: "+err.Error())
	}

	// Re-soumettre à l'indexeur pour ré-embedding avec les nouveaux tags
	if e.indexer != nil {
		bloc,    _ := e.storage.LoadBlocMetadata(libID, etID, blID)
		etagere, _ := e.storage.LoadEtagereMetadata(libID, etID)
		blocTitle  := bloc.Title
		etTitle    := etagere.Title

		e.indexer.Submit(rag.IndexJob{
			LibraryID:    libID,
			EtagereID:    etID,
			BlocID:       blID,
			NoteID:       note.ID,
			Title:        note.Title,
			Content:      note.Content,
			Tags:         tags,
			BlocTitle:    blocTitle,
			EtagereTitle: etTitle,
		})
	}

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  fmt.Sprintf("Note %q taguée : [%s] → re-embedding en cours", note.Title, strings.Join(tags, ", ")),
		Data:    map[string]string{"note_id": noteID, "tags": strings.Join(tags, ", ")},
	}
}

func errResult(tool, msg string) ToolResult {
	return ToolResult{Tool: tool, Success: false, Error: msg, Output: "ERREUR: " + msg}
}

// ── Loupe ─────────────────────────────────────────────────────────────────────

// loupeTool appelle le scanner (port 9999) pour inspecter la structure d'un fichier.
func (e *ParnasseExecutor) loupeTool(call ToolCall) ToolResult {
	path := call.Args["path"]
	if path == "" {
		return errResult(call.Tool, "arg path requis")
	}

	resp, err := http.Get("http://localhost:9999/loupe?path=" + url.QueryEscape(path))
	if err != nil {
		return errResult(call.Tool, "scanner injoignable: "+err.Error())
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return errResult(call.Tool, fmt.Sprintf("scanner erreur %d", resp.StatusCode))
	}

	var loupeResult struct {
		File      string `json:"file"`
		Type      string `json:"type"`
		SizeBytes int64  `json:"size_bytes"`
		Structure struct {
			Kind       string         `json:"kind"`
			ItemCount  int            `json:"items,omitempty"`
			Fields     map[string]string `json:"fields,omitempty"`
			Tags       map[string]int    `json:"tags,omitempty"`
			Attributes map[string]int    `json:"attributes,omitempty"`
		} `json:"structure"`
		Stats struct {
			Words     int     `json:"words"`
			Numbers   int     `json:"numbers"`
			Lines     int     `json:"lines"`
			Chars     int     `json:"chars"`
		} `json:"stats"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&loupeResult); err != nil {
		return errResult(call.Tool, "reponse loupe invalide: "+err.Error())
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("🔍 Loupe — %s (%s, %d octets)\n", loupeResult.File, loupeResult.Type, loupeResult.SizeBytes))
	sb.WriteString(fmt.Sprintf("Structure: %s\n", loupeResult.Structure.Kind))

	if loupeResult.Structure.ItemCount > 0 {
		sb.WriteString(fmt.Sprintf("Items: %d\n", loupeResult.Structure.ItemCount))
	}
	if len(loupeResult.Structure.Fields) > 0 {
		sb.WriteString("Champs:\n")
		for k, v := range loupeResult.Structure.Fields {
			sb.WriteString(fmt.Sprintf("  - %s: %s\n", k, v))
		}
	}
	if len(loupeResult.Structure.Tags) > 0 {
		sb.WriteString("Balises:\n")
		for tag, count := range loupeResult.Structure.Tags {
			sb.WriteString(fmt.Sprintf("  - %s: %d\n", tag, count))
		}
	}
	sb.WriteString(fmt.Sprintf("Stats: %d mots, %d nombres, %d lignes\n",
		loupeResult.Stats.Words, loupeResult.Stats.Numbers, loupeResult.Stats.Lines))

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  sb.String(),
		Data: map[string]string{
			"file": loupeResult.File,
			"type": loupeResult.Type,
		},
	}
}

// loupeQueryTool appelle le scanner pour extraire des zones par coordonnées de balises.
func (e *ParnasseExecutor) loupeQueryTool(call ToolCall) ToolResult {
	path := call.Args["path"]
	coords := call.Args["coords"]
	if path == "" || coords == "" {
		return errResult(call.Tool, "args path et coords requis (ex: coords=@question[0,3],@reponse[0])")
	}

	resp, err := http.Get(fmt.Sprintf("http://localhost:9999/loupe/query?path=%s&coords=%s",
		url.QueryEscape(path), url.QueryEscape(coords)))
	if err != nil {
		return errResult(call.Tool, "scanner injoignable: "+err.Error())
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		return errResult(call.Tool, fmt.Sprintf("loupe/query erreur %d: %s", resp.StatusCode, string(body)))
	}

	var result struct {
		File   string              `json:"file"`
		Coords string              `json:"coords"`
		Zones  map[string][]string `json:"zones"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return errResult(call.Tool, "réponse loupe/query invalide: "+err.Error())
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("🔍 Loupe Query — %s\n", result.File))
	for balise, extraits := range result.Zones {
		sb.WriteString(fmt.Sprintf("\n── @%s (%d zones) ──\n", balise, len(extraits)))
		for i, text := range extraits {
			if i >= 5 {
				sb.WriteString(fmt.Sprintf("  ... et %d autres\n", len(extraits)-5))
				break
			}
			sb.WriteString(fmt.Sprintf("  [%d] %s\n", i, text))
		}
	}

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  sb.String(),
		Data: map[string]string{
			"file":   result.File,
			"coords": coords,
		},
	}
}

// loupeContentTool appelle le scanner pour lire le contenu brut d'un fichier.
func (e *ParnasseExecutor) loupeContentTool(call ToolCall) ToolResult {
	path := call.Args["path"]
	if path == "" {
		return errResult(call.Tool, "arg path requis")
	}

	resp, err := http.Get("http://localhost:9999/loupe/content?path=" + url.QueryEscape(path))
	if err != nil {
		return errResult(call.Tool, "scanner injoignable: "+err.Error())
	}
	defer resp.Body.Close()

	var result struct {
		File      string `json:"file"`
		Size      int    `json:"size"`
		Content   string `json:"content"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return errResult(call.Tool, "réponse loupe/content invalide: "+err.Error())
	}

	output := result.Content
	if result.Truncated {
		output += fmt.Sprintf("\n\n[... tronqué à 64 Ko sur %d octets ...]", result.Size)
	}

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  output,
		Data: map[string]string{
			"file": result.File,
			"size": fmt.Sprintf("%d", result.Size),
		},
	}
}

// loupeScopeTool extrait une plage continue de balises.
func (e *ParnasseExecutor) loupeScopeTool(call ToolCall) ToolResult {
	path := call.Args["path"]
	scope := call.Args["scope"]
	if path == "" || scope == "" {
		return errResult(call.Tool, "args path et scope requis (ex: scope=@question[3:7])")
	}

	resp, err := http.Get(fmt.Sprintf("http://localhost:9999/loupe/scope?path=%s&scope=%s",
		url.QueryEscape(path), url.QueryEscape(scope)))
	if err != nil {
		return errResult(call.Tool, "scanner injoignable")
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	var result map[string]interface{}
	json.Unmarshal(body, &result)
	pretty, _ := json.MarshalIndent(result, "", "  ")

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  string(pretty),
	}
}

// loupeSessionTool crée ou consulte une session Loupe.
func (e *ParnasseExecutor) loupeSessionTool(call ToolCall) ToolResult {
	action := call.Args["action"]
	session := call.Args["session"]

	var urlStr string
	if action == "info" && session != "" {
		urlStr = fmt.Sprintf("http://localhost:9999/loupe/session?action=info&session=%s", session)
	} else {
		urlStr = "http://localhost:9999/loupe/session?action=start"
	}

	resp, err := http.Get(urlStr)
	if err != nil {
		return errResult(call.Tool, "scanner injoignable")
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	var result map[string]interface{}
	json.Unmarshal(body, &result)
	pretty, _ := json.MarshalIndent(result, "", "  ")

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  fmt.Sprintf("🔍 Session Loupe:\n%s", string(pretty)),
	}
}

// loupeJumpTool effectue un saut quantique dans une session Loupe.
func (e *ParnasseExecutor) loupeJumpTool(call ToolCall) ToolResult {
	session := call.Args["session"]
	jump := call.Args["jump"]
	if session == "" || jump == "" {
		return errResult(call.Tool, "args session et jump requis (ex: jump=@question[3:7])")
	}

	body := map[string]string{"session": session, "jump": jump}
	if path, ok := call.Args["path"]; ok && path != "" {
		body["path"] = path
	}
	jsonBody, _ := json.Marshal(body)

	resp, err := http.Post("http://localhost:9999/loupe/session/jump", "application/json",
		bytes.NewReader(jsonBody))
	if err != nil {
		return errResult(call.Tool, "scanner injoignable")
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	var result map[string]interface{}
	json.Unmarshal(respBody, &result)
	pretty, _ := json.MarshalIndent(result, "", "  ")

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  fmt.Sprintf("🔍 Saut Loupe:\n%s", string(pretty)),
	}
}

// scannerHTTPBase renvoie la base de l'API du Cœur : le Scanner est servi sur le
// port du serveur ([MAIN] Scanner API). Le port vient de la variable PORT, aligné
// sur le défaut de cmd/main.go (8008) — fini le 8000 en dur qui cassait list_scanner.
func scannerHTTPBase() string {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8008"
	}
	return "http://localhost:" + port
}

// listScanner appelle l'API Cœur pour lister le contenu d'un répertoire
// du workspace. Sans path : liste les dossiers racines surveillés par le Scanner.
func (e *ParnasseExecutor) listScanner(call ToolCall) ToolResult {
	path := call.Args["path"]

	var reqURL string
	if path == "" {
		// Racine : lister les dossiers surveillés
		reqURL = scannerHTTPBase() + "/api/scanner/shelf"
	} else {
		reqURL = scannerHTTPBase() + "/api/scanner/browse?path=" + url.QueryEscape(path)
	}

	resp, err := http.Get(reqURL)
	if err != nil {
		return errResult(call.Tool, "API scanner injoignable: "+err.Error())
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return errResult(call.Tool, fmt.Sprintf("scanner erreur %d", resp.StatusCode))
	}

	// Structure commune : entries avec Name, Path, IsDir
	type entry struct {
		Name     string `json:"name"`
		Path     string `json:"path"`
		IsDir    bool   `json:"is_dir"`
		Size     int64  `json:"size,omitempty"`
		Modified string `json:"modified,omitempty"`
		Ext      string `json:"ext,omitempty"`
	}
	var entries []entry

	if path == "" {
		// Réponse shelf : {"entries": [...], "count": N}
		var shelfResp struct {
			Entries []entry `json:"entries"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&shelfResp); err != nil {
			return errResult(call.Tool, "réponse scanner invalide: "+err.Error())
		}
		entries = shelfResp.Entries
	} else {
		// Réponse browse : {"path": "...", "entries": [...]}
		var browseResp struct {
			Path    string  `json:"path"`
			Entries []entry `json:"entries"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&browseResp); err != nil {
			return errResult(call.Tool, "réponse scanner invalide: "+err.Error())
		}
		entries = browseResp.Entries
	}

	if len(entries) == 0 {
		loc := "la racine du scanner"
		if path != "" {
			loc = path
		}
		return ToolResult{
			Tool:    call.Tool,
			Success: true,
			Output:  fmt.Sprintf("Répertoire vide : %s", loc),
		}
	}

	var sb strings.Builder
	loc := "Scanner — dossiers surveillés"
	if path != "" {
		loc = path
	}
	sb.WriteString(fmt.Sprintf("📂 %s — %d entrée(s) :\n", loc, len(entries)))

	// Trier : dossiers d'abord, puis fichiers
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return entries[i].Name < entries[j].Name
	})

	for _, entry := range entries {
		prefix := "📄"
		if entry.IsDir {
			prefix = "📁"
		}
		info := ""
		if !entry.IsDir && entry.Size > 0 {
			if entry.Size > 1024*1024 {
				info = fmt.Sprintf(" (%.1f Mo)", float64(entry.Size)/(1024*1024))
			} else if entry.Size > 1024 {
				info = fmt.Sprintf(" (%d Ko)", entry.Size/1024)
			} else {
				info = fmt.Sprintf(" (%d o)", entry.Size)
			}
		}
		sb.WriteString(fmt.Sprintf("  %s %s%s  path=%s\n", prefix, entry.Name, info, entry.Path))
	}

	return ToolResult{
		Tool:    call.Tool,
		Success: true,
		Output:  sb.String(),
		Data: map[string]string{
			"path":    path,
			"entries": fmt.Sprintf("%d", len(entries)),
		},
	}
}
