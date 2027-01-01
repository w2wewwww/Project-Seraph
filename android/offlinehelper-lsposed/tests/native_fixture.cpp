#include "config_codec.h"
#include "runtime_support.h"
#include "aarch64_entry.h"
#include "client_hook_backend.h"
#include "process_maps.h"
#include "elf_symbols.h"
#include "il2cpp.h"
#include "request_origin.h"
#include "capture_queue.h"
#include "text_codec.h"
#include <chrono>
#include <fstream>
#include <future>
#include <iostream>
#include <iterator>
#include <map>
#include <sstream>
#include <thread>

using namespace helper;
static int checks = 0;
#define CHECK(condition) do { ++checks; if (!(condition)) { std::cerr << "check failed at line " << __LINE__ << ": " #condition << '\n'; std::exit(1); } } while (false)

void policy_checks() {
    CHECK(local_origin("http://127.0.0.1:18443/api") == "http://127.0.0.1:18443");
    CHECK(local_origin("HTTP://LOCALHOST/path") == "http://localhost:80");
    CHECK(local_origin("https://[::1]:00443/x") == "https://[::1]:443");
    const std::string rejected[] = {"http://localhost.evil/", "http://127.0.0.1@evil/", "http://127.0.0.1:18443@evil/", "http://127.0.0.1:0", "http://localhost:65536", "http://localhost:", "http://[::1]:", "http://[::1]evil", "http://[::1%25zone]", "http://localhost/?x=1", "http://localhost/#x", "http://localhost\\evil", "http://localhost\n", "file://localhost/", "https://127.0.0.2/", "http://localhost.:80", "http://127.1/", "http://localhost:80:81/", "http://localhost:abc/"};
    for (const auto& text : rejected) CHECK(local_origin(text).empty());
    CHECK(local_origin(std::string("http://localhost/\0suffix",24)).empty());
    Config config; config.enabled = true;
    CHECK(local_allowed(config,"http://127.0.0.1:18443/api"));
    CHECK(!local_allowed(config,"https://127.0.0.1:18443"));
    CHECK(!local_allowed(config,"http://127.0.0.1:80"));
    CHECK(!local_allowed(config,"http://localhost:18443"));
    CHECK(!local_allowed(config,"https://official.example/api"));
    config.enabled = false; CHECK(!local_allowed(config,"http://127.0.0.1:18443"));
    CHECK(ability_column(1)==0 && ability_column(0)==1 && ability_column(3)==2 && ability_column(5)==3 && ability_column(8)==4 && ability_column(6)==5 && ability_column(4)==6 && ability_column(7)==7);
    CHECK(ability_column(2)==-1 && ability_column(50)==-1);
    CHECK(arcade_parameter(101,5,1,6,true)==113);
    CHECK(arcade_parameter(101,5,999,999,false)==107);
    CHECK(arcade_parameter(200,25,5000,10,true)==385);
    CHECK(arcade_parameter(0,0,0,7,true)==7);
    CHECK(arcade_parameter(INT32_MAX,INT32_MAX,INT32_MAX,INT32_MAX,true)==INT32_MAX);
    CHECK(saturate(INT64_MAX)==INT32_MAX && saturate(INT64_MIN)==INT32_MIN);
    CHECK(scale_gauge(50,100,10000)==5000);
    CHECK(scale_gauge(0,100,10000)==0);
    CHECK(scale_gauge(-1,100,10000)==0);
    CHECK(scale_gauge(1,100,1)==1);
    CHECK(scale_gauge(17,0,10)==10);
    CHECK(scale_gauge(50,100,0)==0);
    CHECK(scale_gauge(INT64_MAX,INT64_MAX,INT64_MAX)==INT64_MAX);
    for(int current=0;current<=100;++current) {
        const auto boosted=scale_gauge(current,100,10000);
        CHECK(boosted>=0 && boosted<=10000);
        CHECK(scale_gauge(boosted,10000,100)==current);
    }
}

