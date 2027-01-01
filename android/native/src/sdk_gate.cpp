#include "sdk_gate.h"
#include "runtime_method.h"
#include "sdk_config.h"
#include "sdk_auth_scope.h"
#include "sdk_gate_profile.h"
#include "api_redirect_profile.h"
#include "api_redirect_url.h"
#include "catalog_resource_url.h"
#include "clone_bundle_cache.h"
#include "api_url_observation.h"
#include "prologue_diagnostic_profile.h"
#include "start_diagnostic_profile.h"
#include "moderation_profile.h"
#include "resource_gate.h"

#ifndef SERAPH_SDK_ONLY
#define SERAPH_SDK_ONLY 0
#endif
#ifndef SERAPH_GAME_API_REDIRECT
#define SERAPH_GAME_API_REDIRECT 0
#endif
#if SERAPH_SDK_ONLY
#include "init_gate.h"
#include "shadowhook.h"
#include "elf_exports.h"
#endif

#include <android/log.h>
#include <fcntl.h>
#include <link.h>
#include <sys/stat.h>
#include <unistd.h>
#include <atomic>
#include <array>
#include <cerrno>
#include <cstdio>
#include <cstring>
#include <limits.h>
#include <mutex>
#include <string>
#include <vector>

namespace seraph {
namespace {
constexpr bool kCompiled = SERAPH_SDK_ONLY != 0;
constexpr bool kGameApiRedirectCompiled = SERAPH_GAME_API_REDIRECT != 0;
std::atomic<bool> g_cancelled{false};
std::atomic<bool> g_requested{false};
std::atomic<bool> g_config_ready{false};
std::atomic<bool> g_hook_installed{false};
std::atomic<bool> g_runtime_ready{false};
std::atomic<bool> g_dispatcher_verified{false};
std::atomic<bool> g_dictionary_verified{false};
std::atomic<bool> g_pristine_entry_verified{false};
std::atomic<bool> g_owned_prefix_checked{false};
std::atomic<bool> g_redirect_requested{false};
std::atomic<bool> g_redirect_hooks_installed{false};
std::atomic<bool> g_redirect_ready{false};
std::atomic<bool> g_get_url_fallback_active{false};
std::atomic<bool> g_redirect_abi_observed{false};
std::atomic<unsigned> g_redirect_urls_seen{0}, g_redirect_rewrites{0};
std::atomic<unsigned> g_redirect_header_injections{0}, g_redirect_key_returns{0};
std::atomic<unsigned> g_redirect_abi_mismatches{0};
std::atomic<unsigned> g_redirect_method_info_mismatches{0};
std::atomic<unsigned> g_redirect_official_urls{0}, g_redirect_file_urls{0}, g_redirect_local_urls{0};
std::atomic<unsigned> g_redirect_other_http_urls{0}, g_redirect_other_urls{0};
std::atomic<unsigned> g_redirect_string_allocation_failures{0}, g_redirect_string_root_failures{0};
std::atomic<unsigned> g_redirect_get_url_calls{0}, g_redirect_get_url_readbacks{0};
std::atomic<unsigned> g_public_maintenance_matches{0}, g_public_maintenance_rewrites{0};
std::atomic<unsigned> g_catalog_hash_matches{0}, g_catalog_hash_rewrites{0};
std::atomic<unsigned> g_catalog_binary_matches{0}, g_catalog_binary_rewrites{0};
std::atomic<unsigned> g_catalog_target_rejections{0};
std::atomic<unsigned> g_bundle_cache_matches{0}, g_bundle_cache_rewrites{0}, g_bundle_cache_rejections{0};
std::atomic<unsigned> g_supplemental_bundle_matches{0}, g_supplemental_bundle_rewrites{0}, g_supplemental_bundle_rejections{0};
std::atomic<bool> g_diagnostic_hooks_installed{false};
[[maybe_unused]] std::atomic<bool> g_diagnostic_ready{false};
std::atomic<unsigned> g_diagnostic_error{0}, g_diagnostic_abi_mismatches{0}, g_diagnostic_rejected_calls{0};
std::atomic<unsigned> g_diagnostic_method_info_mismatches{0}, g_dialog_error_calls{0}, g_sdk_set_config_calls{0};
std::atomic<unsigned> g_sdk_server_url_config_calls{0}, g_sdk_config_local_origin{0}, g_sdk_config_official_origin{0};
std::atomic<bool> g_dialog_error_code_present{false};
std::atomic<std::int32_t> g_dialog_error_code{0};
std::atomic<bool> g_verify_observer_ready{false}, g_verify_observer_installed{false};
std::atomic<bool> g_state_observer_ready{false}, g_state_observer_installed{false};
std::atomic<unsigned> g_verify_observer_error{0}, g_state_observer_error{0};
std::atomic<unsigned> g_start_diagnostic_abi_mismatches{0}, g_start_diagnostic_rejected_calls{0};
std::atomic<unsigned> g_start_diagnostic_method_info_mismatches{0};
std::atomic<unsigned> g_signature_verify_calls{0}, g_signature_verify_true_returns{0}, g_signature_verify_false_returns{0};
std::atomic<unsigned> g_start_state_calls{0}, g_start_state_seen_mask{0}, g_start_state_invalid_returns{0};
std::atomic<std::int32_t> g_start_state_value{-1};
std::atomic<unsigned> g_unity_type_reference_resolutions{0}, g_unity_class_name_misses{0};
std::atomic<unsigned> g_unity_type_reference_error{0};
std::atomic<unsigned> g_request_index_resolutions{0}, g_request_class_name_misses{0};
std::atomic<unsigned> g_request_type_reference_error{0};
std::atomic<bool> g_game_public_key_spki_prepared{false};
std::atomic<bool> g_moderation_ready{false}, g_moderation_hook_installed{false};
std::atomic<unsigned> g_moderation_error{0}, g_moderation_entries{0}, g_moderation_original_calls{0};
std::atomic<unsigned> g_moderation_true_returns{0}, g_moderation_false_returns{0};
std::atomic<unsigned> g_moderation_rejected_calls{0}, g_moderation_abi_mismatches{0};
std::atomic<unsigned> g_moderation_method_info_mismatches{0};
#if SERAPH_GAME_API_REDIRECT
std::mutex g_url_observation_mutex;
std::array<api_observation::Record, api_observation::kCapacity> g_url_observations{};
std::atomic<unsigned> g_url_observations_used{0}, g_url_observation_overflow{0};
std::atomic<unsigned> g_url_observation_revision{0};
#endif
std::atomic<unsigned> g_key_abi_calls{0}, g_headers_abi_calls{0}, g_get_url_abi_calls{0},
    g_set_url_abi_calls{0}, g_send_abi_calls{0};
#if SERAPH_SDK_ONLY
std::array<unsigned char, 16> g_owned_prefix{};
#endif
#if SERAPH_SDK_ONLY
std::atomic<std::uintptr_t> g_module_base{0};
std::uintptr_t g_runtime_module_base = 0;
std::string g_installed_apk_root;
std::atomic<bool> g_installed_apk_root_ready{false};
std::atomic<unsigned> g_installed_apk_root_error{0};
std::atomic<unsigned> g_installed_catalog_rewrites{0};
#endif
std::atomic<unsigned> g_error{0};
std::atomic<unsigned> g_entries{0}, g_original_calls{0}, g_true_returns{0}, g_false_returns{0};
std::atomic<unsigned> g_rejected_calls{0}, g_exception_flags{0};
std::mutex g_config_mutex;
SdkLocalConfig g_config;

enum Error : unsigned {
    None = 0, Mode = 1, File = 2, Schema = 3, Inputs = 4, Observer = 5,
    Elf = 6, Backend = 7, Exports = 8, Lease = 9, Declaration = 10,
    Dispatcher = 11, Dictionary = 12, ManagedObjects = 13, Cancelled = 14,
    EarlyEntry = 15, Recursion = 16, Thread = 17, Unexpected = 18,
    ApiRedirectConfig = 19, ApiRedirectEntry = 20, ApiRedirectManaged = 21,
    ModerationDeclaration = 22, ModerationEntry = 23, ModerationCall = 24
};

void persist_sdk_failure_record(const char* phase, unsigned error,
    const char* detail = nullptr) noexcept {
    char line[512]{};
    const auto module_base = g_module_base.load(std::memory_order_acquire);
    const auto cancelled = g_cancelled.load(std::memory_order_acquire);
    const int length = std::snprintf(line, sizeof(line),
        "phase=%s pid=%d error=%u g_hook_installed=%s "
        "g_redirect_hooks_installed=%s g_module_base=%p "
        "g_runtime_module_base=%p g_cancelled=%s detail=%s\n",
        phase == nullptr ? "unknown" : phase, static_cast<int>(getpid()), error,
        g_hook_installed.load(std::memory_order_acquire) ? "true" : "false",
        g_redirect_hooks_installed.load(std::memory_order_acquire) ? "true" : "false",
        reinterpret_cast<void*>(module_base),
        reinterpret_cast<void*>(g_runtime_module_base),
        cancelled ? "true" : "false",
        detail == nullptr ? "" : detail);
    if (length <= 0) return;
    const std::size_t count = static_cast<std::size_t>(length) < sizeof(line)
        ? static_cast<std::size_t>(length) : sizeof(line) - 1;
    const int descriptor = open(
        "/data/user/0/com.heavenburnsred.seraph/files/seraph-sdk-failure.log",
        O_WRONLY | O_CREAT | O_APPEND | O_CLOEXEC, 0600);
    if (descriptor < 0) return;
    const char* cursor = line;
    std::size_t remaining = count;
    while (remaining != 0) {
        const ssize_t written = write(descriptor, cursor, remaining);
        if (written > 0) {
            cursor += written;
            remaining -= static_cast<std::size_t>(written);
        } else if (written < 0 && errno == EINTR) {
            continue;
        } else {
            break;
        }
    }
    close(descriptor);
}

void fail(Error error) noexcept {
    unsigned expected = 0;
    g_error.compare_exchange_strong(expected, error, std::memory_order_acq_rel);
    g_cancelled.store(true, std::memory_order_release);
    g_runtime_ready.store(false, std::memory_order_release);
    __android_log_print(ANDROID_LOG_INFO, "SeraphSdk", "sdk_phase=rejected sdk_error=%u", static_cast<unsigned>(error));
    persist_sdk_failure_record("sdk_error", static_cast<unsigned>(error));
}
void wipe(std::string& data) noexcept {
    volatile char* bytes = data.empty() ? nullptr : &data[0];
    for (std::size_t i = 0; i < data.size(); ++i) bytes[i] = 0;
    data.clear();
}
bool same_stat(const struct stat& a, const struct stat& b) noexcept {
    return a.st_dev == b.st_dev && a.st_ino == b.st_ino && a.st_size == b.st_size &&
        a.st_uid == b.st_uid && a.st_mode == b.st_mode && a.st_nlink == b.st_nlink &&
        a.st_mtim.tv_sec == b.st_mtim.tv_sec && a.st_mtim.tv_nsec == b.st_mtim.tv_nsec &&
        a.st_ctim.tv_sec == b.st_ctim.tv_sec && a.st_ctim.tv_nsec == b.st_ctim.tv_nsec;
}
bool read_private(const std::string& path, SdkLocalConfig& config) {
    if (path.empty() || path.size() >= PATH_MAX || path.front() != '/') return false;
    struct stat direct{};
    if (lstat(path.c_str(), &direct) != 0 || !S_ISDIR(direct.st_mode) || direct.st_uid != getuid()) return false;
    char canonical[PATH_MAX]{};
    if (realpath(path.c_str(), canonical) == nullptr) return false;
    const std::string root(canonical);
    const std::string suffix = std::string("/") + sdk_profile::kPackage + "/files";
    if ((root.rfind("/data/user/", 0) != 0 && root.rfind("/data/user_de/", 0) != 0 &&
         root.rfind("/data/data/", 0) != 0) || root.size() <= suffix.size() ||
        root.compare(root.size() - suffix.size(), suffix.size(), suffix) != 0) return false;
    const int directory = open(root.c_str(), O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
    if (directory < 0) return false;
    struct stat directory_stat{};
    if (fstat(directory, &directory_stat) != 0 || !S_ISDIR(directory_stat.st_mode) ||
        directory_stat.st_uid != getuid() || directory_stat.st_dev != direct.st_dev ||
        directory_stat.st_ino != direct.st_ino) { close(directory); return false; }
    const int fd = openat(directory, sdk_profile::kPrivateFile, O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
    close(directory);
    if (fd < 0) return false;
    struct stat before{}, after{};
    bool ok = fstat(fd, &before) == 0 && valid_sdk_private_metadata(S_ISREG(before.st_mode), before.st_uid,
        getuid(), before.st_mode & 07777, before.st_nlink, before.st_size);
    std::string text;
    if (ok) {
        text.resize(static_cast<std::size_t>(before.st_size));
        std::size_t done = 0;
        while (done < text.size()) {
            const auto count = read(fd, &text[done], text.size() - done);
            if (count < 0 && errno == EINTR) continue;
            if (count <= 0) { ok = false; break; }
            done += static_cast<std::size_t>(count);
        }
        char extra = 0;
        if (ok && read(fd, &extra, 1) != 0) ok = false;
        ok = ok && fstat(fd, &after) == 0 && same_stat(before, after);
    }
    if (close(fd) != 0) ok = false;
    if (ok) ok = parse_sdk_local_config(text, config);
    wipe(text);
    return ok;
}

int base64_value(unsigned char value) noexcept {
    if (value >= 'A' && value <= 'Z') return value - 'A';
    if (value >= 'a' && value <= 'z') return value - 'a' + 26;
    if (value >= '0' && value <= '9') return value - '0' + 52;
    if (value == '+') return 62;
    if (value == '/') return 63;
    return -1;
}

bool der_length(const std::vector<unsigned char>& bytes, std::size_t& cursor, std::size_t& length) noexcept {
    if (cursor >= bytes.size()) return false;
    const unsigned char first = bytes[cursor++];
    if ((first & 0x80u) == 0) { length = first; return true; }
    const unsigned count = first & 0x7fu;
    if (count == 0 || count > 2 || count > bytes.size() - cursor || bytes[cursor] == 0) return false;
    length = 0;
    for (unsigned i = 0; i < count; ++i) length = (length << 8) | bytes[cursor++];
    return length >= 128;
}

bool decode_public_key_base64(const std::string& encoded, std::vector<unsigned char>& der) {
    if (encoded.size() < 128 || encoded.size() > 1024 || encoded.size() % 4 != 0) return false;
    der.clear();
    der.reserve(encoded.size() / 4 * 3);
    std::uint32_t accumulator = 0;
    unsigned available = 0;
    unsigned padding = 0;
    bool saw_padding = false;
    for (std::size_t i = 0; i < encoded.size(); ++i) {
        const unsigned char value = static_cast<unsigned char>(encoded[i]);
        if (value == '=') {
            saw_padding = true;
            ++padding;
            if (padding > 2 || i < encoded.size() - 2) return false;
            continue;
        }
        const int decoded = base64_value(value);
        if (decoded < 0 || saw_padding) return false;
        accumulator = (accumulator << 6) | static_cast<unsigned>(decoded);
        available += 6;
        if (available >= 8) {
            available -= 8;
            der.push_back(static_cast<unsigned char>((accumulator >> available) & 0xffu));
        }
    }
    if ((padding == 2 && encoded[encoded.size() - 3] == '=') ||
        (padding == 1 && encoded[encoded.size() - 2] == '=')) return false;
    if ((padding == 2 && (accumulator & 0x0fu) != 0) ||
        (padding == 1 && (accumulator & 0x03u) != 0) ||
        der.size() != encoded.size() / 4 * 3 - padding) return false;
    return true;
}

bool valid_pkcs1_public_key(const std::string& encoded) {
    std::vector<unsigned char> der;
    if (!decode_public_key_base64(encoded, der)) return false;
    std::size_t cursor = 0;
    std::size_t sequence_size = 0;
    if (der.size() < 8 || der[cursor++] != 0x30 || !der_length(der, cursor, sequence_size) ||
        sequence_size != der.size() - cursor) return false;
    const auto integer = [&der, &cursor](std::size_t& start, std::size_t& length) {
        if (cursor >= der.size() || der[cursor++] != 0x02 || !der_length(der, cursor, length) ||
            length == 0 || length > der.size() - cursor) return false;
        start = cursor;
        cursor += length;
        return true;
    };
    std::size_t modulus_start = 0, modulus_size = 0, exponent_start = 0, exponent_size = 0;
    if (!integer(modulus_start, modulus_size) || !integer(exponent_start, exponent_size) || cursor != der.size()) return false;
    if (der[modulus_start] == 0) {
        if (modulus_size < 2 || (der[modulus_start + 1] & 0x80u) == 0) return false;
        ++modulus_start;
        --modulus_size;
    } else if ((der[modulus_start] & 0x80u) != 0) {
        return false; // DER INTEGER would be negative without a sign-protection byte.
    }
    if (modulus_size < 256 || modulus_size > 512 || exponent_size != 3 ||
        der[exponent_start] != 1 || der[exponent_start + 1] != 0 || der[exponent_start + 2] != 1) return false;
    const unsigned char leading = der[modulus_start];
    unsigned leading_bits = 0;
    for (unsigned char bit = leading; bit != 0; bit >>= 1) ++leading_bits;
    const std::size_t modulus_bits = (modulus_size - 1) * 8 + leading_bits;
    return modulus_bits >= 2048 && modulus_bits <= 4096;
}

[[maybe_unused]] std::string client_spki_public_key_string(const std::string& pkcs1_base64) {
    // The profile retains its strict RSA-2048..4096 PKCS#1 input contract.
    // Pinned Android HTTPComm.SignatureProvider.CreateParameters (0x6000022,
    // RVA 0x7212aa8) reads SEQUENCE -> AlgorithmIdentifier + BIT STRING ->
    // RSAPublicKey, rather than two INTEGERs at the outer level. Supply that
    // SPKI envelope while preserving every modulus/exponent byte and keeping
    // the original client Verify/ImportParameters/VerifyData implementation.
    if (!valid_pkcs1_public_key(pkcs1_base64)) return {};
    std::vector<unsigned char> pkcs1;
    if (!decode_public_key_base64(pkcs1_base64, pkcs1)) return {};
    const auto append_length = [](std::vector<unsigned char>& output, std::size_t size) {
        if (size > 0xffffu) return false;
        if (size < 128) output.push_back(static_cast<unsigned char>(size));
        else if (size <= 255) {
            output.push_back(0x81);
            output.push_back(static_cast<unsigned char>(size));
        } else {
            output.push_back(0x82);
            output.push_back(static_cast<unsigned char>(size >> 8));
            output.push_back(static_cast<unsigned char>(size));
        }
        return true;
    };
    // rsaEncryption OID 1.2.840.113549.1.1.1 with explicit NULL parameters.
    std::vector<unsigned char> content{0x30,0x0d,0x06,0x09,0x2a,0x86,0x48,0x86,
        0xf7,0x0d,0x01,0x01,0x01,0x05,0x00,0x03};
    if (!append_length(content, pkcs1.size() + 1)) return {};
    content.push_back(0); // BIT STRING has zero unused bits.
    content.insert(content.end(), pkcs1.begin(), pkcs1.end());
    std::vector<unsigned char> spki{0x30};
    if (!append_length(spki, content.size())) return {};
    spki.insert(spki.end(), content.begin(), content.end());
    constexpr char alphabet[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    std::string encoded;
    encoded.reserve((spki.size() + 2) / 3 * 4);
    for (std::size_t i = 0; i < spki.size(); i += 3) {
        const auto remaining = spki.size() - i;
        const std::uint32_t word = (std::uint32_t{spki[i]} << 16) |
            (remaining > 1 ? std::uint32_t{spki[i + 1]} << 8 : 0) |
            (remaining > 2 ? std::uint32_t{spki[i + 2]} : 0);
        encoded.push_back(alphabet[(word >> 18) & 63]);
        encoded.push_back(alphabet[(word >> 12) & 63]);
        encoded.push_back(remaining > 1 ? alphabet[(word >> 6) & 63] : '=');
        encoded.push_back(remaining > 2 ? alphabet[word & 63] : '=');
    }
    return encoded;
}

#if SERAPH_SDK_ONLY
using Initialize = bool (*)(void*, void*, void*, void*, const void*);
void* g_original_initialize = nullptr;
void* g_sdk_stub = nullptr;
thread_local bool g_inside_sdk = false;
struct Api {
    void* (*domain_get)() = nullptr;
    void* (*thread_current)() = nullptr;
    void* (*thread_attach)(void*) = nullptr;
    void (*thread_detach)(void*) = nullptr;
    void** (*domain_assemblies)(void*, std::size_t*) = nullptr;
    void* (*assembly_image)(void*) = nullptr;
    const char* (*image_name)(void*) = nullptr;
    void* (*class_from_name)(void*, const char*, const char*) = nullptr;
    void* (*image_class)(void*, std::size_t) = nullptr;
    std::uint32_t (*image_class_count)(const void*) = nullptr;
    std::uint32_t (*class_type_token)(const void*) = nullptr;
    void* (*class_from_type)(const void*) = nullptr;
    void* (*class_image)(void*) = nullptr;
    const void* (*class_type)(void*) = nullptr;
    bool (*class_generic)(void*) = nullptr;
    bool (*class_inflated)(void*) = nullptr;
    void* (*class_methods)(void*, void**) = nullptr;
    const char* (*method_name)(const void*) = nullptr;
    void* (*method_class)(const void*) = nullptr;
    std::uint32_t (*method_token)(const void*) = nullptr;
    std::uint32_t (*method_count)(const void*) = nullptr;
    const void* (*method_param)(const void*, std::uint32_t) = nullptr;
    const void* (*method_return)(const void*) = nullptr;
    std::uint32_t (*method_flags)(const void*, std::uint32_t*) = nullptr;
    bool (*method_generic)(const void*) = nullptr;
    bool (*method_inflated)(const void*) = nullptr;
    char* (*type_name)(const void*) = nullptr;
    void (*free_memory)(void*) = nullptr;
    void* (*string_new_len)(const char*, std::uint32_t) = nullptr;
    std::int32_t (*string_length)(void*) = nullptr;
    const char16_t* (*string_chars)(void*) = nullptr;
    void* (*object_new)(void*) = nullptr;
    void* (*object_class)(void*) = nullptr;
    void* (*runtime_invoke)(const void*, void*, void**, void**) = nullptr;
    std::uintptr_t (*handle_new)(void*, bool) = nullptr;
    void* (*handle_target)(std::uintptr_t) = nullptr;
    void (*handle_free)(std::uintptr_t) = nullptr;
};
Api g_api;
// Local public test objects and the final isolated key/secret/options are
// strongly rooted for process lifetime. No handle release is attempted at VM
// shutdown, and no handle comes from an original argument.
// The pinned Unity 6000 ARM64 exports use pointer-width opaque GC handles.
// Preserve every bit when storing a handle or forwarding it to get_target/free.
using GcHandle = std::uintptr_t;
static_assert(sizeof(GcHandle) == 8, "The pinned Android GC-handle ABI is ARM64");
// The public dispatcher/dictionary probes and the redirect session keep
// thirteen managed objects rooted for the process lifetime.  Keep a small
// spare margin so adding another fixed header does not silently turn the
// last root into a zero handle and reject ApiRedirectManaged during startup.
std::array<GcHandle, 16> g_handles{};
unsigned g_handles_used = 0;
GcHandle g_key_handle = 0, g_secret_handle = 0, g_options_handle = 0;
GcHandle g_game_public_key_handle = 0, g_session_header_name_handle = 0, g_session_header_value_handle = 0;
GcHandle g_client_patch_header_name_handle = 0, g_client_patch_header_value_handle = 0;
void* g_string_class = nullptr;
void* g_dictionary_class = nullptr;
void* g_signature_class = nullptr;
void* g_request_class = nullptr;
void* g_unity_class = nullptr;
void* g_async_operation_class = nullptr;
const void* g_dictionary_set_item_method = nullptr;
std::string g_session_id;

entry_probe::ModuleMemory g_runtime_memory;

bool runtime_export_address(const void* address, std::uintptr_t base) noexcept {
    if (address == nullptr || base == 0 || g_runtime_memory.base != base ||
        g_runtime_memory.programs == nullptr || g_runtime_memory.program_count == 0 ||
        g_runtime_memory.program_count > 128) return false;
    const auto value = reinterpret_cast<std::uintptr_t>(address);
    for (std::size_t index = 0; index < g_runtime_memory.program_count; ++index) {
        const auto& segment = g_runtime_memory.programs[index];
        if (segment.p_type != PT_LOAD || (segment.p_flags & (PF_R | PF_X)) != (PF_R | PF_X) ||
            segment.p_vaddr > std::numeric_limits<std::uintptr_t>::max() - base) continue;
        const auto start = base + static_cast<std::uintptr_t>(segment.p_vaddr);
        if (segment.p_memsz > std::numeric_limits<std::uintptr_t>::max() - start) continue;
        const auto end = start + static_cast<std::uintptr_t>(segment.p_memsz);
        if (value >= start && value < end) return true;
    }
    return false;
}

void* runtime_export(const char* name, std::uintptr_t base) noexcept {
    if (name == nullptr || g_runtime_memory.base != base ||
        g_runtime_memory.programs == nullptr || g_runtime_memory.program_count == 0 ||
        g_runtime_memory.program_count > 128) return nullptr;
    dl_phdr_info module{};
    module.dlpi_addr = static_cast<decltype(module.dlpi_addr)>(base);
    module.dlpi_phdr = g_runtime_memory.programs;
    module.dlpi_phnum = static_cast<decltype(module.dlpi_phnum)>(g_runtime_memory.program_count);
    const elf_exports::View view(module);
    const auto address = view.function(name);
    if (address == 0 || !runtime_export_address(reinterpret_cast<const void*>(address), base)) return nullptr;
    return reinterpret_cast<void*>(address);
}
struct BoundMethod { const entry_probe::MethodProfile* profile = nullptr; runtime_method::Entry entry; };
std::array<BoundMethod, 64> g_bound_methods{};
std::size_t g_bound_count = 0;
std::mutex g_bound_mutex;
runtime_method::Entry bound_method(const entry_probe::MethodProfile& profile) {
    std::lock_guard<std::mutex> lock(g_bound_mutex);
    for (std::size_t i = 0; i < g_bound_count; ++i)
        if (runtime_method::same_declaration(*g_bound_methods[i].profile, profile)) return g_bound_methods[i].entry;
    return {};
}
std::uintptr_t bound_rva(const entry_probe::MethodProfile& profile) { return bound_method(profile).rva; }
bool pristine_method(const entry_probe::ModuleMemory& memory, const entry_probe::MethodProfile& profile) {
    const auto entry = bound_method(profile); return runtime_method::current(memory, entry, entry.pristine);
}
bool owned_method(const entry_probe::ModuleMemory& memory, const entry_probe::MethodProfile& profile,
    const std::array<unsigned char, 16>& prefix) {
    return runtime_method::current(memory, bound_method(profile), prefix);
}
int install_resolved_for_module(dl_phdr_info*, std::size_t, void*) noexcept;

#if SERAPH_GAME_API_REDIRECT
struct ApiHook {
    const entry_probe::MethodProfile* method;
    const entry_probe::ModuleProfile* module;
    void* stub = nullptr;
    void* original = nullptr;
    bool direct_original = false;
    std::array<unsigned char, 16> owned_prefix{};
};
ApiHook g_moderation_hook{&moderation_profile::kInitialize, &moderation_profile::kModule};
const void* g_moderation_initialize_method = nullptr;
std::array<ApiHook, 4> g_api_hooks{{
    {&api_redirect_profile::kServerPublicKey, &entry_probe::kEntryModules[0]},
    {&api_redirect_profile::kPrepareHeaders, &entry_probe::kEntryModules[4]},
    {&api_redirect_profile::kInternalSetUrl, &entry_probe::kEntryModules[5]},
    {&api_redirect_profile::kSendWebRequest, &entry_probe::kEntryModules[5]},
}};
ApiHook g_get_url_hook{&api_redirect_profile::kGetUrl, &entry_probe::kEntryModules[5]};
std::array<ApiHook, 2> g_diagnostic_hooks{{
    {&prologue_diagnostic::kDialogError, &entry_probe::kEntryModules[0]},
    {&prologue_diagnostic::kSetConfig, &entry_probe::kEntryModules[6]},
}};
std::array<ApiHook, 2> g_start_diagnostic_hooks{{
    {&start_diagnostic::kVerify, &entry_probe::kEntryModules[3]},
    {&start_diagnostic::kGetState, &start_diagnostic::kSequenceModule},
}};
void* g_verify_provider_class = nullptr;
void* g_verify_bytes_class = nullptr;
void* g_sequence_class = nullptr;
void* g_start_prologue_class = nullptr;
const void* g_signature_verify_method = nullptr;
const void* g_start_state_method = nullptr;
void* g_prologue_class = nullptr;
void* g_payment_class = nullptr;
const void* g_dialog_error_method = nullptr;
const void* g_sdk_set_config_method = nullptr;
const void* g_server_public_key_method = nullptr;
const void* g_prepare_headers_method = nullptr;
const void* g_get_url_method = nullptr;
const void* g_internal_set_url_method = nullptr;
const void* g_send_web_request_method = nullptr;
std::uintptr_t g_get_url_entry = 0;
#endif

template <typename F> bool bind(F& function, const char* name, std::uintptr_t base) {
    void* address = runtime_export(name, base);
    if (address == nullptr) return false;
    function = reinterpret_cast<F>(address); return true;
}
bool bind_api(std::uintptr_t base) {
    bool complete = true;
#define SDK_API(member, symbol) complete = bind(g_api.member, symbol, base) && complete
    SDK_API(domain_get, "il2cpp_domain_get");
    SDK_API(thread_current, "il2cpp_thread_current");
    SDK_API(thread_attach, "il2cpp_thread_attach");
    SDK_API(thread_detach, "il2cpp_thread_detach");
    SDK_API(domain_assemblies, "il2cpp_domain_get_assemblies");
    SDK_API(assembly_image, "il2cpp_assembly_get_image");
    SDK_API(image_name, "il2cpp_image_get_name");
    SDK_API(class_from_name, "il2cpp_class_from_name");
    SDK_API(image_class, "il2cpp_image_get_class");
    SDK_API(image_class_count, "il2cpp_image_get_class_count");
    SDK_API(class_from_type, "il2cpp_class_from_type");
    SDK_API(class_image, "il2cpp_class_get_image");
    SDK_API(class_type, "il2cpp_class_get_type");
    SDK_API(class_generic, "il2cpp_class_is_generic");
    SDK_API(class_inflated, "il2cpp_class_is_inflated");
    SDK_API(class_methods, "il2cpp_class_get_methods");
    SDK_API(method_name, "il2cpp_method_get_name");
    SDK_API(method_class, "il2cpp_method_get_class");
    SDK_API(method_token, "il2cpp_method_get_token");
    SDK_API(method_count, "il2cpp_method_get_param_count");
    SDK_API(method_param, "il2cpp_method_get_param");
    SDK_API(method_return, "il2cpp_method_get_return_type");
    SDK_API(method_flags, "il2cpp_method_get_flags");
    SDK_API(method_generic, "il2cpp_method_is_generic");
    SDK_API(method_inflated, "il2cpp_method_is_inflated");
    SDK_API(type_name, "il2cpp_type_get_name");
    SDK_API(free_memory, "il2cpp_free");
    SDK_API(string_new_len, "il2cpp_string_new_len");
    SDK_API(string_length, "il2cpp_string_length");
    SDK_API(string_chars, "il2cpp_string_chars");
    SDK_API(object_new, "il2cpp_object_new");
    SDK_API(object_class, "il2cpp_object_get_class");
    SDK_API(runtime_invoke, "il2cpp_runtime_invoke");
    SDK_API(handle_new, "il2cpp_gchandle_new");
    SDK_API(handle_target, "il2cpp_gchandle_get_target");
#if SERAPH_GAME_API_REDIRECT
    SDK_API(handle_free, "il2cpp_gchandle_free");
#endif
#undef SDK_API
    // Optional export: verifies the pinned type token when present, but its
    // absence must not fail the whole API bind; the pinned PrepareHeaders
    // method token still anchors the same declaration either way.
    {
        void* address = runtime_export("il2cpp_class_get_type_token", base);
        if (address != nullptr) {
            g_api.class_type_token = reinterpret_cast<std::uint32_t (*)(const void*)>(address);
        }
    }
    return complete;
}
bool type_is(const void* type, const char* expected) {
    if (type == nullptr) return false;
    char* name = g_api.type_name(type);
    if (name == nullptr) return false;
    const auto size = strnlen(name, 512);
    bool match = size < 512 && std::strcmp(name, expected) == 0;
    g_api.free_memory(name); return match;
}
const void* exact_method(void* klass, const char* name, unsigned count,
    const char* result, const char* param0, const char* param1, bool is_static,
    bool inflated, std::uint32_t token = 0) {
    (void)token; // Runtime names/types establish the declaration, metadata RIDs may move.
    const void* found = nullptr;
    void* iterator = nullptr;
    for (unsigned i = 0; i < 2048; ++i) {
        const void* method = g_api.class_methods(klass, &iterator);
        if (method == nullptr) return found;
        const char* actual = g_api.method_name(method);
        if (actual == nullptr || std::strcmp(actual, name) != 0 || g_api.method_class(method) != klass ||
            g_api.method_count(method) != count || g_api.method_generic(method) ||
            g_api.method_inflated(method) != inflated) continue;
        std::uint32_t impl = 0;
        const auto flags = g_api.method_flags(method, &impl);
        if (((flags & 0x10u) != 0) != is_static || impl != 0 || !type_is(g_api.method_return(method), result) ||
            (count > 0 && !type_is(g_api.method_param(method, 0), param0)) ||
            (count > 1 && !type_is(g_api.method_param(method, 1), param1))) continue;
        if (found != nullptr) return nullptr;
        found = method;
    }
    return nullptr; // Enumeration bound reached, uniqueness not proved.
}
GcHandle root_object(void* object) {
    if (object == nullptr || g_handles_used >= g_handles.size()) return 0;
    const auto handle = g_api.handle_new(object, false);
    if (handle == 0) return 0;
    g_handles[g_handles_used++] = handle;
    return g_api.handle_target(handle) == object ? handle : 0;
}
void* local_string(const char* value) {
    return g_api.string_new_len(value, static_cast<std::uint32_t>(std::strlen(value)));
}
bool public_string_equal(void* object, void* string_class, const char* expected) {
    if (object == nullptr || g_api.object_class(object) != string_class) return false;
    const auto size = std::strlen(expected);
    if (size > 128 || g_api.string_length(object) != static_cast<std::int32_t>(size)) return false;
    const char16_t* chars = g_api.string_chars(object);
    if (chars == nullptr) return false;
    for (std::size_t i = 0; i < size; ++i) if (chars[i] != static_cast<unsigned char>(expected[i])) return false;
    return true;
}
void* invoke_public(const void* method, void* instance, void** arguments, bool& ok) {
    void* exception = nullptr;
    void* result = g_api.runtime_invoke(method, instance, arguments, &exception);
    if (exception != nullptr) { ++g_exception_flags; ok = false; }
    return result;
}
#if SERAPH_GAME_API_REDIRECT
bool runtime_method_matches(const entry_probe::MethodProfile& profile, const void* method) {
    if (method == nullptr || g_api.method_count(method) != profile.parameters || g_api.method_generic(method) ||
        g_api.method_inflated(method)) return false;
    std::uint32_t implementation = 0;
    const auto flags = g_api.method_flags(method, &implementation);
    if ((flags & 0x10u) != (profile.flags & 0x10u) || implementation != profile.implementation_flags) return false;
    runtime_method::Entry entry;
    if (!runtime_method::capture(g_runtime_memory, method, entry)) return false;
    std::lock_guard<std::mutex> lock(g_bound_mutex);
    for (std::size_t i = 0; i < g_bound_count; ++i) {
        if (runtime_method::same_declaration(*g_bound_methods[i].profile, profile))
            return g_bound_methods[i].entry.method == method && g_bound_methods[i].entry.rva == entry.rva;
    }
    if (g_bound_count == g_bound_methods.size()) return false;
    g_bound_methods[g_bound_count++] = BoundMethod{&profile, entry};
    return true;
}

void report_diagnostic_declaration(void* klass, const entry_probe::MethodProfile& profile,
    const char* phase = "prologue_diagnostic") {
    if (klass == nullptr) return;
    void* iterator = nullptr;
    unsigned candidates = 0;
    for (unsigned i = 0; i < 2048; ++i) {
        const void* method = g_api.class_methods(klass, &iterator);
        if (method == nullptr) {
            __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
                "%s_phase=declaration_failure target=%s candidates=%u enumeration_complete=true", phase, profile.method, candidates);
            return;
        }
        const char* name = g_api.method_name(method);
        if (name == nullptr || std::strcmp(name, profile.method) != 0) continue;
        ++candidates;
        std::uint32_t impl = 0;
        const auto flags = g_api.method_flags(method, &impl);
        const auto count = g_api.method_count(method);
        __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
            "%s_phase=public_declaration target=%s token=0x%08x parameters=%u flags=0x%x impl=0x%x generic=%s inflated=%s owner_matches=%s",
            phase, profile.method, g_api.method_token(method), count, flags, impl,
            g_api.method_generic(method) ? "true" : "false", g_api.method_inflated(method) ? "true" : "false",
            g_api.method_class(method) == klass ? "true" : "false");
        // Names describe only the selected fixed public declarations, never object
        // contents, SDK values or request arguments. Bound before logging.
        for (unsigned field = 0; field <= count && field <= 3; ++field) {
            const void* type = field == 0 ? g_api.method_return(method) : g_api.method_param(method, field - 1);
            char* type_name = type == nullptr ? nullptr : g_api.type_name(type);
            const auto length = type_name == nullptr ? 0 : strnlen(type_name, 512);
            if (type_name != nullptr && length < 512) __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
                "%s_phase=public_declaration_type target=%s field=%u type=%.*s", phase, profile.method, field,
                static_cast<int>(length), type_name);
            if (type_name != nullptr) g_api.free_memory(type_name);
        }
        if (candidates == 4) return;
    }
    __android_log_print(ANDROID_LOG_WARN, "SeraphSdk",
        "%s_phase=declaration_failure target=%s candidates=%u enumeration_complete=false", phase, profile.method, candidates);
}

bool prepare_diagnostic_methods(void* game_image, void* sdk_image) {
    if (game_image == nullptr || sdk_image == nullptr) return false;
    g_prologue_class = g_api.class_from_name(game_image, "Lily", "Prologue");
    g_payment_class = g_api.class_from_name(sdk_image, "GreeGameLib", "PaymentImplAndroid");
    if (g_prologue_class == nullptr || g_payment_class == nullptr ||
        g_api.class_image(g_prologue_class) != game_image || g_api.class_image(g_payment_class) != sdk_image ||
        g_api.class_generic(g_prologue_class) || g_api.class_inflated(g_prologue_class) ||
        g_api.class_generic(g_payment_class) || g_api.class_inflated(g_payment_class)) {
        __android_log_print(ANDROID_LOG_WARN, "SeraphSdk",
            "prologue_diagnostic_phase=declaration_failure reason=class_boundary prologue_found=%s payment_found=%s",
            g_prologue_class != nullptr ? "true" : "false", g_payment_class != nullptr ? "true" : "false");
        return false;
    }
    g_dialog_error_method = exact_method(g_prologue_class, "DialogError", 3, "System.Void",
        "System.Nullable<System.Int32>", "System.String", false, false, prologue_diagnostic::kDialogError.token);
    g_sdk_set_config_method = exact_method(g_payment_class, "setConfig", 2, "System.Void",
        "System.String", "System.String", false, false, prologue_diagnostic::kSetConfig.token);
    const bool complete = runtime_method_matches(prologue_diagnostic::kDialogError, g_dialog_error_method) &&
        type_is(g_api.method_param(g_dialog_error_method, 2), "System.Action") &&
        runtime_method_matches(prologue_diagnostic::kSetConfig, g_sdk_set_config_method);
    if (!complete) {
        report_diagnostic_declaration(g_prologue_class, prologue_diagnostic::kDialogError);
        report_diagnostic_declaration(g_payment_class, prologue_diagnostic::kSetConfig);
    }
    return complete;
}

void* resolve_request_unity_class(void* game_image, void* unity_image) {
    if (game_image == nullptr || unity_image == nullptr) return nullptr;
    void* named = g_api.class_from_name(unity_image, "UnityEngine.Networking", "UnityWebRequest");
    void* prologue = g_api.class_from_name(game_image, "Lily", "Prologue");
    if (prologue == nullptr || g_api.class_image(prologue) != game_image ||
        g_api.class_generic(prologue) || g_api.class_inflated(prologue)) {
        g_unity_type_reference_error.store(1, std::memory_order_release);
        return nullptr;
    }
    const auto& reference = api_redirect_profile::kUnityTypeReference;
    const void* method = exact_method(prologue, reference.method, reference.parameters,
        "System.Void", "UnityEngine.Networking.UnityWebRequest", nullptr, false, false, reference.token);
    if (!runtime_method_matches(reference, method)) {
        g_unity_type_reference_error.store(2, std::memory_order_release);
        report_diagnostic_declaration(prologue, reference, "api_managed_prepare");
        return nullptr;
    }
    void* typed = g_api.class_from_type(g_api.method_param(method, 0));
    if (typed == nullptr || g_api.class_image(typed) != unity_image ||
        g_api.class_generic(typed) || g_api.class_inflated(typed) ||
        !type_is(g_api.class_type(typed), "UnityEngine.Networking.UnityWebRequest")) {
        g_unity_type_reference_error.store(3, std::memory_order_release);
        return nullptr;
    }
    if (named != nullptr && named != typed) {
        g_unity_type_reference_error.store(4, std::memory_order_release);
        return nullptr;
    }
    if (named == nullptr) ++g_unity_class_name_misses;
    ++g_unity_type_reference_resolutions;
    __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
        "api_managed_prepare_phase=unity_type_resolved named_found=%s pinned_parameter=true image_matches=true",
        named != nullptr ? "true" : "false");
    return typed;
}

// Cold-start evidence 2026-12-05: il2cpp_class_from_name misses the pinned
// HTTPComm.UWRServerRequest in HTTPCommGenerated.dll (12 types), so the fixed
// redirect prepare rejected at stage=classes. Resolve through the image type
// index instead and accept only the exact pinned declaration: image, full
// type name, optional runtime token 0x02000004, and the pinned PrepareHeaders
// method token checked downstream. A different object from the name lookup
// stays rejected.
void* resolve_request_class(void* generated_image) {
    if (generated_image == nullptr) return nullptr;
    if (g_api.image_class == nullptr || g_api.image_class_count == nullptr) return nullptr;
    void* named = g_api.class_from_name(generated_image, "HTTPComm", "UWRServerRequest");
    void* indexed = nullptr;
    std::size_t index = 0;
    const std::uint32_t count = g_api.image_class_count(generated_image);
    if (count == 0 || count > 200000) return nullptr;
    for (std::size_t i = 0; i < count; ++i) {
        void* candidate = g_api.image_class(generated_image, i);
        if (candidate == nullptr ||
            !type_is(g_api.class_type(candidate), "HTTPComm.UWRServerRequest")) continue;
        if (indexed != nullptr || g_api.class_image(candidate) != generated_image ||
            g_api.class_generic(candidate) || g_api.class_inflated(candidate)) {
            g_request_type_reference_error.store(1, std::memory_order_release);
            return nullptr;
        }
        indexed = candidate;
        index = i;
    }
    if (indexed == nullptr) {
        g_request_type_reference_error.store(2, std::memory_order_release);
        return nullptr;
    }
    if (named != nullptr && named != indexed) {
        g_request_type_reference_error.store(4, std::memory_order_release);
        return nullptr;
    }
    if (named == nullptr) ++g_request_class_name_misses;
    ++g_request_index_resolutions;
    __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
        "api_managed_prepare_phase=request_type_resolved index=%zu type_count=%u named_found=%s token_checked=%s",
        index, count, named != nullptr ? "true" : "false",
        g_api.class_type_token != nullptr ? "true" : "false");
    return indexed;
}

