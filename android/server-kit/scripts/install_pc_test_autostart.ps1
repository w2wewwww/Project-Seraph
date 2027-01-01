param(
    [Parameter(Mandatory=$true)][string]$Instance,
    [Parameter(Mandatory=$true)][string]$PostgresBin,
    [Parameter(Mandatory=$true)][string]$GatewayBuild,
    [Parameter(Mandatory=$true)][string]$ClientBuild,
    [Parameter(Mandatory=$true)][string]$Adb,
    [Parameter(Mandatory=$true)][string]$DeviceSerial,
    [string]$ObserverProcessRecord,
    [switch]$Update
)
$ErrorActionPreference='Stop'
$utf8=[Text.UTF8Encoding]::new($false)
$instanceRoot=(Resolve-Path -LiteralPath $Instance).Path.TrimEnd('\','/')
function Save-InstallJson([string]$Path,$Value) { [IO.File]::WriteAllText($Path,(($Value | ConvertTo-Json -Depth 16) + [Environment]::NewLine),$utf8) }
function Hash([string]$Path) { return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant() }
function Quote-InstallArgument([string]$Value) { return '"' + ($Value -replace '(\\*)"','$1$1\"' -replace '(\\+)$','$1$1') + '"' }
function Require-InstallFile([string]$Path) {
    $item=Get-Item -LiteralPath $Path -Force
    if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or -not [IO.Path]::GetFullPath($item.FullName).StartsWith($instanceRoot + '\',[StringComparison]::OrdinalIgnoreCase)) { throw 'Regular isolated instance file required' }
    $parent=[IO.Path]::GetDirectoryName($item.FullName)
    while ($parent -and $parent.StartsWith($instanceRoot,[StringComparison]::OrdinalIgnoreCase)) {
        $ancestor=Get-Item -LiteralPath $parent -Force
        if (-not $ancestor.PSIsContainer -or ($ancestor.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Isolated path ancestor cannot be redirected' }
        if ($parent.Equals($instanceRoot,[StringComparison]::OrdinalIgnoreCase)) { break }
        $parent=[IO.Path]::GetDirectoryName($parent)
    }
}
$markerPath=Join-Path $instanceRoot 'instance.json'; Require-InstallFile $markerPath
$marker=Get-Content -LiteralPath $markerPath -Raw -Encoding UTF8 | ConvertFrom-Json
if ($marker.kind -ne 'seraph-android-test' -or $marker.target -ne 'windows-amd64' -or $marker.containsImportedAccounts -ne $false -or -not $marker.postgresPrepared -or -not $marker.readyForStart -or $marker.instanceId -notmatch '^[a-f0-9]{32}$' -or $marker.ports.game -ne 18443 -or $marker.ports.postgres -ne 15432 -or $marker.ports.admin -ne 18767) { throw 'An existing prepared independent Android test instance is required' }
if ($DeviceSerial -notmatch '^[a-zA-Z0-9_-]{1,64}$') { throw 'Exact USB device serial required' }
$postgresTools=(Resolve-Path -LiteralPath $PostgresBin).Path.TrimEnd('\','/')
$gatewayRoot=(Resolve-Path -LiteralPath $GatewayBuild).Path.TrimEnd('\','/')
$clientRoot=(Resolve-Path -LiteralPath $ClientBuild).Path.TrimEnd('\','/')
$adbExecutable=(Resolve-Path -LiteralPath $Adb).Path
$gatewayManifest=Get-Content -LiteralPath (Join-Path $gatewayRoot 'manifest.json') -Raw -Encoding UTF8 | ConvertFrom-Json
$gatewayExecutable=Join-Path $gatewayRoot 'seraph-admin-sdk-windows-amd64.exe'
$gatewaySha=$gatewayManifest.artifacts.'seraph-admin-sdk-windows-amd64.exe'.sha256
if ($gatewayManifest.kind -ne 'seraph-android-sdk-gateway-replacement-material' -or $gatewayManifest.containsKeys -ne $false -or $gatewayManifest.containsAccounts -ne $false -or $gatewayManifest.tests.failures -ne 0 -or -not $gatewayManifest.tests.goVetPassed -or $gatewaySha -notmatch '^[a-f0-9]{64}$' -or (Hash $gatewayExecutable) -ne $gatewaySha) { throw 'Verified isolated SDK gateway build required' }
$signed=Get-Content -LiteralPath (Join-Path $clientRoot 'signed-set\signed-set.json') -Raw -Encoding UTF8 | ConvertFrom-Json
if ($signed.package -ne 'com.heavenburnsred.seraph' -or -not $signed.completeSplitSet) { throw 'Verified complete coexistence client required' }
$clientApks=@()
foreach ($apk in $signed.apks) {
    if ($apk.certificateSha256 -ne 'da8866de249c47be7d135516a6a33af42cca33f3dcf69829884bf76ceade669f') { throw 'Pinned coexistence signer required' }
    $path=Join-Path $clientRoot ('signed-set\signed\' + $apk.apk)
    if ((Hash $path) -ne $apk.sha256) { throw 'Pinned coexistence split fingerprint mismatch' }
    $clientApks+=@{name=$apk.apk;path=$path;sha256=$apk.sha256;certificateSha256=$apk.certificateSha256}
}
$gameExecutable=Join-Path $instanceRoot 'bin\lilypad-windows-amd64.exe'; Require-InstallFile $gameExecutable
$gameSha=$marker.binarySha256.'lilypad-windows-amd64.exe'
if ((Hash $gameExecutable) -ne $gameSha) { throw 'Isolated game binary fingerprint mismatch' }
$protected=@()
foreach ($relative in @('pgdata\PG_VERSION','pgdata\postgresql.conf','private\config.android-signed-preview.yaml','lilypad\config.android-test.yaml','private\sdk-gateway.json','private\android-response-signing-test-20261202.pem')) {
    $path=Join-Path $instanceRoot $relative; Require-InstallFile $path
    $protected+=@{relativePath=$relative;sha256=(Hash $path)}
}
if ([IO.File]::ReadAllText((Join-Path $instanceRoot 'pgdata\PG_VERSION')).Trim() -ne '16') { throw 'Existing PostgreSQL 16 cluster required; no database is initialized' }
$rsaConfig=[IO.File]::ReadAllText((Join-Path $instanceRoot 'private\config.android-signed-preview.yaml'))
if (-not $rsaConfig.Contains('mode: "rsa"') -or -not $rsaConfig.Contains('android-response-signing-test-20261202.pem')) { throw 'Existing Android RSA configuration required' }
$rsaConfig=$null
Require-InstallFile (Join-Path $instanceRoot 'state\sdk-gateway\registry.json')
foreach ($tool in @('postgres.exe','pg_ctl.exe')) { if (-not (Test-Path -LiteralPath (Join-Path $postgresTools $tool) -PathType Leaf)) { throw 'Existing PostgreSQL runtime required' } }
$installRoot=Join-Path $instanceRoot 'bin\autostart'
$planPath=Join-Path $instanceRoot 'run\autostart-plan.json'
$overridePath=Join-Path $instanceRoot 'run\observer-override.json'
$overrideRecord=$null
# Validate all optional input before preparing any installation files.
if ($ObserverProcessRecord) {
    $observer=Get-Content -LiteralPath $ObserverProcessRecord -Raw -Encoding UTF8 | ConvertFrom-Json
    $live=Get-CimInstance Win32_Process -Filter "ProcessId=$($observer.pid)"
    $listeners=@(Get-NetTCPConnection -State Listen -LocalPort 18444 -ErrorAction Stop)
    if ($observer.localPort -ne 18444 -or $listeners.Count -ne 1 -or $listeners[0].LocalAddress -ne '127.0.0.1' -or $listeners[0].OwningProcess -ne $observer.pid -or -not $live -or $live.ExecutablePath -ne $observer.executable -or -not $live.CommandLine.Contains($observer.script) -or ([DateTimeOffset]$live.CreationDate).UtcTicks -ne ([DateTimeOffset]$observer.createdAtUtc).UtcTicks) { throw 'Current isolated observer identity required' }
    $overrideRecord=@{schemaVersion=1;instanceId=$marker.instanceId;port=18444;pid=$observer.pid;executable=$observer.executable;script=$observer.script;scriptSha256=(Hash $observer.script);createdAtUtc=$observer.createdAtUtc;temporaryForActualDeviceAcceptance=$true}
}
if (Test-Path -LiteralPath $installRoot) {
    if (-not $Update) { throw 'Use manage_pc_test_autostart.ps1 for status/start or -Update for a backed-up supervisor update' }
    $existing=Get-Content -LiteralPath $planPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($existing.instanceId -ne $marker.instanceId -or $existing.gatewayExecutable -ne $gatewayExecutable -or $existing.gatewaySha256 -ne $gatewaySha -or $existing.gameSha256 -ne $gameSha -or $existing.clientBuild -ne $clientRoot -or $existing.adbExecutable -ne $adbExecutable -or $existing.deviceSerial -ne $DeviceSerial -or $existing.postgresBin -ne $postgresTools -or $ObserverProcessRecord) { throw 'Managed supervisor update must retain the installed runtime and observer selection' }
    & (Join-Path $PSScriptRoot 'manage_pc_test_autostart.ps1') -Instance $instanceRoot -Action Update
    exit 0
}
if ($Update) { throw 'No installed autostart exists to update' }
if ((Test-Path -LiteralPath $planPath) -or (Test-Path -LiteralPath (Join-Path $instanceRoot 'run\autostart-installation.json')) -or ($overrideRecord -and (Test-Path -LiteralPath $overridePath))) { throw 'Preserve existing autostart material' }
$taskName='SeraphAndroidIsolated-' + $marker.instanceId.Substring(0,8)
if (Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue) { throw 'Preserve existing task with this name' }
$installStage=Join-Path $instanceRoot ('bin\autostart-prepared-' + [DateTime]::UtcNow.ToString('yyyyMMddTHHmmssfffffffZ'))
if (-not [IO.Path]::GetFullPath($installStage).StartsWith($instanceRoot + '\bin\',[StringComparison]::OrdinalIgnoreCase) -or -not [IO.Path]::GetFullPath($installRoot).StartsWith($instanceRoot + '\bin\',[StringComparison]::OrdinalIgnoreCase) -or (Test-Path -LiteralPath $installStage)) { throw 'New bounded autostart stage required' }
[IO.Directory]::CreateDirectory($installStage) | Out-Null
$runtimeScript=Join-Path $installRoot 'runtime-supervisor.ps1'
$stagedRuntime=Join-Path $installStage 'runtime-supervisor.ps1'
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'supervise_pc_test.ps1') -Destination $stagedRuntime
$plan=@{schemaVersion=1;kind='seraph-android-isolated-autostart';installedAtUtc=[DateTime]::UtcNow.ToString('o');instanceId=$marker.instanceId;instanceRoot=$instanceRoot;package='com.heavenburnsred.seraph';deviceSerial=$DeviceSerial;postgresBin=$postgresTools;gameExecutable=$gameExecutable;gameSha256=$gameSha;gatewayExecutable=$gatewayExecutable;gatewaySha256=$gatewaySha;gatewayVersion=$gatewayManifest.version;adbExecutable=$adbExecutable;clientBuild=$clientRoot;clientApks=$clientApks;runtimeScript=$runtimeScript;runtimeScriptSha256=(Hash $stagedRuntime);protectedFiles=$protected;artifacts=@(@{path=$gameExecutable;sha256=$gameSha},@{path=$gatewayExecutable;sha256=$gatewaySha},@{path=$adbExecutable;sha256=(Hash $adbExecutable)},@{path=(Join-Path $postgresTools 'postgres.exe');sha256=(Hash (Join-Path $postgresTools 'postgres.exe'))},@{path=(Join-Path $postgresTools 'pg_ctl.exe');sha256=(Hash (Join-Path $postgresTools 'pg_ctl.exe'))});existingClusterRequired=$true;privateValuesIncluded=$false;accountDataIncluded=$false;originalPackageOperated=$false}
$stagedPlan=Join-Path $installStage 'autostart-plan.prepared.json'
Save-InstallJson $stagedPlan $plan
if ($overrideRecord) { Save-InstallJson (Join-Path $installStage 'observer-override.prepared.json') $overrideRecord }
$launcher=Join-Path $installRoot 'launch.ps1'
$runtimeLiteral=$runtimeScript.Replace("'","''"); $instanceLiteral=$instanceRoot.Replace("'","''"); $planLiteral=$planPath.Replace("'","''")
$launcherText=@"
`$ErrorActionPreference='Stop'
if ((Get-FileHash -LiteralPath '$runtimeLiteral' -Algorithm SHA256).Hash.ToLowerInvariant() -ne '$($plan.runtimeScriptSha256)') { throw 'Frozen Android supervisor fingerprint mismatch' }
if ((Get-FileHash -LiteralPath '$planLiteral' -Algorithm SHA256).Hash.ToLowerInvariant() -ne '$(Hash $stagedPlan)') { throw 'Frozen Android autostart plan fingerprint mismatch' }
& '$runtimeLiteral' -Instance '$instanceLiteral'
"@
[IO.File]::WriteAllText((Join-Path $installStage 'launch.ps1'),$launcherText,$utf8)
# Both resolved directories are inside the verified instance bin directory.
# Preserve prepared material if registration later fails.
Move-Item -LiteralPath $installStage -Destination $installRoot
Move-Item -LiteralPath (Join-Path $installRoot 'autostart-plan.prepared.json') -Destination $planPath
if ($overrideRecord) { Move-Item -LiteralPath (Join-Path $installRoot 'observer-override.prepared.json') -Destination $overridePath }
$powershell=Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$arguments='-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File ' + (Quote-InstallArgument $launcher)
$taskName='SeraphAndroidIsolated-' + $marker.instanceId.Substring(0,8)
$user=[Security.Principal.WindowsIdentity]::GetCurrent().Name
$mechanism=$null
try {
    if (Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue) { throw 'Preserve existing task with this name' }
    $action=New-ScheduledTaskAction -Execute $powershell -Argument $arguments -WorkingDirectory $instanceRoot
    $trigger=New-ScheduledTaskTrigger -AtLogOn -User $user
    $principal=New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited
    $settings=New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew -StartWhenAvailable -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -RestartCount 5 -RestartInterval ([TimeSpan]::FromMinutes(1))
    Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Description 'Start and supervise only the independent Seraph Android test database, RSA game service, SDK gateway and selected USB reverse ports.' | Out-Null
    $mechanism='current-user-logon-task'
    Start-ScheduledTask -TaskName $taskName
} catch {
    # A per-user Startup entry works on systems that disallow task registration.
    # It starts a hidden WScript process through WMI, outside the invoking shell.
    if ($mechanism) { throw }
    $startup=[Environment]::GetFolderPath('Startup')
    $vbsPath=Join-Path $startup ($taskName + '.vbs')
    if (Test-Path -LiteralPath $vbsPath) { throw 'Preserve existing Startup entry' }
    $command=(Quote-InstallArgument $powershell) + ' ' + $arguments
    $vbs='Set shell = CreateObject("WScript.Shell")' + [Environment]::NewLine + 'shell.Run "' + $command.Replace('"','""') + '", 0, False' + [Environment]::NewLine
    [IO.File]::WriteAllText($vbsPath,$vbs,$utf8)
    $wscript=Join-Path $env:SystemRoot 'System32\wscript.exe'
    $startupInfo=New-CimInstance -ClassName Win32_ProcessStartup -ClientOnly -Property @{ShowWindow=[uint16]0;CreateFlags=[uint32]0x08000000}
    $created=Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{CommandLine=((Quote-InstallArgument $wscript) + ' ' + (Quote-InstallArgument $vbsPath));CurrentDirectory=$instanceRoot;ProcessStartupInformation=$startupInfo}
    if ($created.ReturnValue -ne 0) { throw 'Hidden current-user runtime launch failed' }
    $mechanism='current-user-startup-entry'
}
$record=@{schemaVersion=1;installedAtUtc=[DateTime]::UtcNow.ToString('o');instanceId=$marker.instanceId;mechanism=$mechanism;taskName=$taskName;user=$user;launcher=$launcher;launcherSha256=(Hash $launcher);runtimeScript=$runtimeScript;runtimeScriptSha256=(Hash $runtimeScript);planPath=$planPath;planSha256=(Hash $planPath);originalAppOperated=$false;privateValuesIncluded=$false;databaseInitialized=$false;clientReinstalled=$false}
Save-InstallJson (Join-Path $instanceRoot 'run\autostart-installation.json') $record
$record | ConvertTo-Json -Depth 8
