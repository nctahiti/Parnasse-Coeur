package models

import (
	"time"
)

// ============================================================================
// Attachments Models - Multimédia (images, audio, documents, dessins)
// ============================================================================

// Attachment représente un fichier attaché à une note
type Attachment struct {
	ID        string    `json:"id"`
	NoteID    string    `json:"note_id"`
	Type      string    `json:"type"` // "image", "audio", "document", "drawing", "video"
	Filename  string    `json:"filename"`
	MimeType  string    `json:"mime_type"`
	Size      int64     `json:"size"`
	URL       string    `json:"url"` // Chemin d'accès relatif
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Metadata  map[string]interface{} `json:"metadata"` // ex: duration pour audio, dimensions pour image
}

// AttachmentMetadata stocke les info de fichier dans JSON
type AttachmentMetadata struct {
	ID        string                 `json:"id"`
	NoteID    string                 `json:"note_id"`
	Type      string                 `json:"type"`
	Filename  string                 `json:"filename"`
	MimeType  string                 `json:"mime_type"`
	Size      int64                  `json:"size"`
	URL       string                 `json:"url"`
	CreatedAt time.Time              `json:"created_at"`
	UpdatedAt time.Time              `json:"updated_at"`
	Metadata  map[string]interface{} `json:"metadata"`
}

// DrawingData représente les données d'un dessin manuscrit
type DrawingData struct {
	ID          string          `json:"id"`
	AttachmentID string          `json:"attachment_id"`
	Strokes     [][]Point       `json:"strokes"` // Chaque stroke est une liste de points
	Width       int             `json:"width"`
	Height      int             `json:"height"`
	StrokeColor string          `json:"stroke_color"` // Hex format #RRGGBB
	StrokeWidth float64         `json:"stroke_width"`
	CreatedAt   time.Time       `json:"created_at"`
}

// Point représente un point dans un dessin
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	P float64 `json:"p"` // Pression (0.0 à 1.0) pour stylus
	T int64   `json:"t"` // Timestamp en millisecondes
}

// AudioMetadata stocke les données audio
type AudioMetadata struct {
	Duration     int    `json:"duration"` // En secondes
	SampleRate   int    `json:"sample_rate"` // Hz
	Channels     int    `json:"channels"` // 1=mono, 2=stereo
	Bitrate      int    `json:"bitrate"` // kbps
}

// ImageMetadata stocke les données image
type ImageMetadata struct {
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	ColorSpace  string `json:"color_space"` // "RGB", "RGBA", etc.
	DPI         int    `json:"dpi"`
	Orientation int    `json:"orientation"` // EXIF orientation
}
