package rag

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nicol/parnasse-backend/internal/vstar"
)

// File categories for indexing strategy
type FileCategory int

const (
	CategoryText    FileCategory = iota // plain text / markdown
	CategoryJSON                        // structured data
	CategoryCode                        // source code (extract comments)
)

// commentExtractors defines line and block comment markers per language.
type commentDef struct {
	line        []string // line comment prefixes (e.g. "//", "#")
	blockOpen   []string // block comment openers (e.g. "/*")
	blockClose  []string // block comment closers (e.g. "*/")
	docOpen     []string // doc comment openers (e.g. "/**")
}

// Extensions VStar (fichiers binaires d'encre) — traités spécialement
var vstarExtensions = map[string]bool{
	".vstar": true,
	".vst":   true,
}

var codeExtensions = map[string]commentDef{
	".go": {
		line:      []string{"//"},
		blockOpen: []string{"/*"},
		blockClose: []string{"*/"},
		docOpen:   []string{"/**"},
	},
	".kt": {
		line:      []string{"//"},
		blockOpen: []string{"/*"},
		blockClose: []string{"*/"},
		docOpen:   []string{"/**"},
	},
	".java": {
		line:      []string{"//"},
		blockOpen: []string{"/*"},
		blockClose: []string{"*/"},
		docOpen:   []string{"/**"},
	},
	".dart": {
		line:      []string{"//", "///"},
		blockOpen: []string{"/*"},
		blockClose: []string{"*/"},
		docOpen:   []string{"/**", "///"},
	},
	".py": {
		line:      []string{"#"},
		blockOpen: []string{`"""`, "'''"},
		blockClose: []string{`"""`, "'''"},
		docOpen:   []string{`"""`, "'''"},
	},
	".js": {
		line:      []string{"//"},
		blockOpen: []string{"/*"},
		blockClose: []string{"*/"},
		docOpen:   []string{"/**"},
	},
	".ts": {
		line:      []string{"//"},
		blockOpen: []string{"/*"},
		blockClose: []string{"*/"},
		docOpen:   []string{"/**"},
	},
	".rs": {
		line:      []string{"//", "///", "//!"},
		blockOpen: []string{"/*"},
		blockClose: []string{"*/"},
		docOpen:   []string{"/**", "///", "//!"},
	},
	".c": {
		line:      []string{"//"},
		blockOpen: []string{"/*"},
		blockClose: []string{"*/"},
		docOpen:   []string{"/**"},
	},
	".cpp": {
		line:      []string{"//"},
		blockOpen: []string{"/*"},
		blockClose: []string{"*/"},
		docOpen:   []string{"/**"},
	},
	".h": {
		line:      []string{"//"},
		blockOpen: []string{"/*"},
		blockClose: []string{"*/"},
		docOpen:   []string{"/**"},
	},
	".yaml": {
		line:      []string{"#"},
	},
	".yml": {
		line:      []string{"#"},
	},
	".toml": {
		line:      []string{"#"},
	},
	".sh": {
		line:      []string{"#"},
	},
	".ps1": {
		line:      []string{"#"},
	},
	".lua": {
		line:      []string{"--"},
		blockOpen: []string{"--[["},
		blockClose: []string{"]]"},
	},
	".sql": {
		line:      []string{"--"},
		blockOpen: []string{"/*"},
		blockClose: []string{"*/"},
	},
	".css": {
		blockOpen: []string{"/*"},
		blockClose: []string{"*/"},
	},
}

// ScannerConfig defines watched directories and file patterns.
type ScannerConfig struct {
	Enabled           bool          `json:"enabled"`
	Dirs              []string      `json:"dirs"`
	Patterns          []string      `json:"patterns"`           // global file patterns
	CodePatterns      []string      `json:"code_patterns"`      // code extensions for comment extraction
	ExtractComments   bool          `json:"extract_comments"`   // enable code comment extraction
	IncludeFullCode   bool          `json:"include_full_code"`  // also index full source (not just comments)
	Interval          time.Duration `json:"-"`                  // scan interval
	IntervalSeconds   float64       `json:"interval_seconds"`   // serializable
	MaxFileSize       int64         `json:"max_file_size"`      // skip files larger than this (default 10MB)
	ExcludeDirs       []string      `json:"exclude_dirs"`       // user-defined directories to skip
}

