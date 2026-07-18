package rag

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// mmrLambda : balance pertinence/diversité (0.7 = légèrement biaisé pertinence)
// Configurable via RAG_MMR_LAMBDA (0.0–1.0, défaut 0.7)
var mmrLambda = func() float32 {
	if v := os.Getenv("RAG_MMR_LAMBDA"); v != "" {
		if f, err := strconv.ParseFloat(v, 32); err == nil && f >= 0 && f <= 1 {
			return float32(f)
		}
	}
	return 0.7
}()

// cohesionGamma : bonus de cohésion locale entre chunks d'une même note
// Configurable via RAG_COHESION_GAMMA (0.0–0.5, défaut 0.05)
var cohesionGamma = func() float32 {
	if v := os.Getenv("RAG_COHESION_GAMMA"); v != "" {
		if f, err := strconv.ParseFloat(v, 32); err == nil && f >= 0 && f <= 0.5 {
			return float32(f)
		}
	}
	return 0.05
}()

// punctuationMagnifier : facteur d'amplification pour l'opérateur ! (loupe)
// Configurable via RAG_PUNCTUATION_MAGNIFIER (défaut 1.2)
var punctuationMagnifier = func() float32 {
	if v := os.Getenv("RAG_PUNCTUATION_MAGNIFIER"); v != "" {
		if f, err := strconv.ParseFloat(v, 32); err == nil && f > 1 {
			return float32(f)
		}
	}
	return 1.2
}()

// punctuationAttenuator : facteur d'atténuation pour l'opérateur ? (atténuateur)
// Configurable via RAG_PUNCTUATION_ATTENUATOR (défaut 0.8)
var punctuationAttenuator = func() float32 {
	if v := os.Getenv("RAG_PUNCTUATION_ATTENUATOR"); v != "" {
		if f, err := strconv.ParseFloat(v, 32); err == nil && f < 1 && f > 0 {
			return float32(f)
		}
	}
	return 0.8
}()

// parsePunctuationOperators extrait les opérateurs ! et ? suffixés aux termes.
// Retourne la requête nettoyée (sans opérateurs) et une map terme->opérateur ("!" ou "?").
// Exemple : "casanier! forêt?" → cleaned="casanier forêt", map{"casanier":"!", "forêt":"?"}
func parsePunctuationOperators(queryText string) (cleaned string, modifiers map[string]string) {
	modifiers = make(map[string]string)
	fields := strings.Fields(queryText)
	cleanedFields := make([]string, 0, len(fields))
	for _, f := range fields {
		if strings.HasSuffix(f, "!") {
			term := strings.TrimSuffix(f, "!")
			if term != "" {
				modifiers[term] = "!"
				cleanedFields = append(cleanedFields, term)
			}
		} else if strings.HasSuffix(f, "?") {
			term := strings.TrimSuffix(f, "?")
			if term != "" {
				modifiers[term] = "?"
				cleanedFields = append(cleanedFields, term)
			}
		} else {
			cleanedFields = append(cleanedFields, f)
		}
	}
	cleaned = strings.Join(cleanedFields, " ")
	return cleaned, modifiers
}

const minSemanticScore = float32(0.1)

// RRF constant k (standard = 60)
const rrfK = 60

// --- Query Cache ---

const cacheTTL = 5 * time.Minute
const cacheMaxEntries = 1000

type cacheEntry struct {
	results   []SearchResult
	expiresAt time.Time
}

type queryCache struct {
	mu      sync.Mutex
	entries map[string]cacheEntry
}

func newQueryCache() *queryCache {
	qc := &queryCache{entries: make(map[string]cacheEntry)}
	go qc.evictLoop()
	return qc
}