void config_checks() {
    Config config; config.enabled = true; config.sp = 2; config.stats = true;
    Style row; row.id=INT64_MAX; row.deck=23; row.position=5; row.enabled=true; row.values={10000000,10000000,1000000,1000000,1000000,1000000,1000000,1000000}; config.styles.push_back(row);
    CHECK(valid(config));
    Config decoded; CHECK(decode_config(encode_config(config),decoded));
    CHECK(decoded.styles[0].id==INT64_MAX && decoded.styles[0].values[0]==10000000 && decoded.sp==2);
    config.styles[0].values[0]=0; CHECK(!valid(config));
    config.styles[0].values[0]=1; config.styles.push_back(config.styles[0]); CHECK(!valid(config));
    config.styles[1].deck=22; CHECK(valid(config));
    config.styles[1].id=0; config.styles[1].enabled=true; CHECK(!valid(config));
    std::int64_t value=0;CHECK(decimal("9223372036854775807",value)&&value==INT64_MAX);
    CHECK(!decimal("9223372036854775808",value));CHECK(!decimal("01",value));CHECK(!decimal("+1",value));CHECK(!decimal("-1",value));
    Config sentinel; sentinel.power=12345;
    CHECK(!decode_config("SERAPH-OH/2\nenabled=1\n",sentinel));CHECK(sentinel.power==12345);
    CHECK(!decode_config(std::string(65537,'a'),sentinel));
    CHECK(deck_decimal("-10",value) && value == -10);
    CHECK(deck_decimal("-1",value) && value == -1);
    CHECK(!deck_decimal("-0",value) && !deck_decimal("-01",value));
    CHECK(!deck_decimal("-2147483648",value) && !deck_decimal("2147483648",value));
    config.styles.resize(1); config.styles[0].deck = -10;
    CHECK(decode_config(encode_config(config),decoded) && decoded.styles[0].deck == -10);
    config.styles.push_back(config.styles[0]); config.styles[1].deck = -11;
    CHECK(valid(config)); config.styles[1].deck = kCaptureAll; CHECK(!valid(config));
}

void text_checks() {
    CHECK(json_utf16(u"SS 茅森月歌", 7) == "\"SS \\u8305\\u68ee\\u6708\\u6b4c\"");
    CHECK(json_utf16(u"A\"B\\C\n", 6) == "\"A\\\"B\\\\C\\u000a\"");
    CHECK(json_utf16(u"\U0001f319", 2) == "\"\\ud83c\\udf19\"");
    const char16_t invalid[] = {0xd800, u'X', 0xdc00};
    CHECK(json_utf16(invalid, 3) == "\"\\ufffdX\\ufffd\"");
    CHECK(json_utf16(nullptr, 1).empty() && json_utf16(u"", 0).empty());
    CHECK(json_utf16(u"A", 513).empty());
    CHECK(deck_label(-10) == "异时层中央" && deck_label(-11) == "异时层卫星 1");
    CHECK(deck_label(-30) == "交替队伍 1" && deck_label(-38) == "连续战斗队伍 4");
}

void request_origin_checks() {
    std::string suffix;
    const std::string base = "https://api.example";
    CHECK(game_request_suffix(base, "https://api.example/api/v1/state?x=%2F&y=a", suffix));
    CHECK(suffix == "/api/v1/state?x=%2F&y=a");
    CHECK(final_game_origin(suffix, "http://127.0.0.1:18443/api/v1/state?x=%2F&y=a") == "http://127.0.0.1:18443");
    CHECK(final_game_origin(suffix, "https://api.example/api/v1/state?x=%2F&y=a").empty());
    CHECK(final_game_origin(suffix, "http://127.0.0.1:18443/api/v1/state?x=%2f&y=a").empty());
    CHECK(final_game_origin(suffix, "http://127.0.0.1:18443/other?x=%2F&y=a").empty());
    CHECK(final_game_origin(suffix, "http://127.0.0.1:18443/api/v1/state?y=a&x=%2F").empty());
    CHECK(!game_request_suffix(base, "https://assets.example/api/v1/state", suffix));
    CHECK(!game_request_suffix(base, "https://api.example.evil/api/v1/state", suffix));
    CHECK(!game_request_suffix(base, "http://api.example/api/v1/state", suffix));
    CHECK(!game_request_suffix(base, "https://api.example@evil/api/v1/state", suffix));
    CHECK(!game_request_suffix(base, "https://api.example:444/api/v1/state", suffix));
    CHECK(game_request_suffix("HTTPS://API.EXAMPLE:00443/route", "https://api.example/route/next?q=1", suffix));
    CHECK(suffix == "/route/next?q=1");
    CHECK(!game_request_suffix("https://api.example/route", "https://api.example/route-evil/next", suffix));
    CHECK(!game_request_suffix("https://api.example/route?q=1", "https://api.example/route?q=1", suffix));
    CHECK(game_request_suffix("https://api.example", "https://api.example?q=1", suffix));
    CHECK(suffix == "/?q=1");
    CHECK(final_game_origin(suffix, "http://[::1]:18443/?q=1") == "http://[::1]:18443");
    CHECK(final_game_origin(suffix, "http://127.0.0.2:18443/?q=1").empty());
    CHECK(final_game_origin(suffix, "http://localhost.evil:18443/?q=1").empty());
    CHECK(final_game_origin(suffix, "http://127.0.0.1:18443@evil/?q=1").empty());
    CHECK(final_game_origin(suffix, "http://127.0.0.1:18444/?q=1") != local_origin(Config{}.origin));
    const std::string invalid[] = {"", "ftp://api.example/x", "https://api.example:/x", "https://api.example:0/x", "https://api.example:65536/x", "https://api.example:443:444/x", "https://api.example/x#fragment", "https://api.example/x\n", "https://api.example\\x", "https://[::1%25zone]/x", "https://[::1]evil/x", "https://.api.example/x"};
    for (const auto& value : invalid) CHECK(!request_url(value));
    CHECK(!request_url(std::string(8193, 'a')));
    CHECK(!request_url(std::string("https://api.example/\0suffix", 26)));
}

