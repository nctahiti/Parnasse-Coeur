package correcteur

// ============================================================================
// proposeur_geppetto.go — L'ORACLE (le Proposeur-Geppetto)
//
// La voie LLM du pont : un Proposeur qui lit le jeu d'instruction (le skill),
// enveloppe les groupes de la page avec leur contexte, appelle le modèle, et
// rend des propositions — le MÊME contrat, la MÊME forme, la MÊME route.
//
// C'est un oracle PUR : (skill + groupes + contexte) → propositions.
// Zéro session, zéro mémoire, zéro persistance — un appel, une réponse.
// Il n'écrit rien (invariant n°1) ; le nominal reste gravé (invariant n°3) ;
// sans voix, il se tait en le disant (invariant n°4).
//
// Le pont phonétique reste la voix hors ligne ; lui est l'étage au-dessus,
// facultatif (le champ `arbitre` du bloc moteur le nomme). La sentinelle
// trace chaque ligne d'instruction injectée au prompt — c'est elle qui dit
// quelles lignes du jeu d'instruction portent l'appel.
//
// Le cloud ne voit que ce qu'on lui donne : la page soumise. Jamais le
// registre. Un appel, une réponse — il n'emporte rien.
// ============================================================================

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nicol/parnasse-backend/internal/models"
)

// dureeMaxArbitre — une coche ne doit pas pendre : au-delà, le silence.
const dureeMaxArbitre = 90 * time.Second

// CheminSkill — où le jeu d'instruction vit : un bien du DATA_PATH (comme
// data/models pour Pénélope). Le jour où le skill change, le fichier change —
// l'oracle le relit, il ne le possède pas.
func CheminSkill(dataPath string) string {
	return filepath.Join(dataPath, "correcteur-labels.md")
}

// ProposeurGeppetto — la voie LLM du pont.
type ProposeurGeppetto struct {
	skill   string                       // le jeu d'instruction, chargé au montage
	generer func(string) (string, error) // la voix du modèle (provider + settings)
	nom     string                       // « geppetto · <modèle> »
	seuil   float64
}

// NewProposeurGeppetto — la voix, montée d'avance.
// `generer` : (prompt) → réponse — fournie par le montage (main.go), jamais
// importée ici : l'oracle ne connaît pas le provider, il connaît la voix.
func NewProposeurGeppetto(cheminSkill string, generer func(string) (string, error), modele string) *ProposeurGeppetto {
	g := &ProposeurGeppetto{
		generer: generer,
		nom:     fmt.Sprintf("geppetto · %s", modele),
		seuil:   Seuil,
	}
	if b, err := os.ReadFile(cheminSkill); err == nil {
		// UNE SEULE SOURCE, DEUX VUES : le même fichier sert la boucle de
		// Geppetto (le skill complet) et l'oracle (la section compacte entre
		// les marques COCHE). L'oracle n'injecte QUE la partie compacte :
		// un exercice fermé n'a pas besoin du formulaire entier.
		complet := string(b)
		const debut, fin = "<!-- COCHE:DÉBUT -->", "<!-- COCHE:FIN -->"
		i, j := strings.Index(complet, debut), strings.Index(complet, fin)
		if i >= 0 && j > i {
			g.skill = strings.TrimSpace(complet[i+len(debut) : j])
		} else {
			g.skill = complet // repli honnête : sans marques, le skill entier
		}
		lignes := strings.Count(strings.TrimRight(g.skill, "\n"), "\n") + 1
		log.Printf("[Correcteur] le jeu d'instruction est chargé (%d car., %d lignes) : %s",
			len(g.skill), lignes, cheminSkill)
	} else {
		log.Printf("[Correcteur] le jeu d'instruction est introuvable (%v) — l'oracle parlera sans skill", err)
	}
	return g
}

// Nom — pour le bloc moteur.
func (g *ProposeurGeppetto) Nom() string { return g.nom }

// Mode — l'étage : « geppetto » (la route lit la voix, pas un flag).
func (g *ProposeurGeppetto) Mode() string { return "geppetto" }

// Arbitre — le profil qui arbitre (pour MoteurEtat.arbitre). Le pont, lui,
// n'en a pas : l'arbitre reste muet tant que l'étage n'est pas monté.
func (g *ProposeurGeppetto) Arbitre() string { return g.nom }

// SeuilDe — le seuil en vigueur (une seule source : la voix).
func (g *ProposeurGeppetto) SeuilDe() float64 { return g.seuil }

