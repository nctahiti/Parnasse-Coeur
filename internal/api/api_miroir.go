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
		"sort"
		"strconv"
		"strings"
		"sync"
		"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/nicol/parnasse-backend/internal/agent"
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
	s.router.POST("/api/miroir/amarrer", s.miroirAmarrer)

	// SYNC — Import des blocs Miroir standalone → étagère Parnasse
	s.router.POST("/api/miroir/sync", s.miroirSync)

	// ACK — Boîte aux lettres : Flutter baisse le drapeau après avoir relevé le courrier
	s.router.POST("/api/miroir/ack", s.miroirAck)

	// CONFIG — Configuration pour le Miroir standalone (Serre, étagère cible)
	s.router.GET("/api/miroir/config", s.miroirConfig)

	// BLOCS — Pont bidirectionnel Miroir standalone ↔ Parnasse
	s.router.GET("/api/miroir/blocs", s.miroirListBlocs)    // liste les blocs de l'étagère Miroir
	s.router.POST("/api/miroir/bloc", s.miroirCreateBloc)   // le Miroir notifie un nouveau bloc

	// PAGE — Parnasse = source unique. Le Miroir interroge « qu'y a-t-il à la page N ? »
	s.router.GET("/api/miroir/page", s.miroirGetPage)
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

	// ═══ Attachement automatique PNG → note ═══
	// Quand l'IME envoie png_path avec le contexte Parnasse (library_id, bloc, note),
	// on enregistre le chemin dans les métadonnées de la note pour que Flutter
	// puisse charger le PNG directement depuis le stockage public.
	if pngPath, ok := req["png_path"].(string); ok && pngPath != "" {
		noteID, _ := existing["note_id"].(string)
		libID, _ := existing["library_id"].(string)
		etagereID, _ := existing["shelf_id"].(string)
		blocID, _ := existing["parnasse_block_id"].(string)
		if noteID != "" && libID != "" && etagereID != "" && blocID != "" {
			if err := s.linkMiroirPng(libID, etagereID, blocID, noteID, pngPath); err != nil {
				log.Printf("[Miroir] échec liaison PNG: %v", err)
			}
		}
	}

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
	miroirSyncMu.Lock()
	defer miroirSyncMu.Unlock()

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

	mirrorPath := filepath.Join("/sdcard/Documents/parnasse/miroir", req.BlockName)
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
	// ═══ Pont block_id ↔ block_name : persister le nom du dossier Miroir ═══
	if bl, err := s.storage.LoadBlocMetadata(libID, etagereID, blocID); err == nil {
		if bl.Metadata == nil {
			bl.Metadata = make(map[string]interface{})
		}
		if bl.Metadata["mirror_block_name"] != req.BlockName {
			bl.Metadata["mirror_block_name"] = req.BlockName
			if serr := s.storage.SaveBlocMetadata(libID, bl); serr != nil {
				log.Printf("[MiroirSync] échec persistance mirror_block_name: %v", serr)
			}
		}
	}

	imported := 0
	skipped := 0
	updated := 0
	// ⚓ MARÉE 30/08 — la mer calme : le temps du dernier témoin du bloc.
	// Pendant que la plume écrit, la renormalisation attendrait — elle
	// ferait danser la position dictée sous les doigts.
	var dernierTemoin time.Time
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "page_") {
			continue
		}
		pageDir := filepath.Join(mirrorPath, entry.Name())

		// ── Témoin de boîte aux lettres ──
		// Le Miroir écrit .miroir_temoin quand il exporte la page.
		// Parnasse compare avec note.metadata["miroir_releve"] pour
		// décider si la page a changé depuis la dernière relève.
		temoinPath := filepath.Join(pageDir, ".miroir_temoin")
		var miroirTemoinTime time.Time
		var miroirTemoinStr string
		if temoinBytes, err := os.ReadFile(temoinPath); err == nil {
			miroirTemoinStr = strings.TrimSpace(string(temoinBytes))
			miroirTemoinTime, _ = time.Parse(time.RFC3339, miroirTemoinStr)
			if miroirTemoinTime.After(dernierTemoin) {
				dernierTemoin = miroirTemoinTime
			}
		}

		// Préférer page.txt (déjà nettoyé par stripMdmTags), sinon page.mdm
		var text string
		txtFile := filepath.Join(pageDir, "page.txt")
		mdmFile := filepath.Join(pageDir, "page.mdm")
		data, err := os.ReadFile(txtFile)
		if err != nil {
			data, err = os.ReadFile(mdmFile)
			if err == nil && len(data) > 0 {
				text = stripMdmTags(string(data))
			}
		} else if len(data) > 0 {
			text = string(data)
		}
		if text == "" {
			if _, statErr := os.Stat(filepath.Join(pageDir, "bitmap.png")); statErr != nil {
				skipped++
				continue
			}
		}

		pageNStr := strings.TrimPrefix(entry.Name(), "page_")
		pageN, _ := strconv.Atoi(pageNStr)
		title := fmt.Sprintf("p.%s", pageNStr)

		// Chercher une note existante par titre
		existing, _ := s.storage.ListNotes(libID, etagereID, blocID)
		var existingNote *models.Note
		for i := range existing {
			if existing[i].Title == title {
				existingNote = &existing[i]
				break
			}
		}

		if existingNote != nil && !miroirTemoinTime.IsZero() {
			// ── La note existe : comparer les témoins ──
			releveStr, _ := existingNote.Metadata["miroir_releve"].(string)
			releveTime, _ := time.Parse(time.RFC3339, releveStr)

			if miroirTemoinTime.After(releveTime) {
				// La page a changé → mise à jour
				existingNote.Content = text
				existingNote.UpdatedDate = time.Now()
				if existingNote.Metadata == nil {
					existingNote.Metadata = make(map[string]interface{})
				}
				existingNote.Metadata["miroir_releve"] = miroirTemoinStr
				if err := s.storage.SaveNote(libID, etagereID, blocID, *existingNote); err != nil {
					log.Printf("[MiroirSync] échec update %q: %v", title, err)
					skipped++
					continue
				}
				// Re-lier le PNG : la capture a pu changer avec le témoin
				if _, statErr := os.Stat(filepath.Join(pageDir, "bitmap.png")); statErr == nil {
					if linkErr := s.linkMiroirPng(libID, etagereID, blocID, existingNote.ID, filepath.Join(pageDir, "bitmap.png")); linkErr != nil {
						log.Printf("[MiroirSync] échec liaison PNG %q: %v", title, linkErr)
					}
				}
				updated++
				log.Printf("[MiroirSync] %s: updated", title)
			} else {
				skipped++
			}
			continue
		}

		if existingNote != nil {
			// Pas de témoin → on ne peut pas décider → skip conservateur
			skipped++
			continue
		}

		// ── Note inexistante : création à la position du numéro de page ──
		note, err := s.storage.CreateNote(libID, etagereID, blocID, title, text, pageN-1)
		if err != nil {
			log.Printf("[MiroirSync] échec création note %q: %v", title, err)
			continue
		}
		// ═══ Baptême côté Cœur : graver l'identité dans la capture ═══
		// Le watcher (15s) lit .note_id et joint par identité — sans lui, il
		// recréerait un doublon au tick suivant (le titre p.N a pu être renommé).
		if werr := os.WriteFile(filepath.Join(pageDir, ".note_id"), []byte(note.ID), 0644); werr != nil {
			log.Printf("[MiroirSync] échec gravage note_id %q: %v", title, werr)
		}
		// Inscrire le témoin dans les métadonnées (# META: ligne dans le .txt)
		if miroirTemoinStr != "" {
			note.Metadata["miroir_releve"] = miroirTemoinStr
			if saveErr := s.storage.SaveNote(libID, etagereID, blocID, *note); saveErr != nil {
				log.Printf("[MiroirSync] échec save metadata %q: %v", title, saveErr)
			}
		}
		// ═══ Attacher le PNG automatiquement ═══
		pngPath := filepath.Join(pageDir, "bitmap.png")
		if _, statErr := os.Stat(pngPath); statErr == nil {
			if linkErr := s.linkMiroirPng(libID, etagereID, blocID, note.ID, pngPath); linkErr != nil {
				log.Printf("[MiroirSync] échec liaison PNG %q: %v", title, linkErr)
			}
		}
		imported++
	}

	// ═══ Renormalisation : coudre l'ordre note ↔ capture (page_number = N) ═══
	// ⚓ MARÉE 30/08 — LA MER CALME : pendant que la plume écrit (le dernier
	// témoin frais), la renormalisation attendrait — elle ferait danser la
	// position dictée sous les doigts (le total 466→471 en une marée, les
	// doublons « Note »). Elle attend la mer d'huile : un repos de 45 s,
	// puis elle coud l'ordre au fil.
	renumbered := 0
	if time.Since(dernierTemoin) > 45*time.Second {
		renumbered = renumberMiroirNotes(s.storage, libID, etagereID, blocID)
		if renumbered > 0 {
			log.Printf("[MiroirSync] renormalisation: %d notes réordonnées", renumbered)
		}
	} else if !dernierTemoin.IsZero() {
		log.Printf("[MiroirSync] mer agitée (dernier témoin %s) — renormalisation attendue", dernierTemoin.Format(time.RFC3339))
	}

	c.JSON(200, gin.H{
		"library_id":  libID,
		"etagere_id":  etagereID,
		"bloc_id":     blocID,
		"block_name":  req.BlockName,
		"imported":    imported,
		"updated":     updated,
		"skipped":     skipped,
		"renumbered":  renumbered,
		"total_pages": imported + updated + skipped,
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

// blockMirrorName retourne le nom du dossier Miroir lié à un bloc Parnasse
// (persisté dans Metadata["mirror_block_name"] par miroirSync/miroirCreateBloc).
func blockMirrorName(b models.Bloc) string {
	if b.Metadata == nil {
		return ""
	}
	if n, ok := b.Metadata["mirror_block_name"].(string); ok {
		return n
	}
	return ""
}

// renumberMiroirNotes réassigne PageNumber = N pour chaque note « p.N » du bloc.
// Coud le fil d'ordre entre la note Parnasse et la capture Miroir page_N :
// la position d'affichage redevient le numéro de page manuscrite.
// Les notes sans titre « p.N » (ex: artefacts « Note ») sont ignorées.
func renumberMiroirNotes(fs *storage.FileStorage, libID, etagereID, blocID string) int {
	notes, err := fs.ListNotes(libID, etagereID, blocID)
	if err != nil {
		return 0
	}
	changed := 0
	for _, n := range notes {
		if !strings.HasPrefix(n.Title, "p.") {
			continue
		}
		pn, err := strconv.Atoi(strings.TrimPrefix(n.Title, "p."))
		if err != nil || pn < 0 {
			continue
		}
		if n.PageNumber != pn {
			n.PageNumber = pn
			if fs.SaveNote(libID, etagereID, blocID, n) == nil {
				changed++
			}
		}
	}
	return changed
}

// renumberMiroirTitles réassigne titre « p.N » ET PageNumber = index dans l'ordre du bloc.
// Comble les trous laissés par une insertion au milieu : les notes décalées reprennent
// un numéro contigu. Les notes sans titre « p.N » (artefacts) sont ignorées.
func renumberMiroirTitles(fs *storage.FileStorage, libID, etagereID, blocID string) int {
	notes, err := fs.ListNotes(libID, etagereID, blocID)
	if err != nil {
		return 0
	}
	sort.Slice(notes, func(i, j int) bool { return notes[i].PageNumber < notes[j].PageNumber })
	changed := 0
	pn := 0
	for _, n := range notes {
		if !strings.HasPrefix(n.Title, "p.") {
			continue
		}
		newTitle := fmt.Sprintf("p.%d", pn)
		if n.Title != newTitle || n.PageNumber != pn {
			n.Title = newTitle
			n.PageNumber = pn
			if fs.SaveNote(libID, etagereID, blocID, n) == nil {
				changed++
			}
		}
		pn++
	}
	return changed
}

// stripMdmTags nettoie le texte MDM : retire les métadonnées {…} et les @.
func stripMdmTags(mdm string) string {
	re := regexp.MustCompile(`\{[^}]*\}`)
	return strings.TrimSpace(re.ReplaceAllString(
		strings.ReplaceAll(mdm, "@", ""), ""))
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

// ── POST /api/miroir/ack — Boîte aux lettres ──────────────────────────────────

// miroirAck baisse le drapeau flag_up pour un bloc Miroir.
// Appelé par Flutter après avoir relevé et traité le courrier (texte + PNG).
func (s *Server) miroirAck(c *gin.Context) {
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
	state := miroirState[blockID]
	if state == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "bloc inconnu"})
		return
	}
	state["flag_up"] = false
	log.Printf("[Miroir] 📭 Drapeau baissé pour %s", blockID)
	c.JSON(http.StatusOK, gin.H{"status": "ok", "flag_up": false})
}

