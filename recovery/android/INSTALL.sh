#!/system/bin/sh
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
case "${1:-}" in ''|--plugins-only)exec sh "$HERE/INSTALL-PLUGINS.sh" ;; --restore-full)exec sh "$HERE/RESTORE-FULL.sh" ;; *)echo '用法：INSTALL.sh [--plugins-only|--restore-full]';exit 64;;esac