func cacheKey(query string, topK int, libID, etID string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%d|%s|%s", query, topK, libID, etID)
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (qc *queryCache) get(k string) ([]SearchResult, bool) {
	qc.mu.Lock()
	defer qc.mu.Unlock()
	e, ok := qc.entries[k]
	if !ok || time.Now().After(e.expiresAt) {
		return nil, false
	}
	return e.results, true
}

func (qc *queryCache) set(k string, results []SearchResult) {
	qc.mu.Lock()
	defer qc.mu.Unlock()
	// Éviction du plus ancien si le cache dépasse la limite
	if len(qc.entries) >= cacheMaxEntries {
		var oldestKey string
		var oldest time.Time
		for k, e := range qc.entries {
			if oldestKey == "" || e.expiresAt.Before(oldest) {
				oldestKey = k
				oldest = e.expiresAt
			}
		}
		delete(qc.entries, oldestKey)
	}
	qc.entries[k] = cacheEntry{results: results, expiresAt: time.Now().Add(cacheTTL)}
}

func (qc *queryCache) invalidate() {
	qc.mu.Lock()
	defer qc.mu.Unlock()
	qc.entries = make(map[string]cacheEntry)
}

func (qc *queryCache) evictLoop() {
	ticker := time.NewTicker(cacheTTL)
	for range ticker.C {
		qc.mu.Lock()
		now := time.Now()
		for k, e := range qc.entries {
			if now.After(e.expiresAt) {
				delete(qc.entries, k)
			}
		}
		qc.mu.Unlock()
	}
}

// --- Index ---

type NoteVector struct {
	NoteID         string    `json:"note_id"`
	LibraryID      string    `json:"library_id"`
	EtagereID      string    `json:"etagere_id"`
	BlocID         string    `json:"bloc_id"`
	Title          string    `json:"title"`           // O2 — titre de la note
	Tags           []string  `json:"tags,omitempty"`  // tagger sémantique inclusif
	ChunkIndex     int       `json:"chunk_index"`     // O4 — index du chunk (0, 1, 2...)
	HierarchyDepth int       `json:"hierarchy_depth"`
	UpdatedAt      time.Time `json:"updated_at"`
	Chunk          string    `json:"chunk"`
	Vector         Embedding `json:"-"`  // exclu du JSON — déjà dans .bin (half-precision mmap)
	// ContentHash — FNV32 du contenu + titre + tags au moment de l'embedding.
	// Permet de détecter si une note a changé sans re-embedder.
	// Vide sur les anciens vecteurs → force un re-embed unique au premier démarrage.
	ContentHash    uint32    `json:"content_hash,omitempty"`
	Density       float32   `json:"density,omitempty"`
	// SourcePath : chemin du fichier d'origine (rempli par le scanner).
	// Permet de filtrer/purger les vecteurs par dossier surveillé.
	SourcePath    string    `json:"source_path,omitempty"`
}

type SearchResult struct {
	NoteVector
	Score      float32 `json:"score"`
	ScoreSem   float32 `json:"score_semantic"`
	ScoreBM25  float32 `json:"score_bm25"`
	ScoreHier  float32 `json:"score_hierarchy"`
	ScoreFresh float32 `json:"score_freshness"`
	FromCache  bool    `json:"from_cache"`
}

// Index vectoriel + BM25 en mémoire — thread-safe
type Index struct {
	mu      sync.RWMutex
	vectors []NoteVector
	bm25    *BM25Index
	path    string
	cache   *queryCache
	vstore  *VectorStore // mmap'd vectors, invisible to GC
}

func NewIndex(cachePath string) *Index {
	idx := &Index{
		path:  cachePath,
		bm25:  NewBM25Index(),
		cache: newQueryCache(),
	}
	idx.load()
	idx.initVectorStore()
	// Sauvegarde immédiate du format nettoyé (sans Vector, tags respectés)
	// Le fichier existant contient encore l'ancien format avec les vecteurs float32
	// en JSON — on réécrit proprement dès le premier démarrage.
	if err := idx.Persist(); err != nil {
		log.Printf("[RAG] WARN: persist post-init: %v", err)
	}
	return idx
}

// Upsert ajoute ou met à jour un vecteur — clé composite (NoteID, ChunkIndex)
func (idx *Index) Upsert(nv NoteVector) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.cache.invalidate()
	for i, v := range idx.vectors {
		if v.NoteID == nv.NoteID && v.ChunkIndex == nv.ChunkIndex {
			idx.vectors[i] = nv
			idx.bm25.Upsert(i, nv.NoteID+":"+itoa(nv.ChunkIndex), nv.Chunk)
			// Sync to vstore if available
			if idx.vstore != nil && i < idx.vstore.Count() && len(nv.Vector) >= vectorDim {
				idx.vstore.Set(i, nv.Vector)        // float32 → half-precision
				idx.vectors[i].Vector = idx.vstore.VecFloat32(i) // retour float32 depuis half
			}
			return
		}
	}
	pos := len(idx.vectors)
	if idx.vstore != nil && pos >= idx.vstore.Count() {
		// Vstore was pre-allocated with headroom; if we exceed it,
		// just write in-memory (vector will be on heap for new entries).
		// This is rare — most Upserts update existing entries.
		log.Printf("[RAG] Vector store capacity exhausted at %d/%d. New vector in-memory.", pos, idx.vstore.Count())
	}
	idx.vectors = append(idx.vectors, nv)
	idx.bm25.Upsert(pos, nv.NoteID+":"+itoa(nv.ChunkIndex), nv.Chunk)
	// New vector still references its heap-allocated backing array.
	// This is fine — it's one vector, not 86k.
}

// Delete supprime TOUS les chunks d'une note (O4)
// Note: vstore entries remain (holes in the binary file) — harmless.
// A future compaction pass can rebuild the binary file.
func (idx *Index) Delete(noteID string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.cache.invalidate()
	filtered := idx.vectors[:0]
	for _, v := range idx.vectors {
		if v.NoteID != noteID {
			filtered = append(filtered, v)
		}
	}
	idx.vectors = filtered
}

// PurgeByPrefix supprime tous les vecteurs dont le SourcePath
// commence par l'un des prefixes donnés (ou TOUS les vecteurs si prefixes est vide).
// Retourne le nombre de vecteurs supprimés.
// Utilisé quand un dossier est retiré du scanner.
func (idx *Index) PurgeByPrefix(prefixes ...string) int {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.cache.invalidate()
	if len(prefixes) == 0 {
		n := len(idx.vectors)
		idx.vectors = idx.vectors[:0]
		return n
	}
	filtered := idx.vectors[:0]
	removed := 0
	for _, v := range idx.vectors {
		keep := true
		for _, prefix := range prefixes {
			if strings.HasPrefix(v.SourcePath, prefix) {
				keep = false
				removed++
				break
			}
		}
		if keep {
			filtered = append(filtered, v)
		}
	}
	idx.vectors = filtered
	return removed
}