// ── linkMiroirPng ──────────────────────────────────────────────────────────────

// linkMiroirPng importe le PNG du Miroir dans le data-path du Cœur et l'attache
// à la note. Le fichier est copié dans libraries/{lib}/files/{uuid}.png (avec
// déduplication par hash). Le Cœur a MANAGE_EXTERNAL_STORAGE pour lire /sdcard/.
// Une fois dans files/, /api/files/ le sert à Flutter via Image.network().
func (s *Server) linkMiroirPng(libID, etagereID, blocID, noteID, pngPath string) error {
	srcBytes, err := os.ReadFile(pngPath)
	if err != nil {
		return fmt.Errorf("lecture PNG source %s: %w", pngPath, err)
	}
	filesDir := s.storage.FilesDir(libID)
	if err := os.MkdirAll(filesDir, 0755); err != nil {
		return fmt.Errorf("mkdir files: %w", err)
	}

	// ═══ Chaque note a SON média — jamais partagé (identité 1:1) ═══
	// La déduplication par hash liait deux notes à UNE capture : à la
	// réouverture, le rappel par note_id montrait la capture d'une autre
	// page. Le lien du média est l'identité — il n'est pas dédupliqué.
	destPath := ""
	if cur, err := s.storage.LoadNote(libID, etagereID, blocID, noteID); err == nil && cur.Metadata != nil {
		if sp, ok := cur.Metadata["source_path"].(string); ok && sp != "" {
			cand := filepath.Join(s.storage.BasePath(), sp)
			if s.fileOwnedByNote(libID, etagereID, blocID, cand, noteID) {
				destPath = cand // mise à jour en place de SON fichier
			}
		}
	}
	if destPath == "" {
		destPath = filepath.Join(filesDir, uuid.New().String()+".png")
	}
	// ═══ MISE À JOUR EN PLACE (26/08/2026) — les octets TOUJOURS ═══
	// Un fichier déjà lié (source_path existant) était réutilisé SANS
	// réécriture : seule la métadonnée changeait → le PNG restait au
	// premier trait jamais tracé, alors que le texte se mettait à jour.
	// La capture est écrite à CHAQUE lien — média frais, à chaque passe.
	if err := os.WriteFile(destPath, srcBytes, 0644); err != nil {
		return fmt.Errorf("écriture PNG: %w", err)
	}

	note, err := s.storage.LoadNote(libID, etagereID, blocID, noteID)
	if err != nil {
		return fmt.Errorf("note introuvable: %w", err)
	}
	if note.Metadata == nil {
		note.Metadata = make(map[string]interface{})
	}

	// Chemin relatif → servi par /api/files/
	relPath, _ := filepath.Rel(s.storage.BasePath(), destPath)
	note.SourceFileType = "image"
	note.Metadata["source_path"] = relPath
	note.Metadata["source_filename"] = "bitmap.png"
	note.Metadata["source_mime"] = "image/png"
	note.UpdatedDate = time.Now()
	if err := s.storage.SaveNote(libID, etagereID, blocID, note); err != nil {
		return fmt.Errorf("sauvegarde note: %w", err)
	}
	log.Printf("[Miroir] PNG lié: note %s → %s (%d octets)", noteID[:8], relPath, len(srcBytes))
	return nil
}

