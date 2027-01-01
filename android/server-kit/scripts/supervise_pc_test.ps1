param(
    [Parameter(Mandatory = $true)][string]$Instance,
    [switch]$Once
)
$ErrorActionPreference = 'Stop'
$instanceRoot = (Resolve-Path -LiteralPath $Instance).Path.TrimEnd('\', '/')
$planPath = Join-Path $instanceRoot 'run\autostart-plan.json'
$plan = Get-Content -LiteralPath $planPath -Raw -Encoding UTF8 | ConvertFrom-Json
$utf8 = [Text.UTF8Encoding]::new($false)
$phase = 'plan-validation'
$mutex = $null
$mutexOwned = $false
$logPath = $null
$lastFailure = $null
$lastUsbState = $null
$lastUsbCheck = [DateTime]::MinValue
$lastUsbReconnect = [DateTime]::MinValue
$lastSdkObserverSelection = $null
$httpClient = $null

function Save-RuntimeJson([string]$Path, $Value) {
    $temporary = $Path + '.tmp-' + [Guid]::NewGuid().ToString('N')
    [IO.File]::WriteAllText($temporary, (($Value | ConvertTo-Json -Depth 16) + [Environment]::NewLine), $utf8)
    Move-Item -LiteralPath $temporary -Destination $Path -Force
}
function Event([string]$Name, $Fields) {
    $record = @{schemaVersion=1;atUtc=[DateTime]::UtcNow.ToString('o');event=$Name;instanceId=$plan.instanceId}
    if ($Fields) { foreach ($key in $Fields.Keys) { $record[$key]=$Fields[$key] } }
    if ($logPath) { [IO.File]::AppendAllText($logPath, (($record | ConvertTo-Json -Depth 8 -Compress) + [Environment]::NewLine), $utf8) }
}
function Owned-File([string]$Path, [switch]$Directory) {
    $item=Get-Item -LiteralPath $Path -Force
    if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or $item.PSIsContainer -ne [bool]$Directory) { throw 'isolated-path-type-rejected' }
    if (-not [IO.Path]::GetFullPath($item.FullName).StartsWith($instanceRoot + '\',[StringComparison]::OrdinalIgnoreCase)) { throw 'isolated-path-root-rejected' }
    $parent=[IO.Path]::GetDirectoryName($item.FullName)
    while ($parent -and $parent.StartsWith($instanceRoot,[StringComparison]::OrdinalIgnoreCase)) {
        $ancestor=Get-Item -LiteralPath $parent -Force
        if (-not $ancestor.PSIsContainer -or ($ancestor.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'isolated-path-ancestor-rejected' }
        if ($parent.Equals($instanceRoot,[StringComparison]::OrdinalIgnoreCase)) { break }
        $parent=[IO.Path]::GetDirectoryName($parent)
    }
}
function Quote-Argument([string]$Value) { return '"' + ($Value -replace '(\\*)"','$1$1\"' -replace '(\\+)$','$1$1') + '"' }
function Windows-Arguments([string]$CommandLine) {
    if (-not ('SeraphAutostart.WindowsArgv' -as [type])) {
        Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
namespace SeraphAutostart {
    public static class WindowsArgv {
        [DllImport("shell32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
        private static extern IntPtr CommandLineToArgvW(string commandLine, out int count);
        [DllImport("kernel32.dll")]
        private static extern IntPtr LocalFree(IntPtr memory);
        public static string[] Parse(string commandLine) {
            if (String.IsNullOrWhiteSpace(commandLine)) throw new ArgumentException("process-command-line-missing");
            int count;
            IntPtr memory = CommandLineToArgvW(commandLine, out count);
            if (memory == IntPtr.Zero) throw new InvalidOperationException("process-command-line-parse-failed");
            try {
                if (count < 1 || count > 64) throw new InvalidOperationException("process-argument-count-rejected");
                var arguments = new string[count];
                for (int index = 0; index < count; index++)
                    arguments[index] = Marshal.PtrToStringUni(Marshal.ReadIntPtr(memory, index * IntPtr.Size));
                return arguments;
            } finally { LocalFree(memory); }
        }
    }
}
'@
    }
    return [SeraphAutostart.WindowsArgv]::Parse($CommandLine)
}
function Argument-Matches([string]$Actual, [string]$Expected) {
    if ($Expected -match '^(?:[a-zA-Z]:[\\/]|\\\\)') {
        if ($Actual -notmatch '^(?:[a-zA-Z]:[\\/]|\\\\)') { return $false }
        return [IO.Path]::GetFullPath($Actual).Equals([IO.Path]::GetFullPath($Expected),[StringComparison]::OrdinalIgnoreCase)
    }
    return $Actual.Equals($Expected,[StringComparison]::Ordinal)
}
function Command-Line-Matches($Live, [string]$Executable, [string[]]$Arguments) {
    if (-not $Live -or -not ([string]$Live.ExecutablePath).Equals($Executable,[StringComparison]::OrdinalIgnoreCase)) { return $false }
    $actual=@(Windows-Arguments ([string]$Live.CommandLine))
    if ($actual.Count -ne $Arguments.Count + 1 -or -not (Argument-Matches $actual[0] $Executable)) { return $false }
    for ($index=0; $index -lt $Arguments.Count; $index++) {
        if (-not (Argument-Matches $actual[$index+1] $Arguments[$index])) { return $false }
    }
    return $true
}
function Require-Listener([int]$Port, [string]$Executable, [string[]]$Arguments, [int]$ExpectedPid=0, [int]$WaitSeconds=0) {
    $deadline=[DateTime]::UtcNow.AddSeconds($WaitSeconds)
    do {
        $listeners=@(Get-NetTCPConnection -State Listen -LocalPort $Port -ErrorAction SilentlyContinue)
        if ($listeners.Count) {
            if ($listeners.Count -ne 1 -or $listeners[0].LocalAddress -ne '127.0.0.1' -or ($ExpectedPid -and $listeners[0].OwningProcess -ne $ExpectedPid)) { throw 'isolated-listener-owner-rejected' }
            $live=Get-CimInstance Win32_Process -Filter "ProcessId=$($listeners[0].OwningProcess)"
            if (-not (Command-Line-Matches $live $Executable $Arguments)) { throw 'isolated-process-arguments-rejected' }
            return $live
        }
        if (-not $WaitSeconds) { return $null }
        if ($ExpectedPid -and -not (Get-Process -Id $ExpectedPid -ErrorAction SilentlyContinue)) { throw 'isolated-process-start-failed' }
        Start-Sleep -Milliseconds 250
    } while ([DateTime]::UtcNow -lt $deadline)
    throw 'isolated-listener-timeout'
}
function Start-ServiceProcess([string]$Executable, [string[]]$Arguments, [string]$Directory, [string]$Role, [switch]$Wait) {
    $stamp=[DateTime]::UtcNow.ToString('yyyyMMddTHHmmssfffffffZ')
    $prefix=Join-Path $serviceLogRoot ($Role + '-' + $stamp)
    $saved=@{}
    $names=@([Environment]::GetEnvironmentVariables('Process').Keys | Where-Object { ([string]$_).StartsWith('LILYPAD_',[StringComparison]::OrdinalIgnoreCase) }) + @('GOMEMLIMIT')
    foreach ($name in $names) { $saved[$name]=[Environment]::GetEnvironmentVariable($name,'Process'); [Environment]::SetEnvironmentVariable($name,$null,'Process') }
    try {
        [Environment]::SetEnvironmentVariable('GOMEMLIMIT','768MiB','Process')
        if ($Role -eq 'game') { [Environment]::SetEnvironmentVariable('LILYPAD_ACCESS_LOG','1','Process') }
        $line=($Arguments | ForEach-Object { Quote-Argument $_ }) -join ' '
        $process=Start-Process -FilePath $Executable -ArgumentList $line -WorkingDirectory $Directory -WindowStyle Hidden -PassThru -RedirectStandardOutput ($prefix + '.stdout.log') -RedirectStandardError ($prefix + '.stderr.log')
        # Windows PowerShell 5.1 must retain the process handle before waiting;
        # otherwise a successful short-lived pg_ctl can expose a null ExitCode.
        $null=$process.Handle
        if ($Wait) {
            if (-not $process.WaitForExit(45000)) { throw 'isolated-launcher-timeout' }
            $process.Refresh()
            if ($process.ExitCode -ne 0) { throw 'isolated-launcher-failed' }
        }
        return @{process=$process;stdoutLog=($prefix + '.stdout.log');stderrLog=($prefix + '.stderr.log')}
    } finally { foreach ($name in $saved.Keys) { [Environment]::SetEnvironmentVariable($name,$saved[$name],'Process') } }
}
function Process-Record($Live, [string]$Executable, [string]$Argument, $Started, $Previous) {
    $record=@{pid=[int]$Live.ProcessId;executable=$Executable;argument=$Argument;createdAtUtc=$Live.CreationDate.ToUniversalTime().ToString('o')}
    if ($Started) { $record.stdoutLog=$Started.stdoutLog; $record.stderrLog=$Started.stderrLog }
    elseif ($Previous -and $Previous.pid -eq $Live.ProcessId) {
        if ($Previous.createdAtUtc -and ([DateTimeOffset]$Previous.createdAtUtc).UtcTicks -ne ([DateTimeOffset]$record.createdAtUtc).UtcTicks) { throw 'recorded-process-start-time-rejected' }
        foreach ($name in @('stdoutLog','stderrLog')) { if ($Previous.$name) { $record[$name]=$Previous.$name } }
    }
    return $record
}
function Read-Health([string]$Url) {
    $response=$httpClient.GetAsync($Url).GetAwaiter().GetResult()
    try {
        if (-not $response.IsSuccessStatusCode) { throw 'isolated-health-status-rejected' }
        return $response.Content.ReadAsStringAsync().GetAwaiter().GetResult()
    } finally { $response.Dispose() }
}
function Adb-Command([string[]]$Arguments) {
    $info=[Diagnostics.ProcessStartInfo]::new()
    $info.FileName=$plan.adbExecutable
    $info.Arguments=(@('-s',$plan.deviceSerial) + $Arguments | ForEach-Object { Quote-Argument $_ }) -join ' '
    $info.UseShellExecute=$false; $info.CreateNoWindow=$true
    $info.RedirectStandardOutput=$true; $info.RedirectStandardError=$true
    $process=[Diagnostics.Process]::new(); $process.StartInfo=$info
    try {
        if (-not $process.Start()) { throw 'adb-launch-failed' }
        $stdout=$process.StandardOutput.ReadToEndAsync(); $stderr=$process.StandardError.ReadToEndAsync()
        if (-not $process.WaitForExit(15000)) { $process.Kill(); return @{ok=$false;output='';errorKind='timeout'} }
        $result=$stdout.GetAwaiter().GetResult(); $errorText=$stderr.GetAwaiter().GetResult()
        if ($result.Length -gt 65536) { throw 'adb-output-bound-rejected' }
        $errorKind='command-failed'
        if ($errorText -match '\bdevice offline\b') { $errorKind='offline' }
        elseif ($errorText -match '\bdevice.*not found\b|\bno devices/emulators found\b') { $errorKind='absent' }
        elseif ($errorText -match '\bunauthorized\b') { $errorKind='authorization-required' }
        return @{ok=($process.ExitCode -eq 0);output=$result.Trim();errorKind=$errorKind}
    } finally { $process.Dispose() }
}
function Desired-GameReverse {
    $overridePath=Join-Path $instanceRoot 'run\observer-override.json'
    if (-not (Test-Path -LiteralPath $overridePath)) { return 18443 }
    Owned-File $overridePath
    $override=Get-Content -LiteralPath $overridePath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($override.instanceId -ne $plan.instanceId -or $override.port -ne 18444) { throw 'observer-override-rejected' }
    $listeners=@(Get-NetTCPConnection -State Listen -LocalPort 18444 -ErrorAction SilentlyContinue)
    if (-not $listeners.Count) { return 18443 }
    if ($listeners.Count -ne 1 -or $listeners[0].LocalAddress -ne '127.0.0.1' -or $listeners[0].OwningProcess -ne $override.pid) { throw 'observer-listener-owner-rejected' }
    $live=Get-CimInstance Win32_Process -Filter "ProcessId=$($override.pid)"
    if (-not (Command-Line-Matches $live $override.executable @('-B',$override.script)) -or ([DateTimeOffset]$live.CreationDate).UtcTicks -ne ([DateTimeOffset]$override.createdAtUtc).UtcTicks -or (Get-FileHash -LiteralPath $override.script -Algorithm SHA256).Hash.ToLowerInvariant() -ne $override.scriptSha256) { throw 'observer-process-identity-rejected' }
    return 18444
}
function Observer-FileHash([string]$Path) {
    if ($Path -notmatch '^[a-zA-Z]:[\\/]' -or $Path.Length -gt 2048 -or $Path -match '[\x00-\x1f]') { throw 'sdk-observer-file-invalid' }
    $item=Get-Item -LiteralPath $Path -Force
    if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'sdk-observer-file-invalid' }
    $parent=[IO.Path]::GetDirectoryName($item.FullName)
    while ($parent) {
        $ancestor=Get-Item -LiteralPath $parent -Force
        if (-not $ancestor.PSIsContainer -or ($ancestor.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'sdk-observer-file-invalid' }
        $parent=[IO.Path]::GetDirectoryName($parent)
    }
    return (Get-FileHash -LiteralPath $item.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
}
function Desired-SdkReverse {
    $selection=@{state='direct';target=18767;errorCode=$null}
    $overridePath=Join-Path $instanceRoot 'run\sdk-observer-override.json'
    try {
        if (Test-Path -LiteralPath $overridePath) {
            Owned-File $overridePath
            if ((Get-Item -LiteralPath $overridePath).Length -gt 16384) { throw 'sdk-observer-record-rejected' }
            $override=Get-Content -LiteralPath $overridePath -Raw -Encoding UTF8 | ConvertFrom-Json
            if (-not ($override.schemaVersion -is [int] -or $override.schemaVersion -is [long]) -or $override.schemaVersion -ne 1 -or
                $override.kind -isnot [string] -or $override.kind -cne 'seraph-android-sdk-observer-override' -or
                $override.instanceId -isnot [string] -or $override.instanceId -cne $plan.instanceId -or
                -not ($override.port -is [int] -or $override.port -is [long]) -or $override.port -ne 18768 -or
                -not ($override.pid -is [int] -or $override.pid -is [long]) -or $override.pid -le 0 -or $override.pid -gt [int]::MaxValue -or
                $override.executable -isnot [string] -or [IO.Path]::GetFileName($override.executable) -ine 'python.exe' -or
                $override.script -isnot [string] -or [IO.Path]::GetExtension($override.script) -ine '.py' -or
                $override.executableSha256 -isnot [string] -or $override.executableSha256 -cnotmatch '^[a-f0-9]{64}$' -or
                $override.scriptSha256 -isnot [string] -or $override.scriptSha256 -cnotmatch '^[a-f0-9]{64}$' -or
                $override.createdAtUtc -isnot [string]) { throw 'sdk-observer-record-rejected' }
            $created=[DateTimeOffset]::MinValue
            if (-not [DateTimeOffset]::TryParse($override.createdAtUtc,[ref]$created)) { throw 'sdk-observer-record-rejected' }
            if ((Observer-FileHash $override.executable) -cne $override.executableSha256 -or
                (Observer-FileHash $override.script) -cne $override.scriptSha256) { throw 'sdk-observer-file-fingerprint-rejected' }
            $listeners=@(Get-NetTCPConnection -State Listen -LocalPort 18768 -ErrorAction SilentlyContinue)
            if (-not $listeners.Count) { throw 'sdk-observer-listener-unavailable' }
            if ($listeners.Count -ne 1 -or $listeners[0].LocalAddress -ne '127.0.0.1' -or
                $listeners[0].OwningProcess -ne $override.pid) { throw 'sdk-observer-listener-owner-rejected' }
            $live=Get-CimInstance Win32_Process -Filter "ProcessId=$($override.pid)"
            if (-not $live -or $live.ProcessId -ne $override.pid -or
                -not (Command-Line-Matches $live $override.executable @('-B',$override.script)) -or
                ([DateTimeOffset]$live.CreationDate).UtcTicks -ne $created.UtcTicks) { throw 'sdk-observer-process-identity-rejected' }
            $selection=@{state='observer';target=18768;errorCode=$null}
        }
    } catch {
        # A diagnostic process is optional. Restore the normal SDK target on any
        # failed identity check, without stopping or trusting that process.
        $errorCode='sdk-observer-validation-failed'
        if ($_.Exception.Message -in @('sdk-observer-record-rejected','sdk-observer-file-invalid',
            'sdk-observer-file-fingerprint-rejected','sdk-observer-listener-unavailable',
            'sdk-observer-listener-owner-rejected','sdk-observer-process-identity-rejected')) { $errorCode=$_.Exception.Message }
        $selection=@{state='fallback';target=18767;errorCode=$errorCode}
    }
    if (-not $lastSdkObserverSelection -or $lastSdkObserverSelection.state -ne $selection.state -or
        $lastSdkObserverSelection.errorCode -ne $selection.errorCode) {
        Event 'sdk-observer-selection' @{state=$selection.state;sdkTarget=$selection.target;errorCode=$selection.errorCode;foreignProcessesStopped=$false}
    }
    $script:lastSdkObserverSelection=$selection
    return $selection.target
}
function Ensure-UsbReverse {
    if ([DateTime]::UtcNow.Subtract($lastUsbCheck).TotalSeconds -lt 5) { return $null }
    $script:lastUsbCheck=[DateTime]::UtcNow
    $state=Adb-Command @('get-state')
    if (-not $state.ok -or $state.output -ne 'device') {
        if ($lastUsbState -ne 'disconnected') { Event 'usb-disconnected' @{errorKind=$state.errorKind;originalAppOperated=$false} }
        $script:lastUsbState='disconnected'
        if ($state.errorKind -eq 'offline' -and [DateTime]::UtcNow.Subtract($lastUsbReconnect).TotalSeconds -ge 30) {
            $script:lastUsbReconnect=[DateTime]::UtcNow
            $null=Adb-Command @('reconnect')
        }
        return @{deviceConnected=$false;reverseReady=$false;state=$state.errorKind}
    }
    $read=Adb-Command @('reverse','--list')
    if (-not $read.ok) { $script:lastUsbState='disconnected'; return @{deviceConnected=$false;reverseReady=$false;state=$read.errorKind} }
    $mappings=@{}
    foreach ($line in ($read.output -split '\r?\n')) {
        if (-not $line) { continue }
        if ($line -notmatch '^\S+ tcp:([0-9]+) tcp:([0-9]+)$') { throw 'usb-mapping-format-rejected' }
        $port=[int]$Matches[1]; if ($mappings.ContainsKey($port)) { throw 'usb-mapping-duplicate-rejected' }; $mappings[$port]=[int]$Matches[2]
    }
    $target=Desired-GameReverse
    $sdkTarget=Desired-SdkReverse
    $expected=@{18443=$target;18767=$sdkTarget}
    $changes=@{}
    foreach ($port in $expected.Keys) {
        $permitted=if ($port -eq 18443) { @(18443,18444) } else { @(18767,18768) }
        if ($mappings.ContainsKey($port) -and $mappings[$port] -notin $permitted) { throw 'usb-foreign-mapping-preserved' }
        if (-not $mappings.ContainsKey($port) -or $mappings[$port] -ne $expected[$port]) { $changes[$port]=$expected[$port] }
    }
    if ($changes.Count -or $lastUsbState -ne 'ready') {
        $uids=Adb-Command @('shell','pm','list','packages','-U','com.heavenburnsred')
        $lines=$uids.output -split '\r?\n'
        if (-not $uids.ok) { $script:lastUsbState='disconnected'; return @{deviceConnected=$false;reverseReady=$false;state=$uids.errorKind} }
        if ($lines -notcontains 'package:com.heavenburnsred.seraph uid:10572' -or $lines -notcontains 'package:com.heavenburnsred uid:10494') { throw 'usb-package-identity-rejected' }
        foreach ($port in $changes.Keys) {
            $restored=Adb-Command @('reverse',('tcp:' + $port),('tcp:' + $changes[$port]))
            if (-not $restored.ok) { $script:lastUsbState='disconnected'; return @{deviceConnected=$false;reverseReady=$false;state=$restored.errorKind} }
        }
        Event 'usb-ready' @{gameTarget=$target;sdkTarget=$sdkTarget;changedPorts=@($changes.Keys);originalAppOperated=$false}
    }
    $script:lastUsbState='ready'
    return @{deviceConnected=$true;reverseReady=$true;gameTarget=$target;sdkTarget=$sdkTarget;sdkObserver=$lastSdkObserverSelection}
}

try {
    Owned-File $planPath
    $markerPath=Join-Path $instanceRoot 'instance.json'; Owned-File $markerPath
    $marker=Get-Content -LiteralPath $markerPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($plan.schemaVersion -ne 1 -or $plan.kind -ne 'seraph-android-isolated-autostart' -or $plan.instanceRoot -ne $instanceRoot -or $plan.instanceId -ne $marker.instanceId -or $marker.kind -ne 'seraph-android-test' -or $marker.target -ne 'windows-amd64' -or $marker.containsImportedAccounts -ne $false -or -not $marker.postgresPrepared -or -not $marker.readyForStart -or $plan.package -ne 'com.heavenburnsred.seraph' -or $plan.deviceSerial -notmatch '^[a-zA-Z0-9_-]{1,64}$') { throw 'autostart-isolation-plan-rejected' }
    if ($marker.ports.postgres -ne 15432 -or $marker.ports.game -ne 18443 -or $marker.ports.admin -ne 18767) { throw 'autostart-port-plan-rejected' }
    $mutex=[Threading.Mutex]::new($false,('Local\SeraphAndroidIsolated-' + $marker.instanceId))
    try { $mutexOwned=$mutex.WaitOne(0) } catch [Threading.AbandonedMutexException] { $mutexOwned=$true }
    if (-not $mutexOwned) { Write-Output 'Isolated runtime supervisor already active'; exit 0 }
    $serviceLogRoot=Join-Path $instanceRoot 'log\autostart'
    [IO.Directory]::CreateDirectory($serviceLogRoot) | Out-Null
    $logPath=Join-Path $serviceLogRoot ('supervisor-' + [DateTime]::UtcNow.ToString('yyyyMMddTHHmmssfffffffZ') + '.jsonl')
    $self=Get-CimInstance Win32_Process -Filter "ProcessId=$PID"
    Save-RuntimeJson (Join-Path $instanceRoot 'run\autostart-supervisor.json') @{schemaVersion=1;instanceId=$marker.instanceId;pid=$PID;createdAtUtc=$self.CreationDate.ToUniversalTime().ToString('o');executable=$self.ExecutablePath;script=$PSCommandPath;planPath=$planPath;logPath=$logPath;autoStartInstalled=$true}
    Event 'supervisor-started' @{pid=$PID;existingClusterRequired=$true;accountOrOfficialFilesModified=$false}
    Add-Type -AssemblyName System.Net.Http
    $handler=[Net.Http.HttpClientHandler]::new(); $handler.UseProxy=$false
    $httpClient=[Net.Http.HttpClient]::new($handler); $httpClient.Timeout=[TimeSpan]::FromSeconds(5)
    $dataRoot=Join-Path $instanceRoot 'pgdata'; Owned-File $dataRoot -Directory
    $pgVersionPath=Join-Path $dataRoot 'PG_VERSION'; Owned-File $pgVersionPath
    if ([IO.File]::ReadAllText($pgVersionPath).Trim() -ne '16') { throw 'prepared-postgres-16-required' }
    $configPath=Join-Path $instanceRoot 'private\config.android-signed-preview.yaml'
    $baseConfig=Join-Path $instanceRoot 'lilypad\config.android-test.yaml'
    $sdkConfig=Join-Path $instanceRoot 'private\sdk-gateway.json'
    $registryPath=Join-Path $instanceRoot 'state\sdk-gateway\registry.json'; Owned-File $registryPath
    $pgExecutable=Join-Path $plan.postgresBin 'postgres.exe'
    $gameArgs=@('-config',$configPath)
    $sdkArgs=@('-config',$baseConfig,'-listen','127.0.0.1:18767','-enable-android-sdk','-sdk-config',$sdkConfig)
    $statePath=Join-Path $instanceRoot 'run\pc-processes.json'
    $usb=@{deviceConnected=$false;reverseReady=$false}
    do {
        try {
            $disabledPath=Join-Path $instanceRoot 'run\autostart-disabled.json'
            if (Test-Path -LiteralPath $disabledPath) {
                Owned-File $disabledPath
                $disabled=Get-Content -LiteralPath $disabledPath -Raw -Encoding UTF8 | ConvertFrom-Json
                if ($disabled.instanceId -ne $plan.instanceId -or $disabled.disabled -ne $true) { throw 'autostart-disable-record-rejected' }
                Event 'supervisor-disabled' @{servicesStopped=$false;originalAppOperated=$false}
                Save-RuntimeJson (Join-Path $instanceRoot 'run\autostart-health.json') @{schemaVersion=1;atUtc=[DateTime]::UtcNow.ToString('o');ok=$false;disabled=$true;instanceId=$plan.instanceId;supervisorPid=$PID;servicesStopped=$false}
                break
            }
            $phase='protected-fingerprints'
            foreach ($file in $plan.protectedFiles) {
                $path=Join-Path $instanceRoot $file.relativePath; Owned-File $path
                if ((Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant() -ne $file.sha256) { throw 'protected-config-fingerprint-rejected' }
            }
            foreach ($artifact in $plan.artifacts) {
                if ((Get-FileHash -LiteralPath $artifact.path -Algorithm SHA256).Hash.ToLowerInvariant() -ne $artifact.sha256) { throw 'runtime-artifact-fingerprint-rejected' }
            }
            $state=Get-Content -LiteralPath $statePath -Raw -Encoding UTF8 | ConvertFrom-Json
            if ($state.instanceId -ne $plan.instanceId -or $state.accountsImported -ne $false) { throw 'runtime-record-isolation-rejected' }
            $phase='postgres'
            $pg=Require-Listener 15432 $pgExecutable @('-D',$dataRoot)
            $started=$null
            if (-not $pg) {
                $started=Start-ServiceProcess (Join-Path $plan.postgresBin 'pg_ctl.exe') @('-D',$dataRoot,'-l',(Join-Path $serviceLogRoot 'postgresql.log'),'-w','-t','30','start') $instanceRoot 'pg-start' -Wait
                $pgPid=[int]((Get-Content -LiteralPath (Join-Path $dataRoot 'postmaster.pid') -TotalCount 1).Trim())
                $pg=Require-Listener 15432 $pgExecutable @('-D',$dataRoot) $pgPid 35
                Event 'service-started' @{role='postgres';pid=$pgPid;existingClusterReused=$true;databaseInitialized=$false}
            }
            $pgRecord=Process-Record $pg $pgExecutable $dataRoot $started $state.processes.postgres
            $phase='game'
            $game=Require-Listener 18443 $plan.gameExecutable $gameArgs
            $started=$null
            if (-not $game) {
                $started=Start-ServiceProcess $plan.gameExecutable $gameArgs (Join-Path $instanceRoot 'lilypad') 'game'
                $game=Require-Listener 18443 $plan.gameExecutable $gameArgs $started.process.Id 35
                Event 'service-started' @{role='game';pid=$game.ProcessId;realRsaPreserved=$true}
            }
            $gameRecord=Process-Record $game $plan.gameExecutable $configPath $started $state.processes.game
            $gameRecord.accessLogEnabled=$true; $gameRecord.sha256=$plan.gameSha256
            $phase='sdk-gateway'
            $gateway=Require-Listener 18767 $plan.gatewayExecutable $sdkArgs
            $started=$null
            if (-not $gateway) {
                $started=Start-ServiceProcess $plan.gatewayExecutable $sdkArgs (Join-Path $instanceRoot 'lilypad') 'sdk-gateway'
                $gateway=Require-Listener 18767 $plan.gatewayExecutable $sdkArgs $started.process.Id 35
                Event 'service-started' @{role='sdk-gateway';pid=$gateway.ProcessId;realRsaAndHmacPreserved=$true}
            }
            $gatewayRecord=Process-Record $gateway $plan.gatewayExecutable $baseConfig $started $state.processes.admin
            $gatewayRecord.sdkEnabled=$true; $gatewayRecord.sdkConfigArgument=$sdkConfig; $gatewayRecord.sha256=$plan.gatewaySha256
            $state.processes.postgres=[pscustomobject]$pgRecord; $state.processes.game=[pscustomobject]$gameRecord; $state.processes.admin=[pscustomobject]$gatewayRecord
            $state | Add-Member -NotePropertyName supervisorPid -NotePropertyValue $PID -Force
            $state | Add-Member -NotePropertyName autoStartManaged -NotePropertyValue $true -Force
            Save-RuntimeJson $statePath $state
            $phase='health'
            if ((Read-Health 'http://127.0.0.1:18443/readyz').Trim() -ne 'ok') { throw 'game-readiness-rejected' }
            $health=Read-Health 'http://127.0.0.1:18767/api/health' | ConvertFrom-Json
            if ($health.ok -ne $true -or $health.schemaVersion -ne 1 -or $health.lilypadReady -ne $true) { throw 'gateway-readiness-rejected' }
            $phase='usb-reverse'
            $updatedUsb=Ensure-UsbReverse
            if ($updatedUsb) { $usb=$updatedUsb }
            Save-RuntimeJson (Join-Path $instanceRoot 'run\autostart-health.json') @{schemaVersion=1;atUtc=[DateTime]::UtcNow.ToString('o');ok=$true;instanceId=$plan.instanceId;supervisorPid=$PID;processes=@{postgres=$pgRecord;game=$gameRecord;admin=$gatewayRecord};usb=$usb;existingClusterReused=$true;officialAppOperated=$false;accountDataImported=$false}
            if ($lastFailure -ne 'ready') { Event 'runtime-ready' @{postgresPid=$pgRecord.pid;gamePid=$gameRecord.pid;gatewayPid=$gatewayRecord.pid}; $lastFailure='ready' }
            if ($Once) { Write-Output 'Isolated runtime ready'; break }
        } catch {
            # Emit only our fixed error identifiers, never exception text that
            # might contain configuration values or HTTP response data.
            $errorCode='runtime-operation-failed'
            if ($_.Exception.Message -match '^[a-z][a-z0-9]*(?:-[a-z0-9]+)+$') { $errorCode=$_.Exception.Message }
            $failure=$phase + ':' + $errorCode + ':' + $_.Exception.GetType().Name
            if ($failure -ne $lastFailure) { Event 'runtime-check-failed' @{phase=$phase;errorCode=$errorCode;errorType=$_.Exception.GetType().Name;foreignProcessesStopped=$false}; $lastFailure=$failure }
            Save-RuntimeJson (Join-Path $instanceRoot 'run\autostart-health.json') @{schemaVersion=1;atUtc=[DateTime]::UtcNow.ToString('o');ok=$false;instanceId=$plan.instanceId;phase=$phase;errorCode=$errorCode;errorType=$_.Exception.GetType().Name;supervisorPid=$PID;foreignProcessesStopped=$false}
            if ($Once) { throw }
        }
        if ($lastFailure -eq 'ready') { Start-Sleep -Seconds 5 } else { Start-Sleep -Seconds 30 }
    } while (-not $Once)
} finally {
    if ($httpClient) { $httpClient.Dispose() }
    if ($mutexOwned) { $mutex.ReleaseMutex() }
    if ($mutex) { $mutex.Dispose() }
}