static int hook_calls=0, unhook_calls=0, fail_hook=0, fail_unhook=0;
static std::vector<void*> unhook_order;
int synthetic_hook(void* address,void*,void** backup) {
    ++hook_calls; *backup=reinterpret_cast<void*>(reinterpret_cast<std::uintptr_t>(address)+0x1000);
    return hook_calls==fail_hook ? -17 : 0;
}
int synthetic_unhook(void* address) {
    ++unhook_calls; unhook_order.push_back(address); return unhook_calls==fail_unhook ? -23 : 0;
}
void reset_backend() { hook_calls=unhook_calls=fail_hook=fail_unhook=0; unhook_order.clear(); }
void transaction_checks() {
    auto pointer=[](std::uintptr_t value){return reinterpret_cast<void*>(value);};
    HookSlot one{pointer(0x100),pointer(0x10000)}, two{pointer(0x200),pointer(0x10000)}, three{pointer(0x300),pointer(0x10000)};
    std::vector<HookSlot*> group{&one,&two,&three};std::set<void*> used;std::string reason;
    reset_backend();fail_hook=3;
    CHECK(!install_hooks(group,synthetic_hook,synthetic_unhook,used,reason));
    CHECK(hook_calls==3 && unhook_calls==2 && used.empty());
    CHECK(!one.installed && !two.installed && !three.installed);
    CHECK(unhook_order==std::vector<void*>({two.address,one.address}));
    reset_backend();two.address=one.address;
    CHECK(!install_hooks(group,synthetic_hook,synthetic_unhook,used,reason));CHECK(hook_calls==0);
    two.address=pointer(0x200);used.insert(one.address);
    CHECK(!install_hooks(group,synthetic_hook,synthetic_unhook,used,reason));CHECK(hook_calls==0 && used.size()==1);
    used.clear();reset_backend();fail_hook=3;fail_unhook=1;
    CHECK(!install_hooks(group,synthetic_hook,synthetic_unhook,used,reason));
    CHECK(two.installed && !one.installed && used.count(two.address)==1 && reason.find("-23")!=std::string::npos);
    CHECK(two.backup==pointer(0x1200));
    two.installed=false;used.clear();reset_backend();
    CHECK(install_hooks(group,synthetic_hook,synthetic_unhook,used,reason));
    CHECK(hook_calls==3 && unhook_calls==0 && used.size()==3 && one.backup && two.backup && three.backup);
}

