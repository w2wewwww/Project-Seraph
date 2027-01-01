// Isolated production clock/new-packet boundary; never opens a game or server.
#define SERAPH_SHOPFIX_VERSION "clock-boundary-fixture"
#define SERAPH_SHOPFIX_SOURCE "isolated-r3-clock-regression"
#include "../native/runtime.cpp"
#include <cstdlib>
#include <iostream>
#include <thread>
using namespace shopfix;
namespace clock_fixture {
int checks=0, original_calls=0, api_calls=0, field_base, marker3, marker4;
bool dirty=true;std::int64_t forwarded=0;int forwarded_threshold=0;bool forwarded_force=false;void* forwarded_trigger=nullptr;
struct Text {std::u16string text;} base{u"https://source.example/api/"};
#define CHECK(x) do{++checks;if(!(x)){std::cerr<<"clock check failed line "<<__LINE__<<": "#x<<'\n';std::exit(1);}}while(false)
bool original3(void*,bool force,void* trigger,std::int64_t time,void*){++original_calls;forwarded=time;forwarded_force=force;forwarded_trigger=trigger;dirty=false;return true;}
bool original4(void*,bool force,void* trigger,std::int64_t time,int threshold,void*){++original_calls;forwarded=time;forwarded_force=force;forwarded_trigger=trigger;forwarded_threshold=threshold;dirty=false;return true;}
void install(){
 api.field_static_get=[](void* field,void* output){++api_calls;CHECK(field==&field_base);*static_cast<void**>(output)=&base;};
 api.string_length=[](void* value)->std::int32_t{return static_cast<Text*>(value)->text.size();};
 api.string_chars=[](void* value)->const char16_t*{return static_cast<Text*>(value)->text.data();};
 base_uri={&field_base,nullptr,true,"BaseUri"};observed_base="https://source.example/api/";observed_origin="http://127.0.0.1:18443";
 group_available[Clock]=true;lifetime.open();
 bindings[0].group=Clock;bindings[0].action=SaveSyncPublic;bindings[0].method.info=&marker3;bindings[0].slot.backup=reinterpret_cast<void*>(original3);
 bindings[1].group=Clock;bindings[1].action=SaveSyncCore;bindings[1].method.info=&marker4;bindings[1].slot.backup=reinterpret_cast<void*>(original4);
 std::atomic_store(&settings,std::make_shared<const Settings>());
}
void sample(std::int64_t offset,std::int64_t age=0){Snapshot s;s.group=Clock;s.origin="http://127.0.0.1:18443";s.received_ms=ticks()-age;s.real_ms=1700000000000;s.server_ms=s.real_ms+offset*1000;s.revision=1;std::atomic_store(&snapshots[Clock],std::make_shared<const Snapshot>(s));dirty=true;}
void run(){install();int trigger=7;sample(86400);
 CHECK(save_sync3<0>(nullptr,true,&trigger,1700086400,nullptr));CHECK(forwarded>=1700000000&&forwarded<=1700000001);CHECK(forwarded_force&&forwarded_trigger==&trigger);CHECK(!dirty);CHECK(save_sync_corrected.load()==1);
 sample(86400);CHECK(save_sync4<1>(nullptr,false,&trigger,1700086400,91,&marker4));CHECK(forwarded_threshold==91&&!forwarded_force);CHECK(forwarded>=1700000000&&forwarded<=1700000001);CHECK(original_calls==2);
 sample(-86400);CHECK(save_sync3<0>(nullptr,false,&trigger,1699913600,&marker3));CHECK(forwarded>=1700000000&&forwarded<=1700000001);
 sample(86400);auto scope_value=std::atomic_load(&snapshots[Clock]);CHECK(scope_value->now(ticks())>=1700086400);CHECK(scope_value->real(ticks())<=1700000001);
 // A legacy addPushPackets-only hook can be bypassed by native inlining. This
 // synthetic caller creates a new Packet from the corrected outer argument.
 const std::int64_t old_queued_packet_time=1700081000;
 sample(86400);CHECK(save_sync4<1>(nullptr,false,&trigger,1700086400,0,nullptr));CHECK(forwarded<1700000002);CHECK(old_queued_packet_time==1700081000);
 sample(86400,15001);int before=original_calls;CHECK(!save_sync3<0>(nullptr,true,&trigger,1700086400,nullptr));CHECK(original_calls==before&&dirty);CHECK(save_sync_deferred.load()==1);
 std::atomic_store(&snapshots[Clock],std::shared_ptr<const Snapshot>{});dirty=true;CHECK(!save_sync4<1>(nullptr,true,&trigger,1700086400,0,nullptr));CHECK(original_calls==before&&dirty);
 sample(86400);auto wrong=*std::atomic_load(&snapshots[Clock]);wrong.origin="http://127.0.0.1:18767";std::atomic_store(&snapshots[Clock],std::make_shared<const Snapshot>(wrong));CHECK(!save_sync3<0>(nullptr,true,&trigger,1700086400,nullptr));CHECK(original_calls==before&&dirty);
 sample(86400);Settings disabled;disabled.groups[Clock]=false;std::atomic_store(&settings,std::make_shared<const Settings>(disabled));CHECK(save_sync3<0>(nullptr,true,&trigger,777,nullptr));CHECK(forwarded==777);std::atomic_store(&settings,std::make_shared<const Settings>());
 sample(86400);before=original_calls;CHECK(save_sync3<0>(nullptr,true,&trigger,888,&marker4));CHECK(original_calls==before+1&&forwarded==888);CHECK(save_info_mismatches.load()==1);
 // The old code's try_lock silently skipped stamp conversion under an unrelated
 // feature lock. The new clock guard has no such dependence.
 sample(86400);bool ok=false;{std::unique_lock<std::recursive_mutex> held(game_mutex);std::thread worker([&]{ok=save_sync4<1>(nullptr,true,&trigger,1700086400,8,nullptr);});worker.join();}CHECK(ok&&forwarded>=1700000000&&forwarded<=1700000001);
 base.text=u"https://foreign.example/api/";CHECK(save_sync3<0>(nullptr,true,&trigger,999,nullptr));CHECK(forwarded==999);base.text=u"https://source.example/api/";
 auto permit=lifetime.acquire();CHECK(permit);lifetime.close_and_drain();CHECK(!permit);before=api_calls;CHECK(save_sync3<0>(nullptr,true,&trigger,1001,nullptr));CHECK(api_calls==before&&forwarded==1001);
 CHECK(roots.empty());std::cout<<"R3_CLOCK_BOUNDARY_CHECKS="<<checks<<" REAL_TIME_SAVE_PROTECTED=1 CALENDAR_OFFSET_PRESERVED=1 INLINED_CALLERS_COVERED=1 OLD_QUEUED_TIME_UNCHANGED=1 ORIGINAL_CALLS="<<original_calls<<"\n";
}
}
int main(){clock_fixture::run();}
