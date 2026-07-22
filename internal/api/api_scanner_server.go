package api

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/rag"
)

// ÔöÇÔöÇ Types ÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇ

type SearchCursors struct {
	Query     string   `json:"query"`
	TopK      int      `json:"top_k"`
	Gravity   *float32 `json:"gravity"`
	Freshness *float32 `json:"freshness"`
	Diversity *float32 `json:"diversity"`
	Redundancy *float32 `json:"redundancy"`
	Mode      string   `json:"mode"`
	Keyword   string   `json:"keyword"`

	DateFrom    string   `json:"date_from"`
	DateTo      string   `json:"date_to"`
	ExcludeDirs []string `json:"exclude_dirs"`
}

type NeighborsRequest struct {
	NoteID    string   `json:"note_id" binding:"required"`
	TopK      int      `json:"top_k"`
	ExcludeDirs []string `json:"exclude_dirs"`
}

type BridgesRequest struct {
	DirA string   `json:"dir_a" binding:"required"`
	DirB string   `json:"dir_b" binding:"required"`
	TopK int      `json:"top_k"`
	ExcludeDirs []string `json:"exclude_dirs"`
}

type MapRequest struct {
	Concepts []string `json:"concepts" binding:"required"`
	TopK     int      `json:"top_k"`
	PerConcept int    `json:"per_concept"`
}

// ÔöÇÔöÇ Server ÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇ

type ScannerServer struct {
	scanner  *rag.FileScanner
	indexer  *rag.Indexer
	dataPath  string

	mu             sync.RWMutex
	densityRunning bool
}

func NewScannerServer(scanner *rag.FileScanner, indexer *rag.Indexer, dataPath string) *ScannerServer {
	return &ScannerServer{
		scanner:  scanner,
		indexer:  indexer,
		dataPath: dataPath,
	}
}

func (ss *ScannerServer) Start() error {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.Recovery())

	router.Use(func(c *gin.Context) {
		origin := c.Request.Header.Get("Origin")
		if origin != "" {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization")
		}
		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}
		c.Next()
	})

	router.GET("/", ss.welcome)
	router.GET("/health", ss.health)
	router.GET("/status", ss.status)

	router.POST("/scan", ss.scan)
	router.POST("/scan/start", ss.startWatcher)
	router.POST("/scan/stop", ss.stopWatcher)
	router.POST("/scan/config", ss.updateConfig)

	router.GET("/vectors/export", ss.exportVectors)
	router.GET("/vectors/count", ss.vectorCount)

	router.POST("/search", ss.searchFiles)

	// ÔòÉÔòÉÔòÉ Nouveaux endpoints ÔòÉÔòÉÔòÉ
	router.POST("/neighbors", ss.neighbors)     // 1. Voisins
	router.POST("/bridges", ss.bridges)         // 2. Ponts
	router.GET("/recent", ss.recent)            // 3. Flux r├®cent
	router.POST("/map", ss.semanticMap)         // 4. Carte s├®mantique
	router.GET("/density", ss.computeDensity)     // Densit├® redondance
	router.GET("/density/status", ss.densityStatus)

	// ÔöÇÔöÇ Endpoints V* ÔöÇÔöÇ
	router.GET("/vstar", ss.vstarReport)           // Rapport d'intervention
	router.POST("/vstar/reindex", ss.vstarReindex) // Forcer une réindexation des .vstar

	// 🔍 Loupe — inspection structurelle de fichier
	router.GET("/loupe", ss.loupe)
	// 🔍 Loupe Query — extraction par coordonnées de balises
	router.GET("/loupe/query", ss.loupeQuery)
	// 🔍 Loupe Content — contenu brut d'un fichier (tronqué)
	router.GET("/loupe/content", ss.loupeContent)
	// 🔍 Loupe Scope — périmètre par plage de balises (@question[3:7])
	router.GET("/loupe/scope", ss.loupeScope)
	// 🔍 Loupe Session — token de navigation avec mémoire
	router.POST("/loupe/session", ss.loupeSession)
	router.POST("/loupe/session/jump", ss.loupeSessionJump)
	// 🔍 Search Session — token de recherche avec carnet de navigation
	router.POST("/loupe/search/start", ss.loupeSearchStart)
	router.POST("/loupe/search/explore", ss.loupeSearchExplore)
	router.GET("/loupe/search/notebook", ss.loupeSearchNotebook)
	router.GET("/loupe/search/list", ss.loupeSearchList)
	router.POST("/loupe/search/annotate", ss.loupeSearchAnnotate)
	router.POST("/loupe/search/query", ss.loupeSearchQuery)
	router.POST("/loupe/search/purge", ss.loupeSearchPurge)

	log.Printf("[ScannerAPI] listening on :9999")
	return router.Run(":9999")
}

// ÔöÇÔöÇ Handlers (existants) ÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇ

func (ss *ScannerServer) welcome(c *gin.Context) {
	html := `<!DOCTYPE html>
<html lang="fr">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>Parnasse ÔÇö Scanner</title>
<style>
  *{margin:0;padding:0;box-sizing:border-box}
  body{font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;background:#0f0f12;color:#e0e0e6;line-height:1.6;max-width:800px;margin:0 auto;padding:2rem}
  h1{font-size:1.8rem;font-weight:600;margin-bottom:0.3rem;color:#f0f0f5}
  h2{font-size:1.2rem;font-weight:500;margin:1.5rem 0 0.5rem;color:#a0a0c0;border-bottom:1px solid #2a2a35;padding-bottom:0.3rem}
  h3{font-size:1rem;font-weight:500;margin:1rem 0 0.3rem;color:#c0c0d0}
  p{margin-bottom:0.8rem;color:#b0b0bc}
  code{background:#1a1a24;color:#80cf88;padding:0.1rem 0.3rem;border-radius:3px;font-size:0.9em}
  .endpoint{background:#1a1a24;padding:0.6rem 1rem;margin:0.3rem 0;border-radius:6px;border-left:3px solid #4a4a6a}
  .endpoint .method{display:inline-block;font-weight:600;width:5rem;color:#6ab0e0}
  .endpoint .path{color:#e0e0e6}
  .endpoint .desc{color:#8888a8;font-size:0.85rem;margin-left:5rem}
  .prio-red{border-left-color:#e06060}
  .prio-yellow{border-left-color:#e0c060}
  .prio-green{border-left-color:#60c080}
  .prio-blue{border-left-color:#60a0e0}
  .badge{display:inline-block;font-size:0.7rem;padding:0.1rem 0.4rem;border-radius:3px;margin-left:0.4rem}
  .badge-done{background:#206030;color:#80d090}
  .badge-now{background:#604020;color:#e0b060}
  a{color:#80afe0;text-decoration:none}
  a:hover{color:#a0cff0;text-decoration:underline}
  .footer{margin-top:3rem;padding-top:1rem;border-top:1px solid #2a2a35;font-size:0.8rem;color:#606078}
</style>
</head>
<body>
<h1>­ƒº¡ Parnasse ÔÇö Scanner</h1>
<p>Port 9999 ┬À Index vectoriel ┬À Recherche s├®mantique</p>

<h2>├ëtat</h2>
<div id="status">Chargement...</div>
<script>
fetch('/status').then(r=>r.json()).then(s=>{
  document.getElementById('status').innerHTML =
    '<p>Index : <strong>'+s.index_size+'</strong> vecteurs ┬À Scanner : <strong>'+
    (s.scanner.running?'actif':'inactif')+'</strong></p>'
})
</script>

<h2>Feuille de route</h2>

<h3 class="prio-red">­ƒö┤ Priorit├® 1 ÔÇö Erm├¿s</h3>
<p>Service d'embedding autonome + persistance vectorielle SQLite.</p>

<h3 class="prio-yellow">­ƒƒí Priorit├® 2 ÔÇö D├®marrage auto</h3>
<p>Scripts propres, services Windows, tout d├®marre au boot.</p>

<h3 class="prio-yellow">­ƒƒí Priorit├® 3 ÔÇö Miroir V2</h3>
<p>Pipeline capture ÔåÆ stockage ÔåÆ pr├®paration donn├®es.</p>

<h3 class="prio-green">­ƒƒó Priorit├® 4 ÔÇö Curriculum bigrammes</h3>
<p>750 paires pour l'entra├«nement fondateur de Miroine. <em>En cours.</em></p>

<h3 class="prio-blue">­ƒöÁ Priorit├® 5 ÔÇö VStar</h3>
<p>Carte visuelle de l'espace latent, tableau de bord de l'apprentissage.</p>

<h3>ÔÜ¬ Priorit├® 6 ÔÇö Fine-tuning Miroine</h3>
<p>Ancres Nomic, loss auxiliaire d'alignement, cycle doute ÔåÆ correction.</p>

<h3>ÔÜ¬ Priorit├® 7 ÔÇö NPU tablette</h3>
<p>Singularit├® sur NPU ARM pour l'inf├®rence embarqu├®e.</p>

<h2>API</h2>
<div class="endpoint"><span class="method">GET</span><span class="path">/health</span><div class="desc">Sant├® du service</div></div>
<div class="endpoint"><span class="method">GET</span><span class="path">/status</span><div class="desc">├ëtat scanneur + taille index</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/scan</span><div class="desc">Lancer un scan imm├®diat</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/scan/start</span><div class="desc">Activer le watcher automatique</div></div>
<div class="endpoint"><span class="method">GET</span><span class="path">/vectors/count</span><div class="desc">Nombre de vecteurs index├®s</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/search</span><div class="desc">Recherche s├®mantique (mode, gravity, freshness, diversity, redundancy)</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/neighbors</span><div class="desc">Voisins vectoriels d'une note</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/bridges</span><div class="desc">Similitudes inter-r├®pertoires</div></div>
<div class="endpoint"><span class="method">GET</span><span class="path">/recent</span><div class="desc">Flux temporel (minutes, dir)</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/map</span><div class="desc">Carte s├®mantique par concepts</div></div>
<div class="endpoint"><span class="method">GET</span><span class="path">/density</span><div class="desc">Pr├®calcul densit├® redondance</div></div>
<div class="endpoint"><span class="method">GET</span><span class="path">/density/status</span><div class="desc">├ëtat du calcul de densit├®</div></div>

<h2>Documents</h2>
<p><a href="https://github.com/nctahiti/Chronos">Chronos ÔÇö Archiviste</a></p>

<div class="footer">
  Parnasse ┬À Calliope ┬À 2026 ┬À <em>Le doute est le seul chemin vers la compr├®hension.</em>
</div>
</body>
</html>`
	c.Data(200, "text/html; charset=utf-8", []byte(html))
}

