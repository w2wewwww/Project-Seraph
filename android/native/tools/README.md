# Read-only Android metadata inspection

`inspect_metadata.py` reads ordinary little-endian IL2CPP metadata v31 and emits
only selected declaration names, ownership, parameter indices, flags and tokens.
It validates table bounds/record sizes, image ownership, string bounds, method
ownership, parameter/field spans and nested declaration chains. It never reads
string literals, original saves/accounts, managed values or native code entries.
Generic-instance, array, reference and attribute-specific type indices that do
not map directly to a type definition remain unnamed pending runtime APIs.

Supply explicit paths and the current verified metadata SHA-256. Put reports in
the external build cache. For example:

```powershell
& $SeraphPython -B ./inspect_metadata.py $SeraphAndroidMetadata `
  --expect-sha256 $SeraphAndroidMetadataHash `
  --assembly HTTPCommGenerated --class HTTPComm.UWRServerRequest `
  --json $SeraphAndroidRequestEvidence
```

`--class` may repeat and accepts case-sensitive wildcards over a simple class name
or a full namespace/nested name. `--assembly` uses the exact image name without
`.dll`. `--method` and `--field` limit members; `--list-only` emits just type
declarations. The default query limit is 256; a broader result is rejected so a
mistyped selector does not dump the whole metadata file. A report cannot replace
the metadata input. Version/hash mismatches fail before declarations are emitted.

The real 6.13.0 / 4696 input parses as 191 images and 36,790 type definitions.
Request/signature/payment output matches the earlier independently recorded 16
selected targets and five complete class records. These comparisons and the
15 in-memory fixture checks are static evidence; runtime types/ABIs are separate.

```powershell
& $SeraphPython -B -m unittest discover -s . -p test_inspect_metadata.py -v
```

No source-tree build output or bytecode cache is needed. The reader is independent
from the diagnostic APK build and can also supply declaration queries for the
read-only resource bridge.
