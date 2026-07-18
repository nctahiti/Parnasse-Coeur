// irisaugment — Augmente les données VStar bigrammes par transformation géométrique
// des coordonnées brutes, puis ré-tokenise via Iris V2.
//
// Usage :
//   irisaugment --dir <vstar_dir> --out <augmented.jsonl> --multiply 20
//
// Transformations appliquées (aléatoires pour chaque copie) :
//   Affine : rotation ±5°, échelle ±15%, cisaillement ±0.05
//   Élastique : vague sinusoïdale verticale (A₁+A₂, fréquence superposée)
//   Bruit gaussien : ±1.5px
//   Jitter stroke : ±3px par stroke

package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nicol/parnasse-backend/internal/iris"
	"github.com/nicol/parnasse-backend/internal/vstar"
)

var bigramRe = regexp.MustCompile(`vstar_([a-z]{2,3})_`)

type Sample struct {
	Bigram    string `json:"bigram"`
	V1Len     int    `json:"v1_len"`
	V2Len     int    `json:"v2_len"`
	Strokes   int    `json:"strokes"`
	File      string `json:"file"`
	V1Tokens  []int  `json:"v1_tokens,omitempty"`
	V2Tokens  []int  `json:"v2_tokens,omitempty"`
	Augmented bool   `json:"augmented,omitempty"`
	AugParam  string `json:"aug_param,omitempty"`
}

// AugmentationParams définit une transformation
type AugmentationParams struct {
	RotationDeg  float64
	Scale        float64
	ShearX       float64
	NoiseStd     float64
	StrokeJitter float64
	WaveAmp1     float64 // amplitude vague 1 (px)
	WaveLen1     float64 // longueur d'onde vague 1 (px)
	WavePhase1   float64 // phase vague 1
	WaveAmp2     float64 // amplitude vague 2 (superposée)
	WaveLen2     float64
	WavePhase2   float64
	Seed         int64
}

func randomAugmentation(rng *rand.Rand) AugmentationParams {
	return AugmentationParams{
		RotationDeg:  (rng.Float64()*2 - 1) * 5.0,      // ±5°
		Scale:        1.0 + (rng.Float64()*2-1)*0.15,   // ±15%
		ShearX:       (rng.Float64()*2 - 1) * 0.05,     // ±0.05
		NoiseStd:     1.5,
		StrokeJitter: 3.0,
		WaveAmp1:     rng.Float64() * 3.0,               // 0-3px
		WaveLen1:     50.0 + rng.Float64()*150.0,        // 50-200px
		WavePhase1:   rng.Float64() * 2.0 * math.Pi,     // 0-2π
		WaveAmp2:     rng.Float64() * 1.5,               // 0-1.5px
		WaveLen2:     30.0 + rng.Float64()*70.0,         // 30-100px
		WavePhase2:   rng.Float64() * 2.0 * math.Pi,
		Seed:         rng.Int63(),
	}
}

// elasticWave applique la déformation sinusoïdale (vague de densité verticale)
// y' = y + A₁·sin(2π·x/λ₁ + φ₁) + A₂·sin(2π·x/λ₂ + φ₂)
func elasticWave(pts []iris.Pt2D, amp1, len1, phase1, amp2, len2, phase2 float64) {
	for i := range pts {
		wave1 := amp1 * math.Sin(2.0*math.Pi*pts[i].X/len1+phase1)
		wave2 := amp2 * math.Sin(2.0*math.Pi*pts[i].X/len2+phase2)
		pts[i].Y += wave1 + wave2
	}
}

