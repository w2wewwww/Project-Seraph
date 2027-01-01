"""Audit the selected Android declarations and static native-entry uniqueness, without loading the game."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import sys
sys.dont_write_bytecode = True
from inspect_declarations import inspect


def targets():
    result = []
    def add(group, klass, method, parameters=()):
        result.append((group, klass, method, tuple(parameters)))
    battle = "Lily.Battle."
    add("core",battle+"BattleCharacterDataManager","CreateBattlePlayerData",("IDomainCharacterSlot","Team","int"))
    add("core",battle+"BattleCharacterDataManager","Dispose")
    for method in ("CreateCharacterDataManager","OnStateBegin","OnStateEnd","Dispose"):
        add("core",battle+"BattleModule",method)
    add("core",battle+"BattleModule","InitLogicForHeadless",("BattleCharacterViewManager",))
    add("core",battle+"BattleState","OnStateEnd")
    add("stats","Lily.DomainCharacterSlot","CalcSlotParameter",("AbilityType","DomainCard","bool","bool"))
    add("stats","Lily.DomainArcadeCharacterSlot","CalcSlotParameter",("AbilityType","DomainCard"))
    for method in ("power","dexterity","toughness","spirit","wisdom","luck"):
        add("stats","Lily.DomainArcadeCharacterSlot","get_"+method)
        add("stats",battle+"BattlePlayerData",method.capitalize())
    add("stats",battle+"BattlePlayerData","get_maxHp")
    add("stats",battle+"BattlePlayerData","get_maxDp")
    add("sp",battle+"BattleCharacterData","GetConsumeSp",("IDomainSkill",))
    add("sp",battle+"BattleCharacterData","GetConsumeSp",("IDomainSkill","ref HashSet<ISpecialStatus>"))
    add("sp",battle+"BattleCharacterData","GetSelectedConsumeSp",("IBattleSkill",))
    add("sp",battle+"BattleCharacterData","PreConsumeSp",("IDomainSkill",))
    add("sp",battle+"BattleCharacterData","ConsumeSp")
    add("sp",battle+"BattlePlayerData","get_maxSp")
    add("sp",battle+"BattleCharacterData","get_sp")
    add("sp",battle+"BattleCharacterData","ResetXp")
    add("sp",battle+"BattleCharacterData","ResetXpByCharacterStatus",("DomainCharacterStatusBase",))
    add("sp",battle+"BattleCharacterData","ResetXpByWildAreaStatus",("DomainWildArea",))
    add("sp",battle+"BattleCharacterData","ResetXpByWildAreaStatusV2",("DomainWildArea","DomainCharacterStatusBase"))
    add("sp",battle+"BattleCharacterData","ResetXpByPrevCharacterStatus",("PrevPlayerStatus",))
    add("dungeon","Lily.DomainExpedition","ConsumeExpeditionCost",("int",))
    add("dungeon","fbschema.UserCurrentExpedition","setCost",("int",))
    add("arcade","Lily.DomainArcadePartyStatus","CalculateParameter",("int","AbilityType","bool"))
    add("arcade","Lily.DomainArcadePartyStatus","get_attackParameter")
    add("arcade","Lily.DomainArcadePartyStatus","get_defenseParameter")
    add("party", "Lily.PartyState", "OnStateBegin")
    add("party", "Lily.PartyState", "OnStateEnd")
    return result


def signature(declaration):
    match = re.search(r"\b([\w]+)\((.*?)\)",declaration)
    if not match:return None
    parameters=[]
    if match[2].strip():
        for parameter in match[2].split(","):
            text=parameter.split("=",1)[0].strip()
            parameters.append(text.rsplit(" ",1)[0])
    return match[1],tuple(parameters)


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("dump",type=Path)
    parser.add_argument("--output",type=Path,required=True)
    parser.add_argument("--require-native-entries",action="store_true")
    args=parser.parse_args()
    declarations=inspect(args.dump)
    results=[]; entries={};problems=[]
    for group,klass,method,parameters in targets():
        actual=declarations.get(klass)
        matching=[] if actual is None else [entry for entry in actual["entries"] if signature(entry["declaration"])==(method,parameters)]
        label=f"{klass}.{method}({','.join(parameters)})"
        row={"group":group,"target":label,"matches":len(matching)}
        if len(matching)!=1:
            problems.append(label+": missing or ambiguous declaration")
        else:
            entry=matching[0]; row.update({"assembly":actual["assembly"],"line":entry["line"],"declaration":entry["declaration"],"staticRvaForAuditOnly":None if entry["rva"] is None else hex(entry["rva"])})
            if entry["rva"]:
                if entry["rva"] in entries:problems.append(label+": shared static entry with "+entries[entry["rva"]])
                entries[entry["rva"]]=label
            elif args.require_native_entries:
                problems.append(label+": native entry absent from this static dump")
        results.append(row)
    helper_requirements={
        "HTTPComm.UWRServerRequest":["public static string BaseUri;"],
        "Lily.DomainArcadeRepository":["public readonly DomainArcadeStatus status;","public readonly DomainArcadePartyStatus partyStatus;"],
        "Lily.Battle.BattlePlayerData":["private readonly IDomainCharacterSlot domainSlot;","private readonly long <defaultMaxHp>k__BackingField;","private readonly long <defaultMaxDp>k__BackingField;","private readonly int <initialSp>k__BackingField;"],
        "fbschema.UserDataTable":["public UserCurrentExpedition get_currentExpedition() { }"],
        "Lily.DomainDeck":["public IDomainCharacterSlot GetUsingCharacterSlot(int slotIndex) { }"],
        "Lily.DomainDeckBase":["public readonly int deckIndex;"],
        "Lily.DomainCard":["public string get_extendedName() { }"],
        "Lily.DomainDeckRepository":["public List<int> GetCreatedDeckIndexList() { }"],
        "Lily.PartyState":["private PartyStateContext partyStateContext;"],
        "Lily.PartyStateContext":["public readonly List<DomainDeck> displayableDecks;"],
        "Lily.Battle.BattleCharacterDataManager":["public List<BattleCharacterData> get_playerList() { }"],
    }
    for klass,members in helper_requirements.items():
        actual=declarations.get(klass)
        for member in members:
            if not actual or member not in actual["members"]:problems.append(klass+": missing reader declaration "+member)
    with args.dump.open("rb") as stream:digest=hashlib.file_digest(stream,"sha256").hexdigest()
    report={"dump":str(args.dump.resolve()),"dumpSha256":digest,"hookTargets":len(results),"distinctStaticEntries":len(entries),
            "problems":problems,"targets":results,"staticOnly":True,"runtimeAbiVerified":False,"deviceInjectionVerified":False}
    args.output.parent.mkdir(parents=True,exist_ok=True)
    args.output.write_text(json.dumps(report,ensure_ascii=False,indent=2),encoding="utf-8")
    print(json.dumps({key:report[key] for key in ("hookTargets","distinctStaticEntries","problems","staticOnly","runtimeAbiVerified")},ensure_ascii=False,indent=2))
    if problems:raise SystemExit(1)


if __name__=="__main__":main()