bool prepare_game_api_methods(void* game_image, void* generated_image, void* unity_image,
    void* dictionary_class) {
    if (!g_redirect_requested.load(std::memory_order_acquire) || game_image == nullptr ||
        generated_image == nullptr || unity_image == nullptr || dictionary_class == nullptr) return false;
    void* signature_class = g_api.class_from_name(game_image, "Lily", "SignatureProvider");
    void* request_class = resolve_request_class(generated_image);
    void* unity_class = resolve_request_unity_class(game_image, unity_image);
    if (signature_class == nullptr || request_class == nullptr || unity_class == nullptr) {
        __android_log_print(ANDROID_LOG_WARN, "SeraphSdk",
            "api_managed_prepare_phase=rejected stage=classes signature_found=%s request_found=%s unity_found=%s",
            signature_class != nullptr ? "true" : "false", request_class != nullptr ? "true" : "false",
            unity_class != nullptr ? "true" : "false");
        return false;
    }
    const auto& key = api_redirect_profile::kServerPublicKey;
    const auto& headers = api_redirect_profile::kPrepareHeaders;
    const auto& get_url = api_redirect_profile::kGetUrl;
    const auto& set_url = api_redirect_profile::kInternalSetUrl;
    const auto& send = api_redirect_profile::kSendWebRequest;
    const auto dictionary_name = "System.Collections.Generic.Dictionary<System.String,System.String>";
    const auto resolved_key = exact_method(signature_class, key.method, 0, "System.String", nullptr, nullptr,
        (key.flags & 0x10u) != 0, false, key.token);
    const auto resolved_headers = exact_method(request_class, headers.method, 1, dictionary_name,
        dictionary_name, nullptr, (headers.flags & 0x10u) != 0, false, headers.token);
    const auto resolved_get_url = exact_method(unity_class, get_url.method, 0, "System.String", nullptr,
        nullptr, (get_url.flags & 0x10u) != 0, false, get_url.token);
    const auto resolved_set_url = exact_method(unity_class, set_url.method, 1, "System.Void", "System.String",
        nullptr, (set_url.flags & 0x10u) != 0, false, set_url.token);
    const auto resolved_send = exact_method(unity_class, send.method, 0,
        "UnityEngine.Networking.UnityWebRequestAsyncOperation", nullptr, nullptr,
        (send.flags & 0x10u) != 0, false, send.token);
    void* async_operation_class = g_api.class_from_name(unity_image, "UnityEngine.Networking",
        "UnityWebRequestAsyncOperation");
    const bool key_matches = runtime_method_matches(key, resolved_key);
    const bool headers_match = runtime_method_matches(headers, resolved_headers);
    const bool get_matches = runtime_method_matches(get_url, resolved_get_url);
    const bool set_matches = runtime_method_matches(set_url, resolved_set_url);
    const bool send_matches = runtime_method_matches(send, resolved_send);
    if (!key_matches || !headers_match || !get_matches || !set_matches || !send_matches || async_operation_class == nullptr) {
        __android_log_print(ANDROID_LOG_WARN, "SeraphSdk",
            "api_managed_prepare_phase=rejected stage=methods key_matches=%s headers_match=%s get_matches=%s set_matches=%s send_matches=%s async_class_found=%s",
            key_matches ? "true" : "false", headers_match ? "true" : "false", get_matches ? "true" : "false",
            set_matches ? "true" : "false", send_matches ? "true" : "false", async_operation_class != nullptr ? "true" : "false");
        if (!key_matches) report_diagnostic_declaration(signature_class, key, "api_managed_prepare");
        if (!headers_match) report_diagnostic_declaration(request_class, headers, "api_managed_prepare");
        if (!get_matches) report_diagnostic_declaration(unity_class, get_url, "api_managed_prepare");
        if (!set_matches) report_diagnostic_declaration(unity_class, set_url, "api_managed_prepare");
        if (!send_matches) report_diagnostic_declaration(unity_class, send, "api_managed_prepare");
        return false;
    }
    g_server_public_key_method = resolved_key;
    g_prepare_headers_method = resolved_headers;
    g_get_url_method = resolved_get_url;
    g_internal_set_url_method = resolved_set_url;
    g_send_web_request_method = resolved_send;
    g_signature_class = signature_class;
    g_request_class = request_class;
    g_unity_class = unity_class;
    g_async_operation_class = async_operation_class;
    return true;
}

