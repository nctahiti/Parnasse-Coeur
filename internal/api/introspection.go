package api

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/rag"
)

// ============================================================================
// INTROSPECTION API - Structure & Metadata rapide
// ============================================================================

// StructureInfo représente la structure complète de l'application
type StructureInfo struct {
	Application AppInfo           `json:"application"`
	Storage     StorageStructure  `json:"storage"`
	API         APIStructure      `json:"api"`
	Models      []ModelInfo       `json:"models"`
	Endpoints   []EndpointInfo    `json:"endpoints"`
	System      SystemInfo        `json:"system"`
}

// AppInfo infos générales application
type AppInfo struct {
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Description string    `json:"description"`
	StartTime   time.Time `json:"start_time"`
	Uptime      int64     `json:"uptime_seconds"`
	Language    string    `json:"language"`
	Framework   string    `json:"framework"`
}

// StorageStructure hiérarchie fichiers
type StorageStructure struct {
	BasePath     string             `json:"base_path"`
	TotalSize    int64              `json:"total_size_bytes"`
	TotalFiles   int                `json:"total_files"`
	TotalFolders int                `json:"total_folders"`
	Hierarchy    []HierarchyLevel   `json:"hierarchy"`
	Structure    string             `json:"ascii_tree"`
}

// HierarchyLevel représente un niveau hiérarchique
type HierarchyLevel struct {
	Level       int    `json:"level"`
	Name        string `json:"name"`
	Description string `json:"description"`
	PathPattern string `json:"path_pattern"`
}

// APIStructure infos API
type APIStructure struct {
	BaseURL   string `json:"base_url"`
	Port      int    `json:"port"`
	Framework string `json:"framework"`
	Routes    int    `json:"total_routes"`
}

// ModelInfo information sur les modèles de données
type ModelInfo struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Fields      map[string]string      `json:"fields"`
	Example     map[string]interface{} `json:"example"`
}

// EndpointInfo détails endpoint
type EndpointInfo struct {
	Method      string                 `json:"method"`
	Path        string                 `json:"path"`
	Description string                 `json:"description"`
	Params      []string               `json:"params"`
	Request     map[string]interface{} `json:"request_example"`
	Response    map[string]interface{} `json:"response_example"`
}

// SystemInfo infos système
type SystemInfo struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	GoVersion    string `json:"go_version"`
	GinVersion   string `json:"gin_version"`
	GOOS         string `json:"goos"`
	GOARCH       string `json:"goarch"`
}

// ============================================================================
// Handlers - Endpoints introspection
// ============================================================================

var appStartTime time.Time

func init() {
	appStartTime = time.Now()
}

// getStructure retourne structure complète application
func (s *Server) getStructure(c *gin.Context) {
	structure := StructureInfo{
		Application: AppInfo{
			Name:        "Le Parnasse Numérique",
			Version:     "1.0",
			Description: "Plateforme intelligente de création poétique avec IA locale",
			StartTime:   appStartTime,
			Uptime:      int64(time.Since(appStartTime).Seconds()),
			Language:    "Go 1.21+",
			Framework:   "Gin + Ollama",
		},
		Storage: s.getStorageStructure(),
		API: APIStructure{
			BaseURL:   "http://localhost:8000",
			Port:      8000,
			Framework: "Gin-gonic",
			Routes:    15,
		},
		Models:    s.getModelsInfo(),
		Endpoints: s.getEndpointsInfo(),
		System:    s.getSystemInfo(),
	}

	c.JSON(200, structure)
}

// getHierarchy retourne la hiérarchie Étagère → Bloc → Note
func (s *Server) getHierarchy(c *gin.Context) {
	hierarchy := map[string]interface{}{
		"name":        "Le Parnasse Hierarchy",
		"description": "Hiérarchie de stockage et d'organisation des notes",
		"levels": []map[string]interface{}{
			{
				"level":       1,
				"name":        "Étagère (Shelf)",
				"description": "Collection de blocs-notes",
				"path":        "etageres/{etagere_id}/",
				"operations": []string{
					"GET /api/etageres - Lister toutes",
					"POST /api/etageres - Créer",
					"GET /api/etageres/:id - Récupérer",
				},
				"example": map[string]interface{}{
					"id":          "uuid-1234",
					"title":       "Bureau",
					"category_id": "desk",
					"order":       0,
				},
			},
			{
				"level":       2,
				"name":        "Bloc (Notebook)",
				"description": "Collection de notes",
				"path":        "etageres/{etagere_id}/{bloc_id}/",
				"operations": []string{
					"GET /api/etageres/:id/blocs - Lister",
					"POST /api/etageres/:id/blocs - Créer",
					"PUT /api/etageres/:id/blocs/:bid - Modifier",
				},
				"example": map[string]interface{}{
					"id":        "uuid-5678",
					"title":     "Poésie d'amour",
					"category":  "poetry",
					"pinned":    false,
					"etagere_id": "uuid-1234",
				},
			},
			{
				"level":       3,
				"name":        "Note (Entry)",
				"description": "Texte brut (texte poétique, reflexion)",
				"path":        "etageres/{etagere_id}/{bloc_id}/{note_id}.txt",
				"operations": []string{
					"GET /api/etageres/:id/blocs/:bid/notes - Lister",
					"POST /api/etageres/:id/blocs/:bid/notes - Créer",
					"PUT /api/etageres/:id/blocs/:bid/notes/:nid - Modifier",
					"DELETE /api/etageres/:id/blocs/:bid/notes/:nid - Supprimer",
				},
				"example": map[string]interface{}{
					"id":      "uuid-9012",
					"title":   "Une fleur bleue",
					"content": "Une fleur bleue dans le cœur de la nuit...",
					"tags":    []string{"amour", "nuit"},
				},
			},
		},
	}

	c.JSON(200, hierarchy)
}

