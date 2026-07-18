package api

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/rag"
)

func (s *Server) registerRAGRoutes() {
	r := s.router.Group("/api/rag")

	// â”€â”€ Core â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€
	r.GET("/status", s.ragStatus)
	r.GET("/indexer/stats", s.ragIndexerStats)
	r.POST("/search", s.ragSearch)
	r.POST("/reindex", s.ragReindex)
	r.DELETE("/index", s.ragPurgeIndex)
	r.PUT("/config/embedder", s.ragConfigEmbedder)
	r.GET("/horizon", s.ragHorizon)

	// â”€â”€ Fonctions utilisateur (implÃ©mentÃ©es quand RAG stable) â”€â”€
	r.GET("/similar/:note_id", s.ragSimilar)
	r.POST("/suggest/tags", s.ragSuggestTags)
	r.POST("/cluster", s.ragCluster)
	r.POST("/duplicates", s.ragDuplicates)
	r.POST("/context/preview", s.ragContextPreview)
	r.GET("/timeline", s.ragTimeline)
	r.GET("/evaluate", s.ragEvaluate)
}

// â”€â”€ Status â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

func (s *Server) ragStatus(c *gin.Context) {
	stats := s.indexer.GetStats()
	embedder := s.indexer.Embedder()
	idx := s.indexer.Index()
	totalVectors := idx.Len()
	withSource, withoutSource := idx.CountWithSourcePath()
	c.JSON(200, gin.H{
		"vectors_total":           totalVectors,
		"indexed_notes":           totalVectors,  // ← rétrocompatibilité Flutter
		"vectors_from_files":     withSource,
		"vectors_from_notes":     withoutSource,
		"embedder":               embedder.Model(),
		"embedder_url":           embedder.BaseURL(),
		"embedder_openai_mode":   embedder.OpenAIMode(),
		"ready":                  totalVectors > 0,
		"buffer_usage":           stats.BufferUsage,
		"buffer_capacity":        stats.BufferCapacity,
		"dropped_jobs":           stats.Dropped,
		"embed_workers":          stats.EmbedWorkers,
		"tagger_workers":         stats.TaggerWorkers,
	})
}

// â”€â”€ Indexer Stats â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

func (s *Server) ragIndexerStats(c *gin.Context) {
	stats := s.indexer.GetStats()
	c.JSON(200, gin.H{
		"submitted":       stats.Submitted,
		"processed":       stats.Processed,
		"dropped":         stats.Dropped,
		"error_count":     stats.ErrorCount,
		"buffer_usage":    stats.BufferUsage,
		"buffer_capacity": stats.BufferCapacity,
		"last_persist":    stats.LastPersist,
		"indexed_notes":   s.indexer.Index().Len(),
	})
}

// â”€â”€ Search â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

