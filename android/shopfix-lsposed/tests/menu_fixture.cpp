// Exercise the real menu callbacks with a private managed directory. The
// native current/previous tabs deliberately omit two independently open shops.
#define SERAPH_COLLECTION_FIXTURE_NO_MAIN
#include "collection_fixture.cpp"

namespace menu_fixture {
using namespace fixture;
enum Extra { Cache = 100, Values, Copy, ArrayValue, Shop, Title, ShopName, Priority, SingleCtor, MultiCtor, Contains, Current, UpdateShop, CreateEntity, UISet, UIRefresh, UIUpdateFocus };
struct Presenter : Object { Item* shop = nullptr; List* shops = nullptr; };
struct Season : Object { Item* shop; Text title; };
struct Entity : Object { List* groups = nullptr; };
struct UI : Object { Entity* entity = nullptr; int set_calls = 0, refresh_calls = 0, focus_calls = 0; };
struct State : Object { List* groups; List* seasons; int category = 0, tab = 0; void* data = nullptr; UI* ui = nullptr; };
struct Data : Object { Text requested; };
Class single{"DomainShopPresenter"}, multi{"DomainMultiShopPresenter"}, season_class{"DomainSeason"}, state_class{"ExchangeShopTopState"}, data_class{"UIExchangeShopData"}, ui_class{"UIExchangeShop"};
Class inner_class{"List`1","System.Collections.Generic","Lily.IDomainShopPresenter"};
Class outer_class{"List`1","System.Collections.Generic","System.Collections.Generic.List<Lily.IDomainShopPresenter>"};
Class season_list_class{"List`1","System.Collections.Generic","Lily.DomainSeason"};
Class shop_list_class{"List`1","System.Collections.Generic","Lily.DomainShop"};
Class cache_class{"Dictionary`2","System.Collections.Generic"}, values_class{"ValueCollection","System.Collections.Generic"}, array_class{"Array","System"};
Object directory{&cache_class}, values{&values_class};
List directory_array{{&array_class},{},-1};
Text default_name{u"季度奖牌"}, native_name{u"游戏原名称"};
int groups_tag, seasons_tag, category_tag, tab_tag, data_tag, requested_tag, multi_tag, shop_tag, ui_tag;
std::vector<std::unique_ptr<Presenter>> presenters;
std::vector<std::unique_ptr<Entity>> entities;
void* (*base_invoke)(void*,void*,void**,void**) = nullptr;
void* (*base_new)(void*) = nullptr;
void (*base_field)(void*,void*,void*) = nullptr;
bool fail_copy = false, shutdown_copy = false;
bool fail_seasons_set_once = false;
int native_init_calls = 0;
int native_category_calls = 0;
std::size_t categories_at_original = 0;
int native_create_shop_calls = 0;
std::size_t categories_at_create_shop = 0;
std::size_t seasons_at_create_shop = 0;
int native_state_begin_calls = 0, native_load_complete_calls = 0, native_update_shop_calls = 0, update_shop_invoke_calls = 0;
std::size_t categories_at_update_shop = 0, seasons_at_update_shop = 0;
std::size_t categories_at_native_update_shop = 0;
State* lifecycle_state = nullptr;
List* lifecycle_groups = nullptr;
List* lifecycle_seasons = nullptr;
void* last_argument = nullptr;
Info extra(Extra op, Class& owner, const char* name, const char* result, std::vector<std::string> args = {}) {
    return {reinterpret_cast<void*>(entry_marker),static_cast<Op>(op),&owner,name,result,std::move(args)};
}
Info cache_getter = extra(Cache,repository_class,"get_domainCache","System.Collections.Generic.Dictionary<System.String,Lily.DomainSeason>");
Info season_shop = extra(Shop,season_class,"get_shop","Lily.DomainShop");
Info season_label = extra(Shop,season_class,"get_shopLabel","System.String");
Info season_title = extra(Title,season_class,"get_seasonTitle","System.String");
Info shop_name = extra(ShopName,shop_class,"get_name","System.String"), shop_priority = extra(Priority,shop_class,"get_priority","System.Int32");
Info shop_id{reinterpret_cast<void*>(entry_marker),Id,&shop_class,"get_id","System.Int64",{}};
Info single_shop = extra(Shop,single,"get_shop","Lily.DomainShop"), multi_shop = extra(Shop,multi,"get_shop","Lily.DomainShop");
Info single_ctor = extra(SingleCtor,single,".ctor","System.Void",{"Lily.DomainShop"});
Info multi_ctor = extra(MultiCtor,multi,".ctor","System.Void",{"System.Collections.Generic.List<Lily.DomainShop>"});
Info single_contains = extra(Contains,single,"ContainsShop","System.Boolean",{"System.String"});
Info multi_contains = extra(Contains,multi,"ContainsShop","System.Boolean",{"System.String"});
Info array_value = extra(ArrayValue,array_class,"GetValue","System.Object",{"System.Int32"});
Info current = extra(Current,state_class,"get_currentShop","Lily.IDomainShopPresenter");
Info menu_init = extra(Current,state_class,"Init","System.Void",{"Lily.ExchangeShopTopState.UIExchangeShopData"});
Info menu_name = extra(ShopName,single,"get_name","System.String"), menu_time = extra(Current,state_class,"GetRemindTime","System.TimeSpan",{"Lily.IDomainShopPresenter"});
Info menu_categories = extra(Current,state_class,"CreateCategoryItemEntities","Lily.XIUIExchangeShopCategoryItem.Entity[]");
Info menu_ui_init = extra(Current,state_class,"InitializeUI","System.Void",{"Lily.UIExchangeShop"});
Info menu_create_shop = extra(Current,state_class,"CreateShopEntity","Lily.UIExchangeShop.Entity");
Info menu_state_begin = extra(Current,state_class,"OnStateBegin","System.Void");
Info menu_load_complete = extra(Current,state_class,"OnLoadComplete","System.Void");
Info update_shop_info = extra(UpdateShop,state_class,"UpdateShop","System.Void",{"System.Boolean"});
Info create_shop_entity_info = extra(CreateEntity,state_class,"CreateShopEntity","Lily.UIExchangeShop.Entity");
Info ui_set_info = extra(UISet,ui_class,"Set","System.Void",{"Lily.UIExchangeShop.Entity"});
Info ui_refresh_info = extra(UIRefresh,ui_class,"RefreshShopItemListTransform","System.Void");
Info ui_focus_info = extra(UIUpdateFocus,ui_class,"UpdateFocusObject","System.Void");
void* invoke_more(void* opaque,void* object,void** args,void** exception) {
    auto& info = *static_cast<Info*>(opaque);
    if (info.op == BlockerGet) { ++managed_calls; *exception = nullptr; return static_cast<Item*>(object)->hidden ? &blocker : nullptr; }
    if (info.op == BlockerCheck) { ++managed_calls; *exception = nullptr; return box(true); }
    if (info.op == Count && info.owner == &values_class) { ++managed_calls; *exception = nullptr; return box(directory_array.items.size()); }
    if (info.op < static_cast<Op>(Cache)) return base_invoke(opaque,object,args,exception);
    ++managed_calls; *exception = nullptr;
    switch (static_cast<Extra>(info.op)) {
        case Cache: return &directory;
        case Values: return &values;
        case Copy:
            if (fail_copy) { *exception = &blocker; return nullptr; }
            if (shutdown_copy) { on_shutdown(); return nullptr; }
            static_cast<List*>(args[0])->items = directory_array.items; return nullptr;
        case ArrayValue: return static_cast<List*>(object)->items.at(*static_cast<int*>(args[0]));
        case Shop:
            if (info.owner == &season_class) {
                auto* season = static_cast<Season*>(object);
                return info.name == "get_shopLabel" ? static_cast<void*>(&season->shop->label) : season->shop;
            }
            return static_cast<Presenter*>(object)->shop;
        case Title: return &static_cast<Season*>(object)->title;
        case ShopName: return &default_name;
        case Priority: return box(static_cast<Item*>(object)->id < 100 ? 30 : static_cast<Item*>(object)->id);
        case SingleCtor: static_cast<Presenter*>(object)->shop = static_cast<Item*>(args[0]); return nullptr;
        case MultiCtor: {
            auto* presenter = static_cast<Presenter*>(object); presenter->shops = static_cast<List*>(args[0]);
            presenter->shop = static_cast<Item*>(presenter->shops->items.at(0)); return nullptr;
        }
        case Contains: {
            auto* presenter = static_cast<Presenter*>(object); auto label = text(args[0]);
            if (!presenter->shops) return box(text(&presenter->shop->label) == label);
            for (void* item : presenter->shops->items) if (text(&static_cast<Item*>(item)->label) == label) return box(true);
            return box(false);
        }
        case Current: {
            auto* state = static_cast<State*>(object); auto* group = static_cast<List*>(state->groups->items.at(state->category));
            return group->items.at(state->tab);
        }
        case UpdateShop: {
            ++update_shop_invoke_calls;
            auto* state = static_cast<State*>(object);
            categories_at_update_shop = state->groups ? state->groups->items.size() : 0;
            seasons_at_update_shop = state->seasons ? state->seasons->items.size() : 0;
            if (state->ui) state->ui->entity = nullptr;
            return nullptr;
        }
        case CreateEntity: {
            auto result = std::make_unique<Entity>(Entity{{&ui_class},static_cast<State*>(object)->groups});
            auto* pointer = result.get(); entities.push_back(std::move(result)); return pointer;
        }
        case UISet: { auto* ui = static_cast<UI*>(object); ui->entity = static_cast<Entity*>(args[0]); ++ui->set_calls; return nullptr; }
        case UIRefresh: ++static_cast<UI*>(object)->refresh_calls; return nullptr;
        case UIUpdateFocus: ++static_cast<UI*>(object)->focus_calls; return nullptr;
    }
    std::abort();
}
void native_init(void*,void* argument,void*) { ++native_init_calls; last_argument = argument; }
void restore_native_menu() {
    lifecycle_state->groups = lifecycle_groups;
    lifecycle_state->seasons = lifecycle_seasons;
    lifecycle_state->category = 1;
    lifecycle_state->tab = 0;
    if (lifecycle_state->ui) lifecycle_state->ui->entity = nullptr;
}
void native_state_begin(void*,void*) { ++native_state_begin_calls; restore_native_menu(); }
void native_load_complete(void*,void*) { ++native_load_complete_calls; restore_native_menu(); }
void native_update_shop(void*,bool,void*) {
    ++native_update_shop_calls;
    categories_at_native_update_shop = lifecycle_state->groups ? lifecycle_state->groups->items.size() : 0;
    restore_native_menu();
}
void native_ui_init(void* object,void*,void*) { ++native_init_calls; categories_at_original = static_cast<State*>(object)->groups->items.size(); }
void* native_get_name(void*,void*) { return &native_name; }
void* native_categories(void* object,void*) { ++native_category_calls; categories_at_original = static_cast<State*>(object)->groups->items.size(); return &native_name; }
void* native_create_shop(void* object,void*) {
    ++native_create_shop_calls;
    auto* state = static_cast<State*>(object);
    categories_at_create_shop = state->groups->items.size();
    seasons_at_create_shop = state->seasons ? state->seasons->items.size() : 0;
    return &native_name;
}
std::int64_t native_get_time(void*,void*,void*) { return 12345; }
void install_more() {
    install(); base_invoke = api.invoke; base_new = object_new; base_field = api.field_get;
    for (Class* klass : {&inner_class,&outer_class,&season_list_class,&shop_list_class}) {
        klass->methods = {{reinterpret_cast<void*>(entry_marker),Count,klass,"get_Count","System.Int32",{}},
                         {reinterpret_cast<void*>(entry_marker),At,klass,"get_Item",klass->element,{"System.Int32"}},
                         {reinterpret_cast<void*>(entry_marker),Add,klass,"Add","System.Void",{klass->element}},
                         {reinterpret_cast<void*>(entry_marker),Construct,klass,".ctor","System.Void",{}}};
    }
    cache_class.methods = {extra(Values,cache_class,"get_Values","System.Collections.Generic.Dictionary<System.String,Lily.DomainSeason>.ValueCollection")};
    values_class.methods = {{reinterpret_cast<void*>(entry_marker),Count,&values_class,"get_Count","System.Int32",{}},
                            extra(Copy,values_class,"CopyTo","System.Void",{"Lily.DomainSeason[]","System.Int32"})};
    class_from_type = [](const void* type) -> void* {
        auto& name = *static_cast<const std::string*>(type);
        return name == inner_class.element ? nullptr : name == outer_class.element ? &inner_class : name.find("ValueCollection") != std::string::npos ? &values_class : nullptr;
    };
    api.invoke = invoke_more;
    object_new = [](void* owner) -> void* {
        if (owner != &single && owner != &multi) return base_new(owner);
        auto result = std::make_unique<Presenter>(Presenter{{static_cast<Class*>(owner)},nullptr,nullptr});
        auto* pointer = result.get(); presenters.push_back(std::move(result)); return pointer;
    };
    string_new_utf16 = [](const char16_t* value,std::int32_t size) -> void* {
        auto result = std::make_unique<Text>(Text{std::u16string(value,value + size)});
        auto* pointer = result.get(); texts.push_back(std::move(result)); return pointer;
    };
    array_new = [](void* owner,std::uintptr_t size) -> void* {
        CHECK(owner == &season_class);
        auto result = std::make_unique<List>(List{{&array_class},std::vector<void*>(size),-1});
        auto* pointer = result.get(); allocations.push_back(std::move(result)); return pointer;
    };
    api.field_get = [](void* object,void* field,void* output) {
        if (field == &requested_tag) { void* value = &static_cast<Data*>(object)->requested; std::memcpy(output,&value,sizeof(value)); }
        else if (field == &data_tag) { void* value = static_cast<State*>(object)->data; std::memcpy(output,&value,sizeof(value)); }
        else if (field == &multi_tag) { void* value = static_cast<Presenter*>(object)->shops; std::memcpy(output,&value,sizeof(value)); }
        else if (field == &shop_tag) { void* value = static_cast<Presenter*>(object)->shop; std::memcpy(output,&value,sizeof(value)); }
        else if (field == &groups_tag || field == &seasons_tag) {
            void* value = field == &groups_tag ? static_cast<State*>(object)->groups : static_cast<State*>(object)->seasons;
            std::memcpy(output,&value,sizeof(value));
        } else if (field == &category_tag) { int value = static_cast<State*>(object)->category; std::memcpy(output,&value,sizeof(value)); }
        else if (field == &tab_tag) { int value = static_cast<State*>(object)->tab; std::memcpy(output,&value,sizeof(value)); }
        else if (field == &ui_tag) { void* value = static_cast<State*>(object)->ui; std::memcpy(output,&value,sizeof(value)); }
        else base_field(object,field,output);
    };
    api.field_set = [](void* object,void* field,void* input) {
        auto* state = static_cast<State*>(object);
        if (field == &groups_tag) state->groups = static_cast<List*>(input);
        else if (field == &seasons_tag) {
            if (fail_seasons_set_once) { fail_seasons_set_once = false; throw std::runtime_error("synthetic season field write failure"); }
            state->seasons = static_cast<List*>(input);
        }
        else if (field == &category_tag) state->category = *static_cast<int*>(input);
        else if (field == &tab_tag) state->tab = *static_cast<int*>(input);
        else std::abort();
    };
    season_menu.groups = {&groups_tag,&state_class,false,"groups"}; season_menu.seasons = {&seasons_tag,&state_class,false,"seasons"};
    season_menu.category = {&category_tag,&state_class,false,"category"}; season_menu.tab = {&tab_tag,&state_class,false,"tab"};
    season_menu.data = {&data_tag,&state_class,false,"data"};
    season_menu.ui_instance = {&ui_tag,&state_class,false,"uiInstance"};
    season_menu.requested = {&requested_tag,&data_class,false,"shopLabel"}; season_menu.multi_shops = {&multi_tag,&multi,false,"shopList"};
    season_menu.repository = method(repo_get,true); season_menu.cache = method(cache_getter);
    season_menu.season_shop = method(season_shop); season_menu.season_label = method(season_label); season_menu.season_title = method(season_title);
    season_menu.shop_label = method(fixture::shop_label); season_menu.shop_id = method(shop_id);
    season_menu.shop_priority = method(shop_priority); season_menu.shop_name = method(shop_name); season_menu.current = method(current);
    season_menu.single_shop = method(single_shop); season_menu.multi_shop = method(multi_shop);
    season_menu.single_constructor = method(single_ctor); season_menu.multi_constructor = method(multi_ctor);
    season_menu.single_contains = method(single_contains); season_menu.multi_contains = method(multi_contains); season_menu.array_value = method(array_value);
    season_menu.update_shop = method(update_shop_info);
    season_menu.create_shop_entity = method(create_shop_entity_info);
    season_menu.ui_set = method(ui_set_info); season_menu.ui_refresh_shop_items = method(ui_refresh_info); season_menu.ui_update_focus = method(ui_focus_info);
    season_menu.view_prepared = true;
    season_menu.single_owner = &single; season_menu.multi_owner = &multi; season_menu.season_owner = &season_class;
    season_menu_available = true;
    bindings[0] = {}; bindings[0].group = Exchanges; bindings[0].action = MenuInit; bindings[0].method = method(menu_init); bindings[0].slot.backup = reinterpret_cast<void*>(native_init);
    bindings[1] = {}; bindings[1].group = Exchanges; bindings[1].action = MenuName; bindings[1].method = method(menu_name); bindings[1].identity = method(fixture::shop_label);
    bindings[1].object_field = {&shop_tag,&single,false,"shop"}; bindings[1].slot.backup = reinterpret_cast<void*>(native_get_name);
    bindings[2] = {}; bindings[2].group = Exchanges; bindings[2].action = MenuRemaining; bindings[2].method = method(menu_time); bindings[2].slot.backup = reinterpret_cast<void*>(native_get_time);
    bindings[3] = {}; bindings[3].group = Exchanges; bindings[3].action = MenuCategories; bindings[3].method = method(menu_categories); bindings[3].slot.backup = reinterpret_cast<void*>(native_categories);
    bindings[4] = {}; bindings[4].group = Exchanges; bindings[4].action = MenuInitializeUI; bindings[4].method = method(menu_ui_init); bindings[4].slot.backup = reinterpret_cast<void*>(native_ui_init);
    bindings[5] = {}; bindings[5].group = Exchanges; bindings[5].action = MenuCreateShopEntity; bindings[5].method = method(menu_create_shop); bindings[5].slot.backup = reinterpret_cast<void*>(native_create_shop);
    bindings[6] = {}; bindings[6].group = Exchanges; bindings[6].action = MenuStateBegin; bindings[6].method = method(menu_state_begin); bindings[6].slot.backup = reinterpret_cast<void*>(native_state_begin);
    bindings[7] = {}; bindings[7].group = Exchanges; bindings[7].action = MenuLoadComplete; bindings[7].method = method(menu_load_complete); bindings[7].slot.backup = reinterpret_cast<void*>(native_load_complete);
    bindings[8] = {}; bindings[8].group = Exchanges; bindings[8].action = MenuUpdateShop; bindings[8].method = method(update_shop_info); bindings[8].slot.backup = reinterpret_cast<void*>(native_update_shop);
}
std::vector<std::string> labels(const State& state) {
    std::vector<std::string> result;
    for (void* group : state.groups->items) result.push_back(text(&static_cast<Presenter*>(static_cast<List*>(group)->items.at(0))->shop->label));
    return result;
}
void run() {
    install_more();
    Item one{{&shop_class},1,{u"Season1"}}, seven{{&shop_class},7,{u"Season7"}}, eight{{&shop_class},8,{u"Season8"}}, nine{{&shop_class},9,{u"Season9"}};
    Item closed_shop{{&shop_class},2,{u"Season2"}}, blocked_shop{{&shop_class},3,{u"Season3"},true}, future{{&shop_class},4,{u"Season4"}};
    Item ordinary{{&shop_class},110,{u"Ordinary"}}, unknown{{&shop_class},105,{u"Native"}}, shut{{&shop_class},120,{u"ClosedShop"}};
    Season s1{{&season_class},&one,{u"季度活动\n 第1季 \n"}}, s7{{&season_class},&seven,{u"第7季"}}, s8{{&season_class},&eight,{u"第8季"}}, s9{{&season_class},&nine,{u"第9季"}};
    Season s2{{&season_class},&closed_shop,{u"第2季"}}, s3{{&season_class},&blocked_shop,{u"第3季"}}, s4{{&season_class},&future,{u"第4季"}};
    directory_array.items = {&s1,&s2,&s3,&s4,&s7,&s8,&s9};
    List multi_shops{{&shop_list_class},{&ordinary,&eight},-1};
    Presenter compound{{&multi},&ordinary,&multi_shops}, p9{{&single},&nine}, pn{{&single},&unknown}, ps{{&single},&shut};
    List g0{{&inner_class},{&compound},-1}, g1{{&inner_class},{&p9},-1}, g2{{&inner_class},{&pn},-1}, g3{{&inner_class},{&ps},-1};
    List native_groups{{&outer_class},{&g0,&g1,&g2,&g3},-1}, native_seasons{{&season_list_class},{&s8,&s9},-1};
    UI ui{{&ui_class}};
    State state{{&state_class},&native_groups,&native_seasons,1,0,nullptr,&ui}; Data data{{&data_class},{u"Season1"}};
    lifecycle_state = &state; lifecycle_groups = &native_groups; lifecycle_seasons = &native_seasons;
    Snapshot snapshot;
    for (const auto* label : {"Season1","Season7","Season8","Season9","Season3"}) snapshot.shops[label] = {Open,0,0,false,0,"season"};
    snapshot.shops["Season1"] = {Window,1600000000,1700000360,false,0,"season"};
    snapshot.shops["Season2"] = {Closed,0,0,false,0,"season"}; snapshot.shops["Season4"] = {Window,1800000000,1900000000,false,0,"season"};
    snapshot.shops["Season8"] = {Automatic,1600000000,1800000000,true,0,"season"};
    snapshot.shops["Ordinary"] = {Open,0,0,false,0,"regular"}; snapshot.shops["ClosedShop"] = {Closed,0,0,false,0,"regular"}; publish(Exchanges,snapshot);
    void_pointer<0>(&state,&data,&menu_init); CHECK(native_init_calls == 1); CHECK(last_argument == &data);
    CHECK(state.groups != &native_groups); CHECK(state.seasons != &native_seasons); CHECK(state.seasons->items.empty());
    CHECK((labels(state) == std::vector<std::string>{"Season9","Season8","Season7","Season1","Native","Ordinary"}));
    CHECK(state.category == 3 && state.tab == 0); CHECK(native_groups.items.size() == 4); CHECK(native_seasons.items.size() == 2);
    CHECK(multi_shops.items.size() == 2 && multi_shops.items[1] == &eight); CHECK(ordinary.purchased == 17 && one.purchased == 17 && eight.purchased == 17); no_roots();
    auto* actual_one = static_cast<Presenter*>(static_cast<List*>(state.groups->items.at(3))->items.at(0)); CHECK(actual_one->shop == &one);
    CHECK(static_cast<Text*>(pointer0<1>(actual_one,&menu_name))->value == u"季度奖牌（第1季）"); no_roots();
    CHECK(pointer0<1>(&pn,&menu_name) == &native_name); no_roots();
    auto remaining = long_pointer<2>(&state,actual_one,&menu_time); CHECK(remaining > 3500000000LL && remaining <= 3610000000LL); no_roots();
    CHECK(long_pointer<2>(&state,&pn,&menu_time) == 12345); CHECK(changes[Exchanges].load() >= 3); no_roots();
    CHECK(season_menu_state.find("\"seasonCount\":4") != std::string::npos); CHECK(season_menu_state.find("\"selected\":\"Season1\"") != std::string::npos);
    auto restore = [&] { state.groups = &native_groups; state.seasons = &native_seasons; state.category = 1; state.tab = 0; };
    restore(); state.data = &data;
    CHECK(pointer0<3>(&state,&menu_categories) == &native_name); CHECK(native_category_calls == 1 && categories_at_original == 6);
    CHECK(state.category == 3 && state.tab == 0); CHECK((labels(state) == std::vector<std::string>{"Season9","Season8","Season7","Season1","Native","Ordinary"})); no_roots();
    restore(); state.data = &data; void_pointer<4>(&state,nullptr,&menu_ui_init); CHECK(native_init_calls == 2 && categories_at_original == 6);
    CHECK(state.category == 3 && state.tab == 0); CHECK((labels(state) == std::vector<std::string>{"Season9","Season8","Season7","Season1","Native","Ordinary"})); no_roots();
    restore(); state.data = &data; CHECK(pointer0<5>(&state,&menu_create_shop) == &native_name);
    CHECK(native_create_shop_calls == 1 && categories_at_create_shop == 6 && seasons_at_create_shop == 0);
    CHECK(state.seasons != &native_seasons && state.seasons->items.empty()); CHECK(state.category == 3 && state.tab == 0);
    CHECK((labels(state) == std::vector<std::string>{"Season9","Season8","Season7","Season1","Native","Ordinary"})); no_roots();
    restore(); state.data = &data; int refreshes_before = update_shop_invoke_calls;
    void_no_args<6>(&state,&menu_state_begin);
    CHECK(native_state_begin_calls == 1 && state.groups != &native_groups && state.seasons->items.empty());
    CHECK(update_shop_invoke_calls == refreshes_before + 1 && categories_at_update_shop == 6 && seasons_at_update_shop == 0);
    CHECK(ui.entity != nullptr && ui.entity->groups == state.groups && ui.set_calls == 1 && ui.refresh_calls == 1 && ui.focus_calls == 1);
    CHECK(state.category == 3 && labels(state) == std::vector<std::string>({"Season9","Season8","Season7","Season1","Native","Ordinary"})); no_roots();
    restore(); state.data = &data; refreshes_before = update_shop_invoke_calls;
    void_no_args<6>(&state,&menu_state_begin);
    CHECK(native_state_begin_calls == 2 && state.groups != &native_groups && state.seasons->items.empty());
    CHECK(update_shop_invoke_calls == refreshes_before + 1 && categories_at_update_shop == 6 && seasons_at_update_shop == 0);
    CHECK(ui.entity != nullptr && ui.entity->groups == state.groups && ui.set_calls == 2 && ui.refresh_calls == 2 && ui.focus_calls == 2);
    CHECK(state.category == 3 && labels(state) == std::vector<std::string>({"Season9","Season8","Season7","Season1","Native","Ordinary"})); no_roots();
    restore(); state.data = &data; refreshes_before = update_shop_invoke_calls;
    void_no_args<7>(&state,&menu_load_complete);
    CHECK(native_load_complete_calls == 1 && state.groups != &native_groups && state.seasons->items.empty());
    CHECK(update_shop_invoke_calls == refreshes_before + 1 && categories_at_update_shop == 6 && seasons_at_update_shop == 0);
    CHECK(ui.entity != nullptr && ui.entity->groups == state.groups && ui.set_calls == 3 && ui.refresh_calls == 3 && ui.focus_calls == 3);
    CHECK(state.category == 3 && labels(state) == std::vector<std::string>({"Season9","Season8","Season7","Season1","Native","Ordinary"})); no_roots();
    restore(); state.data = &data; refreshes_before = update_shop_invoke_calls;
    void_bool<8>(&state,true,&update_shop_info);
    CHECK(native_update_shop_calls == 1 && categories_at_native_update_shop == 4);
    CHECK(update_shop_invoke_calls == refreshes_before + 1 && categories_at_update_shop == 6 && seasons_at_update_shop == 0);
    CHECK(state.groups != &native_groups && state.seasons->items.empty() && state.category == 3);
    CHECK(labels(state) == std::vector<std::string>({"Season9","Season8","Season7","Season1","Native","Ordinary"})); no_roots();
    data.requested.value = u"missing"; restore(); void_pointer<0>(&state,&data,&menu_init); CHECK(state.category == 0 && state.tab == 0); no_roots();
    data.requested.value.clear(); restore(); void_pointer<0>(&state,&data,&menu_init); CHECK(state.category == 0); no_roots();
    Settings settings; settings.groups[Exchanges] = false; std::atomic_store(&shopfix::settings,std::make_shared<const Settings>(settings));
    restore(); int before = managed_calls; void_pointer<0>(&state,&data,&menu_init); CHECK(state.groups == &native_groups); CHECK(managed_calls == before); no_roots();
    CHECK(pointer0<1>(actual_one,&menu_name) == &native_name); CHECK(long_pointer<2>(&state,actual_one,&menu_time) == 12345); no_roots();
    restore(); before = managed_calls; CHECK(pointer0<3>(&state,&menu_categories) == &native_name);
    CHECK(native_category_calls == 2 && categories_at_original == 4); CHECK(managed_calls == before); no_roots();
    settings.groups[Exchanges] = true; std::atomic_store(&shopfix::settings,std::make_shared<const Settings>(settings));
    auto stale = snapshot; stale.group = Exchanges; stale.origin = "http://127.0.0.1:18443"; stale.received_ms = ticks() - 45001;
    std::atomic_store(&snapshots[Exchanges],std::make_shared<const Snapshot>(stale)); restore(); before = managed_calls;
    void_pointer<0>(&state,&data,&menu_init); CHECK(state.groups == &native_groups); CHECK(managed_calls == before); no_roots(); publish(Exchanges,snapshot);
    observed_origin = "http://127.0.0.1:18444"; restore(); before = managed_calls; void_pointer<0>(&state,&data,&menu_init);
    CHECK(state.groups == &native_groups); CHECK(managed_calls == before); no_roots(); observed_origin = "http://127.0.0.1:18443";
    restore(); fail_copy = true; void_pointer<0>(&state,&data,&menu_init); CHECK(state.groups == &native_groups && state.seasons == &native_seasons); no_roots(); fail_copy = false;
    restore(); fail_constructor = true; void_pointer<0>(&state,&data,&menu_init); CHECK(state.groups == &native_groups); no_roots(); fail_constructor = false;
    restore(); state.data = &data; fail_seasons_set_once = true; void_no_args<6>(&state,&menu_state_begin);
    CHECK(state.groups == &native_groups && state.seasons == &native_seasons && state.category == 1 && state.tab == 0); no_roots();
    Season missing{{&season_class},&unknown,{u"未知季度"}}; native_seasons.items.push_back(&missing); restore(); void_pointer<0>(&state,&data,&menu_init);
    CHECK(state.groups == &native_groups); no_roots(); native_seasons.items.pop_back();
    restore(); native_groups.count_override = 20000; void_pointer<0>(&state,&data,&menu_init); CHECK(state.groups == &native_groups); no_roots(); native_groups.count_override = -1;
    restore(); int other; before = managed_calls; void_pointer<0>(&state,&data,&other); CHECK(state.groups == &native_groups); CHECK(managed_calls == before); no_roots();
    season_menu_available = false; restore(); before = managed_calls; void_pointer<0>(&state,&data,&menu_init); CHECK(state.groups == &native_groups); CHECK(managed_calls == before); no_roots(); season_menu_available = true;
    restore(); shutdown_copy = true; void_pointer<0>(&state,&data,&menu_init); CHECK(state.groups == &native_groups); CHECK(!lifetime.ready()); no_roots();
    before = managed_calls; void_pointer<0>(&state,&data,&menu_init); CHECK(managed_calls == before); no_roots();
    CHECK(native_init_calls == 15);
    std::cout << "{\"checks\":" << checks << ",\"syntheticManagedCalls\":true,\"gameProcessTouched\":false,\"gameplayVerified\":false}";
}
}
int main() { menu_fixture::run(); }
