# 私服(lilypad) ↔ 官服 一键切换，并保证两条数据流永不相交
#
# 用法:
#   .\switch-server.ps1                                  只看现状审计（等价 -To status，不改动任何东西）
#   .\switch-server.ps1 -To status                       同上
#   .\switch-server.ps1 -To private                      切回私服：装回补丁 + 起 lilypad
#   .\switch-server.ps1 -To private -Launch              切完直接起游戏（走 launch-game.ps1）
#   .\switch-server.ps1 -To official -ConfirmOfficial    切去官服：收起补丁 + 停 lilypad
#   .\switch-server.ps1 -To official -ConfirmOfficial -StopPostgres   连 Postgres 一起停
#
# 隔离分五层，任何一层不合格都中止且不做后续改动（不会留下半切换状态）：
#   1 补丁本体  官服模式把 game\version.dll 复制到 clientpatch\paused\ 校验后才从游戏目录
#               删除；认不出来源的文件一律归档到 quarantine\，绝不无声删除。
#   2 配置      clientpatch\profiles\{private,official}.toml 两套互斥 profile，切换前
#               逐键校验（Assert-ProfileIsolation），不合规直接报错，-Force 也绕不过。
#   3 本地存档  私服 …\wfs\HeavenBurnsRed.clientpatch.isolated，官服 …\wfs\HeavenBurnsRed；
#               首次进官服前把原始目录里早期无隔离的残留整体归档，让官服从空目录开始。
#   4 本地服务  官服模式停 lilypad（可选停 Postgres）：没有能写的后端就没有回写通道。
#   5 存档备份  每次切换先 pg_dump 一份 backups\db-<时间>-<标签>.dump 并打印回滚命令。
#
# 脚本自身只读写本地文件、只访问 127.0.0.1（readyz），不改 hosts、不碰防火墙、不与官服通信。
# 切到官服后由你从 Steam 启动游戏才会真正连官服 —— 所以 -To official 必须显式给
# -ConfirmOfficial，脚本也绝不在官服模式下自动起游戏。
param(
    [ValidateSet("private", "official", "status")]
    [string]$To = "status",
    [string]$GameDir = "E:\SteamLibrary\steamapps\common\HeavenBurnsRed",
    [switch]$ConfirmOfficial,
    [switch]$NoBackup,
    [switch]$StopPostgres,
    [switch]$Launch,
    [switch]$Force
)
$ErrorActionPreference = "Stop"

$root       = Split-Path -Parent $PSScriptRoot
$profiles   = Join-Path $root "clientpatch\profiles"
$paused     = Join-Path $root "clientpatch\paused"
$dllSource  = Join-Path $root "clientpatch\version.dll"     # 部署时的安装源，与游戏内文件同哈希
$quarantine = Join-Path $root "quarantine"
$stateFile  = Join-Path $root "state\server-mode.json"
$backups    = Join-Path $root "backups"
$logs       = Join-Path $root "logs"
$pgbin      = Join-Path $root "postgres\pgsql\bin"
$pgdata     = Join-Path $root "pgdata"
$lydir      = Join-Path $root "lilypad"
$stamp      = Get-Date -Format "yyyyMMdd-HHmmss"
$readyz     = "http://127.0.0.1:8443/readyz"

$gameDll    = Join-Path $GameDir "version.dll"
$gameToml   = Join-Path $GameDir "clientpatch\clientpatch.toml"
$wfsDir     = Join-Path $env:USERPROFILE "AppData\LocalLow\wfs"
$dirPrivate = Join-Path $wfsDir "HeavenBurnsRed.clientpatch.isolated"
$dirOfficial= Join-Path $wfsDir "HeavenBurnsRed"
$dirFallback= Join-Path $wfsDir "HeavenBurnsRed.official.isolated"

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

function Get-Sha256 {
    param([string]$Path)
    (Get-FileHash -Path $Path -Algorithm SHA256).Hash.ToLower()
}

# 只要 section.key，够读我们关心的那几个键；键值里的行尾注释会被剥掉
function Read-TomlConfig {
    param([string]$Path)
    $map = @{}
    $section = ""
    foreach ($line in Get-Content $Path -Encoding UTF8) {
        $t = $line.Trim()
        if (-not $t -or $t.StartsWith("#")) { continue }
        if ($t -match '^\[(?<s>[A-Za-z0-9_.]+)\]$') { $section = $Matches.s; continue }
        if ($t -match '^(?<k>[A-Za-z0-9_]+)\s*=\s*(?<v>.*)$') {
            # 立即取走捕获值：后面的引号剥离 -match 会覆盖 $Matches
            $key = $Matches.k
            $raw = $Matches.v -replace '\s+#.*$', ''
            $raw = $raw.Trim()
            if ($raw -match '^"(?<q>.*)"$') { $raw = $Matches.q }
            $map["$section.$key"] = $raw
        }
    }
    $map
}

