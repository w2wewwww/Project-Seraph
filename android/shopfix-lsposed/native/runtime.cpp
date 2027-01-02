#include "scope_policy.h"
#include "../../lsposed-shared/runtime_bridge.h"
#include "../../offlinehelper-lsposed/native/il2cpp.h"
#include "../../offlinehelper-lsposed/native/process_maps.h"
#include "../../offlinehelper-lsposed/native/elf_symbols.h"
#include <android/log.h>
#include <jni.h>
#include <dlfcn.h>
#include <elf.h>
#include <link.h>
#include <array>
#include <atomic>
#include <chrono>
#include <ctime>
#include <cstring>
#include <fstream>
#include <memory>
#include <optional>
#include <mutex>
#include <sstream>

namespace shopfix {
namespace {
using helper::Api; using helper::Method; using helper::Field; using helper::Resolver;
using helper::ModuleMemory; using helper::ProcessMaps; using helper::ElfSymbols;
using helper::HookSlot; using helper::GcHandle; using helper::VmLifetime;
constexpr const char* target = "com.heavenburnsred.seraph";
constexpr std::size_t max_bindings = 96;
Api api;
ModuleMemory memory;
VmLifetime lifetime;
std::recursive_mutex game_mutex;
std::mutex clock_sample_mutex;
std::mutex status_mutex, connect_mutex, origin_mutex;
std::set<GcHandle> roots;
std::atomic<bool> scoped{false}, native_api{false}, connected{false}, initialized{false}, closed{false};
std::atomic<bool> group_available[GroupCount];
std::shared_ptr<const Settings> settings = std::make_shared<const Settings>();
std::array<std::shared_ptr<const Snapshot>, GroupCount> snapshots;
std::string phase = "等待注入", reason = "等待 LSPosed", provider_source, observed_base, observed_origin;
std::array<std::string, GroupCount> group_detail{{"等待 Unity", "等待 Unity", "等待 Unity", "等待 Unity", "等待 Unity"}};
std::array<std::string, GroupCount> fetch_detail{{"等待读取", "等待读取", "等待读取", "等待读取", "等待读取"}};
std::atomic<std::uint64_t> hits[GroupCount], changes[GroupCount], failures[GroupCount], saved_packets{0};
std::atomic<std::uint64_t> binding_hits[max_bindings], binding_changes[max_bindings];
std::atomic<std::int64_t> last_calendar{0}, last_saved{0};
std::atomic<std::uint64_t> save_sync_calls{0}, save_sync_corrected{0}, save_sync_deferred{0}, save_info_mismatches{0}, save_clock_misses{0};
std::atomic<int> hook_counts[GroupCount];
std::atomic<bool> season_menu_available{false};
std::atomic<bool> season_menu_lifecycle_available{false};
std::atomic<bool> season_menu_view_available{false};
std::atomic<std::uint64_t> season_menu_view_refreshes{0};
std::map<std::string, std::u16string> season_names;
std::string season_menu_state = "{}";
seraph_bridge::Hook backend_hook = nullptr;
seraph_bridge::Unhook backend_unhook = nullptr;
Field base_uri, product_master, master_id, master_type, fixed_time;
Method blocker_get, blocker_check, limited_shop_get;
void* (*object_new)(void*) = nullptr;
void* (*string_new)(const char*) = nullptr;
void* (*string_new_utf16)(const char16_t*, std::int32_t) = nullptr;
void* (*array_new)(void*, std::uintptr_t) = nullptr;
void* (*class_from_type)(const void*) = nullptr;
std::int32_t (*class_value_size)(void*, std::uint32_t*) = nullptr;
std::size_t (*image_class_count)(void*) = nullptr;
void* (*image_class)(void*, std::size_t) = nullptr;
thread_local unsigned bypass_depth = 0;
thread_local unsigned season_menu_depth = 0;
struct Bypass { Bypass() { ++bypass_depth; } ~Bypass() { --bypass_depth; } };
struct SeasonMenuCall {
    bool outer = season_menu_depth++ == 0;
    ~SeasonMenuCall() { --season_menu_depth; }
};
struct VmEnded { };

std::int64_t ticks() { timespec value{}; if (clock_gettime(CLOCK_BOOTTIME, &value) != 0) return -1; return static_cast<std::int64_t>(value.tv_sec) * 1000 + value.tv_nsec / 1000000; }
void log(const std::string& value) { __android_log_write(ANDROID_LOG_INFO, "SeraphShopFix", value.c_str()); }
void status(const std::string& next, const std::string& why) { std::lock_guard<std::mutex> lock(status_mutex); phase = next; reason = why; log(next + ": " + why); }
void require_vm() { if (!lifetime.usable_here() || closed.load()) throw VmEnded{}; }
const char* leaf(const char* path) { const char* slash = path ? std::strrchr(path, '/') : nullptr; return slash ? slash + 1 : path; }
std::string process_name() {
    std::ifstream stream("/proc/self/cmdline", std::ios::binary); std::array<char, 512> data{};
    stream.read(data.data(), data.size());
    auto end = std::find(data.begin(), data.end(), '\0');
    return end == data.end() ? std::string{} : std::string(data.begin(), end);
}
ModuleMemory verified_module(void* symbol, const char* expected, const ProcessMaps& maps) {
    Dl_info info{};
    if (!symbol || !dladdr(symbol, &info) || !info.dli_fname || !info.dli_fbase || std::strcmp(leaf(info.dli_fname), expected)) throw std::runtime_error("ELF 导出所属模块不匹配");
    ModuleMemory result; result.base = reinterpret_cast<std::uintptr_t>(info.dli_fbase);
    dl_iterate_phdr([](dl_phdr_info* item, std::size_t, void* opaque) {
        auto& found = *static_cast<ModuleMemory*>(opaque);
        if (item->dlpi_addr != found.base) return 0;
        if (!item->dlpi_phdr || !item->dlpi_phnum || item->dlpi_phnum > 128) return 1;
        for (std::size_t i = 0; i < item->dlpi_phnum; ++i) {
            const auto& ph = item->dlpi_phdr[i];
            if (ph.p_type == PT_LOAD && ph.p_vaddr <= UINTPTR_MAX - found.base)
                found.segments.push_back({found.base + ph.p_vaddr, static_cast<std::size_t>(ph.p_filesz), (ph.p_flags & PF_R) != 0, (ph.p_flags & PF_X) != 0});
        }
        return 1;
    }, &result);
    Elf64_Ehdr header{};
    if (!result.contains(reinterpret_cast<void*>(result.base), sizeof(header)) || !maps.read(result.base, &header, sizeof(header), false) ||
        std::memcmp(header.e_ident, ELFMAG, SELFMAG) || header.e_ident[EI_CLASS] != ELFCLASS64 || header.e_ident[EI_DATA] != ELFDATA2LSB || header.e_machine != EM_AARCH64 ||
        !result.contains(symbol, 4, true) || !maps.contains(reinterpret_cast<std::uintptr_t>(symbol), 4, true)) throw std::runtime_error("当前映射不是有界 ARM64 ELF");
    return result;
}
template<class Function> void bind(Function& output, void* library, const char* name) {
    void* pointer = dlsym(library, name); Dl_info owner{};
    if (!pointer || !dladdr(pointer, &owner) || reinterpret_cast<std::uintptr_t>(owner.dli_fbase) != memory.base || !memory.contains(pointer, 16, true)) throw std::runtime_error(std::string("缺少当前 ELF 的导出：") + name);
    output = reinterpret_cast<Function>(pointer);
}
void bind_api(void* library) {
#define BIND(member, name) bind(api.member, library, name)
    BIND(domain_get, "il2cpp_domain_get"); BIND(domain_assemblies, "il2cpp_domain_get_assemblies");
    BIND(assembly_image, "il2cpp_assembly_get_image"); BIND(image_name, "il2cpp_image_get_name");
    BIND(class_from_name, "il2cpp_class_from_name"); BIND(class_methods, "il2cpp_class_get_methods");
    BIND(class_field, "il2cpp_class_get_field_from_name"); BIND(class_name, "il2cpp_class_get_name");
    BIND(class_namespace, "il2cpp_class_get_namespace"); BIND(class_image, "il2cpp_class_get_image");
    BIND(assignable, "il2cpp_class_is_assignable_from"); BIND(object_class, "il2cpp_object_get_class");
    BIND(object_unbox, "il2cpp_object_unbox"); BIND(method_name, "il2cpp_method_get_name");
    BIND(method_class, "il2cpp_method_get_class"); BIND(method_param_count, "il2cpp_method_get_param_count");
    BIND(method_param, "il2cpp_method_get_param"); BIND(method_return, "il2cpp_method_get_return_type");
    BIND(method_flags, "il2cpp_method_get_flags"); BIND(method_generic, "il2cpp_method_is_generic");
    BIND(method_inflated, "il2cpp_method_is_inflated"); BIND(field_type, "il2cpp_field_get_type");
    BIND(field_parent, "il2cpp_field_get_parent"); BIND(field_flags, "il2cpp_field_get_flags");
    BIND(field_offset, "il2cpp_field_get_offset"); BIND(field_get, "il2cpp_field_get_value");
    BIND(field_set, "il2cpp_field_set_value"); BIND(field_static_get, "il2cpp_field_static_get_value");
    BIND(type_name, "il2cpp_type_get_name"); BIND(free_memory, "il2cpp_free"); BIND(type_byref, "il2cpp_type_is_byref");
    BIND(invoke, "il2cpp_runtime_invoke"); BIND(string_length, "il2cpp_string_length"); BIND(string_chars, "il2cpp_string_chars");
    BIND(gc_new, "il2cpp_gchandle_new"); BIND(gc_target, "il2cpp_gchandle_get_target"); BIND(gc_free, "il2cpp_gchandle_free");
#undef BIND
    bind(object_new, library, "il2cpp_object_new"); bind(string_new, library, "il2cpp_string_new");
    bind(string_new_utf16, library, "il2cpp_string_new_utf16"); bind(array_new, library, "il2cpp_array_new");
    bind(class_from_type, library, "il2cpp_class_from_type"); bind(class_value_size, library, "il2cpp_class_value_size");
    bind(image_class_count, library, "il2cpp_image_get_class_count"); bind(image_class, library, "il2cpp_image_get_class");
}
void check_owner(void* object, void* owner) {
    require_vm();
    if (!object || !owner || !api.assignable(owner, api.object_class(object))) throw std::runtime_error("对象与实际声明不匹配");
}
void* invoke(const Method& method, void* object, void** arguments = nullptr) {
    require_vm();
    if (!method.info) throw std::runtime_error("方法尚未绑定");
    if (!method.is_static) check_owner(object, method.owner);
    void* exception = nullptr; void* result = nullptr;
    { Bypass bypass; result = api.invoke(method.info, method.is_static ? nullptr : object, arguments, &exception); }
    require_vm();
    if (exception) throw std::runtime_error("托管调用失败：" + method.label);
    return result;
}
template<class Value> Value number(const Method& method, void* object, void** args = nullptr) {
    void* result = invoke(method, object, args);
    if (!result) throw std::runtime_error("数值结果为空");
    void* unboxed = api.object_unbox(result);
    if (!unboxed) throw std::runtime_error("数值拆箱失败");
    Value value{}; std::memcpy(&value, unboxed, sizeof(value)); return value;
}
template<class Value> Value read(const Field& field, void* object) {
    require_vm(); Value result{};
    if (!field.info) throw std::runtime_error("字段尚未绑定");
    if (field.is_static) api.field_static_get(field.info, &result);
    else { check_owner(object, field.owner); api.field_get(object, field.info, &result); }
    return result;
}
std::string ascii_string(void* string, std::size_t limit = 256) {
    require_vm();
    if (!string) return {};
    const auto length = api.string_length(string);
    if (length < 0 || static_cast<std::size_t>(length) > limit) throw std::runtime_error("字符串长度无效");
    const auto* data = api.string_chars(string);
    if (!data && length) throw std::runtime_error("字符串内容为空");
    std::string value;
    for (int i = 0; i < length; ++i) { if (data[i] < 0x21 || data[i] > 0x7e) throw std::runtime_error("字符串不是短 ASCII 标签"); value += static_cast<char>(data[i]); }
    return value;
}
struct Root {
    GcHandle handle = 0;
    explicit Root(void* object) {
        require_vm(); if (!object) return;
        handle = api.gc_new(object, false);
        if (!handle) throw std::runtime_error("GC handle 创建失败");
        try { roots.insert(handle); } catch (...) { api.gc_free(handle); handle = 0; throw; }
    }
    Root(const Root&) = delete;
    ~Root() { if (handle && roots.erase(handle)) api.gc_free(handle); }
    void* get() { require_vm(); return handle ? api.gc_target(handle) : nullptr; }
};
// The rebuilt category graph is assigned to a managed state field and must
// stay rooted for the lifetime of that state, including callbacks that run
// after rebuild_season_menu returns.
std::unique_ptr<Root> season_groups_root;
enum Action {
    PoolOpened, PoolExpired, PoolDisplayed, PoolOpenAt, PoolCloseAt, PoolActive, PoolList,
    PackValid, PackPurchasable, PackOpenAt, PackCloseAt, PackHidden, PackTerm, PackRepo, PackLimitedCount,
    EventOpened, EventCanChallenge, EventRanking, EventResult, EventClose, EventList, EventCurrent, WaveRanking, WaveCollection, WaveIsOpen,
    ReleaseOpened, ReleaseClosed, ReleaseRepo, ReleaseGet, ReleaseOpenAt, ReleaseCloseAt,
    ExchangeOpened, ExchangeDisplayed, ExchangeExpired, ExchangeClose, ExchangeRemaining, ExchangeList,
    ItemOpened, ItemRemaining, ItemList, SeasonOpened, SeasonClose, MenuInit, MenuInitializeUI, MenuCreateShopEntity, MenuCategories,
    MenuName, MenuRemaining, MenuStateBegin, MenuLoadComplete, MenuUpdateShop,
    CalendarUnix, CalendarDate, SaveCreation, SaveSyncPublic, SaveSyncCore,
    SubscriptionBlockerRepository, SubscriptionBlocker, SubscriptionPresenterBlock, SubscriptionValidTerm,
    SubscriptionStatusByType, SubscriptionUserRow
};
enum Signature { Bool0, Long0, Int0, Pointer0, BoolLong, BoolPointer, PointerPointer, PointerBool, PointerInt, BoolNullable, BoolStaticPointer, StaticBool0, SaveVoid, VoidPointer, LongPointer, VoidNoArgs, VoidBool, SaveSync3, SaveSync4 };
struct Binding {
    Group group = Pools; Action action = PoolOpened; Signature signature = Bool0;
    Method method, identity, repository_get, repository, force_hide, limit_reached, predicate;
    Field identity_field, object_field, close_at_field;
    std::string element, kind;
    HookSlot slot;
};
std::array<Binding, max_bindings> bindings;
std::size_t binding_count = 0;
struct SeasonMenu {
    Field groups, seasons, category, tab, data, requested, multi_shops, ui_instance;
    Method repository, cache, season_shop, season_label, season_title, shop_label, shop_id, shop_priority, shop_name;
    Method create_shop_entity, update_shop, ui_set, ui_refresh_shop_items, ui_update_focus;
    Method current, single_shop, multi_shop, single_constructor, multi_constructor, single_contains, multi_contains, array_value;
    void* single_owner = nullptr;
    void* multi_owner = nullptr;
    void* season_owner = nullptr;
    bool prepared = false;
    bool view_prepared = false;
} season_menu;
struct NullableLong { bool present; std::uint8_t padding[7]; std::int64_t value; };
static_assert(sizeof(NullableLong) == 16 && offsetof(NullableLong, value) == 8);
std::string identity(const Binding& binding, void* object) {
    if (binding.object_field.info) object = read<void*>(binding.object_field, object);
    if (!object) return {};
    return ascii_string(binding.identity_field.info ? read<void*>(binding.identity_field, object) : invoke(binding.identity, object));
}
bool local_matches(const Settings& config) {
    require_vm();
    const auto current = ascii_string(read<void*>(base_uri, nullptr));
    std::lock_guard<std::mutex> lock(origin_mutex);
    return !observed_origin.empty() && current == observed_base && observed_origin == config.origin;
}
std::shared_ptr<const Snapshot> candidate_scope(Group group, const Settings& config);
bool fast_group_ready(Group group) {
    const auto config = std::atomic_load(&settings);
    if (!config->enabled || !config->groups[group] || !group_available[group].load(std::memory_order_relaxed)) return false;
    const auto snapshot = std::atomic_load(&snapshots[group]);
    return snapshot && snapshot->origin == config->origin && snapshot->fresh(ticks());
}
// Subscription UI hooks are deliberately tied to the same verified local
// service boundary as the schedule hooks.  A stale or unobserved service must
// leave the game's original subscription/blocker result intact.
bool subscription_ready() {
    auto config = std::atomic_load(&settings);
    if (!config->enabled || !local_matches(*config)) return false;
    for (int group = 0; group < GroupCount; ++group)
        if (candidate_scope(static_cast<Group>(group), *config)) return true;
    return false;
}
bool official_subscription_product(const std::string& product) {
    return product == "com.heavenburnsred.subscription.lite1" ||
           product == "com.heavenburnsred.subscription.premium1" ||
           product == "115094001" || product == "115094002";
}
std::shared_ptr<const Snapshot> candidate_scope(Group group, const Settings& config) {
    if (!config.enabled || !config.groups[group] || !group_available[group].load()) return {};
    auto result = std::atomic_load(&snapshots[group]);
    if (!result || result->origin != config.origin || !result->fresh(ticks())) return {};
    return result;
}
std::shared_ptr<const Snapshot> scope(Group group) {
    auto config = std::atomic_load(&settings);
    auto result = candidate_scope(group, *config);
    return result && local_matches(*config) ? result : std::shared_ptr<const Snapshot>{};
}
std::int64_t now(const Snapshot& snapshot) {
    auto clock = std::atomic_load(&snapshots[Clock]);
    const auto current = ticks();
    return clock && clock->origin == snapshot.origin && clock->fresh(current) ? clock->now(current) : snapshot.now(current);
}
std::optional<std::pair<Rule, std::int64_t>> release_rule(const std::string& label) {
    if (label.empty() || label == "release.default") return {};
    auto config = std::atomic_load(&settings);
    // Inspect immutable ranges before accessing Unity. Unrelated release labels
    // are common during master-data loading and must keep a cheap original path.
    auto verified = [&](const Rule& rule, const Snapshot& snapshot) -> std::optional<std::pair<Rule, std::int64_t>> {
        return local_matches(*config) ? std::make_optional(std::make_pair(rule, now(snapshot))) : std::nullopt;
    };
    auto exchange = candidate_scope(Exchanges, *config);
    if (exchange) { auto item = exchange->releases.find(label); if (item != exchange->releases.end()) return verified(item->second, *exchange); }
    auto events = candidate_scope(Events, *config);
    if (events) {
        auto owner = events->event_releases.find(label);
        if (owner != events->event_releases.end()) {
            auto item = events->events.find(owner->second); if (item != events->events.end()) return verified(item->second, *events);
        }
    }
    auto pools = candidate_scope(Pools, *config);
    if (pools) {
        auto owners = pools->pool_releases.find(label);
        if (owners != pools->pool_releases.end()) for (const auto id : owners->second) {
            auto entry = pools->pools.find(id);
            if (entry != pools->pools.end() && entry->second.window.active(now(*pools))) return verified(entry->second.window, *pools);
        }
    }
    return {};
}
void fail(Group group, const std::string& why) {
    ++failures[group];
    std::lock_guard<std::mutex> lock(status_mutex);
    group_detail[group] = why;
}
// Forward declarations keep the wrappers' ARM64 ABI explicit.
bool bool_result(Binding&, void*, bool, void* = nullptr, std::int64_t = 0);
std::int64_t long_result(Binding&, void*, std::int64_t);
int int_result(Binding&, void*, int);
void* pointer_result(Binding&, void*, void*, void* = nullptr);
void* subscription_status_result(Binding&, void*, void*, int);
bool rebuild_season_menu(void*, void*);
bool rebuild_menu_state(void*, const char*, bool);
bool refresh_menu_view(void*);
std::int64_t menu_remaining(Binding&, void*, std::int64_t);
std::string quoted(const std::string&);
template<std::size_t Index, class Value, class Function, class Transform, class... Args>
Value after(void* object, void* method, Transform transform, Args... args) {
    auto& binding = bindings[Index];
    if (!bypass_depth && (!method || method == binding.method.info)) { ++hits[binding.group]; ++binding_hits[Index]; }
    auto permit = lifetime.acquire();
    Value original = reinterpret_cast<Function>(__atomic_load_n(&binding.slot.backup, __ATOMIC_ACQUIRE))(object, args..., method);
    if (!permit || bypass_depth || (method && method != binding.method.info)) return original;
    if (!fast_group_ready(binding.group)) return original;
    try {
        std::unique_lock<std::recursive_mutex> lock(game_mutex, std::try_to_lock);
        if (!lock.owns_lock() || !permit) return original;
        require_vm(); Value result = transform(binding, object, original);
        if (result != original) { ++changes[binding.group]; ++binding_changes[Index]; }
        return result;
    } catch (VmEnded&) { return original; }
    catch (const std::exception& error) { fail(binding.group, "运行时保持原结果：" + std::string(error.what())); return original; }
}
template<std::size_t I> bool bool0(void* self, void* info) { return after<I, bool, bool(*)(void*,void*)>(self,info,[](auto& b,void* s,bool r){return bool_result(b,s,r);}); }
template<std::size_t I> std::int64_t long0(void* self, void* info) { return after<I,std::int64_t,std::int64_t(*)(void*,void*)>(self,info,long_result); }
template<std::size_t I> int int0(void* self, void* info) { return after<I,int,int(*)(void*,void*)>(self,info,int_result); }
template<std::size_t I> void* categories0(void* self, void* info) {
    auto& binding = bindings[I];
    if (!bypass_depth && (!info || info == binding.method.info)) { ++hits[binding.group]; ++binding_hits[I]; }
    auto permit = lifetime.acquire();
    auto original = reinterpret_cast<void*(*)(void*,void*)>(__atomic_load_n(&binding.slot.backup,__ATOMIC_ACQUIRE));
    SeasonMenuCall call;
    const bool eligible = permit && call.outer && !bypass_depth && (!info || info == binding.method.info);
    if (eligible) {
        try {
            std::unique_lock<std::recursive_mutex> lock(game_mutex,std::try_to_lock);
            if (lock.owns_lock() && permit && rebuild_season_menu(self,nullptr)) { ++changes[binding.group]; ++binding_changes[I]; }
        } catch (VmEnded&) { }
        catch (const std::exception& error) {
            fail(binding.group, binding.action == MenuCreateShopEntity ? "季度商店实体保持原结果：" + std::string(error.what()) : "季度分类保持原结果：" + std::string(error.what()));
        }
    }
    return original(self,info);
}
template<std::size_t I> void* pointer0(void* self, void* info) {
    if (bindings[I].action == MenuCategories || bindings[I].action == MenuCreateShopEntity) return categories0<I>(self,info);
    return after<I,void*,void*(*)(void*,void*)>(self,info,[](auto& b,void* s,void* r){return pointer_result(b,s,r);});
}
template<std::size_t I> bool bool_long(void* self,std::int64_t id,void* info) { return after<I,bool,bool(*)(void*,std::int64_t,void*)>(self,info,[&](auto& b,void* s,bool r){return bool_result(b,s,r,nullptr,id);},id); }
template<std::size_t I> bool bool_pointer(void* self,void* item,void* info) { return after<I,bool,bool(*)(void*,void*,void*)>(self,info,[&](auto& b,void* s,bool r){return bool_result(b,s,r,item);},item); }
template<std::size_t I> void* pointer_pointer(void* self,void* predicate,void* info) { return after<I,void*,void*(*)(void*,void*,void*)>(self,info,[&](auto& b,void* s,void* r){return pointer_result(b,s,r,predicate);},predicate); }
template<std::size_t I> void* pointer_int(void* self,int type,void* info) { return after<I,void*,void*(*)(void*,int,void*)>(self,info,[&](auto& b,void* s,void* r){return subscription_status_result(b,s,r,type);},type); }
template<std::size_t I> void* pointer_bool(void* self,bool check,void* info) { return after<I,void*,void*(*)(void*,bool,void*)>(self,info,[](auto& b,void* s,void* r){return pointer_result(b,s,r);},check); }
template<std::size_t I> std::int64_t long_pointer(void* self,void* presenter,void* info) { return after<I,std::int64_t,std::int64_t(*)(void*,void*,void*)>(self,info,[&](auto& b,void*,std::int64_t r){return menu_remaining(b,presenter,r);},presenter); }
template<std::size_t I> void void_pointer(void* self,void* argument,void* info) {
    auto& binding = bindings[I];
    if (!bypass_depth && (!info || info == binding.method.info)) { ++hits[binding.group]; ++binding_hits[I]; }
    auto permit = lifetime.acquire();
    SeasonMenuCall call;
    if (binding.action == MenuInitializeUI && permit && call.outer && !bypass_depth && (!info || info == binding.method.info)) {
        try {
            std::unique_lock<std::recursive_mutex> lock(game_mutex,std::try_to_lock);
            if (lock.owns_lock() && permit && rebuild_season_menu(self,nullptr)) { ++changes[binding.group]; ++binding_changes[I]; }
        } catch (VmEnded&) { }
        catch (const std::exception& error) { fail(binding.group,"季度 UI 初始化保持原结果：" + std::string(error.what())); }
    }
    reinterpret_cast<void(*)(void*,void*,void*)>(__atomic_load_n(&binding.slot.backup,__ATOMIC_ACQUIRE))(self,argument,info);
    if (!permit || !call.outer || bypass_depth || (info && info != binding.method.info) || binding.action == MenuInitializeUI) return;
    try {
        std::unique_lock<std::recursive_mutex> lock(game_mutex,std::try_to_lock);
        if (!lock.owns_lock() || !permit) return;
        require_vm();
        if (rebuild_season_menu(self,argument)) { ++changes[binding.group]; ++binding_changes[I]; }
    } catch (VmEnded&) { }
    catch (const std::exception& error) { fail(binding.group,"季度菜单保持原结果：" + std::string(error.what())); }
}
template<std::size_t I> void void_no_args(void* self,void* info) {
    auto& binding=bindings[I];
    const bool matching=!info || info==binding.method.info;
    if(!bypass_depth && matching){++hits[binding.group];++binding_hits[I];}
    auto permit=lifetime.acquire();
    SeasonMenuCall call;
    reinterpret_cast<void(*)(void*,void*)>(__atomic_load_n(&binding.slot.backup,__ATOMIC_ACQUIRE))(self,info);
    if(!permit || !call.outer || bypass_depth || !matching)return;
    const char* context=binding.action==MenuLoadComplete?"季度 UI 加载保持原菜单：":"季度状态进入保持原菜单：";
    if(rebuild_menu_state(self,context,true)){
        ++changes[binding.group];++binding_changes[I];
    }
}
template<std::size_t I> void void_bool(void* self,bool rebuild,void* info) {
    auto& binding=bindings[I];
    const bool matching=!info || info==binding.method.info;
    if(!bypass_depth && matching){++hits[binding.group];++binding_hits[I];}
    auto permit=lifetime.acquire();
    SeasonMenuCall call;
    reinterpret_cast<void(*)(void*,bool,void*)>(__atomic_load_n(&binding.slot.backup,__ATOMIC_ACQUIRE))(self,rebuild,info);
    if(binding.action!=MenuUpdateShop || !rebuild || !permit || !call.outer || bypass_depth || !matching)return;
    if(rebuild_menu_state(self,"季度商店刷新保持原菜单：",true)){
        ++changes[binding.group];++binding_changes[I];
    }
}
template<std::size_t I> bool bool_nullable(void* self,NullableLong time,void* info) { return after<I,bool,bool(*)(void*,NullableLong,void*)>(self,info,[](auto& b,void* s,bool r){return bool_result(b,s,r);},time); }
template<std::size_t I> bool bool_static_pointer(void* label,void* info) {
    auto& binding=bindings[I]; if(!bypass_depth && (!info || info==binding.method.info))++hits[binding.group]; auto permit=lifetime.acquire();
    bool original=reinterpret_cast<bool(*)(void*,void*)>(__atomic_load_n(&binding.slot.backup,__ATOMIC_ACQUIRE))(label,info);
    if(!permit || bypass_depth || (info && info!=binding.method.info))return original;
    try { std::unique_lock<std::recursive_mutex> lock(game_mutex,std::try_to_lock);if(!lock.owns_lock() || !permit)return original;bool result=bool_result(binding,nullptr,original,label); if(result!=original)++changes[binding.group];return result; }
    catch(VmEnded&){return original;}catch(const std::exception& error){fail(binding.group,error.what());return original;}
}
template<std::size_t I> bool static_bool0(void* info) {
    auto& binding=bindings[I];
    if(!bypass_depth && (!info || info==binding.method.info)){++hits[binding.group];++binding_hits[I];}
    auto permit=lifetime.acquire();
    bool original=reinterpret_cast<bool(*)(void*)>(__atomic_load_n(&binding.slot.backup,__ATOMIC_ACQUIRE))(info);
    if(!permit || bypass_depth || (info && info!=binding.method.info))return original;
    try {
        std::unique_lock<std::recursive_mutex> lock(game_mutex,std::try_to_lock);
        if(!lock.owns_lock() || !permit)return original;
        require_vm();
        bool result=bool_result(binding,nullptr,original);
        if(result!=original){++changes[binding.group];++binding_changes[I];}
        return result;
    } catch(VmEnded&){return original;}
    catch(const std::exception& error){fail(binding.group,"运行时保持原结果："+std::string(error.what()));return original;}
}
// A verified real clock for NEW packet creation. This only reads immutable
// samples plus the actual BaseUri in this live game callback; it never takes the
// feature-wide game_mutex. Unrelated menu hooks cannot make protection fail open.
bool stamp_new_save(std::int64_t& time, bool& protect) {
    protect = false;
    const auto config = std::atomic_load(&settings);
    if (!config->enabled || !config->groups[Clock] || !group_available[Clock].load()) return false;
    if (!local_matches(*config)) return false;
    protect = true;
    const auto sample = candidate_scope(Clock, *config);
    const auto instant = ticks();
    if (!sample || instant < 0 || !sample->fresh(instant)) { ++save_clock_misses; return false; }
    const auto real = sample->real(instant);
    if (real < min_unix || real > max_unix) { ++save_clock_misses; return false; }
    last_calendar = time; time = real; last_saved = real;
    return true;
}
template<std::size_t I> bool save_sync3(void* self, bool force, void* trigger, std::int64_t time, void* info) {
    auto& binding = bindings[I]; auto permit = lifetime.acquire();
    const bool matching = !info || info == binding.method.info;
    if (permit && !bypass_depth && matching) {
        ++save_sync_calls; ++hits[Clock]; ++binding_hits[I];
        try {
            bool protect = false;
            if (stamp_new_save(time, protect)) { ++save_sync_corrected; ++changes[Clock]; ++binding_changes[I]; }
            else if (protect) {
                // Sync returns false without consuming dirty deltas/creating a packet.
                // Never call addPushPackets with a known local future calendar stamp.
                ++save_sync_deferred; return false;
            }
        } catch (VmEnded&) { return false; }
        catch (const std::exception&) { ++save_sync_deferred; return false; }
    } else if (permit && !bypass_depth && !matching) ++save_info_mismatches;
    return reinterpret_cast<bool(*)(void*,bool,void*,std::int64_t,void*)>(__atomic_load_n(&binding.slot.backup,__ATOMIC_ACQUIRE))(self,force,trigger,time,info);
}
template<std::size_t I> bool save_sync4(void* self, bool force, void* trigger, std::int64_t time, int threshold, void* info) {
    auto& binding = bindings[I]; auto permit = lifetime.acquire();
    const bool matching = !info || info == binding.method.info;
    if (permit && !bypass_depth && matching) {
        ++save_sync_calls; ++hits[Clock]; ++binding_hits[I];
        try {
            bool protect = false;
            if (stamp_new_save(time, protect)) { ++save_sync_corrected; ++changes[Clock]; ++binding_changes[I]; }
            else if (protect) { ++save_sync_deferred; return false; }
        } catch (VmEnded&) { return false; }
        catch (const std::exception&) { ++save_sync_deferred; return false; }
    } else if (permit && !bypass_depth && !matching) ++save_info_mismatches;
    return reinterpret_cast<bool(*)(void*,bool,void*,std::int64_t,int,void*)>(__atomic_load_n(&binding.slot.backup,__ATOMIC_ACQUIRE))(self,force,trigger,time,threshold,info);
}
template<std::size_t I> void save_void(void* self,void* deltas,void* trigger,std::int64_t time,int threshold,std::uint16_t* id0,std::uint16_t* id1,void* info) {
    auto& binding=bindings[I]; auto permit=lifetime.acquire();
    if(permit && !bypass_depth && (!info || info==binding.method.info)) {
        ++hits[Clock]; ++binding_hits[I];
        try { bool protect=false; if(stamp_new_save(time,protect)){++saved_packets;++changes[Clock];++binding_changes[I];} }
        catch(VmEnded&){}catch(const std::exception&){++save_clock_misses;}
    }
    // This is new creation only. Loaded/queued/retried Packet.time is never edited.
    reinterpret_cast<void(*)(void*,void*,void*,std::int64_t,int,std::uint16_t*,std::uint16_t*,void*)>(__atomic_load_n(&binding.slot.backup,__ATOMIC_ACQUIRE))(self,deltas,trigger,time,threshold,id0,id1,info);
}
template<std::size_t... I> auto replacements(Signature signature,std::index_sequence<I...>) {
    switch(signature){
        case Bool0:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(bool0<I>)...};
        case Long0:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(long0<I>)...};
        case Int0:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(int0<I>)...};
        case Pointer0:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(pointer0<I>)...};
        case BoolLong:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(bool_long<I>)...};
        case BoolPointer:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(bool_pointer<I>)...};
        case PointerPointer:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(pointer_pointer<I>)...};
        case PointerInt:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(pointer_int<I>)...};
        case PointerBool:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(pointer_bool<I>)...};
        case BoolNullable:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(bool_nullable<I>)...};
        case BoolStaticPointer:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(bool_static_pointer<I>)...};
        case StaticBool0:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(static_bool0<I>)...};
        case SaveSync3:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(save_sync3<I>)...};
        case SaveSync4:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(save_sync4<I>)...};
        case SaveVoid:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(save_void<I>)...};
        case VoidPointer:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(void_pointer<I>)...};
        case LongPointer:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(long_pointer<I>)...};
        case VoidNoArgs:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(void_no_args<I>)...};
        case VoidBool:return std::array<void*,sizeof...(I)>{reinterpret_cast<void*>(void_bool<I>)...};
    }
    return std::array<void*,sizeof...(I)>{};
}