func (ss *ScannerServer) health(c *gin.Context) {
	c.JSON(200, gin.H{"status": "ok", "service": "parnasse-scanner"})
}

func (ss *ScannerServer) status(c *gin.Context) {
	stats := ss.scanner.ScanStats()
	cfg := ss.scanner.Config()
	idx := ss.indexer.Index()
	totalVectors := idx.Len()
	filesIdx := idx.CountFiles()
	fromFiles, _ := idx.CountWithSourcePath()

	// Compter les vecteurs par dossier surveillé
	dirCounts := make(map[string]int)
	for _, dir := range cfg.Dirs {
		normalizedDir := strings.ReplaceAll(dir, "\\", "/")
		if !strings.HasSuffix(normalizedDir, "/") {
			normalizedDir += "/"
		}
		count := idx.CountByPrefix(normalizedDir)
		if count > 0 {
			dirCounts[dir] = count
		}
	}

	c.JSON(200, gin.H{
		"scanner":            stats,
		"index_size":         totalVectors,  // ← rétrocompatibilité Flutter
		"vectors_total":      totalVectors,
		"vectors_from_files": fromFiles,
		"files_indexed":      filesIdx,
		"dir_vectors":        dirCounts,
	})
}

func (ss *ScannerServer) scan(c *gin.Context) {
	n, err := ss.scanner.ScanOnce()
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error(), "files": n})
		return
	}
	c.JSON(200, gin.H{"files_scanned": n, "status": "ok"})
}

func (ss *ScannerServer) startWatcher(c *gin.Context) {
	cfg := ss.scanner.Config()
	cfg.Enabled = true
	if cfg.IntervalSeconds <= 0 {
		cfg.IntervalSeconds = 300
	}
	ss.scanner.UpdateConfig(cfg)
	ss.scanner.Start()
	c.JSON(200, gin.H{"status": "started", "interval_seconds": cfg.IntervalSeconds})
}

func (ss *ScannerServer) stopWatcher(c *gin.Context) {
	cfg := ss.scanner.Config()
	cfg.Enabled = false
	ss.scanner.UpdateConfig(cfg)
	ss.scanner.Stop()
	c.JSON(200, gin.H{"status": "stopped"})
}