// fileOwnedByNote vérifie qu'un fichier média n'appartient qu'à la note.
// Héritage de la déduplication par hash : deux notes pouvaient partager un
// même PNG. La note qui réécrit son lien ne peut partager — l'identité 1:1.
func (s *Server) fileOwnedByNote(libID, etagereID, blocID, path, noteID string) bool {
	notes, err := s.storage.ListNotes(libID, etagereID, blocID)
	if err != nil {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	for _, n := range notes {
		if n.ID == noteID {
			continue
		}
		if n.Metadata == nil {
			continue
		}
		if sp, ok := n.Metadata["source_path"].(string); ok && sp != "" {
			if other, err := filepath.Abs(filepath.Join(s.storage.BasePath(), sp)); err == nil && other == abs {
				return false // partagé avec une autre note → la note reprend son fichier
			}
		}
	}
	return true
}

// ── Watcher Miroir — synchronisation automatique ──────────────────────────────

var miroirSyncMu sync.Mutex

// StartMiroirWatcher surveille périodiquement /sdcard/Documents/parnasse/miroir/
// et importe les pages des blocs étiquetés — SUR TOUT LE PARNASSE.
func (s *Server) StartMiroirWatcher(interval time.Duration) {
	log.Printf("[Semeur] Démarrage — intervalle %v, dossier /sdcard/Documents/parnasse/miroir/", interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// ═══ LE RIVAGE UNIVERSEEL (29/08/2026) : le Miroir est une fenêtre sur
	// TOUT le Parnasse. Un bloc étiqueté (mirror_block_name) est un canal,
	// quelle que soit sa bibliothèque et son étagère. La berge « Miroir
	// Standalone » n'est plus une frontière : elle reste la porte d'entrée
	// (miroir/config) et le repli des dossiers SD orphelins.
	syncAll := func() {
		seen := make(map[string]bool)

		libs, err := s.storage.ListLibraries()
		if err != nil {
			return
		}
		for _, lib := range libs {
			etageres, err := s.storage.ListEtageres(lib.ID)
			if err != nil {
				continue
			}
			for _, et := range etageres {
				blocs, err := s.storage.ListBlocs(lib.ID, et.ID)
				if err != nil {
					continue
				}
				for _, b := range blocs {
					if b.Metadata == nil {
						continue
					}
					name, ok := b.Metadata["mirror_block_name"].(string)
					if !ok || name == "" {
						continue
					}
					if seen[name] {
						continue
					}
					seen[name] = true
					s.syncMiroirBlockInto(lib.ID, et.ID, b.ID, name, "")
				}
			}
		}

		// ═══ REPLI — LE TAS : les dossiers SD sans bloc étiqueté (les feuilles
		// volantes — perdues par un bug ou sorties de leur contexte) tombent
		// dans un lit unique « Tas » au lieu de créer des « Bloc X » à répétition.
		sdRoot := "/sdcard/Documents/parnasse/miroir"
		if entries, err := os.ReadDir(sdRoot); err == nil {
			for _, e := range entries {
				if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
					continue
				}
				if seen[e.Name()] {
					continue
				}
				s.syncMiroirBlockTas(e.Name())
			}
		}
	}

	// Sync immédiate au démarrage
	syncAll()

	for range ticker.C {
		syncAll()
	}
}

// syncMiroirBlockInto importe les pages d'un dossier SD DANS LE BLOC RÉEL qui
// porte l'étiquette mirror_block_name. Le bloc existe déjà — c'est lui la
// destination : ni création d'étagère, ni création de bloc. (29/08/2026 :
// le Miroir est une fenêtre sur TOUT le Parnasse, plus une berge unique.)
// titlePrefix : préfixe des titres (« standalone- » pour le Tas — les feuilles
// volantes gardent leur origine sans collision avec les p.N des blocs réels).
func (s *Server) syncMiroirBlockInto(libID, etagereID, blocID, blockName, titlePrefix string) {
	miroirSyncMu.Lock()
	defer miroirSyncMu.Unlock()

	mirrorPath := filepath.Join("/sdcard/Documents/parnasse/miroir", blockName)
	entries, err := os.ReadDir(mirrorPath)
	if err != nil {
		// Dossier inexistant — normal sur PC ou si pas de stockage externe
		return
	}

	imported, updated := 0, 0
	// Trier les pages par numéro pour préserver l'ordre du Miroir
	var pageNames []string
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "page_") {
			continue
		}
		pageNames = append(pageNames, entry.Name())
	}
	sort.Slice(pageNames, func(i, j int) bool {
		ni, _ := strconv.Atoi(strings.TrimPrefix(pageNames[i], "page_"))
		nj, _ := strconv.Atoi(strings.TrimPrefix(pageNames[j], "page_"))
		return ni < nj
	})

	existing, _ := s.storage.ListNotes(libID, etagereID, blocID)
	existingByTitle := make(map[string]*models.Note)
	for i := range existing {
		existingByTitle[existing[i].Title] = &existing[i]
	}

	for _, pageName := range pageNames {
		pageDir := filepath.Join(mirrorPath, pageName)
		pageNStr := strings.TrimPrefix(pageName, "page_")

		// Titre standard : p.N (ordre stable, indépendant du contenu)
		// ⚠️ Tas : <tiroir>-p.N — l'origine de la feuille volante reste lisible
		title := fmt.Sprintf("%sp.%s", titlePrefix, pageNStr)

		// Identité durable : note_id Parnasse gravé par le Miroir (.note_id).
		// On joint par ID (identité) plutôt que par titre (position) — le titre
		// change à la renumérotation, l'ID non.
		noteID := ""
		if b, err := os.ReadFile(filepath.Join(pageDir, ".note_id")); err == nil {
			noteID = strings.TrimSpace(string(b))
		}

		// Texte : page.txt > page.mdm nettoyé > vide (page fantôme)
		var text string
		if data, err := os.ReadFile(filepath.Join(pageDir, "page.txt")); err == nil && len(data) > 0 {
			text = string(data)
		} else if data, err := os.ReadFile(filepath.Join(pageDir, "page.mdm")); err == nil && len(data) > 0 {
			text = stripMdmTags(string(data))
		}
		// Si pas de texte, vérifier qu'au moins le bitmap existe (page fantôme OK)
		if text == "" {
			if _, statErr := os.Stat(filepath.Join(pageDir, "bitmap.png")); statErr != nil {
				continue // ni texte ni bitmap → sauter
			}
		}

		// ── Témoin de boîte aux lettres ──
		// Le Miroir écrit .miroir_temoin quand il exporte la page.
		// On compare avec note.metadata["miroir_releve"] pour décider
		// si la page a changé depuis la dernière relève.
		temoinPath := filepath.Join(pageDir, ".miroir_temoin")
		var temoinStr string
		var temoinTime time.Time
		if b, err := os.ReadFile(temoinPath); err == nil {
			temoinStr = strings.TrimSpace(string(b))
			temoinTime, _ = time.Parse(time.RFC3339, temoinStr)
		}

		var en *models.Note
		if noteID != "" {
			for i := range existing {
				if existing[i].ID == noteID {
					en = &existing[i]
					break
				}
			}
		}
		if en == nil {
			en = existingByTitle[title]
		}
		if en == nil {
			// ⚓ MARÉE 06/09 — LE SEMEUR RECONNAÎT : quand l'identité (note_id de la
			// SD, écrite par une session d'avant) ET le titre (p.N renuméroté par
			// la danse) ont tous deux menti, la note vivante est encore celle qui
			// TIENT LA POSITION du dossier (page_N — la vérité du tiroir, jamais
			// renumérotée). Joindre par la position → UPDATE, jamais CREATE
			// aveugle : sinon un quantum naît à chaque tick (cascade vue le
			// 06/09/2026 : 42bfa02e semé puis re-semé à chaque passage — les
			// réimportations successives créaient des identités fraîches et la
			// fenêtre tombait en MATRICE).
			if pn, err := strconv.Atoi(pageNStr); err == nil {
				for i := range existing {
					if existing[i].PageNumber == pn {
						en = &existing[i]
						break
					}
				}
			}
		}
		if en != nil {
			// ⚓ MARÉE 11/09 — LA LIE GRAVÉE : si la jointure a retrouvé la note par
			// le titre ou par la position, c'est que l'identité gravée dans la
			// capture (SD) mentait — vieux tiroir rival, note morte, session
			// d'avant. On regrave alors l'identité VRAIE dans la capture : sans ce
			// geste, la lie reste sur la SD pour toujours et chaque tick repasse
			// par le titre (ou par la position), jamais par l'identité.
			if noteID != en.ID {
				if werr := os.WriteFile(filepath.Join(pageDir, ".note_id"), []byte(en.ID), 0644); werr != nil {
					log.Printf("[Semeur] échec regravure note_id %q: %v", title, werr)
				} else {
					log.Printf("[Semeur] %s: identité regravée (%s → %s)", title, noteID, en.ID)
				}
			}
			releveStr, _ := en.Metadata["miroir_releve"].(string)
			releveTime, _ := time.Parse(time.RFC3339, releveStr)
			if !temoinTime.IsZero() && temoinTime.After(releveTime) {
				// La page a changé → mise à jour (contenu + témoin + PNG)
				en.Content = text
				en.UpdatedDate = time.Now()
				if en.Metadata == nil {
					en.Metadata = make(map[string]interface{})
				}
				en.Metadata["miroir_releve"] = temoinStr
				if err := s.storage.SaveNote(libID, etagereID, blocID, *en); err != nil {
					log.Printf("[Semeur] échec update %q: %v", title, err)
					continue
				}
				if _, statErr := os.Stat(filepath.Join(pageDir, "bitmap.png")); statErr == nil {
					if linkErr := s.linkMiroirPng(libID, etagereID, blocID, en.ID, filepath.Join(pageDir, "bitmap.png")); linkErr != nil {
						log.Printf("[Semeur] échec liaison PNG %q: %v", title, linkErr)
					}
				}
				updated++
				log.Printf("[Semeur] %s: updated", title)
			}
			continue
		}

		note, err := s.storage.CreateNote(libID, etagereID, blocID, title, text, -1)
		if err != nil {
			log.Printf("[Semeur] échec création note %q: %v", title, err)
			continue
		}

		// ═══ Baptême côté Cœur : graver l'identité dans la capture ═══
		// Le tick suivant joint par note_id (identité), jamais par titre (position).
		// Sans ce gravage, la renumérotation renomme le titre → la jointure par titre
		// échoue → le watcher recrée la note à chaque tick (cascade de doublons).
		if werr := os.WriteFile(filepath.Join(pageDir, ".note_id"), []byte(note.ID), 0644); werr != nil {
			log.Printf("[Semeur] échec gravage note_id %q: %v", title, werr)
		}

		// Notifier le Jardinier pour qu'il laboure cette note
		if s.jardinier != nil {
			s.jardinier.Submit(agent.EnrichJob{
				NoteID:    note.ID,
				Title:     title,
				Content:   text,
				LibraryID: libID,
				EtagereID: etagereID,
				BlocID:    blocID,
			})
		}

		pngPath := filepath.Join(pageDir, "bitmap.png")
		if _, statErr := os.Stat(pngPath); statErr == nil {
			if linkErr := s.linkMiroirPng(libID, etagereID, blocID, note.ID, pngPath); linkErr != nil {
				log.Printf("[Semeur] échec liaison PNG %q: %v", title, linkErr)
			}
		}
		imported++
	}

	if imported > 0 || updated > 0 {
		log.Printf("[Semeur] %d importées, %d mises à jour dans le bloc %s (%s)", imported, updated, blockName, blocID)
	}

	// ═══ Renuméroter les titres (comble les trous d'une insertion au milieu) ═══
	if renumbered := renumberMiroirTitles(s.storage, libID, etagereID, blocID); renumbered > 0 {
		log.Printf("[Semeur] renumérotation titres: %d notes réordonnées", renumbered)
	}
}

