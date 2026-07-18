// Package agent implémente les agents d'enrichissement de Parnasse.
//
// # Deux agents, une philosophie
//
// Le système d'agents distingue deux rôles complémentaires :
//
// ## Le Jardinier (enrichissement continu)
//
// Canal interne (notes) + canal externe (code scanné).
// Principe : "transpiration de l'intention" — l'intention ne reste pas là où
// on la place, elle suinte à travers le travail. Le Jardinier la collecte.
//
// Déclenché automatiquement après chaque createNote/updateNote ou
// après chaque fichier indexé par le scanner.
//
// Processus par note :
//   1. Découpage en sections si note longue (> 1500 chars)
//   2. Appel LLM unique (tags + résumé) : prompts en phrases nominales
//   3. Sauvegarde des tags via tag_note (outil)
//   4. Sauvegarde condensed_desc dans les métadonnées
//   5. Re-indexation avec contenu enrichi [tags: ...] [résumé: ...]
//   6. Propagation hiérarchique → bloc → étagère
//
// Processus par fichier scanné :
//   1. Prompt adapté au code (rôle, patterns, décisions techniques)
//   2. Ré-indexation avec tags + résumé en préfixe
//
// Le Jardinier tourne en 3 goroutines (1 par canal + 1 pour la hiérarchie).
//
// ## Geppetto (agent conversationnel)
//
// Agent chat complet avec contexte construit via ContextBuilder.
// 7 couches de contexte : Persona, Tensions, Contexte opérationnel,
// Vue, Historique, Prompt utilisateur, +1.
//
// Utilise les mêmes outils que le Jardinier (tag_note, etc.) mais répond
// en langage naturel. C'est l'interface "intelligence" de Parnasse.
//
// ## L'Enricher (batch)
//
// Variante "grand format" du Jardinier. Enrichit une bibliothèque entière
// bottom-up : notes → blocs → étagères. Bloquant (peut prendre 10-30 min).
// Utilisé via POST /api/agent/enrich.
//
// # Prompt misalignment (corrigé le 27 mai 2026)
//
// Le fichier directives.go contient SystemPromptJardinier qui définit
// un format JSON complexe (registre, tension, pressentiment, polarités).
// Ce prompt est utilisé par Geppetto (ContextBuilder), PAS par le Jardinier.
//
// Le Jardinier a son propre prompt plus simple dans buildTagPrompt()
// qui demande des phrases nominales + résumé au format :
//   tags: phrase 1, phrase 2
//   resume: Texte de résumé.
//
// # Pourquoi pas un seul agent ?
//
// Le Jardinier est silencieux, automatisé, orienté index.
// Geppetto est conversationnel, orienté interaction.
// Le même LLM les sert, mais les prompts et les boucles sont différentes.
package agent
