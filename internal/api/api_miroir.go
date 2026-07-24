package api

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/rag"
	"github.com/nicol/parnasse-backend/internal/storage"
)

// ============================================================================
// api_miroir.go — Pipeline Miroir → Cœur Go
//
// Endpoint unique : POST /api/miroir/session
//
// Reçoit les sessions d'encre depuis Flutter (après déverrouillage Boox).
// Pour chaque session :
//   1. Résout la destination (BlocID fourni OU Bureau.__tas__ si absent)
//   2. Crée la note avec status "pending_transcription" ou "transcribed"
//   3. Si Singularité disponible ET transcription absente : tente l'extraction
//   4. Si texte disponible : indexe dans le RAG
//   5. Retourne les IDs créés pour que Flutter confirme le transfert Miroir
//
// Seuil de confiance pour accepter la transcription côté Android :
//   ≥ 0.85 → texte utilisé directement (status = transcribed)
//   < 0.85 → note pending, Singularité relancée plus tard
// ============================================================================

const inkConfidenceThreshold = 0.85

// registerMiroirRoutes enregistre les routes Miroir dans le routeur.
// Appelé depuis server.go dans registerRoutes().
func (s *Server) registerMiroirRoutes() {
	// Ancien flow (Flutter intermédiaire) — conservé pour compat
	s.router.POST("/api/miroir/session", s.miroirSubmitSession)
	s.router.POST("/api/miroir/transcribe/:note_id", s.miroirTranscribeNote)
	s.router.GET("/api/miroir/pending", s.miroirListPending)

	// Nouveau flow (Le Miroir APK autonome)
	s.router.POST("/api/miroir/push", s.miroirPush)         // Le Miroir → sans library_id
	s.router.GET("/api/miroir/queue", s.miroirQueue)         // Flutter lit la queue
	s.router.POST("/api/miroir/claim", s.miroirClaim)        // Flutter réclame avec contexte

	// MDM — MarkDownMiroir (lecture/écriture page.mdm via ADB)
	s.router.GET("/api/miroir/mdm/:blockId/page/:pageN", s.mdmGetPage)
	s.router.PUT("/api/miroir/mdm/:blockId/page/:pageN", s.mdmPutPage)
	s.router.POST("/api/miroir/mdm/:blockId/page/:pageN/apply", s.mdmApplyPage)

	// STATE — Navigation synchronisée (Miroir ↔ Cœur ↔ Flutter)
	s.router.POST("/api/miroir/state", s.miroirPostState)
	s.router.GET("/api/miroir/state", s.miroirGetState)

	// COMMAND — Actions chorégraphiées (boutons, navigation)
	// Toutes les commandes passent par le Cœur — pas de direct entre rives.
	s.router.POST("/api/miroir/command", s.miroirCommand)

	// SYNC — Import des blocs Miroir standalone → étagère Parnasse
	s.router.POST("/api/miroir/sync", s.miroirSync)
}

// ── POST /api/miroir/session ──────────────────────────────────────────────────

func (s *Server) miroirSubmitSession(c *gin.Context) {
	var req models.InkSessionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "requête invalide : " + err.Error()})
		return
	}

	// Résoudre la destination
	dest, err := s.resolveMiroirDestination(req.LibraryID, req.BlocID, false)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}

	result := models.InkSessionResponse{}
	created := make([]models.InkNoteCreated, 0, len(req.Sessions))

	for _, sess := range req.Sessions {
		noteCreated, err := s.createNoteFromSession(req.LibraryID, dest, sess)
		if err != nil {
			// Non-bloquant : on continue les autres sessions et on log l'erreur
			continue
		}
		created = append(created, noteCreated)
		result.Created++
		if noteCreated.Status == models.InkStatusPending {
			result.Pending++
		} else {
			result.Ready++
		}
	}

	result.Notes = created
	c.JSON(http.StatusOK, result)
}

// ── POST /api/miroir/transcribe/:note_id ─────────────────────────────────────
//
// Déclenche (ou re-déclenche) la transcription d'une note pending.
// Appelé quand la Singularité devient disponible.