// syncMiroirBlockTas — LE LIT DES FEUILLES VOLANTES (29/08/2026) : les dossiers
// SD sans bloc étiqueté (perdus par un bug, sortis de leur contexte, orphelins
// d'avant le pont) tombent dans LE Tas de la berge Miroir Standalone — via
// EnsureTas (la rime unique du Cœur, plus jamais de création parallèle).
// Chaque page garde son origine dans son titre : « <tiroir>-p.N ».
func (s *Server) syncMiroirBlockTas(blockName string) {
	libID := "3225cb96-a14f-4d6d-a965-dd3431489a74"

	// ⚠️ Résolution SANS le mutex : syncMiroirBlockInto pose le sien à l'import.
	etagereTitle := "Miroir Standalone"
	etagereID := findEtagereByTitle(s.storage, libID, etagereTitle)
	if etagereID == "" {
		et, err := s.storage.CreateEtagere(libID, etagereTitle, "miroir-sync")
		if err != nil {
			log.Printf("[Semeur] échec création étagère: %v", err)
			return
		}
		etagereID = et.ID
	}

	tasID, err := s.storage.EnsureTas(libID, etagereID)
	if err != nil {
		log.Printf("[Semeur] échec du Tas: %v", err)
		return
	}

	s.syncMiroirBlockInto(libID, etagereID, tasID, blockName, blockName+"-")
}

