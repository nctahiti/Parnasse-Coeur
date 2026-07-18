// vstar_integrity — Vérifie l'intégrité des coordonnées VStar
// et segmente les phrases en mots pour l'entraînement multi-bigramme.
//
// Usage:
//   vstar_integrity <fichier.vstar> [--txt transcription.txt]
//   vstar_integrity <dossier> [--txt-dir <dossier.txt>]
//
// Checks:
//   1. Distance entre dernier point d'un stroke et premier du suivant
//   2. Détection des sauts spatiaux (gaps entre mots)
//   3. Segmentation par mot avec correspondance transcription

package main

import (

	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nicol/parnasse-backend/internal/iris"
	"github.com/nicol/parnasse-backend/internal/vstar"
)

// Point absolu dans un stroke
type AbsPoint struct {
	X, Y   float64
	Stroke int
	Seq    int
}

// Segment représente une portion continue d'écriture
type Segment struct {
	StrokeStart int     `json:"stroke_start"`
	StrokeEnd   int     `json:"stroke_end"`
	Points      int     `json:"points"`
	GapPrev     float64 `json:"gap_prev"` // distance au segment précédent
	XMin, XMax  float64 `json:"-"`
	YMin, YMax  float64 `json:"-"`
}

func main() {
	txtPath := flag.String("txt", "", "transcription .txt associee")
	txtDir := flag.String("txt-dir", "", "dossier contenant les .txt transcriptions")
	segments := flag.Bool("segments", false, "afficher la segmentation en mots")
	threshold := flag.Float64("gap-threshold", 30.0, "seuil de gap entre mots (px)")
	flag.Parse()

	if flag.NArg() < 1 {
		fmt.Fprintf(os.Stderr, "Usage: vstar_integrity <fichier|dossier> [options]\n")
		os.Exit(1)
	}

	path := flag.Arg(0)
	fi, err := os.Stat(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Erreur: %v\n", err)
		os.Exit(1)
	}

	if fi.IsDir() {
		// Mode dossier : scanner tous les .vstar
		processDir(path, *txtDir, *segments, *threshold)
	} else {
		processFile(path, *txtPath, *segments, *threshold)
	}
}

func processDir(dir string, txtDir string, showSegments bool, threshold float64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Erreur dossier: %v\n", err)
		os.Exit(1)
	}

	var totalOverlaps int
	var totalFiles int
	var maxGap float64
	var minGap float64 = 1e9
	var allGaps []float64

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".vstar") {
			continue
		}
		if strings.Count(filepath.Base(e.Name()), "_") >= 2 {
			// Fichier bigramme simple (pas de phrase)
			continue
		}

		path := filepath.Join(dir, e.Name())
		txtPath := ""
		if txtDir != "" {
			base := strings.TrimSuffix(e.Name(), ".vstar")
			txtCandidate := filepath.Join(txtDir, base+".txt")
			if _, err := os.Stat(txtCandidate); err == nil {
				txtPath = txtCandidate
			}
		}

		result := analyzeFile(path, txtPath, showSegments, threshold)
		if result != nil {
			totalFiles++
			totalOverlaps += result.Overlaps
			if result.MaxGap > maxGap {
				maxGap = result.MaxGap
			}
			if result.MinGap < minGap && result.MinGap > 0 {
				minGap = result.MinGap
			}
			allGaps = append(allGaps, result.InterStrokeGaps...)

			if showSegments && len(result.WordSegments) > 0 {
				fmt.Printf("\n%s [%s]:\n", e.Name(), result.Transcription)
				for i, seg := range result.WordSegments {
					fmt.Printf("  Segment %d: strokes %d-%d, %d pts, gap_prev=%.1fpx\n",
						i, seg.StrokeStart, seg.StrokeEnd, seg.Points, seg.GapPrev)
				}
			}
		}
	}

	// Stats
	fmt.Printf("\n=== RAPPORT INTEGRITE ===\n")
	fmt.Printf("Fichiers analyses: %d\n", totalFiles)
	fmt.Printf("Chevauchements (distance=0): %d\n", totalOverlaps)

	if len(allGaps) > 0 {
		sort.Float64s(allGaps)
		var sum float64
		for _, g := range allGaps {
			sum += g
		}
		mean := sum / float64(len(allGaps))

		fmt.Printf("\nDistribution des gaps inter-strokes:\n")
		fmt.Printf("  Min: %.1f px\n", minGap)
		fmt.Printf("  Max: %.1f px\n", maxGap)
		fmt.Printf("  Moy: %.1f px\n", mean)
		fmt.Printf("  Median: %.1f px\n", allGaps[len(allGaps)/2])

		// Distribution
		buckets := []struct{ name string; max float64 }{
			{"0-10px", 10}, {"10-30px", 30}, {"30-100px", 100},
			{"100-300px", 300}, {"300-1000px", 1000}, {"1000+px", 1e9},
		}
		fmt.Printf("\n  Buckets:\n")
		bi := 0
		for _, b := range buckets {
			count := 0
			for bi < len(allGaps) && allGaps[bi] <= b.max {
				count++
				bi++
			}
			fmt.Printf("    %s: %d (%.1f%%)\n", b.name, count,
				float64(count)/float64(len(allGaps))*100)
		}
	}
}

