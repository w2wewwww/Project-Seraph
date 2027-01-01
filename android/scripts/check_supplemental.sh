#!/system/bin/sh
SR=/storage/emulated/0/Android/data/com.heavenburnsred.seraph/files/SeraphResources/Android/6.13.0
for h in 0999936dd652093fb9ca0e0518e1c13e 5faca260793cf6f3c50ff0f2669dc618 b18abe1f0fc1a1a05172e403cfd1e80a e4697c2980d3c329f7c2d324d473465f e554c4de4c9f4b74bf36cac5952a33b5; do
  if [ -f "$SR/$h.bundle" ]; then echo "OK $h"; else echo "MISSING $h"; fi
done