void prepare_start_diagnostic_methods(void* game_image, void* httpcomm_image,
    void* sequence_image, void* core_image) {
    // Each observer is independent of the two existing prologue diagnostics
    // and of the transport gate. An unavailable observer never disables them.
    if (httpcomm_image != nullptr) {
        void* klass = g_api.class_from_name(httpcomm_image, "HTTPComm", "SignatureProvider");
        const void* method = klass == nullptr ? nullptr : exact_method(klass, "Verify", 2,
            "System.Boolean", "System.Collections.Generic.Dictionary<System.String,System.String>",
            "System.Byte[]", false, false, start_diagnostic::kVerify.token);
        void* bytes_class = method == nullptr ? nullptr : g_api.class_from_type(g_api.method_param(method, 1));
        if (klass != nullptr && g_api.class_image(klass) == httpcomm_image &&
            !g_api.class_generic(klass) && !g_api.class_inflated(klass) &&
            runtime_method_matches(start_diagnostic::kVerify, method) &&
            g_api.class_from_type(g_api.method_param(method, 0)) == g_dictionary_class &&
            bytes_class != nullptr && g_api.class_image(bytes_class) == core_image &&
            type_is(g_api.class_type(bytes_class), "System.Byte[]")) {
            g_verify_provider_class = klass;
            g_verify_bytes_class = bytes_class;
            g_signature_verify_method = method;
            g_verify_observer_ready.store(true, std::memory_order_release);
        } else {
            report_diagnostic_declaration(klass, start_diagnostic::kVerify, "start_diagnostic");
        }
    }
    if (!g_verify_observer_ready.load(std::memory_order_acquire)) {
        g_verify_observer_error.store(1, std::memory_order_release);
        __android_log_write(ANDROID_LOG_WARN, "SeraphSdk", "start_diagnostic_phase=unavailable target=Verify reason=runtime_declaration");
    }
    if (sequence_image != nullptr && game_image != nullptr) {
        void* klass = g_api.class_from_name(sequence_image, "GGLSequences", "Prologue");
        void* derived = g_api.class_from_name(game_image, "Lily", "Prologue");
        const void* method = klass == nullptr ? nullptr : exact_method(klass, "get_State", 0,
            "GGLSequences.Prologue.ID", nullptr, nullptr, false, false, start_diagnostic::kGetState.token);
        if (klass != nullptr && method == nullptr) method = exact_method(klass, "get_State", 0,
            "GGLSequences.Prologue/ID", nullptr, nullptr, false, false, start_diagnostic::kGetState.token);
        if (klass != nullptr && derived != nullptr && g_api.class_image(klass) == sequence_image &&
            g_api.class_image(derived) == game_image && !g_api.class_generic(klass) &&
            !g_api.class_inflated(klass) && !g_api.class_generic(derived) && !g_api.class_inflated(derived) &&
            runtime_method_matches(start_diagnostic::kGetState, method)) {
            g_sequence_class = klass;
            g_start_prologue_class = derived;
            g_start_state_method = method;
            g_state_observer_ready.store(true, std::memory_order_release);
        } else {
            report_diagnostic_declaration(klass, start_diagnostic::kGetState, "start_diagnostic");
        }
    }
    if (!g_state_observer_ready.load(std::memory_order_acquire)) {
        g_state_observer_error.store(1, std::memory_order_release);
        __android_log_write(ANDROID_LOG_WARN, "SeraphSdk", "start_diagnostic_phase=unavailable target=get_State reason=runtime_declaration");
    }
}

bool create_session_id(std::string& output) {
    const int fd = open("/dev/urandom", O_RDONLY | O_CLOEXEC | O_NOFOLLOW);
    if (fd < 0) return false;
    std::array<unsigned char, 16> random{};
    std::size_t offset = 0;
    while (offset < random.size()) {
        const auto count = read(fd, random.data() + offset, random.size() - offset);
        if (count < 0 && errno == EINTR) continue;
        if (count <= 0) { close(fd); return false; }
        offset += static_cast<std::size_t>(count);
    }
    if (close(fd) != 0) return false;
    constexpr char hex[] = "0123456789abcdef";
    output.clear();
    output.reserve(random.size() * 2);
    for (const auto value : random) {
        output.push_back(hex[value >> 4]);
        output.push_back(hex[value & 0x0fu]);
    }
    return true;
}
#endif
bool prepare_managed() {
    void* domain = g_api.domain_get();
    if (domain == nullptr) { fail(Declaration); return false; }
    std::size_t count = 0;
    void** assemblies = g_api.domain_assemblies(domain, &count);
    if (assemblies == nullptr || count == 0 || count > 8192) {
        fail(Declaration); return false;
    }
    void* sdk_image = nullptr; void* core_image = nullptr;
#if SERAPH_GAME_API_REDIRECT
    void* game_image = nullptr; void* generated_image = nullptr; void* unity_image = nullptr;
    void* httpcomm_image = nullptr; void* sequence_image = nullptr;
    void* moderation_image = nullptr;
    unsigned httpcomm_count = 0, sequence_count = 0;
#endif
    for (std::size_t i = 0; i < count; ++i) {
        void* image = g_api.assembly_image(assemblies[i]);
        const char* name = image == nullptr ? nullptr : g_api.image_name(image);
        if (name != nullptr && std::strcmp(name, sdk_profile::kModule.assembly) == 0) {
            if (sdk_image != nullptr) { fail(Declaration); return false; } sdk_image = image;
        }
        if (name != nullptr && std::strcmp(name, "mscorlib.dll") == 0) {
            if (core_image != nullptr) { fail(Declaration); return false; } core_image = image;
        }
#if SERAPH_GAME_API_REDIRECT
        if (name != nullptr && std::strcmp(name, "Assembly-CSharp.dll") == 0) {
            if (game_image != nullptr) { fail(ApiRedirectManaged); return false; } game_image = image;
        }
        if (name != nullptr && std::strcmp(name, "HTTPCommGenerated.dll") == 0) {
            if (generated_image != nullptr) { fail(ApiRedirectManaged); return false; } generated_image = image;
        }
        if (name != nullptr && std::strcmp(name, "UnityEngine.UnityWebRequestModule.dll") == 0) {
            if (unity_image != nullptr) { fail(ApiRedirectManaged); return false; } unity_image = image;
        }
        if (name != nullptr && std::strcmp(name, "HTTPComm.dll") == 0) { ++httpcomm_count; httpcomm_image = image; }
        if (name != nullptr && std::strcmp(name, "GGLSequences.dll") == 0) { ++sequence_count; sequence_image = image; }
        if (name != nullptr && std::strcmp(name, moderation_profile::kModule.assembly) == 0) {
            if (moderation_image != nullptr) { g_moderation_error.store(1); fail(ModerationDeclaration); return false; }
            moderation_image = image;
        }
#endif
    }
    if (sdk_image == nullptr || core_image == nullptr) { fail(Declaration); return false; }
    void* klass = g_api.class_from_name(sdk_image, "GreeGameLib", "PaymentImplAndroid");
    const void* initialize = klass == nullptr ? nullptr : exact_method(klass, "initialize", 3,
        "System.Boolean", "System.String", "System.String", false, false, sdk_profile::kMethod.token);
    std::uint32_t impl = 0;
    if (initialize == nullptr || (g_api.method_flags(initialize, &impl) & 0x10u) != 0 || impl != 0 ||
        !runtime_method_matches(sdk_profile::kMethod, initialize) ||
        !type_is(g_api.method_param(initialize, 2), "System.Collections.Generic.Dictionary<System.String,System.String>")) {
        fail(Declaration); return false;
    }
    void* dictionary_class = g_api.class_from_type(g_api.method_param(initialize, 2));
    void* string_class = g_api.class_from_name(core_image, "System", "String");
    if (dictionary_class == nullptr || string_class == nullptr || g_api.class_image(dictionary_class) != core_image ||
        g_api.class_generic(dictionary_class) || !g_api.class_inflated(dictionary_class) ||
        !type_is(g_api.class_type(dictionary_class), "System.Collections.Generic.Dictionary<System.String,System.String>")) {
        fail(Dictionary); return false;
    }
    const void* ctor = exact_method(dictionary_class, ".ctor", 0, "System.Void", nullptr, nullptr, false, true);
    const void* setter = exact_method(dictionary_class, "set_Item", 2, "System.Void", "System.String", "System.String", false, true);
    const void* getter = exact_method(dictionary_class, "get_Item", 1, "System.String", "System.String", nullptr, false, true);
    const void* concat = exact_method(string_class, "Concat", 2, "System.String", "System.String", "System.String", true, false);
    if (ctor == nullptr || setter == nullptr || getter == nullptr || concat == nullptr) { fail(Dictionary); return false; }
    g_string_class = string_class;
    g_dictionary_class = dictionary_class;
#if SERAPH_GAME_API_REDIRECT
    if (g_redirect_requested.load(std::memory_order_acquire)) {
        if (!prepare_game_api_methods(game_image, generated_image, unity_image, dictionary_class)) {
            fail(ApiRedirectManaged); return false;
        }
        g_dictionary_set_item_method = setter;
        void* moderation_class = moderation_image == nullptr ? nullptr : g_api.class_from_name(
            moderation_image, moderation_profile::kInitialize.name_space, moderation_profile::kInitialize.klass);
        const void* moderation_initialize = moderation_class == nullptr ? nullptr : exact_method(
            moderation_class, "InitializeService", 3, "System.Boolean", "System.String", "System.String",
            true, false, moderation_profile::kInitialize.token);
        if (moderation_class == nullptr || g_api.class_image(moderation_class) != moderation_image ||
            g_api.class_generic(moderation_class) || g_api.class_inflated(moderation_class) ||
            !runtime_method_matches(moderation_profile::kInitialize, moderation_initialize) ||
            !type_is(g_api.method_param(moderation_initialize, 2), "System.Collections.Generic.Dictionary<System.String,System.String>") ||
            g_api.class_from_type(g_api.method_param(moderation_initialize, 2)) != dictionary_class) {
            g_moderation_error.store(1, std::memory_order_release);
            if (moderation_class != nullptr) report_diagnostic_declaration(moderation_class, moderation_profile::kInitialize, "moderation");
            fail(ModerationDeclaration); return false;
        }
        g_moderation_initialize_method = moderation_initialize;
    }
#endif
    // Actual C dispatcher public reference ABI probe. Direct reference values
    // go into void* arguments[]; never addresses of opaque SDK arguments.
    void* left = local_string("seraph-sdk-");
    if (root_object(left) == 0) { fail(ManagedObjects); return false; }
    void* right = local_string("public");
    if (root_object(right) == 0) { fail(ManagedObjects); return false; }
    void* args[2]{left, right}; bool ok = true;
    void* concatenated = invoke_public(concat, nullptr, args, ok);
    if (!ok || !public_string_equal(concatenated, string_class, "seraph-sdk-public")) { fail(Dispatcher); return false; }
    g_dispatcher_verified.store(true, std::memory_order_release);
    void* options = g_api.object_new(dictionary_class);
    if (root_object(options) == 0) { fail(ManagedObjects); return false; }
    invoke_public(ctor, options, nullptr, ok);
    void* public_key = local_string("serverUrl");
    if (root_object(public_key) == 0) { fail(ManagedObjects); return false; }
    void* public_origin = local_string(sdk_profile::kOrigin);
    if (root_object(public_origin) == 0) { fail(ManagedObjects); return false; }
    void* set_args[2]{public_key, public_origin};
    if (ok) invoke_public(setter, options, set_args, ok);
    void* get_args[1]{public_key};
    void* readback = ok ? invoke_public(getter, options, get_args, ok) : nullptr;
    if (!ok || !public_string_equal(readback, string_class, sdk_profile::kOrigin)) { fail(Dictionary); return false; }
    g_dictionary_verified.store(true, std::memory_order_release);
    // Only after PUBLIC dispatcher/dictionary tests pass are local private
    // strings created. Their content/length is never queried through VM APIs.
    void* key = local_string(g_config.consumer.c_str());
    g_key_handle = root_object(key);
    if (g_key_handle == 0) { fail(ManagedObjects); return false; }
    void* secret = g_api.string_new_len(g_config.secret.data(), 64);
    g_secret_handle = root_object(secret);
    // options already rooted; use a separate handle without dropping prior roots.
    g_options_handle = root_object(options);
    if (g_key_handle == 0 || g_secret_handle == 0 || g_options_handle == 0) { fail(ManagedObjects); return false; }
#if SERAPH_GAME_API_REDIRECT
    if (g_redirect_requested.load(std::memory_order_acquire)) {
        const std::string client_key = client_spki_public_key_string(g_config.game_server_public_key);
        if (client_key.empty()) { fail(ApiRedirectConfig); return false; }
        void* server_key = local_string(client_key.c_str());
        g_game_public_key_handle = root_object(server_key);
        void* header_name = local_string("x-lilypad-session");
        g_session_header_name_handle = root_object(header_name);
        void* header_value = local_string(g_session_id.c_str());
        g_session_header_value_handle = root_object(header_value);
        void* client_patch_name = local_string("x-clientpatch-id");
        g_client_patch_header_name_handle = root_object(client_patch_name);
        void* client_patch_value = local_string(g_session_id.c_str());
        g_client_patch_header_value_handle = root_object(client_patch_value);
        if (g_game_public_key_handle == 0 || g_session_header_name_handle == 0 ||
            g_session_header_value_handle == 0 || g_client_patch_header_name_handle == 0 ||
            g_client_patch_header_value_handle == 0 || g_server_public_key_method == nullptr ||
            g_prepare_headers_method == nullptr || g_get_url_method == nullptr ||
            g_internal_set_url_method == nullptr || g_send_web_request_method == nullptr ||
            g_dictionary_set_item_method == nullptr) {
            __android_log_print(ANDROID_LOG_WARN, "SeraphSdk",
                "api_managed_prepare_phase=rejected stage=local_roots game_key_root=%s header_name_root=%s header_value_root=%s methods_present=%s",
                g_game_public_key_handle != 0 ? "true" : "false", g_session_header_name_handle != 0 ? "true" : "false",
                g_session_header_value_handle != 0 ? "true" : "false",
                g_server_public_key_method != nullptr && g_prepare_headers_method != nullptr && g_get_url_method != nullptr &&
                    g_internal_set_url_method != nullptr && g_send_web_request_method != nullptr && g_dictionary_set_item_method != nullptr ? "true" : "false");
            fail(ApiRedirectManaged); return false;
        }
        g_game_public_key_spki_prepared.store(true, std::memory_order_release);
        __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
            "api_managed_prepare_phase=game_key_format ready=true format=spki input=pkcs1 rsa_parameters=unchanged");
        g_redirect_ready.store(true, std::memory_order_release);
        g_moderation_ready.store(true, std::memory_order_release);
        if (prepare_diagnostic_methods(game_image, sdk_image)) {
            g_diagnostic_ready.store(true, std::memory_order_release);
        } else {
            g_diagnostic_error.store(1, std::memory_order_release);
            __android_log_write(ANDROID_LOG_WARN, "SeraphSdk", "prologue_diagnostic_phase=unavailable reason=runtime_declaration");
        }
        prepare_start_diagnostic_methods(game_image, httpcomm_count == 1 ? httpcomm_image : nullptr,
            sequence_count == 1 ? sequence_image : nullptr, core_image);
    }
