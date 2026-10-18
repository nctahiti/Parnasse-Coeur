package api

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/agent"
	"github.com/nicol/parnasse-backend/internal/agent/etabli"
	"github.com/nicol/parnasse-backend/internal/embedworker"
	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/rag"
	"github.com/nicol/parnasse-backend/internal/seed"
	"github.com/nicol/parnasse-backend/internal/contextbuilder"
	"github.com/nicol/parnasse-backend/internal/storage"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// ============================================================================
// API Server
// ============================================================================

type Server struct {
	router           *gin.Engine
	storage          *storage.FileStorage
	agent            *agent.Agent
	indexer          *rag.Indexer
	jardinier        *agent.Jardinier
	transcriber      models.Transcriber // Singularité - NoopTranscriber par défaut
	dataPath         string
	webuiPath        string                  // Chemin vers le build Flutter web (Parnasse-reflet)
	contextBuilder   *contextbuilder.Builder
	etabli           *etabli.Établi          // Établi de Geppetto — atelier persistant
	trainingStore    *TrainingStore          // Paires (strokes, texte) du protocole guidé

	// WorkerManager - orchestre les workers d'embedding (Pénélope etc.)
	workerManager     *embedworker.WorkerManager
	workerDownloader  *embedworker.Downloader
	embedderURL       string                  // URL courante de l'embedder (pour le status)

	// ModelsRegistry — registre central des profils de modèles
	modelsRegistry    models.ModelsRegistry

	// ⛪ LE FIL DE DISCUSSION — la conversation d'une note s'écrit d'un seul
	// geste (le chat Flutter et la coche peuvent coucher en même temps).
	convMu            sync.Mutex
}

func NewServer(dataPath, ollamaURL, ollamaModel string) *Server {
	return NewServerWithRAGBuffer(dataPath, ollamaURL, ollamaModel, 1024)  // Default 1024
}

func NewServerWithRAGBuffer(dataPath, ollamaURL, ollamaModel string, ragBufferSize int) *Server {
	gin.SetMode(gin.ReleaseMode)

	router := gin.Default()

	// CORS â€" autorise Flutter web et tout client local en dev
	router.Use(func(c *gin.Context) {
		origin := c.Request.Header.Get("Origin")
		if origin != "" {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization")
			c.Header("Access-Control-Max-Age", "86400")
		}
		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}
		c.Next()
	})

	fs := storage.NewFileStorage(dataPath)
	ollamaClient := agent.NewOllamaClient(ollamaURL, ollamaModel)
	ag := agent.NewAgent(ollamaClient)

	// Injecter le storage dans l'agent (lecture de notes pour contexte)
	ag.SetStorage(fs)
	// Prompts systÃ ̈me Ã©ditables â€" lus depuis agent_prompts.json
	ag.SetPromptLoader(fs)

	// Persister la mÃ©moire agent dans le dossier data
	ag.SetMemoryPath(dataPath + "/.agent_memory.json")

	ollamaURLenv := ollamaURL
	if ollamaURLenv == "" {
		ollamaURLenv = "http://localhost:11434"
	}
	embedder := rag.NewEmbedder(ollamaURLenv, "nomic-embed-text")
	ragIndex := rag.NewIndex(dataPath + "/.rag_index.json")
	indexer := rag.NewIndexer(embedder, ragIndex, ragBufferSize)
	indexer.Start()

	// Pre-warm embedder: rÃ©duit le cold-start de ~1380ms Ã  ~50ms
	go func() {
		time.Sleep(2 * time.Second)
		embedder.Embed("warmup")
		log.Println("[RAG] Embedder pre-warmed")
	}()
	ag.SetRAG(rag.NewRAGContext(indexer))

	// Getter dynamique des settings â€" relit le fichier Ã  chaque requÃate
	// Geppetto s'adapte sans redÃ©marrage quand l'utilisateur change les settings
	ag.SetSettingsLoader(func() models.AgentSettings {
		s, err := fs.LoadAgentSettings()
		if err != nil {
			return models.DefaultSettings()
		}
		return s
	})

	// Jardinier — enrichissement sémantique automatique au POST note
	// Utilise son propre profil depuis le registre des modèles.
	// Le registre est relu depuis le disque à chaque appel pour que les
	// changements via PUT /api/models/registry soient pris en compte sans redémarrage.
	reg, _ := models.LoadModelsRegistry(dataPath) // pour le server struct
	jardinierProvider := agent.NewNetworkProvider()
	jardinierSettingsFn := func() models.AgentSettings {
		regFile, err := models.LoadModelsRegistry(dataPath)
		if err == nil {
			if profile, pErr := regFile.GetDefaultProfile("summarizer"); pErr == nil {
				return models.AgentSettingsFromProfile(profile)
			}
		}
		return models.AgentSettings{
			Provider:    "network",
			Model:       "llama3.2",
			EndpointURL: "http://localhost:11434",
			Temperature: 0.1,
			MaxTokens:   2048,
			NCtx:        4096,
		}
	}
	jard := agent.NewJardinier(fs, indexer, jardinierProvider, jardinierSettingsFn)

	// Aligne l'activation sur le registre (source de vérité)
	if reg, err := models.LoadModelsRegistry(dataPath); err == nil {
		if profile, pErr := reg.GetDefaultProfile("summarizer"); pErr == nil {
			jard.SetEnabled(profile.Enabled)
		} else {
			jard.SetEnabled(true)
		}
	} else {
		jard.SetEnabled(true)
	}
	jard.Start()

	// WorkerManager - orchestre Pénélope et les workers d'embedding
	wmCfg := embedworker.DefaultConfig
	wmCfg.DataDir = dataPath
	workerMgr := embedworker.NewWorkerManager(wmCfg)

	// Downloader - télécharge les modèles ONNX depuis HuggingFace
	downloader := embedworker.NewDownloader(dataPath)
	workerMgr.SetCallbacks(
		embedworker.OnEmbedderReady(embedder), // Bascule vers Pénélope dès qu'elle est prête
		nil,
	)

	// Brancher le WorkerManager comme lazy loader pour Pénélope.
	// Chaque Embed() réveille Pénélope si elle dort, et chaque appel
	// repousse le timer d'idle shutdown de 5 minutes.
	embedder.SetEnsureReady(workerMgr.EnsureReady)
	workerMgr.SetBinary(
		embedworker.DefaultBinaryPath(dataPath),
		filepath.Join(dataPath, "models", "nomic-embed-text-v1.5.onnx"),
	)
	workerMgr.StartIdleShutdown(5 * time.Minute)

	server := &Server{
		router:          router,
		storage:         fs,
		agent:           ag,
		indexer:         indexer,
		jardinier:       jard,
		transcriber:     models.NewSingulariteTranscriber(os.Getenv("SINGULARITE_URL")),
		dataPath:        dataPath,
		webuiPath:       filepath.Join(filepath.Dir(os.Args[0]), "webui"),
		contextBuilder:  contextbuilder.NewBuilder(contextbuilder.DefaultConfig()),
		workerManager:   workerMgr,
		workerDownloader: downloader,
		embedderURL:     embedder.BaseURL(),
		modelsRegistry:  reg,
	}

	// Initialiser l'Établi de Geppetto
	if et, err := etabli.New(fs); err != nil {
		log.Printf("[Établi] Échec de l'initialisation: %v", err)
	} else {
		server.etabli = et
		log.Printf("[Établi] Bibliothèque %s prête", et.LibraryID()[:8])
	}

	server.registerRoutes()
	server.registerWorkerRoutes()
	server.registerScannerRoutes()

	// Pré-téléchargement du modèle par défaut en arrière-plan
	if len(embedworker.PénélopeModels) > 0 {
		go func() {
			ref := embedworker.PénélopeModels[0]
			if cached, _ := downloader.IsCached(ref); !cached {
				log.Printf("[WorkerManager] Téléchargement du modèle %s en arrière-plan...", ref.Filename)
				path, err := downloader.Download(ref, nil)
				if err != nil {
					log.Printf("[WorkerManager] Pré-téléchargement échoué: %v", err)
					return
				}
				log.Printf("[WorkerManager] Modèle prêt: %s", path)
			}
		}()
	}

	return server
}