# 隔离硬守卫：不合规就报错，-Force 也绕不过（这是这个脚本存在的全部理由）
function Assert-ProfileIsolation {
    param([string]$Mode, $Cfg, [string]$Where)
    $bad = @()
    if ($Mode -eq "private") {
        if ($Cfg["lilypad.enable"] -ne "true") {
            $bad += "[lilypad] enable 不是 true：补丁不会重定向，客户端会直接打官服"
        }
        if ($Cfg["lilypad.api_base"] -notmatch "127\.0\.0\.1|localhost") {
            $bad += "[lilypad] api_base = '$($Cfg["lilypad.api_base"])'：私服模式只允许本机，不允许出现外部地址"
        }
        if ($Cfg["isolation.enable"] -ne "true") {
            $bad += "[isolation] enable 不是 true：私服存档会写进官服原始目录 $dirOfficial，两条数据流当场合成一条"
        }
        if ($Cfg["isolation.suffix"] -notmatch "^[A-Za-z0-9_-]+$") {
            $bad += "[isolation] suffix = '$($Cfg["isolation.suffix"])'：必须是非空、不含空格的目录后缀（当前部署是 clientpatch）"
        }
        if ($Cfg["steam.enable"] -ne "true" -or $Cfg["steam.mode"] -ne "stub") {
            $bad += "[steam] enable=$($Cfg["steam.enable"]) mode='$($Cfg["steam.mode"])'：必须是 enable=true + stub。mode=auto 且 Steam 在跑时直接起 exe，约 30s 后会崩在支付序章"
        }
    } else {
        if ($Cfg["lilypad.enable"] -ne "false") {
            $bad += "[lilypad] enable 不是 false：官服模式下不能有指向本地 lilypad 的请求"
        }
        if ($Cfg["lilypad.report.enable"] -ne "false") {
            $bad += "[lilypad.report] enable 不是 false：诊断上报会带着官服会话去打 127.0.0.1"
        }
        if ($Cfg["isolation.enable"] -ne "true") {
            $bad += "[isolation] enable 不是 true：补丁万一中途被装回，官服会读写私服存档目录"
        }
        if ($Cfg["isolation.suffix"] -eq "clientpatch" -or -not $Cfg["isolation.suffix"]) {
            $bad += "[isolation] suffix = '$($Cfg["isolation.suffix"])'：官服必须用与私服不同的存档目录后缀"
        }
        if ($Cfg["steam.mode"] -eq "stub" -or $Cfg["steam.enable"] -ne "false") {
            $bad += "[steam] enable=$($Cfg["steam.enable"]) mode='$($Cfg["steam.mode"])'：官服要走真 steam，假票据会被认成设备/身份异常"
        }
    }
    if ($bad) { throw "$Where 不满足隔离要求：`n  - " + ($bad -join "`n  - ") }
}

function Get-DirCensus {
    param([string]$Dir, [string[]]$SaveMarkers = @("KeyBinding.json"))
    if (-not (Test-Path $Dir)) {
        return [pscustomobject]@{ Exists = $false; Files = 0; KB = 0; Newest = $null; HasState = $false }
    }
    $files = @(Get-ChildItem $Dir -Recurse -File -ErrorAction SilentlyContinue)
    $bcdb = @(Get-ChildItem $Dir -Directory -Filter "_bcdb*" -ErrorAction SilentlyContinue)
    $marker = @($SaveMarkers | Where-Object { Test-Path (Join-Path $Dir $_) })
    [pscustomobject]@{
        Exists   = $true
        Files    = $files.Count
        KB       = [math]::Round((($files | Measure-Object Length -Sum).Sum / 1KB), 1)
        Newest   = ($files | Sort-Object LastWriteTime -Descending | Select-Object -First 1).LastWriteTime
        HasState = ($bcdb.Count -gt 0 -or $marker.Count -gt 0)
    }
}

function Test-GameBusy {
    @(Get-Process HeavenBurnsRed, manager -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -like "$GameDir*" -or $_.ProcessName -eq "HeavenBurnsRed" })
}