// ── GET /api/miroir/config ──────────────────────────────────────────────────
// Retourne la configuration nécessaire au Miroir standalone pour se greffer.
// Réponse : {library_id, shelf_id, shelf_title, coeur_url}

type miroirConfigResponse struct {
	LibraryID   string `json:"library_id"`
	LibraryName string `json:"library_name"`
	ShelfID     string `json:"shelf_id"`
	ShelfTitle  string `json:"shelf_title"`
	CoeurURL    string `json:"coeur_url"`
}

// miroirConfigEntry est un élément dans la liste multi-bibliothèques.
type miroirConfigEntry struct {
	LibraryID   string `json:"library_id"`
	LibraryName string `json:"library_name"`
	ShelfID     string `json:"shelf_id"`
	ShelfTitle  string `json:"shelf_title"`
}

func (s *Server) miroirConfig(c *gin.Context) {
	shelfTitle := "Miroir Standalone"
	libs, err := s.storage.ListLibraries()
	if err != nil {
		c.JSON(500, gin.H{"error": fmt.Sprintf("liste bibliothèques: %v", err)})
		return
	}

	entries := make([]miroirConfigEntry, 0, len(libs))
	for _, l := range libs {
		shelfID := findEtagereByTitle(s.storage, l.ID, shelfTitle)
		if shelfID == "" {
			// Créer l'étagère Miroir dans chaque bibliothèque qui n'en a pas encore
			et, createErr := s.storage.CreateEtagere(l.ID, shelfTitle, "miroir-sync")
			if createErr != nil {
				log.Printf("[MiroirConfig] échec création étagère dans %s: %v", l.Name, createErr)
				continue
			}
			shelfID = et.ID
		}
		entries = append(entries, miroirConfigEntry{
			LibraryID:   l.ID,
			LibraryName: l.Name,
			ShelfID:     shelfID,
			ShelfTitle:  shelfTitle,
		})
	}

	c.JSON(200, gin.H{
		"coeur_url": "http://127.0.0.1:8008",
		"libraries": entries,
	})
}

