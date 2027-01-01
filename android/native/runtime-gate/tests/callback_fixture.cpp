// Standalone synthetic fixture. The implementation is included to test its
// private callback transitions without adding a test-bypass API to production.
// The ShadowHook functions below are mocks; no game library or VM is loaded.
#include "../init_gate.cpp"

#include <sys/mman.h>

#include <cstdio>
#include <functional>
#include <stdexcept>
#include <thread>

namespace {
struct Mock {
    int hooks = 0;
    int unhooks = 0;
    int backend_initializations = 0;
    int init_calls = 0;
    int utf16_calls = 0;
    int shutdown_calls = 0;
    int fail_hook = 0;
    int null_original_hook = 0;
    int fail_unhook = 0;
    int error = 0;
    bool result = true;
    const void* last_argument = nullptr;
} mock;

void require(bool condition, const char* reason) {
    if (!condition) throw std::runtime_error(reason);
}

bool original_init(const char* argument) {
    ++mock.init_calls;
    mock.last_argument = argument;
    return mock.result;
}

bool original_utf16(const char16_t* argument) {
    ++mock.utf16_calls;
    mock.last_argument = argument;
    return mock.result;
}

void original_shutdown() { ++mock.shutdown_calls; }

void reset() {
    mock = {};
    std::lock_guard<std::mutex> lock(seraph::g_mutex);
    seraph::g_status = {};
    seraph::g_status.phase = "awaiting_module";
    seraph::g_reads_rejected.store(true);
    seraph::g_active_readers.store(0);
    seraph::g_shutdown_started.store(false);
    // Test reset occurs with no in-flight proxy/waiter. Production never
    // clears original-pointer storage after removing an installed hook.
    __atomic_store_n(&seraph::g_original_init, nullptr, __ATOMIC_RELEASE);
    __atomic_store_n(&seraph::g_original_utf16, nullptr, __ATOMIC_RELEASE);
    __atomic_store_n(&seraph::g_original_shutdown, nullptr, __ATOMIC_RELEASE);
    seraph::g_init_stub = nullptr;
    seraph::g_utf16_stub = nullptr;
    seraph::g_shutdown_stub = nullptr;
}

struct Module {
    static constexpr std::size_t size = seraph::kInitUtf16 + 4096;
    unsigned char* memory;
    ElfW(Phdr) programs[2]{};
    dl_phdr_info info{};

    Module() : memory(static_cast<unsigned char*>(mmap(nullptr, size, PROT_READ | PROT_WRITE,
            MAP_PRIVATE | MAP_ANONYMOUS, -1, 0))) {
        require(memory != MAP_FAILED, "synthetic module allocation failed");
        programs[0].p_type = PT_LOAD;
        programs[0].p_flags = PF_R | PF_X;
        programs[0].p_filesz = size;
        programs[0].p_memsz = size;
        programs[1].p_type = PT_NOTE;
        programs[1].p_vaddr = 0x200;
        programs[1].p_filesz = 36;
        programs[1].p_memsz = 36;
        info.dlpi_name = "/synthetic/libil2cpp.so";
        info.dlpi_addr = reinterpret_cast<ElfW(Addr)>(memory);
        info.dlpi_phdr = programs;
        info.dlpi_phnum = 2;
        ElfW(Nhdr) note{4, 20, NT_GNU_BUILD_ID};
        std::memcpy(memory + 0x200, &note, sizeof(note));
        std::memcpy(memory + 0x20C, "GNU\0", 4);
        constexpr auto id = seraph::profile_build_id();
        std::memcpy(memory + 0x210, id.data(), id.size());
        std::memcpy(memory + seraph::kInit, seraph::kInitBytes, sizeof(seraph::kInitBytes));
        std::memcpy(memory + seraph::kInitUtf16, seraph::kUtf16Bytes, sizeof(seraph::kUtf16Bytes));
        std::memcpy(memory + seraph::kShutdown, seraph::kShutdownBytes, sizeof(seraph::kShutdownBytes));
    }
    ~Module() { munmap(memory, size); }
    void load() { seraph::library_pre_init(&info, sizeof(info), nullptr); }
};

void require_deferred(const char* phase) {
    const auto state = seraph::runtime_initialization_status();
    require(state.phase == phase, "unexpected deferred/failure phase");
    require(!state.initialization_completed, "failed gate marked initialization complete");
    require(!seraph::await_runtime_initialization(0), "failed gate allowed runtime work");
}

int cases = 0;
void run(const char* name, const std::function<void()>& body) {
    reset();
    body();
    ++cases;
    std::printf("PASS %s\n", name);
}
} // namespace

