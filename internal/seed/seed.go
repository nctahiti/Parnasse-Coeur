package seed

// ============================================================================
// seed.go — Injection du Terrier du Lapin au premier lancement
//
// Appelé par Server.Start() si le flag onboarding_done est absent.
// Une seule exécution — le flag est posé à la fin de l'injection réussie.
//
// Structure créée dans la library utilisateur (owner=user) :
//   Étagère : Le Terrier du Lapin
//     Bloc   : Le Terrier du Lapin
//       Note 1 : L'arrivée
//       Note 2 : Le Bureau
//       Note 3 : La Bibliothèque & la Porte au Loin
//       Note 4 : Les Blocs
//       Note 5 : Le Miroir
//       Note 6 : Les Sources
//       Note 7 : Parle-moi
//       Note 8 : Ce que je suis
// ============================================================================

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/nicol/parnasse-backend/internal/models"
	"github.com/nicol/parnasse-backend/internal/storage"
)

const flagFilename = "onboarding_done"

// IsDone retourne true si le Terrier a déjà été injecté.
func IsDone(dataPath string) bool {
	_, err := os.Stat(filepath.Join(dataPath, flagFilename))
	return err == nil
}

// Run injecte le Terrier du Lapin dans la library utilisateur.
// Idempotent : si le flag existe, retourne nil immédiatement.
func Run(s *storage.FileStorage, dataPath string) error {
	if IsDone(dataPath) {
		return nil
	}

	// Trouver la library utilisateur (owner=user)
	libs, err := s.ListLibraries()
	if err != nil {
		return fmt.Errorf("seed: list libraries: %w", err)
	}
	var libID string
	for _, l := range libs {
		if l.Owner == models.LibraryOwnerUser {
			libID = l.ID
			break
		}
	}
	if libID == "" {
		return fmt.Errorf("seed: aucune library utilisateur trouvée")
	}

	// Créer l'étagère
	etagere, err := s.CreateEtagere(libID, "Le Terrier du Lapin", "")
	if err != nil {
		return fmt.Errorf("seed: create étagère: %w", err)
	}

	// Créer le bloc
	bloc, err := s.CreateBloc(libID, etagere.ID, "Le Terrier du Lapin", "")
	if err != nil {
		return fmt.Errorf("seed: create bloc: %w", err)
	}

	// Créer les 8 notes dans l'ordre
	notesDef := []struct{ title, content string }{
		{"L'arrivée", noteArrivee},
		{"Le Bureau", noteBureau},
		{"La Bibliothèque & la Porte au Loin", noteBibliotheque},
		{"Les Blocs", noteBlocs},
		{"Le Miroir", noteMiroir},
		{"Les Sources", noteSources},
		{"Parle-moi", noteParleMoi},
		{"Ce que je suis", noteConfidentialite},
	}

	for i, n := range notesDef {
		if _, err := s.CreateNote(
			libID, etagere.ID, bloc.ID,
			n.title, n.content,
			i, // insertAfterIndex — ordre garanti
		); err != nil {
			return fmt.Errorf("seed: create note [%s]: %w", n.title, err)
		}
	}

	// Flag onboarding_done
	return os.WriteFile(
		filepath.Join(dataPath, flagFilename),
		[]byte(time.Now().Format(time.RFC3339)+"\n"),
		0644,
	)
}