// Charge — le jeu d'instruction porte-t-il ? Sans lui, l'oracle ne monte pas
// (une voix sans instruction serait un bruit).
func (g *ProposeurGeppetto) Charge() bool { return g.skill != "" && g.generer != nil }

// Proposer — l'appel : un prompt, une réponse, des propositions.
// L'appel est BORNÉ (une coche ne pend pas) : au-delà, le silence, en le disant.
func (g *ProposeurGeppetto) Proposer(req *models.ProposerRequest, contexte string) []models.Proposition {
	groupes := req.Groupes
	out := make([]models.Proposition, len(groupes))
	for i := range groupes {
		out[i] = models.Proposition{Groupe: groupes[i].ID, Label: groupes[i].Label}
	}
	if g.generer == nil {
		for i := range out {
			out[i].Silence = true
			out[i].Raison = "l'arbitre n'a pas de voix"
		}
		return out
	}

	prompt := g.construirePrompt(req, contexte)

	type result struct {
		texte string
		err   error
	}
	ch := make(chan result, 1)
	debut := time.Now()
	go func() {
		texte, err := g.generer(prompt)
		ch <- result{texte, err}
	}()
	var r result
	select {
	case r = <-ch:
	case <-time.After(dureeMaxArbitre):
		for i := range out {
			out[i].Silence = true
			out[i].Raison = "l'arbitre n'a pas répondu à temps"
		}
		log.Printf("[Sentinelle] oracle muet après %v — %d silences", dureeMaxArbitre, len(out))
		return out
	}
	duree := time.Since(debut)
	if r.err != nil {
		for i := range out {
			out[i].Silence = true
			out[i].Raison = "l'arbitre est muet : " + couper(r.err.Error(), 60)
		}
		log.Printf("[Sentinelle] oracle muet (%v) : %v", duree.Round(time.Millisecond), r.err)
		return out
	}

	log.Printf("[Sentinelle] oracle a parlé : %d groupes, prompt %d car., réponse %d car. en %v",
		len(groupes), len(prompt), len(r.texte), duree.Round(time.Millisecond))

	g.recolter(r.texte, groupes, out)
	return out
}

// INTENTION (05/10/2026) — la moisson nourrit les DEUX organes : les fautes
// déterministes (une seule combinaison possible, ex. oc→a, sc→x, ol→d)
// restent au parseur logique local (instantané, sans appel) ; la liste
// STATISTIQUE viendra se greffer ICI, dans la demande, comme les yeux de
// l'oracle — DEUX FAMILLES : les corrections de STROKES (la main a réécrit,
// effacé — quels mots résistent à l'encre) et les corrections de LABELS
// (l'oracle et la main ont changé le texte — quelles paires ML Kit → main
// sont ratifiées). Il lira les confusions que cette main corrige le plus
// souvent et lira le bruit avec plus de confiance.
// Il peut y avoir des cas particuliers : l'oignon grandit couche par couche,
// ne pas tout prévoir d'un coup.
// construirePrompt — le jeu d'instruction (numéroté, ligne par ligne : la
// sentinelle trace chaque ligne injectée) puis la demande (les groupes dans
// l'ordre de la page + le contexte). Le séparateur **QUESTION:** donne au
// provider la coupe system/user : le skill est le système, la page est la
// question.
func (g *ProposeurGeppetto) construirePrompt(req *models.ProposerRequest, contexte string) string {
	var b strings.Builder

	if g.skill != "" {
		b.WriteString("## LE JEU D'INSTRUCTION (numéroté — obéis-lui exactement)\n\n")
		num := 1
		for _, ligne := range strings.Split(g.skill, "\n") {
			if strings.TrimSpace(ligne) == "" {
				b.WriteString("\n")
				continue
			}
			fmt.Fprintf(&b, "%d|%s\n", num, ligne)
			TracerInstruction(num, ligne)
			num++
		}
		b.WriteString("\n")
	}

	note := req.NoteID
	if len(note) > 8 {
		note = note[:8]
	}
	b.WriteString("**QUESTION:**\n\n")
	fmt.Fprintf(&b, "PAGE: note=%s page=%d\n", note, req.PageN)
	// LA PAGE TELLE QU'ELLE EST : les groupes triés par position (le rang),
	// groupés par interligne (la ligne) — le modèle lit la phrase de chaque
	// ligne, jamais une carte à reconstruire.
	b.WriteString("GROUPES (une ligne par interligne — l'ordre de la page est l'ordre des\n" +
		"lignes ; l'identité entre crochets est CELLE DE LA PAGE : cite-la telle\n" +
		"quelle, jamais une position recomptée) :\n")
	tri := make([]models.GroupePropose, len(req.Groupes))
	copy(tri, req.Groupes)
	sort.SliceStable(tri, func(a, b int) bool { return tri[a].Rang < tri[b].Rang })
	ligneOuverte := -2
	for _, gr := range tri {
		if gr.Ligne != ligneOuverte {
			ligneOuverte = gr.Ligne
			if gr.Ligne >= 0 {
				fmt.Fprintf(&b, "  L%d :", gr.Ligne+1)
			} else {
				b.WriteString("  (sans ligne) :")
			}
		}
		courant := ""
		if gr.Courant != "" && gr.Courant != gr.Label {
			courant = fmt.Sprintf("(courant=%q — déjà corrigé à la main, ne le propose plus)", gr.Courant)
		}
		fmt.Fprintf(&b, " [%s] label=%q", gr.ID, gr.Label)
		if courant != "" {
			b.WriteString(" " + courant)
		}
	}
	b.WriteString("\n")
	if strings.TrimSpace(contexte) != "" {
		b.WriteString("\nCONTEXTE DE LA PAGE (le texte transmuté, pour le sens) :\n")
		b.WriteString(contexte)
		b.WriteString("\n")
	}
	return b.String()
}