func (s *Server) miroirTranscribeNote(c *gin.Context) {
	noteID := c.Param("note_id")

	// Récupérer la note — on doit connaître ses coordonnées dans la hiérarchie
	// La recherche par noteID nécessite un scan ou un index.
	// Pour l'instant : le client passe aussi les coordonnées dans le body.
	var req struct {
		LibraryID string `json:"library_id" binding:"required"`
		EtagereID string `json:"etagere_id" binding:"required"`
		BlocID    string `json:"bloc_id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	note, err := s.storage.LoadNote(req.LibraryID, req.EtagereID, req.BlocID, noteID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "note introuvable"})
		return
	}

	// Accepter : pending_transcription OU transcribed (re-transcription)
	// Refuser : note sans ink_status (pas une note Miroir)
	inkStatus, _ := note.Metadata["ink_status"].(string)
	if inkStatus == "" {
		c.JSON(http.StatusNotFound, gin.H{
			"error": "pas d'écriture manuscrite pour cette note",
		})
		return
	}

	// Reconstruire InkSource depuis les métadonnées
	source := inkSourceFromMetadata(note.Metadata)

	// Tenter la transcription
	if !s.transcriber.IsAvailable() {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "Singularité non disponible",
		})
		return
	}

	result, err := s.transcriber.Transcribe(noteID, source)
	if err != nil || result == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "transcription échouée"})
		return
	}

	// Mettre à jour la note avec le texte extrait
	note.Content = result.Text
	note.Metadata["ink_status"] = string(models.InkStatusTranscribed)
	note.Metadata["ink_transcription_confidence"] = result.Confidence
	note.UpdatedDate = time.Now()

	if err := s.storage.UpdateNote(
		req.LibraryID, req.EtagereID, req.BlocID, noteID,
		note.Title, note.Content, note.Tags,
	); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "mise à jour note : " + err.Error()})
		return
	}

	// Indexer dans le RAG
	etMeta, _ := s.storage.LoadEtagereMetadata(req.LibraryID, req.EtagereID)
	blMeta, _ := s.storage.LoadBlocMetadata(req.LibraryID, req.EtagereID, req.BlocID)
	s.indexer.Submit(rag.IndexJob{
		NoteID:       noteID,
		LibraryID:    req.LibraryID,
		EtagereID:    req.EtagereID,
		BlocID:       req.BlocID,
		Title:        note.Title,
		EtagereTitle: etMeta.Title,
		BlocTitle:    blMeta.Title,
		Content:      note.Content,
		UpdatedAt:    note.UpdatedDate,
	})

	c.JSON(http.StatusOK, gin.H{
		"note_id":    noteID,
		"status":     models.InkStatusTranscribed,
		"confidence": result.Confidence,
		"char_count": len(note.Content),
	})
}

// ── GET /api/miroir/pending ───────────────────────────────────────────────────
//
// Liste les notes Miroir en attente de transcription.
// Utile pour la Singularité : elle peut demander sa liste de travail.

func (s *Server) miroirListPending(c *gin.Context) {
	libraryID := c.Query("library_id")
	if libraryID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "library_id requis"})
		return
	}

	pending, err := s.storage.FindNotesByMetadata(libraryID, "ink_status", string(models.InkStatusPending))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"count":   len(pending),
		"pending": pending,
	})
}

// ============================================================================
// Helpers internes
// ============================================================================

// miroirDestination représente la destination résolue pour une session Miroir.
type miroirDestination struct {
	EtagereID string
	BlocID    string
	Floating  bool // true = Bureau.__tas__ (pas de bloc fourni)
}

// resolveMiroirDestination résout la destination d'une session Miroir.
//
// Si BlocID est fourni : vérifie qu'il existe et l'utilise.
// Si BlocID est absent : atterrit dans Bureau.__tas__ (notes volantes).
// C'est la même logique que les blocs perdus — la hiérarchie gère les cas limites.
// resolveMiroirDestination résout la destination d'une session Miroir.
//
// external=false : vient de Flutter (contexte Parnasse)
//   → sans bloc : Bureau.__tas__ (notes volantes internes)
//
// external=true : vient de "of Parnasse" ou du Miroir APK sans contexte
//   → sans bloc : Étagère Miroir.__tas__ (sas de transit externe)
func (s *Server) resolveMiroirDestination(libraryID, blocID string, external bool) (miroirDestination, error) {
	if blocID != "" {
		etagereID, err := s.storage.FindEtagereForBloc(libraryID, blocID)
		if err != nil {
			return miroirDestination{}, fmt.Errorf("bloc introuvable : %s", blocID)
		}
		return miroirDestination{
			EtagereID: etagereID,
			BlocID:    blocID,
			Floating:  false,
		}, nil
	}

	// Choisir le sas selon l'origine
	sysTitle := storage.SysTitleBureau
	if external {
		sysTitle = storage.SysTitleMiroir
	}

	etagereID, err := s.storage.FindSystemShelf(libraryID, sysTitle)
	if err != nil || etagereID == "" {
		// Fallback Bureau si Miroir absent (bibliothèque ancienne)
		etagereID, err = s.storage.FindSystemShelf(libraryID, storage.SysTitleBureau)
		if err != nil || etagereID == "" {
			return miroirDestination{}, fmt.Errorf("étagère système introuvable dans library %s", libraryID)
		}
	}

	tasID, err := s.storage.EnsureTas(libraryID, etagereID)
	if err != nil {
		return miroirDestination{}, fmt.Errorf("impossible de créer __tas__ : %w", err)
	}

	return miroirDestination{
		EtagereID: etagereID,
		BlocID:    tasID,
		Floating:  true,
	}, nil
}

// createNoteFromSession crée une note depuis une session Miroir.
func (s *Server) createNoteFromSession(
	libraryID string,
	dest miroirDestination,
	sess models.InkSessionData,
) (models.InkNoteCreated, error) {

	// Titre par défaut : date/heure de la session Android
	title := fmt.Sprintf("Note Miroir — %s", sess.CreatedAt.Format("02/01/2006 15:04"))

	// Résoudre le texte et le statut
	content := ""
	status := models.InkStatusPending

	// Cas 1 : texte pré-transcrit côté Android avec confiance suffisante
	if sess.Transcription != nil &&
		len(sess.Transcription.Text) > 0 &&
		sess.Transcription.Confidence >= inkConfidenceThreshold {
		content = sess.Transcription.Text
		status = models.InkStatusTranscribed
	}

	// Cas 2 : Singularité disponible et pas encore de texte
	if status == models.InkStatusPending && s.transcriber.IsAvailable() {
		source := models.InkSource{
			SessionID:        sess.SessionID,
			MrrPath:          sess.MrrPath,
			RasterPath:       sess.RasterPath,
			StrokeCount:      sess.StrokeCount,
			Origin:           sess.Origin,
			SessionCreatedAt: sess.CreatedAt,
		}
		if result, err := s.transcriber.Transcribe("", source); err == nil && result != nil {
			content = result.Text
			status = models.InkStatusTranscribed
		}
	}

	// Construire les métadonnées Miroir (stockées dans Note.Metadata)
	metadata := map[string]interface{}{
		"ink_status":            string(status),
		"ink_session_id":        sess.SessionID,
		"ink_stroke_count":      sess.StrokeCount,
		"ink_origin":            sess.Origin,
		"ink_session_created":   sess.CreatedAt.Unix(),
		"ink_mrr_path":          sess.MrrPath,
		"ink_raster_path":       sess.RasterPath,
		"ink_floating":          dest.Floating,
	}
	if sess.Transcription != nil {
		metadata["ink_transcription_confidence"] = sess.Transcription.Confidence
	}

	// Créer la note dans la hiérarchie
	note, err := s.storage.CreateNoteWithMetadata(
		libraryID,
		dest.EtagereID,
		dest.BlocID,
		title,
		content,
		[]string{"miroir"},
		metadata,
	)
	if err != nil {
		return models.InkNoteCreated{}, fmt.Errorf("création note session %d : %w", sess.SessionID, err)
	}

	// Si texte disponible : indexer dans le RAG
	if status == models.InkStatusTranscribed && len(content) > 0 {
		etMeta, _ := s.storage.LoadEtagereMetadata(libraryID, dest.EtagereID)
		blMeta, _ := s.storage.LoadBlocMetadata(libraryID, dest.EtagereID, dest.BlocID)
		s.indexer.Submit(rag.IndexJob{
			NoteID:       note.ID,
			LibraryID:    libraryID,
			EtagereID:    dest.EtagereID,
			BlocID:       dest.BlocID,
			Title:        note.Title,
			EtagereTitle: etMeta.Title,
			BlocTitle:    blMeta.Title,
			Content:      note.Content,
			UpdatedAt:    note.UpdatedDate,
		})
	}

	return models.InkNoteCreated{
		NoteID:    note.ID,
		BlocID:    dest.BlocID,
		EtagereID: dest.EtagereID,
		Status:    status,
		Floating:  dest.Floating,
	}, nil
}

// inkSourceFromMetadata reconstruit un InkSource depuis Note.Metadata.
func inkSourceFromMetadata(meta map[string]interface{}) models.InkSource {
	s := models.InkSource{}
	if v, ok := meta["ink_session_id"].(float64); ok {
		s.SessionID = int64(v)
	}
	if v, ok := meta["ink_mrr_path"].(string); ok {
		s.MrrPath = v
	}
	if v, ok := meta["ink_raster_path"].(string); ok {
		s.RasterPath = v
	}
	if v, ok := meta["ink_stroke_count"].(float64); ok {
		s.StrokeCount = int(v)
	}
	if v, ok := meta["ink_origin"].(string); ok {
		s.Origin = v
	}
	if v, ok := meta["ink_session_created"].(float64); ok {
		s.SessionCreatedAt = time.Unix(int64(v), 0)
	}
	return s
}

// ============================================================================
// QUEUE — Le Miroir dépose sans contexte, Flutter réclame avec contexte
// ============================================================================

const inkQueueFile = ".miroir_queue.json"

// POST /api/miroir/push — Le Miroir APK poste des sessions sans library_id
func (s *Server) miroirPush(c *gin.Context) {
	var sessions []models.RawInkSession
	if err := c.ShouldBindJSON(&sessions); err != nil {
		// Essai avec un objet unique
		var single models.RawInkSession
		if err2 := c.ShouldBindJSON(&single); err2 != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "payload invalide"})
			return
		}
		sessions = []models.RawInkSession{single}
	}

	if len(sessions) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "aucune session fournie"})
		return
	}

	queue := s.loadQueue()
	queue.Sessions = append(queue.Sessions, sessions...)
	if err := s.saveQueue(queue); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"queued": len(sessions),
		"total":  len(queue.Sessions),
	})
}

// GET /api/miroir/queue — Flutter lit les sessions en attente
func (s *Server) miroirQueue(c *gin.Context) {
	queue := s.loadQueue()
	c.JSON(http.StatusOK, gin.H{
		"count":    len(queue.Sessions),
		"sessions": queue.Sessions,
	})
}

// POST /api/miroir/claim — Flutter réclame les sessions avec un contexte
func (s *Server) miroirClaim(c *gin.Context) {
	var req models.InkClaimRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	queue := s.loadQueue()
	if len(queue.Sessions) == 0 {
		c.JSON(http.StatusOK, gin.H{"created": 0, "message": "queue vide"})
		return
	}

	// Filtrer les sessions demandées (ou toutes si session_ids vide)
	var toClaim []models.RawInkSession
	var remaining []models.RawInkSession

	for _, sess := range queue.Sessions {
		if len(req.SessionIDs) == 0 || contains(req.SessionIDs, sess.SessionID) {
			toClaim = append(toClaim, sess)
		} else {
			remaining = append(remaining, sess)
		}
	}

	// Résoudre la destination
	dest, err := s.resolveMiroirDestination(req.LibraryID, req.BlocID, req.BlocID == "")
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}

	// Créer une note par session réclamée
	created := 0
	for _, raw := range toClaim {
		sessData := models.InkSessionData{
			SessionID:     parseSessionID(raw.SessionID),
			Origin:        raw.Origin,
			StrokeCount:   raw.StrokeCount,
			MrrPath:       raw.MrrPath,
			RasterPath:    raw.RasterPath,
			Transcription: raw.Transcription,
		}
		if _, err := s.createNoteFromSession(req.LibraryID, dest, sessData); err == nil {
			created++
		}
	}

	// Mettre à jour la queue
	if remaining == nil {
		remaining = []models.RawInkSession{}
	}
	queue.Sessions = remaining
	_ = s.saveQueue(queue)

	c.JSON(http.StatusOK, gin.H{
		"created":   created,
		"remaining": len(remaining),
	})
}

// ── helpers queue ─────────────────────────────────────────────────────────────

func (s *Server) queuePath() string {
	return s.storage.DataPath() + "/" + inkQueueFile
}

func (s *Server) loadQueue() models.InkQueue {
	data, err := os.ReadFile(s.queuePath())
	if err != nil {
		return models.InkQueue{Sessions: []models.RawInkSession{}}
	}
	var q models.InkQueue
	if err := json.Unmarshal(data, &q); err != nil {
		return models.InkQueue{Sessions: []models.RawInkSession{}}
	}
	return q
}

func (s *Server) saveQueue(q models.InkQueue) error {
	data, err := json.MarshalIndent(q, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.queuePath(), data, 0644)
}

func contains(ids []string, id string) bool {
	for _, s := range ids {
		if s == id {
			return true
		}
	}
	return false
}

func parseSessionID(s string) int64 {
	var id int64
	fmt.Sscanf(s, "%d", &id)
	return id
}

// ═══════════════════════════════════════════════════════════════════════
// STATE — Navigation synchronisée Miroir ↔ Flutter via le Cœur
// ═══════════════════════════════════════════════════════════════════════

// miroirState stocke le dernier état de navigation par bloc.
var miroirState = make(map[string]map[string]interface{})

// miroirPostState — POST /api/miroir/state
// L'IME envoie son état courant (page, mode). Merge dans l'état existant
// pour ne pas écraser les champs posés par Flutter (parnasse_block_id, library_id…).
func (s *Server) miroirPostState(c *gin.Context) {
	var req map[string]interface{}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	blockID, _ := req["block_id"].(string)
	if blockID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "block_id requis"})
		return
	}
	// Merge : l'IME met à jour page_n et mode, préserve le reste
	existing := miroirState[blockID]
	if existing == nil {
		existing = map[string]interface{}{"block_id": blockID}
	}
	for k, v := range req {
		existing[k] = v
	}
	miroirState[blockID] = existing
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// miroirGetState — GET /api/miroir/state?block_id=X
// Flutter lit le dernier état du Miroir pour un bloc donné.
func (s *Server) miroirGetState(c *gin.Context) {
	blockID := c.Query("block_id")
	if blockID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "block_id requis"})
		return
	}
	state, ok := miroirState[blockID]
	if !ok {
		c.JSON(http.StatusOK, gin.H{"page_n": 0, "block_id": blockID})
		return
	}
	c.JSON(http.StatusOK, state)
}

// miroirCommand — POST /api/miroir/command
// Reçoit une commande. Met à jour l'état central.
//
// Commandes :
//   {action: "open", block_id, parnasse_block_id, page_n, mode, ...}
//     → Flutter dit à l'IME d'ouvrir un bloc. Stocke tout le contexte.
//   {action: "commit"}                  → valider, passer en mode clavier
//   {action: "toggle_formatting"}       → basculer formatage MDM
//   {action: "set_mode", block_id, mode} → changer de mode
func (s *Server) miroirCommand(c *gin.Context) {
	var req map[string]interface{}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	action, _ := req["action"].(string)
	if action == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "action requis"})
		return
	}

	blockID, _ := req["block_id"].(string)
	if blockID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "block_id requis"})
		return
	}

	// Charger l'état existant (ou créer)
	state, ok := miroirState[blockID]
	if !ok {
		state = map[string]interface{}{
			"block_id": blockID,
			"page_n":   0,
		}
	}

	switch action {
	case "open":
		// Flutter ordonne à l'IME d'ouvrir un bloc. Stocker tout le contexte.
		// ═══ Nettoie le texte de la page précédente — éviter la pollution inter-pages ═══
		delete(state, "text")
		for _, k := range []string{"parnasse_block_id", "note_id", "library_id",
			"shelf_id", "mode", "total_notes"} {
			if v, ok := req[k]; ok {
				state[k] = v
			}
		}
		if pageN, ok := req["page_n"].(float64); ok {
			state["page_n"] = pageN
		}
		// ═══ TRANSMUTATION : aussi peupler __miroir__ pour la découverte initiale de l'IME ═══
		if parnasseID, ok := req["parnasse_block_id"].(string); ok && parnasseID != "" {
			miroirState["__miroir__"] = map[string]interface{}{
				"block_id":           "__miroir__",
				"parnasse_block_id":  parnasseID,
				"page_n":             state["page_n"],
				"mode":               state["mode"],
				"total_notes":        state["total_notes"],
				"library_id":         state["library_id"],
				"shelf_id":           state["shelf_id"],
			}
		}

	case "commit":
		state["mode"] = "clavier"

	case "toggle_formatting":
		if current, _ := state["mode"].(string); current == "formatage" {
			state["mode"] = "capture"
		} else {
			state["mode"] = "formatage"
		}

	case "set_mode":
		if mode, ok := req["mode"].(string); ok {
			state["mode"] = mode
		}

	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "action inconnue: " + action})
		return
	}

	miroirState[blockID] = state
	c.JSON(http.StatusOK, gin.H{"status": "ok", "state": state})
}

// ═══════════════════════════════════════════════════════════════════════
// MDM — MarkDownMiroir — API page.mdm
// ═══════════════════════════════════════════════════════════════════════

const mdmBasePath = "/data/data/com.parnasse.miroir.v4/files/blocks"

// mdmGetPage — GET /api/miroir/mdm/:blockId/page/:pageN
func (s *Server) mdmGetPage(c *gin.Context) {
	blockID := c.Param("blockId")
	pageN := c.Param("pageN")
	path := fmt.Sprintf("%s/%s/page_%s/page.mdm", mdmBasePath, blockID, pageN)

	content, err := adbShell("run-as com.parnasse.miroir.v4 cat " + path)
	if err != nil {
		c.String(http.StatusNotFound, "page.mdm introuvable: %v", err)
		return
	}
	c.String(http.StatusOK, content)
}

// mdmPutPage — PUT /api/miroir/mdm/:blockId/page/:pageN
func (s *Server) mdmPutPage(c *gin.Context) {
	blockID := c.Param("blockId")
	pageN := c.Param("pageN")

	body, err := c.GetRawData()
	if err != nil {
		c.String(http.StatusBadRequest, "corps requis")
		return
	}

	// Écrire le MDM dans un fichier temporaire puis push via ADB
	tmpFile, err := os.CreateTemp("", "mdm-*.mdm")
	if err != nil {
		c.String(http.StatusInternalServerError, "tmp: %v", err)
		return
	}
	tmpFile.Write(body)
	tmpFile.Close()
	defer os.Remove(tmpFile.Name())

	dstPath := fmt.Sprintf("%s/%s/page_%s/page.mdm", mdmBasePath, blockID, pageN)
	tmpAndroid := fmt.Sprintf("/data/local/tmp/mdm_%s_%s.mdm", blockID, pageN)

	// 1. Push
	if err := adbExec("push", tmpFile.Name(), tmpAndroid); err != nil {
		c.String(http.StatusInternalServerError, "push: %v", err)
		return
	}
	// 2. run-as cp
	if _, err := adbShell(fmt.Sprintf("run-as com.parnasse.miroir.v4 cp %s %s", tmpAndroid, dstPath)); err != nil {
		c.String(http.StatusInternalServerError, "cp: %v", err)
		return
	}
	// 3. Nettoyer
	adbShell("rm " + tmpAndroid)

	c.JSON(http.StatusOK, gin.H{"status": "ok", "size": len(body), "path": dstPath})
}

// mdmApplyPage — POST /api/miroir/mdm/:blockId/page/:pageN/apply
func (s *Server) mdmApplyPage(c *gin.Context) {
	blockID := c.Param("blockId")
	pageN := c.Param("pageN")

	// Broadcast pour notifier le Miroir de recharger le MDM
	cmd := fmt.Sprintf("am broadcast -a com.parnasse.miroir.ACTION_MDM_APPLY --es block_id %s --es page_n %s", blockID, pageN)
	out, err := adbShell(cmd)
	if err != nil {
		c.String(http.StatusInternalServerError, "broadcast: %v — %s", err, out)
		return
	}

	c.JSON(http.StatusOK, gin.H{"status": "applied", "block": blockID, "page": pageN, "result": out})
}

// adbShell exécute une commande adb shell et retourne la sortie.
func adbShell(cmd string) (string, error) {
	args := strings.Fields(cmd)
	c := exec.Command("adb", append([]string{"shell"}, args...)...)
	out, err := c.Output()
	if err != nil {
		return "", fmt.Errorf("adb: %v (stderr: %s)", err, string(out))
	}
	return strings.TrimSpace(string(out)), nil
}

// adbExec exécute adb sans shell (push, install, etc.).
func adbExec(args ...string) error {
	c := exec.Command("adb", args...)
	out, err := c.CombinedOutput()
	if err != nil {
		return fmt.Errorf("adb %v: %v — %s", args, err, string(out))
	}
	return nil
}

// ── POST /api/miroir/sync — Import Miroir standalone → étagère Parnasse ──────

// miroirSync lit les pages du Miroir standalone (copiées sur stockage externe)
// et les importe comme notes dans une étagère de la bibliothèque cible.
func (s *Server) miroirSync(c *gin.Context) {
	var req struct {
		LibraryID string `json:"library_id"`
		BlockName string `json:"block_name"` // "standalone" par défaut
	}
	if err := c.BindJSON(&req); err != nil {
		req.LibraryID = s.getParnasseLibraryID()
	}
	if req.BlockName == "" {
		req.BlockName = "standalone"
	}

	mirrorPath := filepath.Join("/sdcard/parnasse/miroir", req.BlockName)
	entries, err := os.ReadDir(mirrorPath)
	if err != nil {
		c.JSON(404, gin.H{"error": fmt.Sprintf("dossier miroir introuvable: %s — %v", mirrorPath, err)})
		return
	}

	libID := req.LibraryID
	if libID == "" {
		libID = s.getParnasseLibraryID()
	}

	etagereTitle := "Miroir Standalone"
	etagereID := findEtagereByTitle(s.storage, libID, etagereTitle)
	if etagereID == "" {
		et, err := s.storage.CreateEtagere(libID, etagereTitle, "miroir-sync")
		if err != nil {
			c.JSON(500, gin.H{"error": fmt.Sprintf("création étagère: %v", err)})
			return
		}
		etagereID = et.ID
	}
	blocTitle := fmt.Sprintf("Bloc %s", req.BlockName)
	blocID := findBlocByTitle(s.storage, libID, etagereID, blocTitle)
	if blocID == "" {
		bl, err := s.storage.CreateBloc(libID, etagereID, blocTitle, "miroir-sync")
		if err != nil {
			c.JSON(500, gin.H{"error": fmt.Sprintf("création bloc: %v", err)})
			return
		}
		blocID = bl.ID
	}

	imported := 0
	skipped := 0
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "page_") {
			continue
		}
		pageDir := filepath.Join(mirrorPath, entry.Name())
		mdmFile := filepath.Join(pageDir, "page.mdm")
		data, err := os.ReadFile(mdmFile)
		if err != nil || len(data) == 0 {
			skipped++
			continue
		}
		text := string(data)
		// Extraire un titre lisible du MDM : les mots après @, sans métadonnées
		pageNStr := strings.TrimPrefix(entry.Name(), "page_")
		title := extractMdmTitle(text, entry.Name())
		if pageNStr != "" {
			title = fmt.Sprintf("%s [p.%s]", title, pageNStr)
		}

		existing, _ := s.storage.ListNotes(libID, etagereID, blocID)
		dup := false
		for _, n := range existing {
			if n.Title == title {
				dup = true
				break
			}
		}
		if dup {
			skipped++
			continue
		}

		_, err = s.storage.CreateNote(libID, etagereID, blocID, title, text, -1)
		if err != nil {
			log.Printf("[MiroirSync] échec création note %q: %v", title, err)
			continue
		}
		imported++
	}

	c.JSON(200, gin.H{
		"library_id":  libID,
		"etagere_id":  etagereID,
		"bloc_id":     blocID,
		"block_name":  req.BlockName,
		"imported":    imported,
		"skipped":     skipped,
		"total_pages": imported + skipped,
	})
}

// findEtagereByTitle cherche une étagère par son titre dans une bibliothèque.
func findEtagereByTitle(fs *storage.FileStorage, libID, title string) string {
	ets, err := fs.ListEtageres(libID)
	if err != nil {
		return ""
	}
	for _, e := range ets {
		if e.Title == title {
			return e.ID
		}
	}
	return ""
}

// findBlocByTitle cherche un bloc par son titre dans une étagère.
func findBlocByTitle(fs *storage.FileStorage, libID, etagereID, title string) string {
	blocs, err := fs.ListBlocs(libID, etagereID)
	if err != nil {
		return ""
	}
	for _, b := range blocs {
		if b.Title == title {
			return b.ID
		}
	}
	return ""
}

// extractMdmTitle extrait un titre lisible d'un contenu MDM.
// Format: "@mot1{5s/120p} @mot2{3s/80p}" → "mot1 mot2"
func extractMdmTitle(mdmText string, fallback string) string {
	// Trouver tous les @mot (sans les métadonnées {…})
	re := regexp.MustCompile(`@([\w'\-]+)`)
	matches := re.FindAllStringSubmatch(mdmText, -1)
	if len(matches) == 0 {
		if fallback != "" {
			return fallback
		}
		return "Page sans titre"
	}
	words := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) > 1 {
			words = append(words, m[1])
		}
	}
	title := strings.Join(words, " ")
	if len(title) > 80 {
		title = title[:80]
	}
	return title
}