func applyAugmentation(pts []iris.Pt2D, params AugmentationParams) []iris.Pt2D {
	rng := rand.New(rand.NewSource(params.Seed))

	// Calculer le centroïde
	cx, cy := 0.0, 0.0
	for _, p := range pts {
		cx += p.X
		cy += p.Y
	}
	n := float64(len(pts))
	cx /= n
	cy /= n

	// Matrice affine 2D : rotation * shear * scale
	cosA := math.Cos(params.RotationDeg * math.Pi / 180.0)
	sinA := math.Sin(params.RotationDeg * math.Pi / 180.0)
	s := params.Scale
	sh := params.ShearX

	a := cosA * s
	b := (-sinA*s + cosA*s*sh)
	c := sinA * s
	d := cosA * s

	strokeOffsets := make(map[int][2]float64)
	result := make([]iris.Pt2D, len(pts))

	for i, p := range pts {
		// 1. Transformation affine autour du centroïde
		dx := p.X - cx
		dy := p.Y - cy
		nx := dx*a + dy*b + cx
		ny := dx*c + dy*d + cy

		// 2. Déformation élastique (avant bruit, pour simuler le geste)
		wave1 := params.WaveAmp1 * math.Sin(2.0*math.Pi*nx/params.WaveLen1+params.WavePhase1)
		wave2 := params.WaveAmp2 * math.Sin(2.0*math.Pi*nx/params.WaveLen2+params.WavePhase2)
		ny += wave1 + wave2

		// 3. Bruit gaussien par point
		nx += rng.NormFloat64() * params.NoiseStd
		ny += rng.NormFloat64() * params.NoiseStd

		// 4. Décalage par stroke (jitter spatial)
		offset, ok := strokeOffsets[p.StrokeIdx]
		if !ok {
			offset = [2]float64{
				rng.NormFloat64() * params.StrokeJitter,
				rng.NormFloat64() * params.StrokeJitter,
			}
			strokeOffsets[p.StrokeIdx] = offset
		}
		nx += offset[0]
		ny += offset[1]

		// Clamp pour rester dans le domaine visé
		if nx < 0 {
			nx = 0
		}
		if ny < 0 {
			ny = 0
		}
		if nx > 20000 {
			nx = 20000
		}
		if ny > 20000 {
			ny = 20000
		}

		result[i] = iris.Pt2D{
			X:         nx,
			Y:         ny,
			Pressure:  p.Pressure,
			PenDown:   p.PenDown,
			StrokeIdx: p.StrokeIdx,
			PointIdx:  p.PointIdx,
		}
	}

	return result
}

func processFile(filePath string, augmentCount int, maxFiles int, rng *rand.Rand) ([]Sample, error) {
	var samples []Sample

	info, err := vstar.ParseFile(filePath)
	if err != nil {
		return nil, err
	}
	if info.NumTokens < 20 {
		return nil, nil
	}

	bigram := info.BigramPair
	if bigram == "" {
		return nil, nil
	}

	src := info.Tokens
	irisTokens := make([]iris.VStarToken, len(src))
	for j, t := range src {
		irisTokens[j] = iris.VStarToken{
			Dx: t.Dx, Dy: t.Dy, P: t.P, Ps: t.Ps,
			Sr: t.Sr, Pr: t.Pr,
		}
	}

	origPts := iris.AbsolutisePoints(irisTokens)

	// Sample original
	origV2 := iris.TokenizeV2(origPts, 8)
	v2Packed := make([]int, len(origV2))
	for j, t := range origV2 {
		v2Packed[j] = (t.DXRel << 12) | (t.DYRel << 7) | (t.StkPos << 4) | t.PtPos
	}
	origV1, _ := iris.TokenizeV1(origPts, 10)
	v1Packed := make([]int, len(origV1))
	for j, t := range origV1 {
		pd := 0
		if t.PenDown {
			pd = 1
		}
		v1Packed[j] = (int(t.DXNorm) << 9) | (int(t.DYNorm) << 1) | pd
	}

	baseName := filepath.Base(filePath)

	samples = append(samples, Sample{
		Bigram:   bigram,
		V1Len:    len(origV1),
		V2Len:    len(origV2),
		Strokes:  info.NumStrokes,
		File:     baseName,
		V1Tokens: v1Packed,
		V2Tokens: v2Packed,
	})

	// Samples augmentés
	for augIdx := 0; augIdx < augmentCount; augIdx++ {
		params := randomAugmentation(rng)
		augPts := applyAugmentation(origPts, params)

		augV2 := iris.TokenizeV2(augPts, 8)
		if len(augV2) < 4 {
			continue
		}

		av2Packed := make([]int, len(augV2))
		for j, t := range augV2 {
			av2Packed[j] = (t.DXRel << 12) | (t.DYRel << 7) | (t.StkPos << 4) | t.PtPos
		}

		augV1, _ := iris.TokenizeV1(augPts, 10)
		av1Packed := make([]int, len(augV1))
		for j, t := range augV1 {
			pd := 0
			if t.PenDown {
				pd = 1
			}
			av1Packed[j] = (int(t.DXNorm) << 9) | (int(t.DYNorm) << 1) | pd
		}

		samples = append(samples, Sample{
			Bigram:    bigram,
			V1Len:     len(augV1),
			V2Len:     len(augV2),
			Strokes:   info.NumStrokes,
			File:      fmt.Sprintf("%s.aug%02d", baseName, augIdx),
			V1Tokens:  av1Packed,
			V2Tokens:  av2Packed,
			Augmented: true,
			AugParam:  fmt.Sprintf("rot=%.1f,scl=%.3f,shr=%.3f,wv1=%.1f/%.0f,wv2=%.1f/%.0f", params.RotationDeg, params.Scale, params.ShearX, params.WaveAmp1, params.WaveLen1, params.WaveAmp2, params.WaveLen2),
		})
	}

	return samples, nil
}

