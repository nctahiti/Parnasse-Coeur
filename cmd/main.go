package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/joho/godotenv"
	"github.com/nicol/parnasse-backend/internal/agent"
	"github.com/nicol/parnasse-backend/internal/api"
	"github.com/nicol/parnasse-backend/internal/correcteur"
	"github.com/nicol/parnasse-backend/internal/models"
)

// getMemMB retourne la mémoire allouée Go (Alloc) en Mo — rapide, non-bloquant.
func getMemMB() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.Alloc / 1024 / 1024
}

func main() {
	// DNS : sur Android (Termux), /etc/resolv.conf n'existe pas → Go utilise [::1]:53 (vide)
	// On force le résolveur C (système) qui utilise les DNS du WiFi.
	if runtime.GOOS == "linux" {
		if _, err := os.Stat("/etc/resolv.conf"); os.IsNotExist(err) {
			log.Println("[DNS] /etc/resolv.conf absent → résolveur CGO (Android)")
			net.DefaultResolver = &net.Resolver{PreferGo: false}
		}
	}

	// Limite mémoire Go : 4 Go soft limit
	// Go GC plus agressif avant d'atteindre cette limite ; évite les heap de 6+ Go
	debug.SetMemoryLimit(2500 << 20) // 2.5 GB
	log.Printf("[MEM] Soft memory limit: 2.5 GB")

	// Charger .env si présent
	_ = godotenv.Load()

	// Configuration depuis environnement
	dataPath := os.Getenv("DATA_PATH")
	if dataPath == "" {
		dataPath = "./parnasse-data"
	}
	// Toujours absolu
	if abs, err := filepath.Abs(dataPath); err == nil {
		dataPath = abs
	}

	ollamaURL := os.Getenv("OLLAMA_URL")
	if ollamaURL == "" {
		ollamaURL = "http://localhost:11434"
	}

	ollamaModel := os.Getenv("OLLAMA_MODEL")
	if ollamaModel == "" {
		ollamaModel = "mistral"
	}

	port := 8008
	if p := os.Getenv("PORT"); p != "" {
		fmt.Sscanf(p, "%d", &port)
	}

	log.Printf("[MAIN] Starting Parnasse Backend")
	log.Printf("[MAIN] DATA_PATH: %s", dataPath)
	log.Printf("[MAIN] OLLAMA_URL: %s", ollamaURL)
	log.Printf("[MAIN] OLLAMA_MODEL: %s", ollamaModel)
	log.Printf("[MAIN] PORT: %d", port)
	log.Printf("[MAIN] Scanner API: :9999")

	// Créer le dossier data s'il n'existe pas
	if err := os.MkdirAll(dataPath, 0755); err != nil {
		log.Fatalf("[MAIN] Failed to create data directory: %v", err)
	}

	tagBufferSize := 256
	if p := os.Getenv("RAG_BUFFER_SIZE"); p != "" {
		fmt.Sscanf(p, "%d", &tagBufferSize)
	}

	log.Printf("[MAIN] RAG_BUFFER_SIZE: %d", tagBufferSize)

	// Créer le serveur API principal
	server := api.NewServerWithRAGBuffer(dataPath, ollamaURL, ollamaModel, tagBufferSize)

	// LE PONT DU CORRECTEUR — les voix du corrigé (contrat : POST /api/correcteur/proposer).
	// Le pont phonétique est la voix MONTÉE (les puces, hors ligne) ; l'oracle
	// est l'ARBITRE (la coche le nomme : « voix » : « arbitre ») — un appel,
	// une réponse, le cloud ne voit que la page soumise. La route lit la
	// demande, jamais un état global.
	settings := server.AgentSettings()
	// LE REGISTRE EST LA SOURCE DU CORRECTEUR — le fichier local des modèles :
	// le profil « correcteur » choisit la voix (flash en courant, pro en
	// arbitre des cas durs). La recette de l'oracle (T=0 dite, pas de budget,
	// pensée coupée) n'appartient pas au profil : c'est le métier de la coche,
	// mesuré au banc. Sans profil, repli honnête sur les settings du chat.
	if reg, err := models.LoadModelsRegistry(dataPath); err == nil {
		if prof, perr := reg.GetDefaultProfile("correcteur"); perr == nil && prof.Enabled {
			if prof.Model != "" {
				settings.Model = prof.Model
			}
			if prof.Provider != "" {
				settings.Provider = models.AgentProvider(prof.Provider)
			}
			if prof.CloudBackend != "" {
				settings.CloudBackend = models.CloudBackend(prof.CloudBackend)
			}
			if prof.EndpointURL != "" {
				settings.EndpointURL = prof.EndpointURL
			}
			log.Printf("[Correcteur] la voix de la coche vient du registre : %s (%s)", prof.Model, prof.Provider)
		}
	}
	oracle := correcteur.NewProposeurGeppetto(
		correcteur.CheminSkill(dataPath),
		func(prompt string) (string, error) {
			// La forme libre du banc (mesurée le 03/10) :
			//   • un SEUL message (le prompt entier, pas de coupe system/user) ;
			//   • T=0 dite explicitement — le correcteur ne crée pas ;
			//   • MaxTokens=0 — pas de budget : le champ est omis, le service décide ;
			//   • ThinkingDisabled — la coche est un exercice FERMÉ : la
			//     pensée ne fait que brûler le budget de sortie (80 s de
			//     raisonnement → « réponse vide ») sans rien ajouter au format.
			s := settings
			s.Temperature = 0
			s.MaxTokens = 0
			s.ThinkingDisabled = true
			return agent.NewCloudProvider().GenerateMessages(
				[]agent.ChatMessage{{Role: "user", Content: prompt}}, s)
		},
		settings.Model,
	)
	if oracle.Charge() {
		api.SetProposeurArbitre(oracle)
	}

	// La voix montée : le pont (défaut) — ou l'oracle, pour les essais au banc.
	if os.Getenv("CORRECTEUR_VOIX") == "geppetto" {
		if oracle.Charge() {
			api.SetProposeur(oracle)
		}
	} else {
		// Le coffre (le Lexique) et sa langue (ses notes) se chargent en
		// goroutine ; tant qu'ils ne portent pas, la voix se tait — c'est le
		// contrat, pas une panne.
		pont := correcteur.New(server.MotsDuParnasse, correcteur.CheminCoffre(dataPath))
		api.SetProposeur(pont)
		go pont.Charger()
	}

	// LE GLOSSAIRE PERSONNEL — la table des paires ratifiées (la trace qui
	// remonte). La graine de la prédiction (POST /api/prediction/proposer)
	// la lit comme famille « glossaire » — les éléments déjà validés. Un
	// fichier absent n'est pas une panne : la table est vide, la famille
	// se dit non branchée.
	glossaire := correcteur.ChargerGlossaire(correcteur.CheminGlossaire(dataPath))
	api.SetGlossaire(glossaire, correcteur.CheminGlossaire(dataPath))

	// Démarrer le scanner API (port 9999) en parallèle
	// Le Jardinier externe enrichit chaque fichier indexé
	jardinier := server.Jardinier()
	scanCallback := func(noteID, title, content string, tags []string, libraryID, etagereID, blocID string) {
		jardinier.SubmitScan(agent.ScanJob{
			NoteID:    noteID,
			Title:     title,
			Content:   content,
			Tags:      tags,
			LibraryID: libraryID,
			EtagereID: etagereID,
			BlocID:    blocID,
			FilePath:  blocID, // blocID contient le chemin absolu du dossier
		})
	}
	go func() {
		log.Printf("[MAIN] Starting Scanner API on :9999")
		if err := api.StartScannerServer(server.Indexer(), dataPath, scanCallback); err != nil {
			log.Printf("[MAIN] Scanner API error: %v", err)
		}
	}()

	// Watcher Miroir — synchronise automatiquement /sdcard/Documents/parnasse/miroir/
	go func() {
		server.StartMiroirWatcher(15 * time.Second)
	}()

	// GOROUTINE MÉMOIRE : libère les pages Go inutilisées toutes les 5 minutes
	// Go conserve les pages heap dans son cache après le GC ; sur Windows, cela
	// gonfle la RSS (working set) bien au-delà de la mémoire réellement utile.
	// FreeOSMemory() force VirtualFree → l'OS récupère les pages inactives.
	// Un runtime.GC() explicite avant FreeOSMemory() est plus efficace car Go
	// peut compacter le heap avant de libérer les pages.
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		log.Printf("[MEM] FreeOSMemory goroutine active (intervalle 5 min)")
		for range ticker.C {
			before := getMemMB()
			runtime.GC()
			debug.FreeOSMemory()
			after := getMemMB()
			if after < before {
				log.Printf("[MEM] FreeOSMemory: %d MB → %d MB (libéré %d MB)", before, after, before-after)
			} else {
				log.Printf("[MEM] FreeOSMemory: %d MB (stable)", after)
			}
		}
	}()

	// Démarrer le serveur principal
	log.Printf("[MAIN] Server listening on :%d", port)
	if err := server.Start(port); err != nil {
		log.Fatalf("[MAIN] Server error: %v", err)
	}
}
