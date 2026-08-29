package storage

// system_shelves.go — Étagères système et gravité contextuelle
//
// Architecture :
//   Bureau       (order=0, épinglée en tête)  — espace de travail par défaut
//   Blocs perdus (order=MaxInt32, épinglée en queue) — blocs sans étagère parente
//
// Chaque étagère possède un bloc tas (se matérialise à la première chute).
// Exception : Blocs perdus n'a pas de tas (reçoit uniquement des blocs entiers).
// Fallback terminal : si une note n'a nulle part où aller → Bureau.tas.

import (
	"math"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/nicol/parnasse-backend/internal/models"
)

const (
	SysTitleBureau      = "bureau"
	SysTitleMiroir      = "miroir"   // sas de transit — captures externes, "of Parnasse"
	SysTitleBlocsPerdus = "blocs-perdus"
	SysTitleTas         = "tas"

	SysOrderBureau      = 0
	SysOrderMiroir      = 1             // juste après Bureau
	SysOrderBlocsPerdus = math.MaxInt32
)

// EnsureSystemShelves garantit l'existence de Bureau et Blocs perdus.
// Idempotent — appelé au démarrage du serveur pour chaque bibliothèque.
func (fs *FileStorage) EnsureSystemShelves(libraryID string) error {
	etageres, err := fs.ListEtageres(libraryID)
	if err != nil {
		return err
	}

	hasBureau, hasMiroir, hasBlocsPerdus := false, false, false
	for _, e := range etageres {
		switch e.Title {
		case SysTitleBureau:
			hasBureau = true
		case SysTitleMiroir:
			hasMiroir = true
		case SysTitleBlocsPerdus:
			hasBlocsPerdus = true
		}
	}

	if !hasBureau {
		if err := fs.createSystemShelf(libraryID, SysTitleBureau, SysOrderBureau); err != nil {
			return err
		}
	}
	if !hasMiroir {
		if err := fs.createSystemShelf(libraryID, SysTitleMiroir, SysOrderMiroir); err != nil {
			return err
		}
	}
	if !hasBlocsPerdus {
		if err := fs.createSystemShelf(libraryID, SysTitleBlocsPerdus, SysOrderBlocsPerdus); err != nil {
			return err
		}
	}
	return nil
}

func (fs *FileStorage) createSystemShelf(libraryID, title string, order int) error {
	id := uuid.New().String()
	e := models.Etagere{
		ID:          id,
		LibraryID:   libraryID,
		Title:       title,
		Order:       order,
		CreatedDate: time.Now(),
		UpdatedDate: time.Now(),
	}
	if err := os.MkdirAll(fs.etagereDir(libraryID, id), 0755); err != nil {
		return err
	}
	return fs.SaveEtagereMetadata(e)
}

// FindSystemShelf retourne l'ID de l'étagère système identifiée par son titre interne.
func (fs *FileStorage) FindSystemShelf(libraryID, sysTitle string) (string, error) {
	etageres, err := fs.ListEtageres(libraryID)
	if err != nil {
		return "", err
	}
	for _, e := range etageres {
		if e.Title == sysTitle {
			return e.ID, nil
		}
	}
	return "", nil
}

// EnsureTas garantit l'existence du bloc Tas dans une étagère.
// Se matérialise à la première utilisation. Retourne l'ID du bloc Tas.
// ⚠️ RIME RÉUNIE (29/08/2026) : reconnaît le titre canonique (SysTitleTas)
// ET la catégorie « tas » (le dépôt du Parnasse crée « * Tas »/cat=tas) —
// une seule rime, jamais deux Tas dans la même étagère.
func (fs *FileStorage) EnsureTas(libraryID, etagereID string) (string, error) {
	blocs, err := fs.ListBlocs(libraryID, etagereID)
	if err != nil {
		return "", err
	}
	for _, b := range blocs {
		if b.Title == SysTitleTas || b.Category == "tas" {
			return b.ID, nil
		}
	}
	bloc, err := fs.CreateBloc(libraryID, etagereID, SysTitleTas, "system")
	if err != nil {
		return "", err
	}
	return bloc.ID, nil
}