// recolter — la réponse brute → des propositions. Une opération par ligne,
// tolérante (le format est un guide, pas une prison) : ce qui ne se lit pas
// est compté, jamais inventé. Les groupes sans verdict restent en silence —
// c'est la réponse par défaut (invariant n°4).
func (g *ProposeurGeppetto) recolter(reponse string, groupes []models.GroupePropose, out []models.Proposition) {
	// L'IDENTITÉ, jamais la position : le modèle cite l'identité du groupe
	// telle qu'elle est entre crochets dans le prompt — la même que le Miroir
	// a donnée. Une seule table : id → rang. (La tolérance « g- » absorbe les
	// modèles qui préfixent d'habitude ; le sens ne vient pas du préfixe.)
	idx := make(map[string]int, len(groupes))
	for i := range groupes {
		idx[groupes[i].ID] = i
		idx["g-"+groupes[i].ID] = i
	}

	parlees := 0
	for _, ligne := range strings.Split(reponse, "\n") {
		l := strings.TrimSpace(ligne)
		l = strings.TrimPrefix(l, "- ")
		l = strings.TrimPrefix(l, "* ")
		// ⛪ grok habille ses opérations de gras Markdown (**CORRIGER …**) —
		// l'habit n'est pas l'opération : on déshabille avant de lire.
		// Inoffensif pour DeepSeek (il répond en lignes nues).
		l = strings.TrimPrefix(l, "**")
		l = strings.TrimSuffix(l, "**")
		l = strings.TrimSpace(l)

		op, reste, ok := decouperOp(l)
		if !ok {
			continue
		}
		switch op {
		case "AJOUTER", "RETIRER":
			// Hors contrat de la coche (les mots et les positions restent) :
			// l'extension appartient à la boucle agentique. Compté, pas rendu.
			log.Printf("[Sentinelle] opération hors contrat (%s) — la coche garde les mots : %s", op, couper(l, 60))
			continue
		}

		champs := strings.Fields(reste)
		if len(champs) == 0 {
			continue
		}
		// L'identité citée : [id], g-id, ou id — le sens est l'id, pas l'habit.
		tok := strings.TrimPrefix(champs[0], "g-")
		tok = strings.TrimPrefix(tok, "[")
		tok = strings.TrimSuffix(tok, "]")
		i, connu := idx[tok]
		if !connu {
			continue
		}
		switch op {
		case "CORRIGER":
			// La main a parlé : l'oracle se tait sur ce groupe. Le courant est
			// l'ANCRE — les autres s'adaptent autour, lui ne bouge jamais.
			if groupes[i].Courant != "" && groupes[i].Courant != groupes[i].Label {
				out[i].Silence = true
				out[i].Raison = "la main a parlé"
				continue
			}
			corrige := premierEntreGuillemets(reste)
			if corrige == "" {
				continue
			}
			// LA FUSION N'EST PAS LE MÉTIER DE LA COCHE — mais l'atome peut être
			// RE-SPACÉ : quand une main écrit trop petit, le groupement concatène
			// plusieurs mots en un atome, et le texte y est déjà, sans espaces.
			// Quand l'espace est en jeu (d'un côté ou de l'autre), la substance
			// doit être IDENTIQUE : les mêmes mots, dans le même ordre — seules
			// les lettres (les accents) et la séparation peuvent changer. Un mot
			// ajouté ou retiré, c'est la fusion — elle appartient au second champ.
			if strings.Contains(corrige, " ") || strings.Contains(groupes[i].Label, " ") {
				a := strings.ReplaceAll(SansAccents(groupes[i].Label), " ", "")
				b := strings.ReplaceAll(SansAccents(corrige), " ", "")
				if a != b {
					out[i].Silence = true
					out[i].Raison = "la fusion appartient à l'autre champ"
					continue
				}
			}
			// LE SEUIL APPLIQUÉ : la voix ne chuchote pas — sous le seuil,
			// le silence (la promesse de l'instruction, tenue par le code).
			if extraireConfiance(reste) < g.seuil {
				out[i].Silence = true
				out[i].Raison = "sous le seuil"
				continue
			}
			if !g.differents(groupes[i].Label, corrige) {
				out[i].Silence = true
				out[i].Raison = "le label est déjà le meilleur"
				continue
			}
			out[i].Corrige = corrige
			out[i].Confiance = extraireConfiance(reste)
			out[i].Silence = false
			out[i].Raison = premierEntreGuillemetsApres(reste, "raison")
			parlees++
		case "SILENCE":
			out[i].Silence = true
			out[i].Raison = premierEntreGuillemetsApres(reste, "raison")
		}
	}

	for i := range out {
		if !out[i].Silence && out[i].Corrige == "" {
			out[i].Silence = true
			out[i].Raison = "l'arbitre ne dit rien"
		}
	}
	log.Printf("[Sentinelle] récolte : %d paroles, %d silences sur %d groupes", parlees, len(out)-parlees, len(out))
}