func (ss *ScannerServer) updateConfig(c *gin.Context) {
	var req struct {
		Dirs            []string `json:"dirs"`
		Patterns        []string `json:"patterns"`
		CodePatterns    []string `json:"code_patterns"`
		ExtractComments *bool    `json:"extract_comments"`
		IncludeFullCode *bool    `json:"include_full_code"`
		IntervalSeconds float64  `json:"interval_seconds"`
		ExcludeDirs     []string `json:"exclude_dirs"`
		Enabled         *bool    `json:"enabled"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "invalid JSON"})
		return
	}
	cfg := ss.scanner.Config()
	if req.Dirs != nil { cfg.Dirs = req.Dirs }
	if req.Patterns != nil { cfg.Patterns = req.Patterns }
	if len(req.CodePatterns) > 0 { cfg.CodePatterns = req.CodePatterns }
	if req.ExtractComments != nil { cfg.ExtractComments = *req.ExtractComments }
	if req.IncludeFullCode != nil { cfg.IncludeFullCode = *req.IncludeFullCode }
	if req.IntervalSeconds > 0 { cfg.IntervalSeconds = req.IntervalSeconds }
	if req.ExcludeDirs != nil { cfg.ExcludeDirs = req.ExcludeDirs }
	if req.Enabled != nil {
		cfg.Enabled = *req.Enabled
		if cfg.Enabled {
			ss.scanner.Start()
		} else {
			ss.scanner.Stop()
		}
	}
	ss.scanner.UpdateConfig(cfg)
	// Persister la config sur disque
	if err := ss.saveScannerConfig(cfg); err != nil {
		log.Printf("[Scanner] warning: could not persist config: %v", err)
	}
	// Si les dossiers ont changé, purger les vecteurs orphelins
	if req.Dirs != nil {
		removed := ss.indexer.Index().PurgeOrphans(cfg.Dirs)
		if removed > 0 {
			log.Printf("[Scanner] purged %d orphan vectors (hors périmètre)", removed)
		}
	}
	c.JSON(200, gin.H{"status": "config_updated", "config": cfg})
}

const scannerConfigFile = "scanner_config.json"

func (ss *ScannerServer) saveScannerConfig(cfg rag.ScannerConfig) error {
	path := filepath.Join(ss.dataPath, scannerConfigFile)
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

func (ss *ScannerServer) loadScannerConfig() (rag.ScannerConfig, error) {
	path := filepath.Join(ss.dataPath, scannerConfigFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return rag.ScannerConfig{}, nil // pas de fichier → retour vide
		}
		return rag.ScannerConfig{}, err
	}
	var cfg rag.ScannerConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return rag.ScannerConfig{}, err
	}
	return cfg, nil
}

func (ss *ScannerServer) exportVectors(c *gin.Context) {
	npyPath := filepath.Join(ss.dataPath, ".vectors.npy")
	labelsPath := filepath.Join(ss.dataPath, ".vectors_labels.csv")
	if err := ss.indexer.Index().ExportNPYWithLabels(npyPath, labelsPath); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"npy": npyPath, "labels": labelsPath, "size": ss.indexer.Index().Len()})
}

func (ss *ScannerServer) vectorCount(c *gin.Context) {
	c.JSON(200, gin.H{"count": ss.indexer.Index().Len()})
}

// ÔöÇÔöÇ Search (existant) ÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇ

func (ss *ScannerServer) searchFiles(c *gin.Context) {
	var req SearchCursors
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "query required"})
		return
	}
	if req.Query == "" && req.Keyword == "" {
		c.JSON(400, gin.H{"error": "provide 'query' or 'keyword'"})
		return
	}
	if req.TopK <= 0 { req.TopK = 5 }
	if req.TopK > 50 { req.TopK = 50 }

	searchText := req.Query
	if searchText == "" { searchText = req.Keyword }

	mode := req.Mode
	if mode == "" { mode = "hybrid" }

	gravity := float32(0.5)
	if req.Gravity != nil { gravity = clamp01(*req.Gravity) }
	switch mode {
	case "keyword":  gravity = 1.0
	case "semantic": gravity = 0.0
	}

	freshness := float32(0.0)
	if req.Freshness != nil { freshness = clamp01(*req.Freshness) }
	diversity := float32(0.7)
	if req.Diversity != nil { diversity = clamp01(*req.Diversity) }

	var dateFrom, dateTo time.Time
	var hasDateFrom, hasDateTo bool
	if req.DateFrom != "" {
		if d, err := time.Parse("2006-01-02", req.DateFrom); err == nil { dateFrom = d; hasDateFrom = true }
	}
	if req.DateTo != "" {
		if d, err := time.Parse("2006-01-02", req.DateTo); err == nil { dateTo = d.Add(24*time.Hour - time.Second); hasDateTo = true }
	}

	candidateK := req.TopK * 3
	if hasDateFrom || hasDateTo { candidateK = req.TopK * 10 }
	if candidateK < 30 { candidateK = 30 }
	if candidateK > 300 { candidateK = 300 }

	var results []rag.SearchResult
	var err error
	// Tous les modes utilisent SearchByTextGravity pour des scores normalisés.
	// Pas de scope LibraryID — on filtre par SourcePath après (plus fiable)
	embedder := ss.indexer.Embedder()
	results, err = ss.indexer.Index().SearchByTextGravity(searchText, embedder, candidateK, "", "", gravity)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	// Filtrer : ne garder que les résultats provenant de fichiers scannés (SourcePath non vide)
	fileResults := make([]rag.SearchResult, 0, len(results))
	for _, r := range results {
		if r.SourcePath != "" {
			fileResults = append(fileResults, r)
		}
	}
	results = fileResults
	results = filterResults(results, hasDateFrom, hasDateTo, dateFrom, dateTo, req.ExcludeDirs)

	now := time.Now()
	freshWeight := freshness * freshness
	redWeight := float32(0)
	if req.Redundancy != nil { redWeight = clamp01(*req.Redundancy) }
	for i := range results {
		days := now.Sub(results[i].UpdatedAt).Hours() / 24
		freshScore := float32(math.Max(0, 1.0-float64(days)/365.0))
		results[i].Score = (1-freshWeight)*results[i].Score + freshWeight*freshScore
		// Redundancy penalty : score ├ù (1 - redWeight ├ù density)
		results[i].Score *= 1 - redWeight*results[i].Density
	}
	sort.Slice(results, func(a, b int) bool { return results[a].Score > results[b].Score })
	if diversity < 0.999 { results = applyMMRSimple(results, req.TopK, diversity) } else if len(results) > req.TopK { results = results[:req.TopK] }

	excluded := req.ExcludeDirs; if excluded == nil { excluded = []string{} }
	c.JSON(200, gin.H{
		"results": buildFileResults(results),
		"total":   len(results),
		"mode":    mode,
		"cursors_used": gin.H{"mode": mode, "gravity": gravity, "freshness": freshness, "diversity": diversity, "redundancy": redWeight, "top_k": req.TopK},
		"filters": gin.H{"date_from": req.DateFrom, "date_to": req.DateTo, "exclude_dirs": excluded},
		"cursors_legend": gin.H{
			"mode": "hybrid|keyword|semantic", "gravity": "0.0=po├®sie ÔåÆ 1.0=pr├®cision",
			"freshness": "0.0=frais ignor├® ÔåÆ 1.0=fra├«cheur domine", "diversity": "0.0=diversit├® max ÔåÆ 1.0=pertinence pure",
			"redundancy": "0.0=pas de filtre ÔåÆ 1.0=banalit├® max p├®nalis├®e (score ├ù (1-red ├ù density))",
			"date_from": "ISO ÔëÑ date", "date_to": "ISO Ôëñ date", "exclude_dirs": "exclut les chemins contenant ces sous-cha├«nes",
		},
	})
}

// ÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉ
//  1. VOISINS ÔÇö proximit├® vectorielle autour d'un fichier
// ÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉ

// POST /neighbors
// { "note_id": "file:///C:/.../ma_note.md", "top_k": 5 }
// Retourne les N fichiers les plus proches vectoriellement (sans requ├¬te).
func (ss *ScannerServer) neighbors(c *gin.Context) {
	var req NeighborsRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "note_id required"})
		return
	}
	if req.TopK <= 0 { req.TopK = 5 }
	if req.TopK > 50 { req.TopK = 50 }

	idx := ss.indexer.Index()
	vec := idx.VectorByID(req.NoteID)
	if vec == nil {
		c.JSON(404, gin.H{"error": "note_id not found in index"})
		return
	}

	// Recherche purement vectorielle autour de ce vecteur, +k pour exclure soi-m├¬me
	results := idx.Search(vec.Vector, req.TopK+5, "file", "disk")
	results = filterResults(results, false, false, time.Time{}, time.Time{}, req.ExcludeDirs)

	// Exclure le fichier lui-m├¬me
	filtered := results[:0]
	for _, r := range results {
		if r.NoteID == req.NoteID { continue }
		filtered = append(filtered, r)
	}
	if len(filtered) > req.TopK { filtered = filtered[:req.TopK] }

	c.JSON(200, gin.H{
		"anchor":   req.NoteID,
		"anchor_title": vec.Title,
		"neighbors": buildFileResults(filtered),
		"total":    len(filtered),
	})
}

// ÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉ
//  2. PONTS ÔÇö connexions entre deux dossiers
// ÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉ

// POST /bridges
// { "dir_a": "workspace/memory", "dir_b": "coeur/internal", "top_k": 3 }
// Trouve les paires de fichiers les plus proches entre deux dossiers.
func (ss *ScannerServer) bridges(c *gin.Context) {
	var req BridgesRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "dir_a and dir_b required"})
		return
	}
	if req.TopK <= 0 { req.TopK = 3 }
	if req.TopK > 20 { req.TopK = 20 }

	idx := ss.indexer.Index()

	// R├®cup├®rer les vecteurs de chaque r├®pertoire
	vecsA := idx.VectorsInDir(req.DirA)
	vecsB := idx.VectorsInDir(req.DirB)

	if len(vecsA) == 0 || len(vecsB) == 0 {
		c.JSON(404, gin.H{"error": "no vectors found in one or both directories"})
		return
	}

	// Pour chaque fichier dans A, trouver le plus proche dans B
	type pair struct {
		fileA string
		fileB string
		titleA string
		titleB string
		score  float32
	}

	seen := make(map[string]bool) // ├®viter les doublons B
	var bridges []pair

	for _, va := range vecsA {
		if pathContainsAny(va.NoteID, req.ExcludeDirs) { continue }

		bestScore := float32(-1)
		bestIdxB := -1

		for i, vb := range vecsB {
			if seen[vb.NoteID] { continue }
			if pathContainsAny(vb.NoteID, req.ExcludeDirs) { continue }

			sim := rag.CosineSimilarity(va.Vector, vb.Vector)
			if sim > bestScore {
				bestScore = sim
				bestIdxB = i
			}
		}
		if bestIdxB >= 0 {
			vb := vecsB[bestIdxB]
			seen[vb.NoteID] = true
			bridges = append(bridges, pair{
				fileA: va.NoteID, fileB: vb.NoteID,
				titleA: va.Title, titleB: vb.Title,
				score: bestScore,
			})
		}
	}

	// Trier par similarit├® descendante
	sort.Slice(bridges, func(i, j int) bool { return bridges[i].score > bridges[j].score })
	if len(bridges) > req.TopK { bridges = bridges[:req.TopK] }

	type bridgeResult struct {
		FileA    string  `json:"file_a"`
		FileB    string  `json:"file_b"`
		TitleA   string  `json:"title_a"`
		TitleB   string  `json:"title_b"`
		Score    float32 `json:"score"`
	}

	out := make([]bridgeResult, 0, len(bridges))
	for _, b := range bridges {
		out = append(out, bridgeResult{
			FileA: b.fileA, FileB: b.fileB,
			TitleA: b.titleA, TitleB: b.titleB,
			Score: b.score,
		})
	}

	c.JSON(200, gin.H{
		"dir_a": req.DirA, "dir_b": req.DirB,
		"files_in_a": len(vecsA), "files_in_b": len(vecsB),
		"bridges": out,
		"total":   len(out),
	})
}

// ÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉ
//  3. FLUX R├ëCENT ÔÇö derni├¿res modifications
// ÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉ

// GET /recent?minutes=120&top_k=20&dir=workspace
// Retourne les fichiers les plus r├®cemment mis ├á jour.
func (ss *ScannerServer) recent(c *gin.Context) {
	minutes := 0
	if m := c.Query("minutes"); m != "" {
		if v, err := scanInt(m); err == nil { minutes = v }
	}
	topK := 20
	if k := c.Query("top_k"); k != "" {
		if v, err := scanInt(k); err == nil { topK = v }
	}
	if topK > 1000 { topK = 1000 }
	dir := c.Query("dir")

	idx := ss.indexer.Index()
	all := idx.AllVectors()
	if all == nil {
		c.JSON(500, gin.H{"error": "cannot access vector index"})
		return
	}

	now := time.Now()
	cutoff := now.Add(-time.Duration(minutes) * time.Minute)

	results := make([]rag.SearchResult, 0, len(all))
	for _, nv := range all {
		if minutes > 0 && nv.UpdatedAt.Before(cutoff) { continue }
		if dir != "" && !strings.Contains(strings.ToLower(nv.NoteID), strings.ToLower(dir)) { continue }

		results = append(results, rag.SearchResult{
			NoteVector: nv,
			Score:      float32(now.Sub(nv.UpdatedAt).Seconds()),
		})
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].UpdatedAt.After(results[j].UpdatedAt)
	})
	if len(results) > topK { results = results[:topK] }

	c.JSON(200, gin.H{
		"window_minutes": minutes,
		"dir_filter":     dir,
		"results":        buildFileResults(results),
		"total":          len(results),
	})
}

// ÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉ
//  4. CARTE S├ëMANTIQUE ÔÇö top fichiers pour chaque concept
// ÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉ

// POST /map
// { "concepts": ["Miroir", "RAG", "Flutter", "Chronos"], "per_concept": 3 }
func (ss *ScannerServer) semanticMap(c *gin.Context) {
	var req MapRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "concepts array required"})
		return
	}
	if len(req.Concepts) == 0 {
		c.JSON(400, gin.H{"error": "at least one concept required"})
		return
	}
	if req.PerConcept <= 0 { req.PerConcept = 3 }
	if req.TopK <= 0 { req.TopK = req.PerConcept }

	embedder := ss.indexer.Embedder()
	idx := ss.indexer.Index()

	type conceptRow struct {
		Concept string        `json:"concept"`
		Files   []fileResult  `json:"files"`
	}
	rows := make([]conceptRow, 0, len(req.Concepts))

	for _, concept := range req.Concepts {
		results, err := idx.SearchByTextGravity(concept, embedder, req.PerConcept+2, "file", "disk", 0.3)
		if err != nil { continue }
		if len(results) > req.PerConcept { results = results[:req.PerConcept] }
		rows = append(rows, conceptRow{Concept: concept, Files: buildFileResults(results)})
	}

	c.JSON(200, gin.H{
		"concepts": rows,
		"total":    len(rows),
	})
}

// ÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉ
//  DENSIT├ë ÔÇö pr├®calcul pour le filtre redondance
// ÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉ

// GET /density
// D├®clenche le pr├®calcul asynchrone O(n┬▓) des densit├®s vectorielles.
// Retourne imm├®diatement ; le calcul tourne en arri├¿re-plan.
// threshold (optionnel, d├®faut 0.85) : seuil de similarit├® cosine.
func (ss *ScannerServer) computeDensity(c *gin.Context) {
	threshold := 0.85
	if t := c.Query("threshold"); t != "" {
		if v, err := strconv.ParseFloat(t, 32); err == nil && v > 0 && v < 1 {
			threshold = v
		}
	}
	ss.mu.Lock()
	if ss.densityRunning {
		ss.mu.Unlock()
		c.JSON(409, gin.H{"error": "density computation already running"})
		return
	}
	ss.densityRunning = true
	ss.mu.Unlock()

	go func() {
		defer func() {
			ss.mu.Lock()
			ss.densityRunning = false
			ss.mu.Unlock()
		}()
		log.Printf("[Density] async start: threshold=%.2f", threshold)
		ss.indexer.Index().ComputeDensity(float32(threshold))
		log.Printf("[Density] async complete")
	}()

	c.JSON(202, gin.H{
		"status":    "accepted",
		"threshold": threshold,
		"message":   "computing in background, check /density/status",
	})
}

// GET /density/status
func (ss *ScannerServer) densityStatus(c *gin.Context) {
	ss.mu.RLock()
	running := ss.densityRunning
	ss.mu.RUnlock()

	// ├ëchantillonner quelques densit├®s si disponibles
	idx := ss.indexer.Index()
	n := idx.Len()
	if n == 0 {
		c.JSON(200, gin.H{"running": running, "vectors": 0, "avg_density": 0, "high_density_count": 0})
		return
	}

	all := idx.AllVectors()
	var sum float32
	highCount := 0
	for _, v := range all {
		sum += v.Density
		if v.Density > 0.5 { highCount++ }
	}
	avg := sum / float32(n)

	c.JSON(200, gin.H{
		"running":          running,
		"vectors":          n,
		"avg_density":      avg,
		"high_density_count": highCount,
	})
}

// ÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉ
//  Utilitaires
// ÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉÔòÉ

type fileResult struct {
	NoteID    string  `json:"note_id"`
	Title     string  `json:"title"`
	Chunk     string  `json:"chunk"`
	Path      string  `json:"path"`
	Score     float32 `json:"score"`
	EtagereID string  `json:"etagere_id"`
	UpdatedAt string  `json:"updated_at,omitempty"`
}

func buildFileResults(results []rag.SearchResult) []fileResult {
	out := make([]fileResult, 0, len(results))
	for _, r := range results {
		out = append(out, fileResult{
			NoteID:    r.NoteID,
			Title:     r.Title,
			Chunk:     truncate(r.Chunk, 300),
			Path:      r.NoteID,
			Score:     r.Score,
			EtagereID: r.EtagereID,
			UpdatedAt: r.UpdatedAt.Format("2006-01-02"),
		})
	}
	return out
}

func filterResults(results []rag.SearchResult, hasDateFrom, hasDateTo bool, dateFrom, dateTo time.Time, excludeDirs []string) []rag.SearchResult {
	if !hasDateFrom && !hasDateTo && len(excludeDirs) == 0 { return results }
	filtered := make([]rag.SearchResult, 0, len(results))
	for _, r := range results {
		if hasDateFrom && r.UpdatedAt.Before(dateFrom) { continue }
		if hasDateTo && r.UpdatedAt.After(dateTo) { continue }
		if len(excludeDirs) > 0 && pathContainsAny(r.NoteID, excludeDirs) { continue }
		filtered = append(filtered, r)
	}
	return filtered
}

func pathContainsAny(path string, patterns []string) bool {
	pathLower := strings.ToLower(path)
	for _, p := range patterns {
		if p == "" { continue }
		if strings.Contains(pathLower, strings.ToLower(p)) { return true }
	}
	return false
}

func clamp01(v float32) float32 {
	if v < 0 { return 0 }
	if v > 1 { return 1 }
	return v
}

func scanInt(s string) (int, error) {
	var v int
	_, err := fmt.Sscanf(s, "%d", &v)
	return v, err
}

func applyMMRSimple(candidates []rag.SearchResult, topK int, lambda float32) []rag.SearchResult {
	if len(candidates) == 0 || topK <= 0 { return candidates }
	if topK > len(candidates) { topK = len(candidates) }
	selected := make([]rag.SearchResult, 0, topK)
	remaining := make([]rag.SearchResult, len(candidates))
	copy(remaining, candidates)
	for len(selected) < topK && len(remaining) > 0 {
		bestIdx, bestScore := 0, float32(-1e9)
		for i, cand := range remaining {
			relevance := cand.Score
			maxSim := float32(0)
			for _, sel := range selected {
				if sim := rag.CosineSimilarity(cand.Vector, sel.Vector); sim > maxSim { maxSim = sim }
			}
			if mmr := lambda*relevance - (1-lambda)*maxSim; mmr > bestScore { bestScore = mmr; bestIdx = i }
		}
		selected = append(selected, remaining[bestIdx])
		remaining = append(remaining[:bestIdx], remaining[bestIdx+1:]...)
	}
	return selected
}

// ÔöÇÔöÇ Handlers VStar ÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇ

// vstarReport : GET /api/scan/vstar ÔÇö rapport d'intervention complet
func (ss *ScannerServer) vstarReport(c *gin.Context) {
	perFile := c.DefaultQuery("detail", "false") == "true"
	report := ss.scanner.ScanVStarReport(perFile)
	c.JSON(200, report)
}

// vstarReindex : POST /api/scan/vstar/reindex ÔÇö forcer scan + index de tous les .vstar
func (ss *ScannerServer) vstarReindex(c *gin.Context) {
	// Activer le scanner temporairement
	cfg := ss.scanner.Config()
	wasEnabled := cfg.Enabled
	cfg.Enabled = true
	ss.scanner.UpdateConfig(cfg)

	// Scanner uniquement les .vstar (pas besoin de tout rescanner)
	n, err := ss.scanner.ScanOnce()

	// Restaurer l'├®tat
	cfg.Enabled = wasEnabled
	ss.scanner.UpdateConfig(cfg)

	if err != nil {
		c.JSON(500, gin.H{"error": err.Error(), "files_scanned": n})
		return
	}

	c.JSON(200, gin.H{
		"message":      "R├®indexation VStar termin├®e",
		"files_scanned": n,
		"enabled":      wasEnabled,
	})
}

// ÔöÇÔöÇ Startup ÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇÔöÇ

func StartScannerServer(indexer *rag.Indexer, dataPath string, onFileIndexed func(noteID, title, content string, tags []string, libraryID, etagereID, blocID string)) error {
	// Dossiers à indexer — config utilisateur uniquement (plus rien en dur)
	cfg := rag.DefaultScannerConfig()

	// Charger la config persistée si elle existe
	persistPath := filepath.Join(dataPath, scannerConfigFile)
	if data, err := os.ReadFile(persistPath); err == nil {
		var persisted rag.ScannerConfig
		if err := json.Unmarshal(data, &persisted); err == nil && len(persisted.Dirs) > 0 {
			// Config persistée trouvée → l'utiliser
			cfg = persisted
			// L'activation par SCANNER_AUTO_START ou par la config persistée
			if os.Getenv("SCANNER_AUTO_START") == "true" {
				cfg.Enabled = true
			}
		}
	}

	// Si aucune config persistée, démarrer avec des valeurs neutres
	// (l'utilisateur configure les dossiers via l'API — plus rien en dur)
	if len(cfg.Dirs) == 0 {
		cfg.Enabled = os.Getenv("SCANNER_AUTO_START") == "true"
		cfg.Dirs = []string{}  // aucun dossier par défaut — config utilisateur uniquement
		cfg.ExtractComments = true
		cfg.IntervalSeconds = 300
		cfg.MaxFileSize = 5 * 1024 * 1024
		cfg.Patterns = []string{
			".md", ".json", ".txt", ".go", ".py", ".dart", ".rs", ".ts", ".js",
			".yaml", ".yml", ".toml", ".css", ".html", ".sh", ".ps1",
			".java", ".kt", ".c", ".cpp", ".h", ".hpp", ".sql",
			".vstar", ".vst",
		}
	}

	scanner := rag.NewFileScanner(indexer, cfg)
	scanner.OnFileIndexed = onFileIndexed
	scanner.UpdateConfig(cfg)

	srv := NewScannerServer(scanner, indexer, dataPath)
	return srv.Start()
}

// ── Loupe ──────────────────────────────────────────────────────────────

type LoupeResult struct {
	File      string        `json:"file"`
	Type      string        `json:"type"`
	SizeBytes int64         `json:"size_bytes"`
	Lines     int           `json:"lines"`
	Structure LoupeSkeleton `json:"structure"`
	Stats     LoupeStats    `json:"stats"`
}

type LoupeSkeleton struct {
	Kind       string          `json:"kind"`       // list, dict, xml, text, csv
	ItemCount  int             `json:"items,omitempty"`
	Fields     map[string]string `json:"fields,omitempty"`
	Tags       map[string]int    `json:"tags,omitempty"`
	Attributes map[string]int    `json:"attributes,omitempty"`
	Nesting    int             `json:"nesting,omitempty"`
}

type LoupeStats struct {
	Words     int     `json:"words"`
	Numbers   int     `json:"numbers"`
	CodeRatio float64 `json:"code_ratio"`
	Lines     int     `json:"lines"`
	Chars     int     `json:"chars"`
	Encoding  string  `json:"encoding"`
}

func (ss *ScannerServer) loupe(c *gin.Context) {
	path := c.Query("path")
	if path == "" {
		c.JSON(400, gin.H{"error": "paramètre 'path' requis"})
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		c.JSON(404, gin.H{"error": fmt.Sprintf("fichier introuvable: %s", err.Error())})
		return
	}
	if info.IsDir() {
		c.JSON(400, gin.H{"error": "le chemin est un dossier, pas un fichier"})
		return
	}
	if info.Size() > 100*1024*1024 {
		c.JSON(413, gin.H{"error": "fichier trop volumineux (>100 Mo)"})
		return
	}

	ext := strings.ToLower(filepath.Ext(path))
	result := LoupeResult{
		File:      filepath.Base(path),
		SizeBytes: info.Size(),
		Structure: LoupeSkeleton{},
		Stats:     LoupeStats{},
	}

	switch ext {
	case ".json":
		result.Type = "json"
		ss.loupeJSON(path, &result)
	case ".svg":
		result.Type = "svg"
		ss.loupeXML(path, &result)
	case ".xml":
		result.Type = "xml"
		ss.loupeXML(path, &result)
	case ".csv", ".tsv":
		result.Type = "csv"
		ss.loupeCSV(path, ext, &result)
	case ".md":
		result.Type = "markdown"
		ss.loupeText(path, &result)
	case ".go", ".py", ".js", ".ts", ".rs", ".dart", ".java", ".kt", ".c", ".cpp", ".h", ".hpp":
		result.Type = "code"
		ss.loupeText(path, &result)
	default:
		result.Type = "text"
		ss.loupeText(path, &result)
	}

	// Stats universelles
	result.Stats.Lines = result.Stats.Lines
	result.Stats.Chars = int(info.Size())

	c.JSON(200, result)
}

func (ss *ScannerServer) loupeJSON(path string, result *LoupeResult) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	limit := len(data)
	if limit > 256*1024 {
		limit = 256 * 1024
	}
	buf := data[:limit]

	// D'abord compter les lignes et mots sur l'échantillon
	sample := string(buf)
	result.Stats.Lines = strings.Count(sample, "\n")
	result.Stats.Words = countWords(sample)
	result.Stats.Numbers = countNumbers(sample)

	var raw interface{}
	if err := json.Unmarshal(buf, &raw); err != nil {
		// Fichier trop grand ou invalide → analyse de surface
		text := string(buf)
		if strings.HasPrefix(strings.TrimSpace(text), "[") {
			result.Structure.Kind = "list"
		} else if strings.HasPrefix(strings.TrimSpace(text), "{") {
			result.Structure.Kind = "dict"
		} else {
			result.Structure.Kind = "unknown"
		}
		result.Structure.ItemCount = strings.Count(text, `"uuid"`)
		return
	}

	switch v := raw.(type) {
	case []interface{}:
		result.Structure.Kind = "list"
		result.Structure.ItemCount = len(v)
		if len(v) > 0 {
			result.Structure.Fields = inferFields(v[0])
			result.Structure.Nesting = measureNesting(v[0], 1)
		}
	case map[string]interface{}:
		result.Structure.Kind = "dict"
		result.Structure.Fields = make(map[string]string)
		for k, val := range v {
			result.Structure.Fields[k] = goType(val)
		}
	}
}

func (ss *ScannerServer) loupeXML(path string, result *LoupeResult) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	text := string(data)
	result.Structure.Kind = "xml"
	result.Structure.Tags = countTags(text)
	result.Structure.Attributes = countAttributes(text)
	result.Stats.Lines = strings.Count(text, "\n")
	result.Stats.Words = countWords(text)
	result.Stats.Numbers = countNumbers(text)
}

func (ss *ScannerServer) loupeCSV(path string, ext string, result *LoupeResult) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	result.Structure.Kind = "table"
	lines := strings.Split(string(data), "\n")
	if len(lines) > 0 {
		result.Structure.ItemCount = len(lines) - 1
		if len(lines) > 0 {
			sep := ","
			if ext == ".tsv" {
				sep = "	"
			}
			cols := strings.Split(strings.TrimSpace(lines[0]), sep)
			result.Structure.Fields = make(map[string]string)
			for i, col := range cols {
				col = strings.TrimSpace(col)
				if col != "" {
					result.Structure.Fields[fmt.Sprintf("col_%d", i)] = col
				}
			}
		}
	}
	result.Stats.Lines = len(lines)
	result.Stats.Words = countWords(string(data))
}

func (ss *ScannerServer) loupeText(path string, result *LoupeResult) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	limit := len(data)
	if limit > 64*1024 {
		limit = 64 * 1024
	}
	buf := string(data[:limit])

	result.Structure.Kind = "text"
	result.Stats.Lines = strings.Count(buf, "\n")
	result.Stats.Words = countWords(buf)
	result.Stats.Numbers = countNumbers(buf)

	// Détection de blocs de code (```)
	codeBlocks := strings.Count(buf, "```")
	if codeBlocks > 0 {
		result.Structure.Tags = map[string]int{"code_blocks": codeBlocks / 2}
		codeLines := 0
		inCode := false
		for _, line := range strings.Split(buf, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "```") {
				inCode = !inCode
				continue
			}
			if inCode {
				codeLines++
			}
		}
		if result.Stats.Lines > 0 {
			result.Stats.CodeRatio = float64(codeLines) / float64(result.Stats.Lines)
		}
	}
}

