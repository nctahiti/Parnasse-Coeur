package tools

// ============================================================================
// registry.go — Registre des outils de la boucle agentique
//
// Un outil = une capacité nommée, schématisée, permissionnée.
// Le LLM choisit un outil par nom. Le registre vérifie les permissions
// et délègue à l'exécuteur.
//
// Familles :
//   search  → search_rag, search_fulltext, search_scanner
//   read    → read_note, list_notes, list_blocs, read_chunk
//   write   → create_note, update_note, create_bloc, patch_note
//   move    → move_note, move_bloc
// ============================================================================

import (
	"fmt"
	"regexp"
	"strings"
)

// ── Permissions ───────────────────────────────────────────────────────────────

// Permissions contrôle ce que la boucle peut faire.
// Passé à LoopEngine à la création — vient du manifeste Hermès ou des settings.
type Permissions struct {
	Search bool // search_rag, search_fulltext, search_scanner
	Read   bool // read_note, list_notes, list_blocs, read_chunk
	Write   bool // create_note, update_note, create_bloc, patch_note
	Move    bool // move_note, move_bloc
	Scanner bool // loupe, outils scanner
}

// DefaultPermissions — lecture + recherche, pas d'écriture sans accord explicite.
func DefaultPermissions() Permissions {
	return Permissions{Search: true, Read: true, Write: false, Move: false, Scanner: true}
}

// FullPermissions — tous les droits (chat natif Parnasse).
func FullPermissions() Permissions {
	return Permissions{Search: true, Read: true, Write: true, Move: true, Scanner: true}
}

// ── Tool ─────────────────────────────────────────────────────────────────────

// Tool décrit un outil : son nom, sa famille, sa description pour le LLM.
type Tool struct {
	Name        string // "search_rag"
	Family      string // "search" | "read" | "write" | "move"
	Description string // description lisible par le LLM
	ArgsSchema  string // format attendu des args (inline, pour le prompt)
}

// ToolCall est un appel d'outil parsé depuis la réponse LLM.
type ToolCall struct {
	Tool string            // nom de l'outil
	Args map[string]string // arguments parsés
	Raw  string            // ligne brute [CALL] ...
}

// ToolResult est le résultat d'un appel d'outil.
type ToolResult struct {
	Tool    string
	Success bool
	Output  string            // texte pour réinjection dans le prompt
	Data    map[string]string // données structurées (id créé, etc.)
	Error   string
}

// ToolExecutor exécute un outil avec ses arguments.
type ToolExecutor interface {
	Execute(call ToolCall) ToolResult
}

// ── Registry ─────────────────────────────────────────────────────────────────

// Registry tient la liste des outils disponibles et délègue l'exécution.
type Registry struct {
	tools     map[string]Tool
	executor  ToolExecutor
	perms     Permissions
	callCache *CallCache
}

// New crée un registre avec les outils autorisés par les permissions.
func New(exec ToolExecutor, perms Permissions) *Registry {
	r := &Registry{
		tools:     make(map[string]Tool),
		executor:  exec,
		perms:     perms,
		callCache: NewCallCache(),
	}
	r.registerAll()
	return r
}

func (r *Registry) registerAll() {
	all := AllTools()
	for _, t := range all {
		if r.allowed(t.Family) {
			r.tools[t.Name] = t
		}
	}
}

func (r *Registry) allowed(family string) bool {
	switch family {
	case "search":
		return r.perms.Search
	case "read":
		return r.perms.Read
	case "write":
		return r.perms.Write
	case "move":
		return r.perms.Move
	case "scanner":
		return r.perms.Scanner
	}
	return false
}

// AvailableTools retourne la liste des outils pour injection dans le prompt.
// ToolNames retourne la liste des noms d'outils disponibles (pour le prompt de planification).
func (r *Registry) ToolNames() []string {
	tools := r.AvailableTools()
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	return names
}

