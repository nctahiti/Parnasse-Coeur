#!/data/data/com.termux/files/usr/bin/bash
# Pénélope — démarrage automatique au boot
# Lancer llama-server en embedding mode sur :8010

MODEL="$HOME/llama.cpp/models/nomic-embed-text-v1.5.Q4_K_M.gguf"

if [ ! -f "$MODEL" ]; then
    # Fallback : chercher sur /sdcard/
    if [ -f "/sdcard/Download/nomic-embed-text-v1.5.Q4_K_M.gguf" ]; then
        mkdir -p "$(dirname "$MODEL")"
        cp /sdcard/Download/nomic-embed-text-v1.5.Q4_K_M.gguf "$MODEL"
    fi
fi

if [ -f "$MODEL" ]; then
    $HOME/llama.cpp/build/bin/llama-server \
        -m "$MODEL" \
        --host 127.0.0.1 \
        --port 8010 \
        --embeddings \
        -ngl 0 \
        -c 512 \
        > /dev/null 2>&1 &
    echo "[Pénélope] lancée sur :8010"
else
    echo "[Pénélope] modèle introuvable: $MODEL"
fi
