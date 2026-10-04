package correcteur

// ============================================================================
// sentinelle.go — LA SENTINELLE DU NŒUD
//
// Elle ne corrige rien, ne décide rien : elle LOCALISE. Le nœud à trois rives
// (le Miroir demande, la voix propose, le jeu d'instruction s'exprime) laisse
// une trace par fait — les logs disent où passe le flux et QUELLE matière
// circule, jamais les seuls comptes.
//
//   [Sentinelle] demande note=0f416563 page=23 groupes=6 | g-0="avec" …
//   [Sentinelle] voix=pont v2 · lexique383 seuil=0.60 arbitre=muet | 2/6 parlantes | contexte=132 car.
//
// Le jour où le Proposeur-Geppetto se branche (SetProposeur), la même
// sentinelle tracera les lignes d'instruction injectées au prompt — c'est
// elle qui dira QUELLES lignes du jeu d'instruction ont été utiles :
//
//   [Sentinelle] instr L32 « Le nominal reste gravé… »
//
// La sentinelle est pure observation : elle n'écrit rien, ne lit rien que ce
// qu'on lui donne, et n'a aucune opinion. Si elle disparaît, rien ne change —
// sauf que le nœud redevient invisible.
// ============================================================================

import (
	"log"
	"strings"

	"github.com/nicol/parnasse-backend/internal/models"
)

// maxLabelSentinelle — un label pathologique ne noie pas la ligne (la
// sentinelle montre la matière, pas les débordements).
const maxLabelSentinelle = 40

// TracerDemande — UNE ligne par demande : la note (le cap), la page (la
// position, informative) et les groupes DANS L'ORDRE de la page, avec leur
// label et leur courant s'il diffère. C'est la matière que le jeu
// d'instruction recevra — la voir arriver, c'est entendre la première rive.
func TracerDemande(req *models.ProposerRequest) {
	if req == nil || len(req.Groupes) == 0 {
		return
	}
	var b strings.Builder
	for _, g := range req.Groupes {
		if b.Len() > 0 {
			b.WriteString(" ")
		}
		b.WriteString(g.ID)
		b.WriteString("=")
		b.WriteString(couper(g.Label, maxLabelSentinelle))
		if g.Courant != "" {
			b.WriteString("(c=")
			b.WriteString(couper(g.Courant, maxLabelSentinelle))
			b.WriteString(")")
		}
	}
	note := ""
	if req.NoteID != "" {
		note = req.NoteID[:min(8, len(req.NoteID))]
	}
	log.Printf("[Sentinelle] demande note=%s page=%d groupes=%d | %s",
		note, req.PageN, len(req.Groupes), b.String())
}

// TracerEtage — UNE ligne par réponse : la voix qui a parlé, le seuil en
// vigueur, l'arbitre (muet tant que l'étage au-dessus n'est pas monté) et le
// partage parlantes/silences. Les silences ne sont pas des avaries — la
// ligne le montre par les nombres, sans juger.
func TracerEtage(voix string, seuil float64, arbitre string, parlantes, total, contexteCar int) {
	if arbitre == "" {
		arbitre = "muet"
	}
	if voix == "" {
		voix = "silence (pont non monté)"
	}
	log.Printf("[Sentinelle] voix=%s seuil=%.2f arbitre=%s | %d/%d parlantes | contexte=%d car.",
		voix, seuil, arbitre, parlantes, total, contexteCar)
}

// TracerInstruction — UNE ligne par ligne d'instruction injectée au prompt.
// Le Proposeur-Geppetto l'appellera pour chaque ligne du skill chargé : les
// logs diront alors QUELLES lignes du jeu d'instruction portent l'appel —
// c'est la sentinelle qui localise les lignes utiles.
func TracerInstruction(num int, ligne string) {
	log.Printf("[Sentinelle] instr L%d « %s »", num, couper(ligne, maxLabelSentinelle))
}

// couper — borne la matière affichée sans la juger.
func couper(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
