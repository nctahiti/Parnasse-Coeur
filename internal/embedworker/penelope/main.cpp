// Pénélope — serveur d'embedding ONNX Runtime
// Usage: penelope --port 8010 --model nomic-embed-text-v1.5.onnx
//
// Pénélope tisse sa toile vectorielle le jour, et la nuit elle écoute
// vibrer les requêtes qui traversent ses fils.
// Ici, elle écoute sur le port qu'on lui donne.

#include <algorithm>
#include <chrono>
#include <cmath>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <map>
#include <sstream>
#include <string>
#include <unordered_map>
#include <vector>
#include <atomic>
#include <thread>

// Headers-only libraries (included in source tree)
// Pas d'OpenSSL — Pénélope écoute sur 127.0.0.1, pas besoin d'HTTPS
#include "httplib.h"
#include "json.hpp"

// ONNX Runtime C header
#include "onnxruntime_cxx_api.h"

using json = nlohmann::json;

// ============================================================================
// Configuration
// ============================================================================

struct Config {
    int port = 8010;
    std::string model_path = "nomic-embed-text-v1.5.onnx";
    std::string model_dir = "./models";
    std::string model_cache_dir = "./models";
    bool use_npu = true;
    int num_threads = 4;
    size_t max_seq_len = 512;
};

// ============================================================================
// WordPiece Tokenizer — le fuseau qui déroule le fil
//
// Pénélope ne peut tisser qu'avec des fils calibrés. Chaque mot doit être
// décomposé en sous-mots connus du vocabulaire BERT. Le tokenizer WordPiece
// fait exactement cela : il prend le texte brut, le normalise, le découpe
// en pré-tokens, puis applique l'algorithme de plus long préfixe pour
// trouver les sous-mots dans le vocabulaire.
//
// Vocabulaire chargé depuis vocab.txt (format BERT standard : un token
// par ligne, l'ID est le numéro de ligne, commençant à 0).
// ============================================================================

class WordPieceTokenizer {
public:
    // Tokens spéciaux BERT
    static constexpr int64_t PAD_ID = 0;
    static constexpr int64_t UNK_ID = 100;
    static constexpr int64_t CLS_ID = 101;
    static constexpr int64_t SEP_ID = 102;

    struct TokenizedOutput {
        std::vector<int64_t> input_ids;
        std::vector<int64_t> attention_mask;
        std::vector<int64_t> token_type_ids;
    };

    WordPieceTokenizer(size_t max_len = 512) : max_seq_len_(max_len) {}

    // Charger le vocabulaire depuis vocab.txt
    bool load_vocab(const std::string& vocab_path) {
        std::ifstream file(vocab_path);
        if (!file.is_open()) {
            std::cerr << "[Tokenizer] Impossible d'ouvrir: " << vocab_path << std::endl;
            return false;
        }

        vocab_.clear();
        std::string line;
        int64_t id = 0;
        while (std::getline(file, line)) {
            if (!line.empty() && line.back() == '\r') {
                line.pop_back();
            }
            vocab_[line] = id;
            id++;
        }

        std::cout << "[Tokenizer] Vocabulaire chargé: " << vocab_.size()
                  << " tokens depuis " << vocab_path << std::endl;
        return !vocab_.empty();
    }

    TokenizedOutput tokenize(const std::string& text) {
        TokenizedOutput out;

        std::string normalized = normalize(text);
        std::vector<std::string> pre_tokens = pre_tokenize(normalized);

        // [CLS]
        out.input_ids.push_back(CLS_ID);
        out.attention_mask.push_back(1);
        out.token_type_ids.push_back(0);

        for (const auto& token : pre_tokens) {
            if (token.empty()) continue;
            if (out.input_ids.size() >= max_seq_len_ - 1) break;
            wordpiece_tokenize(token, out);
        }

        // [SEP]
        if (out.input_ids.size() < max_seq_len_) {
            out.input_ids.push_back(SEP_ID);
            out.attention_mask.push_back(1);
            out.token_type_ids.push_back(0);
        }

        return out;
    }

