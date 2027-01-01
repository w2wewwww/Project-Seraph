// Android ARM64 synthetic boundary executable. Includes actual production
// proxy/runtime-permit code but never loads game, uses a Java VM, reads private
// configuration, invokes SDK or starts network. All pointers are local public
// fixture sentinels. The genuine IL2CPP dispatcher is a separate device test.
#define SERAPH_SDK_ONLY 1
#define SERAPH_GAME_API_REDIRECT 1
#define SERAPH_INIT_GATE_ENABLED 0
#include "../src/sdk_gate.cpp"
#include "../runtime-gate/init_gate.cpp"
#include <future>
#include <cstdio>
#include <cstdlib>
#include <stdexcept>
#include "game_public_key_vectors.h"
namespace seraph {
bool fixture_installed_inputs_eligible = false;
bool fixture_bundle_uri_granted = false;
bool fixture_bundle_uri_supplemental = false;
bool resource_installed_inputs_eligible() { return fixture_installed_inputs_eligible; }
bool resource_bundle_profile_ready() { return fixture_installed_inputs_eligible; }
bool resource_verified_bundle_uri(std::string_view input, std::string& uri, bool* supplemental_entry) {
    uri.clear();
    if (supplemental_entry) *supplemental_entry = fixture_bundle_uri_supplemental;
    if (!fixture_installed_inputs_eligible || !fixture_bundle_uri_granted || bundle_cache::request_version(input).empty()) return false;
    uri = fixture_bundle_uri_supplemental
        ? "file:///storage/emulated/0/Android/data/com.heavenburnsred.seraph/files/SeraphResources/Android/6.13.0/00000000000000000000000000000002.bundle"
        : "file:///storage/emulated/0/Android/data/com.heavenburnsred.seraph/files/UnityCache/Shared/00000000000000000000000000000001/00000000000000000000000000000002/__data";
    return true;
}
bool resource_verified_catalog_uris(std::string& hash_uri, std::string& binary_uri) {
    hash_uri.clear(); binary_uri.clear(); return false;
}
}
namespace {
unsigned checks = 0;
void require(bool value);

void game_public_key_format_fixtures() {
    using namespace seraph::fixture::game_key;
    require(seraph::valid_pkcs1_public_key(kPkcs1Rsa2048));
    require(seraph::valid_pkcs1_public_key(kPkcs1Rsa4096));
    require(seraph::client_spki_public_key_string(kPkcs1Rsa2048) == kSpkiRsa2048);
    require(seraph::client_spki_public_key_string(kPkcs1Rsa4096) == kSpkiRsa4096);
    // Keep the profile format, minimum strength and exponent restrictions.
    for (const std::string& input : {std::string{}, std::string("not-base64"),
        std::string(kSpkiRsa2048), std::string(kPkcs1Rsa1024), std::string(kPkcs1Exponent3),
        std::string(kPkcs1Rsa2048) + "AAAA", std::string(kPkcs1Rsa2048).substr(4)}) {
        require(!seraph::valid_pkcs1_public_key(input));
        require(seraph::client_spki_public_key_string(input).empty());
    }
}
enum Test { True, False, Throw, Recursive, ShutdownRace, NestedKey };
Test test = True;
std::future<bool> shutdown_future;
void require(bool value) { ++checks; if (!value) throw std::logic_error("public SDK fixture boundary"); }
void* sentinel(std::uintptr_t value) { return reinterpret_cast<void*>(value); }
void* current_thread() { return sentinel(0x10); }
constexpr seraph::GcHandle kHandleBase = seraph::GcHandle{1} << 40;
constexpr std::array<std::uintptr_t, 5> kObjects{{0x1001, 0x1002, 0x1003, 0x3001, 0x3002}};
seraph::GcHandle last_freed = 0;
std::vector<unsigned> url_stages;
std::u16string current_url, replacement_url;
std::u16string diagnostic_key_text, diagnostic_value_text;
std::vector<void*> diagnostic_length_reads, diagnostic_char_reads;
unsigned diagnostic_original_calls = 0;
void* expected_diagnostic_instance = nullptr;
std::uint64_t expected_diagnostic_word = 0;
void* expected_diagnostic_error = nullptr;
void* expected_diagnostic_callback = nullptr;
const void* expected_diagnostic_method = nullptr;
std::int32_t expected_state_return = 0;
unsigned key_original_calls = 0;
seraph::GcHandle handle_new(void* object, bool pinned) {
    require(!pinned);
    for (std::size_t i = 0; i < kObjects.size(); ++i)
        if (object == sentinel(kObjects[i])) return kHandleBase + i + 1;
    return 0;
}
void* handle_target(seraph::GcHandle handle) {
    return handle > kHandleBase && handle <= kHandleBase + kObjects.size()
        ? sentinel(kObjects[handle - kHandleBase - 1]) : nullptr;
}
void handle_free(seraph::GcHandle handle) {
    require(handle_target(handle) != nullptr);
    last_freed = handle;
    url_stages.push_back(4);
}
bool original(void* instance, void* first, void* second, void* options, const void* method) {
    require(instance == sentinel(0x4001) && method == sentinel(0x5001));
    require(first == sentinel(0x1001) && second == sentinel(0x1002) && options == sentinel(0x1003));
    require(seraph::g_active_readers.load() == 0 && seraph::g_active_forwards.load() == 1);
    { std::unique_lock<std::shared_mutex> lock(seraph::g_lifecycle_mutex, std::try_to_lock); require(lock.owns_lock()); }
    if (test == Throw) throw std::logic_error("public original fixture exception");
    if (test == Recursive) {
        require(!seraph::initialize_proxy(instance, sentinel(1), sentinel(2), sentinel(3), method));
        return false;
    }
    if (test == ShutdownRace) {
        shutdown_future = std::async(std::launch::async, [] {
            seraph::g_reads_rejected.store(true);
            std::unique_lock<std::shared_mutex> lifecycle(seraph::g_lifecycle_mutex);
            return seraph::drain_runtime_forward_calls_for_shutdown(1000);
        });
        require(shutdown_future.wait_for(std::chrono::milliseconds(25)) == std::future_status::timeout);
    }
    return test != False;
}
void ready(Test selected) {
    test = selected;
    seraph::g_inside_sdk = false; seraph::g_cancelled.store(false); seraph::g_error.store(0);
    seraph::g_runtime_ready.store(true); seraph::g_reads_rejected.store(false);
    seraph::g_entries.store(0); seraph::g_original_calls.store(0); seraph::g_true_returns.store(0);
    seraph::g_false_returns.store(0); seraph::g_rejected_calls.store(0);
    seraph::g_status.initialization_completed = true; seraph::g_status.module_loaded = true;
    seraph::g_status.build_verified = true; seraph::g_status.module_base = 0x10000;
    seraph::g_status.init_hook_installed = true; seraph::g_status.utf16_hook_installed = true;
    seraph::g_status.shutdown_hook_installed = true; seraph::g_module_base.store(0x10000);
    seraph::g_api.thread_current = current_thread;
    seraph::g_api.handle_new = handle_new; seraph::g_api.handle_target = handle_target;
    seraph::g_api.handle_free = handle_free;
    seraph::g_key_handle = kHandleBase + 1; seraph::g_secret_handle = kHandleBase + 2;
    seraph::g_options_handle = kHandleBase + 3;
    seraph::g_runtime_module_base = 0x10000;
    __atomic_store_n(&seraph::g_original_initialize, reinterpret_cast<void*>(original), __ATOMIC_RELEASE);
}
bool call() { return seraph::initialize_proxy(sentinel(0x4001), sentinel(1), sentinel(2), sentinel(3), sentinel(0x5001)); }
void* fake_runtime(const void* method, void* instance, void** args, void** exception) {
    require(method == sentinel(0x6001) && instance == nullptr);
    require(args[0] == sentinel(0x7001) && args[1] == sentinel(0x7002));
    *exception = test == Throw ? sentinel(0x8001) : nullptr;
    return sentinel(0x9001);
}
void* object_class(void* object) {
    if (object == sentinel(0x2001)) return seraph::g_unity_class;
    if (object == sentinel(0x3001) || object == sentinel(0x3002) ||
        object == sentinel(0xc001) || object == sentinel(0xc002)) return seraph::g_string_class;
    if (object == sentinel(0x4003)) return seraph::g_async_operation_class;
    if (object == sentinel(0xa001)) return seraph::g_prologue_class;
    if (object == sentinel(0xb001)) return seraph::g_payment_class;
    if (object == sentinel(0xf001)) return seraph::g_signature_class;
    if (object == sentinel(0xf002)) return seraph::g_verify_provider_class;
    if (object == sentinel(0xf003)) return seraph::g_dictionary_class;
    if (object == sentinel(0xf004)) return seraph::g_verify_bytes_class;
    if (object == sentinel(0xf005)) return seraph::g_start_prologue_class;
    if (object == sentinel(0xf006)) return seraph::g_sequence_class;
    return nullptr;
}
std::int32_t string_length(void* object) {
    if (object == sentinel(0xc001) || object == sentinel(0xc002)) {
        diagnostic_length_reads.push_back(object);
        return static_cast<std::int32_t>((object == sentinel(0xc001)
            ? diagnostic_key_text : diagnostic_value_text).size());
    }
    require(object == sentinel(0x3001));
    return static_cast<std::int32_t>(current_url.size());
}
const char16_t* string_chars(void* object) {
    if (object == sentinel(0xc001) || object == sentinel(0xc002)) {
        diagnostic_char_reads.push_back(object);
        return (object == sentinel(0xc001) ? diagnostic_key_text : diagnostic_value_text).c_str();
    }
    require(object == sentinel(0x3001));
    return current_url.c_str();
}
void* string_new(const char* bytes, std::uint32_t length) {
    replacement_url.assign(bytes, bytes + length);
    return sentinel(0x3002);
}
void require_original_permit() {
    require(seraph::g_active_readers.load() == 0 && seraph::g_active_forwards.load() == 1);
}
void* get_url(void* request, const void* method) {
    require(request == sentinel(0x2001) && method == sentinel(0x6001));
    require_original_permit(); url_stages.push_back(1);
    return sentinel(0x3001);
}
void set_url(void* request, void* value, const void* method) {
    require(request == sentinel(0x2001) && value == sentinel(0x3002) && method == sentinel(0x6002));
    require_original_permit(); url_stages.push_back(2);
}
void* send_url(void* request, const void* method) {
    require(request == sentinel(0x2001) && method == sentinel(0x6004));
    require_original_permit(); url_stages.push_back(3);
    return sentinel(0x4003);
}
void ready_url(const char16_t* url) {
    ready(True);
    current_url = url; replacement_url.clear(); url_stages.clear(); last_freed = 0;
    seraph::g_redirect_ready.store(true); seraph::g_inside_api_redirect = false;
    seraph::g_unity_class = sentinel(0x2101); seraph::g_string_class = sentinel(0x3101);
    seraph::g_async_operation_class = sentinel(0x4101);
    seraph::g_get_url_method = sentinel(0x6001); seraph::g_internal_set_url_method = sentinel(0x6002);
    seraph::g_send_web_request_method = sentinel(0x6003);
    seraph::g_get_url_entry = reinterpret_cast<std::uintptr_t>(get_url);
    seraph::g_api.object_class = object_class; seraph::g_api.string_length = string_length;
    seraph::g_api.string_chars = string_chars; seraph::g_api.string_new_len = string_new;
    seraph::g_config.game_api_origin = seraph::api_redirect::kGameApiOrigin;
    seraph::g_config.origin = seraph::api_redirect::kBootstrapOrigin;
    seraph::g_config.catalog_hash_uri.clear();
    seraph::g_config.catalog_binary_uri.clear();
    seraph::fixture_installed_inputs_eligible = false;
    seraph::fixture_bundle_uri_granted = false;
    seraph::g_config.bundle_cache_enabled = false;
    for (auto& hook : seraph::g_api_hooks) {
        if (hook.method == &seraph::api_redirect_profile::kInternalSetUrl)
            hook.original = reinterpret_cast<void*>(set_url);
        if (hook.method == &seraph::api_redirect_profile::kSendWebRequest)
            hook.original = reinterpret_cast<void*>(send_url);
    }
}
void diagnostic_original_boundary() {
    ++diagnostic_original_calls;
    require_original_permit();
    { std::unique_lock<std::shared_mutex> lock(seraph::g_lifecycle_mutex, std::try_to_lock); require(lock.owns_lock()); }
    if (test == Throw) throw std::logic_error("public diagnostic original exception");
    if (test == ShutdownRace) {
        shutdown_future = std::async(std::launch::async, [] {
            seraph::g_reads_rejected.store(true);
            std::unique_lock<std::shared_mutex> lifecycle(seraph::g_lifecycle_mutex);
            return seraph::drain_runtime_forward_calls_for_shutdown(1000);
        });
        require(shutdown_future.wait_for(std::chrono::milliseconds(25)) == std::future_status::timeout);
    }
}
void dialog_original(void* instance, std::uint64_t word, void* error, void* callback, const void* method) {
    require(instance == expected_diagnostic_instance && word == expected_diagnostic_word &&
        error == expected_diagnostic_error && callback == expected_diagnostic_callback &&
        method == expected_diagnostic_method);
    diagnostic_original_boundary();
}
void config_original(void* instance, void* key, void* value, const void* method) {
    require(instance == expected_diagnostic_instance && key == sentinel(0xc001) &&
        value == sentinel(0xc002) && method == expected_diagnostic_method);
    diagnostic_original_boundary();
}
void ready_diagnostic(Test selected = True) {
    ready(selected);
    diagnostic_key_text = u"serverUrl";
    diagnostic_value_text = u"http://127.0.0.1:18767";
    diagnostic_length_reads.clear(); diagnostic_char_reads.clear(); diagnostic_original_calls = 0;
    expected_diagnostic_instance = sentinel(0xa001);
    expected_diagnostic_word = 0x0000000701234501ull;
    expected_diagnostic_error = sentinel(0xd001); expected_diagnostic_callback = sentinel(0xd002);
    expected_diagnostic_method = sentinel(0xe099);
    seraph::g_prologue_class = sentinel(0xa101); seraph::g_payment_class = sentinel(0xb101);
    seraph::g_string_class = sentinel(0x3101);
    seraph::g_dialog_error_method = sentinel(0xe001); seraph::g_sdk_set_config_method = sentinel(0xe002);
    seraph::g_api.object_class = object_class; seraph::g_api.string_length = string_length;
    seraph::g_api.string_chars = string_chars;
    seraph::g_diagnostic_ready.store(true); seraph::g_diagnostic_abi_mismatches.store(0);
    seraph::g_diagnostic_rejected_calls.store(0); seraph::g_diagnostic_method_info_mismatches.store(0);
    seraph::g_dialog_error_calls.store(0); seraph::g_dialog_error_code_present.store(false);
    seraph::g_dialog_error_code.store(0); seraph::g_sdk_set_config_calls.store(0);
    seraph::g_sdk_server_url_config_calls.store(0); seraph::g_sdk_config_local_origin.store(0);
    seraph::g_sdk_config_official_origin.store(0);
    __atomic_store_n(&seraph::g_diagnostic_hooks[0].original, reinterpret_cast<void*>(dialog_original), __ATOMIC_RELEASE);
    __atomic_store_n(&seraph::g_diagnostic_hooks[1].original, reinterpret_cast<void*>(config_original), __ATOMIC_RELEASE);
}
void call_dialog() {
    seraph::dialog_error_proxy(expected_diagnostic_instance, expected_diagnostic_word,
        expected_diagnostic_error, expected_diagnostic_callback, expected_diagnostic_method);
}
void call_config() {
    expected_diagnostic_instance = sentinel(0xb001);
    seraph::sdk_set_config_observer(expected_diagnostic_instance, sentinel(0xc001), sentinel(0xc002), expected_diagnostic_method);
}
void diagnostic_fixtures() {
    struct Case { std::uint64_t word; bool present; std::int32_t value; };
    const std::array<Case, 5> cases{{
        {0x0000000701234501ull, true, 7},
        {0x7fffffff9abcde01ull, true, INT32_MAX},
        {0x80000000fedcba01ull, true, INT32_MIN},
        {0xffffffffffffff01ull, true, -1},
        {0x89abcdef76543200ull, false, 0},
    }};
    for (const auto& item : cases) {
        ready_diagnostic(); expected_diagnostic_word = item.word;
        if (!item.present) { expected_diagnostic_error = nullptr; expected_diagnostic_callback = nullptr; }
        call_dialog();
        require(diagnostic_original_calls == 1 && seraph::g_dialog_error_calls.load() == 1);
        require(seraph::g_dialog_error_code_present.load() == item.present && seraph::g_dialog_error_code.load() == item.value);
        require(seraph::g_diagnostic_method_info_mismatches.load() == 1 && seraph::g_diagnostic_abi_mismatches.load() == 0);
        require(diagnostic_length_reads.empty() && diagnostic_char_reads.empty());
        require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0);
    }
    ready_diagnostic(); expected_diagnostic_method = seraph::g_dialog_error_method;
    call_dialog(); require(seraph::g_diagnostic_method_info_mismatches.load() == 0 && diagnostic_original_calls == 1);
    ready_diagnostic(); expected_diagnostic_word = 0x89abcdef76543202ull;
    call_dialog(); require(seraph::g_diagnostic_abi_mismatches.load() == 1 && seraph::g_dialog_error_calls.load() == 0 && diagnostic_original_calls == 1);
    ready_diagnostic(); expected_diagnostic_instance = sentinel(0xa999);
    call_dialog(); require(seraph::g_diagnostic_abi_mismatches.load() == 1 && seraph::g_dialog_error_calls.load() == 0 && diagnostic_original_calls == 1);
    ready_diagnostic(Throw); bool caught = false;
    try { call_dialog(); } catch (const std::logic_error&) { caught = true; }
    require(caught && diagnostic_original_calls == 1 && seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0);
    ready_diagnostic(); seraph::g_reads_rejected.store(true); call_dialog();
    require(diagnostic_original_calls == 0 && seraph::g_diagnostic_rejected_calls.load() == 1);
    ready_diagnostic(ShutdownRace); call_dialog();
    require(shutdown_future.get() && diagnostic_original_calls == 1 && seraph::g_active_forwards.load() == 0);
    call_dialog(); require(diagnostic_original_calls == 1 && seraph::g_diagnostic_rejected_calls.load() == 1);
    for (const auto* value : {u"http://127.0.0.1:18767", u"https://gl-payment.gree-apps.net", u"http://gl-payment.gree-apps.net", u"https://public-fixture.test"}) {
        ready_diagnostic(); diagnostic_value_text = value; call_config();
        const bool local = diagnostic_value_text == u"http://127.0.0.1:18767";
        const bool official = diagnostic_value_text == u"https://gl-payment.gree-apps.net" || diagnostic_value_text == u"http://gl-payment.gree-apps.net";
        require(diagnostic_original_calls == 1 && seraph::g_sdk_set_config_calls.load() == 1 && seraph::g_sdk_server_url_config_calls.load() == 1);
        require(seraph::g_sdk_config_local_origin.load() == static_cast<unsigned>(local) &&
            seraph::g_sdk_config_official_origin.load() == static_cast<unsigned>(official));
        require(seraph::g_diagnostic_method_info_mismatches.load() == 1 && seraph::g_diagnostic_abi_mismatches.load() == 0);
        require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0);
    }
    ready_diagnostic(); diagnostic_key_text = u"publicFlag"; diagnostic_value_text = u"opaque-public-fixture";
    call_config(); require(diagnostic_original_calls == 1 && seraph::g_sdk_server_url_config_calls.load() == 0);
    require(diagnostic_length_reads == std::vector<void*>({sentinel(0xc001)}) && diagnostic_char_reads.empty());
    ready_diagnostic(); diagnostic_key_text = u"publicKey"; call_config();
    require(diagnostic_original_calls == 1 && diagnostic_length_reads == std::vector<void*>({sentinel(0xc001)}) &&
        diagnostic_char_reads == std::vector<void*>({sentinel(0xc001)}));
    ready_diagnostic(); expected_diagnostic_method = seraph::g_sdk_set_config_method; call_config();
    require(seraph::g_diagnostic_method_info_mismatches.load() == 0 && diagnostic_original_calls == 1);
    ready_diagnostic(Throw); caught = false;
    try { call_config(); } catch (const std::logic_error&) { caught = true; }
    require(caught && diagnostic_original_calls == 1 && seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0);
    ready_diagnostic(); seraph::g_reads_rejected.store(true); call_config();
    require(diagnostic_original_calls == 0 && seraph::g_diagnostic_rejected_calls.load() == 1);
    ready_diagnostic(ShutdownRace); call_config();
    require(shutdown_future.get() && diagnostic_original_calls == 1 && seraph::g_active_forwards.load() == 0);
    call_config(); require(diagnostic_original_calls == 1 && seraph::g_diagnostic_rejected_calls.load() == 1);
}

