// contextbuilder/api.go — Point d'entrée API REST
package contextbuilder

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// RoutePath est le chemin de base du module.
const RoutePath = "/api/context"

// RegisterRoutes enregistre les routes du ContextBuilder sur le groupe gin.
func RegisterRoutes(r *gin.RouterGroup, builder *Builder, assemblerFactory func(*ContextRequest) []LayerAssembler) {
	handler := &Handler{
		builder:          builder,
		assemblerFactory: assemblerFactory,
	}

	r.POST("/build", handler.build)
	r.POST("/preview", handler.preview)
	r.POST("/config", handler.config)
}

// Handler gère les requêtes du ContextBuilder.
type Handler struct {
	builder          *Builder
	assemblerFactory func(*ContextRequest) []LayerAssembler
}

// POST /api/context/build — Construit le contexte complet.
func (h *Handler) build(c *gin.Context) {
	var req ContextRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON: " + err.Error()})
		return
	}

	// Budget par défaut
	budget := req.BudgetTokens
	if budget <= 0 {
		budget = h.builder.config.DefaultBudgetTokens
	}

	// Obtenir les assembleurs réels via la factory
	assemblers := h.assemblerFactory(&req)

	// Construire le contexte
	resp := h.builder.Build(assemblers, ComputeBudget(budget))

	c.JSON(http.StatusOK, resp)
}

// POST /api/context/preview — Aperçu sans construire (légèreté).
func (h *Handler) preview(c *gin.Context) {
	var req struct {
		Count int `json:"layer_count"`
	}
	if err := c.BindJSON(&req); err != nil || req.Count <= 0 {
		req.Count = 7
	}

	// Aperçu : juste les en-têtes de couche avec leur gradation
	type previewLayer struct {
		Index     int    `json:"index"`
		Type      string `json:"type"`
		Gradation string `json:"gradation"`
		Header    string `json:"header"`
	}

	layers := make([]previewLayer, req.Count)
	for i := 0; i < req.Count && i < int(LayerCount); i++ {
		lt := LayerType(i)
		grad := h.builder.gradationFor(i)
		gradStr := "silent"
		switch grad {
		case GradationMarked:
			gradStr = "marked"
		case GradationBounded:
			gradStr = "bounded"
		}
		layers[i] = previewLayer{
			Index:     i + 1,
			Type:      lt.String(),
			Gradation: gradStr,
			Header:    LayerHeader(lt),
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"config": h.builder.config,
		"layers": layers,
	})
}

// POST /api/context/config — Met à jour la configuration.
func (h *Handler) config(c *gin.Context) {
	var cfg Config
	if err := c.BindJSON(&cfg); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON: " + err.Error()})
		return
	}
	h.builder.config = cfg
	c.JSON(http.StatusOK, gin.H{"status": "ok", "config": h.builder.config})
}
