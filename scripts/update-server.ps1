[CmdletBinding()]
param(
    [string]$BuildDirectory = '',
    [switch]$CheckOnly,
    [switch]$ForceBuild,
    [string]$BuildCacheRoot = 'E:\seraph-build-cache',
    [string]$Version = ('0.2.1-local.' + [DateTime]::UtcNow.ToString('yyyyMMdd'))
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'SharedServer.ps1')
$workspace = Split-Path -Parent $PSScriptRoot
$identity = Get-SeraphSourceIdentity -Root (Resolve-SeraphSharedServerSource)
$runtime = Join-Path $workspace 'lilypad'
$executable = Join-Path $runtime 'lilypad.exe'
$markerPath = Join-Path $runtime 'lilypad.build.json'
$current = $false
if (Test-Path -LiteralPath $markerPath -PathType Leaf) {
    try {
        $marker = Get-Content -LiteralPath $markerPath -Raw -Encoding UTF8 | ConvertFrom-Json
        $liveHash = (Get-FileHash -LiteralPath $executable).Hash.ToLowerInvariant()
        $response = Invoke-WebRequest 'http://127.0.0.1:8443/readyz' -TimeoutSec 3 -UseBasicParsing
        $current = $marker.sharedBackend.fingerprint -eq $identity.fingerprint -and $marker.sha256 -eq $liveHash -and
            $response.StatusCode -eq 200 -and $response.Content.Trim() -eq 'ok' -and $response.Headers['X-Lilypad-Source'] -eq $identity.fingerprint
        if ($current) {
            $paired = Get-Content -LiteralPath (Join-Path $workspace 'state/shared-server-build.json') -Raw -Encoding UTF8 | ConvertFrom-Json
            if ($paired.sharedBackend.fingerprint -ne $identity.fingerprint -or (Get-FileHash -LiteralPath (Join-Path $paired.directory 'manifest.json')).Hash.ToLowerInvariant() -ne $paired.manifestSha256) { $current = $false }
            else {
                Assert-SeraphServerBundle -Bundle (Join-Path $paired.directory 'windows-amd64') -Target 'windows-amd64' | Out-Null
                Assert-SeraphServerBundle -Bundle (Join-Path $paired.directory 'android-arm64') -Target 'android-arm64' | Out-Null
            }
        }
    } catch { $current = $false }
}
if ($CheckOnly -or ($current -and -not $ForceBuild -and -not $BuildDirectory)) {
    [ordered]@{current=$current;sharedBackend=$identity;buildRequired=(-not $current -or [bool]$ForceBuild);deploymentPerformed=$false;androidInstanceTouched=$false} | ConvertTo-Json -Depth 5
    return
}
if (-not $BuildDirectory -and -not $ForceBuild) {
    $state = Join-Path $workspace 'state/shared-server-build.json'
    try {
        $latest = Get-Content -LiteralPath $state -Raw -Encoding UTF8 | ConvertFrom-Json
        if ($latest.sharedBackend.fingerprint -eq $identity.fingerprint -and
            (Get-FileHash -LiteralPath (Join-Path $latest.directory 'manifest.json')).Hash.ToLowerInvariant() -eq $latest.manifestSha256) {
            Assert-SeraphServerBundle -Bundle (Join-Path $latest.directory 'windows-amd64') -Target 'windows-amd64' | Out-Null
            Assert-SeraphServerBundle -Bundle (Join-Path $latest.directory 'android-arm64') -Target 'android-arm64' | Out-Null
            $BuildDirectory = $latest.directory
        }
    } catch { }
}
if (-not $BuildDirectory) {
    $postgres = Join-Path $workspace 'postgres/pgsql/bin/postgres.exe'
    if (-not @(Get-CimInstance Win32_Process -Filter "Name='postgres.exe'" | Where-Object { $_.ExecutablePath -eq $postgres }).Count) {
        & (Join-Path $PSScriptRoot 'start-postgres.ps1')
    }
    $BuildDirectory = Join-Path $BuildCacheRoot ('unified-backend/' + [DateTime]::UtcNow.ToString('yyyyMMddHHmmss') + '-' + [Guid]::NewGuid().ToString('N').Substring(0,6))
    & (Join-Path $PSScriptRoot 'build-server.ps1') -OutputRoot $BuildDirectory -BuildCacheRoot $BuildCacheRoot -Version $Version
}
& (Join-Path $PSScriptRoot 'deploy-server.ps1') -BuildDirectory $BuildDirectory