// llmLogs retourne le buffer des appels LLM (DeepSeek, Ollama…) pour le debug Flutter.
func (s *Server) llmLogs(c *gin.Context) {
	entries := agent.GlobalLLMLog.GetAll()
	// Inverser l'ordre pour avoir le plus récent en premier
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	c.JSON(200, gin.H{
		"count":   len(entries),
		"entries": entries,
	})
}

// clearLLMLogs vide le buffer des appels LLM.
func (s *Server) clearLLMLogs(c *gin.Context) {
	agent.GlobalLLMLog.Clear()
	c.JSON(200, gin.H{"status": "cleared"})
}

func (s *Server) memStats(c *gin.Context) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	c.JSON(200, gin.H{
		"alloc_mb":       m.Alloc / 1024 / 1024,
		"total_alloc_mb": m.TotalAlloc / 1024 / 1024,
		"sys_mb":         m.Sys / 1024 / 1024,
		"heap_inuse_mb":  m.HeapInuse / 1024 / 1024,
		"heap_objects":   m.HeapObjects,
		"gc_cycles":      m.NumGC,
		"last_gc":        time.Since(time.Unix(0, int64(m.LastGC))).String(),
		"goroutines":     runtime.NumGoroutine(),
		"num_cpu":        runtime.NumCPU(),
	})
}

func (s *Server) welcome(c *gin.Context) {
	html := `<!DOCTYPE html>
<html lang="fr">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>Parnasse - Cœur</title>
<style>
  *{margin:0;padding:0;box-sizing:border-box}
  body{font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;background:#0f0f12;color:#e0e0e6;line-height:1.6;max-width:800px;margin:0 auto;padding:2rem}
  h1{font-size:1.8rem;font-weight:600;margin-bottom:0.3rem;color:#f0f0f5}
  h2{font-size:1.2rem;font-weight:500;margin:1.5rem 0 0.5rem;color:#a0a0c0;border-bottom:1px solid #2a2a35;padding-bottom:0.3rem}
  p{margin-bottom:0.8rem;color:#b0b0bc}
  code{background:#1a1a24;color:#80cf88;padding:0.1rem 0.3rem;border-radius:3px;font-size:0.9em}
  .badge{display:inline-block;font-size:0.75rem;padding:0.15rem 0.5rem;border-radius:4px;font-weight:500}
  .badge-on{background:#1a3a1a;color:#60c060;border:1px solid #206020}
  .badge-off{background:#3a1a1a;color:#c06060;border:1px solid #602020}
  .stat-grid{margin:0.5rem 0;padding:1rem}
  .stat{display:flex;justify-content:space-between;border-bottom:1px solid #2a2a35;padding:0.3rem 0}
  .stat:last-child{border-bottom:none}
  .stat-label{color:#8888a8}
  .stat-value{color:#e0e0e6;font-weight:500}
  .endpoint{background:#1a1a24;padding:0.6rem 1rem;margin:0.3rem 0;border-radius:6px;border-left:3px solid #4a4a6a}
  .endpoint .method{display:inline-block;font-weight:600;width:5rem;color:#6ab0e0}
  .endpoint .path{color:#e0e0e6}
  .endpoint .desc{color:#8888a8;font-size:0.85rem;margin-left:5rem}
  .section-api{border-left-color:#60a0e0}
  .section-library{border-left-color:#60c080}
  .section-rag{border-left-color:#e0c060}
  .section-agent{border-left-color:#e06060}
  a{color:#80afe0;text-decoration:none}
  a:hover{color:#a0cff0;text-decoration:underline}
  .footer{margin-top:3rem;padding-top:1rem;border-top:1px solid #2a2a35;font-size:0.8rem;color:#606078}
</style>
</head>
<body>
<h1>🧭 Parnasse - Cœur</h1>
<p>Port 8008 · API REST · Serveur de bibliothèque + RAG vectoriel</p>

<h2>État <span id="loading">🔄</span></h2>
<pre id="rawStatus" style="background:#1a1a24;padding:0.8rem;border-radius:6px;font-size:0.85rem;overflow-x:auto"></pre>
<div id="statGrid" class="stat-grid" style="background:#1a1a24;border-radius:8px"></div>

<h2>Santé</h2>
<div id="health">Chargement...</div>

<script>
fetch('/api/rag/status').then(r=>r.json()).then(s=>{
  document.getElementById('loading').style.display='none';
  const status = document.getElementById('rawStatus');
  status.textContent = JSON.stringify(s, null, 2);
  const grid = document.getElementById('statGrid');
  grid.innerHTML = '';
  const items = [
    ['📊 Notes indexées', s.indexed_notes],
    ['🔌 Embedder', s.embedder + (s.embedder_url ? ' ('+s.embedder_url+')' : '')],
    ['📦 Buffer RAG', s.buffer_usage+'/'+s.buffer_capacity],
    ['⚙ Workers', s.embed_workers+' embed + '+s.tagger_workers+' tagger'],
  ];
  items.forEach(([label, val]) => {
    const row = document.createElement('div'); row.className = 'stat';
    row.innerHTML = '<span class="stat-label">'+label+'</span><span class="stat-value">'+val+'</span>';
    grid.appendChild(row);
  });
});
fetch('/health').then(r=>r.json()).then(h=>{
  document.getElementById('health').innerHTML = h.status === 'ok'
    ? '<span class="badge badge-on">✅ OK</span>'
    : '<span class="badge badge-off">❌ '+h.status+'</span>';
}).catch(()=>{
  document.getElementById('health').innerHTML = '<span class="badge badge-off">❌ Injoignable</span>';
});
</script>

<h2>API - Bibliothèque</h2>
<div class="endpoint section-library"><span class="method">GET</span><span class="path">/api/libraries</span><div class="desc">Liste des bibliothèques</div></div>
<div class="endpoint section-library"><span class="method">POST</span><span class="path">/api/libraries</span><div class="desc">Créer une bibliothèque</div></div>
<div class="endpoint section-library"><span class="method">GET</span><span class="path">/api/libraries/:id/etageres</span><div class="desc">Étagères d'une bibliothèque</div></div>
<div class="endpoint section-library"><span class="method">GET</span><span class="path">/api/libraries/:id/etageres/:eid/blocs</span><div class="desc">Blocs d'une étagère</div></div>
<div class="endpoint section-library"><span class="method">POST</span><span class="path">/*/notes</span><div class="desc">Créer / lister / déplacer des notes</div></div>
<div class="endpoint section-library"><span class="method">POST</span><span class="path">/*/tas</span><div class="desc">Déposer dans le Tas</div></div>

<h2>API - RAG</h2>
<div class="endpoint section-rag"><span class="method">GET</span><span class="path">/api/rag/status</span><div class="desc">État index vectoriel</div></div>
<div class="endpoint section-rag"><span class="method">POST</span><span class="path">/api/rag/search</span><div class="desc">Recherche sémantique</div></div>
<div class="endpoint section-rag"><span class="method">POST</span><span class="path">/api/rag/similar</span><div class="desc">Voisins vectoriels</div></div>
<div class="endpoint section-rag"><span class="method">POST</span><span class="path">/api/rag/reindex</span><div class="desc">Reconstruire l'index</div></div>

<h2>API - Agent</h2>
<div class="endpoint section-agent"><span class="method">GET</span><span class="path">/api/agent/memory</span><div class="desc">Mémoire agent</div></div>
<div class="endpoint section-agent"><span class="method">POST</span><span class="path">/api/agent/chat</span><div class="desc">Conversation contextuelle</div></div>
<div class="endpoint section-agent"><span class="method">POST</span><span class="path">/api/agent/enrich</span><div class="desc">Enrichir une note</div></div>

<h2>Plates-formes</h2>
<p><a href="http://localhost:9999/">Scanner (9999)</a> - Index fichier</p>
<p><a href="http://localhost:8081/">Viewer (8081)</a> - Graphe voisins</p>

<div class="footer">
Parnasse · Cœur · Calliope · 2026
</div>
</body>
</html>`
	c.Data(200, "text/html; charset=utf-8", []byte(html))
}

