"""Read official APKs and run structural update checks with Android's actual parsers.

Only public fixtures are written to a dedicated /data/local/tmp directory. No
APK installation, official launch, account access or service change is performed.
"""
import argparse
import json
from pathlib import Path
import re
import subprocess
import uuid
import zipfile

ANDROID = Path(__file__).resolve().parents[2]

def main():
    parser=argparse.ArgumentParser(description=__doc__)
    for name in ('adb','toolchain','work','program-description'): parser.add_argument('--'+name,type=Path,required=True)
    for name in ('serial','key-sha256','products-sha256'): parser.add_argument('--'+name,required=True)
    args=parser.parse_args(); work=args.work.resolve()
    if work.exists() or work.is_relative_to(ANDROID.parent.resolve()): raise ValueError('Use a new external test directory')
    if not re.fullmatch(r'[A-Za-z0-9._:-]+',args.serial) or any(not re.fullmatch(r'[a-f0-9]{64}',value) for value in (args.key_sha256,args.products_sha256)):
        raise ValueError('Explicit device and expected SDK output digests required')
    work.mkdir(parents=True); classes=work/'classes'; dex=work/'dex'; classes.mkdir(); dex.mkdir()
    def run(argv):
        result=subprocess.run([str(value) for value in argv],capture_output=True,text=True,encoding='utf-8',errors='replace')
        if result.returncode: raise RuntimeError(result.stdout+'\n'+result.stderr)
        return result.stdout
    adb=[args.adb,'-s',args.serial]
    paths=[]
    for line in run(adb+['shell','pm','path','--user','0','com.heavenburnsred']).splitlines():
        if not line.startswith('package:/data/app/') or not line.endswith('.apk'): raise ValueError('Unexpected official APK path')
        path=line[len('package:'):]
        if any(c in path for c in ('\n','\r','\0')): raise ValueError('Official APK path boundary')
        paths.append(path)
    if not 1<=len(paths)<=64: raise ValueError('Official complete APK set unavailable')
    jar=args.toolchain/'sdk/platforms/android-36/android.jar'
    sources=list((ANDROID/'update-core/src').rglob('*.java'))+list((ANDROID/'update-core/tests').rglob('*.java'))
    run([args.toolchain/'jdk/bin/javac.exe','-J-Duser.language=en','-J-Duser.country=US','--release','8','-Xlint:-options','-encoding','UTF-8','-classpath',jar,'-d',classes,*sources])
    run([args.toolchain/'jdk/bin/java.exe','-cp',args.toolchain/'sdk/build-tools/36.0.0/lib/d8.jar','com.android.tools.r8.D8','--release','--min-api','24','--lib',jar,'--output',dex,*classes.rglob('*.class')])
    with zipfile.ZipFile(work/'checks.jar','w') as archive: archive.write(dex/'classes.dex','classes.dex')
    program=json.loads(args.program_description.read_text(encoding='utf-8-sig'))
    fingerprint={key:program[key] for key in ('versionName','versionCode','metadataVersion','il2cppBuildId','il2cppSha256','metadataSha256')}
    fixture={'apks':paths,'fingerprint':fingerprint,'resourceVersion':program['builtinResourceVersion'],'assetHash':program['builtinCatalogId'],
             'keyDexSha256':args.key_sha256,'productDexSha256':args.products_sha256}
    (work/'fixture.json').write_text(json.dumps(fixture)+'\n',encoding='utf-8')
    remote='/data/local/tmp/seraph-version-checks-'+uuid.uuid4().hex
    run(adb+['shell','mkdir',remote]); run(adb+['shell','chmod','700',remote])
    for name in ('checks.jar','fixture.json'): run(adb+['push',work/name,remote+'/'+name])
    (work/'remote.txt').write_text(remote+'\n',encoding='ascii')
    logs=[]
    for part in ('describe','manifests','sdk'):
        command=adb+['shell','CLASSPATH='+remote+'/checks.jar','app_process','-Xmx256m','/system/bin','org.seraph.offline.updates.VersionDecouplingTest',remote,part]
        result=subprocess.run([str(value) for value in command],capture_output=True,text=True,encoding='utf-8',errors='replace')
        logs.append(result.stdout+'\n'+result.stderr)
        if result.returncode: break
    (work/'device.log').write_text('\n'.join(logs),encoding='utf-8')
    run(adb+['pull',remote,work/'results'])
    if result.returncode: raise RuntimeError(result.stdout+'\n'+result.stderr)
    parts=[json.loads((work/('results/result-'+part+'.json')).read_text(encoding='utf-8')) for part in ('describe','manifests','sdk')]
    if any(part.get('passed') is not True for part in parts): raise ValueError('Actual device structural check did not pass')
    report={'passed':True,'checks':sum(part['checks'] for part in parts),'parts':parts}
    (work/'result.json').write_text(json.dumps(report,indent=2)+'\n',encoding='utf-8')
    # Every remote name comes from our fixture output, never from an APK or account directory.
    for item in (work/'results').iterdir():
        if not item.is_file() or not re.fullmatch(r'(?:checks\.jar|fixture\.json|result-(?:describe|manifests|sdk)\.json|manifest-[A-Za-z0-9_.-]+\.bin)',item.name):
            raise ValueError('Unexpected temporary fixture file; preserve for inspection')
        run(adb+['shell','rm','-f',remote+'/'+item.name])
    run(adb+['shell','rmdir',remote])
    print(json.dumps(report,ensure_ascii=False))

if __name__=='__main__': main()