#endif
    return true;
}
#if SERAPH_GAME_API_REDIRECT
thread_local bool g_inside_api_redirect = false;
struct TemporaryStringRoot {
    GcHandle handle = 0;
    void release() noexcept {
        if (handle == 0 || g_api.handle_free == nullptr) return;
        auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
        if (!lease) return;
        g_api.handle_free(handle);
        handle = 0;
    }
};

std::mutex g_get_url_return_root_mutex;
GcHandle g_get_url_return_handle = 0;

bool transfer_get_url_return_root(TemporaryStringRoot& root) noexcept {
    if (root.handle == 0 || g_api.handle_free == nullptr) return false;
    auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
    if (!lease) return false;
    std::lock_guard<std::mutex> lock(g_get_url_return_root_mutex);
    if (g_get_url_return_handle != 0) g_api.handle_free(g_get_url_return_handle);
    g_get_url_return_handle = root.handle;
    root.handle = 0;
    return true;
}

RuntimeForwardCallPermit api_forward_permit() {
    auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
    if (!lease) return {};
    return acquire_runtime_forward_call_permit(lease, g_runtime_module_base);
}

bool managed_string_utf8(void* object, std::string& output) {
    if (object == nullptr || g_api.object_class(object) != g_string_class) return false;
    const auto length = g_api.string_length(object);
    if (length < 0 || length > 4096) return false;
    const char16_t* chars = g_api.string_chars(object);
    if (chars == nullptr) return false;
    output.clear();
    output.reserve(static_cast<std::size_t>(length) * 3);
    const auto append = [&output](std::uint32_t codepoint) {
        if (codepoint <= 0x7f) output.push_back(static_cast<char>(codepoint));
        else if (codepoint <= 0x7ff) {
            output.push_back(static_cast<char>(0xc0u | (codepoint >> 6)));
            output.push_back(static_cast<char>(0x80u | (codepoint & 0x3fu)));
        } else if (codepoint <= 0xffff) {
            output.push_back(static_cast<char>(0xe0u | (codepoint >> 12)));
            output.push_back(static_cast<char>(0x80u | ((codepoint >> 6) & 0x3fu)));
            output.push_back(static_cast<char>(0x80u | (codepoint & 0x3fu)));
        } else {
            output.push_back(static_cast<char>(0xf0u | (codepoint >> 18)));
            output.push_back(static_cast<char>(0x80u | ((codepoint >> 12) & 0x3fu)));
            output.push_back(static_cast<char>(0x80u | ((codepoint >> 6) & 0x3fu)));
            output.push_back(static_cast<char>(0x80u | (codepoint & 0x3fu)));
        }
    };
    for (std::int32_t i = 0; i < length; ++i) {
        std::uint32_t value = chars[i];
        if (value >= 0xd800 && value <= 0xdbff) {
            if (++i >= length) return false;
            const std::uint32_t low = chars[i];
            if (low < 0xdc00 || low > 0xdfff) return false;
            value = 0x10000u + ((value - 0xd800u) << 10) + (low - 0xdc00u);
        } else if (value >= 0xdc00 && value <= 0xdfff) return false;
        append(value);
    }
    return true;
}

void record_url_observation(std::string_view url, bool getter) {
    const auto available = g_url_observations_used.load(std::memory_order_acquire);
    if (available >= g_url_observations.size()) {
        g_url_observation_overflow.fetch_add(1, std::memory_order_relaxed);
        return;
    }
    const auto observed = api_observation::inspect(url);
    std::lock_guard<std::mutex> lock(g_url_observation_mutex);
    const auto used = g_url_observations_used.load(std::memory_order_relaxed);
    std::size_t slot = 0;
    while (slot < used && !api_observation::same(g_url_observations[slot], observed)) ++slot;
    if (slot == g_url_observations.size()) { ++g_url_observation_overflow; return; }
    // Odd/even revision lets the read-only device collector reject a torn table.
    g_url_observation_revision.fetch_add(1, std::memory_order_acq_rel);
    if (slot == used) {
        g_url_observations[slot] = observed;
        g_url_observations_used.store(used + 1, std::memory_order_release);
    }
    auto& count = getter ? g_url_observations[slot].getter_observations :
        g_url_observations[slot].setter_observations;
    if (count != UINT32_MAX) ++count;
    g_url_observation_revision.fetch_add(1, std::memory_order_release);
}

catalog_resource::Kind installed_catalog_kind(const std::string& input) {
    if (!g_installed_apk_root_ready.load(std::memory_order_acquire)) return catalog_resource::Kind::None;
    std::string apk;
    const auto parsed=catalog_resource::installed_request(input,g_installed_apk_root,&apk);
    if (parsed.kind==catalog_resource::Kind::None) return parsed.kind;
    char canonical[PATH_MAX]{};
    if (!realpath(apk.c_str(),canonical) || apk!=canonical) return catalog_resource::Kind::None;
    const int fd=open(apk.c_str(),O_RDONLY|O_CLOEXEC|O_NOFOLLOW);
    if (fd<0) return catalog_resource::Kind::None;
    struct stat state{};
    const bool trusted=fstat(fd,&state)==0 && S_ISREG(state.st_mode) && state.st_nlink==1 && state.st_size>0 &&
        (state.st_uid==0 || state.st_uid==1000) && (state.st_mode&0022)==0;
    const bool closed=close(fd)==0;
    return trusted && closed ? parsed.kind : catalog_resource::Kind::None;
}
bool rewritten_managed_url(void* original, void*& replacement, TemporaryStringRoot& root,
    bool getter_observation = false) {
    std::string current;
    if (!managed_string_utf8(original, current)) return false;
    ++g_redirect_urls_seen;
    record_url_observation(current, getter_observation);
    std::string rewritten;
    const bool maintenance = api_redirect::rewrite_public_maintenance_url(current, api_redirect::kBootstrapOrigin, rewritten);
    // Online CDN mode follows the Windows client split: the game owns the
    // official Android CDN request and Unity Addressables performs its normal
    // hash/ETag validation.  Local catalog and bundle rewrites are only a
    // fallback for the fully isolated/offline profile.
    const bool local_resource_redirect = !g_config.official_cdn_enabled;
    // The catalog parsers perform bounded path work, and installed catalog
    // validation also calls realpath/open/fstat. Their accepted inputs have
    // fixed prefixes, so reject ordinary API and file URLs before entering
    // those paths.
    const bool remote_catalog_candidate = current.compare(0, catalog_resource::kOrigin.size(), catalog_resource::kOrigin) == 0;
    const bool installed_catalog_candidate = current.compare(0, catalog_resource::kJarPrefix.size(), catalog_resource::kJarPrefix) == 0;
    const auto remote_catalog_kind = remote_catalog_candidate ? catalog_resource::request_kind(current) : catalog_resource::Kind::None;
    const auto installed_kind = !local_resource_redirect && installed_catalog_candidate ? installed_catalog_kind(current) : catalog_resource::Kind::None;
    const auto catalog_kind=remote_catalog_kind!=catalog_resource::Kind::None?remote_catalog_kind:installed_kind;
    const bool cdn_catalog = !local_resource_redirect && remote_catalog_candidate &&
        (catalog_resource::rewrite_cdn(current, g_config.resource_version, g_config.resource_catalog_id, rewritten) ||
         (installed_kind!=catalog_resource::Kind::None && catalog_resource::rewrite_installed_cdn(current,g_installed_apk_root,
             g_config.resource_version,g_config.resource_catalog_id,rewritten)));
    const bool catalog = cdn_catalog || (local_resource_redirect && catalog_kind != catalog_resource::Kind::None &&
        resource_installed_inputs_eligible() &&
        catalog_resource::rewrite(current, g_config.catalog_hash_uri, g_config.catalog_binary_uri, rewritten));
    const bool bundle_match = local_resource_redirect && g_config.bundle_cache_enabled &&
        !bundle_cache::request_version(current).empty();
    bool supplemental_entry = false;
    const bool bundle = bundle_match && resource_verified_bundle_uri(current, rewritten, &supplemental_entry);
    if (bundle_match) {
        ++g_bundle_cache_matches;
        if (supplemental_entry) {
            ++g_supplemental_bundle_matches;
            if (!bundle) ++g_supplemental_bundle_rejections;
        }
        if (!bundle && g_bundle_cache_rejections.fetch_add(1, std::memory_order_acq_rel) == 0)
            __android_log_write(ANDROID_LOG_WARN, "SeraphSdk", "bundle_cache_phase=rejected verified_clone_file=false");
    }
    if (local_resource_redirect && catalog_kind != catalog_resource::Kind::None) {
        auto& matches = catalog_kind == catalog_resource::Kind::Hash ? g_catalog_hash_matches : g_catalog_binary_matches;
        ++matches;
        if (!catalog && g_catalog_target_rejections.fetch_add(1, std::memory_order_acq_rel) == 0)
            __android_log_write(ANDROID_LOG_WARN, "SeraphSdk", "catalog_resource_phase=rejected installed_destination=false");
    }
    if (!maintenance && !catalog && !bundle && !api_redirect::rewrite_official_url(current, g_config.game_api_origin, rewritten)) {
        std::atomic<unsigned>* category_counter = &g_redirect_other_urls;
        const char* category = "other";
        const auto local_origin = api_redirect::kGameApiOrigin;
        if (current.rfind("file://", 0) == 0) {
            category_counter = &g_redirect_file_urls;
            category = "file";
        } else if (current.compare(0, local_origin.size(), local_origin) == 0 &&
            (current.size() == local_origin.size() || current[local_origin.size()] == '/')) {
            category_counter = &g_redirect_local_urls;
            category = "local";
        } else if (current.rfind("http://", 0) == 0 || current.rfind("https://", 0) == 0) {
            category_counter = &g_redirect_other_http_urls;
            category = "other_http";
        }
        if (category_counter->fetch_add(1, std::memory_order_acq_rel) == 0)
            __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
                "api_redirect_phase=url_category_observed category=%s official_api_match=false", category);
        return false;
    }
    if (maintenance) ++g_public_maintenance_matches;
    else if (!catalog && !bundle) ++g_redirect_official_urls;
    void* string = g_api.string_new_len(rewritten.data(), static_cast<std::uint32_t>(rewritten.size()));
    if (string == nullptr) { ++g_redirect_string_allocation_failures; return false; }
    root.handle = g_api.handle_new(string, false);
    if (root.handle == 0 || g_api.handle_target(root.handle) != string) {
        ++g_redirect_string_root_failures;
        if (root.handle != 0) g_api.handle_free(root.handle);
        root.handle = 0;
        return false;
    }
    replacement = string;
    if (maintenance) {
        if (g_public_maintenance_rewrites.fetch_add(1, std::memory_order_acq_rel) == 0)
            __android_log_write(ANDROID_LOG_INFO, "SeraphSdk",
                "public_bootstrap_phase=maintenance_rewritten destination=local fixed_path=true");
    } else if (bundle) {
        if (supplemental_entry && g_supplemental_bundle_rewrites.fetch_add(1, std::memory_order_acq_rel) == 0)
            __android_log_write(ANDROID_LOG_INFO, "SeraphSdk", "supplemental_bundle_phase=rewritten clone_file=true full_sha256_verified=true original_provider=preserved");
        if (g_bundle_cache_rewrites.fetch_add(1, std::memory_order_acq_rel) == 0)
            __android_log_write(ANDROID_LOG_INFO, "SeraphSdk", "bundle_cache_phase=rewritten clone_file=true full_sha256_verified=true original_provider=preserved");
    } else if (catalog) {
        if (installed_kind!=catalog_resource::Kind::None) ++g_installed_catalog_rewrites;
        auto& rewrites = catalog_kind == catalog_resource::Kind::Hash ? g_catalog_hash_rewrites : g_catalog_binary_rewrites;
        if (rewrites.fetch_add(1, std::memory_order_acq_rel) == 0)
            __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
                cdn_catalog ? "catalog_resource_phase=cdn_selected kind=%s original_provider=preserved" :
                "catalog_resource_phase=rewritten kind=%s installed_apk=true full_hash_verified=true original_provider=preserved",
                catalog_kind == catalog_resource::Kind::Hash ? "hash" : "binary");
    } else if (g_redirect_rewrites.fetch_add(1, std::memory_order_acq_rel) == 0) {
        __android_log_write(ANDROID_LOG_INFO, "SeraphSdk",
            "api_redirect_phase=rewritten destination=local path_query_preserved=true");
    }
    g_redirect_abi_observed.store(true, std::memory_order_release);
    return true;
}

void* original_for(const entry_probe::MethodProfile& profile) noexcept {
    if (g_get_url_hook.method == &profile) return g_get_url_hook.original;
    for (auto& hook : g_api_hooks) if (hook.method == &profile) return hook.original;
    return nullptr;
}

void record_api_abi_mismatch(const char* target) noexcept {
    if (g_redirect_abi_mismatches.fetch_add(1, std::memory_order_acq_rel) == 0)
        __android_log_print(ANDROID_LOG_ERROR, "SeraphSdk",
            "api_redirect_phase=managed_object_abi_mismatch target=%s", target);
}

void record_method_info_identity_mismatch(const char* target) noexcept {
    if (g_redirect_method_info_mismatches.fetch_add(1, std::memory_order_acq_rel) == 0)
        __android_log_print(ANDROID_LOG_WARN, "SeraphSdk",
            "api_redirect_phase=method_info_identity_differs target=%s forwarded_opaque=true", target);
}

using ServerPublicKeyFn = void* (*)(void*, const void*);
using PrepareHeadersFn = void* (*)(void*, void*, const void*);
using InternalSetUrlFn = void (*)(void*, void*, const void*);
using SendWebRequestFn = void* (*)(void*, const void*);
using GetUrlFn = void* (*)(void*, const void*);

void* get_url_proxy(void* instance, const void* method_info) {
    const auto original = reinterpret_cast<GetUrlFn>(original_for(api_redirect_profile::kGetUrl));
    if (original == nullptr) return nullptr;
    if (method_info != g_get_url_method)
        record_method_info_identity_mismatch("get_url");
    ++g_redirect_get_url_calls;

    bool valid_instance = false;
    void* current = nullptr;
    {
        auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
        if (!lease) { ++g_rejected_calls; return nullptr; }
        valid_instance = instance != nullptr && g_api.object_class(instance) == g_unity_class &&
            g_api.thread_current() != nullptr;
        if (!valid_instance) {
            record_api_abi_mismatch("get_url_managed_instance");
        } else {
            g_redirect_abi_observed.store(true, std::memory_order_release);
        }
        auto permit = acquire_runtime_forward_call_permit(lease, g_runtime_module_base);
        if (!permit) { ++g_rejected_calls; return nullptr; }
        lease = RuntimeReadLease{};
        current = original(instance, method_info);
    }

    if (!valid_instance || current == nullptr) return current;
    auto post_lease = try_acquire_runtime_read_lease(g_runtime_module_base);
    if (!post_lease) { ++g_rejected_calls; return current; }
    if (g_api.object_class(current) != g_string_class) {
        record_api_abi_mismatch("get_url_return");
        return current;
    }
    ++g_redirect_get_url_readbacks;
    ++g_get_url_abi_calls;
    if (!g_redirect_ready.load(std::memory_order_acquire) ||
        g_cancelled.load(std::memory_order_acquire) || g_inside_api_redirect) return current;

    TemporaryStringRoot root;
    void* replacement = current;
    bool rewritten = false;
    g_inside_api_redirect = true;
    try { rewritten = rewritten_managed_url(current, replacement, root, true); }
    catch (...) { rewritten = false; replacement = current; root.handle = 0; }
    g_inside_api_redirect = false;
    if (!rewritten || replacement == current) {
        root.release();
        return current;
    }

    const auto set_url = reinterpret_cast<InternalSetUrlFn>(
        original_for(api_redirect_profile::kInternalSetUrl));
    const bool setter_types_valid = set_url != nullptr && instance != nullptr &&
        g_api.object_class(instance) == g_unity_class && replacement != nullptr &&
        g_api.object_class(replacement) == g_string_class && root.handle != 0 &&
        g_api.handle_target(root.handle) == replacement;
    if (!setter_types_valid || !g_redirect_ready.load(std::memory_order_acquire) ||
        g_cancelled.load(std::memory_order_acquire) || g_inside_api_redirect) {
        if (set_url == nullptr) {
            ++g_rejected_calls;
        } else if (instance == nullptr || g_api.object_class(instance) != g_unity_class ||
            replacement == nullptr || g_api.object_class(replacement) != g_string_class ||
            root.handle == 0 || g_api.handle_target(root.handle) != replacement) {
            record_api_abi_mismatch("get_url_direct_setter_managed_objects");
        }
        root.release();
        return current;
    }

    auto set_permit = acquire_runtime_forward_call_permit(post_lease, g_runtime_module_base);
    post_lease = RuntimeReadLease{};
    if (!set_permit) {
        ++g_rejected_calls;
        root.release();
        return current;
    }

    bool setter_applied = false;
    g_inside_api_redirect = true;
    try {
        if (g_redirect_ready.load(std::memory_order_acquire) &&
            !g_cancelled.load(std::memory_order_acquire)) {
            // InternalSetUrl is a verified direct original in the GetUrl fallback;
            // keep the replacement rooted for the whole managed call.
            set_url(instance, replacement, g_internal_set_url_method);
            setter_applied = true;
        }
    } catch (...) {
        ++g_exception_flags;
    }
    g_inside_api_redirect = false;
    set_permit = RuntimeForwardCallPermit{};
    if (!setter_applied) {
        root.release();
        return current;
    }

    if (g_set_url_abi_calls.fetch_add(1, std::memory_order_acq_rel) == 0)
        __android_log_write(ANDROID_LOG_INFO, "SeraphSdk",
            "api_redirect_phase=get_url_direct_setter applied=true");
    if (transfer_get_url_return_root(root)) return replacement;
    // Do not return an object after releasing its only temporary GC root.
    root.release();
    return current;
}

