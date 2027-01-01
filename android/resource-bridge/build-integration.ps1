[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$NdkRoot,
    [Parameter(Mandatory)][string]$CMakeExecutable,
    [Parameter(Mandatory)][string]$OutputDirectory
)
$ErrorActionPreference = 'Stop'
$sourceRoot = [IO.Path]::GetFullPath($PSScriptRoot)
$outputRoot = [IO.Path]::GetFullPath($OutputDirectory)
$sourceBoundary = $sourceRoot.TrimEnd('\') + '\'
if ($outputRoot.Equals($sourceRoot, [StringComparison]::OrdinalIgnoreCase) -or
    $outputRoot.StartsWith($sourceBoundary, [StringComparison]::OrdinalIgnoreCase)) {
    throw 'Integration build outputs must be outside source.'
}
$toolchain = Join-Path $NdkRoot 'build\cmake\android.toolchain.cmake'
$readelf = Join-Path $NdkRoot 'toolchains\llvm\prebuilt\windows-x86_64\bin\llvm-readelf.exe'
$ninja = Join-Path (Split-Path $CMakeExecutable -Parent) 'ninja.exe'
foreach ($toolPath in @($toolchain, $readelf, $ninja, $CMakeExecutable)) {
    if (-not (Test-Path -LiteralPath $toolPath -PathType Leaf)) { throw "Missing tool: $toolPath" }
}
New-Item -ItemType Directory -Path $outputRoot -Force | Out-Null
$buildRoot = Join-Path $outputRoot 'build'
& $CMakeExecutable -S $sourceRoot -B $buildRoot -G Ninja "-DCMAKE_MAKE_PROGRAM=$ninja" "-DCMAKE_TOOLCHAIN_FILE=$toolchain" -DANDROID_ABI=arm64-v8a -DANDROID_PLATFORM=android-24 -DCMAKE_BUILD_TYPE=Release -DSERAPH_RESOURCE_INTEGRATION_BUILD_TESTS=ON
if ($LASTEXITCODE -ne 0) { throw 'Integration configure failed.' }
& $CMakeExecutable --build $buildRoot --target seraph_resource_io_integration seraph-resource-integration-tests --parallel 2
if ($LASTEXITCODE -ne 0) { throw 'Integration build failed.' }
$fixture = Join-Path $buildRoot 'seraph-resource-integration-tests'
$elf = & $readelf -h -l -d $fixture
if ($LASTEXITCODE -ne 0) { throw 'Integration ELF inspection failed.' }
$loads = @($elf | Where-Object { $_ -match '^\s*LOAD\s' })
if (-not ($elf -match 'Class:\s+ELF64') -or -not ($elf -match 'Machine:\s+AArch64') -or
    -not $loads.Count -or @($loads | Where-Object { $_ -notmatch '0x4000\s*$' }).Count) {
    throw 'Integration fixture must be ARM64 with 16 KiB LOAD alignment.'
}
$elf | Set-Content -LiteralPath (Join-Path $outputRoot 'integration-elf.txt') -Encoding utf8
$artifacts = @($fixture, (Join-Path $buildRoot 'libseraph_resource_io_integration.a')) | ForEach-Object {
    [ordered]@{path=$_; sha256=(Get-FileHash -LiteralPath $_ -Algorithm SHA256).Hash.ToLowerInvariant(); bytes=(Get-Item -LiteralPath $_).Length}
}
[ordered]@{
    schemaVersion=1; abiVersion=2; recordedAt=(Get-Date -Format o)
    androidArm64Built=$true; elf16KiBAlignmentChecked=$true
    fixtureExecuted=$false; fixtureOnly=$true; originalPackageAccessed=$false
    gameImportHooksInstalled=$false; gameResourceReadObserved=$false
    artifacts=@($artifacts)
} | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $outputRoot 'integration-build.json') -Encoding utf8
Write-Output "Built isolated fixture: $fixture"
Write-Output 'Device fixture execution and real game acceptance require separate evidence.'