function Save-DatabaseSnapshot {
    param([string]$Tag)
    & (Join-Path $pgbin "pg_ctl.exe") -D $pgdata status *> $null
    if ($LASTEXITCODE -ne 0) {
        Write-Host "  Postgres 未运行，跳过快照（本地没有可写库，也就不需要回滚点）"
        return $null
    }
    $file = Join-Path $backups "db-$stamp-$Tag.dump"
    $env:PGPASSWORD = (Get-Content (Join-Path $root "secrets\pg_lilypad.txt") -Raw).Trim()
    try {
        $r = Invoke-Native (Join-Path $pgbin "pg_dump.exe") `
            @("-h", "127.0.0.1", "-p", "5432", "-U", "lilypad", "-d", "lilypad", "-Fc", "-f", $file) $null
    } finally { Remove-Item Env:PGPASSWORD }
    if ($r.Code -ne 0 -or -not (Test-Path $file)) {
        throw "pg_dump 失败（退出码 $($r.Code)）：$($r.Text)"
    }
    Write-Host ("  已快照 backups\{0}（{1:N0} KB）" -f (Split-Path $file -Leaf), ((Get-Item $file).Length / 1KB))
    Write-Host "  需要回滚数据库时：& `"$pgbin\pg_restore.exe`" --clean --if-exists -h 127.0.0.1 -U lilypad -d lilypad `"$file`""
    $file
}

function Stop-Lilypad {
    $exe = Join-Path $lydir "lilypad.exe"
    $procs = @(Get-Process lilypad -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe })
    if ($procs.Count -eq 0) { Write-Host "  lilypad 本来就没在跑"; return }
    $procs | ForEach-Object { Stop-Process -Id $_.Id }
    foreach ($i in 1..15) {
        if (-not (Get-Process -Id $procs[0].Id -ErrorAction SilentlyContinue)) {
            Write-Host "  lilypad 已停止"; return
        }
        Start-Sleep 1
    }
    Write-Host "  旧进程 15s 内没退出，强制结束"
    $procs | ForEach-Object { Stop-Process -Id $_.Id -Force }
    Start-Sleep 1
    Write-Host "  lilypad 已停止（强制）"
}

