[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$GoExecutable,
    [Parameter(Mandatory)][string]$OutputDirectory,
    [string]$GoCacheDirectory,
    [string]$GoModCacheDirectory,
    [switch]$BuildNativeClient,
    [string]$NdkRoot,
    [string]$CMakeExecutable
)

$ErrorActionPreference = 'Stop'
$sourceRoot = $PSScriptRoot
$outputRoot = [System.IO.Path]::GetFullPath($OutputDirectory)
if (-not (Test-Path -LiteralPath $GoExecutable -PathType Leaf)) { throw 'GoExecutable does not exist.' }
if ($BuildNativeClient) {
    if (-not (Test-Path -LiteralPath $CMakeExecutable -PathType Leaf)) { throw 'CMakeExecutable is required for the native client.' }
    $ndkToolchain = Join-Path $NdkRoot 'build\cmake\android.toolchain.cmake'
    if (-not (Test-Path -LiteralPath $ndkToolchain -PathType Leaf)) { throw 'NdkRoot does not contain the Android CMake toolchain.' }
}
New-Item -ItemType Directory -Path $outputRoot -Force | Out-Null
$environmentNames = @('GOOS','GOARCH','CGO_ENABLED','GOENV','GOTOOLCHAIN','GOMAXPROCS','GOCACHE','GOMODCACHE')
$savedEnvironment = @{}
foreach ($environmentName in $environmentNames) {
    $savedEnvironment[$environmentName] = [Environment]::GetEnvironmentVariable($environmentName, 'Process')
}
Push-Location $sourceRoot
try {
    $env:GOENV = 'off'
    $env:GOTOOLCHAIN = 'local'
    $env:GOMAXPROCS = '4'
    $env:CGO_ENABLED = '0'
    if ($GoCacheDirectory) { $env:GOCACHE = [System.IO.Path]::GetFullPath($GoCacheDirectory) }
    if ($GoModCacheDirectory) { $env:GOMODCACHE = [System.IO.Path]::GetFullPath($GoModCacheDirectory) }
    $hostPlatform = & $GoExecutable env GOHOSTOS GOHOSTARCH
    if ($LASTEXITCODE -ne 0 -or $hostPlatform.Count -ne 2) { throw 'Could not read Go host platform.' }
    $env:GOOS = $hostPlatform[0]
    $env:GOARCH = $hostPlatform[1]
    & $GoExecutable test -count=1 -p 2 -mod=readonly ./...
    if ($LASTEXITCODE -ne 0) { throw 'Host tests failed.' }
    $env:GOOS = 'android'
    $env:GOARCH = 'arm64'
    $daemonPath = Join-Path $outputRoot 'seraph-resource-daemon-android-arm64'
    $testPath = Join-Path $outputRoot 'resource-bridge-tests-android-arm64'
    & $GoExecutable build -p 2 -mod=readonly -trimpath -buildvcs=false -ldflags '-s -w' -o $daemonPath ./cmd/seraph-resource-daemon
    if ($LASTEXITCODE -ne 0) { throw 'Android daemon build failed.' }
    & $GoExecutable test -c -p 2 -mod=readonly -trimpath -buildvcs=false -o $testPath ./internal/bridge
    if ($LASTEXITCODE -ne 0) { throw 'Android test build failed.' }
    if ($BuildNativeClient) {
        $nativeBuild = Join-Path $outputRoot 'native-build'
        $ninjaExecutable = Join-Path (Split-Path $CMakeExecutable -Parent) 'ninja.exe'
        & $CMakeExecutable -S $sourceRoot -B $nativeBuild -G Ninja "-DCMAKE_MAKE_PROGRAM=$ninjaExecutable" "-DCMAKE_TOOLCHAIN_FILE=$ndkToolchain" -DANDROID_ABI=arm64-v8a -DANDROID_PLATFORM=android-24 -DCMAKE_BUILD_TYPE=Release
        if ($LASTEXITCODE -ne 0) { throw 'Native CMake configure failed.' }
        & $CMakeExecutable --build $nativeBuild --parallel 2
        if ($LASTEXITCODE -ne 0) { throw 'Native C client build failed.' }
        $readelfExecutable = Join-Path $NdkRoot 'toolchains\llvm\prebuilt\windows-x86_64\bin\llvm-readelf.exe'
        $nativeProbePath = Join-Path $nativeBuild 'seraph-resource-probe'
        $elfOutput = & $readelfExecutable -h -l -d $nativeProbePath
        if ($LASTEXITCODE -ne 0) { throw 'Native ELF inspection failed.' }
        $loadSegments = @($elfOutput | Where-Object { $_ -match '^\s*LOAD\s' })
        if (-not ($elfOutput -match 'Class:\s+ELF64') -or -not ($elfOutput -match 'Machine:\s+AArch64') -or $loadSegments.Count -eq 0 -or @($loadSegments | Where-Object { $_ -notmatch '0x4000\s*$' }).Count -ne 0) {
            throw 'Native probe is not ARM64 with 16 KiB LOAD alignment.'
        }
        $elfOutput | Set-Content -LiteralPath (Join-Path $outputRoot 'native-elf-check.txt') -Encoding utf8
    }
    $artifactPaths = @($daemonPath, $testPath)
    if ($BuildNativeClient) {
        $artifactPaths += $nativeProbePath
        $artifactPaths += Join-Path $nativeBuild 'libseraph_resource_client.a'
    }
    $artifacts = $artifactPaths | ForEach-Object {
        $artifact = Get-Item -LiteralPath $_
        [ordered]@{name=$artifact.Name; bytes=$artifact.Length; sha256=(Get-FileHash -LiteralPath $_ -Algorithm SHA256).Hash.ToLowerInvariant()}
    }
    $phoneValidation = $null
    $rootFixtureMatches = $false
    $nativeFixtureMatches = $false
    $validationPath = Join-Path $outputRoot 'validation-record.json'
    if (Test-Path -LiteralPath $validationPath -PathType Leaf) {
        $record = Get-Content -LiteralPath $validationPath -Raw | ConvertFrom-Json
        $currentTestHash = (Get-FileHash -LiteralPath $testPath -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($record.root_fixture -and $record.root_fixture.test_binary_sha256 -eq $currentTestHash -and $record.root_fixture.exit_code -eq 0 -and $record.root_fixture.failed -eq 0 -and $record.root_fixture.passed -ge 11) {
            $rootFixtureMatches = $true
        }
        $existingProbe = Join-Path $outputRoot 'native-build\seraph-resource-probe'
        if ($record.native_fixture -and (Test-Path -LiteralPath $existingProbe -PathType Leaf)) {
            $currentProbeHash = (Get-FileHash -LiteralPath $existingProbe -Algorithm SHA256).Hash.ToLowerInvariant()
            $nativeFixtureMatches = $record.native_fixture.test_binary_sha256 -eq $currentTestHash -and $record.native_fixture.probe_sha256 -eq $currentProbeHash -and $record.native_fixture.exit_code -eq 0 -and $record.native_fixture.failed -eq 0 -and $record.native_fixture.passed -ge 1 -and $record.native_fixture.skipped -eq 0
        }
        $phoneValidation = [ordered]@{
            record_file='validation-record.json'
            root_fixture_matches_current_test=[bool]$rootFixtureMatches
            native_fixture_matches_current_test_and_probe=[bool]$nativeFixtureMatches
            clone_uid_resource_access_tested=$false
            original_game_resource_io_tested=$false
        }
    }
    [ordered]@{
        version='0.1.0'
        builtAt=(Get-Date -Format o)
        hostTestsPassed=$true
        androidUnixTestsBuilt=$true
        androidUnixTestsExecuted=[bool]$rootFixtureMatches
        androidRootFixturePassed=[bool]$rootFixtureMatches
        androidNativeFixturePassed=[bool]$nativeFixtureMatches
        nativeClientBuilt=[bool]$BuildNativeClient
        phoneValidation=$phoneValidation
        artifacts=@($artifacts)
    } | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $outputRoot 'build-manifest.json') -Encoding utf8
}
finally {
    Pop-Location
    foreach ($environmentName in $environmentNames) {
        [Environment]::SetEnvironmentVariable($environmentName, $savedEnvironment[$environmentName], 'Process')
    }
}