extern "C" {
// Match shadowhook.c in the pinned official release. The mock's description
// must not conceal a difference between the C API and its version macro.
const char* shadowhook_get_version() { return "shadowhook version 2.0.1"; }
int shadowhook_init(shadowhook_mode_t, bool) { ++mock.backend_initializations; return 0; }
shadowhook_mode_t shadowhook_get_mode() { return SHADOWHOOK_MODE_UNIQUE; }
int shadowhook_get_errno() { return mock.error; }
int shadowhook_register_dl_init_callback(shadowhook_dl_info_t, shadowhook_dl_info_t, void*) { return 0; }
int shadowhook_register_dl_fini_callback(shadowhook_dl_info_t, shadowhook_dl_info_t, void*) { return 0; }
int shadowhook_unregister_dl_fini_callback(shadowhook_dl_info_t, shadowhook_dl_info_t, void*) { return 0; }
void* shadowhook_hook_func_addr_2(void*, void* proxy, void** original, std::uint32_t flags, ...) {
    require(flags == SHADOWHOOK_HOOK_WITH_UNIQUE_MODE, "mock received the wrong hook mode");
    ++mock.hooks;
    if (mock.hooks == mock.fail_hook) { mock.error = 18; return nullptr; }
    if (mock.hooks != mock.null_original_hook) {
        void* function = proxy == reinterpret_cast<void*>(seraph::init_proxy) ?
            reinterpret_cast<void*>(original_init) :
            (proxy == reinterpret_cast<void*>(seraph::init_utf16_proxy) ?
                reinterpret_cast<void*>(original_utf16) : reinterpret_cast<void*>(original_shutdown));
        __atomic_store_n(original, function, __ATOMIC_RELEASE);
    }
    return reinterpret_cast<void*>(static_cast<std::uintptr_t>(0x1000 + mock.hooks * 0x100));
}
int shadowhook_unhook(void*) {
    ++mock.unhooks;
    if (mock.unhooks == mock.fail_unhook) { mock.error = 77; return -1; }
    return 0;
}
}

