// Package models définit les structures de données fondamentales de Parnasse.
//
// # L'atome — Note
//
// La Note est l'unité irréductible de pensée.
//   - ID : identifiant unique (UUID)
//   - Title : titre de la note
//   - Content : contenu texte brut (pas de formatage enrichi)
//   - Tags : liste de chaînes (phrases nominales, 3-6 mots)
//   - Metadata : map[string]interface{} pour les données d'enrichissement
//   - SourceFileType : type de fichier source (si importé)
//   - CreatedDate / UpdatedDate : timestamps ISO
//
// Une note peut être vide (Content = "") — c'est un placeholder qui sera
// enrichi plus tard. Le Jardinier ne traite pas les notes vides.
//
// # Hiérarchie
//
//   Library → Etagere → Bloc → Note
//
// Chaque niveau a :
//   - Un ID unique (UUID)
//   - Un titre
//   - Des tags (enrichis par le Jardinier)
//   - Un Summary (généré par le Jardinier)
//   - Une date de modification
//
// # Tags comme phrases nominales
//
// Les tags ne sont pas des mots-clés plats. Ce sont des phrases nominales
// de 3 à 6 mots qui nomment des tensions, processus ou intentions.
// Exemple : "navigation gravitationnelle de l'attention"
// Plutôt que : "navigation"
//
// Cette convention, imposée par le prompt du Jardinier, permet au RAG
// de créer des connexions sémantiques plus riches que des tags isolés.
//
// # Conventions
//
// - Tous les IDs sont des UUID v4 (sauf notes importées du filesystem
//   qui utilisent "file:///" + chemin absolu)
// - Les timestamps sont en ISO 8601 (string)
// - Les métadonnées ne sont pas typées — access via type assertion
package models