// CountBySource compte les vecteurs avec/sans SourcePath
func (idx *Index) CountWithSourcePath() (withSource int, withoutSource int) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, v := range idx.vectors {
		if v.SourcePath != "" {
			withSource++
		}
	}
	withoutSource = len(idx.vectors) - withSource
	return
}

// CountFiles compte les fichiers uniques (noteIDs distincts) dont SourcePath != "".
func (idx *Index) CountFiles() int {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	seen := make(map[string]struct{})
	for _, v := range idx.vectors {
		if v.SourcePath != "" && v.NoteID != "" {
			seen[v.NoteID] = struct{}{}
		}
	}
	return len(seen)
}
func (idx *Index) CountByPrefix(prefix string) int {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	n := 0
	for _, v := range idx.vectors {
		if strings.HasPrefix(v.SourcePath, prefix) {
			n++
		}
	}
	return n
}

// PurgeOrphans supprime les vecteurs dont le SourcePath ne correspond
// à AUCUN des dossiers actifs. Si activeDirs est vide, rien n'est supprimé.
func (idx *Index) PurgeOrphans(activeDirs []string) int {
	if len(activeDirs) == 0 {
		return 0
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.cache.invalidate()
	filtered := idx.vectors[:0]
	removed := 0
	for _, v := range idx.vectors {
		orphan := true
		if v.SourcePath != "" {
			for _, dir := range activeDirs {
				normalizedDir := strings.ReplaceAll(dir, "\\", "/")
				normalizedPath := strings.ReplaceAll(v.SourcePath, "\\", "/")
				if strings.HasPrefix(normalizedPath, normalizedDir) {
					orphan = false
					break
				}
			}
		} else {
			// Vecteurs sans SourcePath (importés avant la correction) — on les garde
			orphan = false
		}
		if orphan {
			removed++
		} else {
			filtered = append(filtered, v)
		}
	}
	idx.vectors = filtered
	return removed
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	b := make([]byte, 0, 4)
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// SearchByText : cache-first — évite de re-embedder la même query
// gravityLerp interpole linéairement a→b selon gravity [0,1].
// gravity=0.0 → conceptuel/poésie (résonance large)
// gravity=1.0 → opérationnel/précision (correspondance exacte)
func gravityLerp(a, b, gravity float32) float32 {
	if gravity < 0 {
		gravity = 0
	}
	if gravity > 1 {
		gravity = 1
	}
	return a + (b-a)*gravity
}

func (idx *Index) SearchByText(queryText string, embedder *Embedder, topK int, contextLibraryID, contextEtagereID string) ([]SearchResult, error) {
	return idx.SearchByTextGravity(queryText, embedder, topK, contextLibraryID, contextEtagereID, 0.5)
}

// SearchByTextGravity : SearchByText avec paramètre d'intention gravity [0.0→1.0].
// 0.0 = résonance conceptuelle (poésie) — seuils bas, hier_weight faible
// 1.0 = précision opérationnelle (dev)  — seuils hauts, hier_weight fort
// SearchKeyword : pure BM25 — aucune dépendance à l'embedder, appel instantané
func (idx *Index) SearchKeyword(query string, topK int) ([]SearchResult, error) {
	results := idx.bm25.Score(query, topK)
	if len(results) == 0 {
		return nil, nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make([]SearchResult, 0, len(results))
	for _, r := range results {
		if r.DocIdx >= 0 && r.DocIdx < len(idx.vectors) {
			nv := idx.vectors[r.DocIdx]
			out = append(out, SearchResult{
				NoteVector: nv,
				Score:      float32(r.Score),
			})
		}
	}
	return out, nil
}

func (idx *Index) SearchByTextGravity(queryText string, embedder *Embedder, topK int, contextLibraryID, contextEtagereID string, gravity float32) ([]SearchResult, error) {
	// La clé de cache inclut gravity — gravity=0.0 et gravity=1.0 produisent des résultats distincts
	k := func() string {
		h := sha256.New()
		fmt.Fprintf(h, "%s|%d|%s|%s|%.2f", queryText, topK, contextLibraryID, contextEtagereID, gravity)
		return fmt.Sprintf("%x", h.Sum(nil))
	}()
	if cached, ok := idx.cache.get(k); ok {
		out := make([]SearchResult, len(cached))
		copy(out, cached)
		for i := range out {
			out[i].FromCache = true
		}
		return out, nil
	}

	vec, err := embedder.EmbedQuery(queryText)
	if err != nil {
		return nil, err
	}
	// Chercher plus de candidats que topK pour que MMR ait de la matière
	candidates := idx.searchRRFGravity(vec, queryText, topK*3, contextLibraryID, contextEtagereID, gravity)
	results := applyMMR(candidates, topK, mmrLambda)
	idx.cache.set(k, results)
	return results, nil
}

func (idx *Index) Search(query Embedding, topK int, contextLibraryID, contextEtagereID string) []SearchResult {
	return idx.searchRRF(query, "", topK, contextLibraryID, contextEtagereID)
}

// SearchScoped applique un filtre de scope strict avant le ranking.
// C'est le point d'entrée principal pour les requêtes depuis la fenêtre Geppetto.
func (idx *Index) SearchScoped(query Embedding, queryText string, topK int, scope ScopeFilter, gravity float32) []SearchResult {
	return idx.searchRRFScoped(query, queryText, topK, scope.LibraryID, scope.EtagereID, scope, gravity)
}

// searchRRF : compat — appelle searchRRFGravity avec gravity=0.5 (hybride)
func (idx *Index) searchRRF(query Embedding, queryText string, topK int, contextLibraryID, contextEtagereID string) []SearchResult {
	return idx.searchRRFGravity(query, queryText, topK, contextLibraryID, contextEtagereID, 0.5)
}

// searchRRFGravity : fusion pondérée sémantique + BM25, poids pilotés par gravity.
//
// gravity=0.0 (poésie/résonance) :
//   alphaSem=0.92, alphaBM25=0.08, hierWeight=0.04, freshWeight=0.02
//   → connexions larges, la hiérarchie pèse peu, tout peut résonner
//
// gravity=1.0 (dev/précision) :
//   alphaSem=0.80, alphaBM25=0.20, hierWeight=0.18, freshWeight=0.05
//   → BM25 plus fort (exact match), hiérarchie pertinente, fraîcheur compte
//
// Benchmark NFCorpus baseline (gravity=0.5) : nDCG@10 = 0.3557
func (idx *Index) searchRRFScoped(query Embedding, queryText string, topK int, contextLibraryID, contextEtagereID string, scope ScopeFilter, gravity float32) []SearchResult {
	// Délègue à searchRRFGravity en ayant pré-filtré via searchSemanticScoped.
	// On surcharge temporairement searchSemantic via le scope injecté dans le contexte.
	// Approche directe : appel séparé avec scope, fusion manuelle minimale.
	const candidateK = 100
	semResults := idx.searchSemanticScoped(query, candidateK, contextLibraryID, contextEtagereID, scope)
	if len(semResults) == 0 {
		return semResults
	}
	// Pas de BM25 scoped pour l'instant — sémantique seul suffit dans un scope restreint
	// (note/bloc = peu de documents, BM25 apporte peu de valeur)
	if topK > len(semResults) {
		topK = len(semResults)
	}
	return semResults[:topK]
}

func (idx *Index) searchRRFGravity(query Embedding, queryText string, topK int, contextLibraryID, contextEtagereID string, gravity float32) []SearchResult {
	log.Printf("[RAG] searchRRFGravity query=%q gravity=%v", queryText, gravity)
	scope := NoScope(contextLibraryID)
	// Parse punctuation operators (! loupe, ? attenuator)
	cleanedQuery, modifiers := parsePunctuationOperators(queryText)
	if len(modifiers) > 0 {
		log.Printf("[RAG] punctuation operators: %v", modifiers)
	}
	const candidateK = 100
	// Poids interpolés selon gravity
	alphaSem   := gravityLerp(0.92, 0.80, gravity)
	alphaBM25  := gravityLerp(0.08, 0.20, gravity)
	hierWeight := gravityLerp(0.04, 0.18, gravity)
	freshWeight := gravityLerp(0.02, 0.05, gravity)
	_, _ = hierWeight, freshWeight // utilisés ci-dessous

	// --- Branche sémantique ---
	semResults := idx.searchSemantic(query, candidateK, contextLibraryID, contextEtagereID)
	log.Printf("[RAG] semantic results count=%d", len(semResults))
	if len(semResults) == 0 {
		return semResults
	}

	// --- Branche BM25 ---
	var bm25Results []BM25Result
	if cleanedQuery != "" {
		log.Printf("[RAG] calling BM25 with cleaned query=%q", cleanedQuery)
		bm25Results = idx.bm25.Score(cleanedQuery, candidateK)
		log.Printf("[RAG] BM25 returned %d results", len(bm25Results))

	}
	if len(bm25Results) == 0 {
		// Pas de signal BM25 → cosine pur
		log.Printf("[RAG] no BM25 results, fallback to semantic")
		return semResults[:min(topK, len(semResults))]
	}

	// --- Normalisation min-max BM25 ---
	bm25Map := make(map[string]float32, len(bm25Results))
	var bMin, bMax float64
	bMin = bm25Results[len(bm25Results)-1].Score
	bMax = bm25Results[0].Score
	bRange := bMax - bMin
	log.Printf("[RAG] BM25 raw scores: min=%v max=%v range=%v", bMin, bMax, bRange)
	for _, r := range bm25Results {
		norm := float32(0)
		if bRange > 1e-9 {
			norm = float32((r.Score - bMin) / bRange)
		}
		bm25Map[r.NoteID] = norm
		log.Printf("[RAG] BM25 norm: noteID=%s raw=%v norm=%v", r.NoteID, r.Score, norm)
	}

	// --- Normalisation min-max sémantique ---
	sMin := semResults[len(semResults)-1].ScoreSem
	sMax := semResults[0].ScoreSem
	sRange := sMax - sMin

	type entry struct {
		nv         NoteVector
		combined   float32
		semScore   float32
		bm25Score  float32
		hierScore  float32
		freshScore float32
	}
	fused := make(map[string]*entry, len(semResults))

	for _, r := range semResults {
		semNorm := float32(0)
		if sRange > 1e-9 {
			semNorm = (r.ScoreSem - sMin) / (sMax - sMin)
		}
		bm25Key := r.NoteID + ":" + strconv.Itoa(r.ChunkIndex)
		bm25Norm := bm25Map[bm25Key] // 0 si absent
		combined := alphaSem*semNorm + alphaBM25*bm25Norm + hierWeight*r.ScoreHier + freshWeight*r.ScoreFresh
		fused[bm25Key] = &entry{
			nv:         r.NoteVector,
			combined:   combined,
			semScore:   r.ScoreSem,
			bm25Score:  bm25Norm,
			hierScore:  r.ScoreHier,
			freshScore: r.ScoreFresh,
		}
	}
	// Docs BM25 hors top sémantique : ajouter si score BM25 élevé et scope OK
	for _, r := range bm25Results {
		if _, exists := fused[r.NoteID]; exists {
			continue
		}
		nv := idx.getNoteVector(r.NoteID)
		if nv == nil || !scope.Matches(*nv) {
			continue
		}
		bm25Norm := bm25Map[r.NoteID]
		if bm25Norm < 0.3 { // seuil : ne garder que les bons matches BM25
			continue
		}
		hier, fresh := idx.contextScores(*nv, contextLibraryID, contextEtagereID)
		fused[r.NoteID] = &entry{
			nv:         *nv,
			combined:   alphaBM25 * bm25Norm,
			bm25Score:  bm25Norm,
			hierScore:  hier,
			freshScore: fresh,
		}
	}

	entries := make([]*entry, 0, len(fused))
	for _, e := range fused {
		entries = append(entries, e)
	}

	// --- Opérateurs de ponctuation : modulation locale ---
	if len(modifiers) > 0 {
		for _, e := range entries {
			chunkLower := strings.ToLower(e.nv.Chunk)
			tagsLower := strings.ToLower(strings.Join(e.nv.Tags, " "))
			multiplier := float32(1.0)
			for term, op := range modifiers {
				termLower := strings.ToLower(term)
				if strings.Contains(chunkLower, termLower) || strings.Contains(tagsLower, termLower) {
					switch op {
					case "!":
						multiplier *= punctuationMagnifier
					case "?":
						multiplier *= punctuationAttenuator
					}
					log.Printf("[RAG] punctuation applied: term=%s op=%s note=%s chunk=%d multiplier=%.2f", term, op, e.nv.NoteID, e.nv.ChunkIndex, multiplier)
				}
			}
			if multiplier != 1.0 {
				e.combined *= multiplier
			}
		}
	}

	// --- Cohésion locale : bonus pour les chunks proches dans la même note ---
	if cohesionGamma > 0 {
		// Grouper par note ID (sans chunk index)
		noteGroups := make(map[string][]*entry)
		for _, e := range entries {
			noteID := e.nv.NoteID
			noteGroups[noteID] = append(noteGroups[noteID], e)
		}
		// Pour chaque groupe, calculer bonus basé sur proximité des chunk indices
		for noteID, group := range noteGroups {
			log.Printf("[RAG] cohesion group: note=%s chunks=%d", noteID, len(group))
			if len(group) < 2 {
				continue
			}
			// Trier par chunk index
			sort.Slice(group, func(i, j int) bool {
				return group[i].nv.ChunkIndex < group[j].nv.ChunkIndex
			})
			// Bonus décroissant avec distance
			bonusApplied := 0
			totalBonus := float32(0)
			for i, e1 := range group {
				for j, e2 := range group {
					if i == j {
						continue
					}
					distance := abs(e1.nv.ChunkIndex - e2.nv.ChunkIndex)
					if distance <= 5 { // seuil : chunks très proches
						bonus := cohesionGamma * (1.0 - float32(distance)/5.0)
						e1.combined += bonus
						bonusApplied++
						totalBonus += bonus
					}
				}
			}
			if bonusApplied > 0 {
				log.Printf("[RAG] cohesion bonus: note=%s chunks=%d pairs=%d totalBonus=%.4f",
					noteID, len(group), bonusApplied, totalBonus)
			}
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].combined > entries[j].combined
	})

	if topK > len(entries) {
		topK = len(entries)
	}
	results := make([]SearchResult, topK)
	for i, e := range entries[:topK] {
		results[i] = SearchResult{
			NoteVector: e.nv,
			Score:      e.combined,
			ScoreSem:   e.semScore,
			ScoreBM25:  e.bm25Score,
			ScoreHier:  e.hierScore,
			ScoreFresh: e.freshScore,
		}
	}
	return results
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// searchSemantic : recherche cosine pure (inchangée)
func (idx *Index) searchSemantic(query Embedding, topK int, contextLibraryID, contextEtagereID string) []SearchResult {
	return idx.searchSemanticScoped(query, topK, contextLibraryID, contextEtagereID, NoScope(contextLibraryID))
}

func (idx *Index) searchSemanticScoped(query Embedding, topK int, contextLibraryID, contextEtagereID string, scope ScopeFilter) []SearchResult {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	now := time.Now()
	results := make([]SearchResult, 0, topK*2)

	// Hot path : si le vstore half-precision est disponible, utiliser VecRaw + CosineSimilarityHalf
	// (zéro allocation float32 par vecteur — ~300 Mo de GC pressure évités par requête)
	useHalf := idx.vstore != nil && idx.vstore.Count() >= len(idx.vectors)

	for i, nv := range idx.vectors {
		// Filtre scope strict — exclut les vecteurs hors périmètre avant le scoring
		if !scope.Matches(nv) {
			continue
		}

		var sem float32
		if useHalf {
			raw := idx.vstore.VecRaw(i)
			sem = CosineSimilarityHalf(query, raw)
		} else {
			sem = CosineSimilarity(query, nv.Vector)
		}

		if sem < minSemanticScore {
			continue
		}
		hier, fresh := idx.contextScoresUnlocked(nv, contextLibraryID, contextEtagereID, now)
		score := sem*0.75 + hier*0.20 + fresh*0.05
		results = append(results, SearchResult{
			NoteVector: nv,
			Score:      score,
			ScoreSem:   sem,
			ScoreHier:  hier,
			ScoreFresh: fresh,
		})
	}
	sort.Slice(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})
	if len(results) > 0 {
		log.Printf("[RAG] semantic search top score=%v (sem=%v) for %d results (%s)", results[0].Score, results[0].ScoreSem, len(results), map[bool]string{true: "half", false: "float32"}[useHalf])
	}
	if topK > len(results) {
		topK = len(results)
	}
	return results[:topK]
}

func (idx *Index) contextScores(nv NoteVector, libID, etID string) (float32, float32) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.contextScoresUnlocked(nv, libID, etID, time.Now())
}

func (idx *Index) contextScoresUnlocked(nv NoteVector, libID, etID string, now time.Time) (float32, float32) {
	hier := float32(0.5)
	if nv.LibraryID == libID {
		hier = 0.8
	}
	if nv.EtagereID == etID {
		hier = 1.0
	}
	days := float32(now.Sub(nv.UpdatedAt).Hours() / 24)
	fresh := float32(1.0)
	if days > 0 {
		fresh = 1.0 / (1.0 + days/30.0)
	}
	return hier, fresh
}

// VectorByID retourne le vecteur d'une note par son NoteID.
// NoteID peut contenir ":<chunkIndex>" pour cibler un chunk spécifique.
func (idx *Index) VectorByID(noteID string) *NoteVector {
	return idx.getNoteVector(noteID)
}

func (idx *Index) getNoteVector(noteID string) *NoteVector {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	// Si noteID se termine par ":<chunkIndex>", extraire noteID de base et chunkIndex
	// On utilise LastIndex car les noteIDs file:///C:/... contiennent naturellement des ":"
	var baseID string
	var chunkIdx int = -1
	if idx := strings.LastIndex(noteID, ":"); idx != -1 {
		if i, err := strconv.Atoi(noteID[idx+1:]); err == nil {
			baseID = noteID[:idx]
			chunkIdx = i
		} else {
			baseID = noteID
		}
	} else {
		baseID = noteID
	}
	for i := range idx.vectors {
		if idx.vectors[i].NoteID == baseID && (chunkIdx == -1 || idx.vectors[i].ChunkIndex == chunkIdx) {
			return &idx.vectors[i]
		}
	}
	return nil
}

func (idx *Index) Len() int {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return len(idx.vectors)
}

// AllVectors retourne une copie de tous les vecteurs de l'index.
func (idx *Index) AllVectors() []NoteVector {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make([]NoteVector, len(idx.vectors))
	copy(out, idx.vectors)
	return out
}

// VectorsInDir retourne les vecteurs dont le NoteID contient le pattern (insensible à la casse).
func (idx *Index) VectorsInDir(dirPattern string) []NoteVector {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	pattern := strings.ToLower(dirPattern)
	var out []NoteVector
	for _, v := range idx.vectors {
		if strings.Contains(strings.ToLower(v.NoteID), pattern) {
			out = append(out, v)
		}
	}
	return out
}

// ComputeDensity précalcule la densité de chaque vecteur :
// ratio de voisins à similarité cosine > 0.85 dans tout l'index.
// Plus un fichier ressemble à beaucoup d'autres, plus sa densité est haute.
// Utilisé par le curseur `redundancy` pour pénaliser les résultats banals.
// Coût: O(n²) — ne bloque pas le lock de l'index pendant le calcul (copie travail).
func (idx *Index) ComputeDensity(threshold float32) {
	if threshold <= 0 { threshold = 0.85 }

	// Copier les vecteurs sous RLock (rapide)
	idx.mu.RLock()
	n := len(idx.vectors)
	if n < 10 { idx.mu.RUnlock(); return }
	vecs := make([]NoteVector, n)
	copy(vecs, idx.vectors)
	idx.mu.RUnlock()

	log.Printf("[Density] computing density for %d vectors (threshold=%.2f)...", n, threshold)

	// Calcul O(n²) sans lock
	for i := range vecs {
		neighbors := 0
		for j := range vecs {
			if i == j { continue }
			sim := CosineSimilarity(vecs[i].Vector, vecs[j].Vector)
			if sim > threshold {
				neighbors++
			}
		}
		vecs[i].Density = float32(neighbors) / float32(n-1)
	}

	// Appliquer les densités sous LLock (rapide)
	idx.mu.Lock()
	for i := range idx.vectors {
		if i < len(vecs) {
			idx.vectors[i].Density = vecs[i].Density
		}
	}
	idx.mu.Unlock()

	var highCount int
	var sum float32
	for _, v := range vecs {
		sum += v.Density
		if v.Density > 0.5 { highCount++ }
	}
	log.Printf("[Density] computed: avg=%.3f, high count (>0.5)=%d", sum/float32(n), highCount)
}



// HasValidVector retourne true si la note est déjà indexée avec ce hash ET un vecteur valide.
// hash=0 → toujours re-embedder (notes sans hash = anciennes versions).
// len(Vector) < vectorDim → re-embedder (vecteurs nil après restart, json:"-" les exclut).
func (idx *Index) HasValidVector(noteID string, hash uint32) bool {
	if hash == 0 {
		return false
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, v := range idx.vectors {
		if v.NoteID == noteID && v.ContentHash == hash && v.ChunkIndex == 0 && len(v.Vector) >= vectorDim {
			return true
		}
	}
	return false
}

func (idx *Index) Persist() error {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	data, err := json.Marshal(idx.vectors)
	if err != nil {
		return err
	}
	if err := os.WriteFile(idx.path, data, 0644); err != nil {
		return err
	}
	// Synchroniser le .bin avec les vecteurs mémoire pour que le
	// prochain restart trouve des données valides (Vector est exclu du JSON).
	// Si vstore existe déjà (cas normal en cours d'exécution), les Upsert
	// le maintiennent à jour — rien à faire ici.
	// Si vstore est nil (restart sans données vectorielles), créer le .bin
	// depuis idx.vectors une fois que l'Enricher les a peuplés en mémoire.
	// Scan pour trouver au moins un vecteur valide (idx.vectors[0] peut être
	// un fichier Scanner non-réindexé, Vector=nil).
	var hasAny bool
	if idx.vstore == nil && len(idx.vectors) > 0 {
		for _, nv := range idx.vectors {
			if len(nv.Vector) >= vectorDim {
				hasAny = true
				break
			}
		}
		if hasAny {
			binPath := idx.path + ".bin"
			allocCount := len(idx.vectors)*2 + 64  // meme formule qu'initVectorStore
			if allocCount < 1024 {
				allocCount = 1024
			}
			store, err := OpenOrCreateVectorStore(binPath, allocCount)
			if err != nil {
				log.Printf("[RAG] WARN: .bin creation failed in Persist: %v", err)
				return nil
			}
			for i, nv := range idx.vectors {
				if i < store.Count() && len(nv.Vector) >= vectorDim {
					store.Set(i, nv.Vector)
				}
			}
			// Attacher le vstore pour que les prochains appels l'utilisent
			for i := range idx.vectors {
				idx.vectors[i].Vector = store.VecFloat32(i)
			}
			idx.vstore = store
			log.Printf("[RAG] vstore attached from Persist: %d vectors", store.Count())
		}
	}
	return nil
}

func (idx *Index) load() {
	data, err := os.ReadFile(idx.path)
	if err != nil {
		return
	}
	json.Unmarshal(data, &idx.vectors)
	// Reconstruire l'index BM25 depuis les chunks chargés
	for i, nv := range idx.vectors {
		idx.bm25.Upsert(i, nv.NoteID+":"+itoa(nv.ChunkIndex), nv.Chunk)
	}
	log.Printf("[RAG] BM25 load: %d vectors, BM25 docs=%d", len(idx.vectors), idx.bm25.Len())
}

// initVectorStore builds or opens the memory-mapped vector binary file.
// Format : half-precision (binary16, 2 octets par dimension).
// Migration automatique depuis l'ancien format float32 si détecté.
func (idx *Index) initVectorStore() {
	binPath := idx.path + ".bin"
	count := len(idx.vectors)
	if count == 0 {
		return
	}

	// Allouer count*2 + 64 slots pour headroom.
	// Le +64 garantit que la taille du fichier half-precision NE COÏNCIDE PAS
	// avec expectedFloatSize (count * 768 * 4). Si count*2 * 768 * 2 = count * 768 * 4,
	// +64 brise la collision : (count*2+64) * 768 * 2 != count * 768 * 4 pour tout count > 0.
	allocCount := count*2 + 64
	if allocCount < 1024 {
		allocCount = 1024
	}

	expectedHalfSize := int64(count * vectorDim * vectorBytesPerDim)
	expectedFloatSize := int64(count * vectorDim * 4)
	allocHalfSize := int64(allocCount * vectorDim * vectorBytesPerDim)

	// Détection de l'ancien format float32 : fichier == expectedFloatSize MAIS != allocHalfSize.
	// Grâce au +64, allocHalfSize est UNIQUE et ne colle à aucune autre taille plausible.
	isOldFormat := false
	if fi, err := os.Stat(binPath); err == nil && fi.Size() == expectedFloatSize && fi.Size() != allocHalfSize {
		isOldFormat = true
		log.Printf("[RAG] Migration: détection ancien format float32 dans %s (taille %d octets vs attendu %d)",
			binPath, fi.Size(), expectedHalfSize)
	}

	// Si migration, supprimer l'ancien fichier avant d'en créer un neuf
	if isOldFormat {
		if err := os.Remove(binPath); err != nil {
			log.Printf("[RAG] WARN: impossible de supprimer %s : %v — fallback in-memory", binPath, err)
			return
		}
		log.Printf("[RAG] Ancien fichier float32 supprimé, création du nouveau format half-precision")
	}

	store, err := OpenOrCreateVectorStore(binPath, allocCount)
	if err != nil {
		log.Printf("[RAG] WARN: vector store init failed: %v — falling back to in-memory", err)
		return
	}

	// Vérifier si le fichier était pré-rempli (premier vecteur non-nul)
	raw0 := store.VecRaw(0)
	needsWrite := raw0 == nil || (raw0[0] == 0 && raw0[1] == 0)

	if needsWrite || isOldFormat {
		// Vérifier si on a vraiment des vecteurs en mémoire
		// (exclu du JSON → peut être nil après restart)
		hasData := false
		for _, nv := range idx.vectors {
			if len(nv.Vector) >= vectorDim {
				hasData = true
				break
			}
		}
		if !hasData {
			log.Printf("[RAG] WARN: vector data unavailable (JSON excludes Vector field). "+
				"Keeping vstore nil — run enrich to repopulate.")
			return // idx.vstore reste nil
		}

		log.Printf("[RAG] Vector store: building %s from cache (%d vectors)...", binPath, count)
		for i, nv := range idx.vectors {
			if len(nv.Vector) >= vectorDim {
				store.Set(i, nv.Vector) // convertit float32 → half-precision
			}
		}
		log.Printf("[RAG] Vector store: %d vectors written as half-precision to %s", count, binPath)
	} else {
		log.Printf("[RAG] Vector store: %d vectors pre-loaded (half-precision) from %s", count, binPath)
	}

	// Conversion half-precision → float32 pour le cache heap (backward compat)
	// Le mmap half-precision reste la source de vérité ; VecFloat32 convertit à la lecture.
	// Le hot path (searchSemanticScoped) utilise VecRaw + CosineSimilarityHalf pour éviter
	// l'allocation float32 — zéro GC pressure par requête.
	for i := range idx.vectors {
		idx.vectors[i].Vector = store.VecFloat32(i)
	}

	idx.vstore = store
	log.Printf("[RAG] Vector store ready: %d vectors (half-precision mmap: %d MB, heap: %d MB)",
		count, (count*vectorDim*vectorBytesPerDim)/1024/1024, (len(idx.vectors)*vectorDim*4)/1024/1024)
}

// GetVector retourne le vecteur du chunk 0 (pour /similar)
// applyMMR : Maximal Marginal Relevance — diversifie le top-K (O6)
// Réutilise les vecteurs déjà calculés, coût O(k²) cosines — négligeable.
// λ=1.0 → pertinence pure | λ=0.0 → diversité pure | λ=0.7 → recommandé
func applyMMR(candidates []SearchResult, topK int, lambda float32) []SearchResult {
	if len(candidates) == 0 || topK <= 0 {
		return candidates
	}
	if topK > len(candidates) {
		topK = len(candidates)
	}
	// Pas de MMR si lambda ≈ 1.0 (pertinence pure)
	if lambda >= 0.999 {
		return candidates[:topK]
	}

	selected := make([]SearchResult, 0, topK)
	remaining := make([]SearchResult, len(candidates))
	copy(remaining, candidates)

	for len(selected) < topK && len(remaining) > 0 {
		bestIdx := 0
		bestScore := float32(-1e9)

		for i, cand := range remaining {
			// Pertinence normalisée (0–1 via score déjà normalisé)
			relevance := cand.Score

			// Similarité max avec les chunks déjà sélectionnés
			maxSim := float32(0)
			for _, sel := range selected {
				sim := CosineSimilarity(cand.Vector, sel.Vector)
				if sim > maxSim {
					maxSim = sim
				}
			}

			mmrScore := lambda*relevance - (1-lambda)*maxSim
			if mmrScore > bestScore {
				bestScore = mmrScore
				bestIdx = i
			}
		}

		selected = append(selected, remaining[bestIdx])
		// Retirer le sélectionné des candidats
		remaining = append(remaining[:bestIdx], remaining[bestIdx+1:]...)
	}

	return selected
}

func (idx *Index) GetVector(noteID string) Embedding {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, v := range idx.vectors {
		if v.NoteID == noteID && v.ChunkIndex == 0 {
			return v.Vector
		}
	}
	return nil
}
