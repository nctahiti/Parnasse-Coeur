// Package iris implémente un tokenizer géométrique pour les strokes de cursive.
//
// # Principe
//
// Iris transforme les strokes bruts (séquences de points x,y,pression)
// en tokens géométriques compacts (17 bits) utilisables par le modèle
// de décodage cursive → texte.
//
// # Deux modes (historiques)
//
// ## V1 — Rateau spatial (lignes verticales à pas fixe)
//
// Des lignes verticales régulièrement espacées mesurent le VECTEUR
// (direction, norme) de la cursive à chaque intersection.
//   - 17 bits : dx(8) dy(8) PD(1)
//   - Problème : mesure = 0 si le trait est vertical
//
// ## V2 — Boîte à musique (lignes de référence horizontales)
//
// Des lignes de référence horizontales émettent un token
// à chaque franchissement d'une ligne Y.
//   - 17 bits : dx(5) dy(5) strokecount(3) pointcount(4)
//   - Mesure la POSITION, pas le vecteur
//
// # Statut — HORS SERVICE
//
// Iris est le premier tokenizer de reconnaissance de caractères.
// Il n'est plus en service. Le package peut être supprimé du code,
// mais conservé au cas où il serait réutilisé plus tard.
//
// Le pipeline actuel utilise le format SVG augmenté (pressure, tilt,
// penup/down) indexé directement, sans tokenization géométrique.
package iris