// ── Loupe Query — extraction par balise ─────────────────────────────────

// loupeContent retourne le contenu brut d'un fichier (tronqué à 64 Ko).
func (ss *ScannerServer) loupeContent(c *gin.Context) {
	path := c.Query("path")
	if path == "" {
		c.JSON(400, gin.H{"error": "paramètre 'path' requis"})
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		c.JSON(404, gin.H{"error": err.Error()})
		return
	}
	limit := len(data)
	if limit > 64*1024 {
		limit = 64 * 1024
	}
	c.JSON(200, gin.H{
		"file":    filepath.Base(path),
		"size":    len(data),
		"content": string(data[:limit]),
		"truncated": len(data) > 64*1024,
	})
}

// loupeQuery extrait des zones ciblées d'un fichier par coordonnées de balises.
// Format coords: "@question[0,3,7],@reponse[0]" → retourne le contenu de ces zones.
// Supporte les balises sémantiques pour les exports Claude JSON.
func (ss *ScannerServer) loupeQuery(c *gin.Context) {
	path := c.Query("path")
	coordsStr := c.Query("coords")
	if path == "" || coordsStr == "" {
		c.JSON(400, gin.H{"error": "paramètres 'path' et 'coords' requis"})
		return
	}

	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".json" {
		c.JSON(400, gin.H{"error": "loupe/query supporte uniquement les fichiers JSON pour le moment"})
		return
	}

	data, err := os.ReadFile(path)
	if err != nil {
		c.JSON(404, gin.H{"error": err.Error()})
		return
	}
	if len(data) > 100*1024*1024 {
		data = data[:100*1024*1024]
	}

	var raw interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		c.JSON(400, gin.H{"error": "JSON invalide: " + err.Error()})
		return
	}

	// Parser les coordonnées : "@question[0,3,7],@reponse[0]"
	type coord struct {
		balise  string
		indices []int
	}
	var coords []coord
	for _, part := range strings.Split(coordsStr, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		// Format: "@question[0,3,7]" ou "@question[*]"
		baliseEnd := strings.Index(part, "[")
		if baliseEnd < 0 {
			continue
		}
		balise := strings.TrimPrefix(part[:baliseEnd], "@")
		indicesStr := part[baliseEnd+1:]
		indicesStr = strings.TrimSuffix(indicesStr, "]")

		var indices []int
		if indicesStr == "*" {
			indices = nil // nil = tous
		} else {
			for _, s := range strings.Split(indicesStr, ",") {
				if idx, err := fmt.Sscanf(strings.TrimSpace(s), "%d", new(int)); err == nil && idx == 1 {
					var n int
					fmt.Sscanf(strings.TrimSpace(s), "%d", &n)
					indices = append(indices, n)
				}
			}
		}
		coords = append(coords, coord{balise, indices})
	}

	// Extraire le contenu par balise
	result := make(map[string][]string)
	for _, c := range coords {
		extracted := extractByBalise(raw, c.balise, c.indices)
		if len(extracted) > 0 {
			result[c.balise] = extracted
		}
	}

	c.JSON(200, gin.H{
		"file":   filepath.Base(path),
		"coords": coordsStr,
		"zones":  result,
	})
}

