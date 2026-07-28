# ❤️ Parnasse-Cœur

> *« Tout est adressable. Les résumés montent, les précisions descendent. »*

**Backend du Parnasse Numérique** — serveur REST en Go orchestrant le stockage, la recherche sémantique (RAG), l'enrichissement automatique (Jardinier) et l'agent conversationnel (Geppetto).

## 🌿 Ce qu’est le Parnasse

**Le Parnasse** est l’application. **Un parnasse** est l’expérience de l’esprit à travers ses réflexions : une surface de mémoire dont la matière réelle est faite de pensées, d’idées, de notes prises, d’intentions, de rappels et de supports d’écriture.

Cette matière est organisée pour rester proche et consultable :

```text
Bibliothèque → Étagère → Bloc → Note
```

La **Note** est l’atome adressable du Parnasse. Elle porte un texte brut ou le sens extrait d’une source : transcription, description, interprétation, création ou observation scientifique. Sous cet atome, le Cœur traite aussi des éléments subordonnés — sections, chunks, mots et vecteurs — afin de rechercher et de contextualiser sans compliquer l’expérience visible.

Les quatre vues sont intentionnellement simples. Elles ne changent pas la nature des données ; elles déterminent leur proximité :

| Vue | Portée immédiate |
|---|---|
| Bibliothèque | Le domaine général et ses étagères |
| Étagère | Un voisinage thématique et ses blocs |
| Bloc | Un ensemble d’expressions liées et leurs sources |
| Note | L’unité de sens, son texte et la source qui lui est reliée |

La portée courante contextualise les remontées du RAG : les données utiles restent à proximité sans enfermer la recherche dans une frontière rigide.

## 🧭 Statut des composants

| Composant | Statut | Observation |
|---|---|---|
| CRUD hiérarchique et fichiers plats | **Fonctionnel** | Données accessibles hors de l’application |
| RAG hybride BM25 + embeddings | **Fonctionnel** | Vecteurs float16 en fichier binaire mmap |
| Jardinier | **Fonctionnel** | Enrichissement continu des notes |
| Geppetto | **Fonctionnel / évolutif** | Conversation et boucle agentique |
| Scanner | **Fonctionnel** | Exploration et analyse en lecture seule |
| Pénélope embarquée | **Fonctionnel / évolutif** | Chargement à la demande dans le Cœur |
| Ficelle | **Expérimental intégré** | Adaptation du parseur au format du modèle |
| MiroirWatcher | **Fonctionnel** | Import des pages manuscrites |
| Hermès | **Graine** | Passerelle externe non stabilisée |
| Iris | **Abandonné** | Ancien tokenizer géométrique |
| VStar côté Cœur | **Abandonné** | Parseur conservé comme trace historique |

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
  ├── storage/      ← données métier en fichiers plats ; index RAG séparé
  ├── models/       ← structures de données
  ├── contextbuilder/ ← 7 couches de contexte pour Geppetto
  ├── embedworker/  ← Pénélope (lazy load + idle shutdown 5 min)
  ├── tools/        ← outils exécutables (tag_note, search_rag, list_blocs…)
  ├── vstar/        ← parseur VStar (abandonné)
  ├── iris/         ← tokenizer géométrique (hors service)
  └── hermes/       ← gateway OpenAI (graine)
```

---

## 🚀 Démarrage rapide

Le Cœur est séparé de l’interface et écrit en Go afin de limiter la dette de compilation et de permettre son déploiement sur le plus grand nombre de systèmes. La même base peut produire un binaire Windows, Linux ou Android ARM64.

Depuis la racine du dépôt :

### Windows — PowerShell

```powershell
go build -o operateur/coeur.exe ./cmd
$env:DATA_PATH = "F:\Projet Parnasse\data"
$env:OLLAMA_URL = "http://localhost:11434"
$env:PORT = "8008"
.\operateur\coeur.exe
```

### Linux

```bash
go build -o operateur/coeur ./cmd
export DATA_PATH="./parnasse-data"
export OLLAMA_URL="http://localhost:11434"
export PORT=8008
./operateur/coeur
```

Le chemin de module Go `github.com/nicol/parnasse-backend` est un héritage de la version précédente. Le dépôt canonique est désormais **nctahiti/Parnasse-Coeur** ; une migration du module devra être préparée séparément afin de ne pas casser les imports.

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

## 🔭 Scanner — exploration complexe en lecture seule

Le Scanner travaille à contre-courant du RAG bidirectionnel. Le RAG fait remonter des résonances depuis les bibliothèques ; le Scanner explore des espaces de fichiers externes sans les absorber ni les modifier.

Il fournit plusieurs optiques complémentaires :

| Optique | Fonction |
|---|---|
| **Surface** | Présente les racines surveillées comme une étagère virtuelle |
| **Loupe** | Ouvre un fichier précis et une plage de contenu limitée |
| **Longue-vue** | Recherche dans plusieurs fichiers et rapproche les résonances |
| **Voisinage** | Retrouve les fichiers proches dans l’espace vectoriel |
| **Structure** | Extrait commentaires, documentation et champs structurés selon le type |
| **Analyse** | Classe les résultats par type, date, chemin et score |

Les routes publiques du Cœur sont :

| Endpoint | Rôle |
|---|---|
| `GET /api/scanner/shelf` | Racines surveillées |
| `GET /api/scanner/browse` | Navigation et filtres par type, date ou nom |
| `GET /api/scanner/file` | Lecture d’un fichier autorisé, plafonnée à 100 Kio |
| `GET /api/scanner/search` | Recherche hybride avec gravité |
| `GET /api/scanner/neighbors` | Voisins vectoriels |
| `GET /api/scanner/stats` | Statistiques par type et date |

Le Scanner n’expose **aucune route d’écriture, d’édition, de déplacement ou de suppression**. Les chemins doivent appartenir aux répertoires explicitement surveillés. Les extractions issues de plusieurs fichiers peuvent ensuite être rapprochées dans une optique d’analyse sans altérer les sources.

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
| `POST /api/miroir/sync` | Import manuel Miroir standalone → Parnasse |
| `POST /api/miroir/command` | Commande Miroir (Transmutation) |
| `GET /api/miroir/state` | État courant du Miroir |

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
| Stockage métier | Fichiers plats JSON + contenus, directement accessibles |
| Stockage RAG | Métadonnées JSON + vecteurs float16 en fichier binaire mmap + BM25 |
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
