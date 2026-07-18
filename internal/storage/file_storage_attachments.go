package storage

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/nicol/parnasse-backend/internal/models"
)

// ============================================================================
// ATTACHMENTS - Stockage fichiers multimédia
// Chemin: libraries/libraryID/etageres/etagereID/blocID/noteID/attachments/type/
// ============================================================================

func (fs *FileStorage) noteAttachDir(libraryID, etagereID, blocID, noteID, attachType string) string {
	return filepath.Join(fs.blocDir(libraryID, etagereID, blocID), noteID, "attachments", attachType)
}

func (fs *FileStorage) attachmentsIndexPath(libraryID, etagereID, blocID, noteID string) string {
	return filepath.Join(fs.blocDir(libraryID, etagereID, blocID), noteID, ".attachments.json")
}

// CreateAttachment crée et sauvegarde un attachment
func (fs *FileStorage) CreateAttachment(
	libraryID, etagereID, blocID, noteID string,
	file io.Reader,
	filename, mimeType string,
	attachmentType string,
) (*models.Attachment, error) {
	id := uuid.New().String()

	attachDir := fs.noteAttachDir(libraryID, etagereID, blocID, noteID, attachmentType)
	os.MkdirAll(attachDir, 0755)

	ext := filepath.Ext(filename)
	destPath := filepath.Join(attachDir, id+ext)
	f, err := os.Create(destPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	size, err := io.Copy(f, file)
	if err != nil {
		return nil, err
	}

	attachment := models.Attachment{
		ID:        id,
		NoteID:    noteID,
		Type:      attachmentType,
		Filename:  filename,
		MimeType:  mimeType,
		Size:      size,
		URL:       filepath.Join(noteID, "attachments", attachmentType, id+ext),
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		Metadata:  make(map[string]interface{}),
	}

	return &attachment, fs.saveAttachmentMetadata(libraryID, etagereID, blocID, attachment)
}

func (fs *FileStorage) saveAttachmentMetadata(libraryID, etagereID, blocID string, att models.Attachment) error {
	indexPath := fs.attachmentsIndexPath(libraryID, etagereID, blocID, att.NoteID)
	os.MkdirAll(filepath.Dir(indexPath), 0755)

	var attachments []models.Attachment
	if data, err := os.ReadFile(indexPath); err == nil {
		json.Unmarshal(data, &attachments)
	}

	found := false
	for i, a := range attachments {
		if a.ID == att.ID {
			attachments[i] = att
			found = true
			break
		}
	}
	if !found {
		attachments = append(attachments, att)
	}

	data, _ := json.MarshalIndent(attachments, "", "  ")
	return os.WriteFile(indexPath, data, 0644)
}

// ListAttachments retourne tous les attachments d'une note
func (fs *FileStorage) ListAttachments(libraryID, etagereID, blocID, noteID string) ([]models.Attachment, error) {
	indexPath := fs.attachmentsIndexPath(libraryID, etagereID, blocID, noteID)
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return []models.Attachment{}, nil
	}

	var attachments []models.Attachment
	json.Unmarshal(data, &attachments)
	return attachments, nil
}

// GetAttachment récupère un attachment spécifique
func (fs *FileStorage) GetAttachment(libraryID, etagereID, blocID, noteID, attachmentID string) (models.Attachment, error) {
	attachments, err := fs.ListAttachments(libraryID, etagereID, blocID, noteID)
	if err != nil {
		return models.Attachment{}, err
	}

	for _, att := range attachments {
		if att.ID == attachmentID {
			return att, nil
		}
	}

	return models.Attachment{}, fmt.Errorf("attachment not found: %s", attachmentID)
}

// DeleteAttachment supprime un attachment (fichier + metadata)
func (fs *FileStorage) DeleteAttachment(libraryID, etagereID, blocID, noteID, attachmentID string) error {
	att, err := fs.GetAttachment(libraryID, etagereID, blocID, noteID, attachmentID)
	if err != nil {
		return err
	}

	filePath := filepath.Join(fs.blocDir(libraryID, etagereID, blocID), att.URL)
	os.Remove(filePath)

	attachments, _ := fs.ListAttachments(libraryID, etagereID, blocID, noteID)
	var filtered []models.Attachment
	for _, a := range attachments {
		if a.ID != attachmentID {
			filtered = append(filtered, a)
		}
	}

	indexPath := fs.attachmentsIndexPath(libraryID, etagereID, blocID, noteID)
	data, _ := json.MarshalIndent(filtered, "", "  ")
	return os.WriteFile(indexPath, data, 0644)
}

// GetAttachmentFile retourne le flux de fichier pour streaming
func (fs *FileStorage) GetAttachmentFile(libraryID, etagereID, blocID, noteID, attachmentID string) (*os.File, error) {
	att, err := fs.GetAttachment(libraryID, etagereID, blocID, noteID, attachmentID)
	if err != nil {
		return nil, err
	}

	filePath := filepath.Join(fs.blocDir(libraryID, etagereID, blocID), att.URL)
	return os.Open(filePath)
}

// SaveDrawingData sauvegarde les données de dessin
func (fs *FileStorage) SaveDrawingData(libraryID, etagereID, blocID, noteID, attachmentID string, drawing models.DrawingData) error {
	drawingPath := filepath.Join(fs.noteAttachDir(libraryID, etagereID, blocID, noteID, "drawing"), attachmentID+".json")
	os.MkdirAll(filepath.Dir(drawingPath), 0755)

	data, _ := json.MarshalIndent(drawing, "", "  ")
	return os.WriteFile(drawingPath, data, 0644)
}

// LoadDrawingData charge les données de dessin
func (fs *FileStorage) LoadDrawingData(libraryID, etagereID, blocID, noteID, attachmentID string) (models.DrawingData, error) {
	drawingPath := filepath.Join(fs.noteAttachDir(libraryID, etagereID, blocID, noteID, "drawing"), attachmentID+".json")
	data, err := os.ReadFile(drawingPath)
	if err != nil {
		return models.DrawingData{}, err
	}

	var drawing models.DrawingData
	json.Unmarshal(data, &drawing)
	return drawing, nil
}
