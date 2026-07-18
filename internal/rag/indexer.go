package rag

import (
	"bufio"
	"fmt"
	"hash/fnv"
	"log"
	"math"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// IndexJob : demande d'indexation d'une note
type IndexJob struct {
	NoteID       string
	LibraryID    string
	EtagereID    string
	BlocID       string
	Title        string    // O2 — titre de la note pour le contexte agent
	EtagereTitle string    // O4b — titre étagère pour prefix contextuel
	BlocTitle    string    // O4b — titre bloc pour prefix contextuel
	Content      string
	UpdatedAt    time.Time
	Delete       bool
	// Tags pré-calculés (optionnel) — si vides, TagNote() est appelé si le tagger est actif
	Tags         []string
	// SemanticDesc : description sémantique générée par LLM (Claude/Haiku).
	// Produite une fois à l'indexation, préfixée au chunk avant embedding Nomic.
	// Crée des ponts sémantiques que Nomic ne peut pas faire émerger seul depuis le texte brut.
	// Source : Note.Metadata["semantic_desc"] — stockée dans la note, persistante.
	SemanticDesc string
	// SourcePath : chemin du fichier d'origine (rempli par le scanner).
	// Permet de filtrer/purger les vecteurs par dossier surveillé.
	SourcePath string
}

// Indexer : pipeline 2 étages — tag (1 goroutine) → embed (N goroutines)
//
// Architecture :
//   Submit(job) ──► tagQueue ──► [1 tagger goroutine] ──► embedQueue ──► [N embed workers] ──► Index
//
// Pourquoi ce découplage ?
//   - Tagger (Qwen) : 1 seul appel LLM à la fois → pas de contention GPU, flux régulier
//   - Embedder (nomic) : N appels parallèles → rapide, supporte la parallélisation
//   - Sans pipeline : N workers appellent le tagger simultanément → burst (N jobs finissent ensemble)
//   - Avec pipeline : flux continu, le tagger est le régulateur, l'embedder absorbe en parallèle
//
// RAG_TAGGER_WORKERS : nombre de goroutines tagger (défaut: 1, recommandé: 1 par GPU)
// RAG_EMBED_WORKERS  : nombre de goroutines embed  (défaut: numCPU)
type Indexer struct {
	embedder    *Embedder
	index       *Index
	tagQueue    chan IndexJob // entrée : jobs bruts
	embedQueue  chan IndexJob // intermédiaire : jobs taguées
	done        chan struct{}
	wg          sync.WaitGroup
	numTaggers  int
	numEmbeds   int
	mu          sync.Mutex
	processed   atomic.Int64
	chunkLambda float64       // λ pour le chunking émergent (similarité Jaccard)
	chunkWindow int           // taille de fenêtre en mots
	chunkOverlap int          // chevauchement entre chunks
	chunkSimilarity string    // "jaccard" ou "cosine"
}

func NewIndexer(embedder *Embedder, index *Index, bufferSize int) *Indexer {
	if bufferSize <= 0 {
		bufferSize = 512
	}

	numTaggers := 1 // 1 seul appel tagger à la fois par défaut
	if v := os.Getenv("RAG_TAGGER_WORKERS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			numTaggers = n
		}
	}

	numEmbeds := 4 // fixé à 4 pour réduire la mémoire pendant l'indexation
	if v := os.Getenv("RAG_EMBED_WORKERS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			numEmbeds = n
		}
	}

	if TaggerEnabled() {
		log.Printf("[RAG] Indexer pipeline: %d tagger(s) → %d embedder(s) (CPU: %d)", numTaggers, numEmbeds, runtime.NumCPU())
	} else {
		log.Printf("[RAG] Indexer initialisé avec %d workers (tagger désactivé)", numEmbeds)
	}

	// Paramètres de chunking émergent
	chunkLambda := 0.0 // désactivé par défaut
	if v := os.Getenv("RAG_CHUNK_LAMBDA"); v != "" {
		log.Printf("[RAG] RAG_CHUNK_LAMBDA env='%s'", v)
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			chunkLambda = f
		} else {
			log.Printf("[RAG] Erreur parsing lambda: %v", err)
		}
	}
	chunkWindow := 100
	if v := os.Getenv("RAG_CHUNK_WINDOW"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			chunkWindow = n
		}
	}
	chunkOverlap := 50
	if v := os.Getenv("RAG_CHUNK_OVERLAP"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			chunkOverlap = n
		}
	}
	chunkSimilarity := "jaccard"
	if v := os.Getenv("RAG_CHUNK_SIMILARITY"); v != "" {
		if v == "jaccard" || v == "cosine" {
			chunkSimilarity = v
		} else {
			log.Printf("[RAG] RAG_CHUNK_SIMILARITY invalide: '%s', utilise 'jaccard' ou 'cosine'", v)
		}
	}
	if chunkLambda > 0 {
		log.Printf("[RAG] Chunking émergent actif (λ=%.2f, fenêtre=%d, overlap=%d, similarité=%s)", chunkLambda, chunkWindow, chunkOverlap, chunkSimilarity)
	} else {
		log.Printf("[RAG] Chunking émergent désactivé (λ=%.2f)", chunkLambda)
	}

	return &Indexer{
		embedder:    embedder,
		index:       index,
		tagQueue:    make(chan IndexJob, bufferSize),
		embedQueue:  make(chan IndexJob, bufferSize),
		done:        make(chan struct{}),
		numTaggers:  numTaggers,
		numEmbeds:   numEmbeds,
		chunkLambda: chunkLambda,
		chunkWindow: chunkWindow,
		chunkOverlap: chunkOverlap,
		chunkSimilarity: chunkSimilarity,
	}
}