void* server_public_key_proxy(void* instance, const void* method_info) {
    const auto original = reinterpret_cast<ServerPublicKeyFn>(original_for(api_redirect_profile::kServerPublicKey));
    if (original == nullptr) return nullptr;
    void* replacement = nullptr;
    RuntimeForwardCallPermit permit;
    {
        auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
        if (!lease) { ++g_rejected_calls; return nullptr; }
        if (method_info != g_server_public_key_method)
            record_method_info_identity_mismatch("server_public_key");
        if (g_redirect_ready.load(std::memory_order_acquire) &&
            !g_cancelled.load(std::memory_order_acquire)) {
            if (instance == nullptr || g_api.object_class(instance) != g_signature_class) {
                record_api_abi_mismatch("server_public_key_instance");
            } else {
                g_redirect_abi_observed.store(true, std::memory_order_release);
                ++g_key_abi_calls;
                replacement = g_api.handle_target(g_game_public_key_handle);
                if (replacement == nullptr || g_api.object_class(replacement) != g_string_class) {
                    record_api_abi_mismatch("server_public_key_return");
                    replacement = nullptr;
                }
            }
        }
        // A configured, strongly rooted key is a pure read result. Return it
        // under this short read lease; there is no original managed call to
        // admit. Verify legitimately invokes this method while its own
        // forwarding permit is active, so admitting a second original-call
        // permit would incorrectly reject the key callback as recursion.
        if (replacement != nullptr) {
            if (g_redirect_key_returns.fetch_add(1, std::memory_order_acq_rel) == 0)
                __android_log_write(ANDROID_LOG_INFO, "SeraphSdk", "api_redirect_phase=rsa_public_key_replaced verify_behavior=preserved");
            return replacement;
        }
        permit = acquire_runtime_forward_call_permit(lease, g_runtime_module_base);
    }
    if (!permit) { ++g_rejected_calls; return nullptr; }
    return original(instance, method_info);
}

void* prepare_headers_proxy(void* instance, void* headers, const void* method_info) {
    const auto original = reinterpret_cast<PrepareHeadersFn>(original_for(api_redirect_profile::kPrepareHeaders));
    if (original == nullptr) return nullptr;
    auto permit = api_forward_permit();
    if (!permit) { ++g_rejected_calls; return nullptr; }
    void* result = original(instance, headers, method_info);
    if (method_info != g_prepare_headers_method)
        record_method_info_identity_mismatch("prepare_headers");
    if (!g_redirect_ready.load(std::memory_order_acquire) || g_cancelled.load(std::memory_order_acquire))
        return result;
    auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
    if (!lease) return result;
    if (instance == nullptr || g_api.object_class(instance) != g_request_class || result == nullptr ||
        g_api.object_class(result) != g_dictionary_class || (headers != nullptr && g_api.object_class(headers) != g_dictionary_class)) {
        record_api_abi_mismatch("prepare_headers_managed_objects");
        return result;
    }
    g_redirect_abi_observed.store(true, std::memory_order_release);
    ++g_headers_abi_calls;
    if (!g_redirect_ready.load(std::memory_order_acquire) || g_cancelled.load(std::memory_order_acquire) ||
        result == nullptr || g_inside_api_redirect || g_api.thread_current() == nullptr) return result;
    g_inside_api_redirect = true;
    void* args[2]{g_api.handle_target(g_session_header_name_handle),
        g_api.handle_target(g_session_header_value_handle)};
    bool ok = args[0] != nullptr && args[1] != nullptr;
    if (ok) invoke_public(g_dictionary_set_item_method, result, args, ok);
    void* client_args[2]{g_api.handle_target(g_client_patch_header_name_handle),
        g_api.handle_target(g_client_patch_header_value_handle)};
    ok = ok && client_args[0] != nullptr && client_args[1] != nullptr;
    if (ok) invoke_public(g_dictionary_set_item_method, result, client_args, ok);
    g_inside_api_redirect = false;
    if (ok) {
        if (g_redirect_header_injections.fetch_add(1, std::memory_order_acq_rel) == 0)
            __android_log_write(ANDROID_LOG_INFO, "SeraphSdk", "api_redirect_phase=session_headers_injected values=redacted");
    }
    else ++g_exception_flags;
    return result;
}

void internal_set_url_proxy(void* instance, void* url, const void* method_info) {
    const auto original = reinterpret_cast<InternalSetUrlFn>(original_for(api_redirect_profile::kInternalSetUrl));
    if (original == nullptr) return;
    void* call_url = url;
    TemporaryStringRoot root;
    RuntimeForwardCallPermit permit;
    {
        auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
        if (!lease) { ++g_rejected_calls; return; }
        if (method_info != g_internal_set_url_method)
            record_method_info_identity_mismatch("internal_set_url");
        if (instance == nullptr || g_api.object_class(instance) != g_unity_class ||
            (url != nullptr && g_api.object_class(url) != g_string_class)) {
            record_api_abi_mismatch("internal_set_url_managed_objects");
        } else {
            g_redirect_abi_observed.store(true, std::memory_order_release);
            ++g_set_url_abi_calls;
            if (g_redirect_ready.load(std::memory_order_acquire) && !g_cancelled.load(std::memory_order_acquire) &&
                !g_inside_api_redirect) {
                g_inside_api_redirect = true;
                try { rewritten_managed_url(url, call_url, root); } catch (...) { call_url = url; }
                g_inside_api_redirect = false;
            }
        }
        permit = acquire_runtime_forward_call_permit(lease, g_runtime_module_base);
    }
    if (!permit) { ++g_rejected_calls; return; }
    original(instance, call_url, method_info);
    root.release();
}

void* send_web_request_proxy(void* instance, const void* method_info) {
    const auto original = reinterpret_cast<SendWebRequestFn>(original_for(api_redirect_profile::kSendWebRequest));
    if (original == nullptr) return nullptr;
    if (method_info != g_send_web_request_method)
        record_method_info_identity_mismatch("send_web_request");
    if (!g_redirect_ready.load(std::memory_order_acquire) || g_cancelled.load(std::memory_order_acquire)) {
        auto send_permit = api_forward_permit();
        if (!send_permit) { ++g_rejected_calls; return nullptr; }
        return original(instance, method_info);
    }
    TemporaryStringRoot current_root;
    TemporaryStringRoot root;
    bool object_abi_valid = false;
    {
        auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
        if (lease) {
            if (instance != nullptr && g_api.object_class(instance) == g_unity_class &&
                g_api.thread_current() != nullptr) {
                g_redirect_abi_observed.store(true, std::memory_order_release);
                object_abi_valid = true;
                const auto get_url = reinterpret_cast<GetUrlFn>(g_get_url_entry);
                const auto set_url = reinterpret_cast<InternalSetUrlFn>(original_for(api_redirect_profile::kInternalSetUrl));
                if (get_url != nullptr && set_url != nullptr && !g_inside_api_redirect) {
                    auto get_permit = acquire_runtime_forward_call_permit(lease, g_runtime_module_base);
                    if (get_permit) {
                        lease = RuntimeReadLease{};
                        ++g_redirect_get_url_calls;
                        void* current = get_url(instance, g_get_url_method);
                        get_permit = RuntimeForwardCallPermit{};
                        lease = try_acquire_runtime_read_lease(g_runtime_module_base);
                        if (lease && current != nullptr && g_api.object_class(current) == g_string_class) {
                            ++g_redirect_get_url_readbacks;
                            current_root.handle = g_api.handle_new(current, false);
                            if (current_root.handle != 0 && g_api.handle_target(current_root.handle) == current) {
                                g_inside_api_redirect = true;
                                void* rewritten = current;
                                try {
                                    if (rewritten_managed_url(current, rewritten, root, true)) {
                                        auto set_permit = acquire_runtime_forward_call_permit(lease, g_runtime_module_base);
                                        lease = RuntimeReadLease{};
                                        if (set_permit) {
                                            set_url(instance, rewritten, g_internal_set_url_method);
                                            ++g_set_url_abi_calls;
                                        } else {
                                            root.handle = 0; ++g_rejected_calls;
                                        }
                                    }
                                } catch (...) {
                                    root.handle = 0;
                                }
                                g_inside_api_redirect = false;
                            }
                        }
                    }
                }
            } else {
                record_api_abi_mismatch("send_web_request_managed_instance");
            }
        }
    }
    // GetUrl and the optional setter each need their own nonnested permit.
    // Hold the send permit only across the original SendWebRequest call.
    auto send_permit = api_forward_permit();
    if (!send_permit) {
        ++g_rejected_calls;
        root.release();
        current_root.release();
        return nullptr;
    }
    void* result = original(instance, method_info);
    send_permit = RuntimeForwardCallPermit{};
    if (object_abi_valid && result != nullptr) {
        auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
        if (lease) {
            if (g_api.object_class(result) == g_async_operation_class) ++g_send_abi_calls;
            else record_api_abi_mismatch("send_web_request_return");
        }
    }
    root.release();
    current_root.release();
    return result;
}

void persist_api_redirect_failure(const char* phase, std::size_t index,
    const entry_probe::MethodProfile* method, const char* reason) noexcept {
    char detail[320]{};
    const char* label = method == nullptr ? "null" :
        (method->label != nullptr ? method->label :
            (method->method != nullptr ? method->method : "unknown"));
    const unsigned token = method == nullptr ? 0u : method->token;
    const auto rva = method == nullptr ? 0ull :
        static_cast<unsigned long long>(method->entry_rva);
    std::snprintf(detail, sizeof(detail),
        "index=%zu method=%s token=0x%08x rva=0x%llx %s",
        index, label, token, rva, reason == nullptr ? "reason=unknown" : reason);
    persist_sdk_failure_record(phase, 0, detail);
}

void persist_api_redirect_rollback(std::size_t index, void* stub,
    int unhook_result, bool attempted) noexcept {
    char detail[160]{};
    std::snprintf(detail, sizeof(detail),
        "index=%zu stub=%p unhook_rc=%d attempted=%s",
        index, stub, unhook_result, attempted ? "true" : "false");
    persist_sdk_failure_record("api_redirect_rollback", 0, detail);
}

void rollback_api_redirect_hooks() noexcept {
    if (g_get_url_hook.stub != nullptr) {
        void* stub = g_get_url_hook.stub;
        const int unhook_result = shadowhook_unhook(stub);
        persist_api_redirect_rollback(g_api_hooks.size(), stub, unhook_result, true);
        if (unhook_result != 0)
            __android_log_print(ANDROID_LOG_ERROR, "SeraphSdk", "api_redirect_rollback_error=%d", shadowhook_get_errno());
    } else {
        persist_api_redirect_rollback(g_api_hooks.size(), nullptr, 0, false);
    }
    g_get_url_hook.stub = nullptr;
    g_get_url_hook.original = nullptr;
    g_get_url_hook.direct_original = false;
    g_get_url_hook.owned_prefix.fill(0);

    for (std::size_t reverse = 0; reverse < g_api_hooks.size(); ++reverse) {
        const std::size_t index = g_api_hooks.size() - 1 - reverse;
        auto& hook = g_api_hooks[index];
        if (hook.direct_original) {
            // InternalSetUrl is intentionally kept pristine and called by
            // the SendWebRequest proxy through its verified direct entry.
            persist_api_redirect_rollback(index, nullptr, 0, false);
            hook.direct_original = false;
            hook.original = nullptr;
            hook.owned_prefix.fill(0);
            continue;
        }
        if (hook.stub != nullptr) {
            void* stub = hook.stub;
            const int unhook_result = shadowhook_unhook(stub);
            persist_api_redirect_rollback(index, stub, unhook_result, true);
            if (unhook_result != 0)
                __android_log_print(ANDROID_LOG_ERROR, "SeraphSdk", "api_redirect_rollback_error=%d", shadowhook_get_errno());
        } else {
            persist_api_redirect_rollback(index, nullptr, 0, false);
        }
        hook.stub = nullptr;
        hook.original = nullptr;
        hook.direct_original = false;
        hook.owned_prefix.fill(0);
    }
    g_get_url_entry = 0;
    g_get_url_fallback_active.store(false, std::memory_order_release);
    g_redirect_hooks_installed.store(false, std::memory_order_release);
}

bool install_api_redirect_hooks(const entry_probe::ModuleMemory& memory) noexcept {
    try {
        if (!g_redirect_requested.load(std::memory_order_acquire)) return true;
        if (!kGameApiRedirectCompiled || memory.base == 0) {
            persist_sdk_failure_record("api_redirect_precheck", 0,
                !kGameApiRedirectCompiled ? "reason=disabled" : "reason=bad_base");
            return false;
        }
        // All five declarations remain mandatory. The fallback changes only
        // which verified entry is intercepted after this profile check.
        for (std::size_t i = 0; i < api_redirect_profile::kMethods.size(); ++i) {
            const auto* method = api_redirect_profile::kMethods[i];
            if (method == nullptr || !pristine_method(memory, *method)) {
                persist_api_redirect_failure("api_redirect_precheck", i, method,
                    method == nullptr ? "reason=null_method" : "reason=pristine_failed");
                return false;
            }
        }

        g_runtime_module_base = memory.base;
        g_get_url_entry = 0;
        g_get_url_fallback_active.store(false, std::memory_order_release);
        g_get_url_hook.stub = nullptr;
        g_get_url_hook.original = nullptr;
        g_get_url_hook.direct_original = false;
        g_get_url_hook.owned_prefix.fill(0);
        for (auto& hook : g_api_hooks) {
            hook.stub = nullptr;
            hook.original = nullptr;
            hook.direct_original = false;
            hook.owned_prefix.fill(0);
        }

        const std::array<void*, 4> proxies{{
            reinterpret_cast<void*>(server_public_key_proxy),
            reinterpret_cast<void*>(prepare_headers_proxy),
            reinterpret_cast<void*>(internal_set_url_proxy),
            reinterpret_cast<void*>(send_web_request_proxy),
        }};

        const auto install_shadow = [&](ApiHook& hook, std::size_t index, void* proxy) -> bool {
            const auto rva = bound_rva(*hook.method);
            hook.stub = shadowhook_hook_func_addr_2(
                reinterpret_cast<void*>(memory.base + rva), proxy,
                &hook.original, SHADOWHOOK_HOOK_WITH_UNIQUE_MODE);
            const bool stub_nonnull = hook.stub != nullptr;
            const bool original_nonnull =
                __atomic_load_n(&hook.original, __ATOMIC_ACQUIRE) != nullptr;
            bool memory_read = false;
            if (stub_nonnull && original_nonnull)
                memory_read = memory.read(rva, hook.owned_prefix.data(),
                    hook.owned_prefix.size(), PF_R | PF_X);
            const bool owned_changed = memory_read &&
                hook.owned_prefix != bound_method(*hook.method).pristine;
            if (stub_nonnull && original_nonnull && memory_read && owned_changed) return true;
            char reason[192]{};
            std::snprintf(reason, sizeof(reason),
                "stub_nonnull=%s original_nonnull=%s memory_read=%s owned_changed=%s",
                stub_nonnull ? "true" : "false", original_nonnull ? "true" : "false",
                memory_read ? "true" : "false", owned_changed ? "true" : "false");
            persist_api_redirect_failure("api_redirect_install", index, hook.method, reason);
            return false;
        };

        // The key and header hooks are always part of the redirect.
        for (std::size_t i = 0; i < 2; ++i) {
            if (!install_shadow(g_api_hooks[i], i, proxies[i])) {
                rollback_api_redirect_hooks();
                return false;
            }
        }

        // The setter stays pristine and is called through its verified RVA.
        {
            auto& hook = g_api_hooks[2];
            const auto rva = bound_rva(*hook.method);
            const auto direct_entry = reinterpret_cast<void*>(memory.base + rva);
            const bool memory_read = rva != 0 && memory.read(rva, hook.owned_prefix.data(),
                hook.owned_prefix.size(), PF_R | PF_X);
            const bool pristine = memory_read &&
                hook.owned_prefix == bound_method(*hook.method).pristine;
            if (!pristine) {
                char reason[192]{};
                std::snprintf(reason, sizeof(reason),
                    "direct_original=false memory_read=%s pristine=%s",
                    memory_read ? "true" : "false", pristine ? "true" : "false");
                persist_api_redirect_failure("api_redirect_install", 2, hook.method, reason);
                rollback_api_redirect_hooks();
                return false;
            }
            hook.original = direct_entry;
            hook.direct_original = true;
            __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
                "api_redirect_phase=direct_original index=2 method=InternalSetUrl direct_original=true entry=%p pristine=true",
                direct_entry);
        }

        // Prefer SendWebRequest. If ShadowHook cannot relocate that exact
        // entry, roll back only this attempt and try an independent GetUrl hook.
        auto& send_hook = g_api_hooks[3];
        if (install_shadow(send_hook, 3, proxies[3])) {
            g_get_url_entry = memory.base + bound_rva(api_redirect_profile::kGetUrl);
            g_redirect_hooks_installed.store(true, std::memory_order_release);
            __android_log_write(ANDROID_LOG_INFO, "SeraphSdk",
                "api_redirect_phase=fixed_entries_protected targets=4 hook_targets=3 direct_original=InternalSetUrl response_verification=unchanged");
            return true;
        }
        if (send_hook.stub != nullptr) {
            void* stub = send_hook.stub;
            const int unhook_result = shadowhook_unhook(stub);
            persist_api_redirect_rollback(3, stub, unhook_result, true);
            if (unhook_result != 0)
                __android_log_print(ANDROID_LOG_ERROR, "SeraphSdk", "api_redirect_rollback_error=%d", shadowhook_get_errno());
        } else {
            persist_api_redirect_rollback(3, nullptr, 0, false);
        }
        send_hook.stub = nullptr;
        send_hook.original = nullptr;
        send_hook.owned_prefix.fill(0);

        auto& get_hook = g_get_url_hook;
        if (!install_shadow(get_hook, 2, reinterpret_cast<void*>(get_url_proxy))) {
            if (get_hook.stub != nullptr) {
                void* stub = get_hook.stub;
                const int unhook_result = shadowhook_unhook(stub);
                persist_api_redirect_rollback(g_api_hooks.size(), stub, unhook_result, true);
            } else {
                persist_api_redirect_rollback(g_api_hooks.size(), nullptr, 0, false);
            }
            get_hook.stub = nullptr;
            get_hook.original = nullptr;
            get_hook.owned_prefix.fill(0);
            rollback_api_redirect_hooks();
            return false;
        }
        g_get_url_entry = reinterpret_cast<std::uintptr_t>(get_hook.original);
        g_get_url_fallback_active.store(true, std::memory_order_release);
        g_redirect_hooks_installed.store(true, std::memory_order_release);
        __android_log_write(ANDROID_LOG_INFO, "SeraphSdk",
            "api_redirect_phase=fallback_get_url installed=true send_hook=false direct_original=InternalSetUrl response_verification=unchanged");
        return true;
    } catch (...) {
        persist_sdk_failure_record("api_redirect_install", 0, "reason=exception");
        rollback_api_redirect_hooks();
        return false;
    }
}

bool api_redirect_hook_owned(const entry_probe::ModuleMemory& memory, const entry_probe::MethodProfile& method) noexcept {
    if (memory.base != g_runtime_module_base || !g_redirect_hooks_installed.load(std::memory_order_acquire)) return false;
    if (runtime_method::same_declaration(*g_get_url_hook.method, method) &&
        g_get_url_hook.stub != nullptr &&
        __atomic_load_n(&g_get_url_hook.original, __ATOMIC_ACQUIRE) != nullptr)
        return owned_method(memory, method, g_get_url_hook.owned_prefix);
    for (const auto& hook : g_api_hooks)
        if (runtime_method::same_declaration(*hook.method, method) &&
            __atomic_load_n(&hook.original, __ATOMIC_ACQUIRE) != nullptr &&
            (hook.stub != nullptr || hook.direct_original))
            return owned_method(memory, method, hook.owned_prefix);
    return false;
}

