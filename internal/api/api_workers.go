package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/embedworker"
)

// ============================================================================
// api_workers.go — Les fuseaux du métier à tisser
//
// Chaque endpoint est une main qui touche la toile.
//   - GET    /api/workers           → regarder la toile
//   - POST   /api/workers/spawn     → lancer un nouveau fuseau
//   - POST   /api/workers/kill/:id  → couper un fil
//   - GET    /api/workers/downloads → voir les bobines disponibles
//   - POST   /api/workers/download  → dérouler une bobine depuis l'armoire
//   - GET    /api/workers/cache     → voir la réserve de fils
//   - POST   /api/workers/clean     → ranger la réserve
// ============================================================================

func (s *Server) registerWorkerRoutes() {
	// Ces routes ne sont enregistrées que si le WorkerManager est présent
	if s.workerManager == nil {
		return
	}

	s.router.GET("/api/workers", s.listWorkers)
	s.router.POST("/api/workers/spawn", s.spawnWorker)
	s.router.POST("/api/workers/kill/:id", s.killWorker)
	s.router.GET("/api/workers/downloads", s.listDownloads)
	s.router.POST("/api/workers/download", s.downloadModel)
	s.router.GET("/api/workers/cache", s.cacheStatus)
	s.router.POST("/api/workers/clean", s.cleanCache)
}

// ── GET /api/workers ──

func (s *Server) listWorkers(c *gin.Context) {
	if s.workerManager == nil {
		c.JSON(http.StatusOK, gin.H{"workers": []interface{}{}, "count": 0, "enabled": false})
		return
	}

	statusJSON, err := s.workerManager.StatusJSON()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// Parsing pour ajouter des métadonnées
	var status map[string]interface{}
	if err := json.Unmarshal(statusJSON, &status); err != nil {
		c.Data(http.StatusOK, "application/json", statusJSON)
		return
	}

	status["embedder_url"] = s.workerManager.HTTPBase()
	if s.embedderURL != "" {
		status["current_embedder_url"] = s.embedderURL
	}

	c.JSON(http.StatusOK, status)
}

// ── POST /api/workers/spawn ──

type spawnRequest struct {
	ID     string `json:"id" binding:"required"`
	Model  string `json:"model" binding:"required"`
	Binary string `json:"binary"`
	Port   int    `json:"port"`
}

func (s *Server) spawnWorker(c *gin.Context) {
	if s.workerManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "WorkerManager non configuré"})
		return
	}

	var req spawnRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if req.Port == 0 {
		// Port par défaut selon l'ID
		switch req.ID {
		case "penelope", "embedding":
			req.Port = embedworker.PénélopePort
		default:
			req.Port = 8020 // pool générique
		}
	}

	worker, err := s.workerManager.Spawn(req.ID, req.Model, req.Binary, req.Port)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusAccepted, gin.H{
		"id":     worker.ID,
		"port":   worker.Port,
		"pid":    worker.PID,
		"status": worker.Status,
		"model":  worker.Model,
	})
}

// ── POST /api/workers/kill/:id ──

func (s *Server) killWorker(c *gin.Context) {
	if s.workerManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "WorkerManager non configuré"})
		return
	}

	id := c.Param("id")
	if err := s.workerManager.Kill(id); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"killed": id})
}

// ── GET /api/workers/downloads ──

func (s *Server) listDownloads(c *gin.Context) {
	models := embedworker.PénélopeModels
	list := make([]gin.H, 0, len(models))
	for _, m := range models {
		cached := false
		if s.workerDownloader != nil {
			if ok, _ := s.workerDownloader.IsCached(m); ok {
				cached = true
			}
		}
		list = append(list, gin.H{
			"repo":    m.Repo,
			"file":    m.File,
			"version": m.Version,
			"local":   m.Filename,
			"cached":  cached,
		})
	}
	c.JSON(http.StatusOK, gin.H{"models": list, "count": len(list)})
}

// ── POST /api/workers/download ──

type downloadRequest struct {
	Repo    string `json:"repo"`
	File    string `json:"file"`
	Version string `json:"version"`
	ModelID int    `json:"model_id"` // index dans PénélopeModels
}

func (s *Server) downloadModel(c *gin.Context) {
	if s.workerDownloader == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Downloader non configuré"})
		return
	}

	var req downloadRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var ref embedworker.ModelRef

	// Par index ou par paramètres explicites
	if req.ModelID >= 0 && req.ModelID < len(embedworker.PénélopeModels) {
		ref = embedworker.PénélopeModels[req.ModelID]
	} else if req.Repo != "" {
		ref = embedworker.ModelRef{
			Repo:     req.Repo,
			File:     req.File,
			Version:  req.Version,
			Filename: fmt.Sprintf("%s_%s.onnx", filepath.Base(req.Repo), req.Version),
		}
	} else {
		c.JSON(http.StatusBadRequest, gin.H{"error": "spécifiez model_id ou repo/file"})
		return
	}

	path, err := s.workerDownloader.Download(ref, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"model":  ref.Filename,
		"path":   path,
		"cached": true,
	})
}

// ── GET /api/workers/cache ──

func (s *Server) cacheStatus(c *gin.Context) {
	if s.workerDownloader == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Downloader non configuré"})
		return
	}

	models, err := s.workerDownloader.ListCached()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	size, err := s.workerDownloader.CacheSize()
	if err != nil {
		size = 0
	}

	c.JSON(http.StatusOK, gin.H{
		"models": models,
		"count":  len(models),
		"size":   size,
	})
}

// ── POST /api/workers/clean ──

type cleanRequest struct {
	Keep []string `json:"keep"` // modèles à garder
}

func (s *Server) cleanCache(c *gin.Context) {
	if s.workerDownloader == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Downloader non configuré"})
		return
	}

	var req cleanRequest
	// keep peut être vide (aucun binding error)
	c.ShouldBindJSON(&req)

	removed, err := s.workerDownloader.Clean(req.Keep)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"removed": removed})
}
