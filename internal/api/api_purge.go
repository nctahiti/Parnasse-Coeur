package api

// api_purge.go — Purge définitive des éléments soft-deleted
//
// POST /api/libraries/:library_id/purge-deleted
// Supprime physiquement tous les dossiers/fichiers préfixés "." dans la bibliothèque.

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

func (s *Server) purgeDeleted(c *gin.Context) {
	libraryID := c.Param("library_id")

	libDir := filepath.Join(s.storage.DataPath(), "libraries", libraryID)
	if _, err := os.Stat(libDir); os.IsNotExist(err) {
		c.JSON(404, gin.H{"error": "library not found"})
		return
	}

	purged := 0
	err := filepath.WalkDir(libDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || path == libDir {
			return err
		}
		// Supprimer les entrées dont le NOM (pas le chemin complet) commence par "."
		// mais pas les fichiers système comme .metadata.json
		name := d.Name()
		if strings.HasPrefix(name, ".") && !strings.HasSuffix(name, ".json") && name != "." {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
			purged++
			return filepath.SkipDir // ne pas descendre dans ce qu'on vient de supprimer
		}
		return nil
	})

	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	c.JSON(200, gin.H{"ok": true, "purged": purged})
}
