# 游戏内容更新后的一条龙：提取 master data → 体检 → 存档快照 → 提升 → 重启 lilypad → 就绪检查
#
# 用法:
#   .\update-masterdata.ps1                 提取+体检+提升+重启（需先退出游戏）
#   .\update-masterdata.ps1 -CheckOnly      只体检当前已安装的 master data
#   .\update-masterdata.ps1 -DryRun         提取+体检，不提升不重启（看会发生什么）
#   .\update-masterdata.ps1 -SkipExtract    复用上次 masterdata\_staging，直接提升+重启
#   .\update-masterdata.ps1 -IncomingMasterDirectory <dir>  体检并部署已解包的 CDN 主数据
#   .\update-masterdata.ps1 -Force          接受新增奖励缺项（仍必须正常退出游戏）
#
# 全程只读本地游戏文件；唯一的网络请求是打到 127.0.0.1:8443/readyz 的就绪检查，
# 不与官服通信，也不改 hosts / 防火墙。
param(
    [string]$GameDir = "E:\SteamLibrary\steamapps\common\HeavenBurnsRed",
    [switch]$CheckOnly,
    [switch]$DryRun,
    [switch]$SkipExtract,
    [switch]$RecoverOnly,
    [string]$IncomingMasterDirectory = '',
    [switch]$Force
)
$ErrorActionPreference = "Stop"

$root    = Split-Path -Parent $PSScriptRoot
. (Join-Path $root 'tools/interopgen/ClientBuild.ps1')
. (Join-Path $root 'tools/masterdecode/MasterDecode.ps1')
. (Join-Path $PSScriptRoot 'UpdateSupport.ps1')
. (Join-Path $PSScriptRoot 'MasterUpdateTransaction.ps1')
$master  = Join-Path $root "masterdata\gamedata\master"
$staging = Join-Path $root "masterdata\_staging"
$backups = Join-Path $root "backups"
$logs    = Join-Path $root "logs"
$pgbin   = Join-Path $root "postgres\pgsql\bin"
$lydir   = Join-Path $root "lilypad"
$hbrip   = Join-Path $root "tools\hbrip\hbrip.exe"
$mchk    = Join-Path $root "tools\mastercheck\mastercheck.exe"
$goExe   = Join-Path $root 'upstream/go/bin/go.exe'
$stamp   = (Get-Date -Format 'yyyyMMdd-HHmmss') + '-' + [Guid]::NewGuid().ToString('N').Substring(0,8)
$readyz  = "http://127.0.0.1:8443/readyz"
$promotionJournal = Join-Path $root 'state/masterdata-promotion.json'

