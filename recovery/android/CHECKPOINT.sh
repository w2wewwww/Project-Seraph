#!/system/bin/sh
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$HERE/common.sh"
need_root
[ -z "$(pidof com.heavenburnsred.seraph 2>/dev/null || true)" ] || { echo '请先正常结束游戏，再创建数据库检查点'; exit 97; }
host; helper; lock_control
request stop
/system/bin/sh "$MOD/host.sh" "$MOD" "$STATE" --verify-stopped
nsenter -t "$H" -m -- "$TOOL" -mode checkpoint -owner "$U" -client-owner "$C"
nsenter -t "$H" -m -- "$TOOL" -mode verify -owner "$U"
if [ "${1:-}" = --restart ]; then request start; fi
unlock_control
printf '\n私有检查点已刷新，数据库/账号数据未写入共享套件。\n'
