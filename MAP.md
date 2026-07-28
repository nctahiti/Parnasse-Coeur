# MAP.md — Carte d'orientation du Cœur

> Ce fichier est la table des connexions.
> Chaque package est un quartier. Les liens sont les rues.
> Lis ceci en premier, puis plonge dans les `doc.go` de chaque package.

## Principe

Le Cœur est un système de **connaissance personnelle** qui pense par gravité
plutôt que par règles. Son architecture reflète cette philosophie :

- **Tout est adressable** : atome → bloc → étagère → bibliothèque
- **Les résumés montent, les précisions descendent**
- **Le contexte est un champ gravitationnel**, pas une restriction (0.0 = poésie, 1.0 = précision)

## Carte des packages

```
cmd/                         ← point d'entrée
  main.go                    ← orchestre démarrage, FreeOSMemory, pont scanner→Jardinier
  |
  ├── internal/api/          ← serveur HTTP, routes Gin
  │   ├── server.go          ← routes CRUD bibliothèque + création Jardinier
  │   ├── api_rag.go         ← endpoints RAG search + scanner search
  │   ├── api_scanner.go     ← scanner API (port 9999), gestion config
  │   ├── api_agent.go       ← Geppetto chat, memory, outils
  │   └── ...                ← api_training, api_enrich, etc.
  │
  ├── internal/rag/          ← PIÈCE CENTRALE — RAG indexation + recherche
  │   ├── indexer.go         ← queue d'indexation, batch, embeddings
  │   ├── index.go           ← stockage vecteurs + BM25, recherche hybride
  │   ├── vectorstore.go     ← mmap vecteurs half-precision (2 bytes/dim)
  │   ├── half.go            ← float32↔float16 IEEE 754
  │   ├── embedder.go        ← interface Ollama/OpenAI pour embeddings
  │   ├── bm25.go            ← index textuel BM25
  │   ├── context.go         ← construction contexte RAG
  │   ├── optics.go          ← polariseurs (stop words comme lentilles)
  │   ├── scanner.go         ← FileScanner : indexation disque (code, docs)
  │   └── doc.go             ← architecture RAG : 6 couches
  │
  ├── internal/agent/        ← Agents d'enrichissement
  │   ├── jardinier.go       ← Jardinier : enrichissement continu (2 canaux : notes + scan)
  │   ├── enricher.go        ← Enricher : batch enrichment (toute bibliothèque)
  │   ├── directives.go      ← prompts Geppetto (SystemPromptJardinier, etc.)
  │   ├── provider.go        ← interface LLM provider
  │   ├── context_prompts.go ← construction prompts contextuels
  │   └── doc.go             ← architecture agents
  │
  ├── internal/storage/      ← Persistance fichiers plats
  │   └── doc.go             ← organisation du stockage
  │
  ├── internal/models/       ← Modèles de données (note, bloc, étagère, etc.)
  │   └── doc.go             ← modèle atome
  │
  ├── internal/contextbuilder/ ← Construction contexte Geppetto
  │   └── doc.go             ← 7 couches de contexte
  │
  ├── internal/tools/        ← Outils exécutables par les agents
  │   ├── tag_note.go        ← tag_note, tag_library, etc.
  │   └── parnasse_executor.go ← dispatcher d'outils
  │
  ├── internal/config/       ← Chargement configuration
  │
  ├── internal/hermes/      ← API gateway compatible OpenAI pour LLM externes
  │                         (non fonctionnel, graine plantée — voir doc.go)
  │
  ├── internal/iris/         ← HORS SERVICE — tokenizer géométrique V1/V2
  │                         (première reconnaissance de caractères — voir doc.go)
  │
  └── internal/vstar/        ← Parseur VStar (format abandonné)
      └── doc.go             ← pourquoi VStar a été abandonné
```

## Flux de données

```
[POST /notes] → createNote()
  → storage.CreateNote()      ← écrit dans les fichiers plats
  → indexer.Submit()          ← vectorisation dans RAG
  → jardinier.Submit()        ← Jardinier (interne) : tags + résumé
      → LLM                   ← prompts phrases nominales
      → tag_note              ← sauvegarde tags
      → re-index              ← avec contenu enrichi
      → enrichBloc → enrichEtagère   ← propagation hiérarchique

[POST /rag/search] ← recherche gravitationnelle
  → embedder (Ollama/OpenAI)  ← vectorisation requête
  → index.Search              ← hybride : sem + BM25 + hierarchy + freshness
  → fusion RRF + gravity + MMR ← 6 couches de scoring

[FileScanner] ← scan disque
  → indexer.Submit()          ← indexation brute
  → OnFileIndexed callback    ← Jardinier (externe) : enrichissement code
      → enrichScan()          ← prompt code-aware
      → re-index enrichi      ← tags + résumé en préfixe
```

## Scanner — exploration externe

Le Scanner est une étagère virtuelle en lecture seule sur des répertoires autorisés.

```
Répertoires surveillés
  ├── browse   : structure, types et dates
  ├── file     : lecture plafonnée
  ├── search   : recherche hybride
  ├── neighbors: proximité vectorielle
  └── stats    : classement et distribution
```

Il traite le texte, le Markdown, le JSON et de nombreux langages de programmation. Pour le code, il peut extraire commentaires et documentation ou inclure le contenu complet selon la configuration. Il ne possède **aucune fonction de modification, déplacement ou suppression** des fichiers sources.

Le Scanner explore ; le Jardinier peut ensuite enrichir les représentations indexées sans écrire dans les fichiers observés.

## Statuts des composants

| Composant | Statut | Rôle |
|-----------|--------|------|
| FileStorage | Fonctionnel | Données métier en fichiers plats |
| RAG hybride | Fonctionnel | Recherche dans les représentations indexées |
| Jardinier | Fonctionnel | Enrichissement continu |
| Geppetto | Fonctionnel / évolutif | Agent conversationnel |
| Scanner | Fonctionnel | Exploration externe en lecture seule |
| Pénélope | Fonctionnel / évolutif | Embeddings locaux (lazy load) |
| Ficelle | Expérimental | Parsing adapté au modèle |
| MiroirWatcher | Fonctionnel | Import de pages manuscrites |
| Hermès | Graine | Passerelle externe OpenAI |
| Iris | Abandonné | Tokenizer géométrique |
| VStar côté Cœur | Abandonné | Le format vivant appartient au Miroir |

## Conventions

- **Les noms simples appartiennent au développement.**
- **L'opérationnel reçoit ses propres noms et ports** (config .env, jamais hardcodé)
- **Binaires** : `coeur.exe` (canonique), backup avec extension `.bak.YYYYMMDD-N`
- **Les notes longues** sont découpées par sections avant passage au LLM
- **half-precision** : vecteurs stockés en float16 (2 bytes/dim), hot path zero-copy

## En bref

- **Fichiers plats** : données portables, inspectables, accessibles hors programme
- **Vecteurs mmap** : half-precision float16, hot path zero-copy, pas de BoltDB
- **Ports** : API principale :8008, Scanner :9999, Pénélope :8010
- **Binaires** : `coeur.exe` (canonique), backup `.bak.YYYYMMDD-N`

---

*MAP.md — mise à jour 28 juillet 2026*
