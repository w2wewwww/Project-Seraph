#!/system/bin/sh
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$HERE/common.sh"
need_root;verify_plugin_targets;verify_installed_plugins
[ -z "$(pidof com.heavenburnsred.seraph 2>/dev/null || true)" ] || { echo '游戏运行中，未覆盖设置';exit 97; }
host
P="/proc/$H/root/data/user/0/com.heavenburnsred.seraph/shared_prefs/seraph_shopfix.xml"
T="/proc/$H/root/data/user/0/org.seraph.manager/files/seraph-server/instance/private/admin-token"
[ -f "$P" ] && [ ! -L "$P" ] && [ -f "$T" ] && [ ! -L "$T" ] || { echo '游戏设置或服务凭据尚未存在，未创建默认设置';exit 89; }
[ "$(stat -c '%s' "$P")" -le 65536 ] && [ "$(stat -c '%s' "$T")" -le 128 ] || exit 90
origin=$(awk '/<string name="origin">/ {s=$0;sub(/^.*<string name="origin">/,"",s);sub(/<\/string>.*$/,"",s);print s;n++} END{if(n!=1)exit 91}' "$P")
case "$origin" in http://127.0.0.1:*) port=${origin#http://127.0.0.1:} ;; *) echo '仅自动同步已验证的IPv4本机HTTP配置；其他配置请在游戏面板确认';exit 92;;esac
case "$port" in ''|*[!0-9]*)exit 93;;esac
[ "$port" -ge 1 ] && [ "$port" -le 65535 ] || exit 93
TOKEN=$(cat "$T")
[ "${#TOKEN}" -eq 64 ] && printf '%s' "$TOKEN" | grep -Eq '^[0-9a-fA-F]{64}$' || exit 94
HTTP="/data/adb/seraph/.r3-config-http-$$";[ ! -e "$HTTP" ] && [ ! -L "$HTTP" ]
(umask 077;printf 'GET /api/admin/server-clock HTTP/1.1\r\nHost: 127.0.0.1:%s\r\nX-Admin-Token: %s\r\nAccept: application/json\r\nConnection: close\r\n\r\n' "$port" "$TOKEN" | /system/bin/toybox nc -w 5 127.0.0.1 "$port" > "$HTTP") || { echo '本机服务认证未确认，未改设置';exit 95; }
grep -q '200 OK' "$HTTP" && grep -q '"ok":true' "$HTTP" || { echo '本机服务未接受当前凭据，未改设置';exit 95; }
TMP="$P.r3-$$.tmp";[ ! -e "$TMP" ] && [ ! -L "$TMP" ]
(umask 077;awk 'BEGIN {if((getline token < ARGV[1])!=1 || length(token)!=64 || token !~ /^[0-9a-fA-F]+$/)exit 96;ARGV[1]=""} {line=$0;if(line ~ /<string name="adminToken">[^<]*<\/string>/){sub(/<string name="adminToken">[^<]*<\/string>/,"<string name=\"adminToken\">" token "</string>",line);n++}print line} END{if(n!=1)exit 96}' "$T" "$P" > "$TMP") || { echo '偏好格式不符，未替换';exit 96; }
chown "$(stat -c '%u:%g' "$P")" "$TMP";chmod "$(stat -c '%a' "$P")" "$TMP"
ctx=$(/system/bin/ls -Zd "$P" | awk '{print $1}');case "$ctx" in u:object_r:app_data_file:s0*) ;; *)exit 98;;esac
chcon "$ctx" "$TMP"
if cmp -s "$P" "$TMP";then rm -f "$TMP";else cp -p "$P" "/data/adb/seraph/.r3-shopfix-before-$$.xml";chmod 600 "/data/adb/seraph/.r3-shopfix-before-$$.xml";mv "$TMP" "$P";fi
rm -f "$HTTP"
printf 'ShopFix已同步本机当前管理凭据；地址、功能开关、UI设置和账号未改，凭据不写入共享套件。\n'