func main() {
	dir := flag.String("dir", "", "répertoire des fichiers VStar")
	out := flag.String("out", "iris_augmented.jsonl", "fichier de sortie")
	multiply := flag.Int("multiply", 20, "nombre d'augmentations par fichier")
	maxFiles := flag.Int("max", 5000, "nombre max de fichiers")
	flag.Parse()

	if *dir == "" {
		fmt.Fprintf(os.Stderr, "Usage: irisaugment --dir <vstar_dir> --out <augmented.jsonl> --multiply 20\n")
		os.Exit(1)
	}

	start := time.Now()
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))

	entries, err := os.ReadDir(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Erreur: %v\n", err)
		os.Exit(1)
	}

	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		base := e.Name()
		if !strings.HasPrefix(base, "vstar_") {
			continue
		}
		if !strings.HasSuffix(base, ".vstar") && !strings.HasSuffix(base, ".vst") {
			continue
		}
		files = append(files, filepath.Join(*dir, base))
	}

	if len(files) > *maxFiles {
		files = files[:*maxFiles]
	}

	fmt.Fprintf(os.Stderr, "Fichiers bigrammes: %d, augmentation: %d×, total attendu: ~%d\n",
		len(files), *multiply, len(files)*(*multiply+1))

	outFile, err := os.Create(*out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Erreur création: %v\n", err)
		os.Exit(1)
	}
	defer outFile.Close()
	writer := bufio.NewWriter(outFile)

	totalSamples := 0
	totalTiny := 0
	errors := 0
	classCounts := make(map[string]int)

	for fi, filePath := range files {
		samples, err := processFile(filePath, *multiply, *maxFiles, rng)
		if err != nil {
			errors++
			continue
		}
		if len(samples) == 0 {
			totalTiny++
			continue
		}

		for _, s := range samples {
			data, _ := json.Marshal(s)
			writer.Write(data)
			writer.Write([]byte("\n"))
			classCounts[s.Bigram]++
			totalSamples++
		}

		if (fi+1)%100 == 0 {
			fmt.Fprintf(os.Stderr, "  Progression: %d/%d fichiers (samples: %d, errs: %d)\n",
				fi+1, len(files), totalSamples, errors)
		}
	}

	writer.Flush()

	minC, maxC := totalSamples, 0
	for _, c := range classCounts {
		if c < minC {
			minC = c
		}
		if c > maxC {
			maxC = c
		}
	}

	fmt.Fprintf(os.Stderr, "\n=== Résultats ===\n")
	fmt.Fprintf(os.Stderr, "Fichiers: %d, Samples: %d, Classes: %d\n", len(files), totalSamples, len(classCounts))
	fmt.Fprintf(os.Stderr, "Erreurs: %d, Trop petits: %d\n", errors, totalTiny)
	fmt.Fprintf(os.Stderr, "Durée: %v\n", time.Since(start))
	fmt.Fprintf(os.Stderr, "Fichier: %s\n", *out)
	fmt.Fprintf(os.Stderr, "Samples/classe: min=%d, max=%d, moy=%.1f\n",
		minC, maxC, float64(totalSamples)/float64(len(classCounts)))
}