bool verify_original(void* instance, void* headers, void* bytes, const void* method) {
    require(instance == expected_diagnostic_instance && headers == expected_diagnostic_error &&
        bytes == expected_diagnostic_callback && method == expected_diagnostic_method);
    diagnostic_original_boundary();
    if (test == NestedKey) {
        require(seraph::server_public_key_proxy(instance, seraph::g_server_public_key_method) == sentinel(0x3001));
        require(key_original_calls == 0 && seraph::g_redirect_key_returns.load() == 1);
        require(seraph::g_active_forwards.load() == 1 && seraph::g_active_readers.load() == 0 &&
            seraph::g_forward_depth == 1 && seraph::g_rejected_calls.load() == 0);
    }
    return test != False;
}
void* key_original(void* instance, const void* method) {
    require(instance == expected_diagnostic_instance && method == seraph::g_server_public_key_method);
    ++key_original_calls;
    require_original_permit();
    return sentinel(0x3001);
}
std::int32_t state_original(void* instance, const void* method) {
    require(instance == expected_diagnostic_instance && method == expected_diagnostic_method);
    diagnostic_original_boundary();
    return expected_state_return;
}
void ready_start_diagnostic(Test selected = True) {
    ready_diagnostic(selected);
    expected_diagnostic_instance = sentinel(0xf001);
    expected_diagnostic_error = sentinel(0xf003); expected_diagnostic_callback = sentinel(0xf004);
    expected_diagnostic_method = sentinel(0xfe99); expected_state_return = 12;
    seraph::g_signature_class = sentinel(0xf101); seraph::g_verify_provider_class = sentinel(0xf102);
    seraph::g_dictionary_class = sentinel(0xf103); seraph::g_verify_bytes_class = sentinel(0xf104);
    seraph::g_start_prologue_class = sentinel(0xf105); seraph::g_sequence_class = sentinel(0xf106);
    seraph::g_signature_verify_method = sentinel(0xfe01); seraph::g_start_state_method = sentinel(0xfe02);
    seraph::g_server_public_key_method = sentinel(0xfe03); seraph::g_game_public_key_handle = kHandleBase + 4;
    seraph::g_redirect_ready.store(true); seraph::g_redirect_key_returns.store(0); key_original_calls = 0;
    seraph::g_verify_observer_ready.store(true); seraph::g_state_observer_ready.store(true);
    seraph::g_start_diagnostic_abi_mismatches.store(0); seraph::g_start_diagnostic_rejected_calls.store(0);
    seraph::g_start_diagnostic_method_info_mismatches.store(0);
    seraph::g_signature_verify_calls.store(0); seraph::g_signature_verify_true_returns.store(0);
    seraph::g_signature_verify_false_returns.store(0); seraph::g_start_state_calls.store(0);
    seraph::g_start_state_value.store(-1); seraph::g_start_state_seen_mask.store(0);
    seraph::g_start_state_invalid_returns.store(0);
    __atomic_store_n(&seraph::g_start_diagnostic_hooks[0].original, reinterpret_cast<void*>(verify_original), __ATOMIC_RELEASE);
    __atomic_store_n(&seraph::g_start_diagnostic_hooks[1].original, reinterpret_cast<void*>(state_original), __ATOMIC_RELEASE);
    __atomic_store_n(&seraph::g_api_hooks[0].original, reinterpret_cast<void*>(key_original), __ATOMIC_RELEASE);
}
bool call_verify() {
    return seraph::signature_verify_observer(expected_diagnostic_instance, expected_diagnostic_error,
        expected_diagnostic_callback, expected_diagnostic_method);
}
std::int32_t call_state() {
    return seraph::prologue_state_observer(expected_diagnostic_instance, expected_diagnostic_method);
}
void start_diagnostic_fixtures() {
    for (const auto selected : {True, False}) {
        ready_start_diagnostic(selected);
        require(call_verify() == (selected == True));
        require(diagnostic_original_calls == 1 && seraph::g_signature_verify_calls.load() == 1);
        require(seraph::g_signature_verify_true_returns.load() == static_cast<unsigned>(selected == True) &&
            seraph::g_signature_verify_false_returns.load() == static_cast<unsigned>(selected == False));
        require(seraph::g_start_diagnostic_abi_mismatches.load() == 0 &&
            seraph::g_start_diagnostic_method_info_mismatches.load() == 1);
        require(diagnostic_length_reads.empty() && diagnostic_char_reads.empty());
        require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0);
    }
    ready_start_diagnostic(); expected_diagnostic_instance = sentinel(0xf002);
    expected_diagnostic_method = seraph::g_signature_verify_method;
    require(call_verify() && diagnostic_original_calls == 1 && seraph::g_start_diagnostic_method_info_mismatches.load() == 0);
    ready_start_diagnostic(False); expected_diagnostic_error = sentinel(0xffff);
    require(!call_verify() && diagnostic_original_calls == 1 && seraph::g_start_diagnostic_abi_mismatches.load() == 1);
    ready_start_diagnostic(False); expected_diagnostic_instance = nullptr;
    expected_diagnostic_error = nullptr; expected_diagnostic_callback = nullptr;
    require(!call_verify() && diagnostic_original_calls == 1 && seraph::g_signature_verify_calls.load() == 0);
    ready_start_diagnostic(); seraph::g_verify_observer_ready.store(false);
    require(call_verify() && diagnostic_original_calls == 1 && seraph::g_signature_verify_calls.load() == 0);
    ready_start_diagnostic(Throw); bool caught = false;
    try { (void)call_verify(); } catch (const std::logic_error&) { caught = true; }
    require(caught && diagnostic_original_calls == 1 && seraph::g_signature_verify_calls.load() == 1 &&
        seraph::g_signature_verify_true_returns.load() == 0 && seraph::g_signature_verify_false_returns.load() == 0);
    require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0);
    ready_start_diagnostic(); seraph::g_reads_rejected.store(true);
    require(!call_verify() && diagnostic_original_calls == 0 && seraph::g_start_diagnostic_rejected_calls.load() == 1);
    ready_start_diagnostic(ShutdownRace); require(call_verify());
    require(shutdown_future.get() && diagnostic_original_calls == 1 && seraph::g_active_forwards.load() == 0);
    require(!call_verify() && diagnostic_original_calls == 1 && seraph::g_start_diagnostic_rejected_calls.load() == 1);
    ready_start_diagnostic(NestedKey);
    require(call_verify() && seraph::g_signature_verify_true_returns.load() == 1 &&
        seraph::g_signature_verify_false_returns.load() == 0);
    require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0 && seraph::g_forward_depth == 0);
    ready_start_diagnostic();
    require(seraph::server_public_key_proxy(expected_diagnostic_instance, seraph::g_server_public_key_method) == sentinel(0x3001));
    require(key_original_calls == 0 && seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0);
    ready_start_diagnostic(); seraph::g_game_public_key_handle = 0;
    require(seraph::server_public_key_proxy(expected_diagnostic_instance, seraph::g_server_public_key_method) == sentinel(0x3001));
    require(key_original_calls == 1 && seraph::g_redirect_key_returns.load() == 0 &&
        seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0);
    ready_start_diagnostic(); seraph::g_reads_rejected.store(true);
    require(seraph::server_public_key_proxy(expected_diagnostic_instance, seraph::g_server_public_key_method) == nullptr);
    require(key_original_calls == 0 && seraph::g_rejected_calls.load() == 1 && seraph::g_redirect_key_returns.load() == 0);
    for (const std::int32_t value : {0, 12, 15, 17, 24, -1, 25, INT32_MIN, INT32_MAX}) {
        ready_start_diagnostic(); expected_diagnostic_instance = sentinel(0xf005); expected_state_return = value;
        require(call_state() == value && diagnostic_original_calls == 1 && seraph::g_start_state_calls.load() == 1);
        require(seraph::g_start_state_value.load() == value && seraph::g_start_diagnostic_abi_mismatches.load() == 0);
        const bool valid = value >= 0 && value < 25;
        require(seraph::g_start_state_seen_mask.load() == (valid ? std::uint32_t{1} << value : 0) &&
            seraph::g_start_state_invalid_returns.load() == static_cast<unsigned>(!valid));
        require(diagnostic_length_reads.empty() && diagnostic_char_reads.empty());
        require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0);
    }
    ready_start_diagnostic(); expected_diagnostic_instance = sentinel(0xf006);
    expected_diagnostic_method = seraph::g_start_state_method;
    require(call_state() == 12 && diagnostic_original_calls == 1 && seraph::g_start_diagnostic_method_info_mismatches.load() == 0);
    ready_start_diagnostic(); expected_diagnostic_instance = sentinel(0xffff);
    require(call_state() == 12 && diagnostic_original_calls == 1 && seraph::g_start_diagnostic_abi_mismatches.load() == 1);
    ready_start_diagnostic(); seraph::g_state_observer_ready.store(false);
    require(call_state() == 12 && diagnostic_original_calls == 1 && seraph::g_start_state_calls.load() == 0);
    ready_start_diagnostic(Throw); expected_diagnostic_instance = sentinel(0xf005); caught = false;
    try { (void)call_state(); } catch (const std::logic_error&) { caught = true; }
    require(caught && diagnostic_original_calls == 1 && seraph::g_start_state_calls.load() == 1 && seraph::g_start_state_seen_mask.load() == 0);
    require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0);
    ready_start_diagnostic(); expected_diagnostic_instance = sentinel(0xf005); seraph::g_reads_rejected.store(true);
    require(call_state() == 0 && diagnostic_original_calls == 0 && seraph::g_start_diagnostic_rejected_calls.load() == 1);
    ready_start_diagnostic(ShutdownRace); expected_diagnostic_instance = sentinel(0xf005);
    require(call_state() == 12);
    require(shutdown_future.get() && diagnostic_original_calls == 1 && seraph::g_active_forwards.load() == 0);
    require(call_state() == 0 && diagnostic_original_calls == 1 && seraph::g_start_diagnostic_rejected_calls.load() == 1);
}

