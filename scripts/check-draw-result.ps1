# 查最新抽卡记录与插桩追踪，定位仍冻结的池子
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$env:PGPASSWORD = (Get-Content 'C:\Users\Silent\Documents\seraph\secrets\pg_lilypad.txt' -Raw).Trim()
$psql = 'C:\Users\Silent\Documents\seraph\postgres\pgsql\bin\psql.exe'
'=== 最新 6 条 draw ==='
& $psql -h 127.0.0.1 -U lilypad -d lilypad -c "select created_at::text as t, request_key from request_results where request_key like '%lottery/draw%' order by created_at desc limit 6;"
Remove-Item Env:PGPASSWORD
$g = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed'
$game = Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue
'game: ' + $(if ($game) { 'running PID=' + $game.Id + ' started ' + $game.StartTime.ToString('HH:mm:ss') } else { 'not running' })
$log = "$g\BepInEx\LogOutput.log"
if (Test-Path $log) {
    $lines = Get-Content $log -Encoding UTF8
    '--- LogOutput Lottery/HcSync/DCC 追踪（尾部）---'
    $i = 0
    foreach ($l in $lines) {
        $i++
        if ($l -match 'Lottery|HcSync|DCC (Sync|Resume)') { '{0}: {1}' -f $i, ($l -replace '\[DrawDebug\]', '' -replace '\[Info   : DrawDebug\]', '') }
    }
}
