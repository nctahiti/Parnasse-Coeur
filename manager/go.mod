module github.com/parnasse/manager

go 1.25.0

require modernc.org/sqlite v1.48.0

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/sys v0.42.0 // indirect
	modernc.org/libc v1.70.0 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
)

// ─────────────────────────────────────────────────────────────
// ARBORESCENCE DU PROJET
// ─────────────────────────────────────────────────────────────
//
// parnasse/
// ├── cmd/
// │   ├── manager/          ← Service Manager (ce fichier)
// │   │   └── main.go
// │   ├── coeur/            ← Moteur sémantique
// │   │   └── main.go
// │   ├── miroir/           ← Capture note rapide
// │   │   └── main.go
// │   ├── singularite/      ← Transcription sources
// │   │   └── main.go
// │   └── agent/            ← Serveur agent IA (OpenClaw/Claude)
// │       └── main.go
// │
// ├── internal/
// │   ├── orchestrator/     ← Logique de démarrage/kill (orchestrator.go)
// │   ├── coeur/            ← Implémentation du moteur (embedding, index)
// │   ├── miroir/           ← Logique capture + mode verrouillé
// │   └── singularite/      ← Workers de transcription (OCR, PDF, audio)
// │
// ├── pkg/                  ← Packages partagés entre services
// │   ├── health/           ← Health check commun (health.go)
// │   ├── queue/            ← File de travaux SQLite (queue.go)
// │   └── store/            ← Interfaces CoeurStore, NoteReader... (interfaces.go)
// │
// ├── config/
// │   ├── coeur.yaml
// │   ├── miroir.yaml
// │   └── singularite.yaml
// │
// ├── flutter/              ← App Flutter (Parnasse UI)
// │   └── lib/
// │       ├── services/
// │       │   └── manager_client.dart  ← Appels HTTP vers le manager
// │       └── ...
// │
// ├── go.mod
// └── go.sum
//
// ─────────────────────────────────────────────────────────────
// PORTS PAR SERVICE
// ─────────────────────────────────────────────────────────────
//
//   manager     : 7699  (status global, commandes start/stop)
//   coeur       : 7700  (/health, /notes, /sources, /agent/context)
//   miroir      : 7701  (/health, /capture)
//   singularite : 7702  (/health, /ingest)
//   agent       : 7703  (/health, /chat, /complete)
//
// ─────────────────────────────────────────────────────────────
// FLUX DE DONNÉES
// ─────────────────────────────────────────────────────────────
//
//   [Miroir] ──note rapide──▶ [Cœur:NoteWriter]
//   [Miroir] ──job──────────▶ [Queue] ──▶ [Singularité:worker]
//   [Singularité] ──source──▶ [Cœur:SourceIngester]
//   [Parnasse UI] ──────────▶ [Cœur:NoteReader]
//   [Agent] ────────────────▶ [Cœur:/agent/context (RAG)]
//   [Parnasse UI] ──────────▶ [Agent:/chat]
//
// ─────────────────────────────────────────────────────────────
