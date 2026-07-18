package models

// agent_prompts.go — Modèle des prompts système de Geppetto
// Partagé entre storage, agent et api (évite les imports circulaires).

// AgentPrompts contient les prompts contextuels + instructions mémoire.
// ModelPrompts stocke les prompts auto-générés par chaque modèle (bootstrap).
type AgentPrompts struct {
	Note      string `json:"note"`
	Bloc      string `json:"bloc"`
	Etagere   string `json:"etagere"`
	Library   string `json:"library"`
	Memory    string `json:"memory"`
	Jardinier string `json:"jardinier"`

	// Prompts auto-générés par chaque modèle via /api/agent/bootstrap.
	// Clé = model_id sanitisé (slashes → __).
	// Ex: "mistralai__mistral-7b-instruct-v0.3" → prompt généré par ce modèle.
	ModelPrompts map[string]string `json:"model_prompts,omitempty"`
}

// ForModel retourne le prompt auto-généré pour un model_id sanitisé.
// Retourne "" si aucun prompt n'existe pour ce modèle.
func (p *AgentPrompts) ForModel(modelKey string) string {
	if p.ModelPrompts == nil {
		return ""
	}
	return p.ModelPrompts[modelKey]
}

// SetForModel stocke un prompt généré pour un model_id sanitisé.
func (p *AgentPrompts) SetForModel(modelKey, prompt string) {
	if p.ModelPrompts == nil {
		p.ModelPrompts = make(map[string]string)
	}
	p.ModelPrompts[modelKey] = prompt
}
