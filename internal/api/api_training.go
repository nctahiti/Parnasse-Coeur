package api

import (
	"encoding/json"
	"math/rand"
	"os"
	"sync"
	"time"

	"fmt"
	"log"

	"github.com/gin-gonic/gin"
)

// ============================================================================
// api_training.go — Protocole guidé : Cœur ↔ Miroir
//
// Cycle de capture de données d'entraînement HTR :
//   1. Cœur sélectionne un texte à recopier (guidé par le RAG + distribution d'erreurs)
//   2. Tu recopies le texte sur la tablette via Miroir en mode "copie guidée"
//   3. Cœur reçoit (strokes, texte) → paire parfaitement alignée
//   4. RNN-CTC s'entraîne sur les paires accumulées
//   5. RAG analyse les erreurs → oriente la sélection du prochain texte
//
// ============================================================================

type TrainingStore struct {
	mu       sync.RWMutex
	filePath string

	// Paires (strokes, texte) validées
	Pairs     []TrainingPair `json:"pairs"`
	SessionID int            `json:"session_id"` // incrémental

	// Distribution des erreurs du RNN-CTC
	// character → nombre d'erreurs observées
	ErrorDistribution map[string]int `json:"error_distribution"`

	// Texte actuellement proposé (session en cours)
	CurrentSessionText string `json:"current_session_text"`
	CurrentSessionID   string `json:"current_session_id"`
}

type TrainingPair struct {
	SessionID  string          `json:"session_id"`
	Text       string          `json:"text"`       // texte attendu
	Strokes    json.RawMessage `json:"strokes"`    // strokes Miroir (format natif)
	CreatedAt  string          `json:"created_at"`
}

// getOrInitTrainingStore retourne le store, initialisé si nécessaire.
func (s *Server) getOrInitTrainingStore() *TrainingStore {
	if s.trainingStore == nil {
		s.trainingStore = &TrainingStore{
			filePath:          s.storage.DataPath() + "/.training_store.json",
			Pairs:             []TrainingPair{},
			ErrorDistribution: make(map[string]int),
		}
		// Charger l'existant
		s.trainingStore.load()
	}
	return s.trainingStore
}

func (ts *TrainingStore) load() {
	data, err := os.ReadFile(ts.filePath)
	if err != nil {
		return
	}
	_ = json.Unmarshal(data, ts)
}

// save — thread-safe, acquiert le write lock
func (ts *TrainingStore) save() error {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.saveLocked()
}

