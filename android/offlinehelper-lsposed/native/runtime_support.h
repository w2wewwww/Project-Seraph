#pragma once
#include "lsposed_api.h"
#include <atomic>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <limits>
#include <mutex>
#include <set>
#include <string>
#include <vector>

namespace helper {
// Permits hold no mutex across a trampoline or managed call. Reentrant shutdown
// invalidates the suspended caller's epoch and drains every other caller first.
class VmLifetime {
    inline static thread_local VmLifetime* thread_owner_ = nullptr;
    inline static thread_local unsigned thread_depth_ = 0;
    inline static thread_local std::uint64_t thread_epoch_ = 0;
    std::mutex mutex_;
    std::condition_variable condition_;
    std::atomic<bool> ready_{false}, closing_{false};
    std::atomic<std::uint64_t> epoch_{1};
    std::size_t active_ = 0;
public:
    class Permit {
        friend class VmLifetime;
        VmLifetime* owner_ = nullptr;
        std::uint64_t epoch_ = 0;
        bool counted_ = false;
        Permit(VmLifetime* owner, std::uint64_t epoch, bool counted) : owner_(owner), epoch_(epoch), counted_(counted) { }
    public:
        Permit() = default;
        Permit(const Permit&) = delete;
        Permit& operator=(const Permit&) = delete;
        Permit(Permit&& other) noexcept : owner_(other.owner_), epoch_(other.epoch_), counted_(other.counted_) { other.owner_ = nullptr; }
        ~Permit() {
            if (!owner_) return;
            --thread_depth_;
            if (counted_) {
                std::lock_guard<std::mutex> lock(owner_->mutex_);
                --owner_->active_; thread_owner_ = nullptr; thread_epoch_ = 0; owner_->condition_.notify_all();
            }
        }
        explicit operator bool() const { return owner_ && owner_->ready_.load() && !owner_->closing_.load() && owner_->epoch_.load() == epoch_; }
    };
    Permit acquire() {
        std::lock_guard<std::mutex> lock(mutex_);
        if (!ready_.load() || closing_.load() || (thread_owner_ && thread_owner_ != this) || (thread_depth_ > 0 && thread_epoch_ != epoch_.load())) return {};
        const bool counted = thread_depth_ == 0;
        if (counted) { ++active_; thread_owner_ = this; thread_epoch_ = epoch_.load(); }
        ++thread_depth_;
        return Permit(this, epoch_.load(), counted);
    }
    void open() { std::lock_guard<std::mutex> lock(mutex_); ++epoch_; closing_ = false; ready_ = true; }
    void close_and_drain() {
        std::unique_lock<std::mutex> lock(mutex_);
        ready_ = false; closing_ = true; ++epoch_;
        const std::size_t self = thread_owner_ == this && thread_depth_ > 0 ? 1 : 0;
        condition_.wait(lock, [&] { return active_ <= self; });
    }
    bool usable_here() const { return thread_owner_ == this && thread_depth_ > 0 && thread_epoch_ == epoch_.load() && ready_.load() && !closing_.load(); }
    bool ready() const { return ready_.load() && !closing_.load(); }
    std::size_t active() { std::lock_guard<std::mutex> lock(mutex_); return active_; }
};

struct Segment { std::uintptr_t begin = 0; std::size_t length = 0; bool readable = false, executable = false; };
struct ModuleMemory {
    std::uintptr_t base = 0;
    std::vector<Segment> segments;
    bool contains(const void* pointer, std::size_t size, bool executable = false) const {
        const auto address = reinterpret_cast<std::uintptr_t>(pointer);
        if (!base || !address || !size || size > std::numeric_limits<std::uintptr_t>::max() - address) return false;
        std::size_t matches = 0;
        for (const auto& segment : segments)
            if (segment.readable && (!executable || segment.executable) && address >= segment.begin && size <= segment.length && address - segment.begin <= segment.length - size) ++matches;
        return matches == 1;
    }
};

inline std::string type_name(std::string text) {
    std::string next;
    for (std::size_t index = 0; index < text.size(); ++index) {
        if (text[index] == ' ') continue;
        if (text[index] == '`') {
            ++index; while (index < text.size() && text[index] >= '0' && text[index] <= '9') ++index;
            if (index == text.size()) break;
        }
        next += text[index];
    }
    return next;
}
struct Declaration {
    std::string name, result;
    std::vector<std::string> parameters;
    std::uint32_t flags = 0;
    bool exact_owner = false, generic = false, inflated = false;
};
inline bool matches(const Declaration& actual, const std::string& name, const std::string& result,
    const std::vector<std::string>& parameters, bool is_static = false, bool allow_inflated = false) {
    if (!actual.exact_owner || actual.generic || (!allow_inflated && actual.inflated) || (actual.flags & 0x400u) ||
        ((actual.flags & 0x10u) != 0) != is_static || actual.name != name || type_name(actual.result) != result || actual.parameters.size() != parameters.size()) return false;
    for (std::size_t index = 0; index < parameters.size(); ++index) if (type_name(actual.parameters[index]) != parameters[index]) return false;
    return true;
}

struct HookSlot { void* address = nullptr; void* replacement = nullptr; void* backup = nullptr; bool installed = false; };
inline bool install_hooks(std::vector<HookSlot*>& slots, HookFunType hook, UnhookFunType unhook,
    std::set<void*>& used, std::string& reason) {
    std::set<void*> group;
    for (const auto* slot : slots)
        if (!slot || !slot->address || !slot->replacement || used.count(slot->address) || !group.insert(slot->address).second) {
            reason = "方法为空或与已安装方法共享原生入口"; return false;
        }
    for (auto* slot : slots) {
        const int code = hook(slot->address, slot->replacement, &slot->backup);
        if (code == 0) { slot->installed = true; used.insert(slot->address); }
        if (code != 0 || !slot->backup) {
            reason = "原生兼容后端 hook 返回 " + std::to_string(code) + (slot->backup ? "" : "，缺少原函数");
            for (auto iterator = slots.rbegin(); iterator != slots.rend(); ++iterator) if ((*iterator)->installed) {
                const int undone = unhook((*iterator)->address);
                if (undone == 0) { used.erase((*iterator)->address); (*iterator)->installed = false; }
                else reason += "；回滚返回 " + std::to_string(undone);
            }
            return false;
        }
    }
    reason = "接口检查通过，等待游戏调用";
    return true;
}
}
