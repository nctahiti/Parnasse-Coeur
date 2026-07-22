# 🧵 Token d'Intention

> *Le token est l'atome — indivisible si le sens doit être conservé.*
>
> *La projection dans la pensée d'un adressage conceptuel.*
>
> *Le token et l'intention matérialisés par un index bidirectionnel.*

---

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

## 9. Prior Art

### 9.1 RAG (Retrieval-Augmented Generation)

**Lewis et al., 2020** — *Retrieval-Augmented Generation for Knowledge-Intensive NLP Tasks*

Le RAG classique couple un retriever (BM25 ou dense) à un générateur LLM. Le Token d'Intention en hérite la brique d'embedding (Nomic 768d, cosine similarity) mais diverge sur trois points :

| | RAG classique | Token d'Intention |
|---|---|---|
| **Index** | Global, partagé | Local, par token |
| **Persistance** | Permanent | Éphémère (purge manuelle) |
| **Contexte** | Dilué (milliers de documents) | Focalisé (~8-20 chunks) |
| **Temps** | ~200ms (hybride) | ~5ms (cosine pure) |

Le Token d'Intention ne remplace pas le RAG global — il l'affine. Le RAG trouve le point d'entrée, le Mini-RAG tisse le contexte local.

### 9.2 Systèmes de mémoire pour agents

**MemGPT** (Packer et al., 2023) — *MemGPT: Towards LLMs as Operating Systems*

MemGPT introduit une mémoire hiérarchique (core + archivistique) avec pagination entre contexte principal et stockage externe. Le Token d'Intention partage l'idée d'une mémoire externe queryable, mais :

- MemGPT **simule** un OS dans le prompt (pagination explicite par le LLM)
- Le Token **délègue** à un processus séparé (Scanner, port 9999) — le LLM ne gère pas la mémoire, il l'interroge

**Letta** (ex-MemGPT, 2024) ajoute la persistance des « agents » entre sessions. Le Token d'Intention va plus loin : non seulement il persiste, mais il **bifurque** — un token peut engendrer un autre token, formant une généalogie d'intentions.

### 9.3 Context Windows & Prompt Caching

**Anthropic** (2024) — *Prompt Caching* : met en cache les préfixes de prompt pour réduire la latence.  
**Google Gemini** (2024) — *Context Caching* : stocke le contexte côté serveur.

Ces approches optimisent le **chargement** du contexte. Le Token d'Intention optimise sa **structure** : au lieu de compresser le contexte existant, il ne charge que ce qui est pertinent pour l'intention en cours.

> *Prompt caching dit : « rejoue plus vite le même film ». Le Token dit : « ne regarde que la scène qui t'intéresse ».*

### 9.4 Vector Databases & Similarité locale

**FAISS** (Johnson et al., 2019) — *Billion-scale similarity search with GPUs*  
**Chroma** (2023) — *The AI-native open-source embedding database*

Ces bases vectorielles sont conçues pour des millions de vecteurs. Le Mini-RAG du Token opère à l'échelle inverse : 2 à 20 vecteurs, cosine similarity native (math.Sqrt), zéro dépendance externe. C'est un **micro-index** — pas une base de données.

Un parallèle : si FAISS est une bibliothèque municipale, le Mini-RAG est le carnet de notes que vous gardez dans votre poche pendant que vous explorez les rayons.

### 9.5 Navigation structurelle & Loupe

**Tree-sitter** (2018) — parsing incrémental pour la navigation de code.  
**AST-grep** (2023) — recherche structurelle dans le code source.

La **Loupe** Parnasse applique cette idée aux formats documentaires : JSON structuré, Markdown, texte brut. Elle construit un squelette (champs, types, comptes) puis permet l'extraction par **coordonnées de balises** (`@question[3:7]`). Là où Tree-sitter navigue dans l'AST du code, la Loupe navigue dans l'AST du document.

### 9.6 Mini-langage de balisage

**@tag / @resume** — Le Jardinier Parnasse utilise un mini-langage à deux directives pour structurer la sortie des LLM. Ce n'est pas un format (JSON, YAML) mais un **contrat d'obéissance** : le LLM doit produire `@tag mot-clé` et `@resume phrase`. La simplicité radicale (parser 15 lignes) garantit la robustesse face aux variations de température.

