// Exercises the actual Android runtime with managed-call doubles in a separate
// executable. It never loads, attaches to, or changes the running game.
#define SERAPH_HELPER_VERSION "runtime-fixture"
#define SERAPH_HELPER_SOURCE "synthetic-runtime-regression"
#include "../native/runtime.cpp"
#include <cstdlib>
#include <iostream>
#include <map>

using namespace helper;
namespace fixture {
int checks = 0, unsupported_calls = 0;
#define CHECK(condition) do { ++checks; if (!(condition)) { std::cerr << "check failed at line " << __LINE__ << ": " #condition << '\n'; std::exit(1); } } while (false)
int player_type, slot_type, arcade_type, deck_type, card_type, module_type, manager_type, party_type, repository_type, status_type, stage_type;
int player_list_type, deck_list_type, index_list_type, context_type, state_type, deck_repository_type;
struct Object { void* type; };
struct Text { std::u16string value = u"http://127.0.0.1:18443"; } origin;
struct Card : Object { std::int64_t id; Text name{u"SS 茅森月歌 [黎明之梦] \U0001f319"}; };
struct Slot;
struct Deck : Object { int index; std::array<Slot*, 6> slots{}; };
struct Slot : Object { Card* card; Slot* source; Deck* deck; std::array<int, 8> values{10000,8000,101,202,303,404,505,606}; };
struct Player : Object { Slot* slot; std::array<std::int64_t, 8> values; std::int64_t hp, dp; int position = 0; };
struct List : Object { std::vector<void*> values; };
struct ManagerObject : Object { List list{{&player_list_type}, {}}; };
struct DeckRepository : Object { std::map<int, Deck*> decks; List indexes{{&index_list_type}, {}}; };
struct PartyContextObject : Object { List decks{{&deck_list_type}, {}}; };
struct PartyStateObject : Object { PartyContextObject* context; };
struct Module : Object { Object* manager; };
struct Stage : Object { int cap; };
struct Status : Object { int state; Stage* stage; };
struct Party : Object { int level; };
struct Repository : Object { Status* status; Party* party; };
enum Code { IsPlayer, Manager, PlayerList, InitialPosition, ListCount, ListItem, DeckRepositoryValue, CreatedDecks, FindDeck, UsingSlot, CardName, DeckIndexField, PartyContext, ContextDecks,
    CardValue, DeckValue, DeckIndex, UnsupportedArcadeIndex, CardId, RepositoryValue,
    ArcadeStateValue, StageValue, StageCap, Level, Basis, Rate, Percent, Flat, Parameter, SlotParty,
    Hp, Dp, MaxHp, MaxDp, SetHp, SetDp, Reset, Source, DomainSlot, RepoStatus, RepoParty, BaseUri, ExpectedHp, ExpectedDp, Base0, SlotBase0 = Base0 + 8 };
std::array<int, SlotBase0 + 8> codes{};
std::map<GcHandle, void*> roots;
GcHandle next_root = 0;
ManagerObject manager{{&manager_type}};
DeckRepository deck_repository{{&deck_repository_type}, {}, {{&index_list_type}, {}}};
Module module{{&module_type}, &manager};
Card card{{&card_type}, 1234567890123LL};
Deck deck{{&deck_type}, 0};
Slot normal{{&slot_type}, &card, nullptr, &deck};
Slot arcade_slot_object{{&arcade_type}, &card, nullptr, nullptr};
Stage stage{{&stage_type}, 999};
Status status_object{{&status_type}, 1, &stage};
Party party{{&party_type}, 10};
Repository repository{{&repository_type}, &status_object, &party};
const std::array<std::int64_t, 8> natural = {10000,8000,101,202,303,404,505,606};
Player player{{&player_type}, &arcade_slot_object, natural, 4000, 2500};
int exception_object;
thread_local std::int64_t boxed;
void* box(std::int64_t value) { boxed = value; return &boxed; }
Method method(Code code, void* owner, bool is_static = false, const char* label = "fixture") {
    return {&codes[code], nullptr, owner, is_static, label, false};
}
Field field(Code code, void* owner, bool is_static = false) { return {&codes[code], owner, is_static, "fixture"}; }
Code code_of(void* info) { return static_cast<Code>(*static_cast<int*>(info)); }
void* managed_call(void* info, void* object, void** arguments, void** exception) {
    *exception = nullptr;
    const auto code = code_of(info);
    if (code >= SlotBase0 && code < SlotBase0 + 8) return box(static_cast<Slot*>(object)->values[code - SlotBase0]);
    switch (code) {
        case IsPlayer: return box(true);
        case Manager: return static_cast<Module*>(object)->manager;
        case PlayerList: return &static_cast<ManagerObject*>(object)->list;
        case InitialPosition: return box(static_cast<Player*>(object)->position);
        case ListCount: return box(static_cast<std::int64_t>(static_cast<List*>(object)->values.size()));
        case ListItem: return static_cast<List*>(object)->values.at(*static_cast<int*>(arguments[0]));
        case DeckRepositoryValue: return &deck_repository;
        case CreatedDecks: return &static_cast<DeckRepository*>(object)->indexes;
        case FindDeck: { const auto found = static_cast<DeckRepository*>(object)->decks.find(*static_cast<int*>(arguments[0])); return found == static_cast<DeckRepository*>(object)->decks.end() ? nullptr : found->second; }
        case UsingSlot: return static_cast<Deck*>(object)->slots.at(*static_cast<int*>(arguments[0]));
        case CardName: return &static_cast<Card*>(object)->name;
        case CardValue: return static_cast<Slot*>(object)->card;
        case DeckValue: return static_cast<Slot*>(object)->deck;
        case DeckIndex: {
            auto current = static_cast<Slot*>(object);
            if (!current->deck) { *exception = &exception_object; return nullptr; }
            return box(current->deck->index);
        }
        case UnsupportedArcadeIndex: ++unsupported_calls; *exception = &exception_object; return nullptr;
        case CardId: return box(static_cast<Card*>(object)->id);
        case RepositoryValue: return &repository;
        case ArcadeStateValue: return box(static_cast<Status*>(object)->state);
        case StageValue: return static_cast<Status*>(object)->stage;
        case StageCap: return box(static_cast<Stage*>(object)->cap);
        case Level: return box(static_cast<Party*>(object)->level);
        case Basis: return box(100 + *static_cast<int*>(arguments[1]) * 10);
        case Rate: return box(10);
        case Percent: return box(500);
        case Flat: return box(7);
        case Parameter: {
            const int ability = *static_cast<int*>(arguments[1]);
            const bool include = *static_cast<bool*>(arguments[2]);
            return box(std::min(helper::arcade_parameter(100 + ability * 10, 10, 500, 7, include), stage.cap));
        }
        case SlotParty: return &party;
        case Hp: return box(static_cast<Player*>(object)->hp);
        case Dp: return box(static_cast<Player*>(object)->dp);
        case MaxHp: return box(static_cast<Player*>(object)->values[1]);
        case MaxDp: return box(static_cast<Player*>(object)->values[0]);
        case SetHp: static_cast<Player*>(object)->hp = *static_cast<std::int64_t*>(arguments[0]); return nullptr;
        case SetDp: static_cast<Player*>(object)->dp = *static_cast<std::int64_t*>(arguments[0]); return nullptr;
        case Reset: return nullptr;
        default: std::abort();
    }
}
void get_field(void* object, void* info, void* output) {
    const auto code = code_of(info);
    if (code == DeckIndexField) { const int value = static_cast<Deck*>(object)->index; std::memcpy(output, &value, sizeof(value)); }
    else if (code >= Base0 && code < Base0 + 8) {
        const int index = code - Base0;
        const auto value = static_cast<Player*>(object)->values[index];
        if (index < 2) std::memcpy(output, &value, sizeof(value));
        else { const int narrowed = static_cast<int>(value); std::memcpy(output, &narrowed, sizeof(narrowed)); }
    } else {
        void* value = nullptr;
        switch (code) {
            case Source: value = static_cast<Slot*>(object)->source; break;
            case DomainSlot: value = static_cast<Player*>(object)->slot; break;
            case RepoStatus: value = static_cast<Repository*>(object)->status; break;
            case RepoParty: value = static_cast<Repository*>(object)->party; break;
            case PartyContext: value = static_cast<PartyStateObject*>(object)->context; break;
            case ContextDecks: value = &static_cast<PartyContextObject*>(object)->decks; break;
            default: std::abort();
        }
        std::memcpy(output, &value, sizeof(value));
    }
}
void set_field(void* object, void* info, void* input) {
    const auto code = code_of(info);
    if (code >= Base0 && code < Base0 + 8) {
        const int index = code - Base0;
        static_cast<Player*>(object)->values[index] = index < 2 ? *static_cast<std::int64_t*>(input) : *static_cast<int*>(input);
    } else if (code != ExpectedHp && code != ExpectedDp) std::abort();
}
void install() {
    for (std::size_t index = 0; index < codes.size(); ++index) codes[index] = static_cast<int>(index);
    api.object_class = [](void* object) { return static_cast<Object*>(object)->type; };
    api.assignable = [](void* owner, void* actual) { return owner == actual; };
    api.invoke = managed_call; api.object_unbox = [](void* object) { return object; };
    api.field_get = get_field; api.field_set = set_field;
    api.field_static_get = [](void* info, void* output) { CHECK(code_of(info) == BaseUri); void* value = &origin; std::memcpy(output, &value, sizeof(value)); };
    api.string_length = [](void* object) { return static_cast<std::int32_t>(static_cast<Text*>(object)->value.size()); };
    api.string_chars = [](void* object) -> const char16_t* { return static_cast<Text*>(object)->value.data(); };
    api.gc_new = [](void* object, bool) { roots[++next_root] = object; return next_root; };
    api.gc_target = [](GcHandle root) -> void* { auto found = roots.find(root); return found == roots.end() ? nullptr : found->second; };
    api.gc_free = [](GcHandle root) { roots.erase(root); };
    player_class = &player_type;
    core.player = method(IsPlayer, &player_type); core.module_manager = method(Manager, &module_type);
    core.player_list = method(PlayerList, &manager_type); core.initial_position = method(InitialPosition, &player_type);
    for (const auto& type : std::vector<std::pair<void*, std::string>>{{&player_list_type, "Lily.Battle.BattleCharacterData"}, {&deck_list_type, "Lily.DomainDeck"}, {&index_list_type, "System.Int32"}})
        list_readers[type.first] = {type.second, method(ListCount, type.first), method(ListItem, type.first)};
    stats.normal_class = &slot_type; stats.arcade_class = &arcade_type; stats.deck_class = &deck_type;
    stats.normal_card = method(CardValue, &slot_type); stats.arcade_card = method(CardValue, &arcade_type);
    stats.normal_deck = method(DeckValue, &slot_type); stats.normal_index = method(DeckIndex, &slot_type);
    stats.arcade_source = field(Source, &arcade_type); stats.card_id = method(CardId, &card_type);
    stats.card_name = method(CardName, &card_type); stats.deck_index = field(DeckIndexField, &deck_type);
    stats.domain_deck = method(DeckRepositoryValue, nullptr, true); stats.created_decks = method(CreatedDecks, &deck_repository_type);
    stats.find_deck = method(FindDeck, &deck_repository_type); stats.using_slot = method(UsingSlot, &deck_type);
    for (int index = 0; index < 8; ++index) stats.normal_values[index] = method(static_cast<Code>(SlotBase0 + index), &slot_type);
    party_methods.state_context = field(PartyContext, &state_type); party_methods.context_decks = field(ContextDecks, &context_type);
    deck.slots[0] = &normal; deck_repository.decks[0] = &deck;
    stats.domain_slot = field(DomainSlot, &player_type);
    for (int index = 0; index < 8; ++index) stats.base[index] = field(static_cast<Code>(Base0 + index), &player_type);
    stats.hp = method(Hp, &player_type); stats.dp = method(Dp, &player_type);
    stats.max_hp = method(MaxHp, &player_type); stats.max_dp = method(MaxDp, &player_type);
    stats.set_hp = method(SetHp, &player_type); stats.set_dp = method(SetDp, &player_type);
    stats.expected_hp = field(ExpectedHp, &player_type); stats.expected_dp = field(ExpectedDp, &player_type);
    arcade.repository = method(RepositoryValue, nullptr, true);
    arcade.status = field(RepoStatus, &repository_type); arcade.party = field(RepoParty, &repository_type);
    arcade.state = method(ArcadeStateValue, &status_type); arcade.stage = method(StageValue, &status_type); arcade.stage_max = method(StageCap, &stage_type);
    arcade.level = method(Level, &party_type); arcade.basis = method(Basis, &party_type); arcade.rate = method(Rate, &party_type);
    arcade.percent = method(Percent, &party_type); arcade.flat = method(Flat, &party_type); arcade.parameter = method(Parameter, &party_type);
    arcade.slot_party = method(SlotParty, &arcade_type); arcade.reset = method(Reset, &party_type);
    base_uri = field(BaseUri, nullptr, true);
    features[Core].available = true; features[Stats].available = true; features[Arcade].available = true;
}
void configure(Config settings) { std::atomic_store(&configuration, std::make_shared<const Config>(std::move(settings))); ++revision; }
void check_parameters(int power, int endurance) {
    CHECK(player.values[0] == natural[0] && player.values[1] == natural[1]);
    CHECK(player.values[2] == power && player.values[3] == power && player.values[6] == power);
    CHECK(player.values[4] == endurance && player.values[5] == endurance && player.values[7] == endurance);
    CHECK(player.hp == 4000 && player.dp == 2500);
}
void start() { manager.list.values = {&player}; current_module.reset(&module); current_manager.reset(&manager); battle_active = true; capture_player(&manager, &player, player.slot, 0); sync_roster(); }
void stop() { maintain_all(true); clear_players(); current_module.clear(); current_party_state.clear(); manager.list.values.clear(); CHECK(player.values == natural); }
void multiteam_checks() {
    Deck first{{&deck_type}, -10}, second{{&deck_type}, -11};
    std::array<Card, 6> cards{};
    std::array<Slot, 6> first_slots{}, second_slots{};
    std::array<Player, 6> first_players{}, second_players{};
    Config settings; settings.enabled = true; settings.stats = true;
    manager.list.values.clear();
    module.manager = &manager; current_module.reset(&module); current_manager.reset(&manager); battle_active = true;
    for (int index = 0; index < 6; ++index) {
        cards[index].type = &card_type; cards[index].id = INT64_MAX - index;
        first_slots[index] = {{&slot_type}, &cards[index], nullptr, &first};
        second_slots[index] = {{&slot_type}, &cards[index], nullptr, &second};
        first.slots[index] = &first_slots[index]; second.slots[index] = &second_slots[index];
        first_players[index] = {{&player_type}, &first_slots[index], natural, 4000, 2500, index};
        second_players[index] = {{&player_type}, &second_slots[index], natural, 4000, 2500, index};
        for (int deck_index : {-10, -11}) {
            Style row; row.deck = deck_index; row.position = index; row.id = cards[index].id; row.enabled = true;
            row.values = {10000,8000,0,0,0,0,0,0};
            for (int column = 2; column < 8; ++column) row.values[column] = (deck_index == -10 ? 1100 : 2200) + index;
            settings.styles.push_back(row);
        }
        manager.list.values.push_back(&first_players[index]);
        capture_player(&manager, &first_players[index], &first_slots[index], index);
        capture_player(&manager, &second_players[index], &second_slots[index], index);
    }
    CHECK(valid(settings)); configure(settings); sync_roster();
    for (int index = 0; index < 6; ++index) {
        CHECK(first_players[index].values[2] == 1100 + index && first_players[index].values[7] == 1100 + index);
        CHECK(second_players[index].values == natural && !find_player(&second_players[index])->roster_current);
    }
    deck_repository.decks[-10] = &first; deck_repository.decks[-11] = &second;
    Deck repository_placeholder{{&deck_type}, -10}; deck_repository.decks[-10] = &repository_placeholder;
    CHECK(find_deck(-10) == &first);
    deck_repository.decks[-10] = &first;
    std::array<int, 3> indexes{0, -10, -11};
    for (auto& index : indexes) deck_repository.indexes.values.push_back(&index);
    refresh_decks(); CHECK(deck_catalog_json.find("\"index\":-11") != std::string::npos);
    CHECK(capture_queue.request(kCaptureAll, {0, -10, -11}));
    scan_requested_deck(); scan_requested_deck(); scan_requested_deck();
    CHECK(!capture_queue.pending && captured_decks[-10].size() == 6 && captured_decks[-11].size() == 6);
    CHECK(captured_decks[-11][0].id == INT64_MAX && captured_decks[-11][0].values[2] == 101);
    CHECK(style_names.count(INT64_MAX) && style_names[INT64_MAX].find("\\ud83c\\udf19") != std::string::npos);
    manager.list.values.clear(); for (auto& object : second_players) manager.list.values.push_back(&object);
    sync_roster();
    for (int index = 0; index < 6; ++index) {
        CHECK(first_players[index].values == natural);
        CHECK(second_players[index].values[2] == 2200 + index && second_players[index].values[7] == 2200 + index);
    }
    settings.styles[1].values[2] = 43210; configure(settings); maintain_all();
    CHECK(second_players[0].values[2] == 43210 && first_players[0].values == natural);
    manager.list.values.push_back(&first_players[0]); sync_roster();
    CHECK(first_players[0].values == natural && second_players[0].values == natural);
    CHECK(!is_current(*find_player(&first_players[0])) && !is_current(*find_player(&second_players[0])));
    manager.list.values.clear(); for (auto& object : first_players) manager.list.values.push_back(&object);
    sync_roster(); CHECK(first_players[0].values[2] == 1100 && second_players[0].values == natural);
    origin.value = u"https://official.example"; maintain_all();
    for (const auto& object : first_players) CHECK(object.values == natural);
    origin.value = u"http://127.0.0.1:18443"; sync_roster();
    ManagerObject replacement{{&manager_type}};
    for (auto& object : second_players) replacement.list.values.push_back(&object);
    module.manager = &replacement; sync_roster();
    CHECK(players.size() == 6 && current_manager.get() == &replacement);
    CHECK(first_players[0].values == natural && second_players[0].values[2] == 43210);
    settings.stats = false; configure(settings); maintain_all();
    for (const auto& object : second_players) CHECK(object.values == natural);
    maintain_all(true); clear_players(); current_module.clear(); module.manager = &manager;
    manager.list.values.clear();
    Deck custom{{&deck_type}, -30}; Slot custom_slot{{&slot_type}, &cards[0], nullptr, &custom}; custom.slots[0] = &custom_slot;
    PartyContextObject context{{&context_type}, {{&deck_list_type}, {&custom}}};
    PartyStateObject state{{&state_type}, &context};
    features[helper::Party].available = true; current_party_state.reset(&state);
    CHECK(find_deck(-30) == &custom);
    CHECK(capture_queue.request(-30)); scan_requested_deck();
    CHECK(!capture_queue.pending && captured_decks[-30].size() == 1 && captured_decks[-30][0].deck == -30);
    Deck duplicate{{&deck_type}, -30}; context.decks.values.push_back(&duplicate);
    bool rejected = false; try { (void)find_deck(-30); } catch (const std::runtime_error&) { rejected = true; }
    CHECK(rejected); current_party_state.clear();
    deck_repository.decks.erase(-10); deck_repository.decks.erase(-11); deck_repository.indexes.values.clear();
    CHECK(features[Core].available && features[Stats].available && roots.empty());
}
void run() {
    install(); lifetime.open(); auto permit = lifetime.acquire(); CHECK(permit);
    bool reproduced = false;
    try { (void)number<int>(method(UnsupportedArcadeIndex, &arcade_type, false, "get_deckIndex"), &arcade_slot_object); }
    catch (const std::runtime_error&) { reproduced = true; }
    CHECK(reproduced && unsupported_calls == 1); unsupported_calls = 0;
    const auto unknown = identity(&arcade_slot_object, false);
    CHECK(unknown.arcade && unknown.deck == -1 && unknown.style == card.id);
    Config settings; settings.enabled = true; settings.arcade = true; settings.arcade_override = true; settings.power = 1500; settings.endurance = 2000;
    configure(settings); start(); check_parameters(1500, 2000);
    CHECK(features[Stats].available && players.size() == 1 && players[0]->arcade_applied);
    CHECK(unsupported_calls == 0);
    publish_battle("ready", true);
    CHECK(battle_state.find("\"deck\":-1") != std::string::npos && battle_state.find("\"arcadeApplied\":true") != std::string::npos);
    CHECK(recent_arcade_battles.size() == 1 && battle_diagnostics_error.empty());
    settings.power = 9876; settings.endurance = 4321; configure(settings); maintain_all(); check_parameters(9876, 4321);
    Style row; row.deck = -1; row.id = card.id; row.enabled = true; row.values = {20000,16000,901,902,903,904,905,906};
    settings.stats = true; settings.styles = {row}; configure(settings); maintain_all(); check_parameters(9876, 4321);
    CHECK(!players[0]->team_applied);
    origin.value = u"https://official.example"; maintain_all(); CHECK(player.values == natural);
    origin.value = u"http://127.0.0.1:18443"; maintain_all(); check_parameters(9876, 4321);
    settings.enabled = false; configure(settings); maintain_all(); CHECK(player.values == natural);
    CHECK(!players[0]->arcade_applied); stop();
    arcade_slot_object.source = &normal;
    const auto known = identity(&arcade_slot_object, false); CHECK(known.arcade && known.deck == 0 && known.style == card.id);
    normal.deck = nullptr; const auto transient = identity(&arcade_slot_object, false); CHECK(transient.arcade && transient.deck == -1 && transient.style == card.id); normal.deck = &deck;
    settings.enabled = true; row.deck = 0; settings.styles = {row}; configure(settings); start();
    CHECK(player.values[2] == 901 && player.values[7] == 906 && players[0]->team_applied && !players[0]->arcade_applied);
    CHECK(player.hp == 8000 && player.dp == 5000);
    settings.stats = false; configure(settings); maintain_all(); check_parameters(9876, 4321);
    settings.arcade = false; configure(settings); maintain_all(); CHECK(player.values == natural); stop();
    player.slot = &normal; settings.arcade = true; configure(settings); start(); CHECK(player.values == natural && !players[0]->arcade_applied); stop();
    player.slot = &arcade_slot_object; status_object.state = 0; configure(settings); start(); CHECK(player.values == natural);
    status_object.state = 1; maintain_all(); check_parameters(9876, 4321); CHECK(players[0]->arcade_applied); stop();
    CHECK(unsupported_calls == 0 && features[Stats].available && roots.empty());
    multiteam_checks();
    std::cout << "{\"checks\":" << checks << ",\"specialDecksAndRoster\":true,\"unsupportedArcadeDeckCalls\":" << unsupported_calls << ",\"runtimeState\":" << state_json() << "}" << '\n';
}
}
int main() { fixture::run(); }
