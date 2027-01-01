#!/system/bin/sh
set -eu
[ "$(id -u)" = 0 ] || { echo '需要Root，未执行任何操作';exit 91; }
ROOT=/data/adb/seraph/repair-kit
[ -d "$ROOT" ] && [ ! -L "$ROOT" ] && [ "$(stat -c '%u' "$ROOT")" = 0 ] && [ "$(stat -c '%a' "$ROOT")" = 700 ] || exit 92
[ -L "$ROOT/latest" ] || { echo '没有已验证的Root最新版镜像';exit 93; }
LEAF=$(readlink "$ROOT/latest")
printf '%s' "$LEAF" | grep -Eq '^r[0-9]+$' || exit 94
KIT="$ROOT/$LEAF"
[ -d "$KIT" ] && [ ! -L "$KIT" ] && [ "$(stat -c '%u' "$KIT")" = 0 ] && [ "$(stat -c '%a' "$KIT")" = 700 ] || exit 95
[ -f "$KIT/VERIFY-PLUGINS.sh" ] && [ ! -L "$KIT/VERIFY-PLUGINS.sh" ] && [ "$(stat -c '%u' "$KIT/VERIFY-PLUGINS.sh")" = 0 ] || { echo '旧镜像没有插件防回退接口，拒绝执行';exit 96; }
sh "$KIT/VERIFY-PLUGINS.sh"
exec sh "$KIT/INSTALL-PLUGINS.sh"
