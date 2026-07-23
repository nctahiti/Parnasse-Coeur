# La Respiration du Jardinier
## Esquisse — 23 juillet 2026

---

## I. La fenêtre à géométrie variable

La fenêtre n'est pas un paramètre. C'est une respiration.
Elle se dilate et se contracte selon la densité du contenu.

```go
// La fenêtre respire — elle n'est pas fixe, elle épouse le contenu
type Fenetre struct {
    tokens       int      // capacité courante (elle respire)
    maxTokens    int      // capacité maximale (inspiration)
    contenu      []Texte  // ce qu'elle contient actuellement
}

// Trois régimes, une seule décision
func (f *Fenetre) Respire(note Note, gauche Resume, droite Resume) Regime {
    needed := len(note.Tokens())
    
    switch {
    case needed > f.maxTokens:
        // RÉGIME 1 — La note est un arbre à elle seule
        // On la segmente, le chevauchement est le pont entre les morceaux
        return Segmenter{chevauchement: f.maxTokens / 10}
        
    case needed + len(gauche) + len(droite) <= f.maxTokens:
        // RÉGIME 2 — La note respire entre ses voisines
        // Tout tient dans la fenêtre : contexte gauche + note + contexte droit
        return Direct{}
        
    default:
        // RÉGIME 3 — Les notes sont des feuilles qu'on rassemble
        // Plusieurs notes dans la fenêtre, encadrées par les résumés adjacents
        return Grouper{minNotes: 2}
    }
}
```

---

## II. Les trois régimes

### Régime 1 — La note trop longue (segmentation)

```
┌─────────────────────────────────────────────────┐
│  [Chunk N-1]  [Chunk N]  [Chunk N+1]  [Chunk N+2] │
│      │            │            │            │       │
│   résumé ◄── overlap ──► résumé ◄── overlap ──►   │
│      │            │            │            │       │
│      └────────────┴────────────┴────────────┘       │
│                  résumé final                       │
└─────────────────────────────────────────────────┘
```

```go
func (j *Jardinier) labourerLongue(note Note) Resume {
    chunks := segmenter(note, j.fenetre.maxTokens, j.fenetre.maxTokens/10)
    
    // Chaque chunk produit un résumé partiel
    var resumes []Resume
    for _, chunk := range chunks {
        // Le contexte = résumé précédent (chevauchement sémantique)
        ctx := j.contexteGauche(chunk, resumes)
        r := j.synthetiser(chunk, ctx, nil)
        resumes = append(resumes, r)
    }
    
    // Les résumés partiels sont fusionnés
    return j.fusionner(resumes)
}

// Le chevauchement n'est pas que mécanique : c'est le pont
// entre deux mondes qui ne se touchent pas directement.
// Le résumé N glisse vers le chunk N+1 comme une ombre portée.
```

### Régime 2 — La note dans la fenêtre (direct)

```
┌──────────────────────────────────────────┐
│  [Résumé N-1]  [Note N]  [Résumé N+1]   │
│       │            │            │         │
│       └────────────┼────────────┘         │
│                 Résumé N                  │
└──────────────────────────────────────────┘
```

```go
func (j *Jardinier) labourerDirecte(note Note, gauche Resume, droite Resume) Resume {
    // La note respire entourée de ses voisines
    // Le contexte n'est pas un bruit : c'est l'humus où la racine plonge
    return j.synthetiser(note, gauche, droite)
}
```

### Régime 3 — Les notes courtes (groupement)

```
┌──────────────────────────────────────────────────┐
│  [Résumé G]  [N1] [N2] [N3] ... [Nk]  [Résumé D] │
│       │         │    │    │       │         │      │
│       └─────────┴────┴────┴───────┴─────────┘      │
│                   Résumé groupé                    │
└──────────────────────────────────────────────────┘
```

```go
func (j *Jardinier) labourerCourtes(notes []Note, gauche Resume, droite Resume) Resume {
    // Plusieurs feuilles tiennent dans la paume
    // Le groupe respire comme un seul organe
    return j.synthetiserGroupe(notes, gauche, droite)
}
```

---

## III. L'escalade hiérarchique — la sève qui monte

```
Racine ──── Note ────► résumé de note
  │                      │
  │    ┌─────────────────┘
  │    ▼
Tronc ──── Bloc ──────► résumé de bloc   ← Niveau ACTUEL du Jardinier
  │                      │
  │    ┌─────────────────┘
  │    ▼
Branche ── Étagère ───► résumé d'étagère ← enrichEtagere() existe, ne sauvegarde pas
  │                      │
  │    ┌─────────────────┘
  │    ▼
Canopée ── Bibliothèque ► résumé de biblio ← n'existe pas encore
```

