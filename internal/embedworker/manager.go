package embedworker

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"sort"
	"sync"
	"time"
)

// DefaultConfig — les toiles de rechange de Pénélope.
// Si une corde casse, une autre est déjà tendue.
var DefaultConfig = Config{
	HealthInterval: 30 * time.Second,
	ReadyTimeout:   15 * time.Second,
	MaxRestarts:    3,
	RestartBackoff: 5 * time.Second,
	DataDir:        "./data",
}

// Config paramètre le comportement du WorkerManager.
type Config struct {
	HealthInterval time.Duration // intervalle entre healthchecks
	ReadyTimeout   time.Duration // temps max d'attente de démarrage
	MaxRestarts    int           // tentatives max avant abandon
	RestartBackoff time.Duration // pause entre tentatives
	DataDir        string        // dossier racine des données
}

// PénélopePort — le port 8010, où l'araignée écoute sa toile.
// C'est l'horizon : le point fixe où les vecteurs prennent sens.
const PénélopePort = 8010

// WorkerManager orchestre un pool de workers d'embedding.
// Comme une main qui surveille plusieurs fuseaux, il démarre,
// surveille, relance et expose l'état de chaque fil tendu.
//
// Pénélope tisse. Le Manager veille.
type WorkerManager struct {
	mu       sync.RWMutex
	workers  map[string]*Worker
	config   Config
	stopCh   chan struct{}
	httpBase string // URL de base pour l'embedder.go

	// Lazy load + idle shutdown
	penelopeBinary string        // chemin du binaire worker (PC ou Android)
	penelopeModel  string        // modèle par défaut
	idleTimeout    time.Duration // délai avant arrêt automatique
	idleTimer      *time.Timer   // timer d'inactivité
	idleMu         sync.Mutex    // protège idleTimer

	// Callbacks — injectés par le Cœur
	onReady  func(model string, baseURL string) // appelé quand un worker devient ready
	onFailed func(model string, err error)      // appelé après épuisement des tentatives
}

// NewWorkerManager crée un gestionnaire vide.
func NewWorkerManager(cfg Config) *WorkerManager {
	if cfg.HealthInterval == 0 {
		cfg.HealthInterval = DefaultConfig.HealthInterval
	}
	if cfg.ReadyTimeout == 0 {
		cfg.ReadyTimeout = DefaultConfig.ReadyTimeout
	}
	if cfg.MaxRestarts == 0 {
		cfg.MaxRestarts = DefaultConfig.MaxRestarts
	}
	if cfg.RestartBackoff == 0 {
		cfg.RestartBackoff = DefaultConfig.RestartBackoff
	}
	if cfg.DataDir == "" {
		cfg.DataDir = DefaultConfig.DataDir
	}

	return &WorkerManager{
		workers: make(map[string]*Worker),
		config:  cfg,
		stopCh:  make(chan struct{}),
		httpBase: fmt.Sprintf("http://127.0.0.1:%d", PénélopePort),
	}
}

// SetCallbacks enregistre les fonctions appelées lors d'événements du worker.
func (wm *WorkerManager) SetCallbacks(onReady func(model, baseURL string), onFailed func(model string, err error)) {
	wm.mu.Lock()
	defer wm.mu.Unlock()
	wm.onReady = onReady
	wm.onFailed = onFailed
}

// HTTPBase retourne l'URL de base pour l'embedder.go.
// Ex: "http://127.0.0.1:8010"
func (wm *WorkerManager) HTTPBase() string {
	wm.mu.RLock()
	defer wm.mu.RUnlock()
	return wm.httpBase
}

// ── Spawn — lancer le fil ──

// Spawn démarre un worker. Si un du même ID existe déjà,
// il est arrêté et remplacé. Chaque fil a sa place.
func (wm *WorkerManager) Spawn(id, model, binary string, port int) (*Worker, error) {
	wm.mu.Lock()
	defer wm.mu.Unlock()

	// Arrêter l'ancien si présent
	if old, ok := wm.workers[id]; ok {
		go old.Stop()
		delete(wm.workers, id)
	}

	w := NewWorker(id, model, binary, port)
	if err := w.Start(); err != nil {
		log.Printf("[WorkerManager] échec spawn %s: %v", id, err)
		return nil, err
	}

	wm.workers[id] = w

	// Attendre qu'il soit prêt en arrière-plan
	go func() {
		if err := w.Ready(wm.config.ReadyTimeout); err != nil {
			log.Printf("[WorkerManager] %s pas prêt: %v", id, err)
			wm.mu.Lock()
			onFailed := wm.onFailed
			wm.mu.Unlock()
			if onFailed != nil {
				onFailed(model, err)
			}
			wm.Restart(id)
			return
		}

		log.Printf("[WorkerManager] %s prêt sur :%d (%s)", id, port, model)
		wm.mu.Lock()
		onReady := wm.onReady
		baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
		if id == "penelope" {
			wm.httpBase = baseURL
		}
		wm.mu.Unlock()

		if onReady != nil {
			onReady(model, fmt.Sprintf("http://127.0.0.1:%d", port))
		}
	}()

	return w, nil
}

