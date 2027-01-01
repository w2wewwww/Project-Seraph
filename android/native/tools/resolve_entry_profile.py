"""Resolve assessed ARM64 codegen module/method slots by metadata declarations, without execution."""
from __future__ import annotations
import argparse
import hashlib
import json
import re
import struct
import zipfile
from pathlib import Path
from elf_arm64 import Arm64Elf, ElfError
from inspect_metadata import MetadataV31, METHOD_RECORD

MODULE = re.compile(r'("([^"\n]+\.dll)",\s*)(0x[0-9a-f]+),\s*(0x[0-9a-f]+),\s*(0x[0-9a-f]+),\s*(\d+)u')
METHOD = re.compile(r'\{\s*(\d+),\s*"([^"]*)",\s*"([^"]*)",\s*(nullptr|"[^"]*"),\s*"([^"]*)",\s*"([^"]*)",\s*'
                    r'(0x[0-9a-f]+)u,\s*(\d+)u,\s*(0x[0-9a-f]+)u,\s*(0x[0-9a-f]+|0)u,\s*(0x[0-9a-f]+|0),\s*'
                    r'\{\{?([0-9a-fx,\s]*)\}\}?,\s*(true|false)\s*\}', re.S)
FILES = ("native_entries_profile.h", "api_redirect_profile.h", "sdk_gate_profile.h", "moderation_profile.h",
         "prologue_diagnostic_profile.h", "start_diagnostic_profile.h")

def input_bytes(root: Path) -> tuple[bytes, bytes]:
    found = {}
    for apk in sorted(root.glob('*.apk')):
        with zipfile.ZipFile(apk) as archive:
            for member in ('lib/arm64-v8a/libil2cpp.so', 'assets/bin/Data/Managed/Metadata/global-metadata.dat'):
                if member not in archive.namelist(): continue
                if member in found: raise ValueError('Duplicate native/metadata input')
                found[member] = archive.read(member)
    if len(found) != 2: raise ValueError('Complete native/metadata APK set required')
    return found['lib/arm64-v8a/libil2cpp.so'], found['assets/bin/Data/Managed/Metadata/global-metadata.dat']

def version_identity(root: Path) -> dict:
    import sys
    sys.path.insert(0, str(Path(__file__).resolve().parents[2] / 'packaging'))
    from axml import Manifest
    with zipfile.ZipFile(root / 'base.apk') as archive:
        return Manifest(archive.read('AndroidManifest.xml')).identity()

class Resolver:
    def __init__(self, elf: bytes, metadata: bytes):
        self.elf = Arm64Elf(elf); self.metadata = MetadataV31(metadata)
        self.types = {(self.metadata.type_images[i], self.metadata.full_name(i)): i for i in range(len(self.metadata.raw_types))}
        self.modules = {}
    def module(self, name: str) -> dict:
        if name in self.modules:
            return self.modules[name]
        candidates = []
        encoded = name.encode() + b"\0"; locations = set(); cursor = 0
        while True:
            offset = self.elf.data.find(encoded, cursor)
            if offset < 0:
                break
            for segment in self.elf.segments:
                if segment.kind == 1 and segment.offset <= offset and offset + len(encoded) <= segment.offset + segment.file_size:
                    locations.add(segment.address + offset - segment.offset)
            cursor = offset + len(encoded)
        for address, (kind, symbol, addend) in self.elf.relocations.items():
            if kind != self.elf.RELATIVE or symbol or addend not in locations:
                continue
            try:
                count = self.elf.u32(address + 8); table = self.elf.pointer(address + 16)
                if not 0 < count <= 200000:
                    continue
                self.elf.file_offset(table, count * 8)
                candidates.append({"name": name, "rva": address, "nameRva": addend, "tableRva": table, "count": count})
            except ElfError:
                continue
        if len(candidates) != 1:
            raise ValueError(f"Module {name} has {len(candidates)} valid codegen candidates")
        self.modules[name] = candidates[0]; return candidates[0]
    def method(self, assembly: str, namespace: str, klass: str, nested: str | None, name: str, params: int) -> dict:
        fullname = (namespace + "." if namespace else "") + klass + ("/" + nested if nested else "")
        index = self.types.get((assembly, fullname))
        if index is None:
            raise ValueError(f"Missing declaration {assembly}:{fullname}")
        description = self.metadata.describe(index, [name])
        methods = [m for m in description["methods"] if m["name"] == name and m["parameter_count"] == params]
        if len(methods) != 1:
            raise ValueError(f"Ambiguous declaration {assembly}:{fullname}.{name}")
        method = methods[0]; module = self.module(assembly); rid = int(method["metadata_token"], 16) & 0xFFFFFF
        if not 0 < rid <= module["count"]:
            raise ValueError("Method RID outside module slots")
        rva = self.elf.pointer(module["tableRva"] + (rid - 1) * 8)
        if rva and not self.elf.executable(rva, 16):
            raise ValueError("Method entry is not executable ARM64")
        method.update(assembly=assembly, fullName=fullname, rva=rva, prefix=self.elf.read(rva, 16).hex() if rva else "0" * 32)
        return method

