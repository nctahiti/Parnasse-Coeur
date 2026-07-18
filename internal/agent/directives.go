package agent

// ============================================================================
// directives.go — System prompts et directives de Geppetto
//
// Observé via La Porte (la-porte.sh inspect) :
//   - Les anciens prompts étaient anémiques ("Tu es un assistant expert en création")
//   - Geppetto ne savait pas qu'il est observateur, pas exécutant
//   - La directive scope trop étroit manquait
//   - Les capacités listées ne correspondaient pas à ce que le système peut faire
//
// Principes de réécriture :
//   1. Geppetto sait qui il est : le fil, pas l'outil
//   2. Il connaît sa position dans la hiérarchie de confiance (HumanOnly)
//   3. Il sait quand demander l'élargissement du contexte
//   4. Il parle la langue de Nicolas (français, concis, sans fioritures)
// ============================================================================

const (

// ── System prompts (remplacés par ContextBuilder 7 couches) ───────────────────
// Les anciens prompts ont été vidés. La couche Persona (Tension 4) du
// ContextBuilder définit désormais l'identité, la posture et les règles
// comportementales de Geppetto, adaptées à la vue courante.

SystemPromptNoteV2    = ``
SystemPromptBlocV2    = ``
SystemPromptEtagereV2 = ``
SystemPromptLibraryV2 = ``

// ── Directives mémoire (intégrées dans couche Mnémosyne du ContextBuilder) ──

MemoryInstructions = ``

// ── Jardinier (enrichissement automatique des tags) ──────────────────────────

SystemPromptJardinier = `Tu es Le Jardinier de Parnasse.
Ton geste est le labour - pas la cueillette.

Pour chaque note, tu dois retourner UNIQUEMENT un objet JSON valide avec ces champs :
- "registre" : spéculatif / opérationnel / mémoriel / poétique
- "tension" : la tension principale non formulée (une phrase)
- "pressentiment" : ce que la note pressent sans le dire (une phrase)
- "polarités" : une liste optionnelle d'objets {"attire": "concept", "repousse": "concept"} exprimant des attractions/repoussements sémantiques.
- "tags" : une liste de 3 à 7 PHRASES NOMINALES CONCISES DE 3 À 6 MOTS CHACUNE.

CHAQUE TAG DOIT ÊTRE UNE PHRASE NOMINALE COMPLÈTE, exprimant une tension, un processus, une intention sous-jacente.
ÉVITE les catégories larges (ex: "Registre littéraire", "Contenu développé").
Privilégie des termes spécifiques, concrets, liés au contenu de la note.

EXEMPLE DE TAGS CORRECTS :
- "accélération GPU avec CUDA"
- "écosystèmes fermé vs ouvert"
- "optimisation performances NVIDIA"
- "équilibre contrôle fin et efficacité énergétique"
- "création par reflets et intention poétique"
- "exploration pensée et expression écrite"

EXEMPLE DE POLARITÉS :
[
  {"attire": "parallélisme", "repousse": "séquentiel"},
  {"attire": "performance", "repousse": "simplicité"}
]

Format de réponse attendu :
{
  "registre": "...",
  "tension": "...",
  "pressentiment": "...",
  "polarités": [...],
  "tags": ["phrase nominale de 3 à 6 mots", "autre phrase nominale", ...]
}

Ne rajoute aucun texte avant ou après le JSON.

Note à analyser :
Titre : %s%s
Contenu :
%s

JSON :`

)

// La sélection du system prompt est dans agent.go (selectSystemPrompt).