    int64_t get_id(const std::string& token) const {
        auto it = vocab_.find(token);
        return it != vocab_.end() ? it->second : UNK_ID;
    }

private:
    std::unordered_map<std::string, int64_t> vocab_;
    size_t max_seq_len_;

    // ── Normalisation ──
    static std::string normalize(const std::string& text) {
        std::string result;
        result.reserve(text.size());

        for (size_t i = 0; i < text.size(); ) {
            unsigned char c = static_cast<unsigned char>(text[i]);

            if (c >= 0x80) {
                std::string stripped = utf8_strip_accents(text, i);
                result += stripped;
                int extra = utf8_byte_count(c) - 1;
                i += extra + 1;
            } else {
                result += std::tolower(c);
                i++;
            }
        }

        return result;
    }

    static int utf8_byte_count(unsigned char first_byte) {
        if ((first_byte & 0x80) == 0) return 1;
        if ((first_byte & 0xE0) == 0xC0) return 2;
        if ((first_byte & 0xF0) == 0xE0) return 3;
        if ((first_byte & 0xF8) == 0xF0) return 4;
        return 1;
    }

    static std::string utf8_strip_accents(const std::string& text, size_t pos) {
        unsigned char c1 = static_cast<unsigned char>(text[pos]);
        int extra = utf8_byte_count(c1) - 1;

        if (extra == 1 && pos + 1 < text.size()) {
            unsigned char c2 = static_cast<unsigned char>(text[pos + 1]);
            if (c1 == 0xC3) {
                if (c2 >= 0xA0 && c2 <= 0xA6) return std::string(1, 'a');
                if (c2 == 0xA7) return std::string(1, 'c');
                if (c2 >= 0xA8 && c2 <= 0xAB) return std::string(1, 'e');
                if (c2 >= 0xAC && c2 <= 0xAF) return std::string(1, 'i');
                if (c2 == 0xB1) return std::string(1, 'n');
                if (c2 >= 0xB2 && c2 <= 0xB6) return std::string(1, 'o');
                if (c2 >= 0xB9 && c2 <= 0xBC) return std::string(1, 'u');
                if (c2 == 0xBF) return std::string(1, 'y');
            }
        }

        return text.substr(pos, extra + 1);
    }

    // ── Pré-tokenisation ──
    static std::vector<std::string> pre_tokenize(const std::string& text) {
        std::vector<std::string> tokens;
        std::string current;

        for (size_t i = 0; i < text.size(); ) {
            unsigned char c = static_cast<unsigned char>(text[i]);

            if (c == ' ' || c == '\t' || c == '\n' || c == '\r') {
                if (!current.empty()) {
                    split_punctuation(current, tokens);
                    current.clear();
                }
                i++;
                continue;
            }

            if (c >= 0x80) {
                if (is_cjk(text, i)) {
                    if (!current.empty()) {
                        split_punctuation(current, tokens);
                        current.clear();
                    }
                    int extra = utf8_byte_count(c) - 1;
                    tokens.push_back(text.substr(i, extra + 1));
                    i += extra + 1;
                    continue;
                }
                int extra = utf8_byte_count(c) - 1;
                current += text.substr(i, extra + 1);
                i += extra + 1;
                continue;
            }

            if (ispunct(c)) {
                if (!current.empty()) {
                    split_punctuation(current, tokens);
                    current.clear();
                }
                tokens.push_back(std::string(1, c));
                i++;
                continue;
            }

            current += c;
            i++;
        }

        if (!current.empty()) {
            split_punctuation(current, tokens);
        }

        return tokens;
    }

    static void split_punctuation(const std::string& word, std::vector<std::string>& tokens) {
        std::string current;
        for (size_t i = 0; i < word.size(); ++i) {
            unsigned char c = static_cast<unsigned char>(word[i]);
            if (c < 0x80 && ispunct(c)) {
                if (!current.empty()) {
                    tokens.push_back(current);
                    current.clear();
                }
                tokens.push_back(std::string(1, c));
            } else {
                current += word[i];
            }
        }
        if (!current.empty()) {
            tokens.push_back(current);
        }
    }

