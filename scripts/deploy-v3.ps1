# 编译部署 v3 插件并重启游戏验证
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$env:DOTNET_ROOT = 'C:\Users\Silent\Documents\seraph\tools\dotnet-sdk\dotnet'
$env:DOTNET_CLI_TELEMETRY_OPTOUT = '1'
$g = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed'
Set-Location 'C:\Users\Silent\Documents\seraph\tools\drawdebug'
& "$env:DOTNET_ROOT\dotnet.exe" build -c Release | Out-Null
$game = Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue
if ($game) { $game | Stop-Process -Force; Start-Sleep 2 }
Copy-Item 'C:\Users\Silent\Documents\seraph\tools\drawdebug\bin\Release\net6.0\DrawDebug.dll' "$g\BepInEx\plugins\DrawDebug.dll" -Force
Remove-Item "$g\BepInEx\LogOutput.log" -Force -ErrorAction SilentlyContinue
Start-Process -FilePath "$g\HeavenBurnsRed.exe" -WorkingDirectory $g
Start-Sleep 40
$game = Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue
'game: ' + $(if ($game) { '运行中 PID=' + $game.Id } else { '已退出(崩)' })
if (Test-Path "$g\BepInEx\LogOutput.log") {
    Get-Content "$g\BepInEx\LogOutput.log" -Encoding UTF8 | Select-String -Pattern 'v2 loaded|已挂钩|patch 失败|未找到' | Select-Object -Last 6 | ForEach-Object { $_.Line }
}
