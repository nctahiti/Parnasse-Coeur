# CMakeLists.txt — Pénélope, serveur d'embedding ONNX Runtime
#
# Targets:
#   cmake -B build/win     -DTARGET=win-x64          && cmake --build build/win
#   cmake -B build/android -DCMAKE_TOOLCHAIN_FILE=... && cmake --build build/android
#   cmake -B build/linux   -DTARGET=linux-arm64       && cmake --build build/linux
#   cmake -B build/mac     -DTARGET=mac-arm64         && cmake --build build/mac

cmake_minimum_required(VERSION 3.18)
project(penelope VERSION 1.0.0 LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)

# ── Options ──────────────────────────────────────────────────────────────────
option(USE_NPU "Enable NPU execution providers" ON)
option(STATIC_LINK "Statically link ONNX Runtime" ON)

# ── Target detection ─────────────────────────────────────────────────────────
if(NOT TARGET)
    if(WIN32)
        set(TARGET "win-x64")
    elseif(ANDROID)
        set(TARGET "android-arm64")
    elseif(APPLE)
        if(CMAKE_SYSTEM_PROCESSOR MATCHES "arm64|aarch64")
            set(TARGET "mac-arm64")
        else()
            set(TARGET "mac-x64")
        endif()
    elseif(CMAKE_SYSTEM_PROCESSOR MATCHES "aarch64|arm64")
        set(TARGET "linux-arm64")
    else()
        set(TARGET "linux-x64")
    endif()
endif()

message(STATUS "[Pénélope] Cible: ${TARGET}")

# ── ONNX Runtime ─────────────────────────────────────────────────────────────
# Chemin vers ONNX Runtime pré-compilé
# Télécharger depuis: https://github.com/microsoft/onnxruntime/releases
# Puis extraire dans third_party/onnxruntime-{target}
set(ONNXRUNTIME_ROOT "${CMAKE_SOURCE_DIR}/third_party/onnxruntime-${TARGET}")
set(ONNXRUNTIME_INCLUDE_DIR "${ONNXRUNTIME_ROOT}/include")
set(ONNXRUNTIME_LIB_DIR "${ONNXRUNTIME_ROOT}/lib")

if(STATIC_LINK)
    # Statique
    if(WIN32)
        find_library(ONNXRUNTIME_LIB onnxruntime PATHS "${ONNXRUNTIME_LIB_DIR}")
        find_library(ONNXRUNTIME_PROVIDERS onnxruntime_providers_shared PATHS "${ONNXRUNTIME_LIB_DIR}")
    elseif(ANDROID)
        # Android: libonnxruntime.so + providers
        set(ONNXRUNTIME_LIB "${ONNXRUNTIME_LIB_DIR}/libonnxruntime.so")
        set(ONNXRUNTIME_PROVIDERS "${ONNXRUNTIME_LIB_DIR}/libonnxruntime_providers_shared.so")
    else()
        find_library(ONNXRUNTIME_LIB onnxruntime PATHS "${ONNXRUNTIME_LIB_DIR}")
    endif()
else()
    # Dynamique
    find_library(ONNXRUNTIME_LIB onnxruntime PATHS "${ONNXRUNTIME_LIB_DIR}")
endif()

if(NOT ONNXRUNTIME_LIB)
    message(WARNING "[Pénélope] ONNX Runtime non trouvé dans ${ONNXRUNTIME_ROOT}")
    message(WARNING "Télécharger depuis https://github.com/microsoft/onnxruntime/releases")
    message(WARNING "Et extraire dans third_party/onnxruntime-${TARGET}/")
endif()

# ── Headers-only dependencies ────────────────────────────────────────────────
# Ces fichiers sont inclus dans le dépôt (voir third_party/README.md)
set(HTTPLIB_HEADER "${CMAKE_SOURCE_DIR}/third_party/httplib.h")
set(NLOHMANN_JSON_HEADER "${CMAKE_SOURCE_DIR}/third_party/json.hpp")

if(NOT EXISTS "${HTTPLIB_HEADER}")
    message(FATAL_ERROR "httplib.h manquant — télécharger depuis https://github.com/yhirose/cpp-httplib")
endif()
if(NOT EXISTS "${NLOHMANN_JSON_HEADER}")
    message(FATAL_ERROR "json.hpp manquant — télécharger depuis https://github.com/nlohmann/json")
endif()

# ── Sources ──────────────────────────────────────────────────────────────────
set(PENELOPE_SOURCES
    main.cpp
)

set(PENELOPE_HEADERS
    ${HTTPLIB_HEADER}
    ${NLOHMANN_JSON_HEADER}
)

# ── Executable ───────────────────────────────────────────────────────────────
add_executable(penelope ${PENELOPE_SOURCES} ${PENELOPE_HEADERS})

target_include_directories(penelope PRIVATE
    ${CMAKE_SOURCE_DIR}/third_party
    ${ONNXRUNTIME_INCLUDE_DIR}
)

if(ONNXRUNTIME_LIB)
    target_link_libraries(penelope PRIVATE ${ONNXRUNTIME_LIB})
    if(ONNXRUNTIME_PROVIDERS)
        target_link_libraries(penelope PRIVATE ${ONNXRUNTIME_PROVIDERS})
    endif()
    # Copier la bibliothèque dynamique à côté de l'exécutable
    if(WIN32 AND NOT STATIC_LINK)
        add_custom_command(TARGET penelope POST_BUILD
            COMMAND ${CMAKE_COMMAND} -E copy_if_different
                "${ONNXRUNTIME_LIB_DIR}/onnxruntime.dll"
                "$<TARGET_FILE_DIR:penelope>"
        )
    elseif(ANDROID)
        add_custom_command(TARGET penelope POST_BUILD
            COMMAND ${CMAKE_COMMAND} -E copy_if_different
                "${ONNXRUNTIME_LIB_DIR}/libonnxruntime.so"
                "$<TARGET_FILE_DIR:penelope>"
        )
    endif()
endif()

# ── Compilation flags ────────────────────────────────────────────────────────
if(WIN32)
    target_compile_definitions(penelope PRIVATE _WIN32_WINNT=0x0A00)
    if(USE_NPU)
        target_compile_definitions(penelope PRIVATE USE_DML=1)
    endif()
endif()

if(ANDROID)
    target_compile_definitions(penelope PRIVATE __ANDROID__)
    if(USE_NPU)
        target_compile_definitions(penelope PRIVATE USE_NNAPI=1 USE_QNN=1)
    endif()
endif()

if(APPLE)
    if(USE_NPU)
        target_compile_definitions(penelope PRIVATE USE_COREML=1)
    endif()
endif()

# Optimisation
if(CMAKE_BUILD_TYPE STREQUAL "Release" OR NOT CMAKE_BUILD_TYPE)
    target_compile_options(penelope PRIVATE -O3 -march=native)
endif()

# ── Install ──────────────────────────────────────────────────────────────────
install(TARGETS penelope RUNTIME DESTINATION bin)
