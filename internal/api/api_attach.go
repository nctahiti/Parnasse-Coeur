package api

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/nicol/parnasse-backend/internal/models"
)

// ============================================================================
// api_attach.go — Attachement de sources à une note
//
// POST .../notes/:note_id/attach  (multipart/form-data, champ "file")
//   → copie le fichier dans {blocDir}/{noteID}_attachments/
//   → met à jour source_file_type + metadata.source_path dans la note
//   → retourne la note mise à jour
//
// DELETE .../notes/:note_id/attach
//   → supprime le fichier attaché et réinitialise source_file_type
//
// Types reconnus (par MIME / extension) :
//   PDF              → 'pdf'
//   image/*          → 'image'
//   audio/*          → 'audio'
//   text/*, .md, etc → 'document'
//   application/...  → 'document' (DOCX, EPUB…)
//   .ink / .miroir   → 'ink' (réservé Miroir)
// ============================================================================

func (s *Server) attachSource(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID    := c.Param("bloc_id")
	noteID    := c.Param("note_id")

	// ── Lire le fichier multipart ─────────────────────────────────────────
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "champ 'file' manquant: " + err.Error()})
		return
	}
	defer file.Close()

	filename  := header.Filename
	fileSize  := header.Size
	mimeType  := header.Header.Get("Content-Type")
	if mimeType == "" {
		mimeType = mime.TypeByExtension(filepath.Ext(filename))
	}

	sourceType := detectSourceType(filename, mimeType)

	// ── Dossier files/ plat de la bibliothèque ────────────────────────────
	// Chemin stable : libraries/{lib_id}/files/{uuid}{ext}
	// Indépendant du bloc ou de la note — ne casse jamais sur MoveNote/MoveBloc.
	filesDir := s.storage.FilesDir(libraryID)
	if err := os.MkdirAll(filesDir, 0755); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "mkdir files: " + err.Error()})
		return
	}

	// Supprimer l'ancienne source si elle existe (référencée dans la note)
	s.cleanPreviousAttachment(libraryID, etagereID, blocID, noteID)

	// ── Lire les bytes pour déduplication SHA256 ──────────────────────────
	fileBytes, err := io.ReadAll(file)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "lecture fichier: " + err.Error()})
		return
	}
	hash    := sha256FileBytes(fileBytes)
	ext     := strings.ToLower(filepath.Ext(filename))

	// ── Déduplication par bibliothèque ───────────────────────────────────
	// Si un fichier avec le même hash existe déjà dans files/, on réutilise son chemin.
	// Pas de copie, pas de doublon — deux notes peuvent pointer vers le même fichier.
	destPath := findExistingByHash(filesDir, hash, ext)
	if destPath == "" {
		// Nouveau fichier — UUID stable
		destPath = filepath.Join(filesDir, uuid.New().String()+ext)
		if err := os.WriteFile(destPath, fileBytes, 0644); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "écriture fichier: " + err.Error()})
			return
		}
	}
	// ── Mettre à jour la note ─────────────────────────────────────────────
	note, err := s.storage.LoadNote(libraryID, etagereID, blocID, noteID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "note introuvable: " + err.Error()})
		return
	}

	note.SourceFileType = sourceType
	if note.Metadata == nil {
		note.Metadata = make(map[string]interface{})
	}
	// Chemin relatif à BasePath — portable entre Linux, Android, etc.
	relPath, _ := filepath.Rel(s.storage.BasePath(), destPath)
	note.Metadata["source_path"]     = relPath
	note.Metadata["source_filename"] = filename
	note.Metadata["source_mime"]     = mimeType
	note.Metadata["file_size_kb"]    = int(fileSize / 1024)
	note.Metadata["source_hash"]     = hash

	// ── Compter les pages / chunks selon le type ─────────────────────────
	pageCount := 1
	var epubPageOffsets []int // offsets paragraphe par page (EPUB uniquement)
	switch sourceType {
	case "pdf":
		pageCount = countPdfPages(destPath)
		log.Printf("[Attach] countPdfPages(%q) = %d", destPath, pageCount)
	case "epub":
		pageCount, epubPageOffsets = countEpubPages(destPath, 15)
		log.Printf("[Attach] countEpubPages(%q) = %d pages, %d offsets", destPath, pageCount, len(epubPageOffsets))
	case "audio":
		pageCount = estimateAudioChunks(fileSize)
	case "image":
		pageCount = 1
	}

	note.Metadata["page_count"] = pageCount

	// ── Supprimer la note originale (elle sera remplacée par la page 1) ──
	// On garde son ID pour la page 1 afin de ne pas casser les références
	firstNoteID := note.ID
	note.SourceFileType = sourceType
	note.Metadata["source_path"]            = relPath
	note.Metadata["source_filename"]        = filename
	note.Metadata["source_mime"]            = mimeType
	note.Metadata["file_size_kb"]           = int(fileSize / 1024)
	note.Metadata["source_hash"]            = hash
	note.Metadata["source_page"]            = 1
	note.Metadata["transcription_status"]   = "pending"
	note.Metadata["phantom_doc_total"]      = pageCount
	if sourceType == "epub" {
		note.Metadata["epub_paragraph_start"] = 0
	}
	note.Title      = pageTitleFor(sourceType, 1, pageCount)
	note.PageNumber = 1

	if err := s.storage.SaveNote(libraryID, etagereID, blocID, note); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "save page 1: " + err.Error()})
		return
	}

	// ── Créer les notes fantômes pages 2..N en préservant les notes existantes ──
	//
	// Stratégie : on insert les pages du PDF juste après la note attachée.
	// Les notes existantes dans le bloc sont décalées (pageNumber += pageCount - 1).
	// On ne supprime RIEN des notes existantes — seule la note attachée est transformée.
	//
	// Avant : [A(1), B(2=attachée), C(3), D(4)]  + PDF 3 pages
	// Après  : [A(1), B(2=page1), PH2(3), PH3(4), C(5), D(6)]

	existingNotes, _ := s.storage.ListNotes(libraryID, etagereID, blocID)

	// Décaler les notes qui viennent APRÈS la note attachée
	insertedAt := note.PageNumber // = 1 (on vient de le forcer)
	for _, n := range existingNotes {
		if n.ID == firstNoteID {
			continue // déjà sauvegardée comme page 1
		}
		if n.PageNumber >= insertedAt {
			n.PageNumber += pageCount - 1 // -1 car la note attachée remplace la page 1
			_ = s.storage.SaveNote(libraryID, etagereID, blocID, n)
		}
	}

	// Créer les pages fantômes 2..N
	for page := 2; page <= pageCount; page++ {
		phantomMeta := map[string]interface{}{
			"source_path":          relPath,
			"source_filename":      filename,
			"source_page":          page,
			"transcription_status": "pending",
			"phantom_doc_total":    pageCount,
		}
		if sourceType == "epub" {
			offset := 0
			if page-1 < len(epubPageOffsets) {
				offset = epubPageOffsets[page-1]
			}
			phantomMeta["epub_paragraph_start"] = offset
		}
		phantom := models.Note{
			ID:             uuid.New().String(),
			BlocID:         blocID,
			Title:          pageTitleFor(sourceType, page, pageCount),
			Content:        "",
			PageNumber:     insertedAt + page - 1,
			SourceFileType: sourceType,
			Tags:           []string{},
			CreatedDate:    time.Now(),
			UpdatedDate:    time.Now(),
			Metadata:       phantomMeta,
		}
		_ = s.storage.SaveNote(libraryID, etagereID, blocID, phantom)
	}

	// ── Mettre à jour le bloc : mode document ────────────────────────────
	bloc, err := s.storage.LoadBlocMetadata(libraryID, etagereID, blocID)
	if err == nil {
		if bloc.Metadata == nil {
			bloc.Metadata = make(map[string]interface{})
		}
		bloc.Metadata["phantom_source"] = true
		bloc.Metadata["phantom_total"]  = pageCount
		bloc.Metadata["phantom_type"]   = sourceType
		// Donner un titre lisible au bloc si vide ou UUID
		if bloc.Title == "" || bloc.Title == blocID {
			bloc.Title = sanitizeFilename(strings.TrimSuffix(filename, filepath.Ext(filename)))
		}
		_ = s.storage.SaveBlocMetadata(libraryID, bloc)
	}

	c.JSON(http.StatusOK, note)
}

