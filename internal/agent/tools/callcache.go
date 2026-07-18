// ============================================================================
// callcache.go — Cache d'appels pour la cinétique des outils
//
// Chaque outil porte un cache mémoire de ses appels passés.
// Quand un outil est rappelé avec les mêmes arguments, il répond en tuteur :
//   « Tu as déjà fait ça à l'itération X. Voici ce que tu as trouvé : …
//    Essaie des arguments différents ou un autre outil. »
//
// Le cache est indexé par (toolName, argsKey) où argsKey est la concaténation
// triée des clés/valeurs des arguments.
// ============================================================================

package tools

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// CallRecord stocke l'historique d'un appel unique.
type CallRecord struct {
	Iter     int    // itération de la boucle
	ArgsKey  string // clé normalisée des arguments
	Result   string // résumé court du résultat (premiers 200 caractères)
	Success  bool   // l'appel a-t-il réussi ?
	ToolName string // nom de l'outil
}

// CallCache est le cache partagé de tous les appels d'outils.
// Thread-safe.
type CallCache struct {
	mu     sync.Mutex
	byID   map[string]*CallRecord // key = toolName + "::" + argsKey
	byTool map[string][]*CallRecord
}

// NewCallCache crée un cache vide.
func NewCallCache() *CallCache {
	return &CallCache{
		byID:   make(map[string]*CallRecord),
		byTool: make(map[string][]*CallRecord),
	}
}

// Record enregistre un appel d'outil dans le cache.
func (cc *CallCache) Record(toolName string, args map[string]string, iter int, result string, success bool) {
	argsKey := canonicalArgsKey(args)
	id := toolName + "::" + argsKey

	cc.mu.Lock()
	defer cc.mu.Unlock()

	rec := &CallRecord{
		Iter:     iter,
		ArgsKey:  argsKey,
		Result:   truncate(result, 200),
		Success:  success,
		ToolName: toolName,
	}
	cc.byID[id] = rec
	cc.byTool[toolName] = append(cc.byTool[toolName], rec)
}

// Les outils de decouverte (lecture seule) ne sont jamais bloques par le tutor.
// Le modele a besoin de pouvoir les rappeler pour explorer differentes etageres.
var readOnlyTools = map[string]bool{
	"list_blocs":       true,
	"list_notes":       true,
	"read_note":        true,
	"read_note_range":  true,
	"search_fulltext":  true,
	"charger_skill":    true,
	"bookmark":       true,
	"list_bookmarks": true,
}

// TutorCheck vérifie si un appel a déjà été fait et retourne un message tuteur si oui.
// Retourne ("", false) si l'appel est nouveau.
// Retourne (message_tuteur, true) si l'appel est un doublon.
func (cc *CallCache) TutorCheck(toolName string, args map[string]string) (string, bool) {
	// Les outils de lecture seule contournent le tutor
	if readOnlyTools[toolName] {
		return "", false
	}
	argsKey := canonicalArgsKey(args)
	id := toolName + "::" + argsKey

	cc.mu.Lock()
	rec, ok := cc.byID[id]
	cc.mu.Unlock()

	if !ok {
		return "", false
	}

	// Construire un message tuteur contextuel
	var suggestion string
	if !rec.Success {
		suggestion = "L'appel precedent a echoue. Essaie avec des arguments differents."
	} else {
		// Compter combien de fois cet appel exact a ete fait
		count := cc.countSame(toolName, argsKey)
		if count <= 1 {
			suggestion = "Tu as deja fait cet appel. Passe a l'etape suivante ou essaie des arguments differents."
		} else {
			suggestion = fmt.Sprintf("Tu as deja fait cet appel %d fois sans changement. Change d'approche.", count)
		}
	}

	msg := fmt.Sprintf(
		"[TUTEUR] %s : appel deja effectue a l'iteration %d.\n"+
			"    Resultat precedent : %s\n"+
			"    Suggestion : %s\n"+
			"    Essaie un autre outil ou des arguments differents.",
		toolName, rec.Iter, rec.Result, suggestion,
	)

	return msg, true
}

// countSame compte combien de fois un appel (toolName+argsKey) a été fait.
func (cc *CallCache) countSame(toolName, argsKey string) int {
	id := toolName + "::" + argsKey
	cc.mu.Lock()
	defer cc.mu.Unlock()

	count := 0
	records := cc.byTool[toolName]
	for _, rec := range records {
		if rec.ArgsKey == argsKey {
			count++
		}
	}
	// Le record actuel peut avoir été écrit avant ce count
	// On ajoute 1 pour le record en cours d'écriture
	_ = id
	return count
}

// CountToolAppels retourne le nombre total d'appels pour un outil donné.
func (cc *CallCache) CountToolAppels(toolName string) int {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	return len(cc.byTool[toolName])
}

// SetLastIter met à jour le numéro d'itération de la dernière entrée pour un outil donné.
// Utilisé par la boucle après enregistrement pour associer l'itération courante.
func (cc *CallCache) SetLastIter(toolName string, iter int) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	
	records := cc.byTool[toolName]
	if len(records) > 0 {
		records[len(records)-1].Iter = iter
	}
}

// AllRecords retourne tous les appels enregistrés (pour debug/injection dans prompt).
func (cc *CallCache) AllRecords() []CallRecord {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	out := make([]CallRecord, 0, len(cc.byID))
	for _, rec := range cc.byID {
		out = append(out, *rec)
	}
	// Trier par itération
	sort.Slice(out, func(i, j int) bool {
		return out[i].Iter < out[j].Iter
	})
	return out
}

// Summary retourne un résumé des appels pour injection dans le prompt LLM.
// Limité aux N derniers appels pour économiser les tokens.
func (cc *CallCache) Summary(lastN int) string {
	records := cc.AllRecords()
	if len(records) == 0 {
		return ""
	}
	if len(records) > lastN {
		records = records[len(records)-lastN:]
	}

	var sb strings.Builder
	sb.WriteString("HISTORIQUE DES APPELS (derniers) :\n")
	for _, r := range records {
		status := "✓"
		if !r.Success {
			status = "✗"
		}
		sb.WriteString(fmt.Sprintf("  iter %d [%s] %s → %s\n", r.Iter, status, r.ToolName, r.Result))
	}
	return sb.String()
}

// --- Helpers ---

// canonicalArgsKey produit une clé déterministe depuis une map d'arguments.
// Les clés sont triées pour que {a:1, b:2} == {b:2, a:1}.
func canonicalArgsKey(args map[string]string) string {
	if len(args) == 0 {
		return ""
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteString("=")
		sb.WriteString(args[k])
		sb.WriteString("|")
	}
	return sb.String()
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