using DialogErrorFn = void (*)(void*, std::uint64_t, void*, void*, const void*);
using SdkSetConfigFn = void (*)(void*, void*, void*, const void*);

void dialog_error_proxy(void* instance, std::uint64_t code_word, void* error,
    void* callback, const void* method_info) {
    const auto original = reinterpret_cast<DialogErrorFn>(
        __atomic_load_n(&g_diagnostic_hooks[0].original, __ATOMIC_ACQUIRE));
    if (original == nullptr) return;
    RuntimeForwardCallPermit permit;
    {
        auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
        if (!lease) { ++g_diagnostic_rejected_calls; return; }
        if (g_diagnostic_ready.load(std::memory_order_acquire) && !g_cancelled.load(std::memory_order_acquire)) {
            if (instance == nullptr || g_api.object_class(instance) != g_prologue_class) {
                ++g_diagnostic_abi_mismatches;
            } else {
                if (method_info != g_dialog_error_method) ++g_diagnostic_method_info_mismatches;
                const auto observed = prologue_diagnostic::observe_nullable_int32(code_word);
                if (!observed.valid) {
                    ++g_diagnostic_abi_mismatches;
                } else {
                    const auto count = g_dialog_error_calls.fetch_add(1, std::memory_order_acq_rel);
                    g_dialog_error_code.store(observed.value, std::memory_order_release);
                    g_dialog_error_code_present.store(observed.present, std::memory_order_release);
                    if (count < 16) {
                        if (observed.present) __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
                            "prologue_diagnostic_phase=dialog_error code_present=true code=%d forward_policy=unchanged", observed.value);
                        else __android_log_write(ANDROID_LOG_INFO, "SeraphSdk",
                            "prologue_diagnostic_phase=dialog_error code_present=false forward_policy=unchanged");
                    }
                }
            }
        }
        permit = acquire_runtime_forward_call_permit(lease, g_runtime_module_base);
    }
    if (!permit) { ++g_diagnostic_rejected_calls; return; }
    original(instance, code_word, error, callback, method_info);
}

void sdk_set_config_observer(void* instance, void* key, void* value, const void* method_info) {
    const auto original = reinterpret_cast<SdkSetConfigFn>(
        __atomic_load_n(&g_diagnostic_hooks[1].original, __ATOMIC_ACQUIRE));
    if (original == nullptr) return;
    RuntimeForwardCallPermit permit;
    {
        auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
        if (!lease) { ++g_diagnostic_rejected_calls; return; }
        if (g_diagnostic_ready.load(std::memory_order_acquire) && !g_cancelled.load(std::memory_order_acquire)) {
            if (instance == nullptr || key == nullptr || value == nullptr ||
                g_api.object_class(instance) != g_payment_class ||
                g_api.object_class(key) != g_string_class || g_api.object_class(value) != g_string_class) {
                ++g_diagnostic_abi_mismatches;
            } else {
                if (method_info != g_sdk_set_config_method) ++g_diagnostic_method_info_mismatches;
                const auto count = g_sdk_set_config_calls.fetch_add(1, std::memory_order_acq_rel);
                const bool server_url = public_string_equal(key, g_string_class, "serverUrl");
                bool local = false, official = false;
                // Compare only this public origin key to fixed public strings.
                // Other configuration values, tokens and secrets are opaque.
                if (server_url) {
                    ++g_sdk_server_url_config_calls;
                    local = public_string_equal(value, g_string_class, sdk_profile::kOrigin);
                    official = public_string_equal(value, g_string_class, "https://gl-payment.gree-apps.net") ||
                        public_string_equal(value, g_string_class, "http://gl-payment.gree-apps.net");
                    if (local) ++g_sdk_config_local_origin;
                    if (official) ++g_sdk_config_official_origin;
                }
                if (count < 16) __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
                    "prologue_diagnostic_phase=sdk_set_config public_server_url=%s local_origin=%s official_origin=%s forward_policy=unchanged",
                    server_url ? "true" : "false", local ? "true" : "false", official ? "true" : "false");
            }
        }
        permit = acquire_runtime_forward_call_permit(lease, g_runtime_module_base);
    }
    if (!permit) { ++g_diagnostic_rejected_calls; return; }
    original(instance, key, value, method_info);
}

void rollback_diagnostic_hooks() noexcept {
    for (auto iterator = g_diagnostic_hooks.rbegin(); iterator != g_diagnostic_hooks.rend(); ++iterator) {
        if (iterator->stub != nullptr) {
            if (shadowhook_unhook(iterator->stub) != 0) {
                g_diagnostic_error.store(4, std::memory_order_release);
                __android_log_print(ANDROID_LOG_ERROR, "SeraphSdk", "prologue_diagnostic_rollback_error=%d", shadowhook_get_errno());
            }
            iterator->stub = nullptr;
        }
    }
    g_diagnostic_hooks_installed.store(false, std::memory_order_release);
}

bool install_diagnostic_hooks(const entry_probe::ModuleMemory& memory) noexcept {
    try {
        if (!g_diagnostic_ready.load(std::memory_order_acquire)) return false;
        for (const auto& hook : g_diagnostic_hooks) {
            if (!pristine_method(memory, *hook.method)) return false;
        }
        const std::array<void*, 2> proxies{{reinterpret_cast<void*>(dialog_error_proxy), reinterpret_cast<void*>(sdk_set_config_observer)}};
        for (std::size_t i = 0; i < g_diagnostic_hooks.size(); ++i) {
            auto& hook = g_diagnostic_hooks[i];
            hook.stub = shadowhook_hook_func_addr_2(reinterpret_cast<void*>(memory.base + bound_rva(*hook.method)),
                proxies[i], &hook.original, SHADOWHOOK_HOOK_WITH_UNIQUE_MODE);
            if (hook.stub == nullptr || __atomic_load_n(&hook.original, __ATOMIC_ACQUIRE) == nullptr ||
                !memory.read(bound_rva(*hook.method), hook.owned_prefix.data(), hook.owned_prefix.size(), PF_R | PF_X) ||
                hook.owned_prefix == bound_method(*hook.method).pristine) {
                rollback_diagnostic_hooks();
                return false;
            }
        }
        g_diagnostic_hooks_installed.store(true, std::memory_order_release);
        __android_log_write(ANDROID_LOG_INFO, "SeraphSdk", "prologue_diagnostic_phase=installed targets=2 nullable_int32_word_bytes=8 original_behavior=preserved");
        return true;
    } catch (...) { rollback_diagnostic_hooks(); return false; }
}

int install_diagnostics_for_module(dl_phdr_info* info, std::size_t size, void*) noexcept {
    if (info == nullptr || size < offsetof(dl_phdr_info, dlpi_phnum) + sizeof(info->dlpi_phnum) ||
        info->dlpi_addr != g_runtime_module_base) return 0;
    const entry_probe::ModuleMemory memory{static_cast<std::uintptr_t>(info->dlpi_addr), info->dlpi_phdr, info->dlpi_phnum};
    if (!install_diagnostic_hooks(memory)) {
        unsigned expected = 0;
        g_diagnostic_error.compare_exchange_strong(expected, 2, std::memory_order_acq_rel);
        __android_log_write(ANDROID_LOG_WARN, "SeraphSdk", "prologue_diagnostic_phase=unavailable reason=actual_entry_or_backend");
    }
    return 1;
}

bool diagnostic_hook_owned(const entry_probe::ModuleMemory& memory, const entry_probe::MethodProfile& method) noexcept {
    if (memory.base != g_runtime_module_base || !g_diagnostic_hooks_installed.load(std::memory_order_acquire)) return false;
    for (const auto& hook : g_diagnostic_hooks)
        if (runtime_method::same_declaration(*hook.method, method) && hook.stub != nullptr &&
            __atomic_load_n(&hook.original, __ATOMIC_ACQUIRE) != nullptr)
            return owned_method(memory, method, hook.owned_prefix);
    return false;
}

using SignatureVerifyFn = bool (*)(void*, void*, void*, const void*);
using PrologueStateFn = std::int32_t (*)(void*, const void*);

bool signature_verify_observer(void* instance, void* headers, void* bytes, const void* method_info) {
    const auto original = reinterpret_cast<SignatureVerifyFn>(
        __atomic_load_n(&g_start_diagnostic_hooks[0].original, __ATOMIC_ACQUIRE));
    if (original == nullptr) return false;
    RuntimeForwardCallPermit permit;
    bool observed = false;
    {
        auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
        if (!lease) { ++g_start_diagnostic_rejected_calls; return false; }
        if (g_verify_observer_ready.load(std::memory_order_acquire) && !g_cancelled.load(std::memory_order_acquire)) {
            // Object classes only: never enumerate headers or inspect response bytes.
            void* klass = instance == nullptr ? nullptr : g_api.object_class(instance);
            if (klass == nullptr || (klass != g_signature_class && klass != g_verify_provider_class) ||
                headers == nullptr || bytes == nullptr || g_api.object_class(headers) != g_dictionary_class ||
                g_api.object_class(bytes) != g_verify_bytes_class) {
                ++g_start_diagnostic_abi_mismatches;
            } else {
                observed = true;
                if (method_info != g_signature_verify_method) ++g_start_diagnostic_method_info_mismatches;
            }
        }
        permit = acquire_runtime_forward_call_permit(lease, g_runtime_module_base);
    }
    if (!permit) { ++g_start_diagnostic_rejected_calls; return false; }
    if (observed) ++g_signature_verify_calls;
    // Preserve Boolean and exceptions; no VM read lease crosses the original.
    const bool result = original(instance, headers, bytes, method_info);
    if (observed) {
        const auto count = result ? g_signature_verify_true_returns.fetch_add(1, std::memory_order_acq_rel)
                                  : g_signature_verify_false_returns.fetch_add(1, std::memory_order_acq_rel);
        if (count < 16) __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
            "start_diagnostic_phase=verify_return bool=%s forward_policy=unchanged", result ? "true" : "false");
    }
    return result;
}

std::int32_t prologue_state_observer(void* instance, const void* method_info) {
    const auto original = reinterpret_cast<PrologueStateFn>(
        __atomic_load_n(&g_start_diagnostic_hooks[1].original, __ATOMIC_ACQUIRE));
    if (original == nullptr) return 0;
    RuntimeForwardCallPermit permit;
    bool observed = false;
    {
        auto lease = try_acquire_runtime_read_lease(g_runtime_module_base);
        if (!lease) { ++g_start_diagnostic_rejected_calls; return 0; }
        if (g_state_observer_ready.load(std::memory_order_acquire) && !g_cancelled.load(std::memory_order_acquire)) {
            void* klass = instance == nullptr ? nullptr : g_api.object_class(instance);
            if (klass == nullptr || (klass != g_sequence_class && klass != g_start_prologue_class)) {
                ++g_start_diagnostic_abi_mismatches;
            } else {
                observed = true;
                if (method_info != g_start_state_method) ++g_start_diagnostic_method_info_mismatches;
            }
        }
        permit = acquire_runtime_forward_call_permit(lease, g_runtime_module_base);
    }
    if (!permit) { ++g_start_diagnostic_rejected_calls; return 0; }
    if (observed) ++g_start_state_calls;
    const std::int32_t result = original(instance, method_info);
    if (observed) {
        g_start_state_value.store(result, std::memory_order_release);
        if (result >= 0 && result < 25) {
            const auto bit = std::uint32_t{1} << result;
            const auto prior = g_start_state_seen_mask.fetch_or(bit, std::memory_order_acq_rel);
            if ((prior & bit) == 0) __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
                "start_diagnostic_phase=state_return state=%d name=%s forward_policy=unchanged",
                result, start_diagnostic::state_name(result));
        } else {
            ++g_start_state_invalid_returns;
        }
    }
    return result;
}

int install_start_diagnostics_for_module(dl_phdr_info* info, std::size_t size, void*) noexcept {
    if (info == nullptr || size < offsetof(dl_phdr_info, dlpi_phnum) + sizeof(info->dlpi_phnum) ||
        info->dlpi_addr != g_runtime_module_base) return 0;
    const entry_probe::ModuleMemory memory{static_cast<std::uintptr_t>(info->dlpi_addr), info->dlpi_phdr, info->dlpi_phnum};
    const std::array<void*, 2> proxies{{reinterpret_cast<void*>(signature_verify_observer), reinterpret_cast<void*>(prologue_state_observer)}};
    for (std::size_t i = 0; i < g_start_diagnostic_hooks.size(); ++i) {
        auto& ready = i == 0 ? g_verify_observer_ready : g_state_observer_ready;
        auto& installed = i == 0 ? g_verify_observer_installed : g_state_observer_installed;
        auto& error = i == 0 ? g_verify_observer_error : g_state_observer_error;
        auto& hook = g_start_diagnostic_hooks[i];
        if (!ready.load(std::memory_order_acquire)) continue;
        try {
            if (!pristine_method(memory, *hook.method)) {
                error.store(2, std::memory_order_release);
            } else {
                hook.stub = shadowhook_hook_func_addr_2(reinterpret_cast<void*>(memory.base + bound_rva(*hook.method)),
                    proxies[i], &hook.original, SHADOWHOOK_HOOK_WITH_UNIQUE_MODE);
                if (hook.stub == nullptr || __atomic_load_n(&hook.original, __ATOMIC_ACQUIRE) == nullptr ||
                    !memory.read(bound_rva(*hook.method), hook.owned_prefix.data(), hook.owned_prefix.size(), PF_R | PF_X) ||
                    hook.owned_prefix == bound_method(*hook.method).pristine) {
                    error.store(3, std::memory_order_release);
                } else {
                    installed.store(true, std::memory_order_release);
                }
            }
        } catch (...) { error.store(3, std::memory_order_release); }
        if (!installed.load(std::memory_order_acquire) && hook.stub != nullptr) {
            if (shadowhook_unhook(hook.stub) != 0) error.store(4, std::memory_order_release);
            hook.stub = nullptr;
        }
        __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
            "start_diagnostic_phase=installation target=%s installed=%s error=%u original_behavior=preserved",
            hook.method->method, installed.load(std::memory_order_acquire) ? "true" : "false", error.load(std::memory_order_acquire));
    }
    return 1;
}

bool start_diagnostic_hook_owned(const entry_probe::ModuleMemory& memory, const entry_probe::MethodProfile& method) noexcept {
    if (memory.base != g_runtime_module_base) return false;
    for (std::size_t i = 0; i < g_start_diagnostic_hooks.size(); ++i) {
        const auto& hook = g_start_diagnostic_hooks[i];
        const bool installed = (i == 0 ? g_verify_observer_installed : g_state_observer_installed).load(std::memory_order_acquire);
        if (installed && runtime_method::same_declaration(*hook.method, method) && hook.stub != nullptr &&
            __atomic_load_n(&hook.original, __ATOMIC_ACQUIRE) != nullptr) return owned_method(memory, method, hook.owned_prefix);
    }
    return false;
}

#endif
#if SERAPH_GAME_API_REDIRECT
bool moderation_initialize_proxy(void* opaque_key, void* opaque_secret,
    void* opaque_options, const void* method_info) {
    (void)opaque_key; (void)opaque_secret; (void)opaque_options;
    ++g_moderation_entries;
    const auto reject = [](Error error) {
        ++g_moderation_rejected_calls;
        unsigned expected = 0;
        g_moderation_error.compare_exchange_strong(expected, 3, std::memory_order_acq_rel);
        fail(error);
        return false;
    };
    if (g_inside_sdk) return reject(Recursion);
    g_inside_sdk = true;
    struct Reset { ~Reset() { g_inside_sdk = false; } } reset;
    if (g_cancelled.load(std::memory_order_acquire) || !g_runtime_ready.load(std::memory_order_acquire) ||
        !g_moderation_ready.load(std::memory_order_acquire) || !g_moderation_hook_installed.load(std::memory_order_acquire))
        return reject(ModerationCall);
    using StaticInitialize = bool (*)(void*, void*, void*, const void*);
    const auto original = reinterpret_cast<StaticInitialize>(__atomic_load_n(&g_moderation_hook.original, __ATOMIC_ACQUIRE));
    void* key = nullptr; void* secret = nullptr; void* options = nullptr;
    RuntimeForwardCallPermit call_permit;
    {
        auto lease = try_acquire_runtime_read_lease(g_module_base.load(std::memory_order_acquire));
        if (!lease || original == nullptr || g_api.thread_current() == nullptr) return reject(Lease);
        key = g_api.handle_target(g_key_handle); secret = g_api.handle_target(g_secret_handle);
        options = g_api.handle_target(g_options_handle);
        if (key == nullptr || secret == nullptr || options == nullptr) return reject(ManagedObjects);
        // Inspect only our already rooted replacements, never original SDK
        // key/secret/config values or the opaque hidden MethodInfo.
        if (g_api.object_class(key) != g_string_class || g_api.object_class(secret) != g_string_class ||
            g_api.object_class(options) != g_dictionary_class) {
            ++g_moderation_abi_mismatches;
            return reject(ModerationCall);
        }
        if (method_info != g_moderation_initialize_method) ++g_moderation_method_info_mismatches;
        call_permit = acquire_runtime_forward_call_permit(lease, g_module_base.load(std::memory_order_acquire));
        if (!call_permit) return reject(Lease);
    }
    if (g_cancelled.load(std::memory_order_acquire)) return reject(ModerationCall);
    ++g_moderation_original_calls;
    // Static ARM64 ABI: key/secret/config in x0..x2 and original opaque
    // MethodInfo in x3. The original Boolean and exceptions remain unchanged.
    const bool result = original(key, secret, options, method_info);
    if (result) ++g_moderation_true_returns; else ++g_moderation_false_returns;
    __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
        "moderation_phase=original_return bool=%s local_origin=true original_behavior=preserved", result ? "true" : "false");
    return result;
}

int install_moderation_for_module(dl_phdr_info* info, std::size_t size, void*) noexcept {
    if (info == nullptr || size < offsetof(dl_phdr_info, dlpi_phnum) + sizeof(info->dlpi_phnum) ||
        info->dlpi_addr != g_runtime_module_base) return 0;
    const entry_probe::ModuleMemory memory{static_cast<std::uintptr_t>(info->dlpi_addr), info->dlpi_phdr, info->dlpi_phnum};
    const auto reject = [] {
        if (g_moderation_hook.stub != nullptr) shadowhook_unhook(g_moderation_hook.stub);
        g_moderation_hook.stub = nullptr;
        __atomic_store_n(&g_moderation_hook.original, static_cast<void*>(nullptr), __ATOMIC_RELEASE);
        g_moderation_hook_installed.store(false, std::memory_order_release);
        g_moderation_error.store(2, std::memory_order_release);
        fail(ModerationEntry);
        return 1;
    };
    try {
        if (!g_moderation_ready.load(std::memory_order_acquire)) return reject();
        if (g_moderation_hook_installed.load(std::memory_order_acquire)) {
            if (g_moderation_hook.stub == nullptr || __atomic_load_n(&g_moderation_hook.original, __ATOMIC_ACQUIRE) == nullptr ||
                !owned_method(memory, moderation_profile::kInitialize, g_moderation_hook.owned_prefix)) return reject();
            return 1;
        }
        if (!pristine_method(memory, moderation_profile::kInitialize)) return reject();
        g_moderation_hook.stub = shadowhook_hook_func_addr_2(
            reinterpret_cast<void*>(memory.base + bound_rva(moderation_profile::kInitialize)),
            reinterpret_cast<void*>(moderation_initialize_proxy), &g_moderation_hook.original, SHADOWHOOK_HOOK_WITH_UNIQUE_MODE);
        if (g_moderation_hook.stub == nullptr || __atomic_load_n(&g_moderation_hook.original, __ATOMIC_ACQUIRE) == nullptr ||
            !memory.read(bound_rva(moderation_profile::kInitialize), g_moderation_hook.owned_prefix.data(),
                g_moderation_hook.owned_prefix.size(), PF_R | PF_X) ||
            g_moderation_hook.owned_prefix == bound_method(moderation_profile::kInitialize).pristine) return reject();
        g_moderation_hook_installed.store(true, std::memory_order_release);
        __android_log_write(ANDROID_LOG_INFO, "SeraphSdk",
            "moderation_phase=installation installed=true actual_entry_verified=true original_behavior=preserved");
        return 1;
    } catch (...) { return reject(); }
}
#endif

