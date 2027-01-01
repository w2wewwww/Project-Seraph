# 一键检查服务并启动 HBR（无需 Steam 运行，clientpatch 将自动使用 stub 模式）
# 用法: .\launch-game.ps1            检查 + 启动游戏
#       .\launch-game.ps1 -CheckOnly  只检查服务，不启动
param([switch]$CheckOnly)
$ErrorActionPreference = "Stop"
$root  = Split-Path -Parent $PSScriptRoot
$pgbin = Join-Path $root "postgres\pgsql\bin"
$data  = Join-Path $root "pgdata"
$game  = "E:\SteamLibrary\steamapps\common\HeavenBurnsRed"

Write-Host "[1/4] PostgreSQL..."
& (Join-Path $pgbin "pg_ctl.exe") -D $data status *> $null
if ($LASTEXITCODE -ne 0) {
    & (Join-Path $pgbin "pg_ctl.exe") -D $data -l (Join-Path $root "logs\postgres.log") -w start
    Write-Host "  已启动"
} else { Write-Host "  运行中" }

Write-Host "[2/4] lilypad (:8443)..."
try { Invoke-RestMethod http://127.0.0.1:8443/readyz -TimeoutSec 3 | Out-Null; Write-Host "  运行中" }
catch {
    $ly = Join-Path $root "lilypad"
    Start-Process -FilePath (Join-Path $ly "lilypad.exe") -ArgumentList "-config","config.local.yaml" `
        -WorkingDirectory $ly -WindowStyle Hidden `
        -RedirectStandardOutput (Join-Path $root "logs\lilypad.out") `
        -RedirectStandardError (Join-Path $root "logs\lilypad.err")
    $ok = $false
    foreach ($i in 1..15) { Start-Sleep 1; try { Invoke-RestMethod http://127.0.0.1:8443/readyz -TimeoutSec 2 | Out-Null; $ok = $true; break } catch {} }
    if (-not $ok) { throw "lilypad 启动失败，查看 logs\lilypad.err" }
    Write-Host "  已启动"
}

Write-Host "[3/4] 客户端补丁文件..."
foreach ($f in @("version.dll","manager.exe","clientpatch\clientpatch.toml")) {
    if (-not (Test-Path (Join-Path $game $f))) { throw "缺少 $game\$f" }
}
Write-Host "  齐全"

$steamRunning = Get-Process steam -ErrorAction SilentlyContinue
$toml = Join-Path $game "clientpatch\clientpatch.toml"
$steamMode = "auto"
$m = Select-String -Path $toml -Pattern 'mode\s*=\s*"([a-z_]+)"' | Select-Object -First 1
if ($m) { $steamMode = $m.Matches[0].Groups[1].Value }
if ($steamRunning) { Write-Host "[4/4] Steam 在运行 + [steam] mode=$steamMode" }
else { Write-Host "[4/4] Steam 未运行 -> 走 stub（无需 Steam）" }

if ($CheckOnly) { Write-Host "检查通过（未启动游戏）"; exit 0 }

# [steam] mode="auto" 只在 Steam 未运行时才打桩。Steam 在跑而进程不是 Steam 拉起时，
# 游戏拿不到 1973710 的会话票据，cpp_gamelib_steam.dll 约 30 秒后在支付序章
# (Payment.isDeviceChanged/authorize) 读空指针 AV，标题栏变成 "clientpatch — crash"。
# 所以直接起 exe 要求 mode="stub"，让补丁始终在进程内假 steamclient。
if ($steamRunning -and $steamMode -ne "stub") {
    throw 'Steam 正在运行而 [steam] mode 是 ' + $steamMode + '：直接起 exe 会崩。把 ' + $toml + ' 改成 mode="stub"，或从 Steam 启动'
}
Start-Process -FilePath (Join-Path $game "HeavenBurnsRed.exe") -WorkingDirectory $game
Write-Host "游戏已启动（不依赖 Steam 拉起）。标题栏出现 '— clientpatch → 127.0.0.1' 即重定向生效。"