func processFile(path string, txtPath string, showSegments bool, threshold float64) {
	result := analyzeFile(path, txtPath, showSegments, threshold)
	if result == nil {
		return
	}

	fmt.Printf("\n=== ANALYSE: %s ===\n", filepath.Base(path))
	fmt.Printf("Strokes: %d, Points: %d\n", result.NumStrokes, result.NumPoints)
	fmt.Printf("Chevauchements (gap=0): %d\n", result.Overlaps)
	fmt.Printf("Gaps inter-strokes: min=%.1f max=%.1f moy=%.1f\n",
		result.MinGap, result.MaxGap, result.MeanGap)
	fmt.Printf("Transcription: %s\n", result.Transcription)
	fmt.Printf("Segments (gap>%.0fpx): %d\n", threshold, len(result.WordSegments))

	if showSegments && len(result.WordSegments) > 0 {
		fmt.Println("\nSegmentation en mots:")
		for i, seg := range result.WordSegments {
			width := seg.XMax - seg.XMin
			height := seg.YMax - seg.YMin
			fmt.Printf("  Segment %d: strokes %d-%d, %d pts, gap_prev=%.1fpx, boite=(%.0f,%.0f,%.0f,%.0f [%dx%d])\n",
				i, seg.StrokeStart, seg.StrokeEnd, seg.Points,
				seg.GapPrev, seg.XMin, seg.YMin, seg.XMax, seg.YMax,
				int(width), int(height))
		}
	}

	// Analyse détaillée des transitions
	fmt.Println("\nTransitions entre strokes:")
	for _, t := range result.Transitions {
		desc := fmt.Sprintf("Stroke %d->%d dist=%.1fpx S%d_last=(%.0f,%.0f) S%d_first=(%.0f,%.0f)",
			t.From, t.To, t.Distance,
			t.From, t.LastX, t.LastY,
			t.To, t.FirstX, t.FirstY)
			fmt.Printf("  %s\n", desc)
	}
}

// ── Analyseur ──────────────────────────────────────────────────────────

type Transition struct {
	From, To    int
	Distance    float64
	LastX, LastY float64
	FirstX, FirstY float64
}

type AnalysisResult struct {
	Path            string
	Transcription   string
	NumStrokes      int
	NumPoints       int
	Overlaps        int
	MinGap, MaxGap  float64
	MeanGap         float64
	InterStrokeGaps []float64
	Transitions     []Transition
	WordSegments    []Segment
}

