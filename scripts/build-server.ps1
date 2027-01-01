[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$OutputRoot,
    [string]$Version = '0.2.1-unified.20261211',
    [string]$BuildCacheRoot = 'E:\seraph-build-cache',
    [string]$GoPath = '',
    [string]$PythonPath = '',
    [string]$ReviewGitDirectory = '',
    [string]$AndroidMasterDirectory = ''
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'SharedServer.ps1')
$workspace = Split-Path -Parent $PSScriptRoot
$source = Resolve-SeraphSharedServerSource
$output = [IO.Path]::GetFullPath($OutputRoot)
if (Test-Path -LiteralPath $output) { throw 'Use a new output directory for each unified build.' }
foreach ($sourceRoot in @($source, (Join-Path $workspace 'android'), (Join-Path $workspace 'scripts'))) {
    if ($output.Equals($sourceRoot, [StringComparison]::OrdinalIgnoreCase) -or $output.StartsWith($sourceRoot.TrimEnd('\', '/') + '\', [StringComparison]::OrdinalIgnoreCase)) { throw 'Build output must remain outside source directories.' }
}
if ($Version -notmatch '^\d+\.\d+\.\d+(?:-[0-9A-Za-z]+(?:[.-][0-9A-Za-z]+)*)?$') { throw 'Version must be semver-like.' }
$identity = Get-SeraphSourceIdentity -Root $source
if (-not $GoPath) { $GoPath = Join-Path $BuildCacheRoot ('go-mod/golang.org/toolchain@v0.0.1-go' + $identity.goVersion + '.windows-amd64/bin/go.exe') }
if (-not $PythonPath) { $PythonPath = Join-Path $env:USERPROFILE '.cache/codex-runtimes/codex-primary-runtime/dependencies/python/python.exe' }
$go = (Resolve-Path -LiteralPath $GoPath).Path
$python = (Resolve-Path -LiteralPath $PythonPath).Path
$psql = Join-Path $workspace 'postgres/pgsql/bin/psql.exe'
$compiler = Join-Path $source '_external/first-card-limitbreak/race-compiler/w64devkit/bin/gcc.exe'
foreach ($required in @($psql, $compiler)) { if (-not (Test-Path -LiteralPath $required -PathType Leaf)) { throw ('Missing backend validation tool: ' + $required) } }
New-Item -ItemType Directory -Path $output -Force | Out-Null
$logs = Join-Path $output 'logs'; New-Item -ItemType Directory -Path $logs -Force | Out-Null
$environmentNames = @('GOCACHE','GOMODCACHE','GOTOOLCHAIN','GOENV','GOWORK','GOOS','GOARCH','CGO_ENABLED','CC','GOMAXPROCS','GOFLAGS','PATH','GIT_DIR','GIT_WORK_TREE','PGPASSWORD','PGCONNECT_TIMEOUT','LILYPAD_TEST_DSN','LILYPAD_DATA_DIR','LILYPAD_FIXTURES','LILYPAD_TEST_EXPORT','LILYPAD_MAIN_STORY_REPAIR_EXPORT')
$saved = @{}; foreach ($name in $environmentNames) { $saved[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }
$database = 'lilypad_unified_' + [DateTime]::UtcNow.ToString('yyyyMMddHHmmss') + '_' + [Guid]::NewGuid().ToString('N').Substring(0,6)
$databaseCreated = $false; $databaseRemoved = $false
$checks = [ordered]@{}

function Invoke-UnifiedCheck {
    param([string]$Executable, [string[]]$Arguments, [string]$Directory, [string]$LogName)
    Push-Location -LiteralPath $Directory
    try {
        & $Executable @Arguments 2>&1 | Tee-Object -FilePath (Join-Path $logs $LogName)
        if ($LASTEXITCODE -ne 0) { throw ('Backend validation failed: ' + $LogName) }
    } finally { Pop-Location }
}

function Invoke-UnifiedTests {
    param([string]$Directory, [string[]]$Arguments, [string]$LogName)
    $path = Join-Path $logs $LogName
    Push-Location -LiteralPath $Directory
    try {
        & $go @Arguments 2>&1 | Tee-Object -FilePath $path | ForEach-Object {
            $event = $null; try { $event = $_.ToString() | ConvertFrom-Json } catch { Write-Host $_ }
            if ($event -and $event.Action -eq 'pass' -and -not $event.Test) { Write-Host ('PASS ' + $event.Package) }
            if ($event -and $event.Action -eq 'fail') { Write-Host ('FAIL ' + $event.Package + ' ' + $event.Test) }
        }
        $testExit = $LASTEXITCODE
    } finally { Pop-Location }
    $events = @(Get-Content -LiteralPath $path | ForEach-Object { try { $_ | ConvertFrom-Json } catch {} })
    $result = [ordered]@{
        exitCode = $testExit
        passed = @($events | Where-Object { $_.Action -eq 'pass' -and $_.Test }).Count
        failed = @($events | Where-Object { $_.Action -eq 'fail' -and $_.Test }).Count
        skipped = @($events | Where-Object { $_.Action -eq 'skip' -and $_.Test } | ForEach-Object { $_.Package + '/' + $_.Test })
    }
    Write-SeraphJsonAtomic -Path ($path + '.summary.json') -Value $result
    if ($testExit -ne 0) { throw ('Backend tests failed; inspect ' + $LogName) }
    return $result
}

try {
    $env:GOENV = 'off'; $env:GOWORK = 'off'; $env:GOTOOLCHAIN = 'local'; $env:GOFLAGS = ''
    $env:GOCACHE = Join-Path $BuildCacheRoot 'go-cache'; $env:GOMODCACHE = Join-Path $BuildCacheRoot 'go-mod'
    $env:GOMAXPROCS = '4'; $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '1'; $env:CC = $compiler
    $env:PATH = (Split-Path -Parent $go) + ';' + (Split-Path -Parent $compiler) + ';' + $saved.PATH
    $env:PGCONNECT_TIMEOUT = '5'
    foreach ($name in @('LILYPAD_DATA_DIR','LILYPAD_FIXTURES','LILYPAD_TEST_EXPORT','LILYPAD_MAIN_STORY_REPAIR_EXPORT')) { [Environment]::SetEnvironmentVariable($name, $null, 'Process') }
    $goVersion = (& $go version).Trim()
    if ($goVersion -notmatch ('go' + [regex]::Escape($identity.goVersion) + ' ')) { throw 'Build and validation must use the shared source toolchain.' }
    if ($ReviewGitDirectory) { $index = (Resolve-Path -LiteralPath $ReviewGitDirectory).Path }
    else {
        $index = Join-Path $logs 'source-index.git'
        & git init --bare --quiet $index; if ($LASTEXITCODE -ne 0) { throw 'Cannot prepare source hygiene index.' }
        & git "--git-dir=$index" "--work-tree=$source" add -A; if ($LASTEXITCODE -ne 0) { throw 'Cannot index current backend source.' }
    }
    $env:GIT_DIR = $index; $env:GIT_WORK_TREE = $source
    Invoke-UnifiedCheck -Executable $python -Arguments @('-X','utf8','check_source.py') -Directory $source -LogName 'source-hygiene.log'
    Invoke-UnifiedCheck -Executable 'git' -Arguments @('diff','--check') -Directory $source -LogName 'diff-check.log'
    if (-not $ReviewGitDirectory) { Invoke-UnifiedCheck -Executable 'git' -Arguments @('diff','--cached','--check') -Directory $source -LogName 'whole-source-whitespace.log' }
    $checks.sourceHygiene = $true; $checks.diffCheck = $true
    Invoke-UnifiedCheck -Executable (Join-Path $workspace 'tools/pwsh7/pwsh.exe') -Arguments @('-NoProfile','-ExecutionPolicy','Bypass','-File',(Join-Path $PSScriptRoot 'test-shared-server.ps1')) -Directory $workspace -LogName 'source-provenance-tests.log'
    $checks.sourceProvenanceTests = $true
    $goFiles = @(Get-ChildItem -LiteralPath (Join-Path $source 'cmd'),(Join-Path $source 'internal') -Recurse -Filter '*.go' -File | Select-Object -ExpandProperty FullName)
    $unformatted = @(& (Join-Path (Split-Path -Parent $go) 'gofmt.exe') -l @goFiles)
    if ($LASTEXITCODE -ne 0 -or $unformatted.Count -gt 0) { throw ('Backend has unformatted Go files: ' + ($unformatted -join ', ')) }
    $checks.formatting = $true
    Invoke-UnifiedCheck -Executable $go -Arguments @('mod','verify') -Directory $source -LogName 'module-verify.log'
    Invoke-UnifiedCheck -Executable $go -Arguments @('vet','-mod=readonly','./...') -Directory $source -LogName 'go-vet.log'
    Invoke-UnifiedCheck -Executable $go -Arguments @('build','-mod=readonly','-trimpath','-buildvcs=false','./...') -Directory $source -LogName 'go-build.log'
    $checks.moduleVerify = $true; $checks.goVet = $true; $checks.goBuild = $true

    # Only this newly created disposable database is supplied to destructive tests.
    $env:PGPASSWORD = (Get-Content -LiteralPath (Join-Path $workspace 'secrets/pg_superuser.txt') -Raw).Trim()
    & $psql -X -h 127.0.0.1 -p 5432 -U postgres -d postgres -v ON_ERROR_STOP=1 -q -c ('CREATE DATABASE "' + $database + '" OWNER lilypad;')
    if ($LASTEXITCODE -ne 0) { throw 'Could not create the disposable backend test database.' }
    $databaseCreated = $true
    $testPassword = (Get-Content -LiteralPath (Join-Path $workspace 'secrets/pg_lilypad.txt') -Raw).Trim()
    $env:LILYPAD_TEST_DSN = 'postgres://lilypad:' + [Uri]::EscapeDataString($testPassword) + '@127.0.0.1:5432/' + $database + '?sslmode=disable'
    $testPassword = $null
    $checks.backendRace = Invoke-UnifiedTests -Directory $source -Arguments @('test','-race','-json','-mod=readonly','-p','2','-timeout','30m','./...') -LogName 'backend-race.jsonl'
    $checks.androidGatewayRace = Invoke-UnifiedTests -Directory (Join-Path $workspace 'android/server-kit') -Arguments @('test','-race','-json','-mod=readonly','-p','2','-timeout','10m','./...') -LogName 'android-gateway-race.jsonl'
    $env:LILYPAD_DATA_DIR = Join-Path $workspace 'masterdata/gamedata/master'
    $checks.steamMasterCalibration = Invoke-UnifiedTests -Directory $source -Arguments @('test','-race','-json','-mod=readonly','-p','2','-timeout','10m','./internal/httpapi','-run','^(TestSuppliedMasterLotteryQuartzPointsAndGauge|TestSuppliedSteamPaidStepLottery)$','-count=1') -LogName 'steam-master-calibration.jsonl'
    if ($AndroidMasterDirectory) {
        $env:LILYPAD_DATA_DIR = (Resolve-Path -LiteralPath $AndroidMasterDirectory).Path
        $checks.androidMasterCalibration = Invoke-UnifiedTests -Directory $source -Arguments @('test','-race','-json','-mod=readonly','-p','2','-timeout','10m','./internal/httpapi','-run','^TestSuppliedMasterLotteryQuartzPointsAndGauge$','-count=1') -LogName 'android-master-calibration.jsonl'
    }
    [Environment]::SetEnvironmentVariable('LILYPAD_DATA_DIR', $null, 'Process')
    Write-SeraphJsonAtomic -Path (Join-Path $output 'validation.json') -Value @{checkedUtc=[DateTime]::UtcNow.ToString('o');sharedBackend=$identity;goVersion=$goVersion;checks=$checks;database=$database;productionDatabaseUsed=$false}

    $env:CGO_ENABLED = '0'
    # The public packaging command repeats its package checks; database/race
    # validation above is the release gate for these local deployment artifacts.
    Invoke-UnifiedCheck -Executable $python -Arguments @('-X','utf8','build.py','--version',$Version,'--platforms','windows-amd64','--skip-tests','--source-fingerprint',$identity.fingerprint) -Directory $source -LogName 'windows-packaging.log'
    $bundles = [ordered]@{}
    foreach ($target in @('windows-amd64','android-arm64')) {
        $bundle = Join-Path $output $target
        & (Join-Path $workspace 'android/server-kit/build.ps1') -GoPath $go -LilypadSource $source -OutputDir $bundle -GoCache $env:GOCACHE -GoModCache $env:GOMODCACHE -Target $target -Version $Version
        $manifest = Assert-SeraphServerBundle -Bundle $bundle -Target $target
        $bundles[$target] = @{directory=$bundle;manifestSha256=(Get-FileHash -LiteralPath (Join-Path $bundle 'manifest.json')).Hash.ToLowerInvariant();sharedFingerprint=$manifest.sharedBackend.fingerprint;artifacts=$manifest.artifacts}
    }
    if ((Get-SeraphSourceIdentity -Root $source).fingerprint -ne $identity.fingerprint) { throw 'Shared backend changed after validation.' }
    $windowsBinary = Join-Path $output 'windows-amd64/bin/lilypad-windows-amd64.exe'
    $binaryIdentity = & $windowsBinary -version | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or $binaryIdentity.sourceFingerprint -ne $identity.fingerprint -or $binaryIdentity.version -ne $Version) { throw 'Windows executable does not report the validated source identity.' }
    $release = Join-Path $source ('dist/releases/' + $Version)
    New-Item -ItemType Directory -Path (Join-Path $output 'packages') -Force | Out-Null
    Get-ChildItem -LiteralPath $release -File | ForEach-Object { Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $output ('packages/' + $_.Name)) }
    $result = [ordered]@{schemaVersion=1;kind='seraph-unified-backend';version=$Version;builtUtc=[DateTime]::UtcNow.ToString('o');sharedBackend=$identity;platforms=$bundles;validation=$checks;containsAccounts=$false;containsMasterData=$false;platformSdkAdaptersSeparate=$true;deploymentsPerformed=$false}
    Write-SeraphJsonAtomic -Path (Join-Path $output 'manifest.json') -Value $result
    Write-SeraphJsonAtomic -Path (Join-Path $workspace 'state/shared-server-build.json') -Value @{directory=$output;version=$Version;sharedBackend=$identity;manifestSha256=(Get-FileHash -LiteralPath (Join-Path $output 'manifest.json')).Hash.ToLowerInvariant()}
    Write-Output ('Unified backend ready: ' + $output)
} finally {
    try {
        if ($databaseCreated) {
            if ($database -notmatch '^lilypad_unified_[0-9]{14}_[a-f0-9]{6}$') { throw 'Refused to clean an unexpected database.' }
            $env:PGPASSWORD = (Get-Content -LiteralPath (Join-Path $workspace 'secrets/pg_superuser.txt') -Raw).Trim()
            & $psql -X -h 127.0.0.1 -p 5432 -U postgres -d postgres -v ON_ERROR_STOP=1 -q -c ('DROP DATABASE "' + $database + '" WITH (FORCE);')
            if ($LASTEXITCODE -ne 0) { throw 'Disposable database cleanup failed.' }
            $databaseRemoved = $true
        }
        Write-SeraphJsonAtomic -Path (Join-Path $output 'test-database.json') -Value @{database=$database;createdByThisBuild=$databaseCreated;removed=$databaseRemoved;productionDatabaseUsed=$false}
    } finally { foreach ($name in $environmentNames) { [Environment]::SetEnvironmentVariable($name, $saved[$name], 'Process') } }
}
