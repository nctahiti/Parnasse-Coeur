# Pénélope 🕷️ — Serveur d'embedding ONNX Runtime

Pénélope tisse sa toile vectorielle le jour. La nuit, elle écoute vibrer les
requêtes qui traversent ses fils. Elle est l'horizon de la toile — le point
où le réseau de vecteurs prend sens.

## Architecture

```
┌──────────────────────────────────────────────────────┐
│ Pénélope :8010                                        │
│                                                       │
│  ┌──────────┐  ┌──────────────┐  ┌────────────────┐  │
│  │ HTTP     │  │ ONNX Runtime │  │ NPU Detector   │  │
│  │ Serveur  │→│ Inference    │→│ QNN / NNAPI    │  │
│  │ :8010    │  │ Engine       │  │ / DirectML     │  │
│  └──────────┘  └──────────────┘  └────────────────┘  │
│       │                                              │
│       ├─ POST /v1/embeddings  (OpenAI-compatible)     │
│       ├─ GET  /health                                │
│       └─ GET  /stats                                 │
└──────────────────────────────────────────────────────┘
```

## Dépendances

| Dépendance | Version | Type |
|---|---|---|
| [ONNX Runtime](https://github.com/microsoft/onnxruntime) | ≥1.17 | Binaire pré-compilé |
| [cpp-httplib](https://github.com/yhirose/cpp-httplib) | ≥0.15 | Header-only |
| [nlohmann/json](https://github.com/nlohmann/json) | ≥3.11 | Header-only |
| CMake | ≥3.18 | Build |

## Build

### Windows x64

```powershell
# 1. Télécharger ONNX Runtime
# https://github.com/microsoft/onnxruntime/releases
# → onnxruntime-win-x64-1.17.1.zip
# Extraire dans : third_party/onnxruntime-win-x64/

# 2. Build
cmake -B build/win -DTARGET=win-x64 -DCMAKE_BUILD_TYPE=Release
cmake --build build/win --config Release
# → build/win/Release/penelope.exe (~15 Mo, statique)
```

### Android arm64 (via NDK)

```bash
# 1. ONNX Runtime Android:
# → onnxruntime-android-arm64-1.17.1.aar
# Extraire le .so dans third_party/onnxruntime-android-arm64/lib/

# 2. Build avec NDK
export ANDROID_NDK_HOME=$HOME/Android/Sdk/ndk/26.1.10909125
cmake -B build/android \
    -DTARGET=android-arm64 \
    -DCMAKE_TOOLCHAIN_FILE=$ANDROID_NDK_HOME/build/cmake/android.toolchain.cmake \
    -DANDROID_ABI=arm64-v8a \
    -DANDROID_PLATFORM=android-24 \
    -DCMAKE_BUILD_TYPE=Release
cmake --build build/android
# → build/android/penelope (binaire ELF arm64, ~15 Mo)
```

### Linux arm64 (Rockchip NPU)

```bash
# 1. ONNX Runtime Linux ARM64 + RKNPU
# https://github.com/nicktajzsg/onnxruntime-rockchip
# Extraire dans third_party/onnxruntime-linux-arm64/

# 2. Build
cmake -B build/linux-arm64 -DTARGET=linux-arm64 -DCMAKE_BUILD_TYPE=Release
cmake --build build/linux-arm64
# → build/linux-arm64/penelope
```

### macOS

```bash
cmake -B build/mac -DTARGET=mac-arm64 -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_OSX_ARCHITECTURES=arm64
cmake --build build/mac
# → build/mac/penelope
```

## Usage

```bash
# Démarrer Pénélope avec nomic-embed-text
penelope --port 8010 --model models/nomic-embed-text-v1.5.onnx

# Désactiver NPU (forcer CPU)
penelope --port 8010 --model model.onnx --no-npu
```

### Test

```bash
# Healthcheck
curl http://localhost:8010/health
# → {"status":"ok","backend":"DirectML (GPU)"}

# Stats
curl http://localhost:8010/stats
# → {"requests":0,"inference_us":0,"model":"nomic-embed-text-v1.5.onnx","backend":"DirectML (GPU)"}

# Embedding (OpenAI-compatible)
curl -X POST http://localhost:8010/v1/embeddings \
  -H "Content-Type: application/json" \
  -d '{"model":"nomic-embed-text-v1.5","input":"La toile de Pénélope vibre"}'
# → {"model":"...","data":[{"object":"embedding","embedding":[...],...}]}
```

## Modèles ONNX supportés

| Modèle | Taille | Dimension | Source |
|---|---|---|---|
| `nomic-embed-text-v1.5` | ~82 Mo | 768 | [HF](https://huggingface.co/nomic-ai/nomic-embed-text-v1.5) |
| `nomic-embed-text-v2-moe` | ~305 Mo | 768 | [HF](https://huggingface.co/nomic-ai/nomic-embed-text-v2-moe) |
| `bge-small-en-v1.5` | ~33 Mo | 384 | [HF](https://huggingface.co/BAAI/bge-small-en-v1.5) |
| `all-MiniLM-L6-v2` | ~23 Mo | 384 | [HF](https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2) |

## Conversion d'un modèle vers ONNX

```bash
pip install optimum
optimum-cli export onnx --model nomic-ai/nomic-embed-text-v1.5 ./onnx_output
```

## NPU Support par cible

| Cible | Execution Provider | Statut |
|---|---|---|
| Windows x64 | DirectML | ✅ | 
| Android arm64 | NNAPI / QNN | ✅ (select) |
| macOS arm64 | CoreML | ✅ |
| Linux arm64 | RKNN | 🟡 (lite) |
| Linux x64 | CUDA / CPU | ✅ |

## Licence

MIT — Parnasse, 2026