struct RuntimeModuleContext {
    std::uintptr_t expected_base = 0;
    entry_probe::ModuleMemory memory{};
    bool found = false;
    bool invalid = false;
};

bool valid_runtime_module_phdr(const ElfW(Phdr)* programs, std::size_t count) noexcept {
    if (programs == nullptr || count == 0 || count > 128) return false;
    bool has_load_segment = false;
    for (std::size_t index = 0; index < count; ++index) {
        const auto& segment = programs[index];
        if (segment.p_type != PT_LOAD) continue;
        if (segment.p_memsz < segment.p_filesz) return false;
        has_load_segment = true;
    }
    return has_load_segment;
}

int capture_runtime_module_context(dl_phdr_info* info, std::size_t size, void* opaque) noexcept {
    if (info == nullptr || opaque == nullptr ||
        size < offsetof(dl_phdr_info, dlpi_phnum) + sizeof(info->dlpi_phnum)) return 0;
    auto& context = *static_cast<RuntimeModuleContext*>(opaque);
    if (static_cast<std::uintptr_t>(info->dlpi_addr) != context.expected_base) return 0;
    context.found = true;
    if (!valid_runtime_module_phdr(info->dlpi_phdr, info->dlpi_phnum)) {
        context.invalid = true;
        return 1;
    }
    context.memory = entry_probe::ModuleMemory{
        static_cast<std::uintptr_t>(info->dlpi_addr), info->dlpi_phdr, info->dlpi_phnum};
    return 1;
}

bool ensure_runtime_module_context(std::uintptr_t base) noexcept {
    if (base == 0) return false;
    const auto published = g_module_base.load(std::memory_order_acquire);
    if (published != 0 && g_runtime_module_base == base &&
        valid_runtime_module_phdr(g_runtime_memory.programs, g_runtime_memory.program_count)) return published == base;
    if (published != 0 && published != base) return false;
    RuntimeModuleContext context;
    context.expected_base = base;
    dl_iterate_phdr(capture_runtime_module_context, &context);
    if (!context.found || context.invalid || context.memory.base != base ||
        !valid_runtime_module_phdr(context.memory.programs, context.memory.program_count)) {
        __android_log_print(ANDROID_LOG_ERROR, "SeraphSdk",
            "sdk_phase=runtime_module_context_failed base=%p found=%s invalid_phdr=%s",
            reinterpret_cast<void*>(base), context.found ? "true" : "false",
            context.invalid ? "true" : "false");
        return false;
    }
    g_runtime_memory = context.memory;
    g_runtime_module_base = context.memory.base;
    g_module_base.store(context.memory.base, std::memory_order_release);
    __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
        "sdk_phase=runtime_module_context_ready base=%p phnum=%zu",
        reinterpret_cast<void*>(context.memory.base), context.memory.program_count);
    return true;
}

void runtime_ready(std::uintptr_t base) noexcept {
    try {
        if (g_cancelled.load(std::memory_order_acquire) || g_inside_sdk) return;
        if (g_module_base.load(std::memory_order_acquire) == 0 &&
            !ensure_runtime_module_context(base)) {
            fail(Elf);
            return;
        }
        if (base != g_module_base.load(std::memory_order_acquire)) return;
        struct RequireProtection { ~RequireProtection() {
            if (!g_runtime_ready.load(std::memory_order_acquire)) {
                g_cancelled.store(true, std::memory_order_release);
                __android_log_write(ANDROID_LOG_ERROR, "SeraphSdk", "sdk_phase=runtime_protection_failed original_sdk_body_allowed=false");
                persist_sdk_failure_record("runtime_protection_failed", 70);
                return;
            }
        } } protection;
        g_inside_sdk = true;
        struct RecursionReset { ~RecursionReset() { g_inside_sdk = false; } } recursion;
        auto lease = acquire_runtime_read_lease(base);
        if (!lease) { fail(Lease); return; }
        // The minimal preinit intentionally keeps the loader callback to phdr/base capture only.
        // No mapped module path is copied here, so the optional installed-resource source gate is
        // recorded as unavailable while SDK hook installation continues.
        constexpr unsigned catalog_source_error = 5;
        g_installed_apk_root_error.store(catalog_source_error,std::memory_order_release);
        if (catalog_source_error != 0)
            __android_log_print(ANDROID_LOG_WARN,"SeraphSdk","catalog_resource_phase=source_rejected source_error=%u",
                catalog_source_error);
        // libil2cpp is already mapped and its bounded ELF view was captured
        // before this worker reached ready. Resolve exports directly from that
        // saved view; do not re-enter the Android loader from this worker.
        if (!bind_api(base)) { fail(Exports); return; }
        void* existing = g_api.thread_current();
        void* attached = existing == nullptr ? g_api.thread_attach(g_api.domain_get()) : existing;
        if (attached == nullptr) { fail(Thread); return; }
        struct Detach { void* thread; bool owned; ~Detach() { if (owned) g_api.thread_detach(thread); } } detach{attached, existing == nullptr};
        if (!prepare_managed()) return;
        dl_iterate_phdr(install_resolved_for_module, nullptr);
        if (!g_hook_installed.load(std::memory_order_acquire)) { fail(Backend); return; }
#if SERAPH_GAME_API_REDIRECT
        if (g_redirect_requested.load(std::memory_order_acquire) && !g_redirect_hooks_installed.load(std::memory_order_acquire)) { fail(ApiRedirectEntry); return; }
#endif
        if (g_cancelled.load(std::memory_order_acquire)) return;
#if SERAPH_GAME_API_REDIRECT
        if (g_redirect_requested.load(std::memory_order_acquire)) {
            dl_iterate_phdr(install_moderation_for_module, nullptr);
            if (!g_moderation_hook_installed.load(std::memory_order_acquire)) { fail(ModerationEntry); return; }
        }
        if (g_diagnostic_ready.load(std::memory_order_acquire)) dl_iterate_phdr(install_diagnostics_for_module, nullptr);
        if (g_redirect_requested.load(std::memory_order_acquire)) dl_iterate_phdr(install_start_diagnostics_for_module, nullptr);
#endif
        g_runtime_ready.store(true, std::memory_order_release);
        __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
            "sdk_phase=local_args_ready public_dispatcher_readback=true dictionary_readback=true game_redirect_ready=%s",
            g_redirect_ready.load(std::memory_order_acquire) ? "true" : "false");
    } catch (...) { fail(Unexpected); }
}
bool initialize_proxy(void* instance, void* opaque_first, void* opaque_second,
    void* opaque_options, const void* method_info) {
    (void)opaque_first; (void)opaque_second; (void)opaque_options;
    ++g_entries;
    if (g_inside_sdk) { ++g_rejected_calls; fail(Recursion); return false; }
    g_inside_sdk = true;
    struct Reset { ~Reset() { g_inside_sdk = false; } } reset;
    if (g_cancelled.load(std::memory_order_acquire) || !g_runtime_ready.load(std::memory_order_acquire)) {
        ++g_rejected_calls; fail(EarlyEntry); return false;
    }
    const auto original = reinterpret_cast<Initialize>(__atomic_load_n(&g_original_initialize, __ATOMIC_ACQUIRE));
    void* key = nullptr; void* secret = nullptr; void* options = nullptr;
    RuntimeForwardCallPermit call_permit;
    {
        auto lease = try_acquire_runtime_read_lease(g_module_base.load(std::memory_order_acquire));
        if (!lease || original == nullptr || g_api.thread_current() == nullptr) {
            ++g_rejected_calls; fail(Lease); return false;
        }
        key = g_api.handle_target(g_key_handle); secret = g_api.handle_target(g_secret_handle);
        options = g_api.handle_target(g_options_handle);
        if (key == nullptr || secret == nullptr || options == nullptr) {
            ++g_rejected_calls; fail(ManagedObjects); return false;
        }
        call_permit = acquire_runtime_forward_call_permit(lease, g_module_base.load(std::memory_order_acquire));
        if (!call_permit) { ++g_rejected_calls; fail(Lease); return false; }
    } // The VM read lease MUST end before the original SDK/Java call.
    if (g_cancelled.load(std::memory_order_acquire)) { ++g_rejected_calls; return false; }
    ++g_original_calls;
    // No catch around the original: Boolean and original exception propagation
    // belong to the real SDK call. Preserve instance and hidden ARM64 x4.
    const bool result = original(instance, key, secret, options, method_info);
    if (result) ++g_true_returns; else ++g_false_returns;
    __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
        "sdk_phase=original_return bool=%s game_redirect_enabled=%s",
        result ? "true" : "false", g_redirect_ready.load(std::memory_order_acquire) ? "true" : "false");
    return result;
}
int install_resolved_for_module(dl_phdr_info* info, std::size_t size, void*) noexcept {
    if (info == nullptr || size < offsetof(dl_phdr_info, dlpi_phnum) + sizeof(info->dlpi_phnum) ||
        info->dlpi_addr != g_runtime_module_base) return 0;
    const entry_probe::ModuleMemory memory{static_cast<std::uintptr_t>(info->dlpi_addr), info->dlpi_phdr, info->dlpi_phnum};
    if (!pristine_method(memory, sdk_profile::kMethod)) { fail(Elf); return 1; }
    g_pristine_entry_verified.store(true, std::memory_order_release);
    g_sdk_stub = shadowhook_hook_func_addr_2(reinterpret_cast<void*>(memory.base + bound_rva(sdk_profile::kMethod)),
        reinterpret_cast<void*>(initialize_proxy), &g_original_initialize, SHADOWHOOK_HOOK_WITH_UNIQUE_MODE);
    if (g_sdk_stub == nullptr || __atomic_load_n(&g_original_initialize, __ATOMIC_ACQUIRE) == nullptr ||
        !memory.read(bound_rva(sdk_profile::kMethod), g_owned_prefix.data(), g_owned_prefix.size(), PF_R | PF_X) ||
        g_owned_prefix == bound_method(sdk_profile::kMethod).pristine) { fail(Backend); return 1; }
    g_hook_installed.store(true, std::memory_order_release);
#if SERAPH_GAME_API_REDIRECT
    if (g_redirect_requested.load(std::memory_order_acquire) && !install_api_redirect_hooks(memory)) { fail(ApiRedirectEntry); return 1; }
#endif
    __android_log_write(ANDROID_LOG_INFO, "SeraphSdk", "sdk_phase=runtime_entries_protected actual_methods=true original_calls=0");
    return 1;
}
bool preinit(const void* opaque_info, std::size_t size) noexcept {
    const auto* info = static_cast<const dl_phdr_info*>(opaque_info);
    if (info == nullptr || size < offsetof(dl_phdr_info, dlpi_phnum) + sizeof(info->dlpi_phnum) ||
        info->dlpi_phdr == nullptr || info->dlpi_phnum == 0 || info->dlpi_phnum > 128) {
        fail(Elf); return false;
    }
    g_runtime_memory = entry_probe::ModuleMemory{static_cast<std::uintptr_t>(info->dlpi_addr), info->dlpi_phdr, info->dlpi_phnum};
    g_runtime_module_base = g_runtime_memory.base;
    g_module_base.store(g_runtime_memory.base, std::memory_order_release);
    return true; // Managed targets are resolved only after the real VM init returns.
}

#endif
} // namespace

bool sdk_entry_owned_protection(const entry_probe::ModuleMemory& memory,
    const entry_probe::MethodProfile& method) noexcept {
#if SERAPH_SDK_ONLY
#if SERAPH_GAME_API_REDIRECT
    if (api_redirect_hook_owned(memory, method)) return true;
    if (diagnostic_hook_owned(memory, method)) return true;
    if (start_diagnostic_hook_owned(memory, method)) return true;
#endif
    if (!runtime_method::same_declaration(method, sdk_profile::kMethod) ||
        memory.base != g_module_base.load(std::memory_order_acquire) || !g_hook_installed.load(std::memory_order_acquire) ||
        !g_pristine_entry_verified.load(std::memory_order_acquire) || g_sdk_stub == nullptr ||
        __atomic_load_n(&g_original_initialize, __ATOMIC_ACQUIRE) == nullptr || !owned_method(memory, sdk_profile::kMethod, g_owned_prefix)) return false;
    g_owned_prefix_checked.store(true, std::memory_order_release);
    return true;
#else
    (void)memory; (void)method; return false;
#endif
}

bool sdk_game_hook_installed(const entry_probe::MethodProfile& method) noexcept {
#if SERAPH_GAME_API_REDIRECT
    if (!g_redirect_hooks_installed.load(std::memory_order_acquire)) return false;
    if (runtime_method::same_declaration(*g_get_url_hook.method, method))
        return g_get_url_hook.stub != nullptr &&
            __atomic_load_n(&g_get_url_hook.original, __ATOMIC_ACQUIRE) != nullptr;
    for (const auto& hook : g_api_hooks) {
        if (!runtime_method::same_declaration(*hook.method, method)) continue;
        const bool original_nonnull = __atomic_load_n(&hook.original, __ATOMIC_ACQUIRE) != nullptr;
        if (original_nonnull && (hook.stub != nullptr || hook.direct_original)) return true;
    }
#else
    (void)method;
#endif
    return false;
}

bool sdk_game_method_abi_verified(const entry_probe::MethodProfile& method) noexcept {
#if SERAPH_GAME_API_REDIRECT
    if (!sdk_game_hook_installed(method) || g_redirect_abi_mismatches.load(std::memory_order_acquire) != 0) return false;
    if (&method == &api_redirect_profile::kServerPublicKey) return g_key_abi_calls.load(std::memory_order_acquire) != 0;
    if (&method == &api_redirect_profile::kPrepareHeaders) return g_headers_abi_calls.load(std::memory_order_acquire) != 0;
    if (&method == &api_redirect_profile::kGetUrl)
        return g_get_url_abi_calls.load(std::memory_order_acquire) != 0 &&
            g_redirect_get_url_readbacks.load(std::memory_order_acquire) != 0;
    if (&method == &api_redirect_profile::kInternalSetUrl)
        return g_get_url_fallback_active.load(std::memory_order_acquire) ||
            g_set_url_abi_calls.load(std::memory_order_acquire) != 0;
    if (&method == &api_redirect_profile::kSendWebRequest) return g_send_abi_calls.load(std::memory_order_acquire) != 0;
#else
    (void)method;
#endif
    return false;
}

bool sdk_game_hooks_installed() noexcept {
    return g_redirect_hooks_installed.load(std::memory_order_acquire);
}
bool sdk_game_abi_verified() noexcept {
#if SERAPH_GAME_API_REDIRECT
    const bool common = sdk_game_method_abi_verified(api_redirect_profile::kServerPublicKey) &&
        sdk_game_method_abi_verified(api_redirect_profile::kPrepareHeaders);
    if (!common) return false;
    if (g_get_url_fallback_active.load(std::memory_order_acquire))
        return sdk_game_method_abi_verified(api_redirect_profile::kGetUrl) &&
            sdk_game_method_abi_verified(api_redirect_profile::kInternalSetUrl);
    return sdk_game_method_abi_verified(api_redirect_profile::kInternalSetUrl) &&
        sdk_game_method_abi_verified(api_redirect_profile::kSendWebRequest);
#else
    return false;
#endif
}

bool sdk_offline_redirect_observed() noexcept {
    return g_redirect_rewrites.load(std::memory_order_acquire) != 0;
}

