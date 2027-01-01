# 存档管理后台：一键检查依赖服务并在后台拉起编辑器（无窗口常驻）
# 用法: .\start-admin.ps1              检查 + 后台启动 + 打开浏览器
#       .\start-admin.ps1 -CheckOnly   只检查，不启动、不开浏览器
#       .\start-admin.ps1 -Stop        停掉后台服务（不动 PostgreSQL 和 lilypad）
#       .\start-admin.ps1 -NoBrowser   启动但不打开浏览器
param(
    [switch]$CheckOnly,
    [switch]$Stop,
    [switch]$NoBrowser,
    [int]$Port = 8766
)
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$pgbin = Join-Path $root "postgres\pgsql\bin"
$data  = Join-Path $root "pgdata"
$logs  = Join-Path $root "logs"
$portal = "http://127.0.0.1:8443"
$tool   = "http://127.0.0.1:$Port"

function Test-Url([string]$u) {
    try { Invoke-RestMethod $u -TimeoutSec 3 | Out-Null; return $true } catch { return $false }
}
function Wait-Url([string]$u, [int]$tries) {
    foreach ($i in 1..$tries) { Start-Sleep 1; if (Test-Url $u) { return $true } }
    return $false
}
function Get-AdminProcess {
    Get-CimInstance Win32_Process -Filter "Name = 'powershell.exe'" -ErrorAction SilentlyContinue |
        Where-Object { $_.CommandLine -match "admin-server\.ps1" -and $_.ProcessId -ne $PID }
}

Write-Host "[1/3] PostgreSQL..."
& (Join-Path $pgbin "pg_ctl.exe") -D $data status *> $null
if ($LASTEXITCODE -eq 0) { Write-Host "  运行中" }
elseif ($CheckOnly) { Write-Host "  未运行（-CheckOnly 不启动）" }
else {
    & (Join-Path $pgbin "pg_ctl.exe") -D $data -l (Join-Path $logs "postgres.log") -w start
    Write-Host "  已启动"
}

Write-Host "[2/3] lilypad ($portal)..."
if (Test-Url "$portal/readyz") { Write-Host "  运行中" }
elseif ($CheckOnly) { Write-Host "  未运行（-CheckOnly 不启动）" }
elseif ($Stop) { Write-Host "  未运行" }
else {
    $ly = Join-Path $root "lilypad"
    Start-Process -FilePath (Join-Path $ly "lilypad.exe") -ArgumentList "-config","config.local.yaml" `
        -WorkingDirectory $ly -WindowStyle Hidden `
        -RedirectStandardOutput (Join-Path $logs "lilypad.out") `
        -RedirectStandardError (Join-Path $logs "lilypad.err")
    if (-not (Wait-Url "$portal/readyz" 15)) { throw "lilypad 启动失败，查看 logs\lilypad.err" }
    Write-Host "  已启动"
}

Write-Host "[3/3] 存档后台 ($tool)..."
if ($Stop) {
    $procs = @(Get-AdminProcess)
    if ($procs.Count -eq 0) { Write-Host "  没有在运行的后台服务" }
    else {
        $procs | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }
        Write-Host "  已停止 $($procs.Count) 个进程（存档和备份不受影响）"
    }
    exit 0
}

if (Test-Url "$tool/api/health") { Write-Host "  运行中" }
elseif ($CheckOnly) { Write-Host "  未运行（-CheckOnly 不启动）" }
else {
    Start-Process -FilePath (Join-Path $env:SystemRoot "System32\WindowsPowerShell\v1.0\powershell.exe") `
        -ArgumentList "-NoProfile","-ExecutionPolicy","Bypass","-File",(Join-Path $PSScriptRoot "admin-server.ps1"),"-Port",$Port `
        -WorkingDirectory $PSScriptRoot -WindowStyle Hidden `
        -RedirectStandardOutput (Join-Path $logs "admin-service.out") `
        -RedirectStandardError (Join-Path $logs "admin-service.err")
    if (-not (Wait-Url "$tool/api/health" 15)) { throw "存档后台启动失败，查看 logs\admin-service.err" }
    Write-Host "  已后台启动"
}

if ($CheckOnly) { Write-Host "检查通过（未启动任何东西）"; exit 0 }
if (-not $NoBrowser) { Start-Process $tool }
Write-Host "打开 $tool 即用邮箱+门户密码登录（secrets\portal_test_password.txt）。"
Write-Host "服务是无窗口的，重启电脑后要再跑一次这个脚本。停止：.\start-admin.ps1 -Stop"
