package embedworker

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Downloader — les bobines de fil de Pénélope.
//
// Chaque modèle ONNX est une bobine. Pénélope ne peut tisser
// qu'avec ce qu'on lui donne. Le Downloader va chercher les fils
// les plus fins aux quatre coins du monde (HuggingFace)
// et les range dans le coffre (cache local).
//
// SHA256 check : un fil endommagé n'entre pas dans le métier à tisser.
// lui donne.
type Downloader struct {
	CacheDir  string        // dossier où stocker les .onnx (ex: models/)
	Client    *http.Client
	UserAgent string
}

// ModelRef pointe un modèle ONNX sur HuggingFace.
type ModelRef struct {
	Repo     string // "nomic-ai/nomic-embed-text-v1.5"
	File     string // "onnx/model.onnx" ou "model_Q4.onnx"
	Version  string // hash git ou tag "v1.5"
	SHA256   string // checksum attendu (optionnel)
	Filename string // nom local de cache
}

// PénélopeModels liste les modèles officiels de Pénélope.
var PénélopeModels = []ModelRef{
	{
		Repo:     "nomic-ai/nomic-embed-text-v1.5",
		File:     "onnx/model_quantized.onnx",
		Version:  "v1.5",
		SHA256:   "",
		Filename: "nomic-embed-text-v1.5.onnx",
	},
	{
		Repo:     "nomic-ai/nomic-embed-text-v2-moe",
		File:     "onnx/model.onnx",
		Version:  "v2-moe",
		SHA256:   "",
		Filename: "nomic-embed-text-v2-moe.onnx",
	},
}

// NewDownloader crée un téléchargeur avec cache dans dataDir/models/.
func NewDownloader(dataDir string) *Downloader {
	return &Downloader{
		CacheDir:  filepath.Join(dataDir, "models"),
		UserAgent: "ParnasseCoer/1.0",
		Client: &http.Client{
			Timeout: 5 * time.Minute,
			Transport: &http.Transport{
				ResponseHeaderTimeout: 30 * time.Second,
			},
		},
	}
}

// ModelPath retourne le chemin local du modèle, qu'il existe ou non.
func (d *Downloader) ModelPath(ref ModelRef) string {
	return filepath.Join(d.CacheDir, ref.Filename)
}

// IsCached vérifie si le modèle est déjà téléchargé.
func (d *Downloader) IsCached(ref ModelRef) (bool, error) {
	path := d.ModelPath(ref)
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	// Vérifier que le fichier n'est pas vide
	if info.Size() == 0 {
		os.Remove(path)
		return false, nil
	}

	// Vérifier SHA256 si demandé
	if ref.SHA256 != "" {
		ok, err := d.verifySHA256(path, ref.SHA256)
		if err != nil || !ok {
			os.Remove(path)
			return false, fmt.Errorf("SHA256 mismatch, removal: %w", err)
		}
	}

	return true, nil
}

// Download télécharge un modèle ONNX depuis HuggingFace.
// Retourne le chemin local.
//
// URL construite selon le pattern HF :
// https://huggingface.co/{repo}/resolve/{version}/{file}
func (d *Downloader) Download(ref ModelRef, progress func(downloaded, total int64)) (string, error) {
	// S'assurer que le dossier cache existe
	if err := os.MkdirAll(d.CacheDir, 0755); err != nil {
		return "", fmt.Errorf("création cache: %w", err)
	}

	localPath := d.ModelPath(ref)

	// Vérifier le cache
	if cached, _ := d.IsCached(ref); cached {
		log.Printf("[Downloader] Modèle en cache: %s", localPath)
		return localPath, nil
	}

	// Construire l'URL HF
	hfURL := fmt.Sprintf("https://huggingface.co/%s/resolve/%s/%s",
		ref.Repo, url.PathEscape(ref.Version), ref.File)

	log.Printf("[Downloader] Téléchargement: %s → %s", hfURL, localPath)

	tmpPath := localPath + ".tmp"
	out, err := os.Create(tmpPath)
	if err != nil {
		return "", fmt.Errorf("création fichier temporaire: %w", err)
	}
	defer out.Close()

	resp, err := d.Client.Get(hfURL)
	if err != nil {
		os.Remove(tmpPath)
		return "", fmt.Errorf("requête HTTP: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		os.Remove(tmpPath)
		return "", fmt.Errorf("HTTP %d pour %s", resp.StatusCode, hfURL)
	}

	total := resp.ContentLength
	var written int64

	buf := make([]byte, 64*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			wn, writeErr := out.Write(buf[:n])
			if writeErr != nil {
				os.Remove(tmpPath)
				return "", fmt.Errorf("écriture: %w", writeErr)
			}
			written += int64(wn)
			if progress != nil {
				progress(written, total)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			os.Remove(tmpPath)
			return "", fmt.Errorf("lecture HTTP: %w", readErr)
		}
	}

	out.Close() // explicite avant rename

	// Vérifier SHA256 si attendu
	if ref.SHA256 != "" {
		ok, err := d.verifySHA256(tmpPath, ref.SHA256)
		if err != nil || !ok {
			os.Remove(tmpPath)
			return "", fmt.Errorf("SHA256 échoué après téléchargement")
		}
	}

	// Renommer (atomique sur même filesystem)
	if err := os.Rename(tmpPath, localPath); err != nil {
		os.Remove(tmpPath)
		return "", fmt.Errorf("rename: %w", err)
	}

	log.Printf("[Downloader] Modèle téléchargé: %s (%d octets)", localPath, written)
	return localPath, nil
}

// ListCached retourne les modèles présents dans le cache.
func (d *Downloader) ListCached() ([]string, error) {
	entries, err := os.ReadDir(d.CacheDir)
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}

	var models []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".onnx") {
			models = append(models, e.Name())
		}
	}
	return models, nil
}

// CacheSize retourne la taille totale du cache en octets.
func (d *Downloader) CacheSize() (int64, error) {
	entries, err := os.ReadDir(d.CacheDir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}

	var total int64
	for _, e := range entries {
		if !e.IsDir() {
			info, err := e.Info()
			if err == nil {
				total += info.Size()
			}
		}
	}
	return total, nil
}

// Clean supprime les modèles non utilisés (sauf ceux dans keep).
func (d *Downloader) Clean(keep []string) (removed int, err error) {
	entries, err := os.ReadDir(d.CacheDir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}

	keepSet := make(map[string]bool, len(keep))
	for _, k := range keep {
		keepSet[k] = true
	}

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if keepSet[e.Name()] {
			continue
		}
		if strings.HasSuffix(e.Name(), ".onnx") {
			p := filepath.Join(d.CacheDir, e.Name())
			if rmErr := os.Remove(p); rmErr == nil {
				removed++
				log.Printf("[Downloader] Nettoyé: %s", p)
			}
		}
	}
	return removed, nil
}

// ── helpers ──

func (d *Downloader) verifySHA256(path, expected string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}

	got := hex.EncodeToString(h.Sum(nil))
	expected = strings.ToLower(expected)
	return got == expected, nil
}