// DefaultScannerConfig returns a disabled config with sensible defaults.
func DefaultScannerConfig() ScannerConfig {
	// Build list of code extensions for comment extraction
	var codeExts []string
	for ext := range codeExtensions {
		codeExts = append(codeExts, ext)
	}

	return ScannerConfig{
		Enabled:         false,
		Dirs:            []string{},
		Patterns:        []string{".md", ".json", ".txt", ".rst", ".adoc", ".org"},
		CodePatterns:    codeExts,
		ExtractComments: true,
		IncludeFullCode: false,
		Interval:        0,
		IntervalSeconds: 0,
		MaxFileSize:     512 * 1024, // 512 KB — garde le code et les notes, filtre les datasets ML
	}
}

// FileScanner walks directories and feeds files into the Indexer pipeline.
type FileScanner struct {
	mu       sync.Mutex
	config   ScannerConfig
	indexer  *Indexer
	running  bool
	stopCh   chan struct{}

	// OnFileIndexed, si non nul, est appelé après chaque fichier indexé.
	// Permet au Jardinier (externe) d'enrichir le fichier sans couplage.
	OnFileIndexed func(noteID, title, content string, tags []string, libraryID, etagereID, blocID string)
}

// NewFileScanner creates a FileScanner bound to the given Indexer.
func NewFileScanner(indexer *Indexer, config ScannerConfig) *FileScanner {
	return &FileScanner{
		config:  config,
		indexer: indexer,
		stopCh:  make(chan struct{}),
	}
}

// UpdateConfig replaces the scanner config live.
func (fs *FileScanner) UpdateConfig(cfg ScannerConfig) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	cfg.Interval = time.Duration(cfg.IntervalSeconds * float64(time.Second))
	fs.config = cfg
}

// Config returns a copy of the current config.
func (fs *FileScanner) Config() ScannerConfig {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.config
}

// IsRunning returns whether the background watcher is active.
func (fs *FileScanner) IsRunning() bool {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.running
}

// ScanOnce walks all configured directories once and submits IndexJobs.
func (fs *FileScanner) ScanOnce() (int, error) {
	fs.mu.Lock()
	cfg := fs.config
	fs.mu.Unlock()

	if !cfg.Enabled {
		return 0, fmt.Errorf("scanner is disabled")
	}

	total := 0
	for _, dir := range cfg.Dirs {
		n, err := fs.scanDir(dir, cfg)
		total += n
		if err != nil {
			log.Printf("[Scanner] error scanning %s: %v", dir, err)
		}
	}
	return total, nil
}

// Start begins background scanning at the configured interval.
func (fs *FileScanner) Start() {
	fs.mu.Lock()
	if fs.running {
		fs.mu.Unlock()
		return
	}
	fs.running = true
	fs.mu.Unlock()

	go func() {
		log.Printf("[Scanner] background watcher started")
		defer func() {
			fs.mu.Lock()
			fs.running = false
			fs.mu.Unlock()
		}()

		for {
			fs.mu.Lock()
			cfg := fs.config
			fs.mu.Unlock()

			if !cfg.Enabled {
				select {
				case <-fs.stopCh:
					return
				case <-time.After(30 * time.Second):
					continue
				}
			}

			n, _ := fs.ScanOnce()
			if n > 0 {
				log.Printf("[Scanner] scanned %d files", n)
			}

			if cfg.Interval <= 0 {
				return
			}

			select {
			case <-fs.stopCh:
				return
			case <-time.After(cfg.Interval):
			}
		}
	}()
}

// Stop halts the background watcher.
func (fs *FileScanner) Stop() {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.running {
		close(fs.stopCh)
		fs.stopCh = make(chan struct{})
		fs.running = false
	}
}

