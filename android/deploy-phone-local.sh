#!/data/data/com.termux/files/usr/bin/sh
set -eu
log="$HOME/deploy-local.log"
exec >"$log" 2>&1

kit_stage="$HOME/.local/share/seraph-kit-stage"
master_stage="$HOME/.local/share/seraph-master-stage"
instance="$HOME/.local/share/seraph-android-test-local"

rm -rf "$kit_stage" "$master_stage" "$instance" "$HOME/server-kit"
mkdir -p "$kit_stage" "$master_stage"

tar -xzf "$HOME/seraph-server-kit-dev10.tar.gz" -C "$kit_stage"
mv "$kit_stage" "$HOME/server-kit"
kit_stage="$HOME/server-kit"
tar -xzf "$HOME/server-master-6.13.0.tar.gz" -C "$master_stage"

sh "$HOME/server-kit/termux/init.sh" \
  --instance "$instance" \
  --asset-version 6.13.0 \
  --master-source "$master_stage/server-master" \
  --bundle "$HOME/server-kit"

python "$HOME/server-kit/scripts/prepare_sdk_gateway.py" \
  --root "$instance" \
  --consumer-key seraph-android-local \
  --enable-gateway

printf '%s\n' 'PHONE_LOCAL_DEPLOYMENT_READY'
printf 'kit=%s\ninstance=%s\nlog=%s\n' "$HOME/server-kit" "$instance" "$log"
