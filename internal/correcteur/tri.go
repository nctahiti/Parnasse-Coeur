package correcteur

// ============================================================================
// tri.go — LE TRI (l'étage qui resserre)
//
// Les DEUX générateurs : la clé phonétique (les mots « écrits comme ça sonne »)
// et les VOISINS D'ÉCRITURE (les formes du coffre à ≤ 2 lettres de la forme
// écrite). Le score : distance d'édition (poids 6) + fréquence (français 0,3 ·
// chez lui 1,5) + bigrammes du contexte (3 · 3) + provenance.
//
// Le tri propose ; il ne conclut pas. La liste est FERMÉE (le coffre et sa
// langue, rien d'autre) : aucune invention n'est possible.
// ============================================================================

import (
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	PoidsDistance = 6.0
)

// bonus — la confiance de la provenance (une lettre perdue sur le mot est plus
// sûre qu'une transformation des élisions).
var bonus = map[string]float64{"clé": 2.0, "élision": 1.2, "d1": 0.9, "d1élision": 0.0, "écriture": 0.6}

// candidat — une forme proposée, avec d'où elle vient.
type candidat struct {
	mot        string
	freq       float64
	provenance string
	score      float64
}

// SansAccents — sans diacritiques, minuscules (pour comparer les formes).
func SansAccents(m string) string {
	d := norm.NFD.String(strings.ToLower(m))
	var b strings.Builder
	for _, r := range d {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Lev — la distance d'édition (Levenshtein).
func Lev(a, b string) int {
	if a == b {
		return 0
	}
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 || len(rb) == 0 {
		return len(ra) + len(rb)
	}
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cout := 1
			if ra[i-1] == rb[j-1] {
				cout = 0
			}
			m := prev[j] + 1
			if cur[j-1]+1 < m {
				m = cur[j-1] + 1
			}
			if prev[j-1]+cout < m {
				m = prev[j-1] + cout
			}
			cur[j] = m
		}
		prev = cur
	}
	return prev[len(rb)]
}

// classer — le top n des candidats pour ce mot dans son contexte (avant, apres).
// C'est le cœur du pont : les deux générateurs, puis le score.
func (p *Pont) classer(mot, avant, apres string, n int) []candidat {
	morceaux := decouper(mot)
	base := morceaux[len(morceaux)-1]

	cands := p.candidatsDuMot(morceaux)
	vu := map[string]bool{}
	for _, c := range cands {
		vu[SansAccents(c.mot)] = true
	}
	for _, c := range p.coffre.voisinsEcriture(base, 2, 40) {
		s := SansAccents(c.mot)
		if vu[s] {
			continue
		}
		vu[s] = true
		cands = append(cands, c)
	}

	uni, bi := p.langue()
	saBase := strings.ReplaceAll(SansAccents(base), "'", "")
	saAv, saAp := SansAccents(avant), SansAccents(apres)
	for i := range cands {
		c := &cands[i]
		cc := SansAccents(c.mot)
		s := 0.3*math.Log1p(c.freq)
		s += 1.5 * math.Log1p(float64(uni[cc]))
		if avant != "" {
			s += 3.0 * math.Log1p(float64(bi[paire{saAv, cc}]))
		}
		if apres != "" {
			s += 3.0 * math.Log1p(float64(bi[paire{cc, saAp}]))
		}
		s += bonus[c.provenance]
		s -= PoidsDistance * float64(Lev(saBase, strings.ReplaceAll(cc, "'", "")))
		c.score = s
	}
	sort.SliceStable(cands, func(a, b int) bool { return cands[a].score > cands[b].score })
	if len(cands) > n {
		cands = cands[:n]
	}
	return cands
}

// candidatsDuMot — la clé exacte d'abord ; puis — ENSEMBLE — les élisions et la
// lettre perdue (marquées). ⚠️ Tous les étages sont explorés, même si la clé
// exacte a parlé : s'arrêter au premier privait la liste de `maladresse` (une
// lettre de maladesse), `sert` (une lettre de ser), `certes` (de certe).
func (p *Pont) candidatsDuMot(morceaux []string) []candidat {
	var out []candidat
	vu := map[string]bool{}
	ajoute := func(cs []candidat, prov string) {
		for _, c := range cs {
			b := strings.ToLower(c.mot)
			if vu[b] {
				continue
			}
			vu[b] = true
			c.provenance = prov
			out = append(out, c)
		}
	}

	// 1. la clé exacte (du mot, ou de ses morceaux d'apostrophe)
	for _, v := range morceaux {
		ajoute(p.coffre.candidatsDe(cle(v), 0), "clé")
	}

	// 2. les étages suivants
	var eli []string
	for _, v := range morceaux {
		eli = append(eli, variantesElision(v)...)
	}
	etages := []struct {
		prov  string
		mots  []string
		dist  int
	}{
		{"élision", eli, 0},
		{"d1", morceaux, 1},
		{"d1élision", eli, 1},
	}
	var tous []candidat
	type marque struct {
		c    candidat
		prov string
	}
	var etiquette []marque
	for _, e := range etages {
		for _, v := range e.mots {
			for _, c := range p.coffre.candidatsDe(cle(v), e.dist) {
				b := strings.ToLower(c.mot)
				if vu[b] {
					continue
				}
				vu[b] = true
				etiquette = append(etiquette, marque{c, e.prov})
			}
		}
	}
	for _, m := range etiquette {
		mm := m.c
		mm.provenance = m.prov
		tous = append(tous, mm)
	}
	out = append(out, tous...)

	// L'ordre du banc : la provenance d'abord, la fréquence ensuite —
	// puis la coupe à 80 (ce que le banc donne au tri).
	rang := map[string]int{"clé": 0, "élision": 1, "d1": 2, "d1élision": 3}
	sort.SliceStable(out, func(a, b int) bool {
		ra, rb := rang[out[a].provenance], rang[out[b].provenance]
		if ra != rb {
			return ra < rb
		}
		return out[a].freq > out[b].freq
	})
	if len(out) > 80 {
		out = out[:80]
	}
	return out
}

// langue — les fréquences et les bigrammes de SA langue (dérivés du registre).
func (p *Pont) langue() (map[string]int, map[paire]int) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.uni, p.bi
}

// paire — un bigramme.
type paire struct{ a, b string }

// longueurEnRunes — utilitaire partagé.
func longueurEnRunes(s string) int { return utf8.RuneCountInString(s) }
