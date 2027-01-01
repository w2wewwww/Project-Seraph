#requires -Version 7.4
[CmdletBinding()]
param(
    [string]$Serial = '',
    [string]$AdbPath = '',
    [string]$BuildDirectory = '',
    [string]$BuildCacheRoot = 'E:\seraph-build-cache',
    [string]$ToolchainRoot = '',
    [string]$PythonPath = '',
    [string]$Version = ('0.2.1-local.' + (Get-Date -Format 'yyyyMMddHHmmss')),
    [int]$VersionCode = 0,
    [string]$VersionName = '',
    [switch]$CheckOnly,
    [switch]$ForceBuild,
    [switch]$ForcePackage,
    [switch]$RebootIfRequired,
    [string]$NativeRuntimeTar = '',
    [string]$PostgresModuleRoot = '',
    [string]$MasterTar = '',
    [string]$KeyRoot = '',
    [string]$ClientTemplateRoot = ''
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'SharedServer.ps1')
$workspace = Split-Path -Parent $PSScriptRoot
if ($CheckOnly -and ($ForceBuild -or $ForcePackage -or $RebootIfRequired -or $VersionCode -or $VersionName)) {
    throw 'CheckOnly cannot be combined with build, package, version or reboot actions.'
}
if ($VersionCode -lt 0 -or ($VersionName -and $VersionName -notmatch '^\d+\.\d+\.\d+$')) { throw 'Invalid manager version.' }
if (-not $ToolchainRoot) { $ToolchainRoot = Join-Path $BuildCacheRoot 'android-toolchain' }
if (-not $PythonPath) { $PythonPath = Join-Path $env:USERPROFILE '.cache/codex-runtimes/codex-primary-runtime/dependencies/python/python.exe' }
if (-not $NativeRuntimeTar) { $NativeRuntimeTar = Join-Path $BuildCacheRoot 'android-builds/postgres-runtime-minimal.tar' }
if (-not $PostgresModuleRoot) { $PostgresModuleRoot = Join-Path $BuildCacheRoot 'android-builds/postgres-deb-data/data/data/com.termux/files/usr/lib/postgresql' }
if (-not $MasterTar) { $MasterTar = Join-Path $BuildCacheRoot 'android-server-kit/master-materials-6.13.0/server-master-6.13.0.tar.gz' }
if (-not $ClientTemplateRoot) { $ClientTemplateRoot = Join-Path $BuildCacheRoot 'android-client-template-current' }
if (-not $KeyRoot) { $KeyRoot = Join-Path $BuildCacheRoot 'android-keys' }
if (-not $AdbPath) {
    $choices = @((Join-Path $ToolchainRoot 'sdk/platform-tools/adb.exe'),
                 (Join-Path $BuildCacheRoot 'android-assessment/tools/platform-tools/adb.exe'))
    $AdbPath = $choices | Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1
    if (-not $AdbPath) { $command = Get-Command adb.exe -ErrorAction SilentlyContinue; if ($command) { $AdbPath = $command.Source } }
}
foreach ($path in @($PythonPath, $AdbPath, $NativeRuntimeTar, $MasterTar)) {
    if (-not $path -or -not (Test-Path -LiteralPath $path -PathType Leaf)) { throw 'Required phone upgrade tool or input is missing.' }
}
$PythonPath = (Resolve-Path -LiteralPath $PythonPath).Path
$AdbPath = (Resolve-Path -LiteralPath $AdbPath).Path
$shared = Get-SeraphSourceIdentity -Root (Resolve-SeraphSharedServerSource)
$sdk = Get-SeraphSourceIdentity -Root (Join-Path $workspace 'android/server-kit') -Module server-kit
$manager = Get-SeraphSourceIdentity -Root (Join-Path $workspace 'android/manager') -Module manager
$broker = Get-SeraphSourceIdentity -Root (Join-Path $workspace 'android/resource-bridge') -Module resource-bridge
$inputs = [ordered]@{backend=$shared.fingerprint;androidSdk=$sdk.fingerprint;manager=$manager.fingerprint;
    resourceBroker=$broker.fingerprint;runtime=(Get-FileHash -LiteralPath $NativeRuntimeTar).Hash.ToLowerInvariant();
    master=(Get-FileHash -LiteralPath $MasterTar).Hash.ToLowerInvariant()}