// ============================================================================
// /help - carte des ports et services
//
// Chaque port est un lieu. Chaque endpoint est une porte.
// Cette page est le compas de Parnasse.
// ============================================================================

func (s *Server) helpPage(c *gin.Context) {
	html := `<!DOCTYPE html>
<html lang="fr">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>Parnasse - Carte des ports</title>
<style>
  *{margin:0;padding:0;box-sizing:border-box}
  body{font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;background:#0f0f12;color:#e0e0e6;line-height:1.6;max-width:960px;margin:0 auto;padding:2rem}
  h1{font-size:1.8rem;font-weight:600;margin-bottom:0.3rem;color:#f0f0f5}
  h2{font-size:1.2rem;font-weight:500;margin:1.5rem 0 0.5rem;color:#a0a0c0;border-bottom:1px solid #2a2a35;padding-bottom:0.3rem}
  h3{font-size:1rem;font-weight:500;margin:1rem 0 0.3rem;color:#c0c0d8}
  p{margin-bottom:0.8rem;color:#b0b0bc}
  code{background:#1a1a24;color:#80cf88;padding:0.1rem 0.3rem;border-radius:3px;font-size:0.9em}
  .port-card{background:#1a1a24;border-radius:8px;padding:1rem;margin:0.8rem 0;border-left:3px solid #4a4a6a}
  .port-card .port{font-size:1.1rem;font-weight:600;color:#c0e0ff}
  .port-card .service{color:#80cf88;font-size:0.85rem}
  .port-card .desc{color:#8888a8;font-size:0.9rem;margin-top:0.3rem}
  .section-header{border-left:3px solid;padding-left:0.8rem;margin:1.2rem 0 0.5rem}
  .section-header .title{font-size:1.1rem;font-weight:600;color:#f0f0f5}
  .section-header .sub{font-size:0.85rem;color:#8888a8}
  .endpoint{background:#1a1a24;padding:0.5rem 0.8rem;margin:0.2rem 0;border-radius:4px;font-size:0.85rem}
  .endpoint .method{display:inline-block;font-weight:600;width:4.5rem;color:#6ab0e0}
  .endpoint .path{color:#e0e0e6}
  .endpoint .desc{color:#8888a8;font-size:0.8rem;margin-left:4.5rem}
  .tag{display:inline-block;font-size:0.7rem;padding:0.05rem 0.4rem;border-radius:3px;margin-left:0.3rem;vertical-align:middle}
  .tag-worker{background:#1a3a1a;color:#60c060;border:1px solid #206020}
  .tag-system{background:#3a1a3a;color:#c060c0;border:1px solid #602060}
  .tag-lib{background:#1a2a3a;color:#60a0e0;border:1px solid #204060}
  .tag-rag{background:#3a3a1a;color:#e0c060;border:1px solid #604020}
  .tag-agent{background:#3a1a1a;color:#e06060;border:1px solid #602020}
  .footer{margin-top:3rem;padding-top:1rem;border-top:1px solid #2a2a35;font-size:0.8rem;color:#606078}
</style>
</head>
<body>
<h1>🧭 Parnasse - Carte des ports</h1>
<p>Les lieux et les portes du système.</p>

<h2>📡 Ports</h2>

<div class="port-card" style="border-left-color:#60a0e0">
  <div class="port">8008</div>
  <div class="service">Cœur - API REST</div>
  <div class="desc">Le cœur de Parnasse. Expose la bibliothèque, le RAG, l'agent, les workers. Point d'entrée unique pour le client Flutter et le web.</div>
</div>

<div class="port-card" style="border-left-color:#60c080">
  <div class="port">8010</div>
  <div class="service">Pénélope - Embedding vectoriel</div>
  <div class="desc">L'araignée tisseuse de toiles vectorielles. Transforme le texte en vecteurs. Mode OpenAI-compatible (POST /v1/embeddings). Supporte NPU auto-détecté (DirectML, QNN, NNAPI, CoreML, CPU fallback).</div>
</div>

<div class="port-card" style="border-left-color:#e08060">
  <div class="port">9999</div>
  <div class="service">Scanner Parnasse - Indexation fichier</div>
  <div class="desc">Indexe les fichiers du workspace dans un index vectoriel + BM25. Requêtes POST /search, /neighbors, /bridges, /recent. Watcher fond 300s.</div>
</div>

<h2>🔌 API - Cœur (:8008)</h2>

<div class="section-header" style="border-left-color:#60a0e0">
  <div class="title">📚 Bibliothèque</div>
  <div class="sub">Hiérarchie : bibliothèque → étagère → bloc → note</div>
</div>
<div class="endpoint"><span class="method">GET</span><span class="path">/api/libraries</span><span class="tag tag-lib">list</span><div class="desc">Liste des bibliothèques</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/api/libraries</span><span class="tag tag-lib">create</span><div class="desc">Créer une bibliothèque</div></div>
<div class="endpoint"><span class="method">GET</span><span class="path">/api/libraries/:id/etageres</span><span class="tag tag-lib">list</span><div class="desc">Étagères d'une bibliothèque</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/api/libraries/:id/etageres/:eid/blocs</span><span class="tag tag-lib">create</span><div class="desc">Créer un bloc</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/*/notes</span><span class="tag tag-lib">crud</span><div class="desc">CRUD notes (créer / lister / déplacer)</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/*/tas</span><span class="tag tag-lib">tas</span><div class="desc">Déposer dans le Tas</div></div>

<div class="section-header" style="border-left-color:#e0c060">
  <div class="title">🧠 RAG Vectoriel</div>
  <div class="sub">Recherche sémantique dans les notes</div>
</div>
<div class="endpoint"><span class="method">GET</span><span class="path">/api/rag/status</span><span class="tag tag-rag">status</span><div class="desc">État de l'index vectoriel</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/api/rag/search</span><span class="tag tag-rag">search</span><div class="desc">Recherche sémantique</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/api/rag/similar</span><span class="tag tag-rag">similar</span><div class="desc">Voisins vectoriels d'une note</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/api/rag/reindex</span><span class="tag tag-rag">reindex</span><div class="desc">Reconstruire l'index</div></div>

<div class="section-header" style="border-left-color:#e06060">
  <div class="title">🤖 Agent</div>
  <div class="sub">Conversation contextuelle et enrichissement</div>
</div>
<div class="endpoint"><span class="method">GET</span><span class="path">/api/agent/memory</span><span class="tag tag-agent">mem</span><div class="desc">Mémoire agent</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/api/agent/chat</span><span class="tag tag-agent">chat</span><div class="desc">Conversation contextuelle</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/api/agent/enrich</span><span class="tag tag-agent">enrich</span><div class="desc">Enrichir une note</div></div>
<div class="endpoint"><span class="method">GET</span><span class="path">/api/agent/settings</span><span class="tag tag-agent">cfg</span><div class="desc">Paramètres agent</div></div>
<div class="endpoint"><span class="method">PUT</span><span class="path">/api/agent/settings</span><span class="tag tag-agent">cfg</span><div class="desc">Modifier paramètres</div></div>

<div class="section-header" style="border-left-color:#60c080">
  <div class="title">🕷️ Workers</div>
  <div class="sub">Orchestration des workers d'embedding (WorkerManager)</div>
</div>
<div class="endpoint"><span class="method">GET</span><span class="path">/api/workers</span><span class="tag tag-worker">status</span><div class="desc">État de tous les workers (PID, uptime, requêtes)</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/api/workers/spawn</span><span class="tag tag-worker">spawn</span><div class="desc">Démarrer un worker d'embedding</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/api/workers/kill/:id</span><span class="tag tag-worker">stop</span><div class="desc">Arrêter un worker</div></div>
<div class="endpoint"><span class="method">GET</span><span class="path">/api/workers/downloads</span><span class="tag tag-worker">models</span><div class="desc">Modèles ONNX disponibles</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/api/workers/download</span><span class="tag tag-worker">dl</span><div class="desc">Télécharger un modèle ONNX</div></div>
<div class="endpoint"><span class="method">GET</span><span class="path">/api/workers/cache</span><span class="tag tag-worker">cache</span><div class="desc">Contenu du cache modèle</div></div>
<div class="endpoint"><span class="method">POST</span><span class="path">/api/workers/clean</span><span class="tag tag-worker">clean</span><div class="desc">Nettoyer le cache</div></div>

<div class="section-header" style="border-left-color:#80a0c0">
  <div class="title">⚙️ Système</div>
  <div class="sub">Méta-endpoints</div>
</div>
<div class="endpoint"><span class="method">GET</span><span class="path">/</span><span class="tag tag-system">home</span><div class="desc">Page d'accueil</div></div>
<div class="endpoint"><span class="method">GET</span><span class="path">/health</span><span class="tag tag-system">ping</span><div class="desc">Healthcheck simple (status: ok)</div></div>
<div class="endpoint"><span class="method">GET</span><span class="path">/help</span><span class="tag tag-system">map</span><div class="desc">Cette page - carte des ports et endpoints</div></div>
<div class="endpoint"><span class="method">GET</span><span class="path">/command</span><span class="tag tag-system">map</span><div class="desc">Synonyme de /help</div></div>

<h2>🔧 Services externes</h2>

<div class="port-card" style="border-left-color:#8080a0">
  <div class="port">11434</div>
  <div class="service">Ollama (fallback)</div>
  <div class="desc">Utilisé comme source d'embedding de secours si Pénélope est absente. Héberge aussi les modèles LLM pour l'agent Geppetto.</div>
</div>

<div class="footer">
Parnasse · Cœur :8008 · Pénélope :8010 · Scanner :9999 · 2026
</div>
</body>
</html>`
	c.Data(200, "text/html; charset=utf-8", []byte(html))
}

