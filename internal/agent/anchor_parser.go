package agent

// ============================================================================
// anchor_parser.go — Extraction des ancres d'action dans les réponses modèle
//
// Le modèle pense en langage naturel.
// Il dépose ses intentions d'action dans un bloc délimité :
//
//   ⟦parnasse⟧
//   {"action": "tag_note", "note_id": "...", "tags": ["a", "b"]}
//   ⟦/parnasse⟧
//
// Le Parnasse extrait ces ancres, les exécute, et ne présente à Nicolas
// que le texte libre — l'espace sémantique reste intact.
//
// Délimiteur par défaut : ⟦parnasse⟧ ... ⟦/parnasse⟧
// (configurable par modèle dans AgentPrompts.AnchorDelimiter)
// ============================================================================

import (
	"encoding/json"
	"regexp"
	"strings"
)

// AnchorAction représente une action extraite d'une réponse modèle
type AnchorAction struct {
	Action  string            `json:"action"`
	Params  map[string]interface{} `json:"params,omitempty"`

	// Actions directes (sugar — le modèle peut émettre les champs à plat)
	NoteID  string   `json:"note_id,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	Title   string   `json:"title,omitempty"`
	Content string   `json:"content,omitempty"`
	Query   string   `json:"query,omitempty"`
	Target  string   `json:"target,omitempty"`
}

// ParseResult contient le texte épuré + les actions extraites
type ParseResult struct {
	Text    string         // texte libre — ce que voit Nicolas
	Actions []AnchorAction // ancres à exécuter
}

var defaultDelimOpen  = "⟦parnasse⟧"
var defaultDelimClose = "⟦/parnasse⟧"

// ParseAnchors extrait les blocs d'action d'une réponse modèle.
// delimOpen/delimClose : délimiteurs du modèle (vide = défaut ⟦parnasse⟧)
func ParseAnchors(response, delimOpen, delimClose string) ParseResult {
	if delimOpen == ""  { delimOpen  = defaultDelimOpen  }
	if delimClose == "" { delimClose = defaultDelimClose }

	// Échapper pour regex
	open  := regexp.QuoteMeta(delimOpen)
	close := regexp.QuoteMeta(delimClose)
	re    := regexp.MustCompile(`(?s)` + open + `\s*(.*?)\s*` + close)

	var actions []AnchorAction
	clean := re.ReplaceAllStringFunc(response, func(match string) string {
		inner := re.FindStringSubmatch(match)
		if len(inner) < 2 { return "" }
		acts := parseActionBlock(inner[1])
		actions = append(actions, acts...)
		return "" // retire le bloc du texte
	})

	return ParseResult{
		Text:    strings.TrimSpace(clean),
		Actions: actions,
	}
}

// parseActionBlock parse le contenu entre délimiteurs.
// Accepte : un objet JSON, un tableau JSON, ou plusieurs objets JSON séparés par newlines.
func parseActionBlock(raw string) []AnchorAction {
	raw = strings.TrimSpace(raw)
	if raw == "" { return nil }

	var actions []AnchorAction

	// Essai 1 : tableau JSON
	var arr []AnchorAction
	if err := json.Unmarshal([]byte(raw), &arr); err == nil {
		return arr
	}

	// Essai 2 : objet JSON unique
	var single AnchorAction
	if err := json.Unmarshal([]byte(raw), &single); err == nil && single.Action != "" {
		return []AnchorAction{single}
	}

	// Essai 3 : plusieurs objets JSON ligne par ligne
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") { continue }
		var a AnchorAction
		if err := json.Unmarshal([]byte(line), &a); err == nil && a.Action != "" {
			actions = append(actions, a)
		}
	}

	return actions
}

// sanitizeModelKey est dupliqué ici pour éviter le couplage avec le package api.
// "mistralai/mistral-7b" → "mistralai__mistral-7b"
func sanitizeModelKey(modelID string) string {
	r := strings.NewReplacer("/", "__", ":", "_", " ", "_")
	return r.Replace(modelID)
}
