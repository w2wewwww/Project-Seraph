# Verify one fresh local-client boot; never reuse an older BepInEx log as evidence.
param(
    [string]$GameDir = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed',
    [ValidateRange(20,300)][int]$TimeoutSeconds = 120,
    [string]$ResultFile = '',
    [string]$ExpectedAssetVersion = '',
    [string]$ExpectedCatalogId = ''
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
. (Join-Path $root 'tools\interopgen\ClientBuild.ps1')
. (Join-Path $PSScriptRoot 'UpdateSupport.ps1')
. (Join-Path $PSScriptRoot 'ClientResourceUpdate.ps1')
if ([bool]$ExpectedAssetVersion -ne [bool]$ExpectedCatalogId -or ($ExpectedAssetVersion -and ($ExpectedAssetVersion -notmatch '^\d+\.\d+\.\d+$' -or $ExpectedCatalogId -cnotmatch '^[a-f0-9]{40}$'))) { throw 'Expected resource version and catalog must be supplied together and valid.' }
$ownerPath = Join-Path $root 'state/client-startup-owner.json'
if (-not $ResultFile) { $ResultFile = Join-Path $root 'logs\client-startup-latest.json' }
$ResultFile = [IO.Path]::GetFullPath($ResultFile)
$rootPrefix = [IO.Path]::GetFullPath($root).TrimEnd('\','/') + '\'
if (-not $ResultFile.StartsWith($rootPrefix, [StringComparison]::OrdinalIgnoreCase)) { throw 'Startup report must stay inside the project.' }
$reportAncestor = $ResultFile
while ($reportAncestor) {
    if ((Test-Path -LiteralPath $reportAncestor) -and ((Get-Item -LiteralPath $reportAncestor -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Linked startup report path.' }
    $reportAncestor = [IO.Path]::GetDirectoryName($reportAncestor)
}
New-Item -ItemType Directory -Path ([IO.Path]::GetDirectoryName($ResultFile)) -Force | Out-Null
$startupLock = Open-UpdateLock (Join-Path $root 'state/client-startup.lock')
$started = [DateTime]::UtcNow
$state = [ordered]@{
    success=$false
    started_at=$started.ToString('o')
    interop_build=''
    game_assembly_file_fingerprint=''
    loading_mode=''
    runtime_sha256=''
    native_loader_sha256=''
    chainloader_started=$false
    local_redirect_live=$false
    platform_redirect_live=$false
    resource_report_verified=$false
    resource_version_verified=$false
    expected_asset_version=$ExpectedAssetVersion
    expected_catalog_id=$ExpectedCatalogId
    offline_helper_compatible=$null
    plugins=@()
}
$owned = $null
$ownedIdentity = $null
function Read-SharedStartupLog {
    param([string]$Path)
    $stream = $null
    $reader = $null
    try {
        $share = [IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete
        $stream = [IO.File]::Open($Path, [IO.FileMode]::Open, [IO.FileAccess]::Read, $share)
        $reader = New-Object IO.StreamReader -ArgumentList $stream
        return $reader.ReadToEnd()
    } catch [IO.IOException] {
        # The logger can create/rotate the file between enumeration and opening.
        # Retry on the next bounded observation; an unreadable file is never success.
        return ''
    } finally {
        if ($reader) { $reader.Dispose() } elseif ($stream) { $stream.Dispose() }
    }
}
try {
    if (Test-Path -LiteralPath $ownerPath) {
        $identity = Get-Content -LiteralPath $ownerPath -Raw -Encoding UTF8 | ConvertFrom-Json
        Stop-OwnedUpdateProcess -Identity $identity -ExpectedExecutable (Join-Path $GameDir 'HeavenBurnsRed.exe')
        [IO.File]::Delete($ownerPath)
    }
    if (Get-Process HeavenBurnsRed -ErrorAction SilentlyContinue) { throw 'Please exit the running game before the startup check.' }
    $latest = Assert-CurrentClientInterop -GameDir $GameDir -InteropDirectory (Join-Path $GameDir 'BepInEx\interop') -MarkerName 'clientpatch-interop.json' -RequireInventory
    Assert-UpdatePrivateConfig -GameDir $GameDir
    $config = [IO.File]::ReadAllText((Join-Path $GameDir 'clientpatch\clientpatch.toml'))
    $localSection = [regex]::Match($config, '(?ms)^[ \t]*\[lilypad\][ \t]*\r?\n(?<body>.*?)(?=^[ \t]*\[|\z)').Groups['body'].Value
    $apiMatch = [regex]::Match($localSection, '(?m)^[ \t]*api_base\s*=\s*"(?<uri>[^"]+)"')
    $apiUri = [Uri]$apiMatch.Groups['uri'].Value
    $platformMatch = [regex]::Match($localSection, '(?m)^[ \t]*platform_base\s*=\s*"(?<uri>[^"]+)"')
    $platformUri = [Uri]$platformMatch.Groups['uri'].Value
    $resourceProfile=Get-UpdatePrivateResourceProfile -GameDir $GameDir
    $playerLog=Join-Path $resourceProfile.Directory 'Player.log'
    Invoke-RestMethod 'http://127.0.0.1:8443/readyz' -TimeoutSec 3 | Out-Null
    $mode = Get-BepInExLoadingMode -GameDir $GameDir
    $entry = if ($mode -eq 'proxy') { 'winhttp.dll' } else { 'doorstop.dll' }
    if (-not (Test-Path -LiteralPath (Join-Path $GameDir $entry) -PathType Leaf)) { throw "Plugin loading entry is missing: $entry" }
    $state.interop_build = $latest.build_id
    $state.game_assembly_file_fingerprint = $latest.game_assembly_file_fingerprint
    $state.loading_mode = $mode
    $state.runtime_sha256 = (Get-FileHash -LiteralPath (Join-Path $GameDir 'BepInEx\core\Il2CppInterop.Runtime.dll')).Hash.ToLowerInvariant()
    $state.native_loader_sha256 = (Get-FileHash -LiteralPath (Join-Path $GameDir 'version.dll')).Hash.ToLowerInvariant()
    $logPath = Join-Path $GameDir 'BepInEx\LogOutput.log'
    $oldWriteTime = if (Test-Path -LiteralPath $logPath) { (Get-Item -LiteralPath $logPath).LastWriteTimeUtc } else { [DateTime]::MinValue }
    $started = [DateTime]::UtcNow
    $state.started_at = $started.ToString('o')
    $startInfo = New-Object Diagnostics.ProcessStartInfo
    $startInfo.FileName = Join-Path $GameDir 'HeavenBurnsRed.exe'
    $startInfo.WorkingDirectory = $GameDir
    $startInfo.UseShellExecute = $false
    $startInfo.CreateNoWindow = $true
    $startInfo.WindowStyle = [Diagnostics.ProcessWindowStyle]::Hidden
    $owned = [Diagnostics.Process]::Start($startInfo)
    $state['pid'] = $owned.Id
    $ownedIdentity = Get-UpdateProcessIdentity -Process $owned -Executable $startInfo.FileName
    Write-ClientJsonAtomic -Path $ownerPath -Value $ownedIdentity
    Write-Output "Checking fresh client startup (PID $($owned.Id), build $($latest.build_id), $mode loading)."
    $deadline = [DateTime]::UtcNow.AddSeconds($TimeoutSeconds)
    while ([DateTime]::UtcNow -lt $deadline) {
        Start-Sleep -Seconds 2
        if ($owned.HasExited) { throw "Test client exited before startup completed (exit $($owned.ExitCode))." }
        if (Test-Path -LiteralPath $logPath) {
            $currentLog = Get-Item -LiteralPath $logPath
            if ($currentLog.LastWriteTimeUtc -ge $started.AddSeconds(-1) -and $currentLog.LastWriteTimeUtc -ne $oldWriteTime) {
                $text = Read-SharedStartupLog $logPath
                $fatal = [regex]::Match($text, '(?m)^\[(?:Fatal|Error)\s*:[^\]]*\].*$')
                if ($fatal.Success) { throw "Fresh plugin boot reported: $($fatal.Value)" }
                $state.chainloader_started = $text.Contains('Chainloader startup complete')
                $state.plugins = @([regex]::Matches($text, '(?m)Loading \[(?<name>[^\]]+)\]') | ForEach-Object { $_.Groups['name'].Value })
                if ($text.Contains('Seraph Offline Helper')) { $state.offline_helper_compatible = -not $text.Contains('客户端构建已改变：功能已停用') }
            }
        }
        $nativeLogs = @(Get-ChildItem -LiteralPath (Join-Path $GameDir 'clientpatch\logs') -Filter 'clientpatch_*.log' -File | Where-Object { $_.LastWriteTimeUtc -ge $started.AddSeconds(-1) } | Sort-Object LastWriteTimeUtc -Descending)
        foreach ($nativeLog in $nativeLogs) {
            $nativeText = Read-SharedStartupLog $nativeLog.FullName
            $redirect = Get-UpdateStartupRedirectEvidence -Text $nativeText -ProcessId $owned.Id -ApiUri $apiUri -PlatformUri $platformUri
            if ($redirect.IsOwned) {
                $state['native_log'] = $nativeLog.FullName
                if ($redirect.Failure) { throw ('Fresh local redirect failed: ' + $redirect.Failure) }
                $state.local_redirect_live = $redirect.Live
                $state.platform_redirect_live = $redirect.PlatformLive
                if ($ExpectedAssetVersion) {
                    $reportPrefix='reported version '+$ExpectedAssetVersion+' (hash '+$ExpectedCatalogId+') to '+$apiUri.GetLeftPart([UriPartial]::Authority)+'/api/clientpatch/version -> '
                    $state.resource_report_verified=$nativeText.Contains($reportPrefix)
                }
                break
            }
        }
        if ($ExpectedAssetVersion -and (Test-Path -LiteralPath $playerLog -PathType Leaf) -and (Get-Item -LiteralPath $playerLog).LastWriteTimeUtc -ge $started) {
            $observed=Get-UpdateResourceVersionFromText -Text (Read-SharedStartupLog $playerLog)
            if ($observed) {
                $state['observed_asset_version']=$observed.AssetVersion; $state['observed_catalog_id']=$observed.CatalogId
                $state.resource_version_verified=$observed.AssetVersion -eq $ExpectedAssetVersion -and $observed.CatalogId -eq $ExpectedCatalogId
            }
        }
        $resourcesVerified=-not $ExpectedAssetVersion -or ($state.resource_report_verified -and $state.resource_version_verified)
        if ($state.chainloader_started -and $state.local_redirect_live -and $state.platform_redirect_live -and $resourcesVerified) {
            # Check the dump again in case the client was replaced during this test.
            $current = Assert-CurrentClientDump -GameDir $GameDir
            if ($current.build_id -ne $latest.build_id) { throw 'The client build changed during startup verification.' }
            if ((Get-FileHash -LiteralPath (Join-Path $GameDir 'version.dll')).Hash.ToLowerInvariant() -ne $state.native_loader_sha256) { throw 'The native loader changed during startup verification.' }
            $state.success = $true
            break
        }
    }
    if (-not $state.success) { throw 'Fresh plugin startup, local API/payment redirection and the expected client resource version were not all verified before the deadline.' }
} catch {
    $state['error'] = $_.Exception.Message
} finally {
    Complete-UpdateStartupReport -State $state -ResultFile $ResultFile -Lock $startupLock -Cleanup {
        if ($owned) {
            try {
                if (-not $ownedIdentity) { throw 'The launched test has no complete ownership identity.' }
                Stop-OwnedUpdateProcess -Identity $ownedIdentity -ExpectedExecutable (Join-Path $GameDir 'HeavenBurnsRed.exe')
                if (Test-Path -LiteralPath $ownerPath) { [IO.File]::Delete($ownerPath) }
            } finally { $owned.Dispose() }
        }
    }
}
if (-not $state.success) { Write-Error $state.error; exit 1 }
Write-Output "Fresh chainloader and local redirect passed; plugins: $($state.plugins -join ', '). Report: $ResultFile"
if ($state.offline_helper_compatible -eq $false) { Write-Output 'Offline helper loaded with its new-client guard active; battle modifications remain disabled.' }
