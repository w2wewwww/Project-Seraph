#!/data/data/com.termux/files/usr/bin/sh
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$script_dir/common.sh"
require_termux_session
exec python -B "$script_dir/../scripts/service_control.py" status "$@"