// getMetadata retourne infos brutes application
func (s *Server) getMetadata(c *gin.Context) {
	libraries, _ := s.storage.ListLibraries()
	totalNotes := 0
	totalBlocs := 0
	totalEtageres := 0

	for _, lib := range libraries {
		etageres, _ := s.storage.ListEtageres(lib.ID)
		totalEtageres += len(etageres)
		for _, etagere := range etageres {
			blocs, _ := s.storage.ListBlocs(lib.ID, etagere.ID)
			totalBlocs += len(blocs)
			for _, bloc := range blocs {
				notes, _ := s.storage.ListNotes(lib.ID, etagere.ID, bloc.ID)
				totalNotes += len(notes)
			}
		}
	}

	mem := s.agent.GetMemory()
	metadata := map[string]interface{}{
		"timestamp": time.Now(),
		"statistics": map[string]interface{}{
			"total_libraries": len(libraries),
			"total_etageres":  totalEtageres,
			"total_blocs":     totalBlocs,
			"total_notes":     totalNotes,
		},
		"memory": map[string]interface{}{
			"tags_count":     len(mem.Tags),
			"timeline_count": len(mem.Timeline),
		},
		"storage": map[string]interface{}{
			"path": s.storage.BasePath(),
		},
		"agent": map[string]interface{}{
			"memory_version": mem.Version,
			"last_sync":      mem.LastSync,
		},
	}

	c.JSON(200, metadata)
}

// getTree retourne l'arborescence en format texte
func (s *Server) getTree(c *gin.Context) {
	libraries, _ := s.storage.ListLibraries()

	tree := "Le Parnasse Structure\n"

	for _, lib := range libraries {
		tree += fmt.Sprintf("├── library: %s/\n", lib.ID)
		etageres, _ := s.storage.ListEtageres(lib.ID)
		for i, etagere := range etageres {
			blocs, _ := s.storage.ListBlocs(lib.ID, etagere.ID)
			isLastEtagere := i == len(etageres)-1

			prefix := "│   "
			if isLastEtagere {
				prefix = "    "
				tree += fmt.Sprintf("└── %s/\n", etagere.ID)
			} else {
				tree += fmt.Sprintf("├── %s/\n", etagere.ID)
			}

			for j, bloc := range blocs {
				notes, _ := s.storage.ListNotes(lib.ID, etagere.ID, bloc.ID)
				isLastBloc := j == len(blocs)-1

				subPrefix := "├── "
				if isLastBloc {
					subPrefix = "└── "
				}
				tree += fmt.Sprintf("%s%s%s/ (%d notes)\n", prefix, subPrefix, bloc.ID, len(notes))

				for k, note := range notes {
					notePrefix := "├── "
					if k == len(notes)-1 {
						notePrefix = "└── "
					}
					tree += fmt.Sprintf("%s%s%s%s.txt\n", prefix, "    ", notePrefix, note.ID)
				}
			}
		}
	}

	c.JSON(200, map[string]interface{}{
		"tree": tree,
	})
}

// ============================================================================
// Helper functions
// ============================================================================

func (s *Server) getStorageStructure() StorageStructure {
	_, _ = os.Stat(s.storage.BasePath())
	size, _ := s.getDirSize(s.storage.BasePath())
	files, dirs := s.countFilesAndDirs(s.storage.BasePath())

	return StorageStructure{
		BasePath:     s.storage.BasePath(),
		TotalSize:    size,
		TotalFiles:   files,
		TotalFolders: dirs,
		Hierarchy: []HierarchyLevel{
			{
				Level:       1,
				Name:        "Étagère",
				Description: "Collection de blocs-notes",
				PathPattern: "etageres/{uuid}/",
			},
			{
				Level:       2,
				Name:        "Bloc",
				Description: "Collection de notes",
				PathPattern: "etageres/{uuid}/{uuid}/",
			},
			{
				Level:       3,
				Name:        "Note",
				Description: "Fichier texte brut",
				PathPattern: "etageres/{uuid}/{uuid}/{uuid}.txt",
			},
		},
		Structure: "Voir endpoint /api/introspect/tree",
	}
}

