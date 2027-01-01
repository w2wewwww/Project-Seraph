param([string]$Output)
$ErrorActionPreference='Stop'
$source=Join-Path $PSScriptRoot '..\scripts\supervise_pc_test.ps1'
$tokens=$null; $errors=$null
$ast=[Management.Automation.Language.Parser]::ParseFile((Resolve-Path -LiteralPath $source).Path,[ref]$tokens,[ref]$errors)
if ($errors.Count) { throw 'autostart-test-source-syntax-rejected' }
foreach ($definition in $ast.FindAll({param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst]},$false)) {
    if ($definition.Name -in @('Quote-Argument','Windows-Arguments','Argument-Matches','Command-Line-Matches',
        'Owned-File','Observer-FileHash','Desired-SdkReverse','Ensure-UsbReverse')) {
        . ([scriptblock]::Create($definition.Extent.Text))
    }
}
$checks=0
function Check([bool]$Passed,[string]$Name) {
    if (-not $Passed) { throw ('autostart-boundary-failed-' + $Name) }
    $script:checks++
}
$exe='C:\PostgreSQL Tools\bin\postgres.exe'
$data='E:\Seraph Cache\test\pgdata'
$expected=@('-D',$data)
$slash=[pscustomobject]@{ExecutablePath=$exe;CommandLine=('"' + $exe.Replace('\','/') + '" -D "' + $data.Replace('\','/') + '"')}
Check (Command-Line-Matches $slash $exe $expected) 'windows-slash-equivalence'
foreach ($example in @(
    @{name='extra-cluster-option';line=('"' + $exe + '" -D "' + $data + '" -D "E:\Production\pgdata"')},
    @{name='neighbor-directory';line=('"' + $exe + '" -D "' + $data + '-other"')},
    @{name='unknown-option';line=('"' + $exe + '" -D "' + $data + '" -p 5432')},
    @{name='wrong-option-case';line=('"' + $exe + '" -d "' + $data + '"')},
    @{name='wrong-argv-zero';line=('"C:\Other\postgres.exe" -D "' + $data + '"')}
)) {
    $live=[pscustomobject]@{ExecutablePath=$exe;CommandLine=$example.line}
    Check (-not (Command-Line-Matches $live $exe $expected)) $example.name
}
$wrongExecutable=[pscustomobject]@{ExecutablePath='C:\Other\postgres.exe';CommandLine=$slash.CommandLine}
Check (-not (Command-Line-Matches $wrongExecutable $exe $expected)) 'wrong-executable'
$quoted=Quote-Argument 'E:\Seraph Cache\trailing\'
$parsed=@(Windows-Arguments ('"' + $exe + '" ' + $quoted))
Check ($parsed.Count -eq 2 -and $parsed[1] -ceq 'E:\Seraph Cache\trailing\') 'quoted-trailing-slash'

# These fixtures never invoke adb or access an app. They exercise connection
# loss, package identity and mapping ownership before any mutation is allowed.
function Event([string]$Name,$Fields) { $script:events+=@($Name); $script:eventRecords+=@(@{event=$Name;fields=$Fields}) }
function Desired-GameReverse { return 18443 }
function Get-NetTCPConnection([string]$State,[int]$LocalPort,$ErrorAction) {
    if ($State -ne 'Listen' -or $LocalPort -ne 18768) { throw 'unexpected-fixture-listener-query' }
    $script:listenerQueries++
    return $script:observerListeners
}
function Get-CimInstance([string]$ClassName,[string]$Filter) {
    if ($ClassName -ne 'Win32_Process' -or $Filter -ne 'ProcessId=12345') { throw 'unexpected-fixture-process-query' }
    $script:processQueries++
    return $script:observerLive
}
function Adb-Command([string[]]$Arguments) {
    $script:calls+=@($Arguments -join ' ')
    if (-not $script:responses.Count) { throw 'unexpected-adb-call' }
    $next=$script:responses[0]
    if (($Arguments -join ' ') -cne $next.command) { throw 'unexpected-adb-command' }
    $script:responses=@($script:responses | Select-Object -Skip 1)
    return $next.result
}
function Fixture($Responses) {
    $script:responses=@($Responses); $script:calls=@(); $script:events=@(); $script:eventRecords=@()
    $script:lastUsbCheck=[DateTime]::MinValue; $script:lastUsbReconnect=[DateTime]::MinValue; $script:lastUsbState=$null
    $script:lastSdkObserverSelection=$null
}
function Reply([string]$Command,[bool]$Ok,[string]$Text='', [string]$ErrorKind='command-failed') {
    return @{command=$Command;result=@{ok=$Ok;output=$Text;errorKind=$ErrorKind}}
}
$instanceRoot=Join-Path ([IO.Path]::GetTempPath()) ('seraph-autostart-fixture-' + [Guid]::NewGuid().ToString('N'))
$null=[IO.Directory]::CreateDirectory((Join-Path $instanceRoot 'run'))
$plan=@{instanceId='0123456789abcdef0123456789abcdef'}
$observerExe=Join-Path $instanceRoot 'python.exe'
$observerScript=Join-Path $instanceRoot 'observer.py'
$overridePath=Join-Path $instanceRoot 'run\sdk-observer-override.json'
$fixtureEncoding=[Text.UTF8Encoding]::new($false)
[IO.File]::WriteAllText($observerExe,'synthetic executable bytes; never executed',$fixtureEncoding)
[IO.File]::WriteAllText($observerScript,'# synthetic observer; never executed',$fixtureEncoding)
$observerCreated='2026-12-01T01:02:03.0000000Z'
$observerRecord=@{schemaVersion=1;kind='seraph-android-sdk-observer-override';instanceId=$plan.instanceId;
    port=18768;pid=12345;createdAtUtc=$observerCreated;executable=$observerExe;script=$observerScript;
    executableSha256=(Get-FileHash -LiteralPath $observerExe -Algorithm SHA256).Hash.ToLowerInvariant();
    scriptSha256=(Get-FileHash -LiteralPath $observerScript -Algorithm SHA256).Hash.ToLowerInvariant()}
function Write-ObserverRecord($Record) {
    [IO.File]::WriteAllText($overridePath,($Record | ConvertTo-Json -Depth 8),$fixtureEncoding)
}
function Reset-ObserverFixture {
    Fixture @()
    $script:listenerQueries=0; $script:processQueries=0
    $script:observerListeners=@([pscustomobject]@{LocalAddress='127.0.0.1';OwningProcess=12345})
    $script:observerLive=[pscustomobject]@{ProcessId=12345;ExecutablePath=$observerExe;
        CommandLine=((Quote-Argument $observerExe) + ' -B ' + (Quote-Argument $observerScript));
        CreationDate=[DateTimeOffset]::Parse($observerCreated).UtcDateTime}
    Write-ObserverRecord $observerRecord
}
try {
$readyMap="UsbFfs tcp:18443 tcp:18443`nUsbFfs tcp:18767 tcp:18767"
$uids="package:com.heavenburnsred.seraph uid:10572`npackage:com.heavenburnsred uid:10494"
$packageCommand='shell pm list packages -U com.heavenburnsred'
Fixture @((Reply 'get-state' $false '' 'offline'),(Reply 'reconnect' $true))
$usb=Ensure-UsbReverse
Check (-not $usb.reverseReady -and $usb.state -eq 'offline' -and $calls.Count -eq 2) 'offline-reconnect'
$script:lastUsbCheck=[DateTime]::MinValue
$script:responses=@((Reply 'get-state' $false '' 'offline'))
$null=Ensure-UsbReverse
Check (@($calls | Where-Object {$_ -eq 'reconnect'}).Count -eq 1) 'reconnect-rate-bound'
foreach ($state in @('absent','authorization-required')) {
    Fixture @((Reply 'get-state' $false '' $state))
    $usb=Ensure-UsbReverse
    Check (-not $usb.reverseReady -and $calls.Count -eq 1) ('no-reconnect-' + $state)
}
Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $false '' 'offline'))
$usb=Ensure-UsbReverse
Check (-not $usb.reverseReady -and $calls.Count -eq 2) 'disconnect-before-mapping'
Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $true $readyMap),(Reply $packageCommand $false '' 'offline'))
$usb=Ensure-UsbReverse
Check (-not $usb.reverseReady -and $calls.Count -eq 3) 'disconnect-before-uid'
Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $true $readyMap),(Reply $packageCommand $true $uids))
$usb=Ensure-UsbReverse
Check ($usb.reverseReady -and $calls.Count -eq 3) 'verified-existing-mappings'
$missingSdk='UsbFfs tcp:18443 tcp:18443'
Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $true $missingSdk),(Reply $packageCommand $true $uids),(Reply 'reverse tcp:18767 tcp:18767' $true))
$usb=Ensure-UsbReverse
Check ($usb.reverseReady -and $calls.Count -eq 4) 'restore-only-missing-sdk-port'
Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $true $missingSdk),(Reply $packageCommand $true $uids),(Reply 'reverse tcp:18767 tcp:18767' $false '' 'offline'))
$usb=Ensure-UsbReverse
Check (-not $usb.reverseReady -and $calls.Count -eq 4) 'disconnect-during-restore'
Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $true "UsbFfs tcp:18443 tcp:18443`nUsbFfs tcp:18767 tcp:9999"))
$rejected=$false
try { $null=Ensure-UsbReverse } catch { $rejected=$_.Exception.Message -eq 'usb-foreign-mapping-preserved' }
Check ($rejected -and $calls.Count -eq 2) 'preserve-foreign-mapping'
Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $true $missingSdk),(Reply $packageCommand $true "package:com.heavenburnsred.seraph uid:99999`npackage:com.heavenburnsred uid:10494"))
$rejected=$false
try { $null=Ensure-UsbReverse } catch { $rejected=$_.Exception.Message -eq 'usb-package-identity-rejected' }
Check ($rejected -and $calls.Count -eq 3) 'reject-wrong-package-uid'
foreach ($badMap in @('invalid mapping',"UsbFfs tcp:18767 tcp:18767`nUsbFfs tcp:18767 tcp:18767")) {
    Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $true $badMap))
    $rejected=$false
    try { $null=Ensure-UsbReverse } catch { $rejected=$_.Exception.Message -in @('usb-mapping-format-rejected','usb-mapping-duplicate-rejected') }
    Check ($rejected -and $calls.Count -eq 2) 'reject-invalid-mapping'
}
# Execute the real SDK selector with synthetic files, process records and
# listeners. No process is launched and the mocked platform queries never read
# a live service. Only the two explicit USB targets may be restored.
Reset-ObserverFixture
Remove-Item -LiteralPath $overridePath
Check ((Desired-SdkReverse) -eq 18767 -and $lastSdkObserverSelection.state -eq 'direct' -and $listenerQueries -eq 0) 'sdk-default-direct'
Reset-ObserverFixture
Check ((Desired-SdkReverse) -eq 18768 -and $lastSdkObserverSelection.state -eq 'observer' -and $listenerQueries -eq 1 -and $processQueries -eq 1) 'sdk-valid-observer'
foreach ($invalid in @(
    @{name='schema-type';field='schemaVersion';value='1'},
    @{name='kind';field='kind';value='another-observer'},
    @{name='kind-type';field='kind';value=@('seraph-android-sdk-observer-override')},
    @{name='instance';field='instanceId';value='fedcba9876543210fedcba9876543210'},
    @{name='instance-type';field='instanceId';value=@($plan.instanceId)},
    @{name='port';field='port';value=18444},
    @{name='port-type';field='port';value='18768'},
    @{name='pid';field='pid';value=0},
    @{name='pid-type';field='pid';value='12345'},
    @{name='python-name';field='executable';value=(Join-Path $instanceRoot 'other.exe')},
    @{name='script-type';field='script';value=(Join-Path $instanceRoot 'observer.ps1')},
    @{name='missing-executable-sha';field='executableSha256';value=$null},
    @{name='invalid-script-sha';field='scriptSha256';value='bad'},
    @{name='created-time';field='createdAtUtc';value='invalid'}
)) {
    Reset-ObserverFixture
    $badRecord=$observerRecord.Clone(); $badRecord[$invalid.field]=$invalid.value; Write-ObserverRecord $badRecord
    Check ((Desired-SdkReverse) -eq 18767 -and $lastSdkObserverSelection.state -eq 'fallback' -and
        $lastSdkObserverSelection.errorCode -eq 'sdk-observer-record-rejected' -and $listenerQueries -eq 0) ('sdk-record-' + $invalid.name)
}
foreach ($field in @('executableSha256','scriptSha256')) {
    Reset-ObserverFixture
    $badRecord=$observerRecord.Clone(); $badRecord[$field]='0'*64; Write-ObserverRecord $badRecord
    Check ((Desired-SdkReverse) -eq 18767 -and $lastSdkObserverSelection.errorCode -eq 'sdk-observer-file-fingerprint-rejected') ('sdk-fingerprint-' + $field)
}
Reset-ObserverFixture
$badRecord=$observerRecord.Clone(); $badRecord.script='relative-observer.py'; Write-ObserverRecord $badRecord
Check ((Desired-SdkReverse) -eq 18767 -and $lastSdkObserverSelection.errorCode -eq 'sdk-observer-file-invalid') 'sdk-relative-script'
Reset-ObserverFixture
[IO.File]::WriteAllText($overridePath,'invalid JSON',$fixtureEncoding)
Check ((Desired-SdkReverse) -eq 18767 -and $lastSdkObserverSelection.state -eq 'fallback') 'sdk-malformed-json'
Reset-ObserverFixture
[IO.File]::WriteAllText($overridePath,('x'*16385),$fixtureEncoding)
Check ((Desired-SdkReverse) -eq 18767 -and $lastSdkObserverSelection.errorCode -eq 'sdk-observer-record-rejected') 'sdk-record-size-bound'
foreach ($invalid in @(
    @{name='absent';rows=@();code='sdk-observer-listener-unavailable'},
    @{name='wildcard';rows=@([pscustomobject]@{LocalAddress='0.0.0.0';OwningProcess=12345});code='sdk-observer-listener-owner-rejected'},
    @{name='ipv6';rows=@([pscustomobject]@{LocalAddress='::1';OwningProcess=12345});code='sdk-observer-listener-owner-rejected'},
    @{name='other-pid';rows=@([pscustomobject]@{LocalAddress='127.0.0.1';OwningProcess=99999});code='sdk-observer-listener-owner-rejected'},
    @{name='multiple';rows=@([pscustomobject]@{LocalAddress='127.0.0.1';OwningProcess=12345},[pscustomobject]@{LocalAddress='0.0.0.0';OwningProcess=12345});code='sdk-observer-listener-owner-rejected'}
)) {
    Reset-ObserverFixture
    $script:observerListeners=$invalid.rows
    Check ((Desired-SdkReverse) -eq 18767 -and $lastSdkObserverSelection.errorCode -eq $invalid.code -and $processQueries -eq 0) ('sdk-listener-' + $invalid.name)
}
foreach ($invalid in @(
    @{name='absent';field='absent';value=$null},
    @{name='executable';field='ExecutablePath';value='C:\Other\python.exe'},
    @{name='extra-argument';field='CommandLine';value=((Quote-Argument $observerExe) + ' -B ' + (Quote-Argument $observerScript) + ' --extra')},
    @{name='script';field='CommandLine';value=((Quote-Argument $observerExe) + ' -B "E:\Other\observer.py"')},
    @{name='flag';field='CommandLine';value=((Quote-Argument $observerExe) + ' -u ' + (Quote-Argument $observerScript))},
    @{name='pid-reuse';field='CreationDate';value=[DateTimeOffset]::Parse('2026-12-01T01:02:04Z').UtcDateTime},
    @{name='pid';field='ProcessId';value=99999}
)) {
    Reset-ObserverFixture
    if ($invalid.field -eq 'absent') { $script:observerLive=$null } else { $script:observerLive.($invalid.field)=$invalid.value }
    Check ((Desired-SdkReverse) -eq 18767 -and $lastSdkObserverSelection.errorCode -eq 'sdk-observer-process-identity-rejected') ('sdk-process-' + $invalid.name)
}
Reset-ObserverFixture
$script:observerListeners=@()
$null=Desired-SdkReverse; $null=Desired-SdkReverse
Check ($events.Count -eq 1 -and $eventRecords[0].fields.errorCode -eq 'sdk-observer-listener-unavailable') 'sdk-fallback-event-deduplicated'
$script:observerListeners=@([pscustomobject]@{LocalAddress='127.0.0.1';OwningProcess=12345})
$null=Desired-SdkReverse
Check ($events.Count -eq 2 -and $eventRecords[1].fields.state -eq 'observer') 'sdk-observer-recovery-event'
Reset-ObserverFixture
$observedMap="UsbFfs tcp:18443 tcp:18443`nUsbFfs tcp:18767 tcp:18768`nUsbFfs tcp:15555 tcp:16666"
Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $true $observedMap),(Reply $packageCommand $true $uids))
$usb=Ensure-UsbReverse
Check ($usb.reverseReady -and $usb.gameTarget -eq 18443 -and $usb.sdkTarget -eq 18768 -and $calls.Count -eq 3) 'sdk-existing-observer-mapping-preserved'
Reset-ObserverFixture
Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $true ($missingSdk + "`nUsbFfs tcp:15555 tcp:16666")),
    (Reply $packageCommand $true $uids),(Reply 'reverse tcp:18767 tcp:18768' $true))
