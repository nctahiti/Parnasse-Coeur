// iristest — Test les tokenizers Iris V1 et V2 sur des fichiers VStar.
//
// Usage :
//   iristest <fichier.vstar> [--mode v1|v2|both] [--step 10] [--lines 12] [--csv]
//
// Exemples :
//   iristest data.vstar                     → V1 + V2
//   iristest data.vstar --mode v1 --step 8  → V1 only, pas 8px
//   iristest data.vstar --mode v2 --lines 8 → V2 only, 8 portees
//   iristest data.vstar --csv               → sortie CSV pour Python

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nicol/parnasse-backend/internal/iris"
	"github.com/nicol/parnasse-backend/internal/vstar"
)

func main() {
	step := flag.Float64("step", 10, "pas de balayage en pixels (V1)")
	lines := flag.Int("lines", 10, "nombre de lignes de reference (V2)")
	mode := flag.String("mode", "both", "v1, v2, or both")
	csv := flag.Bool("csv", false, "sortie CSV")
	flag.Parse()

	if flag.NArg() < 1 {
		fmt.Fprintf(os.Stderr, "Usage: iristest <fichier.vstar> [options]\n")
		os.Exit(1)
	}

	path := flag.Arg(0)

	// Parser avec le module vstar existant
	info, err := vstar.ParseFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Erreur parse VStar: %v\n", err)
		os.Exit(1)
	}

	fmt.Fprintf(os.Stderr, "Fichier: %s\n", info.FileName)
	fmt.Fprintf(os.Stderr, "Version: %s, Tokens: %d, Strokes: %d\n",
		info.Version, info.NumTokens, info.NumStrokes)
	fmt.Fprintf(os.Stderr, "---\n")

	// Convertir VStarToken -> iris.VStarToken
	srcTokens := info.Tokens
	irisTokens := make([]iris.VStarToken, len(srcTokens))
	for i, t := range srcTokens {
		irisTokens[i] = iris.VStarToken{
			Dx: t.Dx, Dy: t.Dy, P: t.P, Ps: t.Ps,
			Sr: t.Sr, Pr: t.Pr,
		}
	}

	// Absolutiser
	pts := iris.AbsolutisePoints(irisTokens)
	fmt.Fprintf(os.Stderr, "Points absolutises: %d\n", len(pts))
	fmt.Fprintf(os.Stderr, "Plage X: %.0f - %.0f\n", pts[0].X, pts[len(pts)-1].X)
	fmt.Fprintf(os.Stderr, "---\n")

	// V1
	if *mode == "both" || *mode == "v1" {
		v1Tokens, misses := iris.TokenizeV1(pts, *step)
		fmt.Fprintf(os.Stderr, "\n=== V1 (rateau spatial) ===\n")
		fmt.Fprintf(os.Stderr, "Tokens: %d, Lignes sans intersection: %d\n", len(v1Tokens), misses)
		if !*csv {
			iris.DumpTokens(v1Tokens)
		}
		outputTokens(v1Tokens, *csv, "v1", path)
	}

	// V2
	if *mode == "both" || *mode == "v2" {
		v2Tokens := iris.TokenizeV2(pts, *lines)
		fmt.Fprintf(os.Stderr, "\n=== V2 (boite a musique) ===\n")
		fmt.Fprintf(os.Stderr, "Tokens: %d, Lignes: %d\n", len(v2Tokens), *lines)
		if !*csv {
			iris.DumpTokens(v2Tokens)
		}
		outputTokens(v2Tokens, *csv, "v2", path)
	}
}

func outputTokens(tokens []iris.IrisToken, csv bool, mode string, srcPath string) {
	if csv || true {
		// Toujours ecrire le fichier JSON
		base := strings.TrimSuffix(filepath.Base(srcPath), ".vstar")
		outPath := filepath.Join(filepath.Dir(srcPath), fmt.Sprintf("%s_%s.json", base, mode))
		out := make([]tokenExport, len(tokens))
		for i, t := range tokens {
			out[i] = tokenExport{
				DX:        t.DXNorm,
				DY:        t.DYNorm,
				DXRel:     t.DXRel,
				DYRel:     t.DYRel,
				StkPos:    t.StkPos,
				PtPos:     t.PtPos,
				PenDown:   t.PenDown,
				Pressure:  t.Pressure,
				Curvature: t.Curvature,
				AbsX:      t.AbsX,
				AbsY:      t.AbsY,
				Mode:      t.Mode,
			}
		}
		data, _ := json.MarshalIndent(out, "", "  ")
		os.WriteFile(outPath, data, 0644)
		fmt.Fprintf(os.Stderr, " -> %s (%d tokens)\n", outPath, len(out))
	}
}

type tokenExport struct {
	DX        int     `json:"dx"`
	DY        int     `json:"dy"`
	DXRel     int     `json:"dx_rel"`
	DYRel     int     `json:"dy_rel"`
	StkPos    int     `json:"stk_pos"`
	PtPos     int     `json:"pt_pos"`
	PenDown   bool    `json:"pen_down"`
	Pressure  float64 `json:"pressure"`
	Curvature float64 `json:"curvature"`
	AbsX      float64 `json:"abs_x"`
	AbsY      float64 `json:"abs_y"`
	Mode      string  `json:"mode"`
}
