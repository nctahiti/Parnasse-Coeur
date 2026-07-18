package rag

import (
	"strings"
)

// =============================================================================
// OPTICAL RAY TRACING — couche de modulation sémantique bilingue FR/EN
//
// Principe : les stopwords sont des lentilles optiques qui modulent le score
// cosine de nomic sans le remplacer.
//
//   score_final = score_base × coefficient_optique
//
// La langue est détectée depuis les lentilles elles-mêmes :
// les opérateurs fonctionnels sont des discriminants langue à haute précision.
// =============================================================================

const (
	opticsMaxWindow = 4    // fenêtre de voisinage en tokens
	opticsDeltaBase = 0.15 // amplitude maximale du coefficient
)

// --- Vocabulaires FR ---

var lensVocabularyFR = map[string]float32{
	// Amplificateurs
	"+":                +1.0,
	"plus":             +0.9,
	"avec":             +0.7,
	"surtout":          +0.9,
	"notamment":        +0.8,
	"particulièrement": +0.8,
	"davantage":        +0.7,
	"voire":            +0.6,
	// Dépréciateurs
	"-":       -1.0,
	"sans":    -1.0,
	"contre":  -0.8,
	"plutôt":  -0.6,
	"hormis":  -0.8,
	"malgré":  -0.5,
	"ni":      -0.7,
	// Correcteurs asymétriques
	"mais": -0.4,
}

var materialVocabularyFR = map[string]float32{
	// Transparents
	"le": 1.0, "la": 1.0, "les": 1.0,
	"un": 1.0, "une": 1.0, "des": 1.0, "du": 1.0,
	"en": 1.0, "à": 1.0, "au": 1.0,
	// Réfractants (précision/quantité)
	"de": 1.05, "d": 1.05,
	// Amplificateurs de négation
	"aucun": 2.0, "aucune": 2.0,
	"jamais": 1.8, "rien": 1.8,
	"nul": 1.9, "nulle": 1.9,
	"point": 1.7, // "point de contexte"
	"totalement": 1.3, "vraiment": 1.3, "absolument": 1.4,
	// Prismes inverseurs
	"peu": -0.7, "guère": -0.8,
	// Diffuseurs
	"peut-être": 0.4, "parfois": 0.5, "souvent": 0.7,
}

// --- Vocabulaires EN ---

var lensVocabularyEN = map[string]float32{
	// Amplificateurs
	"+":           +1.0,
	"with":        +0.7,
	"including":   +0.7,
	"especially":  +0.8,
	"particularly": +0.8,
	"notably":     +0.7,
	// Dépréciateurs
	"-":        -1.0,
	"without":  -1.0,
	"against":  -0.8,
	"rather":   -0.6,
	"except":   -0.8,
	"despite":  -0.5,
	"nor":      -0.7,
	// Correcteurs asymétriques
	"but":     -0.4,
	"however": -0.5,
	"yet":     -0.4,
}

var materialVocabularyEN = map[string]float32{
	// Transparents
	"the": 1.0, "a": 1.0, "an": 1.0,
	"in": 1.0, "at": 1.0, "to": 1.0,
	// Réfractants
	"of": 1.05, "for": 1.02,
	// Amplificateurs de négation
	"never":      1.8,
	"nothing":    1.8,
	"none":       1.9,
	"no":         1.9,
	"absolutely": 1.4,
	"totally":    1.3,
	"really":     1.3,
	// Prismes inverseurs
	"little":   -0.7,
	"hardly":   -0.8,
	"scarcely": -0.8,
	// Diffuseurs
	"maybe":     0.4,
	"sometimes": 0.5,
	"often":     0.7,
	"perhaps":   0.4,
}

// =============================================================================
// Détection de langue par les lentilles
// =============================================================================

// OpticsLanguage représente la langue détectée dans une query
type OpticsLanguage struct {
	Lang       string  // "fr" | "en" | "mixed" | "unknown"
	Confidence float32 // 0.0 à 1.0
	ScoreFR    float32
	ScoreEN    float32
}