    static bool is_cjk(const std::string& text, size_t pos) {
        unsigned char c = static_cast<unsigned char>(text[pos]);
        if ((c & 0xF0) == 0xE0 && pos + 2 < text.size()) {
            unsigned char c2 = static_cast<unsigned char>(text[pos + 1]);
            if (c == 0xE4 && c2 >= 0xB8) return true;
            if (c >= 0xE5 && c <= 0xE9) return true;
            if (c == 0xE3 && c2 >= 0x90) return true;
        }
        return false;
    }

    // ── WordPiece ──
    void wordpiece_tokenize(const std::string& token, TokenizedOutput& out) {
        auto it = vocab_.find(token);
        if (it != vocab_.end()) {
            add_token(it->second, out);
            return;
        }

        std::string remaining = token;
        bool first_subtoken = true;

        while (!remaining.empty()) {
            if (out.input_ids.size() >= max_seq_len_ - 1) break;

            size_t best_len = 0;
            int64_t best_id = UNK_ID;

            for (size_t len = remaining.size(); len > 0; --len) {
                std::string candidate = remaining.substr(0, len);
                if (!first_subtoken) {
                    candidate = "##" + candidate;
                }

                auto it2 = vocab_.find(candidate);
                if (it2 != vocab_.end()) {
                    best_len = len;
                    best_id = it2->second;
                    break;
                }
            }

            if (best_len == 0) {
                add_token(UNK_ID, out);
                break;
            }

            add_token(best_id, out);
            remaining = remaining.substr(best_len);
            first_subtoken = false;
        }
    }

    void add_token(int64_t id, TokenizedOutput& out) {
        out.input_ids.push_back(id);
        out.attention_mask.push_back(1);
        out.token_type_ids.push_back(0);
    }
};

// ============================================================================
// ONNX Embedder — le métier à tisser de Pénélope
// ============================================================================

class OnnxEmbedder {
public:
    OnnxEmbedder(Config cfg) : config_(std::move(cfg)) {}

    ~OnnxEmbedder() = default;

    bool load() {
        try {
            env_ = Ort::Env(OrtLoggingLevel::ORT_LOGGING_LEVEL_WARNING, "penelope");

            Ort::SessionOptions session_options;
            session_options.SetIntraOpNumThreads(config_.num_threads);
            session_options.SetGraphOptimizationLevel(GraphOptimizationLevel::ORT_ENABLE_ALL);

            if (config_.use_npu) {
                configureNPU(session_options);
            }

#ifdef _WIN32
            std::wstring wpath(config_.model_path.begin(), config_.model_path.end());
            session_ = Ort::Session(env_, wpath.c_str(), session_options);
#else
            session_ = Ort::Session(env_, config_.model_path.c_str(), session_options);
#endif
            printModelInfo();

            Ort::AllocatorWithDefaultOptions allocator;
            size_t num_inputs = session_.GetInputCount();
            input_names_.resize(num_inputs);
            for (size_t i = 0; i < num_inputs; ++i) {
                auto name = session_.GetInputNameAllocated(i, allocator);
                input_names_[i] = name.get();
            }

            size_t num_outputs = session_.GetOutputCount();
            output_names_.resize(num_outputs);
            for (size_t i = 0; i < num_outputs; ++i) {
                auto name = session_.GetOutputNameAllocated(i, allocator);
                output_names_[i] = name.get();
            }

            auto output_info = session_.GetOutputTypeInfo(0).GetTensorTypeAndShapeInfo();
            auto output_shape = output_info.GetShape();
            embedding_dim_ = output_shape.back();
            if (embedding_dim_ <= 0) embedding_dim_ = 768;

            std::cout << "[Pénélope] Embedding dim: " << embedding_dim_ << std::endl;
            std::cout << "[Pénélope] Entrées: ";
            for (const auto& n : input_names_) std::cout << n << " ";
            std::cout << std::endl;

            std::string vocab_path = config_.model_dir + "/vocab.txt";
            if (!tokenizer_.load_vocab(vocab_path)) {
                std::cerr << "[Pénélope] Échec chargement vocabulaire: " << vocab_path << std::endl;
                return false;
            }

            // Extraire le nom du modèle (dernier segment sans extension)
            {
                size_t last_slash = config_.model_path.find_last_of("/\\");
                std::string fname = (last_slash != std::string::npos)
                    ? config_.model_path.substr(last_slash + 1)
                    : config_.model_path;
                size_t dot = fname.rfind('.');
                model_name_ = (dot != std::string::npos) ? fname.substr(0, dot) : fname;
            }

            ready_ = true;
            return true;
        } catch (const Ort::Exception& e) {
            std::cerr << "[Pénélope] Erreur chargement ONNX: " << e.what() << std::endl;
            return false;
        }
    }