$usb=Ensure-UsbReverse
Check ($usb.reverseReady -and $usb.sdkTarget -eq 18768 -and $usb.sdkObserver.state -eq 'observer' -and
    $calls.Count -eq 4 -and $eventRecords[-1].fields.changedPorts.Count -eq 1 -and $eventRecords[-1].fields.changedPorts[0] -eq 18767) 'sdk-observer-usb-reconnect-restored'
Reset-ObserverFixture
$script:observerListeners=@()
Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $true $observedMap),
    (Reply $packageCommand $true $uids),(Reply 'reverse tcp:18767 tcp:18767' $true))
$usb=Ensure-UsbReverse
Check ($usb.reverseReady -and $usb.sdkTarget -eq 18767 -and $usb.sdkObserver.state -eq 'fallback' -and
    $usb.sdkObserver.errorCode -eq 'sdk-observer-listener-unavailable' -and $calls.Count -eq 4) 'sdk-dead-observer-restores-direct'
Reset-ObserverFixture
Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $true $missingSdk),
    (Reply $packageCommand $true $uids),(Reply 'reverse tcp:18767 tcp:18768' $false '' 'offline'))
$usb=Ensure-UsbReverse
Check (-not $usb.reverseReady -and $calls.Count -eq 4) 'sdk-observer-disconnect-during-restore'
Reset-ObserverFixture
Fixture @((Reply 'get-state' $true 'device'),(Reply 'reverse --list' $true "UsbFfs tcp:18443 tcp:18443`nUsbFfs tcp:18767 tcp:9999"))
$rejected=$false
try { $null=Ensure-UsbReverse } catch { $rejected=$_.Exception.Message -eq 'usb-foreign-mapping-preserved' }
Check ($rejected -and $calls.Count -eq 2) 'sdk-observer-preserves-foreign-mapping'
} finally {
    # Only remove the three disposable files and their two newly created dirs.
    # No recursive cleanup can reach a pre-existing runtime or test output.
    foreach ($path in @($overridePath,$observerExe,$observerScript)) {
        if (Test-Path -LiteralPath $path) { Remove-Item -LiteralPath $path }
    }
    Remove-Item -LiteralPath (Join-Path $instanceRoot 'run')
    Remove-Item -LiteralPath $instanceRoot
}
$result=@{schemaVersion=1;atUtc=[DateTime]::UtcNow.ToString('o');powershell=$PSVersionTable.PSVersion.ToString();checks=$checks;passed=$true;adbExecuted=$false;liveServicesChanged=$false;officialAppOperated=$false}
if ($Output) { [IO.File]::WriteAllText($Output,(($result | ConvertTo-Json) + [Environment]::NewLine),[Text.UTF8Encoding]::new($false)) }
$result | ConvertTo-Json
