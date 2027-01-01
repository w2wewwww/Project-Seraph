"""Read-only installed APK hashes and allowlisted resource metadata; emits no account contents."""
from __future__ import annotations
import argparse
import hashlib
import json
import re
import shlex
import subprocess
from pathlib import Path

RESOURCE = re.compile(r"(?:com\.unity\.addressables/catalog_[a-f0-9]{40}\.(?:bin|hash)|UnityCache/Shared/[a-f0-9]{32}/[a-f0-9]{32}/__(?:data|info)|Sound/[A-Fa-f0-9]{32})\Z")

def run(adb: Path, serial: str, script: str, root: bool = False) -> str:
    command = "su -c " + shlex.quote(script) if root else script
    result = subprocess.run([str(adb), "-s", serial, "shell", "-T", command], capture_output=True, timeout=300)
    if result.returncode:
        raise RuntimeError("ADB read failed: " + result.stderr.decode("utf-8", "replace")[:512])
    return result.stdout.decode("utf-8", "strict").replace("\r\n", "\n")

def snapshot(adb: Path, serial: str, output: Path) -> dict:
    if output.exists(): raise ValueError("Use a new snapshot output file")
    result = {"schemaVersion":1,"packages":{},"resources":{},"cloneIdentity":{}}
    for package in ("com.heavenburnsred", "com.heavenburnsred.seraph", "org.seraph.manager"):
        dump = run(adb, serial, "dumpsys package " + package)
        paths = [line[8:] for line in run(adb,serial,"pm path " + package).splitlines() if line.startswith("package:")]
        if not paths: raise ValueError("Package missing: " + package)
        apks = []
        for path in paths:
            if not re.fullmatch(r"/data/app/(?:[A-Za-z0-9_+=.~-]+/){1,3}(?:base|split_[A-Za-z0-9_.-]+)\.apk",path) or ".." in path:
                raise ValueError("Installed APK boundary")
            script = "set -eu\np=" + shlex.quote(path) + "\n[ -f \"$p\" ] && [ ! -L \"$p\" ]\nstat -c '%s|%Y|%i|%u|%a' \"$p\"\nsha256sum \"$p\"\n"
            lines=run(adb,serial,script,True).splitlines(); size,mtime,inode,uid,mode = lines[0].split("|")
            apks.append({"path":path,"bytes":int(size),"mtime":int(mtime),"inode":int(inode),"uid":int(uid),"mode":mode,"sha256":lines[1].split()[0]})
        fields = {}
        for name,pattern in {"uid":r"(?:userId|appId)=(\d+)","versionCode":r"versionCode=(\d+)","versionName":r"versionName=([^\s]+)",
                             "dataDir":r"dataDir=([^\s]+)","firstInstallTime":r"firstInstallTime=([^\n]+)","lastUpdateTime":r"lastUpdateTime=([^\n]+)"}.items():
            match=re.search(pattern,dump); fields[name]=match[1].strip() if match else None
        package_uids = run(adb, serial, "pm list packages -U " + package)
        uid_match = re.search(r"^package:" + re.escape(package) + r" uid:(\d+)$", package_uids, re.M)
        if uid_match is None: raise ValueError("Installed package UID unavailable: " + package)
        fields["uid"] = int(uid_match[1])
        fields["userState"]=[line.strip() for line in dump.splitlines() if re.match(r"\s*User 0:",line)]
        fields["apks"]=apks; result["packages"][package]=fields
    for package in ("com.heavenburnsred", "com.heavenburnsred.seraph"):
        base="/storage/emulated/0/Android/data/"+package+"/files"
        script="set -eu\nroot="+shlex.quote(base)+"\nfor part in com.unity.addressables UnityCache/Shared Sound; do\n"+\
            "if [ -d \"$root/$part\" ] && [ ! -L \"$root/$part\" ]; then find \"$root/$part\" -type f -print0 | xargs -0 -r -n 128 stat -c '%n|%s|%Y'; fi\ndone\n"
        entries=[]
        for line in run(adb,serial,script,True).splitlines():
            path,size,mtime=line.rsplit("|",2); relative=path.removeprefix(base+"/")
            if RESOURCE.fullmatch(relative): entries.append([relative,int(size),int(mtime)])
        entries.sort(); raw=json.dumps(entries,separators=(",",":"),ensure_ascii=True).encode()
        result["resources"][package]={"entries":entries,"count":len(entries),"bytes":sum(e[1] for e in entries),"metadataSha256":hashlib.sha256(raw).hexdigest()}
    script="set -eu\nfor dir in /data/user/0/com.heavenburnsred.seraph /data/user_de/0/com.heavenburnsred.seraph; do stat -c '%n|%u|%i' \"$dir\"; done\n"
    result["cloneIdentity"]["directories"] = run(adb,serial,script,True).splitlines()
    # This is the coexistence client's explicit SDK configuration, never an official account or save file.
    script="set -eu\nf=/data/user/0/com.heavenburnsred.seraph/files/seraph-sdk-client.json\nif [ -f \"$f\" ] && [ ! -L \"$f\" ]; then cat \"$f\"; fi\n"
    config = run(adb,serial,script,True).strip()
    if config:
        value=json.loads(config); selected="".join(str(value[k])+"\n" for k in ("instanceId","serverUrl","consumerKey","consumerSecret"))
        result["cloneIdentity"]["sdkScopeSha256"]=hashlib.sha256(selected.encode()).hexdigest()
        result["cloneIdentity"]["programFingerprint"] = value["clientFingerprint"]
    output.parent.mkdir(parents=True,exist_ok=True); output.write_text(json.dumps(result,indent=2)+"\n",encoding="utf-8")
    return {"snapshot":str(output),"officialApks":len(result["packages"]["com.heavenburnsred"]["apks"]),
            "officialResourceCount":result["resources"]["com.heavenburnsred"]["count"],
            "officialResourceMetadataSha256":result["resources"]["com.heavenburnsred"]["metadataSha256"]}

if __name__ == "__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--adb",type=Path,required=True);parser.add_argument("--serial",required=True);parser.add_argument("--output",type=Path,required=True)
    args=parser.parse_args(); print(json.dumps(snapshot(args.adb,args.serial,args.output),indent=2))