func (s *Server) detachSource(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID    := c.Param("bloc_id")

	// TODO: suppression des notes fantômes désactivée temporairement (dev)
	// — les supprimer efface des données avant qu'on ait validé le comportement attendu.
	// À réactiver quand le cycle attach/detach/re-attach est stabilisé.
	// allNotes, _ := s.storage.ListNotes(libraryID, etagereID, blocID)
	// for _, n := range allNotes {
	//   if _, ok := n.Metadata["source_page"]; ok {
	//     attachDir := filepath.Join(s.storage.BlocDir(...), n.ID+"_attachments")
	//     _ = os.RemoveAll(attachDir)
	//     _ = s.storage.DeleteNote(libraryID, etagereID, blocID, n.ID)
	//   }
	// }

	// Remettre le bloc en mode normal
	bloc, err := s.storage.LoadBlocMetadata(libraryID, etagereID, blocID)
	if err == nil {
		delete(bloc.Metadata, "phantom_source")
		delete(bloc.Metadata, "phantom_total")
		delete(bloc.Metadata, "phantom_type")
		_ = s.storage.SaveBlocMetadata(libraryID, bloc)
	}

	// Créer une note vide standard pour que le bloc ne soit pas vide
	newNote, err := s.storage.CreateNote(libraryID, etagereID, blocID, "Note", "", -1)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "create replacement note: " + err.Error()})
		return
	}

	c.JSON(http.StatusOK, newNote)
}

