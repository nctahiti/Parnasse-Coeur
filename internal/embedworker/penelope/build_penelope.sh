#!/usr/bin/env bash
# build_penelope.sh — Construire Pénélope pour la cible courante
# Usage: ./build_penelope.sh [win-x64|android-arm64|linux-arm64|mac-arm64|mac-x64]

set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"

TARGET="${1:-auto}"
BUILD_DIR="build/${TARGET}"

echo "🧭 Pénélope — Build pour ${TARGET}"

# S'assurer que les dépendances header-only sont présentes
if [ ! -f "third_party/httplib.h" ]; then
    echo "📥 Téléchargement de cpp-httplib..."
    mkdir -p third_party
    curl -sL https://raw.githubusercontent.com/yhirose/cpp-httplib/master/httplib.h -o third_party/httplib.h
fi

if [ ! -f "third_party/json.hpp" ]; then
    echo "📥 Téléchargement de nlohmann/json..."
    mkdir -p third_party
    curl -sL https://raw.githubusercontent.com/nlohmann/json/develop/single_include/nlohmann/json.hpp -o third_party/json.hpp
fi

case "$TARGET" in
    win-x64|auto)
        cmake -B "$BUILD_DIR" \
            -DTARGET=win-x64 \
            -DCMAKE_BUILD_TYPE=Release
        cmake --build "$BUILD_DIR" --config Release
        echo "✅ build/${TARGET}/Release/penelope.exe"
        ;;
    android-arm64)
        NDK_DIR="${ANDROID_NDK_HOME:-$HOME/Android/Sdk/ndk/26.1.10909125}"
        cmake -B "$BUILD_DIR" \
            -DTARGET=android-arm64 \
            -DCMAKE_TOOLCHAIN_FILE="$NDK_DIR/build/cmake/android.toolchain.cmake" \
            -DANDROID_ABI=arm64-v8a \
            -DANDROID_PLATFORM=android-24 \
            -DCMAKE_BUILD_TYPE=Release
        cmake --build "$BUILD_DIR"
        echo "✅ ${BUILD_DIR}/penelope"
        ;;
    mac-arm64)
        cmake -B "$BUILD_DIR" \
            -DTARGET=mac-arm64 \
            -DCMAKE_BUILD_TYPE=Release \
            -DCMAKE_OSX_ARCHITECTURES=arm64
        cmake --build "$BUILD_DIR"
        echo "✅ ${BUILD_DIR}/penelope"
        ;;
    mac-x64)
        cmake -B "$BUILD_DIR" \
            -DTARGET=mac-x64 \
            -DCMAKE_BUILD_TYPE=Release
        cmake --build "$BUILD_DIR"
        echo "✅ ${BUILD_DIR}/penelope"
        ;;
    linux-arm64)
        cmake -B "$BUILD_DIR" \
            -DTARGET=linux-arm64 \
            -DCMAKE_BUILD_TYPE=Release
        cmake --build "$BUILD_DIR"
        echo "✅ ${BUILD_DIR}/penelope"
        ;;
    linux-x64)
        cmake -B "$BUILD_DIR" \
            -DTARGET=linux-x64 \
            -DCMAKE_BUILD_TYPE=Release
        cmake --build "$BUILD_DIR"
        echo "✅ ${BUILD_DIR}/penelope"
        ;;
    *)
        echo "Cible inconnue: $TARGET"
        echo "Usage: $0 [win-x64|android-arm64|linux-arm64|mac-arm64|linux-x64]"
        exit 1
        ;;
esac
