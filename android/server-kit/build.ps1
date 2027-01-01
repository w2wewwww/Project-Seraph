param(
    [Parameter(Mandatory = $true)][string]$GoPath,
    [string]$LilypadSource = '',
    [Parameter(Mandatory = $true)][string]$OutputDir,
    [Parameter(Mandatory = $true)][string]$GoCache,
    [Parameter(Mandatory = $true)][string]$GoModCache,
    [ValidateSet('android-arm64', 'windows-amd64')][string]$Target = 'android-arm64',
    [string]$Version = '0.1.0-dev'
)
$ErrorActionPreference = 'Stop'
$kitRoot = [System.IO.Path]::GetFullPath($PSScriptRoot)
. (Join-Path (Split-Path -Parent (Split-Path -Parent $PSScriptRoot)) 'scripts/SharedServer.ps1')
$serverSource = Resolve-SeraphSharedServerSource $LilypadSource
$sharedIdentity = Get-SeraphSourceIdentity -Root $serverSource
$adapterIdentity = Get-SeraphSourceIdentity -Root $kitRoot -Module 'server-kit'
$programRegistry = Join-Path (Split-Path -Parent $kitRoot) 'client-profiles/programs.json'
$programRegistryHash = (Get-FileHash -LiteralPath $programRegistry -Algorithm SHA256).Hash.ToLowerInvariant()
if ($Version -notmatch '^\d+\.\d+\.\d+(?:-[0-9A-Za-z]+(?:[.-][0-9A-Za-z]+)*)?$') { throw 'Server version must be semver-like.' }
$goExecutable = (Resolve-Path -LiteralPath $GoPath).Path
$buildRoot = [System.IO.Path]::GetFullPath($OutputDir)
foreach ($sourceRoot in @($kitRoot, $serverSource)) {
    if ($buildRoot.Equals($sourceRoot, [StringComparison]::OrdinalIgnoreCase) -or $buildRoot.StartsWith($sourceRoot.TrimEnd('\', '/') + [System.IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Build outputs must stay outside source directories'
    }
}
if (Test-Path -LiteralPath $buildRoot) {
    $existingManifest = Join-Path $buildRoot 'manifest.json'
    if (-not (Test-Path -LiteralPath $existingManifest)) { $existingManifest = Join-Path $buildRoot 'build-identity.json' }
    if ((Get-ChildItem -LiteralPath $buildRoot -Force).Count -gt 0 -and -not (Test-Path -LiteralPath $existingManifest)) { throw 'Output directory is not an existing server-kit build' }
    if (Test-Path -LiteralPath $existingManifest) {
        $existing = Get-Content -LiteralPath $existingManifest -Raw | ConvertFrom-Json
        if ($existing.kind -ne 'seraph-android-server-kit' -or $existing.target -ne $Target) { throw 'Output identity/target mismatch' }
    }
}
New-Item -ItemType Directory -Path $buildRoot -Force | Out-Null
$buildIdentity = @{ kind = 'seraph-android-server-kit'; target = $Target } | ConvertTo-Json
[System.IO.File]::WriteAllText((Join-Path $buildRoot 'build-identity.json'), $buildIdentity, (New-Object System.Text.UTF8Encoding($false)))
$binRoot = Join-Path $buildRoot 'bin'
$logRoot = Join-Path $buildRoot 'logs'
$licenseRoot = Join-Path $buildRoot 'licenses'
foreach ($directory in @($binRoot, $logRoot, $licenseRoot)) { New-Item -ItemType Directory -Path $directory -Force | Out-Null }
$savedEnvironment = @{}
$environmentNames = @('GOCACHE', 'GOMODCACHE', 'GOTOOLCHAIN', 'GOENV', 'GOWORK', 'GOOS', 'GOARCH', 'CGO_ENABLED', 'GOMAXPROCS', 'GOFLAGS')
foreach ($environmentName in $environmentNames) { $savedEnvironment[$environmentName] = [Environment]::GetEnvironmentVariable($environmentName, 'Process') }

function Invoke-Go([string]$WorkingDirectory, [string[]]$GoArguments, [string]$LogName) {
    Push-Location -LiteralPath $WorkingDirectory
    try {
        & $goExecutable @GoArguments 2>&1 | Tee-Object -FilePath (Join-Path $logRoot $LogName)
        if ($LASTEXITCODE -ne 0) { throw "Go command failed; see $LogName" }
    } finally { Pop-Location }
}

function Copy-License([string]$Source, [string]$Destination) {
    if (Test-Path -LiteralPath $Destination) { [System.IO.File]::SetAttributes($Destination, [System.IO.FileAttributes]::Normal) }
    [System.IO.File]::WriteAllBytes($Destination, [System.IO.File]::ReadAllBytes($Source))
}

function Test-AndroidElf([string]$Path) {
    $bytes = [System.IO.File]::ReadAllBytes($Path)
    if ($bytes.Length -lt 64 -or $bytes[0] -ne 127 -or $bytes[1] -ne 69 -or $bytes[2] -ne 76 -or $bytes[3] -ne 70 -or $bytes[4] -ne 2 -or [BitConverter]::ToUInt16($bytes, 18) -ne 183) { throw 'Expected an AArch64 ELF64 artifact' }
    $programOffset = [BitConverter]::ToUInt64($bytes, 32)
    $entrySize = [BitConverter]::ToUInt16($bytes, 54)
    $entryCount = [BitConverter]::ToUInt16($bytes, 56)
    $loadCount = 0
    for ($entryIndex = 0; $entryIndex -lt $entryCount; $entryIndex++) {
        $position = [int]($programOffset + $entryIndex * $entrySize)
        if ([BitConverter]::ToUInt32($bytes, $position) -ne 1) { continue }
        $loadCount++
        $fileOffset = [BitConverter]::ToUInt64($bytes, $position + 8)
        $virtualAddress = [BitConverter]::ToUInt64($bytes, $position + 16)
        $alignment = [BitConverter]::ToUInt64($bytes, $position + 48)
        if ($alignment -lt 16384 -or ($fileOffset % 16384) -ne ($virtualAddress % 16384)) { throw 'Android ELF lacks 16 KiB load alignment' }
    }
    if ($loadCount -eq 0) { throw 'ELF has no load segments' }
    return @{ architecture = 'AArch64'; loadAlignment16KiB = $true; deviceExecutionTested = $false }
}

try {
    $env:GOCACHE = $GoCache
    $env:GOMODCACHE = $GoModCache
    $env:GOTOOLCHAIN = 'local'
    $env:GOENV = 'off'
    $env:GOWORK = 'off'
    $env:CGO_ENABLED = '0'
    $env:GOMAXPROCS = '4'
    $env:GOFLAGS = ''
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $goVersion = (& $goExecutable version).Trim()
    if ($goVersion -notmatch ('go' + [regex]::Escape($sharedIdentity.goVersion) + ' ') -or $sharedIdentity.goVersion -ne $adapterIdentity.goVersion) { throw 'Both platform modules require the exact Go version declared by the shared source.' }
    Invoke-Go $kitRoot @('vet', '-mod=readonly', './...') 'admin-vet.log'
    Invoke-Go $kitRoot @('test', '-mod=readonly', '-p', '2', './...') 'admin-test.log'
    $targetParts = $Target.Split('-')
    $env:GOOS = $targetParts[0]
    $env:GOARCH = $targetParts[1]
    $suffix = ''
    $linkFlags = '-s -w'
    if ($Target -eq 'windows-amd64') { $suffix = '.exe' } else { $linkFlags = '-s -w -R=16384' }
    $serverName = "lilypad-$Target$suffix"
    $adminName = "seraph-admin-$Target$suffix"
    $supervisorName = "seraph-supervisor-$Target$suffix"
    $masterName = "seraph-master-$Target$suffix"
    $serverLinkFlags = $linkFlags + ' -X lilypad/internal/buildinfo.Version=' + $Version + ' -X lilypad/internal/buildinfo.SourceFingerprint=' + $sharedIdentity.fingerprint
    Invoke-Go $serverSource @('build', '-mod=readonly', '-p', '2', '-trimpath', '-buildvcs=false', "-ldflags=$serverLinkFlags", '-o', (Join-Path $binRoot $serverName), './cmd/lilypad') 'lilypad-build.log'
    Invoke-Go $kitRoot @('build', '-mod=readonly', '-p', '2', '-trimpath', '-buildvcs=false', "-ldflags=$linkFlags", '-o', (Join-Path $binRoot $adminName), './cmd/seraph-admin') 'admin-build.log'
    Invoke-Go $kitRoot @('build', '-mod=readonly', '-p', '2', '-trimpath', '-buildvcs=false', "-ldflags=$linkFlags", '-o', (Join-Path $binRoot $supervisorName), './cmd/seraph-supervisor') 'supervisor-build.log'
    Invoke-Go $kitRoot @('build', '-mod=readonly', '-p', '2', '-trimpath', '-buildvcs=false', "-ldflags=$linkFlags", '-o', (Join-Path $binRoot $masterName), './cmd/seraph-master') 'master-build.log'
    $artifactNames = @($serverName, $adminName, $supervisorName, $masterName)
    if ($Target -eq 'windows-amd64') {
        $keygenName = 'lilypad-keygen-windows-amd64.exe'
        Invoke-Go $serverSource @('build', '-mod=readonly', '-p', '2', '-trimpath', '-buildvcs=false', "-ldflags=$linkFlags", '-o', (Join-Path $binRoot $keygenName), './cmd/keygen') 'lilypad-keygen-build.log'
        $artifactNames += $keygenName
    }
    $artifacts = @{}
    foreach ($artifactName in $artifactNames) {
        $artifactPath = Join-Path $binRoot $artifactName
        $metadata = @{ bytes = (Get-Item -LiteralPath $artifactPath).Length; sha256 = (Get-FileHash -LiteralPath $artifactPath -Algorithm SHA256).Hash.ToLowerInvariant() }
        if ($Target -eq 'android-arm64') { $metadata.elf = Test-AndroidElf $artifactPath }
        $artifacts[$artifactName] = $metadata
    }
    foreach ($directoryName in @('config', 'scripts', 'termux', 'docs')) {
        $sourceDirectory = Join-Path $kitRoot $directoryName
        $destinationDirectory = Join-Path $buildRoot $directoryName
        New-Item -ItemType Directory -Path $destinationDirectory -Force | Out-Null
        Get-ChildItem -LiteralPath $sourceDirectory -File | ForEach-Object { Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $destinationDirectory $_.Name) }
    }
    Copy-Item -LiteralPath (Join-Path $kitRoot 'README.md') -Destination (Join-Path $buildRoot 'README.md')
    Copy-Item -LiteralPath $programRegistry -Destination (Join-Path $buildRoot 'client-programs.json')
    foreach ($licenseSource in @($serverSource, (Split-Path -Parent (Split-Path -Parent $goExecutable)))) {
        foreach ($licenseName in @('LICENSE', 'LICENSE.md', 'COPYING')) {
            $licensePath = Join-Path $licenseSource $licenseName
            if (Test-Path -LiteralPath $licensePath) { Copy-License $licensePath (Join-Path $licenseRoot ((Split-Path -Leaf $licenseSource) + '-' + $licenseName)) }
        }
    }
    foreach ($moduleRoot in @($serverSource, $kitRoot)) {
        Push-Location -LiteralPath $moduleRoot
        try {
            $moduleLines = & $goExecutable list -mod=readonly -m -f '{{.Path}}|{{.Dir}}' all
            if ($LASTEXITCODE -ne 0) { throw 'Cannot record dependency licenses' }
            foreach ($moduleLine in $moduleLines) {
                $fields = $moduleLine.Split('|', 2)
                if ($fields.Count -ne 2 -or -not $fields[1]) { continue }
                foreach ($licenseName in @('LICENSE', 'LICENSE.md', 'COPYING', 'LICENSE.txt')) {
                    $licensePath = Join-Path $fields[1] $licenseName
                    if (Test-Path -LiteralPath $licensePath) { Copy-License $licensePath (Join-Path $licenseRoot (($fields[0] -replace '[^A-Za-z0-9._-]', '_') + '-' + $licenseName)) }
                }
            }
        } finally { Pop-Location }
    }
    foreach ($formatLicense in @('Il2CppDumper-LICENSE.txt','UnityPy-LICENSE.txt')) {
        $formatLicensePath = Join-Path $kitRoot ('licenses/' + $formatLicense)
        if (-not (Test-Path -LiteralPath $formatLicensePath -PathType Leaf)) { throw ('Missing master format license: ' + $formatLicense) }
        Copy-License $formatLicensePath (Join-Path $licenseRoot $formatLicense)
    }
    if ((Get-SeraphSourceIdentity -Root $serverSource).fingerprint -ne $sharedIdentity.fingerprint -or
        (Get-SeraphSourceIdentity -Root $kitRoot -Module 'server-kit').fingerprint -ne $adapterIdentity.fingerprint -or
        (Get-FileHash -LiteralPath $programRegistry -Algorithm SHA256).Hash.ToLowerInvariant() -ne $programRegistryHash) { throw 'Source changed during the build; no successful bundle manifest can be published.' }
    $sourceHashes = @{ lilypad = $sharedIdentity.fingerprint; admin = $adapterIdentity.fingerprint }
    $manifest = @{ schemaVersion = 2; kind = 'seraph-android-server-kit'; version = $Version; target = $Target; goVersion = $goVersion; artifacts = $artifacts; sharedBackend = $sharedIdentity; sourceFingerprints = $sourceHashes; sourceFingerprintAlgorithm = $sharedIdentity.algorithm; clientProgramRegistrySha256 = $programRegistryHash; tests = @{ adminVet = 'passed'; adminTests = 'passed'; postgresIntegration = 'not run'; phoneServices = 'not run'; gameplay = 'not run' }; containsAccounts = $false; containsMasterData = $false }
    $manifestText = ($manifest | ConvertTo-Json -Depth 8) + "`n"
    [System.IO.File]::WriteAllText((Join-Path $buildRoot 'manifest.json'), $manifestText, (New-Object System.Text.UTF8Encoding($false)))
    Write-Output "Built isolated server kit: $buildRoot"
    Write-Output ($artifacts | ConvertTo-Json -Depth 5)
} finally {
    foreach ($environmentName in $environmentNames) { [Environment]::SetEnvironmentVariable($environmentName, $savedEnvironment[$environmentName], 'Process') }
}
