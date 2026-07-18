// Package vstar — Parseur du format V* (miroir-vstar) pour le scanner RAG.
//
// Format binaire :
//   [HEADER_JSON: jusqu'à 4 Ko | \n---\n]
//   [token 0 : 11 ou 13 octets]
//   [token 1 : ...]
//
// v0.4 (11 B/token) : dx(short) dy(short) dt(short) p(byte) az(byte) i(byte) ps(byte) h(byte)
// v0.5 (13 B/token) : v0.4 + sr(byte) pr(byte)
//
// Usage :
//   info, err := vstar.ParseFile("path/to/file.vstar")
//   fmt.Println(info.Version, info.NumTokens, info.NumStrokes, info.BigramPair)

package vstar

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ── Types ────────────────────────────────────────────────────────────────

// VStarInfo résume le contenu d'un fichier VStar pour indexation.
type VStarInfo struct {
	Path       string  `json:"path"`
	FileName   string  `json:"file_name"`
	Version    string  `json:"version"`
	Dimensions []string `json:"dimensions"`
	Device     string  `json:"device"`
	CreatedAt  string  `json:"created_at"`
	FileSize   int64   `json:"file_size"`

	// Métadonnées extraites
	BigramPair string `json:"bigram_pair"`

	// Statistiques
	NumTokens    int   `json:"num_tokens"`
	NumStrokes   int   `json:"num_strokes"`
	NumPoints    int   `json:"num_points"` // total points (hors pendown token)
	BytesPerToken int  `json:"bytes_per_token"`

	// Tokens (optionnel, chargé seulement sur demande)
	Tokens []VStarToken `json:"tokens,omitempty"`
}

// VStarToken représente un token V* parsé.
type VStarToken struct {
	Dx int16 `json:"dx"`
	Dy int16 `json:"dy"`
	Dt int16 `json:"dt"`
	P  uint8 `json:"p"`
	Az uint8 `json:"az"`
	I  uint8 `json:"i"`
	Ps uint8 `json:"ps"`
	H  int8  `json:"h"`
	Sr uint8 `json:"sr"` // v0.5 : index stroke, v0.4 : 255 (inconnu)
	Pr uint8 `json:"pr"` // v0.5 : index point, v0.4 : 255 (inconnu)

	// Post-traité pour v0.4
	SeqStroke uint8 `json:"seq_stroke"` // toujours rempli (compteur)
	SeqPoint  uint8 `json:"seq_point"`  // toujours rempli (compteur)
	SeqGroup  uint8 `json:"seq_group"`  // 0 si standalone ou groupe implicite
}

// Rapport d'intervention complet.
type VStarReport struct {
	TotalFiles     int                `json:"total_files"`
	V04Files       int                `json:"v0.4_files"`
	V05Files       int                `json:"v0.5_files"`
	TotalTokens    int64              `json:"total_tokens"`
	TotalStrokes   int64              `json:"total_strokes"`
	TotalPoints    int64              `json:"total_points"`
	BigramStats    map[string]int     `json:"bigram_stats"`     // bigram -> count
	VersionStats   map[string]int     `json:"version_stats"`    // device -> count
	CorruptedFiles []string           `json:"corrupted_files"`
	PerFile        []*VStarInfo       `json:"per_file,omitempty"`
	ScanDurationMs int64              `json:"scan_duration_ms"`
}

// ── Constantes ──────────────────────────────────────────────────────────

const (
	HEADER_MARKER   = "\n---\n"
	MAX_HEADER_BYTES = 4096
	SIZE_V04        = 11
	SIZE_V05        = 13
)

const (
	PS_PENUP   = 0
	PS_PENDOWN = 1
	PS_HOVER   = 2
	PS_END     = 3
	PS_GROUP_SEP = 4
)

// Regex pour extraire la paire bigramme du nom de fichier.
// Formats : vstar_aa_*.vstar, vstar_aaa_*.vstar
var bigramRegex = regexp.MustCompile(`vstar_([a-z]{2,3})_`)

// ── Fonctions principales ───────────────────────────────────────────────

