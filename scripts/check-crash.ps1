# 检查启动崩溃后的日志状态
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$g = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed'
$game = Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue
'game 进程: ' + $(if ($game) { '运行 PID=' + $game.Id } else { '已退出' })
$lo = "$g\BepInEx\LogOutput.log"
if (Test-Path $lo) {
    'LogOutput: ' + (Get-Item $lo).LastWriteTime.ToString('HH:mm:ss') + ' ' + (Get-Item $lo).Length + 'B'
    '--- LogOutput 最后 25 行 ---'
    Get-Content $lo -Encoding UTF8 | Select-Object -Last 25 | ForEach-Object { $_.Line }
} else { 'LogOutput 不存在' }
$d = 'C:\Users\Silent\AppData\LocalLow\wfs\HeavenBurnsRed.clientpatch.isolated'
Get-ChildItem $d -Filter 'Player*.log' -ErrorAction SilentlyContinue | ForEach-Object { '{0}  {1}B  {2}' -f $_.Name, $_.Length, $_.LastWriteTime.ToString('HH:mm:ss') }
