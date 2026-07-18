// Package iris — Tokenizer geometrique pour strokes cursive.
//
// Deux modes :
//
// V1 (rateau spatial)  : lignes verticales a pas fixe. Mesure le VECTEUR
//   (direction, norme) de la cursive a l'intersection.
//   17 bits : dx(8) dy(8) PD(1)
//   Mesure en 0 si le trait est vertical (parallele a la ligne de scan).
//
// V2 (boite a musique) : lignes de reference horizontales (portee).
//   Emission d'un token a chaque franchissement d'une ligne Y.
//   Ordre d'apparition = ordre des x croissants.
//   17 bits : dx(5) dy(5) strokecount(3) pointcount(4)
//   Mesure la POSITION, pas le vecteur. Si on mesurait le vecteur,
//   dy domine et dx→0 → infini. La position est parfaitement definie.
//
// Les deux partagent le meme noyau d'interpolation Catmull-Rom : la seule
// difference est le declencheur d'emission du token et ce qu'il encode.
package iris

import (
	"fmt"
	"math"
)

// ── Types ────────────────────────────────────────────────────────────────

// VStarToken represente un token du fichier VStar (copie minimaliste).
// Necessaire pour l'absolutisation sans dependre du package vstar.
type VStarToken struct {
	Dx, Dy int16
	P      uint8
	Ps     uint8 // 1 = PENDOWN, 0 = PENUP
	Sr     uint8 // stroke index
	Pr     uint8 // point index
}

const (
	PS_PENUP   = 0
	PS_PENDOWN = 1
	PS_END     = 3
	PS_GROUP_SEP = 4
)

// Pt2D est un point 2D avec pression et statut stylo.
type Pt2D struct {
	X, Y      float64
	Pressure  float64 // 0..1 normalise
	PenDown   bool
	StrokeIdx int
	PointIdx  int
}

// IrisToken est un token 17 bits apres quantification.
// Contient des champs prets pour Miroir.
type IrisToken struct {
	// V1 : vecteur directionnel
	DXNorm int // 0..255 (signe compense)
	DYNorm int // 0..255

	// V2 : position structurelle
	DXRel   int // 0..31
	DYRel   int // 0..31
	StkPos  int // 0..7 (position dans le stroke)
	PtPos   int // 0..15 (position dans le point)

	// Communs
	PenDown   bool
	Pressure  float64 // modulateur continu de l'embedding
	AbsX      float64 // position absolue pour reference
	AbsY      float64
	StrokeIdx int
	PointIdx  int

	// Metriques
	Curvature float64 // courbure locale (kappa)
	Mode      string  // "v1" ou "v2"
}

// ── Absolutisation des points ────────────────────────────────────────────

// AbsolutisePoints convertit une sequence de tokens VStar en points 2D absolus.
func AbsolutisePoints(tokens []VStarToken) []Pt2D {
	pts := make([]Pt2D, 0, len(tokens))
	x, y := 0.0, 0.0
	strokeIdx := 0
	pointIdx := 0

	for _, t := range tokens {
		if t.Ps == PS_PENDOWN {
			strokeIdx++
			pointIdx = 0
		}
		if t.Ps == PS_END || t.Ps == PS_GROUP_SEP {
			continue
		}

		x += float64(t.Dx)
		y += float64(t.Dy)

		p := Pt2D{
			X:         x,
			Y:         y,
			Pressure:  float64(t.P) / 255.0,
			PenDown:   t.Ps == PS_PENDOWN || t.Ps == PS_PENUP,
			StrokeIdx: strokeIdx,
			PointIdx:  pointIdx,
		}
		pts = append(pts, p)
		pointIdx++
	}
	return pts
}

// ── Catmull-Rom ──────────────────────────────────────────────────────────

// evalCatmullRom evalue la spline CR aux parametres P0-P3 et t ∈ [0,1].
// Retourne (x, y, dx, dy) ou (dx, dy) est la tangente normalisee.
func evalCatmullRom(p0, p1, p2, p3 Pt2D, t float64) (x, y, tx, ty float64) {
	t2 := t * t
	t3 := t2 * t

	// Matrice CR standard
	x = 0.5 * ((2*p1.X) +
		(-p0.X+p2.X)*t +
		(2*p0.X-5*p1.X+4*p2.X-p3.X)*t2 +
		(-p0.X+3*p1.X-3*p2.X+p3.X)*t3)
	y = 0.5 * ((2*p1.Y) +
		(-p0.Y+p2.Y)*t +
		(2*p0.Y-5*p1.Y+4*p2.Y-p3.Y)*t2 +
		(-p0.Y+3*p1.Y-3*p2.Y+p3.Y)*t3)

	// Tangente = derivee premiere
	tx = 0.5 * ((-p0.X+p2.X) +
		2*(2*p0.X-5*p1.X+4*p2.X-p3.X)*t +
		3*(-p0.X+3*p1.X-3*p2.X+p3.X)*t2)
	ty = 0.5 * ((-p0.Y+p2.Y) +
		2*(2*p0.Y-5*p1.Y+4*p2.Y-p3.Y)*t +
		3*(-p0.Y+3*p1.Y-3*p2.Y+p3.Y)*t2)

	// Normaliser la tangente
	norm := math.Sqrt(tx*tx + ty*ty)
	if norm > 1e-10 {
		tx /= norm
		ty /= norm
	}
	return
}