// scanDir walks a directory and submits each matching file as an IndexJob.
func (fs *FileScanner) scanDir(dir string, cfg ScannerConfig) (int, error) {
	count := 0
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			base := filepath.Base(path)
			// Conventions système — dossiers cachés ou temporaires
			if strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_") {
				return filepath.SkipDir
			}
			// Seules les exclusions configurées par l'utilisateur via l'API
			for _, ed := range cfg.ExcludeDirs {
				if base == ed {
					return filepath.SkipDir
				}
			}
			return nil
		}

		// Skip large files
		if info.Size() > cfg.MaxFileSize {
			return nil
		}

		ext := strings.ToLower(filepath.Ext(path))

		// Check if it's a text/doc pattern
		isText := false
		for _, p := range cfg.Patterns {
			if ext == p {
				isText = true
				break
			}
		}

		// Check if it's a code file (for comment extraction)
		_, isCode := codeExtensions[ext]
		if isCode && !cfg.ExtractComments {
			isCode = false
		}

		// Check if it's a VStar file
		isVStar := vstarExtensions[ext]

		if !isText && !isCode && !isVStar {
			return nil
		}

		job, err := fs.fileToIndexJob(path, cfg)
		if err != nil {
			log.Printf("[Scanner] skip %s: %v", path, err)
			return nil
		}
		if job != nil {
			fs.indexer.Submit(*job)
			count++
			if fs.OnFileIndexed != nil {
				fs.OnFileIndexed(job.NoteID, job.Title, job.Content, job.Tags,
					job.LibraryID, job.EtagereID, job.BlocID)
			}
		}
		return nil
	})
	return count, err
}

// fileToIndexJob converts a single file into an IndexJob.
func (fs *FileScanner) fileToIndexJob(path string, cfg ScannerConfig) (*IndexJob, error) {
	ext := strings.ToLower(filepath.Ext(path))

	// ── VStar files — parseur spéciﬁque ──
	if vstarExtensions[ext] {
		return fs.vstarToIndexJob(path, cfg)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, nil
	}

	// Check if it's binary (NUL bytes in first 1KB indicates binary)
	if isBinary(data) {
		return nil, nil
	}

	absPath, _ := filepath.Abs(path)
	noteID := "file:///" + strings.ReplaceAll(absPath, "\\", "/")
	title := filepath.Base(path)
	content := ""
	isCodeFile := false

	if _, ok := codeExtensions[ext]; ok && cfg.ExtractComments {
		// Code file — extract comments
		isCodeFile = true
		comments := extractComments(string(data), ext)
		if strings.TrimSpace(comments) != "" {
			content = "[Fichier: " + absPath + "]\n[Langue: " + ext[1:] + "]\n[Commentaires]:\n" + comments
		} else {
			content = ""
		}

		// Optionally include full source
		if cfg.IncludeFullCode && content != "" {
			content += "\n\n[Code source]:\n" + string(data)
		} else if cfg.IncludeFullCode && content == "" {
			content = string(data)
		}

		// If no comments found, fall back to indexing the full file as text
		if strings.TrimSpace(content) == "" {
			content = string(data)
		}
	} else {
		// Text/doc/JSON — full content
		switch ext {
		case ".md":
			content = extractMDContent(string(data), &title)
		case ".json":
			content = extractJSONContent(string(data))
		default:
			content = string(data)
		}
	}

	if strings.TrimSpace(content) == "" {
		return nil, nil
	}

	// Truncate large files (10K words max for indexing sanity)
	const maxWords = 10000
	words := strings.Fields(content)
	if len(words) > maxWords {
		content = strings.Join(words[:maxWords], " ")
	}

	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}

	etagereID := "disk"
	if isCodeFile {
		etagereID = "code"
	}

	return &IndexJob{
		NoteID:    noteID,
		Title:     title,
		Content:   content,
		UpdatedAt: info.ModTime(),
		LibraryID: "file",
		EtagereID: etagereID,
		BlocID:    filepath.Dir(absPath),
		Tags:      detectTags(title, ext, isCodeFile),
		SourcePath: absPath,
	}, nil
}

// detectTags generates basic tags from filename and extension.
func detectTags(title, ext string, isCode bool) []string {
	var tags []string
	if isCode {
		tags = append(tags, "code", ext[1:])
	}
	lower := strings.ToLower(title)
	if strings.Contains(lower, "doc") || strings.Contains(lower, "readme") {
		tags = append(tags, "documentation")
	}
	if strings.Contains(lower, "config") || strings.Contains(lower, "conf") {
		tags = append(tags, "configuration")
	}
	if strings.Contains(lower, "test") {
		tags = append(tags, "test")
	}
	if strings.Contains(lower, "api") {
		tags = append(tags, "api")
	}
	return tags
}

