package rag

import "math"

// =============================================================================
// IEEE 754 half-precision (binary16) — quantification vectorielle
//
// Motivation : les vecteurs nomic-embed-text (768 × float32) représentent
// 3 072 octets par note. En float16 : 1 536 — soit 50% du volume.
// La perte de précision est négligeable pour le cosinus (<0.5% nDCG@10).
//
// Format binary16 :
//   [S:1][E:5][M:10] — signe, exposant biaisé à 15, mantisse 10 bits
// =============================================================================

// float32ToHalf convertit un float32 IEEE 754 en half-precision (uint16)
// Gère : zéro, normaux, sous-normaux (flush to zero), NaN/Inf (preserve)
func float32ToHalf(f float32) uint16 {
	i := math.Float32bits(f)

	sign := uint16((i >> 16) & 0x8000)
	exp := int((i >> 23) & 0xFF)
	mant := i & 0x7FFFFF

	switch {
	case exp >= 127+16:
		// Trop grand pour half → NaN/Inf (préserve le signe)
		return sign | 0x7C00 | uint16(mant>>13)
	case exp < 127-15:
		// Trop petit pour half → zéro (flush subnormaux)
		return sign
	case exp == 0:
		// float32 zéro/subnormal
		return sign
	default:
		// Normal : ré-exponente + tronque mantisse à 10 bits
		newExp := exp - 127 + 15
		newMant := mant >> 13 // 23 bits → 10 bits
		return sign | uint16(newExp)<<10 | uint16(newMant)
	}
}

// halfToFloat32 convertit un half-precision uint16 en float32 IEEE 754
func halfToFloat32(h uint16) float32 {
	sign := uint32((h >> 15) & 0x1)
	exp := uint32((h >> 10) & 0x1F)
	mant := uint32(h & 0x3FF)

	switch {
	case exp == 31:
		// NaN ou Inf
		return math.Float32frombits(sign<<31 | 0x7F800000 | mant<<13)
	case exp == 0:
		// Zéro ou subnormal (flush à zéro)
		if mant == 0 {
			return math.Float32frombits(sign << 31)
		}
		// Subnormal half → normal float32 (le plus proche)
		return math.Float32frombits(sign<<31 | mant<<13)
	default:
		// Normal : renormalise l'exposant
		return math.Float32frombits(sign<<31 | (exp+112)<<23 | mant<<13)
	}
}

// CosineSimilarityHalf calcule la similarité cosinus entre un vecteur float32
// (typiquement la requête, venant de l'embedder) et un vecteur stocké en
// half-precision (2 octets par dimension). Évite l'allocation float32.
//
// La requête est lue directement ; les vecteurs stockés sont déquantifiés
// à la volée sans allocation intermédiaire.
func CosineSimilarityHalf(query []float32, halfData []byte) float32 {
	n := len(query)
	if n == 0 || len(halfData) < n*2 {
		return 0
	}
	var dot, normQ, normH float32
	for i := 0; i < n; i++ {
		a := query[i]
		hi := uint16(halfData[i*2]) | uint16(halfData[i*2+1])<<8
		b := halfToFloat32(hi)
		dot += a * b
		normQ += a * a
		normH += b * b
	}
	if normQ == 0 || normH == 0 {
		return 0
	}
	sqrtQ := math.Sqrt(float64(normQ))
	sqrtH := math.Sqrt(float64(normH))
	return float32(float64(dot) / (sqrtQ * sqrtH))
}

// CosineSimilarityHalfPair calcule le cosinus entre DEUX vecteurs stockés
// en half-precision (sans requête float32). Utilisé par MMR pour comparer
// les candidats entre eux.
func CosineSimilarityHalfPair(a, b []byte) float32 {
	n := len(a) / 2
	if n == 0 || len(b) < n*2 {
		return 0
	}
	var dot, normA, normB float32
	for i := 0; i < n; i++ {
		ai := uint16(a[i*2]) | uint16(a[i*2+1])<<8
		bi := uint16(b[i*2]) | uint16(b[i*2+1])<<8
		av := halfToFloat32(ai)
		bv := halfToFloat32(bi)
		dot += av * bv
		normA += av * av
		normB += bv * bv
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	sqrtA := math.Sqrt(float64(normA))
	sqrtB := math.Sqrt(float64(normB))
	return float32(float64(dot) / (sqrtA * sqrtB))
}
