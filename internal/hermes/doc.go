// Package hermes implémente l'API gateway du Cœur.
//
// # Principe
//
// Hermès est le messager. Il expose une API compatible OpenAI qui permet
// à des LLM externes (OpenClaw, Cursor, autres agents) d'interagir avec
// Parnasse : consulter, modifier, stocker des données dans la bibliothèque
// tout en conservant leur contexte Parnasse.
//
// Contrairement à ce que son nom suggère, Hermès ne voyage PAS entre
// environnements avec sa propre mémoire : il est le canal par lequel
// l'extérieur parle au Cœur. Il API-fie Parnasse.
//
// # Fonctionnalités
//
// - API compatible OpenAI (les LLM externes peuvent l'appeler comme OpenAI)
// - Accès CRUD à la bibliothèque depuis l'extérieur
// - Conservation du contexte Parnasse pendant l'interaction
//
// # Statut
//
// La graine est plantée mais Hermès n'est pas encore fonctionnel.
// Il y a une section dans les pages de réglages dédiée à la "voix d'Hermès"
// qui attend d'être ajustée.
//
// # Architecture
//
//   LLM externe → API Hermès (compatible OpenAI) → Cœur (storage, RAG, agents)
//
// Voir aussi : seed/ (parcours initiatique où l'agent prend la main)
package hermes