enum class TypeReferenceCase {
    NamedMissing, NamedPresent, OwnerMissing, OwnerImageWrong, TokenWrong,
    FlagsWrong, ImplWrong, ParameterWrong, Duplicate, TypeImageWrong,
    TypeGeneric, TypeNameWrong, NamedDisagrees
};
TypeReferenceCase reference_case = TypeReferenceCase::NamedMissing;
void* reference_class_name(void* image, const char* space, const char* name) {
    if (image == sentinel(0x110001)) {
        require(std::strcmp(space, "Lily") == 0 && std::strcmp(name, "Prologue") == 0);
        return reference_case == TypeReferenceCase::OwnerMissing ? nullptr : sentinel(0x110003);
    }
    require(image == sentinel(0x110002) && std::strcmp(space, "UnityEngine.Networking") == 0 &&
        std::strcmp(name, "UnityWebRequest") == 0);
    return reference_case == TypeReferenceCase::NamedPresent ? sentinel(0x110004)
        : reference_case == TypeReferenceCase::NamedDisagrees ? sentinel(0x110099) : nullptr;
}
void* reference_class_image(void* klass) {
    if (klass == sentinel(0x110003)) return reference_case == TypeReferenceCase::OwnerImageWrong ? sentinel(0x110099) : sentinel(0x110001);
    require(klass == sentinel(0x110004));
    return reference_case == TypeReferenceCase::TypeImageWrong ? sentinel(0x110099) : sentinel(0x110002);
}
bool reference_generic(void* klass) { return klass == sentinel(0x110004) && reference_case == TypeReferenceCase::TypeGeneric; }
bool reference_inflated(void*) { return false; }
const void* reference_class_type(void* klass) {
    require(klass == sentinel(0x110004));
    return reference_case == TypeReferenceCase::TypeNameWrong ? sentinel(0x110007) : sentinel(0x110006);
}
void* reference_from_type(const void* type) {
    require(type == sentinel(0x110006));
    return sentinel(0x110004);
}
void* reference_methods(void* klass, void** iterator) {
    require(klass == sentinel(0x110003));
    const auto index = reinterpret_cast<std::uintptr_t>(*iterator);
    *iterator = sentinel(index + 1);
    return index == 0 ? sentinel(0x110005) : index == 1 && reference_case == TypeReferenceCase::Duplicate ? sentinel(0x110008) : nullptr;
}
const char* reference_method_name(const void*) { return "WebRequestOverride"; }
void* reference_method_class(const void*) { return sentinel(0x110003); }
std::uint32_t reference_method_token(const void*) { return reference_case == TypeReferenceCase::TokenWrong ? 0x60083eeu : seraph::api_redirect_profile::kUnityTypeReference.token; }
std::uint32_t reference_method_count(const void*) { return 1; }
const void* reference_method_param(const void*, std::uint32_t index) {
    require(index == 0);
    return reference_case == TypeReferenceCase::ParameterWrong ? sentinel(0x110007) : sentinel(0x110006);
}
const void* reference_method_return(const void*) { return sentinel(0x110009); }
std::uint32_t reference_method_flags(const void*, std::uint32_t* impl) {
    *impl = reference_case == TypeReferenceCase::ImplWrong ? 1 : 0;
    return reference_case == TypeReferenceCase::FlagsWrong ? 0xd6u : seraph::api_redirect_profile::kUnityTypeReference.flags;
}
bool reference_method_generic(const void*) { return false; }
char* reference_type_name(const void* type) {
    const char* name = type == sentinel(0x110006) ? "UnityEngine.Networking.UnityWebRequest"
        : type == sentinel(0x110009) ? "System.Void" : "System.String";
    const auto length = std::strlen(name) + 1;
    auto* result = static_cast<char*>(std::malloc(length));
    require(result != nullptr);
    std::memcpy(result, name, length);
    return result;
}
void type_reference_fixtures() {
    struct Case { TypeReferenceCase value; unsigned error; };
    const std::array<Case, 13> cases{{
        {TypeReferenceCase::NamedMissing, 0}, {TypeReferenceCase::NamedPresent, 0},
        {TypeReferenceCase::OwnerMissing, 1}, {TypeReferenceCase::OwnerImageWrong, 1},
        {TypeReferenceCase::TokenWrong, 2}, {TypeReferenceCase::FlagsWrong, 2},
        {TypeReferenceCase::ImplWrong, 2}, {TypeReferenceCase::ParameterWrong, 2},
        {TypeReferenceCase::Duplicate, 2}, {TypeReferenceCase::TypeImageWrong, 3},
        {TypeReferenceCase::TypeGeneric, 3}, {TypeReferenceCase::TypeNameWrong, 3},
        {TypeReferenceCase::NamedDisagrees, 4}
    }};
    for (const auto& item : cases) {
        ready(True); reference_case = item.value;
        seraph::g_unity_type_reference_error.store(0); seraph::g_unity_type_reference_resolutions.store(0);
        seraph::g_unity_class_name_misses.store(0);
        seraph::g_api.class_from_name = reference_class_name; seraph::g_api.class_from_type = reference_from_type;
        seraph::g_api.class_image = reference_class_image; seraph::g_api.class_type = reference_class_type;
        seraph::g_api.class_generic = reference_generic; seraph::g_api.class_inflated = reference_inflated;
        seraph::g_api.class_methods = reference_methods; seraph::g_api.method_name = reference_method_name;
        seraph::g_api.method_class = reference_method_class; seraph::g_api.method_token = reference_method_token;
        seraph::g_api.method_count = reference_method_count; seraph::g_api.method_param = reference_method_param;
        seraph::g_api.method_return = reference_method_return; seraph::g_api.method_flags = reference_method_flags;
        seraph::g_api.method_generic = reference_method_generic; seraph::g_api.method_inflated = reference_method_generic;
        seraph::g_api.type_name = reference_type_name; seraph::g_api.free_memory = std::free;
        {
            auto lease = seraph::try_acquire_runtime_read_lease(0x10000);
            require(static_cast<bool>(lease));
            require(seraph::resolve_request_unity_class(sentinel(0x110001), sentinel(0x110002)) ==
                (item.error == 0 ? sentinel(0x110004) : nullptr));
            require(seraph::g_unity_type_reference_error.load() == item.error &&
                seraph::g_unity_type_reference_resolutions.load() == static_cast<unsigned>(item.error == 0));
            require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 1);
        }
        require(seraph::g_active_readers.load() == 0);
    }
}

