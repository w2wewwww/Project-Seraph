#pragma once
#include <cstdint>
#include <map>
#include <mutex>

namespace helper {
// Public ShadowHook ABI. The client owns and initializes its engine. This
// module neither ships another engine nor changes the client's default mode.
// Interface reference: ByteDance ShadowHook, MIT; see THIRD_PARTY_NOTICES.txt.
struct ClientHookApi {
    using Hook = void* (*)(void*, void*, void**, std::uint32_t, ...);
    Hook hook = nullptr;
    int (*unhook)(void*) = nullptr;
    int (*error)() = nullptr;
    int (*init_error)() = nullptr;
    bool (*disabled)() = nullptr;
    const char* (*version)() = nullptr;
    // Some client builds declare get_init_errno in the header but omit it from
    // their ELF version map. Readiness then requires existing lifecycle proxies.
    bool complete() const { return hook && unhook && error && disabled && version; }
};

class ClientHookRegistry {
    ClientHookApi api_;
    std::map<void*, void*> stubs_;
    mutable std::mutex mutex_;
public:
    bool configure(const ClientHookApi& api) {
        std::lock_guard<std::mutex> lock(mutex_);
        if (!api.complete() || !stubs_.empty()) return false;
        api_ = api;
        return true;
    }
    int install(void* address, void* replacement, void** original) {
        std::lock_guard<std::mutex> lock(mutex_);
        if (!api_.complete() || !address || !replacement || !original) return -1001;
        if (stubs_.count(address)) return -1002;
        // Reserve ownership bookkeeping before the engine publishes a branch.
        try { stubs_.emplace(address, nullptr); }
        catch (...) { return -1003; }
        constexpr std::uint32_t unique_mode = 2;
        void* stub = api_.hook(address, replacement, original, unique_mode);
        if (!stub) {
            const int error = api_.error();
            stubs_.erase(address);
            return error ? error : -1004;
        }
        stubs_.find(address)->second = stub;
        return 0;
    }
    int remove(void* address) {
        std::lock_guard<std::mutex> lock(mutex_);
        auto found = stubs_.find(address);
        if (!api_.complete() || found == stubs_.end() || !found->second) return -1005;
        const int result = api_.unhook(found->second);
        if (!result) stubs_.erase(found);
        return result;
    }
    std::size_t size() const { std::lock_guard<std::mutex> lock(mutex_); return stubs_.size(); }
};
} // namespace helper
