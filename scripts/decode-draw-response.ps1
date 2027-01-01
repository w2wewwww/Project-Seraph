# 解码最近两次 draw 响应（1连成功 / 10连冻结）
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$env:PGPASSWORD = (Get-Content 'C:\Users\Silent\Documents\seraph\secrets\pg_lilypad.txt' -Raw).Trim()
$psql = 'C:\Users\Silent\Documents\seraph\postgres\pgsql\bin\psql.exe'
$b1 = & $psql -h 127.0.0.1 -U lilypad -d lilypad -t -A -c "select response->>'body' from request_results where created_at::text like '2026-11-05 18:33:34%' and request_key like '%lottery/draw%';"
$b10 = & $psql -h 127.0.0.1 -U lilypad -d lilypad -t -A -c "select response->>'body' from request_results where created_at::text like '2026-11-05 18:34:57%' and request_key like '%lottery/draw%';"
Remove-Item Env:PGPASSWORD
if (-not $b1 -or -not $b10) { '响应记录未找到'; exit 1 }
$out = 'C:\Users\Silent\Documents\seraph\tools\il2cppdumper\decoded'
$b1  | & 'C:\Users\Silent\Documents\seraph\upstream\decodetool\decodetool.exe' > "$out\draw-1ok-1833.json" 2>&1
$b10 | & 'C:\Users\Silent\Documents\seraph\upstream\decodetool\decodetool.exe' > "$out\draw-10frozen-1834.json" 2>&1
'解码完成'
