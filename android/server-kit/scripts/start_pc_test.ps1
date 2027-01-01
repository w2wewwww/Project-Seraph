param(
    [Parameter(Mandatory = $true)][string]$Instance,
    [Parameter(Mandatory = $true)][string]$PostgresBin
)
$ErrorActionPreference = 'Stop'
$instanceRoot = (Resolve-Path -LiteralPath $Instance).Path.TrimEnd('\', '/')
$postgresTools = (Resolve-Path -LiteralPath $PostgresBin).Path.TrimEnd('\', '/')
$marker = Get-Content -LiteralPath (Join-Path $instanceRoot 'instance.json') -Raw -Encoding UTF8 | ConvertFrom-Json
if ($marker.kind -ne 'seraph-android-test' -or $marker.target -ne 'windows-amd64' -or $marker.containsImportedAccounts -ne $false) { throw 'Expected an independent empty Windows test instance' }
if ($marker.ports.game -ne 18443 -or $marker.ports.postgres -ne 15432 -or $marker.ports.admin -ne 18767) { throw 'Unexpected isolated test ports' }
$autostartRecord=Join-Path $instanceRoot 'run\autostart-installation.json'
$autostartPlan=Join-Path $instanceRoot 'run\autostart-plan.json'
if ((Test-Path -LiteralPath $autostartRecord) -or (Test-Path -LiteralPath $autostartPlan)) {
    if (-not (Test-Path -LiteralPath $autostartRecord) -or -not (Test-Path -LiteralPath $autostartPlan)) { throw 'Incomplete managed autostart installation; preserve its existing files' }
    & (Join-Path $PSScriptRoot 'manage_pc_test_autostart.ps1') -Instance $instanceRoot -Action Start
    exit 0
}
$dataRoot = [System.IO.Path]::GetFullPath((Join-Path $instanceRoot 'pgdata'))
if (-not $dataRoot.StartsWith($instanceRoot + [System.IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase)) { throw 'Test database directory escaped the instance' }
$configPath = Join-Path $instanceRoot 'lilypad\config.android-test.yaml'
$passwordPath = Join-Path $instanceRoot 'private\db-password'
$password = [System.IO.File]::ReadAllText($passwordPath).Trim()
$configText = [System.IO.File]::ReadAllText($configPath)
$expectedDsn = 'postgres://seraph_android:' + $password + '@127.0.0.1:15432/seraph_android_test?sslmode=disable&pool_max_conns=2&pool_min_conns=0'
if (-not $configText.Contains($expectedDsn) -or -not $configText.Contains('listen: "127.0.0.1:18443"')) { throw 'Test configuration/credential mismatch' }
$signingMode = if ($marker.PSObject.Properties.Name -contains 'signingMode') { [string]$marker.signingMode } else { 'noop' }
if ($signingMode -notin @('noop', 'rsa')) { throw 'Unsupported isolated test signing profile' }
$privateKeySetting = [regex]::Match($configText, '(?m)^\s*private_key_pem:\s*(.*?)\s*$')
if ($signingMode -eq 'noop') {
    if (-not $configText.Contains('mode: "noop"') -or
        ($privateKeySetting.Success -and $privateKeySetting.Groups[1].Value.Trim() -notin @('', '""'))) {
        throw 'Noop test profile cannot reference a signing key'
    }
} else {
    $privateKey = Join-Path $instanceRoot 'private\signing\lilypad_signing_private.pem'
    $publicKey = Join-Path $instanceRoot 'client-config\game-server-public-key.pem'
    if ($marker.target -ne 'windows-amd64' -or -not (Test-Path -LiteralPath $privateKey -PathType Leaf) -or
        -not (Test-Path -LiteralPath $publicKey -PathType Leaf) -or
        -not $configText.Contains('mode: "rsa"') -or
        -not $configText.Contains('private_key_pem: "../private/signing/lilypad_signing_private.pem"')) {
        throw 'Isolated RSA signing key/configuration is incomplete'
    }
    foreach ($keyPath in @((Join-Path $instanceRoot 'private'), (Join-Path $instanceRoot 'private\signing'), $privateKey,
                           (Join-Path $instanceRoot 'client-config'), $publicKey)) {
        $keyItem = Get-Item -LiteralPath $keyPath -Force
        if (($keyItem.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { throw 'Isolated RSA key paths cannot contain reparse points' }
    }
    $publicSha = (Get-FileHash -LiteralPath $publicKey -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($publicSha -ne $marker.clientPublicKeySha256) { throw 'Isolated client public key fingerprint changed' }
}
$logRoot = Join-Path $instanceRoot 'log'
$runRoot = Join-Path $instanceRoot 'run'
$utf8 = New-Object System.Text.UTF8Encoding($false)
foreach ($toolName in @('initdb.exe', 'pg_ctl.exe', 'postgres.exe', 'createdb.exe', 'psql.exe')) {
    if (-not (Test-Path -LiteralPath (Join-Path $postgresTools $toolName))) { throw "Missing PostgreSQL test tool: $toolName" }
}
foreach ($artifact in $marker.binarySha256.PSObject.Properties) {
    $artifactPath = Join-Path $instanceRoot ('bin\' + $artifact.Name)
    if ((Get-FileHash -LiteralPath $artifactPath -Algorithm SHA256).Hash.ToLowerInvariant() -ne $artifact.Value) { throw 'Test binary fingerprint mismatch' }
}

function Quote-NativeArgument([string]$Value) {
    return '"' + ($Value -replace '(\\*)"', '$1$1\"' -replace '(\\+)$', '$1$1') + '"'
}

function Start-TestProcess([string]$Executable, [string[]]$Arguments, [string]$WorkingDirectory, [string]$Name, [switch]$Wait) {
    $argumentLine = ($Arguments | ForEach-Object { Quote-NativeArgument $_ }) -join ' '
    $parameters = @{ FilePath = $Executable; ArgumentList = $argumentLine; WorkingDirectory = $WorkingDirectory; WindowStyle = 'Hidden'; PassThru = $true; RedirectStandardOutput = (Join-Path $logRoot ($Name + '.stdout.log')); RedirectStandardError = (Join-Path $logRoot ($Name + '.stderr.log')) }
    $process = Start-Process @parameters
    # Start-Process -Wait also waits for pg_ctl's long-lived server descendants.
    # WaitForExit waits only for the launcher/tool itself.
    if ($Wait) { $process.WaitForExit(); $process.Refresh() }
    if ($Wait -and $process.ExitCode -ne 0) { throw "Test tool $Name failed with exit $($process.ExitCode); see its instance logs" }
    return $process
}

function Require-OwnedListener([int]$Port, [int]$ExpectedPid, [string]$ExpectedExecutable, [string]$ExpectedArgument) {
    $deadline = (Get-Date).AddSeconds(45)
    do {
        $listeners = @(Get-NetTCPConnection -State Listen -LocalPort $Port -ErrorAction SilentlyContinue)
        foreach ($listener in $listeners) {
            if ($listener.OwningProcess -ne $ExpectedPid -or $listener.LocalAddress -ne '127.0.0.1') { throw "Port $Port is occupied by a different process/address; no process was stopped" }
            $live = Get-CimInstance Win32_Process -Filter "ProcessId = $ExpectedPid" -ErrorAction Stop
            $normalizedCommand = ([string]$live.CommandLine).Replace('/', '\')
            $normalizedArgument = $ExpectedArgument.Replace('/', '\')
            if (-not $live.ExecutablePath.Equals($ExpectedExecutable, [StringComparison]::OrdinalIgnoreCase) -or $normalizedCommand.IndexOf($normalizedArgument, [StringComparison]::OrdinalIgnoreCase) -lt 0) { throw 'Listener process does not match the test instance' }
            return
        }
        Start-Sleep -Milliseconds 250
    } while ((Get-Date) -lt $deadline)
    throw "Test process did not open port $Port"
}

# Preflight permits only this already-started test PostgreSQL cluster; every
# other occupied test port is refused. It never stops a listener.
$postgresAlreadyRunning = $false
foreach ($port in @(15432, 18443, 18767)) {
    $listeners = @(Get-NetTCPConnection -State Listen -LocalPort $port -ErrorAction SilentlyContinue)
    if ($listeners.Count -eq 0) { continue }
    $pidPath = Join-Path $dataRoot 'postmaster.pid'
    if ($port -ne 15432 -or -not (Test-Path -LiteralPath $pidPath)) { throw "Port $port is already occupied; run status/review before starting another instance" }
    $knownPostmaster = [int]((Get-Content -LiteralPath $pidPath -TotalCount 1).Trim())
    Require-OwnedListener 15432 $knownPostmaster (Join-Path $postgresTools 'postgres.exe') $dataRoot
    $postgresAlreadyRunning = $true
}
$savedPassword = $env:PGPASSWORD
$savedEnvironment = @{}
foreach ($name in @('LILYPAD_LISTEN', 'LILYPAD_DB_DSN', 'LILYPAD_DATA_DIR', 'LILYPAD_FIXTURES', 'LILYPAD_SIGNING_PRIVATE_KEY_PEM', 'GOMEMLIMIT')) {
    $savedEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
    [Environment]::SetEnvironmentVariable($name, $null, 'Process')
}
$state = @{ schemaVersion = 1; kind = 'seraph-android-pc-test-runtime'; instanceId = $marker.instanceId; instanceRoot = $instanceRoot; postgresBin = $postgresTools; ports = $marker.ports; processes = @{}; startedAt = (Get-Date).ToUniversalTime().ToString('o'); accountsImported = $false }
try {
    if (-not (Test-Path -LiteralPath $dataRoot)) {
        Start-TestProcess (Join-Path $postgresTools 'initdb.exe') @('-D', $dataRoot, '-U', 'seraph_android', '--pwfile', $passwordPath, '--auth-host=scram-sha-256', '--auth-local=scram-sha-256', '--encoding=UTF8', '--locale=C') $instanceRoot 'initdb' -Wait | Out-Null
    } elseif (-not (Test-Path -LiteralPath (Join-Path $dataRoot 'PG_VERSION'))) { throw 'Existing partial test cluster needs review; it was not deleted' }
    if (([System.IO.File]::ReadAllText((Join-Path $dataRoot 'PG_VERSION'))).Trim() -ne '16') { throw 'This PC test requires the isolated PostgreSQL 16 cluster' }
    $pgConfig = Join-Path $dataRoot 'postgresql.conf'
    if (-not ([System.IO.File]::ReadAllText($pgConfig)).Contains('# Seraph Android isolated PC test')) {
        [System.IO.File]::AppendAllText($pgConfig, "`n# Seraph Android isolated PC test`nlisten_addresses = '127.0.0.1'`nport = 15432`nmax_connections = 12`nshared_buffers = '32MB'`nwork_mem = '2MB'`nmaintenance_work_mem = '32MB'`n", $utf8)
    }
    if (-not $postgresAlreadyRunning) { Start-TestProcess (Join-Path $postgresTools 'pg_ctl.exe') @('-D', $dataRoot, '-l', (Join-Path $logRoot 'postgresql.log'), '-w', '-t', '30', 'start') $instanceRoot 'pg-start' -Wait | Out-Null }
    $postmasterPid = [int]((Get-Content -LiteralPath (Join-Path $dataRoot 'postmaster.pid') -TotalCount 1).Trim())
    Require-OwnedListener 15432 $postmasterPid (Join-Path $postgresTools 'postgres.exe') $dataRoot
    $state.processes.postgres = @{ pid = $postmasterPid; executable = (Join-Path $postgresTools 'postgres.exe'); argument = $dataRoot }
    [System.IO.File]::WriteAllText((Join-Path $runRoot 'pc-processes.json'), ($state | ConvertTo-Json -Depth 8), $utf8)
    $env:PGPASSWORD = $password
    Start-TestProcess (Join-Path $postgresTools 'psql.exe') @('-h', '127.0.0.1', '-p', '15432', '-U', 'seraph_android', '-d', 'postgres', '-At', '-c', "SELECT 1 FROM pg_database WHERE datname = 'seraph_android_test'") $instanceRoot 'database-exists' -Wait | Out-Null
    if (-not ([System.IO.File]::ReadAllText((Join-Path $logRoot 'database-exists.stdout.log'))).Trim()) {
        Start-TestProcess (Join-Path $postgresTools 'createdb.exe') @('-h', '127.0.0.1', '-p', '15432', '-U', 'seraph_android', 'seraph_android_test') $instanceRoot 'create-database' -Wait | Out-Null
    }
    $env:PGPASSWORD = $savedPassword
    $env:GOMEMLIMIT = '768MiB'
    $gameExecutable = Join-Path $instanceRoot 'bin\lilypad-windows-amd64.exe'
    $game = Start-TestProcess $gameExecutable @('-config', $configPath) (Join-Path $instanceRoot 'lilypad') 'lilypad'
    $state.processes.game = @{ pid = $game.Id; executable = $gameExecutable; argument = $configPath }
    [System.IO.File]::WriteAllText((Join-Path $runRoot 'pc-processes.json'), ($state | ConvertTo-Json -Depth 8), $utf8)
    Require-OwnedListener 18443 $game.Id $gameExecutable $configPath
    $adminExecutable = Join-Path $instanceRoot 'bin\seraph-admin-windows-amd64.exe'
    $admin = Start-TestProcess $adminExecutable @('-config', $configPath, '-listen', '127.0.0.1:18767') (Join-Path $instanceRoot 'lilypad') 'admin'
    $state.processes.admin = @{ pid = $admin.Id; executable = $adminExecutable; argument = $configPath }
    Require-OwnedListener 18767 $admin.Id $adminExecutable $configPath
    [System.IO.File]::WriteAllText((Join-Path $runRoot 'pc-processes.json'), ($state | ConvertTo-Json -Depth 8), $utf8)
    $marker | Add-Member -NotePropertyName postgresPrepared -NotePropertyValue $true -Force
    [System.IO.File]::WriteAllText((Join-Path $instanceRoot 'instance.json'), ($marker | ConvertTo-Json -Depth 8), $utf8)
    [pscustomobject]@{ ok = $true; instance = $instanceRoot; postgresPid = $postmasterPid; gamePid = $game.Id; adminPid = $admin.Id; gameUrl = 'http://127.0.0.1:18443'; adminUrl = 'http://127.0.0.1:18767'; accountsImported = $false } | ConvertTo-Json
} finally {
    $env:PGPASSWORD = $savedPassword
    foreach ($name in $savedEnvironment.Keys) { [Environment]::SetEnvironmentVariable($name, $savedEnvironment[$name], 'Process') }
}
