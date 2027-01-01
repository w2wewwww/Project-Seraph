[CmdletBinding()]
param([Parameter(Mandatory)][string]$BuildDirectory, [switch]$CheckOnly)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'SharedServer.ps1')
$workspace = Split-Path -Parent $PSScriptRoot
$build = (Resolve-Path -LiteralPath $BuildDirectory).Path
$buildManifest = Get-Content -LiteralPath (Join-Path $build 'manifest.json') -Raw -Encoding UTF8 | ConvertFrom-Json
$testDatabase = Get-Content -LiteralPath (Join-Path $build 'test-database.json') -Raw -Encoding UTF8 | ConvertFrom-Json
if ($buildManifest.kind -ne 'seraph-unified-backend' -or $buildManifest.validation.backendRace.exitCode -ne 0 -or
    $buildManifest.validation.backendRace.passed -lt 1 -or $buildManifest.validation.androidGatewayRace.exitCode -ne 0 -or
    -not $testDatabase.createdByThisBuild -or -not $testDatabase.removed -or $testDatabase.productionDatabaseUsed) { throw 'Deployment requires a completed unified build with disposable-database and SDK validation.' }
$bundle = Join-Path $build 'windows-amd64'
$manifest = Assert-SeraphServerBundle -Bundle $bundle -Target 'windows-amd64'
Assert-SeraphServerBundle -Bundle (Join-Path $build 'android-arm64') -Target 'android-arm64' | Out-Null
if ($manifest.sharedBackend.fingerprint -ne $buildManifest.sharedBackend.fingerprint) { throw 'Paired platform build identity mismatch.' }
$candidate = Join-Path $bundle 'bin/lilypad-windows-amd64.exe'
$expectedHash = $manifest.artifacts.'lilypad-windows-amd64.exe'.sha256
$runtime = Join-Path $workspace 'lilypad'
$executable = Join-Path $runtime 'lilypad.exe'
$config = Join-Path $runtime 'config.local.yaml'
$configHash = (Get-FileHash -LiteralPath $config -Algorithm SHA256).Hash
$previousHash = (Get-FileHash -LiteralPath $executable -Algorithm SHA256).Hash.ToLowerInvariant()
$sourceFingerprint = $manifest.sharedBackend.fingerprint

function Get-OwnedBackendProcess {
    $ownedProcesses = @(Get-CimInstance Win32_Process -Filter "Name = 'lilypad.exe'" | Where-Object { $_.ExecutablePath -and $_.ExecutablePath.Equals($executable,[StringComparison]::OrdinalIgnoreCase) })
    if ($ownedProcesses.Count -gt 1) { throw 'Multiple processes own the project backend executable.' }
    if ($ownedProcesses.Count -eq 1 -and $ownedProcesses[0].CommandLine -notmatch '(?i)\s-config\s+"?(?:[^"\r\n]*[\\/])?config\.local\.yaml"?(?:\s|$)') { throw 'Existing backend does not use the expected local configuration.' }
    foreach ($match in $ownedProcesses) {
        $handle = Get-Process -Id $match.ProcessId -ErrorAction Stop
        if ($handle.Path -ne $executable) { throw 'Backend process changed while capturing its identity.' }
        $match | Add-Member -NotePropertyName HandleStartTime -NotePropertyValue $handle.StartTime.ToUniversalTime()
    }
    return $ownedProcesses
}

function Stop-OwnedBackendProcess {
    param($Identity)
    if (-not $Identity) { return }
    $fresh = Get-CimInstance Win32_Process -Filter ('ProcessId = ' + $Identity.ProcessId)
    if (-not $fresh) { return }
    if ($fresh.ExecutablePath -ne $Identity.ExecutablePath -or $fresh.CreationDate -ne $Identity.CreationDate) { throw 'Backend process identity changed; refused to signal it.' }
    $process = Get-Process -Id $Identity.ProcessId -ErrorAction Stop
    if ($process.Path -ne $executable -or $process.StartTime.ToUniversalTime() -ne $Identity.HandleStartTime) { throw 'Backend handle identity changed; refused to signal it.' }
    Stop-Process -InputObject $process -Force -ErrorAction Stop
    if (-not $process.WaitForExit(15000)) { throw 'Backend did not exit before replacement.' }
}

function Start-OwnedBackend {
    param([string]$Suffix)
    $logBase = Join-Path $workspace ('logs/lilypad-' + $Suffix)
    return Start-Process -FilePath $executable -ArgumentList '-config','config.local.yaml' -WorkingDirectory $runtime -WindowStyle Hidden -PassThru -RedirectStandardOutput ($logBase + '.out') -RedirectStandardError ($logBase + '.err')
}