// extractByBalise extrait du contenu d'un JSON Claude par balise sémantique.
// Balises reconnues : question, reponse, exploration, tool_use, thinking
func extractByBalise(raw interface{}, balise string, indices []int) []string {
	list, ok := raw.([]interface{})
	if !ok {
		return nil
	}

	var results []string
	itemIdx := 0

	for _, item := range list {
		conv, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		messages, _ := conv["chat_messages"].([]interface{})
		if messages == nil {
			continue
		}

		for _, msg := range messages {
			m, ok := msg.(map[string]interface{})
			if !ok {
				continue
			}
			sender, _ := m["sender"].(string)
			content, _ := m["content"].([]interface{})

			switch balise {
			case "question":
				if sender == "human" {
					if indices == nil || containsInt(indices, itemIdx) {
						text, _ := m["text"].(string)
						if text != "" {
							results = append(results, truncateStr(text, 500))
						}
					}
					itemIdx++
				}
			case "reponse":
				if sender == "assistant" {
					if indices == nil || containsInt(indices, itemIdx) {
						var sb strings.Builder
						for _, block := range content {
							b, _ := block.(map[string]interface{})
							if t, _ := b["type"].(string); t == "text" {
								sb.WriteString(b["text"].(string))
								sb.WriteString("\n")
							}
						}
						results = append(results, truncateStr(sb.String(), 1000))
					}
					itemIdx++
				}
			case "exploration", "tool_use":
				for _, block := range content {
					b, _ := block.(map[string]interface{})
					if t, _ := b["type"].(string); t == "tool_use" {
						if indices == nil || containsInt(indices, itemIdx) {
							name, _ := b["name"].(string)
							input, _ := b["input"].(map[string]interface{})
							inputStr := fmt.Sprintf("%v", input)
							results = append(results, fmt.Sprintf("%s: %s", name, truncateStr(inputStr, 200)))
						}
						itemIdx++
					}
				}
			case "thinking":
				for _, block := range content {
					b, _ := block.(map[string]interface{})
					if t, _ := b["type"].(string); t == "thinking" {
						if indices == nil || containsInt(indices, itemIdx) {
							text, _ := b["text"].(string)
							results = append(results, truncateStr(text, 500))
						}
						itemIdx++
					}
				}
			}
		}
	}
	return results
}

