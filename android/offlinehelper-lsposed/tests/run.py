"""Run meaningful host policy/lifetime/rollback tests; these do not prove game injection."""
from datetime import datetime, timezone
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]


def run(arguments, env):
    result = subprocess.run([str(item) for item in arguments], text=True, encoding="utf-8", errors="replace", env=env,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120)
    if result.returncode:
        print(result.stdout, file=sys.stderr)
        raise RuntimeError(f"{Path(arguments[0]).name} failed ({result.returncode})")
    return result.stdout.strip()


def corpus():
    seed = "SERAPH-OH/1\nenabled=0\norigin=http://127.0.0.1:18443\nstats=0\nsp=0\ndungeon=0\narcade=0\narcadeOverride=0\npower=1500\nendurance=1500\n"
    row = "row=0,0,1234567890123,1,10000,8000,500,501,502,503,504,505\n"
    cases = [("default",seed,True),("row_64bit_id",seed+row,True),("no_final_newline",seed[:-1],True),
             ("same_style_other_deck",seed+row+row.replace("row=0,0,","row=1,0,"),True),
             ("max_style_id",seed+row.replace("1234567890123","9223372036854775807"),True),
             ("different_local_path",seed.replace("18443","18443/api"),True),
             ("case_and_default_port",seed.replace("http://127.0.0.1:18443","HTTP://LOCALHOST/path"),True)]
    replacements = {
        "version":("SERAPH-OH/1","SERAPH-OH/2"),"unknown":("power=1500","mystery=0"),"duplicate_key":("power=1500","enabled=1"),
        "missing_key":("stats=0\n",""),"boolean":("enabled=0","enabled=2"),"negative":("power=1500","power=-1"),
        "plus":("power=1500","power=+1"),"leading_zero":("power=1500","power=01"),"overflow":("power=1500","power=2147483648"),
        "sp_mode":("sp=0","sp=3"),"power_bound":("power=1500","power=1000001"),"endurance_bound":("endurance=1500","endurance=1000001"),
        "remote":("127.0.0.1:18443","official.example"),"userinfo":("127.0.0.1:18443","127.0.0.1:18443@official.example"),
        "host_suffix":("127.0.0.1:18443","localhost.evil:18443"),"query":("18443","18443/?x=1"),"fragment":("18443","18443/#x"),
        "port_zero":("18443","0"),"bad_port":("18443","65536"),"ipv6_zone":("127.0.0.1:18443","[::1%25zone]:18443"),
        "nul":("origin=http","origin=\0http"),"crlf":("\n","\r\n"),"blank_line":("stats=0\n","stats=0\n\n"),
    }
    cases += [(name,seed.replace(before,after),False) for name,(before,after) in replacements.items()]
    row_replacements = {
        "deck_overflow":("row=0,0,","row=2147483648,0,"),"position_bound":("row=0,0,","row=0,6,"),
        "style_overflow":("1234567890123","9223372036854775808"),"enabled_without_id":("1234567890123","0"),
        "dp_zero":(",10000,8000,",",0,8000,"),"hp_bound":(",10000,8000,",",10000,10000001,"),
        "stat_bound":(",500,501,",",1000001,501,"),"row_extra_column":("504,505\n","504,505,0\n"),
        "row_missing_column":("504,505\n","504\n"),"trailing_comma":("504,505\n","504,505,\n"),
    }
    cases += [(name,seed+row.replace(before,after),False) for name,(before,after) in row_replacements.items()]
    cases += [("duplicate_style",seed+row+row.replace("row=0,0,","row=0,1,"),False),
              ("duplicate_position",seed+row+row.replace("1234567890123","987654321"),False),
              ("length_bound",seed+"x"*65537,False)]
    cases += [("signed_deck_"+str(deck),seed+row.replace("row=0,0,",f"row={deck},0,"),True) for deck in (-1,-10,-11,-18,-19,-30,-34,-35,-38,-40,24)]
    cases += [("signed_deck_bad_"+deck,seed+row.replace("row=0,0,",f"row={deck},0,"),False) for deck in ("-0","-01","-2147483648","-2147483649","+1")]
    cases += [("same_style_two_special_decks",seed+row.replace("row=0,0,","row=-10,0,")+row.replace("row=0,0,","row=-11,0,"),True)]
    maximum = seed+"".join(f"row={deck},{position},{position+1},1,1,1,0,0,0,0,0,0\n" for deck in range(64) for position in range(6))
    cases += [("384_rows",maximum,True),("385_rows",maximum+row,False)]
    cases += [("65_distinct_decks",seed+"".join(f"row={deck},0,1,1,1,1,0,0,0,0,0,0\n" for deck in range(65)),False)]
    return cases


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output",type=Path)
    args=parser.parse_args()
    output=(args.output or Path(r"E:\seraph-build-cache\android-lsposed-offlinehelper\tests")/datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")).resolve()
    if output==ROOT or ROOT in output.parents:raise RuntimeError("Host test output belongs outside source")
    output.mkdir(parents=True,exist_ok=False)
    compiler=Path(r"E:\seraph-build-cache\llvm-mingw\llvm-mingw-20261202-ucrt-x86_64\bin\clang++.exe")
    jdk=Path(r"E:\seraph-build-cache\android-toolchain\jdk\bin")
    env=os.environ.copy();env["PATH"]=str(compiler.parent)+os.pathsep+str(jdk)+os.pathsep+env.get("PATH","")
    executable=output/"native-fixture.exe"
    run([compiler,"-std=c++17","-O2","-Wall","-Wextra","-Wpedantic","-Werror","-ffp-contract=off","-pthread","-I",ROOT/"native",ROOT/"tests/native_fixture.cpp","-o",executable],env)
    native_result=run([executable],env)
    classes=output/"java";classes.mkdir()
    java_sources=[ROOT/"src/org/seraph/offlinehelper"/name for name in ("ConfigModel.java","ConfigRepository.java","PanelEditor.java")]
    run([jdk/"javac.exe","--release","8","-encoding","UTF-8","-d",classes,*java_sources,ROOT/"tests/ConfigModelTest.java",ROOT/"tests/PanelWorkflowTest.java"],env)
    java_base=[jdk/"java.exe","-cp",classes,"org.seraph.offlinehelper.ConfigModelTest"]
    java_result=run(java_base,env)
    panel_result=run([jdk/"java.exe","-cp",classes,"org.seraph.offlinehelper.PanelWorkflowTest"],env)
    cases=corpus();case_root=output/"config-corpus";case_root.mkdir();files=[]
    for name,text,_ in cases:
        path=case_root/(name+".txt");path.write_bytes(text.encode("utf-8"));files.append(path)
    expected=["ACCEPT" if accepted else "REJECT" for _,_,accepted in cases]
    native_cases=run([executable,*files],env).splitlines();java_cases=run([*java_base,*files],env).splitlines()
    if native_cases!=expected or java_cases!=expected:
        mismatches=[{"case":cases[index][0],"expected":value,"native":native_cases[index] if index<len(native_cases) else None,"java":java_cases[index] if index<len(java_cases) else None} for index,value in enumerate(expected) if index>=len(native_cases) or index>=len(java_cases) or native_cases[index]!=value or java_cases[index]!=value]
        raise RuntimeError(json.dumps(mismatches,indent=2))
    report={"native":native_result,"java":java_result,"panelWorkflow":panel_result,"sharedConfigCases":len(cases),"nativeJavaConfigParity":True,
            "testedBoundaries":["local origin isolation","actual request origin readback with source identity, preserved path/query and origin spoof rejection","pointer-width opaque GC handle create/readback/free and failed-root cleanup","64-bit style identity and duplicate rows","numeric overflow and payload size","damage ratio and no revive","float32 arcade arithmetic","exact method shape and shared code refusal","hook failure rollback including rollback failure","shutdown admission, draining and reentrant epoch invalidation","ARM64 pure branch/literal veneers, ownership, cycles and address overflow","actual readable/executable page mapping boundaries","client hook stub ownership, duplicate hooks, failure retry and concurrency","bounded ELF public exports, SysV/GNU hash tables and malformed declarations"],
            "panelWorkflowBoundaries":["late legacy migration without saving unreadable defaults","game-owned settings never overwritten by legacy polling","atomic storage/runtime rollback","invalid numeric drafts do not partially apply","team drafts persist independently","partial team capture and 64-bit identity","disable all bypasses invalid drafts","battle values preserve all team rows"],
            "androidUiVerified":False,"deviceInjectionVerified":False,"gameFeaturesVerified":False,"output":str(output)}
    (output/"test-report.json").write_text(json.dumps(report,ensure_ascii=False,indent=2),encoding="utf-8")
    print(json.dumps(report,ensure_ascii=False,indent=2))


if __name__=="__main__":main()
