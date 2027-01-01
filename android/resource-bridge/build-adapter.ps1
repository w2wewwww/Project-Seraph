[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$NdkRoot,
    [Parameter(Mandatory)][string]$CMakeExecutable,
    [Parameter(Mandatory)][string]$OutputDirectory
)

$ErrorActionPreference = 'Stop'
$sourceRoot = $PSScriptRoot
$outputRoot = [System.IO.Path]::GetFullPath($OutputDirectory)
$sourceBoundary = [System.IO.Path]::GetFullPath($sourceRoot).TrimEnd('\') + '\'
if ($outputRoot.Equals($sourceBoundary.TrimEnd('\'), [System.StringComparison]::OrdinalIgnoreCase) -or
    $outputRoot.StartsWith($sourceBoundary, [System.StringComparison]::OrdinalIgnoreCase)) {
    throw 'Adapter build artifacts must be outside the resource-bridge source directory.'
}
$ndkToolchain = Join-Path $NdkRoot 'build\cmake\android.toolchain.cmake'
$readelfExecutable = Join-Path $NdkRoot 'toolchains\llvm\prebuilt\windows-x86_64\bin\llvm-readelf.exe'
$ninjaExecutable = Join-Path (Split-Path $CMakeExecutable -Parent) 'ninja.exe'
foreach ($toolPath in @($CMakeExecutable, $ndkToolchain, $readelfExecutable, $ninjaExecutable)) {
    if (-not (Test-Path -LiteralPath $toolPath -PathType Leaf)) { throw "Required build tool does not exist: $toolPath" }
}
New-Item -ItemType Directory -Path $outputRoot -Force | Out-Null
$nativeBuild = Join-Path $outputRoot 'adapter-build'
& $CMakeExecutable -S $sourceRoot -B $nativeBuild -G Ninja "-DCMAKE_MAKE_PROGRAM=$ninjaExecutable" "-DCMAKE_TOOLCHAIN_FILE=$ndkToolchain" -DANDROID_ABI=arm64-v8a -DANDROID_PLATFORM=android-24 -DCMAKE_BUILD_TYPE=Release -DSERAPH_RESOURCE_IO_BUILD_TESTS=ON
if ($LASTEXITCODE -ne 0) { throw 'Adapter CMake configure failed.' }
& $CMakeExecutable --build $nativeBuild --target seraph_resource_io_adapter seraph-resource-io-tests --parallel 2
if ($LASTEXITCODE -ne 0) { throw 'Readonly resource adapter build failed.' }
$testPath = Join-Path $nativeBuild 'seraph-resource-io-tests'
$elfOutput = & $readelfExecutable -h -l -d $testPath
if ($LASTEXITCODE -ne 0) { throw 'Adapter fixture ELF inspection failed.' }
$loadSegments = @($elfOutput | Where-Object { $_ -match '^\s*LOAD\s' })
if (-not ($elfOutput -match 'Class:\s+ELF64') -or -not ($elfOutput -match 'Machine:\s+AArch64') -or
    $loadSegments.Count -eq 0 -or @($loadSegments | Where-Object { $_ -notmatch '0x4000\s*$' }).Count -ne 0) {
    throw 'Adapter fixture is not ARM64 with 16 KiB LOAD alignment.'
}
$elfOutput | Set-Content -LiteralPath (Join-Path $outputRoot 'adapter-elf-check.txt') -Encoding utf8
$artifactPaths = @(
    $testPath,
    (Join-Path $nativeBuild 'libseraph_resource_io_adapter.a'),
    (Join-Path $nativeBuild 'libseraph_resource_client.a')
)
$artifacts = @($artifactPaths | ForEach-Object {
    $artifact = Get-Item -LiteralPath $_
    [ordered]@{name=$artifact.Name; bytes=$artifact.Length; sha256=(Get-FileHash -LiteralPath $_ -Algorithm SHA256).Hash.ToLowerInvariant()}
})
$currentTestHash = (Get-FileHash -LiteralPath $testPath -Algorithm SHA256).Hash.ToLowerInvariant()
$fixtureMatches = $false
$validationPath = Join-Path $outputRoot 'adapter-validation-record.json'
if (Test-Path -LiteralPath $validationPath -PathType Leaf) {
    $record = Get-Content -LiteralPath $validationPath -Raw | ConvertFrom-Json
    if ($record.fixture -and $record.fixture.binary_sha256 -eq $currentTestHash -and
        $record.fixture.exit_code -eq 0 -and $record.fixture.failed -eq 0 -and
        $record.fixture.passed -ge 17 -and $record.fixture.skipped -eq 0) {
        $fixtureMatches = $true
    }
}
[ordered]@{
    version='0.1.0'
    built_at=(Get-Date -Format o)
    android_arm64_built=$true
    elf_16k_alignment_checked=$true
    android_fixture_matches_current_binary=[bool]$fixtureMatches
    clone_uid_resource_access_tested=$false
    original_game_resource_io_tested=$false
    game_hook_installed=$false
    broker_protocol_changed=$false
    fixture_count=17
    validation_record='adapter-validation-record.json'
    artifacts=$artifacts
} | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $outputRoot 'adapter-build-manifest.json') -Encoding utf8
Write-Output "Adapter fixture: $testPath"
Write-Output "Android fixture execution verified for this hash: $fixtureMatches"