function Start-Lilypad {
    $exe = Join-Path $lydir "lilypad.exe"
    & (Join-Path $pgbin "pg_ctl.exe") -D $pgdata status *> $null
    if ($LASTEXITCODE -ne 0) {
        & (Join-Path $pgbin "pg_ctl.exe") -D $pgdata -l (Join-Path $logs "postgres.log") -w start
        if ($LASTEXITCODE -ne 0) { throw "Postgres 启动失败，见 logs\postgres.log" }
        Write-Host "  Postgres 已启动"
    } else { Write-Host "  Postgres 运行中" }
    if (Get-Process lilypad -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe }) {
        Stop-Lilypad   # 带旧 master data 的进程没意义，重启一个
    }
    Start-Process -FilePath $exe -ArgumentList "-config", "config.local.yaml" `
        -WorkingDirectory $lydir -WindowStyle Hidden `
        -RedirectStandardOutput (Join-Path $logs "lilypad.out") `
        -RedirectStandardError (Join-Path $logs "lilypad.err")
    foreach ($i in 1..25) {
        Start-Sleep 1
        try { Invoke-RestMethod $readyz -TimeoutSec 2 | Out-Null; Write-Host "  lilypad 已就绪（:8443）"; return } catch {}
    }
    throw "lilypad 25s 内没有就绪，见 logs\lilypad.err"
}

function Stop-Postgres {
    & (Join-Path $pgbin "pg_ctl.exe") -D $pgdata -m fast stop *> $null
    if ($LASTEXITCODE -eq 0) { Write-Host "  Postgres 已停止" }
    else { Write-Host "  Postgres 停止命令退出码 $LASTEXITCODE（可能本来就没在跑），用 pg_ctl status 复查" }
}

function Start-PostgresIfNeeded {
    & (Join-Path $pgbin "pg_ctl.exe") -D $pgdata status *> $null
    if ($LASTEXITCODE -ne 0) {
        & (Join-Path $pgbin "pg_ctl.exe") -D $pgdata -l (Join-Path $logs "postgres.log") -w start
        if ($LASTEXITCODE -ne 0) { throw "Postgres 启动失败，见 logs\postgres.log" }
    }
}

# 补丁本体装卸：只做"复制到已校验的位置 -> 再删原件"，任何不认识的现存文件先归档
function Park-Loader {
    if (-not (Test-Path $gameDll)) {
        if (Test-Path (Join-Path $paused "version.dll")) {
            Write-Host "  version.dll 本来就已收起（clientpatch\paused\version.dll）"
            return
        }
        throw "游戏目录里没有 version.dll，paused\ 里也没有 —— 说不清补丁现在的下落，拒绝继续。先手工确认 $gameDll 该不该存在"
    }
    $live = Get-Sha256 $gameDll
    New-Item -ItemType Directory -Path $paused -Force | Out-Null
    $dst = Join-Path $paused "version.dll"
    Copy-Item $gameDll $dst -Force
    if ((Get-Sha256 $dst) -ne $live) { throw "收起补丁时复制到 $dst 的哈希与原件不符，未删除游戏目录里的 version.dll" }
    if ((Test-Path $dllSource) -and ((Get-Sha256 $dllSource) -ne $live)) {
        Write-Host "  注意：游戏内 version.dll 与安装源哈希不同（补丁被换过），paused\ 里留的就是这一份"
    }
    Remove-Item $gameDll -Force
    Write-Host ("  version.dll 已从游戏目录移到 clientpatch\paused\（SHA256 {0}…）" -f $live.Substring(0, 12))
}

function Install-Loader {
    if (Test-Path $gameDll) {
        $live = Get-Sha256 $gameDll
        $known = @((Join-Path $paused "version.dll"), $dllSource) |
            Where-Object { Test-Path $_ } | ForEach-Object { Get-Sha256 $_ }
        if ($known -contains $live) {
            Write-Host "  version.dll 已在游戏目录且与本地留存的补丁哈希一致，无需重装"
            return
        }
        New-Item -ItemType Directory -Path $quarantine -Force | Out-Null
        $q = Join-Path $quarantine "version.dll-$stamp-$($live.Substring(0,8)).unknown"
        Move-Item $gameDll $q
        Write-Host "  游戏目录里有一个来源不明的 version.dll，已归档到 quarantine\$(Split-Path $q -Leaf)"
    }
    $src = @((Join-Path $paused "version.dll"), $dllSource) | Where-Object { Test-Path $_ } | Select-Object -First 1
    if (-not $src) { throw "找不到可装回的 version.dll：查 $paused 和 $dllSource（补丁安装包也还在 seraph\clientpatch\clientpatch\）" }
    if (-not (Test-Path (Join-Path $GameDir "HeavenBurnsRed.exe"))) { throw "游戏目录不对？找不到 $GameDir\HeavenBurnsRed.exe（用 -GameDir 指定）" }
    Copy-Item $src $gameDll -Force
    if ((Get-Sha256 $gameDll) -ne (Get-Sha256 $src)) { throw "装回 version.dll 后哈希与来源不符：$src" }
    Write-Host ("  version.dll 已从 {0} 装回游戏目录" -f $src.Substring($root.Length + 1))
}

# doorstop/BepInEx 链的隔离：游戏目录里的 winhttp.dll（与 doorstop.dll 同一文件）、
# doorstop.dll、doorstop_config.ini、.doorstop_version 会在游戏启动时拉起 BepInEx 及其
# 插件（ShopFix/PoolProbe 等私服补丁），完全绕开 version.dll 的停放。官服模式必须把
# 这条链一并停放，否则隔离形同虚设。
$doorstopFiles = @("winhttp.dll", "doorstop.dll", "doorstop_config.ini", ".doorstop_version")
$doorstopPaused = Join-Path $paused "doorstop"

function Park-Doorstop {
    New-Item -ItemType Directory -Path $doorstopPaused -Force | Out-Null
    $any = $false
    foreach ($name in $doorstopFiles) {
        $live = Join-Path $GameDir $name
        $parked = Join-Path $doorstopPaused $name
        if (Test-Path $live) {
            Copy-Item $live $parked -Force
            if ((Get-Sha256 $parked) -ne (Get-Sha256 $live)) { throw "doorstop 链 $name 校验复制失败：$parked 与源文件不一致，未删除游戏目录内文件" }
            Remove-Item $live -Force
            $any = $true
            Write-Host ("  {0} 已移入 clientpatch\paused\doorstop\（SHA256 {1}…）" -f $name, (Get-Sha256 $parked).Substring(0, 12))
        } elseif (Test-Path $parked) {
            Write-Host "  $name 本来就已停放（clientpatch\paused\doorstop\）"
        }
    }
    if (-not $any) { Write-Host "  doorstop 链本就不在游戏目录内" }
}

function Install-Doorstop {
    New-Item -ItemType Directory -Path $doorstopPaused -Force | Out-Null
    foreach ($name in $doorstopFiles) {
        $live = Join-Path $GameDir $name
        $parked = Join-Path $doorstopPaused $name
        if (Test-Path $parked) {
            if (Test-Path $live) {
                $h = Get-Sha256 $live
                if ($h -eq (Get-Sha256 $parked)) { Write-Host "  $name 已在游戏目录且与停放副本一致"; continue }
                New-Item -ItemType Directory -Path $quarantine -Force | Out-Null
                $q = Join-Path $quarantine "$name-$stamp-$($h.Substring(0,8)).unknown"
                Move-Item $live $q
                Write-Host "  游戏目录内来源不明的 $name 已移入 quarantine\$(Split-Path $q -Leaf)"
            }
            Copy-Item $parked $live -Force
            if ((Get-Sha256 $live) -ne (Get-Sha256 $parked)) { throw "doorstop 链 $name 恢复后校验失败：$live" }
            Write-Host "  $name 已从 clientpatch\paused\doorstop\ 装回"
        }
        # 从未停放过的文件（本就不存在）不需要任何动作
    }
}

function Write-Profile {
    param([string]$Mode)
    $src = Join-Path $profiles "$Mode.toml"
    if (-not (Test-Path $src)) { throw "缺 profile：$src" }
    if (-not (Test-Path $gameToml) -and -not (Test-Path (Split-Path $gameToml))) {
        throw "游戏里没有 clientpatch 目录：$(Split-Path $gameToml)。补丁从没装过就别谈切换，先按 DEPLOY.md 部署"
    }
    Assert-ProfileIsolation $Mode (Read-TomlConfig $src) "profile $Mode.toml"
    if (Test-Path $gameToml) {
        $bak = Join-Path $backups "clientpatch-toml-$stamp-$Mode.toml"
        Copy-Item $gameToml $bak
        Write-Host "  原配置留档 backups\$(Split-Path $bak -Leaf)"
    }
    $text = [IO.File]::ReadAllText($src)
    # toml 必须是 UTF-8 无 BOM，Rust 侧解析器不认 BOM
    [IO.File]::WriteAllText($gameToml, $text, (New-Object System.Text.UTF8Encoding $false))
    $want = Read-TomlConfig $src
    $now  = Read-TomlConfig $gameToml
    foreach ($k in @("lilypad.enable", "lilypad.api_base", "lilypad.report.enable",
                     "isolation.enable", "isolation.suffix", "steam.enable", "steam.mode")) {
        if ($now[$k] -ne $want[$k]) { throw "写入后复查 $k 不一致：期望 '$($want[$k])'，读到 '$($now[$k])'" }
    }
    Write-Host ("  {0} -> clientpatch\clientpatch.toml（isolation suffix={1}，lilypad enable={2}，steam mode={3}）" -f `
            "profiles\$Mode.toml", $now["isolation.suffix"], $now["lilypad.enable"], $now["steam.mode"])
    $now
}

