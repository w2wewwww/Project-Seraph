#include "../native/scope_policy.h"
#include "../../lsposed-shared/runtime_bridge.h"
#include <cstdlib>
#include <fstream>
#include <iostream>

using namespace shopfix;
int checks=0;
#define CHECK(value) do { ++checks; if(!(value)){std::cerr<<"check failed at "<<__LINE__<<'\n';std::exit(1);} } while(false)
template<class Function> void reject(Function function){bool failed=false;try{function();}catch(const std::exception&){failed=true;}CHECK(failed);}
const std::string header="S1\t0\thttp://127.0.0.1:18443\t1700000000000\t1700000000000\t1\t0";
void tests(){
    CHECK(std::string(subscription_status_fallback_key("com.heavenburnsred.subscription.lite1",false,true))=="115094001");
    CHECK(std::string(subscription_status_fallback_key("com.heavenburnsred.subscription.premium1",false,true))=="115094002");
    CHECK(subscription_status_fallback_key("com.heavenburnsred.subscription.lite1",true,true)==nullptr);
    CHECK(subscription_status_fallback_key("com.heavenburnsred.subscription.premium1",false,false)==nullptr);
    CHECK(subscription_status_fallback_key("com.heavenburnsred.subscription.unknown",false,true)==nullptr);
    CHECK(subscription_status_type_key(0)==nullptr);
    CHECK(std::string(subscription_status_type_key(1))=="115094001");
    CHECK(std::string(subscription_status_type_key(2))=="115094002");
    CHECK(subscription_status_type_key(3)==nullptr);
    CHECK(subscription_status_type_key(1,false)==nullptr);
    Rule open{Open,0,0,true,0,""},closed{Closed,0,0,false,0,""},window{Window,100,200,false,0,""};
    CHECK(open.active(0));CHECK(!closed.active(150));CHECK(window.active(100));CHECK(window.active(200));CHECK(!window.active(99));CHECK(!window.active(201));
    CHECK(window.remaining(100)==101);CHECK(window.remaining(200)==1);CHECK(window.remaining(201)==0);CHECK(open.remaining(10)==INT32_MAX);
    CHECK(window.expired(201));CHECK(!window.expired(99));CHECK(closed.display_close(100)==99);
    auto parsed=decode_scope(header+"\np\t11\t1\t4\t0\t0\t1\trelease.p11",1000);CHECK(parsed.pools.size()==1);CHECK(parsed.pools.at(11).window.active(1700000000));
    CHECK(parsed.pool_releases.at("release.p11")==std::vector<std::int64_t>{11});
    auto shared=decode_scope(header+"\np\t12\t0\t2\t0\t0\t0\trelease.shared\np\t11\t0\t1\t0\t0\t1\trelease.shared",1000);
    CHECK((shared.pool_releases.at("release.shared")==std::vector<std::int64_t>{11,12}));
    CHECK(parsed.fresh(46000));CHECK(!parsed.fresh(46001));CHECK(!parsed.fresh(999));CHECK(parsed.now(2000)==1700000001);
    Snapshot exchange;exchange.shops["a"]=closed;exchange.shops["b"]=open;exchange.item_owners["item"]={"a","b"};bool active=false;
    CHECK(exchange.item_verdict("item",150,active)&&active);exchange.shops["b"]=closed;CHECK(exchange.item_verdict("item",150,active)&&!active);
    exchange.shops["b"].mode=Automatic;CHECK(!exchange.item_verdict("item",150,active));CHECK(!exchange.item_verdict("other",150,active));
    const std::string valid="\np\t11\t0\t1\t0\t0\t1\trelease.p11";
    reject([&]{decode_scope(header+valid+valid,1000);});reject([&]{decode_scope(header+"\nb\t11\t1\t0\t0\t0",1000);});
    reject([&]{decode_scope(header+"\np\t11\t0\t3\t200\t100\t1\tx",1000);});reject([&]{decode_scope(header+"\np\t11\t0\t3\t0\t0\t1\tx",1000);});
    reject([&]{decode_scope(header+"\np\t11\t0\t1\t0\t0\t1\trelease.default",1000);});reject([&]{decode_scope(header+"\np\t11\t0\t1\t0\t0\t1\ta b",1000);});
    reject([&]{decode_scope(header+"\np\t9223372036854775808\t0\t1\t0\t0\t1\tx",1000);});reject([&]{decode_scope(header+"\np\t01\t0\t1\t0\t0\t1\tx",1000);});
    reject([&]{decode_scope(header+"\n",1000);});reject([&]{decode_scope(header,-1);});
    auto remote=header;remote.replace(remote.find("http://127.0.0.1:18443"),22,"http://official.example:443");reject([&]{decode_scope(remote,1000);});
    reject([&]{decode_settings("C1\thttp://127.0.0.1:18443/path\t1\t1\t1\t1\t1\t1");});
    reject([&]{decode_settings("C1\thttp://127.0.0.1:18443\t1\t1\t1\t1\t1\t2");});
    auto settings=decode_settings("C1\thttp://127.0.0.1:18443\t1\t1\t1\t0\t1\t0");CHECK(settings.enabled&&settings.groups[Pools]&&!settings.groups[Events]&&!settings.groups[Clock]);
    const std::string ex="S1\t3\thttp://127.0.0.1:18443\t1700000000000\t1700000000000\t1\t0";
    reject([&]{decode_scope(ex+"\ni\tItem1\tShop1",1000);});reject([&]{decode_scope(ex+"\nx\tShop1\t2\t0\t0\t1\tregular\ni\tItem1\tShop1\ni\tItem1\tShop1",1000);});
    auto clock=decode_scope("S1\t4\thttp://127.0.0.1:18443\t1700000060000\t1700000000000\t1\t100",1000);
    CHECK(clock.fresh(16000)&&!clock.fresh(16001));CHECK(clock.now(2000)-clock.real(2000)==60);
    CHECK(sizeof(seraph_bridge::Provider)>=sizeof(void*)*2);CHECK(seraph_bridge::abi==1);
}
int main(int argc,char** argv){tests();for(int i=1;i<argc;++i){std::ifstream file(argv[i],std::ios::binary);std::string text((std::istreambuf_iterator<char>(file)),{});auto parsed=decode_scope(text,1000);CHECK(parsed.group==i-1);std::cout<<"actual group="<<parsed.group<<" pools="<<parsed.pools.size()<<" packs="<<parsed.packs.size()<<" events="<<parsed.events.size()<<" shops="<<parsed.shops.size()<<'\n';}std::cout<<"native scope checks: "<<checks<<" passed\n";}