func (s *Server) ragSearch(c *gin.Context) {
	var req struct {
		Query     string  `json:"query" binding:"required"`
		TopK      int     `json:"top_k"`
		LibraryID string  `json:"library_id"`
		EtagereID string  `json:"etagere_id"`
		// Gravity [0.0â†’1.0] : intention de la recherche.
		// 0.0 = rÃ©sonance conceptuelle (poÃ©sie, connexions larges)
		// 0.5 = hybride (dÃ©faut)
		// 1.0 = prÃ©cision opÃ©rationnelle (dev, correspondance exacte)
		Gravity   *float32 `json:"gravity"`
		// Scope â€” filtre strict par pÃ©rimÃ¨tre contextuel (icÃ´nes fenÃªtre discussion)
		// "note" | "bloc" | "etagere" | "library" (dÃ©faut)
		ScopeLevel string `json:"scope"`
		ScopeBlocID    string `json:"scope_bloc_id"`
		ScopeNoteID    string `json:"scope_note_id"`
	}
	if err := c.BindJSON(&req); err != nil {
		log.Printf("[RAG] bind error: %v", err)
		respondError(c, 400, "query required")
		return
	}
	if req.TopK <= 0 {
		req.TopK = 5
	}
	gravity := float32(0.5) // hybride par dÃ©faut
	if req.Gravity != nil {
		gravity = *req.Gravity
	}

	// Construire le scope si spÃ©cifiÃ©
	scope := rag.NoScope(req.LibraryID)
	if req.ScopeLevel != "" && req.ScopeLevel != "library" {
		scope = rag.ScopeFilter{
			Level:     rag.ScopeLevel(req.ScopeLevel),
			LibraryID: req.LibraryID,
			EtagereID: req.EtagereID,
			BlocID:    req.ScopeBlocID,
			NoteID:    req.ScopeNoteID,
		}
	}

	// SearchByTextGravity = cache-first + poids pilotÃ©s par l'intention
	var results []rag.SearchResult
	var err error
	if scope.IsStrict() {
		// Scope strict â†’ SearchScoped (filtre dur avant ranking)
		emb, embErr := s.indexer.Embedder().Embed(req.Query)
		if embErr != nil {
			respondError(c, 503, "embedder unavailable: "+embErr.Error())
			return
		}
		results = s.indexer.Index().SearchScoped(emb, req.Query, req.TopK, scope, gravity)
	} else {
		results, err = s.indexer.Index().SearchByTextGravity(
			req.Query,
			s.indexer.Embedder(),
			req.TopK,
			req.LibraryID,
			req.EtagereID,
			gravity,
		)
	}
	if err != nil {
		respondError(c, 503, "embedder unavailable: "+err.Error())
		return
	}

	type out struct {
		NoteID       string  `json:"note_id"`
		LibraryID    string  `json:"library_id"`
		BlocID       string  `json:"bloc_id"`
		EtagereID    string  `json:"etagere_id"`
		Title        string  `json:"title"`
		EtagereTitle string  `json:"etagere_title"`
		BlocTitle    string  `json:"bloc_title"`
		LibraryName  string  `json:"library_name"`
		Chunk        string  `json:"chunk"`
		Score        float32 `json:"score"`
		ScoreSem     float32 `json:"score_semantic"`
		ScoreBM25    float32 `json:"score_bm25"`
		ScoreHier    float32 `json:"score_hierarchy"`
		ScoreFresh   float32 `json:"score_freshness"`
		FromCache    bool    `json:"from_cache"`
	}
	items := make([]out, len(results))
	for i, r := range results {
		// RÃ©soudre les noms spatiaux depuis le stockage (pas stockÃ©s dans le vecteur)
		etTitle := ""
		blTitle := ""
		libName := ""
		if et, err := s.storage.LoadEtagereMetadata(r.LibraryID, r.EtagereID); err == nil {
			etTitle = et.Title
		}
		if bl, err := s.storage.LoadBlocMetadata(r.LibraryID, r.EtagereID, r.BlocID); err == nil {
			blTitle = bl.Title
		}
		if lib, err := s.storage.LoadLibraryMetadata(r.LibraryID); err == nil {
			libName = lib.Name
		}
		items[i] = out{
			NoteID:       r.NoteID,
			LibraryID:    r.LibraryID,
			BlocID:       r.BlocID,
			EtagereID:    r.EtagereID,
			Title:        r.Title,
			EtagereTitle: etTitle,
			BlocTitle:    blTitle,
			LibraryName:  libName,
			Chunk:        r.Chunk,
			Score:        r.Score,
			ScoreSem:     r.ScoreSem,
			ScoreBM25:    r.ScoreBM25,
			ScoreHier:    r.ScoreHier,
			ScoreFresh:   r.ScoreFresh,
			FromCache:    r.FromCache,
		}
	}
	c.JSON(200, gin.H{
		"results":      items,
		"index_size":   s.indexer.Index().Len(),
		"query_tokens": len(req.Query) / 4,
		"gravity":      gravity,
	})
}

// â”€â”€ Reindex complet â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