func (ix *Indexer) Start() {
	// Étage 1 — Tagger(s) : reçoivent les jobs bruts, ajoutent les tags, transmettent
	for i := 0; i < ix.numTaggers; i++ {
		ix.wg.Add(1)
		go ix.taggerWorker(i)
	}
	// Étage 2 — Embedder(s) : reçoivent les jobs taguées, embedent, insèrent dans l'index
	for i := 0; i < ix.numEmbeds; i++ {
		ix.wg.Add(1)
		go ix.embedWorker(i)
	}
	go ix.persister()
}

func (ix *Indexer) Stop() {
	close(ix.done)
	ix.wg.Wait()
	ix.index.Persist()
}

// Submit envoie un job dans le pipeline.
// - Appel normal (note modifiée) : non-bloquant, drop si buffer plein (acceptable)
// - Reindex : utilise SubmitBlocking pour garantir que toutes les notes passent
func (ix *Indexer) Submit(job IndexJob) {
	select {
	case ix.tagQueue <- job:
	default:
		log.Printf("[RAG] buffer plein, job %s ignoré", job.NoteID)
	}
}

// SubmitBlocking attend que le buffer ait de la place — utilisé par reindexAll.
// Garantit qu'aucune note n'est perdue même quand le tagger est lent.
func (ix *Indexer) SubmitBlocking(job IndexJob) {
	select {
	case ix.tagQueue <- job:
	case <-ix.done:
	}
}

// taggerWorker — étage 1 : tag les jobs et les passe à l'embedQueue.
// Si le tagger est désactivé ou que la note est vide, transmet directement.
func (ix *Indexer) taggerWorker(id int) {
	defer ix.wg.Done()
	for {
		select {
		case <-ix.done:
			return
		case job, ok := <-ix.tagQueue:
			if !ok {
				return
			}
			if job.Delete {
				// Suppression : pas de tagging nécessaire, traiter directement
				ix.mu.Lock()
				ix.index.Delete(job.NoteID)
				ix.mu.Unlock()
				n := ix.processed.Add(1)
				if n%100 == 0 {
					log.Printf("[RAG] %d notes indexées...", n)
				}
				continue
			}
			// Tagging — 1 appel LLM à la fois (régulation naturelle par la goroutine unique)
			if len(job.Tags) == 0 && TaggerEnabled() {
				job.Tags = TagNote(job.Title, job.Content)
				if len(job.Tags) > 0 {
					log.Printf("[RAG/tagger] %s → %v", job.Title, job.Tags)
				}
			}
			// Transmettre à l'embedQueue (non-bloquant avec fallback log)
			select {
			case ix.embedQueue <- job:
			case <-ix.done:
				return
			}
		}
	}
}

// embedWorker — étage 2 : embed + upsert dans l'index.
func (ix *Indexer) embedWorker(id int) {
	defer ix.wg.Done()
	for {
		select {
		case <-ix.done:
			return
		case job, ok := <-ix.embedQueue:
			if !ok {
				return
			}
			ix.processJob(job)
			n := ix.processed.Add(1)
			if n%100 == 0 {
				log.Printf("[RAG] %d notes indexées...", n)
			}
		}
	}
}

