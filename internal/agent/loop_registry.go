package agent

import (
	"fmt"
	"log"
	"strings"
	"sync"
)

// ============================================================================
// LoopRegistry — Mémoire de boucle : entités découvertes + signal RAG
// ============================================================================
// Chaque boucle (session Geppetto) a son propre registre volatil.
// Il accumule bibliothèques, étagères, blocs, notes découverts par les outils
// list_* et search_*, avec des alias numériques [N] et des noms.
// Le LLM ne voit jamais d'UUID — uniquement des numéros et des noms.

// Entity représente une entité découverte (biblio, étagère, bloc, note).
type Entity struct {
	Alias    int    // [N] — numéro unique dans la boucle
	Kind     string // "library" | "etagere" | "bloc" | "note"
	Name     string // nom lisible
	UUID     string // identifiant interne (jamais exposé au LLM)
	Parent   int    // alias du parent (-1 si racine)
	Extra    string // info supplémentaire (ex: "40 notes, 7 blocs")
}

// RagHit est un résultat RAG réécrit pour le LLM.
type RagHit struct {
	Score  float64
	Entity int    // alias de l'entité
	Alias  string // "N" ou "N:M"
	NoteName string
	Chunk  string // extrait tronqué
}

// LoopRegistry est la mémoire volatile d'une boucle agentique.
type LoopRegistry struct {
	mu        sync.Mutex
	entities  []Entity       // liste plate, ordre d'arrivée = alias
	byUUID    map[string]int // uuid → alias
	byName    map[string]int // nom (lower) → alias (dernier match)
	ragHits   []RagHit
	counter   int

	// Paramètres ajustables
	Expand       int     // profondeur d'affichage (0-4)
	RagShow      int     // nombre max de résultats RAG visibles
	RagMinScore  float64 // score minimum
	EntMax       int     // nombre max d'entités total
}

// NewLoopRegistry crée un registre vierge pour une nouvelle boucle.
func NewLoopRegistry() *LoopRegistry {
	return &LoopRegistry{
		entities:    make([]Entity, 0, 32),
		byUUID:      make(map[string]int),
		byName:      make(map[string]int),
		ragHits:     make([]RagHit, 0),
		Expand:      2,
		RagShow:     5,
		RagMinScore: 0.35,
		EntMax:      40,
	}
}

// ── Enregistrement ──────────────────────────────────────────────────────────

// Register ajoute une entité et retourne son alias [N].
func (r *LoopRegistry) Register(kind, name, uuid string, parent int, extra string) int {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Déjà connu ?
	if alias, ok := r.byUUID[uuid]; ok {
		// Mettre à jour le nom si différent
		if name != "" && r.entities[alias].Name != name {
			r.entities[alias].Name = name
			r.byName[strings.ToLower(name)] = alias
		}
		return alias
	}

	// Limite d'entités
	if len(r.entities) >= r.EntMax {
		return -1
	}

	alias := r.counter
	r.counter++

	r.entities = append(r.entities, Entity{
		Alias:  alias,
		Kind:   kind,
		Name:   name,
		UUID:   uuid,
		Parent: parent,
		Extra:  extra,
	})
	r.byUUID[uuid] = alias
	if name != "" {
		r.byName[strings.ToLower(name)] = alias
	}
	return alias
}

// ── Résolution ──────────────────────────────────────────────────────────────

// Resolve traduit un nom, un numéro, ou une référence hiérarchique en UUID.
// Accepte :
//   "0", "Calliope", "atelier"       — alias numériques ou noms
//   "@Calliope"                       — force bibliothèque
//   "@@miroir"                        — force étagère
//   "@@@reflets"                      — force bloc
//   "@@@@note"                        — force note
// Retourne l'UUID et l'alias si trouvé.
func (r *LoopRegistry) Resolve(kind, ref string) (uuid string, alias int, found bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Nettoyer : stripper les guillemets
	ref = strings.Trim(ref, "\"'")

	// ── Préfixe hiérarchique @, @@, @@@, @@@@ ──────────────────────────
	atCount := 0
	for strings.HasPrefix(ref, "@") {
		atCount++
		ref = ref[1:]
	}
	var forceKind string
	switch atCount {
	case 1:
		forceKind = "library"
	case 2:
		forceKind = "etagere"
	case 3:
		forceKind = "bloc"
	case 4:
		forceKind = "note"
	}

	// Essayer numéro (après stripping @)
	if alias, ok := r.byUUID[ref]; ok {
		return ref, alias, true
	}

	// Essayer nom (insensible à la casse)
	lower := strings.ToLower(strings.TrimSpace(ref))
	if alias, ok := r.byName[lower]; ok {
		e := r.entities[alias]
		// Si un type est forcé, vérifier qu'il correspond
		if forceKind != "" && e.Kind != forceKind {
			// Chercher spécifiquement dans le type forcé
			for i := range r.entities {
				if strings.EqualFold(r.entities[i].Name, ref) && r.entities[i].Kind == forceKind {
					return r.entities[i].UUID, i, true
				}
			}
			return "", -1, false
		}
		return e.UUID, alias, true
	}

	// Essayer préfixe UUID (min 6 hex)
	if len(ref) >= 6 && isHexPrefix(ref) {
		for uuid, alias := range r.byUUID {
			if strings.HasPrefix(strings.ToLower(uuid), lower) {
				return uuid, alias, true
			}
		}
	}

	// Résolution numérique : "0:3" = entité 3 sous parent 0
	if alias, err := parseNumericRef(ref); err == nil && alias >= 0 && alias < len(r.entities) {
		return r.entities[alias].UUID, alias, true
	}

	return "", -1, false
}