function Backup-OwnedBackendDatabase {
    param([string]$BackupDirectory)
    $match = [regex]::Match([IO.File]::ReadAllText($config), '(?m)^\s*dsn:\s*"([^"\r\n]+)"\s*$')
    if (-not $match.Success) { throw 'Expected a quoted local PostgreSQL connection in backend configuration.' }
    $uri = [Uri]$match.Groups[1].Value
    $userInfo = $uri.UserInfo.Split(':',2)
    if ($uri.Scheme -ne 'postgres' -or $uri.Host -ne '127.0.0.1' -or $uri.Port -ne 5432 -or $uri.AbsolutePath -ne '/lilypad' -or $userInfo.Count -ne 2 -or [Uri]::UnescapeDataString($userInfo[0]) -ne 'lilypad') { throw 'Database backup route does not match the owning PC instance.' }
    $savedPassword = $env:PGPASSWORD; $savedTimeout = $env:PGCONNECT_TIMEOUT
    $path = Join-Path $BackupDirectory 'database.dump'
    try {
        $env:PGPASSWORD = [Uri]::UnescapeDataString($userInfo[1]); $env:PGCONNECT_TIMEOUT = '5'
        & (Join-Path $workspace 'postgres/pgsql/bin/pg_dump.exe') -h 127.0.0.1 -p 5432 -U lilypad -d lilypad -Fc -f $path
        if ($LASTEXITCODE -ne 0 -or -not (Test-Path -LiteralPath $path -PathType Leaf) -or (Get-Item -LiteralPath $path).Length -eq 0) { throw 'Backend database backup failed; deployment was not started.' }
    } finally { $env:PGPASSWORD = $savedPassword; $env:PGCONNECT_TIMEOUT = $savedTimeout }
    return @{path=$path;sha256=(Get-FileHash -LiteralPath $path).Hash.ToLowerInvariant();bytes=(Get-Item -LiteralPath $path).Length}
}

function Wait-OwnedBackendReady {
    param([int]$ProcessId, [string]$ExpectedSource = '', [DateTime]$ExpectedStartTime = [DateTime]::MinValue)
    for ($attempt=0; $attempt -lt 30; $attempt++) {
        $current = Get-CimInstance Win32_Process -Filter ('ProcessId = ' + $ProcessId)
        if (-not $current -or $current.ExecutablePath -ne $executable) { throw 'The launched backend exited or changed identity.' }
        if ($ExpectedStartTime -ne [DateTime]::MinValue -and (Get-Process -Id $ProcessId).StartTime.ToUniversalTime() -ne $ExpectedStartTime.ToUniversalTime()) { throw 'The launched backend PID was reused.' }
        try {
            $response = Invoke-WebRequest 'http://127.0.0.1:8443/readyz' -TimeoutSec 2 -UseBasicParsing
            $listeners = @(Get-NetTCPConnection -LocalPort 8443 -State Listen -ErrorAction Stop)
            if ($response.StatusCode -eq 200 -and $response.Content.Trim() -eq 'ok' -and $listeners.Count -gt 0 -and
                @($listeners | Where-Object { $_.OwningProcess -ne $ProcessId }).Count -eq 0 -and
                (-not $ExpectedSource -or $response.Headers['X-Lilypad-Source'] -eq $ExpectedSource)) { return }
        } catch { }
        Start-Sleep -Seconds 1
    }
    throw 'Backend readiness and source identity could not be verified.'
}

