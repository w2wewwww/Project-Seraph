"""Run typed production-runtime checks in a separate ARM64 executable, without touching the game."""
import argparse
import json
from pathlib import Path
import subprocess

ROOT=Path(__file__).resolve().parents[1]
def call(args):
    result=subprocess.run([str(item) for item in args],capture_output=True,timeout=180)
    if result.returncode:raise RuntimeError((result.stdout+result.stderr).decode("utf-8",errors="replace"))
    return result.stdout.decode("utf-8").strip()
def main():
    parser=argparse.ArgumentParser(description=__doc__);parser.add_argument("--output",type=Path,required=True);parser.add_argument("--serial",required=True);args=parser.parse_args()
    output=args.output.resolve()
    if output==ROOT or ROOT in output.parents:raise RuntimeError("Output must stay outside source")
    output.mkdir(parents=True,exist_ok=False)
    ndk=Path(r"E:\seraph-build-cache\android-toolchain\sdk\ndk\30.0.16248370");compiler=ndk/"toolchains/llvm/prebuilt/windows-x86_64/bin/clang++.exe"
    adb=[Path(r"E:\seraph-build-cache\android-assessment\tools\platform-tools\adb.exe"),"-s",args.serial]
    fixtures={}
    for name in ("runtime","collection","menu"):
        executable=output/(name+"-fixture");call([compiler,"--target=aarch64-linux-android28","-std=c++17","-O1","-Wall","-Wextra","-Wpedantic","-Werror","-Wno-missing-field-initializers","-fPIE","-pie","-static-libstdc++","-Wl,-z,max-page-size=16384",ROOT/("tests/"+name+"_fixture.cpp"),"-llog","-ldl","-o",executable])
        remote="/data/local/tmp/seraph-shopfix-"+name+"-fixture"
        call([*adb,"push",executable,remote])
        try:
            call([*adb,"shell","chmod","700",remote]);result=json.loads(call([*adb,"shell",remote]))
            if result["checks"]<40 or result["gameProcessTouched"] or result["gameplayVerified"]:raise RuntimeError("Runtime checks did not complete")
            fixtures[name]=result
        finally:call([*adb,"shell","rm","-f",remote])
    report={"checks":sum(item["checks"] for item in fixtures.values()),"fixtures":fixtures,"gameProcessTouched":False,"gameplayVerified":False}
    report["covered"]=["typed ARM64 bool/long/DateTime and six-argument save creation callbacks","observed source/final-origin isolation","unknown identity and disabled-group preservation","bounded active pack and sold-out rules","independent event/exchange/release decisions","score challenge permission follows active score scope while retaining native true results","static ARM64 encounter gate opens only for an active wave scope","pickup repository supplementation preserves the native predicate and source list","release object closeAt updates only for a matching active release override","custom wave challenge versus score-collection phases using the actual client's playable condition","custom wave period getter with original identity and source fallback","matching release close-field updates for inline consumers","live blocker preservation","native fixed-time scopes","server real time at new packet creation","unchanged queued timestamps","stale-clock rejection","GC roots released before reentrant shutdown","nonblocking behavior under competing game callbacks","instantiated generic list and predicate declarations","fresh list objects with original domain identities and purchase counters","automatic pool force-hide and draw-limit preservation","event predicate filtering and supplementation","manual shop item ownership and visibility","oversized or throwing collection fallback without leaked GC handles","independent season categories beyond two native tabs with the original shop identities","scheduled old-season selection and complete Unicode season names","pre-initialization season menu repair at ExchangeShopTopState.InitializeUI and CreateShopEntity","typed ARM64 TimeSpan/presenter and void/data callbacks","mixed multi-shop filtering without changing original lists","season menu rollback on unavailable interfaces, unknown native seasons, stale sources and reentrant shutdown","no managed calls after shutdown"]
    (output/"runtime-test-report.json").write_text(json.dumps(report,ensure_ascii=False,indent=2),encoding="utf-8");print(json.dumps(report,ensure_ascii=False,indent=2))
if __name__=="__main__":main()