    std::vector<float> embed(const std::string& text) {
        if (!ready_) return {};

        request_count_++;

        try {
            auto tokens = tokenizer_.tokenize(text);
            if (tokens.input_ids.empty()) {
                return {};
            }

            size_t seq_len = tokens.input_ids.size();
            Ort::MemoryInfo memory_info = Ort::MemoryInfo::CreateCpu(
                OrtArenaAllocator, OrtMemTypeDefault);

            std::vector<int64_t> shape = {1, static_cast<int64_t>(seq_len)};

            // Préparer les entrées dans l'ordre du modèle ONNX (match par nom)
            // Ordre: input_ids, token_type_ids, attention_mask
            std::vector<Ort::Value> input_tensors;
            input_tensors.reserve(input_names_.size());

            for (size_t i = 0; i < input_names_.size(); ++i) {
                if (input_names_[i] == "input_ids") {
                    input_tensors.emplace_back(Ort::Value::CreateTensor<int64_t>(
                        memory_info, tokens.input_ids.data(), tokens.input_ids.size(),
                        shape.data(), shape.size()));
                } else if (input_names_[i] == "attention_mask") {
                    input_tensors.emplace_back(Ort::Value::CreateTensor<int64_t>(
                        memory_info, tokens.attention_mask.data(), tokens.attention_mask.size(),
                        shape.data(), shape.size()));
                } else if (input_names_[i] == "token_type_ids") {
                    input_tensors.emplace_back(Ort::Value::CreateTensor<int64_t>(
                        memory_info, tokens.token_type_ids.data(), tokens.token_type_ids.size(),
                        shape.data(), shape.size()));
                } else {
                    return {};
                }
            }

            std::vector<const char*> input_name_ptrs;
            for (const auto& n : input_names_) input_name_ptrs.push_back(n.c_str());
            std::vector<const char*> output_name_ptrs;
            for (const auto& n : output_names_) output_name_ptrs.push_back(n.c_str());

            auto start = std::chrono::high_resolution_clock::now();

            auto output_tensors = session_.Run(Ort::RunOptions{nullptr},
                input_name_ptrs.data(), input_tensors.data(), input_tensors.size(),
                output_name_ptrs.data(), output_name_ptrs.size());

            auto end = std::chrono::high_resolution_clock::now();
            auto us = std::chrono::duration_cast<std::chrono::microseconds>(end - start).count();
            total_inference_us_ += us;

            float* output_data = output_tensors[0].GetTensorMutableData<float>();
            auto output_shape = output_tensors[0].GetTensorTypeAndShapeInfo().GetShape();

            size_t out_seq_len = output_shape[1];
            size_t hidden_dim = output_shape[2];

            if (hidden_dim != embedding_dim_) {
                embedding_dim_ = hidden_dim;
            }

            // Mean pooling avec masque d'attention
            std::vector<float> embedding(embedding_dim_, 0.0f);
            size_t valid_tokens = 0;

            for (size_t s = 0; s < out_seq_len; ++s) {
                if (s < tokens.attention_mask.size() && tokens.attention_mask[s] == 0) continue;
                for (size_t d = 0; d < embedding_dim_; ++d) {
                    embedding[d] += output_data[s * embedding_dim_ + d];
                }
                valid_tokens++;
            }

            if (valid_tokens == 0) return {};

            for (auto& v : embedding) v /= static_cast<float>(valid_tokens);

            // L2 normalization
            float norm = 0.0f;
            for (auto& v : embedding) norm += v * v;
            norm = std::sqrt(norm + 1e-12f);
            for (auto& v : embedding) v /= norm;

            return embedding;

        } catch (const Ort::Exception& e) {
            std::cerr << "[Pénélope] Erreur inférence: " << e.what() << std::endl;
            return {};
        }
    }

