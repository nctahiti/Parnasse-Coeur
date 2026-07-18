package api

import (
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/nicol/parnasse-backend/internal/models"
)

// ============================================================================
// ATTACHMENTS Endpoints - Multimédia
// Route pattern: /api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/notes/:note_id/attachments
// ============================================================================

func (s *Server) registerAttachmentRoutes() {
	base := "/api/libraries/:library_id/etageres/:etagere_id/blocs/:bloc_id/notes/:note_id/attachments"

	s.router.POST(base, s.uploadAttachment)
	s.router.GET(base, s.listAttachments)
	s.router.GET(base+"/:attachment_id", s.downloadAttachment)
	s.router.DELETE(base+"/:attachment_id", s.deleteAttachment)
}

func (s *Server) uploadAttachment(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	noteID := c.Param("note_id")

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		respondError(c, 400, "Missing file in request")
		return
	}
	defer file.Close()

	attachmentType := c.PostForm("type")
	if attachmentType == "" {
		attachmentType = "document"
	}

	validTypes := map[string]bool{
		"image": true, "audio": true, "document": true, "drawing": true, "video": true,
	}
	if !validTypes[attachmentType] {
		respondError(c, 400, fmt.Sprintf("Invalid attachment type: %s", attachmentType))
		return
	}

	attachment, err := s.storage.CreateAttachment(
		libraryID, etagereID, blocID, noteID,
		file,
		header.Filename,
		header.Header.Get("Content-Type"),
		attachmentType,
	)
	if err != nil {
		respondError(c, 500, fmt.Sprintf("Failed to upload attachment: %s", err.Error()))
		return
	}

	c.JSON(201, gin.H{
		"attachment": attachment,
		"url": fmt.Sprintf("/api/libraries/%s/etageres/%s/blocs/%s/notes/%s/attachments/%s",
			libraryID, etagereID, blocID, noteID, attachment.ID),
	})
}

func (s *Server) listAttachments(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	noteID := c.Param("note_id")

	attachments, err := s.storage.ListAttachments(libraryID, etagereID, blocID, noteID)
	if err != nil {
		respondError(c, 500, err.Error())
		return
	}

	c.JSON(200, gin.H{"count": len(attachments), "attachments": attachments})
}

func (s *Server) downloadAttachment(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	noteID := c.Param("note_id")
	attachmentID := c.Param("attachment_id")

	attachment, err := s.storage.GetAttachment(libraryID, etagereID, blocID, noteID, attachmentID)
	if err != nil {
		respondError(c, 404, "Attachment not found")
		return
	}

	file, err := s.storage.GetAttachmentFile(libraryID, etagereID, blocID, noteID, attachmentID)
	if err != nil {
		respondError(c, 500, "Failed to read attachment")
		return
	}
	defer file.Close()

	contentType := attachment.MimeType
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", fmt.Sprintf("inline; filename=\"%s\"", attachment.Filename))
	c.Header("Content-Length", fmt.Sprintf("%d", attachment.Size))
	io.Copy(c.Writer, file)
}

func (s *Server) deleteAttachment(c *gin.Context) {
	libraryID := c.Param("library_id")
	etagereID := c.Param("etagere_id")
	blocID := c.Param("bloc_id")
	noteID := c.Param("note_id")
	attachmentID := c.Param("attachment_id")

	err := s.storage.DeleteAttachment(libraryID, etagereID, blocID, noteID, attachmentID)
	if err != nil {
		respondError(c, 500, err.Error())
		return
	}

	c.JSON(204, nil)
}

// Supprime l'avertissement "unused import"
var _ = http.StatusOK
var _ = models.Attachment{}
