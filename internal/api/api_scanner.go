// api_scanner.go — Pont entre le Cœur et le Scanner Parnasse (:9999)
//
// L'étagère Scanner est une fenêtre sur les fichiers du workspace.
// Elle ne stocke rien — elle regarde en direct ce que le scanner indexe.
//
// Le Jardinier, lui, laboure et dépose ses récoltes dans la Serre.
// Ce fichier ne s'occupe que de la fenêtre.
//
// Hiérarchie virtuelle :
//   Étagère "Scanner"
//   ├── Bloc "coeur/"          ← répertoire racine surveillé
//   │   ├── cmd/main.go        ← fichier (lecture seule)
//   │   └── internal/...
//   ├── Bloc "Chronos/"
//   └── Bloc ".openclaw/workspace/"

package api

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const scannerBaseURL = "http://127.0.0.1:9999"

// ScannerEntry représente un fichier ou dossier dans l'explorateur.
type ScannerEntry struct {
	Name     string  `json:"name"`
	Path     string  `json:"path"`
	IsDir    bool    `json:"is_dir"`
	Size     int64   `json:"size,omitempty"`
	Modified string  `json:"modified,omitempty"`
	Ext      string  `json:"ext,omitempty"`
	Score    float64 `json:"score,omitempty"` // résonance si recherche
}

// registerScannerRoutes ajoute les endpoints de l'étagère virtuelle Scanner.
func (s *Server) registerScannerRoutes() {
	s.router.GET("/api/scanner/shelf", s.scannerShelf)
	s.router.GET("/api/scanner/browse", s.scannerBrowse)
	s.router.GET("/api/scanner/file", s.scannerFile)
	s.router.GET("/api/scanner/search", s.scannerSearch)
	s.router.GET("/api/scanner/neighbors", s.scannerNeighbors)
	s.router.GET("/api/scanner/stats", s.scannerStats)
}

// ── GET /api/scanner/shelf — l'étagère virtuelle ──

func (s *Server) scannerShelf(c *gin.Context) {
	status, err := s.getScannerStatus()
	if err != nil {
		c.JSON(500, gin.H{"error": "Scanner inaccessible: " + err.Error()})
		return
	}

	entries := make([]ScannerEntry, 0)
	for _, dir := range status.WatchedDirs {
		cleanName := strings.TrimSuffix(strings.TrimSuffix(dir, "/"), "\\")
		entries = append(entries, ScannerEntry{
			Name:  cleanName,
			Path:  dir,
			IsDir: true,
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})

	c.JSON(200, gin.H{
		"shelf_title": "Scanner",
		"shelf_desc": "Fenêtre sur les fichiers du workspace — regarder sans toucher.",
		"entries":    entries,
		"count":      len(entries),
	})
}

// ── GET /api/scanner/browse?path=...&type=...&date_from=...&date_to=... — contenu d'un dossier ──

func (s *Server) scannerBrowse(c *gin.Context) {
	path := c.Query("path")
	if path == "" {
		c.JSON(400, gin.H{"error": "paramètre 'path' requis"})
		return
	}

	typeFilter := c.Query("type")
	dateFrom := c.Query("date_from")
	dateTo := c.Query("date_to")
	search := c.Query("q")

	status, err := s.getScannerStatus()
	if err != nil {
		c.JSON(500, gin.H{"error": "Scanner inaccessible"})
		return
	}
	if !s.isPathAllowed(path, status.WatchedDirs) {
		c.JSON(403, gin.H{"error": "Chemin non surveillé"})
		return
	}

	var absPath string
	if filepath.IsAbs(path) {
		absPath = path
	} else {
		absPath = filepath.Join(s.dataPath, "..", path)
	}
	entries, err := os.ReadDir(absPath)
	if err != nil {
		c.JSON(500, gin.H{"error": "Lecture dossier: " + err.Error()})
		return
	}

	var dateFromTime, dateToTime time.Time
	if dateFrom != "" {
		dateFromTime, _ = time.Parse("2006-01-02", dateFrom)
	}
	if dateTo != "" {
		dateToTime, _ = time.Parse("2006-01-02", dateTo)
		dateToTime = dateToTime.Add(24 * time.Hour)
	}

	result := make([]ScannerEntry, 0)
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") && !strings.HasSuffix(name, ".md") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		ext := strings.TrimPrefix(filepath.Ext(name), ".")
		if typeFilter != "" {
			if typeFilter == "dir" && !e.IsDir() {
				continue
			}
			if typeFilter != "dir" && ext != typeFilter {
				continue
			}
		}
		modTime := info.ModTime()
		if !dateFromTime.IsZero() && modTime.Before(dateFromTime) {
			continue
		}
		if !dateToTime.IsZero() && modTime.After(dateToTime) {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(search)) {
			continue
		}
		relPath := filepath.ToSlash(filepath.Join(path, name))
		entry := ScannerEntry{
			Name:     name,
			Path:     relPath,
			IsDir:    e.IsDir(),
			Size:     info.Size(),
			Modified: modTime.Format("2006-01-02 15:04"),
			Ext:      ext,
		}
		result = append(result, entry)
	}

	sort.Slice(result, func(i, j int) bool {
		if result[i].IsDir != result[j].IsDir {
			return result[i].IsDir
		}
		return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name)
	})

	typeCount := map[string]int{}
	for _, e := range result {
		if e.Ext != "" {
			typeCount[e.Ext]++
		}
	}
	dateCount := map[string]int{}
	for _, e := range result {
		if !e.IsDir {
			day := e.Modified[:10]
			dateCount[day]++
		}
	}

	c.JSON(200, gin.H{
		"path":       path,
		"entries":    result,
		"count":      len(result),
		"type_count": typeCount,
		"date_count": dateCount,
		"total_size": sumSizes(result),
	})
}