def resolve(source: Path, target: Path, profile_root: Path, output: Path) -> dict:
    old = Resolver(*input_bytes(source)); new = Resolver(*input_bytes(target))
    old_identity, new_identity = version_identity(source), version_identity(target)
    output.mkdir(parents=True, exist_ok=False)
    files = {name: (profile_root / name).read_text(encoding="utf-8") for name in FILES}
    module_names = [m[2] for m in MODULE.finditer(files[FILES[0]])]
    module_names += ["GGLSequences.dll", "WFS.Gamelib.Moderation.dll"]
    methods, token_maps, rva_maps = [], {}, {}
    for filename, text in files.items():
        def module_replace(match):
            actual = new.module(match[2])
            expected = old.module(match[2])
            if tuple(int(match[i], 16 if i != 6 else 10) for i in (3, 4, 5, 6)) != (
                    expected["rva"], expected["nameRva"], expected["tableRva"], expected["count"]):
                raise ValueError("Original module profile mismatch: " + match[2])
            return f'{match[1]}0x{actual["rva"]:x}, 0x{actual["nameRva"]:x}, 0x{actual["tableRva"]:x}, {actual["count"]}u'
        text = MODULE.sub(module_replace, text)
        def method_replace(match):
            mod = int(match[1]); assembly = "WFS.Gamelib.Payment.dll" if filename == "sdk_gate_profile.h" else module_names[mod]; ns, klass = match[2], match[3]
            nested = None if match[4] == "nullptr" else match[4][1:-1]
            method, label, params = match[5], match[6], int(match[8])
            a = old.method(assembly, ns, klass, nested, method, params); b = new.method(assembly, ns, klass, nested, method, params)
            if (int(a["metadata_token"], 16), int(a["flags"], 16), int(a["implementation_flags"], 16)) != tuple(int(match[i], 16) for i in (7,9,10)):
                raise ValueError("Original method declaration profile mismatch: " + label)
            # Declaration-only entries deliberately have no RVA. All real entries must match the assessed original.
            real = int(match[11], 16) != 0
            if real and (a["rva"] != int(match[11], 16) or bytes.fromhex(a["prefix"]) != bytes(int(v,16) for v in match[12].replace("\n", "").split(",") if v.strip())):
                raise ValueError("Original method entry profile mismatch: " + label)
            fields = ("parameter_count", "flags", "implementation_flags", "static", "abstract", "generic", "return_type_name_when_directly_mapped")
            if any(a[k] != b[k] for k in fields) or [p["type_name_when_directly_mapped"] for p in a["parameters"]] != [p["type_name_when_directly_mapped"] for p in b["parameters"]]:
                raise ValueError("Method declaration ABI changed: " + label)
            token_maps.setdefault(filename, {})[int(match[7], 16)] = int(b["metadata_token"], 16)
            rva_maps.setdefault(filename, {})[a["rva"]] = b["rva"]
            rva = b["rva"] if real else 0; prefix = b["prefix"] if real else "0" * 32
            if real and not rva:
                raise ValueError("Concrete method became declaration-only: " + label)
            methods.append({"file": filename, "label": label, "old": a, "new": b, "declarationAbiEqual": True})
            octets = ",".join("0x" + prefix[i:i+2] for i in range(0,32,2))
            return ('{' + f'{mod}, "{ns}", "{klass}", {match[4]}, "{method}", "{label}", '
                    f'{b["metadata_token"]}u, {params}u, {b["flags"]}u, {b["implementation_flags"]}u, 0x{rva:x}, '
                    + '{{' + octets + '}}, ' + match[13] + '}')
        text = METHOD.sub(method_replace, text)
        text = text.replace(old.elf.build_id, new.elf.build_id).replace(old.elf.sha256, new.elf.sha256).replace(old.metadata.sha256, new.metadata.sha256)
        text = text.replace(f"{old_identity['versionName']} / {old_identity['versionCode']}", f"{new_identity['versionName']} / {new_identity['versionCode']}")
        # Assertions reference other methods from the entry array rather than repeating a literal MethodProfile.
        if filename in ("prologue_diagnostic_profile.h", "start_diagnostic_profile.h"):
            by_label = {m["label"]: m for m in methods if m["file"] == "native_entries_profile.h"}
            label = ("WFS.Gamelib.Payment/GreeGameLib.PaymentImplAndroid.setConfig" if filename.startswith("prologue") else "HTTPComm/HTTPComm.SignatureProvider.Verify")
            entry = by_label[label]
            text = re.sub(re.escape(entry["old"]["metadata_token"])+r"u\b", entry["new"]["metadata_token"]+"u", text)
            text = text.replace(f'0x{entry["old"]["rva"]:x}', f'0x{entry["new"]["rva"]:x}')
        (output / filename).write_text(text, encoding="utf-8")
    # Pin the exported lifecycle observer independently of the managed method table.
    old_symbols, new_symbols = old.elf.symbols(), new.elf.symbols()
    runtime = ['#pragma once', '#include <cstdint>', 'namespace seraph::runtime_profile {',
               f'inline constexpr const char* kBuildId = "{new.elf.build_id}";']
    exports = []
    for name, constant, size in (("il2cpp_init", "kInit", 32), ("il2cpp_init_utf16", "kInitUtf16", 32), ("il2cpp_shutdown", "kShutdown", 4)):
        a, b = old_symbols[name][0], new_symbols[name][0]
        if not old.elf.executable(a, size) or not new.elf.executable(b, size):
            raise ValueError("Lifecycle export is not executable")
        octets = new.elf.read(b, size)
        exports.append({"name": name, "oldRva": a, "newRva": b, "prefix": octets.hex()})
        runtime += [f'inline constexpr std::uintptr_t {constant} = 0x{b:x};',
                    f'inline constexpr unsigned char {"kUtf16Bytes" if constant == "kInitUtf16" else constant+"Bytes"}[{size}] = {{' +
                    ','.join(f'0x{v:02x}' for v in octets) + '};']
    runtime += ['} // namespace seraph::runtime_profile']
    (output / "runtime_init_profile.h").write_text('\n'.join(runtime) + '\n', encoding="utf-8")
    template = (profile_root / "resource_gate_profile.h").read_text(encoding="utf-8")
    pattern = re.compile(r'\{"([^"]+)",\s*("[^"]+"|catalog_resource::k(?:Hash|Binary)Member\.data\(\)),\s*\d+,\s*"[a-f0-9]{64}",\s*(?:true|false),\s*(?:"[a-f0-9]{40}"|nullptr)\}')
    inputs = []
    def replace_input(match):
        label, member = match[1], match[2]
        path = member[1:-1] if member.startswith('"') else 'assets/assetpack/aa/catalog.' + ('hash' if 'Hash' in member else 'bin')
        found = []
        for apk in sorted(target.glob('*.apk')):
            with zipfile.ZipFile(apk) as archive:
                if path in archive.namelist():
                    data = archive.read(path); stored = archive.getinfo(path).compress_type == zipfile.ZIP_STORED; found.append((data, stored))
        if len(found) != 1:
            raise ValueError("Required native/resource input count: " + path)
        data, stored = found[0]; digest = hashlib.sha256(data).hexdigest()
        build = (new.elf.build_id if label == "libil2cpp.so" else Arm64Elf(data).build_id) if label.endswith('.so') else None
        inputs.append({"label": label, "member": path, "bytes": len(data), "sha256": digest, "stored": stored, "buildId": build})
        return '{' + f'"{label}", {member}, {len(data)},\n     "{digest}", {str(stored).lower()}, ' + (json.dumps(build) if build else 'nullptr') + '}'
    template, count = pattern.subn(replace_input, template)
    if count != 6:
        raise ValueError("Resource input template must cover all six pinned inputs")
    template = re.sub(r'kVersion\s*=\s*"[^"]*"', lambda _: 'kVersion = ' + json.dumps(new_identity['versionName']), template)
    template = re.sub(r'kVersionCode\s*=\s*\d+', 'kVersionCode = ' + str(new_identity['versionCode']), template)
    (output / "resource_gate_profile.h").write_text(template, encoding="utf-8")
    report = {"sourceBuildId": old.elf.build_id, "targetBuildId": new.elf.build_id,
              "targetElfSha256": new.elf.sha256, "targetMetadataSha256": new.metadata.sha256,
              "targetAssemblyCount": len(new.metadata.images), "modules": list(new.modules.values()), "methods": methods,
              "lifecycleExports": exports, "resourceInputs": inputs, "runtimeCompatibilityTested": False}
    (output / "resolution.json").write_text(json.dumps(report, indent=2), encoding="utf-8")
    return {k:v for k,v in report.items() if k not in ("modules", "methods", "lifecycleExports", "resourceInputs")} | {"resolvedModules": len(new.modules), "resolvedMethods": len(methods), "output": str(output)}

if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--source", type=Path, required=True); p.add_argument("--target", type=Path, required=True)
    p.add_argument("--profile-root", type=Path, required=True); p.add_argument("--output", type=Path, required=True)
    args = p.parse_args(); print(json.dumps(resolve(args.source, args.target, args.profile_root, args.output), indent=2))