# 官服本地数据目录：只在第一次进官服时做一次去污染归档，之后认账不再动
function Ensure-OfficialDataDir {
    param($State)
    $c = Get-DirCensus $dirOfficial
    if (-not $c.Exists) {
        Write-Host "  官服目录 $dirOfficial 不存在：官服首次启动会自建，天然干净"
        return [pscustomobject]@{ Trusted = $true; Archived = $null; Census = $c }
    }
    if ($State.officialDataDir -and $State.officialDataDir.trusted) {
        Write-Host ("  官服目录已认账（{0} 文件 / {1} KB，最近写入 {2}），不再干预 —— 里面是官服自己的数据" -f `
                $c.Files, $c.KB, $(if ($c.Newest) { $c.Newest.ToString("yyyy-MM-dd HH:mm") } else { "无" }))
        return [pscustomobject]@{ Trusted = $true; Archived = $State.officialDataDir.trustedSince; Census = $c }
    }
    if (-not $c.HasState) {
        Write-Host ("  官服目录只有 {0} 个文件且不含存档状态（无 _bcdb* / KeyBinding.json），判定为干净" -f $c.Files)
        return [pscustomobject]@{ Trusted = $true; Archived = $null; Census = $c }
    }
    New-Item -ItemType Directory -Path $quarantine -Force | Out-Null
    $dst = Join-Path $quarantine "wfs-HeavenBurnsRed-$stamp"
    Move-Item $dirOfficial $dst
    Write-Host ("  官服目录里有隔离启用之前的残留存档（{0} 文件 / {1} KB）：整体移到 quarantine\{2}" -f `
            $c.Files, $c.KB, (Split-Path $dst -Leaf))
    Write-Host "  官服接下来用的是全新空目录，绝不会读到私服早期写下的东西。确认误归档时可移回："
    Write-Host "    Move-Item `"$dst`" `"$dirOfficial`""
    return [pscustomobject]@{ Trusted = $true; Archived = $dst; Census = $c }
}

function Read-State {
    if (-not (Test-Path $stateFile)) { return $null }
    Get-Content $stateFile -Raw -Encoding UTF8 | ConvertFrom-Json
}

function Write-State {
    param([string]$Mode, [string]$From, $Profile, $Backup, $Official, [string[]]$Notes)
    New-Item -ItemType Directory -Path (Split-Path $stateFile) -Force | Out-Null
    $o = [ordered]@{
        mode             = $Mode
        previousMode     = $From
        switchedAt       = (Get-Date).ToString("yyyy-MM-dd HH:mm:ss")
        gameDir          = $GameDir
        profile          = "clientpatch\profiles\$Mode.toml"
        isolationSuffix  = $Profile["isolation.suffix"]
        lilypadEnabled   = ($Profile["lilypad.enable"] -eq "true")
        loaderParked     = (-not (Test-Path $gameDll))
        doorstopParked   = (-not (Test-Path (Join-Path $GameDir "winhttp.dll")))
        dbBackup         = $(if ($Backup) { "backups\$(Split-Path $Backup -Leaf)" } else { $null })
        officialDataDir  = [ordered]@{
            path         = $dirOfficial
            trusted      = [bool]$Official.Trusted
            trustedSince = $(if ($Official.Archived) { $stamp } elseif ($State) { $State.officialDataDir.trustedSince } else { (Get-Date).ToString("yyyy-MM-dd HH:mm:ss") })
            archived     = $Official.Archived
        }
        privateDataDir   = $dirPrivate
        notes            = $Notes
    }
    $json = $o | ConvertTo-Json -Depth 5
    [IO.File]::WriteAllText($stateFile, $json, (New-Object System.Text.UTF8Encoding $false))
    Write-Host "  状态写入 state\server-mode.json"
}

function Get-Audit {
    $State = Read-State
    $mode = if ($State) { [string]$State.mode } else { "未记录" }
    $parked = -not (Test-Path $gameDll)
    $tomlOk = Test-Path $gameToml
    $cfg = if ($tomlOk) { Read-TomlConfig $gameToml } else { @{} }
    $ly = @(Get-Process lilypad -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq (Join-Path $lydir "lilypad.exe") })
    $ready = $false
    if ($ly.Count -gt 0) { try { Invoke-RestMethod $readyz -TimeoutSec 2 | Out-Null; $ready = $true } catch {} }
    & (Join-Path $pgbin "pg_ctl.exe") -D $pgdata status *> $null
    $pgUp = ($LASTEXITCODE -eq 0)

    $issues = @()
    if ($mode -eq "private") {
        if ($parked) { $issues += "记录是私服模式，但游戏目录里没有 version.dll（补丁被收走了）" }
        if ($cfg["lilypad.enable"] -ne "true") { $issues += "生效配置的 [lilypad] enable 不是 true：客户端不会走 lilypad" }
        if ($cfg["isolation.enable"] -ne "true") { $issues += "生效配置的 [isolation] enable 不是 true：私服存档正写进官服原始目录" }
        if ($cfg["isolation.suffix"] -ne $State.isolationSuffix) {
            $issues += "生效配置的 [isolation] suffix = '$($cfg["isolation.suffix"])'，与记录的 '$($State.isolationSuffix)' 不一致"
        }
    }
    if ($mode -eq "official") {
        if (-not $parked) { $issues += "记录是官服模式，但 version.dll 还在游戏目录里（有人重装了补丁）" }
        if ($cfg["lilypad.enable"] -eq "true") { $issues += "生效配置的 [lilypad] enable 是 true：官服模式下客户端仍在打本地 lilypad" }
        if ($cfg["steam.mode"] -eq "stub") { $issues += "生效配置的 [steam] mode 是 stub：官服模式下不该冒充 steam" }
        if ($ly.Count -gt 0) { $issues += "官服模式下 lilypad 还在跑（不影响隔离，但少一个能写的后端更安全：-StopPostgres 之外再手动停）" }
    }
    if (-not $tomlOk) { $issues += "找不到 $gameToml" }

    $doorstopLive = @($doorstopFiles | Where-Object { Test-Path (Join-Path $GameDir $_) })
    if ($mode -eq "official" -and $doorstopLive.Count -gt 0) {
        $issues += "当前是官服模式，但游戏目录里仍有 doorstop 链文件（$($doorstopLive -join ', ')）：启动游戏会拉起 BepInEx 私服插件"
    }
    if ($mode -eq "private" -and -not (Test-Path (Join-Path $GameDir "winhttp.dll")) -and -not (Test-Path (Join-Path $doorstopPaused "winhttp.dll"))) {
        $issues += "当前是私服模式，但 doorstop 链不存在（游戏目录和 paused\doorstop\ 都没有）：BepInEx 插件不会加载"
    }

    $dp = Get-DirCensus $dirPrivate
    $do = Get-DirCensus $dirOfficial
    $df = Get-DirCensus $dirFallback
    if ($mode -eq "private" -and -not $dp.Exists) { $issues += "私服存档目录不存在（$dirPrivate）：这局游戏还没在隔离目录下存过档" }

    $hosts = @()
    $hostsFile = Join-Path $env:WINDIR "System32\drivers\etc\hosts"
    if (Test-Path $hostsFile) {
        $hosts = @(Get-Content $hostsFile -ErrorAction SilentlyContinue |
            Where-Object { $_ -notmatch '^\s*#' -and $_ -match 'heaven|wfs|eronai|gumi|bnt|127\.0\.0\.1' })
    }

    [pscustomobject]@{
        Mode = $mode; SwitchedAt = $State.switchedAt; Parked = $parked
        DllLive = $gameDll; DllSource = $dllSource; Paused = (Join-Path $paused "version.dll")
        Toml = $cfg; TomlPath = $gameToml; LilypadRunning = ($ly.Count -gt 0); Ready = $ready
        PostgresUp = $pgUp; DirPrivate = $dp; DirOfficial = $do; DirFallback = $df
        OfficialTrusted = $(if ($State.officialDataDir) { [bool]$State.officialDataDir.trusted } else { $false })
        Hosts = $hosts; Issues = $issues; State = $State
    }
}