func (s *Server) registerRoutes() {
	s.router.GET("/", s.welcome)
	s.router.GET("/health", func(c *gin.Context) {
		c.JSON(200, gin.H{"status": "ok"})
	})
	s.router.GET("/api/debug/mem", s.memStats)
	s.router.GET("/api/debug/llm-logs", s.llmLogs)
	s.router.DELETE("/api/debug/llm-logs", s.clearLLMLogs)
	s.router.GET("/help", s.helpPage)
	s.router.GET("/command", s.helpPage)

	// Fichiers attachÃ©s â€" servis directement depuis BasePath
	// GET /api/files/{chemin/relatif/vers/fichier.pdf}
	s.router.GET("/api/files/*filepath", func(c *gin.Context) {
		rel := strings.TrimPrefix(c.Param("filepath"), "/")
		abs := filepath.Join(s.storage.BasePath(), rel)
		// SÃ©curitÃ© : on s'assure que le chemin rÃ©solu reste dans BasePath
		if !strings.HasPrefix(abs, s.storage.BasePath()) {
			c.JSON(http.StatusForbidden, gin.H{"error": "accÃ ̈s interdit"})
			return
		}
		c.File(abs)
	})

	// ========== LIBRARIES ==========
	s.router.GET("/api/libraries", s.listLibraries)
	s.router.POST("/api/libraries", s.createLibrary)
	s.router.GET("/api/libraries/:library_id", s.getLibrary)
	s.router.PUT("/api/libraries/:library_id", s.updateLibrary)
	s.router.DELETE("/api/libraries/:library_id", s.deleteLibrary)

	// ========== ETAGERES ==========
	s.router.GET("/api/libraries/:library_id/etageres", s.listEtageres)
	s.router.POST("/api/libraries/:library_id/etageres", s.createEtagere)
	s.router.GET("/api/libraries/:library_id/etageres/:etagere_id", s.getEtagere)

	// ========== BLOCS ==========
	s.router.GET("/api/libraries/:library_id/etageres/:etagere_id/blocs", s.listBlocs)
	s.router.POST("/api/libraries/:library_id/etageres/:etagere_id/blocs", s.createBloc)
	s.router.GET("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id", s.getBloc)
	s.router.PUT("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id", s.updateBloc)

	// ========== NOTES ==========
	s.router.GET("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/notes", s.listNotes)
	s.router.POST("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/notes", s.createNote)
	s.router.POST("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/notes/manuscript", s.createManuscriptNote)
	s.router.GET("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/notes/:note_id", s.getNote)
	s.router.PUT("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/notes/:note_id", s.updateNote)
	s.router.DELETE("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/notes/:note_id", s.deleteNote)

	// ========== AGENT ==========
	s.router.POST("/api/agent/message", s.frontendAgentChat)
	s.router.GET("/api/agent/memory", s.getAgentMemory)
	s.router.DELETE("/api/agent/memory", s.clearAgentMemory)
	s.router.POST("/api/agent/tags", s.createMemoryTag)

	// ========== MODEL REGISTRY ==========
	s.router.GET("/api/models/registry", s.getModelsRegistry)
	s.router.PUT("/api/models/registry", s.putModelsRegistry)

	// ========== SEARCH ==========
	s.router.GET("/api/search", s.search)
	s.router.GET("/api/libraries/:library_id/all-notes", s.getAllNotesFlat)
	s.router.GET("/api/libraries/:library_id/summary",        s.getLibrarySummary)
	s.registerSummaryRoutes() // GET /api/summaries/... (consultation par niveau)
	s.router.POST("/api/libraries/:library_id/purge-deleted",                           s.purgeDeleted)
	s.router.PATCH("/api/libraries/:library_id/etageres/reorder",                       s.reorderEtageres)
	s.router.PATCH("/api/libraries/:library_id/etageres/:etagere_id/blocs/reorder",     s.reorderBlocs)

	// ========== EXTENSIONS ==========
	// Ã‰tagÃ ̈res â€" update + soft-delete (dev-code)
	s.router.PUT("/api/libraries/:library_id/etageres/:etagere_id", s.updateEtagere)
	s.router.DELETE("/api/libraries/:library_id/etageres/:etagere_id", s.softDeleteEtagere)
	// Blocs â€" soft-delete
	s.router.DELETE("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id", s.softDeleteBloc)
	// Blocs — move entre étagères
	s.router.PATCH("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/move", s.moveBloc)
	// Notes — move
	s.router.POST("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/notes/:note_id/move", s.moveNote)
	s.router.POST("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/notes/:note_id/attach", s.attachSource)
	s.router.DELETE("/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/notes/:note_id/attach", s.detachSource)

	// ========== TAS ==========
	s.router.POST("/api/libraries/:library_id/etageres/:etagere_id/tas", s.depositIntoTas)

	// Bus agent Parnasse â†" Flutter
	s.router.POST("/api/agent/parnasse", s.parnasseMessage)
	s.router.GET("/api/agent/parnasse/pending", s.parnassePending)

	// --- Interface Flutter web (Parnasse-reflet) ---
	s.router.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/") ||
			strings.HasPrefix(c.Request.URL.Path, "/health") {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		filePath := filepath.Join(s.webuiPath, c.Request.URL.Path)
		if _, err := os.Stat(filePath); err == nil {
			c.File(filePath)
			return
		}
		indexPath := filepath.Join(s.webuiPath, "index.html")
		if _, err := os.Stat(indexPath); err == nil {
			c.File(indexPath)
			return
		}
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	})

	// ── Interface Flutter web (Parnasse-reflet) ────────────────────────────────
	// Sert le build web pour toutes les URLs qui ne matchent aucune route API.
	s.router.NoRoute(func(c *gin.Context) {
		// Ne pas intercepter les routes API (retournent 404 normalement)
		if strings.HasPrefix(c.Request.URL.Path, "/api/") ||
			strings.HasPrefix(c.Request.URL.Path, "/health") {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		// Servir le fichier depuis webui
		filePath := filepath.Join(s.webuiPath, c.Request.URL.Path)
		if _, err := os.Stat(filePath); err == nil {
			c.File(filePath)
			return
		}
		// Fallback : index.html (SPA routing)
		indexPath := filepath.Join(s.webuiPath, "index.html")
		if _, err := os.Stat(indexPath); err == nil {
			c.File(indexPath)
			return
		}
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	})
	s.router.POST("/api/agent/parnasse/reply", s.parnasseReply)

	// Miroir â€" pipeline ink (Le Miroir APK â†' Le CÅ"ur)
	s.registerTrainingRoutes()
	s.registerMiroirRoutes()
	s.registerCorrecteurRoutes()
	s.registerSettingsRoutes()
	s.registerSecretsRoutes()
	s.registerPromptRoutes()
	s.registerInspectRoutes()

	s.registerAttachmentRoutes()
	s.registerRAGRoutes()
	s.registerIntrospectionRoutes()
	s.registerAgentFrontendRoutes()
	s.registerV1Routes()
	s.registerLoopRoutes()
	s.registerEtabliRoutes()
	s.registerConversationRoutes()
	s.registerEnrichRoutes()
	s.registerBootstrapRoutes()
	s.registerRelationRoutes()
	s.registerContextBuilderRoutes()
	s.registerSerreRoutes()
	s.registerConstellationRoutes()
	s.registerPredictionRoutes()
	s.registerGlossaireRoutes()
}

