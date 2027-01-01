// The production request_send runs in this isolated executable against typed
// doubles. No game process, account, request, purchase or IL2CPP VM is opened.
#define SERAPH_HELPER_VERSION "send-observer-fixture"
#define SERAPH_HELPER_SOURCE "isolated-send-regression"
#include "../native/runtime.cpp"
#include <cstdlib>
#include <iostream>
#include <unordered_map>
using namespace helper;
namespace send_fixture {
int checks=0,calls=0,allocated=0,freed=0; bool alive=true,change_base=false,close_vm=false,null_result=false;
int type_marker,get_info,send_info,base_info,async_marker;
struct Text { std::u16string value; explicit Text(const char*s){while(*s)value+=static_cast<unsigned char>(*s++);} };
struct Request { void* klass=&type_marker; Text* url=nullptr; Text* after=nullptr; Request* nested=nullptr; };
Text base("https://fixture.example/api/"),new_base("https://other.example/api/"),source("https://fixture.example/api/client/id?q=fixture"),final("http://127.0.0.1:18443/api/client/id?q=fixture"),wrong_path("http://127.0.0.1:18443/api/client/other?q=fixture"),remote("https://remote.example/api/client/id?q=fixture"),asset("https://assets.example/catalog/file");
Text* current_base=&base;std::unordered_map<GcHandle,void*> handles;GcHandle sequence=100;
#define CHECK(x) do{++checks;if(!(x)){std::cerr<<"send check failed line "<<__LINE__<<": "#x<<'\n';std::exit(1);}}while(false)
void guard(){CHECK(alive);}
void shutdown(){alive=false;}
void* forward(void* object,void*){++calls;auto*r=static_cast<Request*>(object);if(r->nested)(void)request_send(r->nested,&send_info);r->url=r->after;if(change_base)current_base=&new_base;if(close_vm)shutdown_hook();return null_result?nullptr:&async_marker;}
void bind(){
 api.object_class=[](void*o)->void*{guard();return static_cast<Request*>(o)->klass;};
 api.assignable=[](void*a,void*b)->bool{guard();return a==b;};
 api.field_static_get=[](void*f,void*out){guard();CHECK(f==&base_info);*static_cast<void**>(out)=current_base;};
 api.invoke=[](void*m,void*o,void**,void**e)->void*{guard();CHECK(m==&get_info);*e=nullptr;return static_cast<Request*>(o)->url;};
 api.string_length=[](void*s)->std::int32_t{guard();return static_cast<std::int32_t>(static_cast<Text*>(s)->value.size());};
 api.string_chars=[](void*s)->const char16_t*{guard();return static_cast<Text*>(s)->value.data();};
 api.gc_new=[](void*o,bool)->GcHandle{guard();++allocated;handles[++sequence]=o;return sequence;};
 api.gc_target=[](GcHandle h)->void*{guard();auto it=handles.find(h);return it==handles.end()?nullptr:it->second;};
 api.gc_free=[](GcHandle h){guard();CHECK(handles.erase(h)==1);++freed;};
 base_uri={&base_info,&type_marker,true,"BaseUri"};request_get_url={&get_info,nullptr,&type_marker,false,"get_url",false};request_send_method={&send_info,nullptr,&type_marker,false,"SendWebRequest",false};
 hooks[RequestSend].backup=reinterpret_cast<void*>(forward);shutdown_slot.backup=reinterpret_cast<void*>(shutdown);
}
void reset(){CHECK(handles.empty());alive=true;change_base=false;close_vm=false;null_result=false;shutdown_seen=false;peer_closed=false;current_base=&base;clear_pending_requests();request_observers_available=true;lifetime.open();}
void sent(Request&r,void*m=&send_info){int before=calls;void*v=request_send(&r,m);CHECK(calls==before+1);CHECK(v==(null_result?nullptr:&async_marker));CHECK(handles.empty());CHECK(pending_requests.empty());}
void run(){bind();
 reset();Request a{&type_marker,&source,&final,nullptr};sent(a);CHECK(observed_request_origin=="http://127.0.0.1:18443");CHECK(request_origin_seen);
 reset();a={&type_marker,&source,&wrong_path,nullptr};sent(a);CHECK(observed_request_origin.empty());
 reset();a={&type_marker,&source,&remote,nullptr};sent(a);CHECK(observed_request_origin.empty());
 reset();null_result=true;a={&type_marker,&source,&final,nullptr};sent(a);CHECK(observed_request_origin.empty());
 reset();change_base=true;a={&type_marker,&source,&final,nullptr};sent(a);CHECK(observed_request_origin.empty());
 reset();a={&type_marker,&source,&final,nullptr};sent(a,nullptr);CHECK(observed_request_origin=="http://127.0.0.1:18443");
 reset();a={&type_marker,&source,&final,nullptr};sent(a,&get_info);CHECK(observed_request_origin.empty());
 reset();a={&type_marker,&asset,&asset,nullptr};sent(a);CHECK(!request_origin_seen);
 reset();a={&type_marker,&source,&final,nullptr};sent(a);Request b{&type_marker,&asset,&asset,nullptr};sent(b);CHECK(observed_request_origin=="http://127.0.0.1:18443");
 reset();Request inner{&type_marker,&source,&final,nullptr};a={&type_marker,&source,&final,&inner};int before=calls;CHECK(request_send(&a,&send_info)==&async_marker);CHECK(calls==before+2);CHECK(handles.empty());CHECK(pending_requests.empty());CHECK(observed_request_origin=="http://127.0.0.1:18443");
 reset();close_vm=true;a={&type_marker,&source,&final,nullptr};sent(a);CHECK(!alive);CHECK(!lifetime.ready());CHECK(!request_origin_seen);
 CHECK(allocated==freed);std::cout<<"ISOLATED_PRODUCTION_SEND_CHECKS="<<checks<<" ORIGINAL_CALLS="<<calls<<" GC_ROOTS_BALANCED="<<allocated<<"\n";
}
}
int main(){send_fixture::run();}
