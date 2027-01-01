#!/system/bin/sh
set -eu
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$HERE"
sha256sum -c SHA256SUMS
printf '\n套件文件校验完成；APK签名由Android安装时继续验证。\n'
