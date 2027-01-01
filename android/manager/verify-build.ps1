[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Apk,
    [string]$ToolchainRoot = 'E:\seraph-build-cache\android-toolchain'
)
$ErrorActionPreference = 'Stop'
. (Join-Path (Split-Path -Parent (Split-Path -Parent $PSScriptRoot)) 'scripts/SharedServer.ps1')
$apkPath = [IO.Path]::GetFullPath($Apk)
if (-not (Test-Path -LiteralPath $apkPath -PathType Leaf)) { throw "APK not found: $apkPath" }
$jdk = Join-Path $ToolchainRoot 'jdk'
$signer = Join-Path $ToolchainRoot 'sdk\build-tools\36.0.0\apksigner.bat'
$zipalign = Join-Path $ToolchainRoot 'sdk\build-tools\36.0.0\zipalign.exe'
foreach ($path in @($jdk, $signer, $zipalign)) { if (-not (Test-Path -LiteralPath $path)) { throw "Missing verification input: $path" } }
$savedJavaHome = $env:JAVA_HOME
$savedPath = $env:PATH
try {
    $env:JAVA_HOME = $jdk
    $env:PATH = (Join-Path $jdk 'bin') + ';' + $savedPath
    $signerReport = @(& $signer verify --verbose --print-certs $apkPath)
    $signerReport | Write-Output
    if ($LASTEXITCODE -ne 0) { throw 'APK signature verification failed' }
    & $zipalign -c -P 16 4 $apkPath
    if ($LASTEXITCODE -ne 0) { throw 'APK 16 KiB alignment verification failed' }
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $archive = [IO.Compression.ZipFile]::OpenRead($apkPath)
    try {
        if (@($archive.Entries | Where-Object { $_.FullName.Contains('\') }).Count -gt 0) { throw 'APK contains Windows asset paths that Android cannot resolve.' }
        $assetList = $archive.GetEntry('assets/asset-manifest.txt')
        if (-not $assetList) { throw 'APK asset manifest is missing.' }
        $assetReader = New-Object IO.StreamReader($assetList.Open())
        try { $assetNames = @($assetReader.ReadToEnd().Split("`n") | ForEach-Object { $_.Trim() } | Where-Object { $_ }) } finally { $assetReader.Dispose() }
        foreach ($assetName in $assetNames) { if (-not $archive.GetEntry('assets/' + $assetName)) { throw ('APK asset manifest member is missing: ' + $assetName) } }
        $registryEntry = $archive.GetEntry('assets/client-programs.json'); $updateEntry = $archive.GetEntry('assets/update-build.json')
        if (-not $registryEntry -or -not $updateEntry) { throw 'APK has no client update protocol identity' }
        $updateReader = New-Object IO.StreamReader($updateEntry.Open())
        try { $updateBuild = $updateReader.ReadToEnd() | ConvertFrom-Json } finally { $updateReader.Dispose() }
        $registryStream = $registryEntry.Open(); $registrySha = [Security.Cryptography.SHA256]::Create()
        try { $registryActual = ([BitConverter]::ToString($registrySha.ComputeHash($registryStream))).Replace('-', '').ToLowerInvariant() }
        finally { $registrySha.Dispose(); $registryStream.Dispose() }
        $androidRoot = Split-Path -Parent $PSScriptRoot
        $registryExpected = (Get-FileHash -LiteralPath (Join-Path $androidRoot 'client-profiles/programs.json') -Algorithm SHA256).Hash.ToLowerInvariant()
        $updateCore = Get-SeraphSourceIdentity -Root (Join-Path $androidRoot 'update-core') -Module 'manager'
        $managerSource = Get-SeraphSourceIdentity -Root $PSScriptRoot -Module 'manager'
        $certificates = @($signerReport | Where-Object { $_ -match '^Signer #1 certificate SHA-256 digest:' })
        if ($updateBuild.kind -ne 'seraph-manager-updates' -or $updateBuild.updateProtocol -ne 1 -or
            $updateBuild.package -ne 'com.heavenburnsred.seraph' -or $registryActual -ne $registryExpected -or
            $updateBuild.registrySha256 -ne $registryActual -or $updateBuild.updateCoreFingerprint -ne $updateCore.fingerprint -or
            $certificates.Count -ne 1 -or ([string]$certificates[0]).Split(':',2)[1].Trim() -ne $updateBuild.signerSha256) { throw 'APK client update trust/registry/shared-core identity does not match source' }
        $runtimeIdentity = '-' + $managerSource.fingerprint + '-' + $updateCore.fingerprint + '-' + $registryExpected + '-'
        $runtimeIdentityFound = $false
        foreach ($dexEntry in @($archive.Entries | Where-Object { $_.FullName -match '^classes(?:[2-9]|[1-9][0-9]+)?\.dex$' })) {
            $dexStream = $dexEntry.Open(); $dexBytes = New-Object IO.MemoryStream
            try {
                $dexStream.CopyTo($dexBytes)
                if ([Text.Encoding]::ASCII.GetString($dexBytes.ToArray()).IndexOf($runtimeIdentity, [StringComparison]::Ordinal) -ge 0) { $runtimeIdentityFound = $true }
            } finally { $dexBytes.Dispose(); $dexStream.Dispose() }
        }
        if (-not $runtimeIdentityFound) { throw 'APK manager runtime source identity does not match current source; rebuild after source or README changes' }
        $indexEntry = $archive.GetEntry('assets/local-adapters/index.json')
        if (-not $indexEntry -or $updateBuild.localSyncProtocol -ne 1) { throw 'APK local client synchronization identity is missing' }
        $indexStream = $indexEntry.Open(); $indexBytes = New-Object IO.MemoryStream
        try { $indexStream.CopyTo($indexBytes); $indexRaw = $indexBytes.ToArray() } finally { $indexStream.Dispose(); $indexBytes.Dispose() }
        $indexSha = [Security.Cryptography.SHA256]::Create()
        try { $indexActual = ([BitConverter]::ToString($indexSha.ComputeHash($indexRaw))).Replace('-','').ToLowerInvariant() } finally { $indexSha.Dispose() }
        if ($indexActual -ne $updateBuild.localAdapterIndexSha256) { throw 'APK local adapter index fingerprint mismatch' }
        $adapterIndex = [Text.Encoding]::UTF8.GetString($indexRaw) | ConvertFrom-Json
        $registrySource = Get-Content -LiteralPath (Join-Path $androidRoot 'client-profiles/programs.json') -Raw | ConvertFrom-Json
        $adapterNames = New-Object 'Collections.Generic.HashSet[string]'
        $adapterIds = New-Object 'Collections.Generic.HashSet[string]'
        $adapterNames.Add('assets/local-adapters/index.json') | Out-Null
        foreach ($row in $adapterIndex.adapters) {
            $id = [string]$row.programProfileId
            if ($id -notmatch '^[a-z0-9][a-z0-9.-]{1,63}$' -or -not $adapterIds.Add($id)) { throw 'APK local adapter program identity' }
            $prefix = 'assets/local-adapters/' + $id + '/'; $headerName = $prefix + 'adapter.json'; $adapterNames.Add($headerName) | Out-Null
            $headerEntry = $archive.GetEntry($headerName)
            if (-not $headerEntry -or $headerEntry.Length -gt 1048576) { throw 'APK local adapter header missing or oversized' }
            $stream = $headerEntry.Open(); $memory = New-Object IO.MemoryStream
            try { $stream.CopyTo($memory); $raw = $memory.ToArray() } finally { $stream.Dispose(); $memory.Dispose() }
            $sha = [Security.Cryptography.SHA256]::Create()
            try { $actual = ([BitConverter]::ToString($sha.ComputeHash($raw))).Replace('-','').ToLowerInvariant() } finally { $sha.Dispose() }
            if ($actual -ne $row.sha256) { throw 'APK local adapter header hash mismatch' }
            $adapter = [Text.Encoding]::UTF8.GetString($raw) | ConvertFrom-Json
            if ($adapter.programProfileId -ne $id -or $adapter.package -ne 'com.heavenburnsred.seraph' -or $adapter.sourcePackage -ne 'com.heavenburnsred') { throw 'APK local adapter identity mismatch' }
            if ([string]$adapter.fingerprint.il2cppSha256 -notmatch '^[a-f0-9]{64}$' -or [string]$adapter.fingerprint.metadataSha256 -notmatch '^[a-f0-9]{64}$') { throw 'APK local adapter fingerprint format' }
            foreach ($source in $adapter.sources) {
                foreach ($payload in @($source.replacements) + @($source.additions)) {
                    if ($payload.asset -notmatch '^payloads/[a-f0-9]{64}$' -or $payload.bytes -le 0 -or $payload.bytes -gt 67108864) { throw 'APK local adapter payload boundary' }
                    $name = $prefix + $payload.asset; $adapterNames.Add($name) | Out-Null; $entry = $archive.GetEntry($name)
                    if (-not $entry -or $entry.Length -ne $payload.bytes) { throw 'APK local adapter payload missing or wrong size' }
                    $stream = $entry.Open(); $sha = [Security.Cryptography.SHA256]::Create()
                    try { $actual = ([BitConverter]::ToString($sha.ComputeHash($stream))).Replace('-','').ToLowerInvariant() }
                    finally { $sha.Dispose(); $stream.Dispose() }
                    if ($actual -ne $payload.sha256 -or $payload.asset -ne ('payloads/' + $actual)) { throw 'APK local adapter payload hash mismatch' }
                }
            }
        }
        foreach ($entry in $archive.Entries) { if ($entry.FullName.StartsWith('assets/local-adapters/') -and -not $adapterNames.Contains($entry.FullName)) { throw 'APK contains an unreferenced local adapter file' } }
        $templateEntry = $archive.GetEntry('assets/client-template/index.json')
        if (-not $templateEntry -or $templateEntry.Length -gt 16384 -or $updateBuild.localSyncMode -ne 'structural') { throw 'APK structural client template missing' }
        $templateStream = $templateEntry.Open(); $templateMemory = New-Object IO.MemoryStream
        try { $templateStream.CopyTo($templateMemory); $templateRaw = $templateMemory.ToArray() } finally { $templateMemory.Dispose(); $templateStream.Dispose() }
        $templateSha = [Security.Cryptography.SHA256]::Create()
        try { $templateDigest = ([BitConverter]::ToString($templateSha.ComputeHash($templateRaw))).Replace('-','').ToLowerInvariant() } finally { $templateSha.Dispose() }
        if ($templateDigest -ne $updateBuild.clientTemplateSha256) { throw 'APK client template index hash mismatch' }
        $template = [Text.Encoding]::UTF8.GetString($templateRaw) | ConvertFrom-Json
        $templateNames = New-Object 'Collections.Generic.HashSet[string]'
        if ($template.schemaVersion -ne 1 -or $template.kind -ne 'seraph-client-template' -or $template.entries.Count -ne 6) { throw 'APK client template schema' }
        foreach ($item in $template.entries) {
            if ($item.path -notmatch '^(profile\.json|launcher\.dex|THIRD_PARTY_NOTICES\.md|lib(seraph_bootstrap|shadowhook|shadowhook_nothing)\.so)$' -or -not $templateNames.Add([string]$item.path)) { throw 'APK client template payload path' }
            $member = $archive.GetEntry('assets/client-template/' + $item.path)
            if (-not $member -or $member.Length -ne $item.bytes) { throw 'APK client template payload size' }
            $input = $member.Open(); $digest = [Security.Cryptography.SHA256]::Create()
            try { $actual = ([BitConverter]::ToString($digest.ComputeHash($input))).Replace('-','').ToLowerInvariant() } finally { $digest.Dispose(); $input.Dispose() }
            if ($actual -ne $item.sha256) { throw 'APK client template payload hash mismatch' }
        }
        foreach ($member in $archive.Entries) {
            if ($member.FullName.StartsWith('assets/client-template/') -and $member.FullName -ne 'assets/client-template/index.json' -and
                -not $templateNames.Contains($member.FullName.Substring('assets/client-template/'.Length))) { throw 'APK client template contains unreferenced files' }
        }
        $entry = $archive.GetEntry('assets/backend-build.json')
        if (-not $entry) { throw 'APK has no unified backend identity.' }
        $reader = New-Object IO.StreamReader($entry.Open())
        try { $backend = $reader.ReadToEnd() | ConvertFrom-Json } finally { $reader.Dispose() }
        $shared = Get-SeraphSourceIdentity -Root (Resolve-SeraphSharedServerSource)
        if ($backend.kind -ne 'seraph-manager-backend' -or $backend.sharedBackend.fingerprint -ne $shared.fingerprint -or
            $backend.sharedBackend.algorithm -ne $shared.algorithm -or $backend.sdkAdapter -ne 'android') { throw 'APK backend identity does not match the current shared source and Android adapter.' }
        foreach ($role in @('lilypad', 'seraph-admin', 'seraph-supervisor', 'seraph-master')) {
            $name = $role + '-android-arm64'
            $expected = $backend.artifacts.PSObject.Properties[$name].Value.sha256
            foreach ($member in @(('assets/bin/' + $name), ('lib/arm64-v8a/lib' + $name + '.so'))) {
                $entry = $archive.GetEntry($member)
                if (-not $entry) { throw ('APK backend member is missing: ' + $member) }
                $stream = $entry.Open(); $sha = [Security.Cryptography.SHA256]::Create()
                try { $actual = ([BitConverter]::ToString($sha.ComputeHash($stream))).Replace('-', '').ToLowerInvariant() }
                finally { $sha.Dispose(); $stream.Dispose() }
                if ($actual -ne $expected) { throw ('APK backend member hash mismatch: ' + $member) }
            }
        }
    } finally { $archive.Dispose() }
    $hash = (Get-FileHash -LiteralPath $apkPath -Algorithm SHA256).Hash.ToLowerInvariant()
    [ordered]@{verified=$true;apk=$apkPath;sha256=$hash;alignmentBytes=16384;managerSourceFingerprint=$managerSource.fingerprint;updateCoreFingerprint=$updateCore.fingerprint;programRegistrySha256=$registryExpected;localAdapterProgramsVerified=$adapterIds.Count;localAdapterFilesVerified=$adapterNames.Count;sharedBackendFingerprint=$shared.fingerprint;backendMembersVerified=8;assetManifestEntriesVerified=$assetNames.Count;sdkAdapter='android'} | ConvertTo-Json
} finally {
    $env:JAVA_HOME = $savedJavaHome
    $env:PATH = $savedPath
}
