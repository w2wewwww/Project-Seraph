#!/system/bin/sh
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$HERE/common.sh"
need_root; host; helper
am start-foreground-service --user 0 -n org.seraph.manager/org.seraph.manager.NativeServerService -a org.seraph.manager.START_NATIVE --es command_id "repair-r1-start-$(date +%s)"
tries=0; while [ "$tries" -lt 150 ]; do
 if service_ready; then printf '\n最新版服务已通过实际PID/执行路径/HTTP健康检查。\n'; exit 0; fi
 tries=$((tries+1)); /system/bin/toybox sleep 1
 done
printf '未确认服务就绪；查看DOCTOR和manager-status，不清数据、不重放。\n'; exit 98

if ! sh "$HERE/VERIFY-PLUGINS.sh" --installed;then echo "模块不是本套件已验证版本；请正常退出游戏后运行INSTALL-PLUGINS.sh，服务器未据此清数据";fi