int main() {
    try {
        run("official_backend_version_description_is_accepted", [] {
            require(std::strcmp(shadowhook_get_version(), "shadowhook version 2.0.1") == 0,
                "mock does not match the official C API description");
            require(seraph::pinned_backend_version_matches(shadowhook_get_version()),
                "official backend version rejected");
        });
        run("bare_backend_version_is_rejected", [] {
            require(!seraph::pinned_backend_version_matches("2.0.1"), "bare version accepted");
        });
        run("different_backend_release_is_rejected", [] {
            require(!seraph::pinned_backend_version_matches("shadowhook version 2.0.0"),
                "different backend release accepted");
        });
        run("decorated_backend_release_is_rejected", [] {
            require(!seraph::pinned_backend_version_matches("shadowhook version 2.0.1-unreviewed"),
                "unreviewed backend description accepted");
        });
        run("null_backend_description_is_rejected", [] {
            require(!seraph::pinned_backend_version_matches(nullptr), "null backend description accepted");
        });
        run("event_missing", [] {
            Module module; module.load();
            const auto state = seraph::runtime_initialization_status();
            require(state.build_verified && state.module_loaded, "valid module was not verified");
            require(state.init_hook_installed && state.utf16_hook_installed, "observers not installed");
            require(state.shutdown_hook_installed, "shutdown observer not installed");
            require_deferred("awaiting_init_return");
            require(mock.init_calls == 0 && mock.utf16_calls == 0, "module callback invoked original init");
        });
        run("true_return_preserves_argument_and_result", [] {
            Module module; module.load();
            const char argument[] = "fixture";
            require(seraph::init_proxy(argument), "proxy changed true result");
            require(mock.init_calls == 1 && mock.last_argument == argument, "proxy changed original argument");
            require(seraph::await_runtime_initialization(0), "true return did not satisfy gate");
        });
        run("utf16_return_preserves_argument_and_result", [] {
            Module module; module.load();
            const char16_t argument[] = u"fixture";
            require(seraph::init_utf16_proxy(argument), "UTF16 proxy changed true result");
            require(mock.utf16_calls == 1 && mock.last_argument == argument, "UTF16 argument changed");
            require(seraph::await_runtime_initialization(0), "UTF16 true event did not satisfy gate");
        });
        run("false_return_stays_closed", [] {
            Module module; module.load(); mock.result = false;
            require(!seraph::init_proxy("fixture"), "proxy changed false result");
            require(mock.init_calls == 1, "original false init was not called once");
            require_deferred("init_returned_false");
        });
        run("failed_initialization_is_not_reopened_by_retry", [] {
            Module module; module.load(); mock.result = false;
            seraph::init_proxy("fixture"); mock.result = true;
            require(seraph::init_proxy("fixture"), "retry result changed");
            require_deferred("init_returned_false");
        });
        run("waiter_wakes_only_on_completion", [] {
            Module module; module.load(); bool observed = false;
            std::thread waiter([&] { observed = seraph::await_runtime_initialization(500); });
            seraph::init_proxy("fixture"); waiter.join();
            require(observed, "completion did not wake waiter");
        });
        run("different_build_rejected_before_hook", [] {
            Module module; module.memory[0x210] ^= 1; module.load();
            require(mock.hooks == 0, "different build was hooked"); require_deferred("module_rejected");
        });
        run("other_registered_program_build_rejected_before_hook", [] {
            Module module;
            const char* other = std::strcmp(seraph::kBuildId, "4618a298c531e54fcff819fbf369619749e3b3c5") == 0 ?
                "2e139ad5c76530ae02fa9a1e829ad3ee6d8baa98" : "4618a298c531e54fcff819fbf369619749e3b3c5";
            for (std::size_t index = 0; index < 20; ++index)
                module.memory[0x210 + index] = static_cast<unsigned char>(
                    seraph::build_id_digit(other[index * 2]) * 16 + seraph::build_id_digit(other[index * 2 + 1]));
            module.load();
            require(mock.hooks == 0, "another program's Build ID was hooked"); require_deferred("module_rejected");
        });
        run("changed_init_bytes_rejected_before_hook", [] {
            Module module; module.memory[seraph::kInit] ^= 1; module.load();
            require(mock.hooks == 0, "changed init was hooked"); require_deferred("module_rejected");
        });
        run("changed_utf16_bytes_rejected_before_hook", [] {
            Module module; module.memory[seraph::kInitUtf16] ^= 1; module.load();
            require(mock.hooks == 0, "changed UTF16 was hooked"); require_deferred("module_rejected");
        });
        run("changed_shutdown_bytes_rejected_before_hook", [] {
            Module module; module.memory[seraph::kShutdown] ^= 1; module.load();
            require(mock.hooks == 0, "changed shutdown was hooked"); require_deferred("module_rejected");
        });
        run("code_segment_not_executable", [] {
            Module module; module.programs[0].p_flags = PF_R; module.load();
            require(mock.hooks == 0, "non-executable code accepted"); require_deferred("module_rejected");
        });
        run("truncated_note_rejected", [] {
            Module module; module.programs[1].p_memsz = 12; module.load();
            require(mock.hooks == 0, "truncated note accepted"); require_deferred("module_rejected");
        });
        run("null_program_header_view", [] {
            Module module; module.info.dlpi_phdr = nullptr; module.load();
            require(mock.hooks == 0, "null ELF headers accepted"); require_deferred("module_rejected");
        });
        run("short_callback_view_is_ignored", [] {
            Module module; seraph::library_pre_init(&module.info, 0, nullptr);
            require(mock.hooks == 0, "short callback view accepted"); require_deferred("awaiting_module");
        });
        run("other_libraries_are_ignored", [] {
            Module module; module.info.dlpi_name = "/synthetic/other.so"; module.load();
            require(mock.hooks == 0, "unrelated module was hooked"); require_deferred("awaiting_module");
        });
        run("first_hook_failure", [] {
            Module module; mock.fail_hook = 1; module.load();
            require(mock.hooks == 1 && mock.unhooks == 0, "first failure cleanup wrong");
            require_deferred("observer_failed");
        });
        run("second_hook_failure_rolls_back_first", [] {
            Module module; mock.fail_hook = 2; module.load();
            require(mock.hooks == 2 && mock.unhooks == 1, "partial cleanup wrong");
            const auto state = seraph::runtime_initialization_status();
            require(!state.init_hook_installed && !state.utf16_hook_installed, "removed hooks reported active");
            require(__atomic_load_n(&seraph::g_original_init, __ATOMIC_ACQUIRE) != nullptr,
                "original pointer reset during cleanup"); require_deferred("observer_failed");
        });
        run("null_first_original_rolls_back_its_stub", [] {
            Module module; mock.null_original_hook = 1; module.load();
            require(mock.unhooks == 1, "null original left a hook installed"); require_deferred("observer_failed");
        });
        run("null_second_original_rolls_back_both_stubs", [] {
            Module module; mock.null_original_hook = 2; module.load();
            require(mock.unhooks == 2, "second null original left a hook installed"); require_deferred("observer_failed");
        });
        run("third_hook_failure_rolls_back_both_init_stubs", [] {
            Module module; mock.fail_hook = 3; module.load();
            require(mock.unhooks == 2, "shutdown failure left init observers active"); require_deferred("observer_failed");
        });
        run("null_third_original_rolls_back_all_stubs", [] {
            Module module; mock.null_original_hook = 3; module.load();
            require(mock.unhooks == 3, "null shutdown original left observers active"); require_deferred("observer_failed");
        });
        run("rollback_failure_reports_active_first_and_stays_closed", [] {
            Module module; mock.fail_hook = 2; mock.fail_unhook = 1; module.load();
            const auto state = seraph::runtime_initialization_status();
            require(state.init_hook_installed && !state.utf16_hook_installed && state.rollback_error == 77,
                "rollback failure not reported accurately");
            require(seraph::init_proxy("fixture"), "remaining proxy changed original result");
            require_deferred("observer_failed");
        });
        run("unloading_invalidates_completion", [] {
            Module module; module.load(); seraph::init_proxy("fixture");
            seraph::library_pre_fini(&module.info, sizeof(module.info), nullptr);
            require(!seraph::runtime_initialization_status().module_loaded, "unload left module active");
            require_deferred("module_unloading");
        });
        run("read_lease_requires_the_same_module", [] {
            Module module; module.load(); seraph::init_proxy("fixture");
            require(!seraph::acquire_runtime_read_lease(module.info.dlpi_addr + 4096), "wrong module got a read lease");
            auto lease = seraph::acquire_runtime_read_lease(module.info.dlpi_addr);
            require(static_cast<bool>(lease), "initialized module did not get a read lease");
            require(seraph::runtime_initialization_status().active_readers == 1, "reader count incorrect");
            lease = {};
            require(seraph::runtime_initialization_status().active_readers == 0, "lease release leaked a reader");
        });
        run("shutdown_waits_for_readers_and_rejects_new_leases", [] {
            Module module; module.load(); seraph::init_proxy("fixture");
            auto lease = seraph::acquire_runtime_read_lease(module.info.dlpi_addr);
            std::thread shutdown([] { seraph::shutdown_proxy(); });
            const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(500);
            while (!seraph::runtime_initialization_status().reads_rejected && std::chrono::steady_clock::now() < deadline)
                std::this_thread::yield();
            const bool closed = seraph::runtime_initialization_status().reads_rejected;
            const bool waited = mock.shutdown_calls == 0;
            const bool rejected = closed && !seraph::acquire_runtime_read_lease(module.info.dlpi_addr);
            lease = {}; shutdown.join();
            require(closed && waited && rejected, "shutdown did not close admission before waiting for readers");
            require(mock.shutdown_calls == 1, "original shutdown call changed");
            require_deferred("shutdown_returned");
        });
        run("unrelated_unload_does_not_invalidate_completion", [] {
            Module module; module.load(); seraph::init_proxy("fixture");
            module.info.dlpi_name = "/synthetic/other.so";
            seraph::library_pre_fini(&module.info, sizeof(module.info), nullptr);
            require(seraph::await_runtime_initialization(0), "unrelated unload invalidated gate");
        });
        run("loaded_module_discovery_is_not_a_completion_event", [] {
            Module module; bool loaded = false;
            require(seraph::find_already_loaded(&module.info, sizeof(module.info), &loaded) == 1 && loaded,
                "loaded-module discovery failed"); require_deferred("awaiting_module");
        });
        run("actual_fixture_process_cannot_arm_clone_observer", [] {
            require(!seraph::arm_runtime_initialization_gate(seraph::kPackage, seraph::kBuildId),
                "fixture process passed clone gate");
            require(mock.backend_initializations == 0 && mock.hooks == 0, "rejected process initialized backend");
            require_deferred("context_rejected");
        });
        std::printf("PASS all %d callback boundaries; mocked backend; no game/VM/network\n", cases);
        return 0;
    } catch (const std::exception& error) {
        std::fprintf(stderr, "FAIL callback fixture: %s\n", error.what());
        return 1;
    }
}
