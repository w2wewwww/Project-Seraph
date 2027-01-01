# 检查 lilypad 数据库会话是否有挂起事务/锁等待
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$env:PGPASSWORD = (Get-Content 'C:\Users\Silent\Documents\seraph\secrets\pg_lilypad.txt' -Raw).Trim()
& 'C:\Users\Silent\Documents\seraph\postgres\pgsql\bin\psql.exe' -h 127.0.0.1 -U lilypad -d lilypad -c "select pid, state, wait_event_type, wait_event, now()-xact_start as xact_age, now()-state_change as idle_age, left(query,90) as q from pg_stat_activity where datname='lilypad' and pid != pg_backend_pid() order by xact_start nulls last;"
Remove-Item Env:PGPASSWORD
Get-Process lilypad -ErrorAction SilentlyContinue | ForEach-Object { 'lilypad PID={0} 启动={1} CPU={2}' -f $_.Id, $_.StartTime, $_.CPU }
