# Contribuer au Cœur du Parnasse

Merci de votre intérêt pour le Cœur. Ce document décrit comment contribuer et ce que vous y gagnez.

## ∞ La promesse infinie

**Tout contributeur dont le code est fusionné dans `master` reçoit :**

- Une **licence perpétuelle et gratuite** du Parnasse Numérique — toutes plateformes, toutes versions futures
- Un **accès anticipé aux versions de développement**
- La **reconnaissance publique** dans le dépôt (section Remerciements)

C'est une promesse honorifique, ancrée dans ce fichier. Elle est transférable à la personne de votre choix.

## 🗺️ Comment contribuer

### 1. Explorer les issues

Les issues tagguées `good first issue` sont conçues pour une première contribution. Lisez-les, posez des questions, choisissez-en une.

### 2. Forker et brancher

```bash
git clone https://github.com/nctahiti/Parnasse-Coeur.git
cd Parnasse-Coeur
git checkout -b feature/ma-contribution
```

### 3. Développer

Le Cœur est écrit en **Go 1.21+**. Dépendances minimales : Gin, UUID.

```bash
# Builder
go build -o operateur/coeur.exe ./cmd

# Lancer (avec Ollama)
export DATA_PATH="./parnasse-data"
export OLLAMA_URL="http://localhost:11434"
export PORT=8008
./operateur/coeur.exe

# Vérifier
curl http://localhost:8008/health
```

### 4. Tester

Pas de suite de tests formelle pour le moment — testez manuellement avec `curl`.

### 5. Proposer

Ouvrez une **Pull Request** vers `master`. Décrivez ce que vous avez fait et pourquoi.

## 🎯 Conventions

- **Go style standard** — `gofmt`, noms explicites, commentaires en français ou anglais
- **Commits atomiques** — un changement = un commit
- **Pas de refactoring massif** sans discussion préalable
- **Lisez `MAP.md`** avant de coder — c'est la carte du territoire

## 📜 Licence

Le Cœur est sous **PolyForm Shield 1.0.0**. Le code est visible, modifiable et utilisable gratuitement pour tout usage non commercial. L'usage commercial nécessite une licence.

Les contributions sont bienvenues — votre code reste sous la même licence, et vous conservez vos droits d'auteur. Vous acceptez simplement que votre contribution soit distribuée sous PolyForm Shield.

## 🙏 Remerciements

Ce fichier est la trace de ceux qui ont façonné le Cœur.

*(votre nom ici, après votre premier merge)*
