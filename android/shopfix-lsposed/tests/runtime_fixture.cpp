// The production runtime runs against typed managed-call doubles in an
// independent ARM64 executable. No game process or server data is touched.
#define SERAPH_SHOPFIX_VERSION "runtime-fixture"
#define SERAPH_SHOPFIX_SOURCE "synthetic-runtime-regression"
#include "../native/runtime.cpp"
#include <cstdlib>
#include <iostream>
#include <thread>

using namespace shopfix;
namespace fixture {
int checks=0,api_calls=0,original_calls=0,free_calls=0;
#define CHECK(value) do {++checks;if(!(value)){std::cerr<<"check failed at "<<__LINE__<<'\n';std::exit(1);}}while(false)
int pool_type,product_type,master_type_id,event_type,shop_type,blocker_type,wave_top_type,ranking_repository_type;
struct Object{void* type;};
struct Text{std::u16string value;};
struct Master:Object{std::int64_t id;int kind;};
struct Product:Object{Master* master;};
struct Pool:Object{std::int64_t id;};
struct Event:Object{Text label;std::int64_t close_at=123456789;};
struct WaveTop:Object{Event* wave;};
struct Shop:Object{Text label;};
enum Code{BaseUri,Fixed,PoolId,ProductMaster,MasterId,MasterKind,EventLabel,ShopLabel,BlockerGet,BlockerCheck,TopWave,RankingGet,ReleaseCloseField};
std::array<int,13> codes{};
std::int64_t fixed=0;bool blocking=false,reentrant_shutdown=false;
Text base{u"https://source.example/api/"};
Object blocker{&blocker_type};Pool pool{{&pool_type},11};Master master{{&master_type_id},21,1};Product product{{&product_type},&master};
Event event{{&event_type},{u"Event1"}};Shop shop{{&shop_type},{u"Shop1"}};
Event wave{{&event_type},{u"WaveBattle0008"}},ranking{{&event_type},{u"WaveBattle0008"}};
WaveTop wave_top{{&wave_top_type},&wave};Object ranking_repository{&ranking_repository_type};
Text lookup_label;void* ranking_lookup=&ranking;void* ranking_native=nullptr;int ranking_get_calls=0;
std::map<GcHandle,void*> handles;GcHandle next_handle=0;
thread_local std::int64_t boxed=0;
Code code(void* info){return static_cast<Code>(*static_cast<int*>(info));}
Method method(Code id,void* owner,bool is_static=false){return {&codes[id],nullptr,owner,is_static,"fixture",false};}
Field field(Code id,void* owner,bool is_static=false){return {&codes[id],owner,is_static,"fixture"};}
void* box(std::int64_t value){boxed=value;return &boxed;}
void* managed_call(void* info,void* object,void**,void** exception){++api_calls;*exception=nullptr;
    switch(code(info)){
        case PoolId:return box(static_cast<Pool*>(object)->id);
        case EventLabel:return &static_cast<Event*>(object)->label;
        case ShopLabel:return &static_cast<Shop*>(object)->label;
        case BlockerGet:return &blocker;
        case BlockerCheck:return box(blocking);
        case RankingGet:++ranking_get_calls;return ranking_lookup;
        default:std::abort();
    }
}
void get_field(void* object,void* info,void* output){++api_calls;
    switch(code(info)){
        case ProductMaster:{auto* value=static_cast<Product*>(object)->master;std::memcpy(output,&value,sizeof(value));return;}
        case MasterId:{auto value=static_cast<Master*>(object)->id;std::memcpy(output,&value,sizeof(value));return;}
        case MasterKind:{auto value=static_cast<Master*>(object)->kind;std::memcpy(output,&value,sizeof(value));return;}
        case TopWave:{auto* value=static_cast<WaveTop*>(object)->wave;std::memcpy(output,&value,sizeof(value));return;}
        case ReleaseCloseField:{auto value=static_cast<Event*>(object)->close_at;std::memcpy(output,&value,sizeof(value));return;}
        default:std::abort();
    }
}
bool bool_original(void*,void*){++original_calls;if(reentrant_shutdown)on_shutdown();return false;}
bool bool_true(void*,void*){++original_calls;return true;}
bool static_bool_original(void*){++original_calls;return false;}
void* ranking_original(void*,void*,void*){++original_calls;return ranking_native;}
std::int64_t time_original(void*,void*){++original_calls;return 123456789;}
struct Save{void* deltas;void* trigger;std::int64_t time;int threshold;std::uint16_t* id0;std::uint16_t* id1;void* info;}saved{};
void save_original(void*,void* deltas,void* trigger,std::int64_t time,int threshold,std::uint16_t* id0,std::uint16_t* id1,void* info){++original_calls;saved={deltas,trigger,time,threshold,id0,id1,info};}
void install(){
    for(std::size_t i=0;i<codes.size();++i)codes[i]=static_cast<int>(i);
    api.object_class=[](void* object){++api_calls;return static_cast<Object*>(object)->type;};
    api.assignable=[](void* a,void* b){return a==b;};api.invoke=managed_call;api.object_unbox=[](void* value){return value;};api.field_get=get_field;
    api.field_static_get=[](void* info,void* output){++api_calls;if(code(info)==BaseUri){void* value=&base;std::memcpy(output,&value,sizeof(value));}else if(code(info)==Fixed)std::memcpy(output,&fixed,sizeof(fixed));else std::abort();};
    api.string_length=[](void* value){++api_calls;return static_cast<std::int32_t>(static_cast<Text*>(value)->value.size());};
    api.string_chars=[](void* value)->const char16_t*{return static_cast<Text*>(value)->value.data();};
    api.field_set=[](void* object,void* info,void* value){if(code(info)!=ReleaseCloseField)std::abort();std::memcpy(&static_cast<Event*>(object)->close_at,value,sizeof(std::int64_t));};
    api.gc_new=[](void* object,bool){handles[++next_handle]=object;return next_handle;};
    api.gc_target=[](GcHandle handle)->void*{auto item=handles.find(handle);return item==handles.end()?nullptr:item->second;};
    api.gc_free=[](GcHandle handle){++free_calls;handles.erase(handle);};
    string_new=[](const char* value)->void*{lookup_label.value.assign(value,value+std::strlen(value));return &lookup_label;};
    base_uri=field(BaseUri,nullptr,true);fixed_time=field(Fixed,nullptr,true);
    product_master=field(ProductMaster,&product_type);master_id=field(MasterId,&master_type_id);master_type=field(MasterKind,&master_type_id);
    blocker_get=method(BlockerGet,&shop_type);blocker_check=method(BlockerCheck,&blocker_type);
    observed_base="https://source.example/api/";observed_origin="http://127.0.0.1:18443";
    for(auto& available:group_available)available=true;
    lifetime.open();
}
void publish(Group group,Snapshot value){value.group=group;value.origin="http://127.0.0.1:18443";value.received_ms=ticks();value.server_ms=1700000000000;value.real_ms=1700000000000;value.index_pool_releases();std::atomic_store(&snapshots[group],std::make_shared<const Snapshot>(std::move(value)));}
void configure(Settings value){std::atomic_store(&settings,std::make_shared<const Settings>(std::move(value)));}
void run(){
    install();auto permit=lifetime.acquire();CHECK(permit);Settings config;configure(config);
    Snapshot p;p.pools[11]={{Open,0,0,true,0,""},true,"release.Pool1"};publish(Pools,p);
    auto& b=bindings[0];b.group=Pools;b.action=PoolOpened;b.identity=method(PoolId,&pool_type);b.slot.backup=reinterpret_cast<void*>(bool_original);
    CHECK(bool0<0>(&pool,nullptr));CHECK(original_calls==1);CHECK(changes[Pools].load()==1);
    // An automatic pool keeps the game's live open and close timestamps.
    // Exercise the mode directly so a mismatched legacy automatic flag cannot
    // reintroduce the thirty-day fallback.
    p.pools[11].window={Automatic,0,0,true,0,""};p.pools[11].automatic=false;publish(Pools,p);
    b.action=PoolCloseAt;b.slot.backup=reinterpret_cast<void*>(time_original);
    CHECK(long0<0>(&pool,nullptr)==123456789);
    b.action=PoolOpenAt;CHECK(long0<0>(&pool,nullptr)==123456789);
    Event pool_release{{&event_type},{u"release.Pool1"}};
    b.group=Events;b.action=ReleaseCloseAt;b.identity=method(EventLabel,&event_type);
    CHECK(long0<0>(&pool_release,nullptr)==123456789);
    b.action=ReleaseOpenAt;CHECK(long0<0>(&pool_release,nullptr)==123456789);
    b.action=ReleaseGet;b.close_at_field=field(ReleaseCloseField,&event_type);
    CHECK(pointer_result(b,&ranking_repository,&pool_release,&pool_release.label)==&pool_release);
    CHECK(pool_release.close_at==123456789);
    p.pools[11].window={Open,0,0,true,0,""};p.pools[11].automatic=true;publish(Pools,p);
    b.group=Pools;b.action=PoolOpened;b.identity=method(PoolId,&pool_type);b.slot.backup=reinterpret_cast<void*>(bool_original);
    {std::lock_guard<std::recursive_mutex> lock(game_mutex);int calls=api_calls;bool result=true;std::thread other([&]{result=bool0<0>(&pool,nullptr);});other.join();CHECK(!result&&api_calls==calls);}
    pool.id=99;CHECK(!bool0<0>(&pool,nullptr));pool.id=11;
    config.enabled=false;configure(config);int before=api_calls;CHECK(!bool0<0>(&pool,nullptr));CHECK(api_calls==before);config.enabled=true;configure(config);
    base.value=u"https://another.example/api/";CHECK(!bool0<0>(&pool,nullptr));base.value=u"https://source.example/api/";
    observed_origin="https://official.example:443";CHECK(!bool0<0>(&pool,nullptr));observed_origin="http://127.0.0.1:18443";
    p.pools[11].window.mode=Closed;publish(Pools,p);CHECK(!bool0<0>(&pool,nullptr));p.pools[11].window.mode=Open;publish(Pools,p);
    {Bypass bypass;before=api_calls;auto calls=hits[Pools].load();CHECK(!bool0<0>(&pool,nullptr));CHECK(api_calls==before);CHECK(hits[Pools].load()==calls);}
    config.groups[Pools]=false;configure(config);CHECK(!bool0<0>(&pool,nullptr));config.groups[Pools]=true;configure(config);
    Snapshot pack;pack.packs[21]={true,false,0,0};publish(Packs,pack);
    b.group=Packs;b.action=PackValid;CHECK(bool0<0>(&product,nullptr));master.kind=2;CHECK(!bool0<0>(&product,nullptr));master.kind=1;
    pack.packs[21].sold_out=true;publish(Packs,pack);CHECK(!bool0<0>(&product,nullptr));pack.packs[21].sold_out=false;pack.packs[21].close=1699999999;publish(Packs,pack);CHECK(!bool0<0>(&product,nullptr));
    Snapshot events;events.events["Event1"]={Open,0,0,false,0,"side"};events.event_releases["release.Event1"]="Event1";publish(Events,events);
    b.group=Events;b.action=EventOpened;b.identity=method(EventLabel,&event_type);CHECK(bool0<0>(&event,nullptr));
    // Reproduce an expired native season whose custom window permits challenge.
    events.events["WaveBattle0008"]={Window,1699999900,1700000100,false,0,"wave"};
    events.event_releases["release.waveBattle_08"]="WaveBattle0008";publish(Events,events);
    b.kind="wave";CHECK(bool0<0>(&ranking,nullptr));CHECK(!bool0<0>(&event,nullptr));
    b.action=EventCanChallenge;b.slot.backup=reinterpret_cast<void*>(bool_original);CHECK(bool0<0>(&ranking,nullptr));
    b.action=WaveIsOpen;b.slot.backup=reinterpret_cast<void*>(static_bool_original);CHECK(static_bool0<0>(nullptr));
    events.events["WaveBattle0008"].mode=Closed;publish(Events,events);CHECK(!static_bool0<0>(nullptr));
    events.events["WaveBattle0008"]={Window,1699999900,1700000100,false,0,"wave"};publish(Events,events);
    b.action=EventOpened;b.slot.backup=reinterpret_cast<void*>(bool_original);
    b.kind="side";CHECK(bool0<0>(&ranking,nullptr));b.kind="wave";
    b.action=EventResult;b.slot.backup=reinterpret_cast<void*>(bool_true);CHECK(!bool0<0>(&ranking,nullptr));
    b.action=EventRanking;CHECK(bool0<0>(&ranking,nullptr));
    b.action=WaveCollection;CHECK(!bool0<0>(&ranking,nullptr));
    // The current client's IsPlayablePeriod uses this phase combination;
    // collection=true produces the statistics screen instead of a challenge.
    auto native_wave_playable=[&] {
        b.slot.backup=reinterpret_cast<void*>(bool_true);
        b.action=EventRanking;const bool ranking_active=bool0<0>(&ranking,nullptr);
        b.action=WaveCollection;const bool collecting=bool0<0>(&ranking,nullptr);
        b.action=EventResult;const bool result_active=bool0<0>(&ranking,nullptr);
        return ranking_active&&!collecting&&!result_active;
    };
    CHECK(native_wave_playable());
    b.action=WaveCollection;
    ranking.label.value=u"WaveBattle0007";CHECK(bool0<0>(&ranking,nullptr));ranking.label.value=wave.label.value;
    config.groups[Events]=false;configure(config);CHECK(bool0<0>(&ranking,nullptr));config.groups[Events]=true;configure(config);
    base.value=u"https://another.example/api/";CHECK(bool0<0>(&ranking,nullptr));base.value=u"https://source.example/api/";
    b.action=EventOpened;b.slot.backup=reinterpret_cast<void*>(bool_original);b.object_field=field(TopWave,&wave_top_type);
    CHECK(bool0<0>(&wave_top,nullptr));wave_top.wave=nullptr;CHECK(!bool0<0>(&wave_top,nullptr));wave_top.wave=&wave;
    b.identity=method(EventLabel,&event_type);b.identity_field={};b.object_field=field(TopWave,&wave_top_type);b.slot.backup=reinterpret_cast<void*>(bool_true);
    events.events["WaveBattle0008"].open=1700000200;events.events["WaveBattle0008"].close=1700000300;publish(Events,events);
    CHECK(!bool0<0>(&wave_top,nullptr));
    events.events["WaveBattle0008"]={Window,1699999900,1700000100,false,0,"wave"};publish(Events,events);b.object_field={};b.slot.backup=reinterpret_cast<void*>(bool_original);
    b.action=WaveRanking;b.repository_get=method(RankingGet,&ranking_repository_type);b.slot.backup=reinterpret_cast<void*>(ranking_original);
    CHECK(pointer_pointer<0>(&ranking_repository,&wave.label,nullptr)==&ranking);CHECK(lookup_label.value==wave.label.value);
    CHECK(ranking_get_calls==1&&handles.empty()&&shopfix::roots.empty());
    ranking_native=&ranking;CHECK(pointer_pointer<0>(&ranking_repository,&wave.label,nullptr)==&ranking);CHECK(ranking_get_calls==1);ranking_native=nullptr;
    CHECK(pointer_pointer<0>(&ranking_repository,&event.label,nullptr)==nullptr);CHECK(ranking_get_calls==1);
    ranking.label.value=u"WaveBattle0007";CHECK(pointer_pointer<0>(&ranking_repository,&wave.label,nullptr)==nullptr);ranking.label.value=wave.label.value;
    ranking_lookup=nullptr;CHECK(pointer_pointer<0>(&ranking_repository,&wave.label,nullptr)==nullptr);ranking_lookup=&ranking;
    events.events["WaveBattle0008"].open=1700000200;events.events["WaveBattle0008"].close=1700000300;publish(Events,events);
    before=ranking_get_calls;CHECK(pointer_pointer<0>(&ranking_repository,&wave.label,nullptr)==nullptr);CHECK(ranking_get_calls==before);
    b.action=EventOpened;b.slot.backup=reinterpret_cast<void*>(bool_original);CHECK(!bool0<0>(&ranking,nullptr));
    b.action=EventResult;CHECK(!bool0<0>(&ranking,nullptr));
    b.action=EventRanking;b.slot.backup=reinterpret_cast<void*>(bool_true);CHECK(!bool0<0>(&ranking,nullptr));
    b.action=WaveCollection;CHECK(!bool0<0>(&ranking,nullptr));CHECK(!native_wave_playable());
    b.action=EventResult;b.slot.backup=reinterpret_cast<void*>(bool_original);
    events.events["WaveBattle0008"].open=1699999900;events.events["WaveBattle0008"].close=1699999999;publish(Events,events);
    CHECK(bool0<0>(&ranking,nullptr));b.action=EventOpened;CHECK(!bool0<0>(&ranking,nullptr));
    b.action=EventRanking;b.slot.backup=reinterpret_cast<void*>(bool_true);CHECK(!bool0<0>(&ranking,nullptr));
    b.action=WaveCollection;CHECK(!bool0<0>(&ranking,nullptr));CHECK(!native_wave_playable());
    b.action=EventOpened;b.slot.backup=reinterpret_cast<void*>(bool_original);
    events.events["WaveBattle0008"]={Open,0,0,false,0,"wave"};publish(Events,events);CHECK(bool0<0>(&ranking,nullptr));
    CHECK(native_wave_playable());
    Text wave_release{u"release.waveBattle_08"};Event release_event{{&event_type},wave_release};
    b.close_at_field=field(ReleaseCloseField,&event_type);
    b.action=ReleaseGet;b.identity=method(EventLabel,&event_type);
    CHECK(pointer_result(b,&ranking_repository,&release_event,&wave_release)==&release_event);
    CHECK(release_event.close_at>=1700000000+30LL*86400-1);
    Text unrelated_release{u"release.unrelated"};auto previous_close=release_event.close_at;
    CHECK(pointer_result(b,&ranking_repository,&release_event,&unrelated_release)==&release_event);
    CHECK(release_event.close_at==previous_close);
    b.action=ReleaseCloseAt;b.slot.backup=reinterpret_cast<void*>(time_original);
    auto custom_close=long0<0>(&release_event,nullptr);CHECK(std::abs(custom_close-(1700000000+30LL*86400))<=1&&release_event.close_at==custom_close);
    b.action=ReleaseOpenAt;CHECK(long0<0>(&release_event,nullptr)==0);
    events.events["WaveBattle0008"]={Window,1699999900,1700000100,false,0,"wave"};publish(Events,events);
    CHECK(long0<0>(&release_event,nullptr)==1699999900);b.action=ReleaseCloseAt;CHECK(long0<0>(&release_event,nullptr)==1700000100&&release_event.close_at==1700000100);
    events.events["WaveBattle0008"].mode=Closed;publish(Events,events);auto closed_at=long0<0>(&release_event,nullptr);CHECK(std::abs(closed_at-1699999999)<=1&&release_event.close_at==closed_at);
    previous_close=release_event.close_at;b.action=ReleaseGet;
    CHECK(pointer_result(b,&ranking_repository,&release_event,&wave_release)==&release_event);
    CHECK(release_event.close_at==previous_close);
    config.groups[Events]=false;configure(config);CHECK(long0<0>(&release_event,nullptr)==123456789);config.groups[Events]=true;configure(config);
    base.value=u"https://another.example/api/";CHECK(long0<0>(&release_event,nullptr)==123456789);base.value=u"https://source.example/api/";b.close_at_field={};
    auto stale=*std::atomic_load(&snapshots[Events]);stale.received_ms=ticks()-45001;std::atomic_store(&snapshots[Events],std::make_shared<const Snapshot>(stale));
    CHECK(long0<0>(&release_event,nullptr)==123456789);publish(Events,events);
    b.kind.clear();b.slot.backup=reinterpret_cast<void*>(bool_original);
    Snapshot exchanges;exchanges.shops["Shop1"]={Open,0,0,false,0,"regular"};publish(Exchanges,exchanges);
    b.group=Exchanges;b.action=ExchangeOpened;b.kind="regular";b.identity=method(ShopLabel,&shop_type);CHECK(bool0<0>(&shop,nullptr));
    blocking=true;CHECK(!bool0<0>(&shop,nullptr));blocking=false;
    exchanges.shops["Shop1"].mode=Closed;publish(Exchanges,exchanges);CHECK(!bool0<0>(&shop,nullptr));
    auto release=release_rule("release.Event1");CHECK(release&&release->first.active(release->second));
    before=api_calls;CHECK(!release_rule("release.default"));CHECK(!release_rule("release.unrelated"));CHECK(api_calls==before);
    release=release_rule("release.Pool1");CHECK(release&&release->first.active(release->second));
    base.value=u"https://another.example/api/";CHECK(!release_rule("release.Event1"));base.value=u"https://source.example/api/";
    exchanges.releases["release.Event1"]={Closed,0,0,false,0,""};publish(Exchanges,exchanges);
    release=release_rule("release.Event1");CHECK(release&&release->first.expired(release->second));
    config.groups[Events]=false;configure(config);release=release_rule("release.Event1");CHECK(release&&release->first.mode==Closed);config.groups[Events]=true;configure(config);
    Snapshot clock;publish(Clock,clock);auto value=*std::atomic_load(&snapshots[Clock]);value.server_ms+=60000;std::atomic_store(&snapshots[Clock],std::make_shared<const Snapshot>(value));
    b.group=Clock;b.action=CalendarUnix;b.slot.backup=reinterpret_cast<void*>(time_original);b.method.info=nullptr;
    CHECK(std::abs(long0<0>(nullptr,nullptr)-1700000060)<=1);fixed=1700000001;CHECK(long0<0>(nullptr,nullptr)==123456789);fixed=0;
    b.action=CalendarDate;auto date=static_cast<std::uint64_t>(long0<0>(nullptr,nullptr));CHECK((date&0x4000000000000000ULL)!=0);CHECK(std::abs(static_cast<std::int64_t>(((date&0x3fffffffffffffffULL)-621355968000000000ULL)/10000000ULL)-1700000060)<=1);
    b.action=SaveCreation;b.slot.backup=reinterpret_cast<void*>(save_original);int deltas=1,trigger=2;std::uint16_t id0=10,id1=20;
    save_void<0>(nullptr,&deltas,&trigger,1700000060,7,&id0,&id1,nullptr);
    CHECK(std::abs(saved.time-1700000000)<=1);CHECK(saved.deltas==&deltas&&saved.trigger==&trigger&&saved.threshold==7);CHECK(saved.id0==&id0&&saved.id1==&id1&&id0==10&&id1==20);CHECK(saved_packets.load()==1);
    const auto queued_time=saved.time;value.server_ms+=60000;value.real_ms+=60000;std::atomic_store(&snapshots[Clock],std::make_shared<const Snapshot>(value));
    CHECK(saved.time==queued_time);save_void<0>(nullptr,&deltas,&trigger,1700000120,8,&id0,&id1,nullptr);CHECK(saved.time>=queued_time+60&&saved.time<=queued_time+61);
    config.groups[Clock]=false;configure(config);save_void<0>(nullptr,&deltas,&trigger,777,8,&id0,&id1,nullptr);CHECK(saved.time==777);config.groups[Clock]=true;configure(config);
    value.received_ms=ticks()-15001;std::atomic_store(&snapshots[Clock],std::make_shared<const Snapshot>(value));save_void<0>(nullptr,&deltas,&trigger,888,8,&id0,&id1,nullptr);CHECK(saved.time==888);
    CHECK(handles.empty()&&shopfix::roots.empty());const auto previous_free_calls=free_calls;
    {Root root(&pool);CHECK(handles.size()==1&&shopfix::roots.size()==1);CHECK(root.get()==&pool);
        b.group=Pools;b.action=PoolOpened;b.identity=method(PoolId,&pool_type);b.slot.backup=reinterpret_cast<void*>(bool_original);reentrant_shutdown=true;before=api_calls;
        CHECK(!bool0<0>(&pool,nullptr));CHECK(api_calls==before);CHECK(handles.empty()&&shopfix::roots.empty());CHECK(!permit&&!lifetime.ready());
    }
    CHECK(free_calls==previous_free_calls+1);before=api_calls;CHECK(!bool0<0>(&pool,nullptr));CHECK(api_calls==before);
    std::cout<<"{\"checks\":"<<checks<<",\"syntheticManagedCalls\":true,\"gameProcessTouched\":false,\"gameplayVerified\":false}";
}
}
int main(){fixture::run();}
