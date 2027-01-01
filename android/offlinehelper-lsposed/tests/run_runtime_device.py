"""Run the actual runtime with synthetic managed objects in an isolated ARM64 executable."""
import argparse
import json
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]


def call(arguments, timeout=120):
    result = subprocess.run([str(value) for value in arguments], stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=timeout)
    if result.returncode:
        raise RuntimeError(result.stdout.decode("utf-8", errors="replace") + result.stderr.decode("utf-8", errors="replace"))
    return result.stdout.decode("utf-8", errors="strict").strip()


def main():
    sys.stdout.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--serial", required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--adb", type=Path, default=Path(r"E:\seraph-build-cache\android-assessment\tools\platform-tools\adb.exe"))
    parser.add_argument("--ndk", type=Path, default=Path(r"E:\seraph-build-cache\android-toolchain\sdk\ndk\30.0.16248370"))
    args = parser.parse_args()
    output = args.output.resolve()
    if output == ROOT or ROOT in output.parents:
        raise RuntimeError("Runtime fixture output belongs outside source")
    output.mkdir(parents=True, exist_ok=False)
    compiler = args.ndk / "toolchains/llvm/prebuilt/windows-x86_64/bin/clang++.exe"
    executable = output / "runtime-fixture"
    call([compiler, "--target=aarch64-linux-android28", "-std=c++17", "-O1", "-Wall", "-Wextra", "-Wpedantic", "-Werror", "-ffp-contract=off",
          "-fPIE", "-pie", "-static-libstdc++", "-Wl,-z,max-page-size=16384", ROOT / "tests/runtime_fixture.cpp", "-llog", "-ldl", "-o", executable])
    remote = "/data/local/tmp/seraph-offlinehelper-runtime-fixture"
    adb = [args.adb, "-s", args.serial]
    call([*adb, "push", executable, remote])
    try:
        call([*adb, "shell", "chmod", "700", remote])
        result = json.loads(call([*adb, "shell", remote]))
        if result["unsupportedArcadeDeckCalls"] != 0 or result["checks"] < 80 or not result.get("specialDecksAndRoster"):
            raise RuntimeError("Runtime regression checks were not completed")
        result.update({"syntheticManagedCalls": True, "gameProcessTouched": False, "gameplayVerified": False,
                       "covered": ["negative-index special decks and context-only decks", "six-player second-team switching with shared 64-bit styles", "current roster excludes standby and ambiguous positions", "manager replacement and departed-player restoration", "full Unicode style names with surrogate pairs", "throwing arcade deckIndex regression", "missing and transient source deck", "64-bit style identity",
                                   "actual battle field synchronization", "delayed arcade readiness without settings changes", "settings changes during battle", "per-deck team precedence",
                                   "local endpoint isolation", "disable restoration with HP/DP damage ratio", "ordinary battle isolation", "inactive arcade isolation", "diagnostic snapshots"]})
        (output / "runtime-test-report.json").write_text(json.dumps(result, ensure_ascii=False, indent=2), encoding="utf-8")
        print(json.dumps({key: result[key] for key in ("checks", "unsupportedArcadeDeckCalls", "syntheticManagedCalls", "gameProcessTouched", "gameplayVerified", "covered")}, ensure_ascii=False, indent=2))
    finally:
        call([*adb, "shell", "rm", "-f", remote])


if __name__ == "__main__":
    main()
