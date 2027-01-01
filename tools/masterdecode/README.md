# Current-client master decoder

Reads the matching client's `dump.cs`, then decrypts downloaded Master TextAssets
and decodes their MemoryPack fields with bounds and member-size checks. It never
uses the extractor's older bundled schema. Empty legacy FlatBuffers lists are
converted to empty `items` arrays; nonempty legacy tables without a row schema
are retained as binary and listed in `_decode-report.json`.

`vendor/` contains unmodified MIT format/schema helpers from SeraphArchive/hbrip.
The executable is a local Windows build of `masterdecode.py`, using UnityPy,
PyCryptodome and Brotli. Its build inputs and licenses stay alongside the source.

The updater calls `scripts/fetch-master-cdn.ps1`, which verifies the current
GameAssembly fingerprint before choosing `dump.cs`. It checks catalog coverage,
decoded row counts and the client provenance marker before publishing a whole
directory. A decode failure does not fall back to the extractor's older schema.
`scripts/update-masterdata.ps1` checks the tables and snapshots the local save
before promotion. Identical table bytes on a resumed update need no new snapshot.

Build in a Python 3.12 virtual environment with `requirements.txt` installed:

```powershell
python -m PyInstaller --noconfirm --clean masterdecode.spec
python -m pytest -q test_masterdecode.py
powershell -NoProfile -File test-masterdecode-report.ps1
```

The spec includes UnityPy's resource package and type-tree data, which are loaded
dynamically and must be present in the frozen executable.
