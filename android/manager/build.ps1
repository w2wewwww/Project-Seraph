[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$ToolchainRoot,
    [Parameter(Mandatory)][string]$OutputRoot,
    [string]$KeyRoot = 'E:\seraph-build-cache\android-keys',
    [Parameter(Mandatory)][int]$VersionCode,
    [Parameter(Mandatory)][string]$VersionName,
    [string]$NativeRuntimeTar = 'E:\seraph-build-cache\android-builds\postgres-runtime-minimal.tar',
    [string]$PostgresModuleRoot = 'E:\seraph-build-cache\android-builds\postgres-deb-data\data\data\com.termux\files\usr\lib\postgresql',
    [Parameter(Mandatory)][string]$ServerBundle,
    [Parameter(Mandatory)][string]$MasterTar,
    [string]$GoExecutable = 'E:\seraph-build-cache\go-mod\golang.org\toolchain@v0.0.1-go1.26.6.windows-amd64\bin\go.exe',
    [string]$GoCacheDirectory = 'E:\seraph-build-cache\go-cache',
    [string]$GoModCacheDirectory = 'E:\seraph-build-cache\go-mod',
    [string]$KernelSuDaemon = 'E:\seraph-build-cache\android-builds\ksud-kernelsu-v3.3.1-aarch64',
    [string[]]$ClientAdapterRoots = @(),
    [string]$ClientTemplateRoot = 'E:\seraph-build-cache\android-client-template-current',
    [Parameter(Mandatory)][string]$RepairIdentityPath,
    [Parameter(Mandatory)][string]$RepairVaultBinary
)
$ErrorActionPreference = 'Stop'
if ($VersionCode -lt 1 -or $VersionName -notmatch '^[0-9]+\.[0-9]+\.[0-9]+$') { throw 'VersionCode must be positive and VersionName must be semver-like' }
$androidRoot = Split-Path -Parent $PSScriptRoot
. (Join-Path (Split-Path -Parent $androidRoot) 'scripts/SharedServer.ps1')
$serverManifest = Assert-SeraphServerBundle -Bundle $ServerBundle -Target 'android-arm64'
$managerIdentity = Get-SeraphSourceIdentity -Root $PSScriptRoot -Module 'manager'
$updateCoreRoot = Join-Path $androidRoot 'update-core'
$updateCoreIdentity = Get-SeraphSourceIdentity -Root $updateCoreRoot -Module 'manager'
$programRegistry = Join-Path $androidRoot 'client-profiles/programs.json'
$programRegistryHash = (Get-FileHash -LiteralPath $programRegistry -Algorithm SHA256).Hash.ToLowerInvariant()
$brokerIdentity = Get-SeraphSourceIdentity -Root (Join-Path $androidRoot 'resource-bridge') -Module 'resource-bridge'
$lock = Get-Content (Join-Path $androidRoot 'toolchain.lock.json') -Raw | ConvertFrom-Json
$buildTools = Join-Path $ToolchainRoot (($lock.components | Where-Object name -eq 'build-tools').destination)
$platform = Join-Path $ToolchainRoot (($lock.components | Where-Object name -eq 'platform').destination)
$jdk = Join-Path $ToolchainRoot 'jdk'
$aapt2 = Join-Path $buildTools 'aapt2.exe'; $d8 = Join-Path $buildTools 'd8.bat'; $zipalign = Join-Path $buildTools 'zipalign.exe'; $apksigner = Join-Path $buildTools 'apksigner.bat'; $androidJar = Join-Path $platform 'android.jar'; $javac = Join-Path $jdk 'bin\javac.exe'
$clang = Join-Path $ToolchainRoot 'sdk\ndk\30.0.16248370\toolchains\llvm\prebuilt\windows-x86_64\bin\clang.exe'
$readelf = Join-Path $ToolchainRoot 'sdk\ndk\30.0.16248370\toolchains\llvm\prebuilt\windows-x86_64\bin\llvm-readelf.exe'
foreach ($path in @($aapt2,$d8,$zipalign,$apksigner,$androidJar,$javac,$clang,$readelf,$GoExecutable)) { if (-not (Test-Path -LiteralPath $path)) { throw "Missing Android tool: $path" } }
$expectedKernelSuHash = '049491e2b4cc0a6c913d3920cb90b8c94c9e8ca96c0ee92818293304973bfb1b'
if (-not (Test-Path -LiteralPath $KernelSuDaemon -PathType Leaf)) {
    $kernelSuDirectory = Split-Path -Parent ([IO.Path]::GetFullPath($KernelSuDaemon))
    New-Item -ItemType Directory -Force -Path $kernelSuDirectory | Out-Null
    & curl.exe -fL --retry 3 --retry-all-errors --connect-timeout 15 --max-time 180 `
        'https://github.com/tiann/KernelSU/releases/download/v3.3.1/ksud-aarch64-linux-android' `
        -o $KernelSuDaemon
    if ($LASTEXITCODE -ne 0) { throw 'Could not download the pinned KernelSU v3.3.1 ksud helper' }
}
$kernelSuHash = (Get-FileHash -LiteralPath $KernelSuDaemon -Algorithm SHA256).Hash.ToLowerInvariant()
if ($kernelSuHash -ne $expectedKernelSuHash) { throw "KernelSU ksud SHA-256 mismatch: $kernelSuHash" }
$kernelSuElf = @(& $readelf -h -l $KernelSuDaemon)
if ($LASTEXITCODE -ne 0 -or -not (($kernelSuElf -join "`n") -match 'Machine:\s+AArch64')) { throw 'KernelSU ksud is not a valid Android ARM64 ELF' }
$kernelSuLoadSegments = @($kernelSuElf | Where-Object { $_ -match '^\s*LOAD\s+' })
if ($kernelSuLoadSegments.Count -lt 2) { throw 'KernelSU ksud has no valid ELF load segments' }
foreach ($segment in $kernelSuLoadSegments) {
    $alignment = [Convert]::ToInt32(($segment -split '\s+')[-1].Substring(2), 16)
    if ($alignment -lt 16384) { throw "KernelSU ksud load segment is not 16 KiB aligned: $segment" }
}
$output = [IO.Path]::GetFullPath($OutputRoot); if (Test-Path $output) { throw "Output directory already exists: $output" }
$stage = Join-Path $output 'stage'; $classes = Join-Path $stage 'classes'; $dex = Join-Path $stage 'dex'; $linked = Join-Path $stage 'linked'; New-Item -ItemType Directory -Force -Path $classes,$dex,$linked | Out-Null
$assets = Join-Path $stage 'assets'; New-Item -ItemType Directory -Force -Path $assets | Out-Null
# Package only apksig's signing/verification library, preserving the SDK's third-party notice.
Add-Type -AssemblyName System.IO.Compression.FileSystem
$apkSigSource = Join-Path $buildTools 'lib/apksigner.jar'
$apkSigCore = Join-Path $stage 'apksig-core.jar'
$apkSigInput = [IO.Compression.ZipFile]::OpenRead($apkSigSource)
$apkSigOutput = [IO.Compression.ZipFile]::Open($apkSigCore, [IO.Compression.ZipArchiveMode]::Create)
try {
    foreach ($entry in $apkSigInput.Entries) {
        if ($entry.FullName -notmatch '^com/android/apksig/.+\.class$') { continue }
        $copy = $apkSigOutput.CreateEntry($entry.FullName, [IO.Compression.CompressionLevel]::Optimal)
        $input = $entry.Open(); $destination = $copy.Open()
        try { $input.CopyTo($destination) } finally { $input.Dispose(); $destination.Dispose() }
    }
} finally { $apkSigOutput.Dispose(); $apkSigInput.Dispose() }
$apkSigHash = (Get-FileHash -LiteralPath $apkSigCore -Algorithm SHA256).Hash.ToLowerInvariant()
$adapterRows = @(); $adapterInputs = @{}
foreach ($adapterRoot in $ClientAdapterRoots) {
    $adapterPath = [IO.Path]::GetFullPath($adapterRoot)
    $adapterDocument = Get-Content -LiteralPath (Join-Path $adapterPath 'adapter.json') -Raw | ConvertFrom-Json
    $id = [string]$adapterDocument.programProfileId
    if ($id -notmatch '^[a-z0-9][a-z0-9.-]{1,63}$' -or $adapterInputs.ContainsKey($id) -or $adapterDocument.kind -ne 'seraph-local-client-adapter') { throw 'Invalid or duplicate client adapter input' }
    foreach ($item in Get-ChildItem -LiteralPath $adapterPath -Recurse -Force) {
        $relative = $item.FullName.Substring($adapterPath.Length + 1).Replace('\','/')
        if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
            ($item.PSIsContainer -and $relative -ne 'payloads') -or
            (-not $item.PSIsContainer -and $relative -notmatch '^(adapter\.json|payloads/[a-f0-9]{64})$')) { throw 'Client adapter contains an unapproved file or link' }
    }
    $adapterInputs[$id] = $adapterPath
    $adapterRows += @{programProfileId=$id;sha256=(Get-FileHash -LiteralPath (Join-Path $adapterPath 'adapter.json') -Algorithm SHA256).Hash.ToLowerInvariant()}
}
$adapterIndexPath = Join-Path $stage 'local-adapters-index.json'
Write-SeraphJsonAtomic -Path $adapterIndexPath -Value @{schemaVersion=1;adapters=@($adapterRows)}
$adapterIndexHash = (Get-FileHash -LiteralPath $adapterIndexPath -Algorithm SHA256).Hash.ToLowerInvariant()
$clientTemplatePath = [IO.Path]::GetFullPath($ClientTemplateRoot)
$clientTemplateIndex = Join-Path $clientTemplatePath 'index.json'
. (Join-Path $PSScriptRoot 'ClientTemplate.ps1')
$clientTemplateHash = (Assert-SeraphClientTemplate -Root $clientTemplatePath).sha256
$java = Get-ChildItem (Join-Path $PSScriptRoot 'src') -Filter '*.java' -Recurse -File | Select-Object -ExpandProperty FullName
$java += Get-ChildItem (Join-Path $updateCoreRoot 'src') -Filter '*.java' -Recurse -File | Select-Object -ExpandProperty FullName
$runtimeHash = (Get-FileHash -LiteralPath $NativeRuntimeTar -Algorithm SHA256).Hash.ToLowerInvariant()
$masterHash = (Get-FileHash -LiteralPath $MasterTar -Algorithm SHA256).Hash.ToLowerInvariant()
$assetRevision = $VersionName + '-' + $VersionCode + '-' + $managerIdentity.fingerprint + '-' + $updateCoreIdentity.fingerprint + '-' + $programRegistryHash + '-' + $adapterIndexHash + '-' + $apkSigHash + '-' + $serverManifest.sharedBackend.fingerprint + '-' + $serverManifest.sourceFingerprints.admin + '-' + $brokerIdentity.fingerprint + '-' + $runtimeHash + '-' + $masterHash
$assetRevision += '-' + $clientTemplateHash
# Durable recovery requires a complete, matching local identity and helper.
# These are explicit external build inputs, never a private checkpoint or key.
$repairIdentityInput = [IO.Path]::GetFullPath($RepairIdentityPath)
$repairVaultInput = [IO.Path]::GetFullPath($RepairVaultBinary)
if (-not (Test-Path -LiteralPath $repairIdentityInput -PathType Leaf) -or -not (Test-Path -LiteralPath $repairVaultInput -PathType Leaf)) { throw 'Matching recovery identity and helper binary are required.' }
$repairIdentityHash = (Get-FileHash -LiteralPath $repairIdentityInput -Algorithm SHA256).Hash.ToLowerInvariant()
$repairIdentity = Get-Content -LiteralPath $repairIdentityInput -Raw | ConvertFrom-Json
$repairHelperHash = (Get-FileHash -LiteralPath $repairVaultInput -Algorithm SHA256).Hash.ToLowerInvariant()
if ($repairIdentity.schemaVersion -ne 1 -or $repairIdentity.kitVersion -ne '2026.12.30-r1' -or $repairIdentity.clientTemplateSha256 -ne $clientTemplateHash -or $repairIdentity.repairHelperSha256 -ne $repairHelperHash) { throw 'Recovery identity/template/helper inputs do not match; no placeholder identity is generated.' }
$assetRevision += '-' + $repairIdentityHash + '-' + $repairHelperHash
$generatedJava = Join-Path $stage 'generated/org/seraph/manager/ManagerBuildInfo.java'
New-Item -ItemType Directory -Force -Path (Split-Path -Parent $generatedJava) | Out-Null
[IO.File]::WriteAllText($generatedJava, 'package org.seraph.manager; final class ManagerBuildInfo { static final String ASSET_VERSION = "' + $assetRevision + '"; static final String REPAIR_IDENTITY_SHA = "' + $repairIdentityHash + '"; private ManagerBuildInfo() {} }', (New-Object Text.UTF8Encoding($false)))
$java += $generatedJava
& $javac '-J-Duser.language=en' '-J-Duser.country=US' --release 8 -Xlint:-options -encoding UTF-8 -classpath ($androidJar + ';' + $apkSigCore) -d $classes $java; if ($LASTEXITCODE -ne 0) { throw 'Manager Java compilation failed' }
$savedJavaHome = $env:JAVA_HOME; $env:JAVA_HOME = $jdk
try { $classFiles = Get-ChildItem $classes -Filter '*.class' -Recurse -File | Select-Object -ExpandProperty FullName; & $d8 --release --min-api 24 --lib $androidJar --output $dex $classFiles $apkSigCore; if ($LASTEXITCODE -ne 0) { throw 'Manager DEX compilation failed' } } finally { $env:JAVA_HOME = $savedJavaHome }
$raw = Join-Path $stage 'unsigned-raw.apk'; & $aapt2 link -o $raw --manifest (Join-Path $PSScriptRoot 'AndroidManifest.xml') -I $androidJar --min-sdk-version 24 --target-sdk-version 36 --version-code $VersionCode --version-name $VersionName; if ($LASTEXITCODE -ne 0) { throw 'Manager APK resource link failed' }
$assetRoot = Join-Path $stage 'asset-source'; New-Item -ItemType Directory -Force -Path $assetRoot | Out-Null
Copy-Item -LiteralPath $programRegistry -Destination (Join-Path $assetRoot 'client-programs.json')
New-Item -ItemType Directory -Force -Path (Join-Path $assetRoot 'repair') | Out-Null
Copy-Item -LiteralPath $repairIdentityInput -Destination (Join-Path $assetRoot 'repair/identity.json')
Copy-Item -LiteralPath $clientTemplatePath -Destination (Join-Path $assetRoot 'client-template') -Recurse
if ((Assert-SeraphClientTemplate -Root (Join-Path $assetRoot 'client-template')).sha256 -ne $clientTemplateHash) { throw 'Client template changed while packaging' }
$localAdapters = Join-Path $assetRoot 'local-adapters'; New-Item -ItemType Directory -Force -Path $localAdapters | Out-Null
Copy-Item -LiteralPath $adapterIndexPath -Destination (Join-Path $localAdapters 'index.json')
foreach ($id in $adapterInputs.Keys) {
    Copy-Item -LiteralPath $adapterInputs[$id] -Destination (Join-Path $localAdapters $id) -Recurse
    if ((Get-FileHash -LiteralPath (Join-Path (Join-Path $localAdapters $id) 'adapter.json') -Algorithm SHA256).Hash.ToLowerInvariant() -ne ($adapterRows | Where-Object programProfileId -eq $id).sha256) { throw 'Client adapter changed while packaging' }
}
New-Item -ItemType Directory -Force -Path (Join-Path $assetRoot 'licenses') | Out-Null
Copy-Item -LiteralPath (Join-Path $buildTools 'NOTICE.txt') -Destination (Join-Path $assetRoot 'licenses/apksig-NOTICE.txt')
$registryDocument = Get-Content -LiteralPath $programRegistry -Raw | ConvertFrom-Json
Write-SeraphJsonAtomic -Path (Join-Path $assetRoot 'update-build.json') -Value @{
    schemaVersion = 1; kind = 'seraph-manager-updates'; updateProtocol = 1
    package = $registryDocument.package; signerSha256 = $registryDocument.signerSha256
    registrySha256 = $programRegistryHash; updateCoreFingerprint = $updateCoreIdentity.fingerprint
    localAdapterIndexSha256 = $adapterIndexHash; apkSigSha256 = $apkSigHash; localSyncProtocol = 1
    clientTemplateSha256 = $clientTemplateHash; localSyncMode = 'structural'
}
foreach ($required in @($NativeRuntimeTar, $MasterTar, (Join-Path $ServerBundle 'bin\lilypad-android-arm64'), (Join-Path $ServerBundle 'bin\seraph-admin-android-arm64'), (Join-Path $ServerBundle 'bin\seraph-supervisor-android-arm64'), (Join-Path $ServerBundle 'bin\seraph-master-android-arm64'))) {
    if (-not (Test-Path -LiteralPath $required -PathType Leaf)) { throw "Missing native manager input: $required" }
}
$runtimeStage = Join-Path $stage 'runtime'; New-Item -ItemType Directory -Force -Path $runtimeStage | Out-Null
& tar -xf $NativeRuntimeTar -C $runtimeStage; if ($LASTEXITCODE -ne 0) { throw 'PostgreSQL runtime extraction failed' }
Copy-Item -LiteralPath $repairVaultInput -Destination (Join-Path $runtimeStage 'bin/seraph-repair-vault')
# PostgreSQL 16 resolves its share directory from compile-time install paths.
# Give the packaged Android binaries a short, stable app-private share path;
# NativeServerService creates that path as a symlink to its extracted runtime.
$postgresOldShare = [Text.Encoding]::ASCII.GetBytes('/data/data/com.termux/files/usr/share/postgresql')
$postgresNewShare = [Text.Encoding]::ASCII.GetBytes('/data/user/0/org.seraph.manager/files/pg')
if ($postgresNewShare.Length -gt $postgresOldShare.Length) { throw 'Android PostgreSQL share path exceeds the linked prefix length' }
foreach ($postgresTool in @('initdb','postgres','pg_ctl','createdb','psql','pg_isready')) {
    $postgresPath = Join-Path (Join-Path $runtimeStage 'bin') $postgresTool
    $postgresBytes = [IO.File]::ReadAllBytes($postgresPath)
    $replaced = 0
    for ($i = 0; $i -le $postgresBytes.Length - $postgresOldShare.Length; $i++) {
        $match = $true
        for ($j = 0; $j -lt $postgresOldShare.Length; $j++) { if ($postgresBytes[$i + $j] -ne $postgresOldShare[$j]) { $match = $false; break } }
        if (-not $match) { continue }
        [Array]::Copy($postgresNewShare, 0, $postgresBytes, $i, $postgresNewShare.Length)
        [Array]::Clear($postgresBytes, $i + $postgresNewShare.Length, $postgresOldShare.Length - $postgresNewShare.Length)
        $replaced++
    }
    if ($replaced -eq 0) { throw "PostgreSQL share prefix not found in $postgresTool" }
    [IO.File]::WriteAllBytes($postgresPath, $postgresBytes)
}
# libandroid-shmem from Termux implements SysV IPC with an ashmem descriptor
# and a UNIX socket rooted at the Termux prefix.  That helper is not suitable
# for a standalone APK: the socket/key path is unavailable and shmget can
# retry forever.  Build the small app-private implementation shipped with
# this manager instead.  It uses SERAPH_SHMEM_DIR and ordinary MAP_SHARED
# files, so no system /tmp, /dev/shm, readlink or symlink is consulted.
$shmemSource = Join-Path $PSScriptRoot 'native\android_shmem.c'
if (-not (Test-Path -LiteralPath $shmemSource -PathType Leaf)) { throw "Missing Android shared-memory source: $shmemSource" }
$shmemPath = Join-Path (Join-Path $runtimeStage 'lib') 'libandroid-shmem.so'
$shmemArgs = @('--target=aarch64-linux-android24','-fPIC','-shared','-O2','-Wall','-Wextra','-Werror','-Wno-unused-parameter','-Wl,-soname,libandroid-shmem.so','-Wl,-z,max-page-size=16384','-Wl,-z,common-page-size=16384','-o',$shmemPath,$shmemSource)
& $clang @shmemArgs
if ($LASTEXITCODE -ne 0) { throw 'Android shared-memory compatibility library compilation failed' }
$dropuidSource = Join-Path $PSScriptRoot 'native\dropuid.c'
$dropuidPath = Join-Path $stage 'ksu-host\dropuid'
New-Item -ItemType Directory -Force -Path (Split-Path -Parent $dropuidPath) | Out-Null
if (-not (Test-Path -LiteralPath $dropuidSource -PathType Leaf)) { throw "Missing KernelSU host credential helper source: $dropuidSource" }
$dropuidArgs = @('--target=aarch64-linux-android24','-fPIE','-pie','-O2','-Wall','-Wextra','-Werror','-Wl,-z,max-page-size=16384','-Wl,-z,common-page-size=16384','-o',$dropuidPath,$dropuidSource)
& $clang @dropuidArgs
if ($LASTEXITCODE -ne 0) { throw 'KernelSU host credential helper compilation failed' }
New-Item -ItemType Directory -Force -Path (Join-Path $assetRoot 'ksu-host') | Out-Null
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'ksu-host\module.prop') -Destination (Join-Path $assetRoot 'ksu-host\module.prop')
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'ksu-host\service.sh') -Destination (Join-Path $assetRoot 'ksu-host\service.sh')
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'ksu-host\host.sh') -Destination (Join-Path $assetRoot 'ksu-host\host.sh')
Copy-Item -LiteralPath $dropuidPath -Destination (Join-Path $assetRoot 'ksu-host\dropuid')
Copy-Item -LiteralPath (Join-Path $ServerBundle 'bin\lilypad-android-arm64') -Destination (Join-Path $runtimeStage 'bin\lilypad-android-arm64')
Copy-Item -LiteralPath (Join-Path $ServerBundle 'bin\seraph-admin-android-arm64') -Destination (Join-Path $runtimeStage 'bin\seraph-admin-android-arm64')
Copy-Item -LiteralPath (Join-Path $ServerBundle 'bin\seraph-supervisor-android-arm64') -Destination (Join-Path $runtimeStage 'bin\seraph-supervisor-android-arm64')
Copy-Item -LiteralPath (Join-Path $ServerBundle 'bin\seraph-master-android-arm64') -Destination (Join-Path $runtimeStage 'bin\seraph-master-android-arm64')
Write-SeraphJsonAtomic -Path (Join-Path $assetRoot 'backend-build.json') -Value @{
    schemaVersion = 1; kind = 'seraph-manager-backend'; version = $serverManifest.version
    sharedBackend = $serverManifest.sharedBackend; sourceFingerprints = $serverManifest.sourceFingerprints
    artifacts = $serverManifest.artifacts; sdkAdapter = 'android'
}
New-Item -ItemType Directory -Force -Path (Join-Path $assetRoot 'licenses') | Out-Null
Copy-Item -LiteralPath (Join-Path $ServerBundle 'licenses') -Destination (Join-Path $assetRoot 'licenses/backend') -Recurse
$masterStage = Join-Path $stage 'master'; New-Item -ItemType Directory -Force -Path $masterStage | Out-Null
& tar -xzf $MasterTar -C $masterStage; if ($LASTEXITCODE -ne 0) { throw 'Master data extraction failed' }
Copy-Item -LiteralPath (Join-Path $masterStage 'server-master') -Destination (Join-Path $assetRoot 'master') -Recurse
Copy-Item -LiteralPath (Join-Path $runtimeStage 'bin') -Destination (Join-Path $assetRoot 'bin') -Recurse
Copy-Item -LiteralPath (Join-Path $runtimeStage 'lib') -Destination (Join-Path $assetRoot 'lib') -Recurse
Copy-Item -LiteralPath (Join-Path $runtimeStage 'share') -Destination (Join-Path $assetRoot 'share') -Recurse
$resourceBridgeRoot = Join-Path $androidRoot 'resource-bridge'
$resourceDaemon = Join-Path $stage 'seraph-resource-daemon-android-arm64'
$goEnvironmentNames = @('GOOS','GOARCH','CGO_ENABLED','GOENV','GOTOOLCHAIN','GOMAXPROCS','GOCACHE','GOMODCACHE')
$savedGoEnvironment = @{}
foreach ($environmentName in $goEnvironmentNames) { $savedGoEnvironment[$environmentName] = [Environment]::GetEnvironmentVariable($environmentName, 'Process') }
Push-Location $resourceBridgeRoot
try {
    $env:GOENV = 'off'; $env:GOTOOLCHAIN = 'local'; $env:GOMAXPROCS = '4'
    $env:GOCACHE = [IO.Path]::GetFullPath($GoCacheDirectory); $env:GOMODCACHE = [IO.Path]::GetFullPath($GoModCacheDirectory)
    $env:GOOS = 'android'; $env:GOARCH = 'arm64'; $env:CGO_ENABLED = '0'
    & $GoExecutable build -p 2 -mod=readonly -trimpath -buildvcs=false -ldflags '-s -w' -o $resourceDaemon ./cmd/seraph-resource-daemon
    if ($LASTEXITCODE -ne 0) { throw 'Android Root resource broker build failed' }
} finally {
    Pop-Location
    foreach ($environmentName in $goEnvironmentNames) { [Environment]::SetEnvironmentVariable($environmentName, $savedGoEnvironment[$environmentName], 'Process') }
}
$resourceAsset = Join-Path $assetRoot 'resource\seraph-resource-daemon-android-arm64'
New-Item -ItemType Directory -Force -Path (Split-Path -Parent $resourceAsset) | Out-Null
Copy-Item -LiteralPath $resourceDaemon -Destination $resourceAsset
# PostgreSQL's core runtime package keeps loadable server modules in a
# separate lib/postgresql directory.  initdb executes dict_snowball during
# post-bootstrap initialization, so package those ARM64 modules alongside the
# private runtime and expose them through PostgreSQL's $libdir lookup.
$postgresModuleSource = [IO.Path]::GetFullPath($PostgresModuleRoot)
if (-not (Test-Path -LiteralPath $postgresModuleSource -PathType Container)) { throw "Missing PostgreSQL module directory: $postgresModuleSource" }
Copy-Item -LiteralPath $postgresModuleSource -Destination (Join-Path $assetRoot 'lib/postgresql') -Recurse
# PostgreSQL records the pkglibdir at build time.  Keep the replacement within
# the original string slot and point it at a short private symlink created by
# NativeServerService.  This is used during initdb's bootstrap before the
# generated postgresql.conf exists.
$postgresOldModule = [Text.Encoding]::ASCII.GetBytes('/data/data/com.termux/files/usr/lib/postgresql')
$postgresNewModule = [Text.Encoding]::ASCII.GetBytes('/data/user/0/org.seraph.manager/files/s/p')
foreach ($postgresTool in @('initdb','postgres','pg_ctl','createdb','psql','pg_isready')) {
    $postgresPath = Join-Path (Join-Path $runtimeStage 'bin') $postgresTool
    $postgresBytes = [IO.File]::ReadAllBytes($postgresPath); $replaced = 0
    for ($i = 0; $i -le $postgresBytes.Length - $postgresOldModule.Length; $i++) {
        $match = $true
        for ($j = 0; $j -lt $postgresOldModule.Length; $j++) { if ($postgresBytes[$i + $j] -ne $postgresOldModule[$j]) { $match = $false; break } }
        if (-not $match) { continue }
        [Array]::Copy($postgresNewModule, 0, $postgresBytes, $i, $postgresNewModule.Length)
        [Array]::Clear($postgresBytes, $i + $postgresNewModule.Length, $postgresOldModule.Length - $postgresNewModule.Length)
        $replaced++
    }
    if ($replaced -eq 0) { throw "PostgreSQL module path not found in $postgresTool" }
    [IO.File]::WriteAllBytes($postgresPath, $postgresBytes)
}
$assetManifest = @('repair/identity.json','backend-build.json','client-programs.json','update-build.json','bin/lilypad-android-arm64','bin/seraph-admin-android-arm64','bin/seraph-supervisor-android-arm64','bin/seraph-master-android-arm64','resource/seraph-resource-daemon-android-arm64','ksu-host/module.prop','ksu-host/service.sh','ksu-host/host.sh','ksu-host/dropuid')
$assetManifest += Get-ChildItem -LiteralPath (Join-Path $assetRoot 'client-template') -File | ForEach-Object { 'client-template/' + $_.Name }
$assetManifest += Get-ChildItem -LiteralPath $localAdapters -File -Recurse | ForEach-Object { 'local-adapters/' + $_.FullName.Substring($localAdapters.Length + 1).Replace('\','/') }
$assetManifest += Get-ChildItem -LiteralPath (Join-Path $assetRoot 'licenses') -File -Recurse | ForEach-Object { 'licenses/' + $_.FullName.Substring((Join-Path $assetRoot 'licenses').Length + 1).Replace('\','/') }
$assetManifest += Get-ChildItem -LiteralPath (Join-Path $assetRoot 'bin') -File | Where-Object Name -notin @('lilypad-android-arm64','seraph-admin-android-arm64','seraph-supervisor-android-arm64','seraph-master-android-arm64') | ForEach-Object { 'bin/' + $_.Name }
$assetManifest += Get-ChildItem -LiteralPath (Join-Path $assetRoot 'lib') -File -Recurse | ForEach-Object { 'lib/' + $_.FullName.Substring((Join-Path $assetRoot 'lib').Length + 1).Replace('\','/') }
$assetManifest += Get-ChildItem -LiteralPath (Join-Path $assetRoot 'share') -File -Recurse | ForEach-Object { 'share/' + $_.FullName.Substring((Join-Path $assetRoot 'share').Length + 1).Replace('\','/') }
$assetManifest += Get-ChildItem -LiteralPath (Join-Path $assetRoot 'master') -File -Recurse | ForEach-Object { 'master/' + $_.FullName.Substring((Join-Path $assetRoot 'master').Length + 1).Replace('\','/') }
$assetManifest | Set-Content -LiteralPath (Join-Path $assetRoot 'asset-manifest.txt') -Encoding ascii
$manifestBytes = [Text.Encoding]::UTF8.GetBytes(($assetManifest -join "`n") + "`n"); [IO.File]::WriteAllBytes((Join-Path $assetRoot 'asset-manifest.txt'), $manifestBytes)
$rawWithAssets = Join-Path $stage 'unsigned-with-assets.apk'; & $aapt2 link -o $rawWithAssets --manifest (Join-Path $PSScriptRoot 'AndroidManifest.xml') -I $androidJar -A $assetRoot --min-sdk-version 24 --target-sdk-version 36 --version-code $VersionCode --version-name $VersionName; if ($LASTEXITCODE -ne 0) { throw 'Manager APK resource link with native assets failed' }
$raw = $rawWithAssets
$unsigned = Join-Path $output 'unsigned.apk'; Copy-Item $raw $unsigned
Add-Type -AssemblyName System.IO.Compression.FileSystem
Add-Type -AssemblyName System.IO.Compression
$archive = [System.IO.Compression.ZipFile]::Open($unsigned, [System.IO.Compression.ZipArchiveMode]::Update)
try {
    # Windows aapt2 can emit backslashes inside nested asset member names.
    # Android AssetManager resolves the slash-separated manifest paths exactly.
    foreach ($assetEntry in @($archive.Entries)) {
        $canonicalName = $assetEntry.FullName.Replace('\','/')
        if ($canonicalName -eq $assetEntry.FullName) { continue }
        if ($archive.GetEntry($canonicalName)) { throw ('Duplicate normalized APK path: ' + $canonicalName) }
        $content = New-Object IO.MemoryStream
        $input = $assetEntry.Open()
        try { $input.CopyTo($content) } finally { $input.Dispose() }
        $normalizedEntry = $archive.CreateEntry($canonicalName, [IO.Compression.CompressionLevel]::Optimal)
        $normalizedEntry.LastWriteTime = $assetEntry.LastWriteTime
        $destination = $normalizedEntry.Open()
        try { $content.Position = 0; $content.CopyTo($destination) } finally { $destination.Dispose(); $content.Dispose() }
        $assetEntry.Delete()
    }
    $nativeBinStage = Join-Path $stage 'native-lib'; New-Item -ItemType Directory -Force -Path $nativeBinStage | Out-Null
    foreach ($nativeBinary in (Get-ChildItem -LiteralPath (Join-Path $runtimeStage 'bin') -File)) {
        $entry = $archive.CreateEntry(('lib/arm64-v8a/lib' + $nativeBinary.Name + '.so'), [System.IO.Compression.CompressionLevel]::NoCompression)
        $input = [IO.File]::OpenRead($nativeBinary.FullName); $outputStream = $entry.Open(); $input.CopyTo($outputStream); $outputStream.Dispose(); $input.Dispose()
        $alias = $archive.CreateEntry(('lib/arm64-v8a/' + $nativeBinary.Name), [System.IO.Compression.CompressionLevel]::NoCompression)
        $input = [IO.File]::OpenRead($nativeBinary.FullName); $outputStream = $alias.Open(); $input.CopyTo($outputStream); $outputStream.Dispose(); $input.Dispose()
    }
    $ksudEntry = $archive.CreateEntry('lib/arm64-v8a/libseraph-ksud.so', [System.IO.Compression.CompressionLevel]::NoCompression)
    $input = [IO.File]::OpenRead($KernelSuDaemon); $outputStream = $ksudEntry.Open(); $input.CopyTo($outputStream); $outputStream.Dispose(); $input.Dispose()
    $entry = $archive.CreateEntry('classes.dex', [System.IO.Compression.CompressionLevel]::Optimal); $input = [IO.File]::OpenRead((Join-Path $dex 'classes.dex')); $outputStream = $entry.Open(); $input.CopyTo($outputStream); $outputStream.Dispose(); $input.Dispose()
} finally { $archive.Dispose() }
$alignedDir = Join-Path $output 'aligned'; $signedDir = Join-Path $output 'signed'; New-Item -ItemType Directory -Force -Path $alignedDir,$signedDir | Out-Null
$aligned = Join-Path $alignedDir 'seraph-manager.apk'; $signed = Join-Path $signedDir 'seraph-manager.apk'; & $zipalign -P 16 4 $unsigned $aligned; if ($LASTEXITCODE -ne 0) { throw 'Manager APK alignment failed' }
$keystore = Join-Path $KeyRoot 'seraph-android.p12'; $passwordFile = Join-Path $KeyRoot 'keystore-password.txt'; if (-not (Test-Path $keystore) -or -not (Test-Path $passwordFile)) { throw 'Existing Seraph signing key is required; run sign-apks.ps1 first' }
$savedJavaHome = $env:JAVA_HOME; $env:JAVA_HOME = $jdk
try { & $apksigner sign --ks $keystore --ks-key-alias seraph-android --ks-pass ("file:" + $passwordFile) --v4-signing-enabled false --out $signed $aligned; if ($LASTEXITCODE -ne 0) { throw 'Manager APK signing failed' }; & $zipalign -c -P 16 4 $signed; if ($LASTEXITCODE -ne 0) { throw 'Manager APK alignment verification failed' }; $cert = @(& $apksigner verify --print-certs $signed 2>&1 | Where-Object { $_ -match '^Signer #1 certificate SHA-256 digest:' }) } finally { $env:JAVA_HOME = $savedJavaHome }
if ($cert.Count -ne 1) { throw 'Manager APK certificate was not found' }; $certDigest = ([string]$cert[0]).Split(':',2)[1].Trim(); $hash = (Get-FileHash $signed -Algorithm SHA256).Hash.ToLowerInvariant()
if ($certDigest -ne $registryDocument.signerSha256) { throw 'Manager signing identity does not match the update trust registry' }
Assert-SeraphServerBundle -Bundle $ServerBundle -Target 'android-arm64' | Out-Null
if ((Get-SeraphSourceIdentity -Root $PSScriptRoot -Module 'manager').fingerprint -ne $managerIdentity.fingerprint -or
    (Get-SeraphSourceIdentity -Root $updateCoreRoot -Module 'manager').fingerprint -ne $updateCoreIdentity.fingerprint -or
    (Get-FileHash -LiteralPath $programRegistry -Algorithm SHA256).Hash.ToLowerInvariant() -ne $programRegistryHash -or
    (Get-SeraphSourceIdentity -Root $resourceBridgeRoot -Module 'resource-bridge').fingerprint -ne $brokerIdentity.fingerprint) { throw 'Manager or resource broker source changed during packaging.' }
@{schemaVersion=2;package='org.seraph.manager';versionCode=$VersionCode;versionName=$VersionName;apk=$signed;sha256=$hash;certificateSha256=$certDigest;assetRevision=$assetRevision;clientTemplateRoot=$clientTemplatePath;clientTemplateSha256=$clientTemplateHash;localSyncMode='structural';sharedBackend=$serverManifest.sharedBackend;serverArtifacts=$serverManifest.artifacts;sourceFingerprints=@{manager=$managerIdentity.fingerprint;resourceBroker=$brokerIdentity.fingerprint;androidSdk=$serverManifest.sourceFingerprints.admin};rootHelper='KernelSU ksud v3.3.1';rootHelperSha256=$kernelSuHash;networkPolicy='external network unrestricted; official CDN direct';gameOrigin='http://127.0.0.1:18443';adminOrigin='http://127.0.0.1:18767'} | ConvertTo-Json -Depth 8 | Set-Content (Join-Path $output 'manifest.json') -Encoding utf8
Copy-Item $signed (Join-Path $output 'seraph-manager.apk'); Get-Content (Join-Path $output 'manifest.json')
