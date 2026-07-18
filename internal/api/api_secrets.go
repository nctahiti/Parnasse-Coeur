package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const secretPrefixLen = 5 // combien de caractères afficher avant de masquer

// maskKey masque une clé pour l'affichage : "sk-33d...393c"
func maskKey(key string) string {
	if len(key) <= secretPrefixLen+4 {
		return strings.Repeat("*", len(key))
	}
	return key[:secretPrefixLen] + "..." + key[len(key)-4:]
}

// registerSecretsRoutes enregistre les routes de gestion des secrets.
func (s *Server) registerSecretsRoutes() {
	s.router.GET("/api/secrets", s.handleSecretsGet)
	s.router.PUT("/api/secrets", s.handleSecretsPut)
	s.router.DELETE("/api/secrets/:key", s.handleSecretsDelete)
}

// handleSecretsGet retourne tous les noms de secrets (valeurs masquées).
func (s *Server) handleSecretsGet(c *gin.Context) {
	secrets, err := s.storage.LoadSecrets()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	keys := make([]gin.H, 0, len(secrets))
	for k, v := range secrets {
		keys = append(keys, gin.H{
			"key":    k,
			"masked": maskKey(v),
		})
	}
	if keys == nil {
		keys = []gin.H{}
	}
	c.JSON(http.StatusOK, gin.H{"secrets": keys})
}

// handleSecretsPut écrit un secret.
// Body: {"key": "deepseek_api_key", "value": "sk-..."}
func (s *Server) handleSecretsPut(c *gin.Context) {
	var req struct {
		Key   string `json:"key" binding:"required"`
		Value string `json:"value" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "key et value requis"})
		return
	}
	if err := s.storage.SaveSecret(req.Key, req.Value); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// Pas besoin de reload explicite : SetSettingsLoader lit le fichier à chaque requête
	c.JSON(http.StatusOK, gin.H{
		"status": "sauvegardé",
		"key":    req.Key,
		"masked": maskKey(req.Value),
	})
}

// handleSecretsDelete supprime un secret.
func (s *Server) handleSecretsDelete(c *gin.Context) {
	key := c.Param("key")
	if key == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "key requis"})
		return
	}
	if err := s.storage.DeleteSecret(key); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "supprimé", "key": key})
}