func containsInt(slice []int, val int) bool {
	for _, v := range slice {
		if v == val {
			return true
		}
	}
	return false
}

func truncateStr(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) > maxLen {
		return s[:maxLen] + "…"
	}
	return s
}

// ── Loupe Session — état de navigation ──────────────────────────────────

type LoupeSession struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Position int    `json:"position"` // dernière balise @question lue
	Created  int64  `json:"created"`
}

// SearchSession — token de recherche avec carnet de navigation
type SearchSession struct {
	ID          string              `json:"id"`
	Query       string              `json:"query"`
	Results     []SearchHit         `json:"results"`
	Path        []SearchStep        `json:"path"`
	Notebook    string              `json:"notebook"`
	Position    int                 `json:"position"`
	VectorCache []CachedVector      `json:"vector_cache,omitempty"` // 🆕 mini-RAG local
	Created     int64               `json:"created"`
}

type CachedVector struct {
	Chunk     string    `json:"chunk"`
	Embedding []float32 `json:"embedding"`
	Source    string    `json:"source"`   // "result[0]" ou "loupe:@question[3]"
	Score     float64   `json:"score"`    // score cosinus de la dernière query
}

type SearchHit struct {
	Index      int     `json:"index"`
	NoteID     string  `json:"note_id"`
	Title      string  `json:"title"`
	Chunk      string  `json:"chunk"`
	Score      float64 `json:"score"`
	Library    string  `json:"library"`
	Explored   bool    `json:"explored"`
}

type SearchStep struct {
	Action string `json:"action"` // "explore", "scope", "jump", "annotate"
	Coords string `json:"coords"`
	Note   string `json:"note,omitempty"` // annotation Geppetto
}

var loupeSessions = make(map[string]*LoupeSession)
var searchSessions = make(map[string]*SearchSession)