func (s *Server) getModelsInfo() []ModelInfo {
	return []ModelInfo{
		{
			Name:        "Etagere",
			Description: "Shelf/Collection de blocs",
			Fields: map[string]string{
				"id":          "UUID unique",
				"title":       "Nom de l'étagère",
				"category_id": "Type de catégorie",
				"order":       "Ordre de tri",
				"created_date": "Date création",
			},
		},
		{
			Name:        "Bloc",
			Description: "Notebook/Collection de notes",
			Fields: map[string]string{
				"id":                  "UUID unique",
				"etagere_id":          "Parent UUID",
				"title":               "Titre bloc",
				"category":            "Genre (poetry, journal, research)",
				"pinned":              "Épinglé?",
				"last_viewed_note_id": "Dernière note consultée",
				"created_date":        "Date création",
			},
		},
		{
			Name:        "Note",
			Description: "Entry/Texte brut",
			Fields: map[string]string{
				"id":               "UUID unique",
				"bloc_id":          "Parent UUID",
				"title":            "Titre note",
				"content":          "Texte brut ASCII",
				"tags":             "Array de tags",
				"source_file_type": "Origine (none, image, pdf, html)",
				"created_date":     "Date création",
			},
		},
		{
			Name:        "MemoryTag",
			Description: "Tag auto-créé par agent",
			Fields: map[string]string{
				"id":        "UUID unique",
				"label":     "Tag label (ex: amour:thème)",
				"note_id":   "Source note UUID",
				"excerpt":   "Fragment de texte",
				"sensitive": "Masqué à l'agent?",
			},
		},
	}
}

func (s *Server) getEndpointsInfo() []EndpointInfo {
	return []EndpointInfo{
		{
			Method:      "GET",
			Path:        "/health",
			Description: "Health check",
			Params:      []string{},
			Response: map[string]interface{}{
				"status": "ok",
			},
		},
		{
			Method:      "GET",
			Path:        "/api/etageres",
			Description: "Lister toutes les étagères",
			Params:      []string{},
			Response: map[string]interface{}{
				"count":     2,
				"etageres": []interface{}{},
			},
		},
		{
			Method:      "POST",
			Path:        "/api/etageres",
			Description: "Créer une étagère",
			Params:      []string{"title", "category_id"},
			Request: map[string]interface{}{
				"title":       "Bureau",
				"category_id": "desk",
			},
		},
		{
			Method:      "GET",
			Path:        "/api/etageres/:id/blocs",
			Description: "Lister blocs d'une étagère",
			Params:      []string{"etagere_id"},
			Response: map[string]interface{}{
				"count": 3,
				"blocs": []interface{}{},
			},
		},
		{
			Method:      "POST",
			Path:        "/api/etageres/:id/blocs/:bid/notes",
			Description: "Créer une note",
			Params:      []string{"etagere_id", "bloc_id", "title", "content", "tags"},
			Request: map[string]interface{}{
				"title":   "Une fleur bleue",
				"content": "Texte poétique...",
				"tags":    []string{"amour"},
			},
		},
		{
			Method:      "PUT",
			Path:        "/api/etageres/:id/blocs/:bid/notes/:nid",
			Description: "Modifier une note",
			Params:      []string{"content"},
			Request: map[string]interface{}{
				"content": "Nouveau contenu...",
			},
		},
		{
			Method:      "DELETE",
			Path:        "/api/etageres/:id/blocs/:bid/notes/:nid",
			Description: "Supprimer une note",
			Params:      []string{},
		},
		{
			Method:      "POST",
			Path:        "/api/agent/message",
			Description: "Chat avec agent IA",
			Params:      []string{"user_message", "context_note_id", "use_memory"},
			Request: map[string]interface{}{
				"user_message":    "Analyse ce texte",
				"context_note_id": "uuid",
				"use_memory":      true,
			},
		},
	}
}

func (s *Server) getSystemInfo() SystemInfo {
	return SystemInfo{
		OS:           "Linux/Windows/macOS",
		Architecture: "x86_64/ARM64",
		GoVersion:    "1.21+",
		GinVersion:   "1.9.1",
		GOOS:         os.Getenv("GOOS"),
		GOARCH:       os.Getenv("GOARCH"),
	}
}

func (s *Server) getDirSize(path string) (int64, error) {
	var size int64
	err := filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			size += info.Size()
		}
		return err
	})
	return size, err
}

