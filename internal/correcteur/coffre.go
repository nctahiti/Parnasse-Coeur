package correcteur

// ============================================================================
// coffre.go — LE COFFRE (le Lexique 3.83) et SA LANGUE
//
// Le coffre : 142 694 mots français (formes + fréquences), chargé UNE FOIS au
// boot — comme le vecteur du RAG l'est déjà (`.rag_index.json.bin`, demi-
// précision, mmap). L'index `clé de sons → mots` est bâti à la charge : la clé
// n'est pas une donnée du lexique, c'est NOTRE pont (la table de cle.go).
//
// Sa langue : les fréquences et les bigrammes de ses notes — DÉRIVÉS du
// registre (le Cœur les lui donne), jamais un extrait figé. Le pont lit ce que
// le Parnasse porte.
// ============================================================================

import (
	"archive/zip"
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// MotCoffre — une entrée du lexique.
type MotCoffre struct {
	Ortho string
	Freq  float64
}

// Coffre — le lexique indexé par clé de sons.
type Coffre struct {
	Mots    []MotCoffre
	ParCle  map[string][]int32
	Alpha   string             // l'alphabet des clés (pour la lettre perdue)
	Prefixe map[string][]int32 // les formes par préfixe de 3 lettres (voisins d'écriture)
}

// CheminCoffre — où le coffre peut vivre, dans l'ordre. Le Cœur connaît son
// DATA_PATH : le coffre est un de ses biens (comme data/models pour Pénélope).
func CheminCoffre(dataPath string) string {
	candidats := []string{
		filepath.Join(dataPath, "coffres", "lexique383", "Lexique383.zip"),
		filepath.Join(filepath.Dir(dataPath), "coffres", "lexique383", "Lexique383.zip"),
	}
	for _, c := range candidats {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return candidats[0]
}

// ChargerCoffre — lit le Lexique dans le zip et bâtit les index.
func ChargerCoffre(chemin string) (*Coffre, error) {
	zr, err := zip.OpenReader(chemin)
	if err != nil {
		return nil, fmt.Errorf("coffre illisible (%s) : %w", chemin, err)
	}
	defer zr.Close()

	var f *zip.File
	for _, x := range zr.File {
		if strings.EqualFold(filepath.Base(x.Name), "Lexique383.tsv") {
			f = x
			break
		}
	}
	if f == nil {
		return nil, errors.New("Lexique383.tsv absent du coffre")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	cr := csv.NewReader(bufio.NewReaderSize(rc, 1<<20))
	cr.Comma = '\t'
	cr.LazyQuotes = true
	cr.FieldsPerRecord = -1

	hdr, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("en-tête illisible : %w", err)
	}
	col := map[string]int{}
	for i, h := range hdr {
		col[strings.TrimSpace(h)] = i
	}
	iOrtho, okO := col["ortho"]
	iFilms, okF := col["freqfilms2"]
	iLivres, okL := col["freqlivres"]
	if !okO || !okF || !okL {
		return nil, fmt.Errorf("colonnes attendues absentes (ortho/freqfilms2/freqlivres) : %v", hdr)
	}

	c := &Coffre{ParCle: map[string][]int32{}, Prefixe: map[string][]int32{}}
	for {
		r, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue // une ligne abîmée ne condamne pas le coffre
		}
		if len(r) <= iOrtho || len(r) <= iLivres {
			continue
		}
		mot := strings.TrimSpace(r[iOrtho])
		if mot == "" || strings.ContainsAny(mot, " \t") {
			continue
		}
		freq := atof(r[iFilms]) + atof(r[iLivres])
		c.Mots = append(c.Mots, MotCoffre{Ortho: mot, Freq: freq})
	}

	// l'index par clé de sons, et par préfixe d'écriture
	for i := range c.Mots {
		m := &c.Mots[i]
		k := cle(m.Ortho)
		c.ParCle[k] = append(c.ParCle[k], int32(i))
		p := SansAccents(m.Ortho)
		if len(p) >= 3 {
			c.Prefixe[p[:3]] = append(c.Prefixe[p[:3]], int32(i))
		}
	}
	for k := range c.ParCle {
		lst := c.ParCle[k]
		sort.SliceStable(lst, func(a, b int) bool { return c.Mots[lst[a]].Freq > c.Mots[lst[b]].Freq })
	}
	for p := range c.Prefixe {
		lst := c.Prefixe[p]
		sort.SliceStable(lst, func(a, b int) bool { return c.Mots[lst[a]].Freq > c.Mots[lst[b]].Freq })
	}

	// l'alphabet des clés — les symboles gardés à part (ils servent aux variantes)
	vu := map[rune]bool{}
	for k := range c.ParCle {
		for _, r := range k {
			vu[r] = true
		}
	}
	var lettres []rune
	for r := range vu {
		if strings.ContainsRune("§SEZN129345ijuw", r) {
			continue
		}
		lettres = append(lettres, r)
	}
	sort.Slice(lettres, func(a, b int) bool { return lettres[a] < lettres[b] })
	c.Alpha = string(lettres) + "§SEZN129345ijuw"

	log.Printf("[Correcteur] coffre chargé : %d mots, %d clés, %d préfixes (alpha %d)",
		len(c.Mots), len(c.ParCle), len(c.Prefixe), len(c.Alpha))
	return c, nil
}

// candidatsDe — les (mot, freq, provenance) d'une clé exacte (dist=0) ou à
// distance d'édition 1 (lettre perdue, remplacée, déplacée).
func (c *Coffre) candidatsDe(k string, dist int) []candidat {
	var res []candidat
	if dist == 0 {
		for _, i := range c.ParCle[k] {
			m := c.Mots[i]
			res = append(res, candidat{mot: m.Ortho, freq: m.Freq, provenance: "clé"})
		}
		return res
	}
	vu := map[string]bool{}
	for _, v := range c.edits1(k) {
		for _, i := range c.ParCle[v] {
			m := c.Mots[i]
			bas := strings.ToLower(m.Ortho)
			if vu[bas] {
				continue
			}
			vu[bas] = true
			res = append(res, candidat{mot: m.Ortho, freq: m.Freq, provenance: "d1"})
		}
	}
	return res
}

// edits1 — toutes les clés à distance d'édition 1 (suppression, transposition,
// substitution, insertion) — et l'insertion en fin.
// ⚠️ SUR LES CARACTÈRES, jamais sur les octets : les clés portent des symboles
// multi-octets (§, ij, wa…) et une coupe en plein symbole fabriquerait des clés
// abîmées — c'est ainsi que le candidat `le` (clé « l ») se perdait.
func (c *Coffre) edits1(k string) []string {
	r := []rune(k)
	a := []rune(c.Alpha)
	out := make([]string, 0, (len(r)*2+2)*len(a))
	for i := 0; i < len(r); i++ {
		out = append(out, string(r[:i])+string(r[i+1:])) // suppression
		if i+1 < len(r) {
			t := make([]rune, 0, len(r))
			t = append(t, r[:i]...)
			t = append(t, r[i+1], r[i])
			t = append(t, r[i+2:]...)
			out = append(out, string(t)) // transposition
		}
		for _, ch := range a {
			out = append(out, string(r[:i])+string(ch)+string(r[i+1:])) // substitution
			out = append(out, string(r[:i])+string(ch)+string(r[i:]))   // insertion
		}
	}
	if len(a) > 0 {
		out = append(out, k+string(a[0]))
	}
	return out
}

// voisinsEcriture — les formes du coffre à distance d'édition ≤ maxD de la
// forme ÉCRITE (le correcteur de frappe classique : negige → négligé, ser → sert).
func (c *Coffre) voisinsEcriture(mot string, maxD int, garde int) []candidat {
	m := strings.ReplaceAll(SansAccents(mot), "'", "")
	if len([]rune(m)) < 2 {
		return nil
	}
	pref := m
	if len(pref) > 3 {
		pref = pref[:3]
	}
	pool := map[int32]bool{}
	for _, i := range c.Prefixe[pref] {
		pool[i] = true
	}
	if len(pref) == 3 {
		for _, ch := range "abcdefghijklmnopqrstuvwxyz" {
			for _, i := range c.Prefixe[pref[:2]+string(ch)] {
				pool[i] = true
			}
		}
		for _, i := range c.Prefixe[pref[:2]] {
			pool[i] = true
		}
	}
	var out []candidat
	for i := range pool {
		motC := c.Mots[i]
		o := SansAccents(motC.Ortho)
		if abs(len([]rune(o))-len([]rune(m))) > maxD {
			continue
		}
		if Lev(m, o) <= maxD {
			out = append(out, candidat{mot: motC.Ortho, freq: motC.Freq, provenance: "écriture"})
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].freq > out[b].freq })
	if len(out) > garde {
		out = out[:garde]
	}
	return out
}

// Mots — les mots d'un texte, dans l'ordre (la langue du Capitaine).
// Exporté : c'est le Cœur (api) qui lui donne ses notes à lire.
func Mots(texte string) []string { return motsDe(texte) }

func motsDe(texte string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 1 {
			out = append(out, string(cur))
		}
		cur = cur[:0]
	}
	for _, r := range texte {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= 0x00C0 && r <= 0x024F) ||
			unicode.IsLetter(r) && unicode.Is(unicode.Latin, r) {
			cur = append(cur, r)
			continue
		}
		flush()
	}
	flush()
	return out
}

func atof(s string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v
}

func abs(i int) int {
	if i < 0 {
		return -i
	}
	return i
}
