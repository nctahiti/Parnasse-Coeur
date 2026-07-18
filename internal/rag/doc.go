// Package rag implémente le moteur de recherche hybride de Parnasse.
//
// # Architecture en 6 couches
//
// Le RAG est un pipeline de scoring qui fusionne 4 signaux indépendants
// en un score unique, modulé par le paramètre de "gravité".
//
// ## Couche 1 — Embedder
//
// Interface abstraite pour la vectorisation. Deux implémentations :
//   - Ollama (nomic-embed-text, 768d, local)
//   - OpenAI (via API distante)
//
// Les embeddings sont produits en batch via le channel Indexer.jobs
// et stockés dans le VectorStore (couche 2).
//
// ## Couche 2 — Index dual (VectorStore + BM25)
//
// VectorStore: mmap d'un fichier binaire de vecteurs en half-precision.
//   - 2 bytes par dimension (float16 IEEE 754)
//   - Hot path : VecRaw() → zero-copy []Half
//   - CosineSimilarityHalf : cosinus direct sur les bytes sans conversion
//   - Migration auto : détecte ancien format float32 et convertit
//
// BM25: index textuel full-text pour la recherche lexicale.
//   - Variante BM25L (Lucene) avec saturation longueur
//   - Indexé par chunk de note
//
// ## Couche 3 — Fusion RRF + Gravité
//
// 4 scores indépendants sont fusionnés par Reciprocal Rank Fusion (RRF) :
//   - semantic_score : similarité cosinus du vecteur
//   - bm25_score     : score BM25 textuel
//   - hierarchy_score: bonus de proximité hiérarchique (atome → bloc → étagère)
//   - freshness_score: bonus de récence (date de modification)
//
// Le paramètre gravity (0.0–1.0) module le poids relatif des 4 scores :
//   - 0.0 = poésie : fresh + hierarchy dominent
//   - 1.0 = précision : semantic + BM25 dominent
//
// ## Couche 4 — Syntax Modulators
//
// Modulateurs syntaxiques qui polarisent le score selon la ponctuation
// de la requête :
//   - '!' → force le poids sur les résultats exacts
//   - '?' → élargit la diversité sémantique
//
// Combinés avec les stop words configurés comme lentilles de polarisation
// (optics.go), ils permettent des modulations fines sans changer l'index.
//
// ## Couche 5 — Cohesion Bonus
//
// Bonus de score pour les chunks voisins dans le même document.
// Un résultat gagne un bonus si le chunk précédent ou suivant est aussi
// dans le top-N. Crée des "îlots de pertinence" plutôt que des hits isolés.
//
// ## Couche 6 — MMR Diversity Pruning
//
// Maximal Marginal Relevance pour éliminer les doublons sémantiques
// parmi les top-K résultats. Paramètre diversity (0.0–1.0) :
//   - 0.0 = diversité maximale, 1.0 = pertinence pure
//
// # Half-precision migration (27 mai 2026)
//
// Le VectorStore stockait les vecteurs en float32 (4 bytes/dim, 3072 bytes/vecteur).
// Migré en float16 (2 bytes/dim, 1536 bytes/vecteur) :
//   - Fichier .bin : 603 MB → 301 MB (103K vecteurs)
//   - RSS Cœur : 6.5 GB → 2.2 GB
//   - Migration auto à l'ouverture (détection par taille fichier)
//
// # Gravité comme curseur continu
//
// gravity n'est pas un mode binaire mais un curseur continu qui peut être
// raffiné par niveau hiérarchique :
//   - GravityNote < GravityBloc < GravityEtagere < GravityBibliotheque
//   - Par défaut, chaque palier ouvre légèrement le contexte
package rag