function Assert-ProjectDirectory {
    param([string]$Path)
    $resolved = [IO.Path]::GetFullPath($Path)
    $prefix = [IO.Path]::GetFullPath($root).TrimEnd('\','/') + [IO.Path]::DirectorySeparatorChar
    if (-not $resolved.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) { throw "目录不在项目内：$resolved" }
    $current = $resolved
    while ($current) {
        if ((Test-Path -LiteralPath $current) -and ((Get-Item -LiteralPath $current -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "不处理链接目录：$current" }
        $current = [IO.Path]::GetDirectoryName($current)
    }
    if (Test-Path -LiteralPath $resolved) {
        if (Get-ChildItem -LiteralPath $resolved -Recurse -Force | Where-Object { $_.Attributes -band [IO.FileAttributes]::ReparsePoint } | Select-Object -First 1) { throw "目录内含链接：$resolved" }
    }
    return $resolved
}

function Invoke-Native {
    param([string]$Exe, [string[]]$Arguments, [string]$LogFile)
    # 原生命令的 stderr 不该被 PowerShell 当成终止性错误
    $prev = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    $text = & $Exe @Arguments 2>&1 | Out-String
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prev
    if ($LogFile) { $text | Set-Content -Path $LogFile -Encoding UTF8 }
    [pscustomobject]@{ Code = $code; Text = $text }
}

function Get-MasterCensus {
    param([string]$Dir, [string]$Tag)
    $log = Join-Path $logs "mastercheck-$Tag.txt"
    $r = Invoke-Native $mchk @("-data", $Dir) $log
    # 0 = 无阻塞，3 = 有未解决的奖励引用，其它 = 读不了数据。
    if ($r.Code -ne 0 -and $r.Code -ne 3) {
        throw "mastercheck 读不了 $Dir（退出码 $($r.Code)），见 $log"
    }
    $m = [regex]::Match($r.Text, 'blocked mission rewards=(\d+) \(across (\d+) missions\) granted-with-gap=(\d+)')
    if (-not $m.Success) { throw "mastercheck 输出无法解析，见 $log" }
    [pscustomobject]@{
        Blocked  = [int]$m.Groups[1].Value
        Missions = [int]$m.Groups[2].Value
        Gap      = [int]$m.Groups[3].Value
        Log      = $log
    }
}

function Get-MasterFileCount {
    param([string]$Dir)
    @(Get-ChildItem $Dir -Filter "Master*.json" -File -ErrorAction SilentlyContinue).Count
}

function Show-Census {
    param([string]$Label, $C)
    Write-Host ("  {0}: 阻塞奖励={1}（涉及 {2} 个任务） 已发放但缺数据={3}" -f $Label, $C.Blocked, $C.Missions, $C.Gap)
}

function Ensure-MasterCheck {
    $toolRoot=Join-Path $root 'tools/mastercheck'
    $manifestPath=Join-Path $toolRoot 'mastercheck-build.json'
    $sourceNames=@('go.mod')+@(Get-ChildItem -LiteralPath $toolRoot -Filter '*.go' -File | Where-Object { $_.Name -notlike '*_test.go' } | Sort-Object Name | ForEach-Object Name)
    $sourceParts=@(foreach ($sourceName in $sourceNames) { $sourceName+'='+(Get-FileHash -LiteralPath (Join-Path $toolRoot $sourceName)).Hash.ToLowerInvariant() })
    $sourceHash=Get-UpdateBytesHash ([Text.Encoding]::UTF8.GetBytes(($sourceParts -join "`n")))
    try {
        $manifest=Get-Content -LiteralPath $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
        if ($manifest.source_sha256 -eq $sourceHash -and (Get-FileHash -LiteralPath $mchk).Hash -eq $manifest.binary_sha256) { return }
    } catch {}
    if (-not (Test-Path $goExe)) {
        $goCommand=Get-Command go.exe -ErrorAction SilentlyContinue
        if ($goCommand) { $script:goExe=$goCommand.Source } else { throw 'mastercheck 需要按当前源码重建，但没有找到项目内或 PATH 上的 Go。' }
    }
    Write-Host '  mastercheck 源码或二进制记录不匹配，正在重建当前检查器...'
    $temporary=Join-Path $toolRoot ('mastercheck.part-'+[Guid]::NewGuid().ToString('N')+'.exe')
    Assert-ClientPlainPath $temporary
    Push-Location $toolRoot
    try {
        $built=Invoke-Native $goExe @('build','-trimpath','-buildvcs=false','-ldflags=-s -w','-o',$temporary,'.') (Join-Path $logs 'mastercheck-build.log')
        if ($built.Code -ne 0 -or -not (Test-Path -LiteralPath $temporary -PathType Leaf)) { throw "mastercheck 构建失败（退出码 $($built.Code)），原检查器已保留。" }
        Write-UpdateBytesAtomic -Path $mchk -Bytes ([IO.File]::ReadAllBytes($temporary))
        Write-ClientJsonAtomic -Path $manifestPath -Value @{source_sha256=$sourceHash;binary_sha256=(Get-FileHash -LiteralPath $mchk).Hash.ToLowerInvariant();built_at=[DateTime]::UtcNow.ToString('o')}
    } finally { Pop-Location; if ([IO.File]::Exists($temporary)) { [IO.File]::Delete($temporary) } }
}

function Save-DatabaseSnapshot {
    $file = Join-Path $backups "db-$stamp.dump"
    $previousPgPassword = [Environment]::GetEnvironmentVariable('PGPASSWORD', 'Process')
    $env:PGPASSWORD = (Get-Content (Join-Path $root "secrets\pg_lilypad.txt") -Raw).Trim()
    try {
        $r = Invoke-Native (Join-Path $pgbin "pg_dump.exe") `
            @("-h", "127.0.0.1", "-p", "5432", "-U", "lilypad", "-d", "lilypad", "-Fc", "-f", $file) $null
    } finally { [Environment]::SetEnvironmentVariable('PGPASSWORD', $previousPgPassword, 'Process') }
    if ($r.Code -ne 0 -or -not (Test-Path $file) -or (Get-Item -LiteralPath $file).Length -eq 0) {
        throw "pg_dump 失败（退出码 $($r.Code)）：$($r.Text)"
    }
    Write-Host ("  已快照 backups\{0}（{1:N0} KB）" -f (Split-Path $file -Leaf), ((Get-Item $file).Length / 1KB))
    Write-Host "  需要回滚数据库时：& `"$pgbin\pg_restore.exe`" --clean --if-exists -h 127.0.0.1 -U lilypad -d lilypad `"$file`""
}

function Stop-Lilypad {
    $exe = Join-Path $lydir "lilypad.exe"
    $procs = @(Get-Process lilypad -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe })
    if ($procs.Count -eq 0) { return }
    $procs | ForEach-Object { Stop-Process -Id $_.Id }
    foreach ($i in 1..15) {
        if (-not (Get-Process -Id $procs[0].Id -ErrorAction SilentlyContinue)) { return }
        Start-Sleep 1
    }
    Write-Host "  旧进程 15s 内没退出，强制结束"
    $procs | ForEach-Object { Stop-Process -Id $_.Id -Force }
    Start-Sleep 1
}

function Start-Lilypad {
    $exe = Join-Path $lydir "lilypad.exe"
    Start-Process -FilePath $exe -ArgumentList "-config", "config.local.yaml" `
        -WorkingDirectory $lydir -WindowStyle Hidden `
        -RedirectStandardOutput (Join-Path $logs "lilypad.out") `
        -RedirectStandardError (Join-Path $logs "lilypad.err")
    foreach ($i in 1..25) {
        Start-Sleep 1
        try { Invoke-RestMethod $readyz -TimeoutSec 2 | Out-Null; return } catch {}
    }
    throw "lilypad 25s 内没有就绪，见 logs\lilypad.err"
}

$masterUpdateLock = $null
try {
if (-not $CheckOnly -and -not $DryRun) { $masterUpdateLock = Open-UpdateLock (Join-Path $root 'state/masterdata-update.lock') }
Write-Host "[1/6] 环境检查..."
if ($CheckOnly -and $DryRun) { throw "-CheckOnly 与 -DryRun 不能同时使用" }
if (-not (Test-Path $master)) { throw "找不到当前 master data：$master" }
Ensure-MasterCheck
if (-not $CheckOnly -and (Test-Path -LiteralPath $promotionJournal)) {
    if ($DryRun) { throw '存在未恢复的主数据提升事务，请先正常恢复更新。' }
    Assert-UpdateGameIdle -GameDir $GameDir
    Restore-MasterPromotion -Root $root -MasterDirectory $master -IncomingDirectory (Join-Path $staging 'gamedata/master') -BackupRoot $backups -JournalPath $promotionJournal -StopService { Stop-Lilypad } -StartService { Start-Lilypad }
}
if ($RecoverOnly) { Write-Host '主数据中断恢复已完成，无未处理的提升事务。'; exit 0 }

if ($CheckOnly) {
    Write-Host "[2/6] 只体检已安装的 master data..."
    $c = Get-MasterCensus $master "installed"
    Show-Census "现状" $c
    Write-Host "  明细见 logs\mastercheck-installed.txt（全量清单加 -list 参数跑 mastercheck）"
    exit 0
}

Write-Host "[2/6] 体检当前已安装的 master data（作为基线）..."
if (-not (Test-Path $GameDir)) { throw "找不到游戏目录：$GameDir（用 -GameDir 指定）" }
if (-not (Test-Path $hbrip)) { throw "找不到 hbrip：$hbrip" }
$before = Get-MasterCensus $master "before"
Show-Census "基线" $before

Write-Host "[3/6] 准备待更新 master data..."
if ($IncomingMasterDirectory) {
    $source = Assert-ProjectDirectory $IncomingMasterDirectory
    if (-not (Test-Path -LiteralPath $source -PathType Container)) { throw "找不到传入的 master 目录：$source" }
    . (Join-Path $root 'tools\interopgen\ClientBuild.ps1')
    . (Join-Path $root 'tools\masterdecode\MasterDecode.ps1')
    Assert-MasterDecodeDirectory -Directory $source | Out-Null
    if (Test-Path -LiteralPath (Join-Path $source '_master-ready.json')) { Assert-CurrentClientMasterData -GameDir $GameDir -Directory $source | Out-Null }
    if ($source.StartsWith(([IO.Path]::GetFullPath($staging).TrimEnd('\','/') + '\'), [StringComparison]::OrdinalIgnoreCase) -or $source -eq [IO.Path]::GetFullPath($staging) -or $source -eq [IO.Path]::GetFullPath($master)) { throw '传入目录不能是已安装目录或本地提取暂存目录。' }
    $staging = Assert-ProjectDirectory $staging
    if (Test-Path -LiteralPath $staging) { Remove-Item -LiteralPath $staging -Recurse -Force }
    $prepared = Join-Path $staging 'gamedata\master'
    New-Item -ItemType Directory -Path $prepared -Force | Out-Null
    Get-ChildItem -LiteralPath $source -File | Where-Object { $_.Name -cmatch '^Master[A-Za-z0-9_]+\.(json|bin)$' } | ForEach-Object { Copy-Item -LiteralPath $_.FullName -Destination $prepared }
    foreach ($metadataName in @('_decode-report.json','_master-ready.json','_master-files.json','.save-sync-master-types')) {
        if (Test-Path -LiteralPath (Join-Path $source $metadataName)) { Copy-Item -LiteralPath (Join-Path $source $metadataName) -Destination $prepared }
    }
    Write-Host "  采用已校验的 CDN 主数据：$source"
} elseif (-not $SkipExtract) {
    $staging = Assert-ProjectDirectory $staging
    if (Test-Path -LiteralPath $staging) { Remove-Item -LiteralPath $staging -Recurse -Force }
    New-Item -ItemType Directory -Path $staging -Force | Out-Null
    $r = Invoke-Native $hbrip @("scripts", $GameDir, $staging) (Join-Path $logs "hbrip-$stamp.log")
    if ($r.Code -ne 0) { throw "hbrip 提取失败（退出码 $($r.Code)），见 logs\hbrip-$stamp.log" }
}
$incoming = Join-Path $staging "gamedata\master"
if (-not (Test-Path $incoming)) { throw "提取结果里没有 master 目录：$incoming" }
foreach ($f in @("MasterMission", "MasterReward", "MasterItem", "MasterAccessory", "MasterTitleBadge", "MasterTermStockItem")) {
    if (-not (Test-Path (Join-Path $incoming "$f.json"))) { throw "提取结果缺少 $f.json，提取不完整" }
}
$inCount, $nowCount = (Get-MasterFileCount $incoming), (Get-MasterFileCount $master)
if ($inCount -lt $nowCount -and -not $IncomingMasterDirectory) {
    throw "提取到 $inCount 个 Master*.json，比已安装的 $nowCount 少 —— 判定为提取不完整，未做任何改动"
}
Write-Host "  Master*.json $nowCount -> $inCount 个"

Write-Host "[4/6] 体检新数据..."
$after = Get-MasterCensus $incoming "after"
Show-Census "新数据" $after
if ($after.Blocked -gt $before.Blocked) {
    Write-Host "  新增 $($after.Blocked - $before.Blocked) 个阻塞任务奖励：lilypad 还没实现对应 category 的发放逻辑"
    if (-not $Force) {
        throw "体检不通过。先补发放逻辑，或确认可以接受这些任务领不了再用 -Force 提升。明细见 $($after.Log)"
    }
}
if ($after.Gap -gt $before.Gap) {
    if (-not $Force) { throw "新数据有 $($after.Gap - $before.Gap) 个已发放奖励缺少对应资源，未提升。见 $($after.Log)" }
    Write-Warning "显式 -Force 接受 $($after.Gap - $before.Gap) 个奖励资源缺项。"
}

if ($DryRun) {
    Write-Host "[5/6] -DryRun：跳过提升与重启。提取结果保留在 $incoming"
    Write-Host "[6/6] -DryRun：完成（当前部署未改动）"
    exit 0
}

# A resumed update with identical table bytes needs no new save snapshot or restart.
$installedFiles = @(Get-ChildItem -LiteralPath $master -File | Where-Object { $_.Name -cmatch '^Master[A-Za-z0-9_]+\.(json|bin)$' })
$incomingFiles = @(Get-ChildItem -LiteralPath $incoming -File | Where-Object { $_.Name -cmatch '^Master[A-Za-z0-9_]+\.(json|bin)$' })
$sameTables = $installedFiles.Count -eq $incomingFiles.Count
$sameTypes = $true
$installedTypesPath = Join-Path $master '.save-sync-master-types'
$incomingTypesPath = Join-Path $incoming '.save-sync-master-types'
$installedHasTypes = Test-Path -LiteralPath $installedTypesPath -PathType Leaf
$incomingHasTypes = Test-Path -LiteralPath $incomingTypesPath -PathType Leaf
if ($installedHasTypes -ne $incomingHasTypes) { $sameTypes = $false }
elseif ($incomingHasTypes) { $sameTypes = (Get-FileHash -LiteralPath $installedTypesPath).Hash -eq (Get-FileHash -LiteralPath $incomingTypesPath).Hash }
if ($sameTables) {
    foreach ($file in $incomingFiles) {
        $installedPath = Join-Path $master $file.Name
        if (-not (Test-Path -LiteralPath $installedPath -PathType Leaf) -or (Get-FileHash -LiteralPath $file.FullName).Hash -ne (Get-FileHash -LiteralPath $installedPath).Hash) { $sameTables = $false; break }
    }
}
if ($sameTables -and $sameTypes) {
    $master = Assert-ProjectDirectory $master
    foreach ($metadataName in @('_decode-report.json','_master-ready.json','_master-files.json','.save-sync-master-types')) {
        $metadataPath = Join-Path $incoming $metadataName
        if (Test-Path -LiteralPath $metadataPath) { Copy-Item -LiteralPath $metadataPath -Destination (Join-Path $master $metadataName) -Force }
    }
    Write-Host '[5/6] 表数据与已部署版本逐一一致，已同步来源记录，无需重复创建存档快照。'
    try { Invoke-RestMethod $readyz -TimeoutSec 3 | Out-Null } catch { throw '已部署主数据一致，但 lilypad 未就绪。' }
    Write-Host '[6/6] lilypad 已就绪；本次恢复更新完成。'
    $staging = Assert-ProjectDirectory $staging
    Remove-Item -LiteralPath $staging -Recurse -Force
    exit 0
}

Assert-UpdateGameIdle -GameDir $GameDir

Write-Host "[5/6] 备份存档并提升新 master data..."
Save-DatabaseSnapshot
$bak = Join-Path $backups "master-$stamp"
$master = Assert-ProjectDirectory $master
$incoming = Assert-ProjectDirectory $incoming
$bak = Assert-ProjectDirectory $bak
Write-Host "[6/6] 重启 lilypad 并检查就绪..."
Invoke-MasterPromotion -Root $root -MasterDirectory $master -IncomingDirectory $incoming -BackupRoot $backups -BackupDirectory $bak -JournalPath $promotionJournal -StopService { Stop-Lilypad } -StartService { Start-Lilypad }
Write-Host "  旧数据在 backups\master-$stamp\master"
Write-Host "  :8443 已就绪，正在使用新的 master data"
# Only rotate this script's timestamped backups after the service is ready.
@(Get-ChildItem $backups -Directory -Filter 'master-*' | Where-Object { $_.Name -match '^master-\d{8}-\d{6}(?:-[a-f0-9]{8})?$' } | Sort-Object Name -Descending | Select-Object -Skip 3) |
    ForEach-Object { $oldBackup = Assert-ProjectDirectory $_.FullName; Remove-Item -LiteralPath $oldBackup -Recurse -Force }
# 提升成功后清掉提取现场（lua/ 一直不提升：lilypad 不读，客户端读自己的 bundle）
$staging = Assert-ProjectDirectory $staging
Remove-Item -LiteralPath $staging -Recurse -Force -ErrorAction SilentlyContinue
Write-Host ""
Write-Host ("完成：阻塞任务奖励 {0} -> {1}（明细 {2}）" -f $before.Blocked, $after.Blocked, $after.Log)
Write-Host "进游戏领一次任务奖励（含装饰/称号/期卷）验证后，可以删掉 backups\master-$stamp 之外的旧备份。"
} finally { if ($masterUpdateLock) { $masterUpdateLock.Dispose() } }
