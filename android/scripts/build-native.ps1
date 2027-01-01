[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$ToolchainRoot,
    [Parameter(Mandatory)][string]$OutputRoot,
    [switch]$RuntimeInitObserver,
    [switch]$NativeEntryDiagnostics,
    [switch]$ResourceIOIntegration,
    [switch]$SdkOnly,
    [switch]$GameApiRedirect,
    [switch]$ApiRedirectBuildFixture,
    [switch]$VersionBuildFixture,
    [string]$ShadowHookSourceDir,
    [string]$BundleCacheProfileFile,
    [string]$BundleCacheProfileSha256,
    [string]$ProgramProfileId,
    [string]$ProgramDescription,
    [switch]$CandidateProfile,
    [string]$PythonExecutable = (Join-Path $env:USERPROFILE '.cache/codex-runtimes/codex-primary-runtime/dependencies/python/python.exe')
)
$ErrorActionPreference = 'Stop'
if ($RuntimeInitObserver -and [string]::IsNullOrWhiteSpace($ShadowHookSourceDir)) { throw 'RuntimeInitObserver requires the pinned official ShadowHook source directory' }
if (-not $RuntimeInitObserver -and -not [string]::IsNullOrWhiteSpace($ShadowHookSourceDir)) { throw 'Select RuntimeInitObserver when supplying ShadowHook source' }
if ($NativeEntryDiagnostics -and -not $RuntimeInitObserver) { throw 'NativeEntryDiagnostics requires RuntimeInitObserver' }
if ($SdkOnly -and -not $RuntimeInitObserver) { throw 'SdkOnly requires RuntimeInitObserver' }
if ($GameApiRedirect -and -not $SdkOnly) { throw 'GameApiRedirect requires SdkOnly, including its UID network boundary and initialization gate' }
if ($BundleCacheProfileFile -and (-not $GameApiRedirect -or $BundleCacheProfileSha256 -notmatch '^[a-f0-9]{64}$')) { throw 'Bundle cache profile requires game redirect and an explicit SHA256' }
if (-not $BundleCacheProfileFile -and $BundleCacheProfileSha256) { throw 'Bundle cache SHA256 requires an explicit profile file' }
$androidSourceRoot = Split-Path -Parent $PSScriptRoot
if ($ProgramDescription) {
    $description = Get-Content -LiteralPath $ProgramDescription -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($ProgramProfileId -and $ProgramProfileId -ne $description.id) { throw 'ProgramProfileId differs from its supplied description' }
    $ProgramProfileId = [string]$description.id
}
if ([string]::IsNullOrWhiteSpace($ProgramProfileId)) { $ProgramProfileId = (Get-Content -LiteralPath (Join-Path $androidSourceRoot 'client-profiles/programs.json') -Raw | ConvertFrom-Json).defaultProgramId }
if ($ProgramProfileId -notmatch '^[a-z0-9][a-z0-9.-]{1,63}$' -or $ProgramProfileId.Contains('..')) { throw 'Invalid client description ID' }
$toolLock = Get-Content -LiteralPath (Join-Path $androidSourceRoot 'toolchain.lock.json') -Raw | ConvertFrom-Json
$ndkPackage = $toolLock.components | Where-Object name -eq 'ndk'
$cmakePackage = $toolLock.components | Where-Object name -eq 'cmake'
$ndkRoot = Join-Path $ToolchainRoot $ndkPackage.destination
$cmakeBin = Join-Path (Join-Path $ToolchainRoot $cmakePackage.destination) 'bin'
$cmake = Join-Path $cmakeBin 'cmake.exe'
$ninja = Join-Path $cmakeBin 'ninja.exe'
$toolchainFile = Join-Path $ndkRoot 'build\cmake\android.toolchain.cmake'
foreach ($requiredInputPath in @($cmake, $ninja, $toolchainFile)) {
    if (-not (Test-Path -LiteralPath $requiredInputPath)) { throw "Missing native build tool: $requiredInputPath" }
}
$outputFull = [IO.Path]::GetFullPath($OutputRoot)
$nativeSource = Join-Path $androidSourceRoot 'native'
$nativeBuild = Join-Path $outputFull 'native-cmake'
New-Item -ItemType Directory -Path $outputFull -Force | Out-Null
$mappedSource = $androidSourceRoot.Replace('\','/')
$mappedTools = [IO.Path]::GetFullPath($ToolchainRoot).Replace('\','/')
$mappedOutput = $outputFull.Replace('\','/')
$compilerMaps = "-ffile-prefix-map=$mappedSource=/src/seraph -ffile-prefix-map=$mappedTools=/toolchain -ffile-prefix-map=$mappedOutput=/build -fdebug-compilation-dir=/build/native-cmake"
if ($RuntimeInitObserver) {
    $mappedShadowHook = [IO.Path]::GetFullPath($ShadowHookSourceDir).Replace('\','/')
    $compilerMaps += " -ffile-prefix-map=$mappedShadowHook=/deps/shadowhook-v2.0.1"
}
$observerOptions = @('-DSERAPH_RUNTIME_INIT_OBSERVER=OFF')
$entryOptions = @('-DSERAPH_TARGET_DIAGNOSTICS=ON', '-DSERAPH_NATIVE_ENTRY_DIAGNOSTICS=OFF')
if ($NativeEntryDiagnostics) { $entryOptions = @('-DSERAPH_TARGET_DIAGNOSTICS=ON', '-DSERAPH_NATIVE_ENTRY_DIAGNOSTICS=ON') }
$resourceOptions = @('-DSERAPH_RESOURCE_IO_INTEGRATION=OFF')
if ($ResourceIOIntegration) { $resourceOptions = @('-DSERAPH_RESOURCE_IO_INTEGRATION=ON') }
$sdkOptions = @('-DSERAPH_SDK_ONLY=OFF')
if ($SdkOnly) { $sdkOptions = @('-DSERAPH_SDK_ONLY=ON') }
$redirectOptions = @('-DSERAPH_GAME_API_REDIRECT=OFF')
if ($GameApiRedirect) { $redirectOptions = @('-DSERAPH_GAME_API_REDIRECT=ON') }
$apiRedirectFixtureOptions = @('-DSERAPH_API_REDIRECT_BUILD_FIXTURE=OFF')
if ($ApiRedirectBuildFixture) { $apiRedirectFixtureOptions = @('-DSERAPH_API_REDIRECT_BUILD_FIXTURE=ON') }
$versionFixtureOptions = @('-DSERAPH_VERSION_BUILD_FIXTURE=OFF')
if ($VersionBuildFixture) { $versionFixtureOptions = @('-DSERAPH_VERSION_BUILD_FIXTURE=ON') }
$bundleProfileOptions = @('-DSERAPH_BUNDLE_CACHE_PROFILE_FILE=', '-DSERAPH_BUNDLE_CACHE_PROFILE_SHA256=')
if ($BundleCacheProfileFile) {
    $bundleProfileItem = Get-Item -LiteralPath $BundleCacheProfileFile -Force
    if ($bundleProfileItem.PSIsContainer -or ($bundleProfileItem.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
        (Get-FileHash -LiteralPath $bundleProfileItem.FullName -Algorithm SHA256).Hash.ToLowerInvariant() -ne $BundleCacheProfileSha256) { throw 'Bundle cache profile fingerprint or type mismatch' }
    $bundleProfileOptions = @("-DSERAPH_BUNDLE_CACHE_PROFILE_FILE=$($bundleProfileItem.FullName.Replace('\','/'))", "-DSERAPH_BUNDLE_CACHE_PROFILE_SHA256=$BundleCacheProfileSha256")
}
if ($RuntimeInitObserver) {
    $observerOptions = @('-DSERAPH_RUNTIME_INIT_OBSERVER=ON', "-DSERAPH_SHADOWHOOK_SOURCE_DIR=$([IO.Path]::GetFullPath($ShadowHookSourceDir).Replace('\','/'))")
}
$clientProfileHeader = Join-Path $outputFull 'client-build-profile.h'
if (-not (Test-Path -LiteralPath $PythonExecutable)) { throw 'Client profile generator requires PythonExecutable' }
$candidateOptions = @(); if ($CandidateProfile) { $candidateOptions = @('--candidate') }
$profileArguments = @('--program-id', $ProgramProfileId)
if ($ProgramDescription) { $profileArguments = @('--description', [IO.Path]::GetFullPath($ProgramDescription)) }
& $PythonExecutable -B (Join-Path $androidSourceRoot 'packaging/client_profiles.py') @profileArguments --header $clientProfileHeader @candidateOptions
if ($LASTEXITCODE -ne 0) { throw 'Client program ABI profile generation failed' }
$nativeProfileDirectory = Join-Path $nativeSource ('profiles/' + $ProgramProfileId)
if (-not (Test-Path -LiteralPath $nativeProfileDirectory -PathType Container)) { $nativeProfileDirectory = '' }
& $cmake -S $nativeSource -B $nativeBuild -G Ninja "-DCMAKE_MAKE_PROGRAM=$ninja" `
    "-DCMAKE_TOOLCHAIN_FILE=$toolchainFile" '-DANDROID_ABI=arm64-v8a' '-DANDROID_PLATFORM=android-24' `
    '-DANDROID_STL=c++_static' '-DCMAKE_BUILD_TYPE=Release' "-DSERAPH_CLIENT_PROFILE_HEADER=$($clientProfileHeader.Replace('\','/'))" "-DSERAPH_NATIVE_PROFILE_DIR=$($nativeProfileDirectory.Replace('\','/'))" "-DCMAKE_C_FLAGS=$compilerMaps" "-DCMAKE_CXX_FLAGS=$compilerMaps" "-DCMAKE_ASM_FLAGS=$compilerMaps" @observerOptions @entryOptions @resourceOptions @sdkOptions @redirectOptions @apiRedirectFixtureOptions @versionFixtureOptions @bundleProfileOptions
if ($LASTEXITCODE -ne 0) { throw 'Android native configuration failed' }
$buildTargets = @('seraph_bootstrap')
if ($RuntimeInitObserver) { $buildTargets += 'shadowhook_nothing' }
if ($ApiRedirectBuildFixture) { $buildTargets += @('seraph_api_redirect_url_fixture','seraph_clone_bundle_cache_fixture') }
if ($VersionBuildFixture) { $buildTargets += @('seraph_version_decoupling_fixture','seraph_sdk_config_fixture') }
& $cmake --build $nativeBuild --parallel 2 --target @buildTargets
if ($LASTEXITCODE -ne 0) { throw 'Android native compilation failed' }
$library = Join-Path $nativeBuild 'libseraph_bootstrap.so'
$readelf = Join-Path $ndkRoot 'toolchains\llvm\prebuilt\windows-x86_64\bin\llvm-readelf.exe'
$nm = Join-Path $ndkRoot 'toolchains\llvm\prebuilt\windows-x86_64\bin\llvm-nm.exe'
$elfInfo = & $readelf -h -l -d $library
if ($LASTEXITCODE -ne 0 -or -not ($elfInfo -match 'AArch64')) { throw 'Invalid Android ARM64 ELF output' }
$exports = & $nm -D --defined-only $library
if ($LASTEXITCODE -ne 0 -or -not ($exports -match '\bJNI_OnLoad$')) { throw 'JNI_OnLoad export is missing' }
$elfInfo | Set-Content -LiteralPath (Join-Path $outputFull 'native-elf.txt') -Encoding utf8
$dependencies = @()
$nativeNotices = $null
if ($RuntimeInitObserver) {
    foreach ($dependencyName in @('libshadowhook.so','libshadowhook_nothing.so')) {
        $dependencyPath = Join-Path $nativeBuild "runtime-init-gate\shadowhook-reviewed\$dependencyName"
        if (-not (Test-Path -LiteralPath $dependencyPath)) { throw "Missing runtime observer dependency: $dependencyName" }
        $dependencyElf = & $readelf -h -l $dependencyPath
        if ($LASTEXITCODE -ne 0 -or -not ($dependencyElf -match 'AArch64')) { throw "Invalid runtime observer dependency: $dependencyName" }
        $dependencies += [ordered]@{name=$dependencyName;path=$dependencyPath;sha256=(Get-FileHash -LiteralPath $dependencyPath -Algorithm SHA256).Hash.ToLowerInvariant();bytes=(Get-Item -LiteralPath $dependencyPath).Length}
    }
    $noticesSource = Join-Path $nativeSource 'runtime-gate\THIRD_PARTY_NOTICES.md'
    if (-not (Test-Path -LiteralPath $noticesSource)) { throw 'Runtime observer third-party notices are missing' }
    $nativeNotices = Join-Path $outputFull 'THIRD_PARTY_NOTICES.md'
    Copy-Item -LiteralPath $noticesSource -Destination $nativeNotices
}
$result = [ordered]@{library=$library;sha256=(Get-FileHash -LiteralPath $library -Algorithm SHA256).Hash.ToLowerInvariant();bytes=(Get-Item -LiteralPath $library).Length;abi='arm64-v8a';api=24;ndk=$ndkPackage.version;cmake=$cmakePackage.version;stl='c++_static';build=$nativeBuild;runtimeInitObserverEnabled=[bool]$RuntimeInitObserver;nativeEntryDiagnosticsEnabled=[bool]$NativeEntryDiagnostics;resourceIOIntegrationCompiled=[bool]$ResourceIOIntegration;sdkOnlyCompiled=[bool]$SdkOnly;gameApiRedirectCompiled=[bool]$GameApiRedirect;apiRedirectFixtureBuilt=[bool]$ApiRedirectBuildFixture;dependencies=$dependencies;nativeNotices=$nativeNotices;deviceLoaded=$false}
$result.bundleCacheProfileEnabled = [bool]$BundleCacheProfileFile
$result.bundleCacheProfileSha256 = $BundleCacheProfileSha256
$result.programProfileId = $ProgramProfileId
$result.candidateProfile = [bool]$CandidateProfile
$result | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $outputFull 'native-result.json') -Encoding utf8
$result | ConvertTo-Json -Depth 4
