"""Package only Seraph launcher/native payloads for version-independent on-device updates."""
import argparse
import hashlib
import json
from pathlib import Path
from client_profiles import ANDROID, PACKAGE
from native_payload import BOOTSTRAP, SHADOWHOOK, SHADOWHOOK_NOTHING, validate_payload

def create(profile: Path, launcher: Path, native_result: Path, output: Path) -> dict:
    if output.exists() or output.resolve().is_relative_to(ANDROID.parent.resolve()):
        raise ValueError('Use a new output directory outside source')
    document = json.loads(profile.read_text(encoding='utf-8-sig'))
    if document.get('package') != PACKAGE or any(document.get(k) is not True for k in ('sdkMode','networkEnabled','redirectEnabled','officialCdnEnabled')):
        raise ValueError('Explicit clone SDK/CDN template profile required')
    if any(k in document for k in ('consumerSecret','sdkSecret','adminToken','password','db','keystore')):
        raise ValueError('Template must not contain credentials')
    for field in ('gameVersion','gameVersionCode','programProfileId','programFingerprint','expectedIl2cppBuildId','expectedAssemblyCount',
                  'resourceVersion','assetHash','clientTemplateSha256'):
        document.pop(field,None)
    document['updateProtocol'] = 0 # The builder publishes actual identity and protocol together.
    document['sdkDeviceKeyBits'] = 2048
    result = json.loads(native_result.read_text(encoding='utf-8-sig'))
    if not result.get('runtimeInitObserverEnabled') or not result.get('sdkOnlyCompiled') or not result.get('gameApiRedirectCompiled'):
        raise ValueError('Native template needs real lifecycle and local transport protection')
    payload = {BOOTSTRAP:Path(result['library']).read_bytes()}
    for row in result['dependencies']:
        value = Path(row['path']).read_bytes()
        if hashlib.sha256(value).hexdigest() != row['sha256']: raise ValueError('Native dependency changed')
        payload['lib/arm64-v8a/'+row['name']] = value
    if hashlib.sha256(payload[BOOTSTRAP]).hexdigest() != result['sha256']: raise ValueError('Native library changed')
    validate_payload(payload)
    files = {'profile.json':(json.dumps(document,sort_keys=True,indent=2)+'\n').encode('utf-8'), 'launcher.dex':launcher.read_bytes(),
             'THIRD_PARTY_NOTICES.md':Path(result['nativeNotices']).read_bytes()}
    for name in (BOOTSTRAP, SHADOWHOOK, SHADOWHOOK_NOTHING): files[Path(name).name] = payload[name]
    index={'schemaVersion':1,'kind':'seraph-client-template','entries':[]}
    output.mkdir(parents=True)
    for name,value in sorted(files.items()):
        if not 0 < len(value) <= 64*1024*1024: raise ValueError('Template payload size')
        (output/name).write_bytes(value); index['entries'].append({'path':name,'bytes':len(value),'sha256':hashlib.sha256(value).hexdigest()})
    (output/'index.json').write_text(json.dumps(index,sort_keys=True,indent=2)+'\n',encoding='utf-8')
    return {'root':str(output),'sha256':hashlib.sha256((output/'index.json').read_bytes()).hexdigest(),'payloads':len(files),'containsOriginalGamePayload':False}

if __name__ == '__main__':
    parser=argparse.ArgumentParser(description=__doc__)
    for name in ('profile','launcher','native-result','output'): parser.add_argument('--'+name,type=Path,required=True)
    args=parser.parse_args(); print(json.dumps(create(args.profile,args.launcher,args.native_result,args.output),indent=2))