// evalCRX est la composante x de Catmull-Rom (pour trouver la racine).
func evalCRX(p0, p1, p2, p3 Pt2D, t float64) float64 {
	t2 := t * t
	t3 := t2 * t
	return 0.5 * ((2*p1.X) +
		(-p0.X+p2.X)*t +
		(2*p0.X-5*p1.X+4*p2.X-p3.X)*t2 +
		(-p0.X+3*p1.X-3*p2.X+p3.X)*t3)
}

// evalCRY est la composante y de Catmull-Rom (pour trouver la racine).
func evalCRY(p0, p1, p2, p3 Pt2D, t float64) float64 {
	t2 := t * t
	t3 := t2 * t
	return 0.5 * ((2*p1.Y) +
		(-p0.Y+p2.Y)*t +
		(2*p0.Y-5*p1.Y+4*p2.Y-p3.Y)*t2 +
		(-p0.Y+3*p1.Y-3*p2.Y+p3.Y)*t3)
}

// findRootBisection trouve t ∈ [0,1] ou f(t) = target sur le segment [p1, p2].
// Utilise la bissection (robuste, converge lineairement).
func findRootBisection(p0, p1, p2, p3 Pt2D, target float64, useX bool, eps float64) (float64, bool) {
	// Verifier que la cible est dans la plage
	var f0, f1 float64
	if useX {
		f0 = evalCRX(p0, p1, p2, p3, 0)
		f1 = evalCRX(p0, p1, p2, p3, 1)
	} else {
		f0 = evalCRY(p0, p1, p2, p3, 0)
		f1 = evalCRY(p0, p1, p2, p3, 1)
	}

	// Si la cible est en dehors de l'enveloppe du segment, pas d'intersection
	if (target < math.Min(f0, f1) || target > math.Max(f0, f1)) &&
		math.Abs(target-f0) > eps && math.Abs(target-f1) > eps {
		return 0, false
	}

	lo, hi := 0.0, 1.0
	flo := f0 - target
	fhi := f1 - target
	_ = fhi

	for i := 0; i < 50; i++ {
		mid := (lo + hi) / 2
		var fmid float64
		if useX {
			fmid = evalCRX(p0, p1, p2, p3, mid) - target
		} else {
			fmid = evalCRY(p0, p1, p2, p3, mid) - target
		}

		if math.Abs(fmid) < eps {
			return mid, true
		}

		if flo*fmid < 0 {
			hi = mid
		} else {
			lo = mid
			flo = fmid
		}
	}
	return (lo + hi) / 2, true
}

// ── Fenetre glissante de 8 points ──────────────────────────────────────

// iterSegments parcourt les points par paquets de 4 pour Catmull-Rom.
// Chaque iteration appelle f(p0,p1,p2,p3, segIdx) pour le segment entre p1 et p2.
func iterSegments(pts []Pt2D, f func(p0, p1, p2, p3 Pt2D, segIdx int)) {
	if len(pts) < 4 {
		return
	}
	for i := 0; i <= len(pts)-4; i++ {
		f(pts[i], pts[i+1], pts[i+2], pts[i+3], i)
	}
	// Dernier segment (repeat last point for P3)
	if len(pts) >= 3 {
		last := pts[len(pts)-1]
		f(pts[len(pts)-3], pts[len(pts)-2], pts[len(pts)-1], last, len(pts)-3)
	}
}

// ── Quantification 17 bits ─────────────────────────────────────────────

// Quantifie un float64 dans [-1, 1] vers n bits (0..2^n-1).
func quantSigned(val float64, bits int) int {
	clamp := math.Max(-1.0, math.Min(1.0, val))
	levels := 1 << bits
	return int(math.Round((clamp + 1.0) / 2.0 * float64(levels-1)))
}

// Quantifie un float64 dans [0, 1] vers n bits (0..2^n-1).
func quantUnsigned(val float64, bits int) int {
	clamp := math.Max(0.0, math.Min(1.0, val))
	levels := 1 << bits
	return int(math.Round(clamp * float64(levels-1)))
}

// ── Debug helpers ──────────────────────────────────────────────────────

// DumpTokens affiche les tokens iris sur stdout.
func DumpTokens(tokens []IrisToken) {
	fmt.Printf("tokens: %d\n", len(tokens))
	fmt.Printf("mode  dx:dy PD  P(embed)  (x, y)     curvat  stk:pt\n")
	fmt.Printf("----  ---- --  --------  ----------  ------  ------\n")
	for i, tok := range tokens {
		penDown := 0
		if tok.PenDown {
			penDown = 1
		}
		fmt.Printf("[%3d] %s %3d:%3d %d  %8.4f  (%6.0f,%6.0f) %7.4f %d:%d\n",
			i, tok.Mode, tok.DXNorm, tok.DYNorm, penDown,
			tok.Pressure, tok.AbsX, tok.AbsY, tok.Curvature,
			tok.StrokeIdx, tok.PointIdx)
	}
}
