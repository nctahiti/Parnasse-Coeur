// irisbatch — Traite tous les fichiers VStar d'un répertoire avec Iris
// et produit un dataset JSON pour l'entraînement du transformeur.
//
// Usage :
//   irisbatch --dir <vstar_dir> --out <dataset.json> [--step 10] [--lines 8] [--max 500]
//
// Format de sortie (JSON lines) :
//   {"bigram":"aa","v1":[dx,dy,...],"v2":[dx_rel,dy_rel,stk,pt,...],"strokes":5,"tokens":142}

package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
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
	Bigram    string  `json:"bigram"`
	V1Len     int     `json:"v1_len"`
	V2Len     int     `json:"v2_len"`
	Strokes   int     `json:"strokes"`
	File      string  `json:"file"`
	V1Tokens  []int   `json:"v1_tokens,omitempty"`
	V2Tokens  []int   `json:"v2_tokens,omitempty"`
}

func main() {
	dir := flag.String("dir", "", "répertoire des fichiers VStar")
	out := flag.String("out", "iris_dataset.jsonl", "fichier de sortie")
	step := flag.Float64("step", 10, "pas de balayage V1 (pixels)")
	lines := flag.Int("lines", 8, "nombre de lignes de référence V2")
	maxFiles := flag.Int("max", 5000, "nombre max de fichiers à traiter")
	flag.Parse()

	if *dir == "" {
		fmt.Fprintf(os.Stderr, "Usage: irisbatch --dir <vstar_dir> --out <dataset.jsonl>\n")
		os.Exit(1)
	}

	start := time.Now()

	// Lister les fichiers VStar (tous les .vstar du répertoire, puis filtrer par bigramme)
	entries, err := os.ReadDir(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Erreur lecture répertoire: %v\n", err)
		os.Exit(1)
	}

	var vstarFiles []string
	var bigramFiles []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		base := e.Name()
		if !strings.HasSuffix(base, ".vstar") && !strings.HasSuffix(base, ".vst") {
			continue
		}
		vstarFiles = append(vstarFiles, filepath.Join(*dir, base))
		if bigramRe.MatchString(base) {
			bigramFiles = append(bigramFiles, filepath.Join(*dir, base))
		}
	}

	vstarFiles = bigramFiles

	if len(vstarFiles) > *maxFiles {
		vstarFiles = vstarFiles[:*maxFiles]
	}

	fmt.Fprintf(os.Stderr, "Fichiers VStar: %d, bigrammes: %d, traitement: %d\n",
		len(entries), len(bigramFiles), len(vstarFiles))

	outFile, err := os.Create(*out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Erreur création fichier sortie: %v\n", err)
		os.Exit(1)
	}
	defer outFile.Close()
	writer := bufio.NewWriter(outFile)

	bigramStats := make(map[string]int)
	processed := 0
	errors := 0
	v1Tokens := 0
	v2Tokens := 0

	for i, filePath := range vstarFiles {
		info, err := vstar.ParseFile(filePath)
		if err != nil {
			errors++
			continue
		}
		if info.NumTokens < 20 {
			continue // trop petit pour être utile
		}

		// Convertir en tokens iris
		src := info.Tokens
		irisTokens := make([]iris.VStarToken, len(src))
		for j, t := range src {
			irisTokens[j] = iris.VStarToken{
				Dx: t.Dx, Dy: t.Dy, P: t.P, Ps: t.Ps,
				Sr: t.Sr, Pr: t.Pr,
			}
		}

		pts := iris.AbsolutisePoints(irisTokens)

		// Tokenizer V1
		v1, _ := iris.TokenizeV1(pts, *step)
		// Tokenizer V2
		v2 := iris.TokenizeV2(pts, *lines)

		bigram := info.BigramPair
		if bigram == "" {
			bigram = "unknown"
		}

		// Packer les tokens V1 : (dx << 9) | (dy << 1) | (1 si pendown)
		v1Packed := make([]int, len(v1))
		for j, t := range v1 {
			pd := 0
			if t.PenDown {
				pd = 1
			}
			v1Packed[j] = (int(t.DXNorm) << 9) | (int(t.DYNorm) << 1) | pd
		}

		// Packer les tokens V2 : (dx_rel << 12) | (dy_rel << 7) | (stk << 4) | pt
		v2Packed := make([]int, len(v2))
		for j, t := range v2 {
			v2Packed[j] = (t.DXRel << 12) | (t.DYRel << 7) | (t.StkPos << 4) | t.PtPos
		}

		sample := Sample{
			Bigram:   bigram,
			V1Len:    len(v1),
			V2Len:    len(v2),
			Strokes:  info.NumStrokes,
			File:     info.FileName,
			V1Tokens: v1Packed,
			V2Tokens: v2Packed,
		}

		data, _ := json.Marshal(sample)
		writer.Write(data)
		writer.Write([]byte("\n"))

		bigramStats[bigram]++
		processed++
		v1Tokens += len(v1)
		v2Tokens += len(v2)

		if (i+1)%50 == 0 {
			fmt.Fprintf(os.Stderr, "  Progression: %d/%d (errs: %d)\n", i+1, len(vstarFiles), errors)
		}
	}

	writer.Flush()

	fmt.Fprintf(os.Stderr, "\n=== Résultats ===\n")
	fmt.Fprintf(os.Stderr, "Traités: %d, Erreurs: %d, Bigrammes: %d\n", processed, errors, len(bigramStats))
	fmt.Fprintf(os.Stderr, "Tokens V1 totaux: %d, moy: %.0f/sample\n", v1Tokens, float64(v1Tokens)/float64(processed))
	fmt.Fprintf(os.Stderr, "Tokens V2 totaux: %d, moy: %.0f/sample\n", v2Tokens, float64(v2Tokens)/float64(processed))
	fmt.Fprintf(os.Stderr, "Durée: %v\n", time.Since(start))
	fmt.Fprintf(os.Stderr, "Fichier: %s\n", *out)
	fmt.Fprintf(os.Stderr, "\nStats bigrammes:\n")
	for b, c := range bigramStats {
		fmt.Fprintf(os.Stderr, "  %s: %d\n", b, c)
	}
}
