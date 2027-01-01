#!/system/bin/sh
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$HERE/common.sh"
need_root;verify_plugin_files;verify_plugin_targets
if [ "${1:-}" = --installed ];then verify_installed_plugins;fi
printf 'r3模块产物及防降级策略检查通过。\n'
