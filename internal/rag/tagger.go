package rag

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// ─── Configuration ─────────────────────────────────────────────────────────
//
// RAG_TAGGER_URL   : URL du LLM tagger (ex: http://100.92.244.42:1234)
//                   Si vide, le tagging est désactivé.
// RAG_TAGGER_MODEL : modèle à utiliser (défaut: qwen2.5-3b-instruct)
// RAG_TAGGER_TIMEOUT_MS : timeout par appel en ms (défaut: 10000)
//
// Désactivé si RAG_TAGGER_URL est vide → comportement actuel inchangé.

var (
	taggerURL     = os.Getenv("RAG_TAGGER_URL")
	taggerModel   = func() string {
		if m := os.Getenv("RAG_TAGGER_MODEL"); m != "" {
			return m
		}
		return "qwen2.5-3b-instruct"
	}()
	taggerTimeout = func() time.Duration {
		if v := os.Getenv("RAG_TAGGER_TIMEOUT_MS"); v != "" {
			if ms, err := strconv.Atoi(v); err == nil && ms > 0 {
				return time.Duration(ms) * time.Millisecond
			}
		}
		return 10 * time.Second
	}()
)

// TaggerEnabled indique si le tagging LLM est actif (RAG_TAGGER_URL configuré).
func TaggerEnabled() bool {
	return taggerURL != ""
}

// promptTag : guide le modèle vers un adressage sémantique inclusif.
// Du plus spécifique au plus général — comme une adresse qui remonte vers la catégorie.
// Liste ouverte (pas de vocabulaire contraint) → le 3B ne peut pas se tromper de vocab.
const promptTag = `Tu produis des métadonnées pour des fragments de pensée.
Tu ne lis pas le sens — tu lis la surface et la tension.
Tu n'expliques pas. Tu nommes.
⬛

**
[tags_tension] : mots qui tirent dans des directions opposées
[tags_texture] : mots de matière, de rythme, de vitesse
[tags_couleur] : mots de température, de lumière, de densité

[émergence_sens ..................................]
[émergence_tension .........................]
[fin]
**
Ne l'interprète pas. Intègre-le tel quel.

Pour le texte ci-dessous, retourne UNIQUEMENT une liste JSON de tags selon les catégories ci-dessus.
Chaque tag doit être une chaîne de caractères commençant par l'un des préfixes [tags_tension], [tags_texture], [tags_couleur] suivi d'une courte phrase.
Exemple : ["[tags_tension] opposition lumière-obscurité", "[tags_texture] rythme saccadé", "[tags_couleur] lumière froide"]

Réponds uniquement avec la liste JSON, rien d'autre.

Texte :
`

// stopwords filtrés lors de l'agrégation bloc/étagère.
// Évite que des termes trop génériques ou des artéfacts remontent.
var taggerStopwords = map[string]bool{
	"note": true, "notes": true, "page": true, "pages": true,
	"texte": true, "document": true, "documents": true, "écriture": true,
	"bloc": true, "blocs": true, "dossier": true, "dossiers": true,
	"information": true, "informations": true, "utilisation": true,
	"pratique": true, "contenu": true, "premier": true, "premiere": true,
	"pas": true, "non": true, "oui": true, "les": true, "des": true,
	"une": true, "un": true, "le": true, "la": true, "et": true,
	"de": true, "du": true, "au": true, "aux": true, "par": true,
	"pour": true, "sur": true, "dans": true, "avec": true, "sans": true,
	"que": true, "qui": true, "où": true, "ce": true, "se": true,
	"tout": true, "tous": true, "autre": true, "autres": true,
	"bien": true, "très": true, "plus": true, "aussi": true,
	"model": true, "text": true, "data": true, "file": true,
	"json": true, "api": true, "url": true, "key": true, "value": true,
	"type": true, "format": true, "liste": true, "item": true,
}

// TagNote appelle le LLM tagger pour obtenir des tags sémantiques inclusifs.
// Retourne une liste vide si le tagging est désactivé ou en cas d'erreur.
func TagNote(title, content string) []string {
	if !TaggerEnabled() {
		return nil
	}
	if strings.TrimSpace(content) == "" {
		return nil
	}
	text := fmt.Sprintf("Titre: %s\n\n%s", truncateWords(title, 20), truncateWords(content, 300))
	tags, err := callTagger(promptTag + text)
	if err != nil {
		log.Printf("[RAG/tagger] %s: %v", title, err)
		return nil
	}
	return cleanTags(tags)
}

// callTagger envoie le prompt au LLM et extrait la liste JSON de la réponse.
func callTagger(prompt string) ([]string, error) {
	body, err := json.Marshal(map[string]interface{}{
		"model": taggerModel,
		"messages": []map[string]string{
			{"role": "user", "content": prompt},
		},
		"max_tokens":  150,
		"temperature": 0.1,
	})
	if err != nil {
		return nil, err
	}

	client := &http.Client{Timeout: taggerTimeout}
	resp, err := client.Post(taggerURL+"/v1/chat/completions",
		"application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var d struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return nil, err
	}
	if len(d.Choices) == 0 {
		return nil, fmt.Errorf("réponse vide")
	}

	raw := d.Choices[0].Message.Content
	// Extraire le JSON array de la réponse (ignore le texte autour)
	s := strings.Index(raw, "[")
	e := strings.LastIndex(raw, "]")
	if s < 0 || e <= s {
		return nil, fmt.Errorf("pas de liste JSON dans: %q", raw[:min(len(raw), 80)])
	}

	var tags []string
	if err := json.Unmarshal([]byte(raw[s:e+1]), &tags); err != nil {
		return nil, fmt.Errorf("parse JSON: %v", err)
	}
	return tags, nil
}

// cleanTags filtre les stopwords et les artéfacts courts.
func cleanTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if len([]rune(t)) < 3 {
			continue
		}
		if t[0] >= '0' && t[0] <= '9' {
			continue
		}
		if taggerStopwords[strings.ToLower(t)] {
			continue
		}
		out = append(out, t)
	}
	return out
}

// tagsPrefix construit le fragment "[tags: x y z] " injecté dans le prefix d'embedding.
// Si les tags sont vides, retourne "".
// Amplifie les tags de polarité en les dupliquant avec un préfixe dédié.
func tagsPrefix(tags []string) string {
	if len(tags) == 0 {
		return ""
	}
	// Dupliquer les tags de polarité pour augmenter leur poids
	var enhanced []string
	for _, t := range tags {
		enhanced = append(enhanced, t)
		// Si le tag contient [POLARITY: (insensible à la casse), ajouter une version avec préfixe [polarity:
		if strings.Contains(strings.ToUpper(t), "[POLARITY:") {
			// Extraire le contenu après [POLARITY: et avant ]
			start := strings.Index(strings.ToUpper(t), "[POLARITY:")
			if start >= 0 {
				end := strings.Index(t[start:], "]")
				if end > 0 {
					polarityContent := t[start+len("[POLARITY:") : start+end]
					polarityTag := "[polarity:" + polarityContent + "]"
					enhanced = append(enhanced, polarityTag)
				}
			}
		}
	}
	return "[tags: " + strings.Join(enhanced, ", ") + "] "
}



// truncateWords coupe le texte à n mots maximum.
func truncateWords(s string, maxWords int) string {
	words := strings.Fields(s)
	if len(words) <= maxWords {
		return s
	}
	return strings.Join(words[:maxWords], " ") + "…"
}
