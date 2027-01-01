from pathlib import Path
import hashlib,json,subprocess,zipfile,struct,runpy,re,os
W=Path(__file__).resolve().parent;S=W/'source';B=W/'build';B.mkdir(exist_ok=True)
N=Path('/workspace/seraph-toolchain/ndk-extract/android-ndk-r30/toolchains/llvm/prebuilt/linux-x86_64/bin');T=Path('/data/local/tmp/eta/android-sdk/build-tools/37.0.0');K=W/'keys'
# Alpine's host clang driver adds -lssp_nonshared to Android links. The old
# workaround archive defines fortify functions as b-to-self traps. Never link it.
# An empty compatibility archive lets all real checks resolve from Bionic libc.
compat=W/'link-compat';compat.mkdir(exist_ok=True)
ssp=compat/'libssp_nonshared.a'
if ssp.exists():assert not ssp.is_symlink() and ssp.read_bytes()==b'!<arch>\n'
else:ssp.write_bytes(b'!<arch>\n')
BASE=Path('/data/local/tmp/eta/diagnostics/seraph-plugin-deploy-20261231/before')
CERT='da8866de249c47be7d135516a6a33af42cca33f3dcf69829884bf76ceade669f'
sha=lambda b:hashlib.sha256(b).hexdigest()
def run(args,log):
 r=subprocess.run([str(x)for x in args],stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True)
 (B/log).write_text(r.stdout)
 if r.returncode:raise RuntimeError(f'{log}: exit {r.returncode}\n'+r.stdout[-9000:])
 return r.stdout