// ── GET /api/scanner/file?path=... — contenu d'un fichier ──

func (s *Server) scannerFile(c *gin.Context) {
	path := c.Query("path")
	log.Printf("[DEBUG scannerFile] path reçu: '%s'", path)
	if path == "" {
		c.JSON(400, gin.H{"error": "paramètre 'path' requis"})
		return
	}

	// Nettoyer le préfixe file:/// si présent (provenant du scanner)
	if strings.HasPrefix(path, "file:///") {
		path = path[len("file:///"):]
		log.Printf("[DEBUG scannerFile] après stripping file:///: '%s'", path)
	}
	// Défense : enlever un / au début (p. ex. /C:/... qui viendrait
	// d'un strip incomplet de file:/// côté Flutter)
	path = strings.TrimPrefix(path, "/")

	status, err := s.getScannerStatus()
	if err != nil {
		c.JSON(500, gin.H{"error": "Scanner inaccessible: " + err.Error()})
		return
	}
	log.Printf("[DEBUG scannerFile] path='%s' WatchedDirs=%v", path, status.WatchedDirs)
	if !s.isPathAllowed(path, status.WatchedDirs) {
		log.Printf("[DEBUG scannerFile] BLOQUÉ: isPathAllowed false pour '%s' dans %v", path, status.WatchedDirs)
		c.JSON(403, gin.H{"error": "Chemin non surveillé"})
		return
	}

	var absPath string
	if filepath.IsAbs(path) {
		absPath = path
	} else {
		absPath = filepath.Join(s.dataPath, "..", path)
	}

	info, err := os.Stat(absPath)
	if err != nil {
		c.JSON(404, gin.H{"error": "Fichier introuvable: " + err.Error()})
		return
	}
	if info.IsDir() {
		c.JSON(400, gin.H{"error": "C'est un dossier, utilisez /api/scanner/browse"})
		return
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	textExts := map[string]bool{
		".go": true, ".md": true, ".py": true, ".js": true, ".ts": true,
		".json": true, ".yaml": true, ".yml": true, ".toml": true,
		".txt": true, ".html": true, ".css": true, ".scss": true,
		".sh": true, ".ps1": true, ".bat": true, ".cfg": true, ".conf": true,
		".xml": true, ".sql": true, ".rs": true, ".dart": true,
		".java": true, ".c": true, ".cpp": true, ".h": true, ".hpp": true,
	}

	if textExts[ext] {
		content, err := os.ReadFile(absPath)
		if err != nil {
			c.JSON(500, gin.H{"error": "Lecture fichier: " + err.Error()})
			return
		}
		maxLen := 100 * 1024
		truncated := false
		if len(content) > maxLen {
			content = content[:maxLen]
			truncated = true
		}
		c.JSON(200, gin.H{
			"path":      path,
			"name":      info.Name(),
			"size":      info.Size(),
			"modified":  info.ModTime().Format("2006-01-02 15:04"),
			"ext":       ext,
			"content":   string(content),
			"truncated": truncated,
			"lines":     strings.Count(string(content), "\n") + 1,
			"text":      true,
		})
	} else {
		c.JSON(200, gin.H{
			"path":       path,
			"name":       info.Name(),
			"size":       info.Size(),
			"modified":   info.ModTime().Format("2006-01-02 15:04"),
			"ext":        ext,
			"text":       false,
			"media_type": s.guessMediaType(ext),
		})
	}
}

// ── GET /api/scanner/search?q=...&gravity=... — recherche résonance ──

func (s *Server) scannerSearch(c *gin.Context) {
	query := c.Query("q")
	if query == "" {
		c.JSON(400, gin.H{"error": "paramètre 'q' requis"})
		return
	}

	body := map[string]interface{}{
		"query":   query,
		"gravity": 0.3,
		"mode":    "hybrid",
	}

	if g := c.Query("gravity"); g != "" {
		if v, err := strconv.ParseFloat(g, 64); err == nil {
			body["gravity"] = v
		}
	}

	resp, err := http.Post(
		scannerBaseURL+"/search",
		"application/json",
		jsonBody(body),
	)
	if err != nil {
		c.JSON(502, gin.H{"error": "Scanner injoignable: " + err.Error()})
		return
	}
	defer resp.Body.Close()

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)

	c.JSON(200, result)
}