// ParseFile parse un fichier VStar et retourne ses infos.
func ParseFile(path string) (*VStarInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("empty file")
	}

	content := string(data)

	// Trouver le marqueur header/binaire
	markerIdx := strings.Index(content, HEADER_MARKER)
	if markerIdx < 0 {
		return nil, fmt.Errorf("header marker not found")
	}

	headerJSON := content[:markerIdx]
	binaryStart := markerIdx + len(HEADER_MARKER)

	var header struct {
		Format     string   `json:"format"`
		Version    string   `json:"version"`
		Dimensions []string `json:"dimensions"`
		Device     string   `json:"device"`
		Resolution string   `json:"resolution"`
		CreatedAt  string   `json:"created_at"`
	}
	if err := json.Unmarshal([]byte(headerJSON), &header); err != nil {
		return nil, fmt.Errorf("header JSON: %w", err)
	}

	if header.Format != "miroir-vstar" {
		return nil, fmt.Errorf("unknown format: %s", header.Format)
	}

	binaryBytes := data[binaryStart:]

	// Déterminer la version et la taille des tokens
	isV05 := strings.HasPrefix(header.Version, "0.5")
	tokenSize := SIZE_V04
	if isV05 {
		tokenSize = SIZE_V05
	}

	// Parser les tokens
	tokens, err := parseTokens(binaryBytes, tokenSize, isV05)
	if err != nil {
		return nil, fmt.Errorf("parse tokens: %w", err)
	}

	// Compter les strokes et points
	numStrokes := 0
	strokePoints := 0
	for _, t := range tokens {
		if t.Ps == PS_PENDOWN {
			numStrokes++
		}
		if t.Ps != PS_PENDOWN && t.Ps != PS_END && t.Ps != PS_GROUP_SEP {
			strokePoints++
		}
	}

	// Si v0.4, rétrocalculer seq_stroke et seq_point
	if !isV05 {
		computeSeqCounters(tokens)
	}

	// Extraire la paire bigramme du nom de fichier
	bigram := extractBigram(path)

	fi, _ := os.Stat(path)

	info := &VStarInfo{
		Path:          path,
		FileName:      filepath.Base(path),
		Version:       header.Version,
		Dimensions:    header.Dimensions,
		Device:        header.Device,
		CreatedAt:     header.CreatedAt,
		FileSize:      fi.Size(),
		BigramPair:    bigram,
		NumTokens:     len(tokens),
		NumStrokes:    numStrokes,
		NumPoints:     strokePoints,
		BytesPerToken: tokenSize,
		Tokens:        tokens,
	}

	return info, nil
}

// GenerateReport génère un rapport complet sur tous les fichiers .vstar
// trouvés dans les répertoires donnés.
func GenerateReport(dirs []string, perFile bool) (*VStarReport, error) {
	start := timeNow()
	report := &VStarReport{
		BigramStats:  make(map[string]int),
		VersionStats: make(map[string]int),
	}

	for _, dir := range dirs {
		err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return nil // skip inaccessible
			}
			if info.IsDir() {
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(path), ".vstar") && !strings.HasSuffix(strings.ToLower(path), ".vst") {
				return nil
			}
			if info.Size() < 20 {
				return nil // trop petit pour être valide
			}

			vsi, err := ParseFile(path)
			if err != nil {
				report.CorruptedFiles = append(report.CorruptedFiles, path+": "+err.Error())
				report.TotalFiles++
				return nil
			}

			report.TotalFiles++
			report.TotalTokens += int64(vsi.NumTokens)
			report.TotalStrokes += int64(vsi.NumStrokes)
			report.TotalPoints += int64(vsi.NumPoints)

			if vsi.BigramPair != "" {
				report.BigramStats[vsi.BigramPair]++
			}
			if vsi.Device != "" {
				report.VersionStats[vsi.Device]++
			}
			if strings.HasPrefix(vsi.Version, "0.5") {
				report.V05Files++
			} else {
				report.V04Files++
			}

			if perFile {
				// Ne pas garder les tokens en mémoire pour le rapport complet
				vsi.Tokens = nil
				report.PerFile = append(report.PerFile, vsi)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("walk %s: %w", dir, err)
		}
	}

	report.ScanDurationMs = timeSinceMs(start)
	return report, nil
}

