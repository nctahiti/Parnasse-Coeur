// Package api expose les endpoints HTTP de Parnasse.
//
// # Prisme Spatial
//
// Chaque requête CRUD enrichit la réponse avec les noms résolus des
// niveaux supérieurs (étagère, bloc). Les chunks RAG embarquent le
// titre de l'étagère et du bloc pour permettre la navigation contextuelle.
//
// # Endpoints principaux
//
// ## Bibliothèque (CRUD)
//   GET    /api/libraries                    ← liste toutes les bibliothèques
//   POST   /api/libraries                    ← crée une bibliothèque
//   GET    /api/libraries/:id                ← détail bibliothèque
//   PUT    /api/libraries/:id                ← modifie bibliothèque
//   DELETE /api/libraries/:id                ← supprime bibliothèque
//
// ## Étagères / Blocs / Notes (CRUD)
//   Idem, avec progression hiérarchique :
//   /api/libraries/:lib_id/etageres
//   .../blocs
//   .../notes
//
//   createNote() et updateNote() déclenchent automatiquement :
//     1. Indexation RAG (indexer.Submit)
//     2. Enrichissement Jardinier (jardinier.Submit)
//
// ## RAG Search
//   POST /api/rag/search   ← recherche hybride (sem + BM25 + fresh + hier)
//     Paramètres : query, gravity, diversity, mode, etc.
//   POST /api/rag/reindex  ← force la réindexation
//
// ## Scanner (port 9999)
//   GET    /scanner/status                   ← état du scanner
//   POST   /scanner/start                    ← démarre le watcher
//   POST   /scanner/stop                     ← arrête le watcher
//   POST   /scanner/scan/once                ← scan manuel unique
//   GET    /scanner/search                   ← recherche dans l'index scanner
//   POST   /scanner/config                   ← modifie la configuration
//   GET    /scanner/recent                   ← fichiers récemment modifiés
//   GET    /scanner/neighbors                ← voisins vectoriels d'un fichier
//
// ## Agent (Geppetto)
//   POST   /api/agent/chat                   ← conversation avec Geppetto
//   GET    /api/agent/memory                 ← mémoire persistante
//   POST   /api/agent/enrich                 ← batch enrichment complet
//   POST   /api/agent/enrich/stream          ← SSE enrichment progress
//
// ## Health
//   GET    /api/rag/status   ← état RAG (index size, mémoire, etc.)
//   GET    /health           ← health check simple
//
// # Serveur double
//
// Deux instances Gin tournent sur deux ports :
//   - Port 8008 (ou configuré par PORT) : API principale CRUD + RAG + Agent
//   - Port 9999 : Scanner API (indépendant, ignifugé)
//
// La séparation des ports isole le scanner : s'il crash, la bibliothèque
// continue de fonctionner.
//
// # Endpoints non documentés (zones d'ombre)
//
//   api_training.go — endpoints d'entraînement (dataset, modèle)
//   api_enrich.go   — endpoints d'enrichissement
//   Des endpoints liés à Miroir
package api