// ── GET /api/miroir/blocs ───────────────────────────────────────────────────
// Liste les blocs de l'étagère Miroir Standalone.
// Le Miroir standalone peut ainsi découvrir les blocs créés depuis Parnasse.

type miroirBlocResume struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	NbNotes    int    `json:"nb_notes"`
	MirrorName string `json:"mirror_name"` // nom du dossier Miroir (ex: "standalone")
}

func (s *Server) miroirListBlocs(c *gin.Context) {
	// ═══ LE RIVAGE UNIVERSEEL (29/08/2026) : la carte expose TOUS les blocs
	// étiquetés — sans library_id → toutes les bibliothèques ; sinon cette
	// bibliothèque. La fenêtre peut s'amarrer à n'importe quel bloc Parnasse,
	// quelle que soit son étagère : le block_id est l'adresse, jamais la
	// bibliothèque.
	libID := c.Query("library_id")
	var libs []models.Library
	if libID != "" {
		libs = []models.Library{{ID: libID}}
	} else {
		var err error
		libs, err = s.storage.ListLibraries()
		if err != nil {
			c.JSON(500, gin.H{"error": fmt.Sprintf("liste bibliothèques: %v", err)})
			return
		}
	}

	resumes := make([]miroirBlocResume, 0, 8)
	for _, lib := range libs {
		etageres, err := s.storage.ListEtageres(lib.ID)
		if err != nil {
			continue
		}
		for _, et := range etageres {
			blocs, err := s.storage.ListBlocs(lib.ID, et.ID)
			if err != nil {
				continue
			}
			for _, b := range blocs {
				name := blockMirrorName(b)
				if name == "" {
					continue
				}
				allNotes, _ := s.storage.ListNotes(lib.ID, et.ID, b.ID)
				resumes = append(resumes, miroirBlocResume{
					ID:         b.ID,
					Title:      b.Title,
					NbNotes:    len(allNotes),
					MirrorName: name,
				})
			}
		}
	}

	c.JSON(200, gin.H{"blocs": resumes})
}

