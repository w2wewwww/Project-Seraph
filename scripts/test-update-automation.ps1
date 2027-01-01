# Regression checks use isolated files and simulated service/CDN failures.
# No real game process, service, database or save is modified.
# Process checks use only the current test runner and a disposable hidden child.
$ErrorActionPreference='Stop'
Set-StrictMode -Version Latest
$root=Split-Path -Parent $PSScriptRoot
. (Join-Path $root 'tools/interopgen/ClientBuild.ps1')
. (Join-Path $root 'tools/masterdecode/MasterDecode.ps1')
. (Join-Path $PSScriptRoot 'UpdateSupport.ps1')
. (Join-Path $PSScriptRoot 'MasterCdn.ps1')
. (Join-Path $PSScriptRoot 'MasterUpdateTransaction.ps1')
. (Join-Path $PSScriptRoot 'ClientResourceUpdate.ps1')
$parent=[IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\','/')
$fixture=Join-Path $parent ('seraph-update-automation-test-' + [Guid]::NewGuid().ToString('N'))
$checks=0
function Check([bool]$Condition,[string]$Name) {
    if (-not $Condition) { throw "FAIL: $Name" }
    $script:checks++; Write-Output "PASS: $Name"
}
function Check-Throws([scriptblock]$Action,[string]$Name,[string]$Expected='') {
    $message=''
    try { & $Action | Out-Null } catch { $message=$_.Exception.Message }
    if ($Expected -and $message -notmatch $Expected) { throw "FAIL: $Name, unexpected error: $message" }
    Check ([bool]$message) $Name
}
function New-TransactionCase([string]$Name) {
    $case=Join-Path $fixture ('transactions/' + $Name)
    $master=Join-Path $case 'master'; $incoming=Join-Path $case 'incoming'
    New-Item -ItemType Directory -Path $master,$incoming -Force | Out-Null
    [IO.File]::WriteAllText((Join-Path $master 'MasterExample.json'), 'old')
    [IO.File]::WriteAllText((Join-Path $incoming 'MasterExample.json'), 'new')
    return @{ Root=$fixture; MasterDirectory=$master; IncomingDirectory=$incoming; BackupRoot=(Join-Path $case 'backups'); BackupDirectory=(Join-Path $case 'backups/master-test'); JournalPath=(Join-Path $case 'journal.json') }
}
function Simulate-InterruptedPromotion($Case,[bool]$Promote) {
    $record=@{ phase='promoting'; master_directory=[IO.Path]::GetFullPath($Case.MasterDirectory); incoming_directory=[IO.Path]::GetFullPath($Case.IncomingDirectory); backup_directory=[IO.Path]::GetFullPath($Case.BackupDirectory); before_identity=Get-MasterDirectoryIdentity $Case.MasterDirectory; incoming_identity=Get-MasterDirectoryIdentity $Case.IncomingDirectory }
    New-Item -ItemType Directory -Path $Case.BackupDirectory -Force | Out-Null
    Write-ClientJsonAtomic -Path $Case.JournalPath -Value $record
    Move-Item -LiteralPath $Case.MasterDirectory -Destination (Join-Path $Case.BackupDirectory 'master')
    if ($Promote) { Move-Item -LiteralPath $Case.IncomingDirectory -Destination $Case.MasterDirectory }
}
try {
    New-Item -ItemType Directory -Path $fixture -Force | Out-Null
    $plan=Get-UpdatePlan -DumpCurrent $true -GeneratedCurrent $true -DeployedCurrent $false
    Check (-not $plan.Capture -and -not $plan.Generate -and $plan.Deploy) 'missing deployment repairs only deployment'
    $plan=Get-UpdatePlan -DumpCurrent $true -GeneratedCurrent $false -DeployedCurrent $false
    Check (-not $plan.Capture -and $plan.Generate) 'resuming generation reuses the current dump'
    $plan=Get-UpdatePlan -DumpCurrent $true -GeneratedCurrent $true -DeployedCurrent $true
    Check (-not $plan.Capture -and -not $plan.Generate -and -not $plan.Deploy) 'complete artifacts do not repeat binary work'
    $plan=Get-UpdatePlan -DumpCurrent $false -GeneratedCurrent $true -DeployedCurrent $true
    Check ($plan.Capture -and $plan.Generate -and $plan.Deploy) 'a changed client invalidates downstream binary work'
    $plan=Get-UpdatePlan -DumpCurrent $true -GeneratedCurrent $true -DeployedCurrent $true -Force
    Check (-not $plan.Capture -and $plan.Generate -and $plan.Deploy) 'Force regenerates without needlessly recapturing a current dump'
    $busyImplementation=(Get-Item Function:Get-UpdateBusyProcesses).ScriptBlock
    function Get-UpdateBusyProcesses { param($GameDir) [pscustomobject]@{ ProcessName='HeavenBurnsRed'; Id=999 } }
    Check-Throws { Assert-UpdateGameIdle -GameDir $fixture } 'an active user game is refused without termination' 'exit the game'
    Set-Item Function:Get-UpdateBusyProcesses -Value $busyImplementation
    $lockPath=Join-Path $fixture 'workflow.lock'
    $held=Open-UpdateLock $lockPath
    try { Check-Throws { Open-UpdateLock $lockPath } 'concurrent updates cannot share the workflow lock' 'Another update' } finally { $held.Dispose() }
    $held=Open-UpdateLock $lockPath; $held.Dispose()
    Check $true 'an abandoned lock file is reusable after its handle closes'
    $statePath=Join-Path $fixture 'success.json'
    Write-ClientJsonAtomic -Path $statePath -Value @{status='old-success'}
    $held=[IO.File]::Open($statePath,'Open','Read','Read')
    try { Check-Throws { Write-ClientJsonAtomic -Path $statePath -Value @{status='new-success'} } 'failed atomic replacement preserves the previous success' 'used|denied|access|sharing|使用|拒绝|进程' }
    finally { $held.Dispose() }
    Check ((Get-Content -LiteralPath $statePath -Raw | ConvertFrom-Json).status -eq 'old-success') 'previous success bytes survive a failed state write'
    Check (@(Get-ChildItem -LiteralPath $fixture -Filter '*.part-*').Count -eq 0) 'failed atomic writes leave no partial state files'
    $game=Join-Path $fixture 'game'; $config=Join-Path $game 'clientpatch/clientpatch.toml'
    New-Item -ItemType Directory -Path (Split-Path $config -Parent) -Force | Out-Null
    $original=[Text.Encoding]::UTF8.GetBytes("[interopdump]`r`nenable = false`r`nforce = false`r`nrestore_handles = true`r`n")
    $changed=[Text.Encoding]::UTF8.GetBytes("[interopdump]`r`nenable = true`r`nforce = true`r`nrestore_handles = false`r`n")
    $backup=Join-Path $fixture 'capture-before.toml'; [IO.File]::WriteAllBytes($backup,$original)
    $record=[pscustomobject]@{path=[IO.Path]::GetFullPath($config); backup=$backup; original_sha256=Get-UpdateBytesHash $original; temporary_sha256=Get-UpdateBytesHash $changed}
    [IO.File]::WriteAllBytes($config,$changed)
    Restore-UpdateCaptureConfig -Root $fixture -GameDir $game -Record $record
    Check ((Get-UpdateBytesHash ([IO.File]::ReadAllBytes($config))) -eq $record.original_sha256) 'interrupted capture restores the original configuration byte for byte'
    Restore-UpdateCaptureConfig -Root $fixture -GameDir $game -Record $record
    Check $true 'configuration recovery is idempotent'
    [IO.File]::WriteAllText($config,'user-edited-configuration')
    Check-Throws { Restore-UpdateCaptureConfig -Root $fixture -GameDir $game -Record $record } 'recovery preserves subsequent user configuration edits' 'edited after interruption'
    Check ([IO.File]::ReadAllText($config) -eq 'user-edited-configuration') 'conflicting user edits remain intact'
    $me=Get-Process -Id $PID
    $stale=[pscustomobject]@{pid=$PID; started_utc='2000-01-01T00:00:00Z'; executable=$me.Path}
    Stop-OwnedUpdateProcess -Identity $stale -ExpectedExecutable $me.Path
    Check (-not $me.HasExited) 'a reused PID cannot authorize stopping another process'
    $identity=Get-UpdateProcessIdentity -Process $me -Executable $me.Path
    $roundtrip=$identity | ConvertTo-Json | ConvertFrom-Json
    Check ((ConvertTo-UpdateUtcDateTime $roundtrip.started_utc).Ticks -eq $me.StartTime.ToUniversalTime().Ticks) 'process timestamps survive JSON date conversion on this PowerShell version'
    $limited=[pscustomobject]@{Id=$PID;Path=''}
    Check ((Get-UpdateProcessExecutable $limited).Equals($me.Path,[StringComparison]::OrdinalIgnoreCase)) 'limited-information queries recover the actual image when module paths are unavailable'
    Check-Throws { Stop-OwnedUpdateProcess -Identity $identity -ExpectedExecutable $me.Path } 'the updater cannot terminate its own runner' 'cannot terminate itself'
    $childInfo=New-Object Diagnostics.ProcessStartInfo
    $childInfo.FileName=$me.Path
    $childInfo.Arguments='-NoProfile -Command "Start-Sleep -Seconds 60"'
    $childInfo.UseShellExecute=$false; $childInfo.CreateNoWindow=$true; $childInfo.WindowStyle=[Diagnostics.ProcessWindowStyle]::Hidden
    $child=[Diagnostics.Process]::Start($childInfo)
    try {
        $childIdentity=Get-UpdateProcessIdentity -Process $child -Executable $me.Path
        $foreignOwner=[pscustomobject]@{pid=$PID;started_utc=$identity.started_utc;executable=$me.Path;owner_pid=$child.Id;owner_started_utc=$childIdentity.started_utc}
        Check-Throws { Stop-OwnedUpdateProcess -Identity $foreignOwner -ExpectedExecutable $me.Path } 'an active other updater retains ownership of its test' 'active updater'
        $wrongExecutable=Join-Path $fixture 'other.exe'
        $wrongIdentity=[pscustomobject]@{pid=$child.Id;started_utc=$childIdentity.started_utc;executable=$wrongExecutable}
        Check-Throws { Stop-OwnedUpdateProcess -Identity $wrongIdentity -ExpectedExecutable $wrongExecutable } 'a matching PID and timestamp cannot bypass the actual executable check' 'Cannot confirm ownership'
        Check (-not $child.HasExited) 'a mismatched executable is left running'
        Stop-OwnedUpdateProcess -Identity $childIdentity -ExpectedExecutable $me.Path
        Check ($child.WaitForExit(1000)) 'a matching owned disposable process is cleaned up'
    } finally { if (-not $child.HasExited) { $child.Kill(); [void]$child.WaitForExit(10000) }; $child.Dispose() }
    $startupReport=Join-Path $fixture 'startup-report.json'; $startupLockPath=Join-Path $fixture 'startup.lock'
    $ownerFixture=Join-Path $fixture 'startup-owner.json'
    [IO.File]::WriteAllText($ownerFixture,'owned-test-recovery')
    $startupState=[ordered]@{success=$true;error='original startup failure'}
    $held=Open-UpdateLock $startupLockPath
    Complete-UpdateStartupReport -State $startupState -ResultFile $startupReport -Lock $held -Cleanup { throw 'simulated ownership query failure' }
    $reported=Get-Content -LiteralPath $startupReport -Raw | ConvertFrom-Json
    Check (-not $reported.success -and $reported.cleanup_error -eq 'simulated ownership query failure' -and $reported.error -eq 'original startup failure') 'cleanup failure is reported without hiding the original startup evidence'
    Check ([IO.File]::ReadAllText($ownerFixture) -eq 'owned-test-recovery') 'failed cleanup retains its recovery record'
    $held=Open-UpdateLock $startupLockPath; $held.Dispose()
    Check $true 'failed startup cleanup still releases the startup lock'
    $reportReadLock=[IO.File]::Open($startupReport,'Open','Read','Read')
    $held=Open-UpdateLock $startupLockPath
    try { Check-Throws { Complete-UpdateStartupReport -State ([ordered]@{success=$false}) -ResultFile $startupReport -Lock $held -Cleanup {} } 'report write failures are propagated' 'used|denied|access|sharing|使用|拒绝|进程' }
    finally { $reportReadLock.Dispose() }
    $held=Open-UpdateLock $startupLockPath; $held.Dispose()
    Check $true 'a failed report write also releases the startup lock'
    $redirectArgs=@{ProcessId=1234;ApiUri=[Uri]'http://127.0.0.1:8443/';PlatformUri=[Uri]'http://127.0.0.1:8443/'}
    $redirectPrefix="DBG il2cpp exports bound (pid=1234)`nINFO BaseUri set to http://127.0.0.1:8443/`n"
    $pendingText=$redirectPrefix+'WARN still awaiting unity_gamelib_wrapper.dll after the startup poll; load observer remains armed'
    $evidence=Get-UpdateStartupRedirectEvidence @redirectArgs -Text $pendingText
    Check ($evidence.IsOwned -and -not $evidence.Live -and -not $evidence.PlatformLive -and -not $evidence.Failure) 'a slow wrapper load remains pending without claiming redirect success'
    $liveText=$pendingText+"`nSTATUS redirect LIVE (PAYMENT_Initialize)`nREDIR PAYMENT_Initialize platform host verified: http://127.0.0.1:8443"
    $evidence=Get-UpdateStartupRedirectEvidence @redirectArgs -Text $liveText
    Check ($evidence.Live -and $evidence.PlatformLive) 'late verified local payment initialization completes pending startup evidence'
    $evidence=Get-UpdateStartupRedirectEvidence @redirectArgs -Text ($liveText.Replace('pid=1234)','pid=5678)'))
    Check (-not $evidence.IsOwned -and -not $evidence.Live -and -not $evidence.PlatformLive) 'another launch cannot supply successful redirect evidence'
    $evidence=Get-UpdateStartupRedirectEvidence @redirectArgs -Text ($liveText.Replace('BaseUri set to http://127.0.0.1:8443/','BaseUri set to https://example.invalid/'))
    Check (-not $evidence.Live) 'a mismatched API destination cannot pass startup verification'
    $evidence=Get-UpdateStartupRedirectEvidence @redirectArgs -Text ($liveText.Replace('platform host verified: http://127.0.0.1:8443','platform host verified: https://example.invalid'))
    Check (-not $evidence.PlatformLive) 'payment initialization must verify the configured local destination'
    $evidence=Get-UpdateStartupRedirectEvidence @redirectArgs -Text ($liveText+"`nSTATUS redirect FAIL (PAYMENT_Initialize already ran before the hook was armed)`nSTATUS rewrite observed after FAIL (PrepareHeaders)")
    Check (-not $evidence.Live -and -not $evidence.PlatformLive -and [bool]$evidence.Failure) 'a real platform failure stays failed despite earlier or later successful rewrites'
    foreach ($bad in @('"true','false"')) {
        Check-Throws { Get-TomlBooleanText -Text "[bepinex]`nenable = $bad`n" -Section 'bepinex' -Key 'enable' } 'unpaired TOML boolean quotes are rejected' 'boolean'
    }
    $aa=Join-Path $game 'HeavenBurnsRed_Data/StreamingAssets/aa'
    New-Item -ItemType Directory -Path $aa -Force | Out-Null
    $catalogId='a' * 40
    $settings=@{m_CatalogLocations=@(@{m_Keys=@('AddressablesMainContentCatalogRemoteHash');m_InternalId="https://assets/6.13.0/StandaloneWindows64/catalog_$catalogId.hash"})}
    Write-ClientJsonAtomic -Path (Join-Path $aa 'settings.json') -Value $settings
    $info=Get-ClientAssetInfo -GameDir $game
    Check ($info.AssetVersion -eq '6.13.0' -and $info.CatalogId -eq $catalogId) 'asset version and catalog identity come from current client settings'
    $settings.m_CatalogLocations[0].m_InternalId='https://assets/6.13.0/StandaloneWindows64/catalog_short.hash'
    Write-ClientJsonAtomic -Path (Join-Path $aa 'settings.json') -Value $settings
    Check-Throws { Get-ClientAssetInfo -GameDir $game } 'malformed catalog locations cannot drive downloads' 'unsupported remote catalog'
    $settings.m_CatalogLocations[0].m_InternalId="https://assets/6.13.0/StandaloneWindows64/catalog_$catalogId.hash"
    Write-ClientJsonAtomic -Path (Join-Path $aa 'settings.json') -Value $settings
    [IO.File]::WriteAllBytes((Join-Path $game 'GameAssembly.dll'),[byte[]](1,3,5,7))
    $official=Join-Path $fixture 'official-profile'; New-Item -ItemType Directory -Path $official | Out-Null
    $hotId='b'*40
    [IO.File]::WriteAllText((Join-Path $official 'Player.log'),"UpdateAssetHash: $catalogId -> $hotId`nUpdateAssetVersion: 6.13.0 -> 6.13.10`n")
    $resourceArgs=@{GameDir=$game;OfficialDataDirectory=$official}
    $hot=Get-UpdateClientResourceInfo @resourceArgs
    Check ($hot.AssetVersion -eq '6.13.10' -and $hot.CatalogId -eq $hotId -and $hot.CatalogRequired) 'a logged hot update is discovered even when its catalog has not been written to disk'
    [IO.File]::WriteAllText((Join-Path $official 'Player-prev.log'),"UpdateAssetHash: $catalogId -> $catalogId`nUpdateAssetVersion: 6.13.0 -> 6.13.2`n")
    Check ((Get-UpdateClientResourceInfo @resourceArgs).AssetVersion -eq '6.13.10') 'newer log timestamps cannot downgrade a higher observed resource version'
    Check-Throws { Get-UpdateClientResourceInfo @resourceArgs -AssetVersion '6.13.5' } 'an explicit older resource version cannot hide a discovered update' 'older than'
    $explicit=Get-UpdateClientResourceInfo @resourceArgs -CatalogId ('c'*40)
    Check ($explicit.AssetVersion -eq '6.13.10' -and $explicit.CatalogId -eq ('c'*40)) 'an explicit catalog keeps the independently discovered resource version'
    $pair=Get-UpdateResourceVersionFromText -Text "UpdateAssetHash: $catalogId -> $hotId`nUpdateAssetVersion: 6.13.0 -> 6.13.5`nUpdateAssetHash: $hotId -> $('c'*40)`nUpdateAssetVersion: 6.13.5 -> 6.13.10`n"
    Check ($pair.AssetVersion -eq '6.13.10' -and $pair.CatalogId -eq ('c'*40)) 'version and catalog identity come from the last complete update in the same log'
    Check-Throws { Get-UpdateResourceVersionFromText -Text "UpdateAssetHash: $catalogId -> ../bad`nUpdateAssetVersion: 6.13.0 -> 6.13.10`n" } 'malformed logged catalog identities are rejected' 'invalid updated catalog'
    [IO.File]::WriteAllText($config,"[isolation]`nenable = true`nsuffix = `"clientpatch`"`n")
    $catalogFixture=Join-Path $fixture 'verified-catalog.bin'; [IO.File]::WriteAllBytes($catalogFixture,[byte[]](2,4,6,8))
    $fetchFixture=[pscustomobject]@{success=$true;asset_version='6.13.10';catalog_id=$hotId;catalog_hash=(Get-FileHash -LiteralPath $catalogFixture -Algorithm MD5).Hash.ToLowerInvariant();catalog_sha256=(Get-FileHash -LiteralPath $catalogFixture).Hash.ToLowerInvariant();catalog_path=$catalogFixture}
    $lowFixture=Join-Path $fixture 'LocalLow'
    $officialBefore=(Get-FileHash -LiteralPath (Join-Path $official 'Player.log')).Hash
    $committed=Sync-UpdateClientResources -GameDir $game -FetchResult $fetchFixture -LocalLowRoot $lowFixture
    $privateCatalog=Join-Path $lowFixture ('wfs/HeavenBurnsRed.clientpatch.isolated/com.unity.addressables/catalog_'+$hotId+'.bin')
    Check ($committed.asset_version -eq '6.13.10' -and (Get-FileHash -LiteralPath $privateCatalog).Hash -eq $fetchFixture.catalog_sha256) 'verified resources seed the isolated client catalog and commit its launch version'
    Check ((Get-FileHash -LiteralPath (Join-Path $official 'Player.log')).Hash -eq $officialBefore) 'resource synchronization preserves the official profile'
    $recordFixture=Join-Path $game 'clientpatch/resource-version.json'; $recordBefore=(Get-FileHash -LiteralPath $recordFixture).Hash
    [IO.File]::WriteAllBytes($catalogFixture,[byte[]](2,4,6,9))
    Check-Throws { Sync-UpdateClientResources -GameDir $game -FetchResult $fetchFixture -LocalLowRoot $lowFixture } 'a changed catalog cannot be committed to the client' 'catalog changed'
    Check ((Get-FileHash -LiteralPath $recordFixture).Hash -eq $recordBefore) 'failed catalog validation preserves the previous resource selection'
    [IO.File]::Delete((Join-Path $official 'Player.log')); [IO.File]::Delete((Join-Path $official 'Player-prev.log'))
    Check ((Get-UpdateClientResourceInfo @resourceArgs).AssetVersion -eq '6.13.10') 'committed resource provenance survives official log rotation'
    [IO.File]::WriteAllBytes((Join-Path $game 'GameAssembly.dll'),[byte[]](1,3,5,8))
    Check ((Get-UpdateClientResourceInfo @resourceArgs).AssetVersion -eq '6.13.0') 'a changed installed client invalidates the old committed resource selection'
    $inventoryDir=Join-Path $fixture 'inventory'; New-Item -ItemType Directory -Path $inventoryDir | Out-Null
    foreach ($name in @('Assembly-CSharp.dll','UnityEngine.CoreModule.dll','Other.dll')) { [IO.File]::WriteAllBytes((Join-Path $inventoryDir $name),[byte[]](1,2,3)) }
    $inventory=@(Get-ClientFileInventory -Directory $inventoryDir)
    Assert-ClientFileInventory -Directory $inventoryDir -Files $inventory -Extensions @('.dll')
    Check $true 'a complete DLL hash inventory is accepted'
    [IO.File]::Delete((Join-Path $inventoryDir 'Other.dll'))
    Check-Throws { Assert-ClientFileInventory -Directory $inventoryDir -Files $inventory -Extensions @('.dll') } 'a missing non-key DLL is detected' 'mismatch'
    [IO.File]::WriteAllBytes((Join-Path $inventoryDir 'Other.dll'),[byte[]](1,2,4))
    Check-Throws { Assert-ClientFileInventory -Directory $inventoryDir -Files $inventory -Extensions @('.dll') } 'same-size DLL corruption is detected by hash' 'mismatch'
    [IO.File]::WriteAllBytes((Join-Path $inventoryDir 'Other.dll'),[byte[]](1,2,3))
    [IO.File]::WriteAllBytes((Join-Path $inventoryDir 'Unexpected.dll'),[byte[]](1,2,3))
    Check-Throws { Assert-ClientFileInventory -Directory $inventoryDir -Files $inventory -Extensions @('.dll') } 'extra DLLs cannot enter a verified deployment' 'complete inventory'
    [IO.File]::Delete((Join-Path $inventoryDir 'Unexpected.dll'))
    Check-Throws { Assert-ClientFileInventory -Directory $inventoryDir -Files @($inventory[0],$inventory[0]) } 'duplicate inventory entries are rejected' 'duplicate'
    $badRow=[pscustomobject]@{name='../outside.dll';bytes=3;sha256=$inventory[0].sha256}
    Check-Throws { Assert-ClientFileInventory -Directory $inventoryDir -Files @($badRow) } 'inventory paths cannot escape their directory' 'Invalid'
    $core=Join-Path $fixture 'runtime'; New-Item -ItemType Directory -Path $core | Out-Null
    foreach ($name in @('Il2CppInterop.Runtime.dll','Il2CppInterop.Common.dll','TerraFX.Interop.Windows.dll')) { [IO.File]::WriteAllBytes((Join-Path $core $name),[byte[]](4,5,6)) }
    Write-ClientJsonAtomic -Path (Join-Path $core 'clientpatch-runtime.json') -Value @{source_commit='verified-source'; tested_unity_version='6000.0.65f1'; files=@(Get-ClientFileInventory -Directory $core)}
    Assert-BepInExRuntime -CoreDirectory $core -UnityVersion '6000.0.66f1' | Out-Null
    Check $true 'verified runtime payload permits the same Unity major'
    Check-Throws { Assert-BepInExRuntime -CoreDirectory $core -UnityVersion '2022.3.1f1' } 'unverified Unity major changes stop automatic deployment' 'Unity major'
    [IO.File]::WriteAllBytes((Join-Path $core 'Il2CppInterop.Runtime.dll'),[byte[]](4,5,7))
    Check-Throws { Assert-BepInExRuntime -CoreDirectory $core } 'a stale or damaged runtime payload is detected' 'mismatch'
    $candidates=@([pscustomobject]@{Id=('a'*40);LocalPaths=@();Required=$false},[pscustomobject]@{Id=('b'*40);LocalPaths=@();Required=$true})
    $script:probeMap=@{ ('a'*40)=[pscustomobject]@{Hash=('a'*32);LastModifiedUtc=(ConvertTo-UpdateUtcDateTime '2026-11-19T00:00:00Z');Url='https://example.invalid/a'}; ('b'*40)=[pscustomobject]@{Hash=('b'*32);LastModifiedUtc=(ConvertTo-UpdateUtcDateTime '2026-11-26T00:00:00Z');Url='https://example.invalid/b'} }
    $probe={param($candidate) $script:probeMap[$candidate.Id]}
    $selected=Select-MasterCatalogRevision -Candidates $candidates -Probe $probe
    Check ($selected.Id -eq ('b'*40)) 'a newer verified catalog wins within the same asset version'
    Check-Throws { Select-MasterCatalogRevision -Candidates $candidates -Probe {param($c) if ($c.Required) { throw 'unavailable' }; $script:probeMap[$c.Id]} } 'network failure cannot downgrade a known installed catalog' 'refusing a downgrade'
    Check-Throws { Select-MasterCatalogRevision -Candidates $candidates -Probe $probe -MinimumModifiedUtc '2026-11-27T00:00:00Z' } 'a candidate older than installed provenance is rejected' 'older than'
    $script:probeMap[('a'*40)].LastModifiedUtc=$script:probeMap[('b'*40)].LastModifiedUtc
    Check-Throws { Select-MasterCatalogRevision -Candidates $candidates -Probe $probe } 'ambiguous catalog timestamps are refused' 'same timestamp'
    $downloadDir=Join-Path $fixture 'downloads'; New-Item -ItemType Directory -Path $downloadDir | Out-Null
    $download=Join-Path $downloadDir 'catalog.bin'
    $script:proxyCalls=0; $script:directCalls=0; $script:curlMode='proxy_fail'
    function curl.exe {
        $arguments=@($args)
        if ('--proxy' -in $arguments) { $script:proxyCalls++; if ($script:curlMode -eq 'proxy_fail') { $global:LASTEXITCODE=7; return } } else { $script:directCalls++ }
        $outIndex=[array]::IndexOf($arguments,'--output'); $headerIndex=[array]::IndexOf($arguments,'--dump-header')
        [IO.File]::WriteAllBytes([string]$arguments[$outIndex+1],[byte[]](3,4,5))
        [IO.File]::WriteAllText([string]$arguments[$headerIndex+1],"HTTP/1.1 200 OK`r`nLast-Modified: Thu, 26 Nov 2026 00:00:00 GMT`r`n`r`n")
        $global:LASTEXITCODE=0
    }
    $md5=[Security.Cryptography.MD5]::Create()
    try { $expectedMd5=[BitConverter]::ToString($md5.ComputeHash([byte[]](3,4,5))).Replace('-','').ToLowerInvariant() } finally { $md5.Dispose() }
    $downloadResult=Invoke-MasterCdnFile -Urls @('https://example.invalid/catalog.bin') -Destination $download -Proxy 'socks5h://127.0.0.1:1' -Attempts 1 -ExpectedSize 3 -ExpectedMd5 $expectedMd5
    Check ($script:proxyCalls -eq 1 -and $script:directCalls -eq 1 -and $downloadResult.Route -eq 'direct') 'proxy failure falls back to direct CDN download'
    [IO.File]::WriteAllBytes($download,[byte[]](7,8,9))
    Check-Throws { Invoke-MasterCdnFile -Urls @('https://example.invalid/catalog.bin') -Destination $download -Attempts 1 -ExpectedMd5 ('0'*32) } 'invalid catalog content never replaces a complete cache' 'download failed'
    Check ((Get-UpdateBytesHash ([IO.File]::ReadAllBytes($download))) -eq (Get-UpdateBytesHash ([byte[]](7,8,9)))) 'the previous download survives an integrity failure'
    Check (@(Get-ChildItem -LiteralPath $downloadDir -Filter '*.part-*').Count -eq 0) 'CDN temporary files are cleaned after failure'
    Remove-Item Function:curl.exe
    $case=New-TransactionCase 'success'; $script:serviceStarts=0
    Invoke-MasterPromotion @case -StopService {} -StartService {$script:serviceStarts++}
    Check ([IO.File]::ReadAllText((Join-Path $case.MasterDirectory 'MasterExample.json')) -eq 'new' -and $script:serviceStarts -eq 1 -and -not (Test-Path -LiteralPath $case.JournalPath)) 'successful promotion starts the service and commits its journal'
    $case=New-TransactionCase 'restart-failure'; $script:serviceStarts=0
    Check-Throws { Invoke-MasterPromotion @case -StopService {} -StartService {$script:serviceStarts++; if ($script:serviceStarts -eq 1) { throw 'simulated startup failure' }} } 'failed restart triggers automatic rollback' 'was rolled back'
    Check ([IO.File]::ReadAllText((Join-Path $case.MasterDirectory 'MasterExample.json')) -eq 'old' -and $script:serviceStarts -eq 2) 'rollback restores old bytes and restarts the old service'
    Check ((Get-Content -LiteralPath ($case.JournalPath+'.last.json') -Raw | ConvertFrom-Json).phase -eq 'rolled_back') 'rollback evidence is retained after the pending journal clears'
    $case=New-TransactionCase 'crash-before-promote'; Simulate-InterruptedPromotion $case $false
    $recovery=$case.Clone(); $recovery.Remove('BackupDirectory')
    Restore-MasterPromotion @recovery -StopService {} -StartService {}
    Check ([IO.File]::ReadAllText((Join-Path $case.MasterDirectory 'MasterExample.json')) -eq 'old' -and (Test-Path -LiteralPath $case.IncomingDirectory)) 'a crash between directory moves restores the old tree and retains incoming data'
    $case=New-TransactionCase 'crash-after-promote'; Simulate-InterruptedPromotion $case $true
    $recovery=$case.Clone(); $recovery.Remove('BackupDirectory')
    Restore-MasterPromotion @recovery -StopService {} -StartService {}
    Check ([IO.File]::ReadAllText((Join-Path $case.MasterDirectory 'MasterExample.json')) -eq 'old' -and @(Get-ChildItem -LiteralPath $case.BackupDirectory -Directory -Filter 'master.failed-*').Count -eq 1) 'a crash after promotion preserves the new tree while restoring old data'
    $case=New-TransactionCase 'service-still-down'; $script:serviceStarts=0
    Check-Throws { Invoke-MasterPromotion @case -StopService {} -StartService {throw 'simulated persistent outage'} } 'persistent service failure keeps a resumable recovery journal' 'recovery also failed'
    Check ((Test-Path -LiteralPath $case.JournalPath) -and [IO.File]::ReadAllText((Join-Path $case.MasterDirectory 'MasterExample.json')) -eq 'old') 'a service outage preserves the restored old data'
    $recovery=$case.Clone(); $recovery.Remove('BackupDirectory')
    Restore-MasterPromotion @recovery -StopService {} -StartService {}
    Check (-not (Test-Path -LiteralPath $case.JournalPath)) 'recovery resumes successfully when the service becomes available'
    $case=New-TransactionCase 'changed-backup'; Simulate-InterruptedPromotion $case $true
    [IO.File]::WriteAllText((Join-Path $case.BackupDirectory 'master/MasterExample.json'),'changed')
    $recovery=$case.Clone(); $recovery.Remove('BackupDirectory')
    Check-Throws { Restore-MasterPromotion @recovery -StopService {} -StartService {} } 'changed rollback backups are rejected before touching current data' 'backup bytes changed'
    Check ([IO.File]::ReadAllText((Join-Path $case.MasterDirectory 'MasterExample.json')) -eq 'new') 'a rejected rollback leaves the current tree intact'
    Write-Output "Completed $checks automation regression checks on PowerShell $($PSVersionTable.PSVersion)."
} finally {
    $resolved=[IO.Path]::GetFullPath($fixture)
    if (-not $resolved.StartsWith($parent+[IO.Path]::DirectorySeparatorChar,[StringComparison]::OrdinalIgnoreCase) -or [IO.Path]::GetFileName($resolved) -notmatch '^seraph-update-automation-test-[a-f0-9]{32}$') { throw 'Test cleanup escaped its dedicated fixture.' }
    if (Test-Path -LiteralPath $resolved) { Assert-UpdateProjectPath -Root $parent -Path $resolved -Tree | Out-Null; Remove-Item -LiteralPath $resolved -Recurse -Force }
}