// ResolveOrKeep essaie de résoudre ; si échec, retourne la valeur originale.
func (r *LoopRegistry) ResolveOrKeep(ref string) string {
	if uuid, _, ok := r.Resolve("", ref); ok {
		return uuid
	}
	return ref
}

// ── RAG ─────────────────────────────────────────────────────────────────────

// AddRagHit ajoute un résultat RAG après réécriture.
func (r *LoopRegistry) AddRagHit(hit RagHit) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if hit.Score >= r.RagMinScore {
		r.ragHits = append(r.ragHits, hit)
	}
}

// ClearRAG vide les résultats RAG de la boucle précédente.
func (r *LoopRegistry) ClearRAG() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ragHits = r.ragHits[:0]
}

// ── Formatage pour le prompt ────────────────────────────────────────────────

// Format retourne le registre formaté pour injection dans le prompt.
func (r *LoopRegistry) Format() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	var sb strings.Builder

	// ── Entités ──────────────────────────────────────────────────────────
	if r.Expand > 0 && len(r.entities) > 0 {
		sb.WriteString(fmt.Sprintf("expand:%d rag:%d min:%.2f\n", r.Expand, r.RagShow, r.RagMinScore))
		for _, e := range r.entities {
			depth := entityDepth(&e, r.entities)
			if depth > r.Expand {
				continue
			}
			indent := strings.Repeat("  ", depth)
			kind := entKindChar(e.Kind)
			extra := ""
			if e.Extra != "" {
				extra = "— " + e.Extra
			}
			sb.WriteString(fmt.Sprintf("%s[%d] %s%s %s\n", indent, e.Alias, kind, e.Name, extra))
		}
	}

	// ── Signal RAG ─────────────────────────────────────────────────────
	if len(r.ragHits) > 0 {
		sb.WriteString("\n")
		limit := r.RagShow
		if limit > len(r.ragHits) {
			limit = len(r.ragHits)
		}
		for i := 0; i < limit; i++ {
			h := r.ragHits[i]
			chunk := h.Chunk
			if len(chunk) > 100 {
				chunk = chunk[:100] + "…"
			}
			sb.WriteString(fmt.Sprintf("%.2f [%d] «%s»\n  ↳ %s\n", h.Score, h.Entity, h.NoteName, chunk))
		}
	}

	return sb.String()
}

// ── Helpers ─────────────────────────────────────────────────────────────────

func entityDepth(e *Entity, all []Entity) int {
	if e.Parent < 0 {
		return 0
	}
	parent := e.Parent
	depth := 1
	for parent >= 0 && parent < len(all) {
		parent = all[parent].Parent
		depth++
	}
	return depth
}

func entKindChar(kind string) string {
	switch kind {
	case "library":
		return "📚 "
	case "etagere":
		return "📂 "
	case "bloc":
		return "📋 "
	case "note":
		return "📝 "
	}
	return ""
}

