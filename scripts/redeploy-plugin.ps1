# 确认无插件稳定后重新部署插件并验证不崩
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$g = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed'
$game = Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue
if ($game) {
    'game 仍稳定: PID=' + $game.Id + ' CPU=' + $game.CPU
} else {
    'game 已退出(不稳定)'; exit 1
}
Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep 2
Move-Item 'C:\Users\Silent\Documents\seraph\tools\drawdebug\DrawDebug.dll.staged' "$g\BepInEx\plugins\DrawDebug.dll" -Force
'插件已回装'
Start-Process -FilePath "$g\HeavenBurnsRed.exe" -WorkingDirectory $g
Start-Sleep 50
$game2 = Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue
'带插件 game: ' + $(if ($game2) { '运行中 PID=' + $game2.Id + ' CPU=' + $game2.CPU } else { '已退出(崩)' })
if (Test-Path "$g\BepInEx\LogOutput.log") {
    'LogOutput: ' + (Get-Item "$g\BepInEx\LogOutput.log").LastWriteTime.ToString('HH:mm:ss') + ' ' + (Get-Item "$g\BepInEx\LogOutput.log").Length + 'B'
    Get-Content "$g\BepInEx\LogOutput.log" -Encoding UTF8 | Select-String -Pattern '已挂钩|Chainloader startup' | Select-Object -Last 3 | ForEach-Object { $_.Line }
}
