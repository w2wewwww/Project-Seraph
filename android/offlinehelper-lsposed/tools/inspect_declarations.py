"""Stream selected IL2CPP Dumper declarations; never execute or package game code."""
import argparse
import bisect
import json
from pathlib import Path
import re

TARGETS = {
    "BattleCharacterData", "BattlePlayerData", "BattleCharacterDataManager", "BattleModule",
    "BattleState", "DomainCharacterSlot", "DomainArcadeCharacterSlot", "DomainCard",
    "DomainArcadePartyStatus", "DomainArcadeRepository", "DomainArcadeStatus", "DomainArcadeStage",
    "DomainExpedition", "DomainExpeditionRepository", "Domain", "UserCurrentExpedition", "UserData",
    "UWRServerRequest", "AbilityType", "ArcadeState", "ExpeditionState", "Team",
    "IDomainCharacterSlot", "IDomainSkill", "IBattleSkill", "ISpecialStatus", "CachedProperty",
    "UserDataTable", "DomainDeck", "DomainDeckSlot", "DomainDeckRepository", "DomainCharacterStatusBase",
    "DomainWildArea", "PrevPlayerStatus", "PartyState", "PartyStateContext", "DomainDeckBase",
}


def inspect(source):
    images, rows, namespace, active, last_rva = [], {}, "", None, None
    image_pattern = re.compile(r"// Image \d+: (.+) - (\d+)")
    class_pattern = re.compile(r"^(?:public|private|internal).*?\b(?:class|struct|enum|interface) ([A-Za-z0-9_]+)(?=[\s`<:])(?:`\d+|<[^>]*>)?.*TypeDefIndex: (\d+)")
    with source.open(encoding="utf-8-sig") as stream:
        for number, line in enumerate(stream, 1):
            match = image_pattern.match(line)
            if match:
                images.append((int(match[2]), match[1]))
            if line.startswith("// Namespace:"):
                namespace, active, last_rva = line.split(":", 1)[1].strip(), None, None
            match = class_pattern.search(line)
            if match:
                name, index = match[1], int(match[2])
                active = None
                if name in TARGETS:
                    full_name = namespace + "." + name
                    assembly = images[bisect.bisect_right([item[0] for item in images], index) - 1][1]
                    active = {"assembly": assembly, "line": number, "declaration": line.strip(), "members": [], "entries": []}
                    rows[full_name] = active
            entry = re.search(r"// RVA: (0x[0-9A-Fa-f]+)", line)
            if active is not None and entry:
                last_rva = int(entry[1], 16)
            if active is not None and line.startswith("\t") and not line.lstrip().startswith("//"):
                member = line.split("//", 1)[0].strip()
                if member and member not in ("{", "}") and not member.startswith("["):
                    active["members"].append(member)
                    if "(" in member and (member.endswith("{ }") or member.endswith(";")):
                        active["entries"].append({"declaration": member, "rva": last_rva, "line": number})
                        last_rva = None
    return rows


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("dump", type=Path)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    rows = inspect(args.dump)
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(rows, ensure_ascii=False, indent=2), encoding="utf-8")
    print(f"Selected {len(rows)} declarations -> {args.output}")


if __name__ == "__main__":
    main()
