"""Check production parsers with boundary cases and captured read-only phone responses."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys

ROOT=Path(__file__).resolve().parents[1]
def run(args,env):
    result=subprocess.run([str(item) for item in args],capture_output=True,text=True,encoding="utf-8",errors="replace",env=env)
    if result.returncode:raise RuntimeError(result.stdout+result.stderr)
    return result.stdout.strip()
def main():
    parser=argparse.ArgumentParser(description=__doc__);parser.add_argument("--output",type=Path,required=True);parser.add_argument("--api",type=Path);args=parser.parse_args()
    output=args.output.resolve()
    if output==ROOT or ROOT in output.parents:raise RuntimeError("Test output must stay outside source")
    output.mkdir(parents=True,exist_ok=False)
    compiler=Path(r"E:\seraph-build-cache\llvm-mingw\llvm-mingw-20261202-ucrt-x86_64\bin\clang++.exe")
    jdk=Path(r"E:\seraph-build-cache\android-toolchain\jdk\bin");env=os.environ.copy();env["PATH"]=str(compiler.parent)+os.pathsep+str(jdk)+os.pathsep+env.get("PATH","")
    classes=output/"java";classes.mkdir();java=ROOT/"src/org/seraph/shopfix"
    run([jdk/"javac.exe","--release","8","-encoding","UTF-8","-d",classes,java/"Json.java",java/"ScopeParser.java",ROOT/"tests/ScopeParserTest.java"],env)
    wires=output/"wire";arguments=[jdk/"java.exe","-Dfile.encoding=UTF-8","-Dsun.stdout.encoding=UTF-8","-Dsun.stderr.encoding=UTF-8","-cp",classes,"org.seraph.shopfix.ScopeParserTest"]
    if args.api:arguments.extend([args.api,wires])
    java_result=run(arguments,env)
    executable=output/"scope-fixture.exe";run([compiler,"-std=c++17","-O2","-Wall","-Wextra","-Wpedantic","-Werror",ROOT/"tests/scope_fixture.cpp","-o",executable],env)
    native_result=run([executable,*sorted(wires.glob("*.txt"))] if args.api else [executable],env)
    report={"java":java_result,"native":native_result,"phoneResponsesReadOnly":bool(args.api),"gameProcessTouched":False,"gameplayVerified":False}
    (output/"parser-test-report.json").write_text(json.dumps(report,ensure_ascii=False,indent=2),encoding="utf-8");print(json.dumps(report,ensure_ascii=False,indent=2))
if __name__=="__main__":main()
