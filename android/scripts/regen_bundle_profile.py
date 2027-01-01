import hashlib
import re

SRC = r"E:\seraph-build-cache\android-resource-bridge\integration\bundle-cache-profile-20261205-r23\bundle-cache-profile.inc"
DST = r"E:\seraph-build-cache\android-resource-bridge\integration\bundle-cache-profile-20261205-r24\bundle-cache-profile.inc"

NEW = {
    "0999936dd652093fb9ca0e0518e1c13e": (3570897, "6d9b1cb3d11f255006845704be6a3d5de51a8171efb4bf65c287c072eb1e2313"),
    "5faca260793cf6f3c50ff0f2669dc618": (5590082, "34774418cce7c6224b5dadc90d62b2f59af44914f811b1706818aeb24deb06d7"),
    "b18abe1f0fc1a1a05172e403cfd1e80a": (3801704, "0275108a97c5c769f260cc802236209c71c66dabb68919385f1d838dd213e495"),
    "e4697c2980d3c329f7c2d324d473465f": (3966060, "5911c8af5b296cd1544e066327026133038a7bca1543f7bfdc8a843c8c92521a"),
    "e554c4de4c9f4b74bf36cac5952a33b5": (2122871, "7f90d47a72f14a4f7cb1f6f417bf01ae49dab74d1ed44c1f928ec28293e01059"),
}

text = open(SRC).read()
pat = re.compile(r'\{"([0-9a-f]{32})", "([0-9a-f]{32})", (\d+)ULL, "([0-9a-f]{64})", bundle_cache::Storage::(\w+)\}')
rows = [(m.group(1), m.group(2), int(m.group(3)), m.group(4), m.group(5)) for m in pat.finditer(text)]
existing = {r[0] for r in rows}
for version, (size, sha) in NEW.items():
    if version in existing:
        raise SystemExit(f"duplicate version {version}")
    rows.append((version, version, size, sha, "Supplemental"))
rows.sort(key=lambda r: r[0])

lines = ["#pragma once", "namespace seraph::bundle_cache_profile {",
         "inline constexpr bundle_cache::Entry kEntries[] = {"]
for version, cache_key, size, sha, storage in rows:
    lines.append(f'    {{"{version}", "{cache_key}", {size}ULL, "{sha}", bundle_cache::Storage::{storage}}},')
lines.append("};")
lines.append("inline constexpr std::size_t kEntryCount = sizeof(kEntries) / sizeof(kEntries[0]);")
lines.append("} // namespace seraph::bundle_cache_profile")
out = "\n".join(lines) + "\n"
open(DST, "w", newline="\n").write(out)
print("entries:", len(rows))
print("sha256:", hashlib.sha256(out.encode()).hexdigest())
