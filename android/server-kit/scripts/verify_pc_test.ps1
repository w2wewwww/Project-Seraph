param([Parameter(Mandatory = $true)][string]$Instance)
$ErrorActionPreference = 'Stop'
$instanceRoot = (Resolve-Path -LiteralPath $Instance).Path.TrimEnd('\', '/')
$marker = Get-Content -LiteralPath (Join-Path $instanceRoot 'instance.json') -Raw -Encoding UTF8 | ConvertFrom-Json
$runtime = Get-Content -LiteralPath (Join-Path $instanceRoot 'run\pc-processes.json') -Raw -Encoding UTF8 | ConvertFrom-Json
if ($marker.kind -ne 'seraph-android-test' -or $runtime.instanceId -ne $marker.instanceId) { throw 'Verification requires the recorded isolated test instance' }
$signingMode = if ($marker.PSObject.Properties.Name -contains 'signingMode') { [string]$marker.signingMode } else { 'noop' }
if ($signingMode -notin @('noop', 'rsa')) { throw 'Unsupported isolated test signing profile' }
foreach ($role in @('postgres', 'game', 'admin')) {
    $record = $runtime.processes.$role
    $live = Get-CimInstance Win32_Process -Filter "ProcessId = $($record.pid)" -ErrorAction Stop
    if (-not $live -or -not $live.ExecutablePath.Equals($record.executable, [StringComparison]::OrdinalIgnoreCase) -or ([string]$live.CommandLine).Replace('/', '\').IndexOf($record.argument.Replace('/', '\'), [StringComparison]::OrdinalIgnoreCase) -lt 0) { throw 'Test listener process ownership changed' }
}
$webOptions = @{ UseBasicParsing = $true; TimeoutSec = 10 }
if ($PSVersionTable.PSVersion.Major -ge 6) { $webOptions.NoProxy = $true }
$gameBase = 'http://127.0.0.1:18443'
$adminBase = 'http://127.0.0.1:18767'
$ready = Invoke-WebRequest -Uri ($gameBase + '/readyz') @webOptions
if ($ready.StatusCode -ne 200 -or $ready.Content.Trim() -ne 'ok') { throw 'Test Lilypad not ready' }
$bridgeResponse = Invoke-WebRequest -Uri ($adminBase + '/api/health') @webOptions
$health = $bridgeResponse.Content | ConvertFrom-Json
if ($health.ok -ne $true -or $health.lilypadReady -ne $true -or $health.schemaVersion -ne 1) { throw 'Bridge dependency readiness failed' }

function Read-ClientClock {
    $response = Invoke-WebRequest -Uri ($adminBase + '/api/client/server-clock') @webOptions
    $clock = $response.Content | ConvertFrom-Json
    $required = @('ok', 'schemaVersion', 'mode', 'nowUnix', 'nowUnixMs', 'realUnix', 'realUnixMs', 'offsetSeconds', 'revision')
    foreach ($name in $required) { if ($clock.PSObject.Properties.Name -notcontains $name) { throw 'Client clock field missing' } }
    if ($clock.ok -ne $true -or $clock.schemaVersion -ne 1 -or $clock.realUnixMs -le 0 -or $clock.nowUnixMs -le 0 -or $clock.PSObject.Properties.Name -contains 'adminToken') { throw 'Client clock schema/credential boundary invalid' }
    if ([long]$clock.nowUnixMs - [long]$clock.realUnixMs -ne [long]$clock.offsetSeconds * 1000) { throw 'Client calendar/real time relation invalid' }
    if (($response.Headers['Cache-Control'] -join ',') -notmatch 'no-store') { throw 'Client clock was cacheable' }
    return $clock
}

$before = Read-ClientClock
if ($before.offsetSeconds -ne 0) { throw 'Fresh test instance must start in realtime mode' }
$adminToken = [System.IO.File]::ReadAllText((Join-Path $instanceRoot 'private\admin-token')).Trim()
$loginBody = @{ token = $adminToken } | ConvertTo-Json -Compress
$loginResponse = Invoke-WebRequest -Uri ($adminBase + '/api/login') -Method POST -ContentType 'application/json' -Body $loginBody @webOptions
$login = $loginResponse.Content | ConvertFrom-Json
if ($login.ok -ne $true -or -not $login.token) { throw 'Test-only admin login failed' }
$headers = @{ 'X-Tool-Token' = [string]$login.token }
$shifted = $null
$advanced = $null
$restored = $null
try {
    $shiftBody = @{ mode = 'shift'; seconds = 90; expectedRevision = [long]$before.revision } | ConvertTo-Json -Compress
    $shiftResponse = Invoke-WebRequest -Uri ($adminBase + '/api/server-clock') -Method POST -Headers $headers -ContentType 'application/json' -Body $shiftBody @webOptions
    $shifted = $shiftResponse.Content | ConvertFrom-Json
    $advanced = Read-ClientClock
    if ($advanced.mode -ne 'adjusted' -or $advanced.offsetSeconds -ne 90 -or ([long]$advanced.nowUnixMs - [long]$advanced.realUnixMs) -ne 90000) { throw '90-second calendar adjustment was not isolated from real time' }
    $localReal = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds()
    if ([Math]::Abs($localReal - [long]$advanced.realUnixMs) -gt 5000) { throw 'Real clock followed the adjusted calendar' }
} finally {
    if ($shifted) {
        $restoreBody = @{ mode = 'realtime'; expectedRevision = [long]$shifted.revision } | ConvertTo-Json -Compress
        $restoreResponse = Invoke-WebRequest -Uri ($adminBase + '/api/server-clock') -Method POST -Headers $headers -ContentType 'application/json' -Body $restoreBody @webOptions
        $restored = $restoreResponse.Content | ConvertFrom-Json
    }
    Invoke-WebRequest -Uri ($adminBase + '/api/logout') -Method POST -Headers $headers @webOptions | Out-Null
}
$after = Read-ClientClock
if ($after.mode -ne 'realtime' -or $after.offsetSeconds -ne 0 -or $after.nowUnixMs -ne $after.realUnixMs) { throw 'Test calendar was not restored' }
$savedPassword = $env:PGPASSWORD
try {
    $env:PGPASSWORD = [System.IO.File]::ReadAllText((Join-Path $instanceRoot 'private\db-password')).Trim()
    $psql = Join-Path $runtime.postgresBin 'psql.exe'
    $outputPath = Join-Path $instanceRoot 'log\account-count.stdout.log'
    $errorPath = Join-Path $instanceRoot 'log\account-count.stderr.log'
    $process = Start-Process -FilePath $psql -ArgumentList '-h 127.0.0.1 -p 15432 -U seraph_android -d seraph_android_test -At -c "SELECT count(*) FROM accounts"' -WorkingDirectory $instanceRoot -WindowStyle Hidden -PassThru -RedirectStandardOutput $outputPath -RedirectStandardError $errorPath
    $process.WaitForExit()
    $process.Refresh()
    if ($process.ExitCode -ne 0) { throw 'Fresh test account count failed' }
    $accountCount = [long]([System.IO.File]::ReadAllText($outputPath).Trim())
} finally { $env:PGPASSWORD = $savedPassword }
$record = @{ schemaVersion = 1; kind = 'seraph-android-pc-service-acceptance'; verifiedAt = (Get-Date).ToUniversalTime().ToString('o'); instanceId = $marker.instanceId; ports = $marker.ports; postgresVersion = '16.12'; database = 'seraph_android_test'; accounts = $accountCount; gameResponseSigningMode = $signingMode; clientPublicKeySha256 = $marker.clientPublicKeySha256; readyz = $true; bridgeReadiness = $true; clientClockNoAdminToken = $true; clientClockNoCache = $true; clock = @{ before = $before; shifted = $advanced; restored = $after; testedShiftSeconds = 90; realCalendarSeparated = $true; realtimeRestored = $true }; accountsImported = $false; actualAndroidLogin = $false; phoneServicesStarted = $false; productionModified = $false }
$recordPath = Join-Path $instanceRoot 'pc-service-acceptance.json'
[System.IO.File]::WriteAllText($recordPath, ($record | ConvertTo-Json -Depth 8), (New-Object System.Text.UTF8Encoding($false)))
[pscustomobject]@{ ok = $true; acceptanceRecord = $recordPath; readyz = $true; bridgeReady = $true; clientClockReady = $true; calendarShiftIsolated = $true; realtimeRestored = $true; accounts = $accountCount; phoneDeployment = $false } | ConvertTo-Json
