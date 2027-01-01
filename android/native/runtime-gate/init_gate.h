#pragma once

#include <cstddef>
#include <cstdint>
#include <shared_mutex>
#include <string>

namespace seraph {
struct RuntimeInitGateStatus {
    std::string phase;
    std::string reason;
    std::uintptr_t module_base = 0;
    bool module_loaded = false;
    bool build_verified = false;
    bool init_hook_installed = false;
    bool utf16_hook_installed = false;
    bool shutdown_hook_installed = false;
    bool initialization_completed = false;
    bool successful_init_observed = false;
    bool reads_rejected = true;
    bool shutdown_started = false;
    bool shutdown_returned = false;
    std::size_t active_readers = 0;
    std::size_t active_forward_calls = 0;
    std::size_t observed_calls = 0;
    int backend_error = 0;
    int rollback_error = 0;
};

// The caller must have completed its own clone/main-process/internal-directory
// gate and must call this synchronously before loading Unity or libil2cpp.
// This module additionally verifies the actual process and exact pinned build.
// A late call is rejected; it never infers initialization from a loaded module.
// The standalone CMake target defaults OFF and is not in bootstrap's build.
bool arm_runtime_initialization_gate(const char* package, const char* build_id) noexcept;

// Only an actual successful return from a verified init detour can satisfy this
// wait. It does not call any IL2CPP API, attach a thread, load a library, or grant
// network access. The caller must re-pin/revalidate the module before using it.
bool await_runtime_initialization(std::uint32_t timeout_ms) noexcept;
RuntimeInitGateStatus runtime_initialization_status();

// One optional caller-owned fixed-target observer. Registration may happen
// before Unity/IL2CPP load or after the successful init witness. Preinit may
// inspect only the pinned ELF view; ready always runs on an independent
// post-init worker outside lifecycle locks. Cancellation is sticky.
using RuntimePreInitObserver = bool (*)(const void* phdr_info, std::size_t size) noexcept;
using RuntimeReadyObserver = void (*)(std::uintptr_t module_base) noexcept;
using RuntimeCancelObserver = void (*)() noexcept;
bool register_runtime_auxiliary_observer(RuntimePreInitObserver, RuntimeReadyObserver,
    RuntimeCancelObserver) noexcept;
// Waits only for an already-running auxiliary worker. Call from a background
// bootstrap thread after late registration when initialization is already done;
// never call it from an IL2CPP lifecycle proxy or the UI main thread.
bool await_runtime_auxiliary_observer(std::uint32_t timeout_ms) noexcept;

// A short metadata/API read lease keeps the VM alive through its observed
// shutdown boundary. Acquire only after the completion event and module pin.
// Do not invoke managed game functions or shutdown while holding this lease.
class RuntimeReadLease {
public:
    RuntimeReadLease() = default;
    ~RuntimeReadLease();
    RuntimeReadLease(RuntimeReadLease&& other) noexcept;
    RuntimeReadLease& operator=(RuntimeReadLease&& other) noexcept;
    RuntimeReadLease(const RuntimeReadLease&) = delete;
    RuntimeReadLease& operator=(const RuntimeReadLease&) = delete;
    explicit operator bool() const noexcept { return valid_ && lock_.owns_lock(); }

private:
    friend RuntimeReadLease acquire_runtime_read_lease(std::uintptr_t);
    friend RuntimeReadLease try_acquire_runtime_read_lease(std::uintptr_t);
    std::shared_lock<std::shared_mutex> lock_;
    bool valid_ = false;
};

RuntimeReadLease acquire_runtime_read_lease(std::uintptr_t expected_module_base);
RuntimeReadLease try_acquire_runtime_read_lease(std::uintptr_t expected_module_base);

// Separate SDK call lifetime permit. It holds no metadata/lifecycle mutex
// across the trampoline. Acquire while the caller still owns its short VM
// read lease. Normal shutdown closes admission then drains these permits.
class RuntimeForwardCallPermit {
public:
    RuntimeForwardCallPermit() = default;
    ~RuntimeForwardCallPermit();
    RuntimeForwardCallPermit(RuntimeForwardCallPermit&&) noexcept;
    RuntimeForwardCallPermit& operator=(RuntimeForwardCallPermit&&) noexcept;
    RuntimeForwardCallPermit(const RuntimeForwardCallPermit&) = delete;
    RuntimeForwardCallPermit& operator=(const RuntimeForwardCallPermit&) = delete;
    explicit operator bool() const noexcept { return valid_; }
private:
    friend RuntimeForwardCallPermit acquire_runtime_forward_call_permit(const RuntimeReadLease&, std::uintptr_t);
    bool valid_ = false;
};
RuntimeForwardCallPermit acquire_runtime_forward_call_permit(const RuntimeReadLease&, std::uintptr_t);
bool drain_runtime_forward_calls_for_shutdown(std::uint32_t timeout_ms) noexcept;
} // namespace seraph