// ── Auto-restart — réparer le fil ──

// Restart tente de relancer un worker après un échec.
// Si le vent casse une corde, l'araignée en tisse une autre.
// Mais pas plus de trois fois — au-delà, le fil est maudit.
func (wm *WorkerManager) Restart(id string) {
	wm.mu.RLock()
	w, ok := wm.workers[id]
	wm.mu.RUnlock()

	if !ok {
		return
	}

	w.mu.Lock()
	if w.ErrCount > wm.config.MaxRestarts {
		w.Status = StatusFailed
		w.mu.Unlock()
		log.Printf("[WorkerManager] %s abandonné après %d tentatives", id, w.ErrCount)
		wm.mu.RLock()
		onFailed := wm.onFailed
		wm.mu.RUnlock()
		if onFailed != nil {
			onFailed(w.Model, fmt.Errorf("max restarts (%d)", wm.config.MaxRestarts))
		}
		return
	}
	w.mu.Unlock()

	// Backoff exponentiel
	backoff := time.Duration(math.Pow(2, float64(w.ErrCount-1))) * wm.config.RestartBackoff
	log.Printf("[WorkerManager] relance %s dans %v (tentative %d/%d)",
		id, backoff, w.ErrCount, wm.config.MaxRestarts)

	time.Sleep(backoff)
	wm.Spawn(id, w.Model, w.Binary, w.Port)
}

// ── Healthcheck loop — écouter la toile ──

// StartHealthchecks lance la boucle de surveillance en arrière-plan.
// Toutes les 30 secondes, la main touche chaque fil pour sentir
// s'il vibre encore. Si un fil est mort, on le renoue.
func (wm *WorkerManager) StartHealthchecks() {
	go func() {
		ticker := time.NewTicker(wm.config.HealthInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				wm.checkAll()
			case <-wm.stopCh:
				return
			}
		}
	}()
	log.Printf("[WorkerManager] healthchecks démarrés (intervalle %v)", wm.config.HealthInterval)
}

func (wm *WorkerManager) checkAll() {
	wm.mu.RLock()
	ids := make([]string, 0, len(wm.workers))
	for id := range wm.workers {
		ids = append(ids, id)
	}
	wm.mu.RUnlock()

	for _, id := range ids {
		wm.mu.RLock()
		w, ok := wm.workers[id]
		wm.mu.RUnlock()

		if !ok || !w.IsRunning() {
			continue
		}

		if !w.Healthcheck() {
			log.Printf("[WorkerManager] %s ne répond plus — relance", id)
			// Marquer comme échoué pour forcer la relance
			w.mu.Lock()
			w.Status = StatusFailed
			w.ErrCount++
			w.mu.Unlock()
			go wm.Restart(id)
		} else {
			// Mettre à jour les stats
			reqs, err := w.Stats()
			if err == nil {
				w.mu.Lock()
				w.Requests = reqs
				w.mu.Unlock()
			}
		}
	}
}

// ── Getters — voir la toile ──

// List retourne la liste des workers (ordonnée par port).
// Chaque fil est visible, chaque nœud est compté.
func (wm *WorkerManager) List() []*Worker {
	wm.mu.RLock()
	defer wm.mu.RUnlock()

	list := make([]*Worker, 0, len(wm.workers))
	for _, w := range wm.workers {
		list = append(list, w)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].Port < list[j].Port
	})
	return list
}

// Get retourne un worker par son ID.
func (wm *WorkerManager) Get(id string) *Worker {
	wm.mu.RLock()
	defer wm.mu.RUnlock()
	return wm.workers[id]
}

// Kill arrête un worker et le retire du pool.
func (wm *WorkerManager) Kill(id string) error {
	wm.mu.Lock()
	w, ok := wm.workers[id]
	if !ok {
		wm.mu.Unlock()
		return fmt.Errorf("worker %s introuvable", id)
	}
	delete(wm.workers, id)
	wm.mu.Unlock()

	if w.ID == "penelope" {
		wm.mu.Lock()
		wm.httpBase = ""
		wm.mu.Unlock()
	}

	return w.Stop()
}

