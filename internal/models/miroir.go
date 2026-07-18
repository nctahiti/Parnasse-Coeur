package models

import "time"

// ============================================================================
// Miroir — types pour les sessions d'encre verrouillées
//
// Ces types décrivent le pipeline :
//   Miroir (Kotlin) → Cœur Go → Singularité (Python) → texte → RAG
//
// Le Cœur ne stocke pas les octets bruts — seulement les adresses et
// les métadonnées. Les fichiers .mrr et les rasters JPEG restent dans
// le stockage privé Android (/data/data/dev.parnasse.inkservice/).
// ============================================================================

// InkNoteStatus représente l'état de transcription d'une note Miroir.
//
// Stocké dans Note.Metadata["ink_status"].
// Ce champ est invisible pour les notes classiques (nil / absent).
//
// Cycle :
//   pending_transcription → Singularité disponible → transcribed
//   pending_transcription → Singularité absente    → reste pending (note affichée quand même)
type InkNoteStatus string

const (
	// InkStatusPending : note créée depuis Miroir, texte pas encore extrait.
	// La note existe dans la hiérarchie, les vecteurs sont affichables dans BlockView.
	InkStatusPending InkNoteStatus = "pending_transcription"

	// InkStatusTranscribed : texte extrait par la Singularité, indexé dans le RAG.
	InkStatusTranscribed InkNoteStatus = "transcribed"
)

// InkSource décrit l'origine des données d'une session Miroir.
// Stocké dans Note.Metadata et dans l'Attachment associé.
type InkSource struct {
	// SessionID : identifiant de la session Miroir (timestamp ms côté Android)
	SessionID int64 `json:"session_id"`

	// MrrPath : chemin du fichier .mrr sur le stockage Android.
	// Adresse transmise par Miroir — le Cœur ne lit pas ce fichier directement.
	// La Singularité le lit pour la transcription.
	// Nullable : peut être vide si le fichier a été effacé après transfert.
	MrrPath string `json:"mrr_path,omitempty"`

	// RasterPath : chemin du JPEG rasterisé produit par MiroirRasterizer.
	// Utilisé par : BlockView (affichage), CorpusManager LoRA (paires d'entraînement).
	// Nullable : absent si la rasterisation n'a pas encore eu lieu.
	RasterPath string `json:"raster_path,omitempty"`

	// StrokeCount : nombre de traits dans la session.
	StrokeCount int `json:"stroke_count"`

	// Origin : contexte de création côté Miroir ("LOCKED_SCREEN", "PARNASSE_OWNER"...)
	Origin string `json:"origin"`

	// SessionCreatedAt : timestamp de création de la session (côté Android)
	SessionCreatedAt time.Time `json:"session_created_at"`
}

// InkSessionRequest est le corps de POST /api/miroir/session.
//
// Envoyé par Flutter après réception des sessions via MiroirSessionChannel.
// Flutter transmet les métadonnées — pas les octets bruts.
type InkSessionRequest struct {
	// LibraryID : bibliothèque de destination.
	// Requis. Si la bibliothèque n'existe pas : erreur 404.
	LibraryID string `json:"library_id" binding:"required"`

	// BlocID : bloc de destination.
	// OPTIONNEL — si absent ou vide, la note est placée dans Bureau.__tas__.
	// L'utilisateur peut la déplacer plus tard depuis les notes volantes.
	BlocID string `json:"bloc_id,omitempty"`

	// Sessions à créer. Une note est créée par session.
	// Ordonnée par le client : sessions[0] = plus récente (haut de pile).
	Sessions []InkSessionData `json:"sessions" binding:"required,min=1"`
}

// InkSessionData décrit une session individuelle dans la requête.
type InkSessionData struct {
	// SessionID : identifiant côté Android
	SessionID int64 `json:"session_id" binding:"required"`

	// CreatedAt : timestamp de création côté Android
	CreatedAt time.Time `json:"created_at" binding:"required"`

	// Origin : contexte ("LOCKED_SCREEN", "PARNASSE_OWNER"...)
	Origin string `json:"origin"`

	// StrokeCount : nombre de traits
	StrokeCount int `json:"stroke_count"`

	// MrrPath : chemin .mrr sur Android (adresse uniquement)
	MrrPath string `json:"mrr_path,omitempty"`

	// RasterPath : chemin JPEG rasterisé sur Android (adresse uniquement)
	RasterPath string `json:"raster_path,omitempty"`

	// Transcription : texte pré-extrait si PaddleLite a déjà tourné côté Android.
	// Si présent et confiance suffisante, le Cœur l'utilise directement
	// sans attendre la Singularité.
	Transcription *InkTranscription `json:"transcription,omitempty"`
}

// InkTranscription est le résultat OCR pré-calculé côté Android.
type InkTranscription struct {
	Text       string  `json:"text"`
	Confidence float64 `json:"confidence"`
	Source     string  `json:"source"` // "MIROIR_STROKE", "USER_CORRECTION"
}

// InkSessionResponse est la réponse de POST /api/miroir/session.
type InkSessionResponse struct {
	// Notes créées, dans le même ordre que les sessions reçues.
	Notes []InkNoteCreated `json:"notes"`

	// Résumé
	Created  int `json:"created"`
	Pending  int `json:"pending"`   // en attente de transcription Singularité
	Ready    int `json:"ready"`     // texte disponible immédiatement
}

// InkNoteCreated décrit une note créée depuis une session Miroir.
type InkNoteCreated struct {
	NoteID    string        `json:"note_id"`
	BlocID    string        `json:"bloc_id"`
	EtagereID string        `json:"etagere_id"`
	Status    InkNoteStatus `json:"ink_status"`
	Floating  bool          `json:"floating"` // true = placée dans Bureau.__tas__
}

// ============================================================================
// Transcriber — contrat ouvert vers la Singularité
//
// Aujourd'hui  : NoopTranscriber (retourne nil, déclenche rien)
// Assemblage   : SingulariteTranscriber (appel HTTP Python)
// Phase 4      : VectorTranscriber (HTR natif sur vecteurs)
//
// Le contrat ne change pas. Les handlers et le storage ne connaissent
// que cette interface.
// ============================================================================

// Transcriber orchestre la transcription d'une session d'encre.
type Transcriber interface {
	// Transcribe tente d'extraire le texte d'une note Miroir.
	//
	// [noteID]   identifiant de la note dans la hiérarchie Parnasse
	// [source]   adresses et métadonnées de la session Miroir
	// @return    texte extrait, confiance, erreur
	// @return    nil, _, nil = Singularité non disponible (note reste pending)
	Transcribe(noteID string, source InkSource) (*InkTranscription, error)

	// IsAvailable indique si la Singularité est joignable.
	// Appelé avant Transcribe pour décider du mode synchrone/différé.
	IsAvailable() bool
}

// NoopTranscriber est l'implémentation par défaut — Singularité pas encore assemblée.
// La note est créée avec status "pending_transcription".
// Quand la Singularité sera assemblée, substituer par SingulariteTranscriber.
type NoopTranscriber struct{}

func (n *NoopTranscriber) Transcribe(_ string, _ InkSource) (*InkTranscription, error) {
	return nil, nil // nil = non disponible, pas une erreur
}

func (n *NoopTranscriber) IsAvailable() bool { return false }