def bump_manifest(raw,old_code,new_code,old_name,new_name):
 b=bytearray(raw);off=8;pool=None;resources=[];code_count=name_count=0
 def length8(pos):
  n=b[pos];return (((n&127)<<8)|b[pos+1],pos+2)if n&128 else(n,pos+1)
 def length16(pos):
  n=struct.unpack_from('<H',b,pos)[0];return (((n&32767)<<16)|struct.unpack_from('<H',b,pos+2)[0],pos+4)if n&32768 else(n,pos+2)
 def string_at(i):
  at,hs,count,flags,start=pool;assert i<count
  pos=at+start+struct.unpack_from('<I',b,at+hs+4*i)[0]
  if flags&0x100:
   _,pos=length8(pos);n,pos=length8(pos);return bytes(b[pos:pos+n]).decode('utf-8'),pos,n,'utf-8'
  n,pos=length16(pos);return bytes(b[pos:pos+2*n]).decode('utf-16-le'),pos,2*n,'utf-16-le'
 while off<len(b):
  typ,hs,size=struct.unpack_from('<HHI',b,off);assert size>=hs and off+size<=len(b)
  if typ==1:
   count,_,flags,start=struct.unpack_from('<IIII',b,off+8);pool=(off,hs,count,flags,start)
  if typ==0x0180:resources=list(struct.unpack_from('<'+'I'*((size-hs)//4),b,off+hs))
  if typ==0x0102:
   start,step,count=struct.unpack_from('<HHH',b,off+24)
   for i in range(count):
    at=off+16+start+i*step;ni=struct.unpack_from('<I',b,at+4)[0];rid=resources[ni]if ni<len(resources)else 0
    if rid==0x0101021b:
     assert struct.unpack_from('<I',b,at+16)[0]==old_code
     struct.pack_into('<I',b,at+16,new_code);code_count+=1
    if rid==0x0101021c:
     assert b[at+15]==3
     si=struct.unpack_from('<I',b,at+16)[0];old,pos,n,encoding=string_at(si);assert old==old_name
     new=new_name.encode(encoding);assert len(new)==n;b[pos:pos+n]=new;name_count+=1
  off+=size
 assert code_count==name_count==1
 return bytes(b)

def exports(text,prefix):
 return {line.split()[-1]for line in text.splitlines()if ' UND 'not in line and (prefix in line or re.search(r'\b(?:native_init|seraph_offlinehelper_bridge_v1)$',line))}

reports=[]
for module,package,version,old_version,code,old_code,expected_sha,macro in [
 ('offlinehelper-lsposed','org.seraph.offlinehelper','0.2.5','0.2.2',49,46,'ccec7f24fd62eb15ec1a33ffd1d35d13c923bad30bcfc4083d85205ba8eb0f18','SERAPH_HELPER'),
 ('shopfix-lsposed','org.seraph.shopfix','0.1.34','0.1.31',48,45,'b4f656a7e78f338c6bb385543a511993f7473e538ba416def99167d286ea7432','SERAPH_SHOPFIX')]:
 root=S/module;m=runpy.run_path(str(root/'build.py'),run_name='metadata_only');m['validate_source_metadata']();fingerprint,rows=m['source_identity']()
 base=BASE/(package+'.apk');assert sha(base.read_bytes())==expected_sha
 libname='libseraph_'+package.split('.')[-1]+'.so';lib=B/libname
 args=[N/'clang++','-std=c++17','-O2','-DNDEBUG','-fPIC','-shared','-nostdlib++','-L'+str(W/'link-compat'),'-Wl,--exclude-libs,ALL','-D_FORTIFY_SOURCE=2','-fvisibility=hidden','-fstack-protector-strong','-ffunction-sections','-fdata-sections','-ffp-contract=off','-Wall','-Wextra','-Wpedantic','-Werror','-Wl,--gc-sections','-Wl,--no-undefined','-Wl,--no-undefined-version','-Wl,-z,max-page-size=16384','-Wl,-z,common-page-size=16384','-Wl,-z,relro,-z,now','-Wl,-soname,'+libname,'-D'+macro+'_VERSION="'+version+'"','-D'+macro+'_SOURCE="'+fingerprint+'"',root/'native/runtime.cpp','-Wl,--no-as-needed','-llog','-ldl','-lm','-Wl,--as-needed','-o',lib]
 print('COMPILING',module,version,code,flush=True);run(args,module+'-compile.log')
 (B/'unstripped').mkdir(exist_ok=True);__import__('shutil').copy2(lib,B/'unstripped'/libname)
 run([N/'llvm-strip','--strip-unneeded',lib],module+'-strip.log');elf=m['elf_check'](lib)
 dynamic=run([N/'llvm-readelf','-d',lib],module+'-dynamic.log');deps=re.findall(r'Shared library: \[(.*?)\]',dynamic)
 assert 'libm.so'in deps and set(deps)<={'liblog.so','libdl.so','libm.so','libc.so'} and 'BIND_NOW'in dynamic,deps
 symbols=run([N/'llvm-readelf','--dyn-syms','--wide',lib],module+'-symbols.log')
 native_entry='lib/arm64-v8a/'+libname
 with zipfile.ZipFile(base)as z:(B/(libname+'.baseline')).write_bytes(z.read(native_entry))
 old_symbols=run([N/'llvm-readelf','--dyn-syms','--wide',B/(libname+'.baseline')],module+'-baseline-symbols.log')
 prefix='Java_'+package.replace('.','_')+'_';assert exports(symbols,prefix)==exports(old_symbols,prefix)
 assert 'native_init'in exports(symbols,prefix)
 payload=lib.read_bytes()
 identity={'suiteVersion':'2026.12.31-r3','package':package,'versionName':version,'versionCode':code,'sourceFingerprint':fingerprint,'nativeSha256':sha(payload),'certificateSha256':CERT,'baselineApkSha256':expected_sha,'dexAndExistingAssetsPreserved':True,'rawUnityRequestHooks':0,'noUndefinedLink':True,'neededLibraries':deps}
 replacements={native_entry:payload,'assets/plugin-repair-r3.json':(json.dumps(identity,indent=2)+'\n').encode()}
 if module=='shopfix-lsposed':
  android_jar=next(Path('/data/local/tmp/eta/android-sdk/platforms').glob('*/android.jar'));api_jar=W/'deps/api-82.jar'
  assert sha(api_jar.read_bytes())=='f48c635f1c7469fdec0e00ad2ea0b7a6b2f5b55065784a35b7ca3a84615e8e25'
  classes=B/'shopfix-classes';classes.mkdir(exist_ok=True);java_sources=sorted((root/'src').rglob('*.java'))
  run(['javac','--release','8','-Xlint:-options','-encoding','UTF-8','-classpath',str(android_jar)+':'+str(api_jar),'-d',classes]+java_sources,'shopfix-java-compile.log')
  jar=B/'shopfix-classes.jar'
  with zipfile.ZipFile(jar,'w',zipfile.ZIP_DEFLATED)as z:
   for item in classes.rglob('*.class'):assert item.relative_to(classes).as_posix().startswith('org/seraph/shopfix/');z.write(item,item.relative_to(classes).as_posix())
  dex=B/'shopfix-dex';dex.mkdir(exist_ok=True)
  run(['java','-Xmx512m','-cp',T/'lib/d8.jar','com.android.tools.r8.D8','--release','--min-api','28','--lib',android_jar,'--classpath',api_jar,'--output',dex,jar],'shopfix-d8.log')
  dex_files=list(dex.glob('classes*.dex'));assert len(dex_files)==1
  m['dex_classes'](dex_files[0].read_bytes());replacements['classes.dex']=dex_files[0].read_bytes()
  identity['dexAndExistingAssetsPreserved']=False;identity['javaSourcesCompiled']=len(java_sources);identity['clockPrefetchWorkers']=2

 replacements['assets/plugin-repair-r3.json']=(json.dumps(identity,indent=2)+'\n').encode()
 unsigned=B/(package+'-unsigned.apk');apk=B/(package.split('.')[-1]+'-'+version+'-v'+str(code)+'-r3.apk')
 with zipfile.ZipFile(base)as src:
  replacements['AndroidManifest.xml']=bump_manifest(src.read('AndroidManifest.xml'),old_code,code,old_version,version)
  with zipfile.ZipFile(unsigned,'w')as dst:
   names=src.namelist();assert len(names)==len(set(names))
   for name in names+sorted(set(replacements)-set(names)):
    u=name.upper()
    if name=='stamp-cert-sha256'or u=='META-INF/MANIFEST.MF'or(u.startswith('META-INF/')and u.endswith(('.SF','.RSA','.DSA','.EC'))):continue
    zi=src.getinfo(name)if name in names else zipfile.ZipInfo(name);data=replacements[name]if name in replacements else src.read(name)
    zi.extra=b'';zi.flag_bits=0;native=name.startswith('lib/')and not zi.is_dir()
    if native:zi.compress_type=zipfile.ZIP_STORED
    elif name not in names:zi.compress_type=zipfile.ZIP_DEFLATED
    alignment=16384 if native else 4;need=(-(dst.fp.tell()+30+len(name.encode())))%alignment
    if need:
     total=need if need>=4 else need+alignment;zi.extra=struct.pack('<HH',0xD935,total-4)+bytes(total-4)
    dst.writestr(zi,data)
 run(['java','-jar',T/'lib/apksigner.jar','sign','--ks',K/'seraph-android.p12','--ks-key-alias','seraph-android','--ks-pass','file:'+str(K/'keystore-password.txt'),'--v1-signing-enabled','false','--v2-signing-enabled','true','--v3-signing-enabled','true','--v4-signing-enabled','false','--alignment-preserved','true','--out',apk,unsigned],module+'-sign.log')
 verify=run(['java','-jar',T/'lib/apksigner.jar','verify','--min-sdk-version','24','--verbose','--print-certs',apk],module+'-signature-verify.log')
 assert 'Verified using v2 scheme (APK Signature Scheme v2): true'in verify and 'Verified using v3 scheme (APK Signature Scheme v3): true'in verify and CERT in verify
 offsets=[]
 with zipfile.ZipFile(apk)as new,zipfile.ZipFile(base)as old,apk.open('rb')as f:
  for zi in new.infolist():
   name=zi.filename
   if name not in replacements:
    if name.startswith('META-INF/')or name=='stamp-cert-sha256':continue
    assert new.read(name)==old.read(name),name
   else:assert new.read(name)==replacements[name],name
   if name.startswith('lib/')and not zi.is_dir():
    f.seek(zi.header_offset);header=f.read(30);n,e=struct.unpack_from('<HH',header,26);offset=zi.header_offset+30+n+e
    assert offset%16384==0 and zi.compress_type==zipfile.ZIP_STORED;offsets.append({'path':name,'offset':offset})
  assert new.read('classes.dex')==(replacements.get('classes.dex')or old.read('classes.dex'))
 identity.update({'apk':apk.name,'apkSha256':sha(apk.read_bytes()),'apkBytes':apk.stat().st_size,'elf':elf,'nativeZipOffsets':offsets,'originalJNIExportsRetained':True,'signatureV2':True,'signatureV3':True,'sourceFiles':len(rows)})
 (B/(module+'-build-report.json')).write_text(json.dumps(identity,indent=2)+'\n');(B/(module+'-source-manifest.json')).write_text(json.dumps(rows,indent=2)+'\n');reports.append(identity)
 print('APK_VERIFIED',apk.name,identity['apkSha256'],'needed',deps,flush=True)
(B/'plugins-build-report.json').write_text(json.dumps(reports,indent=2)+'\n')
code=r'''#include <dlfcn.h>
#include <cstdio>
int main(int argc,char**argv){if(argc!=4)return 64;void*h=dlopen(argv[1],RTLD_NOW|RTLD_LOCAL);if(!h){std::fprintf(stderr,"dlopen failed: %s\n",dlerror());return 65;}for(int i=2;i<4;++i){dlerror();void*p=dlsym(h,argv[i]);const char*e=dlerror();if(!p||e){std::fprintf(stderr,"required export missing: %s\n",argv[i]);return 66;}}std::puts("ANDROID_DLOPEN_NOW_AND_REQUIRED_EXPORTS_OK");return 0;}
'''
(B/'native-load-check.cpp').write_text(code)
run([N/'clang++','-std=c++17','-O2','-fPIE','-pie','-nostdlib++','-L'+str(W/'link-compat'),'-Wl,--exclude-libs,ALL','-D_FORTIFY_SOURCE=2','-Wl,--no-undefined','-Wl,-z,max-page-size=16384','-Wl,-z,common-page-size=16384','-Wl,-z,relro,-z,now',B/'native-load-check.cpp','-ldl','-lm','-o',B/'native-load-check'],'native-load-check-compile.log')
print('BUILD_COMPLETE_AND_SIGNED; Android dlopen and installed runtime validation remain',flush=True)