func (ix *Indexer) persister() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ix.done:
			return
		case <-ticker.C:
			ix.index.Persist()
		}
	}
}

// processJob : O4 — sliding window chunking (300 mots, overlap 100)
// O4b — prefix contextuel : le vecteur encode l'adresse + le contenu
// Tags — injectés dans le prefix par le taggerWorker en amont (job.Tags déjà rempli)
// Le chunk affiché à l'agent reste brut (pas de pollution du texte)
// contentHash calcule un hash FNV32 du contenu + titre + tags.
// Rapide, collision rare pour ce cas d'usage.
func contentHash(title, content string, tags []string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(title))
	h.Write([]byte(content))
	for _, t := range tags {
		h.Write([]byte(t))
	}
	return h.Sum32()
}

func (ix *Indexer) processJob(job IndexJob) {
	// ── Vérification du hash — skip si déjà indexé avec ce contenu ─────────
	hash := contentHash(job.Title, job.Content, job.Tags)
	if ix.index.HasValidVector(job.NoteID, hash) {
		// Vecteurs déjà à jour — rien à faire
		return
	}

	words := strings.Fields(job.Content)
	var chunks []string
	method := ""
	if ix.chunkLambda > 0 && len(words) > 512 {
		// Chunking émergent basé sur la similarité Jaccard ou cosinus
		chunks = ix.emergentChunk(job.Content, ix.chunkWindow, ix.chunkOverlap, ix.chunkLambda)
		method = fmt.Sprintf("émergent (λ=%.2f, fenêtre=%d)", ix.chunkLambda, ix.chunkWindow)
	} else {
		// Chunking fixe classique (300 mots, overlap 100)
		chunks = chunkTexts(job.Content, 300, 100)
		method = "fixe (300 mots, overlap 100)"
	}
	if len(chunks) == 0 {
		return
	}
	log.Printf("[RAG] %s → %d chunks (%s)", job.NoteID, len(chunks), method)

	tags := job.Tags // déjà rempli par taggerWorker

	// Supprimer les anciens chunks avant d'insérer les nouveaux
	ix.mu.Lock()
	ix.index.Delete(job.NoteID)
	ix.mu.Unlock()

	// Prefix contextuel — encode hiérarchie + tags sémantiques dans le vecteur
	// Structure : [Étagère: X] [Bloc: Y] [Note: Z] [tags: a, b, c] contenu...
	prefix := contextPrefix(job.EtagereTitle, job.BlocTitle, job.Title, tags)

	// Enrichissement sémantique LLM — préfixé si disponible.
	// La description est produite par Claude (même espace mental que le consommateur),
	// créant des ponts sémantiques que Nomic ne peut pas faire émerger depuis le texte brut.
	// Ex : un chunk de code Go devient sémantiquement proche de "note fantôme ancrage hiérarchique"
	// même sans que ces mots apparaissent dans le code.
	semanticPrefix := ""
	if job.SemanticDesc != "" {
		semanticPrefix = "[Sens: " + job.SemanticDesc + "]\n"
	}

	for i, chunk := range chunks {
		// On embedde semanticPrefix + prefix + chunk mais on stocke chunk seul (affichage propre)
		toEmbed := semanticPrefix + prefix + chunk
		vec, err := ix.embedder.Embed(toEmbed)
		if err != nil {
			log.Printf("[RAG] embed %s chunk %d: %v", job.NoteID, i, err)
			return
		}
		// Pour BM25, on ajoute le titre du bloc puis le titre de la note au premier chunk
		// pour permettre la recherche sur la hiérarchie complète
		chunkForBM25 := chunk
		if i == 0 {
			prefix := ""
			if job.BlocTitle != "" {
				prefix = job.BlocTitle + " "
			}
			if job.Title != "" {
				prefix += job.Title + " "
			}
			if prefix != "" {
				chunkForBM25 = prefix + chunk
			}
		}
		ix.mu.Lock()
		ix.index.Upsert(NoteVector{
			NoteID:      job.NoteID,
			LibraryID:   job.LibraryID,
			EtagereID:   job.EtagereID,
			BlocID:      job.BlocID,
			Title:       job.Title,
			Tags:        tags,
			ChunkIndex:  i,
			UpdatedAt:   job.UpdatedAt,
			Chunk:       chunkForBM25,
			Vector:      vec,
			ContentHash: hash,
			SourcePath:  job.SourcePath,
		})
		ix.mu.Unlock()
	}
}

