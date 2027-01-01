#!/data/data/com.termux/files/usr/bin/sh
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$script_dir/common.sh"
require_termux_session
offline_repo=''
offline_selected=0
original_arguments=$#
while [ "$original_arguments" -gt 0 ]; do
    argument=$1
    shift
    original_arguments=$((original_arguments - 1))
    case "$argument" in
        --offline-repo)
            if [ "$original_arguments" -eq 0 ] || [ "$offline_selected" -eq 1 ]; then
                printf '%s\n' '--offline-repo requires one path and must appear only once.' >&2
                exit 1
            fi
            offline_repo=$1
            offline_selected=1
            shift
            original_arguments=$((original_arguments - 1))
            ;;
        --offline-repo=*)
            if [ "$offline_selected" -eq 1 ]; then
                printf '%s\n' '--offline-repo must appear only once.' >&2
                exit 1
            fi
            offline_repo=${argument#*=}
            offline_selected=1
            ;;
        *) set -- "$@" "$argument" ;;
    esac
done
if [ "$offline_selected" -eq 1 ] && [ -z "$offline_repo" ]; then
    printf '%s\n' '--offline-repo cannot be empty.' >&2
    exit 1
fi
if [ "$offline_selected" -eq 1 ]; then
    sh "$script_dir/install-offline.sh" "$offline_repo"
elif ! command -v python >/dev/null 2>&1 || ! command -v pg_ctl >/dev/null 2>&1; then
    pkg install -y postgresql python curl apt termux-tools
fi
exec python -B "$script_dir/../scripts/service_control.py" init "$@"