func (s *Server) ragReindex(c *gin.Context) {
	var req struct {
		Purge bool `json:"purge"`
	}
	c.BindJSON(&req)
	if req.Purge {
		n := s.indexer.Index().PurgeByPrefix()
		log.Printf("[RAG] index purgé : %d vecteurs supprimés avant réindexation", n)
	}
	go s.reindexAll()
	c.JSON(202, gin.H{"status": "reindex started"})
}

// ragPurgeIndex vide complètement l'index vectoriel (DELETE /api/rag/index).
func (s *Server) ragPurgeIndex(c *gin.Context) {
	n := s.indexer.Index().PurgeByPrefix()
	log.Printf("[RAG] index vidé : %d vecteurs supprimés", n)
	c.JSON(200, gin.H{
		"status":  "purged",
		"removed": n,
	})
}

func (s *Server) reindexAll() {
	libraries, err := s.storage.ListLibraries()
	if err != nil {
		log.Printf("[RAG] reindex: %v", err)
		return
	}
	count := 0
	// Throttle : pause tous les 50 jobs pour ne pas saturer le buffer sur Boox (i3/4GB)
	const batchSize = 50
	for _, lib := range libraries {
		etageres, _ := s.storage.ListEtageres(lib.ID)
		for _, et := range etageres {
			blocs, _ := s.storage.ListBlocs(lib.ID, et.ID)
			for _, bl := range blocs {
				notes, _ := s.storage.ListNotes(lib.ID, et.ID, bl.ID)
				for _, n := range notes {
					semanticDesc, _ := n.Metadata["semantic_desc"].(string)
					s.indexer.SubmitBlocking(rag.IndexJob{
						NoteID:       n.ID,
						LibraryID:    lib.ID,
						EtagereID:    et.ID,
						BlocID:       bl.ID,
						Title:        n.Title,
						EtagereTitle: et.Title,
						BlocTitle:    bl.Title,
						Content:      n.Content,
						UpdatedAt:    n.UpdatedDate,
						SemanticDesc: semanticDesc,
						Tags:         n.Tags,
					})
					count++
					if count%batchSize == 0 {
						log.Printf("[RAG] reindex: %d notes soumises...", count)
						time.Sleep(100 * time.Millisecond) // respire entre batches
					}
				}
			}
		}
	}
	log.Printf("[RAG] reindex: %d notes soumises (total)", count)
}

// â”€â”€ Similar â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

func (s *Server) ragSimilar(c *gin.Context) {
	noteID := c.Param("note_id")
	topK := 5

	vec := s.indexer.Index().GetVector(noteID)
	if vec == nil {
		respondError(c, 404, "note not indexed yet")
		return
	}
	results := s.indexer.Index().Search(vec, topK+1, "", "")
	filtered := results[:0]
	for _, r := range results {
		if r.NoteID != noteID {
			filtered = append(filtered, r)
		}
	}
	if len(filtered) > topK {
		filtered = filtered[:topK]
	}
	c.JSON(200, gin.H{"note_id": noteID, "similar": filtered})
}

// â”€â”€ Stubs â€” implÃ©mentÃ©s en Phase 3 â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

func (s *Server) ragSuggestTags(c *gin.Context) {
	c.JSON(501, gin.H{"status": "not_implemented", "planned": "Phase 3",
		"description": "Suggestion automatique de tags depuis le contenu via embeddings"})
}

func (s *Server) ragCluster(c *gin.Context) {
	c.JSON(501, gin.H{"status": "not_implemented", "planned": "Phase 3",
		"description": "Regroupement sÃ©mantique automatique des notes (k-means sur vecteurs)"})
}

func (s *Server) ragDuplicates(c *gin.Context) {
	c.JSON(501, gin.H{"status": "not_implemented", "planned": "Phase 3",
		"description": "DÃ©tection notes similaires/redondantes (score > 0.92)"})
}

func (s *Server) ragContextPreview(c *gin.Context) {
	c.JSON(501, gin.H{"status": "not_implemented", "planned": "Phase 3",
		"description": "Preview contexte UX 5 modes avec breakdown score avant envoi agent"})
}

