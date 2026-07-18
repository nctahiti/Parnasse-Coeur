package models

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

// SingulariteHttpTranscriber — implémentation réelle de Transcriber.
//
// Appelle le service Python La Singularité (EasyOCR CPU) via HTTP.
// Le service tourne sur Linux (192.168.1.22:7701) pendant le développement.
// URL configurable via SINGULARITE_URL ou paramètre au constructeur.
//
// Pipeline :
//   Transcribe(noteID, source)
//     ↓  lire JPEG depuis source.RasterPath (disque local)
//     ↓  base64 encode
//     ↓  POST {url}/transcribe_b64
//     ↓  { text, confidence, lines, duration_ms }
//     ↓  InkTranscription

type SingulariteHttpTranscriber struct {
	BaseURL    string
	HTTPClient *http.Client
}

func NewSingulariteTranscriber(baseURL string) *SingulariteHttpTranscriber {
	if baseURL == "" {
		baseURL = os.Getenv("SINGULARITE_URL")
	}
	if baseURL == "" {
		baseURL = "http://192.168.1.22:7701"
	}
	return &SingulariteHttpTranscriber{
		BaseURL: baseURL,
		HTTPClient: &http.Client{
			Timeout: 90 * time.Second,
		},
	}
}

func (t *SingulariteHttpTranscriber) IsAvailable() bool {
	resp, err := t.HTTPClient.Get(t.BaseURL + "/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return false
	}
	var body struct {
		Ready bool `json:"ready"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return body.Ready
}

func (t *SingulariteHttpTranscriber) Transcribe(noteID string, source InkSource) (*InkTranscription, error) {
	// Lire le JPEG depuis le disque (chemin stocké dans InkSource.RasterPath)
	if source.RasterPath == "" {
		return nil, fmt.Errorf("pas de chemin raster pour la note %s", noteID)
	}

	imgBytes, err := os.ReadFile(source.RasterPath)
	if err != nil {
		return nil, fmt.Errorf("lecture JPEG %s : %w", source.RasterPath, err)
	}

	// Encodage base64 inline (pas d'import encoding/base64 — on utilise json)
	reqBody, _ := json.Marshal(map[string]string{
		"image_b64": base64.StdEncoding.EncodeToString(imgBytes),
		"note_id":   noteID,
	})

	resp, err := t.HTTPClient.Post(
		t.BaseURL+"/transcribe_b64",
		"application/json",
		bytes.NewReader(reqBody),
	)
	if err != nil {
		return nil, fmt.Errorf("appel La Singularité : %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("La Singularité HTTP %d : %s", resp.StatusCode, string(body))
	}

	var result struct {
		Text       string  `json:"text"`
		Confidence float64 `json:"confidence"`
		DurationMs int     `json:"duration_ms"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse réponse Singularité : %w", err)
	}

	return &InkTranscription{
		Text:       result.Text,
		Confidence: result.Confidence,
		Source:     "singularite-easyocr",
	}, nil
}