// ── POST /api/miroir/bloc ───────────────────────────────────────────────────
// Le Miroir standalone notifie le Cœur qu'un nouveau bloc existe.
// Body : {block_id, block_name, nb_pages}
// Le Cœur crée un bloc correspondant dans l'étagère Miroir Standalone.

type miroirCreateBlocRequest struct {
	BlockID   string `json:"block_id"`   // ID Miroir (nom du dossier dans files/blocks/)
	BlockName string `json:"block_name"` // nom lisible (optionnel, défaut: block_id)
	NbPages   int    `json:"nb_pages"`   // nombre de pages dans le bloc
}

func (s *Server) miroirCreateBloc(c *gin.Context) {
	var req miroirCreateBlocRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "body invalide"})
		return
	}
	if req.BlockID == "" {
		c.JSON(400, gin.H{"error": "block_id requis"})
		return
	}

	libID := s.getParnasseLibraryID()
	shelfTitle := "Miroir Standalone"
	shelfID := findEtagereByTitle(s.storage, libID, shelfTitle)
	if shelfID == "" {
		et, err := s.storage.CreateEtagere(libID, shelfTitle, "miroir-sync")
		if err != nil {
			c.JSON(500, gin.H{"error": fmt.Sprintf("création étagère: %v", err)})
			return
		}
		shelfID = et.ID
	}

	// Nom du bloc Parnasse = "Bloc <block_name ou block_id>"
	blocName := req.BlockName
	if blocName == "" {
		blocName = req.BlockID
	}
	blocTitle := fmt.Sprintf("Bloc %s", blocName)

	// Vérifier si le bloc existe déjà (par titre)
	existingID := findBlocByTitle(s.storage, libID, shelfID, blocTitle)
	if existingID != "" {
		c.JSON(200, gin.H{
			"ok":      true,
			"bloc_id": existingID,
			"existed": true,
			"message": "bloc déjà existant",
		})
		return
	}

	bl, err := s.storage.CreateBloc(libID, shelfID, blocTitle, "miroir-standalone")
	if err != nil {
		c.JSON(500, gin.H{"error": fmt.Sprintf("création bloc: %v", err)})
		return
	}
	// ═══ Pont block_id ↔ block_name : persister le nom du dossier Miroir ═══
	if bl.Metadata == nil {
		bl.Metadata = make(map[string]interface{})
	}
	bl.Metadata["mirror_block_name"] = req.BlockID
	if serr := s.storage.SaveBlocMetadata(libID, *bl); serr != nil {
		log.Printf("[Miroir] échec persistance mirror_block_name: %v", serr)
	}

	log.Printf("[Miroir] Nouveau bloc notifié: %s → %s (Parnasse: %s)", req.BlockID, blocTitle, bl.ID)
	c.JSON(201, gin.H{
		"ok":         true,
		"bloc_id":    bl.ID,
		"mirror_id":  req.BlockID,
		"nb_pages":   req.NbPages,
		"existed":    false,
	})
}

// ═══ POST /api/miroir/amarrer — la fenêtre déclare son amarrage au Cœur ═══
// La fenêtre (mode PARNASSE) annonce qu'elle s'amarre à un bloc : le Cœur pose
// l'étiquette mirror_block_name = nom du tiroir. Dès lors, le rivage universel
// (carte + veilleur) connaît ce bloc : ses pages SD deviennent un canal.
// Body : {block_id, mirror_name}   Réponse : {ok, block_id, mirror_name}

type miroirAmarrerRequest struct {
	BlockID    string `json:"block_id"`
	MirrorName string `json:"mirror_name"`
}