Comparaison : les schémas JSON contraignent la forme mais explosent en complexité. Le balisage `@` contraint l'intention — le LLM est libre dans le contenu, strict dans la structure.

### 9.7 Synthèse

Le Token d'Intention se situe à l'intersection de quatre courants :

```
Mémoire agent (MemGPT)
    │
    ├── Token d'Intention ──┬── Mini-RAG local (≠ FAISS)
    │                       │
    │                       ├── Balisage @tag (≠ JSON Schema)
    │                       │
    │                       ├── Loupe structurelle (≠ grep)
    │                       │
    │                       └── Bifurcation (≠ prompt caching)
    │
RAG classique (Lewis)
```

Aucun de ces systèmes ne combine les quatre propriétés simultanément :
1. **Contexte compressé portable** (~200 tokens)
2. **Mémoire vectorielle locale** (2-20 vecteurs, 5ms)
3. **Bifurcation d'intention** (un token engendre l'autre)
4. **Purge manuelle** (l'utilisateur contrôle la durée de vie)

## 10. Au-delà du token — sept vérités

*Dépliées en conversation le 22 juillet 2026.*

### 10.1 Flambeau et témoin — un seul objet, deux phases

Le token est **flambeau** tant qu'il est tenu — continu, une seule main, la conversation en cours. Il devient **témoin** à l'instant du lâcher — discret, le point de bascule où une intention en engendre une autre. Le fork (§3.3) n'est pas une fonction séparée du token : c'est ce que le token fait naturellement quand on le lâche. Une seule matière, deux régimes temporels.

> *Tenir ou passer — c'est la même pièce, avant et après le geste.*

### 10.2 Consultation latérale — le vrai saut conceptuel

Le modèle tient le token A (conversation en cours) et interroge le mini-RAG du token B **sans jamais lâcher A**. Ce n'est ni un fork (généalogique), ni un suspend/reprendre (temporel) — c'est une requête cross-token qui laisse la possession intacte. Aucun système en prior art (MemGPT, Letta, prompt caching) ne fait cela : ils pensent tous en « un seul contexte actif à la fois ».

```
Token A (tenu)                    Token B (latéral)
  │                                  │
  ├── search_query("géométrie")      │
  │       │                          │
  │       └──→ cosine(B.vectorCache) │
  │               │                  │
  │               └── [0.82, 0.71] ←─┘
  │
  └── A toujours tenu, B intact
```

### 10.3 Le greffon Chronos/Cœur

Le token racine est le pont qui manquait entre deux temps du Parnasse. **Chronos** commit chaque nuit (froid, versionné, `.kvblob`). Le **Cœur** embed en continu (chaud, Nomic 768d, mini-RAG). Le token racine vit dans les deux : chaud pendant le tour, froid une fois clôturé — son carnet et son mini-RAG se déposent comme un commit Chronos. La greffe n'invente rien : elle nomme ce que l'architecture attendait déjà.

### 10.4 La dérive est un jugement, pas une distance

Un score cosine mesure un écart dans l'espace vectoriel. La **dérive** n'est pas spatiale — c'est un défaut de lecture : le modèle ne *reconnaît plus* que le tour courant résonne avec l'intention racine, alors que sémantiquement il pourrait encore résonner. Ce n'est pas un capteur externe à seuil qu'il faut ajouter — c'est un acte **reflexif** du modèle lui-même : il réinterprète à chaque pas, et le « retour sur les rails » est cette réinterprétation continue, pas une fusion mécanique.

### 10.5 La signature comme diaphragme

Le score cosine entre l'intention et chaque bloc du Coffre ne doit pas trancher une inclusion binaire (bloc dans le contexte / bloc exclu). Il doit **pondérer un poids d'attention graduel** :

- **Net** — diaphragme fermé, seuil de résonance élevé, peu de blocs, image précise mais étroite
- **Diffus** — diaphragme ouvert, large tolérance, beaucoup de blocs, image large mais moins définie

C'est un diaphragme, pas un filtre. La lumière passe toujours — c'est la quantité qui change.

### 10.6 Le nord immobile

Le token porte deux choses qu'il ne faut pas confondre :

- L'**@intention racine** — fixée à la création, ne doit jamais être réajustée par la boucle de résonance. C'est le **nord**.
- Le **score de résonance courant** — mobile, négocie à chaque pas avec le contenu rencontré. C'est le **phare-rouage**.

Si l'intention racine elle-même se met à jour au fil de la résonance qu'elle mesure, le système navigue vers lui-même en boucle fermée, sans extérieur. Deux points qui bougent l'un vers l'autre peuvent dériver ensemble sans qu'aucun ne détecte l'écart — parce qu'il n'y a plus de tiers fixe pour le révéler.

> *Le nord doit rester hors de la boucle qu'il mesure.*

### 10.7 KV cache à géométrie variable

Le Coffre stocke tout en blocs discrets (`.kvblob`), l'Index (`.kvidx`) sait où. Chaque bloc hérite d'un embedding thématique. À l'inférence, le token interroge son mini-RAG et l'Index du Coffre avec la même requête cosine. Les blocs dont le thème résonne sont assemblés en une **nouvelle séquence** — pas « tout charger puis élaguer », mais « composer uniquement ce qui vibre avec l'intention portée ». C'est RAG appliqué au KV cache lui-même, pas au texte source.

### 10.8 Synthèse des sept vérités

```
                    ┌── Nord immobile (@intention racine)
                    │
Flambeau/Témoin ───┤
                    │
Consultation ───────┼── Token A tient, interroge Token B
latérale            │
                    │
Greffon ────────────┼── Token = pont Chronos (froid) ↔ Cœur (chaud)
Chronos/Cœur        │
                    │
Dérive = ───────────┼── Jugement reflexif, pas capteur à seuil
interprétation      │
                    │
Signature = ────────┼── Diaphragme graduel, pas filtre binaire
diaphragme          │
                    │
KV cache ───────────┼── Composition par blocs résonnants
géométrie variable  │
                    │
                    └── Une seule pièce, deux régimes
```

## 11. Déploiement — couverture des sept vérités

*État de l'implémentation au 22 juillet 2026. ✅ = déployé, 🧠 = spécifié mais non codé, ⬜ = gap.*

### 11.1 Flambeau et témoin

| Élément | État | Fichier |
|---------|------|---------|
| Token créé (`start`) | ✅ | `api_scanner_server.go:1592` |
| Token suspendu | 🧠 | Spécifié dans le skill, pas de endpoint `suspend` |
| Token repris (`resume`) | 🧠 | Le notebook persiste en mémoire, mais pas de endpoint dédié |
| Fork (`§3.3`) | 🧠 | Spécifié, pas implémenté |
| Lâcher = fork automatique | ⬜ | Aujourd'hui le fork est explicite, pas naturel |

### 11.2 Consultation latérale

| Élément | État | Fichier |
|---------|------|---------|
| Mini-RAG local par token | ✅ | `VectorCache []CachedVector` |
| Query intra-token | ✅ | `loupe_search_query` → cosine locale |
| Query cross-token | ⬜ | Pas de paramètre `target_session` dans `search_query` |
| Token A tient, interroge B | ⬜ | Chaque appel est indépendant, pas de « possession » |

**Gap** : `loupe_search_query` pourrait accepter `target_session` pour interroger le mini-RAG d'un autre token sans changer de session active.

### 11.3 Greffon Chronos/Cœur

| Élément | État | Fichier |
|---------|------|---------|
| Token chaud (mini-RAG, carnet) | ✅ | `SearchSession` en mémoire Scanner |
| Token froid (commit Chronos) | ⬜ | Pas de persistance disque ; le token meurt avec le processus |
| Dépôt automatique à la clôture | ⬜ | `search_purge` supprime sans archiver |

**Gap** : Ajouter une fonction `search_commit` qui sérialise le token (carnet + mini-RAG) dans un blob `.kvblob` avant purge.

### 11.4 Dérive = interprétation

| Élément | État |
|---------|------|
| Détection de dérive | ⬜ Aucun mécanisme |
| Score cosine @intention vs tour courant | 🧠 Spécifié comme anti-pattern (§10.6) |
| Jugement reflexif par le modèle | ⬜ Nécessite le Reflexive RAG (non implémenté) |

**Gap** : Ce n'est pas un gap à combler par du code — c'est un principe architectural. La dérive ne se mesure pas, elle s'interprète. Aucun endpoint à ajouter.

### 11.5 Signature comme diaphragme

| Élément | État | Fichier |
|---------|------|---------|
| Cosine similarity | ✅ | `cosineSimilarity()` |
| Poids graduel (pas binaire) | 🧠 | Les scores sont retournés, mais le `top_k` est binaire |
| Paramètre de netteté | ⬜ | Pas de `aperture` ou `threshold` configurable |

**Gap** : Remplacer `top_k` par un paramètre d'ouverture `aperture` (0.0 = tout, 1.0 = seuil strict). Ou ajouter un paramètre `min_score` pour filtrer sans trancher.

### 11.6 Nord immobile

| Élément | État |
|---------|------|
| @intention racine fixée à la création | ✅ `SearchSession.Query` ne change jamais |
| Résonance courante mobile | ✅ `CachedVector.Score` mis à jour à chaque query |
| Confusion nord/phare empêchée | ✅ Architecture actuelle : `Query` est readonly |

**✅ Aucun gap** — l'architecture actuelle respecte déjà ce principe. `Query` est fixé au `start`, les scores sont volatils. Le nord ne bouge pas.

### 11.7 KV cache à géométrie variable

| Élément | État |
|---------|------|
| Coffre (`.kvblob` + `.kvidx`) | ✅ Existant (Chronos) |
| Embedding thématique par bloc | ⬜ Les blocs n'ont pas d'embedding Nomic |
| Composition par blocs résonnants | ⬜ Pas de pont token→Coffre |
| RAG appliqué au KV cache | ⬜ Concept uniquement |

**Gap majeur** : C'est le prochain chantier architectural. Nécessite :
1. Embarquer Nomic dans Chronos pour indexer les blocs
2. Ajouter `search_query` cross-Coffre (interroger l'Index du Coffre avec le mini-RAG du token)
3. Composer le contexte à partir des blocs résonnants avant l'inférence

### 11.8 Résumé

| Vérité | Implémentation |
|--------|---------------|
| Flambeau/Témoin | 🟡 Partiel (manque suspend/reprendre/fork) |
| Consultation latérale | 🔴 Gap (cross-token query) |
| Greffon Chronos/Cœur | 🔴 Gap (persistance disque) |
| Dérive = interprétation | 🟢 Principe architectural (pas de code nécessaire) |
| Signature = diaphragme | 🟡 Partiel (top_k binaire, manque aperture) |
| Nord immobile | 🟢 Déjà respecté (Query readonly) |
| KV cache variable | 🔴 Gap majeur (chantier Chronos+Nomic) |

### 11.9 Prochains chantiers (priorisés)

1. **Consultation latérale** — 1 paramètre à ajouter à `search_query` (`target_session`)
2. **Diaphragme** — remplacer `top_k` par `min_score` + `aperture`
3. **Flambeau/Témoin** — endpoints `suspend` / `resume` / `fork` 
4. **Greffon Chronos** — `search_commit` → blob `.kvblob`
5. **KV cache variable** — chantier lourd : Nomic dans Chronos + composition cross-Coffre

## 12. Licence & dépôt

MIT — [`nctahiti/Parnasse-Coeur`](https://github.com/nctahiti/Parnasse-Coeur)

Fichiers clés :
- `internal/api/api_scanner_server.go` — SearchSession, Mini-RAG, cosine similarity
- `internal/agent/tools/parnasse.go` — Outils Geppetto (loupe, loupe_query, loupe_scope...)
- `internal/agent/tools/registry.go` — Registre des outils

---

> *Le token est le fil. La session est la vue. Le mini-RAG est la mémoire. L'agent ne porte plus le poids de l'historique — il porte juste la clé.*
