package iris

import (
	"math"
	"sort"
)

// ── V1 : Rateau spatial ──────────────────────────────────────────────────
//
// Lignes de balayage verticales a pas fixe. A chaque ligne, on trouve
// l'intersection avec la cursive (Catmull-Rom), on mesure le vecteur
// tangent normalise, et on emet un token 17 bits.
//
// Token : dx(8) dy(8) PD(1) + pression modulateur continu.
//
// Caracteristique : si le trait est vertical (parallele a la ligne de scan),
// le vecteur mesure tend vers 0. C'est un capteur de direction, pas de position.

// TokenizeV1 produit une sequence de tokens Iris en mode rateau spatial.
//   pts : points absolus du stroke
//   stepX : pas de la ligne de balayage (en pixels)
//   Retourne : tokens + nombre de lignes de scan sans intersection
func TokenizeV1(pts []Pt2D, stepX float64) ([]IrisToken, int) {
	if len(pts) < 4 {
		return nil, 0
	}

	// Plage x
	minX, maxX := pts[0].X, pts[0].Y
	for _, p := range pts {
		if p.X < minX {
			minX = p.X
		}
		if p.X > maxX {
			maxX = p.X
		}
	}

	var tokens []IrisToken
	misses := 0

	// Balayer avec la ligne de scan
	xLine := math.Ceil(minX/stepX) * stepX
	for xLine <= maxX {

		// Chercher une intersection sur chaque segment
		found := false
		iterSegments(pts, func(p0, p1, p2, p3 Pt2D, segIdx int) {
			if found {
				return
			}
			t, ok := findRootBisection(p0, p1, p2, p3, xLine, true, 0.5)
			if !ok {
				return
			}

			// Evaluer la spline au point d'intersection
			_, y, tx, ty := evalCatmullRom(p0, p1, p2, p3, t)

			// Pression interpolee lineairement
			press := p1.Pressure + t*(p2.Pressure-p1.Pressure)

			// Courbure locale via derivee seconde
			// Simplifiee : difference des tangentes entre les deux moities
			_, _, tx1, ty1 := evalCatmullRom(p0, p1, p2, p3, math.Max(0, t-0.01))
			_, _, tx2, ty2 := evalCatmullRom(p0, p1, p2, p3, math.Min(1, t+0.01))
			curv := math.Sqrt((tx2-tx1)*(tx2-tx1)+(ty2-ty1)*(ty2-ty1)) / 0.02

			tok := IrisToken{
				DXNorm:    quantSigned(tx, 8),
				DYNorm:    quantSigned(ty, 8),
				PenDown:   p1.PenDown || p2.PenDown,
				Pressure:  press,
				AbsX:      xLine,
				AbsY:      y,
				Curvature: curv,
				Mode:      "v1",
			}
			tokens = append(tokens, tok)
			found = true
		})

		if !found {
			misses++
		}
		xLine += stepX
	}

	return tokens, misses
}

// ── V2 : Boite a musique ─────────────────────────────────────────────────
//
// Lignes de reference horizontales (portee musicale). Quand la cursive
// franchit une ligne, on emet un token. L'ordre d'emission = l'ordre
// des x croissants des points d'intersection.
//
// Token : dx_rel(5) dy_rel(5) stk_pos(3) pt_pos(4) = 17 bits
//
// Caracteristique : contrairement a V1, on mesure la POSITION d'intersection,
// pas le vecteur. Le vecteur ici tend vers l'infini (si on le mesurait).
// L'information est dans l'ordre et la hauteur des franchissements.

// TokenizeV2 produit une sequence de tokens Iris en mode boite a musique.
//   pts : points absolus du stroke
//   numLines : nombre de lignes de reference (portees)
//   Retourne : tokens tries par x croissant
func TokenizeV2(pts []Pt2D, numLines int) []IrisToken {
	if len(pts) < 4 || numLines < 2 {
		return nil
	}

	// Plage y pour definir les lignes de reference
	minY, maxY := pts[0].Y, pts[0].Y
	for _, p := range pts {
		if p.Y < minY {
			minY = p.Y
		}
		if p.Y > maxY {
			maxY = p.Y
		}
	}
	yRange := maxY - minY
	if yRange < 1 {
		yRange = 1
	}

	type crossing struct {
		x         float64
		y         float64
		lineIdx   int
		press     float64
		curv      float64
		strokeIdx int
		pointIdx  int
	}

	var crossings []crossing

	// Pour chaque segment, trouver les intersections avec chaque ligne Y
	iterSegments(pts, func(p0, p1, p2, p3 Pt2D, segIdx int) {
		for li := 0; li < numLines; li++ {
			yRef := minY + float64(li)*yRange/float64(numLines-1)

			t, ok := findRootBisection(p0, p1, p2, p3, yRef, false, 0.5)
			if !ok {
				continue
			}

			x, _, _, _ := evalCatmullRom(p0, p1, p2, p3, t)
			press := p1.Pressure + t*(p2.Pressure-p1.Pressure)

			// Courbure
			_, _, tx1, ty1 := evalCatmullRom(p0, p1, p2, p3, math.Max(0, t-0.01))
			_, _, tx2, ty2 := evalCatmullRom(p0, p1, p2, p3, math.Min(1, t+0.01))
			curv := math.Sqrt((tx2-tx1)*(tx2-tx1)+(ty2-ty1)*(ty2-ty1)) / 0.02

			crossings = append(crossings, crossing{
				x:         x,
				y:         yRef,
				lineIdx:   li,
				press:     press,
				curv:      curv,
				strokeIdx: p1.StrokeIdx,
				pointIdx:  p1.PointIdx,
			})
		}
	})

	// Trier par x croissant = ordre du cylindre
	sort.Slice(crossings, func(i, j int) bool {
		return crossings[i].x < crossings[j].x
	})

	// Emettre les tokens
	var tokens []IrisToken
	for _, c := range crossings {
		// Calculer le dx_rel / dy_rel entre franchissements consecutifs
		dxRel, dyRel := 0, 0
		j := len(tokens)
		if j > 0 {
			prevX := tokens[j-1].AbsX
			prevLine := tokens[j-1].AbsY // stockee dans AbsY pour V2
			dxRel = quantUnsigned((c.x-prevX)/200.0, 5)
			dyRel = quantUnsigned(c.y/float64(100), 5)
			_ = prevLine
		}

		tok := IrisToken{
			DXRel:     dxRel,
			DYRel:     dyRel,
			StkPos:    quantUnsigned(float64(c.strokeIdx)/10, 3),
			PtPos:     quantUnsigned(float64(c.pointIdx)/20, 4),
			PenDown:   true,
			Pressure:  c.press,
			AbsX:      c.x,
			AbsY:      c.y,
			Curvature: c.curv,
			StrokeIdx: c.strokeIdx,
			PointIdx:  c.pointIdx,
			Mode:      "v2",
		}
		tokens = append(tokens, tok)
	}

	return tokens
}