func (s *Server) ragTimeline(c *gin.Context) {
	c.JSON(501, gin.H{"status": "not_implemented", "planned": "Phase 3",
		"description": "Notes par proximitÃ© temporelle et sÃ©mantique (mÃ©moire Ã©pisodique)"})
}

// ragConfigEmbedder met Ã  jour la configuration de l'embedder Ã  chaud.
// Accepte : url (string), model (string), openai_mode (bool, optionnel).
// Les champs vides ne sont pas modifiÃ©s.
func (s *Server) ragConfigEmbedder(c *gin.Context) {
	var req struct {
		URL        string `json:"url"`
		Model      string `json:"model"`
		OpenAIMode *bool  `json:"openai_mode"`
	}
	if err := c.BindJSON(&req); err != nil {
		respondError(c, 400, "invalid JSON: "+err.Error())
		return
	}
	s.indexer.Embedder().SetConfig(req.URL, req.Model, req.OpenAIMode)
	c.JSON(200, gin.H{
		"status":       "ok",
		"embedder_url": s.indexer.Embedder().BaseURL(),
		"model":        s.indexer.Embedder().Model(),
		"openai_mode":  s.indexer.Embedder().OpenAIMode(),
	})
}

// ragEvaluate Ã©value la prÃ©cision/rappel du RAG sur un jeu de requÃªtes de rÃ©fÃ©rence
func (s *Server) ragEvaluate(c *gin.Context) {
	// Jeu de test : requÃªtes avec IDs de notes attendues (top 5)
	// Pour l'instant, un petit jeu codÃ© en dur basÃ© sur les notes existantes
	evalQueries := []struct {
		Query    string
		Expected []string // note IDs attendues dans les rÃ©sultats (top 10)
	}{
		{Query: "CUDA", Expected: []string{
			"208ad3bf-276d-494f-bc64-134d24ba3333", // CUDA vs Vulkan technique
			"ebd654ed-2446-4000-86a0-33a5e3c283fb", // Comparaison CUDA Vulkan
		}},
		{Query: "poÃ©sie", Expected: []string{
			"0279ae39-b547-4906-9a30-1c8670f3bf85", // note poÃ©tique courte
			"edbd80d6-d673-40f5-8c6c-a985b116d4b9", // L'arrivÃ©e
		}},
		{Query: "RAG score", Expected: []string{
			"cd1c25a8-9a52-4667-b561-0de77b9f8379", // Conversations historiques Calcul et interprÃ©tation du score RAG
		}},
	}
	
	type QueryResult struct {
		Query      string   `json:"query"`
		Expected   []string `json:"expected"`
		Retrieved  []string `json:"retrieved"` // note IDs retournÃ©es (top 10)
		Precision  float64  `json:"precision"`
		Recall     float64  `json:"recall"`
		FoundCount int      `json:"found_count"`
	}
	
	results := make([]QueryResult, 0, len(evalQueries))
	var totalPrecision, totalRecall float64
	
	for _, eq := range evalQueries {
		// Recherche avec gravity hybride (0.5)
		searchResults, err := s.indexer.Index().SearchByTextGravity(
			eq.Query,
			s.indexer.Embedder(),
			10, // top 10
			"", // library_id
			"", // etagere_id
			0.5,
		)
		if err != nil {
			c.JSON(503, gin.H{"error": "embedder unavailable", "details": err.Error()})
			return
		}
		
		// Extraire les IDs des notes retournÃ©es
		retrievedIDs := make([]string, 0, len(searchResults))
		for _, r := range searchResults {
			retrievedIDs = append(retrievedIDs, r.NoteID)
		}
		
		// Calculer prÃ©cision et rappel
		found := 0
		for _, expID := range eq.Expected {
			for _, retID := range retrievedIDs {
				if expID == retID {
					found++
					break
				}
			}
		}
		
		var precision, recall float64
		if len(retrievedIDs) > 0 {
			precision = float64(found) / float64(len(retrievedIDs))
		}
		if len(eq.Expected) > 0 {
			recall = float64(found) / float64(len(eq.Expected))
		}
		
		totalPrecision += precision
		totalRecall += recall
		
		results = append(results, QueryResult{
			Query:      eq.Query,
			Expected:   eq.Expected,
			Retrieved:  retrievedIDs,
			Precision:  precision,
			Recall:     recall,
			FoundCount: found,
		})
	}
	
	avgPrecision := totalPrecision / float64(len(evalQueries))
	avgRecall := totalRecall / float64(len(evalQueries))
	f1 := 0.0
	if avgPrecision+avgRecall > 0 {
		f1 = 2 * avgPrecision * avgRecall / (avgPrecision + avgRecall)
	}
	
	c.JSON(200, gin.H{
		"eval_version": "1.0",
		"query_count": len(evalQueries),
		"avg_precision": avgPrecision,
		"avg_recall": avgRecall,
		"f1_score": f1,
		"queries": results,
	})
}