void declaration_checks() {
    Declaration actual; actual.name="GetConsumeSp";actual.result="System.Int32";actual.parameters={"Lily.IDomainSkill","System.Collections.Generic.HashSet`1<Lily.Battle.ISpecialStatus>&"};actual.exact_owner=true;
    const std::vector<std::string> parameters{"Lily.IDomainSkill","System.Collections.Generic.HashSet<Lily.Battle.ISpecialStatus>&"};
    CHECK(matches(actual,"GetConsumeSp","System.Int32",parameters));
    actual.parameters[1].pop_back();CHECK(!matches(actual,"GetConsumeSp","System.Int32",parameters));actual.parameters[1]+='&';
    actual.result="System.Int64";CHECK(!matches(actual,"GetConsumeSp","System.Int32",parameters));actual.result="System.Int32";
    actual.exact_owner=false;CHECK(!matches(actual,"GetConsumeSp","System.Int32",parameters));actual.exact_owner=true;
    actual.flags=0x400;CHECK(!matches(actual,"GetConsumeSp","System.Int32",parameters));actual.flags=0x10;
    CHECK(!matches(actual,"GetConsumeSp","System.Int32",parameters));actual.flags=0;
    actual.generic=true;CHECK(!matches(actual,"GetConsumeSp","System.Int32",parameters));actual.generic=false;
    actual.inflated=true;CHECK(!matches(actual,"GetConsumeSp","System.Int32",parameters));
    ModuleMemory memory;memory.base=0x1000;memory.segments={{0x1000,0x100,true,true},{0x2000,0x100,true,false}};
    CHECK(memory.contains(reinterpret_cast<void*>(0x1080),16,true));
    CHECK(!memory.contains(reinterpret_cast<void*>(0x10f8),16,true));
    CHECK(!memory.contains(reinterpret_cast<void*>(0x2000),16,true));
    CHECK(memory.contains(reinterpret_cast<void*>(0x2000),16,false));
    CHECK(!memory.contains(reinterpret_cast<void*>(UINTPTR_MAX-1),16,true));
    memory.segments.push_back({0x1000,0x100,true,true});CHECK(!memory.contains(reinterpret_cast<void*>(0x1080),16,true));
}

static GcHandle next_gc_handle = 0, observed_gc_handle = 0;
static void* gc_object = nullptr;
static std::vector<GcHandle> gc_freed;
static bool gc_bad_target = false;
GcHandle mock_gc_new(void* object, bool pinned) {
    if (pinned) std::abort();
    gc_object = object; return next_gc_handle;
}
void* mock_gc_target(GcHandle handle) {
    observed_gc_handle = handle;
    return handle == next_gc_handle && !gc_bad_target ? gc_object : nullptr;
}
void mock_gc_free(GcHandle handle) { gc_freed.push_back(handle); }
void gc_handle_checks() {
    Api bindings; bindings.gc_new = mock_gc_new; bindings.gc_target = mock_gc_target; bindings.gc_free = mock_gc_free;
    GcHandleRef root; int object = 1;
    CHECK(root.empty() && root.get(bindings) == nullptr);
    next_gc_handle = UINT64_C(0xb4000079c5b02000); gc_freed.clear();
    root.reset(bindings, &object);
    CHECK(!root.empty() && root.get(bindings) == &object);
    CHECK(observed_gc_handle == next_gc_handle && observed_gc_handle > UINT32_MAX);
    root.clear(bindings);
    CHECK(root.empty() && gc_freed == std::vector<GcHandle>{next_gc_handle});
    root.clear(bindings); CHECK(gc_freed.size() == 1);
    next_gc_handle = 123; root.reset(bindings, &object);
    CHECK(root.get(bindings) == &object && observed_gc_handle == 123);
    root.reset(bindings, nullptr);
    CHECK(root.empty() && gc_freed.back() == 123);
    next_gc_handle = 0;
    bool refused_zero = false;
    try { root.reset(bindings, &object); } catch (const std::runtime_error&) { refused_zero = true; }
    CHECK(refused_zero && root.empty() && gc_freed.size() == 2);
    next_gc_handle = UINT64_C(0x00000079c5b02000); gc_bad_target = true;
    bool refused_target = false;
    try { root.reset(bindings, &object); } catch (const std::runtime_error&) { refused_target = true; }
    CHECK(refused_target && root.empty() && gc_freed.back() == next_gc_handle);
    gc_bad_target = false;
}