// loupeSession crée ou restaure un token de session Loupe.
func (ss *ScannerServer) loupeSession(c *gin.Context) {
	action := c.Query("action") // "start" | "info"
	sessionID := c.Query("session")

	if action == "info" && sessionID != "" {
		s, ok := loupeSessions[sessionID]
		if !ok {
			c.JSON(404, gin.H{"error": "session introuvable"})
			return
		}
		c.JSON(200, s)
		return
	}

	// start : créer une nouvelle session
	id := fmt.Sprintf("loupe_%d", len(loupeSessions)+1)
	s := &LoupeSession{
		ID:      id,
		Created: time.Now().Unix(),
	}
	loupeSessions[id] = s
	c.JSON(201, s)
}

// loupeSessionJump navigue dans une session par saut de balise.
// Body: {"session": "loupe_1", "jump": "@question[3]"}
func (ss *ScannerServer) loupeSessionJump(c *gin.Context) {
	var req struct {
		Session string `json:"session"`
		Jump    string `json:"jump"`    // "@question[3]" ou "@question[3:7]"
		Path    string `json:"path"`    // optionnel : change de fichier
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "session et jump requis"})
		return
	}

	s, ok := loupeSessions[req.Session]
	if !ok {
		c.JSON(404, gin.H{"error": "session introuvable"})
		return
	}

	// Si path fourni → changer de fichier (saut inter-fichier)
	if req.Path != "" {
		s.Path = req.Path
	}

	if s.Path == "" {
		c.JSON(400, gin.H{"error": "aucun fichier ouvert — utiliser loupe_session avec path"})
		return
	}

	// Extraire la balise et les indices
	coords := "@" + req.Jump // uniformiser le format
	result := loupeQueryFile(s.Path, coords)
	result["session"] = req.Session

	// Mettre à jour la position
	if zones, ok := result["zones"].(map[string][]string); ok {
		for _, extraits := range zones {
			s.Position += len(extraits)
		}
	}

	c.JSON(200, result)
}

// loupeScope extrait une plage continue de balises.
// GET /loupe/scope?path=...&scope=@question[3:7]
func (ss *ScannerServer) loupeScope(c *gin.Context) {
	path := c.Query("path")
	scopeStr := c.Query("scope")
	if path == "" || scopeStr == "" {
		c.JSON(400, gin.H{"error": "path et scope requis (ex: scope=@question[3:7])"})
		return
	}
	result := loupeQueryFile(path, scopeStr)
	c.JSON(200, result)
}

// loupeQueryFile est la fonction interne partagée par loupeQuery, loupeScope, loupeSessionJump.
func loupeQueryFile(path string, coordsStr string) gin.H {
	data, err := os.ReadFile(path)
	if err != nil {
		return gin.H{"error": err.Error()}
	}
	if len(data) > 100*1024*1024 {
		data = data[:100*1024*1024]
	}

	var raw interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return gin.H{"error": "JSON invalide"}
	}

	type coord struct {
		balise  string
		indices []int // nil = tous
	}
	var coords []coord

	for _, part := range strings.Split(coordsStr, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		baliseEnd := strings.Index(part, "[")
		if baliseEnd < 0 {
			continue
		}
		balise := strings.TrimPrefix(part[:baliseEnd], "@")
		indicesStr := part[baliseEnd+1:]
		indicesStr = strings.TrimSuffix(indicesStr, "]")

		var indices []int
		switch {
		case indicesStr == "*":
			indices = nil
		case strings.Contains(indicesStr, ":"):
			// Plage : "3:7" → indices 3,4,5,6,7
			parts := strings.SplitN(indicesStr, ":", 2)
			var start, end int
			fmt.Sscanf(parts[0], "%d", &start)
			fmt.Sscanf(parts[1], "%d", &end)
			for i := start; i <= end; i++ {
				indices = append(indices, i)
			}
		default:
			for _, s := range strings.Split(indicesStr, ",") {
				var n int
				fmt.Sscanf(strings.TrimSpace(s), "%d", &n)
				indices = append(indices, n)
			}
		}
		coords = append(coords, coord{balise, indices})
	}

	result := make(map[string][]string)
	for _, c := range coords {
		extracted := extractByBalise(raw, c.balise, c.indices)
		if len(extracted) > 0 {
			result[c.balise] = extracted
		}
	}

	return gin.H{
		"file":   filepath.Base(path),
		"coords": coordsStr,
		"zones":  result,
	}
}

// ── Search Session — recherche sémantique + Loupe + carnet ──────────────

