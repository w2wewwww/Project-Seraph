"""Audit the emitted ARM64 isolated-child call graph; never runs the library."""
import argparse
import bisect
import hashlib
import json
from pathlib import Path
import re
import subprocess


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--objdump", required=True)
    parser.add_argument("--library", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    disassembly = subprocess.check_output(
        [args.objdump, "-d", "--demangle", str(args.library)], text=True, encoding="utf-8"
    )
    functions = {}
    current = None
    for line in disassembly.splitlines():
        header = re.match(r"^([0-9a-f]+) <(.+)>:$", line)
        if header:
            current = header.group(2)
            functions[current] = {"address": int(header.group(1), 16), "lines": []}
        elif current is not None:
            functions[current]["lines"].append(line)
    selected = [name for name in functions if "::child_prefix_probe(" in name]
    if len(selected) != 1:
        raise RuntimeError("Expected one emitted isolated child entry")
    allowed_fragments = ("::child_prefix_probe(", "::raw_write_wire(", "::raw_child_exit(")
    addresses = {value["address"]: name for name, value in functions.items()}
    ordered_addresses = sorted(addresses)
    visited = set()
    queue = selected[:]
    violations = []
    evidence = []
    while queue:
        name = queue.pop()
        if name in visited:
            continue
        visited.add(name)
        body = functions[name]["lines"]
        calls = []
        svc_count = 0
        for line in body:
            if re.search(r"\bsvc\b", line):
                svc_count += 1
            if re.search(r"\b(?:mrs|msr)\b.*(?:tpidr|tpidrro)", line, re.I):
                violations.append({"function": name, "instruction": line.strip(), "reason": "TLS access"})
            branch = re.search(r"\b(bl|blr|br|b(?:\.[a-z]+)?|cbz|cbnz|tbz|tbnz)\s+(.*)$", line)
            if not branch:
                continue
            instruction, target = branch.groups()
            # Test-bit branches also contain a hexadecimal bit index. The
            # branch address is the last numeric operand before its symbol.
            direct = re.findall(r"\b0x([0-9a-f]+)\b", target.split("<", 1)[0])
            target_address = int(direct[-1], 16) if direct else None
            position = bisect.bisect_right(ordered_addresses, target_address) - 1 if direct else -1
            target_name = addresses[ordered_addresses[position]] if position >= 0 else None
            # Local jumps are within the current function. A cross-function
            # branch/call may reach only the two direct-syscall child helpers.
            if target_name == name:
                continue
            calls.append(target)
            if target_name is None or not any(part in target_name for part in allowed_fragments):
                violations.append({"function": name, "instruction": line.strip(), "reason": "unreviewed child call/branch"})
            elif target_name not in visited:
                queue.append(target_name)
        evidence.append({"function": name, "address": hex(functions[name]["address"]),
                         "svc_instructions": svc_count, "calls": sorted(set(calls))})
    result = {
        "library": str(args.library),
        "sha256": hashlib.sha256(args.library.read_bytes()).hexdigest(),
        "architecture": "Android ARM64",
        "isolated_child_functions": evidence,
        "violations": violations,
        "passed": not violations and len(visited) == 3,
        "scope": "Emitted child call graph only; does not establish device seccomp, resource loading or future mmap safety",
    }
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(result, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(result, indent=2))
    return 0 if result["passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