void lifetime_checks() {
    VmLifetime gate;
    CHECK(!gate.acquire());CHECK(!gate.usable_here());
    gate.open();
    {
        auto outer=gate.acquire();CHECK(outer && gate.active()==1 && gate.usable_here());
        { auto inner=gate.acquire();CHECK(inner && gate.active()==1);gate.close_and_drain();CHECK(!outer && !inner && !gate.usable_here());CHECK(!gate.acquire()); }
        CHECK(gate.active()==1);
        gate.open();CHECK(!outer && !gate.usable_here());CHECK(!gate.acquire());
    }
    CHECK(gate.active()==0);
    {auto reopened=gate.acquire();CHECK(reopened && gate.usable_here());}
    VmLifetime concurrent;concurrent.open();
    std::promise<void> entered, release;
    auto released=release.get_future();
    std::thread worker([&]{auto permit=concurrent.acquire();if(!permit)std::abort();entered.set_value();released.wait();});
    entered.get_future().wait();CHECK(concurrent.active()==1);
    std::atomic<bool> drained{false};
    std::thread shutdown([&]{concurrent.close_and_drain();drained=true;});
    const auto deadline=std::chrono::steady_clock::now()+std::chrono::seconds(2);
    while(concurrent.ready() && std::chrono::steady_clock::now()<deadline)std::this_thread::yield();
    CHECK(!concurrent.ready() && !drained.load());CHECK(!concurrent.acquire());
    release.set_value();worker.join();shutdown.join();CHECK(drained && concurrent.active()==0);
}

template<class Function> bool refused(Function operation) {
    try { operation(); } catch (const std::runtime_error&) { return true; }
    return false;
}
void entry_checks() {
    std::map<std::uintptr_t,std::uint32_t> words;
    auto read=[&](std::uintptr_t address,void* output,std::size_t size){
        if(size!=4 && size!=8)return false;
        for(std::size_t offset=0;offset<size;offset+=4)if(!words.count(address+offset))return false;
        for(std::size_t offset=0;offset<size;offset+=4)std::memcpy(static_cast<char*>(output)+offset,&words.at(address+offset),4);
        return true;
    };
    auto known=[](std::uintptr_t address){return address>=0x1000 && address<0x2000;};
    words={{0x1000,0x14000004},{0x1010,0xd65f03c0}};
    CHECK(arm64_callable(0x1000,read,known)==0x1010);
    words={{0x1010,0x17fffffc},{0x1000,0xd65f03c0}};
    CHECK(arm64_callable(0x1010,read,known)==0x1000);
    words={{0x1000,0xd503245f},{0x1004,0xd503201f},{0x1008,0x14000002},{0x1010,0xd65f03c0}};
    CHECK(arm64_callable(0x1000,read,known)==0x1010);
    words={{0x1000,0x58000051},{0x1004,0xd61f0220},{0x1008,0x1100},{0x100c,0},{0x1100,0xd65f03c0}};
    CHECK(arm64_callable(0x1000,read,known)==0x1100);
    words[0x1000]=0x58000050;words[0x1004]=0xd61f0200;
    CHECK(arm64_callable(0x1000,read,known)==0x1100);
    words[0x1004]=0xd61f0220;
    CHECK(arm64_callable(0x1000,read,known)==0x1000);
    words[0x1000]=0x5800004f;words[0x1004]=0xd61f01e0;
    CHECK(arm64_callable(0x1000,read,known)==0x1000);
    words={{0x1000,0x94000004}};
    CHECK(arm64_callable(0x1000,read,known)==0x1000);
    words={{0x1000,0xd2800000},{0x1004,0x14000003},{0x1010,0xd65f03c0}};
    CHECK(arm64_callable(0x1000,read,known)==0x1000);
    CHECK(refused([&]{arm64_callable(0,read,known);}));
    CHECK(refused([&]{arm64_callable(0x1001,read,known);}));
    CHECK(refused([&]{arm64_callable(0x2000,read,known);}));
    words={{0x2000,0xd65f03c0}};
    CHECK(refused([&]{arm64_callable(0x2000,read,known);}));
    words={{0x1000,0x14000000}};
    CHECK(refused([&]{arm64_callable(0x1000,read,known);}));
    words={{0x1000,0x14000004},{0x1010,0x17fffffc}};
    CHECK(refused([&]{arm64_callable(0x1000,read,known);}));
    words={{0x1000,0xd503201f}};
    CHECK(refused([&]{arm64_callable(0x1000,read,known);}));
    words={{0x1000,0x58000051},{0x1004,0xd61f0220},{0x1008,0x1100}};
    CHECK(refused([&]{arm64_callable(0x1000,read,known);}));
    words[0x100c]=0;words[0x1008]=0x1101;
    CHECK(refused([&]{arm64_callable(0x1000,read,known);}));
    words.clear();
    for(std::uintptr_t address=0x1000;address<0x1040;address+=4)words[address]=0x14000001;
    words[0x1040]=0xd65f03c0;
    CHECK(refused([&]{arm64_callable(0x1000,read,known);}));
    CHECK(arm64_offset(16,-16)==0 && arm64_offset(UINTPTR_MAX-4,4)==UINTPTR_MAX);
    CHECK(refused([]{arm64_offset(0,-1);}));
    CHECK(refused([]{arm64_offset(UINTPTR_MAX,1);}));
    CHECK(refused([]{arm64_offset(0,INT64_MIN);}));
}
void mapping_checks() {
    std::istringstream source("1000-1100 r-xp 0000 00:00 0 /data/lib.so\n1100-1200 r-xp 0100 00:00 0 /data/lib.so\n2000-2100 r--p 0000 00:00 0 /data/lib.so\n3000-3100 --xp 0000 00:00 0\n");
    ProcessMaps maps(source);
    CHECK(maps.contains(0x1000,4) && maps.contains(0x10fc,4));
    CHECK(!maps.contains(0x10fc,8) && !maps.contains(0xffc,8));
    CHECK(!maps.contains(0x1200,4) && !maps.contains(0x2000,4));
    CHECK(maps.contains(0x2000,4,false) && !maps.contains(0x3000,4));
    CHECK(!maps.contains(UINTPTR_MAX-1,4) && !maps.contains(0x1000,0));
    const std::string invalid[]={"","1000-1000 r-xp\n","1000-1100 r-xp\n1080-1200 r-xp\n","1000-1100 rxp\n","1000-1100 q-xp\n","1g00-1100 r-xp\n","10000000000000000-20000000000000000 r-xp\n","1000-1100\n"};
    for(const auto& value:invalid)CHECK(refused([&]{std::istringstream stream(value);ProcessMaps rejected(stream);}));
    alignas(16) std::uint32_t words[]={0x58000051,0xd61f0220,0x1100,0};
    const auto begin=reinterpret_cast<std::uintptr_t>(words);
    std::ostringstream line;line<<std::hex<<begin<<'-'<<begin+sizeof(words)<<" r-xp 0 00:00 0\n";
    std::istringstream real(line.str());ProcessMaps readable(real);std::uint64_t result=0;
    CHECK(readable.read(begin+8,&result,8) && result==0x1100);
    CHECK(!readable.read(begin+12,&result,8) && !readable.read(begin,nullptr,4));
}