func (s *Server) miroirAmarrer(c *gin.Context) {
	var req miroirAmarrerRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "body invalide"})
		return
	}
	if req.BlockID == "" || req.MirrorName == "" {
		c.JSON(400, gin.H{"error": "block_id et mirror_name requis"})
		return
	}
	libID, etagereID, ok := s.findBlocLocation(req.BlockID)
	if !ok {
		c.JSON(404, gin.H{"error": "bloc inconnu"})
		return
	}
	bl, err := s.storage.LoadBlocMetadata(libID, etagereID, req.BlockID)
	if err != nil {
		c.JSON(500, gin.H{"error": "métadonnées bloc"})
		return
	}
	if bl.Metadata == nil {
		bl.Metadata = make(map[string]interface{})
	}
	bl.Metadata["mirror_block_name"] = req.MirrorName
	if serr := s.storage.SaveBlocMetadata(libID, bl); serr != nil {
		log.Printf("[Miroir] échec persistance mirror_block_name: %v", serr)
		c.JSON(500, gin.H{"error": "persistance"})
		return
	}
	log.Printf("[Miroir] ⚓ Amarré: bloc %s → tiroir %s", req.BlockID, req.MirrorName)
	c.JSON(200, gin.H{"ok": true, "block_id": req.BlockID, "mirror_name": req.MirrorName})
}

// ── GET /api/miroir/page ────────────────────────────────────────────────────
// Parnasse est la source de la structure. Le Miroir ne navigue plus par ses
// propres dossiers page_N/ : il interroge « qu'y a-t-il à la page N de ce bloc ? »
//
// GET /api/miroir/page?block_id=<uuid>&page_n=N
//   → { block_id, page_n, total_notes, note_id, title, content, source_file_type }
//   → note_id = null si la position est vide (le Miroir affiche une page vierge).
func (s *Server) miroirGetPage(c *gin.Context) {
	blockID := c.Query("block_id")
	if blockID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "block_id requis"})
		return
	}

	// Résoudre l'UUID du bloc → bibliothèque + étagère (l'UUID de bloc est unique).
	libID, etagereID, ok := s.findBlocLocation(blockID)
	if !ok {
		c.JSON(http.StatusOK, gin.H{
			"block_id":    blockID,
			"page_n":      0,
			"total_notes": 0,
			"note_id":     nil,
		})
		return
	}

	notes, err := s.storage.ListNotes(libID, etagereID, blockID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("liste notes: %v", err)})
		return
	}

	// ═══ Résolution par IDENTITÉ : note_id — la seule qui ne dérive pas ═══
	// Un doublon de page_number, un trou hérité, une renumérotation : rien
	// de cela ne bouge l'identité. La position est une réponse, pas une clé.
	if noteID := c.Query("note_id"); noteID != "" {
		pos := -1
		for i, n := range notes {
			if n.ID == noteID {
				pos = i
				break
			}
		}
		// Input de navigation : le Cœur calcule le voisin depuis l'identité.
		// ⚠️ Valeur entière nue (nav=1 / nav=-1) — le « + » serait lu comme espace.
		if nv := c.Query("nav"); nv != "" {
			if d, err := strconv.Atoi(nv); err == nil {
				pos += d
			}
		}
		if pos >= 0 && pos < len(notes) {
			n := notes[pos]
			c.JSON(http.StatusOK, gin.H{
				"block_id":         blockID,
				"page_n":           pos,
				"total_notes":      len(notes),
				"note_id":          n.ID,
				"page_number":      n.PageNumber,
				"title":            n.Title,
				"content":          n.Content,
				"source_file_type": n.SourceFileType,
			"capture":         capturePath(&n),
			"updated_date":    n.UpdatedDate.UnixMilli(),
			})
			return
		}
		// Position hors liste (ou note inconnue) → page vierge.
		c.JSON(http.StatusOK, gin.H{
			"block_id":    blockID,
			"page_n":      0,
			"total_notes": len(notes),
			"note_id":     nil,
		})
		return
	}

	// ═══ Position index : lecture seule (fallback sans identité) ═══
	// Position = index dans la liste ordonnée (triée par PageNumber).
	// L'identité est portée par note_id — jamais par le numéro de page.
	// notes[pageN] reste exact même si PageNumber a des trous/doublons hérités.
	pageN, err := strconv.Atoi(c.Query("page_n"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "page_n invalide"})
		return
	}
	if pageN >= 0 && pageN < len(notes) {
		n := notes[pageN]
		c.JSON(http.StatusOK, gin.H{
			"block_id":         blockID,
			"page_n":           pageN,
			"total_notes":      len(notes),
			"note_id":          n.ID,
			"page_number":      n.PageNumber,
			"title":            n.Title,
			"content":          n.Content,
			"source_file_type": n.SourceFileType,
			"capture":         capturePath(&n),
			"updated_date":    n.UpdatedDate.UnixMilli(),
		})
		return
	}

	// Position hors liste → page vierge.
	c.JSON(http.StatusOK, gin.H{
		"block_id":    blockID,
		"page_n":      pageN,
		"total_notes": len(notes),
		"note_id":     nil,
	})
}

// capturePath renvoie le média de capture d'une note (metadata.source_path) —
// "" si la page est vierge. La matrice rend sa matière à la fenêtre.
func capturePath(n *models.Note) string {
	if n == nil {
		return ""
	}
	if sp, ok := n.Metadata["source_path"].(string); ok {
		return sp
	}
	return ""
}

// findBlocLocation résout l'UUID d'un bloc vers (libraryID, etagereID).
// Scan des bibliothèques — acceptable pour la taille du Parnasse.
func (s *Server) findBlocLocation(blockID string) (string, string, bool) {
	libs, err := s.storage.ListLibraries()
	if err != nil {
		return "", "", false
	}
	for _, lib := range libs {
		etID, err := s.storage.FindEtagereForBloc(lib.ID, blockID)
		if err == nil {
			return lib.ID, etID, true
		}
	}
	return "", "", false
}
