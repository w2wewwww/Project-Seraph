param(
    [Parameter(Mandatory=$true)][string]$Instance,
    [ValidateSet('Status','Start','Enable','Disable','Update')][string]$Action='Status',
    [string]$SupervisorSource
)
$ErrorActionPreference='Stop'
$utf8=[Text.UTF8Encoding]::new($false)
$instanceRoot=(Resolve-Path -LiteralPath $Instance).Path.TrimEnd('\','/')
function Managed-Path([string]$Path,[switch]$Directory,[switch]$New) {
    $full=[IO.Path]::GetFullPath($Path)
    if (-not $full.StartsWith($instanceRoot + '\',[StringComparison]::OrdinalIgnoreCase)) { throw 'managed-path-root-rejected' }
    if (-not $New) {
        $item=Get-Item -LiteralPath $full -Force
        if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or $item.PSIsContainer -ne [bool]$Directory) { throw 'managed-path-type-rejected' }
    } elseif (Test-Path -LiteralPath $full) { throw 'managed-new-path-already-exists' }
    $parent=[IO.Path]::GetDirectoryName($full)
    while ($parent -and $parent.StartsWith($instanceRoot,[StringComparison]::OrdinalIgnoreCase)) {
        $ancestor=Get-Item -LiteralPath $parent -Force
        if (-not $ancestor.PSIsContainer -or ($ancestor.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'managed-path-ancestor-rejected' }
        if ($parent.Equals($instanceRoot,[StringComparison]::OrdinalIgnoreCase)) { break }
        $parent=[IO.Path]::GetDirectoryName($parent)
    }
    return $full
}
function Managed-Hash([string]$Path) { return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant() }
function Managed-Json([string]$Path,$Value) {
    [IO.File]::WriteAllText($Path,(($Value | ConvertTo-Json -Depth 16) + [Environment]::NewLine),$utf8)
}
function Managed-Quote([string]$Value) { return '"' + ($Value -replace '(\\*)"','$1$1\"' -replace '(\\+)$','$1$1') + '"' }
$markerPath=Managed-Path (Join-Path $instanceRoot 'instance.json')
$installationPath=Managed-Path (Join-Path $instanceRoot 'run\autostart-installation.json')
$planPath=Managed-Path (Join-Path $instanceRoot 'run\autostart-plan.json')
$marker=Get-Content -LiteralPath $markerPath -Raw -Encoding UTF8 | ConvertFrom-Json
$installation=Get-Content -LiteralPath $installationPath -Raw -Encoding UTF8 | ConvertFrom-Json
$plan=Get-Content -LiteralPath $planPath -Raw -Encoding UTF8 | ConvertFrom-Json
if ($marker.kind -ne 'seraph-android-test' -or $marker.target -ne 'windows-amd64' -or $marker.containsImportedAccounts -ne $false -or -not $marker.readyForStart -or -not $marker.postgresPrepared -or $marker.instanceId -notmatch '^[a-f0-9]{32}$' -or $installation.instanceId -ne $marker.instanceId -or $plan.instanceId -ne $marker.instanceId -or $plan.instanceRoot -ne $instanceRoot -or $plan.package -ne 'com.heavenburnsred.seraph' -or $installation.mechanism -ne 'current-user-logon-task') { throw 'managed-isolated-installation-required' }
$runtimePath=Managed-Path (Join-Path $instanceRoot 'bin\autostart\runtime-supervisor.ps1')
$launcherPath=Managed-Path (Join-Path $instanceRoot 'bin\autostart\launch.ps1')
if ($installation.runtimeScript -ne $runtimePath -or $installation.launcher -ne $launcherPath -or $installation.planPath -ne $planPath -or $plan.runtimeScript -ne $runtimePath -or $plan.runtimeScriptSha256 -ne $installation.runtimeScriptSha256 -or (Managed-Hash $runtimePath) -ne $installation.runtimeScriptSha256 -or (Managed-Hash $launcherPath) -ne $installation.launcherSha256 -or (Managed-Hash $planPath) -ne $installation.planSha256) { throw 'managed-installation-fingerprint-rejected' }
$taskName='SeraphAndroidIsolated-' + $marker.instanceId.Substring(0,8)
$user=[Security.Principal.WindowsIdentity]::GetCurrent().Name
$powershell=Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$arguments='-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File ' + (Managed-Quote $launcherPath)
$task=Get-ScheduledTask -TaskName $taskName -TaskPath '\'
$userSid=[Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$principalSid=([Security.Principal.NTAccount]::new([string]$task.Principal.UserId)).Translate([Security.Principal.SecurityIdentifier]).Value
$triggerSid=([Security.Principal.NTAccount]::new([string]$task.Triggers[0].UserId)).Translate([Security.Principal.SecurityIdentifier]).Value
# Task Scheduler may shorten a local account name and exposes enum fields as
# integers through CIM. Compare the resolved SID and the documented enum values.
if ($installation.taskName -ne $taskName -or $installation.user -ne $user -or $task.Actions.Count -ne 1 -or $task.Actions[0].Execute -ne $powershell -or $task.Actions[0].Arguments -ne $arguments -or $task.Actions[0].WorkingDirectory -ne $instanceRoot -or $principalSid -ne $userSid -or [int]$task.Principal.LogonType -ne 3 -or [int]$task.Principal.RunLevel -ne 0 -or $task.Triggers.Count -ne 1 -or $task.Triggers[0].CimClass.CimClassName -ne 'MSFT_TaskLogonTrigger' -or $triggerSid -ne $userSid -or [int]$task.Settings.MultipleInstances -ne 2 -or $task.Settings.ExecutionTimeLimit -ne 'PT0S') { throw 'managed-task-identity-rejected' }
$disabledPath=Join-Path $instanceRoot 'run\autostart-disabled.json'
if ($Action -eq 'Disable') {
    Disable-ScheduledTask -TaskName $taskName -TaskPath '\' | Out-Null
    if (Test-Path -LiteralPath $disabledPath) {
        $null=Managed-Path $disabledPath
        $prior=Get-Content -LiteralPath $disabledPath -Raw -Encoding UTF8 | ConvertFrom-Json
        if ($prior.instanceId -ne $marker.instanceId -or $prior.disabled -ne $true) { throw 'managed-disable-record-rejected' }
    } else {
        $null=Managed-Path $disabledPath -New
        Managed-Json $disabledPath @{schemaVersion=1;instanceId=$marker.instanceId;disabled=$true;atUtc=[DateTime]::UtcNow.ToString('o')}
    }
    Write-Output 'Autostart disabled. The supervisor will exit without stopping services.'
    exit 0
}
if ($Action -eq 'Enable') {
    if (Test-Path -LiteralPath $disabledPath) {
        $null=Managed-Path $disabledPath
        $disabled=Get-Content -LiteralPath $disabledPath -Raw -Encoding UTF8 | ConvertFrom-Json
        if ($disabled.instanceId -ne $marker.instanceId -or $disabled.disabled -ne $true) { throw 'managed-disable-record-rejected' }
        $archive=Join-Path $instanceRoot ('run\autostart-disabled-' + [DateTime]::UtcNow.ToString('yyyyMMddTHHmmssfffffffZ') + '.json')
        $null=Managed-Path $archive -New
        Move-Item -LiteralPath $disabledPath -Destination $archive
    }
    Enable-ScheduledTask -TaskName $taskName -TaskPath '\' | Out-Null
    Start-ScheduledTask -TaskName $taskName -TaskPath '\'
    Write-Output 'Autostart enabled and the isolated supervisor requested.'
    exit 0
}
if ($Action -eq 'Start') {
    if (-not $task.Settings.Enabled -or (Test-Path -LiteralPath $disabledPath)) { throw 'managed-autostart-disabled-use-enable' }
    Start-ScheduledTask -TaskName $taskName -TaskPath '\'
    Write-Output 'Isolated supervisor requested; repeated starts reuse the active task.'
    exit 0
}
if ($Action -eq 'Update') {
    if (-not $SupervisorSource) { $SupervisorSource=Join-Path $PSScriptRoot 'supervise_pc_test.ps1' }
    $sourceItem=Get-Item -LiteralPath $SupervisorSource -Force
    if ($sourceItem.PSIsContainer -or ($sourceItem.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'managed-supervisor-source-rejected' }
    $tokens=$null; $parseErrors=$null
    $null=[Management.Automation.Language.Parser]::ParseFile($sourceItem.FullName,[ref]$tokens,[ref]$parseErrors)
    if ($parseErrors.Count) { throw 'managed-supervisor-source-syntax-rejected' }
    foreach ($file in $plan.protectedFiles) {
        $path=Managed-Path (Join-Path $instanceRoot $file.relativePath)
        if ((Managed-Hash $path) -ne $file.sha256) { throw 'managed-protected-config-fingerprint-rejected' }
    }
    foreach ($artifact in $plan.artifacts) { if ((Managed-Hash $artifact.path) -ne $artifact.sha256) { throw 'managed-runtime-artifact-fingerprint-rejected' } }
    $newRuntimeHash=Managed-Hash $sourceItem.FullName
    if ($newRuntimeHash -eq $installation.runtimeScriptSha256) { Write-Output 'Frozen supervisor already matches this source.'; exit 0 }
    $backupRoot=Join-Path $instanceRoot ('bin\autostart-backup-' + [DateTime]::UtcNow.ToString('yyyyMMddTHHmmssfffffffZ'))
    $null=Managed-Path $backupRoot -New
    [IO.Directory]::CreateDirectory($backupRoot) | Out-Null
    $files=@(@{path=$runtimePath;name='runtime-supervisor.ps1'},@{path=$launcherPath;name='launch.ps1'},@{path=$planPath;name='autostart-plan.json'},@{path=$installationPath;name='autostart-installation.json'})
    foreach ($file in $files) {
        $backup=Join-Path $backupRoot $file.name
        Copy-Item -LiteralPath $file.path -Destination $backup
        if ((Managed-Hash $backup) -ne (Managed-Hash $file.path)) { throw 'managed-backup-fingerprint-rejected' }
    }
    $stagedRuntime=Join-Path $backupRoot 'runtime-supervisor.next.ps1'
    Copy-Item -LiteralPath $sourceItem.FullName -Destination $stagedRuntime
    if ((Managed-Hash $stagedRuntime) -ne $newRuntimeHash) { throw 'managed-staged-runtime-fingerprint-rejected' }
    $plan.runtimeScriptSha256=$newRuntimeHash
    $plan | Add-Member -NotePropertyName updatedAtUtc -NotePropertyValue ([DateTime]::UtcNow.ToString('o')) -Force
    $stagedPlan=Join-Path $backupRoot 'autostart-plan.next.json'
    Managed-Json $stagedPlan $plan
    $newPlanHash=Managed-Hash $stagedPlan
    $runtimeLiteral=$runtimePath.Replace("'","''"); $planLiteral=$planPath.Replace("'","''"); $instanceLiteral=$instanceRoot.Replace("'","''")
    $launcherText=@"
`$ErrorActionPreference='Stop'
if ((Get-FileHash -LiteralPath '$runtimeLiteral' -Algorithm SHA256).Hash.ToLowerInvariant() -ne '$newRuntimeHash') { throw 'Frozen Android supervisor fingerprint mismatch' }
if ((Get-FileHash -LiteralPath '$planLiteral' -Algorithm SHA256).Hash.ToLowerInvariant() -ne '$newPlanHash') { throw 'Frozen Android autostart plan fingerprint mismatch' }
& '$runtimeLiteral' -Instance '$instanceLiteral'
"@
    $stagedLauncher=Join-Path $backupRoot 'launch.next.ps1'
    [IO.File]::WriteAllText($stagedLauncher,$launcherText,$utf8)
    $installation.runtimeScriptSha256=$newRuntimeHash; $installation.planSha256=$newPlanHash; $installation.launcherSha256=Managed-Hash $stagedLauncher
    $installation | Add-Member -NotePropertyName updatedAtUtc -NotePropertyValue ([DateTime]::UtcNow.ToString('o')) -Force
    $installation | Add-Member -NotePropertyName previousInstallationBackup -NotePropertyValue $backupRoot -Force
    $stagedInstallation=Join-Path $backupRoot 'autostart-installation.next.json'
    Managed-Json $stagedInstallation $installation
    $resume=$task.Settings.Enabled -and -not (Test-Path -LiteralPath $disabledPath)
    try {
        Stop-ScheduledTask -TaskName $taskName -TaskPath '\'
        $deadline=[DateTime]::UtcNow.AddSeconds(15)
        do {
            $stopped=Get-ScheduledTask -TaskName $taskName -TaskPath '\'
            if ($stopped.State -ne 'Running') { break }
            Start-Sleep -Milliseconds 250
        } while ([DateTime]::UtcNow -lt $deadline)
        if ($stopped.State -eq 'Running') { throw 'managed-supervisor-stop-timeout' }
        Move-Item -LiteralPath $stagedRuntime -Destination $runtimePath -Force
        Move-Item -LiteralPath $stagedPlan -Destination $planPath -Force
        Move-Item -LiteralPath $stagedLauncher -Destination $launcherPath -Force
        Move-Item -LiteralPath $stagedInstallation -Destination $installationPath -Force
        if ((Managed-Hash $runtimePath) -ne $installation.runtimeScriptSha256 -or (Managed-Hash $planPath) -ne $installation.planSha256 -or (Managed-Hash $launcherPath) -ne $installation.launcherSha256) { throw 'managed-updated-fingerprint-rejected' }
        if ($resume) { Start-ScheduledTask -TaskName $taskName -TaskPath '\' }
    } catch {
        foreach ($file in $files) { Copy-Item -LiteralPath (Join-Path $backupRoot $file.name) -Destination $file.path -Force }
        if ($resume) { Start-ScheduledTask -TaskName $taskName -TaskPath '\' }
        throw
    }
    @{schemaVersion=1;updated=$true;instanceId=$marker.instanceId;taskName=$taskName;backup=$backupRoot;runtimeSha256=$newRuntimeHash;planSha256=$newPlanHash;resumed=[bool]$resume;databaseInitialized=$false;officialAppOperated=$false} | ConvertTo-Json -Depth 6
    exit 0
}
$healthPath=Join-Path $instanceRoot 'run\autostart-health.json'
$health=$null
if (Test-Path -LiteralPath $healthPath) {
    $null=Managed-Path $healthPath
    $health=Get-Content -LiteralPath $healthPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($health.instanceId -ne $marker.instanceId) { throw 'managed-health-instance-rejected' }
}
$age=if ($health.atUtc) { [Math]::Max(0,([DateTimeOffset]::UtcNow-([DateTimeOffset]$health.atUtc)).TotalSeconds) } else { $null }
@{schemaVersion=1;instanceId=$marker.instanceId;taskName=$taskName;taskState=[string]$task.State;enabled=[bool]$task.Settings.Enabled;frozenFingerprintsVerified=$true;healthy=[bool]($health.ok -and $age -le 45 -and $task.State -eq 'Running');healthAgeSeconds=$age;phase=$health.phase;errorCode=$health.errorCode;processes=$health.processes;usb=$health.usb;officialAppOperated=$false} | ConvertTo-Json -Depth 8
