package correcteur

// ============================================================================
// glossaire.go — LE GLOSSAIRE PERSONNEL (la table des paires ratifiées)
//
// La trace annoncée par le contrat : la ratification REMONTE. Deux familles
// de matière y vivent :
//
//   - les COUPLES de lettres — sa graphie, dictée par lui : le x dessiné
//     « sc » collés, le r dessiné comme un n… C'est la table des couples
//     de lettres (doc.go), la clé de lecture de son encre ;
//   - les PAIRES ratifiées — ce que la lecture (ML Kit ou la vision) a lu,
//     et ce que la main a écrit. La liste STATISTIQUE annoncée dans
//     proposeur_geppetto.go (05/10) : « quelles paires ML Kit → main sont
//     ratifiées ».
//
// Le fichier est un bien du DATA_PATH (comme le coffre et le skill de
// l'oracle) : data/coffres/glossaire-personnel.json. C'est LA source — le
// Cœur le lit, il ne le possède pas. Il grandira par le clic long (la
// distillation des ratifications) ; en attendant, la main du rituel y pose
// les paires.
// ============================================================================

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// CheminGlossaire — où le glossaire vit : un bien du DATA_PATH, à côté du
// coffre (data/coffres/).
func CheminGlossaire(dataPath string) string {
	return filepath.Join(dataPath, "coffres", "glossaire-personnel.json")
}

// Couple — un couple de lettres de sa graphie : la graphie (ce qu'il dessine)
// et ce qu'elle est lue comme (graphie r → lue n).
type Couple struct {
	Graphie string `json:"graphie"`
	Lue     string `json:"lue"`
	Note    string `json:"note,omitempty"`
}

// Paire — une paire ratifiée : ce que la lecture a entendu, ce que la main a
// écrit. Famille : label (ML Kit → main) ou stroke (l'encre réécrite).
type Paire struct {
	Lu      string `json:"lu"`
	Ecrit   string `json:"ecrit"`
	Famille string `json:"famille"`
	Source  string `json:"source,omitempty"`
	Note    string `json:"note,omitempty"`
}

// Glossaire — la table entière, telle qu'elle est couchée dans le fichier.
type Glossaire struct {
	Version int     `json:"version"`
	Couples []Couple `json:"couples"`
	Paires  []Paire `json:"paires"`
}

// ChargerGlossaire — lit le fichier. Un fichier absent n'est pas une panne :
// le glossaire est simplement vide (aucune paire ratifiée encore).
func ChargerGlossaire(chemin string) *Glossaire {
	b, err := os.ReadFile(chemin)
	if err != nil {
		log.Printf("[Correcteur] glossaire introuvable (%v) — la table des paires est vide", err)
		return &Glossaire{}
	}
	var g Glossaire
	if err := json.Unmarshal(b, &g); err != nil {
		log.Printf("[Correcteur] glossaire illisible (%v) — la table des paires est vide", err)
		return &Glossaire{}
	}
	log.Printf("[Correcteur] glossaire chargé : %d couples de lettres, %d paires ratifiées", len(g.Couples), len(g.Paires))
	return &g
}

// AjouterPaire — la ratification remonte : la paire entre dans la table,
// jamais deux fois la même (comparaison sans accents, minuscules). La main
// a parlé : sa paire est un fait, pas un candidat. Rend false si la paire
// est vide, triviale (lu == ecrit), ou déjà couchée.
func (g *Glossaire) AjouterPaire(p Paire) bool {
	norm := SansAccents(strings.ToLower(strings.TrimSpace(p.Lu)))
	ecrit := SansAccents(strings.ToLower(strings.TrimSpace(p.Ecrit)))
	if norm == "" || ecrit == "" || norm == ecrit {
		return false
	}
	for _, q := range g.Paires {
		if SansAccents(strings.ToLower(q.Lu)) == norm && SansAccents(strings.ToLower(q.Ecrit)) == ecrit {
			return false
		}
	}
	if p.Famille == "" {
		p.Famille = "label"
	}
	g.Paires = append(g.Paires, p)
	return true
}

// SauverGlossaire — couche la table (tmp + rename : le fichier reste entier,
// jamais à moitié écrit). Le Cœur garde la table en mémoire à jour ; le
// fichier est la source pour le prochain boot.
func SauverGlossaire(chemin string, g *Glossaire) error {
	if g == nil {
		return errors.New("glossaire nul")
	}
	b, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		return err
	}
	tmp := chemin + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, chemin)
}

// EcritDe — le mot ratifié pour une forme lue (comparaison sans accents,
// minuscules). Rend "" si aucune paire ne connaît cette forme. La main a
// parlé : sa paire est la vérité, pas un candidat.
func (g *Glossaire) EcritDe(lu string) (Paire, bool) {
	if g == nil {
		return Paire{}, false
	}
	norm := SansAccents(strings.ToLower(strings.TrimSpace(lu)))
	for _, p := range g.Paires {
		if SansAccents(strings.ToLower(p.Lu)) == norm {
			return p, true
		}
	}
	return Paire{}, false
}
