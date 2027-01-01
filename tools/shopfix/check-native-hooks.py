"""Reject exchange/calendar hooks whose IL2CPP native entry point is shared.

Run with the current client's dump.cs before deploying a rebuilt ShopFix.
The generated Interop signatures alone cannot expose native code folding.
"""

import argparse
from collections import defaultdict
from pathlib import Path
import re


def read_methods(dump):
    by_address = defaultdict(list)
    by_name = defaultdict(list)
    current_type = ""
    pending = None
    type_pattern = re.compile(
        r"^(?:(?:public|private|protected|internal|sealed|abstract|static|readonly|partial)\s+)*"
        r"(?:class|struct|interface|enum)\s+([A-Za-z0-9_.<>+`]+)"
    )
    for line in dump.open(encoding="utf-8-sig"):
        match = type_pattern.match(line)
        if match:
            current_type = match[1]
        match = re.search(r"// RVA: 0x([0-9a-fA-F]+)", line)
        if match:
            pending = int(match[1], 16)
            continue
        signature = line.strip()
        if pending is None or signature.startswith(("//", "[")):
            continue
        match = re.search(r"([A-Za-z0-9_`]+)\s*\(", signature)
        if match:
            identity = f"{current_type}::{match[1]}"
            by_address[pending].append(identity)
            by_name[identity].append(pending)
            pending = None
    return by_address, by_name


def check(dump, source):
    text = source.read_text(encoding="utf-8-sig")
    start = text.find("private static class ExchangeGate")
    end = text.find("private static class EventGate", start + 1)
    if start < 0 or end < 0:
        raise ValueError("ExchangeGate source boundaries were not found")
    # UI construction methods live in the global namespace. Audit every
    # literal Hook target, including those, rather than just Lily domain types.
    hooks = [(type_name.removeprefix("Lily.").removeprefix("DeltaComm."), method_name) for type_name, method_name in
             re.findall(r'Hook\("([^"\n]+)"\s*,\s*"([^"\n]+)"', text[start:end])]
    if not hooks:
        raise ValueError("No exchange hooks were found")
    # Release verdict hooks are shared with EventGate. Include them so an old
    # global time getter cannot bypass the exchange-specific audit.
    release_methods = re.findall(
        r'AccessTools\.Method\(MetadataCache\.TypeByName\("Lily\.DomainRelease"\)'
        r'\s*(?:\?\?\s*MetadataCache\.TypeByName\("DomainRelease"\))?\s*,\s*"([^"\n]+)"',
        text,
    )
    hooks = list(dict.fromkeys(hooks + [("DomainRelease", name) for name in release_methods]))
    by_address, by_name = read_methods(dump)
    errors = []
    for type_name, method_name in hooks:
        name = f"{type_name}::{method_name}"
        addresses = by_name[name]
        if len(addresses) != 1 or addresses[0] == 0:
            errors.append(f"{name}: missing, overloaded or non-native target")
            continue
        address = addresses[0]
        aliases = by_address[address]
        if len(aliases) != 1:
            errors.append(
                f"{name}: native RVA 0x{address:x} is shared by {len(aliases)} methods; "
                + ", ".join(aliases[:6])
            )
        else:
            print(f"OK {name} RVA 0x{address:x}")
    if errors:
        raise ValueError("\n".join(errors))
    print(f"Native exchange hook checks passed: {len(hooks)}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("dump", type=Path)
    parser.add_argument("--source", type=Path, default=Path(__file__).with_name("ShopFix.cs"))
    arguments = parser.parse_args()
    try:
        check(arguments.dump, arguments.source)
    except (OSError, ValueError) as error:
        parser.exit(1, f"Native exchange hook check failed: {error}\n")


if __name__ == "__main__":
    main()
