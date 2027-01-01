$ErrorActionPreference = 'Stop'
# 1) graceful game close
$g = Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue
if ($g) {
  $g | ForEach-Object { [void]$_.CloseMainWindow() }
  $deadline = (Get-Date).AddSeconds(30)
  while ((Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue) -and (Get-Date) -lt $deadline) { Start-Sleep 1 }
  $g2 = Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue
  if ($g2) { $g2 | Stop-Process -Force; Start-Sleep 2; 'game: force-stopped' } else { 'game: closed gracefully' }
} else { 'game: not running' }
# 2) stop the winhttp capture proxy on 8444
$p = Get-Process proxylog -ErrorAction SilentlyContinue
if ($p) { $p | Stop-Process -Force; Start-Sleep 1; 'proxylog: stopped (was PID ' + ($p.Id -join ',') + ')' } else { 'proxylog: not running' }
# 3) confirm ports
foreach ($port in 8443, 8444) {
  $ok = (Test-NetConnection -ComputerName 127.0.0.1 -Port $port -WarningAction SilentlyContinue).TcpTestSucceeded
  "port ${port}: " + $(if ($ok) { 'LISTENING' } else { 'closed' })
}