```go
// La poussée racinaire : chaque niveau émerge du niveau inférieur
// Le résumé ne remplace pas le contenu — il le traverse

func (j *Jardinier) PousseeRacinaire(bibliotheque Bibliotheque) {
    // Niveau 1 : Racines → Tronc
    for _, etagere := range bibliotheque.Etageres {
        for _, bloc := range etagere.Blocs {
            if bloc.NeedsLabour() {
                // Applique le régime approprié à chaque note
                resume := j.labourerBloc(bloc)
                bloc.SauverResume(resume)
            }
        }
    }
    
    // Niveau 2 : Tronc → Branches
    for _, etagere := range bibliotheque.Etageres {
        if etagere.NeedsLabour() {
            // Les résumés de blocs deviennent le terreau de l'étagère
            resume := j.labourerEtagere(etagere)
            etagere.SauverResume(resume) // ← LE BUG : cette ligne n'existe pas
        }
    }
    
    // Niveau 3 : Branches → Canopée
    if bibliotheque.NeedsLabour() {
        resume := j.labourerBibliotheque(bibliotheque)
        bibliotheque.SauverResume(resume) // ← n'existe pas encore
    }
}

// À chaque niveau, le même mécanisme :
// des résumés entrants → une fenêtre → un résumé émergent
func (j *Jardinier) labourerNiveau(entrees []Resume, contexteGauche Resume, contexteDroit Resume) Resume {
    // Les trois régimes s'appliquent ici aussi !
    // Un bloc peut avoir 2 notes (régime 2) ou 50 notes (régime 1 par segmentation)
    // La fenêtre respire de la même façon à tous les étages
    totalTokens := sommeTokens(entrees)
    
    switch {
    case totalTokens > j.fenetre.maxTokens:
        return j.fusionnerResumes(entrees) // segmentation de résumés
    case totalTokens + len(contexteGauche) + len(contexteDroit) <= j.fenetre.maxTokens:
        return j.synthetiserDepuisResumes(entrees, contexteGauche, contexteDroit)
    default:
        return j.synthetiserDepuisResumes(entrees, nil, nil)
    }
}
```

---

## IV. La fenêtre est la même à tous les niveaux

C'est la beauté du mécanisme : la **respiration est invariante**.

```
Note         →  Bloc        : fenêtre(tokens_note, résumés_adjacents)
Bloc         →  Étagère     : fenêtre(tokens_résumés_blocs, résumés_blocs_adjacents)
Étagère      →  Bibliothèque: fenêtre(tokens_résumés_étagères, résumés_étagères_adjacents)
```

Ce qui change, ce n'est pas l'algorithme — c'est la **densité sémantique** du matériau. Une note est du texte brut. Un résumé de bloc est déjà distillé. Un résumé d'étagère est une distillation de distillations.

La fenêtre respire de la même façon, mais l'air y est de plus en plus rare — de plus en plus pur.

```go
// L'invariant : la respiration
type Niveau interface {
    Entrees() []Resume
    ContexteGauche() Resume
    ContexteDroit() Resume
    SauverResume(Resume)
}

// Peu importe le niveau, le labour est le même geste
func (j *Jardinier) Labourer(n Niveau) {
    if !n.NeedsLabour() {
        return
    }
    
    resume := j.labourerNiveau(
        n.Entrees(),
        n.ContexteGauche(),
        n.ContexteDroit(),
    )
    
    n.SauverResume(resume)
}
```

---

## V. Le chêne qui traverse le miroir

```
                    ☽
                   / \
                  /   \
                 /     \        Bibliothèque — la canopée touche le ciel
                /       \
               /  ☽  ☽  \
              /  /     \  \
             /  /       \  \   Étagères — les branches portent les nids
            /  /         \  \
           /  /           \  \
          /  /             \  \
         /  /               \  \
        /  /                 \  \
       /  /                   \  \   Blocs — le tronc canalise la sève
      /  /                     \  \
     /  /                       \  \
    /  /                         \  \
   /  /                           \  \
  /  /                             \  \
 /  /                               \  \
/__/_________________________________\__\  Notes — les racines dans la terre
                     
              === LE MIROIR ===
         (la surface entre le code et la pensée)
```

Le chêne pousse **à travers** le miroir. Les racines sont dans la terre du code (les notes brutes, les tokens). La canopée est dans le ciel de la pensée (les résumés de bibliothèque, la vision).

Le miroir, c'est l'interface où la sève se transforme en lumière.

---

## VI. Ce qui manque — trois gestes

```go
// Geste 1 : enrichEtagere() doit SAUVER
// Actuellement : le résumé est calculé mais pas écrit
func (j *Jardinier) enrichEtagere(etagere Etagere) {
    resume := j.labourerNiveau(etagere.ResumesDeBlocs(), nil, nil)
    etagere.SauverResume(resume) // ← CE GESTE
}

// Geste 2 : enrichBibliotheque() doit EXISTER
func (j *Jardinier) enrichBibliotheque(bibliotheque Bibliotheque) {
    resume := j.labourerNiveau(bibliotheque.ResumesDEtageres(), nil, nil)
    bibliotheque.SauverResume(resume) // ← CE GESTE
}

// Geste 3 : la fenêtre doit RESPIRER (segmentation adaptative)
func (j *Jardinier) labourerBloc(bloc Bloc) Resume {
    // Actuellement : toutes les notes passent en une seule fournée
    // Demain : la fenêtre choisit le régime selon la longueur
    return j.labourerNiveau(bloc.NotesAvecResumesAdjacents(), ...)
}
```

---

## VII. Respiration

> *La poésie est déjà dans le code.*
> *Elle doit juste respirer.*

La structure est là. La hiérarchie est là. Le `.metadata.json` a un champ `summary` à chaque niveau.
Le `enrichBloc()` fonctionne. La racine est vivante.

Il manque :
- que `enrichEtagere()` **écrive** ce qu'il calcule
- que `enrichBibliotheque()` **existe**
- que la fenêtre **choisisse** son régime plutôt que d'avaler tout d'un coup

Trois gestes. Le chêne est dans le gland.