func isHexPrefix(s string) bool {
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func parseNumericRef(ref string) (int, error) {
	// Accepte "0", "5", "0:3" (parent:enfant)
	parts := strings.SplitN(ref, ":", 2)
	alias := 0
	if _, err := fmt.Sscanf(parts[0], "%d", &alias); err != nil {
		return -1, err
	}
	// Si "0:3", retourner 3 (l'enfant)
	if len(parts) == 2 {
		if _, err := fmt.Sscanf(parts[1], "%d", &alias); err != nil {
			return -1, err
		}
	}
	return alias, nil
}

// ── Résolveur d'appels outils ────────────────────────────────────────────────

// ResolveToolCall traduit les arguments d'un appel outil :
//   library=@Calliope → library_id="4ec1b702-..."
//   etagere=@@miroir → etagere_id="0cac79bc-..."
func ResolveToolCall(reg *LoopRegistry, toolName string, args map[string]string) map[string]string {
	resolved := make(map[string]string, len(args))

	for k, v := range args {
		// Nettoyer les guillemets et espaces
		v = strings.Trim(v, "\"' ")
		resolved[k] = v
	}

	// Mappings : nom paramètre LLM → paramètre outil réel
	mappings := map[string]string{
		"library": "library_id",
		"etagere": "etagere_id",
		"bloc":    "bloc_id",
		"note":    "note_id",
	}

	for llmKey, realKey := range mappings {
		if val, ok := resolved[llmKey]; ok && val != "" && !isUUID(val) {
			if uuid, _, found := reg.Resolve("", val); found {
				resolved[realKey] = uuid
				delete(resolved, llmKey)
			}
		}
		// Si la clé réelle est déjà présente et que la clé LLM aussi, supprimer la LLM
		if _, hasReal := resolved[realKey]; hasReal {
			delete(resolved, llmKey)
		}
	}

	return resolved
}

func isUUID(s string) bool {
	return len(s) >= 32 && strings.Count(s, "-") >= 4
}

// ── Enrichissement du registre ───────────────────────────────────────────────

// enrichRegistry parse le résultat d'un outil list_* / search_* et enregistre
// les entités découvertes dans le registre de boucle.
func (e *LoopEngine) enrichRegistry(toolName string, args map[string]string, output string) {
	if e.loopReg == nil {
		return
	}

	log.Printf("[Registry] enrich tool=%s output_len=%d", toolName, len(output))

	switch toolName {
	case "list_blocs":
		// Format: 14 etagere(s) avec contenu sur 15 total :
		// - "miroir"  (40 notes, 7 blocs)  etagere_id=0cac79bc-...
		parent := 0
		if libUUID, ok := args["library_id"]; ok {
			if _, alias, found := e.loopReg.Resolve("", libUUID); found {
				parent = alias
			}
		}
		lines := strings.Split(output, "\n")
		for _, line := range lines {
			if name, uuid := extractNameUUID(line); uuid != "" {
				extra := extractExtra(line)
				_ = e.loopReg.Register("etagere", name, uuid, parent, extra)
			}
		}

	case "list_notes":
		parent := 0
		if etagUUID, ok := args["etagere_id"]; ok {
			if _, alias, found := e.loopReg.Resolve("", etagUUID); found {
				parent = alias
			}
		}
		lines := strings.Split(output, "\n")
		for _, line := range lines {
			if name, uuid := extractNameUUID(line); uuid != "" {
				_ = e.loopReg.Register("note", name, uuid, parent, "")
			}
		}

	case "search_rag", "search_fulltext":
		// Résultats RAG : enrichir avec les notes trouvées
		lines := strings.Split(output, "\n")
		for _, line := range lines {
			if name, uuid := extractNameUUID(line); uuid != "" {
				_ = e.loopReg.Register("note", name, uuid, 0, "")
			}
		}
	}

	log.Printf("[Registry] enrich done — total entities: %d", len(e.loopReg.entities))
}

func extractExtra(line string) string {
	// Extrait "(40 notes, 7 blocs)" du format list_blocs
	start := strings.Index(line, "(")
	end := strings.Index(line, ")")
	if start >= 0 && end > start {
		return line[start+1 : end]
	}
	return ""
}

// ── Réécriture des résultats ────────────────────────────────────────────────

// RewriteListResult réécrit un résultat de list_* :
// Remplace les UUIDs par des alias [N] et enrichit le registre.
// Retourne le texte pour Geppetto.
func RewriteListResult(reg *LoopRegistry, kind string, result string, idToName map[string]string, parentAlias int) string {
	lines := strings.Split(result, "\n")
	var rewritten []string

	for _, line := range lines {
		rw := line
		// Remplacer les UUIDs connus par [alias]
		for uuid, alias := range reg.byUUID {
			rw = strings.ReplaceAll(rw, uuid, fmt.Sprintf("[%d]", alias))
		}

		// Extraire les noms + UUIDs pour enregistrer
		// Format typique : "Nom (etagere_id=uuid)" ou "Nom (id=uuid)"
		if name, uuid := extractNameUUID(line); uuid != "" {
			alias := reg.Register(kind, name, uuid, parentAlias, "")
			if alias >= 0 {
				// Remplacer dans la ligne
				short := fmt.Sprintf("[%d] %s", alias, name)
				rw = short
			}
		}

		rewritten = append(rewritten, rw)
	}

	return strings.Join(rewritten, "\n")
}

// extractNameUUID tente d'extraire un nom et un UUID d'une ligne.
func extractNameUUID(line string) (name, uuid string) {
	// Pattern : "nom" ... id=uuid ou etagere_id=uuid ou bloc_id=uuid
	for _, key := range []string{"etagere_id=", "bloc_id=", "note_id=", "library_id=", "id="} {
		idx := strings.Index(line, key)
		if idx >= 0 {
			rest := line[idx+len(key):]
			// Prendre jusqu'au prochain espace, virgule, parenthèse ou fin
			end := strings.IndexAny(rest, " ,)\n")
			if end < 0 {
				end = len(rest)
			}
			uuid = rest[:end]
			if len(uuid) >= 32 && strings.Count(uuid, "-") >= 4 {
				// Extraire le nom : ce qui est entre guillemets avant l'ID
				before := line[:idx]
				// Chercher le dernier texte entre guillemets
				qStart := strings.LastIndex(before, "\"")
				if qStart >= 0 {
					qEnd := strings.LastIndex(before[:qStart], "\"")
					if qEnd >= 0 {
						name = strings.TrimSpace(before[qEnd+1 : qStart])
					}
				}
				if name == "" {
					name = strings.TrimSpace(before)
					name = strings.Trim(name, "- \"")
				}
				return
			}
		}
	}
	return
}
