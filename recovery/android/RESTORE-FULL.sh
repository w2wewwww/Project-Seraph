#!/system/bin/sh
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$HERE/common.sh"
need_root
verify_plugin_targets;verify_plugin_files
sh "$HERE/VERIFY.sh"
check_version(){ v=$(dumpsys package "$1" | sed -n 's/.*versionCode=\([0-9]*\).*/\1/p' | head -1); [ -z "$v" ] || [ "$v" -le "$2" ] || { echo "拒绝把更高版本 $1 降回本套件"; exit 99; }; }
check_version org.seraph.manager 93;check_version com.heavenburnsred.seraph 4748;check_version org.seraph.offlinehelper 50;check_version org.seraph.shopfix 48
[ -z "$(pidof com.heavenburnsred.seraph 2>/dev/null || true)" ] || { echo '请先正常结束游戏'; exit 97; }
host;lock_control;request stop;/system/bin/sh "$MOD/host.sh" "$MOD" "$STATE" --verify-stopped;unlock_control
STAGE="/data/local/tmp/seraph-repair-r4-install-$$";mkdir -m 755 "$STAGE"; chcon u:object_r:shell_data_file:s0 "$STAGE"
cp "$HERE/manager-0.5.19-v93-repair-r1.apk" "$STAGE/manager.apk";chmod 644 "$STAGE/manager.apk";chcon u:object_r:shell_data_file:s0 "$STAGE/manager.apk"
pm install -r "$STAGE/manager.apk"
for f in base.apk split_android_assetpack.apk split_config.arm64_v8a.apk split_gpdeku.apk split_gpdeku.config.arm64_v8a.apk; do cp "$HERE/client/$f" "$STAGE/$f";chmod 644 "$STAGE/$f";chcon u:object_r:shell_data_file:s0 "$STAGE/$f";done
pm install -r "$STAGE/base.apk" "$STAGE/split_android_assetpack.apk" "$STAGE/split_config.arm64_v8a.apk" "$STAGE/split_gpdeku.apk" "$STAGE/split_gpdeku.config.arm64_v8a.apk"
for f in offlinehelper-0.2.6-v50-corner.apk shopfix-0.1.34-v48-r3.apk;do cp "$HERE/modules/$f" "$STAGE/$f";chmod 644 "$STAGE/$f";chcon u:object_r:shell_data_file:s0 "$STAGE/$f";pm install -r "$STAGE/$f";done
sh "$HERE/START.sh"
printf '安装按-r保留数据；没有执行pm clear、导入存档或改变引继身份。\n'

verify_installed_plugins
sh "$HERE/SYNC-SHOPFIX-CONFIG.sh"
