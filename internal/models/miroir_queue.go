package models

import "time"

// ============================================================================
// Miroir Queue — sessions en attente de réclamation par Flutter
//
// Le Miroir APK poste des sessions SANS contexte (pas de library_id).
// Flutter lit la queue et réclame les sessions quand l'utilisateur
// est dans un contexte connu (library + bloc).
// ============================================================================

// RawInkSession est une session brute postée par Le Miroir (sans destination).
type RawInkSession struct {
	SessionID   string    `json:"session_id"`
	CreatedAt   time.Time `json:"created_at"`
	Origin      string    `json:"origin"`
	StrokeCount int       `json:"stroke_count"`
	MrrPath     string    `json:"mrr_path,omitempty"`
	RasterPath  string    `json:"raster_path,omitempty"`

	// Transcription pré-calculée côté Android (optionnel)
	Transcription *InkTranscription `json:"transcription,omitempty"`

	// Strokes bruts (points) — pour affichage Flutter avant transcription
	// Format : liste de traits, chaque trait = liste de points
	StrokesJSON string `json:"strokes_json,omitempty"`
}

// InkQueue est la file d'attente persistante.
type InkQueue struct {
	Sessions []RawInkSession `json:"sessions"`
}

// InkClaimRequest est le corps de POST /api/miroir/claim.
// Flutter fournit le contexte et réclame tout ou partie de la queue.
type InkClaimRequest struct {
	LibraryID  string   `json:"library_id" binding:"required"`
	BlocID     string   `json:"bloc_id,omitempty"` // vide → Bureau.__tas__
	SessionIDs []string `json:"session_ids"`        // vide → tout réclamer
}
