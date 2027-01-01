[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$GameDir,
    [string]$InteropDir,
    [string]$Dotnet
)
$ErrorActionPreference = 'Stop'
$gameRoot = (Resolve-Path -LiteralPath $GameDir).Path
if (-not $InteropDir) { $InteropDir = Join-Path $gameRoot 'BepInEx/interop' }
$interopRoot = (Resolve-Path -LiteralPath $InteropDir).Path
if (-not $Dotnet) {
    $localSdk = Join-Path (Split-Path -Parent $PSScriptRoot) 'dotnet-sdk6/dotnet.exe'
    $Dotnet = if (Test-Path -LiteralPath $localSdk) { $localSdk } else { (Get-Command dotnet -ErrorAction Stop).Source }
}
$Dotnet = (Resolve-Path -LiteralPath $Dotnet).Path
$project = Join-Path $PSScriptRoot 'OfflineHelper.csproj'
$version = ([xml](Get-Content -LiteralPath $project -Raw)).Project.PropertyGroup.Version
$tests = Join-Path $PSScriptRoot 'Tests/OfflineHelper.Tests.csproj'
Push-Location -LiteralPath $PSScriptRoot
try {
    & $Dotnet restore $tests --ignore-failed-sources --nologo
    if ($LASTEXITCODE -ne 0) { throw 'Test restore failed' }
    & $Dotnet run --project $tests -c Release --no-restore --nologo
    if ($LASTEXITCODE -ne 0) { throw 'Behavioral checks failed' }
    & $Dotnet restore $project --ignore-failed-sources --nologo "-p:GameDir=$gameRoot" "-p:InteropDir=$interopRoot"
    if ($LASTEXITCODE -ne 0) { throw 'Plugin restore failed' }
    & $Dotnet build $project -c Release --no-restore --nologo "-p:GameDir=$gameRoot" "-p:InteropDir=$interopRoot"
    if ($LASTEXITCODE -ne 0) { throw 'Plugin build failed' }
    $bundle = Join-Path $PSScriptRoot "dist/Seraph.OfflineHelper-$version"
    $plugins = Join-Path $bundle 'BepInEx/plugins/Seraph.OfflineHelper'
    New-Item -ItemType Directory -Path $plugins -Force | Out-Null
    $dll = Join-Path $PSScriptRoot 'bin/Release/net6.0/Seraph.OfflineHelper.dll'
    $bytes = [IO.File]::ReadAllBytes($dll)
    foreach ($encoding in @([Text.Encoding]::UTF8, [Text.Encoding]::Unicode)) {
        $text = $encoding.GetString($bytes)
        foreach ($machinePath in @($PSScriptRoot, $gameRoot, $interopRoot)) {
            if ($text.IndexOf($machinePath, [StringComparison]::OrdinalIgnoreCase) -ge 0) { throw 'Build contains a machine-specific path' }
        }
    }
    Copy-Item -LiteralPath $dll -Destination $plugins -Force
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'README.md') -Destination $bundle -Force
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'install.ps1') -Destination $bundle -Force
    $verification = Join-Path $PSScriptRoot "_verification/$version-verification.md"
    if (Test-Path -LiteralPath $verification) {
        Copy-Item -LiteralPath $verification -Destination (Join-Path $bundle 'VERIFICATION.md') -Force
    }
    $zip = Join-Path $PSScriptRoot "dist/Seraph.OfflineHelper-$version.zip"
    Compress-Archive -Path (Join-Path $bundle '*') -DestinationPath $zip -Force
    Write-Output "Built and checked: $zip"
    Get-FileHash -LiteralPath $dll -Algorithm SHA256 | Select-Object Algorithm,Hash
}
finally { Pop-Location }