// ToText génère un résumé textuel pour indexation RAG.
func (vsi *VStarInfo) ToText() string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("[Fichier V*: %s]\n", vsi.FileName))
	b.WriteString(fmt.Sprintf("[Version: %s]\n", vsi.Version))
	b.WriteString(fmt.Sprintf("[Dimensions: %s]\n", strings.Join(vsi.Dimensions, ", ")))
	b.WriteString(fmt.Sprintf("[Appareil: %s]\n", vsi.Device))
	b.WriteString(fmt.Sprintf("[Créé le: %s]\n", vsi.CreatedAt))
	b.WriteString(fmt.Sprintf("[Taille: %d octets]\n", vsi.FileSize))
	if vsi.BigramPair != "" {
		b.WriteString(fmt.Sprintf("[Bigramme: %s]\n", vsi.BigramPair))
	}
	b.WriteString(fmt.Sprintf("[Tokens: %d]\n", vsi.NumTokens))
	b.WriteString(fmt.Sprintf("[Strokes: %d]\n", vsi.NumStrokes))
	b.WriteString(fmt.Sprintf("[Points: %d]\n", vsi.NumPoints))
	b.WriteString(fmt.Sprintf("[Octets/token: %d]\n", vsi.BytesPerToken))
	return b.String()
}

// ── Interne ─────────────────────────────────────────────────────────────

// parseTokens lit les tokens depuis les bytes binaires.
func parseTokens(data []byte, tokenSize int, isV05 bool) ([]VStarToken, error) {
	var tokens []VStarToken
	offset := 0

	for offset+tokenSize <= len(data) {
		// Lire les 8 premiers champs (communs v0.4 et v0.5)
		chunk := data[offset:]
		if len(chunk) < 8 {
			break
		}

		t := VStarToken{
			Dx: int16(binary.BigEndian.Uint16(chunk[0:2])),
			Dy: int16(binary.BigEndian.Uint16(chunk[2:4])),
			Dt: int16(binary.BigEndian.Uint16(chunk[4:6])),
			P:  chunk[6],
			Az: chunk[7],
		}

		if len(chunk) < 10 {
			break
		}
		t.I = chunk[8]
		t.Ps = chunk[9]

		if len(chunk) < 11 {
			break
		}
		t.H = int8(chunk[10])

		if isV05 && len(chunk) >= 13 {
			t.Sr = chunk[11]
			t.Pr = chunk[12]
		} else {
			t.Sr = 255
			t.Pr = 255
		}

		tokens = append(tokens, t)
		offset += tokenSize

		if t.Ps == PS_END {
			break
		}
	}

	return tokens, nil
}

// computeSeqCounters calcule seq_stroke et seq_point pour v0.4
// en parcourant les tokens et en comptant les PS_PENDOWN.
func computeSeqCounters(tokens []VStarToken) {
	strokeIdx := uint8(0)
	pointIdx := uint8(0)

	for i := range tokens {
		t := &tokens[i]
		if t.Ps == PS_PENDOWN {
			strokeIdx++
			pointIdx = 0
		} else if t.Ps == PS_PENUP || t.Ps == PS_HOVER {
			pointIdx++
		}
		// PS_END et PS_GROUP_SEP : laisser à 0

		// Convertir en 0-based
		t.SeqStroke = strokeIdx - 1 // premier stroke = 0
		t.SeqPoint = pointIdx

		// Reporter dans sr/pr pour normalisation
		if t.Sr == 255 {
			t.Sr = t.SeqStroke
			t.Pr = t.SeqPoint
		}
	}
}

// extractBigram extrait la paire bigramme du nom de fichier.
func extractBigram(path string) string {
	base := filepath.Base(path)
	matches := bigramRegex.FindStringSubmatch(base)
	if len(matches) >= 2 {
		return matches[1]
	}
	// Fallback : chercher un pattern "bigram:" dans le texte
	// (ne peut pas lire le fichier ici, donc juste le filename)
	return ""
}

// timeNow et timeSinceMs : wrappers pour testabilité.
var timeNow = func() int64 {
	return time.Now().UnixMilli()
}

func timeSinceMs(start int64) int64 {
	return time.Now().UnixMilli() - start
}

// IsBigramFile retourne true si le nom de fichier correspond à un bigramme.
func IsBigramFile(path string) bool {
	return bigramRegex.MatchString(filepath.Base(path))
}
