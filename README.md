# ❤️ Parnasse-Cœur

> *« Tout est adressable. Les résumés montent, les précisions descendent. »*

**Backend du Parnasse Numérique** — serveur REST en Go orchestrant le stockage, la recherche sémantique (RAG), l'enrichissement automatique (Jardinier) et l'agent conversationnel (Geppetto).

---

## 🏛️ Architecture

```
cmd/main.go  ← orchestre le démarrage
  ├── Serveur API principale (:8008)
  ├── Scanner API (:9999)
  ├── MiroirWatcher (sync SD card → Serre, toutes les 15s)
  ├── Pénélope — embedder ONNX lazy-load (:8010)
  └── FreeOSMemory (toutes les 5 min)

internal/
  ├── api/          ← 30+ fichiers, endpoints HTTP (Gin)
  ├── rag/          ← moteur de recherche hybride 6 couches
  ├── agent/        ← Jardinier, Geppetto, Enricher, Boucle agentique
  ├── storage/      ← persistance (FileStorage + BoltDB)
  ├── models/       ← structures de données
  ├── contextbuilder/ ← 7 couches de contexte pour Geppetto
  ├── embedworker/  ← Pénélope (lazy load + idle shutdown 5 min)
  ├── tools/        ← outils exécutables (tag_note, search_rag, list_blocs…)
  ├── vstar/        ← parseur VStar (abandonné)
  ├── iris/         ← tokenizer géométrique (hors service)
  └── hermes/       ← gateway OpenAI (graine)
```

---

## 🕸️ La constellation et la garde du foyer (11/10/2026)

- **La constellation** : `GET /api/constellation/:note_id` — la projection lisible d'une note : les nœuds du bloc (la berge), les voisins par embedding (avec leur maison), et trois familles d'arêtes typées à poids — **fil** (précédente/suivante, par identité, la mécanique du miroir/page), **temps** (la rafale Chronos ±10 min, la même seconde = poids 1.0), **sens** (ragSimilar). Note non indexée : la constellation du fil et du temps suffit, jamais d'erreur. Sans bloc_id : scan des maisons. Le registre de la cerise viendra s'y greffer comme famille — le contrat est typé dès la naissance.
- **La garde du foyer** : l'orbite ne porte que les notes qui ont un foyer Parnasse. Les vecteurs du scanner de fichiers (SourcePath posé, maison de fichier) sont des résonances de recherche, pas des pages — un tap dessus ne doit jamais ouvrir un tiroir. Déduplication par note : une note longue = plusieurs chunks, on garde le meilleur score de chaque foyer.
- **La coche** : la voix arbitre de la correction (oracle geppetto, thinking coupé, T=0, seuil 0.60 dur) — les paroles se couchent dans la conversation Geppetto de la note.
- **La cerise et le glossaire (18/10/2026)** : la graine de la prédiction (`POST /api/prediction/proposer`) et la table des paires ratifiées (`data/coffres/glossaire-personnel.json`, nourrie au tenir par `POST /api/glossaire/ratifier`) — la boucle : la main tient, la paire se couche, le champ suivant se la voit proposer. Voir la section API.

## 🚀 Démarrage rapide

```bash
cd coeur
go build -o operateur/coeur.exe ./cmd

export DATA_PATH="F:\\Projet Parnasse\\data"
export OLLAMA_URL="http://localhost:11434"
export PORT=8000
./operateur/coeur.exe
```

**Variables d'environnement :**

| Variable | Défaut | Description |
|----------|--------|-------------|
| `DATA_PATH` | `./parnasse-data` | Racine des données (bibliothèques, notes, RAG) |
| `OLLAMA_URL` | `http://localhost:11434` | URL du serveur Ollama |
| `OLLAMA_MODEL` | `mistral` | Modèle LLM par défaut |
| `PORT` | `8008` | Port de l'API principale |
| `RAG_BUFFER_SIZE` | `256` | Buffer d'indexation RAG |

**Build tablette Android :**
```bash
GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build -o operateur/coeur-arm64-pie ./cmd
```

---

## 🌊 Les trois services

| Service | Port | Rôle |
|---------|------|------|
| **API principale** | :8008 | CRUD, RAG, Agent, Miroir, Enrichissement |
| **Scanner** | :9999 | Indexation de fichiers externes (code, docs) |
| **Pénélope** | :8010 | Embedder ONNX/GGUF local (lazy load, idle shutdown) |

