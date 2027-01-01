# 修复双启动崩溃：禁用 clientpatch 侧 bepinex，保留 winhttp 劫持，先无插件验证
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$g = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed'
Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep 2
# 1) clientpatch.toml [bepinex] enable=false —— 不再双重加载 doorstop
$toml = "$g\clientpatch\clientpatch.toml"
$t = [IO.File]::ReadAllText($toml, [Text.Encoding]::UTF8)
$t = $t -replace '(?m)^\[bepinex\]\r?\nenable = true', "[bepinex]`nenable = false"
[IO.File]::WriteAllText($toml, $t, (New-Object System.Text.UTF8Encoding $false))
'clientpatch bepinex 已禁用'
# 2) 暂时移走诊断插件（隔离变量）
Move-Item "$g\BepInEx\plugins\DrawDebug.dll" 'C:\Users\Silent\Documents\seraph\tools\drawdebug\DrawDebug.dll.staged' -Force
'插件已暂离'
# 3) 启动验证
Start-Process -FilePath "$g\HeavenBurnsRed.exe" -WorkingDirectory $g
Start-Sleep 45
$game = Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue
'game: ' + $(if ($game) { '运行中 PID=' + $game.Id + ' CPU=' + $game.CPU } else { '已退出(崩)' })
if (Test-Path "$g\BepInEx\LogOutput.log") { 'LogOutput: ' + (Get-Item "$g\BepInEx\LogOutput.log").LastWriteTime.ToString('HH:mm:ss') }
$p = 'C:\Users\Silent\AppData\LocalLow\wfs\HeavenBurnsRed.clientpatch.isolated\Player.log'
if (Test-Path $p) { 'Player.log 最后写入: ' + (Get-Item $p).LastWriteTime.ToString('HH:mm:ss') + ' ' + (Get-Item $p).Length + 'B' }