function Get-ValidatedPhoneBuild([string]$Directory) {
    $directoryPath = (Resolve-Path -LiteralPath $Directory).Path
    $manifest = Get-Content -LiteralPath (Join-Path $directoryPath 'manifest.json') -Raw -Encoding UTF8 | ConvertFrom-Json
    $database = Get-Content -LiteralPath (Join-Path $directoryPath 'test-database.json') -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($manifest.kind -ne 'seraph-unified-backend' -or $manifest.sharedBackend.fingerprint -ne $shared.fingerprint -or
        $manifest.validation.backendRace.exitCode -ne 0 -or $manifest.validation.backendRace.failed -ne 0 -or $manifest.validation.backendRace.passed -lt 1 -or
        $manifest.validation.androidGatewayRace.exitCode -ne 0 -or $manifest.validation.androidGatewayRace.failed -ne 0 -or $manifest.validation.androidGatewayRace.passed -lt 1 -or
        -not $database.createdByThisBuild -or -not $database.removed -or $database.productionDatabaseUsed) {
        throw 'Phone deployment requires a matching paired build with completed isolated database and SDK tests.'
    }
    Assert-SeraphServerBundle -Bundle (Join-Path $directoryPath 'windows-amd64') -Target windows-amd64 | Out-Null
    $androidManifest = Assert-SeraphServerBundle -Bundle (Join-Path $directoryPath 'android-arm64') -Target android-arm64
    return [pscustomobject]@{directory=$directoryPath;manifest=$manifest;android=$androidManifest}
}
$build = $null
if ($BuildDirectory) { $build = Get-ValidatedPhoneBuild $BuildDirectory }
elseif (-not $ForceBuild) {
    try {
        $latest = Get-Content -LiteralPath (Join-Path $workspace 'state/shared-server-build.json') -Raw -Encoding UTF8 | ConvertFrom-Json
        if ((Get-FileHash -LiteralPath (Join-Path $latest.directory 'manifest.json')).Hash.ToLowerInvariant() -ne $latest.manifestSha256) { throw 'Paired build state hash mismatch.' }
        $build = Get-ValidatedPhoneBuild $latest.directory
    } catch { $build = $null }
}
$stamp = [DateTime]::UtcNow.ToString('yyyyMMddHHmmss') + '-' + [Guid]::NewGuid().ToString('N').Substring(0,8)
$run = Join-Path ([IO.Path]::GetFullPath($BuildCacheRoot)) ('android-upgrades/' + $stamp)
New-Item -ItemType Directory -Path $run -ErrorAction Stop | Out-Null
$requestPath = Join-Path $run 'request.json'
$request = [ordered]@{adb=$AdbPath;serial=$Serial;runDirectory=$run;desired=@{inputs=$inputs};rebootIfRequired=[bool]$RebootIfRequired}
if ($build) { $request.desired.artifacts = $build.android.artifacts }
Write-SeraphJsonAtomic -Path $requestPath -Value $request
$phaseNames = @{baseline='保存手机存档快照';stop='停止手机服务';backup='备份手机数据库和配置';install='覆盖安装管理器';
    start='启动手机服务';verify='验证运行文件和存档';recover='恢复旧管理器';failed='升级失败，保留备份';
    complete='手机升级完成';reboot='重启手机以加载新宿主';'reboot-required'='新宿主需要重启手机'}
