// template_data.go — Structure de données pour le rendu des templates ContextBuilder
// Toutes les parties dynamiques (Pouls, Note, Temporel, Règles…) sont résolues
// via text/template avec cette structure — plus rien n'est injecté en dur.
package api

import (
	"fmt"
	"text/template"
	"log"
	"os"
	"strings"
	"time"

	"github.com/nicol/parnasse-backend/internal/agent/tools"
	"github.com/nicol/parnasse-backend/internal/contextbuilder"
	"github.com/nicol/parnasse-backend/internal/models"
)

// LayerTemplateData regroupe toutes les variables disponibles dans les templates
// des 7 couches. Chaque champ peut être utilisé comme {{.FieldName}} dans les
// templates de context_prompts.json.
type LayerTemplateData struct {
	// ── Persona ──────────────────────────────────────────────────────────
	Model       string // modèle LLM (deepseek-v4-flash…)
	Temperature string // température (0.2…)
	Lang        string // langue de réponse
	Depth       string // profondeur de contexte

	// Pouls du Parnasse (ancrage système)
	Port        string // port du Cœur
	Embedder    string // type d'embedder
	NoteCount   int    // nombre de notes indexées
	ScannerPort string // port du scanner
	Tools       string // liste des outils disponibles (formaté)
	Vue         string // vue actuelle (conversation, étagère…)
	Chemin      string // chemin hiérarchique complet

	// Note active (si une note est ouverte)
	NoteTitle   string
	NoteTags    string
	NoteContent string

	// Temporel — montre au poignet de Geppetto
	Temporel string

	// ── Tensions ─────────────────────────────────────────────────────────
	Tensions string // template des tensions sémantiques

	// ── Fondations (RAG) ─────────────────────────────────────────────────
	FondationCourte string // chunks RAG courts et dispersés
	FondationLongue string // chunks RAG longs et ciblés

	// ── Historique ───────────────────────────────────────────────────────
	ChatHistory  string // conversation courante formatée
	AgentMemory  string // mémoire agent (échanges anciens)

	// ── Contexte supplémentaire ──────────────────────────────────────────
	ContexteSuppl string // UUIDs, parcours, horodatage

	// ── Requête ──────────────────────────────────────────────────────────
	Requete string // question/tâche utilisateur

	// ── Boucle (loop mode) ──────────────────────────────────────────────
	LibraryID   string // UUID de la bibliothèque active
	EtagereID   string // UUID de l'étagère active
	BlocID      string // UUID du bloc actif
	NoteID      string // UUID de la note active
	Task        string // tâche en cours d'exécution
	Iter        int    // numéro d'itération actuel (0 en mode chat)
	MaxIter     int    // nombre maximum d'itérations
	ThoughtTrace string // trace des itérations précédentes (formatée)
	Discovered  string // entités découvertes (alias table)
	LastError   string // erreur du tour précédent
}

// collectTemplateData rassemble toutes les données dynamiques pour le rendu
// des templates. Appelée par makeAssemblers avant de construire les couches.
func (s *Server) collectTemplateData(req *contextbuilder.ContextRequest, settings *models.AgentSettings) *LayerTemplateData {
	d := &LayerTemplateData{
		Model:       settings.Model,
		Temperature: fmt.Sprintf("%.1f", settings.Temperature),
		Lang:        settings.ResponseLanguage,
		Depth:       string(settings.ContextDepth),
		LibraryID:   req.LibraryID,
		EtagereID:   req.EtagereID,
		BlocID:      req.BlocID,
		NoteID:      req.NoteID,
	}

	// ── Pouls (ancrage système) ──────────────────────────────────────────
	port := os.Getenv("PORT")
	if port == "" {
		port = "8000"
	}
	d.Port = port

	embedderMode := s.embedderURL
	if embedderMode == "" {
		embedderMode = "inconnu"
	}
	d.Embedder = embedderMode

	if s.indexer != nil && s.indexer.Index() != nil {
		d.NoteCount = s.indexer.Index().Len()
	}

	if s.workerManager != nil {
		d.ScannerPort = "9999"
	}

	// Outils
	d.Tools = s.buildToolsList()

	// Vue et chemin
	d.Vue = req.View
	if d.Vue == "" {
		d.Vue = "conversation"
	}
	d.Chemin = s.buildCheminComplet(req)

	// ── Note active ──────────────────────────────────────────────────────
	if req.NoteID != "" {
		note, err := s.storage.LoadNote(req.LibraryID, req.EtagereID, req.BlocID, req.NoteID)
		if err == nil {
			d.NoteTitle = note.Title
			if len(note.Tags) > 0 {
				d.NoteTags = " | Tags: " + strings.Join(note.Tags, ", ")
			}
			content := note.Content
			if len(content) > 300 {
				content = content[:300]
			}
			d.NoteContent = content
		}
	}

	// ── Temporel ─────────────────────────────────────────────────────────
	d.Temporel = s.buildTemporel(req)

	return d
}

