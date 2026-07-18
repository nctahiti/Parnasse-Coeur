// Package seed implémente l'injection initiale "Le Terrier du Lapin".
//
// # Principe
//
// Au premier lancement du Cœur, si le flag onboarding_done est absent,
// le package seed crée une bibliothèque d'accueil avec 4 notes qui
// présentent Parnasse à l'utilisateur.
//
// C'est un parcours initiatique : un tutorial narratif qui introduit
// les concepts de Parnasse par l'immersion.
//
// Exécution unique : le flag est posé à la fin de l'injection réussie.
//
// # Structure créée
//
//   Étagère : Le Terrier du Lapin
//     Bloc   : Le Terrier du Lapin
//       Note 1 : L'arrivée
//       Note 2 : Le Bureau
//       Note 3 : La Bibliothèque & la Porte au Loin
//       Note 4 : Les Blocs
//
// # Prise en main par l'agent
//
// Après les notes d'introduction, l'agent (Geppetto) doit reprendre
// la main pour guider l'utilisateur. Cette mécanique de passation
// n'est pas encore implémentée.
//
// # Dépendances
//
// Le seed dépend de la normalisation de l'interface Flutter avant de
// pouvoir être finalisé avec les bonnes informations et un onboarding
// agent complet.
//
// # Inspiration
//
// Référence au terrier du lapin d'Alice au Pays des Merveilles.
//
// # Technique
//
// content.go : textes des notes d'introduction (~10 KB)
// seed.go    : logique d'injection + flag onboarding_done
package seed