func (s *Server) countFilesAndDirs(path string) (int, int) {
	files := 0
	dirs := 0
	filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			dirs++
		} else {
			files++
		}
		return nil
	})
	return files, dirs
}

// getDebugContext retourne les dernières entrées du log de contexte RAG
func (s *Server) getDebugContext(c *gin.Context) {
	logFile := s.dataPath + "/coeur-context.log"
	data, err := os.ReadFile(logFile)
	if err != nil {
		c.JSON(200, gin.H{
			"error": "fichier de log non trouvé",
			"path": logFile,
		})
		return
	}
	lines := strings.Split(string(data), "\n")
	// Prendre les 20 dernières lignes non vides
	var lastLines []string
	for i := len(lines) - 1; i >= 0 && len(lastLines) < 20; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			lastLines = append([]string{lines[i]}, lastLines...)
		}
	}
	c.JSON(200, gin.H{
		"log_file": logFile,
		"entries": lastLines,
		"total_lines": len(lines),
	})
}

// DebugRAGRequest représente une requête de test RAG avec paramètres ajustables
type DebugRAGRequest struct {
	Query          string  `json:"query"`
	Threshold      float32 `json:"threshold,omitempty"`  // seuil de pertinence (défaut 0.3)
	TopK           int     `json:"top_k,omitempty"`      // nombre de résultats (défaut 5)
	SemanticWeight float32 `json:"semantic_weight,omitempty"`  // poids score sémantique (0‑1)
	HierarchyWeight float32 `json:"hierarchy_weight,omitempty"` // poids hiérarchie (0‑1)
	FreshnessWeight float32 `json:"freshness_weight,omitempty"` // poids fraîcheur (0‑1)
}

// postDebugRAG exécute une recherche RAG avec paramètres ajustables
func (s *Server) postDebugRAG(c *gin.Context) {
	var req DebugRAGRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "requête invalide"})
		return
	}
	if req.Query == "" {
		c.JSON(400, gin.H{"error": "query requise"})
		return
	}
	// Valeurs par défaut
	if req.Threshold == 0 {
		req.Threshold = 0.3
	}
	if req.TopK == 0 {
		req.TopK = 5
	}
	if req.SemanticWeight == 0 && req.HierarchyWeight == 0 && req.FreshnessWeight == 0 {
		// Par défaut : poids égaux
		req.SemanticWeight = 0.5
		req.HierarchyWeight = 0.5
		req.FreshnessWeight = 0.0
	}
	// Normaliser les poids (somme = 1)
	total := req.SemanticWeight + req.HierarchyWeight + req.FreshnessWeight
	if total > 0 {
		req.SemanticWeight /= total
		req.HierarchyWeight /= total
		req.FreshnessWeight /= total
	}
	// Récupérer l'ID de la library principale
	parnasseLibID := s.getParnasseLibraryID()
	if parnasseLibID == "" {
		c.JSON(500, gin.H{"error": "library principale non trouvée"})
		return
	}
	// Créer un scope library
	scope := rag.ScopeFilter{
		Level:     rag.ScopeLibrary,
		LibraryID: parnasseLibID,
	}
	// Exécuter la recherche RAG (pour l'instant avec les paramètres par défaut du indexer)
	// TODO: ajuster les poids dans l'indexer (nécessite modification du package rag)
	ragCtx := rag.NewRAGContext(s.indexer)
	results, err := ragCtx.SearchContextScoped(req.Query, scope, req.TopK)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	// Filtrer par seuil
	var filtered []rag.RawScopedResult
	for _, r := range results {
		if r.Score >= req.Threshold {
			filtered = append(filtered, r)
		}
	}
	// Calculer les scores pondérés (simplifié)
	// Pour l'instant, on retourne les scores bruts
	// Plus tard, on pourra appliquer la pondération
	c.JSON(200, gin.H{
		"query": req.Query,
		"params": gin.H{
			"threshold": req.Threshold,
			"top_k": req.TopK,
			"semantic_weight": req.SemanticWeight,
			"hierarchy_weight": req.HierarchyWeight,
			"freshness_weight": req.FreshnessWeight,
		},
		"total_results": len(results),
		"filtered_results": len(filtered),
		"results": filtered,
	})
}

// RegisterIntrospectionRoutes enregistre les endpoints introspection
func (s *Server) registerIntrospectionRoutes() {
	s.router.GET("/api/introspect/structure", s.getStructure)
	s.router.GET("/api/introspect/hierarchy", s.getHierarchy)
	s.router.GET("/api/introspect/metadata", s.getMetadata)
	s.router.GET("/api/introspect/tree", s.getTree)
	s.router.GET("/api/debug/context", s.getDebugContext)
	s.router.POST("/api/debug/rag", s.postDebugRAG)
}