func (s *Server) Start(port int) error {
	defer s.indexer.Stop()
	// Migration : garantir les Ã©tagÃ ̈res systÃ ̈me sur toutes les libraries existantes
	s.ensureSystemShelvesAllLibraries()
	// Seed : injecter le Terrier du Lapin au premier lancement
	s.runSeedIfNeeded()
	return s.router.Run(fmt.Sprintf(":%d", port))
}

func (s *Server) runSeedIfNeeded() {
	if err := seed.Run(s.storage, s.dataPath); err != nil {
		// Non-bloquant â€" le serveur dÃ©marre mÃame si le seed Ã©choue
		fmt.Printf("[Seed] erreur : %v\n", err)
	}
}

// ensureSystemShelvesAllLibraries initialise les Ã©tagÃ ̈res systÃ ̈me sur toutes
// les libraries existantes â€" migration silencieuse pour les libraries crÃ©Ã©es
// avant que EnsureSystemShelves soit appelÃ© Ã  la crÃ©ation.
func (s *Server) ensureSystemShelvesAllLibraries() {
	libs, err := s.storage.ListLibraries()
	if err != nil {
		return
	}
	for _, lib := range libs {
		if err := s.storage.EnsureSystemShelves(lib.ID); err != nil {
			// Non-bloquant : on log et on continue
			_ = err
		}
	}
}

// ============================================================================
// LIBRARIES Handlers
// ============================================================================

func (s *Server) listLibraries(c *gin.Context) {
	libraries, err := s.storage.ListLibraries()
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"count": len(libraries), "libraries": libraries})
}

func (s *Server) createLibrary(c *gin.Context) {
	var req struct {
		Name        string `json:"name" binding:"required"`
		Description string `json:"description"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request: name required"})
		return
	}

	lib, err := s.storage.CreateLibrary(req.Name, req.Description)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(201, lib)
}

func (s *Server) getLibrary(c *gin.Context) {
	libraryID := c.Param("library_id")
	lib, err := s.storage.LoadLibraryMetadata(libraryID)
	if err != nil {
		c.JSON(404, gin.H{"error": "Library not found"})
		return
	}
	c.JSON(200, lib)
}

func (s *Server) updateLibrary(c *gin.Context) {
	libraryID := c.Param("library_id")
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	lib, err := s.storage.UpdateLibrary(libraryID, req.Name, req.Description)
	if err != nil {
		c.JSON(404, gin.H{"error": "Library not found"})
		return
	}
	c.JSON(200, lib)
}

func (s *Server) deleteLibrary(c *gin.Context) {
	libraryID := c.Param("library_id")
	if err := s.storage.DeleteLibrary(libraryID); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(204, nil)
}

// ============================================================================
// ETAGERES Handlers
// ============================================================================

func (s *Server) listEtageres(c *gin.Context) {
	libraryID := c.Param("library_id")
	etageres, err := s.storage.ListEtageres(libraryID)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"count": len(etageres), "etageres": etageres})
}

func (s *Server) createEtagere(c *gin.Context) {
	libraryID := c.Param("library_id")
	var req struct {
		Title      string `json:"title" binding:"required"`
		CategoryID string `json:"category_id"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request: title required"})
		return
	}
	etagere, err := s.storage.CreateEtagere(libraryID, req.Title, req.CategoryID)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(201, etagere)
}

func (s *Server) getEtagere(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	etagere, err := s.storage.LoadEtagereMetadata(libraryID, etagereID)
	if err != nil {
		c.JSON(404, gin.H{"error": "Etagere not found"})
		return
	}
	c.JSON(200, etagere)
}

// ============================================================================
// BLOCS Handlers
// ============================================================================

func (s *Server) listBlocs(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocs, err := s.storage.ListBlocs(libraryID, etagereID)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"count": len(blocs), "blocs": blocs})
}

func (s *Server) createBloc(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	var req struct {
		Title    string `json:"title" binding:"required"`
		Category string `json:"category"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request: title required"})
		return
	}
	bloc, err := s.storage.CreateBloc(libraryID, etagereID, req.Title, req.Category)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(201, bloc)
}

func (s *Server) getBloc(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	bloc, err := s.storage.LoadBlocMetadata(libraryID, etagereID, blocID)
	if err != nil {
		c.JSON(404, gin.H{"error": "Bloc not found"})
		return
	}
	c.JSON(200, bloc)
}

func (s *Server) updateBloc(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	var req struct {
		Title    string `json:"title"`
		Pinned   bool   `json:"pinned"`
		Category string `json:"category"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}

	bloc, err := s.storage.LoadBlocMetadata(libraryID, etagereID, blocID)
	if err != nil {
		c.JSON(404, gin.H{"error": "Bloc not found"})
		return
	}
	if req.Title != "" {
		bloc.Title = req.Title
	}
	bloc.Pinned = req.Pinned
	if req.Category != "" {
		bloc.Category = req.Category
	}

	if err := s.storage.SaveBlocMetadata(libraryID, bloc); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, bloc)
}

// ============================================================================
// NOTES Handlers
// ============================================================================