// isBinary checks if content looks binary (NUL bytes or high ratio of non-text chars).
func isBinary(data []byte) bool {
	checkLen := len(data)
	if checkLen > 1024 {
		checkLen = 1024
	}
	nulCount := 0
	for i := 0; i < checkLen; i++ {
		if data[i] == 0 {
			nulCount++
		}
	}
	return float64(nulCount)/float64(checkLen) > 0.05
}

// ── Comment Extraction ──────────────────────────────────────────────────

// extractComments parses source code and returns all comment text.
func extractComments(source, ext string) string {
	def, ok := codeExtensions[ext]
	if !ok {
		return ""
	}

	lines := strings.Split(source, "\n")
	var comments []string
	inBlock := false
	blockAccum := ""
	inDoc := false

	// Build fast line-comment prefix set
	linePrefixes := make(map[string]bool)
	for _, p := range def.line {
		linePrefixes[p] = true
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		if !inBlock {
			// Check for doc comment opener
			if hasAnyPrefix(trimmed, def.docOpen) {
				inDoc = true
				inBlock = true
				blockAccum = trimPrefix(trimmed, def.docOpen)
				continue
			}
			// Check for block comment opener
			if hasAnyPrefix(trimmed, def.blockOpen) {
				inBlock = true
				blockAccum = trimPrefix(trimmed, def.blockOpen)
				continue
			}
			// Check for line comment
			if prefix := matchLinePrefix(trimmed, linePrefixes); prefix != "" {
				text := strings.TrimSpace(trimmed[len(prefix):])
				if text != "" {
					comments = append(comments, text)
				}
				continue
			}
		} else {
			// Inside a block/doc comment
			// Check for block comment closer
			if idx := findCloser(trimmed, def.blockClose); idx >= 0 {
				text := strings.TrimSpace(trimmed[:idx])
				if text != "" {
					if inDoc {
						// Strip leading * for doc comment lines
						text = stripDocAsterisk(text)
					}
					blockAccum += " " + text
				}
				// Check for text after closer on same line
				after := strings.TrimSpace(trimmed[idx+len(def.blockClose[0]):])
				if after != "" {
					if p := matchLinePrefix(after, linePrefixes); p != "" {
						after = strings.TrimSpace(after[len(p):])
					}
					blockAccum += " " + after
				}
				comments = append(comments, strings.TrimSpace(blockAccum))
				blockAccum = ""
				inBlock = false
				inDoc = false
				continue
			}
			// Continuation of block comment
			text := trimmed
			if inDoc {
				text = stripDocAsterisk(text)
			}
			// Also strip mid-line prefix indicators
			text = strings.TrimSpace(text)
			if text != "" {
				blockAccum += " " + text
			}
		}
	}

	// Handle unclosed block comment
	if inBlock && strings.TrimSpace(blockAccum) != "" {
		comments = append(comments, strings.TrimSpace(blockAccum))
	}

	return strings.Join(comments, "\n")
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func trimPrefix(s string, prefixes []string) string {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return strings.TrimSpace(s[len(p):])
		}
	}
	return s
}

func findCloser(s string, closers []string) int {
	for _, c := range closers {
		if idx := strings.Index(s, c); idx >= 0 {
			return idx
		}
	}
	return -1
}

func matchLinePrefix(s string, prefixes map[string]bool) string {
	// Check longer prefixes first
	longest := ""
	for p := range prefixes {
		if strings.HasPrefix(s, p) && len(p) > len(longest) {
			longest = p
		}
	}
	return longest
}

func stripDocAsterisk(line string) string {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "*") {
		trimmed = strings.TrimSpace(trimmed[1:])
	}
	return trimmed
}

// ── Content Extractors ──────────────────────────────────────────────────

// extractMDContent extracts text from markdown, optionally reading the title.
func extractMDContent(raw string, title *string) string {
	lines := strings.Split(raw, "\n")
	var body []string
	for i, line := range lines {
		if i == 0 && strings.HasPrefix(strings.TrimSpace(line), "# ") {
			t := strings.TrimSpace(line[2:])
			if *title == "" {
				*title = t
			}
			continue
		}
		body = append(body, line)
	}
	return strings.TrimSpace(strings.Join(body, "\n"))
}

