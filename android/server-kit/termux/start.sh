#!/data/data/com.termux/files/usr/bin/sh
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
# Keep this foreground session open; a dedicated Android service is a later step.
. "$script_dir/common.sh"
require_termux_session
# The Android SDK gateway stays disabled unless --enable-android-sdk is passed.
exec python -B "$script_dir/../scripts/service_control.py" start "$@"
