// Package storage gère la persistance des données Parnasse.
//
// # Hiérarchie de stockage
//
// La donnée est organisée en 4 niveaux, qui sont à la fois une structure
// physique (chemins de fichiers) et un adressage sémantique :
//
//   Bibliothèque → Étagère → Bloc → Note (atome)
//
// Chaque niveau porte des métadonnées (tags, summary, titre) qui permettent
// la navigation gravitationnelle sans ouvrir le niveau inférieur.
//
// # Deux moteurs de stockage
//
// ## FileStorage (stockage principal)
//
// Stocke notes et métadonnées dans un répertoire dataPath organisé comme :
//   {dataPath}/
//     libraries.json          ← index des bibliothèques
//     {libraryID}/
//       meta.json             ← métadonnées de la bibliothèque
//       etageres.json         ← index des étagères
//       {etagereID}/
//         meta.json           ← métadonnées de l'étagère
//         blocs.json          ← index des blocs
//         {blocID}/
//           meta.json         ← métadonnées du bloc
//           notes.json        ← index des notes (ordre + métadonnées)
//           notes/
//             {noteID}.json   ← contenu complet de la note
//
// Les tags et les résumés enrichis par le Jardinier sont stockés dans
// les meta.json de chaque niveau et dans le fichier notes.json.
//
// ## Stockage RAG séparé
//
// Les embeddings ne sont pas stockés dans BoltDB. Le RAG conserve :
//   - les vecteurs float16 dans un fichier binaire mappé en mémoire ;
//   - les métadonnées de chunks dans un fichier JSON séparé ;
//   - l'index BM25 dans la couche rag.
//
// Cette séparation garde les données métier lisibles et portables tout en
// permettant un chemin de recherche vectorielle compact et performant.
//
// # Résumés hiérarchiques
//
// Chaque niveau peut résumer vers le haut :
//   - Bloc.Summary = synthèse des condensed_desc de ses notes
//   - Etagère.Summary = synthèse des Bloc.Summary
//   - Bibliothèque.Summary = synthèse des Etagère.Summary
//
// Les condensed_desc sont stockés dans Note.Metadata["condensed_desc"]
// et générés par le Jardinier.
//
// # Notes importantes
//
// - createNote n'applique pas les tags directement (champ Tags ignoré).
//   Les tags sont appliqués via un appel SaveNote séparé ou via tag_note.
// - L'ordre des notes dans un bloc est maintenu via un index séquentiel.
// - insert_after permet d'insérer à une position spécifique (append par défaut).
package storage