// ── Helpers — comptage de pages ──────────────────────────────────────────────

// countPdfPages compte les pages d'un PDF sans bibliothèque externe.
// Lit le fichier et compte les occurrences de "/Type /Page" ou "/Type/Page".
// Fonctionne pour la grande majorité des PDFs non-chiffrés.
// Fallback = 1 si indéterminable.
func countPdfPages(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 1
	}

	// Stratégie 1a : /Count N /Kids — nœud racine du page tree (sans /Type/Pages obligatoire)
	// Certains PDFs omettent /Type/Pages sur le nœud racine.
	kidsRe := regexp.MustCompile(`/Count\s+(\d+)\s*/Kids`)
	if m := kidsRe.FindSubmatch(data); m != nil {
		n, _ := strconv.Atoi(strings.TrimSpace(string(m[1])))
		if n > 0 {
			return n
		}
	}

	// Stratégie 1b : /Count N associé à /Type/Pages (ordre inverse également)
	rootRe := regexp.MustCompile(`/Count\s+(\d+)[^>]{0,200}/Type\s*/Pages|/Type\s*/Pages[^>]{0,200}/Count\s+(\d+)`)
	if m := rootRe.FindSubmatch(data); m != nil {
		var raw []byte
		if len(m[1]) > 0 {
			raw = m[1]
		} else {
			raw = m[2]
		}
		n, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		if n > 0 {
			return n
		}
	}

	// Stratégie 2 : /Type /Page non compressé (PDFs anciens ou non-compressés)
	n := bytes.Count(data, []byte("/Type /Page\n")) +
		bytes.Count(data, []byte("/Type /Page\r")) +
		bytes.Count(data, []byte("/Type /Page ")) +
		bytes.Count(data, []byte("/Type/Page\n")) +
		bytes.Count(data, []byte("/Type/Page\r")) +
		bytes.Count(data, []byte("/Type/Page ")) +
		bytes.Count(data, []byte("/Type/Page>"))
	if n > 0 {
		return n
	}

	return 1
}

// estimateAudioChunks estime le nombre de chunks de 2 minutes depuis la taille.
// Heuristique : ~1 Mo/min pour M4A/AAC, ~10 Mo/min pour WAV non-compressé.
func estimateAudioChunks(sizeBytes int64) int {
	const chunkMin  = 2  // minutes par chunk
	const avgMBpMin = 1  // MB par minute (M4A/AAC)
	mb     := float64(sizeBytes) / (1024 * 1024)
	mins   := mb / float64(avgMBpMin)
	chunks := int(mins / float64(chunkMin))
	if chunks < 1 {
		return 1
	}
	if chunks > 120 { // cap 4h
		return 120
	}
	return chunks
}