function Show-Audit {
    param($A, [string]$Title)
    if ($Title) { Write-Host "`n$Title" }
    Write-Host ("  模式      : {0}（{1}）" -f $A.Mode, $(if ($A.SwitchedAt) { "切换于 $($A.SwitchedAt)" } else { "没有 state\server-mode.json，说明还没用本脚本切过" }))
    $dllState = if (-not $A.Parked) {
        $live = Get-Sha256 $A.DllLive
        $src = if (Test-Path $A.DllSource) { Get-Sha256 $A.DllSource } else { $null }
        if ($src -and $src -eq $live) { "已安装在游戏目录（与安装源同哈希）" } else { "已安装在游戏目录（哈希 $($live.Substring(0,12))… 与安装源不同）" }
    } elseif (Test-Path $A.Paused) { "已收起到 clientpatch\paused\version.dll" } else { "游戏目录和 paused\ 都没有 —— 说不清下落" }
    Write-Host "  补丁本体  : $dllState"
    $t = $A.Toml
    Write-Host ("  生效配置  : lilypad={0} api={1} report={2} | isolation={3} suffix='{4}' | steam={5}/{6}" -f `
            $t["lilypad.enable"], $t["lilypad.api_base"], $t["lilypad.report.enable"], `
            $t["isolation.enable"], $t["isolation.suffix"], $t["steam.enable"], $t["steam.mode"])
    foreach ($m in @("private", "official")) {
        $f = Join-Path $profiles "$m.toml"
        if (-not (Test-Path $f)) { Write-Host "  profile    : 缺 $m.toml"; continue }
        $same = $true
        $w = Read-TomlConfig $f
        foreach ($k in $w.Keys) { if ($A.Toml[$k] -ne $w[$k]) { $same = $false } }
        if ($same) { Write-Host "  配置比对  : 生效配置 == profiles\$m.toml" }
    }
    Write-Host ("  本地服务  : lilypad {0}{1} / Postgres {2}" -f `
            $(if ($A.LilypadRunning) { "运行中" } else { "未运行" }),
            $(if ($A.LilypadRunning) { if ($A.Ready) { "（:8443 已就绪）" } else { "（但 :8443 没就绪）" } } else { "" }),
            $(if ($A.PostgresUp) { "运行中" } else { "已停止" }))
    foreach ($p in @(@( "私服存档", $A.DirPrivate, ($A.Mode -eq "private")),
                     @("官服存档", $A.DirOfficial, ($A.Mode -eq "official")),
                     @("兜底目录", $A.DirFallback, $false))) {
        $c = $p[1]
        $mark = if (-not $c.Exists) { "不存在" }
                elseif (-not $c.HasState) { "{0} 文件 / {1} KB，无存档状态" -f $c.Files, $c.KB }
                else { "{0} 文件 / {1} KB，含存档状态" -f $c.Files, $c.KB }
        $recent = if ($c.Newest) { "，最近写入 $($c.Newest.ToString('MM-dd HH:mm'))" } else { "" }
        Write-Host ("  {0}      : {1}{2}" -f $p[0], $mark, $recent)
    }
    Write-Host ("  目录路径  : 私服 …\HeavenBurnsRed.clientpatch.isolated / 官服 …\HeavenBurnsRed{0}" -f `
            $(if ($A.OfficialTrusted) { "（已认账）" } else { "（尚未认账，进官服时会做一次去污染归档）" }))
    Write-Host ("  hosts     : {0}" -f $(if ($A.Hosts.Count) { "$($A.Hosts.Count) 条可疑条目，自己看一眼" } else { "无 HBR/本地重定向条目（只读检查，脚本不改它）" }))
    if ($A.Issues.Count -eq 0) {
        Write-Host "  判定      : 一致。两条数据流各自独立，没有交叉"
    } else {
        Write-Host "  判定      : 有不一致，按下面逐条处理"
        $A.Issues | ForEach-Object { Write-Host "    ! $_" }
    }
}

