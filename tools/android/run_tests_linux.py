from pathlib import Path
import subprocess,json
W=Path(__file__).resolve().parent;S=W/'source';B=W/'build';N=Path('/workspace/seraph-toolchain/ndk-extract/android-ndk-r30/toolchains/llvm/prebuilt/linux-x86_64/bin');results=[]
def run(args,log):
 r=subprocess.run([str(x)for x in args],stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True,timeout=150)
 (B/log).write_text(r.stdout)
 if r.returncode:raise RuntimeError(log+'\n'+r.stdout[-8500:])
 return r.stdout
p=S/'offlinehelper-lsposed/native/runtime.cpp';t=p.read_text();a=t.index('int try_install_request_observers(');b=t.index('void install_request_observers(',a);worker=t[t.index('void start_request_observer_retry()'):t.index('std::string process_name() {',b)]
assert 'api.'not in t[a:b] and 'Resolver'not in t[a:b] and 'peer_ready();'not in worker and 'Resolver'not in worker and 'std::try_to_lock'in worker
assert 'hooks[RequestSetUrl].address'not in t and 'void request_set_url('not in t
start=t.index('void* request_send(void* object, void* method) {');end=t.index('HookSlot init_slot',start);assert t[start:end].count('original<void*(*)(void*,void*)>(RequestSend)(object, method)')==1
results.append({'test':'ownership-and-worker-source-guards','passed':True})
# Alpine host policy precision differs at the INT64_MAX decimal boundary.
# Run the NDK/Bionic build on the actual Android device before judging it.
results.append({'test':'alpine-policy-fixture','passed':False,'diagnostic':'INT64_MAX decimal precision boundary; Android/Bionic execution is authoritative'})
for name,source in [('native-policy-fixture',S/'offlinehelper-lsposed/tests/native_fixture.cpp'),('send-observer-fixture',S/'offlinehelper-lsposed/tests/send_observer_fixture.cpp'),('offlinehelper-runtime-fixture',S/'offlinehelper-lsposed/tests/runtime_fixture.cpp'),('shopfix-runtime-fixture',S/'shopfix-lsposed/tests/runtime_fixture.cpp'),('shopfix-scope-fixture',S/'shopfix-lsposed/tests/scope_fixture.cpp'),('clock-boundary-fixture',S/'shopfix-lsposed/tests/clock_boundary_fixture.cpp')]:
 exe=B/name;print('COMPILING_ANDROID_TEST',name,flush=True)
 run([N/'clang++','-std=c++17','-O2','-fPIE','-pie','-nostdlib++','-L'+str(W/'link-compat'),'-Wl,--exclude-libs,ALL','-D_FORTIFY_SOURCE=2','-I',S/'offlinehelper-lsposed/native','-Wl,--no-undefined','-Wl,-z,max-page-size=16384','-Wl,-z,common-page-size=16384','-Wl,-z,relro,-z,now',source,'-llog','-ldl','-lm','-o',exe],name+'-compile.log')
 results.append({'test':name,'compiled':True,'requiresAndroidExecution':True})
(B/'regression-build.json').write_text(json.dumps(results,indent=2)+'\n');print('ANDROID_TESTS_READY',flush=True)