std::int64_t pack_id(void* product) {
    void* master = read<void*>(product_master, product);
    return master && read<int>(master_type, master) == 1 ? read<std::int64_t>(master_id, master) : 0;
}
bool pack_active(const Pack& pack, std::int64_t time) { return pack.active && !pack.sold_out && (!pack.open || time >= pack.open) && (!pack.close || time <= pack.close); }
bool blocked(void* object, bool limited = false) {
    if (limited) object = invoke(limited_shop_get, object);
    if (!object) return true;
    void* blocker = invoke(blocker_get, object);
    if (!blocker) return false;
    bool show = false; void* args[] = {&show}; return number<bool>(blocker_check, blocker, args);
}
std::string exchange_identity(const Binding& binding, void* object, const Snapshot& snapshot) {
    auto label = identity(binding, object);
    if (snapshot.shops.count(label) || binding.kind != "limited") return label;
    void* shop = invoke(limited_shop_get, object);
    if (!shop) return label;
    auto owner = api.object_class(shop);
    Resolver resolver(api, memory);
    return ascii_string(invoke(resolver.method(owner, "get_label", "System.String"), shop));
}
bool bool_result(Binding& binding, void* object, bool original, void* argument, std::int64_t id) {
    if (binding.action == SubscriptionBlockerRepository) {
        if (!subscription_ready() || !argument) return original;
        return ascii_string(argument) == "blocker.Subscription" ? false : original;
    }
    if (binding.action == SubscriptionBlocker) {
        if (!subscription_ready() || !original) return original;
        return identity(binding, object) == "blocker.Subscription" ? false : original;
    }
    if (binding.action == SubscriptionPresenterBlock) {
        return subscription_ready() ? false : original;
    }
    if (binding.action == SubscriptionValidTerm) {
        if (original || !subscription_ready() || !argument) return original;
        const auto product = identity(binding, argument);
        return official_subscription_product(product) ? true : original;
    }
    if(binding.action==WaveIsOpen){
        auto current=scope(binding.group);if(!current || original)return original;
        const auto time=now(*current);
        for(const auto& entry:current->events)if(entry.second.kind=="wave" && entry.second.active(time))return true;
        return original;
    }
    if (binding.action == ReleaseOpened || binding.action == ReleaseClosed || binding.action == ReleaseRepo) {
        const auto label = binding.action == ReleaseRepo ? ascii_string(argument) : identity(binding, object);
        auto rule = release_rule(label);
        return rule ? binding.action == ReleaseClosed ? rule->first.expired(rule->second) : rule->first.active(rule->second) : original;
    }
    auto current = scope(binding.group);
    if (!current) return original;
    const auto time = now(*current);
    if (binding.group == Pools) {
        if (binding.action != PoolActive) id = number<std::int64_t>(binding.identity, object);
        auto entry = current->pools.find(id);
        if (entry == current->pools.end()) return original;
        const bool active = entry->second.window.active(time);
        if (binding.action == PoolExpired) return entry->second.window.expired(time);
        return active;
    }
    if (binding.group == Packs) {
        if (binding.action == PackRepo) { void* args[] = {argument}; object = invoke(binding.repository_get, object, args); }
        if (!object) return original;
        auto entry = current->packs.find(pack_id(object));
        if (entry == current->packs.end()) return original;
        if (entry->second.sold_out) return binding.action == PackHidden ? original : false;
        if (!pack_active(entry->second, time)) return entry->second.active && binding.action != PackHidden ? false : original;
        return binding.action == PackHidden ? entry->second.close == 0 : true;
    }
    const auto label = binding.group == Exchanges && binding.action != ItemOpened && binding.action != SeasonOpened ?
        exchange_identity(binding, object, *current) : identity(binding, object);
    if (binding.group == Events) {
        auto entry = current->events.find(label);
        if (entry == current->events.end() || (binding.kind == "wave" && entry->second.kind != "wave")) return original;
        if (binding.action == EventCanChallenge) return original || entry->second.active(time);
        // The actual WaveBattleTopState requires ranking && !collection &&
        // !result to permit a challenge. Collection means score aggregation,
        // and makes GetStartButtonTitle display the statistics phase.
        if (binding.action == WaveCollection) return false;
        return binding.action == EventResult ? entry->second.expired(time) : entry->second.active(time);
    }
    if (binding.action == ItemOpened) { bool open = false; return current->item_verdict(label, time, open) ? open : original; }
    auto entry = current->shops.find(label);
    if (entry == current->shops.end()) return original;
    if (binding.action == ExchangeExpired) return entry->second.expired(time);
    void* shop = binding.action == SeasonOpened ? invoke(binding.predicate, object) : object;
    const bool active = entry->second.active(time) && !blocked(shop, binding.kind == "limited");
    if (binding.action == ExchangeDisplayed && entry->second.mode == Automatic && active) return original;
    return active;
}
std::int64_t long_result(Binding& binding, void* object, std::int64_t original) {
    if (binding.action == ReleaseOpenAt || binding.action == ReleaseCloseAt) {
        auto rule = release_rule(identity(binding, object));
        if (!rule) return original;
        const auto& window = rule->first;
        const auto time = rule->second;
        if (window.mode == Automatic) return original;
        if (binding.action == ReleaseOpenAt) return window.open;
        if (window.mode == Closed) {
            std::int64_t close = time - 1;
            if (binding.close_at_field.info) api.field_set(object, binding.close_at_field.info, &close);
            return close;
        }
        // A release with an original closing date still has isCloseAtExist=true.
        // An unbounded override therefore needs a future date, not zero.
        std::int64_t close = window.close ? window.close : std::min<std::int64_t>(max_unix, time + 30LL * 86400);
        // Some encounter checks read this readonly field inline, bypassing
        // both DomainRelease.GetCloseAt and DomainRelease.IsClosed hooks.
        if (binding.close_at_field.info) api.field_set(object, binding.close_at_field.info, &close);
        return close;
    }
    auto current = scope(binding.group); if (!current) return original;
    const auto time = now(*current);
    if (binding.action == CalendarUnix || binding.action == CalendarDate) {
        if (read<std::int64_t>(fixed_time, nullptr) > 0) return original;
        if (binding.action == CalendarUnix) return time;
        constexpr std::uint64_t epoch = 621355968000000000ULL, utc = 0x4000000000000000ULL;
        const auto date = static_cast<std::uint64_t>(time) * 10000000ULL + epoch;
        return static_cast<std::int64_t>(date | utc);
    }
    if (binding.group == Pools) {
        auto entry = current->pools.find(number<std::int64_t>(binding.identity, object));
        if (entry == current->pools.end()) return original;
        const auto& rule = entry->second.window;
        // Automatic pools already have their live schedule represented by the
        // game's timestamps. Keep both values untouched so the fallback used
        // for manual open windows cannot lock the countdown to thirty days.
        if (rule.mode == Automatic) return original;
        if (binding.action == PoolOpenAt) return rule.open ? std::min(original, rule.open) : 0;
        if (rule.mode == Closed) return time - 1;
        // Keep compatibility with automatic rows that carry a custom window
        // with no closing bound. The native close timestamp remains authoritative.
        if (entry->second.automatic && rule.close == 0) return original;
        return rule.close ? rule.close : std::max<std::int64_t>(original, time + 30LL * 86400);
    }
    if (binding.group == Packs) {
        auto entry = current->packs.find(pack_id(object));
        if (entry == current->packs.end() || !pack_active(entry->second, time)) return original;
        if (binding.action == PackOpenAt) return entry->second.open > 0 && original > entry->second.open ? entry->second.open : original;
        return entry->second.close > 0 ? entry->second.close : original;
    }
    const auto label = binding.group == Exchanges && binding.action != SeasonClose ? exchange_identity(binding, object, *current) : identity(binding, object);
    const auto& rules = binding.group == Events ? current->events : current->shops;
    auto entry = rules.find(label); return entry == rules.end() ? original : entry->second.display_close(time);
}
int int_result(Binding& binding, void* object, int original) {
    auto current = scope(binding.group); if (!current) return original;
    if (binding.action == PackLimitedCount) {
        // Android SDK IDs are labels (com.heavenburnsred.*), not numeric
        // master IDs. Match the verified scope's explicit alias, never guess.
        return current->pack_remaining(identity(binding, object), original);
    }
    const auto time = now(*current); const auto label = binding.action == ItemRemaining ? identity(binding, object) : exchange_identity(binding, object, *current);
    if (binding.action != ItemRemaining) {
        auto entry = current->shops.find(label); return entry == current->shops.end() ? original : entry->second.remaining(time);
    }
    auto owners = current->item_owners.find(label); if (owners == current->item_owners.end()) return original;
    int remaining = 0; bool matched = false;
    for (const auto& owner : owners->second) {
        auto entry = current->shops.find(owner);
        if (entry != current->shops.end() && entry->second.mode != Automatic && entry->second.active(time)) { remaining = std::max(remaining, entry->second.remaining(time)); matched = true; }
    }
    return matched ? remaining : original;
}
Method collection_method(void* owner, const std::string& name, const std::string& result, const std::vector<std::string>& parameters = {}) {
    Resolver resolver(api, memory); Method found; void* iterator = nullptr; bool ended = false;
    for (std::size_t index = 0; index < 4096; ++index) {
        void* item = api.class_methods(owner, &iterator); if (!item) { ended = true; break; }
        const char* actual = api.method_name(item);
        if (!actual || name != actual || api.method_param_count(item) != parameters.size()) continue;
        helper::Declaration declaration; declaration.name = actual; declaration.result = resolver.type(api.method_return(item));
        declaration.flags = api.method_flags(item, nullptr); declaration.exact_owner = api.method_class(item) == owner;
        declaration.generic = api.method_generic(item); declaration.inflated = api.method_inflated(item);
        for (std::size_t i = 0; i < parameters.size(); ++i) declaration.parameters.push_back(resolver.type(api.method_param(item, i)));
        if (!helper::matches(declaration, name, result.empty() ? declaration.result : result, parameters, false, true)) continue;
        if (found.info) throw std::runtime_error("集合方法有歧义：" + name);
        void* entry = nullptr; std::memcpy(&entry, item, sizeof(entry));
        if (!memory.contains(entry, 4, true)) throw std::runtime_error("集合方法入口不属于当前 ELF");
        found = {item, entry, owner, false, name, false};
    }
    if (!ended || !found.info) throw std::runtime_error("缺少集合方法：" + name);
    return found;
}
struct Collection {
    struct Owner { };
    void* owner;
    Method count, item, add, constructor;
    explicit Collection(void* list, const std::string& element) : Collection(api.object_class(list),element,Owner{}) { }
    Collection(void* type, const std::string& element, Owner) : owner(type) {
        require_vm();
        const char* name = api.class_name(owner); const char* space = api.class_namespace(owner);
        if (!name || !space || std::string(space) != "System.Collections.Generic" || (std::string(name) != "List`1" && std::string(name) != "List")) throw std::runtime_error("返回对象不是实际 List");
        count = collection_method(owner, "get_Count", "System.Int32"); item = collection_method(owner, "get_Item", element, {"System.Int32"});
        add = collection_method(owner, "Add", "System.Void", {element}); constructor = collection_method(owner, ".ctor", "System.Void");
    }
    std::vector<void*> values(void* list) {
        int size = number<int>(count, list); if (size < 0 || size > 16384) throw std::runtime_error("集合数量无效");
        std::vector<void*> result;
        for (int i = 0; i < size; ++i) { void* args[] = {&i}; result.push_back(invoke(item, list, args)); }
        return result;
    }
    void* clone(const std::vector<void*>& values) {
        void* result = object_new(owner); require_vm(); if (!result) throw std::runtime_error("集合创建失败");
        Root root(result); invoke(constructor, root.get());
        for (void* value : values) { void* args[] = {value}; invoke(add, root.get(), args); }
        return root.get();
    }
};
void* get_by_label(const Method& getter, void* repository, const std::string& label) {
    void* value = string_new(label.c_str()); require_vm(); Root root(value); void* args[] = {root.get()}; return invoke(getter, repository, args);
}
bool predicate_accepts(void* predicate, void* item, const std::string& element) {
    if (!predicate) return true;
    const auto invoke_method = collection_method(api.object_class(predicate), "Invoke", "System.Boolean", {element});
    void* args[] = {item}; return number<bool>(invoke_method, predicate, args);
}
std::u16string display_string(void* text) {
    require_vm();
    if (!text) return {};
    const auto size = api.string_length(text);
    if (size < 0 || size > 1024) throw std::runtime_error("季度名称长度无效");
    const auto* value = api.string_chars(text);
    if (!value && size) throw std::runtime_error("季度名称内容为空");
    return size ? std::u16string(value,value + size) : std::u16string{};
}
std::u16string last_title_line(const std::u16string& text) {
    auto lines = std::vector<std::u16string>{};
    std::size_t start = 0;
    for (;;) {
        const auto end = text.find(u'\n',start);
        auto line = text.substr(start,end == std::u16string::npos ? end : end - start);
        const auto first = line.find_first_not_of(u" \t\r"), last = line.find_last_not_of(u" \t\r");
        if (first != std::u16string::npos) lines.push_back(line.substr(first,last - first + 1));
        if (end == std::u16string::npos) return lines.empty() ? std::u16string{} : lines.back();
        start = end + 1;
    }
}
bool multi_presenter(void* presenter) {
    require_vm();
    if (!presenter) throw std::runtime_error("季度菜单包含空 presenter");
    auto owner = api.object_class(presenter);
    if (api.assignable(season_menu.multi_owner,owner)) return true;
    if (api.assignable(season_menu.single_owner,owner)) return false;
    throw std::runtime_error("季度菜单 presenter 类型尚未支持");
}
void* presenter_shop(void* presenter) { return invoke(multi_presenter(presenter) ? season_menu.multi_shop : season_menu.single_shop,presenter); }
std::string shop_label(void* shop) { return ascii_string(invoke(season_menu.shop_label,shop)); }
std::vector<void*> all_seasons(std::vector<std::unique_ptr<Root>>& retained) {
    auto keep = [&](void* value) { retained.push_back(std::make_unique<Root>(value)); return value; };
    auto repository = keep(invoke(season_menu.repository,nullptr));
    auto cache = keep(invoke(season_menu.cache,repository));
    if (!cache) throw std::runtime_error("季度目录为空");
    // FindAll has an inline IsOpened filter even with a null predicate. Copy
    // the cache values so old scheduled seasons retain their domain objects.
    auto getter = collection_method(api.object_class(cache),"get_Values","");
    auto values_type = class_from_type(api.method_return(getter.info));
    const char* name = values_type ? api.class_name(values_type) : nullptr;
    const char* space = values_type ? api.class_namespace(values_type) : nullptr;
    Resolver resolver(api,memory);
    auto type = resolver.type(api.method_return(getter.info));
    // IL2CPP exposes Dictionary.ValueCollection with different class-name
    // qualification across Android metadata builds. Keep the semantic type
    // check below strict while accepting either qualified runtime spelling.
    if (!name || !space || std::string(name).find("ValueCollection") == std::string::npos ||
        type.find("System.String") == std::string::npos || type.find("Lily.DomainSeason") == std::string::npos) throw std::runtime_error("季度字典值集合类型不匹配");
    auto values = keep(invoke(getter,cache));
    check_owner(values,values_type);
    auto count = collection_method(values_type,"get_Count","System.Int32");
    int size = number<int>(count,values);
    if (size < 0 || size > 4096) throw std::runtime_error("季度目录数量无效");
    auto array = keep(array_new(season_menu.season_owner,static_cast<std::uintptr_t>(size)));
    require_vm();
    if (!array) throw std::runtime_error("季度目录数组创建失败");
    auto copy = collection_method(values_type,"CopyTo","System.Void",{"Lily.DomainSeason[]","System.Int32"});
    int zero = 0; void* args[] = {array,&zero}; invoke(copy,values,args);
    std::vector<void*> result;
    for (int i = 0; i < size; ++i) { void* index[] = {&i}; result.push_back(invoke(season_menu.array_value,array,index)); }
    return result;
}
bool rebuild_season_menu(void* state, void* data) {
    if (!season_menu_available.load()) return false;
    auto current = scope(Exchanges);
    if (!current || std::none_of(current->shops.begin(),current->shops.end(),[](const auto& item){return item.second.kind == "season";})) return false;
    Root state_root(state);
    if (!data && season_menu.data.info) data = read<void*>(season_menu.data,state);
    Root data_root(data);
    Root original(read<void*>(season_menu.groups,state)), native_seasons(read<void*>(season_menu.seasons,state));
    if (!original.get() || !native_seasons.get()) return false;
    const auto time = now(*current);
    Collection outer(original.get(),"System.Collections.Generic.List<Lily.IDomainShopPresenter>");
    Collection season_list(native_seasons.get(),"Lily.DomainSeason");
    for (void* season : season_list.values(native_seasons.get())) {
        const auto label = ascii_string(invoke(season_menu.season_label,season));
        auto entry = current->shops.find(label);
        if (entry == current->shops.end() || entry->second.kind != "season") return false;
    }
    std::string selected = data_root.get() ? ascii_string(read<void*>(season_menu.requested,data_root.get())) : std::string{};
    if (selected.empty()) { auto presenter = invoke(season_menu.current,state); if (presenter) selected = shop_label(presenter_shop(presenter)); }
    std::vector<std::unique_ptr<Root>> retained;
    auto keep = [&](void* value) { retained.push_back(std::make_unique<Root>(value)); return value; };
    auto available = [&](void* shop) {
        auto entry = current->shops.find(shop_label(shop));
        return entry == current->shops.end() || (entry->second.kind != "season" && entry->second.active(time) && !blocked(shop));
    };
    auto filter = [&](void* presenter) -> void* {
        if (!multi_presenter(presenter)) return available(presenter_shop(presenter)) ? presenter : nullptr;
        auto list = read<void*>(season_menu.multi_shops,presenter);
        if (!list) throw std::runtime_error("复合交换所目录为空");
        Collection shops(list,"Lily.DomainShop");
        auto source = shops.values(list); std::vector<void*> kept;
        for (void* shop : source) if (available(shop)) kept.push_back(shop);
        if (kept.empty()) return nullptr;
        if (kept == source) return presenter;
        auto replacement = keep(shops.clone(kept));
        auto result = keep(object_new(season_menu.multi_owner));
        void* args[] = {replacement}; invoke(season_menu.multi_constructor,result,args); return result;
    };
    std::vector<std::vector<void*>> groups;
    auto group_type = class_from_type(api.method_return(outer.item.info));
    Collection inner(group_type,"Lily.IDomainShopPresenter",Collection::Owner{});
    for (void* group : outer.values(original.get())) {
        std::vector<void*> kept;
        for (void* presenter : inner.values(group)) if (auto value = filter(presenter)) kept.push_back(value);
        if (!kept.empty()) groups.push_back(std::move(kept));
    }
    struct Scheduled { void* shop; void* presenter; std::int64_t id; };
    std::vector<Scheduled> scheduled;
    std::map<std::string,std::u16string> names;
    for (void* season : all_seasons(retained)) {
        const auto label = ascii_string(invoke(season_menu.season_label,season));
        auto entry = current->shops.find(label);
        if (entry == current->shops.end() || entry->second.kind != "season" || !entry->second.active(time)) continue;
        auto shop = invoke(season_menu.season_shop,season);
        if (!shop || shop_label(shop) != label || blocked(shop)) continue;
        if (names.count(label)) throw std::runtime_error("季度目录身份重复");
        auto title = last_title_line(display_string(invoke(season_menu.season_title,season)));
        auto name = display_string(invoke(season_menu.shop_name,shop));
        if (!title.empty()) name += u"（" + title + u"）";
        names.emplace(label,std::move(name));
        auto presenter = keep(object_new(season_menu.single_owner));
        void* args[] = {shop}; invoke(season_menu.single_constructor,presenter,args);
        scheduled.push_back({shop,presenter,number<std::int64_t>(season_menu.shop_id,shop)});
    }
    std::stable_sort(scheduled.begin(),scheduled.end(),[](const auto& left,const auto& right){return left.id > right.id;});
    for (const auto& season : scheduled) groups.push_back({season.presenter});
    if (groups.empty()) return false;
    std::map<void*,int> priority;
    for (const auto& group : groups) priority[group.front()] = number<int>(season_menu.shop_priority,presenter_shop(group.front()));
    std::stable_sort(groups.begin(),groups.end(),[&](const auto& left,const auto& right){return priority.at(left.front()) < priority.at(right.front());});
    int category = 0, tab = 0; bool found = false;
    Root requested(selected.empty() ? nullptr : string_new(selected.c_str()));
    std::vector<void*> replacements;
    for (std::size_t i = 0; i < groups.size(); ++i) {
        for (std::size_t j = 0; j < groups[i].size(); ++j) {
            auto presenter = groups[i][j];
            if (!found && requested.get()) {
                void* args[] = {requested.get()};
                if (number<bool>(multi_presenter(presenter) ? season_menu.multi_contains : season_menu.single_contains,presenter,args)) {
                    category = static_cast<int>(i); tab = static_cast<int>(j); found = true;
                }
            }
        }
        replacements.push_back(keep(inner.clone(groups[i])));
    }
    std::ostringstream report_stream;
    report_stream << "{\"categoryCount\":" << groups.size()
        << ",\"seasonCount\":" << scheduled.size()
        << ",\"requested\":" << quoted(selected)
        << ",\"selected\":" << quoted(shop_label(presenter_shop(groups[category][tab]))) << '}';
    auto report = report_stream.str();
    auto replacement = std::make_unique<Root>(outer.clone(replacements));
    if (!scope(Exchanges) || !current->fresh(ticks())) return false;
    void* replacement_value = replacement->get();
    // The rebuilt menu gives every open season its own singleton category,
    // matching the Steam implementation.  The native two-tab season UI is
    // incompatible with singleton categories: selecting its "previous"
    // tab would set tabIndex to 1 and make get_currentShop() index past the
    // only presenter.  Clear the UI-only season list so native code does not
    // expose that stale current/previous selector.
    auto replacement_seasons = std::make_unique<Root>(season_list.clone({}));
    if (!replacement_seasons->get()) throw std::runtime_error("季度标签列表创建失败");
    // Keep the rebuilt category graph rooted after this callback returns.
    // il2cpp_field_set_value takes the object pointer directly for reference
    // fields; value types continue to receive a pointer to their bytes.
    int previous_category=read<int>(season_menu.category,state);
    int previous_tab=read<int>(season_menu.tab,state);
    try {
        api.field_set(state,season_menu.groups.info,replacement_value);
        if (read<void*>(season_menu.groups,state) != replacement_value) throw std::runtime_error("季度分类字段回读不一致");
        api.field_set(state,season_menu.seasons.info,replacement_seasons->get());
        if (read<void*>(season_menu.seasons,state) != replacement_seasons->get()) throw std::runtime_error("季度标签字段回读不一致");
        api.field_set(state,season_menu.category.info,&category);
        api.field_set(state,season_menu.tab.info,&tab);
    } catch (...) {
        try {
            api.field_set(state,season_menu.groups.info,original.get());
            api.field_set(state,season_menu.seasons.info,native_seasons.get());
            api.field_set(state,season_menu.category.info,&previous_category);
            api.field_set(state,season_menu.tab.info,&previous_tab);
        } catch (...) { }
        throw;
    }
    season_groups_root.swap(replacement);
    season_names = std::move(names);
    { std::lock_guard<std::mutex> lock(status_mutex); season_menu_state = std::move(report); }
    return true;
}
bool rebuild_menu_state(void* state,const char* context,bool refresh) {
    try {
        std::unique_lock<std::recursive_mutex> lock(game_mutex,std::try_to_lock);
        if(!lock.owns_lock() || !lifetime.ready())return false;
        if(!rebuild_season_menu(state,nullptr))return false;
        if(refresh){
            bool rebuild=true;void* arguments[]={&rebuild};
            Bypass bypass;
            invoke(season_menu.update_shop,state,arguments);
            // The 6.14.0 menu creates its UI entity before the lifecycle
            // callback rebuilds categoryShopListList. UpdateShop refreshes
            // labels and counters but can retain the old product entity on
            // the first entry. Recreate that entity and push it into the
            // already-bound UI instance, matching the native category tap
            // path. Older clients without this UI surface keep the existing
            // UpdateShop-only fallback above.
            if (season_menu.view_prepared && refresh_menu_view(state)) ++season_menu_view_refreshes;
        }
        return true;
    }catch(VmEnded&){return false;}
    catch(const std::exception& error){fail(Exchanges,std::string(context)+error.what());return false;}
}
bool refresh_menu_view(void* state) {
    if (!season_menu.view_prepared) return false;
    auto ui = read<void*>(season_menu.ui_instance,state);
    if (!ui) return false;
    Root ui_root(ui);
    auto entity = invoke(season_menu.create_shop_entity,state);
    if (!entity) throw std::runtime_error("季度商品实体为空");
    Root entity_root(entity);
    void* arguments[] = {entity};
    invoke(season_menu.ui_set,ui,arguments);
    invoke(season_menu.ui_refresh_shop_items,ui);
    invoke(season_menu.ui_update_focus,ui);
    return true;
}
std::int64_t menu_remaining(Binding& binding, void* presenter, std::int64_t original) {
    if (!presenter || !season_menu_available.load()) return original;
    auto current = scope(binding.group); if (!current) return original;
    Root root(presenter);
    auto entry = current->shops.find(shop_label(presenter_shop(root.get())));
    return entry == current->shops.end() ? original : static_cast<std::int64_t>(entry->second.remaining(now(*current))) * 10000000LL;
}
void* pointer_result(Binding& binding, void* object, void* original, void* predicate) {
    if (binding.action == SubscriptionUserRow) {
        if (!predicate) return original;
        const auto product = ascii_string(predicate);
        const char* canonical = subscription_status_fallback_key(product, original != nullptr, subscription_ready());
        if (!canonical) return original;
        Root key(string_new(canonical));
        void* arguments[] = {key.get()};
        auto fallback = invoke(binding.repository, object, arguments);
        if (fallback) {
            return fallback;
        }
        return original;
    }
    auto current = scope(binding.group); if (!current) return original;
    const auto time = now(*current);
    if(binding.action==ReleaseGet){
        if(!original || !binding.close_at_field.info)return original;
        const auto label=ascii_string(predicate);
        auto rule=release_rule(label);
        if(!rule || !rule->first.active(rule->second) || identity(binding,original)!=label)return original;
        if (rule->first.mode == Automatic) return original;
        auto close=rule->first.close?rule->first.close:std::min<std::int64_t>(max_unix,rule->second+30LL*86400);
        api.field_set(original,binding.close_at_field.info,&close);
        if(read<std::int64_t>(binding.close_at_field,original)!=close)throw std::runtime_error("release closeAt 写入回读不匹配");
        return original;
    }
    if (binding.action == MenuName) {
        if (!season_menu_available.load()) return original;
        const auto label = identity(binding,object);
        auto entry = current->shops.find(label);
        auto name = season_names.find(label);
        if (entry == current->shops.end() || entry->second.kind != "season" || !entry->second.active(time) || name == season_names.end()) return original;
        auto result = string_new_utf16(name->second.data(),static_cast<std::int32_t>(name->second.size()));
        require_vm(); return result ? result : original;
    }
    if (binding.action == WaveRanking) {
        const auto label = ascii_string(predicate);
        auto entry = current->events.find(label);
        if (original || entry == current->events.end() || entry->second.kind != "wave" || !entry->second.active(time)) return original;
        // GetOrNull filters out old ranking seasons. Get takes the actual wave
        // label; validate the returned object's owner before supplying it.
        Root self_root(object);
        void* result = get_by_label(binding.repository_get, self_root.get(), label);
        Root result_root(result);
        return result && identity(binding, result_root.get()) == label ? result_root.get() : original;
    }
    if (binding.action == PackTerm) {
        auto entry = current->packs.find(pack_id(object));
        return entry != current->packs.end() && pack_active(entry->second, time) && entry->second.close > 0 && original && api.string_length(original) > 0 ? string_new("") : original;
    }
    if (binding.action == EventCurrent) {
        if (original) { auto entry = current->events.find(identity(binding, original)); if (entry == current->events.end() || entry->second.active(time)) return original; }
        const std::pair<const std::string, Rule>* best = nullptr;
        for (const auto& entry : current->events) if (entry.second.kind == binding.kind && entry.second.active(time) && (!best || entry.second.priority > best->second.priority)) best = &entry;
        return best ? get_by_label(binding.repository_get, object, best->first) : nullptr;
    }
    if (!original) return original;
    Root original_root(original), self_root(object), predicate_root(predicate);
    Collection collection(original_root.get(), binding.element);
    auto source = collection.values(original_root.get()); std::vector<void*> output; std::set<std::string> existing;
    std::vector<std::unique_ptr<Root>> candidates;
    auto key_of = [&](void* item) { return binding.group == Pools ? std::to_string(number<std::int64_t>(binding.identity, item)) : binding.action == ExchangeList ? exchange_identity(binding, item, *current) : identity(binding, item); };
    std::string shop_label;
    if (binding.action == ItemList) {
        shop_label = ascii_string(invoke(binding.predicate, object));
        auto rule = current->shops.find(shop_label);
        if (rule == current->shops.end() || rule->second.mode == Automatic) return original;
        if (!rule->second.active(time) || blocked(object)) return source.empty() ? original : collection.clone({});
    }
    for (void* item : source) {
        if (!item) { output.push_back(item); continue; }
        const auto key = key_of(item); bool keep = true;
        if (binding.group == Pools) { auto entry = current->pools.find(integer(key, 1)); if (entry != current->pools.end()) keep = entry->second.window.active(time); }
        else if (binding.group == Events) { auto entry = current->events.find(key); if (entry != current->events.end()) keep = entry->second.active(time); }
        else if (binding.action == ExchangeList) { auto entry = current->shops.find(key); if (entry != current->shops.end()) keep = entry->second.active(time) && !blocked(item, binding.kind == "limited"); }
        else if (binding.action == ItemList) { auto entry = current->item_owners.find(key); keep = entry != current->item_owners.end() && entry->second.count(shop_label) && number<bool>(binding.force_hide, item); }
        if (keep) { output.push_back(item); existing.insert(key); }
    }
    void* repository = binding.repository.info ? invoke(binding.repository, nullptr) : object;
    Root repository_root(repository);
    auto append = [&](const std::string& key, void* value) {
        if (!value || existing.count(key)) return;
        candidates.push_back(std::make_unique<Root>(value));
        if (!predicate_accepts(predicate_root.get(), value, binding.element)) return;
        output.push_back(value); existing.insert(key);
    };
    if (binding.group == Pools) {
        for (const auto& entry : current->pools) {
            if (!entry.second.window.active(time) || existing.count(std::to_string(entry.first))) continue;
            auto id = entry.first; void* args[] = {&id}; void* item = invoke(binding.repository_get, repository_root.get(), args);
            if (!item) continue;
            if (entry.second.automatic && (number<bool>(binding.limit_reached, item) || number<bool>(binding.force_hide, item))) continue;
            append(std::to_string(id), item);
        }
    } else if (binding.group == Events) {
        for (const auto& entry : current->events) if (entry.second.kind == binding.kind && entry.second.active(time) && !existing.count(entry.first)) append(entry.first, get_by_label(binding.repository_get, repository_root.get(), entry.first));
    } else if (binding.action == ExchangeList) {
        for (const auto& entry : current->shops) {
            if (entry.second.kind != binding.kind || entry.second.mode == Automatic || !entry.second.active(time) || existing.count(entry.first)) continue;
            void* item = get_by_label(binding.repository_get, repository_root.get(), entry.first);
            if (item && !blocked(item, binding.kind == "limited")) append(entry.first, item);
        }
    } else if (binding.action == ItemList) {
        for (const auto& entry : current->item_owners) if (entry.second.count(shop_label) && !existing.count(entry.first)) {
            void* item = get_by_label(binding.repository_get, repository_root.get(), entry.first);
            if (item && number<bool>(binding.force_hide, item)) append(entry.first, item);
        }
    }
    return output == source ? original : collection.clone(output);
}
// MonthlyMissionTopState resolves subscription status through the enum overload
// on Android too.  The local settlement rows use the numeric canonical keys,
// so retry that repository lookup only when the game's enum lookup returned no
// object.  Keep the original result and all unknown enum values untouched.
void* subscription_status_result(Binding& binding, void* object, void* original, int type) {
    if (binding.action != SubscriptionStatusByType || original || !binding.repository.info) return original;
    const char* canonical = subscription_status_type_key(type, subscription_ready());
    if (!canonical) return original;
    Root key(string_new(canonical));
    if (!key.get()) throw std::runtime_error("订阅状态 canonical key 创建失败");
    void* arguments[] = {key.get()};
    auto fallback = invoke(binding.repository, object, arguments);
    if (fallback) {
        return fallback;
    }
    return original;
}

