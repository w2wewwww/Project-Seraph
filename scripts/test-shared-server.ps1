# Isolated provenance tests; no real executable, service, account or database is changed.
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'SharedServer.ps1')
$parent = [IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\','/')
$fixture = Join-Path $parent ('seraph-shared-server-test-' + [Guid]::NewGuid().ToString('N'))
$count = 0
function Check([bool]$Value,[string]$Name) {
    if (-not $Value) { throw ('FAIL: ' + $Name) }
    $script:count++; Write-Output ('PASS: ' + $Name)
}
function Check-Throws([scriptblock]$Action,[string]$Name,[string]$Pattern) {
    $message = ''; try { & $Action | Out-Null } catch { $message = $_.Exception.Message }
    Check ([bool]$message -and $message -match $Pattern) $Name
}
function Put([string]$Path,[string]$Body) {
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $Path) | Out-Null
    [IO.File]::WriteAllText($Path,$Body,(New-Object Text.UTF8Encoding($false)))
}
try {
    New-Item -ItemType Directory -Path $fixture | Out-Null
    $source = Join-Path $fixture 'source'
    Put (Join-Path $source 'go.mod') "module lilypad`ngo 1.26.6`n"
    Put (Join-Path $source 'cmd/lilypad/main.go') 'package main'
    Put (Join-Path $source 'internal/model/seed.json') '{"synthetic":1}'
    $first = Get-SeraphSourceIdentity -Root $source
    Put (Join-Path $source '_external/old-source/internal/main.go') 'historical copy'
    Put (Join-Path $source 'internal/model/seed.json.bak-old') 'historical data'
    Put (Join-Path $source 'config.local.yaml') 'private config'
    Check ((Get-SeraphSourceIdentity -Root $source).fingerprint -eq $first.fingerprint) 'historical and private inputs cannot change the shared source identity'
    Put (Join-Path $source 'internal/model/seed.json') '{"synthetic":2}'
    Check ((Get-SeraphSourceIdentity -Root $source).fingerprint -ne $first.fingerprint) 'embedded runtime data changes invalidate both platform builds'
    Check-Throws { Resolve-SeraphSharedServerSource $source } 'historical source paths are rejected by the resolver' 'canonical shared backend'
    $shared = Get-SeraphSourceIdentity -Root (Resolve-SeraphSharedServerSource)
    $workspace = Split-Path -Parent $PSScriptRoot
    $adapter = Get-SeraphSourceIdentity -Root (Join-Path $workspace 'android/server-kit') -Module 'server-kit'
    $bundle = Join-Path $fixture 'bundle'
    $artifacts = @{}
    foreach ($role in @('lilypad','seraph-admin','seraph-supervisor','seraph-master')) {
        $name = $role + '-android-arm64'
        $path = Join-Path $bundle ('bin/' + $name)
        Put $path ('synthetic-' + $role)
        $artifacts[$name] = @{sha256=(Get-FileHash -LiteralPath $path).Hash.ToLowerInvariant()}
    }
    $manifest = @{schemaVersion=2;kind='seraph-android-server-kit';target='android-arm64';sharedBackend=$shared;sourceFingerprints=@{lilypad=$shared.fingerprint;admin=$adapter.fingerprint};artifacts=$artifacts}
    Write-SeraphJsonAtomic -Path (Join-Path $bundle 'manifest.json') -Value $manifest
    Check ((Assert-SeraphServerBundle -Bundle $bundle -Target 'android-arm64').sharedBackend.fingerprint -eq $shared.fingerprint) 'a matching platform bundle passes provenance checks'
    $masterFixture = Join-Path $bundle 'bin/seraph-master-android-arm64'
    Remove-Item -LiteralPath $masterFixture
    Check-Throws { Assert-SeraphServerBundle -Bundle $bundle -Target 'android-arm64' } 'a missing required master worker is rejected' 'artifact is missing'
    Put $masterFixture 'synthetic-seraph-master'
    Check-Throws { Assert-SeraphServerBundle -Bundle $bundle -Target 'windows-amd64' } 'cross-platform bundle selection is rejected' 'requested platform'
    $manifest.sourceFingerprints.admin = 'stale-sdk'
    Write-SeraphJsonAtomic -Path (Join-Path $bundle 'manifest.json') -Value $manifest
    Check-Throws { Assert-SeraphServerBundle -Bundle $bundle -Target 'android-arm64' } 'a stale Android SDK adapter is rejected independently of the shared backend' 'outdated platform adapter'
    $manifest.sourceFingerprints.admin = $adapter.fingerprint
    $manifest.sourceFingerprints.lilypad = 'stale-backend'
    Write-SeraphJsonAtomic -Path (Join-Path $bundle 'manifest.json') -Value $manifest
    Check-Throws { Assert-SeraphServerBundle -Bundle $bundle -Target 'android-arm64' } 'an old backend bundle cannot be packaged into a new manager' 'current shared backend'
    $manifest.sourceFingerprints.lilypad = $shared.fingerprint
    Write-SeraphJsonAtomic -Path (Join-Path $bundle 'manifest.json') -Value $manifest
    Put (Join-Path $bundle 'bin/lilypad-android-arm64') 'modified-binary'
    Check-Throws { Assert-SeraphServerBundle -Bundle $bundle -Target 'android-arm64' } 'modified executable bytes are rejected' 'artifact hash mismatch'
    Write-Output ('Shared server provenance checks passed: ' + $count)
} finally {
    $resolved = [IO.Path]::GetFullPath($fixture)
    if ((Split-Path -Parent $resolved) -ne $parent -or (Split-Path -Leaf $resolved) -notmatch '^seraph-shared-server-test-[a-f0-9]{32}$') { throw 'Unexpected fixture cleanup path.' }
    if (Test-Path -LiteralPath $resolved) { Remove-Item -LiteralPath $resolved -Recurse -Force }
}
