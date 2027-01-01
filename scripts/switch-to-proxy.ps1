# 游戏流量切到记录代理 8444 并重启游戏
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$g = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed'
Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep 2
$toml = "$g\clientpatch\clientpatch.toml"
$t = [IO.File]::ReadAllText($toml, [Text.Encoding]::UTF8)
$t = $t.Replace('http://127.0.0.1:8443', 'http://127.0.0.1:8444')
[IO.File]::WriteAllText($toml, $t, (New-Object System.Text.UTF8Encoding $false))
Select-String -Path $toml -Pattern 'api_base|platform_base' | ForEach-Object { $_.Line.Trim() }
Remove-Item "$g\BepInEx\.clientpatch-restarts" -Force -ErrorAction SilentlyContinue
Get-ChildItem 'C:\Users\Silent\Documents\seraph\logs\conn-*.bin' -ErrorAction SilentlyContinue | Remove-Item -Force
Start-Process -FilePath "$g\HeavenBurnsRed.exe" -WorkingDirectory $g
Start-Sleep 15
$game = Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue
'game: ' + $(if ($game) { '运行中 PID=' + $game.Id } else { '未运行' })
