[CmdletBinding()]
param([Parameter(Mandatory)][string]$GameDir)
$ErrorActionPreference = 'Stop'
$gameRoot = (Resolve-Path -LiteralPath $GameDir).Path.TrimEnd('\','/')
if (-not (Test-Path -LiteralPath (Join-Path $gameRoot 'GameAssembly.dll'))) { throw 'Not a game directory' }
if (-not (Test-Path -LiteralPath (Join-Path $gameRoot 'BepInEx/core/BepInEx.Unity.IL2CPP.dll'))) { throw 'BepInEx IL2CPP is required' }
$gameExe = Join-Path $gameRoot 'HeavenBurnsRed.exe'
foreach ($process in @(Get-Process -Name HeavenBurnsRed -ErrorAction SilentlyContinue)) {
    if (-not $process.Path -or [string]::Equals($process.Path, $gameExe, [StringComparison]::OrdinalIgnoreCase)) { throw 'Exit the game normally before installing the helper; the running game locks its plugin DLL.' }
}
$source = Join-Path $PSScriptRoot 'BepInEx/plugins/Seraph.OfflineHelper/Seraph.OfflineHelper.dll'
if (-not (Test-Path -LiteralPath $source)) {
    $source = Join-Path $PSScriptRoot 'bin/Release/net6.0/Seraph.OfflineHelper.dll'
}
if (-not (Test-Path -LiteralPath $source)) { throw 'Build the helper or extract its distribution first' }
$destination = [IO.Path]::GetFullPath((Join-Path $gameRoot 'BepInEx/plugins/Seraph.OfflineHelper'))
if (-not $destination.StartsWith($gameRoot + [IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase)) { throw 'Plugin destination is outside the game directory' }
New-Item -ItemType Directory -Path $destination -Force | Out-Null
$installed = Join-Path $destination 'Seraph.OfflineHelper.dll'
if (Test-Path -LiteralPath $installed) {
    $backupDir = Join-Path $gameRoot ('clientpatch/plugin-backups/offlinehelper-' + (Get-Date -Format 'yyyyMMdd-HHmmss-ffff'))
    New-Item -ItemType Directory -Path $backupDir | Out-Null
    Copy-Item -LiteralPath $installed -Destination $backupDir
}
$staged = $installed + '.new'
Copy-Item -LiteralPath $source -Destination $staged -Force
Move-Item -LiteralPath $staged -Destination $installed -Force
if ((Get-FileHash -LiteralPath $installed).Hash -ne (Get-FileHash -LiteralPath $source).Hash) { throw 'Installed checksum mismatch' }
Write-Output 'Offline helper installed. Start the local game normally, then press F8.'
