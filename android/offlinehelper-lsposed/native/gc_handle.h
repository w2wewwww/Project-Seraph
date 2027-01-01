#pragma once
#include <cstdint>
#include <stdexcept>

namespace helper {
// Unity ARM64 GC handles are opaque pointer-width values. Older uint32 handles
// also fit; narrowing a current handle loses its table address before get/free.
using GcHandle = std::uintptr_t;
static_assert(sizeof(GcHandle) == 8, "The supported native GC-handle ABI is ARM64");

class GcHandleRef {
    GcHandle handle_ = 0;
public:
    GcHandleRef() = default;
    GcHandleRef(const GcHandleRef&) = delete;
    GcHandleRef& operator=(const GcHandleRef&) = delete;
    bool empty() const { return handle_ == 0; }
    template<class Api> void clear(Api& api) {
        if (!handle_) return;
        const auto previous = handle_; handle_ = 0;
        api.gc_free(previous);
    }
    template<class Api> void reset(Api& api, void* object) {
        clear(api);
        if (!object) return;
        const GcHandle next = api.gc_new(object, false);
        if (!next) throw std::runtime_error("无法保留 GC handle");
        if (api.gc_target(next) != object) {
            api.gc_free(next);
            throw std::runtime_error("GC handle 原值回读与当前对象不一致");
        }
        handle_ = next;
    }
    template<class Api> void* get(Api& api) const {
        return handle_ ? api.gc_target(handle_) : nullptr;
    }
};
} // namespace helper