func (s *Server) listNotes(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	notes, err := s.storage.ListNotes(libraryID, etagereID, blocID)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	// Filtre temporel : ?since=ISO8601 → retourne uniquement les notes modifiées après
	if sinceStr := c.Query("since"); sinceStr != "" {
		if since, parseErr := time.Parse(time.RFC3339, sinceStr); parseErr == nil {
			filtered := make([]models.Note, 0, len(notes))
			for _, n := range notes {
				if n.UpdatedDate.After(since) {
					filtered = append(filtered, n)
				}
			}
			notes = filtered
		}
	}

	// Tri : updated DESC (les plus fraîches en premier)
	sort.Slice(notes, func(i, j int) bool {
		return notes[i].UpdatedDate.After(notes[j].UpdatedDate)
	})

	c.JSON(200, gin.H{"count": len(notes), "notes": notes})
}

func (s *Server) createNote(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	var req struct {
		Title        string   `json:"title" binding:"required"`
		Content      string   `json:"content"`
		Tags         []string `json:"tags"`
		SourceFileType string   "json:\"source_file_type\""
		InsertAfter  *int     `json:"insert_after"` // nil â†' append, â‰¥0 â†' after this index
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request: title required"})
		return
	}
	insertIdx := -1 // default: append
	if req.InsertAfter != nil {
		insertIdx = *req.InsertAfter
	}
	note, err := s.storage.CreateNote(libraryID, etagereID, blocID, req.Title, req.Content, insertIdx)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	// Appliquer les tags sâ€TMils ont Ã©tÃ© fournis (CreateNote ne les gÃ ̈re pas)
	if req.SourceFileType != "" {
		note.SourceFileType = req.SourceFileType
	}
	if len(req.Tags) > 0 {
		note.Tags = req.Tags
		_ = s.storage.SaveNote(libraryID, etagereID, blocID, *note)
	}
	// Prisme Spatial : rÃ©soudre les noms pour enrichir le chunk
	et1, _ := s.storage.LoadEtagereMetadata(libraryID, etagereID)
	bl1, _ := s.storage.LoadBlocMetadata(libraryID, etagereID, blocID)
	semDesc1, _ := note.Metadata["semantic_desc"].(string)
	s.indexer.Submit(rag.IndexJob{
		NoteID:       note.ID,
		LibraryID:    libraryID,
		EtagereID:    etagereID,
		BlocID:       blocID,
		Title:        note.Title,
		EtagereTitle: et1.Title,
		BlocTitle:    bl1.Title,
		Content:      note.Content,
		UpdatedAt:    note.UpdatedDate,
		SemanticDesc: semDesc1,
	})

	// Jardinier â€" enrichissement sÃ©mantique si peu de tags
	s.jardinier.Submit(agent.EnrichJob{
		LibraryID: libraryID,
		EtagereID: etagereID,
		BlocID:    blocID,
		NoteID:    note.ID,
		Title:     note.Title,
		Content:   note.Content,
		Tags:      req.Tags,
	})

	c.JSON(201, note)
}

// createManuscriptNote cree une note manuscrite VIDE nommee par le Coeur.
// Flutter n'impose ni titre ni position : le Coeur decide seul du titre
// "p.N" (position canonique) et rend note_id + page_number. La capture
// arrive ensuite au premier stroke, jointe par note_id (watcher).
func (s *Server) createManuscriptNote(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	var req struct {
		InsertAfter *int `json:"insert_after"` // nil -> append, >=0 -> after this index
	}
	_ = c.ShouldBindJSON(&req)
	insertIdx := -1
	if req.InsertAfter != nil {
		insertIdx = *req.InsertAfter
	}
	note, err := s.storage.CreateNote(libraryID, etagereID, blocID, "", "", insertIdx)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	note.Title = fmt.Sprintf("p.%d", note.PageNumber)
	note.SourceFileType = "ink"
	if err := s.storage.SaveNote(libraryID, etagereID, blocID, *note); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	// Re-aligne les titres p.N (comble les trous d'une insertion au milieu).
	renumberMiroirTitles(s.storage, libraryID, etagereID, blocID)
	if reloaded, err := s.storage.LoadNote(libraryID, etagereID, blocID, note.ID); err == nil {
		note = &reloaded
	}
	c.JSON(201, note)
}

func (s *Server) getNote(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	noteID := c.Param("note_id")
	note, err := s.storage.LoadNote(libraryID, etagereID, blocID, noteID)
	if err != nil {
		c.JSON(404, gin.H{"error": "Note not found"})
		return
	}
	c.JSON(200, note)
}