function Invoke-PhoneUpgrade([string]$Action, [string]$RequestFile) {
    $script:phoneResult = $null; $script:phoneError = ''
    & $PythonPath -X utf8 (Join-Path $PSScriptRoot 'android-server-upgrade.py') --request $RequestFile --action $Action 2>&1 |
        Tee-Object -FilePath (Join-Path $run ($Action + '.jsonl')) | ForEach-Object {
            $entry = $null; try { $entry = $_.ToString() | ConvertFrom-Json } catch { }
            if ($entry.event -eq 'progress') {
                $label = $phaseNames[$entry.phase]; if (-not $label) { $label = $entry.phase }
                Write-Host ($label + $(if ($entry.state) { '：' + $entry.state } else { '' }))
            } elseif ($entry.event -eq 'result') { $script:phoneResult = $entry }
            elseif ($entry.event -eq 'error') { $script:phoneError = $entry.error }
        }
    $exitCode = $LASTEXITCODE
    if ($exitCode -eq 2 -and $script:phoneResult.status -eq 'reboot-required') {
        Write-Host '管理器已安装并保留备份。手机重启、解锁后再次运行脚本即可继续验证；也可指定 -RebootIfRequired 自动重启。'
        return $script:phoneResult
    }
    if ($exitCode -ne 0 -or -not $script:phoneResult) {
        throw ('Phone upgrade failed: ' + $script:phoneError + '. Report and private backups: ' + $run)
    }
    return $script:phoneResult
}
Write-Host '检查手机连接、管理器和实际服务版本……'
$inspection = Invoke-PhoneUpgrade inspect $requestPath
$request.serial = $inspection.serial
Write-SeraphJsonAtomic -Path $requestPath -Value $request
if ($CheckOnly) {
    [ordered]@{current=$inspection.current;managerVersion=$inspection.versionName;managerVersionCode=$inspection.versionCode;
        serial=$inspection.serial;buildRequired=($null -eq $build);packageRequired=(-not $inspection.inputsCurrent);
        deploymentPerformed=$false;sharedBackend=$shared;reportDirectory=$run} | ConvertTo-Json -Depth 5
    return
}
$serialBytes = [Text.Encoding]::UTF8.GetBytes($inspection.serial)
$serialSha = [Security.Cryptography.SHA256]::HashData($serialBytes)
$deviceKey = ([Convert]::ToHexString($serialSha)).ToLowerInvariant().Substring(0,12)
$statePath = Join-Path $workspace ('state/android-server-upgrade-' + $deviceKey + '.json')
$lockPath = Join-Path $workspace ('state/android-server-upgrade-' + $deviceKey + '.lock')
$lock = [IO.File]::Open($lockPath,[IO.FileMode]::OpenOrCreate,[IO.FileAccess]::ReadWrite,[IO.FileShare]::None)
try {
    if (Test-Path -LiteralPath $statePath -PathType Leaf) {
        $previousRun = Get-Content -LiteralPath $statePath -Raw -Encoding UTF8 | ConvertFrom-Json
        $expectedParent = Join-Path ([IO.Path]::GetFullPath($BuildCacheRoot)) 'android-upgrades'
        if ((Split-Path -Parent ([IO.Path]::GetFullPath($previousRun.directory))) -ne $expectedParent) { throw 'Unexpected prior phone-upgrade receipt directory.' }
        $previousReceipt = Join-Path $previousRun.directory 'receipt.json'
        if (Test-Path -LiteralPath $previousReceipt -PathType Leaf) {
            $pending = Get-Content -LiteralPath $previousReceipt -Raw -Encoding UTF8 | ConvertFrom-Json
            if ($pending.status -eq 'reboot-required' -or ($pending.status -eq 'failed' -and
                $pending.candidate -and $inspection.previousApkSha256 -eq $pending.candidate.sha256)) {
                $resumePath = Join-Path $previousRun.directory 'request.json'
                $resume = Get-Content -LiteralPath $resumePath -Raw -Encoding UTF8 | ConvertFrom-Json
                foreach ($key in $inputs.Keys) { if ($resume.desired.inputs.$key -ne $inputs[$key]) { throw 'Pending upgrade inputs changed; preserve its backup and finish or recover it first.' } }
                $resume.rebootIfRequired = [bool]$RebootIfRequired
                Write-SeraphJsonAtomic -Path $resumePath -Value $resume
                Invoke-PhoneUpgrade resume $resumePath | ConvertTo-Json -Depth 8
                return
            }
        }
    }
    if ($inspection.current -and -not $ForceBuild -and -not $ForcePackage -and -not $VersionCode -and -not $VersionName) {
        [ordered]@{current=$true;deployed=$false;ready=$true;managerVersion=$inspection.versionName;
            managerVersionCode=$inspection.versionCode;sharedBackend=$shared;reportDirectory=$run} | ConvertTo-Json -Depth 5
        return
    }
    if ($inspection.inputsCurrent -and -not $ForceBuild -and -not $ForcePackage -and -not $VersionCode -and -not $VersionName) {
        Invoke-PhoneUpgrade ensure $requestPath | ConvertTo-Json -Depth 8
        return
    }
    if (-not $build -or $ForceBuild) {
        Write-Host '运行共享源码及独立数据库测试，构建 Windows 和 Android 服务文件……'
        $postgres = Join-Path $workspace 'postgres/pgsql/bin/postgres.exe'
        if (-not @(Get-CimInstance Win32_Process -Filter "Name='postgres.exe'" | Where-Object { $_.ExecutablePath -eq $postgres }).Count) {
            & (Join-Path $PSScriptRoot 'start-postgres.ps1') | Out-Host
        }
        $BuildDirectory = Join-Path $BuildCacheRoot ('unified-backend/' + $stamp + '-phone')
        & (Join-Path $PSScriptRoot 'build-server.ps1') -OutputRoot $BuildDirectory -BuildCacheRoot $BuildCacheRoot -PythonPath $PythonPath -Version $Version | Out-Host
        $build = Get-ValidatedPhoneBuild $BuildDirectory
    }
    $request.desired.artifacts = $build.android.artifacts
    if (-not $VersionCode) {
        if ($inspection.versionCode -ge [int]::MaxValue) { throw 'Manager version code is exhausted.' }
        $VersionCode = $inspection.versionCode + 1
    }
    if ($VersionCode -le $inspection.versionCode) { throw 'New manager VersionCode must exceed the installed version.' }
    if (-not $VersionName) {
        $managerVersionMatch = [regex]::Match($inspection.versionName,'^(\d+)\.(\d+)\.(\d+)$')
        if (-not $managerVersionMatch.Success) { throw 'Supply VersionName for an installed non-semver manager.' }
        $VersionName = $managerVersionMatch.Groups[1].Value + '.' + $managerVersionMatch.Groups[2].Value + '.' + ([long]$managerVersionMatch.Groups[3].Value + 1)
    }
    Write-Host '验证手机升级的故障恢复流程……'
    & $PythonPath -B -X utf8 (Join-Path $PSScriptRoot 'test-android-server-upgrade.py') *> (Join-Path $run 'upgrade-tests.log')
    if ($LASTEXITCODE -ne 0) { throw 'Phone upgrade regression checks failed; phone services were not stopped.' }
    Write-Host ('打包并签名 Android 管理器 ' + $VersionName + '（' + $VersionCode + '）……')
    $apkDirectory = Join-Path $run 'manager'
    $go = Join-Path $BuildCacheRoot ('go-mod/golang.org/toolchain@v0.0.1-go' + $shared.goVersion + '.windows-amd64/bin/go.exe')
    & (Join-Path $workspace 'android/manager/build.ps1') -ToolchainRoot $ToolchainRoot -OutputRoot $apkDirectory -VersionCode $VersionCode -VersionName $VersionName `
        -ServerBundle (Join-Path $build.directory 'android-arm64') -GoExecutable $go -GoCacheDirectory (Join-Path $BuildCacheRoot 'go-cache') `
        -GoModCacheDirectory (Join-Path $BuildCacheRoot 'go-mod') -NativeRuntimeTar $NativeRuntimeTar -PostgresModuleRoot $PostgresModuleRoot -MasterTar $MasterTar -KeyRoot $KeyRoot -ClientTemplateRoot $ClientTemplateRoot | Out-Host
    $package = Get-Content -LiteralPath (Join-Path $apkDirectory 'manifest.json') -Raw -Encoding UTF8 | ConvertFrom-Json
    & (Join-Path $workspace 'android/manager/verify-build.ps1') -Apk $package.apk -ToolchainRoot $ToolchainRoot | Out-Host
    $savedJavaHome = $env:JAVA_HOME
    try {
        $env:JAVA_HOME = Join-Path $ToolchainRoot 'jdk'
        $certificateText = @(& (Join-Path $ToolchainRoot 'sdk/build-tools/36.0.0/apksigner.bat') verify --print-certs $inspection.previousApk 2>&1)
        if ($LASTEXITCODE -ne 0) { throw 'Installed manager signing certificate could not be verified.' }
        $certificates = @($certificateText | ForEach-Object { if ($_ -match '^Signer #1 certificate SHA-256 digest:\s*([0-9a-f]{64})$') { $Matches[1] } })
        if ($certificates.Count -ne 1 -or $certificates[0] -ne $package.certificateSha256) { throw 'New APK must use the installed manager signing certificate.' }
    } finally { $env:JAVA_HOME = $savedJavaHome }
    if ($package.package -ne 'org.seraph.manager' -or (Get-FileHash -LiteralPath $package.apk).Hash.ToLowerInvariant() -ne $package.sha256) { throw 'Candidate package identity mismatch.' }
    Get-ValidatedPhoneBuild $build.directory | Out-Null
    $request.candidate = @{apk=$package.apk;sha256=$package.sha256;versionCode=$VersionCode;versionName=$VersionName;certificateSha256=$package.certificateSha256}
    Write-SeraphJsonAtomic -Path $requestPath -Value $request
    Write-SeraphJsonAtomic -Path $statePath -Value @{schemaVersion=1;directory=$run;serial=$inspection.serial;buildDirectory=$build.directory}
    $result = Invoke-PhoneUpgrade deploy $requestPath
    $result | ConvertTo-Json -Depth 8
} finally { $lock.Dispose() }