static int client_calls=0, client_remove_calls=0, client_failure=0, client_remove_failure=0;
void* client_synthetic_hook(void* address,void*,void** original,std::uint32_t flags,...) {
    ++client_calls;CHECK(flags==2);
    if(client_failure)return nullptr;
    __atomic_store_n(original,reinterpret_cast<void*>(reinterpret_cast<std::uintptr_t>(address)+0x1000),__ATOMIC_RELEASE);
    return reinterpret_cast<void*>(reinterpret_cast<std::uintptr_t>(address)+0x2000);
}
int client_synthetic_remove(void*) { ++client_remove_calls;return client_remove_failure; }
int client_synthetic_error() {return client_failure;}
int client_synthetic_init() {return 0;}
bool client_synthetic_disabled() {return false;}
const char* client_synthetic_version() {return "fixture";}
void client_backend_checks() {
    auto pointer=[](std::uintptr_t value){return reinterpret_cast<void*>(value);};
    ClientHookApi api;ClientHookRegistry registry;void* original=nullptr;
    CHECK(!registry.configure(api));
    CHECK(registry.install(pointer(0x100),pointer(0x800),&original)!=0 && client_calls==0);
    api={client_synthetic_hook,client_synthetic_remove,client_synthetic_error,client_synthetic_init,client_synthetic_disabled,client_synthetic_version};
    ClientHookApi optional=api;optional.init_error=nullptr;ClientHookRegistry optional_registry;
    CHECK(optional.complete() && optional_registry.configure(optional));
    CHECK(registry.configure(api));
    CHECK(registry.install(nullptr,pointer(0x800),&original)!=0 && registry.size()==0);
    CHECK(registry.install(pointer(0x100),pointer(0x800),&original)==0 && original==pointer(0x1100) && registry.size()==1);
    CHECK(!registry.configure(api));
    CHECK(registry.install(pointer(0x100),pointer(0x800),&original)!=0 && client_calls==1 && registry.size()==1);
    client_remove_failure=29;
    CHECK(registry.remove(pointer(0x100))==29 && registry.size()==1);
    client_remove_failure=0;
    CHECK(registry.remove(pointer(0x100))==0 && registry.size()==0);
    CHECK(registry.remove(pointer(0x100))!=0 && client_remove_calls==2);
    client_failure=17;
    CHECK(registry.install(pointer(0x200),pointer(0x800),&original)==17 && registry.size()==0);
    client_failure=0;
    CHECK(registry.install(pointer(0x200),pointer(0x800),&original)==0 && registry.size()==1);
    CHECK(registry.remove(pointer(0x200))==0 && registry.size()==0);
    std::atomic<int> successes{0};std::vector<std::thread> workers;
    for(int index=0;index<8;++index)workers.emplace_back([&]{void* backup=nullptr;if(!registry.install(pointer(0x300),pointer(0x800),&backup))++successes;});
    for(auto& worker:workers)worker.join();
    CHECK(successes==1 && registry.size()==1 && client_calls==4);
    CHECK(registry.remove(pointer(0x300))==0 && registry.size()==0);
}

