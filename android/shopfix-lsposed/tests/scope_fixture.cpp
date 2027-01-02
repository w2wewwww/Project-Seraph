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
    // 9-column pack tests use Packs group (group=1)
    const std::string pack_header="S1\t1\thttp://127.0.0.1:18443\t1700000000000\t1700000000000\t1\t0";
    // id=11, active=1, soldout=0, open=0, close=0, limited=3, purchased=0, label=com.heavenburnsred.testpack
    auto pack9=decode_scope(pack_header+"\nb\t11\t1\t0\t0\t0\t3\t0\tcom.heavenburnsred.testpack",1000);
    CHECK(pack9.packs.size()==1);CHECK(pack9.packs.at(11).known_counts);CHECK(pack9.packs.at(11).limited==3);CHECK(pack9.packs.at(11).purchased==0);
    CHECK(pack9.packs.at(11).product_label=="com.heavenburnsred.testpack");CHECK(pack9.packs.at(11).remaining(3)==3);
    // purchased=1 → remaining=2
    auto pack9b=decode_scope(pack_header+"\nb\t11\t1\t0\t0\t0\t3\t1\tcom.heavenburnsred.testpack",1000);
    CHECK(pack9b.packs.at(11).remaining(3)==2);
    CHECK(pack9b.pack_products.at("com.heavenburnsred.testpack")==11);
    CHECK(pack9b.pack_remaining("com.heavenburnsred.testpack",99)==2);
    CHECK(pack9b.pack_remaining("com.heavenburnsred.unknown",99)==99);
    CHECK(pack9b.pack_remaining("11",99)==99);
    // purchased=2 → remaining=1
    auto pack9c=decode_scope(pack_header+"\nb\t11\t1\t0\t0\t0\t3\t2\tcom.heavenburnsred.testpack",1000);
    CHECK(pack9c.packs.at(11).remaining(3)==1);
    // purchased=3 → remaining=0, soldout=1
    auto pack9d=decode_scope(pack_header+"\nb\t11\t1\t1\t0\t0\t3\t3\tcom.heavenburnsred.testpack",1000);
    CHECK(pack9d.packs.at(11).remaining(3)==0);CHECK(pack9d.packs.at(11).sold_out);
    // purchased > limit → remaining=0
    auto pack9e=decode_scope(pack_header+"\nb\t11\t1\t1\t0\t0\t3\t5\tcom.heavenburnsred.testpack",1000);
    CHECK(pack9e.packs.at(11).remaining(3)==0);
    // limited=0 (unlimited) → remaining=total_limit (original)
    auto pack9f=decode_scope(pack_header+"\nb\t11\t1\t0\t0\t0\t0\t0\tcom.heavenburnsred.testpack",1000);
    CHECK(pack9f.packs.at(11).remaining(5)==5);
    // 6-column legacy pack still works (known_counts=false → remaining=total_limit)
    auto pack6=decode_scope(pack_header+"\nb\t11\t1\t0\t0\t0",1000);
    CHECK(pack6.packs.size()==1);CHECK(!pack6.packs.at(11).known_counts);CHECK(pack6.packs.at(11).remaining(3)==3);
    // Reject soldOut inconsistent with counts: soldout=1 but purchased < limited
    reject([&]{decode_scope(pack_header+"\nb\t11\t1\t1\t0\t0\t3\t1\tcom.heavenburnsred.testpack",1000);});
    // Reject counts exceed limit but not soldOut: soldout=0 but purchased >= limited
    reject([&]{decode_scope(pack_header+"\nb\t11\t1\t0\t0\t0\t3\t3\tcom.heavenburnsred.testpack",1000);});
    // Reject negative limited (integer() rejects negative)
    reject([&]{decode_scope(pack_header+"\nb\t11\t1\t0\t0\t0\t-1\t0\tcom.heavenburnsred.testpack",1000);});
    // Reject negative purchased
    reject([&]{decode_scope(pack_header+"\nb\t11\t1\t0\t0\t0\t3\t-1\tcom.heavenburnsred.testpack",1000);});
    // Reject duplicate label
    reject([&]{decode_scope(pack_header+"\nb\t11\t1\t0\t0\t0\t3\t0\tcom.heavenburnsred.testpack\nb\t12\t1\t0\t0\t0\t2\t0\tcom.heavenburnsred.testpack",1000);});
    // Reject invalid label characters (space not allowed)
    reject([&]{decode_scope(pack_header+"\nb\t11\t1\t0\t0\t0\t3\t0\tbad label",1000);});
    // Empty label is allowed (backward compat)
    auto pack_nolabel=decode_scope(pack_header+"\nb\t11\t1\t0\t0\t0\t2\t0\t",1000);
    CHECK(pack_nolabel.packs.at(11).product_label.empty());CHECK(pack_nolabel.packs.at(11).remaining(2)==2);
    // 9-column row in wrong group (Pools) is rejected
    reject([&]{decode_scope(header+"\nb\t11\t1\t0\t0\t0\t3\t0\tcom.heavenburnsred.testpack",1000);});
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
