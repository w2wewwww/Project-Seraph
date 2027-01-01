import re

inc = open(r"E:\seraph-build-cache\android-resource-bridge\integration\bundle-cache-profile-20261205-r23\bundle-cache-profile.inc").read()
missing = [
    "05a7742ad77ef06d2cd80e548aeb6fe2",
    "061964b9036ed6200941de5e0bf81db8",
    "0999936dd652093fb9ca0e0518e1c13e",
    "15208ad7b95bdadf00c92852b42c6010",
    "38bf90c9af3ffa178074f902f337caef",
    "5faca260793cf6f3c50ff0f2669dc618",
    "9b66678f61571e804b890ee0428bbc55",
    "b18abe1f0fc1a1a05172e403cfd1e80a",
    "c2de351135154a53be90a99b519fd37d",
    "e4697c2980d3c329f7c2d324d473465f",
    "e554c4de4c9f4b74bf36cac5952a33b5",
    "e8f8fffea0ecb41d2e67463ca77146a0",
]
pat = re.compile(r'\{"([0-9a-f]{32})", "([0-9a-f]{32})", (\d+)ULL, "([0-9a-f]{64})", bundle_cache::Storage::(\w+)\}')
rows = {}
for m in pat.finditer(inc):
    rows[m.group(1)] = (m.group(2), int(m.group(3)), m.group(4), m.group(5))
for h in missing:
    if h in rows:
        v, size, sha, storage = rows[h]
        print(f"{h} version={v} bytes={size} sha={sha} storage={storage}")
    else:
        print(f"{h} NOT_IN_PROFILE")