std::array<std::vector<std::string>, GroupCount> preparation_errors;
void preparation_error(Group group, const std::string& label, const std::exception& error) {
    preparation_errors[group].push_back(label + ": " + error.what());
    log("未安装 " + label + ": " + error.what());
}
void prepare(Group group, const std::string& label, const std::function<void()>& action) {
    try { action(); } catch (const std::exception& error) { preparation_error(group, label, error); }
}
void add(Resolver& resolver, Group group, void* owner, const char* name, const char* result, std::vector<std::string> parameters,
         Action action, Signature signature, const Binding& prototype = {}, bool is_static = false) {
    const std::string label = std::string(api.class_name(owner)) + "." + name;
    prepare(group, label, [&] {
        if (binding_count >= max_bindings) throw std::runtime_error("钩子数量超过界限");
        Binding next = prototype; next.group = group; next.action = action; next.signature = signature;
        next.method = resolver.method(owner, name, result, parameters, is_static);
        next.method.label = label;
        if (next.method.shared_on_owner) throw std::runtime_error("类型内共享原生入口");
        next.slot.address = next.method.entry;
        next.slot.replacement = replacements(signature, std::make_index_sequence<max_bindings>{})[binding_count];
        bindings[binding_count++] = next;
    });
}
Binding labeled(Resolver& resolver, void* owner, const char* name = "get_label") {
    Binding result; result.identity = resolver.method(owner, name, "System.String"); return result;
}
void* domain_class(Resolver& resolver, const char* name) { return resolver.klass("Domain.dll", "Lily", name); }
void prepare_features() {
    Resolver r(api, memory);
    base_uri = r.field(r.klass("HTTPCommGenerated.dll", "HTTPComm", "UWRServerRequest"), "BaseUri", "System.String", true);
    prepare(Pools, "DomainLotteryShop", [&] {
        auto shop = domain_class(r, "DomainLotteryShop"); Binding b;
        b.identity = r.method(shop, "get_id", "System.Int64"); b.element = "Lily.DomainLotteryShop";
        b.force_hide = r.method(shop, "get_IsForceHide", "System.Boolean"); b.limit_reached = r.method(shop, "get_IsLimitDrawCount", "System.Boolean");
        add(r,Pools,shop,"IsOpened","System.Boolean",{},PoolOpened,Bool0,b);
        add(r,Pools,shop,"IsExpired","System.Boolean",{},PoolExpired,Bool0,b);
        add(r,Pools,shop,"get_isDisplayed","System.Boolean",{},PoolDisplayed,Bool0,b);
        add(r,Pools,shop,"GetOpenAt","System.Int64",{},PoolOpenAt,Long0,b);
        add(r,Pools,shop,"GetCloseAt","System.Int64",{},PoolCloseAt,Long0,b);
        auto repository = domain_class(r,"DomainLotteryShopRepository");
        b.repository_get = r.method(repository,"GetOrNull","Lily.DomainLotteryShop",{"System.Int64"});
        add(r,Pools,repository,"GetActiveShopList","System.Collections.Generic.List<Lily.DomainLotteryShop>",{},PoolList,Pointer0,b);
        add(r,Pools,repository,"GetActiveShopList","System.Collections.Generic.List<Lily.DomainLotteryShop>",{"System.Boolean"},PoolList,PointerBool,b);
        add(r,Pools,repository,"GetAllShopList","System.Collections.Generic.List<Lily.DomainLotteryShop>",{},PoolList,Pointer0,b);
    });
    prepare(Pools, "DomainActiveLotteryShopRepository", [&] {
        add(r,Pools,domain_class(r,"DomainActiveLotteryShopRepository"),"IsActive","System.Boolean",{"System.Int64"},PoolActive,BoolLong);
    });
    prepare(Packs, "DomainGamelibProduct", [&] {
        auto product=domain_class(r,"DomainGamelibProduct"), master=r.klass("MasterData.dll","FlatbufferNative","MasterGamelibProduct");
        product_master=r.field(product,"master","FlatbufferNative.MasterGamelibProduct");
        master_id=r.field(master,"Id","System.Int64"); master_type=r.field(master,"Type","FlatbufferNative.GamelibProductType");
        auto type=r.klass("MasterData.dll","FlatbufferNative","GamelibProductType");r.enum_values(type,"FlatbufferNative.GamelibProductType",{{"Pack",1}});
        add(r,Packs,product,"IsValidTerm","System.Boolean",{},PackValid,Bool0);
        add(r,Packs,product,"IsPurchasable","System.Boolean",{},PackPurchasable,Bool0);
        add(r,Packs,product,"GetOpenAt","System.Int64",{},PackOpenAt,Long0);
        add(r,Packs,product,"GetCloseAt","System.Int64",{},PackCloseAt,Long0);
        add(r,Packs,product,"get_isRemainingTimeHidden","System.Boolean",{},PackHidden,Bool0);
        add(r,Packs,product,"GetTermString","System.String",{},PackTerm,Pointer0);
        auto repository=domain_class(r,"DomainGamelibProductRepository");Binding b;
        b.repository_get=r.method(repository,"GetOrNull","Lily.DomainGamelibProduct",{"GreeGameLib.Product"});
        add(r,Packs,repository,"IsValidTerm","System.Boolean",{"GreeGameLib.Product"},PackRepo,BoolPointer,b);
    });
    prepare(Packs, "GreeGameLib.Product.getLimitedCount", [&] {
        auto product=r.klass("WFS.Gamelib.Payment.dll","GreeGameLib","Product");
        Binding b; b.identity_field=r.field(product,"mProductId","System.String");
        add(r,Packs,product,"getLimitedCount","System.Int32",{},PackLimitedCount,Int0,b);
    });
    prepare(Events, "DomainSideEvent", [&] {
        auto event=domain_class(r,"DomainSideEvent");auto b=labeled(r,event);b.kind="side";b.element="Lily.DomainSideEvent";
        for(const auto* name:{"IsOpened","IsInEventPeriod","IsInActivePeriod","get_isDisplayed","get_canReleaseEvent"})add(r,Events,event,name,"System.Boolean",{},EventOpened,Bool0,b);
        add(r,Events,event,"GetEventPeriodCloseAt","System.Int64",{},EventClose,Long0,b);
        auto repository=domain_class(r,"DomainSideEventRepository");b.repository_get=r.method(repository,"GetOrNull","Lily.DomainSideEvent",{"System.String"});
        add(r,Events,repository,"FindAllActiveEvent","System.Collections.Generic.List<Lily.DomainSideEvent>",{"System.Predicate<Lily.DomainSideEvent>"},EventList,PointerPointer,b);
        add(r,Events,repository,"get_topEvent","Lily.DomainSideEvent",{},EventCurrent,Pointer0,b);
    });
    prepare(Events, "DomainScoreAttackEvent", [&] {
        auto event=domain_class(r,"DomainScoreAttackEvent");auto b=labeled(r,event);b.kind="score";b.element="Lily.DomainScoreAttackEvent";
        add(r,Events,event,"IsOpened","System.Boolean",{},EventOpened,Bool0,b);
        add(r,Events,event,"get_CanChallenge","System.Boolean",{},EventCanChallenge,Bool0,b);
        add(r,Events,event,"GetCloseAt","System.Int64",{},EventClose,Long0,b);
        auto repository=domain_class(r,"DomainScoreAttackEventRepository");b.repository_get=r.method(repository,"Get","Lily.DomainScoreAttackEvent",{"System.String"});
        add(r,Events,repository,"FindAll","System.Collections.Generic.List<Lily.DomainScoreAttackEvent>",{"System.Predicate<Lily.DomainScoreAttackEvent>"},EventList,PointerPointer,b);
        add(r,Events,repository,"get_topScoreAttackEvent","Lily.DomainScoreAttackEvent",{},EventCurrent,Pointer0,b);
    });
    prepare(Events, "DomainEventPickUp", [&] {
        auto event=domain_class(r,"DomainEventPickUp");Binding b;
        b.object_field=r.field(event,"master","FlatbufferNative.MasterEventPickUp");
        b.identity_field=r.field(r.klass("MasterData.dll","FlatbufferNative","MasterEventPickUp"),"Label","System.String");
        add(r,Events,event,"IsOpened","System.Boolean",{},EventOpened,Bool0,b);
        auto repository=domain_class(r,"DomainEventPickUpRepository");
        b.kind="pickup";b.element="Lily.DomainEventPickUp";
        b.repository_get=r.method(repository,"Get","Lily.DomainEventPickUp",{"System.String"});
        add(r,Events,repository,"FindAllVisibleList","System.Collections.Generic.List<Lily.DomainEventPickUp>",
            {"System.Predicate<Lily.DomainEventPickUp>"},EventList,PointerPointer,b);
    });
    for(const auto* name:{"DomainDimension","DomainStoryHardModeEx"})prepare(Events,name,[&] {
        auto event=domain_class(r,name);auto b=labeled(r,event);b.kind=std::string(name)=="DomainDimension"?"dimension":"hardmodeex";
        add(r,Events,event,"get_isOpened","System.Boolean",{},EventOpened,Bool0,b);
        if(std::string(name)=="DomainStoryHardModeEx")add(r,Events,event,"get_isPlayable","System.Boolean",{},EventOpened,Bool0,b);
    });
    prepare(Events,"DomainDimensionRepository",[&] {
        auto event=domain_class(r,"DomainDimension"),repository=domain_class(r,"DomainDimensionRepository");auto b=labeled(r,event);b.kind="dimension";
        b.repository_get=r.method(repository,"GetOrNull","Lily.DomainDimension",{"System.String"});
        add(r,Events,repository,"get_current","Lily.DomainDimension",{},EventCurrent,Pointer0,b);
    });
    prepare(Events,"DomainWaveBattleRepository",[&] {
        auto event=domain_class(r,"DomainWaveBattle"),repository=domain_class(r,"DomainWaveBattleRepository");Binding b;b.kind="wave";
        b.identity_field=r.field(event,"label","System.String");b.repository_get=r.method(repository,"GetOrNull","Lily.DomainWaveBattle",{"System.String"});
        add(r,Events,repository,"GetOrNullCurrentWaveBattle","Lily.DomainWaveBattle",{},EventCurrent,Pointer0,b);
        add(r,Events,repository,"get_isOpenWaveBattle","System.Boolean",{},WaveIsOpen,StaticBool0,{},true);
    });
    prepare(Events,"DomainWaveBattleRankingEvent",[&] {
        auto event=domain_class(r,"DomainWaveBattleRankingEvent");auto b=labeled(r,event,"get_waveBattleLabel");b.kind="wave";
        add(r,Events,event,"get_isOpened","System.Boolean",{},EventOpened,Bool0,b);
        add(r,Events,event,"get_isCollectionActive","System.Boolean",{},WaveCollection,Bool0,b);
        add(r,Events,event,"get_isRankingActive","System.Boolean",{},EventRanking,Bool0,b);
        add(r,Events,event,"get_isResultActive","System.Boolean",{},EventResult,Bool0,b);
        auto repository=domain_class(r,"DomainWaveBattleRankingEventRepository");
        b.repository_get=r.method(repository,"Get","Lily.DomainWaveBattleRankingEvent",{"System.String"});
        add(r,Events,repository,"GetOrNull","Lily.DomainWaveBattleRankingEvent",{"System.String"},WaveRanking,PointerPointer,b);
    });
    prepare(Events,"WaveBattleTopState",[&] {
        auto top=r.klass("Assembly-CSharp.dll","Lily","WaveBattleTopState");Binding b;b.kind="wave";
        b.object_field=r.field(top,"waveBattle","Lily.DomainWaveBattle");
        b.identity_field=r.field(domain_class(r,"DomainWaveBattle"),"label","System.String");
        add(r,Events,top,"IsPlayablePeriod","System.Boolean",{},EventOpened,Bool0,b);
        // CheckIsPlayable also opens rule-selection dialogs and may return
        // false after doing so. Keep it and the rule-dependent button lock
        // native; the corrected ranking/collection phases supply their dates.
    });
    prepare(Events,"DomainRelease",[&] {
        auto release=domain_class(r,"DomainRelease");auto b=labeled(r,release);
        b.close_at_field=r.field(release,"closeAtUnixTimeSeconds","System.Int64");
        add(r,Events,release,"IsOpened","System.Boolean",{},ReleaseOpened,Bool0,b);
        add(r,Events,release,"IsValidPeriod","System.Boolean",{},ReleaseOpened,Bool0,b);
        for(const auto* name:{"get_openAt","GetOpenAt"})add(r,Events,release,name,"System.Int64",{},ReleaseOpenAt,Long0,b);
        for(const auto* name:{"get_closeAt","GetCloseAt"})add(r,Events,release,name,"System.Int64",{},ReleaseCloseAt,Long0,b);
        auto method=r.method(release,"IsClosed","System.Boolean",{"System.Nullable<System.Int64>"});
        auto type=class_from_type(api.method_param(method.info,0));std::uint32_t alignment=0;
        auto has=r.field(type,"hasValue","System.Boolean"),value=r.field(type,"value","System.Int64");
        if(class_value_size(type,&alignment)!=16 || api.field_offset(has.info)!=16 || api.field_offset(value.info)!=24)throw std::runtime_error("Nullable<Int64> 实际 ARM64 布局不匹配");
        add(r,Events,release,"IsClosed","System.Boolean",{"System.Nullable<System.Int64>"},ReleaseClosed,BoolNullable,b);
    });
    prepare(Events,"DomainReleaseRepository",[&] {add(r,Events,domain_class(r,"DomainReleaseRepository"),"IsOpened","System.Boolean",{"System.String"},ReleaseRepo,BoolPointer);});
    prepare(Events,"DomainReleaseRepository.GetOrNull",[&] {
        auto release=domain_class(r,"DomainRelease"),repository=domain_class(r,"DomainReleaseRepository");
        auto b=labeled(r,release);b.close_at_field=r.field(release,"closeAtUnixTimeSeconds","System.Int64");
        add(r,Events,repository,"GetOrNull","Lily.DomainRelease",{"System.String"},ReleaseGet,PointerPointer,b);
    });
    prepare(Events,"LuaMethod",[&] {add(r,Events,r.klass("Assembly-CSharp.dll","","LuaMethod"),"IsOpened","System.Boolean",{"System.String"},ReleaseRepo,BoolStaticPointer,{},true);});
    prepare(Exchanges,"DomainShop",[&] {
        auto shop=domain_class(r,"DomainShop"),blocker=domain_class(r,"DomainBlocker");auto b=labeled(r,shop);b.kind="regular";b.element="Lily.DomainShop";
        blocker_get=r.method(shop,"GetOrNullBlocker","Lily.DomainBlocker");blocker_check=r.method(blocker,"IsBlocking","System.Boolean",{"System.Boolean"});
        add(r,Exchanges,shop,"IsOpened","System.Boolean",{},ExchangeOpened,Bool0,b);
        add(r,Exchanges,shop,"GetCloseAt","System.Int64",{},ExchangeClose,Long0,b);
        auto repository=domain_class(r,"DomainShopRepository");b.repository_get=r.method(repository,"GetOrNull","Lily.DomainShop",{"System.String"});
        add(r,Exchanges,repository,"FindAllExchangeShop","System.Collections.Generic.List<Lily.DomainShop>",{},ExchangeList,Pointer0,b);
        // The mobile client has the same master blocker used by the Steam
        // build for the subscription tab.  Hook this one actual Android
        // method once and keep blocker checks used by ordinary shops on the
        // original path via bypass_depth.
        Binding blocker_binding; blocker_binding.identity=r.method(blocker,"get_label","System.String");
        add(r,Exchanges,blocker,"IsBlocking","System.Boolean",{"System.Boolean"},SubscriptionBlocker,Bool0,blocker_binding);
    });
    prepare(Exchanges,"DomainBlockerRepository.Subscription",[&] {
        auto repository=domain_class(r,"DomainBlockerRepository");
        add(r,Exchanges,repository,"IsBlocking","System.Boolean",{"System.String"},SubscriptionBlockerRepository,BoolPointer);
    });
    prepare(Exchanges,"DomainSubscriptionRepository",[&] {
        auto repository=domain_class(r,"DomainSubscriptionRepository");
        auto product=r.klass("WFS.Gamelib.Payment.dll","GreeGameLib","Product");
        Binding b; b.identity=r.method(product,"getProductId","System.String");
        add(r,Exchanges,repository,"IsValidTerm","System.Boolean",{"GreeGameLib.Product"},SubscriptionValidTerm,BoolPointer,b);
    });
    prepare(Exchanges,"DomainSubscriptionStatusRepository.GetOrNull(SubscriptionType)",[&] {
        auto repository=domain_class(r,"DomainSubscriptionStatusRepository");
        auto type=r.klass("MasterData.dll","FlatbufferNative","SubscriptionType");
        r.enum_values(type,"FlatbufferNative.SubscriptionType",{{"None",0},{"Low",1},{"Middle",2}});
        Binding b;
        b.repository=r.method(repository,"GetOrNull","Lily.DomainSubscriptionStatus",{"System.String"});
        add(r,Exchanges,repository,"GetOrNull","Lily.DomainSubscriptionStatus",{"FlatbufferNative.SubscriptionType"},SubscriptionStatusByType,PointerInt,b);
    });
    prepare(Exchanges,"UIHcShopWithSubscriptionPresenter",[&] {
        auto presenter=r.klass("Assembly-CSharp.dll","Lily","UIHcShopWithSubscriptionPresenter");
        add(r,Exchanges,presenter,"get_isBlockingSubscription","System.Boolean",{},SubscriptionPresenterBlock,Bool0);
    });
    prepare(Exchanges,"UserDataTable.subscriptionSecond",[&] {
        auto table=r.klass("Domain.dll","fbschema","UserDataTable");
        Binding b;
        b.repository=r.method(table,"getOrNullUserSubscriptionSecond","fbschema.UserSubscriptionSecond",{"System.String"});
        add(r,Exchanges,table,"getOrNullUserSubscriptionSecond","fbschema.UserSubscriptionSecond",{"System.String"},SubscriptionUserRow,PointerPointer,b);
    });
    prepare(Exchanges,"DomainLimitedExchangeShop",[&] {
        auto shop=domain_class(r,"DomainLimitedExchangeShop");auto b=labeled(r,shop);b.kind="limited";b.element="Lily.DomainLimitedExchangeShop";
        limited_shop_get=r.method(shop,"get_shop","Lily.DomainShop");
        for(const auto* name:{"IsOpened","IsInActivePeriod"})add(r,Exchanges,shop,name,"System.Boolean",{},ExchangeOpened,Bool0,b);
        add(r,Exchanges,shop,"get_isDisplayed","System.Boolean",{},ExchangeDisplayed,Bool0,b);
        add(r,Exchanges,shop,"IsExpired","System.Boolean",{},ExchangeExpired,Bool0,b);
        add(r,Exchanges,shop,"GetClosedAt","System.Int64",{},ExchangeClose,Long0,b);
        add(r,Exchanges,shop,"GetRemainingTime","System.Int32",{},ExchangeRemaining,Int0,b);
        auto repository=domain_class(r,"DomainLimitedExchangeRepository");b.repository_get=r.method(repository,"GetOrNull","Lily.DomainLimitedExchangeShop",{"System.String"});
        add(r,Exchanges,repository,"FindAllActiveShop","System.Collections.Generic.List<Lily.DomainLimitedExchangeShop>",{},ExchangeList,Pointer0,b);
    });
    prepare(Exchanges,"DomainShopItem",[&] {
        auto item=domain_class(r,"DomainShopItem");Binding b;b.identity_field=r.field(item,"label","System.String");b.element="Lily.DomainShopItem";
        add(r,Exchanges,item,"IsOpened","System.Boolean",{},ItemOpened,Bool0,b);
        add(r,Exchanges,item,"GetRemindTime","System.Int32",{},ItemRemaining,Int0,b);
        auto repository=domain_class(r,"DomainShopItemRepository");b.repository_get=r.method(repository,"GetOrNull","Lily.DomainShopItem",{"System.String"});
        b.repository=r.method(domain_class(r,"Domain"),"get_shopItem","Lily.DomainShopItemRepository",{},true);
        b.force_hide=r.method(item,"get_isVisible","System.Boolean");b.predicate=r.method(domain_class(r,"DomainShop"),"get_label","System.String");
        add(r,Exchanges,domain_class(r,"DomainShop"),"get_shopItemList","System.Collections.Generic.List<Lily.DomainShopItem>",{},ItemList,Pointer0,b);
    });
    prepare(Exchanges,"DomainSeason",[&] {
        auto season=domain_class(r,"DomainSeason");auto b=labeled(r,season,"get_shopLabel");b.predicate=r.method(season,"get_shop","Lily.DomainShop");
        add(r,Exchanges,season,"IsInExchangeablePeriod","System.Boolean",{},SeasonOpened,Bool0,b);
        add(r,Exchanges,season,"GetExchangeablePeriodCloseAt","System.Int64",{},SeasonClose,Long0,b);
    });
    prepare(Exchanges,"季度交换所菜单",[&] {
        auto state = r.klass("Assembly-CSharp.dll","Lily","ExchangeShopTopState");
        auto single = r.klass("Assembly-CSharp.dll","Lily","DomainShopPresenter");
        auto multi = r.klass("Assembly-CSharp.dll","Lily","DomainMultiShopPresenter");
        auto season = domain_class(r,"DomainSeason"), shop = domain_class(r,"DomainShop");
        season_menu.single_owner = single; season_menu.multi_owner = multi; season_menu.season_owner = season;
        season_menu.groups = r.field(state,"categoryShopListList","System.Collections.Generic.List<System.Collections.Generic.List<Lily.IDomainShopPresenter>>");
        season_menu.seasons = r.field(state,"seasonList","System.Collections.Generic.List<Lily.DomainSeason>");
        season_menu.category = r.field(state,"categoryIndex","System.Int32"); season_menu.tab = r.field(state,"tabIndex","System.Int32");
        season_menu.data = r.field(state,"data","Lily.ExchangeShopTopState.UIExchangeShopData");
        season_menu.ui_instance = r.field(state,"uiInstance","Lily.UIExchangeShop");
        season_menu.multi_shops = r.field(multi,"shopList","System.Collections.Generic.List<Lily.DomainShop>");
        auto init = r.method(state,"Init","System.Void",{"Lily.ExchangeShopTopState.UIExchangeShopData"});
        season_menu.requested = r.field(class_from_type(api.method_param(init.info,0)),"shopLabel","System.String");
        season_menu.repository = r.method(domain_class(r,"Domain"),"get_season","Lily.DomainSeasonRepository",{},true);
        season_menu.cache = r.method(domain_class(r,"DomainSeasonRepository"),"get_domainCache","System.Collections.Generic.Dictionary<System.String,Lily.DomainSeason>");
        season_menu.season_shop = r.method(season,"get_shop","Lily.DomainShop"); season_menu.season_label = r.method(season,"get_shopLabel","System.String");
        season_menu.season_title = r.method(season,"get_seasonTitle","System.String");
        season_menu.shop_label = r.method(shop,"get_label","System.String"); season_menu.shop_name = r.method(shop,"get_name","System.String");
        season_menu.shop_id = r.method(shop,"get_id","System.Int64"); season_menu.shop_priority = r.method(shop,"get_priority","System.Int32");
        season_menu.current = r.method(state,"get_currentShop","Lily.IDomainShopPresenter");
        season_menu.create_shop_entity = r.method(state,"CreateShopEntity","Lily.UIExchangeShop.Entity");
        season_menu.update_shop = r.method(state,"UpdateShop","System.Void",{"System.Boolean"});
        // Resolve the UI owner from the actual field declaration.  The 6.14.0
        // type is in the game image but its assembly placement can differ
        // between Android builds, while uiInstance's declared type remains
        // exact and validated by Resolver::field.
        auto ui = class_from_type(api.field_type(season_menu.ui_instance.info));
        if (!ui) throw std::runtime_error("uiInstance 字段类型无法解析");
        season_menu.ui_set = r.method(ui,"Set","System.Void",{"Lily.UIExchangeShop.Entity"});
        season_menu.ui_refresh_shop_items = r.method(ui,"RefreshShopItemListTransform","System.Void",{});
        season_menu.ui_update_focus = r.method(ui,"UpdateFocusObject","System.Void",{});
        season_menu.single_shop = r.method(single,"get_shop","Lily.DomainShop"); season_menu.multi_shop = r.method(multi,"get_shop","Lily.DomainShop");
        season_menu.single_constructor = r.method(single,".ctor","System.Void",{"Lily.DomainShop"});
        season_menu.multi_constructor = r.method(multi,".ctor","System.Void",{"System.Collections.Generic.List<Lily.DomainShop>"});
        season_menu.single_contains = r.method(single,"ContainsShop","System.Boolean",{"System.String"});
        season_menu.multi_contains = r.method(multi,"ContainsShop","System.Boolean",{"System.String"});
        season_menu.array_value = r.method(r.klass("mscorlib.dll","System","Array"),"GetValue","System.Object",{"System.Int32"});
        auto timespan = r.klass("mscorlib.dll","System","TimeSpan"); std::uint32_t alignment = 0;
        auto data = r.field(timespan,"_ticks","System.Int64");
        if (class_value_size(timespan,&alignment) != 8 || api.field_offset(data.info) != 16) throw std::runtime_error("TimeSpan 实际 ARM64 布局不匹配");
        Binding name; name.object_field = r.field(single,"<shop>k__BackingField","Lily.DomainShop"); name.identity = season_menu.shop_label;
        add(r,Exchanges,state,"Init","System.Void",{"Lily.ExchangeShopTopState.UIExchangeShopData"},MenuInit,VoidPointer);
        add(r,Exchanges,state,"InitializeUI","System.Void",{"Lily.UIExchangeShop"},MenuInitializeUI,VoidPointer);
        add(r,Exchanges,state,"CreateShopEntity","Lily.UIExchangeShop.Entity",{},MenuCreateShopEntity,Pointer0);
        add(r,Exchanges,state,"CreateCategoryItemEntities","Lily.XIUIExchangeShopCategoryItem.Entity[]",{},MenuCategories,Pointer0);
        add(r,Exchanges,state,"OnStateBegin","System.Void",{},MenuStateBegin,VoidNoArgs);
        add(r,Exchanges,state,"OnLoadComplete","System.Void",{},MenuLoadComplete,VoidNoArgs);
        add(r,Exchanges,state,"UpdateShop","System.Void",{"System.Boolean"},MenuUpdateShop,VoidBool);
        add(r,Exchanges,single,"get_name","System.String",{},MenuName,Pointer0,name);
        add(r,Exchanges,state,"GetRemindTime","System.TimeSpan",{"Lily.IDomainShopPresenter"},MenuRemaining,LongPointer);
        season_menu.prepared = true;
        season_menu.view_prepared = true;
    });
    prepare(Clock,"日历与新存档包边界",[&] {
        auto repository=domain_class(r,"DomainTimeRepository");fixed_time=r.field(repository,"threadFixedUnixTime","System.Int64",true);
        auto date=r.klass("mscorlib.dll","System","DateTime");std::uint32_t alignment=0;
        if(class_value_size(date,&alignment)!=8)throw std::runtime_error("DateTime 实际值类型大小不匹配");
        Field data;try{data=r.field(date,"dateData","System.UInt64");}catch(const std::exception&){data=r.field(date,"_dateData","System.UInt64");}
        if(api.field_offset(data.info)!=16)throw std::runtime_error("DateTime ARM64 字段布局不匹配");
        auto controller=r.klass("DeltaComm.dll","DeltaComm","DeltaCommController");
        const std::vector<std::string> parameters{"System.Collections.Generic.List<DeltaComm.DeltaCommController.Delta>","System.String","System.Int64","System.Int32","System.UInt16&","System.UInt16&"};
        (void)r.method(controller,"addPushPackets","System.Void",parameters);
        add(r,Clock,controller,"addPushPackets","System.Void",parameters,SaveCreation,SaveVoid);
        // IL2CPP may inline addPushPackets into sync. Cover BOTH actual callers
        // before they materialize a new Packet; Update/loadPacket retries stay untouched.
        add(r,Clock,controller,"Sync","System.Boolean",{"System.Boolean","System.String","System.Int64"},SaveSyncPublic,SaveSync3);
        add(r,Clock,controller,"sync","System.Boolean",{"System.Boolean","System.String","System.Int64","System.Int32"},SaveSyncCore,SaveSync4);
        add(r,Clock,repository,"UnixTimeNow","System.Int64",{},CalendarUnix,Long0);
        add(r,Clock,repository,"ServerTime","System.DateTime",{},CalendarDate,Long0);
    });
}
std::map<void*,std::string> shared_entries() {
    std::set<void*> candidates;std::map<void*,void*> expected;std::map<void*,std::string> shared;
    for(std::size_t i=0;i<binding_count;++i){candidates.insert(bindings[i].method.entry);auto prior=expected.emplace(bindings[i].method.entry,bindings[i].method.info);if(!prior.second && prior.first->second!=bindings[i].method.info)shared[bindings[i].method.entry]="目标之间共享入口";}
    std::size_t assembly_count=0;auto assemblies=api.domain_assemblies(api.domain_get(),&assembly_count);
    if(!assemblies || !assembly_count || assembly_count>4096)throw std::runtime_error("程序集扫描边界无效");
    std::size_t total_methods=0;
    for(std::size_t a=0;a<assembly_count;++a){auto image=api.assembly_image(assemblies[a]);const auto classes=image_class_count(image);
        if(classes>200000)throw std::runtime_error("类型扫描超过边界");
        for(std::size_t c=0;c<classes;++c){void* owner=image_class(image,c);if(!owner)continue;void* iterator=nullptr;bool ended=false;
            for(std::size_t m=0;m<4096;++m){void* method=api.class_methods(owner,&iterator);if(!method){ended=true;break;}
                if(++total_methods>8000000)throw std::runtime_error("方法扫描超过边界");
                if(api.method_class(method)!=owner)continue;
                void* entry=nullptr;std::memcpy(&entry,method,sizeof(entry));
                if(candidates.count(entry) && expected[entry]!=method){const char* name=api.method_name(method),*klass=api.class_name(owner);shared[entry]=std::string(klass?klass:"?")+"."+(name?name:"?");}
            }
            if(!ended)throw std::runtime_error("方法迭代未在边界内结束");
        }
    }
    log("检查实际程序集中的共享入口；扫描方法数="+std::to_string(total_methods));return shared;
}
void install_features() {
    prepare_features();const auto shared=shared_entries();
    for(std::size_t i=0;i<binding_count;++i){auto& binding=bindings[i];
        auto alias=shared.find(binding.method.entry);
        if(alias!=shared.end()){preparation_errors[binding.group].push_back(binding.method.label+" 与 "+alias->second+" 共享入口");log("拒绝共享入口："+binding.method.label+" -> "+alias->second);continue;}
        const int result=backend_hook(binding.slot.address,binding.slot.replacement,&binding.slot.backup);
        if(result==0)binding.slot.installed=true;
        if(result!=0 || !binding.slot.backup){
            std::string detail=binding.method.label+" hook 返回 "+std::to_string(result);
            if(binding.slot.installed){const int undo=backend_unhook(binding.slot.address);if(undo==0)binding.slot.installed=false;else detail+="；回滚返回 "+std::to_string(undo);}
            preparation_errors[binding.group].push_back(detail);log(detail);continue;
        }
        ++hook_counts[binding.group];log("已安装："+binding.method.label);
    }
    if(hook_counts[Clock].load()!=5){
        for(std::size_t i=0;i<binding_count;++i)if(bindings[i].group==Clock && bindings[i].slot.installed){int undo=backend_unhook(bindings[i].slot.address);if(undo==0){bindings[i].slot.installed=false;--hook_counts[Clock];}else preparation_errors[Clock].push_back("日历组回滚返回 "+std::to_string(undo));}
        preparation_errors[Clock].push_back("Sync/sync/addPushPackets新包保护和两日历入口必须全部安装；日历调整已关闭");
    }
    int menu_hooks = 0;
    int menu_lifecycle_hooks = 0;
    for (std::size_t i = 0; i < binding_count; ++i) {
        const auto& binding = bindings[i];
        if (binding.slot.installed && (binding.action == MenuInit || binding.action == MenuInitializeUI || binding.action == MenuCreateShopEntity || binding.action == MenuCategories || binding.action == MenuName || binding.action == MenuRemaining)) ++menu_hooks;
        if (binding.slot.installed && (binding.action == MenuStateBegin || binding.action == MenuLoadComplete || binding.action == MenuUpdateShop)) ++menu_lifecycle_hooks;
    }
    season_menu_available = season_menu.prepared && menu_hooks == 6;
    season_menu_lifecycle_available = menu_lifecycle_hooks > 0;
    season_menu_view_available = season_menu.prepared && season_menu.view_prepared;
    if (!season_menu_available.load()) preparation_errors[Exchanges].push_back("季度菜单、名称及倒计时接口必须全部安装；保留原季度菜单");
    if (!season_menu_lifecycle_available.load()) preparation_errors[Exchanges].push_back("季度菜单生命周期入口均未安装");
    std::lock_guard<std::mutex> lock(status_mutex);
    for(int g=0;g<GroupCount;++g){group_available[g]=g==Clock?hook_counts[g].load()==5:hook_counts[g].load()>0;
        std::ostringstream detail;detail<<"已安装 "<<hook_counts[g].load()<<" 个接口";
        for(const auto& error:preparation_errors[g])detail<<"；"<<error;
        group_detail[g]=detail.str();
    }
}