void* moderation_object_class(void* object) {
    if (object == sentinel(0x1001) || object == sentinel(0x1002)) return sentinel(0x9101);
    if (object == sentinel(0x1003)) return sentinel(0x9102);
    require(false); // Original SDK arguments must never be inspected.
    return nullptr;
}
bool moderation_original(void* key, void* secret, void* options, const void* method) {
    require(key == sentinel(0x1001) && secret == sentinel(0x1002) && options == sentinel(0x1003));
    require(method == sentinel(0x9005));
    require(seraph::g_active_readers.load() == 0 && seraph::g_active_forwards.load() == 1 && seraph::g_forward_depth == 1);
    { std::unique_lock<std::shared_mutex> lock(seraph::g_lifecycle_mutex, std::try_to_lock); require(lock.owns_lock()); }
    if (test == Throw) throw std::logic_error("public moderation fixture exception");
    if (test == Recursive) {
        require(!seraph::moderation_initialize_proxy(sentinel(1), sentinel(2), sentinel(3), method));
        return false;
    }
    if (test == ShutdownRace) {
        shutdown_future = std::async(std::launch::async, [] {
            seraph::g_reads_rejected.store(true);
            std::unique_lock<std::shared_mutex> lifecycle(seraph::g_lifecycle_mutex);
            return seraph::drain_runtime_forward_calls_for_shutdown(1000);
        });
        require(shutdown_future.wait_for(std::chrono::milliseconds(25)) == std::future_status::timeout);
    }
    return test != False;
}
void ready_moderation(Test value = True) {
    ready(value);
    seraph::g_moderation_ready.store(true); seraph::g_moderation_hook_installed.store(true);
    seraph::g_moderation_error.store(0); seraph::g_moderation_entries.store(0);
    seraph::g_moderation_original_calls.store(0); seraph::g_moderation_true_returns.store(0);
    seraph::g_moderation_false_returns.store(0); seraph::g_moderation_rejected_calls.store(0);
    seraph::g_moderation_abi_mismatches.store(0); seraph::g_moderation_method_info_mismatches.store(0);
    seraph::g_string_class = sentinel(0x9101); seraph::g_dictionary_class = sentinel(0x9102);
    seraph::g_api.object_class = moderation_object_class;
    seraph::g_moderation_initialize_method = sentinel(0x9004);
    seraph::g_moderation_hook.stub = nullptr;
    __atomic_store_n(&seraph::g_moderation_hook.original, reinterpret_cast<void*>(moderation_original), __ATOMIC_RELEASE);
}
bool call_moderation() {
    return seraph::moderation_initialize_proxy(sentinel(1), sentinel(2), sentinel(3), sentinel(0x9005));
}
void moderation_fixtures() {
    for (const auto value : {True, False}) {
        ready_moderation(value);
        require(call_moderation() == (value == True));
        require(seraph::g_moderation_original_calls.load() == 1 && seraph::g_moderation_entries.load() == 1);
        require(seraph::g_moderation_true_returns.load() == unsigned(value == True) &&
            seraph::g_moderation_false_returns.load() == unsigned(value == False));
        require(seraph::g_moderation_method_info_mismatches.load() == 1 && seraph::g_moderation_abi_mismatches.load() == 0);
        require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0 && !seraph::g_inside_sdk);
    }
    ready_moderation(Throw); bool caught = false;
    try { (void)call_moderation(); } catch (const std::logic_error&) { caught = true; }
    require(caught && seraph::g_moderation_original_calls.load() == 1 && seraph::g_moderation_true_returns.load() == 0 && seraph::g_moderation_false_returns.load() == 0);
    require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0 && !seraph::g_inside_sdk);
    ready_moderation(Recursive);
    require(!call_moderation() && seraph::g_moderation_original_calls.load() == 1 && seraph::g_moderation_entries.load() == 2);
    require(seraph::g_moderation_rejected_calls.load() == 1 && seraph::g_error.load() == seraph::Recursion);
    require(seraph::g_active_forwards.load() == 0 && !seraph::g_inside_sdk);
    ready_moderation(ShutdownRace);
    require(call_moderation() && shutdown_future.get());
    require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0 && !seraph::g_inside_sdk);
    for (unsigned boundary = 0; boundary < 8; ++boundary) {
        ready_moderation();
        if (boundary == 0) seraph::g_runtime_ready.store(false);
        if (boundary == 1) seraph::g_moderation_ready.store(false);
        if (boundary == 2) seraph::g_moderation_hook_installed.store(false);
        if (boundary == 3) seraph::g_cancelled.store(true);
        if (boundary == 4) seraph::g_reads_rejected.store(true);
        if (boundary == 5) __atomic_store_n(&seraph::g_moderation_hook.original, static_cast<void*>(nullptr), __ATOMIC_RELEASE);
        if (boundary == 6) seraph::g_secret_handle = 0;
        if (boundary == 7) seraph::g_dictionary_class = sentinel(0x9101);
        require(!call_moderation() && seraph::g_moderation_original_calls.load() == 0);
        require(seraph::g_moderation_rejected_calls.load() == 1 && seraph::g_cancelled.load());
        require(seraph::g_moderation_abi_mismatches.load() == unsigned(boundary == 7));
        require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0 && !seraph::g_inside_sdk);
    }
    ready_moderation();
    dl_phdr_info invalid{};
    invalid.dlpi_addr = 0x20000;
    require(seraph::install_moderation_for_module(&invalid, sizeof(invalid), nullptr) == 0 && !seraph::g_cancelled.load());
    invalid.dlpi_addr = 0x10000;
    require(seraph::install_moderation_for_module(&invalid, sizeof(invalid), nullptr) == 1);
    require(seraph::g_moderation_error.load() == 2 && seraph::g_error.load() == seraph::ModerationEntry &&
        !seraph::g_moderation_hook_installed.load() && seraph::g_moderation_original_calls.load() == 0);
}
}
int main() {
    try {
        game_public_key_format_fixtures();
        require(seraph::sdk_publish(nullptr, nullptr, nullptr, false, false, false, false, nullptr, nullptr, nullptr, nullptr) == 0);
        require(!seraph::g_requested.load());
        ready(True); seraph::g_handles_used = 0;
        const auto rooted = seraph::root_object(sentinel(0x1001));
        require(rooted == kHandleBase + 1 && seraph::g_handles[0] == rooted);
        require(seraph::g_api.handle_target(seraph::g_handles[0]) == sentinel(0x1001));
        seraph::TemporaryStringRoot temporary;
        temporary.handle = rooted; temporary.release();
        require(temporary.handle == 0 && last_freed == rooted);
        ready(True); require(call()); require(seraph::g_original_calls.load() == 1 && seraph::g_true_returns.load() == 1);
        require(seraph::g_active_forwards.load() == 0 && !seraph::g_inside_sdk);
        ready(False); require(!call()); require(seraph::g_original_calls.load() == 1 && seraph::g_false_returns.load() == 1);
        ready(Throw); bool caught = false;
        try { (void)call(); } catch (const std::logic_error&) { caught = true; }
        require(caught && seraph::g_original_calls.load() == 1 && seraph::g_true_returns.load() == 0 && seraph::g_false_returns.load() == 0);
        require(seraph::g_active_forwards.load() == 0 && !seraph::g_inside_sdk);
        ready(Recursive); require(!call()); require(seraph::g_original_calls.load() == 1 && seraph::g_entries.load() == 2);
        require(seraph::g_rejected_calls.load() == 1 && seraph::g_active_forwards.load() == 0);
        ready(True); seraph::g_runtime_ready.store(false); require(!call()); require(seraph::g_original_calls.load() == 0);
        ready(True); seraph::sdk_cancel(); require(!call()); require(seraph::g_original_calls.load() == 0);
        ready(True); seraph::g_reads_rejected.store(true); require(!call()); require(seraph::g_original_calls.load() == 0);
        ready(ShutdownRace); require(call()); require(shutdown_future.get()); require(seraph::g_active_forwards.load() == 0);
        ready(True); seraph::g_api.runtime_invoke = fake_runtime;
        void* args[2]{sentinel(0x7001), sentinel(0x7002)}; bool ok = true;
        require(seraph::invoke_public(sentinel(0x6001), nullptr, args, ok) == sentinel(0x9001) && ok);
        test = Throw; ok = true;
        const auto exceptions = seraph::g_exception_flags.load();
        require(seraph::invoke_public(sentinel(0x6001), nullptr, args, ok) == sentinel(0x9001) && !ok);
        require(seraph::g_exception_flags.load() == exceptions + 1);
        ready_url(u"file:///public-fixture/bundle");
        require(seraph::send_web_request_proxy(sentinel(0x2001), sentinel(0x6004)) == sentinel(0x4003));
        require(url_stages == std::vector<unsigned>({1, 3, 4}));
        require(replacement_url.empty() && last_freed == kHandleBase + 4);
        require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0);
        ready_url(u"https://api-ap.heaven-burns-red.wfs.games/api/user/pull?fixture=public%2Fvalue");
        require(seraph::send_web_request_proxy(sentinel(0x2001), sentinel(0x6004)) == sentinel(0x4003));
        require(url_stages == std::vector<unsigned>({1, 2, 3, 4, 4}));
        require(replacement_url == u"http://127.0.0.1:18443/api/user/pull?fixture=public%2Fvalue");
        require(last_freed == kHandleBase + 4 && seraph::g_active_forwards.load() == 0);
        require(seraph::g_active_readers.load() == 0 && seraph::g_rejected_calls.load() == 0);
        const auto official_before = seraph::g_redirect_rewrites.load();
        const auto maintenance_before = seraph::g_public_maintenance_rewrites.load();
        ready_url(u"https://heaven-burns-red-assets.akamaized.net/prod/maintenance/seq2pxbps5tx9zrx9s59ewe7356izj6g6rnpj7t9?t=public");
        require(seraph::send_web_request_proxy(sentinel(0x2001), sentinel(0x6004)) == sentinel(0x4003));
        require(replacement_url == u"http://127.0.0.1:18767/api/android/bootstrap/maintenance?t=public");
        require(seraph::g_redirect_rewrites.load() == official_before &&
            seraph::g_public_maintenance_rewrites.load() == maintenance_before + 1);
        require(url_stages == std::vector<unsigned>({1, 2, 3, 4, 4}) && seraph::g_rejected_calls.load() == 0);
        const auto catalog_api_before = seraph::g_redirect_rewrites.load();
        const auto catalog_maintenance_before = seraph::g_public_maintenance_rewrites.load();
        const auto hash_before = seraph::g_catalog_hash_rewrites.load();
        ready_url(u"https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.0/Android/catalog_ac88a6545d2eddd59f2bab758b4f9f6c15f99903.hash?t=public");
        seraph::fixture_installed_inputs_eligible = true;
        require(seraph::catalog_resource::apk_uri(
            "/data/app/public/assetpack.apk!/assets/assetpack/aa/catalog.hash", seraph::catalog_resource::Kind::Hash,
            seraph::g_config.catalog_hash_uri));
        require(seraph::send_web_request_proxy(sentinel(0x2001), sentinel(0x6004)) == sentinel(0x4003));
        require(replacement_url == u"jar:file:///data/app/public/assetpack.apk!/assets/assetpack/aa/catalog.hash");
        require(url_stages == std::vector<unsigned>({1, 2, 3, 4, 4}));
        require(seraph::g_catalog_hash_rewrites.load() == hash_before + 1 &&
            seraph::g_redirect_rewrites.load() == catalog_api_before &&
            seraph::g_public_maintenance_rewrites.load() == catalog_maintenance_before);
        require(seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0 &&
            seraph::g_rejected_calls.load() == 0 && last_freed == kHandleBase + 4);
        const auto binary_before = seraph::g_catalog_binary_rewrites.load();
        ready_url(u"https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.0/Android/catalog_ac88a6545d2eddd59f2bab758b4f9f6c15f99903.bin");
        seraph::fixture_installed_inputs_eligible = true;
        require(seraph::catalog_resource::apk_uri(
            "/data/app/public/assetpack.apk!/assets/assetpack/aa/catalog.bin", seraph::catalog_resource::Kind::Binary,
            seraph::g_config.catalog_binary_uri));
        require(seraph::send_web_request_proxy(sentinel(0x2001), sentinel(0x6004)) == sentinel(0x4003));
        require(replacement_url == u"jar:file:///data/app/public/assetpack.apk!/assets/assetpack/aa/catalog.bin" &&
            seraph::g_catalog_binary_rewrites.load() == binary_before + 1);
        require(url_stages == std::vector<unsigned>({1, 2, 3, 4, 4}) && seraph::g_active_forwards.load() == 0 &&
            seraph::g_active_readers.load() == 0 && seraph::g_rejected_calls.load() == 0);
        for (const auto boundary : {0, 1, 2, 3}) {
            ready_url(u"https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.0/Android/catalog_ac88a6545d2eddd59f2bab758b4f9f6c15f99903.hash");
            const auto rejected_before = seraph::g_catalog_target_rejections.load();
            seraph::fixture_installed_inputs_eligible = boundary != 3;
            if (boundary == 3) require(seraph::catalog_resource::apk_uri(
                "/data/app/public/assetpack.apk!/assets/assetpack/aa/catalog.hash", seraph::catalog_resource::Kind::Hash,
                seraph::g_config.catalog_hash_uri));
            if (boundary == 1) seraph::g_redirect_ready.store(false);
            if (boundary == 2) seraph::g_cancelled.store(true);
            require(seraph::send_web_request_proxy(sentinel(0x2001), sentinel(0x6004)) == sentinel(0x4003));
            require(replacement_url.empty() && seraph::g_catalog_hash_rewrites.load() == hash_before + 1);
            require(url_stages == (boundary == 0 || boundary == 3 ? std::vector<unsigned>({1, 3, 4}) : std::vector<unsigned>({3})));
            require(seraph::g_catalog_target_rejections.load() == rejected_before + unsigned(boundary == 0 || boundary == 3) &&
                seraph::g_active_forwards.load() == 0 && seraph::g_active_readers.load() == 0);
        }
        const auto bundle_rewrites_before = seraph::g_bundle_cache_rewrites.load();
        ready_url(u"https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.0/Android/00000000000000000000000000000002.bundle?t=public");
        seraph::fixture_installed_inputs_eligible = true;
        seraph::fixture_bundle_uri_granted = true;
        seraph::g_config.bundle_cache_enabled = true;
        require(seraph::send_web_request_proxy(sentinel(0x2001), sentinel(0x6004)) == sentinel(0x4003));
        require(replacement_url == u"file:///storage/emulated/0/Android/data/com.heavenburnsred.seraph/files/UnityCache/Shared/00000000000000000000000000000001/00000000000000000000000000000002/__data");
        require(seraph::g_bundle_cache_rewrites.load() == bundle_rewrites_before + 1 &&
            seraph::g_redirect_rewrites.load() == catalog_api_before);
        require(url_stages == std::vector<unsigned>({1, 2, 3, 4, 4}) && seraph::g_active_forwards.load() == 0 && seraph::g_rejected_calls.load() == 0);
        const auto supplemental_before = seraph::g_supplemental_bundle_rewrites.load();
        ready_url(u"https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.0/Android/00000000000000000000000000000002.bundle");
        seraph::fixture_installed_inputs_eligible = true;
        seraph::fixture_bundle_uri_granted = true;
        seraph::fixture_bundle_uri_supplemental = true;
        seraph::g_config.bundle_cache_enabled = true;
        require(seraph::send_web_request_proxy(sentinel(0x2001), sentinel(0x6004)) == sentinel(0x4003));
        require(replacement_url == u"file:///storage/emulated/0/Android/data/com.heavenburnsred.seraph/files/SeraphResources/Android/6.13.0/00000000000000000000000000000002.bundle");
        require(seraph::g_bundle_cache_rewrites.load() == bundle_rewrites_before + 2 &&
            seraph::g_supplemental_bundle_rewrites.load() == supplemental_before + 1);
        require(url_stages == std::vector<unsigned>({1, 2, 3, 4, 4}) && seraph::g_active_forwards.load() == 0 && seraph::g_rejected_calls.load() == 0);
        for (const auto boundary : {0, 1, 2}) {
            ready_url(u"https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.0/Android/00000000000000000000000000000002.bundle");
            seraph::g_config.bundle_cache_enabled = boundary != 0;
            seraph::fixture_installed_inputs_eligible = boundary != 1;
            seraph::fixture_bundle_uri_granted = false;
            const auto rejected_before = seraph::g_bundle_cache_rejections.load();
            const auto supplemental_rejected_before = seraph::g_supplemental_bundle_rejections.load();
            require(seraph::send_web_request_proxy(sentinel(0x2001), sentinel(0x6004)) == sentinel(0x4003));
            require(replacement_url.empty() && seraph::g_bundle_cache_rewrites.load() == bundle_rewrites_before + 2);
            require(seraph::g_bundle_cache_rejections.load() == rejected_before + unsigned(boundary != 0));
            require(seraph::g_supplemental_bundle_rejections.load() == supplemental_rejected_before + unsigned(boundary != 0));
            require(url_stages == std::vector<unsigned>({1, 3, 4}) && seraph::g_active_forwards.load() == 0 && seraph::g_rejected_calls.load() == 0);
        }
        // Official CDN mode must preserve Unity's original catalog and bundle
        // URLs.  The API and maintenance routes remain locally redirected,
        // while resource ownership stays with the game's Addressables client.
        ready_url(u"https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.0/Android/catalog_ac88a6545d2eddd59f2bab758b4f9f6c15f99903.hash");
        seraph::g_config.official_cdn_enabled = true;
        seraph::fixture_installed_inputs_eligible = true;
        seraph::g_config.bundle_cache_enabled = true;
        const auto online_catalog_rewrites = seraph::g_catalog_hash_rewrites.load();
        require(seraph::send_web_request_proxy(sentinel(0x2001), sentinel(0x6004)) == sentinel(0x4003));
        require(replacement_url.empty() && seraph::g_catalog_hash_rewrites.load() == online_catalog_rewrites);
        require(url_stages == std::vector<unsigned>({1, 3, 4}) && seraph::g_active_forwards.load() == 0 &&
            seraph::g_rejected_calls.load() == 0);
        ready_url(u"https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.0/Android/00000000000000000000000000000002.bundle");
        seraph::g_config.official_cdn_enabled = true;
        seraph::fixture_installed_inputs_eligible = true;
        seraph::fixture_bundle_uri_granted = true;
        seraph::g_config.bundle_cache_enabled = true;
        const auto online_bundle_rewrites = seraph::g_bundle_cache_rewrites.load();
        require(seraph::send_web_request_proxy(sentinel(0x2001), sentinel(0x6004)) == sentinel(0x4003));
        require(replacement_url.empty() && seraph::g_bundle_cache_rewrites.load() == online_bundle_rewrites);
        require(url_stages == std::vector<unsigned>({1, 3, 4}) && seraph::g_active_forwards.load() == 0 &&
            seraph::g_rejected_calls.load() == 0);
        seraph::g_config.official_cdn_enabled = false;
        seraph::fixture_bundle_uri_supplemental = false;
        seraph::g_url_observations = {};
        seraph::g_url_observations_used.store(0); seraph::g_url_observation_overflow.store(0);
        seraph::record_url_observation("https://heaven-burns-red-assets-ap.akamaized.net/catalog_fixture.hash?x=public", false);
        seraph::record_url_observation("https://heaven-burns-red-assets-ap.akamaized.net/catalog_fixture.hash?x=different", true);
        require(seraph::g_url_observations_used.load() == 1);
        require(seraph::g_url_observations[0].setter_observations == 1 &&
            seraph::g_url_observations[0].getter_observations == 1);
        for (unsigned i = 1; i < seraph::api_observation::kCapacity + 1; ++i)
            seraph::record_url_observation("https://public-fixture.test/bundle_" + std::to_string(i), false);
        require(seraph::g_url_observations_used.load() == seraph::api_observation::kCapacity &&
            seraph::g_url_observation_overflow.load() == 1);
        require((seraph::g_url_observation_revision.load() & 1u) == 0);
        ready_url(u"file:///public-fixture/overflow-preserves-forward");
        require(seraph::send_web_request_proxy(sentinel(0x2001), sentinel(0x6004)) == sentinel(0x4003));
        require(url_stages == std::vector<unsigned>({1, 3, 4}) && seraph::g_rejected_calls.load() == 0);
        const auto diagnostic_json = seraph::url_observations_json();
        require(diagnostic_json.find("public-fixture.test") == std::string::npos &&
            diagnostic_json.find("x=different") == std::string::npos);
        diagnostic_fixtures();
        start_diagnostic_fixtures();
        type_reference_fixtures();
        moderation_fixtures();
        std::printf("{\"passed\":true,\"checks\":%u,\"scope\":\"synthetic ARM64 actual proxies: opaque ABI, Nullable<Int32> word, public-only config, unchanged signature Boolean and state enum returns, exception and lifetime; not genuine IL2CPP dispatcher\"}\n", checks);
        return 0;
    } catch (...) { std::puts("{\"passed\":false,\"scope\":\"synthetic SDK proxy\"}"); return 1; }
}
