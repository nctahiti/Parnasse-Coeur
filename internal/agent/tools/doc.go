// Package tools implémente les outils exécutables par les agents (Jardinier, Geppetto).
//
// # Principe
//
// Les outils sont des fonctions identifiées par leur nom, appelables via
// ParnasseExecutor avec des arguments string. Chaque outil a accès au
// storage et à l'indexeur pour lire/écrire les données Parnasse.
//
// # Outils disponibles
//
//   tag_note       ← ajoute des tags à une note
//   tag_library    ← ajoute des tags à une bibliothèque
//   (inventaire complet dans registry.go)
//
// # Architecture
//
// registry.go     ← déclaration des outils (nom, description, handler)
// parnasse.go     ← dispatcheur ParnasseExecutor + implémentations
//
// Les outils sont utilisés par :
//   - Le Jardinier (tags automatiques après enrichment)
//   - Geppetto (via ContextBuilder, réponses en langage naturel)
//
// Le Jardinier appelle les outils directement via
// tools.NewParnasseExecutor(j.storage, j.indexer).Execute(toolCall).
package tools
