#include <thread>
#include "config_codec.h"
#include "il2cpp.h"
#include "request_origin.h"
#include "aarch64_entry.h"
#include "client_hook_backend.h"
#include "process_maps.h"
#include "elf_symbols.h"
#include "capture_queue.h"
#include "text_codec.h"
#include "../../lsposed-shared/runtime_bridge.h"
#include <android/log.h>
#include <jni.h>
#include <dlfcn.h>
#include <elf.h>
#include <link.h>
#include <array>
#include <atomic>
#include <chrono>
#include <cstdio>
#include <fstream>
#include <memory>
#include <map>
#include <mutex>
#include <sstream>

namespace helper {
namespace {
enum Group { Core, Stats, Sp, Dungeon, Arcade, Party, GroupCount };
struct Feature {
    const char* name;
    std::atomic<bool> available{false};
    std::atomic<int> hooks{0};
    std::atomic<std::uint64_t> hits{0}, changes{0};
    std::string detail = "等待 Unity 初始化";
    explicit Feature(const char* value) : name(value) { }
};
Feature features[] = {Feature("战斗单位识别"), Feature("六人和多队伍属性"), Feature("SP"), Feature("普通迷宫体力"), Feature("技术模拟战"), Feature("多队伍编组")};
Api api;
ModuleMemory memory;
VmLifetime lifetime;
std::mutex install_mutex, status_mutex, capture_mutex;
std::recursive_mutex game_mutex;
std::string phase = "等待注入", reason = "等待 LSPosed native API", actual_origin = "未确认", capture_detail = "尚未读取编组原值";
std::string base_uri_state = "尚未读取";
std::string battle_state = "{\"active\":false,\"players\":[]}";
std::string battle_diagnostics_error;
std::vector<std::string> recent_arcade_battles;
std::size_t base_uri_length = 0;
std::atomic<bool> armed{false}, paused{false}, initialization_seen{false}, shutdown_seen{false};
std::atomic<std::uint64_t> revision{0};
std::atomic<int> player_count{0};
std::atomic<bool> arcade_dirty{true};
std::shared_ptr<const Config> configuration = std::make_shared<const Config>();
std::map<int, std::vector<Style>> captured_decks;
std::vector<int> capture_catalog;
std::string deck_catalog_json = "[]", deck_read_error, name_read_error;
std::map<std::int64_t, std::string> style_names;
CaptureQueue capture_queue;
HookFunType backend_hook = nullptr;
UnhookFunType backend_unhook = nullptr;
ClientHookApi client_api;
ClientHookRegistry client_hooks;
std::atomic<bool> lsposed_ready{false}, client_backend_bound{false};
std::string backend_version = "未绑定", backend_source = "等待客户端加载回调", lifecycle_source = "尚未定位";
std::string backend_detail = "尚未观察到客户端兼容后端";
std::string backend_ready_proof = "尚未确认";
// Borrowed from LSPosed's load callback. Unity owns the dlopen reference.
// Resolve exports during the observed init callback; object access is admitted
// only inside live game callbacks and drained before the original VM shutdown.
void* unity_library_handle = nullptr;
std::atomic<bool> mapping_verified{false};
std::set<void*> installed_entries;
thread_local int bypass_depth = 0, natural_depth = 0, initialization_depth = 0;
struct Bypass { Bypass() { ++bypass_depth; } ~Bypass() { --bypass_depth; } };
struct Natural { Natural() { ++natural_depth; } ~Natural() { --natural_depth; } };
struct VmEnded { };

// ShopFix shares only lifecycle/origin observations. It never detours these
// addresses again, and its hooks have separate ownership in the same engine.
std::mutex peer_mutex, peer_hook_mutex;
seraph_bridge::Consumer peer{};
bool peer_registered = false, peer_ready_sent = false, peer_closed = false;
std::set<void*> peer_entries;
void peer_ready();
void peer_origin(const std::string&, const std::string&);
void peer_shutdown();

void log(const std::string& text) { __android_log_write(ANDROID_LOG_INFO, "SeraphOfflineHelper", text.c_str()); }
void status(const std::string& next_phase, const std::string& next_reason) {
    { std::lock_guard<std::mutex> lock(status_mutex); phase = next_phase; reason = next_reason; }
    log(next_phase + ": " + next_reason);
}
void fault(Group group, const std::string& detail) {
    if (!features[group].available.exchange(false)) return;
    if (group == Arcade) arcade_dirty = true;
    { std::lock_guard<std::mutex> lock(status_mutex); features[group].detail = "已停用：" + detail; }
    log(std::string(features[group].name) + " disabled: " + detail);
}
void require_vm() { if (!lifetime.usable_here()) throw VmEnded{}; }
std::shared_ptr<const Config> config() { return std::atomic_load(&configuration); }

template<class Function> bool bind(Function& function, void* library, const char* name) {
    void* pointer = dlsym(library, name); Dl_info information{};
    if (!pointer || dladdr(pointer, &information) == 0 || reinterpret_cast<std::uintptr_t>(information.dli_fbase) != memory.base || !memory.contains(pointer, 16, true)) return false;
    function = reinterpret_cast<Function>(pointer); return true;
}
void bind_api(void* library) {
#define BIND(member, symbol) if (!bind(api.member, library, symbol)) throw std::runtime_error("缺少当前模块导出：" symbol)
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
    BIND(type_name, "il2cpp_type_get_name"); BIND(free_memory, "il2cpp_free");
    BIND(type_byref, "il2cpp_type_is_byref");
    BIND(invoke, "il2cpp_runtime_invoke"); BIND(string_length, "il2cpp_string_length");
    BIND(string_chars, "il2cpp_string_chars"); BIND(gc_new, "il2cpp_gchandle_new");
    BIND(gc_target, "il2cpp_gchandle_get_target"); BIND(gc_free, "il2cpp_gchandle_free");
#undef BIND
}

struct GcRef {
    GcHandleRef root;
    GcRef() = default;
    GcRef(const GcRef&) = delete; GcRef& operator=(const GcRef&) = delete;
    ~GcRef() { clear(); }
    bool empty() const { return root.empty(); }
    void clear() { root.clear(api); }
    void reset(void* object) { require_vm(); root.reset(api, object); }
    void* get() const { require_vm(); return root.get(api); }
};
struct PendingRequest {
    GcRef request;
    std::string base, suffix;
};
std::vector<std::shared_ptr<PendingRequest>> pending_requests;
std::string observed_request_base, observed_request_origin;
bool request_origin_seen = false;
std::atomic<bool> request_observers_available{false};
std::atomic<int> request_observer_hooks{0};
std::atomic<std::uint64_t> request_send_calls{0}, request_sources{0}, request_matches{0}, request_rejections{0};
std::atomic<std::uint64_t> request_null_methods{0}, request_unexpected_methods{0};
std::string request_observer_source = "尚未定位", request_observer_detail = "等待实际游戏请求";
std::string origin_source = "尚未确认";
Method request_get_url, request_send_method;
std::atomic<bool> request_metadata_bound{false}, request_observer_retry_pending{false}, request_observer_retry_started{false};
void clear_pending_requests() {
    for (const auto& pending : pending_requests) pending->request.clear();
    pending_requests.clear(); observed_request_base.clear(); observed_request_origin.clear(); request_origin_seen = false;
}
void check_owner(void* object, void* owner) {
    require_vm();
    if (!object || !owner || !api.assignable(owner, api.object_class(object))) throw std::runtime_error("运行时对象与声明类型不一致");
}
void* invoke(const Method& method, void* object, void** parameters = nullptr) {
    require_vm();
    if (!method.info) throw std::runtime_error("方法未绑定");
    if (!method.is_static) check_owner(object, method.owner);
    void* exception = nullptr; void* value = nullptr;
    { Bypass bypass; value = api.invoke(method.info, method.is_static ? nullptr : object, parameters, &exception); }
    require_vm();
    if (exception) throw std::runtime_error("托管调用失败：" + method.label);
    return value;
}
template<class Value> Value number(const Method& method, void* object, void** parameters = nullptr) {
    void* box = invoke(method, object, parameters);
    if (!box) throw std::runtime_error("数值结果为空：" + method.label);
    void* value = api.object_unbox(box); if (!value) throw std::runtime_error("数值拆箱失败：" + method.label);
    Value result{}; std::memcpy(&result, value, sizeof(result)); return result;
}
template<class Value> Value read(const Field& field, void* object) {
    require_vm(); if (!field.info) throw std::runtime_error("字段未绑定");
    Value value{};
    if (field.is_static) api.field_static_get(field.info, &value);
    else { check_owner(object, field.owner); api.field_get(object, field.info, &value); }
    return value;
}
template<class Value> void write(const Field& field, void* object, Value value) {
    require_vm(); check_owner(object, field.owner);
    if (!field.info || field.is_static) throw std::runtime_error("实例字段未绑定");
    api.field_set(object, field.info, &value);
}
template<class Value> void set(const Method& method, void* object, Value value) { void* parameters[] = {&value}; (void)invoke(method, object, parameters); }

Field base_uri;
void* player_class = nullptr;
struct CoreMethods { Method player, module_manager, player_list, initial_position; Field state_module; } core;
struct StatsMethods {
    void* normal_class = nullptr; void* arcade_class = nullptr; void* deck_class = nullptr;
    Method normal_deck, normal_card, normal_index, arcade_card, card_id, card_name;
    Field arcade_source;
    Method domain_deck, find_deck, using_slot, created_decks;
    Field deck_index;
    std::array<Method, 8> normal_values;
    std::array<Field, 8> base;
    Field domain_slot, expected_hp, expected_dp;
    Method max_hp, max_dp, hp, dp, set_hp, set_dp;
} stats;
struct SpMethods { Method current, set_current, max; Field initial, expected, consume; } sp;
struct DungeonMethods { Method repository, current, state, max, id, user, user_current, data_id, data_state, data_cost, data_set; } dungeon;
struct ArcadeMethods {
    Method repository, state, stage, stage_max, level, basis, rate, percent, flat, parameter, reset;
    Field status, party; Method slot_party;
} arcade;
struct PartyMethods { Field state_context, context_decks; } party_methods;
struct ListReader { std::string element; Method count, item; };
std::map<void*, ListReader> list_readers;

enum HookId {
    CreatePlayer, DisposeManager, ModuleCreate, ModuleBegin, ModuleHeadless, ModuleEnd, ModuleDispose, StateEnd,
    NormalSlot, ArcadeSlot, ArcadePower, ArcadeDexterity, ArcadeToughness, ArcadeSpirit, ArcadeWisdom, ArcadeLuck,
    PlayerPower, PlayerDexterity, PlayerToughness, PlayerSpirit, PlayerWisdom, PlayerLuck, PlayerMaxHp, PlayerMaxDp,
    Cost, CostRef, SelectedCost, PreConsume, Consume, MaxSp, GetSp, ResetXp, ResetStatus, ResetWild, ResetWildV2, ResetPrev,
    DungeonConsume, DungeonSet, ArcadeParameter, ArcadeAttack, ArcadeDefense, RequestSetUrl, RequestSend, PartyBegin, PartyEnd, HookCount
};
std::array<HookSlot, HookCount> hooks;
template<class Function> Function original(HookId id) { return reinterpret_cast<Function>(__atomic_load_n(&hooks[id].backup, __ATOMIC_ACQUIRE)); }
using VoidMethod = void (*)(void*, void*);
using IntMethod = int (*)(void*, void*);
using LongMethod = std::int64_t (*)(void*, void*);
using PointerMethod = void (*)(void*, void*, void*);

// These detours preserve the ARM64 instance, parameters, and hidden MethodInfo
// passed by the caller. Runtime-invoke reads are separately marked as bypasses.
void* create_player(void*, void*, int, int, void*);
void dispose_manager(void*, void*);
void module_create(void*, void*); void module_begin(void*, void*); void module_headless(void*, void*, void*);
void module_end(void*, void*); void module_dispose(void*, void*); void state_end(void*, void*);
int normal_slot(void*, int, void*, bool, bool, void*); int arcade_slot(void*, int, void*, void*);
int arcade_power(void*, void*); int arcade_dexterity(void*, void*); int arcade_toughness(void*, void*);
int arcade_spirit(void*, void*); int arcade_wisdom(void*, void*); int arcade_luck(void*, void*);
int player_power(void*, void*); int player_dexterity(void*, void*); int player_toughness(void*, void*);
int player_spirit(void*, void*); int player_wisdom(void*, void*); int player_luck(void*, void*);
std::int64_t player_max_hp(void*, void*); std::int64_t player_max_dp(void*, void*);
int cost(void*, void*, void*); int cost_ref(void*, void*, void**, void*); int selected_cost(void*, void*, void*);
void pre_consume(void*, void*, void*); void consume(void*, void*); int max_sp(void*, void*); int get_sp(void*, void*);
void reset_xp(void*, void*); void reset_status(void*, void*, void*); void reset_wild(void*, void*, void*);
void reset_wild_v2(void*, void*, void*, void*); void reset_prev(void*, void*, void*);
void dungeon_consume(void*, int, void*); void dungeon_set(void*, int, void*);
int arcade_parameter_hook(void*, int, int, bool, void*); int arcade_attack(void*, void*); int arcade_defense(void*, void*);
 void* request_send(void*, void*);
void install_request_observers(Resolver&);
void party_begin(void*, void*); void party_end(void*, void*);
std::string json_string(const std::string&);
ModuleMemory verified_module(void*, const char*, const ProcessMaps&);

template<class Function> void add(std::vector<HookSlot*>& group, HookId id, const Method& method, Function replacement) {
    if (method.shared_on_owner) throw std::runtime_error("类型中的其他方法共享原生入口：" + method.label);
    hooks[id].address = method.entry; hooks[id].replacement = reinterpret_cast<void*>(replacement); group.push_back(&hooks[id]);
}
void install_group(Group id, const std::function<void(std::vector<HookSlot*>&)>& prepare) {
    std::vector<HookSlot*> group;
    std::string detail;
    try {
        prepare(group);
        if (!install_hooks(group, backend_hook, backend_unhook, installed_entries, detail)) throw std::runtime_error(detail);
        features[id].available = true;
    } catch (const std::exception& error) { detail = "不可用：" + std::string(error.what()); }
    int count = 0; for (const auto* slot : group) if (slot->installed) ++count;
    features[id].hooks = count;
    { std::lock_guard<std::mutex> lock(status_mutex); features[id].detail = detail; }
    log(std::string(features[id].name) + ": " + detail);
}

void install_features() {
    Resolver resolver(api, memory);
    auto comm = resolver.klass("HTTPCommGenerated.dll", "HTTPComm", "UWRServerRequest");
    base_uri = resolver.field(comm, "BaseUri", "System.String", true);
    install_request_observers(resolver);
    install_group(Core, [&](auto& group) {
        player_class = resolver.klass("Assembly-CSharp.dll", "Lily.Battle", "BattlePlayerData");
        auto character = resolver.klass("Assembly-CSharp.dll", "Lily.Battle", "BattleCharacterData");
        auto manager = resolver.klass("Assembly-CSharp.dll", "Lily.Battle", "BattleCharacterDataManager");
        auto module = resolver.klass("Assembly-CSharp.dll", "Lily.Battle", "BattleModule");
        auto state = resolver.klass("Assembly-CSharp.dll", "Lily.Battle", "BattleState");
        core.player = resolver.method(character, "get_isPlayer", "System.Boolean");
        core.initial_position = resolver.method(character, "get_initialPosition", "System.Int32");
        core.module_manager = resolver.method(module, "get_characterDataManager", "Lily.Battle.BattleCharacterDataManager");
        core.player_list = resolver.method(manager, "get_playerList", "System.Collections.Generic.List<Lily.Battle.BattleCharacterData>");
        core.state_module = resolver.field(state, "battleModule", "Lily.Battle.BattleModule");
        add(group, CreatePlayer, resolver.method(manager, "CreateBattlePlayerData", "Lily.Battle.BattleCharacterData", {"Lily.IDomainCharacterSlot", "Lily.Battle.Team", "System.Int32"}), create_player);
        add(group, DisposeManager, resolver.method(manager, "Dispose", "System.Void"), dispose_manager);
        add(group, ModuleCreate, resolver.method(module, "CreateCharacterDataManager", "System.Void"), module_create);
        add(group, ModuleBegin, resolver.method(module, "OnStateBegin", "System.Void"), module_begin);
        add(group, ModuleHeadless, resolver.method(module, "InitLogicForHeadless", "System.Void", {"Lily.Battle.BattleCharacterViewManager"}), module_headless);
        add(group, ModuleEnd, resolver.method(module, "OnStateEnd", "System.Void"), module_end);
        add(group, ModuleDispose, resolver.method(module, "Dispose", "System.Void"), module_dispose);
        add(group, StateEnd, resolver.method(state, "OnStateEnd", "System.Void"), state_end);
    });
    install_group(Stats, [&](auto& group) {
        if (!features[Core].available) throw std::runtime_error("战斗单位识别未通过");
        auto player = player_class;
        auto character = resolver.klass("Assembly-CSharp.dll", "Lily.Battle", "BattleCharacterData");
        stats.normal_class = resolver.klass("Domain.dll", "Lily", "DomainCharacterSlot");
        stats.arcade_class = resolver.klass("Domain.dll", "Lily", "DomainArcadeCharacterSlot");
        stats.deck_class = resolver.klass("Domain.dll", "Lily", "DomainDeck");
        auto deck_base = resolver.klass("Domain.dll", "Lily", "DomainDeckBase");
        auto card = resolver.klass("Domain.dll", "Lily", "DomainCard");
        auto domain = resolver.klass("Domain.dll", "Lily", "Domain");
        auto deck_repository = resolver.klass("Domain.dll", "Lily", "DomainDeckRepository");
        auto ability = resolver.klass("MasterData.dll", "FlatbufferNative", "AbilityType");
        resolver.enum_values(ability, "FlatbufferNative.AbilityType", {{"Dp",1},{"Hp",0},{"Power",3},{"Dexterity",5},{"Toughness",8},{"Spirit",6},{"Wisdom",4},{"Luck",7}});
        stats.normal_deck = resolver.method(stats.normal_class, "get_deck", "Lily.DomainDeck");
        stats.normal_card = resolver.method(stats.normal_class, "get_card", "Lily.DomainCard");
        stats.normal_index = resolver.method(stats.normal_class, "get_deckIndex", "System.Int32");
        stats.arcade_card = resolver.method(stats.arcade_class, "get_card", "Lily.DomainCard");
        stats.arcade_source = resolver.field(stats.arcade_class, "<sourceSlot>k__BackingField", "Lily.DomainCharacterSlot");
        stats.card_id = resolver.method(card, "get_id", "System.Int64");
        stats.card_name = resolver.method(card, "get_extendedName", "System.String");
        stats.domain_deck = resolver.method(domain, "get_deck", "Lily.DomainDeckRepository", {}, true);
        stats.find_deck = resolver.method(deck_repository, "GetDeck", "Lily.DomainDeck", {"System.Int32"});
        stats.created_decks = resolver.method(deck_repository, "GetCreatedDeckIndexList", "System.Collections.Generic.List<System.Int32>");
        stats.deck_index = resolver.field(deck_base, "deckIndex", "System.Int32");
        stats.using_slot = resolver.method(stats.deck_class, "GetUsingCharacterSlot", "Lily.IDomainCharacterSlot", {"System.Int32"});
        const char* value_names[] = {"dp","hp","power","dexterity","toughness","spirit","wisdom","luck"};
        const char* field_names[] = {"defaultMaxDp","defaultMaxHp","power","dexterity","toughness","spirit","wisdom","luck"};
        for (std::size_t index = 0; index < 8; ++index) {
            stats.normal_values[index] = resolver.method(stats.normal_class, std::string("get_") + value_names[index], "System.Int32");
            stats.base[index] = resolver.field(player, std::string("<") + field_names[index] + ">k__BackingField", index < 2 ? "System.Int64" : "System.Int32");
        }
        stats.domain_slot = resolver.field(player, "domainSlot", "Lily.IDomainCharacterSlot");
        stats.expected_hp = resolver.field(character, "<expectedHp>k__BackingField", "System.Int64");
        stats.expected_dp = resolver.field(character, "<expectedDp>k__BackingField", "System.Int64");
        stats.hp = resolver.method(character, "get_hp", "System.Int64"); stats.dp = resolver.method(character, "get_dp", "System.Int64");
        stats.set_hp = resolver.method(character, "set_hp", "System.Void", {"System.Int64"}); stats.set_dp = resolver.method(character, "set_dp", "System.Void", {"System.Int64"});
        stats.max_hp = resolver.method(player, "get_maxHp", "System.Int64"); stats.max_dp = resolver.method(player, "get_maxDp", "System.Int64");
        add(group, NormalSlot, resolver.method(stats.normal_class, "CalcSlotParameter", "System.Int32", {"FlatbufferNative.AbilityType","Lily.DomainCard","System.Boolean","System.Boolean"}), normal_slot);
        add(group, ArcadeSlot, resolver.method(stats.arcade_class, "CalcSlotParameter", "System.Int32", {"FlatbufferNative.AbilityType","Lily.DomainCard"}), arcade_slot);
        using IntDetour = int (*)(void*, void*);
        IntDetour arcade_detours[] = {arcade_power,arcade_dexterity,arcade_toughness,arcade_spirit,arcade_wisdom,arcade_luck};
        IntDetour player_detours[] = {player_power,player_dexterity,player_toughness,player_spirit,player_wisdom,player_luck};
        const char* player_names[] = {"Power","Dexterity","Toughness","Spirit","Wisdom","Luck"};
        for (int index = 0; index < 6; ++index) {
            add(group, static_cast<HookId>(ArcadePower + index), resolver.method(stats.arcade_class, std::string("get_") + value_names[index + 2], "System.Int32"), arcade_detours[index]);
            add(group, static_cast<HookId>(PlayerPower + index), resolver.method(player, player_names[index], "System.Int32"), player_detours[index]);
        }
        add(group, PlayerMaxHp, stats.max_hp, player_max_hp); add(group, PlayerMaxDp, stats.max_dp, player_max_dp);
    });
    install_group(Party, [&](auto& group) {
        auto state = resolver.klass("Assembly-CSharp.dll", "Lily", "PartyState");
        auto context = resolver.klass("Assembly-CSharp.dll", "Lily", "PartyStateContext");
        party_methods.state_context = resolver.field(state, "partyStateContext", "Lily.PartyStateContext");
        party_methods.context_decks = resolver.field(context, "displayableDecks", "System.Collections.Generic.List<Lily.DomainDeck>");
        add(group, PartyBegin, resolver.method(state, "OnStateBegin", "System.Void"), party_begin);
        add(group, PartyEnd, resolver.method(state, "OnStateEnd", "System.Void"), party_end);
    });
    install_group(Sp, [&](auto& group) {
        if (!features[Core].available) throw std::runtime_error("战斗单位识别未通过");
        auto player = player_class;
        auto character = resolver.klass("Assembly-CSharp.dll", "Lily.Battle", "BattleCharacterData");
        sp.current = resolver.method(character, "get_sp", "System.Int32"); sp.set_current = resolver.method(character, "set_sp", "System.Void", {"System.Int32"});
        sp.max = resolver.method(player, "get_maxSp", "System.Int32");
        sp.initial = resolver.field(player, "<initialSp>k__BackingField", "System.Int32");
        sp.expected = resolver.field(character, "<expectedSp>k__BackingField", "System.Int32");
        sp.consume = resolver.field(character, "<spToConsume>k__BackingField", "System.Int32");
        add(group, Cost, resolver.method(character, "GetConsumeSp", "System.Int32", {"Lily.IDomainSkill"}), cost);
        add(group, CostRef, resolver.method(character, "GetConsumeSp", "System.Int32", {"Lily.IDomainSkill", "System.Collections.Generic.HashSet<Lily.Battle.ISpecialStatus>&"}), cost_ref);
        add(group, SelectedCost, resolver.method(character, "GetSelectedConsumeSp", "System.Int32", {"Lily.Battle.IBattleSkill"}), selected_cost);
        add(group, PreConsume, resolver.method(character, "PreConsumeSp", "System.Void", {"Lily.IDomainSkill"}), pre_consume);
        add(group, Consume, resolver.method(character, "ConsumeSp", "System.Void"), consume);
        add(group, MaxSp, sp.max, max_sp); add(group, GetSp, sp.current, get_sp);
        add(group, ResetXp, resolver.method(character, "ResetXp", "System.Void"), reset_xp);
        add(group, ResetStatus, resolver.method(character, "ResetXpByCharacterStatus", "System.Void", {"Lily.DomainCharacterStatusBase"}), reset_status);
        add(group, ResetWild, resolver.method(character, "ResetXpByWildAreaStatus", "System.Void", {"Lily.DomainWildArea"}), reset_wild);
        add(group, ResetWildV2, resolver.method(character, "ResetXpByWildAreaStatusV2", "System.Void", {"Lily.DomainWildArea","Lily.DomainCharacterStatusBase"}), reset_wild_v2);
        add(group, ResetPrev, resolver.method(character, "ResetXpByPrevCharacterStatus", "System.Void", {"Lily.Battle.PrevPlayerStatus"}), reset_prev);
    });
    install_group(Dungeon, [&](auto& group) {
        auto domain = resolver.klass("Domain.dll", "Lily", "Domain"); auto repo = resolver.klass("Domain.dll", "Lily", "DomainExpeditionRepository");
        auto expedition = resolver.klass("Domain.dll", "Lily", "DomainExpedition"); auto data = resolver.klass("Domain.dll", "fbschema", "UserCurrentExpedition");
        auto user = resolver.klass("Domain.dll", "Lily.Master", "UserData"); auto table = resolver.klass("Domain.dll", "fbschema", "UserDataTable");
        resolver.enum_values(resolver.klass("Domain.dll","fbschema","ExpeditionState"), "fbschema.ExpeditionState", {{"Playing",1}});
        dungeon.repository = resolver.method(domain, "get_expedition", "Lily.DomainExpeditionRepository", {}, true);
        dungeon.current = resolver.method(repo, "get_current", "Lily.DomainExpedition"); dungeon.state = resolver.method(expedition, "get_state", "fbschema.ExpeditionState");
        dungeon.max = resolver.method(expedition, "get_maxExpeditionCost", "System.Int32"); dungeon.id = resolver.method(expedition, "get_id", "System.Int64");
        dungeon.user = resolver.method(user, "get_Instance", "Lily.Master.UserData", {}, true);
        dungeon.user_current = resolver.method(table, "get_currentExpedition", "fbschema.UserCurrentExpedition");
        dungeon.data_id = resolver.method(data, "get_id", "System.Int64"); dungeon.data_state = resolver.method(data, "get_state", "fbschema.ExpeditionState");
        dungeon.data_cost = resolver.method(data, "get_cost", "System.Int32"); dungeon.data_set = resolver.method(data, "setCost", "System.Void", {"System.Int32"});
        add(group, DungeonConsume, resolver.method(expedition, "ConsumeExpeditionCost", "System.Void", {"System.Int32"}), dungeon_consume);
        add(group, DungeonSet, dungeon.data_set, dungeon_set);
    });
    install_group(Arcade, [&](auto& group) {
        auto domain = resolver.klass("Domain.dll", "Lily", "Domain"); auto repo = resolver.klass("Domain.dll", "Lily", "DomainArcadeRepository");
        auto status_class = resolver.klass("Domain.dll", "Lily", "DomainArcadeStatus"); auto stage = resolver.klass("Domain.dll", "Lily", "DomainArcadeStage");
        auto party = resolver.klass("Domain.dll", "Lily", "DomainArcadePartyStatus"); auto slot = resolver.klass("Domain.dll", "Lily", "DomainArcadeCharacterSlot");
        resolver.enum_values(resolver.klass("Domain.dll","fbschema","ArcadeState"), "fbschema.ArcadeState", {{"Playing",1},{"Paused",2}});
        resolver.enum_values(resolver.klass("MasterData.dll","FlatbufferNative","AbilityType"), "FlatbufferNative.AbilityType", {{"Power",3},{"Dexterity",5},{"Wisdom",4},{"Toughness",8},{"Spirit",6},{"Luck",7}});
        arcade.repository = resolver.method(domain, "get_arcade", "Lily.DomainArcadeRepository", {}, true);
        arcade.status = resolver.field(repo, "status", "Lily.DomainArcadeStatus"); arcade.party = resolver.field(repo, "partyStatus", "Lily.DomainArcadePartyStatus");
        arcade.state = resolver.method(status_class, "get_state", "fbschema.ArcadeState"); arcade.stage = resolver.method(status_class, "get_stage", "Lily.DomainArcadeStage");
        arcade.stage_max = resolver.method(stage, "get_maxParameter", "System.Int32"); arcade.level = resolver.method(party, "get_level", "System.Int32");
        arcade.basis = resolver.method(party, "CalculateBaseParameter", "System.Int32", {"System.Int32","FlatbufferNative.AbilityType"});
        arcade.rate = resolver.method(party, "CalculateRateParameter", "System.Int32", {"FlatbufferNative.AbilityType"});
        arcade.percent = resolver.method(party, "GetAbilityRateUpParameter", "System.Int32", {"FlatbufferNative.AbilityType"}); arcade.flat = resolver.method(party, "GetAbilityUpParameter", "System.Int32", {"FlatbufferNative.AbilityType"});
        arcade.parameter = resolver.method(party, "CalculateParameter", "System.Int32", {"System.Int32","FlatbufferNative.AbilityType","System.Boolean"});
        arcade.reset = resolver.method(party, "ResetCache", "System.Void"); arcade.slot_party = resolver.method(slot, "get_partyStatus", "Lily.DomainArcadePartyStatus");
        add(group, ArcadeParameter, arcade.parameter, arcade_parameter_hook);
        add(group, ArcadeAttack, resolver.method(party, "get_attackParameter", "System.Int32"), arcade_attack);
        add(group, ArcadeDefense, resolver.method(party, "get_defenseParameter", "System.Int32"), arcade_defense);
    });
}

struct Snapshot {
    GcRef player, manager;
    int deck = -1, position = -1;
    std::int64_t style = 0;
    std::array<std::int64_t, 8> natural{};
    int natural_sp = 0;
    bool stats_captured = false, sp_captured = false, stats_applied = false, opening_applied = false;
    bool arcade_slot = false, arcade_applied = false, team_applied = false, deck_known = false, roster_current = false;
    std::uint64_t last_revision = UINT64_MAX;
    std::shared_ptr<const Config> last_config;
    bool last_allowed = false;
};
std::vector<std::shared_ptr<Snapshot>> players;
GcRef current_module, current_manager;
GcRef current_party_state;
bool battle_active = false;
std::uint64_t arcade_revision = UINT64_MAX;

std::string managed_ascii(void* text, int maximum) {
    require_vm();
    if (!text) return {};
    const auto length = api.string_length(text);
    if (length <= 0 || length > maximum) return {};
    const auto chars = api.string_chars(text);
    if (!chars) return {};
    std::string result; result.reserve(static_cast<std::size_t>(length));
    for (int index = 0; index < length; ++index) {
        if (chars[index] < 0x21 || chars[index] > 0x7e) return {};
        result += static_cast<char>(chars[index]);
    }
    return result;
}
std::string current_request_base() { return managed_ascii(read<void*>(base_uri, nullptr), 256); }
bool local_matches(const Config& settings) {
    require_vm();
    std::lock_guard<std::recursive_mutex> game_lock(game_mutex);
    void* text = read<void*>(base_uri, nullptr);
    const auto actual = managed_ascii(text, 256);
    const auto normalized = local_origin(actual);
    const bool observed = request_origin_seen && observed_request_base == actual;
    const auto final_origin = observed ? observed_request_origin : normalized;
    {
        std::lock_guard<std::mutex> lock(status_mutex);
        actual_origin = final_origin.empty() ? "未确认本地地址" : final_origin;
        origin_source = observed ? "实际 UnityWebRequest 发送后的地址回读" : normalized.empty() ? "等待实际游戏请求" : "HTTPComm.BaseUri";
        base_uri_length = actual.size();
        base_uri_state = !text ? "字段为空" : actual.empty() ? "字段不是有效的短 ASCII 地址" :
            normalized.empty() ? "字段尚未匹配本机 origin" : "字段为本机 origin";
    }
    return !final_origin.empty() && final_origin == local_origin(settings.origin);
}
bool allowed(const Config& settings) { return settings.enabled && !paused.load() && natural_depth == 0 && local_matches(settings); }
bool real_player(void* object) {
    require_vm();
    return object && player_class && api.assignable(player_class, api.object_class(object)) && number<bool>(core.player, object);
}
ListReader list_reader(void* list, const std::string& element) {
    void* klass = api.object_class(list);
    const auto cached = list_readers.find(klass);
    if (cached != list_readers.end()) {
        if (cached->second.element != element) throw std::runtime_error("列表元素类型不一致");
        return cached->second;
    }
    const char* name = api.class_name(klass), *space = api.class_namespace(klass);
    if (!name || !space || std::string(name) != "List`1" || std::string(space) != "System.Collections.Generic")
        throw std::runtime_error("读取来源不是已声明的托管列表");
    Resolver resolver(api, memory);
    ListReader reader{element, resolver.method(klass, "get_Count", "System.Int32", {}, false, true),
        resolver.method(klass, "get_Item", element, {"System.Int32"}, false, true)};
    list_readers.emplace(klass, reader);
    return reader;
}
template<class Action> void each_item(void* list, const std::string& element, int maximum, Action action) {
    if (!list) return;
    GcRef keep; keep.reset(list);
    const auto reader = list_reader(list, element);
    const int count = number<int>(reader.count, list);
    if (count < 0 || count > maximum) throw std::runtime_error("托管列表数量超出读取范围");
    for (int index = 0; index < count; ++index) { void* parameters[] = {&index}; action(invoke(reader.item, list, parameters)); }
    if (number<int>(reader.count, list) != count) throw std::runtime_error("读取期间托管列表发生变化");
}
void remember_name(void* slot) {
    if (!slot || !stats.card_name.info) return;
    try {
        void* klass = api.object_class(slot);
        const bool arcade_slot = api.assignable(stats.arcade_class, klass);
        if (!arcade_slot && !api.assignable(stats.normal_class, klass)) return;
        void* card = invoke(arcade_slot ? stats.arcade_card : stats.normal_card, slot); if (!card) return;
        const auto id = number<std::int64_t>(stats.card_id, card); if (id <= 0) return;
        { std::lock_guard<std::mutex> lock(status_mutex); if (style_names.count(id)) return; }
        void* text = invoke(stats.card_name, card); if (!text) return;
        const int length = api.string_length(text);
        if (length <= 0 || length > 512) return;
        const auto name = json_utf16(api.string_chars(text), static_cast<std::size_t>(length));
        if (!name.empty()) { std::lock_guard<std::mutex> lock(status_mutex); if (style_names.size() < 2048) style_names[id] = name; name_read_error.clear(); }
    } catch (VmEnded&) { throw; }
    catch (const std::exception& error) { std::lock_guard<std::mutex> lock(status_mutex); name_read_error = error.what(); }
}
struct Identity { int deck = -1, position = -1; std::int64_t style = 0; bool arcade = false, deck_known = false; };
Identity identity(void* slot, bool canonical) {
    require_vm(); Identity result;
    if (!slot) return result;
    void* klass = api.object_class(slot);
    result.arcade = api.assignable(stats.arcade_class, klass);
    if (!result.arcade && !api.assignable(stats.normal_class, klass)) return result;
    void* card = invoke(result.arcade ? stats.arcade_card : stats.normal_card, slot);
    if (card) result.style = number<std::int64_t>(stats.card_id, card);
    if (result.style <= 0) return Identity{};
    if (result.arcade) {
        // Arcade slots are not deck members. Their deckIndex accessor can throw
        // in a live battle. A source slot may also be absent; neither condition
        // should prevent the party's six combat parameters from being applied.
        void* source = read<void*>(stats.arcade_source, slot);
        if (source && api.assignable(stats.normal_class, api.object_class(source))) {
            void* deck = invoke(stats.normal_deck, source);
            if (deck && api.assignable(stats.deck_class, api.object_class(deck))) {
                result.deck = number<int>(stats.normal_index, source);
                result.deck_known = valid_deck_index(result.deck);
            }
        }
    } else {
        result.deck = number<int>(stats.normal_index, slot);
        result.deck_known = valid_deck_index(result.deck);
        if (!result.deck_known) return Identity{};
    }
    if (canonical && !result.arcade) {
        void* deck = invoke(stats.normal_deck, slot);
        if (!deck || !api.assignable(stats.deck_class, api.object_class(deck)) || read<int>(stats.deck_index, deck) != result.deck) return Identity{};
        int count = 0;
        for (int position = 0; position < 6; ++position) {
            void* parameters[] = {&position};
            if (invoke(stats.using_slot, deck, parameters) == slot) { result.position = position; ++count; }
        }
        if (count != 1) return Identity{};
    }
    return result;
}
std::shared_ptr<Snapshot> find_player(void* object) {
    for (const auto& player : players) if (player->player.get() == object) return player;
    return {};
}
bool is_current(const Snapshot& player) {
    if (!battle_active || !features[Core].available || !player.roster_current || player.position < 0 || player.position >= 6 || current_module.empty() || current_manager.empty()) return false;
    void* manager = current_manager.get(); void* module = current_module.get();
    return manager && module && player.manager.get() == manager && invoke(core.module_manager, module) == manager;
}
const Style* binding(const Config& settings, const Identity& current) {
    if (!current.deck_known || current.style <= 0) return nullptr;
    for (const auto& row : settings.styles) if (row.enabled && row.deck == current.deck && row.id == current.style) return &row;
    return nullptr;
}

struct ArcadeContext { void* party = nullptr; int cap = 0; };
ArcadeContext arcade_context(void* expected = nullptr) {
    if (!features[Arcade].available) return {};
    void* repository = invoke(arcade.repository, nullptr);
    if (!repository) return {};
    void* state = read<void*>(arcade.status, repository); void* party = read<void*>(arcade.party, repository);
    if (!state || !party || (expected && expected != party)) return {};
    const int phase = number<int>(arcade.state, state);
    if (phase != 1 && phase != 2) return {};
    void* stage = invoke(arcade.stage, state); if (!stage) return {};
    const int cap = number<int>(arcade.stage_max, stage); if (cap < 0) throw std::runtime_error("模拟战上限无效");
    return {party, cap};
}
int uncap(void* party, int level, int ability, bool include, int natural, int cap, const Config& settings) {
    int basis = 0, rate = 0, percent = 0, flat = 0;
    void* basis_parameters[] = {&level, &ability}; basis = number<int>(arcade.basis, party, basis_parameters);
    void* ability_parameters[] = {&ability}; rate = number<int>(arcade.rate, party, ability_parameters);
    if (include) { percent = number<int>(arcade.percent, party, ability_parameters); flat = number<int>(arcade.flat, party, ability_parameters); }
    const int raw = helper::arcade_parameter(basis, rate, percent, flat, include);
    if (natural != std::min(raw, cap)) throw std::runtime_error("原生计算与模拟战核对公式不一致，保留游戏原值");
    if (!settings.arcade_override) return raw;
    return ability == 3 || ability == 4 || ability == 5 ? settings.power : settings.endurance;
}
int arcade_value(const ArcadeContext& context, int ability, const Config& settings, int* natural = nullptr) {
    int level = number<int>(arcade.level, context.party); bool include = true;
    void* parameters[] = {&level, &ability, &include};
    const int original = number<int>(arcade.parameter, context.party, parameters);
    if (natural) *natural = original;
    return uncap(context.party, level, ability, include, original, context.cap, settings);
}

void apply_sp(Snapshot& player, void* object, bool active, const std::shared_ptr<const Config>& settings) {
    if (!player.sp_captured) return;
    const bool opening = active && features[Sp].available && settings->sp == 2;
    if (opening && !player.opening_applied) {
        player.opening_applied = true;
        write(sp.initial, object, 99); set(sp.set_current, object, 99); write(sp.expected, object, 99);
        ++features[Sp].changes;
    } else if (!opening && player.opening_applied) {
        write(sp.initial, object, player.natural_sp);
        const int maximum = number<int>(sp.max, object), value = number<int>(sp.current, object);
        const int restored = std::min(value, maximum);
        set(sp.set_current, object, restored); write(sp.expected, object, restored); player.opening_applied = false;
        ++features[Sp].changes;
    }
}
void write_base(Snapshot& player, void* object, const std::array<std::int64_t, 8>& values) {
    bool changed = false, gauges = false;
    for (std::size_t index = 0; index < 8; ++index) {
        const auto before = index < 2 ? read<std::int64_t>(stats.base[index], object) : read<int>(stats.base[index], object);
        if (before != values[index]) { changed = true; if (index < 2) gauges = true; }
    }
    if (!changed) return;
    std::int64_t old_hp = 0, old_dp = 0, hp = 0, dp = 0;
    if (gauges) {
        old_hp = number<std::int64_t>(stats.max_hp, object); old_dp = number<std::int64_t>(stats.max_dp, object);
        hp = number<std::int64_t>(stats.hp, object); dp = number<std::int64_t>(stats.dp, object);
    }
    player.stats_applied = true;
    for (std::size_t index = 0; index < 8; ++index) {
        if (index < 2) write(stats.base[index], object, values[index]);
        else write(stats.base[index], object, static_cast<int>(values[index]));
    }
    if (gauges) {
        const auto next_hp = scale_gauge(hp, old_hp, number<std::int64_t>(stats.max_hp, object));
        const auto next_dp = scale_gauge(dp, old_dp, number<std::int64_t>(stats.max_dp, object));
        set(stats.set_hp, object, next_hp); set(stats.set_dp, object, next_dp);
        write(stats.expected_hp, object, next_hp); write(stats.expected_dp, object, next_dp);
    }
    ++features[Stats].changes;
}
void maintain(const std::shared_ptr<Snapshot>& player, bool force_restore = false,
    std::shared_ptr<const Config> settings_override = {}, int allowed_override = -1) {
    if (!player || !lifetime.usable_here() || bypass_depth > 0 || natural_depth > 0) return;
    void* object = player->player.get(); if (!object) return;
    const auto settings = settings_override ? std::move(settings_override) : config();
    const bool permitted = allowed_override < 0 ? allowed(*settings) : allowed_override != 0;
    bool active = !force_restore && is_current(*player) && permitted;
    try { apply_sp(*player, object, active, settings); }
    catch (const std::exception& error) { fault(Sp, error.what()); }
    const auto current_revision = revision.load();
    const bool base_active = active && features[Stats].available;
    const bool arcade_pending = base_active && settings->arcade && player->arcade_slot && !player->arcade_applied && !player->team_applied;
    if (!player->stats_captured || (!force_restore && !arcade_pending && settings == player->last_config && current_revision == player->last_revision && base_active == player->last_allowed && features[Stats].available && features[Arcade].available)) return;
    auto wanted = player->natural;
    bool arcade_applied = false, team_applied = false;
    void* slot = nullptr;
    Identity current;
    if (base_active) {
        slot = read<void*>(stats.domain_slot, object); current = identity(slot, false);
    }
    if (base_active && features[Arcade].available && settings->arcade && current.arcade && slot) {
        try {
            auto context = arcade_context(invoke(arcade.slot_party, slot));
            if (context.party) {
                const int abilities[] = {3,5,8,6,4,7};
                for (std::size_t index = 0; index < 6; ++index) wanted[index + 2] = arcade_value(context, abilities[index], *settings);
                arcade_applied = true;
            }
        } catch (const std::exception& error) { fault(Arcade, error.what()); wanted = player->natural; }
    }
    if (current.deck_known && !player->deck_known && current.style == player->style) { player->deck = current.deck; player->deck_known = true; }
    if (base_active && settings->stats && current.deck_known && player->deck_known && current.deck == player->deck && current.style == player->style) {
        std::size_t count = 0;
        for (const auto& other : players) if (is_current(*other) && other->deck_known && other->deck == current.deck && other->style == current.style && other->manager.get() == player->manager.get()) ++count;
        const auto row = count == 1 ? binding(*settings, current) : nullptr;
        if (row) {
            for (std::size_t index = 0; index < 8; ++index) wanted[index] = row->values[index];
            team_applied = true; arcade_applied = false;
        }
    }
    if (!base_active && !player->stats_applied) {
        player->arcade_applied = false; player->team_applied = false;
        player->last_revision = current_revision; player->last_config = settings; player->last_allowed = false; return;
    }
    try {
        write_base(*player, object, wanted);
        if (wanted == player->natural) player->stats_applied = false;
        player->arcade_applied = arcade_applied; player->team_applied = team_applied;
        player->last_revision = current_revision; player->last_config = settings; player->last_allowed = base_active;
    } catch (const std::exception& error) { fault(Stats, error.what()); }
}
void maintain_all(bool force_restore = false) {
    if (players.empty() || !lifetime.usable_here() || bypass_depth > 0 || natural_depth > 0) return;
    const auto snapshot = players;
    const auto settings = config();
    // One roster pass must use one permission decision. Apart from keeping
    // updates coherent, this avoids rereading HTTPComm.BaseUri once per player.
    const int permitted = force_restore ? 0 : (allowed(*settings) ? 1 : 0);
    for (const auto& player : snapshot) maintain(player, force_restore, settings, permitted);
}
void publish_battle(const char* event = nullptr, bool record = false) {
    if (!lifetime.usable_here() || bypass_depth > 0 || natural_depth > 0) return;
    if (!event && !battle_active && players.empty()) return;
    try {
        static auto next_update = std::chrono::steady_clock::time_point{};
        const auto now = std::chrono::steady_clock::now();
        if (!event && now < next_update) return;
        next_update = now + std::chrono::milliseconds(250);
        std::ostringstream out;
        out << "{\"active\":" << (battle_active ? "true" : "false") << ",\"event\":\"" << (event ? event : "observed") << "\",\"players\":[";
        bool first = true, has_arcade = false;
        for (const auto& player : players) {
            if (!is_current(*player)) continue;
            void* object = player->player.get(); if (!object) continue;
            if (!first) out << ',';
            first = false;
            has_arcade = has_arcade || player->arcade_slot;
            out << "{\"position\":" << player->position << ",\"deck\":" << player->deck << ",\"style\":" << player->style
                << ",\"deckKnown\":" << (player->deck_known ? "true" : "false")
                << ",\"arcadeSlot\":" << (player->arcade_slot ? "true" : "false")
                << ",\"arcadeApplied\":" << (player->arcade_applied ? "true" : "false")
                << ",\"teamApplied\":" << (player->team_applied ? "true" : "false")
                << ",\"captured\":" << (player->stats_captured ? "true" : "false") << ",\"values\":[";
            if (player->stats_captured) for (std::size_t index = 0; index < 8; ++index) {
                if (index) out << ',';
                out << (index < 2 ? read<std::int64_t>(stats.base[index], object) : read<int>(stats.base[index], object));
            }
            out << "]}";
        }
        out << "]}";
        std::lock_guard<std::mutex> lock(status_mutex);
        battle_state = out.str();
        battle_diagnostics_error.clear();
        if (record && has_arcade) {
            if (recent_arcade_battles.size() >= 8) recent_arcade_battles.erase(recent_arcade_battles.begin());
            recent_arcade_battles.push_back(battle_state);
        }
    } catch (VmEnded&) { }
    catch (const std::exception& error) {
        std::lock_guard<std::mutex> lock(status_mutex); battle_diagnostics_error = error.what();
    }
}
void clear_players() {
    for (const auto& player : players) { player->player.clear(); player->manager.clear(); }
    players.clear(); player_count = 0; current_manager.clear(); battle_active = false;
    std::lock_guard<std::mutex> lock(status_mutex); battle_state = "{\"active\":false,\"players\":[]}";
}
void capture_player(void* manager, void* object, void* slot, int position) {
    GcRef manager_reference, object_reference, slot_reference;
    if (manager) manager_reference.reset(manager);
    if (object) object_reference.reset(object);
    if (slot) slot_reference.reset(slot);
    manager = manager_reference.get(); object = object_reference.get(); slot = slot_reference.get();
    if (!real_player(object)) return;
    if (players.size() >= 256) throw std::runtime_error("战斗角色记录超过保护上限");
    if (find_player(object)) return;
    auto player = std::make_shared<Snapshot>(); player->player.reset(object); player->manager.reset(manager); player->position = position;
    if (features[Stats].available) {
        const auto current = identity(slot, false); player->deck = current.deck; player->style = current.style; player->arcade_slot = current.arcade; player->deck_known = current.deck_known;
        remember_name(slot);
        for (std::size_t index = 0; index < 8; ++index) player->natural[index] = index < 2 ? read<std::int64_t>(stats.base[index], object) : read<int>(stats.base[index], object);
        player->stats_captured = true;
    }
    if (features[Sp].available) { player->natural_sp = read<int>(sp.initial, object); player->sp_captured = true; }
    players.push_back(player); player_count = static_cast<int>(players.size()); maintain(player);
}
void sync_roster() {
    if (!battle_active || !features[Core].available || current_module.empty()) return;
    void* manager = invoke(core.module_manager, current_module.get());
    if (!manager) { for (const auto& player : players) player->roster_current = false; maintain_all(); return; }
    if (current_manager.get() != manager) {
        maintain_all(true); clear_players(); current_manager.reset(manager); battle_active = true;
    }
    std::set<void*> active;
    std::map<int, int> positions;
    each_item(invoke(core.player_list, manager), "Lily.Battle.BattleCharacterData", 256, [&](void* object) {
        if (!real_player(object) || !active.insert(object).second) return;
        const int position = number<int>(core.initial_position, object);
        if (position < 0 || position >= 6) return;
        void* slot = features[Stats].available ? read<void*>(stats.domain_slot, object) : nullptr;
        capture_player(manager, object, slot, position);
        ++positions[position];
    });
    for (const auto& player : players) player->roster_current = player->manager.get() == manager
        && active.count(player->player.get()) && positions[player->position] == 1;
    maintain_all();
}
void prepare_module(void* object, bool replace_manager) {
    if (current_module.get() != object || replace_manager) {
        maintain_all(true); clear_players(); current_module.reset(object);
    }
    battle_active = false;
}
void ready_module(void* object) {
    if (current_module.get() != object) return;
    void* manager = invoke(core.module_manager, object); if (!manager) return;
    current_manager.reset(manager); battle_active = true; sync_roster(); publish_battle("ready", true);
}
void end_module(void* object) {
    if (current_module.get() != object) return;
    publish_battle("ended", true);
    maintain_all(true); clear_players(); current_module.clear();
}

void* party_context() {
    if (!features[Party].available || current_party_state.empty()) return nullptr;
    return read<void*>(party_methods.state_context, current_party_state.get());
}
void each_party_deck(const std::function<void(void*)>& action) {
    void* context = party_context(); if (!context) return;
    each_item(read<void*>(party_methods.context_decks, context), "Lily.DomainDeck", static_cast<int>(kMaximumCatalogDecks), action);
}
bool checked_deck(void* deck, int index) {
    return deck && api.assignable(stats.deck_class, api.object_class(deck)) && read<int>(stats.deck_index, deck) == index;
}
void* find_deck(int index) {
    void* result = nullptr;
    each_party_deck([&](void* deck) {
        if (!checked_deck(deck, index)) return;
        if (result && result != deck) throw std::runtime_error("当前编组存在重复队伍编号");
        result = deck;
    });
    if (result) return result;
    // Some special decks are supplied directly to battle instead of appearing in
    // the ordinary repository. Read their actual slot's deck, never infer by style.
    result = nullptr;
    for (const auto& player : players) {
        if (!is_current(*player) || !player->deck_known || player->deck != index) continue;
        void* slot = read<void*>(stats.domain_slot, player->player.get());
        if (!slot) continue;
        if (api.assignable(stats.arcade_class, api.object_class(slot))) slot = read<void*>(stats.arcade_source, slot);
        if (!slot || !api.assignable(stats.normal_class, api.object_class(slot))) continue;
        void* deck = invoke(stats.normal_deck, slot);
        if (!checked_deck(deck, index)) continue;
        if (result && result != deck) throw std::runtime_error("当前战斗队伍编号不唯一");
        result = deck;
    }
    if (result) return result;
    void* repository = invoke(stats.domain_deck, nullptr);
    if (repository) { void* parameters[] = {&index}; result = invoke(stats.find_deck, repository, parameters); }
    return checked_deck(result, index) ? result : nullptr;
}
void refresh_decks(bool force = false) {
    static auto next_update = std::chrono::steady_clock::time_point{};
    const auto now = std::chrono::steady_clock::now();
    if ((!force && now < next_update) || !features[Stats].available || !stats.created_decks.info || !local_matches(*config())) return;
    next_update = now + std::chrono::milliseconds(750);
    std::set<int> indexes;
    void* repository = invoke(stats.domain_deck, nullptr);
    if (repository) each_item(invoke(stats.created_decks, repository), "System.Int32", static_cast<int>(kMaximumCatalogDecks), [&](void* boxed_index) {
        void* value = boxed_index ? api.object_unbox(boxed_index) : nullptr;
        if (!value) throw std::runtime_error("队伍编号结果为空");
        int index; std::memcpy(&index, value, sizeof(index));
        if (valid_deck_index(index)) indexes.insert(index);
    });
    each_party_deck([&](void* deck) {
        if (deck && api.assignable(stats.deck_class, api.object_class(deck))) {
            const int index = read<int>(stats.deck_index, deck);
            if (valid_deck_index(index)) indexes.insert(index);
        }
    });
    for (const auto& player : players) if (is_current(*player) && player->deck_known) indexes.insert(player->deck);
    if (indexes.size() > kMaximumCatalogDecks) throw std::runtime_error("实际队伍数量超过读取保护上限");
    std::vector<int> ordered;
    for (int index : indexes) if (index >= 0) ordered.push_back(index);
    for (auto index = indexes.rbegin(); index != indexes.rend(); ++index) if (*index < 0) ordered.push_back(*index);
    std::ostringstream catalog; catalog << '[';
    for (std::size_t position = 0; position < ordered.size(); ++position) {
        if (position) catalog << ',';
        catalog << "{\"index\":" << ordered[position] << ",\"name\":" << json_string(deck_label(ordered[position])) << '}';
    }
    catalog << ']';
    { std::lock_guard<std::mutex> lock(status_mutex); deck_catalog_json = catalog.str(); deck_read_error.clear(); }
    { std::lock_guard<std::mutex> lock(capture_mutex); capture_catalog = ordered; }
    std::set<int> missing;
    {
        std::lock_guard<std::mutex> lock(status_mutex);
        for (const auto& row : config()->styles) if (row.id > 0 && !style_names.count(row.id)) missing.insert(row.deck);
    }
    for (int index : missing) {
        void* deck = find_deck(index); if (!deck) continue;
        for (int position = 0; position < 6; ++position) {
            void* parameters[] = {&position}; remember_name(invoke(stats.using_slot, deck, parameters));
        }
    }
}

void update_capture_detail() {
    if (capture_queue.pending) {
        capture_detail = capture_queue.target == kCaptureAll
            ? "正在读取全部队伍原值（" + std::to_string(capture_queue.scanned) + "/" + std::to_string(capture_queue.requested.size()) + "）；请保持游戏正常运行"
            : "等待读取" + deck_label(capture_queue.target) + "；请在游戏中打开该队伍";
    } else if (capture_queue.target != kCaptureAll) {
        if (!capture_queue.failed.empty()) capture_detail = "编组原值读取失败：" + capture_queue.error;
        else if (!capture_queue.empty.empty()) capture_detail = deck_label(capture_queue.target) + "暂无可读取的角色";
        else capture_detail = "已在游戏回调中读取" + deck_label(capture_queue.target) + "的 "
            + std::to_string(captured_decks[capture_queue.target].size()) + " 名角色原值";
    } else {
        capture_detail = "已读取 " + std::to_string(capture_queue.populated.size()) + " 个编组原值；空编组 "
            + std::to_string(capture_queue.empty.size()) + " 个，读取失败 " + std::to_string(capture_queue.failed.size()) + " 个";
    }
}
void scan_requested_deck() {
    int requested;
    std::uint64_t sequence;
    {
        std::lock_guard<std::mutex> lock(capture_mutex);
        if (!capture_queue.pending) return;
        requested = capture_queue.next; sequence = capture_queue.sequence;
    }
    if (!valid_deck_index(requested) || !features[Stats].available || natural_depth > 0) return;
    const auto settings = config();
    if (!local_matches(*settings)) return;
    std::vector<Style> rows;
    std::string failure;
    try {
        void* deck = find_deck(requested);
        if (deck) {
            if (!checked_deck(deck, requested)) throw std::runtime_error("队伍类型尚未就绪");
            std::set<std::int64_t> identities;
            for (int position = 0; position < 6; ++position) {
                void* slot_parameters[] = {&position}; void* slot = invoke(stats.using_slot, deck, slot_parameters); if (!slot) continue;
                const auto current = identity(slot, true);
                if (current.arcade || current.deck != requested || current.position != position || current.style <= 0 || !identities.insert(current.style).second)
                    throw std::runtime_error("队伍成员不唯一或风格尚未就绪");
                Style row; row.deck = requested; row.position = position; row.id = current.style;
                remember_name(slot);
                for (std::size_t index = 0; index < 8; ++index) row.values[index] = number<int>(stats.normal_values[index], slot);
                rows.push_back(row);
            }
        }
        Config check; check.styles = rows;
        if (!valid(check)) throw std::runtime_error("队伍原值超出设置输入范围");
    } catch (const std::exception& error) {
        failure = error.what(); rows.clear();
    }
    std::lock_guard<std::mutex> lock(capture_mutex);
    if (!capture_queue.finish(sequence, requested, !rows.empty(), failure)) return;
    if (failure.empty()) captured_decks[requested] = std::move(rows);
    update_capture_detail();
}
void tick() {
    if (bypass_depth > 0 || natural_depth > 0 || !lifetime.usable_here()) return;
    static auto next_refresh = std::chrono::steady_clock::time_point{};
    const auto now = std::chrono::steady_clock::now();
    if (now < next_refresh) return;
    next_refresh = now + std::chrono::milliseconds(100);
    try { sync_roster(); }
    catch (const std::exception& error) { fault(Core, error.what()); }
    try { refresh_decks(); }
    catch (const std::exception& error) { std::lock_guard<std::mutex> lock(status_mutex); deck_read_error = error.what(); }
    try { scan_requested_deck(); }
    catch (const std::exception& error) { std::lock_guard<std::mutex> lock(capture_mutex); capture_detail = "读取未完成：" + std::string(error.what()); }
    const auto current_revision = revision.load();
    if (arcade.reset.info && arcade.repository.info && arcade.party.info && (arcade_dirty.load() || arcade_revision != current_revision)) {
        try {
            if (!local_matches(*config())) return;
            void* repository = invoke(arcade.repository, nullptr);
            if (repository) { void* party = read<void*>(arcade.party, repository); if (party) { (void)invoke(arcade.reset, party); arcade_revision = current_revision; arcade_dirty = false; } }
        } catch (const std::exception& error) { fault(Arcade, error.what()); }
    }
}
template<class Action> void work(Group group, Action action, bool refresh_state = true, bool publish_state = true) {
    if (!lifetime.usable_here() || bypass_depth > 0) return;
    try {
        std::lock_guard<std::recursive_mutex> lock(game_mutex);
        if (refresh_state) tick();
        if (features[group].available) action();
        else {
            maintain_all();
            if (!features[Core].available && !players.empty()) { clear_players(); current_module.clear(); }
        }
        if (publish_state) publish_battle();
    }
    catch (VmEnded&) { }
    catch (const std::exception& error) { fault(group, error.what()); }
}
void maintain_object(void* object) { maintain(find_player(object)); }
bool sp_active(void* object, const Config& settings, int mode) {
    if (natural_depth > 0 || settings.sp != mode || !features[Sp].available || !allowed(settings)) return false;
    auto player = find_player(object); return player && is_current(*player) && real_player(object);
}
int override_slot(void* object, int column, void* specified, int natural) {
    (void)specified;
    if (column < 0 || natural_depth > 0) return natural;
    const auto settings = config(); if (!settings->stats || !allowed(*settings)) return natural;
    GcRef object_reference;
    if (!object) return natural;
    object_reference.reset(object);
    object = object_reference.get();
    auto current = identity(object, true); if (current.style <= 0) return natural;
    if (current.arcade) {
        std::size_t matches = 0;
        for (const auto& player : players) if (player->deck == current.deck && player->style == current.style && is_current(*player) && read<void*>(stats.domain_slot, player->player.get()) == object) ++matches;
        if (matches != 1) return natural;
    }
    const auto row = binding(*settings, current); if (!row) return natural;
    const int result = row->values[column]; if (result != natural) ++features[Stats].changes; return result;
}

void reset_arcade_cache() {
    if (!arcade.reset.info || !arcade.repository.info || !arcade.party.info || !local_matches(*config())) return;
    void* repository = invoke(arcade.repository, nullptr);
    if (repository) { void* party = read<void*>(arcade.party, repository); if (party) (void)invoke(arcade.reset, party); }
}

void* create_player(void* object, void* slot, int team, int position, void* method) {
    auto permit = lifetime.acquire();
    work(Core, [&] { reset_arcade_cache(); });
    void* result = nullptr;
    { Natural natural; result = original<void* (*)(void*,void*,int,int,void*)>(CreatePlayer)(object,slot,team,position,method); }
    GcRef result_reference, slot_reference;
    if (result) result_reference.reset(result);
    if (slot) slot_reference.reset(slot);
    if (permit) work(Core, [&] { reset_arcade_cache(); capture_player(object,result_reference.get(),slot_reference.get(),position); });
    return result;
}
void dispose_manager(void* object, void* method) {
    auto permit = lifetime.acquire();
    work(Core, [&] {
        for (const auto& player : players) if (player->manager.get() == object) maintain(player, true);
        for (auto iterator = players.begin(); iterator != players.end();) {
            if ((*iterator)->manager.get() == object) { (*iterator)->player.clear(); (*iterator)->manager.clear(); iterator = players.erase(iterator); }
            else ++iterator;
        }
        player_count = static_cast<int>(players.size());
        if (current_manager.get() == object) { current_manager.clear(); battle_active = false; }
    });
    original<VoidMethod>(DisposeManager)(object,method);
}
void module_create(void* object, void* method) {
    auto permit = lifetime.acquire(); work(Core, [&] { prepare_module(object,true); });
    { Natural natural; original<VoidMethod>(ModuleCreate)(object,method); }
    if (permit) work(Core, [&] { ready_module(object); });
}
void module_begin(void* object, void* method) {
    auto permit = lifetime.acquire(); work(Core, [&] { prepare_module(object,false); });
    { Natural natural; original<VoidMethod>(ModuleBegin)(object,method); }
    if (permit) work(Core, [&] { ready_module(object); });
}
void party_begin(void* object, void* method) {
    auto permit = lifetime.acquire();
    original<VoidMethod>(PartyBegin)(object, method);
    if (permit) work(Party, [&] { current_party_state.reset(object); refresh_decks(true); });
}
void party_end(void* object, void* method) {
    auto permit = lifetime.acquire();
    if (permit) work(Party, [&] { if (current_party_state.get() == object) current_party_state.clear(); });
    original<VoidMethod>(PartyEnd)(object, method);
}
void module_headless(void* object, void* view, void* method) {
    auto permit = lifetime.acquire(); work(Core, [&] { prepare_module(object,false); });
    { Natural natural; original<PointerMethod>(ModuleHeadless)(object,view,method); }
    if (permit) work(Core, [&] { ready_module(object); });
}
void module_end(void* object, void* method) {
    auto permit = lifetime.acquire(); work(Core, [&] { end_module(object); }); original<VoidMethod>(ModuleEnd)(object,method);
}
void module_dispose(void* object, void* method) {
    auto permit = lifetime.acquire(); work(Core, [&] { end_module(object); }); original<VoidMethod>(ModuleDispose)(object,method);
}
void state_end(void* object, void* method) {
    auto permit = lifetime.acquire();
    work(Core, [&] { void* module = read<void*>(core.state_module, object); if (module) end_module(module); });
    original<VoidMethod>(StateEnd)(object,method);
}

int normal_slot(void* object, int ability, void* card, bool ignore_support, bool ignore_limit, void* method) {
    auto permit = lifetime.acquire();
    int result = original<int (*)(void*,int,void*,bool,bool,void*)>(NormalSlot)(object,ability,card,ignore_support,ignore_limit,method);
    if (permit) work(Stats, [&] { result = override_slot(object,ability_column(ability),card,result); }, false, false);
    return result;
}
int arcade_slot(void* object, int ability, void* card, void* method) {
    return original<int (*)(void*,int,void*,void*)>(ArcadeSlot)(object,ability,card,method);
}
int arcade_slot_get(HookId id, void* object, void* method, int column) {
    (void)column;
    return original<IntMethod>(id)(object,method);
}
int arcade_power(void* object, void* method) { return arcade_slot_get(ArcadePower,object,method,2); }
int arcade_dexterity(void* object, void* method) { return arcade_slot_get(ArcadeDexterity,object,method,3); }
int arcade_toughness(void* object, void* method) { return arcade_slot_get(ArcadeToughness,object,method,4); }
int arcade_spirit(void* object, void* method) { return arcade_slot_get(ArcadeSpirit,object,method,5); }
int arcade_wisdom(void* object, void* method) { return arcade_slot_get(ArcadeWisdom,object,method,6); }
int arcade_luck(void* object, void* method) { return arcade_slot_get(ArcadeLuck,object,method,7); }
int player_attribute(HookId id, void* object, void* method) {
    auto permit = lifetime.acquire(); work(Stats, [&] { maintain_object(object); }); return original<IntMethod>(id)(object,method);
}
int player_power(void* object, void* method) { return player_attribute(PlayerPower,object,method); }
int player_dexterity(void* object, void* method) { return player_attribute(PlayerDexterity,object,method); }
int player_toughness(void* object, void* method) { return player_attribute(PlayerToughness,object,method); }
int player_spirit(void* object, void* method) { return player_attribute(PlayerSpirit,object,method); }
int player_wisdom(void* object, void* method) { return player_attribute(PlayerWisdom,object,method); }
int player_luck(void* object, void* method) { return player_attribute(PlayerLuck,object,method); }
std::int64_t player_max_hp(void* object, void* method) { auto permit = lifetime.acquire(); work(Stats,[&]{maintain_object(object);}); return original<LongMethod>(PlayerMaxHp)(object,method); }
std::int64_t player_max_dp(void* object, void* method) { auto permit = lifetime.acquire(); work(Stats,[&]{maintain_object(object);}); return original<LongMethod>(PlayerMaxDp)(object,method); }

int free_cost(void* object, int natural) {
    const auto settings = config(); maintain_object(object);
    if (sp_active(object,*settings,1)) { if (natural != 0) ++features[Sp].changes; return 0; } return natural;
}
int cost(void* object, void* skill, void* method) {
    auto permit = lifetime.acquire(); int result = original<int (*)(void*,void*,void*)>(Cost)(object,skill,method);
    if (permit) work(Sp,[&]{result=free_cost(object,result);}, true, false); return result;
}
int cost_ref(void* object, void* skill, void** statuses, void* method) {
    auto permit = lifetime.acquire(); int result = original<int (*)(void*,void*,void**,void*)>(CostRef)(object,skill,statuses,method);
    if (permit) work(Sp,[&]{result=free_cost(object,result);}, true, false); return result;
}
int selected_cost(void* object, void* skill, void* method) {
    auto permit = lifetime.acquire(); int result = original<int (*)(void*,void*,void*)>(SelectedCost)(object,skill,method);
    if (permit) work(Sp,[&]{result=free_cost(object,result);}, true, false); return result;
}
void pre_consume(void* object, void* skill, void* method) {
    auto permit = lifetime.acquire(); original<PointerMethod>(PreConsume)(object,skill,method);
    if (permit) work(Sp,[&]{
        maintain_object(object); if (!sp_active(object,*config(),1)) return;
        const int value = number<int>(sp.current,object);
        if (read<int>(sp.consume,object) != 0 || read<int>(sp.expected,object) != value) ++features[Sp].changes;
        write(sp.consume,object,0); write(sp.expected,object,value);
    }, true, false);
}
void consume(void* object, void* method) {
    auto permit = lifetime.acquire();
    work(Sp,[&]{ maintain_object(object); if (!sp_active(object,*config(),1)) return;
        if (read<int>(sp.consume,object) != 0) { write(sp.consume,object,0); ++features[Sp].changes; }
    }, true, false); original<VoidMethod>(Consume)(object,method);
}
int max_sp(void* object, void* method) {
    auto permit = lifetime.acquire(); work(Sp,[&]{maintain_object(object);}, true, false); int result = original<IntMethod>(MaxSp)(object,method);
    if (permit) work(Sp,[&]{if(sp_active(object,*config(),2) && result < 99){result=99;++features[Sp].changes;}}, true, false); return result;
}
int get_sp(void* object, void* method) { auto permit=lifetime.acquire();work(Sp,[&]{maintain_object(object);}, true, false);return original<IntMethod>(GetSp)(object,method); }
void after_reset(void* object) {
    maintain_object(object); if (!sp_active(object,*config(),2)) return;
    if (number<int>(sp.current,object) != 99 || read<int>(sp.expected,object) != 99) ++features[Sp].changes;
    set(sp.set_current,object,99); write(sp.expected,object,99);
}
void reset_xp(void* object, void* method) { auto permit=lifetime.acquire();original<VoidMethod>(ResetXp)(object,method);if(permit)work(Sp,[&]{after_reset(object);}, true, false); }
void reset_status(void* object, void* data, void* method) { auto permit=lifetime.acquire();original<PointerMethod>(ResetStatus)(object,data,method);if(permit)work(Sp,[&]{after_reset(object);}, true, false); }
void reset_wild(void* object, void* data, void* method) { auto permit=lifetime.acquire();original<PointerMethod>(ResetWild)(object,data,method);if(permit)work(Sp,[&]{after_reset(object);}, true, false); }
void reset_wild_v2(void* object, void* area, void* data, void* method) { auto permit=lifetime.acquire();original<void(*)(void*,void*,void*,void*)>(ResetWildV2)(object,area,data,method);if(permit)work(Sp,[&]{after_reset(object);}, true, false); }
void reset_prev(void* object, void* data, void* method) { auto permit=lifetime.acquire();original<PointerMethod>(ResetPrev)(object,data,method);if(permit)work(Sp,[&]{after_reset(object);}, true, false); }

void* active_dungeon(void* expected = nullptr) {
    const auto settings = config(); if (!settings->dungeon || !allowed(*settings)) return nullptr;
    void* repository = invoke(dungeon.repository,nullptr); if (!repository) return nullptr;
    void* current = invoke(dungeon.current,repository); if (!current || (expected && expected != current)) return nullptr;
    if (number<int>(dungeon.state,current) != 1 || number<int>(dungeon.max,current) < 100) return nullptr;
    void* user = invoke(dungeon.user,nullptr); if (!user) return nullptr;
    void* data = invoke(dungeon.user_current,user); if (!data || number<int>(dungeon.data_state,data) != 1) return nullptr;
    if (number<std::int64_t>(dungeon.id,current) != number<std::int64_t>(dungeon.data_id,data)) return nullptr;
    return data;
}
void dungeon_consume(void* object, int amount, void* method) {
    auto permit=lifetime.acquire(); int effective=amount;
    work(Dungeon,[&]{
        void* data=active_dungeon(object); if (!data) return;
        const int before=number<int>(dungeon.data_cost,data);
        if (before != 100) set(dungeon.data_set,data,100);
        effective=0; if (amount != 0 || before != 100) ++features[Dungeon].changes;
    }, true, false); original<void(*)(void*,int,void*)>(DungeonConsume)(object,effective,method);
}
void dungeon_set(void* object, int amount, void* method) {
    auto permit=lifetime.acquire(); int effective=amount;
    work(Dungeon,[&]{if(active_dungeon() == object){effective=100;if(amount != 100)++features[Dungeon].changes;}}, true, false);
    original<void(*)(void*,int,void*)>(DungeonSet)(object,effective,method);
}
int arcade_parameter_hook(void* object, int level, int ability, bool include, void* method) {
    auto permit=lifetime.acquire(); GcRef object_reference; if (object) object_reference.reset(object);
    object = object_reference.get();
    int result=original<int(*)(void*,int,int,bool,void*)>(ArcadeParameter)(object,level,ability,include,method);
    if(permit)work(Arcade,[&]{
        const auto settings=config();if(!settings->arcade || ability_column(ability)<2 || !allowed(*settings))return;
        auto context=arcade_context(object);if(!context.party)return;
        int next=uncap(object,level,ability,include,result,context.cap,*settings);if(next!=result)++features[Arcade].changes;result=next;
    }, true, false);
    return result;
}
int arcade_mean(HookId id, void* object, void* method, bool attack) {
    auto permit=lifetime.acquire(); GcRef object_reference; if (object) object_reference.reset(object);
    object = object_reference.get();
    work(Arcade,[&]{const auto settings=config();if(settings->arcade && allowed(*settings) && arcade_context(object).party)(void)invoke(arcade.reset,object);}, true, false);
    int result=0;{Natural natural;result=original<IntMethod>(id)(object,method);}
    if(permit)work(Arcade,[&]{
        const auto settings=config();if(!settings->arcade || !allowed(*settings))return;
        auto context=arcade_context(object);if(!context.party)return;
        const int attack_types[]={3,5,4}, defense_types[]={8,6,7}; const int* abilities=attack?attack_types:defense_types;
        std::int64_t natural_sum=0, next_sum=0;
        for(int index=0;index<3;++index){int natural=0;next_sum+=arcade_value(context,abilities[index],*settings,&natural);natural_sum+=natural;}
        if(result != saturate(natural_sum/3))throw std::runtime_error("模拟战力气/耐久与三项均值不一致，保留游戏原值");
        const int next=saturate(next_sum/3);if(next!=result)++features[Arcade].changes;result=next;
        (void)invoke(arcade.reset,object);
    }, true, false);
    return result;
}
int arcade_attack(void* object, void* method){return arcade_mean(ArcadeAttack,object,method,true);}
int arcade_defense(void* object, void* method){return arcade_mean(ArcadeDefense,object,method,false);}

void request_fault(const std::string& detail) {
    request_observers_available = false; clear_pending_requests();
    peer_origin("", "");
    {
        std::lock_guard<std::mutex> lock(status_mutex);
        request_observer_detail = "请求观察已停用：" + detail;
    }
    log("request observation disabled: " + detail);
}
// Observe the same game-owned request BEFORE and AFTER the bootstrap Send proxy.
// InternalSetUrl stays pristine: no hook, no replacement URL and no routing writes.
void* request_send(void* object, void* method) {
    auto permit = lifetime.acquire();
    if (permit && bypass_depth == 0) peer_ready();
    std::shared_ptr<PendingRequest> sample;
    if (permit && bypass_depth == 0 && request_observers_available.load()) {
        ++request_send_calls;
        try {
            std::lock_guard<std::recursive_mutex> lock(game_mutex);
            check_owner(object, request_get_url.owner);
            const auto base = current_request_base();
            std::string suffix;
            const auto source_url = managed_ascii(invoke(request_get_url, object), 8192);
            if (game_request_suffix(base, source_url, suffix)) {
                if (!method) ++request_null_methods;
                // IL2CPP AOT non-generic call sites legitimately pass nullptr MethodInfo.
                // Keep the observed exact entry/object/source checks and forward it unchanged.
                if (method && method != request_send_method.info) {
                    ++request_unexpected_methods;
                    observed_request_base = base; observed_request_origin.clear(); request_origin_seen = true;
                    peer_origin(base, ""); ++request_rejections;
                } else {
                    if (pending_requests.size() >= 64) {
                        pending_requests.front()->request.clear(); pending_requests.erase(pending_requests.begin()); ++request_rejections;
                    }
                    sample = std::make_shared<PendingRequest>();
                    pending_requests.push_back(sample);
                    sample->request.reset(object); sample->base = base; sample->suffix = std::move(suffix); ++request_sources;
                }
            } else if (request_origin_seen && observed_request_base != base) {
                observed_request_base = base; observed_request_origin.clear(); peer_origin(base, "");
            }
        } catch (VmEnded&) { }
        catch (const std::exception& error) {
            std::lock_guard<std::recursive_mutex> lock(game_mutex); request_fault(error.what());
        }
    }
    // Forward exactly once, unchanged, with no module mutex held.
    void* result = original<void*(*)(void*,void*)>(RequestSend)(object, method);
    if (!permit || bypass_depth > 0 || !request_observers_available.load() || !sample) return result;
    try {
        std::lock_guard<std::recursive_mutex> lock(game_mutex);
        const auto found = std::find(pending_requests.begin(), pending_requests.end(), sample);
        const auto base = current_request_base();
        std::string final_origin;
        if (found != pending_requests.end() && result && base == sample->base && sample->request.get() == object) {
            const auto actual = managed_ascii(invoke(request_get_url, object), 8192);
            final_origin = final_game_origin(sample->suffix, actual);
        }
        sample->request.clear();
        if (found != pending_requests.end()) pending_requests.erase(found);
        const bool changed = !request_origin_seen || observed_request_base != base || observed_request_origin != final_origin;
        observed_request_base = base; observed_request_origin = final_origin; request_origin_seen = true;
        peer_origin(base, final_origin);
        if (final_origin.empty()) ++request_rejections; else ++request_matches;
        {
            std::lock_guard<std::mutex> state_lock(status_mutex);
            request_observer_detail = final_origin.empty() ? "实际游戏请求的地址、原路径或发送结果未通过检查" : "已回读同一游戏请求：本机地址、原路径和发送结果均匹配";
        }
        if (changed) log(final_origin.empty() ? "game request origin proof rejected; original request forwarded" : "game request origin proof verified; final origin=" + final_origin);
    } catch (VmEnded&) { }
    catch (const std::exception& error) {
        std::lock_guard<std::recursive_mutex> lock(game_mutex); request_fault(error.what());
    }
    return result;
}

HookSlot init_slot, utf16_slot, shutdown_slot;
bool target_loaded = false;
const char* leaf(const char* path) { const char* slash = path ? std::strrchr(path,'/') : nullptr; return slash ? slash+1 : path; }
// MethodInfo/entry addresses were captured in the successful init callback.
// This function calls NO IL2CPP API: it only inspects current code/ELF/maps.
int try_install_request_observers(std::string& detail) {
    if (request_observers_available.load()) return 0;
    bool awaiting_bootstrap = false;
    std::string source; std::vector<HookSlot*> slots; int result = -1;
    try {
        if (!request_metadata_bound.load() || !request_send_method.entry || request_send_method.shared_on_owner)
            throw std::runtime_error("请求方法未绑定或共享原生入口");
        if (hooks[RequestSend].installed) throw std::runtime_error("请求观察存在未确认的已安装入口，需要完整重启");
        std::ifstream stream("/proc/self/maps"); ProcessMaps maps(stream);
        const auto entry = arm64_callable(reinterpret_cast<std::uintptr_t>(request_send_method.entry),
            [&](auto start, void* output, std::size_t size) { return maps.read(start, output, size); },
            [&](auto final) {
                Dl_info proxy{};
                if (!dladdr(reinterpret_cast<void*>(final), &proxy) || !proxy.dli_fname) return false;
                const char* module = leaf(proxy.dli_fname);
                if (std::strcmp(module, "libil2cpp.so") == 0) {
                    if (reinterpret_cast<std::uintptr_t>(proxy.dli_fbase) != memory.base || !memory.contains(reinterpret_cast<void*>(final), 4, true)) return false;
                    awaiting_bootstrap = true; return false; // Never claim a raw UNIQUE hook.
                }
                if (std::strcmp(module, "libseraph_bootstrap.so") != 0) return false;
                (void)verified_module(reinterpret_cast<void*>(final), "libseraph_bootstrap.so", maps);
                source = request_send_method.label + " -> " + module; return true;
            });
        hooks[RequestSend].address = reinterpret_cast<void*>(entry);
        hooks[RequestSend].replacement = reinterpret_cast<void*>(request_send);
        slots.push_back(&hooks[RequestSend]);
        if (!install_hooks(slots, backend_hook, backend_unhook, installed_entries, detail)) throw std::runtime_error(detail);
        request_observers_available = true; request_observer_retry_pending = false;
        detail = "已观察bootstrap Send代理，等待实际游戏请求；InternalSetUrl保持原样"; result = 0;
    } catch (const std::exception& error) {
        if (awaiting_bootstrap) {
            request_observer_retry_pending = true;
            detail = "等待bootstrap安装Send代理；未占用原始Unity入口"; result = 1;
        } else {
            request_observer_retry_pending = false; detail = "请求观察不可用：" + std::string(error.what());
        }
    }
    request_observer_hooks = hooks[RequestSend].installed ? 1 : 0;
    {
        std::lock_guard<std::mutex> lock(status_mutex); request_observer_detail = detail;
        request_observer_source = source.empty() ? "等待已验证的bootstrap Send代理" : source;
    }
    return result;
}
void install_request_observers(Resolver& resolver) {
    std::string detail;
    try {
        auto request = resolver.klass("UnityEngine.UnityWebRequestModule.dll", "UnityEngine.Networking", "UnityWebRequest");
        request_get_url = resolver.method(request, "get_url", "System.String");
        request_send_method = resolver.method(request, "SendWebRequest", "UnityEngine.Networking.UnityWebRequestAsyncOperation");
        request_metadata_bound = true; (void)try_install_request_observers(detail);
    } catch (const std::exception& error) {
        request_metadata_bound = false; request_observer_retry_pending = false;
        detail = "请求元数据不可用：" + std::string(error.what());
        std::lock_guard<std::mutex> lock(status_mutex); request_observer_detail = detail;
    }
    log("request observers: " + detail);
}
void start_request_observer_retry() {
    if (!request_metadata_bound.load() || !request_observer_retry_pending.load() ||
        request_observers_available.load() || request_observer_retry_started.exchange(true)) return;
    try {
        std::thread([] {
            for (int attempt = 0; attempt < 600; ++attempt) {
                if (shutdown_seen.load() || request_observers_available.load() || !lifetime.ready()) return;
                int result = 1; std::string detail;
                {
                    // Protect only hook publication against shutdown. NO metadata,
                    // IL2CPP calls or peer_ready dispatch is allowed on this worker.
                    auto permit = lifetime.acquire(); if (!permit) return;
                    // Shutdown holds install_mutex while draining permits: do not wait.
                    std::unique_lock<std::mutex> lock(install_mutex, std::try_to_lock);
                    if (lock.owns_lock() && permit) result = try_install_request_observers(detail);
                }
                if (result <= 0) { log("request observer retry: " + detail); return; }
                std::this_thread::sleep_for(std::chrono::milliseconds(100));
            }
            request_observer_retry_pending = false;
            const std::string detail = "等待bootstrap Send代理超时；未改原始Unity入口，其他功能保留";
            { std::lock_guard<std::mutex> lock(status_mutex); request_observer_detail = detail; }
            log("request observer retry: " + detail);
        }).detach();
    } catch (const std::exception& error) {
        request_observer_retry_pending = false; log("request observer worker unavailable: " + std::string(error.what()));
    }
}
std::string process_name() {
    std::ifstream stream("/proc/self/cmdline",std::ios::binary); std::array<char,512> bytes{};
    stream.read(bytes.data(),static_cast<std::streamsize>(bytes.size()));
    auto end=std::find(bytes.begin(),bytes.end(),'\0'); if(end==bytes.end())return{};
    return std::string(bytes.begin(),end);
}
bool find_loaded() {
    bool found=false;
    dl_iterate_phdr([](dl_phdr_info* info,std::size_t,void* data){
        if(info->dlpi_name && std::strcmp(leaf(info->dlpi_name),"libil2cpp.so")==0){*static_cast<bool*>(data)=true;return 1;}return 0;
    },&found);return found;
}
ModuleMemory verified_module(void* symbol, const char* expected, const ProcessMaps& maps) {
    Dl_info information{};
    if(!symbol)throw std::runtime_error(std::string("当前模块缺少导出：")+expected);
    if(!dladdr(symbol,&information) || !information.dli_fbase || !information.dli_fname)
        throw std::runtime_error("无法读取导出的实际 ELF 所属映射");
    if(std::strcmp(leaf(information.dli_fname),expected)!=0)
        throw std::runtime_error(std::string("导出所属模块与预期不一致：")+leaf(information.dli_fname));
    ModuleMemory result;result.base=reinterpret_cast<std::uintptr_t>(information.dli_fbase);
    dl_iterate_phdr([](dl_phdr_info* info,std::size_t,void* data){
        auto* target=static_cast<ModuleMemory*>(data);if(info->dlpi_addr!=target->base)return 0;
        if(info->dlpi_phnum==0 || info->dlpi_phnum>128)return 1;
        for(std::size_t index=0;index<info->dlpi_phnum;++index){
            const auto& header=info->dlpi_phdr[index];if(header.p_type!=PT_LOAD || header.p_vaddr>UINTPTR_MAX-target->base)continue;
            target->segments.push_back({target->base+static_cast<std::uintptr_t>(header.p_vaddr),static_cast<std::size_t>(header.p_filesz),(header.p_flags&PF_R)!=0,(header.p_flags&PF_X)!=0});
        }return 1;
    },&result);
    if(result.segments.empty())throw std::runtime_error("dl_iterate_phdr 未返回当前模块的 LOAD 段");
    Elf64_Ehdr header{};
    if(!result.contains(reinterpret_cast<void*>(result.base),sizeof(header)) || !maps.read(result.base,&header,sizeof(header),false))
        throw std::runtime_error("当前模块的 ELF 头不在可读映射内");
    if(std::memcmp(header.e_ident,ELFMAG,SELFMAG)!=0 || header.e_ident[EI_CLASS]!=ELFCLASS64 || header.e_ident[EI_DATA]!=ELFDATA2LSB || header.e_machine!=EM_AARCH64)
        throw std::runtime_error("当前模块的映射不是 ARM64 little-endian ELF64");
    if(!result.contains(symbol,4,true) || !maps.contains(reinterpret_cast<std::uintptr_t>(symbol),4))
        throw std::runtime_error("导出不在当前模块的可读执行段内");
    return result;
}
int client_hook(void* address,void* replacement,void** original) { return client_hooks.install(address,replacement,original); }
int client_unhook(void* address) { return client_hooks.remove(address); }

int peer_hook(void* address, void* replacement, void** original) {
    std::lock_guard<std::mutex> lock(peer_hook_mutex);
    if (shutdown_seen.load() || !lifetime.ready() || !memory.contains(address, 4, true)) return -1101;
    try {
        std::ifstream stream("/proc/self/maps"); ProcessMaps maps(stream);
        (void)verified_module(replacement, "libseraph_shopfix.so", maps);
        if (!peer_entries.insert(address).second) return -1102;
        const int result = client_hooks.install(address, replacement, original);
        if (result != 0) peer_entries.erase(address);
        return result;
    } catch (...) { peer_entries.erase(address); return -1103; }
}
int peer_unhook(void* address) {
    std::lock_guard<std::mutex> lock(peer_hook_mutex);
    if (!peer_entries.count(address)) return -1104;
    const int result = client_hooks.remove(address);
    if (result == 0) peer_entries.erase(address);
    return result;
}
int peer_subscribe(const seraph_bridge::Consumer* input) {
    if (process_name() != kTarget || !lsposed_ready.load()) return -1110;
    try {
        std::ifstream stream("/proc/self/maps"); ProcessMaps maps(stream);
        seraph_bridge::Consumer next{};
        if (!maps.read(reinterpret_cast<std::uintptr_t>(input), &next, sizeof(next), false) ||
            next.size != sizeof(next) || next.version != seraph_bridge::abi || !next.ready || !next.origin || !next.shutdown) return -1111;
        auto bounded_text = [&](const char* value, std::size_t maximum) {
            std::string result;
            for (std::size_t index = 0; index <= maximum; ++index) {
                char byte = 0;
                if (!maps.read(reinterpret_cast<std::uintptr_t>(value) + index, &byte, 1, false)) throw std::runtime_error("peer text is unreadable");
                if (!byte) return result;
                if (byte < 0x21 || byte > 0x7e || index == maximum) throw std::runtime_error("peer text is invalid");
                result += byte;
            }
            throw std::runtime_error("peer text is not terminated");
        };
        if (bounded_text(next.identity, 64) != "org.seraph.shopfix" || bounded_text(next.source, 128).empty()) return -1112;
        const auto owner = verified_module(reinterpret_cast<void*>(next.ready), "libseraph_shopfix.so", maps);
        for (void* callback : {reinterpret_cast<void*>(next.origin), reinterpret_cast<void*>(next.shutdown)})
            if (verified_module(callback, "libseraph_shopfix.so", maps).base != owner.base) return -1113;
        std::lock_guard<std::mutex> lock(peer_mutex);
        if (peer_closed) return -1114;
        if (peer_registered) return peer.ready == next.ready && peer.origin == next.origin && peer.shutdown == next.shutdown ? 0 : -1115;
        peer = next; peer_registered = true;
        log("ShopFix lifecycle subscriber registered; source=" + bounded_text(next.source, 128));
        return 0;
    } catch (...) { return -1116; }
}
void peer_ready() {
    if (!lifetime.ready() || shutdown_seen.load() || !unity_library_handle) return;
    auto permit = lifetime.acquire();
    if (!permit) return;
    seraph_bridge::Consumer current{};
    {
        std::lock_guard<std::mutex> lock(peer_mutex);
        if (!peer_registered || peer_ready_sent || peer_closed) return;
        peer_ready_sent = true; current = peer;
    }
    try {
        current.ready(unity_library_handle, peer_hook, peer_unhook);
        std::lock_guard<std::recursive_mutex> lock(game_mutex);
        if (!shutdown_seen.load() && lifetime.ready()) current.origin(observed_request_base.c_str(), observed_request_origin.c_str());
    } catch (...) { log("ShopFix ready callback failed; provider lifecycle remains intact"); }
}
void peer_origin(const std::string& base, const std::string& final) {
    seraph_bridge::Consumer current{};
    {
        std::lock_guard<std::mutex> lock(peer_mutex);
        if (!peer_registered || !peer_ready_sent || peer_closed) return;
        current = peer;
    }
    try { current.origin(base.c_str(), final.c_str()); }
    catch (...) { log("ShopFix origin callback failed"); }
}
void peer_shutdown() {
    seraph_bridge::Consumer current{};
    {
        std::lock_guard<std::mutex> lock(peer_mutex);
        peer_closed = true;
        if (!peer_registered || !peer_ready_sent) return;
        current = peer;
    }
    try { current.shutdown(); }
    catch (...) { log("ShopFix shutdown callback failed"); }
}
void publish_client_backend(const ClientHookApi& next,const std::string& source) {
    if(!client_hooks.configure(next))throw std::runtime_error("客户端兼容后端 API 不完整或已占有钩子");
    const char* version=next.version();
    if(!version || std::strlen(version)>128)throw std::runtime_error("客户端兼容后端未返回有效版本描述");
    client_api=next;backend_hook=client_hook;backend_unhook=client_unhook;
    {
        std::lock_guard<std::mutex> lock(status_mutex);backend_version=version;backend_source=source;backend_detail="已验证当前 ARM64 公共 API";
    }
    client_backend_bound=true;
    status("客户端兼容后端已绑定","复用现有 ShadowHook，等待客户端完成引擎初始化");
}
void bind_client_backend(void* handle,const char* source) {
    if(client_backend_bound.load())return;
    if(!handle)throw std::runtime_error("客户端加载回调未提供句柄");
    std::ifstream stream("/proc/self/maps");ProcessMaps maps(stream);
    void* hook=dlsym(handle,"shadowhook_hook_func_addr_2");
    const auto owner=verified_module(hook,"libshadowhook.so",maps);
    auto checked=[&](const char* symbol,bool required=true){
        void* address=dlsym(handle,symbol);Dl_info information{};
        if(!address && !required)return address;
        if(!address || !dladdr(address,&information) || reinterpret_cast<std::uintptr_t>(information.dli_fbase)!=owner.base ||
                !owner.contains(address,4,true) || !maps.contains(reinterpret_cast<std::uintptr_t>(address),4))
            throw std::runtime_error(std::string("客户端兼容后端缺少当前 ARM64 导出：")+symbol);
        return address;
    };
    ClientHookApi next;
    next.hook=reinterpret_cast<ClientHookApi::Hook>(hook);
    next.unhook=reinterpret_cast<int(*)(void*)>(checked("shadowhook_unhook"));
    next.error=reinterpret_cast<int(*)()>(checked("shadowhook_get_errno"));
    next.init_error=reinterpret_cast<int(*)()>(checked("shadowhook_get_init_errno",false));
    next.disabled=reinterpret_cast<bool(*)()>(checked("shadowhook_get_disable"));
    next.version=reinterpret_cast<const char*(*)()>(checked("shadowhook_get_version"));
    publish_client_backend(next,std::string("LSPosed load callback: ")+source);
}
void bind_loaded_client_backend() {
    // Java's native loader need not emit LSPosed's dlopen callback. Inspect only
    // the actual loaded libshadowhook ELF; do not reopen it from our namespace.
    struct Loaded { ModuleMemory memory;std::uintptr_t dynamic=0;std::size_t bytes=0;int found=0;std::string error; } loaded;
    dl_iterate_phdr([](dl_phdr_info* info,std::size_t,void* data){
        auto& found=*static_cast<Loaded*>(data);
        if(!info->dlpi_name || std::strcmp(leaf(info->dlpi_name),"libshadowhook.so"))return 0;
        ++found.found;
        if(found.found!=1 || !info->dlpi_phdr || !info->dlpi_phnum || info->dlpi_phnum>128){found.error="客户端后端 ELF 所属映射重复或头无效";return 0;}
        found.memory.base=info->dlpi_addr;
        for(std::size_t index=0;index<info->dlpi_phnum;++index){
            const auto& header=info->dlpi_phdr[index];
            if(header.p_vaddr>UINTPTR_MAX-found.memory.base){found.error="客户端后端 ELF 地址溢出";continue;}
            if(header.p_type==PT_LOAD)found.memory.segments.push_back({found.memory.base+header.p_vaddr,static_cast<std::size_t>(header.p_filesz),(header.p_flags&PF_R)!=0,(header.p_flags&PF_X)!=0});
            if(header.p_type==PT_DYNAMIC){
                if(found.dynamic){found.error="客户端后端 ELF 动态段重复";continue;}
                found.dynamic=found.memory.base+header.p_vaddr;found.bytes=static_cast<std::size_t>(header.p_filesz);
            }
        }
        return 0;
    },&loaded);
    if(!loaded.error.empty())throw std::runtime_error(loaded.error);
    if(loaded.found!=1 || !loaded.dynamic)throw std::runtime_error("未发现唯一已加载的客户端 libshadowhook.so");
    std::ifstream stream("/proc/self/maps");ProcessMaps maps(stream);Elf64_Ehdr header{};
    if(!loaded.memory.contains(reinterpret_cast<void*>(loaded.memory.base),sizeof(header)) || !maps.read(loaded.memory.base,&header,sizeof(header),false) ||
            std::memcmp(header.e_ident,ELFMAG,SELFMAG) || header.e_ident[EI_CLASS]!=ELFCLASS64 || header.e_ident[EI_DATA]!=ELFDATA2LSB || header.e_machine!=EM_AARCH64)
        throw std::runtime_error("客户端后端不是当前可读的 ARM64 ELF64");
    auto bounds=[&](auto address,std::size_t size,bool executable){return loaded.memory.contains(reinterpret_cast<void*>(address),size,executable) && maps.contains(address,size,executable);};
    auto read=[&](auto address,void* output,std::size_t size){return bounds(address,size,false) && maps.read(address,output,size,false);};
    ElfSymbols symbols(loaded.memory.base,loaded.dynamic,loaded.bytes,read,bounds);
    auto checked=[&](const char* name,bool required=true){
        const auto address=symbols.function(name);
        if(!address && !required)return static_cast<void*>(nullptr);
        if(!address)throw std::runtime_error(std::string("客户端后端缺少 ELF 导出：")+name);
        const auto owner=verified_module(reinterpret_cast<void*>(address),"libshadowhook.so",maps);
        if(owner.base!=loaded.memory.base)throw std::runtime_error("客户端后端导出属于其他加载实例");
        return reinterpret_cast<void*>(address);
    };
    ClientHookApi next;
    next.hook=reinterpret_cast<ClientHookApi::Hook>(checked("shadowhook_hook_func_addr_2"));
    next.unhook=reinterpret_cast<int(*)(void*)>(checked("shadowhook_unhook"));
    next.error=reinterpret_cast<int(*)()>(checked("shadowhook_get_errno"));
    next.init_error=reinterpret_cast<int(*)()>(checked("shadowhook_get_init_errno",false));
    next.disabled=reinterpret_cast<bool(*)()>(checked("shadowhook_get_disable"));
    next.version=reinterpret_cast<const char*(*)()>(checked("shadowhook_get_version"));
    publish_client_backend(next,"bounded loaded ELF: libshadowhook.so; observed before IL2CPP init");
}
void completed_initialization(bool success) {
    if(initialization_depth!=0)return;
    if(!success){status("初始化失败","原始 il2cpp_init 返回 false，未读取元数据");return;}
    std::lock_guard<std::mutex> lock(install_mutex);
    if(shutdown_seen.load()){status("需要重启","VM 已经关闭，请完整重启游戏");return;}
    if(initialization_seen.exchange(true))return;
    try {
        bind_api(unity_library_handle);install_features();
        if(shutdown_seen.load())throw std::runtime_error("初始化期间出现 VM 关闭");
        lifetime.open();
        start_request_observer_retry();
        peer_ready();
        status("已观察到初始化成功","已按实际 IL2CPP 声明检查接口；修改仍需本地地址匹配及功能开关");
    } catch(const std::exception& error) {
        for(auto& feature:features){feature.available=false;std::lock_guard<std::mutex> state_lock(status_mutex);feature.detail="不可用："+std::string(error.what());}
        status("接口检查失败",error.what());
    }
}
bool init_hook(const char* domain) {
    ++initialization_depth;const bool result=reinterpret_cast<bool(*)(const char*)>(__atomic_load_n(&init_slot.backup,__ATOMIC_ACQUIRE))(domain);--initialization_depth;
    completed_initialization(result);return result;
}
bool utf16_hook(const char16_t* domain) {
    ++initialization_depth;const bool result=reinterpret_cast<bool(*)(const char16_t*)>(__atomic_load_n(&utf16_slot.backup,__ATOMIC_ACQUIRE))(domain);--initialization_depth;
    completed_initialization(result);return result;
}
void shutdown_hook() {
    shutdown_seen=true;
    peer_shutdown();
    {
        std::lock_guard<std::mutex> lock(install_mutex);lifetime.close_and_drain();
        std::lock_guard<std::recursive_mutex> game_lock(game_mutex);
        // Handles are released while the original VM is still alive, including
        // handles held by a suspended reentrant callback's shared snapshot.
        clear_players();current_module.clear();current_party_state.clear();list_readers.clear();
        unity_library_handle=nullptr;
        for(auto& feature:features)feature.available=false;
        clear_pending_requests();
        status("正在关闭","已关闭读写入口并释放角色和请求 GC handles，转发原始 il2cpp_shutdown");
    }
    reinterpret_cast<void(*)()>(__atomic_load_n(&shutdown_slot.backup,__ATOMIC_ACQUIRE))();status("VM 已关闭","已观察到原始 shutdown 返回；再次使用需要完整重启游戏");
}
void module_loaded(const char* name,void* handle) {
    if(!name || !armed.load())return;
    const char* library=leaf(name);
    const bool target=std::strcmp(library,"libil2cpp.so")==0;
    if(!target && std::strcmp(library,"libseraph_bootstrap.so")!=0 && std::strcmp(library,"libshadowhook.so")!=0)return;
    std::lock_guard<std::mutex> lock(install_mutex);
    if(!target){
        try { bind_client_backend(handle,library); }
        catch(const std::exception& error){
            {std::lock_guard<std::mutex> state_lock(status_mutex);backend_detail=std::string(library)+": "+error.what();}
            status("客户端兼容后端待就绪",error.what());
        }
        return;
    }
    if(target_loaded)return;target_loaded=true;
    try {
        if(!client_backend_bound.load())bind_loaded_client_backend();
        if(!lsposed_ready.load() || !client_backend_bound.load() || !backend_hook || !backend_unhook || !handle)
            throw std::runtime_error("未观察到客户端已有的 ShadowHook 兼容后端；需要完整重启共存客户端");
        const int backend_error=client_api.init_error?client_api.init_error():0;
        if(backend_error!=0 || client_api.disabled())throw std::runtime_error("客户端 ShadowHook 尚未初始化或已停用："+std::to_string(backend_error));
        std::ifstream stream("/proc/self/maps");ProcessMaps maps(stream);
        void* init=dlsym(handle,"il2cpp_init");memory=verified_module(init,"libil2cpp.so",maps);mapping_verified=true;
        unity_library_handle=handle;
        std::set<std::string> sources;
        bool existing_client_proxies=true;
        auto checked=[&](const char* symbol){
            void* address=dlsym(handle,symbol);Dl_info owner{};
            if(!address || !dladdr(address,&owner) || reinterpret_cast<std::uintptr_t>(owner.dli_fbase)!=memory.base || !memory.contains(address,4,true))throw std::runtime_error(std::string("初始化导出不属于当前模块：")+symbol);
            const auto entry=arm64_callable(reinterpret_cast<std::uintptr_t>(address),
                [&](auto start,void* output,std::size_t size){return maps.read(start,output,size);},
                [&](auto final){
                    Dl_info proxy{};
                    if(!dladdr(reinterpret_cast<void*>(final),&proxy) || !proxy.dli_fname)return false;
                    const char* module=leaf(proxy.dli_fname);
                    if(std::strcmp(module,"libil2cpp.so")==0){
                        if(reinterpret_cast<std::uintptr_t>(proxy.dli_fbase)!=memory.base || !memory.contains(reinterpret_cast<void*>(final),4,true))return false;
                        existing_client_proxies=false;
                    } else if(std::strcmp(module,"libseraph_bootstrap.so")==0){
                        (void)verified_module(reinterpret_cast<void*>(final),"libseraph_bootstrap.so",maps);
                    } else return false;
                    sources.insert(std::string(symbol)+" -> "+module);return true;
                });
            return reinterpret_cast<void*>(entry);
        };
        init_slot.address=checked("il2cpp_init");init_slot.replacement=reinterpret_cast<void*>(init_hook);
        utf16_slot.address=checked("il2cpp_init_utf16");utf16_slot.replacement=reinterpret_cast<void*>(utf16_hook);
        shutdown_slot.address=checked("il2cpp_shutdown");shutdown_slot.replacement=reinterpret_cast<void*>(shutdown_hook);
        if(!client_api.init_error && !existing_client_proxies)
            throw std::runtime_error("客户端后端缺少初始化诊断导出，且未观察到完整的既有生命周期代理");
        {
            std::lock_guard<std::mutex> state_lock(status_mutex);
            backend_ready_proof=client_api.init_error?"client init errno = 0":"existing client init, init_utf16 and shutdown proxies verified";
        }
        std::vector<HookSlot*> slots{&init_slot,&utf16_slot,&shutdown_slot};std::string detail;
        if(!install_hooks(slots,backend_hook,backend_unhook,installed_entries,detail))throw std::runtime_error(detail);
        {
            std::lock_guard<std::mutex> state_lock(status_mutex);lifecycle_source.clear();
            for(const auto& source:sources){if(!lifecycle_source.empty())lifecycle_source+="; ";lifecycle_source+=source;}
        }
        status("等待 Unity 初始化","兼容后端已安装 init、init_utf16 和 shutdown 包装器，保留客户端原调用链");
    }catch(const std::exception& error){status("注入不可用",error.what());}
}

std::string json_string(const std::string& text) {
    std::string result="\"";const char* digits="0123456789abcdef";
    for(unsigned char ch:text){
        if(ch=='"' || ch=='\\'){result+='\\';result+=static_cast<char>(ch);}
        else if(ch<0x20){result+="\\u00";result+=digits[ch>>4];result+=digits[ch&15];}
        else result+=static_cast<char>(ch);
    }return result+'"';
}
std::string state_json() {
    std::ostringstream out;
    const auto settings=config();
    {
        std::lock_guard<std::mutex> lock(status_mutex);
        out<<"{\"phase\":"<<json_string(phase)<<",\"reason\":"<<json_string(reason)<<",\"origin\":"<<json_string(actual_origin)
            <<",\"baseUriState\":"<<json_string(base_uri_state)<<",\"baseUriLength\":"<<base_uri_length
            <<",\"originSource\":"<<json_string(origin_source)
            <<",\"requestObserversAvailable\":"<<(request_observers_available.load()?"true":"false")<<",\"requestObserverHooks\":"<<request_observer_hooks.load()
            <<",\"requestObserverSource\":"<<json_string(request_observer_source)<<",\"requestObserverDetail\":"<<json_string(request_observer_detail)
            <<",\"requestSendCalls\":"<<request_send_calls.load()<<",\"requestSources\":"<<request_sources.load()<<",\"requestMatches\":"<<request_matches.load()<<",\"requestRejections\":"<<request_rejections.load()
            <<",\"requestNullMethods\":"<<request_null_methods.load()<<",\"requestUnexpectedMethods\":"<<request_unexpected_methods.load()
            <<",\"configuredOrigin\":"<<json_string(settings->origin)
            <<",\"moduleVersion\":"<<json_string(SERAPH_HELPER_VERSION)<<",\"sourceFingerprint\":"<<json_string(SERAPH_HELPER_SOURCE)
            <<",\"paused\":"<<(paused.load()?"true":"false")<<",\"revision\":"<<revision.load()<<",\"players\":"<<player_count.load()
            <<",\"initialized\":"<<(initialization_seen.load()?"true":"false")<<",\"vmReady\":"<<(lifetime.ready()?"true":"false")
            <<",\"mappingVerified\":"<<(mapping_verified.load()?"true":"false")<<",\"libraryHandleSource\":\"LSPosed load callback\""
            <<",\"backendBound\":"<<(client_backend_bound.load()?"true":"false")<<",\"backendVersion\":"<<json_string(backend_version)
            <<",\"backendSource\":"<<json_string(backend_source)<<",\"backendDetail\":"<<json_string(backend_detail)<<",\"lifecycleSource\":"<<json_string(lifecycle_source)
            <<",\"backendReadyProof\":"<<json_string(backend_ready_proof)
            <<",\"enabled\":"<<(settings->enabled?"true":"false")<<",\"features\":[";
        for(int index=0;index<GroupCount;++index){if(index)out<<',';const auto& feature=features[index];
            out<<"{\"name\":"<<json_string(feature.name)<<",\"available\":"<<(feature.available.load()?"true":"false")
                <<",\"detail\":"<<json_string(feature.detail)<<",\"hooks\":"<<feature.hooks.load()<<",\"hits\":"<<feature.hits.load()<<",\"changes\":"<<feature.changes.load()<<'}';}
        out<<"],\"battle\":"<<battle_state<<",\"battleDiagnosticsError\":"<<json_string(battle_diagnostics_error)<<",\"recentArcadeBattles\":[";
        for (std::size_t index = 0; index < recent_arcade_battles.size(); ++index) { if (index) out << ','; out << recent_arcade_battles[index]; }
        out<<"],\"decks\":"<<deck_catalog_json<<",\"deckReadError\":"<<json_string(deck_read_error)
            <<",\"nameReadError\":"<<json_string(name_read_error)<<",\"styleNames\":{";
        bool first_name = true;
        for (const auto& name : style_names) { if (!first_name) out<<','; first_name = false; out<<json_string(std::to_string(name.first))<<':'<<name.second; }
        out<<'}';
    }
    {
        std::lock_guard<std::mutex> lock(capture_mutex);
        out<<",\"capture\":"<<json_string(capture_detail)
            <<",\"captureSequence\":"<<capture_queue.sequence<<",\"capturePending\":"<<(capture_queue.pending?"true":"false")
            <<",\"captureTarget\":"<<capture_queue.target<<",\"captureScanned\":"<<capture_queue.scanned<<",\"captureDecks\":[";
        for(std::size_t index=0;index<capture_queue.populated.size();++index){if(index)out<<',';out<<capture_queue.populated[index];}
        out<<"],\"captureFailedDecks\":[";
        for(std::size_t index=0;index<capture_queue.failed.size();++index){if(index)out<<',';out<<capture_queue.failed[index];}
        out<<']';
    }
    out<<'}';return out.str();
}
bool ascii(JNIEnv* env,jstring input,std::string& result,std::size_t limit) {
    if(!input)return false;const auto size=env->GetStringLength(input);if(size<0 || static_cast<std::size_t>(size)>limit)return false;
    const auto* text=env->GetStringChars(input,nullptr);if(!text)return false;
    bool valid=true;result.clear();result.reserve(size);
    for(jsize index=0;index<size;++index){if(text[index]>0x7e || text[index]==0){valid=false;break;}result+=static_cast<char>(text[index]);}
    env->ReleaseStringChars(input,text);return valid;
}

} // namespace

extern "C" [[gnu::visibility("default")]] [[gnu::used]] NativeOnModuleLoaded native_init(const NativeAPIEntries* entries) {
    if(!entries || entries->version<1 || !entries->hook_func || !entries->unhook_func){status("注入不可用","LSPosed 未提供受支持的 native API");return nullptr;}
    // LSPosed supplies injection and library-load observations. Its long native
    // detour is not applied to the game's densely packed ARM64 entry points.
    lsposed_ready=true;
    status("LSPosed API 已提供","等待共存客户端主进程授权入口");return module_loaded;
}
extern "C" JNIEXPORT jboolean JNICALL Java_org_seraph_offlinehelper_NativeController_arm(JNIEnv* env,jclass,jstring package,jstring process) {
    std::string package_name,process_value;
    if(!ascii(env,package,package_name,256) || !ascii(env,process,process_value,256) || package_name!=kTarget || process_value!=kTarget || process_name()!=kTarget){status("作用域不匹配","仅支持共存客户端的主进程");return JNI_FALSE;}
    if(!lsposed_ready.load()){status("注入不可用","LSPosed 尚未提供 Native Hook API，请确认模块已启用并完整重启游戏");return JNI_FALSE;}
    if(armed.load())return JNI_TRUE;
    if(find_loaded()){status("需要完整重启","注入时 libil2cpp 已加载，未推测 VM 状态；请结束游戏进程后再启动");return JNI_FALSE;}
    armed=true;status("已准备","作用域检查通过，等待 libil2cpp 加载回调");return JNI_TRUE;
}
extern "C" JNIEXPORT jboolean JNICALL Java_org_seraph_offlinehelper_NativeController_configure(JNIEnv* env,jclass,jstring input) {
    std::string text;Config next;
    if(!ascii(env,input,text,65536) || !decode_config(text,next)){
        std::atomic_store(&configuration,std::make_shared<const Config>());++revision;return JNI_FALSE;
    }
    std::atomic_store(&configuration,std::make_shared<const Config>(std::move(next)));++revision;return JNI_TRUE;
}
extern "C" JNIEXPORT jstring JNICALL Java_org_seraph_offlinehelper_NativeController_status(JNIEnv* env,jclass) { const auto result=state_json();return env->NewStringUTF(result.c_str()); }
extern "C" JNIEXPORT void JNICALL Java_org_seraph_offlinehelper_NativeController_pause(JNIEnv*,jclass,jboolean value) {paused=value==JNI_TRUE;++revision;}
extern "C" JNIEXPORT void JNICALL Java_org_seraph_offlinehelper_NativeController_requestCapture(JNIEnv*,jclass,jint deck) {
    std::lock_guard<std::mutex> lock(capture_mutex);
    if(!capture_queue.request(deck,capture_catalog))return;
    update_capture_detail();
}
extern "C" JNIEXPORT jstring JNICALL Java_org_seraph_offlinehelper_NativeController_captured(JNIEnv* env,jclass,jint deck) {
    Config result;
    if(valid_deck_index(deck)){std::lock_guard<std::mutex> lock(capture_mutex);const auto found=captured_decks.find(deck);if(found!=captured_decks.end())result.styles=found->second;}
    const auto text=result.styles.empty()?std::string():encode_config(result);return env->NewStringUTF(text.c_str());
}
extern "C" JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM*,void*) {return JNI_VERSION_1_6;}
extern "C" [[gnu::visibility("default")]] [[gnu::used]] const seraph_bridge::Provider* seraph_offlinehelper_bridge_v1() {
    static const seraph_bridge::Provider provider{sizeof(seraph_bridge::Provider), seraph_bridge::abi, SERAPH_HELPER_SOURCE, peer_subscribe};
    return &provider;
}
} // namespace helper
