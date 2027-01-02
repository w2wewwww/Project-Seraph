#!/system/bin/sh
set -eu
STATE=/data/adb/seraph/native-host
MOD=/data/adb/modules/seraph_native_host
HELPER_SHA=4ef25f6f7b983c08eba408ffcb9c8d69ffa6e98352041ae6555e1d4f4b35b535
need_root(){ [ "$(id -u)" = 0 ] || { echo '需要Root，未执行任何修改'; exit 91; }; }
host(){ /system/bin/sh "$MOD/host.sh" "$MOD" "$STATE" --check-host >/dev/null; H=$(cat "$STATE/host.pid"); }
lock_control(){ exec 9>>"$STATE/control.lockfile"; tries=0; while ! flock -n 9 9>&9; do tries=$((tries+1)); [ "$tries" -lt 30 ] || { echo '宿主控制锁忙，请确认上次操作完成'; exit 92; }; /system/bin/toybox sleep 1; done; }
unlock_control(){ flock -u 9 9>&9; exec 9>&-; }
request(){
 action=$1; expect=ready; [ "$action" = stop ] && expect=stopped
 [ ! -e "$STATE/request" ] && [ ! -L "$STATE/request" ] || { echo '有未完成宿主命令，未重放'; exit 93; }
 ID="$(date +%s)$$"; T="$STATE/request-$ID.r1"; [ ! -e "$T" ] && [ ! -L "$T" ]
 (umask 077; printf '%s|%s\n' "$ID" "$action" > "$T"); chown 0:0 "$T"; chmod 600 "$T"; mv "$T" "$STATE/request"
 tries=0; while [ "$tries" -lt 120 ]; do
  R=$(cat "$STATE/response" 2>/dev/null || true)
  if [ "$(printf '%s' "$R" | cut -d '|' -f 1)" = "$ID" ]; then printf '%s\n' "$R"; [ "$(printf '%s' "$R" | cut -d '|' -f 2)" = "$expect" ] || exit 94; return; fi
  tries=$((tries+1)); /system/bin/toybox sleep 1
 done
 echo '宿主结果未确认；不要重放或清数据'; exit 95
}
helper(){
 A=$(pm path org.seraph.manager | sed -n 's/^package://p' | head -1); [ -n "$A" ]
 N="${A%/*}/lib/arm64"; TOOL="$N/libseraph-repair-vault.so"
 [ -x "$TOOL" ] && [ ! -L "$TOOL" ]; [ "$(sha256sum "$TOOL" | cut -d ' ' -f 1)" = "$HELPER_SHA" ] || { echo '恢复工具不是本套件版本'; exit 96; }
 U=$(stat -c '%u' "/proc/$H/root/data/user/0/org.seraph.manager")
 C=$(pm list packages -U --user 0 com.heavenburnsred.seraph | awk '$1=="package:com.heavenburnsred.seraph"{gsub("uid:","",$2);print $2;exit}')
 [ -n "$C" ] || C=-1
}
service_ready(){
 for role in supervisor game admin; do
  p=$(cat "$STATE/$role.pid" 2>/dev/null || true); [ -n "$p" ] && [ -e "/proc/$p/exe" ] || return 1
  e=$(readlink "/proc/$p/exe"); case "$e" in "$N"/*) ;; *) return 1;; esac
 done
 F="/data/local/tmp/seraph-r1-http-$$"; (umask 077; printf 'GET /api/health HTTP/1.1\r\nHost: 127.0.0.1:18767\r\nConnection: close\r\n\r\n' | /system/bin/toybox nc -w 3 127.0.0.1 18767 > "$F") || { rm -f "$F"; return 1; }
 grep -q '200 OK' "$F" && grep -q '"ok":true' "$F"; r=$?; rm -f "$F"; return "$r"
}

# r3 plugin policy. APK hashes bind the audited package, version and certificate.
OFFLINEHELPER_PACKAGE=org.seraph.offlinehelper
OFFLINEHELPER_CODE=50
OFFLINEHELPER_SHA=d85d5ba5bee2b2fdec077bdfeba65052823bb0b894338480a2cf9f279a5c44c5
OFFLINEHELPER_FILE=offlinehelper-0.2.6-v50-corner.apk
SHOPFIX_PACKAGE=org.seraph.shopfix
SHOPFIX_CODE=48
SHOPFIX_SHA=6ce3b5deca3e4f2c16b2657d19db70c9d00d4f90ef3fe30b6667d63e7a555837
SHOPFIX_FILE=shopfix-0.1.34-v48-r3.apk

PLUGIN_POLICY=/data/adb/seraph/plugin-policy.tsv
package_code(){ dumpsys package "$1" | sed -n 's/.*versionCode=\([0-9]*\).*/\1/p' | head -n 1; }
package_apk(){ pm path "$1" 2>/dev/null | sed -n 's/^package://p' | head -n 1; }
assert_plugin_target(){
 p=$1; c=$2; s=$3
 if [ -e "$PLUGIN_POLICY" ] || [ -L "$PLUGIN_POLICY" ];then
  [ -f "$PLUGIN_POLICY" ] && [ ! -L "$PLUGIN_POLICY" ] || { echo 'Root模块策略类型不符';exit 81; }
  [ "$(stat -c '%u' "$PLUGIN_POLICY")" = 0 ] && [ "$(stat -c '%a' "$PLUGIN_POLICY")" = 600 ] && [ "$(stat -c '%s' "$PLUGIN_POLICY")" -le 4096 ] || { echo 'Root模块策略权限不符';exit 82; }
  row=$(awk -F '\t' -v p="$p" '$1==p {n++;if(NF!=3 || $2 !~ /^[0-9]+$/ || length($3)!=64 || $3 !~ /^[0-9a-f]+$/)bad=1;v=$2;s=$3} END {if(bad || n!=1)exit 83;print v " " s}' "$PLUGIN_POLICY") || exit 83
  floor=${row%% *}; known=${row#* }
  [ "$floor" -le "$c" ] || { echo "拒绝旧套件：$p 的Root最低版本已是 $floor";exit 84; }
  [ "$floor" != "$c" ] || [ "$known" = "$s" ] || { echo "拒绝同版本未知产物：$p";exit 85; }
 fi
 v=$(package_code "$p")
 [ -z "$v" ] || [ "$v" -le "$c" ] || { echo "拒绝降级 $p：当前 $v，本套件 $c";exit 86; }
 if [ "$v" = "$c" ];then
  a=$(package_apk "$p");[ -n "$a" ] && [ -f "$a" ] && [ ! -L "$a" ] && [ "$(sha256sum "$a" | cut -d ' ' -f 1)" = "$s" ] || { echo "当前 $p 是同版本不同产物，未覆盖";exit 87; }
 fi
}
verify_plugin_file(){ [ -f "$1" ] && [ ! -L "$1" ] && [ "$(sha256sum "$1" | cut -d ' ' -f 1)" = "$2" ] || { echo '模块APK校验失败';return 1; }; }
verify_installed_plugin(){
 p=$1;c=$2;s=$3;a=$(package_apk "$p");v=$(package_code "$p")
 [ "$v" = "$c" ] && [ -n "$a" ] && [ -f "$a" ] && [ ! -L "$a" ] && [ "$(sha256sum "$a" | cut -d ' ' -f 1)" = "$s" ] || { echo "$p 安装版本或SHA256不符；没有自动覆盖";return 1; }
 printf '%s versionCode=%s SHA256=OK\n' "$p" "$v"
}
verify_plugin_targets(){ assert_plugin_target "$OFFLINEHELPER_PACKAGE" "$OFFLINEHELPER_CODE" "$OFFLINEHELPER_SHA";assert_plugin_target "$SHOPFIX_PACKAGE" "$SHOPFIX_CODE" "$SHOPFIX_SHA"; }
verify_plugin_files(){ verify_plugin_file "$HERE/modules/$OFFLINEHELPER_FILE" "$OFFLINEHELPER_SHA";verify_plugin_file "$HERE/modules/$SHOPFIX_FILE" "$SHOPFIX_SHA"; }
verify_installed_plugins(){ verify_installed_plugin "$OFFLINEHELPER_PACKAGE" "$OFFLINEHELPER_CODE" "$OFFLINEHELPER_SHA";verify_installed_plugin "$SHOPFIX_PACKAGE" "$SHOPFIX_CODE" "$SHOPFIX_SHA"; }
