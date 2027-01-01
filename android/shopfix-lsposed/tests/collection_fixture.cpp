// Exercise the production list adapters with instantiated managed declarations.
// Objects, repositories and purchase counters belong only to this executable.
#define SERAPH_SHOPFIX_VERSION "collection-fixture"
#define SERAPH_SHOPFIX_SOURCE "synthetic-collection-regression"
#include "../native/runtime.cpp"
#include <cstdlib>
#include <iostream>

using namespace shopfix;
namespace fixture {
int checks = 0, original_calls = 0, managed_calls = 0;
#define CHECK(value) do { ++checks; if (!(value)) { std::cerr << "check failed at " << __LINE__ << '\n'; std::exit(1); } } while (false)
enum Op : int { Count, At, Add, Construct, Id, Label, Hidden, Limit, Visible, ById, ByLabel, RepositoryGet, PredicateCall, BlockerGet, BlockerCheck };
struct Class;
void entry_marker() { }
struct Info {
    void* entry = reinterpret_cast<void*>(entry_marker);
    Op op; Class* owner; std::string name, result; std::vector<std::string> parameters;
};
struct Class { std::string name, space = "Lily", element; std::vector<Info> methods; };
struct Object { Class* klass; };
struct Text { std::u16string value; };
struct Item : Object { std::int64_t id; Text label; bool hidden = false, limit = false, visible = true; int purchased = 17; };
struct List : Object { std::vector<void*> items; int count_override = -1; };
struct Repository : Object { std::map<std::int64_t, Item*> ids; std::map<std::string, Item*> labels; };
struct Predicate : Object { std::string reject; };
Class pool_class{"DomainLotteryShop"}, event_class{"DomainSideEvent"}, item_class{"DomainShopItem"}, shop_class{"DomainShop"};
Class repository_class{"Repository"}, blocker_class{"DomainBlocker"}, predicate_class{"Predicate", "System"};
Class pool_list{"List`1", "System.Collections.Generic", "Lily.DomainLotteryShop"};
Class event_list{"List`1", "System.Collections.Generic", "Lily.DomainSideEvent"};
Class pickup_list{"List`1", "System.Collections.Generic", "Lily.DomainEventPickUp"};
Class item_list{"List`1", "System.Collections.Generic", "Lily.DomainShopItem"};
int base_tag, label_tag;
Text base{u"https://source.example/api/"};
Object blocker{&blocker_class};
Repository repository{{&repository_class}, {}, {}};
std::vector<std::unique_ptr<List>> allocations;
std::vector<std::unique_ptr<Text>> texts;
std::map<GcHandle, void*> handles;
GcHandle next_handle = 0;
void* native_result = nullptr;
bool blocked_now = false, fail_constructor = false;
thread_local std::int64_t boxed = 0;
Info pool_id{reinterpret_cast<void*>(entry_marker), Id, &pool_class, "get_id", "System.Int64", {}};
Info pool_hidden{reinterpret_cast<void*>(entry_marker), Hidden, &pool_class, "get_IsForceHide", "System.Boolean", {}};
Info pool_limit{reinterpret_cast<void*>(entry_marker), Limit, &pool_class, "get_IsLimitDrawCount", "System.Boolean", {}};
Info event_label{reinterpret_cast<void*>(entry_marker), Label, &event_class, "get_label", "System.String", {}};
Info shop_label{reinterpret_cast<void*>(entry_marker), Label, &shop_class, "get_label", "System.String", {}};
Info item_visible{reinterpret_cast<void*>(entry_marker), Visible, &item_class, "get_isVisible", "System.Boolean", {}};
Info by_id{reinterpret_cast<void*>(entry_marker), ById, &repository_class, "GetOrNull", "Lily.DomainLotteryShop", {"System.Int64"}};
Info by_label{reinterpret_cast<void*>(entry_marker), ByLabel, &repository_class, "GetOrNull", "Lily.DomainSideEvent", {"System.String"}};
Info repo_get{reinterpret_cast<void*>(entry_marker), RepositoryGet, &repository_class, "get_shopItem", "Repository", {}};
Info blocker_getter{reinterpret_cast<void*>(entry_marker), BlockerGet, &shop_class, "GetOrNullBlocker", "Lily.DomainBlocker", {}};
Info blocker_checker{reinterpret_cast<void*>(entry_marker), BlockerCheck, &blocker_class, "IsBlocking", "System.Boolean", {"System.Boolean"}};
Method method(Info& info, bool is_static = false) { return {&info, info.entry, info.owner, is_static, info.name, false}; }
std::string text(void* object) { std::string result; for (char16_t ch : static_cast<Text*>(object)->value) result += static_cast<char>(ch); return result; }
void* box(std::int64_t value) { boxed = value; return &boxed; }
void* invoke_fake(void* opaque, void* object, void** args, void** exception) {
    ++managed_calls; *exception = nullptr; auto& info = *static_cast<Info*>(opaque);
    switch (info.op) {
        case Count: { auto& list = *static_cast<List*>(object); return box(list.count_override >= 0 ? list.count_override : list.items.size()); }
        case At: return static_cast<List*>(object)->items.at(*static_cast<int*>(args[0]));
        case Add: static_cast<List*>(object)->items.push_back(args[0]); return nullptr;
        case Construct: if (fail_constructor) { *exception = &blocker; return nullptr; } static_cast<List*>(object)->items.clear(); return nullptr;
        case Id: return box(static_cast<Item*>(object)->id);
        case Label: return &static_cast<Item*>(object)->label;
        case Hidden: return box(static_cast<Item*>(object)->hidden);
        case Limit: return box(static_cast<Item*>(object)->limit);
        case Visible: return box(static_cast<Item*>(object)->visible);
        case ById: { auto& values = static_cast<Repository*>(object)->ids; auto found = values.find(*static_cast<std::int64_t*>(args[0])); return found == values.end() ? nullptr : found->second; }
        case ByLabel: { auto& values = static_cast<Repository*>(object)->labels; auto found = values.find(text(args[0])); return found == values.end() ? nullptr : found->second; }
        case RepositoryGet: return &repository;
        case PredicateCall: return box(text(&static_cast<Item*>(args[0])->label) != static_cast<Predicate*>(object)->reject);
        case BlockerGet: return blocked_now ? &blocker : nullptr;
        case BlockerCheck: return box(blocked_now);
    }
    std::abort();
}
void* original0(void*, void*) { ++original_calls; return native_result; }
void* original1(void*, void*, void*) { ++original_calls; return native_result; }
void install() {
    for (Class* klass : {&pool_list, &event_list, &pickup_list, &item_list}) {
        klass->methods = {{reinterpret_cast<void*>(entry_marker), Count, klass, "get_Count", "System.Int32", {}},
                         {reinterpret_cast<void*>(entry_marker), At, klass, "get_Item", klass->element, {"System.Int32"}},
                         {reinterpret_cast<void*>(entry_marker), Add, klass, "Add", "System.Void", {klass->element}},
                         {reinterpret_cast<void*>(entry_marker), Construct, klass, ".ctor", "System.Void", {}}};
    }
    predicate_class.methods = {{reinterpret_cast<void*>(entry_marker), PredicateCall, &predicate_class, "Invoke", "System.Boolean", {"Lily.DomainSideEvent"}}};
    api.domain_get = []() -> void* { return &repository; };
    api.domain_assemblies = [](void*, std::size_t* count) -> void** { static void* value = &repository; *count = 1; return &value; };
    api.assembly_image = [](void* value) { return value; }; api.image_name = [](void*) { return "mscorlib.dll"; };
    api.object_class = [](void* object) -> void* { return static_cast<Object*>(object)->klass; };
    api.assignable = [](void* a, void* b) { return a == b; };
    api.class_name = [](void* owner) { return static_cast<Class*>(owner)->name.c_str(); };
    api.class_namespace = [](void* owner) { return static_cast<Class*>(owner)->space.c_str(); };
    api.class_methods = [](void* owner, void** iterator) -> void* {
        auto& methods = static_cast<Class*>(owner)->methods; auto index = reinterpret_cast<std::uintptr_t>(*iterator);
        if (index >= methods.size()) return nullptr; *iterator = reinterpret_cast<void*>(index + 1); return &methods[index];
    };
    api.method_name = [](void* info) { return static_cast<Info*>(info)->name.c_str(); };
    api.method_class = [](void* info) -> void* { return static_cast<Info*>(info)->owner; };
    api.method_param_count = [](void* info) { return static_cast<std::uint32_t>(static_cast<Info*>(info)->parameters.size()); };
    api.method_param = [](void* info, std::uint32_t index) -> const void* { return &static_cast<Info*>(info)->parameters.at(index); };
    api.method_return = [](void* info) -> const void* { return &static_cast<Info*>(info)->result; };
    api.method_flags = [](void*, std::uint32_t*) -> std::uint32_t { return 0; };
    api.method_generic = [](void*) { return false; }; api.method_inflated = [](void*) { return true; };
    api.type_name = [](const void* value) { return strdup(static_cast<const std::string*>(value)->c_str()); };
    api.type_byref = [](const void*) { return false; }; api.free_memory = std::free;
    api.invoke = invoke_fake; api.object_unbox = [](void* value) { return value; };
    api.field_static_get = [](void* info, void* output) { CHECK(info == &base_tag); void* value = &base; std::memcpy(output, &value, sizeof(value)); };
    api.field_get = [](void* object, void* info, void* output) { CHECK(info == &label_tag); void* value = &static_cast<Item*>(object)->label; std::memcpy(output, &value, sizeof(value)); };
    api.string_length = [](void* value) { return static_cast<std::int32_t>(static_cast<Text*>(value)->value.size()); };
    api.string_chars = [](void* value) -> const char16_t* { return static_cast<Text*>(value)->value.data(); };
    api.gc_new = [](void* object, bool) { handles[++next_handle] = object; return next_handle; };
    api.gc_target = [](GcHandle handle) -> void* { return handles.at(handle); };
    api.gc_free = [](GcHandle handle) { CHECK(handles.erase(handle) == 1); };
    object_new = [](void* owner) -> void* { auto value = std::make_unique<List>(List{{static_cast<Class*>(owner)}, {}, -1}); auto* result = value.get(); allocations.push_back(std::move(value)); return result; };
    string_new = [](const char* value) -> void* { auto string = std::make_unique<Text>(); while (*value) string->value += static_cast<unsigned char>(*value++); auto* result = string.get(); texts.push_back(std::move(string)); return result; };
    base_uri = {&base_tag, nullptr, true, "BaseUri"}; blocker_get = method(blocker_getter); blocker_check = method(blocker_checker);
    observed_base = "https://source.example/api/"; observed_origin = "http://127.0.0.1:18443";
    auto address = reinterpret_cast<std::uintptr_t>(entry_marker); memory.base = address; memory.segments.push_back({address, 16, true, true});
    for (auto& available : group_available) available = true;
    lifetime.open();
}
void publish(Group group, Snapshot snapshot) {
    snapshot.group = group; snapshot.origin = "http://127.0.0.1:18443"; snapshot.received_ms = ticks(); snapshot.server_ms = 1700000000000;
    snapshot.index_pool_releases();
    std::atomic_store(&snapshots[group], std::make_shared<const Snapshot>(std::move(snapshot)));
}
void no_roots() {
    // Production menu state keeps its rebuilt managed graph rooted until the
    // next rebuild. Fixtures reset that state between independent cases.
    shopfix::season_groups_root.reset();
    CHECK(handles.empty()); CHECK(shopfix::roots.empty());
}
void run() {
    install(); auto permit = lifetime.acquire(); CHECK(permit);
    Item p1{{&pool_class}, 1, {u"Pool1"}}, p2{{&pool_class}, 2, {u"Pool2"}}, p3{{&pool_class}, 3, {u"Pool3"}};
    Item p4{{&pool_class}, 4, {u"Pool4"}, true}, p5{{&pool_class}, 5, {u"Pool5"}, false, true}, p6{{&pool_class}, 6, {u"Pool6"}, true, true}, unknown{{&pool_class}, 99, {u"NativePool"}};
    repository.ids = {{1, &p1}, {2, &p2}, {3, &p3}, {4, &p4}, {5, &p5}, {6, &p6}};
    Snapshot pools; for (int id : {1, 3, 4, 5, 6}) pools.pools[id] = {{Open, 0, 0, true, 0, ""}, id == 4 || id == 5, ""};
    pools.pools[2] = {{Closed, 0, 0, true, 0, ""}, false, ""}; publish(Pools, pools);
    List source{{&pool_list}, {&p1, &p2, &unknown}, -1}; native_result = &source;
    auto& binding = bindings[0]; binding.group = Pools; binding.action = PoolList; binding.element = pool_list.element;
    binding.identity = method(pool_id); binding.force_hide = method(pool_hidden); binding.limit_reached = method(pool_limit); binding.repository_get = method(by_id);
    binding.slot.backup = reinterpret_cast<void*>(original0);
    auto* result = static_cast<List*>(pointer0<0>(&repository, nullptr));
    CHECK(result != &source); CHECK((result->items == std::vector<void*>{&p1, &unknown, &p3, &p6}));
    CHECK((source.items == std::vector<void*>{&p1, &p2, &unknown})); CHECK(p1.purchased == 17 && p3.purchased == 17); no_roots();
    native_result = result; CHECK(pointer0<0>(&repository, nullptr) == result); no_roots();
    native_result = &source; source.count_override = 20000; CHECK(pointer0<0>(&repository, nullptr) == &source); source.count_override = -1; no_roots();
    fail_constructor = true; CHECK(pointer0<0>(&repository, nullptr) == &source); fail_constructor = false; CHECK(source.items.size() == 3); no_roots();
    native_result = &p1; CHECK(pointer0<0>(&repository, nullptr) == &p1); no_roots();

    Item e1{{&event_class}, 0, {u"Event1"}}, e2{{&event_class}, 0, {u"Event2"}}, e3{{&event_class}, 0, {u"Event3"}}, en{{&event_class}, 0, {u"NativeEvent"}};
    Snapshot events; events.events["Event1"] = {Closed, 0, 0, false, 0, "side"}; events.events["Event2"] = {Open, 0, 0, false, 5, "side"}; events.events["Event3"] = {Open, 0, 0, false, 1, "side"}; publish(Events, events);
    repository.labels = {{"Event1", &e1}, {"Event2", &e2}, {"Event3", &e3}};
    Predicate predicate{{&predicate_class}, "Event3"}; List event_source{{&event_list}, {&e1, &en}, -1}; native_result = &event_source;
    binding = {}; binding.group = Events; binding.action = EventList; binding.kind = "side"; binding.element = event_list.element;
    binding.identity = method(event_label); binding.repository_get = method(by_label); binding.slot.backup = reinterpret_cast<void*>(original1);
    result = static_cast<List*>(pointer_pointer<0>(&repository, &predicate, nullptr));
    CHECK((result->items == std::vector<void*>{&en, &e2})); CHECK((event_source.items == std::vector<void*>{&e1, &en})); CHECK(e2.purchased == 17); no_roots();

    Item pickup_closed{{&event_class}, 0, {u"Pickup1"}}, pickup_open{{&event_class}, 0, {u"Pickup2"}};
    Snapshot pickups; pickups.events["Pickup1"] = {Closed, 0, 0, false, 0, "pickup"};
    pickups.events["Pickup2"] = {Open, 0, 0, false, 0, "pickup"}; publish(Events, pickups);
    repository.labels["Pickup1"] = &pickup_closed; repository.labels["Pickup2"] = &pickup_open;
    predicate_class.methods[0].parameters[0] = pickup_list.element;
    Predicate pickup_predicate{{&predicate_class}, "Pickup1"};
    List pickup_source{{&pickup_list}, {&pickup_closed, &en}, -1}; native_result = &pickup_source;
    binding = {}; binding.group = Events; binding.action = EventList; binding.kind = "pickup"; binding.element = pickup_list.element;
    binding.identity = method(event_label); binding.repository_get = method(by_label); binding.slot.backup = reinterpret_cast<void*>(original1);
    result = static_cast<List*>(pointer_pointer<0>(&repository, &pickup_predicate, nullptr));
    CHECK((result->items == std::vector<void*>{&en, &pickup_open}));
    CHECK((pickup_source.items == std::vector<void*>{&pickup_closed, &en})); CHECK(pickup_open.purchased == 17); no_roots();

    Item shop{{&shop_class}, 0, {u"Shop1"}}, own{{&item_class}, 0, {u"Own"}}, foreign{{&item_class}, 0, {u"Foreign"}}, extra{{&item_class}, 0, {u"Extra"}};
    Item hidden{{&item_class}, 0, {u"Hidden"}, false, false, false}, unlisted{{&item_class}, 0, {u"Unlisted"}};
    Snapshot exchanges; exchanges.shops["Shop1"] = {Open, 0, 0, false, 0, "regular"};
    exchanges.item_owners = {{"Own", {"Shop1"}}, {"Foreign", {"Shop2"}}, {"Extra", {"Shop1"}}, {"Hidden", {"Shop1"}}}; publish(Exchanges, exchanges);
    repository.labels = {{"Own", &own}, {"Foreign", &foreign}, {"Extra", &extra}, {"Hidden", &hidden}};
    List item_source{{&item_list}, {&own, &foreign, &unlisted}, -1}; native_result = &item_source;
    binding = {}; binding.group = Exchanges; binding.action = ItemList; binding.element = item_list.element;
    binding.identity_field = {&label_tag, &item_class, false, "label"}; binding.predicate = method(shop_label); binding.force_hide = method(item_visible);
    binding.repository = method(repo_get, true); binding.repository_get = method(by_label); binding.slot.backup = reinterpret_cast<void*>(original0);
    result = static_cast<List*>(pointer0<0>(&shop, nullptr)); CHECK((result->items == std::vector<void*>{&own, &extra}));
    CHECK((item_source.items == std::vector<void*>{&own, &foreign, &unlisted})); CHECK(own.purchased == 17 && extra.purchased == 17); no_roots();
    blocked_now = true; result = static_cast<List*>(pointer0<0>(&shop, nullptr)); CHECK(result->items.empty()); CHECK(item_source.items.size() == 3); blocked_now = false; no_roots();
    exchanges.shops["Shop1"].mode = Automatic; publish(Exchanges, exchanges); CHECK(pointer0<0>(&shop, nullptr) == &item_source); no_roots();
    Settings config; config.groups[Exchanges] = false; std::atomic_store(&settings, std::make_shared<const Settings>(config));
    int before = managed_calls; CHECK(pointer0<0>(&shop, nullptr) == &item_source); CHECK(managed_calls == before); no_roots();
    config.groups[Exchanges] = true; std::atomic_store(&settings, std::make_shared<const Settings>(config)); native_result = nullptr; CHECK(pointer0<0>(&shop, nullptr) == nullptr); no_roots();
    CHECK(original_calls == 12); CHECK(failures[Pools].load() == 3);
    on_shutdown(); before = managed_calls; CHECK(pointer0<0>(&shop, nullptr) == nullptr); CHECK(managed_calls == before); no_roots();
    std::cout << "{\"checks\":" << checks << ",\"syntheticManagedCalls\":true,\"gameProcessTouched\":false,\"gameplayVerified\":false}";
}
}
#ifndef SERAPH_COLLECTION_FIXTURE_NO_MAIN
int main() { fixture::run(); }
#endif