void on_ready(void* library,seraph_bridge::Hook hook,seraph_bridge::Unhook unhook) {
    if(!scoped.load() || closed.load() || initialized.exchange(true))return;
    try {
        if(!library || !hook || !unhook)throw std::runtime_error("生命周期提供者未提供完整接口");
        std::ifstream stream("/proc/self/maps");ProcessMaps maps(stream);
        const auto provider=verified_module(reinterpret_cast<void*>(hook),"libseraph_offlinehelper.so",maps);
        if(verified_module(reinterpret_cast<void*>(unhook),"libseraph_offlinehelper.so",maps).base!=provider.base)throw std::runtime_error("共享后端不属于同一提供者");
        memory=verified_module(dlsym(library,"il2cpp_init"),"libil2cpp.so",maps);
        backend_hook=hook;backend_unhook=unhook;bind_api(library);
        install_features();
        if(closed.load())throw std::runtime_error("检查期间 VM 已关闭");
        lifetime.open();status("接口已就绪","共用已观察到成功的 Unity 初始化；等待实际本机请求和服务排期");
    }catch(const std::exception& error){for(auto& available:group_available)available=false;status("接口检查失败",error.what());}
}
void on_origin(const char* base,const char* final) {
    if(closed.load())return;
    std::lock_guard<std::mutex> lock(origin_mutex);
    observed_base=base?base:"";observed_origin=final?helper::local_origin(final):std::string{};
    if(observed_base.size()>256){observed_base.clear();observed_origin.clear();}
}
void on_shutdown() {
    closed=true;lifetime.close_and_drain();
    std::lock_guard<std::recursive_mutex> lock(game_mutex);
    for(auto handle:roots)api.gc_free(handle);
    roots.clear();season_names.clear();season_menu_available=false;season_menu_lifecycle_available=false;season_menu_view_available=false;season_menu_view_refreshes=0;season_menu_state="{}";for(auto& available:group_available)available=false;
    status("VM 已关闭","已停止修改并释放所有临时 GC handles；原始 shutdown 由提供者转发");
}
std::string bounded_text(const char* pointer,std::size_t limit,const ProcessMaps& maps) {
    std::string output;
    for(std::size_t i=0;i<=limit;++i){char byte=0;if(!maps.read(reinterpret_cast<std::uintptr_t>(pointer)+i,&byte,1,false))throw std::runtime_error("提供者文本映射不可读");
        if(!byte)return output;
        if(byte<0x21 || byte>0x7e || i==limit)throw std::runtime_error("提供者文本无效");
        output+=byte;
    }
    throw std::runtime_error("提供者文本未终止");
}
bool connect_provider() {
    if(connected.load())return true;
    if(!scoped.load() || closed.load())return false;
    std::lock_guard<std::mutex> lock(connect_mutex);
    if(connected.load())return true;
    struct Loaded{ModuleMemory memory;std::uintptr_t dynamic=0;std::size_t bytes=0;int found=0;bool invalid=false;}loaded;
    dl_iterate_phdr([](dl_phdr_info* item,std::size_t,void* opaque){auto& out=*static_cast<Loaded*>(opaque);
        if(!item->dlpi_name || std::strcmp(leaf(item->dlpi_name),"libseraph_offlinehelper.so"))return 0;
        if(++out.found!=1 || !item->dlpi_phdr || !item->dlpi_phnum || item->dlpi_phnum>128){out.invalid=true;return 0;}
        out.memory.base=item->dlpi_addr;
        for(std::size_t i=0;i<item->dlpi_phnum;++i){const auto& ph=item->dlpi_phdr[i];
            if(ph.p_vaddr>UINTPTR_MAX-out.memory.base){out.invalid=true;continue;}
            if(ph.p_type==PT_LOAD)out.memory.segments.push_back({out.memory.base+ph.p_vaddr,static_cast<std::size_t>(ph.p_filesz),(ph.p_flags&PF_R)!=0,(ph.p_flags&PF_X)!=0});
            if(ph.p_type==PT_DYNAMIC){if(out.dynamic){out.invalid=true;continue;}out.dynamic=out.memory.base+ph.p_vaddr;out.bytes=ph.p_filesz;}
        }return 0;
    },&loaded);
    if(!loaded.found)return false;
    try {
        if(loaded.invalid || loaded.found!=1 || !loaded.dynamic)throw std::runtime_error("提供者 ELF 映射重复或不完整");
        std::ifstream stream("/proc/self/maps");ProcessMaps maps(stream);
        auto bounds=[&](auto address,std::size_t size,bool execute){return loaded.memory.contains(reinterpret_cast<void*>(address),size,execute) && maps.contains(address,size,execute);};
        auto read_map=[&](auto address,void* output,std::size_t size){return bounds(address,size,false) && maps.read(address,output,size,false);};
        ElfSymbols symbols(loaded.memory.base,loaded.dynamic,loaded.bytes,read_map,bounds);
        const auto entry=symbols.function("seraph_offlinehelper_bridge_v1");
        if(!entry){status("需要更新 OfflineHelper","当前提供者没有共享生命周期接口；使用本套件 OfflineHelper 0.2.4/48 或受支持的更新版后完整重启");return false;}
        if(verified_module(reinterpret_cast<void*>(entry),"libseraph_offlinehelper.so",maps).base!=loaded.memory.base)throw std::runtime_error("提供者导出属于其他实例");
        const auto* address=reinterpret_cast<seraph_bridge::GetProvider>(entry)();seraph_bridge::Provider provider{};
        if(!loaded.memory.contains(address,sizeof(provider)) || !maps.read(reinterpret_cast<std::uintptr_t>(address),&provider,sizeof(provider),false) ||
           provider.size!=sizeof(provider) || provider.version!=seraph_bridge::abi || !provider.subscribe ||
           verified_module(reinterpret_cast<void*>(provider.subscribe),"libseraph_offlinehelper.so",maps).base!=loaded.memory.base)throw std::runtime_error("提供者 C ABI 不匹配");
        const auto source=bounded_text(provider.source,128,maps);
        static const seraph_bridge::Consumer consumer{sizeof(seraph_bridge::Consumer),seraph_bridge::abi,"org.seraph.shopfix",SERAPH_SHOPFIX_SOURCE,on_ready,on_origin,on_shutdown};
        const int result=provider.subscribe(&consumer);
        if(result!=0)throw std::runtime_error("提供者注册返回 "+std::to_string(result));
        {std::lock_guard<std::mutex> state_lock(status_mutex);provider_source=source;}
        connected=true;status("共享生命周期已连接","等待提供者在已证明存活的游戏线程分发初始化回调");return true;
    }catch(const std::exception& error){status("共享接口不可用",error.what());return false;}
}
void module_loaded(const char* name,void*) {
    if(!name || !scoped.load())return;
    const char* library=leaf(name);
    if(std::strcmp(library,"libseraph_offlinehelper.so")==0 || std::strcmp(library,"libil2cpp.so")==0)(void)connect_provider();
}
std::string quoted(const std::string& value) {
    std::string result="\"";const char* hex="0123456789abcdef";
    for(unsigned char ch:value){if(ch=='"' || ch=='\\'){result+='\\';result+=static_cast<char>(ch);}else if(ch<32){result+="\\u00";result+=hex[ch>>4];result+=hex[ch&15];}else result+=static_cast<char>(ch);}
    return result+'"';
}
std::string state_json() {
    auto config=std::atomic_load(&settings);std::string actual;
    {std::lock_guard<std::mutex> lock(origin_mutex);actual=observed_origin;}
    std::lock_guard<std::mutex> lock(status_mutex);std::ostringstream out;
    out<<"{\"phase\":"<<quoted(phase)<<",\"reason\":"<<quoted(reason)<<",\"moduleVersion\":"<<quoted(SERAPH_SHOPFIX_VERSION)
       <<",\"sourceFingerprint\":"<<quoted(SERAPH_SHOPFIX_SOURCE)<<",\"providerFingerprint\":"<<quoted(provider_source)
       <<",\"connected\":"<<(connected.load()?"true":"false")<<",\"initialized\":"<<(initialized.load()?"true":"false")
       <<",\"vmReady\":"<<(lifetime.ready()?"true":"false")<<",\"origin\":"<<quoted(actual)<<",\"configuredOrigin\":"<<quoted(config->origin)
       <<",\"originVerified\":"<<(!actual.empty() && actual==config->origin?"true":"false")<<",\"savedPackets\":"<<saved_packets.load()
       <<",\"lastCalendarUnix\":"<<last_calendar.load()<<",\"lastSavedUnix\":"<<last_saved.load()
       <<",\"saveSyncCalls\":"<<save_sync_calls.load()<<",\"saveSyncCorrected\":"<<save_sync_corrected.load()<<",\"saveSyncDeferred\":"<<save_sync_deferred.load()<<",\"saveClockMisses\":"<<save_clock_misses.load()<<",\"saveInfoMismatches\":"<<save_info_mismatches.load()<<",\"groups\":[";
    for(int g=0;g<GroupCount;++g){if(g)out<<',';auto sample=std::atomic_load(&snapshots[g]);
        const auto count=sample?g==Pools?sample->pools.size():g==Packs?sample->packs.size():g==Events?sample->events.size():g==Exchanges?sample->shops.size():1:0;
        out<<"{\"name\":"<<g<<",\"available\":"<<(group_available[g].load()?"true":"false")<<",\"hooks\":"<<hook_counts[g].load()
           <<",\"detail\":"<<quoted(group_detail[g])<<",\"fetch\":"<<quoted(fetch_detail[g])<<",\"fresh\":"<<(sample && sample->fresh(ticks())?"true":"false")
           <<",\"count\":"<<count<<",\"hits\":"<<hits[g].load()<<",\"changes\":"<<changes[g].load()<<",\"failures\":"<<failures[g].load()<<'}';
    }
    out<<"],\"waveHooks\":[";
    bool first=true;
    if(lifetime.ready())for(std::size_t i=0;i<binding_count;++i){const auto& binding=bindings[i];
        if(binding.kind!="wave" && binding.action!=ReleaseOpenAt && binding.action!=ReleaseCloseAt && binding.action!=ReleaseClosed)continue;
        if(!first)out<<',';
        first=false;
        out<<"{\"method\":"<<quoted(binding.method.label)<<",\"hits\":"<<binding_hits[i].load()<<",\"changes\":"<<binding_changes[i].load()<<'}';
    }
    out<<"],\"subscriptionHooks\":[";
    first=true;
    if(lifetime.ready())for(std::size_t i=0;i<binding_count;++i){const auto& binding=bindings[i];
        if(binding.action!=SubscriptionUserRow && binding.action!=SubscriptionStatusByType)continue;
        if(!first)out<<',';
        first=false;
        out<<"{\"method\":"<<quoted(binding.method.label)<<",\"installed\":"<<(binding.slot.installed?"true":"false")
           <<",\"hits\":"<<binding_hits[i].load()<<",\"fallbacks\":"<<binding_changes[i].load()<<'}';
    }
    out<<"],\"seasonMenuAvailable\":"<<(season_menu_available.load()?"true":"false")<<",\"seasonMenuLifecycleAvailable\":"<<(season_menu_lifecycle_available.load()?"true":"false")<<",\"seasonMenuViewAvailable\":"<<(season_menu_view_available.load()?"true":"false")<<",\"seasonMenuViewRefreshes\":"<<season_menu_view_refreshes.load()<<",\"seasonMenu\":"<<season_menu_state<<",\"seasonMenuHooks\":[";
    first=true;
    if(lifetime.ready())for(std::size_t i=0;i<binding_count;++i){const auto& binding=bindings[i];
        if(binding.action!=MenuInit && binding.action!=MenuInitializeUI && binding.action!=MenuCreateShopEntity && binding.action!=MenuCategories && binding.action!=MenuName && binding.action!=MenuRemaining && binding.action!=MenuStateBegin && binding.action!=MenuLoadComplete && binding.action!=MenuUpdateShop)continue;
        if(!first)out<<',';
        first=false;
        out<<"{\"method\":"<<quoted(binding.method.label)<<",\"hits\":"<<binding_hits[i].load()<<",\"changes\":"<<binding_changes[i].load()<<'}';
    }
    out<<"],\"payments\":\"保留 Android 原生 SDK 支付和购买确认；未移植 Windows 支付旁路\"}";return out.str();
}
bool jni_ascii(JNIEnv* env,jstring input,std::string& output,std::size_t limit) {
    if(!input)return false;const auto length=env->GetStringLength(input);
    if(length<0 || static_cast<std::size_t>(length)>limit)return false;
    const auto* chars=env->GetStringChars(input,nullptr);if(!chars)return false;
    output.clear();bool valid=true;
    for(jsize i=0;i<length;++i){if(chars[i]>0x7e || chars[i]==0){valid=false;break;}output+=static_cast<char>(chars[i]);}
    env->ReleaseStringChars(input,chars);return valid;
}
void invalidate(Group group,const std::string& why) {
    std::atomic_store(&snapshots[group],std::shared_ptr<const Snapshot>{});
    std::lock_guard<std::mutex> lock(status_mutex);fetch_detail[group]="覆盖已撤销："+why;
}
} // namespace
extern "C" [[gnu::visibility("default")]] [[gnu::used]] NativeOnModuleLoaded native_init(const NativeAPIEntries* entries) {
    if(!entries || entries->version<1 || !entries->hook_func || !entries->unhook_func){status("LSPosed 不可用","未提供完整 native API");return nullptr;}
    native_api=true;return module_loaded;
}
extern "C" JNIEXPORT jboolean JNICALL Java_org_seraph_shopfix_NativeController_arm(JNIEnv* env,jclass,jstring package,jstring process) {
    std::string a,b;
    if(!jni_ascii(env,package,a,256) || !jni_ascii(env,process,b,256) || a!=target || b!=target || process_name()!=target || !native_api.load()) {status("作用域不匹配","只支持共存客户端主进程与 LSPosed 注入");return JNI_FALSE;}
    scoped=true;(void)connect_provider();return JNI_TRUE;
}
extern "C" JNIEXPORT jboolean JNICALL Java_org_seraph_shopfix_NativeController_connect(JNIEnv*,jclass) {return connect_provider()?JNI_TRUE:JNI_FALSE;}
extern "C" JNIEXPORT jboolean JNICALL Java_org_seraph_shopfix_NativeController_configure(JNIEnv* env,jclass,jstring wire) {
    try {std::string text;if(!jni_ascii(env,wire,text,4096))return JNI_FALSE;auto next=decode_settings(text);auto old=std::atomic_load(&settings);
        std::atomic_store(&settings,std::make_shared<const Settings>(next));if(old->origin!=next.origin)for(int g=0;g<GroupCount;++g)invalidate(static_cast<Group>(g),"本机地址已改变");return JNI_TRUE;
    }catch(...){return JNI_FALSE;}
}
extern "C" JNIEXPORT jboolean JNICALL Java_org_seraph_shopfix_NativeController_scope(JNIEnv* env,jclass,jint group,jstring wire) {
    if(group<0 || group>=GroupCount)return JNI_FALSE;
    try {std::string text;if(!jni_ascii(env,wire,text,4*1024*1024))throw std::runtime_error("范围数据不是有界 ASCII");
        auto next=decode_scope(text,ticks());if(next.group!=group || next.origin!=std::atomic_load(&settings)->origin)throw std::runtime_error("范围分组或来源不一致");
        if(group==Clock) {
            std::lock_guard<std::mutex> lock(clock_sample_mutex);
            const auto previous=std::atomic_load(&snapshots[Clock]);
            if(previous && previous->origin==next.origin && (next.revision<previous->revision || (next.revision==previous->revision && next.real_ms<previous->real_ms))) return JNI_TRUE;
            std::atomic_store(&snapshots[Clock],std::make_shared<const Snapshot>(std::move(next)));
        } else std::atomic_store(&snapshots[group],std::make_shared<const Snapshot>(std::move(next)));
        {std::lock_guard<std::mutex> lock(status_mutex);fetch_detail[group]="已同步本机服务";}return JNI_TRUE;
    }catch(const std::exception& error){invalidate(static_cast<Group>(group),error.what());return JNI_FALSE;}
}
extern "C" JNIEXPORT void JNICALL Java_org_seraph_shopfix_NativeController_invalidate(JNIEnv* env,jclass,jint group,jstring code) {
    if(group<0 || group>=GroupCount)return;std::string text;
    if(!jni_ascii(env,code,text,128))text="UNKNOWN";invalidate(static_cast<Group>(group),text);
}
extern "C" JNIEXPORT jstring JNICALL Java_org_seraph_shopfix_NativeController_status(JNIEnv* env,jclass) {const auto result=state_json();return env->NewStringUTF(result.c_str());}
extern "C" JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM*,void*) {return JNI_VERSION_1_6;}
} // namespace shopfix
