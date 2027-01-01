# 查 selectfix 后这次 62008282 十连的插桩追踪
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$g = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed'
$game = Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue
'game: ' + $(if ($game) { 'running PID=' + $game.Id + ' started ' + $game.StartTime.ToString('HH:mm:ss') } else { 'not running' })
$log = "$g\BepInEx\LogOutput.log"
if (Test-Path $log) {
    $lines = Get-Content $log -Encoding UTF8
    'lines: ' + $lines.Count + '  lastwrite: ' + (Get-Item $log).LastWriteTime.ToString('HH:mm:ss')
    $i = 0
    foreach ($l in $lines) {
        $i++
        if ($l -match 'Lottery|HcSync|DCC Sync|DCC Resume|QueueCount') {
            '{0}: {1}' -f $i, ($l -replace '\[DrawDebug\]', '' -replace '\[Info   : DrawDebug\]', '')
        }
    }
}