// pageTitleFor génère un titre lisible pour une note de page.
func pageTitleFor(sourceType string, page, total int) string {
	switch sourceType {
	case "audio":
		startMin := (page - 1) * 2
		endMin   := page * 2
		return fmt.Sprintf("%02d:%02d – %02d:%02d", startMin, 0, endMin, 0)
	default:
		digits := len(fmt.Sprintf("%d", total))
		return fmt.Sprintf("Page %0*d", digits, page)
	}
}

// ── Helpers — fichiers ────────────────────────────────────────────────────────

func detectSourceType(filename, mimeType string) string {
	ext := strings.ToLower(filepath.Ext(filename))

	// Par extension d'abord (plus fiable que le MIME envoyé par le client)
	switch ext {
	case ".pdf":
		return "pdf"
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".heic", ".heif":
		return "image"
	case ".mp3", ".m4a", ".aac", ".wav", ".ogg", ".flac", ".opus":
		return "audio"
	case ".ink", ".miroir", ".stroke":
		return "ink"
	case ".epub":
		return "epub"
	case ".docx", ".doc", ".odt", ".rtf", ".txt", ".md", ".html", ".htm":
		return "document"
	}

	// Fallback sur le MIME
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		return "image"
	case strings.HasPrefix(mimeType, "audio/"):
		return "audio"
	case strings.HasPrefix(mimeType, "video/"):
		return "document" // vidéo → document pour l'instant
	case mimeType == "application/pdf":
		return "pdf"
	case strings.HasPrefix(mimeType, "text/"):
		return "document"
	}

	return "document"
}

// countEpubPages découpe un EPUB en pages virtuelles basées sur les sauts de paragraphe.
//
// Algorithme :
//  1. Ouvrir le ZIP, trouver le .opf, extraire l'ordre des fichiers de la spine.
//  2. Pour chaque fichier HTML de la spine, compter les balises <p>, <h1..h3>, <li>.
//  3. Accumuler un offset absolu de paragraphes sur l'ensemble du document.
//  4. Créer une nouvelle "page" tous les paragraphsPerPage paragraphes.
//
// Retourne (nbPages, []offsetParagrapheParPage).
// Les offsets correspondent aux index internes utilisés par epub_view (liste plate de paragraphes).
// En cas d'erreur : (1, []int{0}).
func countEpubPages(filePath string, paragraphsPerPage int) (int, []int) {
	if paragraphsPerPage <= 0 {
		paragraphsPerPage = 15
	}

	r, err := zip.OpenReader(filePath)
	if err != nil {
		return 1, []int{0}
	}
	defer r.Close()

	// ── 1. Trouver le .opf et extraire la spine ───────────────────────────
	spineHrefs := epubSpineHrefs(r)
	if len(spineHrefs) == 0 {
		return 1, []int{0}
	}

	// ── 2. Construire un index filename → *zip.File pour lookup rapide ────
	fileIndex := make(map[string]*zip.File, len(r.File))
	for _, f := range r.File {
		fileIndex[f.Name] = f
		// Sans préfixe de dossier aussi (les hrefs sont souvent relatifs)
		base := filepath.Base(f.Name)
		if _, exists := fileIndex[base]; !exists {
			fileIndex[base] = f
		}
	}

	// ── 3. Compter les paragraphes et construire les offsets ──────────────
	var pageOffsets []int
	pageOffsets = append(pageOffsets, 0) // page 1 commence à l'offset 0

	totalParagraphs := 0
	nextPageAt := paragraphsPerPage // seuil pour la prochaine page

	for _, href := range spineHrefs {
		zf := fileIndex[href]
		if zf == nil {
			zf = fileIndex[filepath.Base(href)]
		}
		if zf == nil {
			continue
		}

		rc, err := zf.Open()
		if err != nil {
			continue
		}
		data, _ := io.ReadAll(rc)
		rc.Close()

		content := string(data)
		// Compter les balises block qui génèrent une entrée dans epub_view
		for _, tag := range []string{"<p", "<h1", "<h2", "<h3", "<li"} {
			count := strings.Count(strings.ToLower(content), tag)
			for i := 0; i < count; i++ {
				totalParagraphs++
				if totalParagraphs >= nextPageAt {
					pageOffsets = append(pageOffsets, totalParagraphs)
					nextPageAt += paragraphsPerPage
				}
			}
		}
	}

	pageCount := len(pageOffsets)
	if pageCount == 0 {
		return 1, []int{0}
	}
	return pageCount, pageOffsets
}