---

## 🔍 RAG — Moteur de recherche hybride

Le RAG du Parnasse fusionne 4 signaux en 6 couches de scoring :

```
Couche 1 — Embedder        → vectorisation (Ollama/Pénélope/OpenAI)
Couche 2 — Index dual      → VectorStore half-precision + BM25
Couche 3 — Fusion RRF      → sem + BM25 + hierarchy + freshness
Couche 4 — Syntax Modulators → '!' = précision, '?' = diversité
Couche 5 — Cohesion Bonus  → bonus de contiguïté dans un document
Couche 6 — MMR Diversity    → élimination des doublons sémantiques
```

**Paramètre clé : `gravity`** (0.0–1.0)
- `0.0` = poésie : fraîcheur + hiérarchie dominent
- `1.0` = précision : similarité sémantique + BM25 dominent

**VectorStore** : mmap half-precision (float16, 2 bytes/dim). 103K vecteurs → 301 MB. Hot path zero-copy.

### Endpoint RAG

```
POST /api/rag/search
{
  "query": "mémoire et attention",
  "gravity": 0.5,
  "top_k": 10,
  "diversity": 0.3
}
```

---

## 🤖 Agents

### Le Jardinier — enrichissement continu

Déclenché automatiquement après chaque création/modification de note.

```
Note créée → Jardinier.Submit()
  → Découpage en sections (si > 1500 chars)
  → LLM : tags (phrases nominales) + condensed_desc
  → Sauvegarde tags + métadonnées
  → Re-indexation RAG avec contenu enrichi
  → Propagation hiérarchique → bloc → étagère
```

2 canaux : **interne** (notes) + **externe** (fichiers scannés).

### Geppetto — agent conversationnel

Agent chat avec 7 couches de contexte (Persona, Tensions, Contexte opérationnel, Vue, Historique, Prompt, +1). Boucle agentique avec outils.

```
POST /api/agent/chat
POST /api/agent/loop/stream    ← boucle agentique (SSE)
```

### L'Enricher — batch

Enrichissement complet d'une bibliothèque (bottom-up : notes → blocs → étagères).

```
POST /api/enrich/trigger?library_id=<UUID>
POST /api/agent/enrich/stream?library_id=<UUID>   ← SSE
```

### Ficelle — parseur auto-adaptatif

Le LLM enseigne au parseur à le lire. Format `||` natif, rétrocompatible `@tag`/`@resume`.

---

## 📡 Endpoints API

### CRUD hiérarchique

```
GET    /api/libraries
POST   /api/libraries
GET    /api/libraries/:lib_id
GET    /api/libraries/:lib_id/etageres
POST   /api/libraries/:lib_id/etageres
GET    /api/libraries/:lib_id/etageres/:etagere_id/blocs
POST   /api/libraries/:lib_id/etageres/:etagere_id/blocs
GET    /api/libraries/:lib_id/etageres/:etagere_id/blocs/:bloc_id/notes
POST   /api/libraries/:lib_id/etageres/:etagere_id/blocs/:bloc_id/notes
PUT    /api/libraries/:lib_id/etageres/:etagere_id/blocs/:bloc_id/notes/:note_id
DELETE /api/libraries/:lib_id/etageres/:etagere_id/blocs/:bloc_id/notes/:note_id
```

### RAG & Recherche

| Endpoint | Description |
|----------|-------------|
| `POST /api/rag/search` | Recherche hybride (sémantique + BM25 + hiérarchie) |
| `GET /api/rag/status` | État du RAG (taille index, mémoire) |
| `POST /api/rag/reindex` | Réindexation forcée |
| `GET /api/search?q=…` | Recherche full-text simple |

### Agent & IA

| Endpoint | Description |
|----------|-------------|
| `POST /api/agent/chat` | Conversation Geppetto |
| `POST /api/agent/loop/stream` | Boucle agentique (SSE, outils) |
| `GET /api/agent/memory` | Mémoire persistante |
| `GET/PUT /api/agent/settings` | Configuration agent |

### Enrichissement

| Endpoint | Description |
|----------|-------------|
| `POST /api/enrich/trigger` | Déclenchement batch (bloquant) |
| `POST /api/agent/enrich/stream` | Progression SSE |