// loupeSearchStart crée un token de recherche avec résultats RAG.
// Accepte rag_url optionnel pour pointer vers un autre Cœur (bridge inter-Cœurs).
func (ss *ScannerServer) loupeSearchStart(c *gin.Context) {
	var req struct {
		Query     string `json:"query"`
		LibraryID string `json:"library_id"`
		RAGURL    string `json:"rag_url"` // optionnel : ex "http://192.168.1.37:8000"
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Query == "" {
		c.JSON(400, gin.H{"error": "query requis"})
		return
	}

	ragBase := req.RAGURL
	if ragBase == "" {
		ragBase = "http://localhost:8000"
	}
	ragURL := fmt.Sprintf("%s/api/rag/search", ragBase)
	ragBody := fmt.Sprintf(`{"query":"%s","top_k":10}`, req.Query)
	resp, err := http.Post(ragURL, "application/json", strings.NewReader(ragBody))
	
	id := fmt.Sprintf("search_%d", len(searchSessions)+1)
	var hits []SearchHit

	if err == nil {
		defer resp.Body.Close()
		var ragResult struct {
			Results []struct {
				NoteID      string  `json:"note_id"`
				Title       string  `json:"title"`
				Chunk       string  `json:"chunk"`
				Score       float64 `json:"score"`
				LibraryName string  `json:"library_name"`
			} `json:"results"`
		}
		json.NewDecoder(resp.Body).Decode(&ragResult)
		for i, r := range ragResult.Results {
			hits = append(hits, SearchHit{
				Index: i, NoteID: r.NoteID, Title: r.Title,
				Chunk: truncateStr(r.Chunk, 200), Score: r.Score, Library: r.LibraryName,
			})
		}
	}

	s := &SearchSession{
		ID: id, Query: req.Query, Results: hits,
		Position: -1, Created: time.Now().Unix(),
	}
	searchSessions[id] = s
	c.JSON(201, s)
}

// loupeSearchExplore marque un résultat comme exploré et navigue via Loupe.
func (ss *ScannerServer) loupeSearchExplore(c *gin.Context) {
	var req struct {
		Session string `json:"session"`
		Index   int    `json:"index"`
		Path    string `json:"path"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "session et index requis"})
		return
	}
	s, ok := searchSessions[req.Session]
	if !ok || req.Index < 0 || req.Index >= len(s.Results) {
		c.JSON(404, gin.H{"error": "session ou index invalide"})
		return
	}

	s.Results[req.Index].Explored = true
	s.Position = req.Index
	s.Path = append(s.Path, SearchStep{Action: "explore", Coords: fmt.Sprintf("result[%d]", req.Index)})

	// 🆕 Mini-RAG : embeder automatiquement le chunk exploré
	hit := s.Results[req.Index]
	if hit.Chunk != "" {
		go func() {
			vec, err := embedText(hit.Chunk)
			if err == nil {
				s.VectorCache = append(s.VectorCache, CachedVector{
					Chunk: hit.Chunk, Embedding: vec,
					Source: fmt.Sprintf("result[%d]", req.Index),
				})
			}
		}()
	}

	coords := c.Query("coords")
	if coords != "" && req.Path != "" {
		result := loupeQueryFile(req.Path, coords)
		result["session"] = s.ID
		result["position"] = s.Position
		c.JSON(200, result)
		return
	}
	c.JSON(200, gin.H{"session": s.ID, "position": s.Position, "remaining": countUnexplored(s.Results)})
}

// loupeSearchNotebook retourne le carnet de navigation.
func (ss *ScannerServer) loupeSearchNotebook(c *gin.Context) {
	s, ok := searchSessions[c.Query("session")]
	if !ok {
		c.JSON(404, gin.H{"error": "session introuvable"})
		return
	}
	var explored []SearchHit
	for _, h := range s.Results {
		if h.Explored { explored = append(explored, h) }
	}
	c.JSON(200, gin.H{"session": s.ID, "query": s.Query, "path": s.Path,
		"explored": len(explored), "total": len(s.Results), "remaining": countUnexplored(s.Results)})
}

func countUnexplored(hits []SearchHit) int {
	n := 0
	for _, h := range hits { if !h.Explored { n++ } }
	return n
}

// loupeSearchList retourne le registre de toutes les sessions de recherche.
func (ss *ScannerServer) loupeSearchList(c *gin.Context) {
	var sessions []gin.H
	for _, s := range searchSessions {
		sessions = append(sessions, gin.H{
			"id": s.ID, "query": s.Query,
			"explored": len(s.Path), "total": len(s.Results),
			"remaining": countUnexplored(s.Results),
			"created": s.Created,
		})
	}
	c.JSON(200, gin.H{"sessions": sessions, "count": len(sessions)})
}

// loupeSearchAnnotate permet à Geppetto d'annoter le carnet de recherche.
func (ss *ScannerServer) loupeSearchAnnotate(c *gin.Context) {
	var req struct {
		Session string `json:"session"`
		Note    string `json:"note"`    // annotation de Geppetto
		Coords  string `json:"coords"`  // optionnel : position dans les résultats
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Session == "" {
		c.JSON(400, gin.H{"error": "session et note requis"})
		return
	}
	s, ok := searchSessions[req.Session]
	if !ok {
		c.JSON(404, gin.H{"error": "session introuvable"})
		return
	}

	s.Notebook += fmt.Sprintf("\n[%s] %s", time.Now().Format("15:04"), req.Note)
	if req.Coords != "" {
		s.Notebook += fmt.Sprintf(" @%s", req.Coords)
	}
	s.Path = append(s.Path, SearchStep{Action: "annotate", Coords: req.Coords, Note: req.Note})

	c.JSON(200, gin.H{"session": s.ID, "notebook": s.Notebook, "path_len": len(s.Path)})
}

// loupeSearchQuery cherche dans le cache vectoriel LOCAL du token.
// Ne touche PAS le RAG global — contexte focalisé sur l'intention du token.
func (ss *ScannerServer) loupeSearchQuery(c *gin.Context) {
	var req struct {
		Session string `json:"session"`
		Query   string `json:"query"`
		TopK    int    `json:"top_k"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Session == "" || req.Query == "" {
		c.JSON(400, gin.H{"error": "session et query requis"})
		return
	}
	s, ok := searchSessions[req.Session]
	if !ok {
		c.JSON(404, gin.H{"error": "session introuvable"})
		return
	}
	if len(s.VectorCache) == 0 {
		c.JSON(200, gin.H{"session": s.ID, "results": nil, "message": "cache vectoriel vide — explorer des résultats d'abord"})
		return
	}
	if req.TopK <= 0 { req.TopK = 3 }

	// Embedder la query via Ollama
	queryVec, err := embedText(req.Query)
	if err != nil {
		c.JSON(500, gin.H{"error": "embedding échoué: " + err.Error()})
		return
	}

	// Cosine similarity contre le cache local
	type scored struct {
		Idx   int
		Score float64
	}
	var scores []scored
	for i, cv := range s.VectorCache {
		scores = append(scores, scored{i, cosineSimilarity(queryVec, cv.Embedding)})
	}
	sort.Slice(scores, func(i, j int) bool { return scores[i].Score > scores[j].Score })

	var results []gin.H
	for i := 0; i < req.TopK && i < len(scores); i++ {
		cv := s.VectorCache[scores[i].Idx]
		results = append(results, gin.H{
			"chunk":  truncateStr(cv.Chunk, 200),
			"source": cv.Source,
			"score":  scores[i].Score,
		})
		// Mettre à jour le score dans le cache
		s.VectorCache[scores[i].Idx].Score = scores[i].Score
	}

	c.JSON(200, gin.H{
		"session":     s.ID,
		"query":       req.Query,
		"cache_size":  len(s.VectorCache),
		"results":     results,
	})
}

// loupeSearchPurge supprime un token et son cache vectoriel.
func (ss *ScannerServer) loupeSearchPurge(c *gin.Context) {
	var req struct {
		Session string `json:"session"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Session == "" {
		c.JSON(400, gin.H{"error": "session requis"})
		return
	}
	_, ok := searchSessions[req.Session]
	if !ok {
		c.JSON(404, gin.H{"error": "session introuvable"})
		return
	}
	delete(searchSessions, req.Session)
	c.JSON(200, gin.H{"purged": req.Session, "remaining": len(searchSessions)})
}

// cosineSimilarity entre deux vecteurs normalisés.
func cosineSimilarity(a, b []float32) float64 {
	if len(a) != len(b) { return 0 }
	var dot, normA, normB float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		normA += float64(a[i]) * float64(a[i])
		normB += float64(b[i]) * float64(b[i])
	}
	if normA == 0 || normB == 0 { return 0 }
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

// embedText appelle Ollama pour vectoriser un texte.
func embedText(text string) ([]float32, error) {
	body := fmt.Sprintf(`{"model":"nomic-embed-text","input":%q}`, text)
	req, _ := http.NewRequest("POST", "http://localhost:11434/api/embed", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil { return nil, err }
	defer resp.Body.Close()

	var result struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil { return nil, err }
	if len(result.Embeddings) == 0 { return nil, fmt.Errorf("embedding vide") }
	return result.Embeddings[0], nil
}

// ── Utilitaires ──────────────────────────────────────────────────────────

func inferFields(item interface{}) map[string]string {
	fields := make(map[string]string)
	if m, ok := item.(map[string]interface{}); ok {
		for k, v := range m {
			fields[k] = goType(v)
		}
	}
	return fields
}

func goType(v interface{}) string {
	switch val := v.(type) {
	case string:
		if len(val) > 100 {
			return "text"
		}
		return "string"
	case float64:
		if val == float64(int64(val)) {
			return "int"
		}
		return "float"
	case bool:
		return "bool"
	case []interface{}:
		return "array"
	case map[string]interface{}:
		return "dict"
	case nil:
		return "null"
	default:
		return fmt.Sprintf("%T", val)
	}
}

func measureNesting(v interface{}, depth int) int {
	maxDepth := depth
	switch val := v.(type) {
	case []interface{}:
		for _, item := range val {
			if d := measureNesting(item, depth+1); d > maxDepth {
				maxDepth = d
			}
		}
	case map[string]interface{}:
		for _, iv := range val {
			if d := measureNesting(iv, depth+1); d > maxDepth {
				maxDepth = d
			}
		}
	}
	return maxDepth
}

func countTags(text string) map[string]int {
	tags := make(map[string]int)
	remaining := text
	for {
		start := strings.Index(remaining, "<")
		if start < 0 {
			break
		}
		remaining = remaining[start+1:]
		end := strings.IndexAny(remaining, " />\n	")
		if end > 0 {
			tag := remaining[:end]
			if tag != "" && tag[0] != '/' && tag[0] != '?' && tag[0] != '!' {
				tags[tag]++
			}
			close := strings.Index(remaining, ">")
			if close >= 0 {
				remaining = remaining[close+1:]
			}
		} else {
			remaining = remaining[1:]
		}
	}
	return tags
}

func countAttributes(text string) map[string]int {
	attrs := make(map[string]int)
	remaining := text
	for {
		tagStart := strings.Index(remaining, "<")
		if tagStart < 0 {
			break
		}
		tagContent := remaining[tagStart+1:]
		close := strings.Index(tagContent, ">")
		if close < 0 {
			break
		}
		inside := tagContent[:close]
		parts := strings.Fields(inside)
		for _, p := range parts {
			if idx := strings.Index(p, "="); idx > 0 {
				attrName := p[:idx]
				if attrName != "" && ((attrName[0] >= 'a' && attrName[0] <= 'z') || (attrName[0] >= 'A' && attrName[0] <= 'Z')) {
					attrs[attrName]++
				}
			}
		}
		remaining = tagContent[close+1:]
	}
	return attrs
}

func countWords(text string) int {
	return len(strings.Fields(text))
}

func countNumbers(text string) int {
	count := 0
	fields := strings.Fields(text)
	for _, f := range fields {
		hasDigit := false
		for _, c := range f {
			if c >= '0' && c <= '9' {
				hasDigit = true
				break
			}
		}
		if hasDigit {
			digits := 0
			for _, c := range f {
				if c >= '0' && c <= '9' {
					digits++
				}
			}
			if digits >= len(f)/2 {
				count++
			}
		}
	}
	return count
}