func (s *Server) updateNote(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	noteID := c.Param("note_id")
	var req struct {
		Title   string   `json:"title"`
		Content string   `json:"content"`
		Tags    []string `json:"tags"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	if err := s.storage.UpdateNote(libraryID, etagereID, blocID, noteID, req.Title, req.Content, req.Tags); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	note, _ := s.storage.LoadNote(libraryID, etagereID, blocID, noteID)
	// Prisme Spatial : rÃ©soudre les noms pour enrichir le chunk
	et2, _ := s.storage.LoadEtagereMetadata(libraryID, etagereID)
	bl2, _ := s.storage.LoadBlocMetadata(libraryID, etagereID, blocID)
	semDesc2, _ := note.Metadata["semantic_desc"].(string)
	s.indexer.Submit(rag.IndexJob{
		NoteID:       noteID,
		LibraryID:    libraryID,
		EtagereID:    etagereID,
		BlocID:       blocID,
		Title:        note.Title,
		EtagereTitle: et2.Title,
		BlocTitle:    bl2.Title,
		Content:      note.Content,
		UpdatedAt:    note.UpdatedDate,
		SemanticDesc: semDesc2,
	})
	// Jardinier â€" rÃ©-enrichissement si le contenu change et peu de tags
	s.jardinier.Submit(agent.EnrichJob{
		LibraryID: libraryID,
		EtagereID: etagereID,
		BlocID:    blocID,
		NoteID:    noteID,
		Title:     note.Title,
		Content:   note.Content,
		Tags:      req.Tags,
	})
	c.JSON(200, note)
}

func (s *Server) deleteNote(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	noteID := c.Param("note_id")
	if err := s.storage.DeleteNote(libraryID, etagereID, blocID, noteID); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	s.indexer.Submit(rag.IndexJob{NoteID: noteID, Delete: true})
	c.JSON(204, nil)
}

// ============================================================================
// AGENT Handlers - Legacy déprécié
// ============================================================================
// ARCHIVÉ — sur la clef (extrait de server.go:1012-1022)
// agentMessage — ancien handler POST /api/agent/message
// Remplacé par frontendAgentChat → POST /api/agent/chat (ContextBuilder 7 couches)
// La route est maintenant directement branchée sur frontendAgentChat.
// Conserver ce code 30 jours, puis supprimer.
// ============================================================================
//
//func (s *Server) agentMessage(c *gin.Context) {
//	c.JSON(410, gin.H{
//		"error":   "endpoint déprécié",
//		"message": "Utilisez POST /api/agent/chat (Endpoint Parnasse avec contexte enrichi)",
//		"migration": map[string]string{
//			"nouvel_endpoint": "/api/agent/chat",
//			"documentation":   "Voir agent_frontend.go - ContextBuilder 7 couches",
//		},
//	})
//}

func (s *Server) getAgentMemory(c *gin.Context) {
	c.JSON(200, s.agent.GetMemory())
}

func (s *Server) createMemoryTag(c *gin.Context) {
	var req struct {
		Label   string `json:"label" binding:"required"`
		NoteID  string `json:"note_id"`
		Excerpt string `json:"excerpt"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	tag := models.MemoryTag{
		Label:     req.Label,
		NoteID:    req.NoteID,
		Excerpt:   req.Excerpt,
		Sensitive: false,
	}
	s.agent.AddMemoryTag(tag)
	c.JSON(201, tag)
}

func (s *Server) clearAgentMemory(c *gin.Context) {
	if s.agent == nil {
		c.JSON(500, gin.H{"error": "agent non initialisé"})
		return
	}
	s.agent.ResetMemory()
	c.JSON(200, gin.H{"status": "ok", "message": "Mémoire agent vidée"})
}

// ── Registry API ──────────────────────────────────────────────────────────────

// GET /api/models/registry — retourne le registre complet des profils de modèles.
func (s *Server) getModelsRegistry(c *gin.Context) {
	c.JSON(200, s.modelsRegistry)
}

// PUT /api/models/registry — remplace le registre et le persiste.
func (s *Server) putModelsRegistry(c *gin.Context) {
	var updated models.ModelsRegistry
	if err := c.ShouldBindJSON(&updated); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	if err := models.SaveModelsRegistry(s.dataPath, updated); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	// Mettre à jour la copie en mémoire
	s.modelsRegistry = updated
	log.Printf("[Registry] Registre mis à jour: %d profils", len(updated.Profiles))

	// Propager l'activation au Jardinier si le profil summarizer a changé
	if profile, err := updated.GetDefaultProfile("summarizer"); err == nil && s.jardinier != nil {
		s.jardinier.SetEnabled(profile.Enabled)
		log.Printf("[Registry] Jardinier enabled=%v (aligné sur le registre)", profile.Enabled)
	}

	c.JSON(200, updated)
}

// ============================================================================
// SEARCH Handler
// ============================================================================

// normalizeSearch retire les accents et met en minuscule â€" cohÃ©rent avec tools/parnasse.go
func normalizeSearch(s string) string {
	t := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	result, _, _ := transform.String(t, s)
	return strings.ToLower(result)
}

func (s *Server) search(c *gin.Context) {
	query := c.Query("q")
	if query == "" {
		c.JSON(400, gin.H{"error": "Missing query parameter 'q'"})
		return
	}

	libraryID := c.Query("library_id")
	limit := 50
	if l := c.Query("limit"); l != "" {
		if n, err := parseInt(l); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}

	queryLower := normalizeSearch(query)

	var libraries []models.Library
	if libraryID != "" {
		lib, err := s.storage.LoadLibraryMetadata(libraryID)
		if err != nil {
			respondError(c, 404, "Library not found")
			return
		}
		libraries = []models.Library{lib}
	} else {
		var err error
		libraries, err = s.storage.ListLibraries()
		if err != nil {
			respondError(c, 500, "Cannot list libraries")
			return
		}
	}

	type SearchHit struct {
		NoteID       string   `json:"note_id"`
		LibraryID    string   `json:"library_id"`
		EtagereID    string   `json:"etagere_id"`
		BlocID       string   `json:"bloc_id"`
		EtagereTitle string   `json:"etagere_title"`
		BlocTitle    string   `json:"bloc_title"`
		Title        string   `json:"title"`
		Excerpt      string   `json:"excerpt"`
		Tags         []string `json:"tags"`
		MatchIn      string   `json:"match_in"` // "title" | "content" | "tags"
	}

	var hits []SearchHit

	for _, lib := range libraries {
		if len(hits) >= limit {
			break
		}
		etageres, _ := s.storage.ListEtageres(lib.ID)
		for _, et := range etageres {
			if len(hits) >= limit {
				break
			}
			blocs, _ := s.storage.ListBlocs(lib.ID, et.ID)
			for _, bl := range blocs {
				if len(hits) >= limit {
					break
				}
				notes, _ := s.storage.ListNotes(lib.ID, et.ID, bl.ID)
				for _, note := range notes {
					if len(hits) >= limit {
						break
					}
					matchIn := ""
					if strings.Contains(normalizeSearch(note.Title), queryLower) {
						matchIn = "title"
					} else if strings.Contains(normalizeSearch(note.Content), queryLower) {
						matchIn = "content"
					} else {
						for _, tag := range note.Tags {
							if strings.Contains(normalizeSearch(tag), queryLower) {
								matchIn = "tags"
								break
							}
						}
					}
					if matchIn == "" {
						continue
					}
					excerpt := ""
					if matchIn == "content" {
						idx := strings.Index(normalizeSearch(note.Content), queryLower)
						if idx >= 0 {
							start := idx - 50
							if start < 0 {
								start = 0
							}
							end := idx + len(query) + 50
							if end > len(note.Content) {
								end = len(note.Content)
							}
							excerpt = "..." + note.Content[start:end] + "..."
						}
					}
					hits = append(hits, SearchHit{
						NoteID:       note.ID,
						LibraryID:    lib.ID,
						EtagereID:    et.ID,
						BlocID:       bl.ID,
						EtagereTitle: et.Title,
						BlocTitle:    bl.Title,
						Title:        note.Title,
						Excerpt:      excerpt,
						Tags:         note.Tags,
						MatchIn:      matchIn,
					})
				}
			}
		}
	}

	c.JSON(200, gin.H{
		"query":   query,
		"count":   len(hits),
		"limit":   limit,
		"results": hits,
	})
}

// ============================================================================
// Utilities
// ============================================================================

type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
	Code    int    `json:"code"`
}

func respondError(c *gin.Context, code int, message string) {
	c.JSON(code, ErrorResponse{
		Error:   http.StatusText(code),
		Message: message,
		Code:    code,
	})
}

// ============================================================================
// Ã‰TAGÃˆRES â€" update + soft-delete (depuis dev-code)
// ============================================================================