Write-Host "[1/7] 环境检查..."
$profilePath = $null
if (-not (Test-Path $GameDir)) { throw "找不到游戏目录：$GameDir（用 -GameDir 指定）" }
foreach ($d in @($backups, $logs)) { if (-not (Test-Path $d)) { New-Item -ItemType Directory -Path $d -Force | Out-Null } }
if ($To -eq "status") {
    Write-Host "[2/7] 只审计，不改动任何东西。"
    Show-Audit (Get-Audit) "`n当前状态："
    Write-Host "`n要切换：.\switch-server.ps1 -To private   |   .\switch-server.ps1 -To official -ConfirmOfficial"
    exit 0
}
if ($To -eq "official" -and -not $ConfirmOfficial) {
    Write-Host "  切到官服 = 让打了私服补丁的这台机器去连真实官服。风险你自己清楚："
    Write-Host "    · 私服那边的账号/设备身份（clientpatch.id）不会跟着去，但游戏进度、充值痕迹仍在本地"
    Write-Host "    · 客户端一旦被官服识别为改过，后果是封号级别，脚本无法替你保证安全"
    Write-Host "    · 本脚本不会替你启动官服；确认后请从 Steam 启动游戏"
    throw "加 -ConfirmOfficial 再来一次，确认你确实要连官服"
}
foreach ($f in @((Join-Path $profiles "$To.toml"))) { if (-not (Test-Path $f)) { throw "缺 profile：$f" } }

