package rag

import (
	"log"
	"math"
	"strings"
	"sync"
	"unicode"
)

const (
	bm25K1 = 1.5
	bm25B  = 0.75
)

// Stopwords anglais et français — retirés avant stemming (gain mesuré sur NFCorpus)
var stopwordsEN = map[string]bool{
	// anglais
	"a": true, "an": true, "the": true, "and": true, "or": true, "but": true,
	"in": true, "on": true, "at": true, "to": true, "for": true, "of": true,
	"is": true, "it": true, "as": true, "be": true, "by": true, "we": true,
	"he": true, "she": true, "they": true, "this": true, "that": true,
	"with": true, "from": true, "are": true, "was": true, "were": true,
	"has": true, "have": true, "had": true, "not": true, "its": true,
	// français (exclure les doublons anglais)
	"le": true, "la": true, "les": true, "un": true, "une": true, "des": true,
	"du": true, "de": true, "à": true, "au": true, "aux": true, "en": true,
	"et": true, "ou": true, "mais": true, "donc": true, "ni": true,
	"car": true, "pour": true, "par": true, "sur": true, "sous": true, "dans": true,
	"avec": true, "sans": true, "chez": true, "est": true, "ses": true,
	"ces": true, "cette": true, "ce": true, "cet": true, "mon": true,
	"ton": true, "notre": true, "votre": true, "leur": true,
	"mes": true, "tes": true, "nos": true, "vos": true, "leurs": true,
	"je": true, "tu": true, "il": true, "elle": true, "nous": true, "vous": true,
	"ils": true, "elles": true, "ça": true, "cela": true, "ceci": true,
	"tout": true, "tous": true, "toute": true, "toutes": true, "rien": true,
	"quelque": true, "quels": true, "quelle": true, "quelles": true,
	"qui": true, "que": true, "quoi": true, "dont": true, "où": true,
	"quand": true, "comment": true, "pourquoi": true, "combien": true,
	"si": true, "comme": true, "aussi": true, "plus": true, "moins": true,
	"très": true, "trop": true, "peu": true, "beaucoup": true, "bien": true,
	"mal": true, "non": true, "oui": true, "déjà": true, "encore": true,
	"toujours": true, "jamais": true, "parfois": true, "souvent": true,
	"rarement": true, "vite": true, "lentement": true,
}

type posting struct {
	docIdx int
	tf     int
}

type BM25Index struct {
	mu       sync.RWMutex
	postings map[string][]posting
	docLens  []int
	totalLen int
	docIDs   []string
}

func NewBM25Index() *BM25Index {
	return &BM25Index{postings: make(map[string][]posting)}
}

func (b *BM25Index) Upsert(idx int, noteID, text string) {
	tokens := tokenize(text)
	if idx < 5 {
		sample := tokens
		if len(sample) > 10 {
			sample = sample[:10]
		}
		log.Printf("[BM25] Upsert idx=%d noteID=%s tokens=%d sample=%v", idx, noteID, len(tokens), sample)
	}
	tf := termFreq(tokens)

	b.mu.Lock()
	defer b.mu.Unlock()

	for len(b.docLens) <= idx {
		b.docLens = append(b.docLens, 0)
		b.docIDs = append(b.docIDs, "")
	}

	if oldLen := b.docLens[idx]; oldLen > 0 {
		b.totalLen -= oldLen
		for term := range b.postings {
			ps := b.postings[term][:0]
			for _, p := range b.postings[term] {
				if p.docIdx != idx {
					ps = append(ps, p)
				}
			}
			b.postings[term] = ps
		}
	}

	b.docLens[idx] = len(tokens)
	b.docIDs[idx] = noteID
	b.totalLen += len(tokens)
	for term, count := range tf {
		b.postings[term] = append(b.postings[term], posting{idx, count})
	}
}

func (b *BM25Index) Score(query string, topK int) []BM25Result {
	tokens := tokenize(query)
	if len(tokens) == 0 {
		return nil
	}
	log.Printf("[BM25] query=%q tokens=%v", query, tokens)

	b.mu.RLock()
	defer b.mu.RUnlock()

	N := len(b.docLens)
	if N == 0 {
		return nil
	}
	avgdl := float64(b.totalLen) / float64(N)
	scores := make(map[int]float64)

	for _, term := range tokens {
		ps, ok := b.postings[term]
		if !ok {
			continue
		}
		df  := len(ps)
		idf := math.Log(1.0 + (float64(N)-float64(df)+0.5)/(float64(df)+0.5))
		for _, p := range ps {
			dl   := float64(b.docLens[p.docIdx])
			tf   := float64(p.tf)
			norm := tf * (bm25K1 + 1) / (tf + bm25K1*(1-bm25B+bm25B*dl/avgdl))
			scores[p.docIdx] += idf * norm
		}
	}

	results := make([]BM25Result, 0, len(scores))
	for idx, score := range scores {
		if idx < len(b.docIDs) {
			results = append(results, BM25Result{b.docIDs[idx], score, idx})
		}
	}
	for i := 0; i < len(results) && i < topK; i++ {
		for j := i + 1; j < len(results); j++ {
			if results[j].Score > results[i].Score {
				results[i], results[j] = results[j], results[i]
			}
		}
	}
	if topK > len(results) {
		topK = len(results)
	}
	return results[:topK]
}

func (b *BM25Index) Len() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	n := 0
	for _, l := range b.docLens {
		if l > 0 {
			n++
		}
	}
	return n
}

type BM25Result struct {
	NoteID string
	Score  float64
	DocIdx int
}

// tokenize : lowercase + split + stopwords (no stemming)
// Gain minimal avec stemming anglais (0.3582 vs 0.3557), incompatible français.
func tokenize(text string) []string {
	text = strings.ToLower(text)
	f := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }
	words := strings.FieldsFunc(text, f)
	out := words[:0]
	for _, w := range words {
		if len(w) < 2 || stopwordsEN[w] {
			continue
		}
		out = append(out, w)
	}
	return out
}

func termFreq(tokens []string) map[string]int {
	tf := make(map[string]int, len(tokens))
	for _, t := range tokens {
		tf[t]++
	}
	return tf
}