func (r *Registry) AvailableTools() []Tool {
	out := make([]Tool, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	return out
}

// ToolsPromptBlock formate les outils disponibles pour le system prompt de la boucle.
func (r *Registry) ToolsPromptBlock() string {
	tools := r.AvailableTools()
	if len(tools) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("OUTILS :\n")
	for _, t := range tools {
		sb.WriteString(fmt.Sprintf("  >> %s\n", t.Name))
		sb.WriteString(fmt.Sprintf("     %s\n", t.Description))
		sb.WriteString(fmt.Sprintf("     Args: %s\n", t.ArgsSchema))
	}
	sb.WriteString("\n★ = obligatoire, ○ = optionnel. Ne jamais inventer un UUID.\n")
	return sb.String()
}

// Call exécute un outil après vérification des permissions.
func (r *Registry) Call(call ToolCall) ToolResult {
	t, ok := r.tools[call.Tool]
	if !ok {
		return ToolResult{
			Tool:    call.Tool,
			Success: false,
			Error:   fmt.Sprintf("outil inconnu ou non autorisé: %q", call.Tool),
		}
	}
	if !r.allowed(t.Family) {
		return ToolResult{
			Tool:    call.Tool,
			Success: false,
			Error:   fmt.Sprintf("permission refusée pour la famille %q", t.Family),
		}
	}
	return r.executor.Execute(call)
}

// CallCache retourne le callCache du registre (pour que la boucle puisse le configurer).
func (r *Registry) CallCache() *CallCache {
	return r.callCache
}

// SetBoussole attache une boussole a l'executeur.
func (r *Registry) SetBoussole(b *Boussole) {
	if exec, ok := r.executor.(*ParnasseExecutor); ok {
		exec.SetBoussole(b)
	}
}

// ResetCallCache vide le cache d'appels (nouvelle tache = nouveau cache).
func (r *Registry) ResetCallCache() {
	r.callCache = NewCallCache()
}

// ── Catalogue des outils ─────────────────────────────────────────────────────

func AllTools() []Tool {
	return []Tool{
		// Search
		{
			Name:        "search_rag",
			Family:      "search",
			Description: "Recherche semantique dans les notes Parnasse via RAG",
			ArgsSchema:  "\u2605 query=\"string\" \u25CB scope=\"library\" \u25CB limit=\"5\"",
		},
		{
			Name:        "search_fulltext",
			Family:      "search",
			Description: "Recherche texte exact dans les titres et contenus",
			ArgsSchema:  "\u2605 query=\"string\" \u25CB field=\"title\"",
		},
		{
			Name:        "search_scanner",
			Family:      "search",
			Description: "Recherche dans l'index du scanner Parnasse (fichiers du projet : code Go, doc, config).",
			ArgsSchema:  "\u2605 query=\"string\" \u25CB mode=\"string\" \u25CB gravity=\"float\"",
		},
		{
			Name:        "list_scanner",
			Family:      "scanner",
			Description: "Lister les fichiers et dossiers d'un repertoire du workspace (projet, coeur, Chronos). Sans path : liste la racine du scanner.",
			ArgsSchema:  "○ path=\"string\"",
		},
		{
			Name:        "loupe",
			Family:      "scanner",
			Description: "Inspecter la structure d'un fichier (squelette + stats). Utile pour comprendre la forme d'un fichier avant de l'importer.",
			ArgsSchema:  "\u2605 path=\"string\"",
		},
		{
			Name:        "loupe_query",
			Family:      "scanner",
			Description: "Extraire des zones ciblées d'un fichier JSON par coordonnées de balises. Format coords: @question[0,3],@reponse[0]. Balises: question, reponse, exploration, thinking. À utiliser APRÈS loupe() pour cibler les zones intéressantes.",
			ArgsSchema:  "\u2605 path=\"string\" \u2605 coords=\"string\"",
		},
		{
			Name:        "loupe_content",
			Family:      "scanner",
			Description: "Lire le contenu brut d'un fichier (tronqué à 64 Ko). Pour les gros fichiers, préférer loupe() puis loupe_query().",
			ArgsSchema:  "\u2605 path=\"string\"",
		},
		{
			Name:        "loupe_scope",
			Family:      "scanner",
			Description: "Extraire une PLAGE continue de balises. Format scope: @question[3:7] (questions 3 à 7). Plus efficace que loupe_query pour les séquences. Combine avec loupe_session pour garder la position.",
			ArgsSchema:  "\u2605 path=\"string\" \u2605 scope=\"string\"",
		},
		{
			Name:        "loupe_session",
			Family:      "scanner",
			Description: "Créer un token de session Loupe qui garde la mémoire de position. Utiliser 'start' pour créer, 'info' pour consulter. La session permet les sauts quantiques (loupe_jump) entre fichiers.",
			ArgsSchema:  "\u2605 action=\"string\" ○ session=\"string\"",
		},
		{
			Name:        "loupe_jump",
			Family:      "scanner",
			Description: "Saut quantique dans une session Loupe : naviguer par balise (@question[3]) ou plage (@question[3:7]). Optionnel: path= pour changer de fichier (saut inter-fichier). Nécessite une session active.",
			ArgsSchema:  "\u2605 session=\"string\" \u2605 jump=\"string\" ○ path=\"string\"",
		},

		// Read
		{
			Name:        "read_file",
			Family:      "read",
			Description: "Lire le contenu complet d un fichier du projet (workspace OpenClaw, coeur, Chronos). Utile pour HEARTBEAT.md, AGENTS.md, logs, config.",
			ArgsSchema:  "★ path=\"string\" ○ limit=\"int\"",
		},
		{
			Name:        "read_note",
			Family:      "read",
			Description: "Lire le contenu complet d'une note par son ID ou par son titre (plus simple que l'UUID).",
			ArgsSchema:  "\u25CB note_id=\"uuid\" \u25CB title=\"string\" \u25CB library_id=\"uuid\" \u25CB etagere_id=\"uuid\" \u25CB bloc_id=\"uuid\"",
		},
		{
			Name:        "list_notes",
			Family:      "read",
			Description: "Lister les notes d'un bloc (titres + IDs)",
			ArgsSchema:  "\u2605 library_id=\"uuid\" \u2605 etagere_id=\"uuid\" \u2605 bloc_id=\"uuid\"",
		},
		{
			Name:        "list_blocs",
			Family:      "read",
			Description: "Lister les blocs d'une etagere. Sans etagere_id : liste toutes les etageres.",
			ArgsSchema:  "\u2605 library_id=\"uuid\" \u25CB etagere_id=\"uuid\"",
		},
		{
			Name:        "read_chunk",
			Family:      "read",
			Description: "Lire un chunk specifique d'une note via l'index RAG.",
			ArgsSchema:  "\u2605 note_id=\"uuid\" \u2605 chunk_index=\"int\" \u25CB context=\"int\"",
		},
		{
			Name:        "read_note_range",
			Family:      "read",
			Description: "Lire N notes consecutives par leur index (0-based). Retourne le titre, l'ID et le contenu complet de chaque note. Utilise start=0 count=5 pour les 5 premieres, puis start=5 count=5 pour les 5 suivantes.",
			ArgsSchema:  "\u2605 library_id=\"uuid\" \u2605 etagere_id=\"uuid\" \u2605 bloc_id=\"uuid\" \u25CB start=\"nombre\" \u25CB count=\"nombre\"",
		},

		// Write
		{
			Name:        "create_note",
			Family:      "write",
			Description: "Creer une nouvelle note dans un bloc",
			ArgsSchema:  "\u2605 title=\"string\" \u25CB bloc_id=\"uuid\" \u25CB bloc=\"string\" \u25CB bloc_title=\"string\" \u25CB content=\"string\" \u25CB library_id=\"uuid\" \u25CB etagere_id=\"uuid\"",
		},
		{
			Name:        "update_note",
			Family:      "write",
			Description: "Modifier le contenu ou le titre d'une note existante",
			ArgsSchema:  "\u2605 note_id=\"uuid\" \u2605 library_id=\"uuid\" \u2605 etagere_id=\"uuid\" \u2605 bloc_id=\"uuid\" \u25CB title=\"string\" \u25CB content=\"string\"",
		},
		{
			Name:        "patch_note",
			Family:      "write",
			Description: "Modifier le contenu d'une note existante (version simplifiee). Ne necessite que note_id et content + title optionnel. La localisation est automatique.",
			ArgsSchema:  "\u2605 note_id=\"uuid\" \u2605 content=\"string\" \u25CB title=\"string\"",
		},
		{
			Name:        "create_bloc",
			Family:      "write",
			Description: "Creer un nouveau bloc dans une etagere",
			ArgsSchema:  "\u2605 title=\"string\" \u25CB library_id=\"uuid\" \u25CB etagere_id=\"uuid\"",
		},
		{
			Name:        "create_etagere",
			Family:      "write",
			Description: "Creer une nouvelle etagere dans une bibliotheque. Alias de create_bloc.",
			ArgsSchema:  "\u2605 title=\"string\" \u25CB library_id=\"uuid\"",
		},

		// Move
		{
			Name:        "move_note",
			Family:      "move",
			Description: "Deplacer une note vers un autre bloc",
			ArgsSchema:  "\u2605 note_id=\"uuid\" \u2605 src_bloc_id=\"uuid\" \u2605 dst_bloc_id=\"uuid\" \u25CB src_library_id=\"uuid\" \u25CB src_etagere_id=\"uuid\" \u25CB dst_library_id=\"uuid\" \u25CB dst_etagere_id=\"uuid\"",
		},
		// Tag
		{
			Name:        "tag_note",
			Family:      "write",
			Description: "Enrichir une note avec des tags semantiques",
			ArgsSchema:  "\u2605 note_id=\"uuid\" \u2605 tags=\"liste, de, tags\"",
		},
		// Boussole
		{
			Name:        "bookmark",
			Family:      "write",
			Description: "Enregistrer un repere nomme (bookmark) pour naviguer l'Etabli. Le modele peut ensuite utiliser bloc_ref ou etagere_ref pour referencer ce repere sans connaitre son UUID.",
			ArgsSchema:  "? nom=\"string\" ? etagere=\"string\" ? bloc=\"string\" ? etagere_id=\"uuid\" ? bloc_id=\"uuid\" ? description=\"string\"",
		},
		{
			Name:        "list_bookmarks",
			Family:      "read",
			Description: "Lister tous les reperes enregistres (bookmarks) avec leurs noms, emplacements et descriptions.",
			ArgsSchema:  "",
		},
		{
			Name:        "drop_bookmark",
			Family:      "write",
			Description: "Supprimer un repere nomme de la boussole.",
			ArgsSchema:  "? nom=\"string\"",
		},
		// Skills
		{
			Name:        "charger_skill",
			Family:      "read",
			Description: "Charger un skill depuis l'etagere outils de l'Etabli de Geppetto : une note [SKILL] structuree en reperes, procedures et conseils pour accomplir une tache complexe. Geppetto peut ainsi apprendre des competences sans modification du code.",
			ArgsSchema:  "\u2605 nom=\"string\"",
		},
	}
}

// ValidateArgs verifie qu un appel d outil a les bons arguments et pas de placeholders.
func ValidateArgs(toolName string, args map[string]string) error {
	all := AllTools()
	var t *Tool
	for i := range all {
		if all[i].Name == toolName {
			t = &all[i]
			break
		}
	}
	if t == nil {
		return fmt.Errorf("outil inconnu: %s", toolName)
	}

	// Parse the ArgsSchema: fields alternate between ★/○ and key="type"
	parts := strings.Fields(t.ArgsSchema)
	uuidRe := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	requiredKeys := make(map[string]string) // key -> expected type

	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if p == "\u2605" || strings.HasPrefix(p, "\u2605") {
			// ★ marker: next part is key="type" or it's attached
			if p == "\u2605" && i+1 < len(parts) {
				next := parts[i+1]
				eqIdx := strings.Index(next, "=")
				if eqIdx > 0 {
					key := next[:eqIdx]
					valType := next[eqIdx+1:]
					valType = strings.Trim(valType, "\"")
					requiredKeys[key] = valType
				}
			}
		}
	}

	// Now check each required key
	for key, valType := range requiredKeys {
		val, ok := args[key]
		if !ok {
			return fmt.Errorf("outil %s: argument requis ★ %s manquant", toolName, key)
		}

		// Reject obvious placeholders
		placeholderPatterns := []string{"...", "<", ">", "\""}
		for _, pat := range placeholderPatterns {
			if strings.Contains(val, pat) {
				return fmt.Errorf("outil %s: ★ %s = %q est invalide (placeholder)", toolName, key, val)
			}
		}

		// If type is "uuid", validate UUID format
		if valType == "uuid" {
			// Accept full UUID or partial prefix (min 6 hex chars)
			// Le LLM tronque souvent les UUIDs — un préfixe de 6+ caractères
			// hexadécimaux est accepté et résolu automatiquement par l'exécuteur.
			partialRe := regexp.MustCompile(`^[0-9a-f]{6,}$`)
			if !uuidRe.MatchString(val) && !partialRe.MatchString(val) {
				return fmt.Errorf("outil %s: ★ %s = %q doit etre un UUID valide (8-4-4-4-12) ou un préfixe (min 6 hex)", toolName, key, val)
			}
		}
	}

	return nil
}
func ParseToolCall(line string) (ToolCall, bool) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "[CALL]") {
		return ToolCall{}, false
	}
	line = strings.TrimPrefix(line, "[CALL]")
	line = strings.TrimSpace(line)

	// Support syntaxe fonction : tool(arg=\"val\", arg2=\"val2\")
	// (DeepSeek prefere cette forme plutot que l'espace)
	if idx := strings.Index(line, "("); idx > 0 && strings.HasSuffix(line, ")") {
		toolName := strings.TrimSpace(line[:idx])
		inner := line[idx+1 : len(line)-1] // contenu entre parentheses
		args := map[string]string{}
		if strings.TrimSpace(inner) != "" {
			// Separer par des virgules d'abord
			for _, seg := range splitArgsByComma(inner) {
				seg = strings.TrimSpace(seg)
				eqIdx := strings.Index(seg, "=")
				if eqIdx < 0 {
					continue
				}
				key := strings.TrimSpace(seg[:eqIdx])
				val := strings.Trim(strings.TrimSpace(seg[eqIdx+1:]), `"`)
				if key != "" {
					args[key] = val
				}
			}
		}
		return ToolCall{Tool: toolName, Args: args, Raw: line}, true
	}

	// Format standard : tool arg=\"val\" arg2=\"val2\"
	parts := strings.SplitN(line, " ", 2)
	toolName := parts[0]
	args := map[string]string{}

	if len(parts) > 1 {
		args = parseArgs(parts[1])
	}

	return ToolCall{Tool: toolName, Args: args, Raw: line}, true
}