// ── GET /api/scanner/neighbors?path=... — voisins vectoriels ──

func (s *Server) scannerNeighbors(c *gin.Context) {
	path := c.Query("path")
	if path == "" {
		c.JSON(400, gin.H{"error": "paramètre 'path' requis"})
		return
	}

	body := map[string]interface{}{
		"path":  path,
		"top_k": 5,
	}

	resp, err := http.Post(
		scannerBaseURL+"/neighbors",
		"application/json",
		jsonBody(body),
	)
	if err != nil {
		c.JSON(502, gin.H{"error": "Scanner injoignable"})
		return
	}
	defer resp.Body.Close()

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)

	c.JSON(200, result)
}

// ── GET /api/scanner/stats?path=... — statistiques par type et date ──

func (s *Server) scannerStats(c *gin.Context) {
	path := c.Query("path")
	if path == "" {
		path = "."
	}

	status, err := s.getScannerStatus()
	if err != nil {
		c.JSON(500, gin.H{"error": "Scanner inaccessible"})
		return
	}
	if path != "." && !s.isPathAllowed(path, status.WatchedDirs) {
		c.JSON(403, gin.H{"error": "Chemin non surveillé"})
		return
	}

	var absPath string
	if filepath.IsAbs(path) {
		absPath = path
	} else {
		absPath = filepath.Join(s.dataPath, "..", path)
	}

	typeCount := map[string]int{}
	dateCount := map[string]int{}
	var totalSize int64
	var totalFiles int

	_ = filepath.Walk(absPath, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		ext := strings.TrimPrefix(filepath.Ext(info.Name()), ".")
		if ext != "" {
			typeCount[ext]++
		}
		day := info.ModTime().Format("2006-01-02")
		dateCount[day]++
		totalSize += info.Size()
		totalFiles++
		return nil
	})

	c.JSON(200, gin.H{
		"path":         path,
		"total_files":  totalFiles,
		"total_size":   totalSize,
		"type_count":   typeCount,
		"date_count":   dateCount,
		"unique_types": len(typeCount),
		"unique_dates": len(dateCount),
	})
}

// ── Helpers ──

func sumSizes(entries []ScannerEntry) int64 {
	var total int64
	for _, e := range entries {
		total += e.Size
	}
	return total
}

type scannerRawResponse struct {
	IndexSize int              `json:"index_size"`
	Scanner   scannerRawConfig `json:"scanner"`
}

type scannerRawConfig struct {
	Dirs    []string `json:"dirs"`
	Running bool     `json:"running"`
	Enabled bool     `json:"enabled"`
}

type scannerStatus struct {
	WatchedDirs []string
	Running     bool
	VectorCount int
	FileCount   int
}

func (s *Server) getScannerStatus() (*scannerStatus, error) {
	resp, err := http.Get(scannerBaseURL + "/status")
	if err != nil {
		return nil, fmt.Errorf("GET /status: %w", err)
	}
	defer resp.Body.Close()

	var raw scannerRawResponse
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}

	dirs := make([]string, 0, len(raw.Scanner.Dirs))
	for _, d := range raw.Scanner.Dirs {
		dirs = append(dirs, filepath.ToSlash(d))
	}

	return &scannerStatus{
		WatchedDirs: dirs,
		Running:     raw.Scanner.Running,
		VectorCount: raw.IndexSize,
		FileCount:   raw.IndexSize,
	}, nil
}

func (s *Server) isPathAllowed(path string, allowed []string) bool {
	clean := filepath.ToSlash(path)
	// Défense : enlever un / au début (p. ex. /C:/... après un stripping
	// incomplet de file:/// côté Flutter)
	clean = strings.TrimPrefix(clean, "/")
	for _, a := range allowed {
		allowedPath := filepath.ToSlash(a)
		if strings.HasPrefix(clean, allowedPath) {
			return true
		}
	}
	return false
}

func (s *Server) guessMediaType(ext string) string {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return "image"
	case ".mp3", ".wav", ".ogg", ".flac":
		return "audio"
	case ".mp4", ".mov", ".avi":
		return "video"
	case ".pdf":
		return "document"
	default:
		return "binary"
	}
}

func jsonBody(v interface{}) io.Reader {
	b, _ := json.Marshal(v)
	return strings.NewReader(string(b))
}
