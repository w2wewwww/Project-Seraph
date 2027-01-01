#!/system/bin/sh
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$HERE/common.sh"
need_root; host; helper
printf '本机修复套件：2026.12.31-r3（管理器/数据库基线仍为r1）\n'
dumpsys package org.seraph.manager | grep -E 'versionCode=|versionName=|firstInstallTime=|lastUpdateTime='
nsenter -t "$H" -m -- "$TOOL" -mode verify -owner "$U"
S="/proc/$H/root/data/user/0/org.seraph.manager/files/seraph-server"
for f in client-template/index.json client-template/libseraph_bootstrap.so client-template/libshadowhook.so; do [ ! -f "$S/$f" ] || sha256sum "$S/$f"; done
[ ! -f "$S/instance/lilypad/config.android-test.yaml" ] || grep -E '^signing:|^  mode:|^asset:|^  version:|^  hash:' "$S/instance/lilypad/config.android-test.yaml"
if service_ready; then echo '本地服务：实际就绪'; else echo '本地服务：停止或未确认；无需据此清数据'; fi
printf '不打印密钥、引继凭据、设备令牌或完整账号偏好。\n'

sh "$HERE/VERIFY-PLUGINS.sh" --installed
