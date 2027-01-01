# 按 clientpatch 契约部署 interop：clientpatch\interop\<build>\interop\ + DONE + marker
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$g = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed'
$src = 'C:\Users\Silent\Documents\seraph\tools\il2cppinterop\gen_out'
$build = '1a63d373af6fc407'
$out = "$g\clientpatch\interop\$build\interop"
if (Test-Path $out) { Remove-Item $out -Recurse -Force }
New-Item -ItemType Directory -Force $out | Out-Null
Copy-Item (Join-Path $src '*.dll') $out -Force
@{ build_id = $build; generated_unix = [DateTimeOffset]::Now.ToUnixTimeSeconds() } |
    ConvertTo-Json | Set-Content (Join-Path $out 'DONE') -Encoding UTF8
@{ build_id = $build; generated_unix = [DateTimeOffset]::Now.ToUnixTimeSeconds() } |
    ConvertTo-Json | Set-Content (Join-Path $g 'clientpatch\interop\clientpatch-interop.json') -Encoding UTF8
'{0} dll + DONE + marker 已部署到 {1}' -f (Get-ChildItem $out -Filter *.dll | Measure-Object).Count, $out
Get-Process manager -ErrorAction SilentlyContinue | Stop-Process -Force
Remove-Item "$g\BepInEx\.clientpatch-restarts" -Force -ErrorAction SilentlyContinue
'清理完成'