// contextPrefix construit le préfixe hiérarchique injecté avant embedding (O4b + tagger)
// Ex: "[Étagère: Le parnasse] [Bloc: Parnasse Dev] [Note: Synthèse] [tags: fable, poésie] "
// Le vecteur encode : situation hiérarchique + sémantique + contenu
func contextPrefix(etagereTitle, blocTitle, noteTitle string, tags []string) string {
	var sb strings.Builder
	if etagereTitle != "" {
		sb.WriteString("[Étagère: " + etagereTitle + "] ")
	}
	if blocTitle != "" {
		sb.WriteString("[Bloc: " + blocTitle + "] ")
	}
	if noteTitle != "" {
		sb.WriteString("[Note: " + noteTitle + "] ")
	}
	if len(tags) > 0 {
		sb.WriteString(tagsPrefix(tags))
	}
	return sb.String()
}

// chunkTexts : découpe un texte en chunks avec overlap (O4)
// size = mots par chunk, overlap = mots partagés entre chunks consécutifs
func chunkTexts(content string, size, overlap int) []string {
	scanner := bufio.NewScanner(strings.NewReader(content))
	scanner.Split(bufio.ScanWords)
	var words []string
	for scanner.Scan() {
		words = append(words, scanner.Text())
	}
	if len(words) == 0 {
		return nil
	}
	// Note courte (≤ size mots) → un seul chunk
	if len(words) <= size {
		return []string{strings.Join(words, " ")}
	}
	var chunks []string
	step := size - overlap
	if step < 1 {
		step = 1
	}
	for start := 0; start < len(words); start += step {
		end := start + size
		if end > len(words) {
			end = len(words)
		}
		chunks = append(chunks, strings.Join(words[start:end], " "))
		if end == len(words) {
			break
		}
	}
	return chunks
}

// emergentChunk découpe un texte en chunks basés sur la similarité sémantique locale.
// Utilise la similarité Jaccard entre fenêtres adjacentes de taille `window` mots.
// Si la similarité entre fenêtres i et i+1 est inférieure à `lambda`, une coupure est insérée.
// Les fenêtres entre coupures sont regroupées en chunks.
// `overlap` définit le chevauchement entre chunks consécutifs (en mots).
func (ix *Indexer) emergentChunk(content string, window, overlap int, lambda float64) []string {
	if window <= 0 {
		window = 100
	}
	if overlap < 0 {
		overlap = 50
	}
	if lambda <= 0 {
		lambda = 0.1
	}

	// Tokeniser en mots
	words := strings.Fields(content)
	if len(words) == 0 {
		return nil
	}
	if len(words) <= window {
		return []string{strings.Join(words, " ")}
	}

	// Découper en fenêtres sans chevauchement
	var windows [][]string
	for start := 0; start < len(words); start += window {
		end := start + window
		if end > len(words) {
			end = len(words)
		}
		windows = append(windows, words[start:end])
	}

	// Détecter les coupures obligatoires dues à la ponctuation forte
	punctuationCut := make(map[int]bool)
	for i := 0; i < len(windows); i++ {
		windowText := strings.Join(windows[i], " ")
		// Vérifier la ponctuation forte : . ! ? : ; et alinéas (lignes vides)
		if strings.ContainsAny(windowText, ".!?:;") {
			// Couper après cette fenêtre (avant la suivante)
			punctuationCut[i+1] = true
		}
		// Vérifier les alinéas (deux retours à la ligne consécutifs)
		if strings.Contains(windowText, "\n\n") {
			punctuationCut[i+1] = true
		}
	}

	// Calculer les similarités entre fenêtres adjacentes
	cuts := []int{0} // positions de coupure (indices de fenêtre)
	for i := 0; i < len(windows)-1; i++ {
		var sim float64
		if ix.chunkSimilarity == "cosine" {
			// Similarité cosinus : embed chaque fenêtre
			vecA, errA := ix.embedder.Embed(strings.Join(windows[i], " "))
			vecB, errB := ix.embedder.Embed(strings.Join(windows[i+1], " "))
			if errA != nil || errB != nil {
				log.Printf("[RAG] erreur embedding fenêtre %d/%d: %v %v", i, i+1, errA, errB)
				sim = 0.0
			} else {
				sim = cosineSimilarity(vecA, vecB)
			}
		} else {
			// Par défaut Jaccard
			sim = jaccardSimilarity(windows[i], windows[i+1])
		}
		if sim < lambda {
			cuts = append(cuts, i+1)
		}
	}
	// Ajouter les coupures de ponctuation (en évitant les doublons)
	cutSet := make(map[int]bool)
	for _, c := range cuts {
		cutSet[c] = true
	}
	for pc := range punctuationCut {
		if pc > 0 && pc < len(windows) { // ne pas ajouter 0 ni len(windows) (déjà présent)
			cutSet[pc] = true
		}
	}
	// Reconstruire la liste triée
	cuts = make([]int, 0, len(cutSet))
	for c := range cutSet {
		cuts = append(cuts, c)
	}
	sort.Ints(cuts)
	// Ajouter la fin si elle n'est pas déjà présente
	if len(cuts) == 0 || cuts[len(cuts)-1] != len(windows) {
		cuts = append(cuts, len(windows))
	}

	log.Printf("[RAG] emergentChunk: %d fenêtres, %d coupures (lambda=%.2f, similarité=%s) dont %d ponctuation",
		len(windows), len(cuts)-2, lambda, ix.chunkSimilarity, len(punctuationCut))

	// Regrouper les fenêtres entre coupures
	var chunks []string
	for ci := 0; ci < len(cuts)-1; ci++ {
		startIdx := cuts[ci]
		endIdx := cuts[ci+1]
		var chunkWords []string
		for w := startIdx; w < endIdx; w++ {
			chunkWords = append(chunkWords, windows[w]...)
		}
		if len(chunkWords) > 0 {
			chunks = append(chunks, strings.Join(chunkWords, " "))
		}
	}

	// Appliquer l'overlap entre chunks consécutifs si demandé
	if overlap > 0 && len(chunks) > 1 {
		var overlapped []string
		for i := 0; i < len(chunks); i++ {
			if i == 0 {
				overlapped = append(overlapped, chunks[i])
				continue
			}
			// Prendre les `overlap` derniers mots du chunk précédent et les ajouter au début du chunk courant
			prevWords := strings.Fields(chunks[i-1])
			curWords := strings.Fields(chunks[i])
			if len(prevWords) > overlap {
				overlapStart := len(prevWords) - overlap
				prevOverlap := prevWords[overlapStart:]
				curWords = append(prevOverlap, curWords...)
			}
			overlapped = append(overlapped, strings.Join(curWords, " "))
		}
		chunks = overlapped
	}
	return chunks
}