// MigrateBlocNotes déplace toutes les notes d'un bloc vers le __tas__ d'une étagère cible.
func (fs *FileStorage) MigrateBlocNotes(libraryID, srcEtagereID, srcBlocID, dstEtagereID string) error {
	notes, err := fs.ListNotes(libraryID, srcEtagereID, srcBlocID)
	if err != nil {
		return err
	}
	if len(notes) == 0 {
		return nil
	}
	tasID, err := fs.EnsureTas(libraryID, dstEtagereID)
	if err != nil {
		return err
	}
	for _, note := range notes {
		if _, err := fs.MoveNote(
			libraryID, srcEtagereID, srcBlocID, note.ID,
			libraryID, dstEtagereID, tasID, -1,
		); err != nil {
			return err
		}
	}
	return nil
}

// SoftDeleteBloc masque un bloc (préfixe '.' sur son dossier) et migre ses notes
// vers le __tas__ de son étagère parente.
// Exception : si le bloc est dans Blocs perdus → fallback Bureau.__tas__.
func (fs *FileStorage) SoftDeleteBloc(libraryID, etagereID, blocID string) error {
	dstEtagereID := etagereID
	if bpID, _ := fs.FindSystemShelf(libraryID, SysTitleBlocsPerdus); bpID == etagereID {
		if bureauID, _ := fs.FindSystemShelf(libraryID, SysTitleBureau); bureauID != "" {
			dstEtagereID = bureauID
		}
	}
	if err := fs.MigrateBlocNotes(libraryID, etagereID, blocID, dstEtagereID); err != nil {
		return err
	}
	src := fs.blocDir(libraryID, etagereID, blocID)
	dst := fs.blocDir(libraryID, etagereID, "."+blocID)
	return os.Rename(src, dst)
}

// SoftDeleteEtagere masque une étagère et migre ses blocs vers Blocs perdus.
// Le tas local est dissous : ses notes remontent dans Bureau.tas.
func (fs *FileStorage) SoftDeleteEtagere(libraryID, etagereID string) error {
	bpID, _ := fs.FindSystemShelf(libraryID, SysTitleBlocsPerdus)
	bureauID, _ := fs.FindSystemShelf(libraryID, SysTitleBureau)

	blocs, _ := fs.ListBlocs(libraryID, etagereID)
	for _, bloc := range blocs {
		if bloc.Title == SysTitleTas {
			// __tas__ local → ses notes remontent dans Bureau.__tas__
			if bureauID != "" {
				_ = fs.MigrateBlocNotes(libraryID, etagereID, bloc.ID, bureauID)
			}
			continue
		}
		// Déplace le bloc vers Blocs perdus
		if bpID != "" {
			_ = fs.moveBlocToShelf(libraryID, etagereID, bloc.ID, bpID)
		}
	}

	src := fs.etagereDir(libraryID, etagereID)
	dst := fs.etagereDir(libraryID, "."+etagereID)
	return os.Rename(src, dst)
}

// moveBlocToShelf déplace physiquement un bloc vers une autre étagère.
func (fs *FileStorage) moveBlocToShelf(libraryID, srcEtagereID, blocID, dstEtagereID string) error {
	bloc, err := fs.LoadBlocMetadata(libraryID, srcEtagereID, blocID)
	if err != nil {
		return err
	}
	src := fs.blocDir(libraryID, srcEtagereID, blocID)
	dst := fs.blocDir(libraryID, dstEtagereID, blocID)
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	bloc.EtagereID = dstEtagereID
	bloc.UpdatedDate = time.Now()
	return fs.SaveBlocMetadata(libraryID, bloc)
}

// MoveBloc déplace un bloc vers une autre étagère (API publique).
func (fs *FileStorage) MoveBloc(libraryID, srcEtagereID, blocID, dstEtagereID string) error {
	return fs.moveBlocToShelf(libraryID, srcEtagereID, blocID, dstEtagereID)
}