func analyzeFile(path, txtPath string, showSegments bool, threshold float64) *AnalysisResult {
	info, err := vstar.ParseFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Erreur parse %s: %v\n", path, err)
		return nil
	}

	// Lire la transcription si fournie
	transcription := info.BigramPair
	if txtPath != "" {
		data, err := os.ReadFile(txtPath)
		if err == nil {
			transcription = strings.TrimSpace(string(data))
		}
	}

	srcTokens := info.Tokens
	irisTokens := make([]iris.VStarToken, len(srcTokens))
	for i, t := range srcTokens {
		irisTokens[i] = iris.VStarToken{
			Dx: t.Dx, Dy: t.Dy, P: t.P, Ps: t.Ps,
			Sr: t.Sr, Pr: t.Pr,
		}
	}

	// Absolutiser et regrouper par stroke
	points := iris.AbsolutisePoints(irisTokens)

	// Regrouper par stroke en detectant les changements de StrokeIdx
	// Dans Pt2D, StrokeIdx est incremente a chaque PS_PENDOWN
	// Les tokens Pendown marquent le debut d'un nouveau stroke
	var strokes [][]AbsPoint
	var curStroke []AbsPoint
	currentStrokeIdx := -1

	for _, p := range points {
		if p.StrokeIdx != currentStrokeIdx {
			// Nouveau stroke commence
			if len(curStroke) > 0 {
				strokes = append(strokes, curStroke)
			}
			curStroke = make([]AbsPoint, 0)
			currentStrokeIdx = p.StrokeIdx
		}
		// Ne garder que les points qui ne sont pas des markers pendown
		// PenDown=true pour PENDOWN(1) et PENUP(0). Un PENDOWN a x,y fixes.
		// Un marker PENDOWN a exactement le meme StrokeIdx que les points suivants,
		// mais on le detecte: c'est le premier point du stroke.
		if len(curStroke) == 0 && p.X == 0 && p.Y == 0 {
			// Premier token du stroke = PENDOWN marker, coordonnees (0,0), on le saute
			continue
		}
		curStroke = append(curStroke, AbsPoint{
			X: p.X, Y: p.Y,
			Stroke: currentStrokeIdx,
			Seq:    len(curStroke),
		})
	}
	if len(curStroke) > 0 {
		strokes = append(strokes, curStroke)
	}

	result := &AnalysisResult{
		Path:          path,
		Transcription: transcription,
		NumStrokes:    len(strokes),
		NumPoints:     info.NumTokens,
		InterStrokeGaps: make([]float64, 0),
		Transitions:   make([]Transition, 0),
		WordSegments:  make([]Segment, 0),
	}
	result.MinGap = 1e9

	// Analyser les transitions entre strokes
	for i := 0; i < len(strokes)-1; i++ {
		s0 := strokes[i]
		s1 := strokes[i+1]
		if len(s0) == 0 || len(s1) == 0 {
			continue
		}

		last := s0[len(s0)-1]
		first := s1[0]

		dx := last.X - first.X
		dy := last.Y - first.Y
		dist := math.Sqrt(dx*dx + dy*dy)

		result.InterStrokeGaps = append(result.InterStrokeGaps, dist)
		result.Transitions = append(result.Transitions, Transition{
			From:    i, To: i + 1,
			Distance: dist,
			LastX:   last.X, LastY: last.Y,
			FirstX:  first.X, FirstY: first.Y,
		})

		if dist < result.MinGap {
			result.MinGap = dist
		}
		if dist > result.MaxGap {
			result.MaxGap = dist
		}
		if dist == 0 {
			result.Overlaps++
		}
	}

	// Stats
	if len(result.InterStrokeGaps) > 0 {
		var sum float64
		for _, g := range result.InterStrokeGaps {
			sum += g
		}
		result.MeanGap = sum / float64(len(result.InterStrokeGaps))
	}

	// Segmentation en mots basée sur les gaps
	if len(strokes) > 0 {
		var curSeg Segment
		curSeg.StrokeStart = 0
		curSeg.XMin = 1e9
		curSeg.YMin = 1e9
		curSeg.XMax = -1e9
		curSeg.YMax = -1e9

		for i := 0; i < len(strokes); i++ {
			for _, pt := range strokes[i] {
				if pt.X < curSeg.XMin {
					curSeg.XMin = pt.X
				}
				if pt.X > curSeg.XMax {
					curSeg.XMax = pt.X
				}
				if pt.Y < curSeg.YMin {
					curSeg.YMin = pt.Y
				}
				if pt.Y > curSeg.YMax {
					curSeg.YMax = pt.Y
				}
			}
			curSeg.Points += len(strokes[i])

			// Voir si on doit couper après ce stroke
			if i < len(strokes)-1 {
				nextGap := result.InterStrokeGaps[i]
				if nextGap > threshold {
					curSeg.StrokeEnd = i
					curSeg.GapPrev = nextGap
					result.WordSegments = append(result.WordSegments, curSeg)

					// Nouveau segment
					curSeg = Segment{
						StrokeStart: i + 1,
						XMin: 1e9, YMin: 1e9,
						XMax: -1e9, YMax: -1e9,
					}
				}
			}
		}
		// Dernier segment
		curSeg.StrokeEnd = len(strokes) - 1
		result.WordSegments = append(result.WordSegments, curSeg)

		// Recalculer gap_prev pour chaque segment (sauf le premier)
		for i := 1; i < len(result.WordSegments); i++ {
			prevSeg := result.WordSegments[i-1]
			curSeg := &result.WordSegments[i]
			if prevSeg.StrokeEnd < len(strokes)-1 {
				// Le gap est celui entre le dernier stroke du segment précédent
				// et le premier stroke du segment actuel
				gapIdx := prevSeg.StrokeEnd
				if gapIdx < len(result.InterStrokeGaps) {
					curSeg.GapPrev = result.InterStrokeGaps[gapIdx]
				}
			}
		}
	}

	return result
}