### Miroir (pont tablette)

| Endpoint | Description |
|----------|-------------|
| `GET /api/miroir/config` | Configuration — toutes les bibliothèques avec leur étagère Miroir Standalone |
| `GET /api/miroir/blocs?library_id=` | Blocs de l'étagère Miroir d'une bibliothèque |
| `POST /api/miroir/bloc` | Le Miroir notifie un nouveau bloc → création dans Parnasse |
| `POST /api/miroir/sync` | Sync Miroir standalone → Parnasse (upsert par témoin `.miroir_temoin`) |
| `POST /api/miroir/command` | Commande Miroir (Transmutation) |
| `GET /api/miroir/state` | État courant du Miroir |

> **Témoin de boîte aux lettres** : `mirrorToSdcard()` écrit `.miroir_temoin` (timestamp UTC).  
> `miroirSync()` compare avec `note.metadata["miroir_releve"]` → upsert si la page a changé, skip sinon.  
> Pattern réutilisable documenté dans `miroir-fusion/docs/temoin-boite-aux-lettres.md`.

### Correcteur — le pont (la voix du corrigé)

Le Miroir **demande** (les labels d'une page + leur contexte), le Cœur **propose** une **liste fermée**
de candidats classés, le Miroir **sanctionne** (le geste), la ratification **remonte** (la table des
couples de lettres). Le pont ne touche jamais la page : **il propose, il n'écrit pas**.

| Endpoint | Description |
|----------|-------------|
| `POST /api/correcteur/proposer` | Propositions pour les mots d'une page — `{block_id?, note_id?, page_n?, contexte?, groupes:[{id,label,courant?}]}` → `{propositions:[{groupe,label,corrige?,confiance,provenance?,candidats:[…],silence,raison?}],moteur:{mode,cle,corpus,seuil,contexte_car}}` |

> **La voix** : `internal/correcteur` — `cle.go` (la clé de sons, portée ligne à ligne du banc),
> `coffre.go` (le Lexique 3.83 indexé au boot + SA langue **dérivée du registre**), `tri.go` (les deux
> générateurs : la clé, les voisins d'écriture), `pont.go` (l'assemblage). Tant que le coffre ne porte
> pas, la voix se **tait** (`mode: "silence"`).  
> **L'oracle** reste le banc Python (`_scripts/cle_phonetique.py`, `tri_correcteur.py`) :
> `COFFRE=<Lexique383.zip> CORPUS=<corpus_serre_brut.txt> go test ./internal/correcteur -run Epreuve -v`
> doit rendre la même clé et le même top4 — toute divergence est un **défaut de portage**.  
> ⚠️ La confiance **n'est pas un juge** : mesurée sur les pages du Capitaine, la marge n'est pas
> ordonnée avec la vérité. La voix montre la liste et le lieu du doute ; c'est le geste qui tranche.

### La cerise (la prédiction) et le glossaire personnel (18/10/2026)

La **prédiction** est la graine de la cerise : un contexte texte rend une **liste fermée** de candidats.
Quatre familles sont **typées dès la naissance** — `glossaire` (les éléments déjà validés) · `rag` (les
contenus similaires) · `fil` (la note précédente) · `capture` (la page en cours) ; seule `glossaire` est
branchée, les autres se disent muettes sans mentir (`moteur.familles`). **Côté IME la source est le
texte** : zéro phonétique, texte contre texte — le déchiffrage de l'encre reste le métier du Parnasse.

Le **glossaire personnel** (`data/coffres/glossaire-personnel.json`) : la table des couples de lettres
(le x dessiné « sc » collés, le r dessiné comme un n…) et des paires ratifiées `{lu, ecrit, famille,
source}`. La main la nourrit **au tenir** ; la prédiction lit la paire **dès le geste suivant**.

| Endpoint | Description |
|----------|-------------|
| `POST /api/prediction/proposer` | Candidats pour un contexte — `{block_id?, note_id?, contexte?, top_k?}` → `{candidats:[{texte,provenance,confiance,rang,source?,note?}],moteur:{familles,mode}}` |
| `POST /api/glossaire/ratifier` | La ratification remonte — `{paires:[{lu,ecrit,famille?,source?,note?}]}` → `{ajoutees,total}` (jamais deux fois la même, écriture atomique) |
| `GET /api/glossaire` | La table (couples + paires) pour la vigie |

### Résumés & Inspection

| Endpoint | Description |
|----------|-------------|
| `GET /api/summaries/:lib/:etagere/:bloc` | Résumés hiérarchiques (+debug) |
| `GET /api/summaries/:lib` | Résumé bibliothèque |
| `POST /api/libraries/:id/purge-deleted` | Nettoyage notes supprimées |

### Modèles & Registre

| Endpoint | Description |
|----------|-------------|
| `GET /api/models/registry` | Profils de modèles (Jardinier, Indexeur, Geppetto) |
| `PUT /api/models/registry` | Mise à jour live (sans redémarrage) |

### Workers & Debug

| Endpoint | Description |
|----------|-------------|
| `GET /api/workers` | Workers (Pénélope) |
| `GET /api/debug/llm-logs` | Buffer 100 derniers appels LLM |
| `DELETE /api/debug/llm-logs` | Vider le buffer |

### Scanner (port :9999)

| Endpoint | Description |
|----------|-------------|
| `GET /scanner/status` | État du scanner |
| `POST /scanner/start` | Démarrer le watcher |
| `POST /scanner/stop` | Arrêter le watcher |
| `POST /scanner/scan/once` | Scan manuel |
| `GET /scanner/search` | Recherche dans l'index scanner |
| `POST /scanner/config` | Configuration scanner |
| `GET /scanner/neighbors` | Voisins vectoriels |
| `GET /scanner/recent` | Fichiers récemment modifiés |

### Divers

| Endpoint | Description |
|----------|-------------|
| `GET /health` | Health check |
| `POST /api/bootstrap` | Création bibliothèques système |
| `POST /api/reorder` | Réordonner blocs/étagères |
| `POST /api/attachments` | Pièces jointes |
| `POST /api/training/*` | Entraînement (dataset, modèle) |

---

## 🧠 Architecture des données

```
Bibliothèque → Étagère → Bloc → Note (atome)
```

La **Note** est l'unité irréductible. Son ID est un UUID. Elle porte :
- `Title` — extrait du contenu
- `Content` — texte brut
- `Tags` — phrases nominales (3-6 mots)
- `Metadata` — `condensed_desc` + données d'enrichissement
- `SourceFileType` — `none`, `miroir`, `pdf`, `image`...

Chaque niveau a des **métadonnées** (tags, summary) générées par le Jardinier. Les résumés remontent (note → bloc → étagère → bibliothèque), les précisions descendent.

### Format fichier note
```
# TITLE: Ma note
# PAGE: 3
# TAGS: navigation gravitationnelle, poésie computationnelle
# CREATED: 2026-07-28T17:38:00Z
# UPDATED: 2026-07-28T17:40:00Z
# SOURCE: none
---
contenu de la note…
```

---

## 🔧 Stack technique

| Composant | Technologie |
|-----------|-------------|
| Langage | Go 1.21 |
| HTTP | Gin |
| ID | UUID v4 |
| Embeddings | Ollama / Pénélope (ONNX/GGUF) / OpenAI |
| RAG | Cosine similarity + BM25 + RRF + MMR |
| Vecteurs | Half-precision (float16) mmap |
| Stockage | FileStorage (JSON + fichiers) |
| Stemming | Snowball (français) |
| Config | `.env` + variables d'environnement |

---

## 📂 Documents internes

| Fichier | Rôle |
|---------|------|
| `MAP.md` | Carte d'orientation des packages |
| `docs/respiration-jardinier.md` | Architecture de la respiration du Jardinier |
| Chaque package a son `doc.go` | Documentation Go package-level |

---

## 🖋️ Conventions

- **Les noms simples** appartiennent au développement. L'opérationnel reçoit ses propres noms et ports (`.env`, jamais hardcodé)
- **Binaires** : `coeur.exe` (canonique), backups `.bak.YYYYMMDD-N`
- **Notes longues** découpées par sections avant passage au LLM
- **Half-precision** : vecteurs float16, hot path zero-copy
- **Tags = phrases nominales** (3-6 mots), pas des mots-clés plats
- **`python3` absent du shell ADB** : toujours traiter le JSON côté hôte
