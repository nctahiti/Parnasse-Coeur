package correcteur

// ============================================================================
// epreuve_test.go — L'ÉPREUVE DU PORTAGE
//
// Le banc Python reste l'ORACLE (_scripts/cle_phonetique.py, tri_correcteur.py) :
// le pont Go doit rendre la MÊME clé et le MÊME top, sur la même entrée, avec
// le même corpus. Toute divergence est un défaut de portage, pas une
// amélioration.
//
//	COFFRE=<Lexique383.zip> CORPUS=<corpus_serre_brut.txt> EPREUVE=<mots.txt> \
//	  go test ./internal/correcteur -run Epreuve -v
//
// Sans EPREUVE, le test rejoue les cas de contrôle du banc.
// ============================================================================

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

var casDeControle = []string{
	"phaute", "corecteur", "myeux", "eccrit", "sujét", "el", "aprehender", "serrait",
	"adjuster", "reconnaitre", "disonance", "tecte", "leme", "negige",
	"segard", "segar", "nést", "poeme", "etre", "dirise", "sense",
}

// le même découpage que le banc, à la lettre (regexp identique)
var motCorpus = regexp.MustCompile(`[a-zA-Zàâäéèêëîïôöùûüçœ]+`)

func chargerCorpusBanc(chemin string) []string {
	f, err := os.Open(chemin)
	if err != nil {
		return nil
	}
	defer f.Close()
	var raw strings.Builder
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		raw.WriteString(sc.Text())
		raw.WriteString("\n")
	}
	var mots []string
	for _, n := range strings.Split(raw.String(), "\n@@ ")[1:] {
		corps := n
		if i := strings.Index(n, "\n---\n"); i >= 0 {
			corps = n[i+5:]
		}
		corps = strings.ReplaceAll(corps, "’", "'")
		for _, tok := range motCorpus.FindAllString(corps, -1) {
			if utf8.RuneCountInString(tok) > 1 {
				mots = append(mots, SansAccents(tok))
			}
		}
	}
	return mots
}

func TestEpreuve(t *testing.T) {
	chemin := os.Getenv("COFFRE")
	if chemin == "" {
		chemin = CheminCoffre(os.Getenv("DATA_PATH"))
	}
	p := New(nil, chemin)

	mots := casDeControle
	if f := os.Getenv("EPREUVE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("liste d'épreuve illisible : %v", err)
		}
		mots = nil
		for _, l := range strings.Split(string(b), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				mots = append(mots, l)
			}
		}
	}
	if c := os.Getenv("CORPUS"); c != "" {
		if m := chargerCorpusBanc(c); len(m) > 0 {
			p.motsFn = func() []string { return m }
		}
	}

	p.Charger()
	if p.coffre == nil {
		t.Fatalf("coffre illisible : %s", chemin)
	}

	// la même sortie que le banc : mot<TAB>clé<TAB>top4
	for _, m := range mots {
		cs := p.classer(m, "", "", 4)
		noms := make([]string, 0, len(cs))
		for _, c := range cs {
			noms = append(noms, c.mot)
		}
		fmt.Printf("%s\t%s\t%s\n", m, cle(m), strings.Join(noms, ","))
	}
}
