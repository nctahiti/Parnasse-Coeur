// Package embedworker gère le cycle de vie des workers d'embedding.
// Chaque worker est un binaire autonome (ex: Pénélope) servant
// POST /v1/embeddings sur un port local. Le Cœur les orchestre
// comme des sous-processus — spawn, healthcheck, auto-restart.
//
// Pénélope tisse sa toile le jour, et la nuit elle écoute vibrer.
// Ici, elle écoute sur :8010.
package embedworker

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"
)

// Status représente l'état d'un worker.
type Status string

const (
	StatusStarting   Status = "starting"
	StatusReady      Status = "ready"
	StatusFailed     Status = "failed"
	StatusStopped    Status = "stopped"
	StatusDownloading Status = "downloading"
)

// Worker — un fil sur la toile de Pénélope.
// Chaque worker est un fuseau qui tourne indépendamment.
// Le WorkerManager les surveille tous, mais chacun file sa propre trame.
type Worker struct {
	ID       string   `json:"id"`
	Model    string   `json:"model"`
	Port     int      `json:"port"`
	Binary   string   `json:"binary"`
	Status   Status   `json:"status"`
	PID      int      `json:"pid"`
	Uptime   string   `json:"uptime,omitempty"`
	Requests int64    `json:"requests"`
	ErrCount int      `json:"error_count"`

	cmd      *exec.Cmd
	started  time.Time
	mu       sync.RWMutex
	stopCh   chan struct{}
}

// NewWorker crée une description de worker sans le lancer.
func NewWorker(id, model, binary string, port int) *Worker {
	return &Worker{
		ID:     id,
		Model:  model,
		Port:   port,
		Binary: binary,
		Status: StatusStopped,
		stopCh: make(chan struct{}),
	}
}

// Start — lancer le fuseau.
// Le binaire worker est invoqué en sous-processus.
// Il doit accepter --port et --model en arguments.
// Si le binaire n'existe pas, on ne force pas le fil.
func (w *Worker) Start() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.Status == StatusReady {
		return fmt.Errorf("worker %s déjà en cours sur le port %d", w.ID, w.Port)
	}

	// Vérifier que le binaire existe
	if _, err := os.Stat(w.Binary); os.IsNotExist(err) {
		// Fallback Android : chercher dans nativeLibraryDir (APK jniLibs → libpenelope.so)
		if androidDir := os.Getenv("NATIVE_LIB_DIR"); androidDir != "" {
			androidBin := filepath.Join(androidDir, "libpenelope.so")
			if _, err2 := os.Stat(androidBin); err2 == nil {
				log.Printf("[Worker] fallback Android: %s → %s", w.Binary, androidBin)
				w.Binary = androidBin
			}
		}
		// Si toujours introuvable après fallback
		if _, err := os.Stat(w.Binary); os.IsNotExist(err) {
			return fmt.Errorf("binaire introuvable: %s", w.Binary)
		}
	}

	w.Status = StatusStarting
	w.started = time.Now()

	args := []string{
		"--port", strconv.Itoa(w.Port),
		"--model", w.Model,
	}

	cmd := exec.Command(w.Binary, args...)
	cmd.Stdout = log.Writer()
	cmd.Stderr = log.Writer()

	// Variables d'environnement pour le worker
	cmd.Env = append(os.Environ(),
		"ONNX_PROVIDER=auto",            // auto-détection NPU/CPU
		"MODEL_CACHE="+filepath.Dir(filepath.Dir(w.Binary))+"/models",
	)

	if err := cmd.Start(); err != nil {
		w.Status = StatusFailed
		w.ErrCount++
		return fmt.Errorf("échec démarrage %s: %w", w.ID, err)
	}

	w.cmd = cmd
	w.PID = cmd.Process.Pid
	log.Printf("[Worker] %s démarré (pid=%d, port=%d, model=%s)", w.ID, w.PID, w.Port, w.Model)

	// Goroutine d'attente — capture la mort silencieuse
	go func() {
		err := cmd.Wait()
		w.mu.Lock()
		if w.Status != StatusStopped {
			w.Status = StatusFailed
			w.ErrCount++
			log.Printf("[Worker] %s mort inattendue (pid=%d): %v", w.ID, w.PID, err)
		}
		w.mu.Unlock()
		close(w.stopCh)
	}()

	return nil
}

// Stop — couper le fil proprement.
// SIGTERM d'abord (laisser le temps de finir la maille),
// SIGKILL si le fil résiste après 5 secondes.
func (w *Worker) Stop() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.cmd == nil || w.cmd.Process == nil {
		w.Status = StatusStopped
		return nil
	}

	if runtime.GOOS == "windows" {
		w.cmd.Process.Signal(os.Kill)
	} else {
		w.cmd.Process.Signal(os.Interrupt)
	}

	// Attendre la fin, avec timeout
	done := make(chan error, 1)
	go func() {
		done <- w.cmd.Wait()
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		w.cmd.Process.Kill()
		<-done
	}

	w.Status = StatusStopped
	log.Printf("[Worker] %s arrêté (pid=%d)", w.ID, w.PID)
	return nil
}

// Healthcheck — toucher le fil pour sentir s'il vibre encore.
// Si le worker ne répond pas sur /health en 2 secondes,
// on considère le fil rompu.
func (w *Worker) Healthcheck() bool {
	url := fmt.Sprintf("http://127.0.0.1:%d/health", w.Port)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == 200
}

// Ready — attendre que le fil soit tendu.
// Le worker a quelques secondes pour montrer qu'il respire.
// Si le délai expire, on considère le démarrage comme un échec.
func (w *Worker) Ready(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if w.Healthcheck() {
			w.mu.Lock()
			w.Status = StatusReady
			w.mu.Unlock()
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("worker %s pas prêt après %v", w.ID, timeout)
}

// Stats retourne le nombre de requêtes traitées (via endpoint dédié).
func (w *Worker) Stats() (requests int64, err error) {
	url := fmt.Sprintf("http://127.0.0.1:%d/stats", w.Port)
	resp, err := http.Get(url)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var s struct {
		Requests int64 `json:"requests"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return 0, err
	}
	return s.Requests, nil
}

// IsRunning retourne true si le worker est en état ready.
func (w *Worker) IsRunning() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.Status == StatusReady
}

// ── DefaultBinaryPath construit le chemin du binaire worker selon l'OS ──

// DefaultBinaryPath retourne le chemin attendu du binaire Pénélope
// dans le dossier bin/ du Cœur.
func DefaultBinaryPath(dataDir string) string {
	binName := "penelope"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	return filepath.Join(dataDir, "bin", binName)
}
