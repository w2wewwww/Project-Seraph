#!/data/data/com.termux/files/usr/bin/sh
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$script_dir/common.sh"
require_termux_session
if [ "$#" -ne 1 ]; then
    printf '%s\n' 'Usage: sh termux/install-offline.sh /path/to/offline-apt-materials' >&2
    exit 1
fi
for dependency in sha256sum tar awk apt-get dpkg-query mktemp; do
    if ! command -v "$dependency" >/dev/null 2>&1; then
        printf 'Termux bootstrap dependency is missing: %s\n' "$dependency" >&2
        exit 1
    fi
done
if [ "$(dpkg --print-architecture)" != aarch64 ]; then
    printf '%s\n' 'This snapshot requires the ARM64 Termux app.' >&2
    exit 1
fi
materials=$(CDPATH= cd -- "$1" && pwd)
archive="$materials/offline-repo.tar.gz"
if [ ! -f "$archive" ] || [ ! -f "$materials/offline-repo.sha256" ]; then
    printf '%s\n' 'The verified offline archive and its SHA-256 file are required.' >&2
    exit 1
fi
if ! expected=$(awk '
    NR != 1 { bad = 1; next }
    {
        sub(/\r$/, "")
        if (NF != 2 || $2 != "offline-repo.tar.gz" || length($1) != 64 || $1 ~ /[^a-f0-9]/) {
            bad = 1
            next
        }
        digest = $1
    }
    END { if (NR != 1 || bad || digest == "") exit 1; print digest }
' "$materials/offline-repo.sha256"); then
    printf '%s\n' 'Invalid offline repository checksum.' >&2
    exit 1
fi
if [ "$(sha256sum "$archive" | awk '{ print $1 }')" != "$expected" ]; then
    printf '%s\n' 'The offline repository SHA-256 check failed.' >&2
    exit 1
fi
umask 077
cache_root="$HOME/.cache/seraph-termux"
mkdir -p "$cache_root"
snapshot="$cache_root/repo-$expected"
if [ -L "$cache_root" ] || [ -L "$snapshot" ]; then
    printf '%s\n' 'Offline repository directories cannot be symbolic links.' >&2
    exit 1
fi
if [ ! -d "$snapshot" ]; then
    staging=$(mktemp -d "$cache_root/repo-$expected.preparing.XXXXXX")
    tar -tzf "$archive" > "$staging/member-paths.txt"
    awk '
        /^dists\/stable\/InRelease$/ { next }
        /^dists\/stable\/main\/binary-aarch64\/Packages(\.gz)?$/ { next }
        /^seraph\/(install-roots\.txt|repository-manifest\.json)$/ { next }
        /^pool\/[A-Za-z0-9_+.:~\/-]+\.deb$/ && $0 !~ /(^|\/)\.\.?(\/|$)/ && $0 !~ /\/\// { next }
        { bad = 1 }
        END { exit bad }
    ' "$staging/member-paths.txt" || { printf '%s\n' 'Unsafe offline archive paths.' >&2; exit 1; }
    tar -tvzf "$archive" > "$staging/member-types.txt"
    awk 'substr($0, 1, 1) != "-" { bad = 1 } END { exit bad }' "$staging/member-types.txt" || {
        printf '%s\n' 'The offline archive must contain only regular files.' >&2
        exit 1
    }
    tar --no-same-owner --no-same-permissions --keep-old-files -xzf "$archive" -C "$staging"
    printf '%s\n' "$expected" > "$staging/seraph-archive-sha256"
    mv "$staging" "$snapshot"
fi
if [ "$(cat "$snapshot/seraph-archive-sha256")" != "$expected" ]; then
    printf '%s\n' 'Offline repository identity mismatch.' >&2
    exit 1
fi
runtime=$(mktemp -d "$cache_root/apt-$expected.XXXXXX")
mkdir -p "$runtime/lists/partial" "$runtime/archives/partial" "$runtime/empty-sources"
printf 'deb [arch=aarch64] file:%s stable main\n' "$snapshot" > "$runtime/sources.list"
cat > "$runtime/apt.conf" <<EOF
Dir::Etc::sourcelist "$runtime/sources.list";
Dir::Etc::sourceparts "$runtime/empty-sources";
Dir::State::lists "$runtime/lists";
Dir::Cache::archives "$runtime/archives";
Acquire::Languages "none";
Acquire::By-Hash "false";
Acquire::IndexTargets::deb::Packages::CompressionTypes "gz uncompressed";
Acquire::IndexTargets::deb::Packages::PDiffs "false";
Acquire::AllowInsecureRepositories "false";
Acquire::AllowDowngradeToInsecureRepositories "false";
APT::Get::AllowUnauthenticated "false";
APT::Update::Error-Mode "any";
EOF
set --
while IFS= read -r spec || [ -n "$spec" ]; do
    if ! printf '%s\n' "$spec" | awk '/^[a-z0-9][a-z0-9+.-]*=[0-9][A-Za-z0-9+.:~_-]*$/ { ok = 1 } END { exit !ok }'; then
        printf '%s\n' 'Invalid pinned root package.' >&2
        exit 1
    fi
    set -- "$@" "$spec"
done < "$snapshot/seraph/install-roots.txt"
if [ "$#" -ne 5 ]; then
    printf '%s\n' 'The five expected root packages are required.' >&2
    exit 1
fi
printf '%s\n' 'Verifying the official InRelease signature with the existing Termux keyring...'
if ! apt-get -c "$runtime/apt.conf" update > "$runtime/update.log" 2>&1; then
    printf 'APT metadata verification failed; inspect %s/update.log. No package installation was attempted.\n' "$runtime" >&2
    exit 1
fi
if ! apt-get -c "$runtime/apt.conf" --simulate --no-install-recommends install "$@" > "$runtime/plan.log" 2>&1; then
    printf 'The offline package plan failed; inspect %s/plan.log. No package installation was attempted.\n' "$runtime" >&2
    exit 1
fi
printf '%s\n' 'Installing the verified dependency snapshot from local files...'
if ! DEBIAN_FRONTEND=noninteractive apt-get -c "$runtime/apt.conf" -y --no-install-recommends -o Dpkg::Options::=--force-confold install "$@" > "$runtime/install.log" 2>&1; then
    printf 'Package installation was interrupted; inspect %s/install.log and retry this same installer.\n' "$runtime" >&2
    exit 1
fi
exec python -B "$script_dir/../scripts/verify_termux_install.py" --snapshot "$snapshot" --runtime "$runtime"