// Shutdown — la nuit tombe sur la toile.
// Chaque fil est rangé, chaque vibration s'éteint.
func (wm *WorkerManager) Shutdown() {
	close(wm.stopCh)

	wm.mu.RLock()
	ids := make([]string, 0, len(wm.workers))
	for id := range wm.workers {
		ids = append(ids, id)
	}
	wm.mu.RUnlock()

	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			wm.Kill(id)
		}(id)
	}
	wg.Wait()
	log.Printf("[WorkerManager] tous les workers arrêtés")
}

// ── OnReady callback ──

// OnEmbedderReady retourne une fonction callback pour le RAG.
// Elle met à jour l'embedder du RAG avec la nouvelle URL.
func OnEmbedderReady(embedder interface {
	SetConfig(url, model string, openAIMode *bool)
}) func(model, baseURL string) {
	return func(model, baseURL string) {
		openAI := true
		embedder.SetConfig(baseURL, model, &openAI)
		log.Printf("[WorkerManager] Embedder redirigé vers %s (%s)", baseURL, model)
	}
}

// ── Lazy load + idle shutdown ──

// SetBinary configure le binaire et le modèle par défaut pour le lazy load.
func (wm *WorkerManager) SetBinary(binary, model string) {
	wm.penelopeBinary = binary
	wm.penelopeModel = model
}

// StartIdleShutdown lance le timer qui tuera Pénélope après `timeout`
// d'inactivité. Chaque appel à EnsureReady() reset le timer.
func (wm *WorkerManager) StartIdleShutdown(timeout time.Duration) {
	wm.idleTimeout = timeout
	wm.idleMu.Lock()
	defer wm.idleMu.Unlock()
	if wm.idleTimer != nil {
		wm.idleTimer.Stop()
	}
	wm.idleTimer = time.AfterFunc(timeout, func() {
		log.Printf("[WorkerManager] Pénélope inactive depuis %v — la toile se replie", timeout)
		wm.Kill("penelope")
	})
	log.Printf("[WorkerManager] idle shutdown configuré: %v d'inactivité → arrêt automatique", timeout)
}

// EnsureReady réveille Pénélope si elle dort, ou reset le timer d'idle
// si elle est déjà vivante. Appelée avant chaque requête d'embedding.
func (wm *WorkerManager) EnsureReady() {
	wm.mu.RLock()
	w, ok := wm.workers["penelope"]
	wm.mu.RUnlock()

	if !ok || !w.IsRunning() {
		if wm.penelopeBinary == "" {
			return // pas de binaire configuré, on laisse tomber
		}
		wm.Spawn("penelope", wm.penelopeModel, wm.penelopeBinary, PénélopePort)
	}

	// Reset le timer d'idle — chaque embedding repousse l'échéance
	wm.idleMu.Lock()
	if wm.idleTimer != nil && wm.idleTimeout > 0 {
		wm.idleTimer.Reset(wm.idleTimeout)
	}
	wm.idleMu.Unlock()
}

// StatusJSON sérialise l'état complet du manager en JSON.
func (wm *WorkerManager) StatusJSON() ([]byte, error) {
	wm.mu.RLock()
	defer wm.mu.RUnlock()

	type workerStatus struct {
		ID         string `json:"id"`
		Model      string `json:"model"`
		Port       int    `json:"port"`
		Status     Status `json:"status"`
		PID        int    `json:"pid"`
		Requests   int64  `json:"requests"`
		ErrCount   int    `json:"error_count"`
		Uptime     string `json:"uptime,omitempty"`
	}

	workers := make([]workerStatus, 0, len(wm.workers))
	for _, w := range wm.workers {
		w.mu.RLock()
		uptime := ""
		if w.Status == StatusReady {
			uptime = time.Since(w.started).Round(time.Second).String()
		}
		workers = append(workers, workerStatus{
			ID:       w.ID,
			Model:    w.Model,
			Port:     w.Port,
			Status:   w.Status,
			PID:      w.PID,
			Requests: w.Requests,
			ErrCount: w.ErrCount,
			Uptime:   uptime,
		})
		w.mu.RUnlock()
	}

	sort.Slice(workers, func(i, j int) bool {
		return workers[i].Port < workers[j].Port
	})

	status := map[string]interface{}{
		"workers":      workers,
		"count":        len(workers),
		"http_base":    wm.httpBase,
		"health_interval": wm.config.HealthInterval.String(),
	}

	raw, _ := json.MarshalIndent(status, "", "  ")
	return raw, nil
}
