# 跟踪 manager interop 生成直到完成
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$g = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed'
$i = "$g\BepInEx\interop"
while ($true) {
    $m = Get-Process manager -ErrorAction SilentlyContinue
    $game = Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue
    $n = 0
    if (Test-Path $i) { $n = (Get-ChildItem $i -Filter *.dll -ErrorAction SilentlyContinue | Measure-Object).Count }
    $mState = if ($m) { '运行 CPU=' + $m.CPU } else { '已退出' }
    $gState = if ($game) { '运行' } else { '未运行' }
    Write-Host ("{0}  manager={1}  interop={2} dll  game={3}" -f (Get-Date -Format 'HH:mm:ss'), $mState, $n, $gState)
    if (-not $m -and $n -gt 0) { Write-Host 'INTEROP_DONE'; break }
    if (-not $m -and $n -eq 0) { Write-Host 'MANAGER_EXITED_NO_INTEROP'; break }
    Start-Sleep 60
}
