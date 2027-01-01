#!/system/bin/sh
S=/storage/emulated/0/Android/data/com.heavenburnsred.seraph/files/UnityCache/Shared
fix() {
  ck="$1"; v="$2"
  rm -rf "$S/$ck" "$S/$v"
  mkdir -p "$S/$ck/$v"
  mv "$S/$ck.swp" "$S/$ck/$v/__data" 2>/dev/null
  mv "$S/$v.swp" "$S/$ck/$v/__data" 2>/dev/null
  chown -R 10572:10572 "$S/$ck"
  chmod -R 750 "$S/$ck"
}
fix 3dd20f5727524716181147c570b8f16d de2742667f5daa7e74d2c5dc7a12028e
fix 31d9f4d45eec97255a4835ba9d792caa 103a8fb5735cc411fa6611d722864982
fix 6e1cece8e6826c6a84af678ce519ed01 e26eda18d616bc7444d9b16ec96577c5
fix 5e6c4f96055b94589e3294beebd79de4 35ae6e1f0708409cfdc59c708de7edf0
echo RESULT:
find $S/3dd20f5727524716181147c570b8f16d $S/31d9f4d45eec97255a4835ba9d792caa $S/6e1cece8e6826c6a84af678ce519ed01 $S/5e6c4f96055b94589e3294beebd79de4 -name __data 2>/dev/null