// differents — la proposition change-t-elle VRAIMENT le label ? Égal
// caractère par caractère, accents et apostrophes COMPRIS : remettre un
// accent ou une apostrophe est le cœur du métier de la coche (la main écrit
// sans eux, l'oracle les remet). La règle « sans accents » est celle du
// PONT (tri.go — il compare des candidats) ; ici elle avalait les vraies
// corrections (cetait→c'était, preferable→préférable) : « le label est déjà
// le meilleur » tuait la correction d'accent. La garde de fusion, elle,
// garde sa substance sans accents — son métier est la séparation, pas la forme.
func (g *ProposeurGeppetto) differents(label, corrige string) bool {
	return label != corrige
}

// decouperOp — le code d'opération en tête de ligne, sinon rien.
func decouperOp(l string) (op, reste string, ok bool) {
	for _, code := range []string{"CORRIGER", "SILENCE", "AJOUTER", "RETIRER"} {
		if strings.HasPrefix(l, code) {
			reste := strings.TrimSpace(l[len(code):])
			if strings.HasPrefix(reste, ":") {
				reste = strings.TrimSpace(reste[1:])
			}
			return code, reste, true
		}
	}
	return "", "", false
}

// premierEntreGuillemets — le premier « … » ou "…" de la ligne.
func premierEntreGuillemets(s string) string {
	for _, q := range []string{"«", "\"", "“"} {
		if i := strings.Index(s, q); i >= 0 {
			fin := q
			if q == "«" {
				fin = "»"
			}
			if j := strings.Index(s[i+len(q):], fin); j >= 0 {
				return s[i+len(q) : i+len(q)+j]
			}
		}
	}
	return ""
}

// premierEntreGuillemetsApres — le texte entre guillemets suivant un mot-clé
// (ex. raison="…").
func premierEntreGuillemetsApres(s, cle string) string {
	i := strings.Index(s, cle)
	if i < 0 {
		return ""
	}
	return premierEntreGuillemets(s[i+len(cle):])
}

// extraireConfiance — confiance=0.87 (ou conf=…), sinon 0.
func extraireConfiance(s string) float64 {
	for _, cle := range []string{"confiance=", "conf="} {
		i := strings.Index(s, cle)
		if i < 0 {
			continue
		}
		fin := i + len(cle)
		for fin < len(s) && (s[fin] == '.' || s[fin] >= '0' && s[fin] <= '9') {
			fin++
		}
		if v, err := strconv.ParseFloat(s[i+len(cle):fin], 64); err == nil {
			return v
		}
	}
	return 0
}