// DetectOpticsLanguage détecte la langue d'une query depuis ses lentilles et matériaux.
// Les lentilles pèsent 1.0, les matériaux 0.5 (signal plus fort pour les opérateurs).
// Seuil ×1.5 pour éviter de trancher sur un signal trop faible.
func DetectOpticsLanguage(query string) OpticsLanguage {
	tokens := opticsTokenize(query)
	var scoreFR, scoreEN float32

	for _, tok := range tokens {
		if _, ok := lensVocabularyFR[tok]; ok {
			scoreFR += 1.0
		}
		if _, ok := lensVocabularyEN[tok]; ok {
			scoreEN += 1.0
		}
		if _, ok := materialVocabularyFR[tok]; ok {
			scoreFR += 0.5
		}
		if _, ok := materialVocabularyEN[tok]; ok {
			scoreEN += 0.5
		}
	}

	// +/- sont neutres (présents dans les deux) — on les retire du score
	for _, tok := range tokens {
		if tok == "+" || tok == "-" {
			scoreFR -= 1.0
			scoreEN -= 1.0
		}
	}
	if scoreFR < 0 {
		scoreFR = 0
	}
	if scoreEN < 0 {
		scoreEN = 0
	}

	total := scoreFR + scoreEN
	if total == 0 {
		return OpticsLanguage{Lang: "unknown", Confidence: 0}
	}

	if scoreFR > scoreEN*1.5 {
		return OpticsLanguage{"fr", scoreFR / total, scoreFR, scoreEN}
	}
	if scoreEN > scoreFR*1.5 {
		return OpticsLanguage{"en", scoreEN / total, scoreFR, scoreEN}
	}
	return OpticsLanguage{"mixed", 0.5, scoreFR, scoreEN}
}

// =============================================================================
// Tags inclusifs — opérateur +mot
//
// Syntaxe : +mot (préfixe collé ou précédé d'un espace)
// Exemple : "cancer +treatment" → treatment est un tag inclusif
//
// Deux modes via ApplyOpticsInclusive :
//   penalize=false (Run A) : boost si présent, neutre si absent
//   penalize=true  (Run B) : boost si présent, pénalité si absent
//
// Coefficient inclusif : valence forte (2.0 × delta) → coeff ≈ 1.30
// Pénalité d'absence    : valence modérée (1.0 × delta) → coeff ≈ 0.85
// =============================================================================

const (
	inclusiveValence = float32(2.0) // valence forte pour boost présence
	inclusivePenalty = float32(1.0) // valence modérée pour pénalité absence
)

// OpticsResult regroupe tous les signaux extraits d'une query.
type OpticsResult struct {
	Coeffs    map[string]float32 // coefficients ray-tracing classiques (par racine stemmée)
	Inclusive map[string]float32 // termes +mot : boost fort si présent dans le chunk
	Lang      OpticsLanguage
}

// ExtractQueryOpticsResult extrait tous les signaux d'une query : ray-tracing + tags inclusifs.
func ExtractQueryOpticsResult(query string) OpticsResult {
	coeffs, lang := extractOpticsCore(query)
	inclusive := extractInclusiveTags(query, lang.Lang)
	return OpticsResult{Coeffs: coeffs, Inclusive: inclusive, Lang: lang}
}

// extractInclusiveTags détecte les séquences `+mot` et retourne {racine → coefficient_boost}.
// Le `+` suivi d'un mot (avec ou sans espace) génère un tag inclusif fort.
func extractInclusiveTags(query, lang string) map[string]float32 {
	tokens := opticsTokenize(query)
	inclusive := make(map[string]float32)
	n := len(tokens)

	for i, tok := range tokens {
		if tok != "+" {
			continue
		}
		// Premier token non-lentille après le `+` dans la fenêtre immédiate
		for j := i + 1; j < n && j <= i+2; j++ {
			next := tokens[j]
			if next == "+" || next == "-" {
				break
			}
			if _, isLensEN := lensVocabularyEN[next]; isLensEN {
				break
			}
			if _, isLensFR := lensVocabularyFR[next]; isLensFR {
				break
			}
			root := stem(next, lang)
			inclusive[root] = float32(1.0) + opticsDeltaBase*inclusiveValence
			break
		}
	}
	return inclusive
}

