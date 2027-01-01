# Server admin panel launcher (pool management) - checks deps, starts bridge in background, opens browser
# Usage: .\start-server-admin.ps1              check + start + open browser
#        .\start-server-admin.ps1 -CheckOnly   check only
#        .\start-server-admin.ps1 -Stop        stop the panel bridge (leaves PostgreSQL and lilypad alone)
#        .\start-server-admin.ps1 -NoBrowser   start without opening the browser
param(
    [switch]$CheckOnly,
    [switch]$Stop,
    [switch]$NoBrowser,
    [int]$Port = 8767
)
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$pgbin = Join-Path $root "postgres\pgsql\bin"
$data  = Join-Path $root "pgdata"
$logs  = Join-Path $root "logs"
$game  = "http://127.0.0.1:8443"
$tool  = "http://127.0.0.1:$Port"

function Test-Url([string]$u) {
    try { Invoke-RestMethod $u -TimeoutSec 3 | Out-Null; return $true } catch { return $false }
}
function Wait-Url([string]$u, [int]$tries) {
    foreach ($i in 1..$tries) { Start-Sleep 1; if (Test-Url $u) { return $true } }
    return $false
}
function Get-PanelProcess {
    Get-CimInstance Win32_Process -Filter "Name = 'powershell.exe'" -ErrorAction SilentlyContinue |
        Where-Object { $_.CommandLine -match "server-admin-server\.ps1" -and $_.ProcessId -ne $PID }
}

Write-Host "[1/3] PostgreSQL..."
& (Join-Path $pgbin "pg_ctl.exe") -D $data status *> $null
if ($LASTEXITCODE -eq 0) { Write-Host "  running" }
elseif ($CheckOnly) { Write-Host "  not running (-CheckOnly will not start it)" }
else {
    & (Join-Path $pgbin "pg_ctl.exe") -D $data -l (Join-Path $logs "postgres.log") -w start
    Write-Host "  started"
}

Write-Host "[2/3] lilypad ($game)..."
if (Test-Url "$game/readyz") { Write-Host "  running" }
elseif ($CheckOnly) { Write-Host "  not running (-CheckOnly will not start it)" }
elseif ($Stop) { Write-Host "  not running" }
else {
    $ly = Join-Path $root "lilypad"
    Start-Process -FilePath (Join-Path $ly "lilypad.exe") -ArgumentList "-config","config.local.yaml" `
        -WorkingDirectory $ly -WindowStyle Hidden `
        -RedirectStandardOutput (Join-Path $logs "lilypad.out") `
        -RedirectStandardError (Join-Path $logs "lilypad.err")
    if (-not (Wait-Url "$game/readyz" 15)) { throw "lilypad failed to start, check logs\lilypad.err" }
    Write-Host "  started"
}

Write-Host "[3/3] server admin panel ($tool)..."
if ($Stop) {
    $procs = @(Get-PanelProcess)
    if ($procs.Count -eq 0) { Write-Host "  no panel process running" }
    else {
        $procs | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }
        Write-Host "  stopped $($procs.Count) process(es) (nothing on disk touched)"
    }
    exit 0
}

if (Test-Url "$tool/api/health") { Write-Host "  running" }
elseif ($CheckOnly) { Write-Host "  not running (-CheckOnly will not start it)" }
else {
    Start-Process -FilePath (Join-Path $env:SystemRoot "System32\WindowsPowerShell\v1.0\powershell.exe") `
        -ArgumentList "-NoProfile","-ExecutionPolicy","Bypass","-File",(Join-Path $PSScriptRoot "server-admin-server.ps1"),"-Port",$Port `
        -WorkingDirectory $PSScriptRoot -WindowStyle Hidden `
        -RedirectStandardOutput (Join-Path $logs "server-admin.out") `
        -RedirectStandardError (Join-Path $logs "server-admin.err")
    if (-not (Wait-Url "$tool/api/health" 15)) { throw "panel failed to start, check logs\server-admin.err" }
    Write-Host "  started in background"
}

if ($CheckOnly) { Write-Host "checks ok (nothing started)"; exit 0 }
if (-not $NoBrowser) { Start-Process $tool }
Write-Host "Open $tool and log in with the adminToken from lilypad\config.local.yaml."
Write-Host "The bridge is windowless; rerun this script after a reboot. Stop with: .\start-server-admin.ps1 -Stop"