    bool is_ready() const { return ready_; }
    size_t embedding_dim() const { return embedding_dim_; }
    uint64_t request_count() const { return request_count_.load(); }
    uint64_t total_inference_us() const { return total_inference_us_.load(); }
    const std::string& model_path() const { return config_.model_path; }
    const std::string& model_dir() const { return config_.model_dir; }
    const std::string& npu_backend() const { return npu_backend_; }
    const std::map<std::string, bool>& providers() const { return providers_; }
    const std::string& model_name() const { return model_name_; }

private:
    void printModelInfo() {
        std::cout << "[Pénélope] Modèle chargé: " << config_.model_path << std::endl;
        try {
            size_t num_inputs = session_.GetInputCount();
            size_t num_outputs = session_.GetOutputCount();
            std::cout << "[Pénélope] " << num_inputs << " entrée(s), "
                      << num_outputs << " sortie(s)" << std::endl;
            Ort::AllocatorWithDefaultOptions allocator;
            for (size_t i = 0; i < num_inputs; ++i) {
                auto name = session_.GetInputNameAllocated(i, allocator);
                auto info = session_.GetInputTypeInfo(i).GetTensorTypeAndShapeInfo();
                auto shape = info.GetShape();
                std::cout << "  [" << i << "] " << name.get() << " (";
                for (size_t j = 0; j < shape.size(); ++j) {
                    if (j > 0) std::cout << "x";
                    std::cout << shape[j];
                }
                std::cout << ")" << std::endl;
            }
        } catch (...) {}
    }

    void configureNPU(Ort::SessionOptions& options) {
        // CPU toujours dispo
        providers_["cpu"] = true;

#if defined(_WIN32)
        // DirectML — nécessite onnxruntime avec support GPU (DLL séparée)
        // Le package GPU 1.20.1 (322 Mo) contient CUDA+TensorRT mais pas DML standalone.
        // Pour DirectML : utiliser le NuGet Microsoft.AI.DirectML ou passer par CUDA.
        providers_["directml"] = false;
        providers_["cuda"] = false;
        std::cout << "[Pénélope] DirectML/CUDA: non disponible — package GPU requis" << std::endl;
#endif

#if defined(__ANDROID__)
        try {
            uint32_t nnapi_flags = 0;
            Ort::ThrowOnError(OrtSessionOptionsAppendExecutionProvider_Nnapi(options, nnapi_flags));
            providers_["nnapi"] = true;
            npu_backend_ = "NNAPI";
            std::cout << "[Pénélope] NPU: NNAPI activé" << std::endl;
            return;
        } catch (...) {
            providers_["nnapi"] = false;
        }
        try {
            Ort::ThrowOnError(OrtSessionOptionsAppendExecutionProvider_QNN(options, nullptr));
            providers_["qnn"] = true;
            npu_backend_ = "QNN";
            std::cout << "[Pénélope] NPU: QNN activé" << std::endl;
            return;
        } catch (...) {
            providers_["qnn"] = false;
        }
#endif

#if defined(__APPLE__)
        try {
            Ort::ThrowOnError(OrtSessionOptionsAppendExecutionProvider_CoreML(options, 0));
            providers_["coreml"] = true;
            npu_backend_ = "CoreML";
            std::cout << "[Pénélope] NPU: CoreML activé" << std::endl;
            return;
        } catch (...) {
            providers_["coreml"] = false;
        }
#endif

        npu_backend_ = "CPU";
        std::cout << "[Pénélope] NPU: CPU (pas de GPU/NPU détecté)" << std::endl;
    }

    Config config_;
    Ort::Env env_{nullptr};
    Ort::Session session_{nullptr};

    std::vector<std::string> input_names_;
    std::vector<std::string> output_names_;
    size_t embedding_dim_ = 0;
    std::string npu_backend_ = "CPU";
    std::string model_name_;

    // Providers détectés : nom → disponible
    std::map<std::string, bool> providers_;

