`unityfs_crc.py` is a bounded, read-only diagnostic for SHA-verified public
UnityFS resource copies. It uses only Python's standard library. It does not
load Unity, Addressables providers, SDKs, serialized objects or account/save
data; it does not access a device or network. Directory names are skipped.

The required input identity is the whole-file SHA-256 and exact byte size.
On Windows the input must be an absolute E: copy; the output must be a new
absolute E: JSON file in an existing directory. Output is staged, flushed,
then published with a no-replace hard link. A retained `.pending` file is an
incomplete/cleanup artifact and does not establish a result.

Example (replace all identity values with those from the pinned observation):

```powershell
& '<python.exe>' -B '.\unityfs_crc.py' `
  --input 'E:\build-cache\public-resource.bundle' `
  --expect-sha256 '<64-lowercase-hex-characters>' `
  --expect-size 53791 `
  --catalog-crc 802936659 `
  --output 'E:\build-cache\new-crc-report.json'
```

The checker supports UnityFS formats 6, 7 and 8, combined block/directory
information at the beginning or end, uncompressed blocks, raw LZ4/LZ4HC and
Unity raw LZMA with an end-of-stream marker. It requires exact compressed
payload coverage and exact decompressed lengths. Limits are 64 MiB per input,
4 MiB block information, 8 MiB per data block, 256 MiB total decompressed data,
4096 blocks/nodes, bounded strings, and a 32 MiB LZMA dictionary.

CRC32 covers the ordered concatenation of uncompressed data blocks, excluding
the UnityFS header and block/directory information. A match compares this
explicit scope with the supplied catalog CRC; it does not establish runtime
bundle loading, decoding, caller identity, cache-key selection or resource
dependency closure. Catalog CRC zero is reported as disabled.

The `0x200` archive flag has version-dependent meaning in the reference source:
old Unity CN encryption or modern data-start alignment. It is accepted as
alignment only for a recognized public Unity version at or above the known
version thresholds. A missing/stripped version (including `0.0.0`) or an old
version yields `unknown`; format 8 alone does not bypass that check. Unknown
codecs, encryption semantics, bounds or formats likewise yield `unknown`,
never a fabricated CRC mismatch. EOS-less LZMA streams are conservatively
unknown even when a size-delimited decoder might accept them.

For directory nodes marked exactly `4`, at most 128 prefix bytes are examined
for serialized-file formats 9–23. Only integer header fields, the public Unity
version and integer BuildTarget are read. A declared Android target is metadata,
not a compatibility test; unknown metadata does not block an otherwise known
CRC computation. No type tree, object string or serialized object is decoded.

Exit codes: `0` for CRC match or catalog disabled, `3` for a computed mismatch,
`2` for unknown/rejected input or format. Consult the JSON `status`,
`sourceSha256Verified`, `catalogCrcMatches`, `errorCode` and explicit runtime
verification booleans, rather than treating any exit as runtime success.

`test_unityfs_crc.py` contains disposable synthetic fixtures for codecs,
alignment, CRC scope, prefix crossing and bounds. Run it with `-B` and set
`TMP`, `TEMP` and `TMPDIR` to an existing external E: artifacts directory. The
fixtures contain no game or SDK data. Actual resource checks belong in
separately SHA-bound external observations and are not synthetic test results.

The format reference was the installed [UnityPy 1.25.4](https://github.com/K0lb3/UnityPy)
source, specifically `BundleFile.py`, `CompressionHelper.py`,
`SerializedFile.py` and enum definitions. The provider/parser was never
instantiated. Its MIT source snapshot, package metadata and complete license
are preserved outside source at
`E:\seraph-build-cache\android-resource-bridge\integration\unityfs-crc-reference`;
`reference-identity.json` SHA-256 is
`2f0963a375fdff97572ee45f754b2de3d4503af09fb3e20084f35a8342104312`.
That reference establishes the data-stream layout; it does not itself implement
the catalog CRC calculation.

MIT License

Copyright (c) 2019-2026 K0lb3

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