void elf_checks() {
    std::vector<unsigned char> bytes(0x2000);
    auto bounds=[](std::uintptr_t address,std::size_t size,bool executable){
        return size && address>=0x1000 && size<=0x3000-address && address<=0x3000 &&
            (!executable || (address>=0x2000 && address+size<=0x2100));
    };
    auto read=[&](std::uintptr_t address,void* output,std::size_t size){
        if(!bounds(address,size,false))return false;std::memcpy(output,bytes.data()+address-0x1000,size);return true;
    };
    auto put=[&](std::uintptr_t address,const auto& value){std::memcpy(bytes.data()+address-0x1000,&value,sizeof(value));};
    const std::array<ElfDynamic,6> dynamic={{{6,0x400},{5,0x1600},{10,8},{11,24},{4,0x700},{0,0}}};
    std::memcpy(bytes.data()+0x100,dynamic.data(),sizeof(dynamic));
    const char strings[]="\0target";std::memcpy(bytes.data()+0x600,strings,sizeof(strings));
    ElfSymbol symbol{1,0x12,0,1,0x1000,4};put(0x1418,symbol);
    put(0x1700,std::uint32_t{1});put(0x1704,std::uint32_t{2});
    auto table=[&]{return ElfSymbols(0x1000,0x1100,sizeof(dynamic),read,bounds);};
    CHECK(table().function("target")==0x2000 && table().function("missing")==0);
    CHECK(refused([&]{table().function(nullptr);}));
    symbol.info=0x22;put(0x1418,symbol);CHECK(table().function("target")==0x2000);
    symbol.info=0x12;symbol.other=2;put(0x1418,symbol);CHECK(table().function("target")==0);
    symbol.other=0;symbol.section=0xfff1;put(0x1418,symbol);CHECK(table().function("target")==0);
    symbol.section=1;symbol.info=0x11;put(0x1418,symbol);CHECK(table().function("target")==0);
    symbol.info=0x12;symbol.value=0x1001;put(0x1418,symbol);CHECK(refused([&]{table().function("target");}));
    symbol.value=0x800;put(0x1418,symbol);CHECK(refused([&]{table().function("target");}));
    symbol.value=UINT64_MAX;put(0x1418,symbol);CHECK(refused([&]{table().function("target");}));
    symbol.value=0x1000;put(0x1418,symbol);put(0x1430,symbol);put(0x1704,std::uint32_t{3});
    CHECK(refused([&]{table().function("target");}));
    put(0x1704,std::uint32_t{2000001});CHECK(refused([&]{table();}));
    put(0x1704,std::uint32_t{0});CHECK(refused([&]{table();}));
    put(0x1704,std::uint32_t{2});
    CHECK(refused([&]{ElfSymbols(0x1000,0x1100,sizeof(dynamic)-1,read,bounds);}));
    CHECK(refused([&]{ElfSymbols(0x1000,0x1100,sizeof(dynamic)-sizeof(ElfDynamic),read,bounds);}));
    put(0x1130,ElfDynamic{11,23});CHECK(refused([&]{table();}));put(0x1130,dynamic[3]);
    put(0x1100,ElfDynamic{6,0x5000});CHECK(refused([&]{table();}));put(0x1100,dynamic[0]);
    put(0x1150,ElfDynamic{6,0x400});CHECK(refused([&]{table();}));put(0x1150,dynamic[5]);
    put(0x1120,ElfDynamic{10,0x2001});CHECK(refused([&]{table();}));put(0x1120,dynamic[2]);
    put(0x1140,ElfDynamic{0x6ffffef5,0x700});
    put(0x1700,std::uint32_t{1});put(0x1704,std::uint32_t{1});put(0x1708,std::uint32_t{1});put(0x170c,std::uint32_t{0});
    put(0x1718,std::uint32_t{1});put(0x171c,std::uint32_t{1});
    CHECK(table().function("target")==0x2000);
    put(0x1718,std::uint32_t{0});CHECK(table().function("target")==0);
    put(0x1718,std::uint32_t{1});put(0x1704,std::uint32_t{2});CHECK(refused([&]{table();}));
    put(0x1704,std::uint32_t{1});put(0x1708,std::uint32_t{0});CHECK(refused([&]{table();}));
    put(0x1708,std::uint32_t{1});put(0x171c,std::uint32_t{0});CHECK(refused([&]{table();}));
    put(0x171c,std::uint32_t{1});put(0x1700,std::uint32_t{2000001});CHECK(refused([&]{table();}));
}

