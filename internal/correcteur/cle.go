package correcteur

// ============================================================================
// cle.go — LA CLÉ DE SONS (l'étage 2 du pont, porté de _scripts/cle_phonetique.py)
//
// Le mot (même mal orthographié, même mal transcrit) → sa CLÉ DE SONS, par une
// table de règles permissive — sans aucun modèle, sans réseau.
//
// Trois remèdes (v2), dictés par le banc sur les notes du Capitaine :
//   1. les ÉLISIONS — il écrit soudé (segard = s'égare, nést = n'est) ;
//   2. les ACCENTS apaisés — è/é/ê → e des deux côtés (poeme et poème se rencontrent) ;
//   3. la LETTRE PERDUE — la clé cherche aussi à distance d'édition 1 (tecte → tekt → tekst).
//
// ⚠️ Le portage est FIDÈLE, ligne à ligne : le banc Python reste l'oracle
// (_scripts/cle_phonetique.py --banc) et la comparaison des deux se fait à
// l'épreuve (cle_test.go). Toute divergence est un défaut de portage, pas une
// amélioration.
// ============================================================================

import (
	"strings"

	"golang.org/x/text/unicode/norm"
)

// digramme — la table des sons, DANS L'ORDRE (le premier qui matche gagne).
type digramme struct{ g, s string }

var digrammes = []digramme{
	{"eau", "o"}, {"ph", "f"}, {"qu", "k"}, {"ch", "S"}, {"gn", "N"}, {"ill", "ij"},
	{"ou", "u"}, {"oi", "wa"}, {"ain", "5"}, {"ein", "5"}, {"ai", "E"}, {"ei", "E"},
	{"eu", "2"}, {"œu", "9"}, {"au", "o"}, {"an", "§"}, {"am", "§"}, {"en", "§"},
	{"em", "§"}, {"in", "5"}, {"im", "5"}, {"on", "§"}, {"om", "§"}, {"un", "1"},
	{"um", "1"}, {"ui", "4"}, {"cc", "k"}, {"ss", "s"},
}

// accents — NEUTRALISÉS : tous les diacritiques → la lettre de base (l'accent est
// apaisé, le Capitaine écrit sans ; la clé doit être la même des deux côtés).
var accents = map[rune]string{
	'é': "e", 'è': "e", 'ê': "e", 'ë': "e", 'à': "a", 'â': "a", 'ä': "a",
	'î': "i", 'ï': "i", 'ô': "o", 'ö': "o", 'û': "u", 'ù': "u", 'ü': "u",
	'ç': "s", 'ñ': "N", 'œ': "9", 'æ': "e",
}

// elisions — les consonnes que sa main soude (s'égare → segard, n'est → nést).
const elisions = "qsnldjmtc"

// voyelles — celles qui suivent l'élision (la voyelle composée comprise).
const voyelles = "aeiouyàâäéèêëîïôöùûü"

// garde — le filtre de la clé : on ne garde que ce qui porte un son.
// (L'équivalent du `[^a-z§SEZN1-9ijuw]` du banc, appliqué APRÈS les accents.)
func garde(r rune) bool {
	if r >= 'a' && r <= 'z' {
		return true
	}
	switch r {
	case '§', 'S', 'E', 'Z', 'N':
		return true
	}
	return r >= '1' && r <= '9'
}

// Cle — le mot → sa clé de sons. Approximatif, assumé, sans modèle.
// Exposée pour l'épreuve (comparaison avec le banc Python).
func Cle(mot string) string { return cle(mot) }

func cle(mot string) string {
	m := norm.NFC.String(strings.ToLower(mot))

	// 1. les accents apaisés, et le filtre (les symboles gardés pour les variantes)
	var b strings.Builder
	for _, r := range m {
		if s, ok := accents[r]; ok {
			b.WriteString(s)
			continue
		}
		if garde(r) {
			b.WriteRune(r)
		}
	}
	s := b.String()

	// 2. les digrammes, puis les lettres (l'ordre compte : digramme avant lettre)
	out := make([]string, 0, len(s))
	for i := 0; i < len(s); {
		matche := false
		for _, d := range digrammes {
			if strings.HasPrefix(s[i:], d.g) {
				if len(out) == 0 || out[len(out)-1] != d.s { // pas de son doublé
					out = append(out, d.s)
				}
				i += len(d.g)
				matche = true
				break
			}
		}
		if matche {
			continue
		}
		c := s[i]
		var suiv byte
		if i+1 < len(s) {
			suiv = s[i+1]
		}
		switch {
		case c == 'c':
			if strings.IndexByte("eiy", suiv) >= 0 {
				out = append(out, "s")
			} else {
				out = append(out, "k")
			}
		case c == 'g':
			if strings.IndexByte("eiy", suiv) >= 0 {
				out = append(out, "Z")
			} else {
				out = append(out, "g")
			}
		case c == 'h':
			// muet
		case c == 'y':
			out = append(out, "i")
		case c == 'x':
			out = append(out, "ks")
		case c == suiv:
			// lettres doublées
		default:
			out = append(out, string(c))
		}
		i++
	}

	k := strings.Join(out, "")
	if len(k) > 2 {
		k = strings.TrimSuffix(k, "e") // le « e » final muet
	}
	return k
}

// decouper — le mot en morceaux d'apostrophe (l'apostrophe typographique comprise).
// Le banc ne garde que les morceaux de plus d'une lettre.
func decouper(mot string) []string {
	m := strings.ToLower(norm.NFC.String(mot))
	m = strings.ReplaceAll(m, "’", "'")
	var out []string
	for _, p := range strings.Split(m, "'") {
		if len([]rune(p)) > 1 {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		out = []string{m}
	}
	return out
}

// variantesElision — les élisions que sa main soude : la première lettre qui
// saute (segard → egard), ou « qu » (quand → and).
func variantesElision(v string) []string {
	r := []rune(v)
	var out []string
	if len(r) >= 4 && strings.IndexByte(elisions, byte(r[0])) >= 0 && strings.IndexRune(voyelles, r[1]) >= 0 {
		out = append(out, string(r[1:]))
	}
	if len(r) >= 5 && r[0] == 'q' && r[1] == 'u' && strings.IndexRune(voyelles, r[2]) >= 0 {
		out = append(out, string(r[2:]))
	}
	return out
}