// extractJSONContent tries to find text in common JSON structures.
func extractJSONContent(raw string) string {
	// Try notes array
	var doc struct {
		Notes []struct {
			Title   string `json:"title"`
			Content string `json:"content"`
		} `json:"notes"`
	}
	if json.Unmarshal([]byte(raw), &doc) == nil && len(doc.Notes) > 0 {
		var parts []string
		for _, n := range doc.Notes {
			parts = append(parts, n.Title+": "+n.Content)
		}
		return strings.Join(parts, "\n---\n")
	}

	// Try flat note
	var flat struct {
		Content string `json:"content"`
		Text    string `json:"text"`
	}
	if json.Unmarshal([]byte(raw), &flat) == nil {
		if flat.Content != "" {
			return flat.Content
		}
		if flat.Text != "" {
			return flat.Text
		}
	}

	return raw
}

// ── Status & Stats ──────────────────────────────────────────────────────

// ── VStar handler ──────────────────────────────────────────────────────────

// vstarToIndexJob parse un fichier .vstar et produit un IndexJob pour le RAG.
func (fs *FileScanner) vstarToIndexJob(path string, cfg ScannerConfig) (*IndexJob, error) {
	vsi, err := vstar.ParseFile(path)
	if err != nil {
		// Si le fichier est corrompu, on log mais on indexe quand même
		// les métadonnées qu'on peut extraire (taille, nom)
		log.Printf("[Scanner] vstar parse error %s: %v", path, err)
		// Fallback : indexer juste le nom de fichier
		absPath, _ := filepath.Abs(path)
		noteID := "file:///" + strings.ReplaceAll(absPath, "\\", "/")
		return &IndexJob{
			NoteID:    noteID,
			Title:     filepath.Base(path),
			Content:   fmt.Sprintf("[Fichier V* corrompu: %s] [Erreur: %v]", filepath.Base(path), err),
			UpdatedAt: time.Now(),
			LibraryID: "file",
			EtagereID: "vstar",
			BlocID:    filepath.Dir(absPath),
			Tags:      []string{"vstar", "corrupted"},
		}, nil
	}

	absPath, _ := filepath.Abs(path)
	noteID := "file:///" + strings.ReplaceAll(absPath, "\\", "/")

	tags := []string{"vstar", "stroke", "ink"}
	if vsi.BigramPair != "" {
		tags = append(tags, "bigram:"+vsi.BigramPair)
	}
	if vsi.NumStrokes > 0 {
		tags = append(tags, fmt.Sprintf("strokes:%d", vsi.NumStrokes))
	}

	return &IndexJob{
		NoteID:    noteID,
		Title:     vsi.FileName,
		Content:   vsi.ToText(),
		UpdatedAt: time.Now(),
		LibraryID: "file",
		EtagereID: "vstar",
		BlocID:    filepath.Dir(absPath),
		Tags:      tags,
	}, nil
}

// ScanVStarReport génère un rapport d'intervention sur tous les fichiers .vstar
// dans les répertoires configurés du scanner.
func (fs *FileScanner) ScanVStarReport(includeFileDetails bool) *vstar.VStarReport {
	fs.mu.Lock()
	dirs := make([]string, len(fs.config.Dirs))
	copy(dirs, fs.config.Dirs)
	fs.mu.Unlock()

	report, err := vstar.GenerateReport(dirs, includeFileDetails)
	if err != nil {
		log.Printf("[Scanner] VStar report error: %v", err)
		return &vstar.VStarReport{
			CorruptedFiles: []string{"report generation error: " + err.Error()},
		}
	}
	return report
}

func (fs *FileScanner) ScanStats() map[string]interface{} {
	fs.mu.Lock()
	cfg := fs.config
	running := fs.running
	fs.mu.Unlock()

	return map[string]interface{}{
		"enabled":          cfg.Enabled,
		"running":          running,
		"dirs":             cfg.Dirs,
		"patterns":         cfg.Patterns,
		"code_patterns":    len(cfg.CodePatterns),
		"extract_comments": cfg.ExtractComments,
		"interval_seconds": cfg.Interval.Seconds(),
		"exclude_dirs":     cfg.ExcludeDirs,
	}
}

// getCategory determines the file category. Exported for API use.
func getCategory(ext string) FileCategory {
	ext = strings.ToLower(ext)
	if _, ok := codeExtensions[ext]; ok {
		return CategoryCode
	}
	switch ext {
	case ".json", ".mr":
		return CategoryJSON
	default:
		return CategoryText
	}
}