void capture_queue_checks() {
    CaptureQueue queue;
    CHECK(!queue.pending && queue.sequence == 0);
    CHECK(!queue.request(kCaptureAll, {0, 0}) && !queue.request(kCaptureAll, {kCaptureAll}) && queue.sequence == 0);
    CHECK(queue.request(5) && queue.pending && queue.next == 5 && queue.target == 5);
    const auto old = queue.sequence;
    CHECK(!queue.finish(old, 4, true) && queue.pending && queue.scanned == 0);
    CHECK(queue.request(0) && queue.sequence != old);
    CHECK(!queue.finish(old, 5, true) && queue.populated.empty());
    CHECK(queue.finish(queue.sequence, 0, false) && !queue.pending && queue.empty == std::vector<int>{0});
    CHECK(!queue.finish(queue.sequence, 0, true) && queue.populated.empty());
    CHECK(queue.request(kCaptureAll) && queue.next == 0 && queue.empty.empty());
    const auto all = queue.sequence;
    for (int deck = 0; deck < 24; ++deck) {
        CHECK(queue.matches(all, deck));
        CHECK(queue.finish(all, deck, deck == 0, deck == 5 ? "invalid member" : ""));
    }
    CHECK(!queue.pending && queue.scanned == 24 && queue.next == kCaptureAll);
    CHECK(queue.populated == std::vector<int>{0} && queue.failed == std::vector<int>{5} && queue.empty.size() == 22);
    CHECK(queue.error == "invalid member");
    CHECK(queue.request(23) && queue.failed.empty() && queue.populated.empty() && queue.error.empty());
    CHECK(queue.finish(queue.sequence, 23, true) && !queue.pending && queue.populated == std::vector<int>{23});
    CHECK(queue.request(-1) && queue.next == -1 && queue.target == -1);
    CHECK(queue.finish(queue.sequence, -1, true) && !queue.pending);
    CHECK(queue.request(kCaptureAll, {0, -10, -11}) && queue.next == 0);
    CHECK(queue.finish(queue.sequence, 0, true) && queue.next == -10);
    CHECK(queue.finish(queue.sequence, -10, true) && queue.next == -11);
    CHECK(queue.finish(queue.sequence, -11, true) && !queue.pending && queue.scanned == 3);
    CHECK(queue.populated == std::vector<int>({0, -10, -11}));
}

int main(int argc,char** argv) {
    if(argc>1){for(int index=1;index<argc;++index){std::ifstream file(argv[index],std::ios::binary);std::string text((std::istreambuf_iterator<char>(file)),std::istreambuf_iterator<char>());Config model;std::cout<<(decode_config(text,model)?"ACCEPT":"REJECT")<<'\n';}return 0;}
    policy_checks();config_checks();text_checks();request_origin_checks();transaction_checks();declaration_checks();gc_handle_checks();lifetime_checks();entry_checks();mapping_checks();client_backend_checks();elf_checks();capture_queue_checks();
    std::cout<<"native checks: "<<checks<<" passed (synthetic, no device)\n";
}