// buildToolsList génère la liste des outils disponibles, groupée par famille.
// Lit le registre tools.AllTools() — toujours à jour, jamais hardcodé.
func (s *Server) buildToolsList() string {
	all := tools.AllTools()
	if len(all) == 0 {
		return "  _(aucun outil disponible)_"
	}

	// Grouper par famille
	families := make(map[string][]tools.Tool)
	familyOrder := []string{"search", "scanner", "read", "write", "move"} // ordre stable
	for _, t := range all {
		families[t.Family] = append(families[t.Family], t)
	}

	// Emoji + libellé par famille
	labels := map[string]string{
		"search":  "🔍 RECHERCHE",
		"scanner": "📡 SCANNER",
		"read":    "📖 LECTURE",
		"write":   "✏️ ÉCRITURE",
		"move":    "📦 DÉPLACEMENT",
	}

	var sb strings.Builder
	for _, fam := range familyOrder {
		toolList, ok := families[fam]
		if !ok || len(toolList) == 0 {
			continue
		}
		label := labels[fam]
		if label == "" {
			label = strings.ToUpper(fam)
		}
		sb.WriteString(fmt.Sprintf("  %s\n", label))
		for _, t := range toolList {
			example := formatToolExample(t)
			sb.WriteString(fmt.Sprintf("    >> %s %s\n", t.Name, example))
			sb.WriteString(fmt.Sprintf("       — %s\n", t.Description))
		}
		sb.WriteString("\n")
	}

	return strings.TrimSuffix(sb.String(), "\n")
}

// formatToolExample extrait les arguments (★ requis, ○ optionnel) de l'ArgsSchema
// et construit un exemple d'appel concret, jamais générique.
// ★ requis  → montrés en premier, avec valeurs d'exemple réelles
// ○ optionnels → entre [crochets]
func formatToolExample(t tools.Tool) string {
	if t.ArgsSchema == "" {
		return ""
	}
	parts := strings.Fields(t.ArgsSchema)
	var reqArgs []string
	var optArgs []string

	for i := 0; i < len(parts); i++ {
		p := parts[i]
		isReq := p == "★" || strings.HasPrefix(p, "★")
		isOpt := p == "○" || strings.HasPrefix(p, "○") || p == "◯"

		if isReq || isOpt {
			var next string
			if (p == "★" || p == "○" || p == "◯") && i+1 < len(parts) {
				next = parts[i+1]
			} else if len(p) > 1 {
				next = p[1:] // enlever ★ ou ○
			}
			if next == "" {
				continue
			}
			eqIdx := strings.Index(next, "=")
			if eqIdx <= 0 {
				continue
			}
			key := aliasKey(next[:eqIdx])
			val := exampleValue(key)
			pair := key + "=" + val

			if isReq {
				reqArgs = append(reqArgs, pair)
			} else {
				optArgs = append(optArgs, "["+pair+"]")
			}
		}
	}

	all := append(reqArgs, optArgs...)
	return strings.Join(all, " ")
}