// ApplyOpticsInclusive applique ray-tracing + tags inclusifs en un seul passage.
//
// Logique inclusive multiplicative :
//   - Pour chaque terme +mot présent dans le chunk : boost cumulatif (×coeff par terme)
//   - Run A (penalize=false) : si aucun terme présent → neutre (score inchangé)
//   - Run B (penalize=true)  : si aucun terme présent → pénalité
//
// Le boost est multiplicatif et sélectif : seuls les docs contenant PLUSIEURS
// termes inclusifs accumulent un boost fort — les docs avec un seul terme
// reçoivent un boost modéré, discriminant de l'ordre vectoriel de base.
func ApplyOpticsInclusive(baseScore float32, noteChunk string, res OpticsResult, penalize bool) float32 {
	// 1. Ray-tracing classique
	score := ApplyOptics(baseScore, noteChunk, res.Coeffs)
	if len(res.Inclusive) == 0 {
		return score
	}

	// 2. Tags inclusifs — boost cumulatif multiplicatif
	chunkTokens := opticsTokenizeSetStemmed(noteChunk, "mixed")
	cumulBoost := float32(1.0)
	anyPresent := false

	for root, boost := range res.Inclusive {
		_, present := chunkTokens[root]
		if present {
			// Boost cumulatif : chaque terme présent multiplie le coefficient
			// boost ≈ 1.30 par terme → 2 termes → ×1.30×1.30 = ×1.69
			cumulBoost *= boost
			anyPresent = true
		}
	}

	if anyPresent {
		// Borner le boost cumulatif à [1.0, 2.0]
		if cumulBoost > 2.0 {
			cumulBoost = 2.0
		}
		score = baseScore * cumulBoost
	} else if penalize {
		// Pénalité : aucun terme inclusif présent dans le chunk
		penalty := float32(1.0) - opticsDeltaBase*inclusivePenalty
		if penalty < 0.5 {
			penalty = 0.5
		}
		score *= penalty
	}
	return score
}

// =============================================================================
// Ray tracing principal
// =============================================================================

// ExtractQueryOptics analyse la query brute et retourne les coefficients optiques.
// La langue est détectée automatiquement depuis les lentilles présentes.
// À appeler AVANT le nettoyage des stopwords.
func ExtractQueryOptics(query string) map[string]float32 {
	coeffs, _ := ExtractQueryOpticsWithLang(query)
	return coeffs
}

func extractOpticsCore(query string) (map[string]float32, OpticsLanguage) {
	tokens := opticsTokenize(query)
	if len(tokens) == 0 {
		return nil, OpticsLanguage{Lang: "unknown"}
	}

	lang := DetectOpticsLanguage(query)
	lens, material := selectVocabularies(lang.Lang)

	// Tokens stemmés pour les cibles (pas les lentilles — elles sont exactes)
	stemmedTokens := stemTokens(tokens, lang.Lang)

	result := make(map[string]float32)

	for i, tok := range tokens {
		valence, isLens := lens[tok]
		if !isLens {
			continue
		}
		for j := 0; j < len(tokens); j++ {
			if j == i {
				continue
			}
			target := tokens[j]
			if _, isOtherLens := lens[target]; isOtherLens {
				continue
			}
			coeff, ok := rayTraceWith(tokens, i, j, valence, material)
			if !ok {
				continue
			}
			// Stocker sous la racine stemmée — ApplyOptics cherchera aussi par racine
			stemmedTarget := stemmedTokens[j]
			key := stemmedTarget
			if existing, has := result[key]; has {
				if opticsAbs32(coeff-1.0) > opticsAbs32(existing-1.0) {
					result[key] = coeff
				}
			} else {
				result[key] = coeff
			}
		}
	}

	return result, lang
}

// ExtractQueryOpticsWithLang retourne les coefficients ET la langue détectée.
// Utilisé par l'API pour exposer le signal de langue.
func ExtractQueryOpticsWithLang(query string) (map[string]float32, OpticsLanguage) {
	return extractOpticsCore(query)
}

