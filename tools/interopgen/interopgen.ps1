# interopgen — generate BepInEx interop assemblies from a clientpatch runtime dump
#
# Chain:
#   1. clientpatch interopdump module dumps <GameDir>\clientpatch\interop\<build_id>\
#      {GameAssembly.dll, global-metadata.dat} from the live process (run the game
#      once with the module enabled; restore_handles must be OFF — the dumper
#      wants the raw handle form).
#   2. Il2CppDumper turns the dump into DummyDll with
#      FieldOffset attributes. Its IsDumped mode auto-engages (live ImageBase).
#   3. Il2CppInterop.CLI generate turns DummyDll into interop assemblies.
#
# Usage:
#   powershell -File interopgen.ps1 [-GameDir <dir>] [-Force]
#
# The result lands in <DumpRoot>\<build_id>\interop\.
# Cached per build via an interop\DONE marker; -Force regenerates.

param(
    [Parameter(Mandatory=$true)][string]$GameDir,
    [string]$DumpRoot = "",
    [string]$DumperDir = "",
    [string]$CliDll = "",
    [switch]$Force
)

$ErrorActionPreference = "Stop"
. (Join-Path $PSScriptRoot 'ClientBuild.ps1')

function Assert-PlainPath([string]$Path) {
    $current = [IO.Path]::GetFullPath($Path)
    while ($current) {
        try {
            $attributes = [IO.File]::GetAttributes($current)
            if ($attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Linked tool/output path is not supported: $current" }
        } catch [IO.FileNotFoundException] {
        } catch [IO.DirectoryNotFoundException] {
        }
        $current = [IO.Path]::GetDirectoryName($current)
    }
}

function Assert-PlainTree([string]$Path) {
    $item = Get-Item -LiteralPath $Path -Force
    if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Linked tool/output path is not supported: $Path" }
    if ($item.PSIsContainer) {
        foreach ($child in Get-ChildItem -LiteralPath $Path -Force) { Assert-PlainTree $child.FullName }
    }
}

function Move-GeneratedDirectory([string]$Source, [string]$Destination) {
    $buildPrefix = [IO.Path]::GetFullPath($build).TrimEnd('\','/') + [IO.Path]::DirectorySeparatorChar
    foreach ($path in @($Source, $Destination)) {
        if (-not [IO.Path]::GetFullPath($path).StartsWith($buildPrefix, [StringComparison]::OrdinalIgnoreCase)) { throw 'Directory promotion escaped the current dump build.' }
    }
    Assert-PlainPath $Source
    Assert-PlainPath $Destination
    for ($attempt = 1; $attempt -le 10; $attempt++) {
        try { [IO.Directory]::Move($Source, $Destination); return } catch {
            $cause = $_.Exception.GetBaseException()
            $win32 = $cause.HResult -band 0xffff
            if ($attempt -eq 10 -or $win32 -notin @(5, 32, 33)) { throw }
            Write-Host "Generated directory is temporarily unavailable; retry $attempt/10."
            Start-Sleep -Seconds 1
        }
    }
}

if (-not $DumpRoot) { $DumpRoot = Join-Path $GameDir "clientpatch\interop" }
if (-not $DumperDir) { $DumperDir = Join-Path $PSScriptRoot "tools\Il2CppDumper" }
if (-not $CliDll) { $CliDll = Join-Path $PSScriptRoot "tools\Il2CppInterop.CLI\Il2CppInterop.CLI.dll" }
if (-not (Test-Path -LiteralPath (Join-Path $DumperDir "Il2CppDumper.dll"))) { throw "Place the HBR-compatible dumper in $DumperDir or pass -DumperDir." }
if (-not (Test-Path -LiteralPath $CliDll)) { throw "Place Il2CppInterop.CLI at $CliDll or pass -CliDll." }
# Serialize against manager/native cache maintenance for the entire input lifetime.
$dataDir = Join-Path $GameDir "clientpatch"
Assert-PlainPath $dataDir
Assert-PlainPath $DumpRoot
New-Item -ItemType Directory -Force -Path $dataDir | Out-Null
$operationLockPath = Join-Path $dataDir '.manager-operation.lock'
Assert-PlainPath $operationLockPath
$operationLock = [IO.File]::Open($operationLockPath, [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
$previousRollForward = [Environment]::GetEnvironmentVariable('DOTNET_ROLL_FORWARD', 'Process')
try {
$env:DOTNET_ROLL_FORWARD = "LatestMajor"
$latest = Assert-CurrentClientDump -GameDir $GameDir -DumpRoot $DumpRoot
$inputAssemblySha256 = (Get-FileHash -LiteralPath (Join-Path $GameDir 'GameAssembly.dll') -Algorithm SHA256).Hash.ToLowerInvariant()
if ($latest.build_id -notmatch '^[0-9a-f]{16}$') { throw "Invalid dump build id." }
$build = Join-Path $DumpRoot $latest.build_id
Assert-PlainPath $build
$ga = Join-Path $build "GameAssembly.dll"
$meta = Join-Path $build "global-metadata.dat"
$out = Join-Path $build "interop"
Assert-PlainPath $out
$doneMarker = Join-Path $out "DONE"

if ((Test-Path -LiteralPath $doneMarker) -and -not $Force) {
    try {
        Assert-CurrentClientInterop -GameDir $GameDir -DumpRoot $DumpRoot -InteropDirectory $out | Out-Null
        Write-Host "interop assemblies already generated for $($latest.build_id) (use -Force)"
        exit 0
    } catch { Write-Host "Cached Interop is not verified for this client; regenerating: $($_.Exception.Message)" }
}

Write-Host "== build $($latest.build_id): Il2CppDumper =="
$generationStage = Join-Path $build (".interopgen-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $generationStage | Out-Null
$generationComplete = $false
$promotionSucceeded = $false
$schemaPath = Join-Path $build 'dump.cs'
$schemaBackup = Join-Path $generationStage 'previous-dump.cs'
$schemaPublished = $false
if (Test-Path -LiteralPath $schemaPath -PathType Leaf) { Copy-Item -LiteralPath $schemaPath -Destination $schemaBackup }
try {
$dumperOut = Join-Path $generationStage "dumper_out"
$generatedOut = Join-Path $generationStage "interop"
# Il2CppDumper only recognizes an output dir that ALREADY EXISTS (else it
# silently dumps into its own exe dir).
New-Item -ItemType Directory -Force $dumperOut | Out-Null
$privateDumper = Join-Path $build (".dumper-tool-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $privateDumper | Out-Null
Copy-Item -Path (Join-Path $DumperDir "*") -Destination $privateDumper -Recurse -Force
try {
    $dumperConfigPath = Join-Path $privateDumper "config.json"
    if (Test-Path -LiteralPath $dumperConfigPath) {
        $dumperConfig = Get-Content -LiteralPath $dumperConfigPath -Raw | ConvertFrom-Json
        $dumperConfig | Add-Member -NotePropertyName RequireAnyKey -NotePropertyValue $false -Force
        $dumperConfig | Add-Member -NotePropertyName GenerateStruct -NotePropertyValue $false -Force
        $dumperConfig | ConvertTo-Json -Depth 20 | Set-Content -LiteralPath $dumperConfigPath
    }
    dotnet (Join-Path $privateDumper "Il2CppDumper.dll") $ga $meta $dumperOut
    if ($LASTEXITCODE -ne 0) { throw "Il2CppDumper failed ($LASTEXITCODE)" }
} finally {
    $resolvedPrivateDumper = [IO.Path]::GetFullPath($privateDumper)
    $resolvedBuildPrefix = [IO.Path]::GetFullPath($build).TrimEnd([IO.Path]::DirectorySeparatorChar) + [IO.Path]::DirectorySeparatorChar
    if ($resolvedPrivateDumper.StartsWith($resolvedBuildPrefix, [StringComparison]::OrdinalIgnoreCase)) {
        Assert-PlainPath $resolvedPrivateDumper
        Assert-PlainTree $resolvedPrivateDumper
        Remove-Item -LiteralPath $resolvedPrivateDumper -Recurse -Force
    }
}
if (-not (Test-Path (Join-Path $dumperOut "DummyDll\mscorlib.dll"))) { throw "Il2CppDumper produced no DummyDll" }
$generatedSchema = Join-Path $dumperOut 'dump.cs'
if (-not (Test-Path -LiteralPath $generatedSchema -PathType Leaf)) { throw 'Dumper produced no complete schema.' }

Write-Host "== build $($latest.build_id): Il2CppInterop.CLI generate =="
dotnet $CliDll generate --input (Join-Path $dumperOut "DummyDll") --output $generatedOut --game-assembly $ga
if ($LASTEXITCODE -ne 0) { throw "Il2CppInterop.CLI failed ($LASTEXITCODE)" }
if (-not (Test-Path (Join-Path $generatedOut "Assembly-CSharp.dll")) -or -not (Test-Path (Join-Path $generatedOut "UnityEngine.CoreModule.dll"))) { throw "Generator produced incomplete interop." }
$currentInput = Assert-CurrentClientDump -GameDir $GameDir -DumpRoot $DumpRoot
if ($currentInput.build_id -ne $latest.build_id -or (Get-FileHash -LiteralPath (Join-Path $GameDir 'GameAssembly.dll') -Algorithm SHA256).Hash -ne $inputAssemblySha256) { throw 'The client changed during generation; the output was not published.' }

Write-ClientJsonAtomic -Path (Join-Path $generatedOut 'DONE') -Value @{
    build_id=$latest.build_id
    game_assembly_file_fingerprint=$latest.game_assembly_file_fingerprint
    game_assembly_file_sha256=$inputAssemblySha256
    generated_unix=[DateTimeOffset]::Now.ToUnixTimeSeconds()
    inventory_version=1
    schema_sha256=(Get-FileHash -LiteralPath $generatedSchema -Algorithm SHA256).Hash.ToLowerInvariant()
    files=@(Get-ClientFileInventory -Directory $generatedOut)
}
$generationComplete = $true
# Publish a complete directory, so failed -Force runs never damage a prior DONE set.
$previousOut = Join-Path $generationStage "previous-interop"
if (Test-Path -LiteralPath $out) {
    Assert-PlainTree $out
    Move-GeneratedDirectory $out $previousOut
}
try {
    $schemaTemporary = $schemaPath + '.part-' + [Guid]::NewGuid().ToString('N')
    try {
        [IO.File]::Copy($generatedSchema, $schemaTemporary, $false)
        if ([IO.File]::Exists($schemaPath)) { [IO.File]::Replace($schemaTemporary, $schemaPath, [NullString]::Value) } else { [IO.File]::Move($schemaTemporary, $schemaPath) }
        $schemaPublished = $true
    } finally { if ([IO.File]::Exists($schemaTemporary)) { [IO.File]::Delete($schemaTemporary) } }
    Move-GeneratedDirectory $generatedOut $out
    $promotionSucceeded = $true
} catch {
    if (Test-Path -LiteralPath $previousOut) { Move-GeneratedDirectory $previousOut $out }
    throw
}
$count = (Get-ChildItem $out -Filter *.dll).Count
Write-Host "== done: $count interop assemblies in $out =="
} finally {
    if ($schemaPublished -and -not $promotionSucceeded -and (Test-Path -LiteralPath $schemaBackup -PathType Leaf)) {
        $restoreTemporary = $schemaPath + '.part-' + [Guid]::NewGuid().ToString('N')
        try {
            [IO.File]::Copy($schemaBackup, $restoreTemporary, $false)
            [IO.File]::Replace($restoreTemporary, $schemaPath, [NullString]::Value)
        } finally { if ([IO.File]::Exists($restoreTemporary)) { [IO.File]::Delete($restoreTemporary) } }
    }
    $resolvedStage = [IO.Path]::GetFullPath($generationStage)
    $buildPrefix = [IO.Path]::GetFullPath($build).TrimEnd([IO.Path]::DirectorySeparatorChar) + [IO.Path]::DirectorySeparatorChar
    if (-not $resolvedStage.StartsWith($buildPrefix, [StringComparison]::OrdinalIgnoreCase)) { throw 'Generation cleanup escaped dump directory.' }
    # Retain a previous set if promotion and rollback both failed.
    if ($generationComplete -and -not $promotionSucceeded) {
        Write-Host "Completed generation retained for recovery: $generationStage"
    } elseif (-not (Test-Path -LiteralPath (Join-Path $generationStage 'previous-interop')) -or $promotionSucceeded) {
        Assert-PlainPath $resolvedStage
        Assert-PlainTree $resolvedStage
        Remove-Item -LiteralPath $resolvedStage -Recurse -Force
    }
}
} finally {
    [Environment]::SetEnvironmentVariable('DOTNET_ROLL_FORWARD', $previousRollForward, 'Process')
    $operationLock.Dispose()
}