    WordPieceTokenizer tokenizer_{512};

    std::atomic<bool> ready_{false};
    std::atomic<uint64_t> request_count_{0};
    std::atomic<uint64_t> total_inference_us_{0};
};

// ============================================================================
// Main
// ============================================================================

int main(int argc, char* argv[]) {
    Config config;

    for (int i = 1; i < argc; ++i) {
        std::string arg = argv[i];
        if (arg == "--port" && i + 1 < argc) {
            config.port = std::stoi(argv[++i]);
        } else if (arg == "--model" && i + 1 < argc) {
            config.model_path = argv[++i];
        } else if (arg == "--model-dir" && i + 1 < argc) {
            config.model_dir = argv[++i];
        } else if (arg == "--cache" && i + 1 < argc) {
            config.model_cache_dir = argv[++i];
        } else if (arg == "--no-npu") {
            config.use_npu = false;
        } else if (arg == "--threads" && i + 1 < argc) {
            config.num_threads = std::stoi(argv[++i]);
        } else if (arg == "--help" || arg == "-h") {
            std::cout << "Pénélope — serveur d'embedding ONNX Runtime\n"
                      << "Usage: penelope --port 8010 --model model.onnx [options]\n"
                      << "Options:\n"
                      << "  --port PORT        Port d'écoute (défaut: 8010)\n"
                      << "  --model PATH       Chemin du modèle ONNX\n"
                      << "  --model-dir DIR    Dossier du modèle (contient vocab.txt)\n"
                      << "  --cache DIR        Dossier cache (défaut: ./models)\n"
                      << "  --no-npu           Désactiver la détection NPU\n"
                      << "  --threads N        Threads CPU (défaut: 4)\n"
                      << "  --help             Cette aide\n";
            return 0;
        }
    }

    // Déduire model_dir du chemin du modèle
    if (config.model_dir == "./models") {
        size_t last_slash = config.model_path.find_last_of("/\\");
        if (last_slash != std::string::npos) {
            config.model_dir = config.model_path.substr(0, last_slash);
        }
    }

    std::cout << "\n"
              << "  ╭─────────────────────────────────╮\n"
              << "  │         Pénélope  🕷️             │\n"
              << "  │   serveur d'embedding ONNX       │\n"
              << "  ╰─────────────────────────────────╯\n"
              << std::endl;

    std::cout << "[Pénélope] Modèle: " << config.model_path << std::endl;
    std::cout << "[Pénélope] Dossier modèle: " << config.model_dir << std::endl;

    OnnxEmbedder embedder(config);
    if (!embedder.load()) {
        std::cerr << "[Pénélope] Échec chargement modèle: " << config.model_path << std::endl;
        return 1;
    }

    std::cout << "[Pénélope] Backend: " << embedder.npu_backend() << std::endl;
    std::cout << "[Pénélope] Dimension: " << embedder.embedding_dim() << std::endl;

    httplib::Server svr;

    svr.set_pre_routing_handler([](const httplib::Request& req, httplib::Response& res) {
        res.set_header("Access-Control-Allow-Origin", "*");
        res.set_header("Access-Control-Allow-Methods", "GET, POST, OPTIONS");
        res.set_header("Access-Control-Allow-Headers", "Content-Type, Authorization");
        if (req.method == "OPTIONS") {
            return httplib::Server::HandlerResponse::Handled;
        }
        return httplib::Server::HandlerResponse::Unhandled;
    });

    // GET /health
    svr.Get("/health", [&](const httplib::Request&, httplib::Response& res) {
        json j = {
            {"status", "ok"},
            {"backend", embedder.npu_backend()},
            {"dim", embedder.embedding_dim()}
        };
        res.set_content(j.dump(), "application/json");
    });

    // GET /stats
    svr.Get("/stats", [&](const httplib::Request&, httplib::Response& res) {
        // Providers
        json providers = json::object();
        for (const auto& [name, avail] : embedder.providers()) {
            providers[name] = {
                {"available", avail},
                {"active", embedder.npu_backend() == name ||
                           (name == "cpu" && embedder.npu_backend() == "CPU")}
            };
        }

        // Modèles disponibles dans le dossier
        json available_models = json::array();
        {
            std::string scan_dir = embedder.model_dir();
            for (const auto& entry : std::filesystem::directory_iterator(scan_dir)) {
                if (entry.is_regular_file() && entry.path().extension() == ".onnx") {
                    available_models.push_back({
                        {"name", entry.path().filename().string()},
                        {"size", entry.file_size()}
                    });
                }
            }
        }

        json stats = {
            {"requests", embedder.request_count()},
            {"inference_us", embedder.total_inference_us()},
            {"model", embedder.model_name()},
            {"model_path", embedder.model_path()},
            {"backend", embedder.npu_backend()},
            {"embedding_dim", embedder.embedding_dim()},
            {"ready", embedder.is_ready()},
            {"providers", providers},
            {"loaded_models", json::array({embedder.model_name()})},
            {"available_models", available_models}
        };
        res.set_content(stats.dump(), "application/json");
    });

    // GET /models — liste des modèles
    svr.Get("/models", [&](const httplib::Request&, httplib::Response& res) {
        json models = json::array();

        // Modèle chargé
        models.push_back({
            {"name", embedder.model_name()},
            {"path", embedder.model_path()},
            {"loaded", true},
            {"dim", embedder.embedding_dim()},
            {"backend", embedder.npu_backend()},
            {"requests", embedder.request_count()}
        });

        // Modèles disponibles non chargés
        std::string scan_dir = embedder.model_dir();
        for (const auto& entry : std::filesystem::directory_iterator(scan_dir)) {
            if (entry.is_regular_file() && entry.path().extension() == ".onnx") {
                std::string fname = entry.path().filename().string();
                if (fname != embedder.model_name() + ".onnx") {
                    models.push_back({
                        {"name", fname},
                        {"path", entry.path().string()},
                        {"loaded", false},
                        {"size", entry.file_size()}
                    });
                }
            }
        }

        res.set_content(models.dump(), "application/json");
    });

    // POST /v1/embeddings (OpenAI-compatible)
    svr.Post("/v1/embeddings", [&](const httplib::Request& req, httplib::Response& res) {
        try {
            auto body = json::parse(req.body);

            std::string model = body.value("model", "default");
            std::string input;

            if (body["input"].is_string()) {
                input = body["input"].get<std::string>();
            } else if (body["input"].is_array()) {
                input = body["input"][0].get<std::string>();
            } else {
                res.status = 400;
                res.set_content(R"({"error":"input must be string or array"})", "application/json");
                return;
            }

            auto embedding = embedder.embed(input);

            if (embedding.empty()) {
                res.status = 500;
                res.set_content(R"({"error":"embedding failed"})", "application/json");
                return;
            }

            json result = {
                {"object", "list"},
                {"model", model},
                {"data", json::array({{
                    {"object", "embedding"},
                    {"embedding", embedding},
                    {"index", 0}
                }})},
                {"usage", {
                    {"prompt_tokens", static_cast<int>(input.size() / 4)},
                    {"total_tokens", static_cast<int>(input.size() / 4)}
                }}
            };

            res.set_content(result.dump(), "application/json");

        } catch (const json::parse_error& e) {
            res.status = 400;
            json err = {{"error", std::string("JSON parse error: ") + e.what()}};
            res.set_content(err.dump(), "application/json");
        } catch (const std::exception& e) {
            res.status = 500;
            json err = {{"error", std::string("Internal error: ") + e.what()}};
            res.set_content(err.dump(), "application/json");
        }
    });

    svr.set_error_handler([](const httplib::Request& req, httplib::Response& res) {
        if (res.status == 404) {
            json err = {{"error", "not_found"}, {"path", req.path}};
            res.set_content(err.dump(), "application/json");
        }
    });

    std::cout << "[Pénélope] Toile déployée sur :" << config.port << std::endl;
    std::cout << "[Pénélope] En écoute sur http://127.0.0.1:" << config.port << std::endl;

    svr.listen("127.0.0.1", config.port);

    std::cout << "[Pénélope] Arrêtée." << std::endl;
    return 0;
}