func (s *Server) updateEtagere(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	var req struct {
		Title string `json:"title"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "invalid request"})
		return
	}
	etagere, err := s.storage.LoadEtagereMetadata(libraryID, etagereID)
	if err != nil {
		c.JSON(404, gin.H{"error": "etagere not found"})
		return
	}
	if req.Title != "" {
		etagere.Title = req.Title
	}
	etagere.UpdatedDate = time.Now()
	if err := s.storage.SaveEtagereMetadata(etagere); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, etagere)
}

func (s *Server) softDeleteEtagere(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	if err := s.storage.SoftDeleteEtagere(libraryID, etagereID); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"ok": true})
}

func (s *Server) softDeleteBloc(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID    := c.Param("bloc_id")
	if err := s.storage.SoftDeleteBloc(libraryID, etagereID, blocID); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"ok": true})
}

// ============================================================================
// NOTES â€" move (depuis dev-code)
// ============================================================================

func (s *Server) moveNote(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID    := c.Param("bloc_id")
	noteID    := c.Param("note_id")
	var req struct {
		TargetBlocID string `json:"target_bloc_id"`
		DstLibraryID string `json:"dst_library_id"`
		DstEtagereID string `json:"dst_etagere_id"`
		DstBlocID    string `json:"dst_bloc_id"`
		InsertAfter  int    `json:"insert_after"` // -1 = append, -2 = prepend
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "invalid JSON"})
		return
	}
	dstLibraryID := req.DstLibraryID
	if dstLibraryID == "" {
		dstLibraryID = libraryID
	}
	dstEtagereID := req.DstEtagereID
	if dstEtagereID == "" {
		dstEtagereID = etagereID
	}
	dstBlocID := req.DstBlocID
	if dstBlocID == "" {
		dstBlocID = req.TargetBlocID
	}
	if dstBlocID == "" {
		c.JSON(400, gin.H{"error": "dst_bloc_id or target_bloc_id required"})
		return
	}
	// DÃ©lÃ ̈gue Ã  storage.MoveNote qui gÃ ̈re correctement
	// rÃ©ordonnancement intra-bloc ET dÃ©placement inter-bloc
	newNote, err := s.storage.MoveNote(
		libraryID, etagereID, blocID, noteID,
		dstLibraryID, dstEtagereID, dstBlocID,
		req.InsertAfter,
	)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	// Indexer (et dÃ©sindexer l'original si dÃ©placÃ© hors du bloc)
	if dstBlocID != blocID || dstEtagereID != etagereID || dstLibraryID != libraryID {
		s.indexer.Submit(rag.IndexJob{NoteID: noteID, Delete: true})
	}
	s.indexer.Submit(rag.IndexJob{
		NoteID:    newNote.ID,
		LibraryID: dstLibraryID,
		EtagereID: dstEtagereID,
		BlocID:    dstBlocID,
		Title:     newNote.Title,
		Content:   newNote.Content,
	})
	c.JSON(200, newNote)
}

// ============================================================================
// BUS AGENT Parnasse â†" Flutter (depuis dev-code)
// ============================================================================

var parnasseState = struct {
	mu      sync.Mutex
	pending *models.AgentRequest
	reply   chan *models.AgentResponse
}{
	reply: make(chan *models.AgentResponse, 1),
}

// POST /api/agent/parnasse â€" Flutter envoie un message, attend la rÃ©ponse de Parnasse
func (s *Server) parnasseMessage(c *gin.Context) {
	var req models.AgentRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	parnasseState.mu.Lock()
	select {
	case <-parnasseState.reply:
	default:
	}
	parnasseState.pending = &req
	parnasseState.mu.Unlock()

	log.Printf("[Parnasse] requÃate en attente : %s", req.UserMessage)

	select {
	case resp := <-parnasseState.reply:
		c.JSON(200, resp)
	case <-time.After(90 * time.Second):
		c.JSON(408, gin.H{"error": "Parnasse n'a pas rÃ©pondu Ã  temps"})
	}
}

// GET /api/agent/parnasse/pending â€" Parnasse lit la requÃate en attente
func (s *Server) parnassePending(c *gin.Context) {
	parnasseState.mu.Lock()
	pending := parnasseState.pending
	parnasseState.mu.Unlock()
	if pending == nil {
		c.JSON(204, nil)
		return
	}
	c.JSON(200, pending)
}

// POST /api/agent/parnasse/reply â€" Parnasse poste sa rÃ©ponse
func (s *Server) parnasseReply(c *gin.Context) {
	var resp models.AgentResponse
	if err := c.BindJSON(&resp); err != nil {
		c.JSON(400, gin.H{"error": "Invalid response"})
		return
	}
	if resp.ID == "" {
		resp.ID = fmt.Sprintf("parnasse-%d", time.Now().UnixMilli())
	}
	resp.Timestamp = time.Now()
	parnasseState.mu.Lock()
	parnasseState.pending = nil
	parnasseState.mu.Unlock()

	select {
	case parnasseState.reply <- &resp:
		c.JSON(200, gin.H{"ok": true})
	default:
		c.JSON(409, gin.H{"error": "Personne n'attend cette rÃ©ponse"})
	}
}
// ============================================================================
// TAS - Dépôt de pensée émergente
// ============================================================================

func (s *Server) depositIntoTas(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")

	var req struct {
		Text            string `json:"text" binding:"required"`
		SourceNoteID    string `json:"sourceNoteId"`
		SourceNoteTitle string `json:"sourceNoteTitle"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request: text required"})
		return
	}

	// Chercher un bloc Tas existant dans l'étagère
	blocs, err := s.storage.ListBlocs(libraryID, etagereID)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	var tasBloc *models.Bloc
	for i, b := range blocs {
		if b.Category == "tas" {
			tasBloc = &blocs[i]
			break
		}
	}

	// Créer le bloc Tas s'il n'existe pas
	if tasBloc == nil {
		bloc, err := s.storage.CreateBloc(libraryID, etagereID, "* Tas", "tas")
		if err != nil {
			c.JSON(500, gin.H{"error": "Failed to create Tas bloc: " + err.Error()})
			return
		}
		tasBloc = bloc
	}

	// Préparer le titre et le contenu avec référence source
	title := "Éclair"
	content := req.Text
	if req.SourceNoteTitle != "" {
		title = "> " + req.SourceNoteTitle
		if req.SourceNoteID != "" {
			ref := req.SourceNoteID
			if len(ref) > 8 {
				ref = ref[:8]
			}
			content += "\n\n---\n[Source] : " + req.SourceNoteTitle + " (note " + ref + "...)"
		}
	}

	// Créer la note dans le Tas
	note, err := s.storage.CreateNote(libraryID, etagereID, tasBloc.ID, title, content, -1)
	if err != nil {
		c.JSON(500, gin.H{"error": "Failed to create Tas note: " + err.Error()})
		return
	}

	// Indexer
	et1, _ := s.storage.LoadEtagereMetadata(libraryID, etagereID)
	bl1, _ := s.storage.LoadBlocMetadata(libraryID, etagereID, tasBloc.ID)
	semDesc, _ := note.Metadata["semantic_desc"].(string)
	s.indexer.Submit(rag.IndexJob{
		NoteID:       note.ID,
		LibraryID:    libraryID,
		EtagereID:    etagereID,
		BlocID:       tasBloc.ID,
		Title:        note.Title,
		EtagereTitle: et1.Title,
		BlocTitle:    bl1.Title,
		Content:      note.Content,
		UpdatedAt:    note.UpdatedDate,
		SemanticDesc: semDesc,
	})

	c.JSON(201, note)
}

// ── Helpers couches du contexte ──────────────────────────────────────────────

// loadContextLayersOrDefault charge la config des couches depuis les settings.
// Retourne la config par défaut si le chargement échoue.
func (s *Server) loadContextLayersOrDefault() models.ContextLayerConfig {
	settings, err := s.storage.LoadAgentSettings()
	if err != nil {
		return models.DefaultContextLayerConfig()
	}
	lc := settings.ContextLayers
	// Valider la structure de base
	if len(lc.Ratios) != int(contextbuilder.LayerCount) {
		return models.DefaultContextLayerConfig()
	}
	return lc
}

// contextBudgetOrDefault construit le Budget du ContextBuilder à partir
// de la config utilisateur ou des valeurs par défaut.
func (s *Server) contextBudgetOrDefault() *contextbuilder.Budget {
	lc := s.loadContextLayersOrDefault()
	total := lc.BudgetTokens
	if total <= 0 {
		total = contextbuilder.DefaultConfig().DefaultBudgetTokens
	}
	return contextbuilder.ComputeBudgetFromRatios(total, lc.Ratios)
}

// etabliRAGSearch convertit une requête et des paramètres en résultat RAG
// pour les assembleurs de l'Établi. Wrappe searchRAGDispersed/searchRAGFocused.
func (s *Server) etabliRAGSearch(query string, budget int, count int, maxChunk int, dispersed bool) string {
	if query == "" {
		return ""
	}
	req := &contextbuilder.ContextRequest{Query: query}
	if dispersed {
		return s.searchRAGDispersed(req, budget, count, maxChunk)
	}
	return s.searchRAGFocused(req, budget, count, maxChunk)
}

// Indexer exposes the RAG indexer for sub-services (scanner API, etc.)
func (s *Server) Indexer() *rag.Indexer { return s.indexer }

// Jardinier exposes the enrichment agent for the scanner bridge.
func (s *Server) Jardinier() *agent.Jardinier { return s.jardinier }

// Etabli exposes Geppetto's workbench.
func (s *Server) Etabli() *etabli.Établi { return s.etabli }

func init() {
	log.Println("[API] Server initialized")
}
