# Termux offline service preparation

Use the stable official ARM64 Termux APK as a separate app. GitHub and F-Droid
builds have different signatures; preserve an existing installation and its data.
Do not mix their add-ons or uninstall an existing Termux automatically. The
verified GitHub 0.118.3 APK is debuggable and uses the published test certificate;
obtain it only from the official release and check the release SHA-256. Its
bootstrap JNI libraries have 4 KiB ELF alignment. This matches the inspected
phone's actual 4 KiB page size; it does not establish 16 KiB Termux compatibility.
The custom service binaries retain 16 KiB alignment independently.

Create a pinned offline repository on a PC with:

```text
python scripts/prepare_termux_offline.py --output <external-offline-apt-directory> --metadata <downloaded-official-metadata-directory>
```

The ARM64 snapshot includes PostgreSQL, Python, curl, apt, termux-tools and their
required dependency closure. Package bytes and both compressed/uncompressed
indices are verified against the original signed InRelease checksums. Host-side
checksum checking does not verify OpenPGP signatures. Termux APT must verify the
original InRelease using its installed official keyring before installation.

Transfer `offline-repo.tar.gz` and `offline-repo.sha256` together, plus the
Android server bundle and complete decoded `Master*.json` server tables. The
flat PC `.deb` cache is unnecessary on the phone. The archive retains POSIX
filenames containing Debian epoch colons; such names are never created on NTFS.
The checksum sidecar is generated as ASCII with an explicit LF on every host.
The installer also accepts one conventional CRLF record, while refusing extra
records, malformed hashes and any filename other than `offline-repo.tar.gz`.
Official package licenses remain in the packages, including termux-licenses.
Corresponding package build sources are in the official termux-packages repo.

Open Termux once to complete the APK's bundled bootstrap. Copy the server kit
into Termux's private home, then run these commands from its ordinary terminal:

```sh
sh termux/init.sh \
  --offline-repo /path/to/offline-apt-materials \
  --instance "$HOME/.local/share/seraph-android-test" \
  --asset-version 6.13.0 \
  --master-source /path/to/server-master \
  --bundle /path/to/android-server-kit
sh termux/start.sh --instance "$HOME/.local/share/seraph-android-test"
```

The offline option never runs `pkg` or adds a network source. APT uses an
extracted local file repository, a temporary sources file and separate lists
and archive directories. Original global source preferences are retained.
Its Packages target requests only the supplied gzip or uncompressed index and
does not request pdiffs. Both index forms remain checked against the untouched,
signed official InRelease; unavailable bz2/xz indices are never requested.
Signature verification, release date checking and dependency checks stay
enabled. Missing bootstrap tools, unknown keys, unsupported installed package
versions and incomplete offline dependencies stop installation with a private
diagnostic path. Retry the same offline installer after a package interruption.
No automatic downgrade or unauthenticated package mode is enabled.

Only when no offline option is provided may `init.sh` install missing dependencies
from the configured Termux network repository. An empty offline path is an error.
Successful offline installation records root package versions, the repository
digest, a second gpgv signature check, UID, SELinux domain and page size. This
report does not establish game login or service readiness.

Service actions require the ordinary ARM64 Termux app UID and an `untrusted_app`
SELinux domain. Root, Android shell and `runas_app` are refused. `run-as` may help
transfer this debuggable app's files or read reports, but does not represent the
normal application's execution domain. No global SELinux or external-app command
permission changes are needed. Instance paths must stay in Termux's private home.

Initialization creates a new database and credentials. Existing paths are refused
unless `--resume-initialization` explicitly identifies a complete prepared test
instance. A successful initdb can resume database creation; an incomplete initdb
directory is preserved for diagnosis and requires a new instance path. Existing
databases, other apps and the PC service are never selected by these scripts.

`start.sh` is a foreground supervisor. Use another Termux terminal for status
and shutdown. The service is susceptible to Android battery/process limits;
configure Termux battery settings and, during experiments, use
`termux-wake-lock`. A lock-screen/app-switch/crash recovery exercise remains
necessary before claiming continuous phone-local operation. Do not weaken Android
process protection globally to make a smoke check pass.

See [recovery](recovery.md) for logical backups, and [acceptance](acceptance.md)
for actual game, time, retry and memory checks. Dependency download and parsing
tests are distinct from installation under a real Termux UID.
