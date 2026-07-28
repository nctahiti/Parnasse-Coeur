# MAP.md — Carte d’orientation du Cœur

> Tout est adressable. Les résumés montent, les précisions descendent.

Mise à jour : 28 juillet 2026.

## Principe

Le Cœur est le backend du Parnasse Numérique. Il reçoit du texte brut et produit ou utilise des vecteurs d’embedding. Il ne doit pas dépendre de la forme visuelle des sources : le PDF, l’image, l’audio ou la page manuscrite sont reliés à une note qui en porte le sens.

```text
Bibliothèque → Étagère → Bloc → Note → chunks → mots
```

La note reste l’atome adressable. Les chunks et les mots lui sont subordonnés pour l’indexation, BM25, les embeddings et l’enrichissement génératif.

## Carte des packages

```text
cmd/
└── main.go
    ├── API principale :8008
    ├── Scanner :9999
    ├── MiroirWatcher
    └── gestion mémoire

internal/
├── api/             routes HTTP et assemblage des services
├── rag/             embeddings, BM25, RRF, gravité, cohésion et MMR
├── agent/           Jardinier, Geppetto, Enricher et Ficelle intégrée
├── storage/         bibliothèques et notes en fichiers plats
├── models/          structures Bibliothèque, Étagère, Bloc et Note
├── contextbuilder/  contexte de Geppetto
├── embedworker/     Pénélope embarquée et chargement à la demande
├── tools/           actions autorisées aux agents dans le Parnasse
├── config/          configuration
├── etabli/          espace de travail de Geppetto
├── hermes/          graine de passerelle OpenAI
├── iris/            ancien tokenizer géométrique, hors service
└── vstar/           ancien parseur V★ côté Cœur, abandonné
```

## Flux principal d’une note

```text
Création ou modification
        ↓
FileStorage écrit les fichiers plats
        ├── Indexer découpe en chunks
        │       ├── embedding
        │       ├── vecteur float16 mmap
        │       └── index BM25
        └── Jardinier enrichit
                ├── intentions / tags
                ├── condensed_desc
                └── propagation bloc → étagère → bibliothèque
```

Les fichiers plats sont intentionnels : ils rendent les données portables, inspectables et accessibles depuis l’extérieur du programme. Les embeddings ne sont pas stockés dans BoltDB. Le VectorStore les conserve dans un fichier binaire half-precision mappé en mémoire ; les métadonnées demeurent séparées et BM25 complète la recherche lexicale.

## RAG bidirectionnel

Le contenu des bibliothèques alimente le RAG. Les résultats remontent en fonction de la requête, de la gravité et de la portée de la vue utilisateur.

```text
Vue courante + requête
        ↓
embedding + BM25
        ↓
RRF + hiérarchie + fraîcheur
        ↓
cohésion + diversité MMR
        ↓
notes et sources adressables
```

La portée n’est pas une prison : elle rapproche certains contenus sans empêcher les résonances plus lointaines.

## Scanner — exploration externe

Le Scanner est une étagère virtuelle en lecture seule sur des répertoires autorisés.

```text
Répertoires surveillés
        ├── browse : structure, types et dates
        ├── file : lecture plafonnée
        ├── search : recherche hybride
        ├── neighbors : proximité vectorielle
        └── stats : classement et distribution
```

Il sait traiter le texte, le Markdown, le JSON et de nombreux langages de programmation. Pour le code, il peut extraire commentaires et documentation ou inclure le contenu complet selon la configuration. Il ne possède aucune fonction de modification, déplacement ou suppression des fichiers sources.

Le Scanner explore ; le Jardinier peut ensuite enrichir les représentations indexées sans écrire dans les fichiers observés.

## Services et statuts

| Élément | Statut | Frontière |
|---|---|---|
| FileStorage | Fonctionnel | Données métier en fichiers plats |
| RAG hybride | Fonctionnel | Recherche dans les représentations indexées |
| Jardinier | Fonctionnel | Enrichissement continu |
| Geppetto | Fonctionnel / évolutif | Agent conversationnel |
| Scanner | Fonctionnel | Exploration externe en lecture seule |
| Pénélope embarquée | Fonctionnel / évolutif | Embeddings locaux |
| Ficelle intégrée | Expérimental | Parsing adapté au modèle |
| MiroirWatcher | Fonctionnel | Import de pages manuscrites |
| Hermès | Graine | Passerelle externe |
| Iris | Abandonné | Trace de recherche |
| VStar côté Cœur | Abandonné | Le format vivant appartient au Miroir |

## Ports

| Port | Service |
|---|---|
| 8008 | API principale du Cœur |
| 9999 | service d’indexation Scanner |
| 8010 | Pénélope lorsqu’elle est réveillée |

Les ports opérationnels peuvent être configurés. Les noms simples appartiennent au développement ; le déploiement reçoit ses variables et ses chemins propres.

## Documents à consulter ensuite

- `README.md` : vision, démarrage et API publique.
- `internal/rag/doc.go` : détail des six couches du RAG.
- `internal/storage/doc.go` : organisation des fichiers métier.
- `internal/api/api_scanner.go` : étagère virtuelle en lecture seule.
- `docs/respiration-jardinier.md` : respiration et propagation du Jardinier.
- Les `doc.go` de chaque package : contrats locaux.

## Dette documentaire connue

- Le module Go porte encore le nom historique `github.com/nicol/parnasse-backend`.
- Les routes expérimentales doivent continuer à être marquées comme telles.
- Les contrats entre Cœur, Miroir, Chronos, Ficelle et Pénélope doivent être rassemblés dans une carte d’écosystème commune.