// selectVocabularies retourne les vocabulaires lentille+matériau selon la langue.
// En mode "mixed" ou "unknown" : fusion des deux vocabulaires.
func selectVocabularies(lang string) (map[string]float32, map[string]float32) {
	switch lang {
	case "fr":
		return lensVocabularyFR, materialVocabularyFR
	case "en":
		return lensVocabularyEN, materialVocabularyEN
	default:
		// mixed / unknown : fusion — EN et FR coexistent
		lens := make(map[string]float32, len(lensVocabularyFR)+len(lensVocabularyEN))
		for k, v := range lensVocabularyFR {
			lens[k] = v
		}
		for k, v := range lensVocabularyEN {
			if _, exists := lens[k]; !exists {
				lens[k] = v
			}
		}
		mat := make(map[string]float32, len(materialVocabularyFR)+len(materialVocabularyEN))
		for k, v := range materialVocabularyFR {
			mat[k] = v
		}
		for k, v := range materialVocabularyEN {
			if _, exists := mat[k]; !exists {
				mat[k] = v
			}
		}
		return lens, mat
	}
}

// rayTraceWith calcule le coefficient avec un vocabulaire de matériaux explicite.
func rayTraceWith(tokens []string, lensIdx, targetIdx int, lensValence float32, material map[string]float32) (float32, bool) {
	distance := opticsAbs(targetIdx - lensIdx)
	if distance == 0 || distance > opticsMaxWindow {
		return 1.0, false
	}

	refractiveProduct := float32(1.0)
	lo, hi := lensIdx, targetIdx
	if lo > hi {
		lo, hi = hi, lo
	}
	for k := lo + 1; k < hi; k++ {
		if idx, isMaterial := material[tokens[k]]; isMaterial {
			refractiveProduct *= idx
		}
	}

	distanceDecay := float32(1.0) / float32(distance)
	delta := opticsDeltaBase * lensValence * refractiveProduct * distanceDecay
	coefficient := float32(1.0) + delta
	if coefficient < 0.5 {
		coefficient = 0.5
	}
	if coefficient > 2.0 {
		coefficient = 2.0
	}
	return coefficient, true
}

// ApplyOptics applique les coefficients query-time au score d'une note.
// Les coefficients sont indexés par racine stemmée.
// Le chunk est aussi stemmé pour maximiser les matches (exaggeration ↔ exaggerate).
func ApplyOptics(baseScore float32, noteChunk string, termCoeffs map[string]float32) float32 {
	if len(termCoeffs) == 0 {
		return baseScore
	}
	// On détecte la langue depuis les clés des coefficients (déjà calculé)
	// Pour le chunk : on stemme en mode "mixed" pour couvrir FR+EN
	chunkTokens := opticsTokenizeSetStemmed(noteChunk, "mixed")
	bestCoeff := float32(1.0)
	for term, coeff := range termCoeffs {
		stemmedTerm := stem(term, "mixed")
		if _, found := chunkTokens[stemmedTerm]; found {
			if opticsAbs32(coeff-1.0) > opticsAbs32(bestCoeff-1.0) {
				bestCoeff = coeff
			}
		}
		// Fallback : forme exacte aussi
		if _, found := chunkTokens[term]; found {
			if opticsAbs32(coeff-1.0) > opticsAbs32(bestCoeff-1.0) {
				bestCoeff = coeff
			}
		}
	}
	return baseScore * bestCoeff
}

// =============================================================================
// Helpers
// =============================================================================

func opticsTokenize(text string) []string {
	text = strings.ToLower(text)
	var tokens []string
	var current strings.Builder
	runes := []rune(text)
	flush := func() {
		if current.Len() > 0 {
			tokens = append(tokens, current.String())
			current.Reset()
		}
	}
	for i, r := range runes {
		switch {
		case r == '+':
			flush()
			tokens = append(tokens, "+")
		case r == '-':
			// "-" lentille uniquement si isolé (entouré d'espaces)
			prevIsSpace := i == 0 || runes[i-1] == ' ' || runes[i-1] == '\t'
			nextIsSpace := i == len(runes)-1 || runes[i+1] == ' ' || runes[i+1] == '\t'
			if prevIsSpace || nextIsSpace {
				flush()
				tokens = append(tokens, "-")
			} else {
				flush() // tiret composé (e-ink) → séparateur transparent
			}
		case isOpticsWordRune(r):
			current.WriteRune(r)
		default:
			flush()
		}
	}
	flush()
	return tokens
}