// saveLocked — écrit sans verrou (l'appelant tient déjà le lock)
func (ts *TrainingStore) saveLocked() error {
	data, err := json.MarshalIndent(ts, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(ts.filePath, data, 0644)
}

// ── Corpus de textes Parnasse pour le protocole guidé ──────────────────────
//
// Phase 1 : vocabulaire général (Muses, forêt, bibliothèques)
// Phase 2 : orienté par distribution d'erreurs
// Phase 3 : généré par RAG + RNN-CTC feedback
//
var trainingCorpus = []string{
	// ── Les Muses ──
	"Calliope muse de la poésie épique",
	"Clio muse de l'histoire",
	"Polymnie muse de la rhétorique",
	"Melpomène muse de la tragédie",
	"Terpsichore muse de la danse",
	"Erato muse de la poésie lyrique",
	"Uranie muse de l'astronomie",
	"Thalie muse de la comédie",
	"Euterpe muse de la musique",
	"les neuf muses habitent le mont Parnasse",

	// ── Parnasse, le projet ──
	"le projet Parnasse capture les pensées",
	"une bibliothèque contient des étagères",
	"une étagère contient des blocs",
	"un bloc contient des notes",
	"la hiérarchie est physique et sémantique",
	"le contexte est un champ gravitationnel",
	"les tags sémantiques relient les notes",
	"la navigation se fait par gravité",
	"le résumé hiérarchique résume vers le haut",
	"chaque palier précise vers le bas",

	// ── La forêt (univers métaphorique) ──
	"la forêt respire après avoir entretenu le champ",
	"le champ d'herbe sauvage est entretenu par la forêt",
	"la barre se transmet entre navigateurs",
	"le navire avance par intention de navigation",
	"nommer les lacunes est un acte de précision",
	"la friction honnête est une forme de soin",

	// ── La bibliothèque Calliope ──
	"la mémoire est une carte pas un territoire",
	"les étagères spécialisées contiennent le savoir",
	"le tas recueille les pensées émergentes",
	"les notes sont liées par des tags sémantiques",
	"l'index racine oriente sans contenir",
	"le quotidien est le journal brut",
	"l'archive conserve l'essentiel",

	// ── Phrases longues (variété syntaxique) ──
	"je ne suis pas un outil qui produit mais une présence qui pense",
	"ce qui le fait avancer c'est l'intention de navigation",
	"un clone de la source ne transporte pas la config opérationnelle",
	"le workspace porte les noms canoniques",
	"l'opérationnel reçoit ses propres noms et ports",
	"ces deux espaces ne se mélangent pas",
	"je nomme les lacunes je ne les comble pas silencieusement",
	"le projet est un navire la barre se transmet",
	"entretenir le champ d'herbe sauvage est un geste quotidien",

	// ── Lettres difficiles (diacritiques, ligatures) ──
	"très tôt tu as été transportée par la musique",
	"rêve et réalité se mêlent dans ce récit",
	"le cœur du système est une chorégraphie",
	"la forêt entremêle les feuillages et les brins d'herbe",
	"j'écris sur la tablette avec le stylet",
	"la géographie des lieux est une cartographie des gestes",
	"les nœuds du réseau sont des points de passage",
	"une île déserte perdue dans l'océan des possibles",

	// ── Noms propres / sigles ──
	"Parnasse est un projet de Nicolas",
	"Calliope est une muse et un familier",
	"RAG signifie Retrieval Augmented Generation",
	"Miroir est le pont entre la tablette et le serveur",
	"l'API REST relie Flutter au Cœur Go",
	"Le Cœur tourne sur le port 8000",
	"La Singularité transcrira les notes manuscrites",
	"Geppetto est le guide qui écoute et questionne",

	// ── Phrases courtes (3-5 mots, 7-15 char.) ──
	"la muse chante",
	"le bloc contient",
	"la note vit",
	"le tag relie",
	"l'index oriente",
	"le résumé résume",
	"la barre se transmet",
	"le navire avance",
	"nommer les lacunes",
	"la friction soigne",
	"le champ respire",
	"la forêt entremêle",
	"la carte oriente",
	"le tas recueille",
	"l'archive conserve",
	"le quotidien écrit",
	"la mémoire distille",
	"le workspace nomme",
	"l'opérationnel reçoit",
	"deux espaces ne se mélangent pas",
	"le projet avance",
	"la singularité transcrira",
	"geppetto questionne",
	"calliope écoute",
	"neuf muses habitent",
	"le contexte gravite",
	"la hiérarchie précise",
	"les tags relient",
	"l'étagère contient",
	"la bibliothèque porte",
	"le stylet trace",
	"le cœur bat",
	"l'API relie",
	"Flutter cause",
	"le RAG cherche",
	"Miroir pont",
	"Parnasse pense",

	// ── Poétiques et méditatives ──
	"le silence écrit",
	"l'encre respire",
	"la page écoute",
	"le geste reste",
	"la trace voyage",
	"le vide porte",
	"l'instant s'inscrit",
	"la main hésite",
	"le souffle passe",
	"le temps s'arrête",
	"la lumière filtre",
	"le mot nait",
	"l'ombre se pose",
	"la ligne vit",
	"le pli garde",
	"l'aube écrit",
	"la source coule",
	"le chemin s'ouvre",
	"la feuille tremble",
	"le silence parle",
	"sept muses sourient",
	"calliope inspire",
	"la gratitude s'écrit",
	"chaque geste compte",
	"le présent s'écrit",
	"l'infini tient",
	"la patience trace",
	"le cœur répète",
	"la main remercie",
	"l'élève devient maître",
	"la répétition libère",
}

// ============================================================================
// Endpoints
// ============================================================================

// registerTrainingRoutes enregistre les routes du protocole guidé.
// Appelé depuis server.go.
func (s *Server) registerTrainingRoutes() {
	s.router.POST("/api/training/text/next", s.trainingTextNext)
	s.router.POST("/api/training/pair", s.trainingSubmitPair)
	s.router.GET("/api/training/status", s.trainingStatus)
	s.router.POST("/api/training/errors/update", s.trainingUpdateErrors)
	s.router.GET("/api/training/texts", s.trainingTextList)
}

// ── POST /api/training/text/next ───────────────────────────────────────────
//
// Retourne le prochain texte à recopier.
// Phase 1 : sélection aléatoire dans le corpus Parnasse.
// Phase 2+ : guidé par la distribution d'erreurs du RNN-CTC.
//
func (s *Server) trainingTextNext(c *gin.Context) {
	store := s.getOrInitTrainingStore()
	store.mu.Lock()
	defer store.mu.Unlock()

	text := selectTrainingText(store)
	sessionID := fmt.Sprintf("train-%s-%d", time.Now().Format("150405"), store.SessionID)
	store.SessionID++
	store.CurrentSessionText = text
	store.CurrentSessionID = sessionID
	_ = store.saveLocked()

	log.Printf("[Training] Prochain texte [%s] : %q", sessionID, text)

	c.JSON(200, gin.H{
		"session_id": sessionID,
		"text":       text,
		"char_count": len([]rune(text)),
	})
}

// ── GET /api/training/texts ────────────────────────────────────────────────
//
// Retourne la liste complète des textes du corpus d'entraînement.
// Utilisé par Miroir pour rafraîchir la liste des textes à écrire.
//
func (s *Server) trainingTextList(c *gin.Context) {
	dataPath := s.storage.DataPath()
	texts := loadTrainingCorpus(dataPath)
	c.JSON(200, gin.H{
		"texts":      texts,
		"count":      len(texts),
	})
}

// ── Corpus persistant ──────────────────────────────────────────────────────
//
// Le corpus d'entraînement est chargé depuis data/training_corpus.json
// (un fichier JSON liste de chaînes).
// S'il n'existe pas, le corpus intégré est utilisé.
// Ce fichier peut être mis à jour à chaud (rechargé à chaque appel).
//

var corpusCache []string
var corpusCachePath string
var corpusCacheMu sync.RWMutex

func loadTrainingCorpus(dataPath string) []string {
	corpusPath := dataPath + "/training_corpus.json"

	// Vérifier si le fichier a changé
	corpusCacheMu.RLock()
	cached := corpusCachePath == corpusPath && corpusCache != nil
	corpusCacheMu.RUnlock()

	if cached {
		corpusCacheMu.RLock()
		defer corpusCacheMu.RUnlock()
		if len(corpusCache) > 0 {
			return corpusCache
		}
	}

	// Charger depuis le fichier
	data, err := os.ReadFile(corpusPath)
	if err != nil {
		log.Printf("[Training] Pas de corpus externe (%s), utilisation corpus intégré (%d phrases)", corpusPath, len(trainingCorpus))
		return trainingCorpus
	}

	var texts []string
	if err := json.Unmarshal(data, &texts); err != nil || len(texts) < 5 {
		log.Printf("[Training] Corpus externe invalide (%s), utilisation corpus intégré", corpusPath)
		return trainingCorpus
	}

	// Mettre en cache
	corpusCacheMu.Lock()
	corpusCache = texts
	corpusCachePath = corpusPath
	corpusCacheMu.Unlock()

	log.Printf("[Training] Corpus externe chargé: %d phrases depuis %s", len(texts), corpusPath)
	return texts
}

// selectTrainingText choisit un texte dans le corpus.
// Phase 1 : pondération aléatoire uniforme (simple).
// Phase 2+ : les caractères avec plus d'erreurs augmentent le poids du texte qui les contient.
func selectTrainingText(store *TrainingStore) string {
	corpus := loadTrainingCorpus(store.filePath[:len(store.filePath)-len("/.training_store.json")])
	if len(corpus) == 0 {
		return "écris quelque chose"
	}

	// Phase 1 : aléatoire uniforme
	// (Phase 2+ : calculer un score pour chaque texte basé sur error_distribution
	//  du store, et biaiser vers les textes contenant les caractères mal reconnus)
	return corpus[rand.Intn(len(corpus))]
}

// ── POST /api/training/pair ────────────────────────────────────────────────
//
// Reçoit une paire (strokes, texte_label) depuis Miroir.
// Le texte_label doit être identique au texte affiché pendant la capture.
//
// Request:
//   {
//     "session_id": "train-…",
//     "text": "le texte qui était affiché",
//     "strokes": [ … ]  // strokes Miroir au format natif
//   }
//
func (s *Server) trainingSubmitPair(c *gin.Context) {
	var req struct {
		SessionID string          `json:"session_id" binding:"required"`
		Text      string          `json:"text"       binding:"required"`
		Strokes   json.RawMessage `json:"strokes"    binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "requête invalide : " + err.Error()})
		return
	}

	store := s.getOrInitTrainingStore()

	pair := TrainingPair{
		SessionID: req.SessionID,
		Text:      req.Text,
		Strokes:   req.Strokes,
		CreatedAt: time.Now().Format(time.RFC3339),
	}

	store.mu.Lock()
	store.Pairs = append(store.Pairs, pair)
	n := len(store.Pairs)
	store.mu.Unlock()

	_ = store.save()

	log.Printf("[Training] Paire reçue [%s] (%d caractères) — total : %d paires",
		req.SessionID, len([]rune(req.Text)), n)

	c.JSON(200, gin.H{
		"status":    "ok",
		"n_pairs":   n,
		"session":   req.SessionID,
	})
}

// ── GET /api/training/status ──────────────────────────────────────────────
//
// Statistiques du protocole guidé.
//
func (s *Server) trainingStatus(c *gin.Context) {
	store := s.getOrInitTrainingStore()
	store.mu.RLock()
	defer store.mu.RUnlock()

	// Compter les caractères uniques vus
	runeSet := make(map[rune]bool)
	totalChars := 0
	for _, p := range store.Pairs {
		for _, r := range p.Text {
			runeSet[r] = true
			totalChars++
		}
	}

	// Moyenne de caractères par paire
	avgChars := 0.0
	if len(store.Pairs) > 0 {
		avgChars = float64(totalChars) / float64(len(store.Pairs))
	}

	c.JSON(200, gin.H{
		"n_pairs":            len(store.Pairs),
		"total_chars":        totalChars,
		"unique_chars":       len(runeSet),
		"avg_chars_per_pair": fmt.Sprintf("%.1f", avgChars),
		"error_distribution": store.ErrorDistribution,
	})
}

// ── POST /api/training/errors/update ───────────────────────────────────────
//
// Met à jour la distribution d'erreurs du RNN-CTC.
// Appelé après une session d'entraînement pour orienter la sélection du prochain texte.
//
// Request:
//   {
//     "errors": { "e": 3, "ê": 5, "r": 1 }
//   }
//
func (s *Server) trainingUpdateErrors(c *gin.Context) {
	var req struct {
		Errors map[string]int `json:"errors" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "requête invalide : " + err.Error()})
		return
	}

	store := s.getOrInitTrainingStore()
	store.mu.Lock()
	for ch, count := range req.Errors {
		store.ErrorDistribution[ch] += count
	}
	store.mu.Unlock()
	_ = store.save()

	log.Printf("[Training] Erreurs mises à jour : %d caractères", len(req.Errors))

	c.JSON(200, gin.H{
		"status":            "ok",
		"error_distribution": store.ErrorDistribution,
	})
}

// ── Export pour les scripts d'entraînement ─────────────────────────────────

// ExportTrainingData exporte toutes les paires accumulées au format JSON lines.
// Utilisé par le script d'entraînement RNN-CTC.
func (ts *TrainingStore) ExportTrainingData() ([]byte, error) {
	ts.mu.RLock()
	defer ts.mu.RUnlock()

	var lines []string
	for _, p := range ts.Pairs {
		entry := fmt.Sprintf(`{"text":%q,"strokes":%s}`, p.Text, string(p.Strokes))
		lines = append(lines, entry)
	}

	result := ""
	for _, l := range lines {
		result += l + "\n"
	}
	return []byte(result), nil
}

func init() {
	rand.Seed(time.Now().UnixNano())
}