void sdk_cancel() noexcept {
    g_cancelled.store(true, std::memory_order_release);
    g_runtime_ready.store(false, std::memory_order_release);
    if (g_requested.load(std::memory_order_acquire)) {
        unsigned expected = 0;
        g_error.compare_exchange_strong(expected, Cancelled, std::memory_order_acq_rel);
    }
}
jstring sdk_expected_profile(JNIEnv* env, jclass) noexcept {
    try {
        const std::string text = std::string("{\"compiled\":") + (kCompiled ? "true" : "false") +
            ",\"sdkModeDefault\":false,\"gameRedirectCompiled\":" + (kGameApiRedirectCompiled ? "true" : "false") +
            ",\"resourceUpdateProtocol\":1,\"programProfileId\":\"" + client_build::kId +
            "\",\"versionName\":\"" + client_build::kVersion + "\",\"versionCode\":" + std::to_string(client_build::kVersionCode) +
            ",\"metadataVersion\":" + std::to_string(client_build::kMetadataVersion) + ",\"il2cppBuildId\":\"" + client_build::kBuildId + "\",\"il2cppSha256\":\"" + client_build::kIl2cppSha +
            "\",\"metadataSha256\":\"" + client_build::kMetadataSha +
            "\",\"builtinResourceVersion\":\"" + client_build::kBuiltinResourceVersion +
            "\",\"builtinCatalogId\":\"" + client_build::kBuiltinCatalogId + "\"}";
        return env->NewStringUTF(text.c_str());
    } catch (...) { return env->NewStringUTF("{\"compiled\":false}"); }
}
jstring sdk_client_patch_id(JNIEnv* env, jclass) noexcept {
    try {
#if SERAPH_SDK_ONLY
        if (g_session_id.empty()) return env->NewStringUTF("");
        return env->NewStringUTF(g_session_id.c_str());
#else
        return env->NewStringUTF("");
#endif
    } catch (...) { return env->NewStringUTF(""); }
}
jstring sdk_auth_scope(JNIEnv* env, jclass) noexcept {
    try {
        if (!kCompiled || !g_requested.load(std::memory_order_acquire) ||
            !g_config_ready.load(std::memory_order_acquire) || g_cancelled.load(std::memory_order_acquire))
            return env->NewStringUTF("");
        std::lock_guard<std::mutex> guard(g_config_mutex);
        const auto scope = sdk_auth::scope(g_config.instance, g_config.origin, g_config.consumer);
        return env->NewStringUTF(scope.c_str());
    } catch (...) { return env->NewStringUTF(""); }
}
static bool resource_string_arg(JNIEnv* env, jstring value, std::string& output, std::size_t bound) {
    if (value == nullptr || env->GetStringLength(value) <= 0 ||
        static_cast<std::size_t>(env->GetStringLength(value)) > bound) return false;
    const char* text = env->GetStringUTFChars(value, nullptr);
    if (text == nullptr) return false;
    output.assign(text);
    env->ReleaseStringUTFChars(value, text);
    if (env->ExceptionCheck() || output.size() > bound) return false;
    for (unsigned char c : output) if (c < 32 || c > 126) return false;
    return true;
}
jint sdk_publish(JNIEnv* env, jclass, jstring files_dir, jboolean sdk_mode,
    jboolean network_enabled, jboolean redirect_enabled, jboolean official_cdn_enabled,
    jstring game_api_origin,
    jstring game_server_public_key, jstring resource_version, jstring resource_catalog_id) noexcept {
    try {
        // Default OFF ignores any file completely, including an enabled one.
        if (!sdk_mode) return network_enabled || redirect_enabled || official_cdn_enabled ? -1 : 0;
        if (!kCompiled || !network_enabled || files_dir == nullptr) { fail(Mode); return -1; }
        if (official_cdn_enabled && (!redirect_enabled || !kGameApiRedirectCompiled)) {
            fail(ApiRedirectConfig); return -1;
        }
        if (redirect_enabled && (!kGameApiRedirectCompiled || game_api_origin == nullptr ||
            game_server_public_key == nullptr)) { fail(ApiRedirectConfig); return -1; }
        bool expected = false;
        if (!g_requested.compare_exchange_strong(expected, true, std::memory_order_acq_rel)) return -1;
        // Offline/local-resource mode requires the installed APK inputs and
        // catalog metadata to be verified before the redirect is armed.
        // Official CDN mode deliberately skips that local resource broker:
        // Unity Addressables owns catalog/bundle retrieval and validation.
        if (!official_cdn_enabled && !resource_installed_inputs_eligible()) {
            fail(Inputs); return -2;
        }
        if (env->GetStringLength(files_dir) <= 0 || env->GetStringLength(files_dir) >= PATH_MAX) { fail(File); return -3; }
        const char* chars = env->GetStringUTFChars(files_dir, nullptr);
        if (chars == nullptr) { fail(File); return -3; }
        const std::string path(chars);
        env->ReleaseStringUTFChars(files_dir, chars);
        if (env->ExceptionCheck()) { fail(File); return -3; }
        std::string api_origin;
        std::string public_key;
        if (redirect_enabled) {
            if (env->GetStringLength(game_api_origin) == 0 || env->GetStringLength(game_api_origin) > 128 ||
                env->GetStringLength(game_server_public_key) < 128 || env->GetStringLength(game_server_public_key) > 1024) {
                fail(ApiRedirectConfig); return -7;
            }
            const char* origin_chars = env->GetStringUTFChars(game_api_origin, nullptr);
            if (origin_chars == nullptr) { fail(ApiRedirectConfig); return -7; }
            api_origin = origin_chars;
            env->ReleaseStringUTFChars(game_api_origin, origin_chars);
            const char* key_chars = env->GetStringUTFChars(game_server_public_key, nullptr);
            if (key_chars == nullptr) { fail(ApiRedirectConfig); return -7; }
            public_key = key_chars;
            env->ReleaseStringUTFChars(game_server_public_key, key_chars);
            if (env->ExceptionCheck() || std::string_view(api_origin) != api_redirect::kGameApiOrigin ||
                !valid_pkcs1_public_key(public_key)) { fail(ApiRedirectConfig); return -7; }
        } else if ((game_api_origin != nullptr && env->GetStringLength(game_api_origin) != 0) ||
            (game_server_public_key != nullptr && env->GetStringLength(game_server_public_key) != 0)) {
            fail(ApiRedirectConfig); return -7;
        }
        SdkLocalConfig local;
        if (!read_private(path, local)) { fail(Schema); return -4; }
        local.game_api_origin = std::move(api_origin);
        local.game_server_public_key = std::move(public_key);
        local.official_cdn_enabled = official_cdn_enabled;
        if (!resource_string_arg(env, resource_version, local.resource_version, 64) ||
            !resource_string_arg(env, resource_catalog_id, local.resource_catalog_id, 40) ||
            !seraph::resource_version::selection(local.resource_version, local.resource_catalog_id)) {
            fail(ApiRedirectConfig); return -9;
        }
        if (redirect_enabled && !official_cdn_enabled &&
            !resource_verified_catalog_uris(local.catalog_hash_uri, local.catalog_binary_uri)) {
            fail(Inputs); return -2;
        }
        local.bundle_cache_enabled = redirect_enabled && !official_cdn_enabled &&
            resource_bundle_profile_ready();
        if (g_cancelled.load(std::memory_order_acquire)) { fail(Cancelled); return -5; }
#if SERAPH_GAME_API_REDIRECT
        if (redirect_enabled && !create_session_id(g_session_id)) { fail(ApiRedirectConfig); return -8; }
#endif
        {
            std::lock_guard<std::mutex> guard(g_config_mutex);
            g_config = std::move(local);
        }
        g_redirect_requested.store(redirect_enabled, std::memory_order_release);
        g_config_ready.store(true, std::memory_order_release);
#if SERAPH_SDK_ONLY
        if (!register_runtime_auxiliary_observer(preinit, runtime_ready, sdk_cancel)) { fail(Observer); return -6; }
        const auto gate = runtime_initialization_status();
        __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
            "sdk_phase=post_init_observer_scheduled worker=true initialization_completed=%s",
            gate.initialization_completed ? "true" : "false");
        // Registration only schedules the independent post-init worker.
        // Never wait for hook installation here: nativeSdkPublish may run
        // from the Unity prelaunch path, and waiting would keep splash
        // without a first frame and can turn into an input-dispatch ANR.
        __android_log_print(ANDROID_LOG_INFO, "SeraphSdk",
            "sdk_phase=preunity_armed sdk_transport_enabled=true game_redirect_requested=%s private_config_verified=true",
            redirect_enabled ? "true" : "false");
        return 0;
#else
        return -1;
#endif
    } catch (...) { fail(Unexpected); return -7; }
}
std::string url_observations_json() {
#if SERAPH_GAME_API_REDIRECT
    std::lock_guard<std::mutex> lock(g_url_observation_mutex);
    std::string text = "[";
    const auto used = g_url_observations_used.load(std::memory_order_relaxed);
    for (unsigned i = 0; i < used; ++i) {
        const auto& record = g_url_observations[i];
        if (i != 0) text += ',';
        text += std::string("{\"scheme\":\"") + api_observation::scheme_name(record.scheme) +
            "\",\"origin\":\"" + api_observation::origin_name(record.origin) +
            "\",\"path_kind\":\"" + api_observation::kind_name(record.kind) +
            "\",\"authority_fingerprint\":\"" + std::to_string(record.authority_fingerprint) +
            "\",\"path_fingerprint\":\"" + std::to_string(record.path_fingerprint) +
            "\",\"flags\":" + std::to_string(record.flags) +
            ",\"setter_observations\":" + std::to_string(record.setter_observations) +
            ",\"getter_observations\":" + std::to_string(record.getter_observations) + "}";
    }
    return text + "]";
#else
    return "[]";
#endif
}

std::string sdk_status_json() {
    const auto boolean = [](bool value) { return value ? "true" : "false"; };
    const bool redirect_requested = g_redirect_requested.load(std::memory_order_acquire);
    const bool redirect_hooks = g_redirect_hooks_installed.load(std::memory_order_acquire);
    const bool redirect_ready = g_redirect_ready.load(std::memory_order_acquire);
    const bool redirect_common_abi = g_key_abi_calls.load(std::memory_order_acquire) != 0 &&
        g_headers_abi_calls.load(std::memory_order_acquire) != 0;
    const bool redirect_send_abi = g_set_url_abi_calls.load(std::memory_order_acquire) != 0 &&
        g_send_abi_calls.load(std::memory_order_acquire) != 0;
    const bool redirect_get_url_abi = g_get_url_abi_calls.load(std::memory_order_acquire) != 0 &&
        g_redirect_get_url_readbacks.load(std::memory_order_acquire) != 0;
    const bool redirect_abi_verified = redirect_hooks && redirect_common_abi &&
        (g_get_url_fallback_active.load(std::memory_order_acquire)
            ? redirect_get_url_abi : redirect_send_abi) &&
        g_redirect_abi_mismatches.load(std::memory_order_acquire) == 0;
#if SERAPH_SDK_ONLY
    const bool installed_catalog_source_ready = g_installed_apk_root_ready.load(std::memory_order_acquire);
    const unsigned installed_catalog_source_error = g_installed_apk_root_error.load(std::memory_order_acquire);
    const unsigned installed_catalog_url_rewrites = g_installed_catalog_rewrites.load(std::memory_order_acquire);
#else
    const bool installed_catalog_source_ready = false;
    const unsigned installed_catalog_source_error = 0;
    const unsigned installed_catalog_url_rewrites = 0;
#endif
    return std::string("{\"compiled\":") + boolean(kCompiled) +
        ",\"sdk_mode_requested\":" + boolean(g_requested.load(std::memory_order_acquire)) +
        ",\"internet_permission_requested\":" + boolean(g_requested.load(std::memory_order_acquire)) +
        ",\"sdk_transport_enabled\":" + boolean(g_config_ready.load(std::memory_order_acquire) && !g_cancelled.load(std::memory_order_acquire)) +
        ",\"game_redirect_compiled\":" + boolean(kGameApiRedirectCompiled) +
        ",\"game_redirect_requested\":" + boolean(redirect_requested) +
        ",\"game_redirect_hooks_installed\":" + boolean(redirect_hooks) +
        ",\"game_redirect_ready\":" + boolean(redirect_ready && !g_cancelled.load(std::memory_order_acquire)) +
        ",\"game_redirect_fallback_get_url\":" + boolean(g_get_url_fallback_active.load(std::memory_order_acquire)) +
        ",\"game_redirect_abi_verified\":" + boolean(redirect_abi_verified) +
        ",\"redirect_abi_observed\":" + boolean(g_redirect_abi_observed.load(std::memory_order_acquire))
        + ",\"managed_game_hooks_installed\":" + boolean(redirect_hooks)
        + ",\"offline_redirect_observed\":" + boolean(g_redirect_rewrites.load(std::memory_order_acquire) != 0)
        + ",\"redirect_urls_seen\":" + std::to_string(g_redirect_urls_seen.load(std::memory_order_acquire))
        + ",\"redirect_rewrites\":" + std::to_string(g_redirect_rewrites.load(std::memory_order_acquire))
        + ",\"redirect_header_injections\":" + std::to_string(g_redirect_header_injections.load(std::memory_order_acquire))
        + ",\"server_public_key_replacements\":" + std::to_string(g_redirect_key_returns.load(std::memory_order_acquire))
        + ",\"redirect_abi_mismatches\":" + std::to_string(g_redirect_abi_mismatches.load(std::memory_order_acquire))
        + ",\"redirect_method_info_identity_mismatches\":" + std::to_string(g_redirect_method_info_mismatches.load(std::memory_order_acquire))
        + ",\"redirect_official_api_url_observations\":" + std::to_string(g_redirect_official_urls.load(std::memory_order_acquire))
        + ",\"redirect_file_url_observations\":" + std::to_string(g_redirect_file_urls.load(std::memory_order_acquire))
        + ",\"redirect_local_url_observations\":" + std::to_string(g_redirect_local_urls.load(std::memory_order_acquire))
        + ",\"redirect_other_http_url_observations\":" + std::to_string(g_redirect_other_http_urls.load(std::memory_order_acquire))
        + ",\"redirect_other_url_observations\":" + std::to_string(g_redirect_other_urls.load(std::memory_order_acquire))
        + ",\"redirect_string_allocation_failures\":" + std::to_string(g_redirect_string_allocation_failures.load(std::memory_order_acquire))
        + ",\"redirect_string_root_failures\":" + std::to_string(g_redirect_string_root_failures.load(std::memory_order_acquire))
        + ",\"redirect_get_url_calls\":" + std::to_string(g_redirect_get_url_calls.load(std::memory_order_acquire))
        + ",\"redirect_get_url_readbacks\":" + std::to_string(g_redirect_get_url_readbacks.load(std::memory_order_acquire))
        + ",\"redirect_get_url_abi_calls\":" + std::to_string(g_get_url_abi_calls.load(std::memory_order_acquire))
        + ",\"public_maintenance_url_matches\":" + std::to_string(g_public_maintenance_matches.load(std::memory_order_acquire))
        + ",\"public_maintenance_url_rewrites\":" + std::to_string(g_public_maintenance_rewrites.load(std::memory_order_acquire))
        + ",\"installed_catalog_metadata_ready\":" + boolean(!g_cancelled.load(std::memory_order_acquire) &&
            resource_installed_inputs_eligible() && !g_config.catalog_hash_uri.empty() && !g_config.catalog_binary_uri.empty())
        + ",\"installed_catalog_source_ready\":" + boolean(installed_catalog_source_ready)
        + ",\"installed_catalog_source_error\":" + std::to_string(installed_catalog_source_error)
        + ",\"installed_catalog_url_rewrites\":" + std::to_string(installed_catalog_url_rewrites)
        + ",\"catalog_hash_url_matches\":" + std::to_string(g_catalog_hash_matches.load(std::memory_order_acquire))
        + ",\"catalog_hash_url_rewrites\":" + std::to_string(g_catalog_hash_rewrites.load(std::memory_order_acquire))
        + ",\"catalog_binary_url_matches\":" + std::to_string(g_catalog_binary_matches.load(std::memory_order_acquire))
        + ",\"catalog_binary_url_rewrites\":" + std::to_string(g_catalog_binary_rewrites.load(std::memory_order_acquire))
        + ",\"catalog_target_rejections\":" + std::to_string(g_catalog_target_rejections.load(std::memory_order_acquire))
        + ",\"bundle_cache_enabled\":" + boolean(g_config.bundle_cache_enabled)
        + ",\"bundle_cache_url_matches\":" + std::to_string(g_bundle_cache_matches.load(std::memory_order_acquire))
        + ",\"bundle_cache_url_rewrites\":" + std::to_string(g_bundle_cache_rewrites.load(std::memory_order_acquire))
        + ",\"bundle_cache_url_rejections\":" + std::to_string(g_bundle_cache_rejections.load(std::memory_order_acquire))
        + ",\"supplemental_bundle_url_matches\":" + std::to_string(g_supplemental_bundle_matches.load(std::memory_order_acquire))
        + ",\"supplemental_bundle_url_rewrites\":" + std::to_string(g_supplemental_bundle_rewrites.load(std::memory_order_acquire))
        + ",\"supplemental_bundle_url_rejections\":" + std::to_string(g_supplemental_bundle_rejections.load(std::memory_order_acquire))
        + ",\"prologue_diagnostic_hooks_installed\":" + boolean(g_diagnostic_hooks_installed.load(std::memory_order_acquire))
        + ",\"prologue_diagnostic_error\":" + std::to_string(g_diagnostic_error.load(std::memory_order_acquire))
        + ",\"prologue_diagnostic_abi_mismatches\":" + std::to_string(g_diagnostic_abi_mismatches.load(std::memory_order_acquire))
        + ",\"prologue_diagnostic_rejected_calls\":" + std::to_string(g_diagnostic_rejected_calls.load(std::memory_order_acquire))
        + ",\"prologue_diagnostic_method_info_mismatches\":" + std::to_string(g_diagnostic_method_info_mismatches.load(std::memory_order_acquire))
        + ",\"prologue_dialog_error_calls\":" + std::to_string(g_dialog_error_calls.load(std::memory_order_acquire))
        + ",\"prologue_error_code_present\":" + boolean(g_dialog_error_code_present.load(std::memory_order_acquire))
        + ",\"prologue_error_code\":" + std::to_string(g_dialog_error_code.load(std::memory_order_acquire))
        + ",\"sdk_set_config_observed_calls\":" + std::to_string(g_sdk_set_config_calls.load(std::memory_order_acquire))
        + ",\"sdk_server_url_config_observed_calls\":" + std::to_string(g_sdk_server_url_config_calls.load(std::memory_order_acquire))
        + ",\"sdk_config_local_origin_observations\":" + std::to_string(g_sdk_config_local_origin.load(std::memory_order_acquire))
        + ",\"sdk_config_official_origin_observations\":" + std::to_string(g_sdk_config_official_origin.load(std::memory_order_acquire))
        + ",\"verify_observer_ready\":" + boolean(g_verify_observer_ready.load(std::memory_order_acquire))
        + ",\"verify_observer_installed\":" + boolean(g_verify_observer_installed.load(std::memory_order_acquire))
        + ",\"verify_observer_error\":" + std::to_string(g_verify_observer_error.load(std::memory_order_acquire))
        + ",\"state_observer_ready\":" + boolean(g_state_observer_ready.load(std::memory_order_acquire))
        + ",\"state_observer_installed\":" + boolean(g_state_observer_installed.load(std::memory_order_acquire))
        + ",\"state_observer_error\":" + std::to_string(g_state_observer_error.load(std::memory_order_acquire))
        + ",\"start_diagnostic_abi_mismatches\":" + std::to_string(g_start_diagnostic_abi_mismatches.load(std::memory_order_acquire))
        + ",\"start_diagnostic_rejected_calls\":" + std::to_string(g_start_diagnostic_rejected_calls.load(std::memory_order_acquire))
        + ",\"start_diagnostic_method_info_mismatches\":" + std::to_string(g_start_diagnostic_method_info_mismatches.load(std::memory_order_acquire))
        + ",\"signature_verify_calls\":" + std::to_string(g_signature_verify_calls.load(std::memory_order_acquire))
        + ",\"signature_verify_true_returns\":" + std::to_string(g_signature_verify_true_returns.load(std::memory_order_acquire))
        + ",\"signature_verify_false_returns\":" + std::to_string(g_signature_verify_false_returns.load(std::memory_order_acquire))
        + ",\"prologue_state_calls\":" + std::to_string(g_start_state_calls.load(std::memory_order_acquire))
        + ",\"prologue_state_value\":" + std::to_string(g_start_state_value.load(std::memory_order_acquire))
        + ",\"prologue_state_seen_mask\":" + std::to_string(g_start_state_seen_mask.load(std::memory_order_acquire))
        + ",\"prologue_state_invalid_returns\":" + std::to_string(g_start_state_invalid_returns.load(std::memory_order_acquire))
        + ",\"unity_type_reference_resolutions\":" + std::to_string(g_unity_type_reference_resolutions.load(std::memory_order_acquire))
        + ",\"unity_class_name_misses\":" + std::to_string(g_unity_class_name_misses.load(std::memory_order_acquire))
        + ",\"unity_type_reference_error\":" + std::to_string(g_unity_type_reference_error.load(std::memory_order_acquire))
        + ",\"request_index_resolutions\":" + std::to_string(g_request_index_resolutions.load(std::memory_order_acquire))
        + ",\"request_class_name_misses\":" + std::to_string(g_request_class_name_misses.load(std::memory_order_acquire))
        + ",\"request_type_reference_error\":" + std::to_string(g_request_type_reference_error.load(std::memory_order_acquire))
        + ",\"game_public_key_spki_prepared\":" + boolean(g_game_public_key_spki_prepared.load(std::memory_order_acquire))
        + ",\"moderation_ready\":" + boolean(g_moderation_ready.load(std::memory_order_acquire))
        + ",\"moderation_hook_installed\":" + boolean(g_moderation_hook_installed.load(std::memory_order_acquire))
        + ",\"moderation_error\":" + std::to_string(g_moderation_error.load(std::memory_order_acquire))
        + ",\"moderation_entries\":" + std::to_string(g_moderation_entries.load(std::memory_order_acquire))
        + ",\"moderation_original_calls\":" + std::to_string(g_moderation_original_calls.load(std::memory_order_acquire))
        + ",\"moderation_true_returns\":" + std::to_string(g_moderation_true_returns.load(std::memory_order_acquire))
        + ",\"moderation_false_returns\":" + std::to_string(g_moderation_false_returns.load(std::memory_order_acquire))
        + ",\"moderation_rejected_calls\":" + std::to_string(g_moderation_rejected_calls.load(std::memory_order_acquire))
        + ",\"moderation_abi_mismatches\":" + std::to_string(g_moderation_abi_mismatches.load(std::memory_order_acquire))
        + ",\"moderation_method_info_mismatches\":" + std::to_string(g_moderation_method_info_mismatches.load(std::memory_order_acquire))
        + ",\"url_observation_schema\":1,\"url_observations\":" + url_observations_json()
        + ",\"config_verified\":" + boolean(g_config_ready.load(std::memory_order_acquire)) +
        ",\"fixed_entry_protected\":" + boolean(g_hook_installed.load(std::memory_order_acquire)) +
        ",\"pristine_entry_verified\":" + boolean(g_pristine_entry_verified.load(std::memory_order_acquire)) +
        ",\"owned_prefix_diagnostics_verified\":" + boolean(g_owned_prefix_checked.load(std::memory_order_acquire)) +
        ",\"public_dispatcher_readback\":" + boolean(g_dispatcher_verified.load(std::memory_order_acquire)) +
        ",\"public_dictionary_readback\":" + boolean(g_dictionary_verified.load(std::memory_order_acquire)) +
        ",\"local_args_ready\":" + boolean(g_runtime_ready.load(std::memory_order_acquire)) +
        ",\"cancelled\":" + boolean(g_cancelled.load(std::memory_order_acquire)) +
        ",\"error\":" + std::to_string(g_error.load(std::memory_order_acquire)) +
        ",\"observed_entries\":" + std::to_string(g_entries.load(std::memory_order_acquire)) +
        ",\"original_calls\":" + std::to_string(g_original_calls.load(std::memory_order_acquire)) +
        ",\"original_true_returns\":" + std::to_string(g_true_returns.load(std::memory_order_acquire)) +
        ",\"original_false_returns\":" + std::to_string(g_false_returns.load(std::memory_order_acquire)) +
        ",\"rejected_calls\":" + std::to_string(g_rejected_calls.load(std::memory_order_acquire)) +
        ",\"framework_exception_flags\":" + std::to_string(g_exception_flags.load(std::memory_order_acquire)) +
        ",\"original_arguments_read\":false,\"game_login_verified\":false}";
}
} // namespace seraph
