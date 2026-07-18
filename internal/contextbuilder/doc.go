// Package contextbuilder construit le contexte enrichi pour Geppetto.
//
// # Les 7 couches de contexte
//
// Geppetto reçoit un contexte construit en 7 couches superposées,
// qui transforment la requête utilisateur en un prompt système complet :
//
// ## Couche 1 — Persona
//
// Identité de Geppetto (qui il est, comment il répond).
// Chargé depuis un fichier de configuration, pas du code.
//
// ## Couche 2 — Tensions irrationnelles
//
// Tensions actives du projet. Ce ne sont pas des bugs mais des
// contradictions non résolues qui alimentent la réflexion.
// Extraites par le Jardinier, servies à Geppetto.
//
// ## Couche 3 — Contexte opérationnel
//
// État actuel : quels services tournent, quelle est la mémoire disponible,
// quels embeddings sont chargés, etc.
//
// ## Couche 4 — Contexte de la vue
//
// Ce que l'utilisateur regarde actuellement : bibliothèque, étagère, bloc,
// note spécifique. Détermine l'ancrage de la réponse.
//
// ## Couche 5 — Historique des conversations
//
// Les N dernières interactions avec Geppetto, extraites du store mémoire.
//
// ## Couche 6 — Prompt utilisateur
//
// La requête brute de l'utilisateur, nettoyée mais non transformée.
//
// ## Couche 7 — +1 inconnue
//
// Une couche non encore identifiée (résiduelle dans le code).
// Potentiellement : instructions spécifiques au mode en cours.
//
// # Budget tokens
//
// Le ContextBuilder alloue un budget token par couche selon des ratios
// configurables. Par défaut, la couche utilisateur a le plus gros budget.
// Les couches les plus anciennes de l'historique sont tronquées en premier.
//
// # Prompt misalignment
//
// Le fichier directives.go contient SystemPromptJardinier qui définit
// un format JSON complexe (registre, tension, pressentiment, polarités).
// Ce prompt est utilisé par Geppetto via ContextBuilder, PAS par le
// Jardinier (qui a son propre prompt dans jardinier.go).
//
// Voir agent/doc.go pour la distinction entre les deux agents.
package contextbuilder
