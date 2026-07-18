// Package vstar implémente le parseur du format VStar.
//
// # Format abandonné (mai 2026)
//
// VStar était un format binaire propriétaire pour le stockage d'encre
// numérique (strokes), développé pour Miroir (l'application de capture
// manuscrite sur Android/Boox).
//
// ## Pourquoi il a été abandonné
//
// 1. **Données corrompues** — La protection matérielle de la Boox
//    (gestion mémoire agressive) coupait l'écriture en plein milieu
//    des fichiers, produisant des fichiers tronqués irrécupérables.
//
// 2. **Pas de résilience** — Le format binaire séquentiel ne supportait
//    pas la reprise sur corruption partielle.
//
// 3. **Lock-in** — Format propriétaire difficile à lire sans la lib.
//
// ## Ce qui l'a remplacé
//
// Les strokes sont maintenant stockés en SVG augmenté avec métadonnées :
//   - pressure, tilt, penup/down
//   - Format texte, lisible, résilient
//   - Chaque fichier est un document SVG standard + extensions
//
// ## Ce qui reste dans vstar/
//
// - Parseur capable de lire les fichiers existants (pour migration)
// - Indexation des métadonnées VStar dans le RAG via le scanner
//   (les fichiers existants sont indexés avec les tags "vstar", "stroke")
// - Rapport d'intervention (VStarReport) pour diagnostiquer l'état
//   des fichiers sur le disque
//
// ## Leçon
//
// Le format binaire séquentiel est dangereux pour des données produites
// sur un hardware non fiable. Le texte + métadonnées structurées offrent
// une meilleure résilience au prix d'un espace disque légèrement supérieur.
package vstar