// jaccardSimilarity calcule la similarité Jaccard entre deux listes de mots.
func jaccardSimilarity(a, b []string) float64 {
	setA := make(map[string]bool)
	for _, w := range a {
		setA[w] = true
	}
	setB := make(map[string]bool)
	for _, w := range b {
		setB[w] = true
	}
	intersection := 0
	for w := range setA {
		if setB[w] {
			intersection++
		}
	}
	union := len(setA) + len(setB) - intersection
	if union == 0 {
		return 0.0
	}
	return float64(intersection) / float64(union)
}

// cosineSimilarity calcule la similarité cosinus entre deux vecteurs.
func cosineSimilarity(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0.0
	}
	var dot, normA, normB float64
	for i := 0; i < len(a); i++ {
		fa := float64(a[i])
		fb := float64(b[i])
		dot += fa * fb
		normA += fa * fa
		normB += fb * fb
	}
	if normA == 0 || normB == 0 {
		return 0.0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

func (ix *Indexer) Embedder() *Embedder { return ix.embedder }
func (ix *Indexer) Index() *Index       { return ix.index }

func (ix *Indexer) EmbedWorkers() int   { return ix.numEmbeds }
func (ix *Indexer) TaggerWorkers() int  { return ix.numTaggers }

// IndexerStats expose les métriques de l'indexer
type IndexerStats struct {
	Submitted      int64
	Processed      int64
	Dropped        int64
	ErrorCount     int64
	BufferUsage    int
	BufferCapacity int
	LastPersist    time.Time
	EmbedWorkers   int
	TaggerWorkers  int
}

func (ix *Indexer) GetStats() IndexerStats {
	return IndexerStats{
		Processed:      ix.processed.Load(),
		BufferUsage:    len(ix.tagQueue),
		BufferCapacity: cap(ix.tagQueue),
		EmbedWorkers:   ix.numEmbeds,
		TaggerWorkers:  ix.numTaggers,
	}
}