// exampleValue retourne une valeur d'exemple concrète pour une clé.
// Utilise la syntaxe hiérarchique @ = biblio, @@ = étagère, @@@ = bloc, @@@@ = note.
func exampleValue(key string) string {
	switch key {
	case "library":
		return "@nom"
	case "etagere":
		return "@@nom"
	case "bloc":
		return "@@@nom"
	case "note":
		return "@@@@nom"
	case "title":
		return "\"Titre\""
	case "content":
		return "\"…\""
	case "query":
		return "\"mots clés\""
	case "path":
		return "\"chemin/fichier\""
	case "tags":
		return "\"tag1, tag2\""
	case "scope", "limit", "mode", "field", "gravity", "context", "chunk_index":
		return "\"…\""
	}
	return "\"…\""
}

// aliasKey traduit une clé _id en alias (library_id → library, etc.)
func aliasKey(key string) string {
	switch key {
	case "library_id":
		return "library"
	case "etagere_id":
		return "etagere"
	case "bloc_id":
		return "bloc"
	case "note_id":
		return "note"
	}
	return key
}

// buildTemporel construit le repère temporel pour le template Persona.
func (s *Server) buildTemporel(req *contextbuilder.ContextRequest) string {
	if s.agent == nil {
		return ""
	}
	mem := s.agent.GetMemory()
	if mem == nil || len(mem.Timeline) == 0 {
		return ""
	}

	last := mem.Timeline[len(mem.Timeline)-1]
	delta := time.Since(last.Timestamp)

	var sb strings.Builder
	sb.WriteString("⏱\n")

	switch {
	case delta < 30*time.Second:
		sb.WriteString("Nicolas est là, maintenant. Tu es en conversation active.\n")
	case delta < 2*time.Minute:
		sb.WriteString(fmt.Sprintf("Nicolas a parlé il y a %d secondes. Rythme soutenu.\n", int(delta.Seconds())))
	case delta < time.Hour:
		mins := int(delta.Minutes())
		if mins == 1 {
			sb.WriteString("Nicolas a parlé il y a 1 minute.\n")
		} else {
			sb.WriteString(fmt.Sprintf("Nicolas a parlé il y a %d minutes.\n", mins))
		}
	case delta < 24*time.Hour:
		hours := int(delta.Hours())
		mins := int(delta.Minutes()) % 60
		if hours == 1 {
			sb.WriteString(fmt.Sprintf("Nicolas a parlé il y a 1 heure et %d minutes.\n", mins))
		} else {
			sb.WriteString(fmt.Sprintf("Nicolas a parlé il y a %d heures et %d minutes.\n", hours, mins))
		}
	default:
		days := int(delta.Hours() / 24)
		if days == 1 {
			sb.WriteString("Nicolas a parlé il y a 1 jour.\n")
		} else {
			sb.WriteString(fmt.Sprintf("Nicolas a parlé il y a %d jours.\n", days))
		}
	}
	content := last.UserMessage
	if len(content) > 100 {
		content = content[:100] + "…"
	}
	sb.WriteString(fmt.Sprintf("Dernier message : %s\n", content))
	if len(mem.Timeline) > 1 {
		sb.WriteString(fmt.Sprintf("Conversation : %d échanges depuis le début du fil.\n", len(mem.Timeline)))
	}
	if req.Mode == "loop" {
		sb.WriteString("Mode : boucle de tâche. Tu travailles sur l'Établi.\n")
	}
	return sb.String()
}

// renderTemplate applique les données à un template Go.
// Retourne le template résolu, ou le texte original si l'execution échoue.
func renderTemplate(tmplText string, data interface{}) string {
	// Sécurité : si pas de délimiteurs, retourner tel quel
	if !strings.Contains(tmplText, "{{") {
		return tmplText
	}

	tmpl, err := template.New("layer").Option("missingkey=zero").Parse(tmplText)
	if err != nil {
		log.Printf("[Template] Erreur de parsing: %v — fallback texte brut", err)
		return tmplText
	}

	var buf strings.Builder
	if err := tmpl.Execute(&buf, data); err != nil {
		log.Printf("[Template] Erreur d'exécution: %v — fallback texte brut", err)
		return tmplText
	}
	return buf.String()
}