// splitArgsByComma decoupe une chaine d'arguments separes par des virgules
// en respectant les guillemets (ne pas couper dans une valeur quoted).
func splitArgsByComma(s string) []string {
	var result []string
	var cur strings.Builder
	depth := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '(' {
			depth++
		}
		if ch == ')' {
			depth--
		}
		if ch == '"' {
			// Chercher la fermeture
			cur.WriteByte(ch)
			for i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
				if s[i] == '"' {
					break
				}
			}
			continue
		}
		if ch == ',' && depth == 0 {
			result = append(result, cur.String())
			cur.Reset()
		} else {
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		result = append(result, cur.String())
	}
	return result
}

// parseArgs parse key=\"value\" key2=\"value2\" depuis une string.
func parseArgs(s string) map[string]string {
	result := map[string]string{}
	// Regex-free : on parcourt caractère par caractère
	for len(s) > 0 {
		s = strings.TrimSpace(s)
		if s == "" {
			break
		}
		eqIdx := strings.Index(s, "=")
		if eqIdx < 0 {
			break
		}
		key := strings.TrimSpace(s[:eqIdx])
		s = s[eqIdx+1:]

		var val string
		if strings.HasPrefix(s, `"`) {
			// Valeur entre guillemets
			s = s[1:]
			end := strings.Index(s, `"`)
			if end < 0 {
				val = s
				s = ""
			} else {
				val = s[:end]
				s = s[end+1:]
			}
		} else {
			// Valeur sans guillemets (jusqu'à l'espace)
			spIdx := strings.Index(s, " ")
			if spIdx < 0 {
				val = s
				s = ""
			} else {
				val = s[:spIdx]
				s = s[spIdx:]
			}
		}
		if key != "" {
			result[key] = val
		}
	}
	return result
}
