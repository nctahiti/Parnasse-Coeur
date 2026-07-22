# 🧵 Token d'Intention

> *Un token n'est pas un prompt. C'est un fil d'Ariane. Il porte l'intention, la mémoire vectorielle, et le chemin parcouru. L'agent ne recharge plus le monde à chaque tour — il reprend le fil là où il l'a laissé.*

## 1. Le problème

Les agents LLM rechargent intégralement leur contexte à chaque boucle. Chaque tour de conversation force le modèle à relire l'historique complet, les résultats de recherche, les 7 couches du prompt système. Résultat :

- **~3 000 tokens gaspillés par tour** pour du contexte déjà connu
- **Pas de persistance entre sessions** — une recherche commencée hier doit être réexpliquée aujourd'hui
- **Pas de reprise possible** — si l'agent est interrompu, tout est perdu
- **Contexte dilué** — les résultats pertinents sont noyés dans le bruit

## 2. La solution

Un **Token d'Intention** est un contexte compressé et portable (~200 tokens) qui survit aux boucles. Il porte sa propre mémoire vectorielle (Mini-RAG), son carnet de navigation, et son état. Plusieurs tokens peuvent co-exister — l'agent suspend l'un, reprend l'autre, sans jamais perdre le fil.

```
┌────────────────────────────────────────────┐
│              TOKEN D'INTENTION               │
│                                              │
│  @id            "search_température"         │
│  @intention     "Explorer l'influence de T°" │
│  @type          search | code | debug        │
│  @mini-RAG      8 vecteurs Nomic 768d         │
│  @carnet        annotations de l'agent       │
│  @chemin        étapes de navigation         │
│  @état          actif | suspendu | terminé    │
│                                              │
│  Chargement : ~200 tokens (vs ~3 000)        │
└────────────────────────────────────────────┘
```

## 3. Architecture

### 3.1 Mini-RAG éphémère

Chaque token possède son propre **cache vectoriel local** — un petit index Nomic (768d) qui ne contient que les chunks explorés pendant la session. Pas d'appel au RAG global pour les recherches intra-token.

```go
type SearchSession struct {
    ID          string
    Query       string
    Results     []SearchHit
    VectorCache []CachedVector  // ← Mini-RAG local
    Notebook    string          // ← Carnet de navigation
    State       string          // active | suspended | done
}

type CachedVector struct {
    Chunk     string
    Embedding []float32  // 768 dimensions Nomic
    Source    string     // "result[0]" ou "loupe:@question[3]"
    Score     float64    // cosine similarity
}
```

### 3.2 Cycle de vie

```
créer  →  actif  →  suspendu  →  reprendre  →  actif  →  terminé
          │                       │
          ├── explorer             ├── élargir périmètre
          ├── annoter              ├── bifurquer (fork)
          ├── query (cosine)       └── purger
          └── embed (auto)
```

### 3.3 Bifurcation (fork)

Un token peut bifurquer — d'une recherche naît une intention de code :

```
search_1: "température Nomic" → découvre un bug dans api_scanner.go
  └── fork → debug_2: "Nomic scores incohérents"
        └── hérite du chemin de search_1 + le résultat problématique
```

## 4. Contrat API

### 4.1 Recherche sémantique + token

```
POST /loupe/search/start
  {"query": "température Nomic embedding", "rag_url": "http://192.168.1.21:8000"}
  → {"id": "search_1", "results": [10 résultats RAG]}
```

### 4.2 Exploration (embed automatique)

```
POST /loupe/search/explore
  {"session": "search_1", "index": 0}
  → résultat marqué exploré + embed automatique → VectorCache
```

### 4.3 Mini-RAG local (cosine similarity)

```
POST /loupe/search/query
  {"session": "search_1", "query": "géométrie sémantique"}
  → {"cache_size": 2, "results": [
       {"chunk": "...", "source": "result[0]", "score": 0.69},
       {"chunk": "...", "source": "result[2]", "score": 0.48}
     ]}
```

### 4.4 Registre consultable

```
GET /loupe/search/list
  → {"sessions": [
       {"id": "search_1", "query": "...", "explored": 4, "remaining": 6},
       {"id": "code_1", "query": "...", "explored": 2, "remaining": 0}
     ]}
```

### 4.5 Purge

```
POST /loupe/search/purge
  {"session": "search_1"}
  → {"purged": "search_1", "remaining": 1}
```

## 5. Bridge inter-Cœurs

Un token peut interroger le RAG d'un autre Cœur sur le réseau :

```
Tablette (192.168.1.x)
  │
  │  search_start(query, rag_url="http://192.168.1.21:8000")
  │
  └──→ PC (192.168.1.21)
         └── RAG: 6 581 vecteurs (Calliope, Personnelle, Serre...)
              └── 10 résultats retournés à la tablette
```

Même principe en WiFi ou via ADB reverse pour le développement.

## 6. Impact sur les boucles agent

| | Sans token | Avec token |
|---|---|---|
| Contexte par tour | ~3 000 tokens | ~500 tokens |
| Reprise de recherche | Réexpliquer tout | `search_query(token)` |
| Sessions multiples | Impossible | Plusieurs tokens parallèles |
| Mémoire agent | Linéaire, croissante | Tokenisée, queryable |
| Persistance | Aucune | Le token survit aux redémarrages |

## 7. Implémentation

- **Langage** : Go
- **Stockage** : In-memory (Scanner Parnasse, port 9999)
- **Embedding** : Ollama `/api/embed` — nomic-embed-text (768d) ou mxbai-embed-large (1024d)
- **Cosine similarity** : Implémentation native (math.Sqrt)
- **Dépendances** : Gin (HTTP), Ollama (embeddings), aucun stockage externe

## 8. Extensions futures

- **`condensed_desc` Jardinier** : embed la substantifique moelle (scores 0.69 → 0.85+)
- **Hybrid scoring local** : cosine + BM25 dans le cache
- **Token de code** : fichiers modifiés, bugs, fixes
- **Token de debug** : stacktrace, hypothèses, vérifications
- **Persistance disque** : survie aux redémarrages du Scanner

## 9. Licence & dépôt

MIT — [`nctahiti/Parnasse-Coeur`](https://github.com/nctahiti/Parnasse-Coeur)

Fichiers clés :
- `internal/api/api_scanner_server.go` — SearchSession, Mini-RAG, cosine similarity
- `internal/agent/tools/parnasse.go` — Outils Geppetto (loupe, loupe_query, loupe_scope...)
- `internal/agent/tools/registry.go` — Registre des outils

---

> *Le token est le fil. La session est la vue. Le mini-RAG est la mémoire. L'agent ne porte plus le poids de l'historique — il porte juste la clé.*