// ── Horizon — vue unifiée des modèles, workers, providers ──

// horizonWorker représente un worker Penelope actif
type horizonWorker struct {
	ID       string `json:"id"`
	Port     int    `json:"port"`
	Model    string `json:"model"`
	Status   string `json:"status"`
	Backend  string `json:"backend"`
	Dim      int    `json:"dim"`
	Requests int64  `json:"requests"`
}

// ragHorizon fusionne le registre, les workers, et les providers détectés.
func (s *Server) ragHorizon(c *gin.Context) {
	// 1. Profils du registre
	profiles := s.modelsRegistry.Profiles
	profileList := make([]gin.H, 0, len(profiles))
	for name, p := range profiles {
		profileList = append(profileList, gin.H{
			"name":      name,
			"role":      p.Role,
			"label":     p.Label,
			"provider":  p.Provider,
			"model":     p.Model,
			"endpoint_url": p.EndpointURL,
			"enabled":   p.Enabled,
		})
	}

	// 2. Workers actifs
	workers := s.workerManager.List()
	workerList := make([]horizonWorker, 0, len(workers))
	for _, w := range workers {
		wh := horizonWorker{
			ID:      w.ID,
			Port:    w.Port,
			Model:   w.Model,
			Status:  string(w.Status),
		}
		// Interroger le worker pour avoir plus de détails
		if w.Status == "ready" {
			statsURL := fmt.Sprintf("http://127.0.0.1:%d/stats", w.Port)
			resp, err := http.Get(statsURL)
			if err == nil {
				var stats map[string]interface{}
				json.NewDecoder(resp.Body).Decode(&stats)
				resp.Body.Close()
				if b, ok := stats["backend"].(string); ok {
					wh.Backend = b
				}
				if d, ok := stats["embedding_dim"].(float64); ok {
					wh.Dim = int(d)
				}
				if r, ok := stats["requests"].(float64); ok {
					wh.Requests = int64(r)
				}
			}
		}
		workerList = append(workerList, wh)
	}

	// 3. Providers détectés (depuis le premier worker prêt)
	providers := gin.H{}
	for _, w := range workers {
		if w.Status == "ready" {
			statsURL := fmt.Sprintf("http://127.0.0.1:%d/stats", w.Port)
			resp, err := http.Get(statsURL)
			if err == nil {
				var stats map[string]interface{}
				json.NewDecoder(resp.Body).Decode(&stats)
				resp.Body.Close()
				if prov, ok := stats["providers"].(map[string]interface{}); ok {
					for k, v := range prov {
						providers[k] = v
					}
				}
			}
			break // premier worker prêt suffit
		}
	}

	// 4. Embedder RAG actif
	embedder := s.indexer.Embedder()

	c.JSON(200, gin.H{
		"profiles":        profileList,
		"workers":         workerList,
		"providers":       providers,
		"rag_embedder": gin.H{
			"url":        embedder.BaseURL(),
			"model":      embedder.Model(),
			"openai_mode": embedder.OpenAIMode(),
		},
		"vectors_total": s.indexer.Index().Len(),
	})
}

