// Includes the implementation with its platform observer OFF. This executes
// actual lease/forward-permit code on the host, not a simulated second policy.
#define SERAPH_INIT_GATE_ENABLED 0
#include "../runtime-gate/init_gate.cpp"
#include <cstdio>
#include <future>
#include <thread>
#include <stdexcept>
namespace {
unsigned checks = 0;
void require(bool value) { ++checks; if (!value) throw std::runtime_error("sdk lifetime boundary failed"); }
void ready() {
    seraph::g_reads_rejected.store(false);
    seraph::g_status.initialization_completed = true;
    seraph::g_status.module_loaded = true; seraph::g_status.build_verified = true;
    seraph::g_status.init_hook_installed = true; seraph::g_status.utf16_hook_installed = true;
    seraph::g_status.shutdown_hook_installed = true; seraph::g_status.module_base = 0x10000;
}
}
int main() {
    try {
        ready();
        auto read = seraph::try_acquire_runtime_read_lease(0x10000); require(static_cast<bool>(read));
        auto permit = seraph::acquire_runtime_forward_call_permit(read, 0x10000); require(static_cast<bool>(permit));
        require(seraph::g_active_forwards.load() == 1);
        require(!seraph::drain_runtime_forward_calls_for_shutdown(0)); // Same-thread reentry refuses to wait.
        require(!seraph::acquire_runtime_forward_call_permit(read, 0x10000));
        read = {}; require(seraph::g_active_readers.load() == 0);
        { std::unique_lock<std::shared_mutex> exclusive(seraph::g_lifecycle_mutex, std::try_to_lock);
          require(exclusive.owns_lock()); } // No VM metadata mutex held through SDK call.
        auto shutdown = std::async(std::launch::async, [] {
            seraph::g_reads_rejected.store(true);
            std::unique_lock<std::shared_mutex> lifecycle(seraph::g_lifecycle_mutex);
            return seraph::drain_runtime_forward_calls_for_shutdown(1000);
        });
        require(shutdown.wait_for(std::chrono::milliseconds(25)) == std::future_status::timeout);
        permit = {}; require(seraph::g_active_forwards.load() == 0);
        require(shutdown.get()); require(!seraph::try_acquire_runtime_read_lease(0x10000));
        ready();
        { std::unique_lock<std::shared_mutex> writer(seraph::g_lifecycle_mutex);
          auto hot = std::async(std::launch::async, [] { return static_cast<bool>(seraph::try_acquire_runtime_read_lease(0x10000)); });
          require(hot.wait_for(std::chrono::milliseconds(100)) == std::future_status::ready);
          require(!hot.get()); }
        read = seraph::acquire_runtime_read_lease(0x10000);
        seraph::g_reads_rejected.store(true);
        require(!seraph::acquire_runtime_forward_call_permit(read, 0x10000));
        read = {}; ready();
        try { auto lease = seraph::acquire_runtime_read_lease(0x10000);
              auto exception_permit = seraph::acquire_runtime_forward_call_permit(lease, 0x10000);
              require(static_cast<bool>(exception_permit)); lease = {}; throw std::runtime_error("public fixture"); }
        catch (const std::runtime_error&) {}
        require(seraph::g_active_forwards.load() == 0 && seraph::g_forward_depth == 0);
        require(seraph::drain_runtime_forward_calls_for_shutdown(0));
        std::printf("{\"passed\":true,\"checks\":%u,\"scope\":\"host actual VM lease and SDK permit only\"}\n", checks);
        return 0;
    } catch (...) { std::puts("{\"passed\":false,\"scope\":\"host SDK lifetime\"}"); return 1; }
}