$owned = @(Get-OwnedBackendProcess)
$listeners = @(Get-NetTCPConnection -LocalPort 8443 -State Listen -ErrorAction SilentlyContinue)
if (@($listeners | Where-Object { $owned.Count -eq 0 -or $_.OwningProcess -ne $owned[0].ProcessId }).Count -gt 0) { throw 'Port 8443 belongs to another process; deployment refused.' }
$currentReady = $false
if ($owned.Count -eq 1 -and $previousHash -eq $expectedHash) {
    try { Wait-OwnedBackendReady -ProcessId $owned[0].ProcessId -ExpectedSource $sourceFingerprint -ExpectedStartTime $owned[0].HandleStartTime; $currentReady = $true } catch {}
}
if ($CheckOnly -or $currentReady) {
    [ordered]@{current=$currentReady;deployed=$false;ready=$currentReady;sharedBackendFingerprint=$sourceFingerprint;currentSha256=$previousHash;expectedSha256=$expectedHash;configurationChanged=$false} | ConvertTo-Json
    return
}
$lockPath = Join-Path $workspace 'state/server-deploy.lock'
$lock = [IO.File]::Open($lockPath,[IO.FileMode]::OpenOrCreate,[IO.FileAccess]::ReadWrite,[IO.FileShare]::None)
$stamp = [DateTime]::UtcNow.ToString('yyyyMMddHHmmss') + '-' + [Guid]::NewGuid().ToString('N').Substring(0,6)
$backup = Join-Path $workspace ('backups/server/' + $stamp)
$stage = $executable + '.' + $stamp + '.next'
$started = $null; $replaced = $false; $oldStopped = $false
try {
    New-Item -ItemType Directory -Path $backup -Force | Out-Null
    Copy-Item -LiteralPath $executable -Destination (Join-Path $backup 'lilypad.exe')
    $previousMarker = Join-Path $runtime 'lilypad.build.json'
    if (Test-Path -LiteralPath $previousMarker) { Copy-Item -LiteralPath $previousMarker -Destination (Join-Path $backup 'lilypad.build.json') }
    Copy-Item -LiteralPath $candidate -Destination $stage
    if ((Get-FileHash -LiteralPath $stage).Hash.ToLowerInvariant() -ne $expectedHash) { throw 'Staged backend does not match the validated artifact.' }
    $databaseBackup = Backup-OwnedBackendDatabase -BackupDirectory $backup
    $freshOwned = @(Get-OwnedBackendProcess)
    if ($freshOwned.Count -ne $owned.Count -or ($owned.Count -eq 1 -and ($freshOwned[0].ProcessId -ne $owned[0].ProcessId -or $freshOwned[0].CreationDate -ne $owned[0].CreationDate))) { throw 'Backend identity changed while deployment was prepared.' }
    if ((Get-FileHash -LiteralPath $executable).Hash.ToLowerInvariant() -ne $previousHash -or (Get-FileHash -LiteralPath $config).Hash -ne $configHash) { throw 'Backend files changed while deployment was prepared.' }
    if ($owned.Count -eq 1) { Stop-OwnedBackendProcess $owned[0]; $oldStopped = $true }
    [IO.File]::Replace($stage,$executable,[System.Management.Automation.Language.NullString]::Value); $replaced = $true
    $started = Start-OwnedBackend -Suffix ('unified-' + $stamp)
    Wait-OwnedBackendReady -ProcessId $started.Id -ExpectedSource $sourceFingerprint -ExpectedStartTime $started.StartTime
    if ((Get-FileHash -LiteralPath $config).Hash -ne $configHash) { throw 'Configuration changed during backend deployment.' }
    $record = [ordered]@{schemaVersion=1;deployedUtc=[DateTime]::UtcNow.ToString('o');version=$manifest.version;sharedBackend=$manifest.sharedBackend;sha256=$expectedHash;processId=$started.Id;previousSha256=$previousHash;backup=$backup;databaseBackup=$databaseBackup;buildDirectory=$build;ready=$true;configurationChanged=$false;historicalRepairsExecuted=$false;androidInstanceTouched=$false}
    Write-SeraphJsonAtomic -Path (Join-Path $runtime 'lilypad.build.json') -Value $record
    Write-SeraphJsonAtomic -Path (Join-Path $backup 'deployment.json') -Value $record
    Write-SeraphJsonAtomic -Path (Join-Path $workspace 'state/shared-server-deployment.json') -Value $record
    $record | ConvertTo-Json -Depth 6
} catch {
    if ($replaced) {
        if ($started) {
            $failedIdentity = @(Get-OwnedBackendProcess | Where-Object { $_.ProcessId -eq $started.Id -and $_.HandleStartTime -eq $started.StartTime.ToUniversalTime() })
            if ($failedIdentity.Count -eq 1) { Stop-OwnedBackendProcess $failedIdentity[0] }
        }
        Copy-Item -LiteralPath (Join-Path $backup 'lilypad.exe') -Destination $executable -Force
        if (Test-Path -LiteralPath (Join-Path $backup 'lilypad.build.json')) { Copy-Item -LiteralPath (Join-Path $backup 'lilypad.build.json') -Destination (Join-Path $runtime 'lilypad.build.json') -Force }
        $restored = Start-OwnedBackend -Suffix ('restored-' + $stamp)
        Wait-OwnedBackendReady -ProcessId $restored.Id -ExpectedStartTime $restored.StartTime
        Write-Host 'The previous backend was restored and is ready.'
    } elseif ($oldStopped) {
        $restored = Start-OwnedBackend -Suffix ('restored-' + $stamp)
        Wait-OwnedBackendReady -ProcessId $restored.Id -ExpectedStartTime $restored.StartTime
        Write-Host 'The previous backend was restarted after the failed replacement.'
    }
    throw
} finally {
    if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Force }
    $lock.Dispose()
}