$busy = Test-GameBusy
if ($busy.Count -gt 0) {
    if (-not $Force) {
        Write-Host ("  游戏/补丁进程还在跑：{0} -> 不切换（半路换补丁和配置只会把两边数据搅在一起）" -f `
                (($busy | ForEach-Object { "$($_.ProcessName)($($_.Id))" }) -join ", "))
        Write-Host "  退出游戏后重跑；确认这些进程与游戏无关时再加 -Force"
        exit 4
    }
    Write-Host "  -Force：忽略仍在运行的进程，继续（风险自负）"
}
$State = Read-State
$fromMode = if ($State) { [string]$State.mode } else { "未记录" }
Show-Audit (Get-Audit) "`n切换前现状："

Write-Host "`n[2/7] 存档快照..."
if ($NoBackup) {
    Write-Host "  -NoBackup：跳过"
    $backupFile = $null
} else {
    $tag = if ($To -eq "official") { "pre-switch-to-official" } else { "pre-switch-to-private" }
    $backupFile = Save-DatabaseSnapshot $tag
}

Write-Host "[3/7] 写入 $To 的 clientpatch 配置..."
$cfgNow = Write-Profile $To

Write-Host "[4/7] 处理 version.dll（补丁本体）..."
if ($To -eq "official") { Park-Loader } else { Install-Loader }
Write-Host "[4b/7] 处理 doorstop/BepInEx 链（私服插件加载器）..."
if ($To -eq "official") { Park-Doorstop } else { Install-Doorstop }

Write-Host "[5/7] 本地存档目录隔离..."
if ($To -eq "official") {
    $official = Ensure-OfficialDataDir $State
} else {
    $dp = Get-DirCensus $dirPrivate
    if (-not $dp.Exists) {
        Write-Host "  私服存档目录还不存在（$dirPrivate）：第一次进私服会自建，与官服目录互不影响"
    } else {
        Write-Host ("  私服存档目录完好：{0} 文件 / {1} KB，最近写入 {2}" -f $dp.Files, $dp.KB, $dp.Newest.ToString("yyyy-MM-dd HH:mm"))
    }
    $ot = if ($State.officialDataDir) { [bool]$State.officialDataDir.trusted } else { $false }
    $official = [pscustomobject]@{ Trusted = $ot; Archived = $State.officialDataDir.archived; Census = (Get-DirCensus $dirOfficial) }
}

Write-Host "[6/7] 本地服务..."
if ($To -eq "official") {
    Stop-Lilypad
    if ($StopPostgres) { Stop-Postgres } else { Write-Host "  Postgres 保持运行（要一并停掉加 -StopPostgres）" }
} else {
    Start-Lilypad
}

Write-Host "[7/7] 记录状态并复查..."
$notes = @()
if ($To -eq "official") { $notes += "从 Steam 启动游戏才会真正连官服；本脚本没有启动任何游戏进程" }
if ($To -eq "private") { $notes += "直接起 exe 即可（steam mode=stub，不依赖 Steam 拉起）" }
Write-State -Mode $To -From $fromMode -Profile $cfgNow -Backup $backupFile -Official $official -Notes $notes
Show-Audit (Get-Audit) "`n切换后状态："

if ($To -eq "private" -and $Launch) {
    Write-Host "`n启动游戏（复用 launch-game.ps1 的检查）..."
    & (Join-Path $PSScriptRoot "launch-game.ps1")
}
if ($To -eq "official") {
    Write-Host "`n接下来：从 Steam 启动 Heaven Burns Red（不要直接双击 exe，也不要跑 manager.exe）。"
    Write-Host "回来：.\switch-server.ps1 -To private   # version.dll 会从 paused\ 装回"
}
Write-Host ""
Write-Host ("完成：{0} -> {1}" -f $fromMode, $To)