// epubSpineHrefs extrait l'ordre des fichiers de la spine depuis le .opf.
// Retourne les hrefs dans l'ordre de lecture.
func epubSpineHrefs(r *zip.ReadCloser) []string {
	// Trouver le .opf
	var opfData []byte
	var opfDir string
	for _, f := range r.File {
		if strings.HasSuffix(strings.ToLower(f.Name), ".opf") {
			rc, err := f.Open()
			if err != nil {
				continue
			}
			opfData, _ = io.ReadAll(rc)
			rc.Close()
			opfDir = filepath.Dir(f.Name)
			break
		}
	}
	if len(opfData) == 0 {
		return nil
	}

	content := string(opfData)

	// Extraire le manifest : id → href
	// Les attributs peuvent être dans n'importe quel ordre → deux regex
	manifest := make(map[string]string)
	idRe   := regexp.MustCompile(`(?i)id="([^"]+)"`)
	hrefRe := regexp.MustCompile(`(?i)href="([^"]+)"`)
	itemTagRe := regexp.MustCompile(`(?i)<item\s[^>]+>`)
	for _, tag := range itemTagRe.FindAllString(content, -1) {
		idM   := idRe.FindStringSubmatch(tag)
		hrefM := hrefRe.FindStringSubmatch(tag)
		if idM == nil || hrefM == nil {
			continue
		}
		id   := idM[1]
		href := hrefM[1]
		if opfDir != "" && opfDir != "." {
			href = opfDir + "/" + href
		}
		manifest[id] = href
	}

	// Extraire la spine : ordre des idref
	var hrefs []string
	spineRe := regexp.MustCompile(`(?i)<itemref[^>]+idref="([^"]+)"`)
	for _, m := range spineRe.FindAllStringSubmatch(content, -1) {
		idref := m[1]
		if href, ok := manifest[idref]; ok {
			hrefs = append(hrefs, href)
		}
	}

	return hrefs
}

func sanitizeFilename(name string) string {
	// Remplace les caractères dangereux dans le nom de fichier
	replacer := strings.NewReplacer(
		"/", "_", "\\", "_", ":", "_",
		"*", "_", "?", "_", "\"", "_",
		"<", "_", ">", "_", "|", "_",
	)
	result := replacer.Replace(name)
	if result == "" {
		return "attachment"
	}
	return result
}

// cleanPreviousAttachment supprime le fichier source précédemment attaché à la note
// (si présent dans le nouveau dossier files/ de la bibliothèque).
// Ignore silencieusement si la note n'a pas de source ou si le fichier est introuvable.
func (s *Server) cleanPreviousAttachment(libraryID, etagereID, blocID, noteID string) {
	note, err := s.storage.LoadNote(libraryID, etagereID, blocID, noteID)
	if err != nil {
		return
	}
	relPath, ok := note.Metadata["source_path"].(string)
	if !ok || relPath == "" {
		return
	}
	absPath := filepath.Join(s.storage.BasePath(), relPath)
	// Ne supprimer que les fichiers dans files/ (sécurité — ne pas toucher aux anciens _attachments)
	filesDir := s.storage.FilesDir(libraryID)
	if strings.HasPrefix(absPath, filesDir) {
		_ = os.Remove(absPath)
	}
}

// sha256FileBytes retourne le hash SHA256 hex d'un contenu en mémoire.
func sha256FileBytes(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// findExistingByHash cherche dans filesDir un fichier dont le nom contient le hash
// (convention : {hash}{ext} ou {uuid}_{hash}{ext} — ici on stocke juste {uuid}{ext}
// et on lit le metadata. Approche plus simple : on parcourt les fichiers et on recalcule.
// Perf acceptable car files/ contient des fichiers, pas des millions.
func findExistingByHash(filesDir, hash, ext string) string {
	entries, err := os.ReadDir(filesDir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		// Même extension seulement (évite de hasher des fichiers d'un autre type)
		if strings.ToLower(filepath.Ext(e.Name())) != ext {
			continue
		}
		path := filepath.Join(filesDir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if sha256FileBytes(data) == hash {
			return path
		}
	}
	return ""
}

// detectSourceType et sanitizeFilename ci-dessous utilisent models indirectement
var _ = models.Note{} // garde l'import actif
