#!/system/bin/sh
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$HERE/common.sh"
need_root;verify_plugin_files;verify_plugin_targets
sh "$HERE/INSTALL-SHOP-BACKEND.sh"
[ -z "$(pidof com.heavenburnsred.seraph 2>/dev/null || true)" ] || { echo '请先正常结束游戏；没有中断正在运行的游戏';exit 97; }
STAGE="/data/local/tmp/seraph-plugins-r5-$(date +%s)-$$"
[ ! -e "$STAGE" ] && [ ! -L "$STAGE" ];mkdir -m 755 "$STAGE";chcon u:object_r:shell_data_file:s0 "$STAGE"
install_one(){
 p=$1;f=$2;c=$3;s=$4
 before=$(pm list packages -U --user 0 "$p" | grep -F "package:$p " || true)
 v=$(package_code "$p")
 if [ "$v" != "$c" ];then
  cp "$HERE/modules/$f" "$STAGE/$f";chmod 644 "$STAGE/$f";chcon u:object_r:shell_data_file:s0 "$STAGE/$f"
  verify_plugin_file "$STAGE/$f" "$s";pm install -r "$STAGE/$f"
 fi
 verify_installed_plugin "$p" "$c" "$s"
 after=$(pm list packages -U --user 0 "$p" | grep -F "package:$p ")
 [ -z "$before" ] || [ "$before" = "$after" ] || { echo '模块UID改变，停止后续操作';exit 88; }
}
install_one "$OFFLINEHELPER_PACKAGE" "$OFFLINEHELPER_FILE" "$OFFLINEHELPER_CODE" "$OFFLINEHELPER_SHA"
install_one "$SHOPFIX_PACKAGE" "$SHOPFIX_FILE" "$SHOPFIX_CODE" "$SHOPFIX_SHA"
sh "$HERE/SYNC-SHOPFIX-CONFIG.sh"
printf '已确保匹配后台并安装两个模块，按-r保留数据；没有安装客户端、清数据、改账号或触发购买。\n'
