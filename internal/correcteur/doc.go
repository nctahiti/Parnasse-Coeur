// Package correcteur — LE PONT : la voix du corrigé.
//
// Deux rives se parlent ici. Le MIROIR détient l'encre et le geste (le groupe, l'ancre, les puces) ;
// le CŒUR détient la langue (le coffre, ses fréquences, sa dérivation). Le contrat est public :
// POST /api/correcteur/proposer — le Miroir DEMANDE, le Cœur PROPOSE, le Miroir SANCTIONNE, la
// ratification REMONTE (la table des couples de lettres).
//
// Les invariants du contrat (posés dans internal/models/correcteur.go) valent pour tout ce paquet :
// LECTURE SEULE (ni la page, ni la note, ni la V★) · AUCUNE INVENTION (liste fermée) · LE NOMINAL
// RESTE GRAVÉ (proposer n'est pas corriger) · LE SILENCE EST RÉPONSE (nommé + raison) · HORS LIGNE
// (aucun modèle requis : l'arbitre est un étage au-dessus, facultatif).
//
// Les pièces :
//
//	cle.go     — la clé de sons (portée ligne à ligne de _scripts/cle_phonetique.py) ;
//	coffre.go  — le Lexique 3.83, indexé par clé au boot, + SA langue (dérivée du registre) ;
//	tri.go     — le tri : les deux générateurs (la clé, les voisins d'écriture) et le score ;
//	pont.go    — l'assemblage : Nom / SeuilDe / Proposer (l'implémentation du contrat).
//
// L'ORACLE du portage reste le banc Python (_scripts/cle_phonetique.py, tri_correcteur.py).
// L'épreuve doit rendre la même clé et le même top4, sur le même corpus :
//
//	COFFRE=<Lexique383.zip> CORPUS=<corpus_serre_brut.txt> go test ./internal/correcteur -run Epreuve -v
//
// ⚠️ Toute divergence est un DÉFAUT DE PORTAGE, jamais une amélioration.
//
// ⚠️ La confiance n'est pas un juge. Mesurée sur les pages du Capitaine (19/09), la marge n'est PAS
// ordonnée avec la vérité : le seuil ne décide pas — la voix montre la liste, l'ordre, la provenance
// et le LIEU du doute, et c'est le geste qui tranche.
package correcteur
