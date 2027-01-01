<#
    Replace only the SDK gateway in an already-installed isolated PC test.

    The command is preview-only unless -Apply is supplied.  It keeps the old
    executable and all autostart metadata in an instance-local backup, stages a
    new executable under bin\gateway-replacements, and updates the same plan,
    launcher and installation fingerprints used by the supervisor.  It never
    touches the PostgreSQL cluster, game configuration, SDK private file or
    registry.
#>
param(
    [Parameter(Mandatory = $true)][string]$Instance,
    [Parameter(Mandatory = $true)][string]$GatewayBuild,
    [switch]$Apply,
    [int]$TimeoutSeconds = 45
)

$ErrorActionPreference = 'Stop'
$utf8 = [Text.UTF8Encoding]::new($false)

function Fail([string]$Code) { throw $Code }
function Hash([string]$Path) { (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant() }
function Json([string]$Path, $Value) {
    [IO.File]::WriteAllText($Path, (($Value | ConvertTo-Json -Depth 20) + [Environment]::NewLine), $utf8)
}
function Full([string]$Path) { [IO.Path]::GetFullPath((Resolve-Path -LiteralPath $Path).Path) }
function Require-Regular([string]$Path, [string]$Root) {
    $item = Get-Item -LiteralPath $Path -Force
    if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { Fail 'gateway-replacement-regular-file-required' }
    $resolved = [IO.Path]::GetFullPath($item.FullName)
    if (-not $resolved.StartsWith($Root + '\', [StringComparison]::OrdinalIgnoreCase)) { Fail 'gateway-replacement-path-outside-instance' }
    $parent = [IO.Path]::GetDirectoryName($resolved)
    while ($parent -and $parent.StartsWith($Root, [StringComparison]::OrdinalIgnoreCase)) {
        $ancestor = Get-Item -LiteralPath $parent -Force
        if (-not $ancestor.PSIsContainer -or ($ancestor.Attributes -band [IO.FileAttributes]::ReparsePoint)) { Fail 'gateway-replacement-path-ancestor-invalid' }
        if ($parent.Equals($Root, [StringComparison]::OrdinalIgnoreCase)) { break }
        $parent = [IO.Path]::GetDirectoryName($parent)
    }
}
function Require-InstanceFile([string]$Path, [string]$Root) {
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { Fail 'gateway-replacement-instance-file-missing' }
    Require-Regular $Path $Root
}
function Wait-Until([scriptblock]$Condition, [int]$Seconds, [string]$Code) {
    $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
    do {
        if (& $Condition) { return }
        Start-Sleep -Milliseconds 250
    } while ([DateTime]::UtcNow -lt $deadline)
    Fail $Code
}
function Process-Command-Contains($Process, [string[]]$Parts) {
    if (-not $Process) { return $false }
    if (-not ([string]$Process.CommandLine).ToLowerInvariant().Contains(([string]$Process.ExecutablePath).ToLowerInvariant())) { return $false }
    $line = ([string]$Process.CommandLine).ToLowerInvariant()
    foreach ($part in $Parts) { if (-not $line.Contains(([string]$part).ToLowerInvariant())) { return $false } }
    return $true
}
function Gateway-Listener([int]$Port) {
    @(Get-NetTCPConnection -State Listen -LocalAddress 127.0.0.1 -LocalPort $Port -ErrorAction SilentlyContinue)
}

$instanceRoot = (Resolve-Path -LiteralPath $Instance).Path.TrimEnd('\', '/')
$buildRoot = (Resolve-Path -LiteralPath $GatewayBuild).Path.TrimEnd('\', '/')
if (-not (Test-Path -LiteralPath (Join-Path $instanceRoot 'instance.json') -PathType Leaf)) { Fail 'gateway-replacement-instance-required' }
$instanceRoot = [IO.Path]::GetFullPath($instanceRoot)
$buildRoot = [IO.Path]::GetFullPath($buildRoot)

$markerPath = Join-Path $instanceRoot 'instance.json'
$planPath = Join-Path $instanceRoot 'run\autostart-plan.json'
$installationPath = Join-Path $instanceRoot 'run\autostart-installation.json'
$runtimePath = Join-Path $instanceRoot 'bin\autostart\runtime-supervisor.ps1'
$launcherPath = Join-Path $instanceRoot 'bin\autostart\launch.ps1'
foreach ($path in @($markerPath, $planPath, $installationPath, $runtimePath, $launcherPath)) { Require-InstanceFile $path $instanceRoot }

$marker = Get-Content -LiteralPath $markerPath -Raw -Encoding UTF8 | ConvertFrom-Json
$plan = Get-Content -LiteralPath $planPath -Raw -Encoding UTF8 | ConvertFrom-Json
$installation = Get-Content -LiteralPath $installationPath -Raw -Encoding UTF8 | ConvertFrom-Json
if ($marker.kind -ne 'seraph-android-test' -or $marker.target -ne 'windows-amd64' -or $marker.containsImportedAccounts -ne $false -or
    $plan.kind -ne 'seraph-android-isolated-autostart' -or $plan.instanceId -ne $marker.instanceId -or $plan.instanceRoot -ne $instanceRoot -or
    $plan.package -ne 'com.heavenburnsred.seraph' -or $installation.instanceId -ne $marker.instanceId -or
    $installation.planPath -ne $planPath -or $installation.runtimeScript -ne $runtimePath -or $installation.launcher -ne $launcherPath) {
    Fail 'gateway-replacement-isolation-plan-rejected'
}
if ($TimeoutSeconds -lt 10 -or $TimeoutSeconds -gt 300) { Fail 'gateway-replacement-timeout-invalid' }
if ((Hash $runtimePath) -ne $plan.runtimeScriptSha256 -or (Hash $runtimePath) -ne $installation.runtimeScriptSha256 -or
    (Hash $launcherPath) -ne $installation.launcherSha256 -or (Hash $planPath) -ne $installation.planSha256) {
    Fail 'gateway-replacement-fingerprint-chain-rejected'
}

$manifestPath = Join-Path $buildRoot 'manifest.json'
if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) { Fail 'gateway-replacement-manifest-required' }
$manifest = Get-Content -LiteralPath $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
if ($manifest.kind -ne 'seraph-android-sdk-gateway-replacement-material' -or $manifest.containsKeys -ne $false -or
    $manifest.containsAccounts -ne $false -or $manifest.tests.failures -ne 0 -or $manifest.tests.goVetPassed -ne $true) {
    Fail 'gateway-replacement-manifest-rejected'
}
$version = [string]$manifest.version
if ([string]::IsNullOrWhiteSpace($version) -or $version.Length -gt 80 -or $version -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]*$') { Fail 'gateway-replacement-version-invalid' }
$artifact = $manifest.artifacts.'seraph-admin-sdk-windows-amd64.exe'
if (-not $artifact -or [string]$artifact.sha256 -notmatch '^[a-f0-9]{64}$') { Fail 'gateway-replacement-artifact-metadata-missing' }
$sourceBinary = Join-Path $buildRoot 'seraph-admin-sdk-windows-amd64.exe'
if (-not (Test-Path -LiteralPath $sourceBinary -PathType Leaf)) { $sourceBinary = Join-Path $buildRoot 'bin\seraph-admin-windows-amd64.exe' }
if (-not (Test-Path -LiteralPath $sourceBinary -PathType Leaf)) { Fail 'gateway-replacement-artifact-missing' }
$sourceBinary = (Resolve-Path -LiteralPath $sourceBinary).Path
if ((Hash $sourceBinary) -ne ([string]$artifact.sha256).ToLowerInvariant()) { Fail 'gateway-replacement-artifact-hash-rejected' }

$oldGateway = [string]$plan.gatewayExecutable
Require-InstanceFile $oldGateway (Split-Path -Parent $oldGateway)
if ((Hash $oldGateway) -ne ([string]$plan.gatewaySha256).ToLowerInvariant()) { Fail 'gateway-replacement-old-gateway-hash-rejected' }
$oldArtifact = @($plan.artifacts | Where-Object { $_.path -eq $oldGateway })
if ($oldArtifact.Count -ne 1 -or $oldArtifact[0].sha256 -ne $plan.gatewaySha256) { Fail 'gateway-replacement-plan-artifact-rejected' }
$newGateway = Join-Path $instanceRoot ('bin\gateway-replacements\' + $version + '\seraph-admin-sdk-windows-amd64.exe')
if ([IO.Path]::GetFullPath($newGateway).StartsWith($instanceRoot + '\', [StringComparison]::OrdinalIgnoreCase) -eq $false) { Fail 'gateway-replacement-destination-rejected' }
if (Test-Path -LiteralPath $newGateway) { Fail 'gateway-replacement-version-already-installed' }

$taskName = 'SeraphAndroidIsolated-' + $marker.instanceId.Substring(0, 8)
$task = Get-ScheduledTask -TaskName $taskName -TaskPath '\' -ErrorAction Stop
$wasEnabled = [bool]$task.Settings.Enabled
$disabledMarker = Join-Path $instanceRoot 'run\autostart-disabled.json'
if (Test-Path -LiteralPath $disabledMarker) { Require-InstanceFile $disabledMarker $instanceRoot }
$healthPath = Join-Path $instanceRoot 'run\autostart-health.json'
$health = $null
if (Test-Path -LiteralPath $healthPath -PathType Leaf) { Require-InstanceFile $healthPath $instanceRoot; $health = Get-Content -LiteralPath $healthPath -Raw -Encoding UTF8 | ConvertFrom-Json }

$summary = [ordered]@{
    schemaVersion = 1; operation = 'gateway-replacement'; apply = [bool]$Apply; instanceId = $marker.instanceId
    version = $version; oldGatewaySha256 = $plan.gatewaySha256; newGatewaySha256 = ([string]$artifact.sha256).ToLowerInvariant()
    oldGatewayPath = $oldGateway; newGatewayPath = $newGateway; taskName = $taskName; taskEnabled = $wasEnabled
    databaseInitialized = $false; privateConfigurationChanged = $false; officialAppOperated = $false
}
if (-not $Apply) { $summary | ConvertTo-Json -Depth 8; exit 0 }

$stamp = [DateTime]::UtcNow.ToString('yyyyMMddTHHmmssfffffffZ')
$backupRoot = Join-Path $instanceRoot ('bin\gateway-replacement-backup-' + $stamp)
$stageRoot = Join-Path $instanceRoot ('bin\gateway-replacement-stage-' + $stamp)
$null = New-Item -ItemType Directory -Path $backupRoot -Force
$null = New-Item -ItemType Directory -Path $stageRoot -Force
$backupFiles = @(
    @{ path = $planPath; name = 'autostart-plan.json' },
    @{ path = $launcherPath; name = 'launch.ps1' },
    @{ path = $installationPath; name = 'autostart-installation.json' },
    @{ path = $oldGateway; name = 'old-gateway.exe' }
)
foreach ($file in $backupFiles) { Copy-Item -LiteralPath $file.path -Destination (Join-Path $backupRoot $file.name); if ((Hash (Join-Path $backupRoot $file.name)) -ne (Hash $file.path)) { Fail 'gateway-replacement-backup-fingerprint-rejected' } }

$oldPlanJson = Get-Content -LiteralPath $planPath -Raw -Encoding UTF8
$oldLauncherText = Get-Content -LiteralPath $launcherPath -Raw -Encoding UTF8
$oldInstallationJson = Get-Content -LiteralPath $installationPath -Raw -Encoding UTF8
$newPlan = $plan | ConvertTo-Json -Depth 20 | ConvertFrom-Json
$newPlan.gatewayExecutable = $newGateway
$newPlan.gatewaySha256 = ([string]$artifact.sha256).ToLowerInvariant()
$newPlan.gatewayVersion = $version
$newPlan.updatedAtUtc = [DateTime]::UtcNow.ToString('o')
foreach ($entry in @($newPlan.artifacts)) { if ($entry.path -eq $oldGateway) { $entry.path = $newGateway; $entry.sha256 = $newPlan.gatewaySha256 } }
$stagedPlan = Join-Path $stageRoot 'autostart-plan.json'
Json $stagedPlan $newPlan
$newPlanHash = Hash $stagedPlan
$runtimeHash = Hash $runtimePath
$runtimeLiteral = $runtimePath.Replace("'", "''")
$planLiteral = $planPath.Replace("'", "''")
$instanceLiteral = $instanceRoot.Replace("'", "''")
$launcherText = @"
`$ErrorActionPreference='Stop'
if ((Get-FileHash -LiteralPath '$runtimeLiteral' -Algorithm SHA256).Hash.ToLowerInvariant() -ne '$runtimeHash') { throw 'Frozen Android supervisor fingerprint mismatch' }
if ((Get-FileHash -LiteralPath '$planLiteral' -Algorithm SHA256).Hash.ToLowerInvariant() -ne '$newPlanHash') { throw 'Frozen Android autostart plan fingerprint mismatch' }
& '$runtimeLiteral' -Instance '$instanceLiteral'
"@
$stagedLauncher = Join-Path $stageRoot 'launch.ps1'; [IO.File]::WriteAllText($stagedLauncher, $launcherText, $utf8)
$newInstallation = $installation | ConvertTo-Json -Depth 20 | ConvertFrom-Json
$newInstallation.planSha256 = $newPlanHash
$newInstallation.launcherSha256 = Hash $stagedLauncher
$newInstallation | Add-Member -NotePropertyName gatewayVersion -NotePropertyValue $version -Force
$newInstallation | Add-Member -NotePropertyName gatewayExecutable -NotePropertyValue $newGateway -Force
$newInstallation | Add-Member -NotePropertyName gatewaySha256 -NotePropertyValue $newPlan.gatewaySha256 -Force
$newInstallation.updatedAtUtc = [DateTime]::UtcNow.ToString('o')
$newInstallation.previousInstallationBackup = $backupRoot
$stagedInstallation = Join-Path $stageRoot 'autostart-installation.json'; Json $stagedInstallation $newInstallation
$stagedGateway = Join-Path $stageRoot 'seraph-admin-sdk-windows-amd64.exe'; Copy-Item -LiteralPath $sourceBinary -Destination $stagedGateway
if ((Hash $stagedGateway) -ne $newPlan.gatewaySha256) { Fail 'gateway-replacement-staged-hash-rejected' }

$supervisorStopped = $false
try {
    if ($wasEnabled) {
        Stop-ScheduledTask -TaskName $taskName -TaskPath '\'
        Wait-Until { (Get-ScheduledTask -TaskName $taskName -TaskPath '\').State -ne 'Running' } $TimeoutSeconds 'gateway-replacement-supervisor-stop-timeout'
        $supervisorStopped = $true
    }
    $listener = Gateway-Listener ([int]$marker.ports.admin)
    if ($listener.Count -gt 1) { Fail 'gateway-replacement-listener-ambiguous' }
    if ($listener.Count -eq 1) {
        $live = Get-CimInstance Win32_Process -Filter "ProcessId=$($listener[0].OwningProcess)"
        if (-not $live -or ([IO.Path]::GetFullPath([string]$live.ExecutablePath) -ne [IO.Path]::GetFullPath($oldGateway)) -or
            -not (Process-Command-Contains $live @('-enable-android-sdk', '-sdk-config'))) { Fail 'gateway-replacement-live-process-identity-rejected' }
        Stop-Process -Id ([int]$live.ProcessId) -Force
        Wait-Until { (Gateway-Listener ([int]$marker.ports.admin)).Count -eq 0 } $TimeoutSeconds 'gateway-replacement-old-process-stop-timeout'
    }
    $destinationDir = Split-Path -Parent $newGateway
    New-Item -ItemType Directory -Path $destinationDir -Force | Out-Null
    Move-Item -LiteralPath $stagedGateway -Destination $newGateway
    Move-Item -LiteralPath $stagedPlan -Destination $planPath -Force
    Move-Item -LiteralPath $stagedLauncher -Destination $launcherPath -Force
    Move-Item -LiteralPath $stagedInstallation -Destination $installationPath -Force
    if ((Hash $newGateway) -ne $newPlan.gatewaySha256 -or (Hash $planPath) -ne $newInstallation.planSha256 -or (Hash $launcherPath) -ne $newInstallation.launcherSha256) { Fail 'gateway-replacement-commit-fingerprint-rejected' }
    if ($wasEnabled) {
        Start-ScheduledTask -TaskName $taskName -TaskPath '\'
        Wait-Until { (Get-ScheduledTask -TaskName $taskName -TaskPath '\').State -eq 'Running' } $TimeoutSeconds 'gateway-replacement-supervisor-start-timeout'
        Wait-Until {
            if (-not (Test-Path -LiteralPath $healthPath -PathType Leaf)) { return $false }
            try { $h=Get-Content -LiteralPath $healthPath -Raw -Encoding UTF8 | ConvertFrom-Json; return ($h.ok -eq $true -and $h.processes.admin.sha256 -eq $newPlan.gatewaySha256) } catch { return $false }
        } $TimeoutSeconds 'gateway-replacement-health-timeout'
    }
    $summary.backup = $backupRoot; $summary.committed = $true; $summary.resumed = $wasEnabled
    $summary | ConvertTo-Json -Depth 8
} catch {
    try {
        if ($wasEnabled) { Stop-ScheduledTask -TaskName $taskName -TaskPath '\' -ErrorAction SilentlyContinue }
        if ((Gateway-Listener ([int]$marker.ports.admin)).Count -eq 1) {
            $rollbackLive = Get-CimInstance Win32_Process -Filter "ProcessId=$((Gateway-Listener ([int]$marker.ports.admin))[0].OwningProcess)"
            if ($rollbackLive -and ([IO.Path]::GetFullPath([string]$rollbackLive.ExecutablePath) -eq [IO.Path]::GetFullPath($newGateway))) { Stop-Process -Id ([int]$rollbackLive.ProcessId) -Force }
        }
        Copy-Item -LiteralPath (Join-Path $backupRoot 'old-gateway.exe') -Destination $oldGateway -Force
        Copy-Item -LiteralPath (Join-Path $backupRoot 'autostart-plan.json') -Destination $planPath -Force
        Copy-Item -LiteralPath (Join-Path $backupRoot 'launch.ps1') -Destination $launcherPath -Force
        Copy-Item -LiteralPath (Join-Path $backupRoot 'autostart-installation.json') -Destination $installationPath -Force
        if ($wasEnabled) { Start-ScheduledTask -TaskName $taskName -TaskPath '\' }
    } catch { }
    throw 'gateway-replacement-rolled-back'
}
