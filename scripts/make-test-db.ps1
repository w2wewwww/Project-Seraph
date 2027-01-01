# 收尾：删测试库、确认 lilypad 状态
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$env:PGPASSWORD = (Get-Content 'C:\Users\Silent\Documents\seraph\secrets\pg_superuser.txt' -Raw).Trim()
$psql = 'C:\Users\Silent\Documents\seraph\postgres\pgsql\bin\psql.exe'
& $psql -h 127.0.0.1 -U postgres -d postgres -c "drop database if exists lilypad_gaugetest;"
Remove-Item Env:PGPASSWORD
& 'C:\Users\Silent\Documents\seraph\postgres\pgsql\bin\pg_ctl.exe' -D 'C:\Users\Silent\Documents\seraph\pgdata' status