func opticsTokenizeSet(text string) map[string]struct{} {
	tokens := opticsTokenize(text)
	set := make(map[string]struct{}, len(tokens))
	for _, t := range tokens {
		set[t] = struct{}{}
	}
	return set
}

func isOpticsWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r > 127
}

func opticsAbs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func opticsAbs32(x float32) float32 {
	if x < 0 {
		return -x
	}
	return x
}

// StripOpticsOperators retire les opérateurs optiques (+/-) d'une query
// pour produire une query propre à envoyer à l'embedder.
// "+treatment cancer - surgery" → "treatment cancer surgery"
func StripOpticsOperators(query string) string {
	tokens := opticsTokenize(query)
	var kept []string
	for _, tok := range tokens {
		if tok == "+" || tok == "-" {
			continue
		}
		kept = append(kept, tok)
	}
	return strings.Join(kept, " ")
}

// =============================================================================
// Stemmer léger — suffix stripping FR/EN
//
// Pas de Snowball complet — on cible les suffixes les plus fréquents.
// Objectif : "exaggeration" et "exaggerate" → même racine "exagger"
// =============================================================================

// suffixesFR — suffixes français à retirer (ordre : du plus long au plus court)
// IMPORTANT : les suffixes plus spécifiques doivent précéder les généraux
var suffixesFR = []string{
	"issements", "issement",
	"isations",  "isation",
	"ifications","ification",
	"ements",    "ement",
	"ations",    "ation",
	"tions",     "tion",
	"sions",     "sion",
	"ions",      "ion",
	"ités",      "ité",
	"eurs",      "eur",
	"euses",     "euse",
	"ances",     "ance",
	"ences",     "ence",
	"ants",      "ant",
	"iques",     "ique",
	"ables",     "able",
	"aux",       "al",
	"ers",       "er",
	"ées",       "ée",
	"és",        "é",
	"ons",
	"es",        "s",
}

// suffixesEN — suffixes anglais à retirer
// IMPORTANT : plus spécifiques avant les généraux (ation avant tion)
var suffixesEN = []string{
	"izations", "ization",
	"ications", "ication",
	"ations",   "ation",   // avant "tion" — exaggeration → exagger
	"tions",    "tion",
	"sions",    "sion",
	"ments",    "ment",
	"nesses",   "ness",
	"ities",    "ity",
	"izable",   "izable",
	"ables",    "able",
	"ibles",    "ible",
	"ings",     "ing",
	"ated",     "ate",
	"ers",      "er",
	"est",      "ly",
	"ied",      "ies",
	"ed",
	"es",       "s",
}

// minStemLength — longueur minimale de la racine après stripping
const minStemLength = 4

// stem retourne la racine d'un token selon la langue
func stem(token, lang string) string {
	if len(token) <= minStemLength {
		return token
	}
	switch lang {
	case "fr":
		return stripSuffixes(token, suffixesFR)
	case "en":
		return stripSuffixes(token, suffixesEN)
	default:
		// mixed/unknown : on essaie EN puis FR, on prend la racine la plus courte
		en := stripSuffixes(token, suffixesEN)
		fr := stripSuffixes(token, suffixesFR)
		if len(en) < len(fr) {
			return en
		}
		return fr
	}
}

func stripSuffixes(token string, suffixes []string) string {
	for _, suf := range suffixes {
		if len(token) >= len(suf)+minStemLength && strings.HasSuffix(token, suf) {
			return token[:len(token)-len(suf)]
		}
	}
	return token
}

// stemTokens retourne une version stemmée d'une liste de tokens
func stemTokens(tokens []string, lang string) []string {
	out := make([]string, len(tokens))
	for i, t := range tokens {
		out[i] = stem(t, lang)
	}
	return out
}

// opticsTokenizeSetStemmed retourne un set de racines pour lookup dans un chunk
func opticsTokenizeSetStemmed(text, lang string) map[string]struct{} {
	tokens := opticsTokenize(text)
	set := make(map[string]struct{}, len(tokens)*2)
	for _, t := range tokens {
		set[t] = struct{}{}             // forme exacte
		set[stem(t, lang)] = struct{}{} // racine
	}
	return set
}
