#!/system/bin/sh
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$HERE/common.sh"
need_root
[ -z "$(pidof com.heavenburnsred.seraph 2>/dev/null || true)" ] || { echo '请先正常结束游戏；没有中断游戏';exit 97; }
MANAGER_CODE=94
MANAGER_SHA=40fa1bfc5ea1945b9c5eee12d0f184a9799c87c6097712c22a17a2ae850b0c72
MANAGER_FILE=manager-0.5.20-v94-shop-display.apk
verify_plugin_file "$HERE/$MANAGER_FILE" "$MANAGER_SHA"
v=$(package_code org.seraph.manager)
[ -z "$v" ] || [ "$v" -le "$MANAGER_CODE" ] || { echo '管理器版本更高，没有降级';exit 86; }
host
if [ "$v" != "$MANAGER_CODE" ];then
 lock_control;request stop;/system/bin/sh "$MOD/host.sh" "$MOD" "$STATE" --verify-stopped;unlock_control
 T=/data/local/tmp/seraph-r5-manager-$$.apk
 [ ! -e "$T" ] && [ ! -L "$T" ];cp "$HERE/$MANAGER_FILE" "$T";chmod 644 "$T";chcon u:object_r:shell_data_file:s0 "$T"
 pm install -r "$T"
fi
verify_installed_plugin org.seraph.manager "$MANAGER_CODE" "$MANAGER_SHA"
A=$(package_apk org.seraph.manager);N="${A%/*}/lib/arm64"
[ ! -e "$STATE/native-bin-dir.r5-new" ];(umask 077;printf '%s\n' "$N" > "$STATE/native-bin-dir.r5-new");chown 0:0 "$STATE/native-bin-dir.r5-new";chmod 600 "$STATE/native-bin-dir.r5-new";mv "$STATE/native-bin-dir.r5-new" "$STATE/native-bin-dir"
APPROOT=/proc/$H/root/data/user/0/org.seraph.manager
P=$APPROOT/files/seraph-server/instance/state/shop-product-prices.json
verify_plugin_file "$HERE/shop-product-prices.json" 1039eed801b9f30dbdcfd354789d030b4cebae0e68e19ebc0acc3e0e975bab20
[ ! -L "$P" ] && [ ! -L "$P.r5-new" ];U=$(stat -c '%u' "$APPROOT")
cp "$HERE/shop-product-prices.json" "$P.r5-new";chown "$U:$U" "$P.r5-new";chmod 600 "$P.r5-new";mv "$P.r5-new" "$P"
lock_control;request start;unlock_control
printf '后台和逐商品售价已就绪；没有修改存档、账号、台账或余额。\n'
