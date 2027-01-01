[CmdletBinding()]
param(
    [string]$ToolchainRoot = 'E:\seraph-build-cache\android-toolchain',
    [string]$KeyRoot = 'E:\seraph-build-cache\android-keys',
    [Parameter(Mandatory)][string]$OutputRoot
)
$ErrorActionPreference = 'Stop'
$output = [IO.Path]::GetFullPath($OutputRoot)
if (Test-Path -LiteralPath $output) { throw 'Use a new test APK output directory' }
$classes = Join-Path $output 'classes'; $dex = Join-Path $output 'dex'; New-Item -ItemType Directory -Force -Path $classes,$dex | Out-Null
$jdk = Join-Path $ToolchainRoot 'jdk'; $tools = Join-Path $ToolchainRoot 'sdk/build-tools/36.0.0'; $platform = Join-Path $ToolchainRoot 'sdk/platforms/android-36/android.jar'
$sources = @(Get-ChildItem -LiteralPath $PSScriptRoot -Filter '*.java' -File | Select-Object -ExpandProperty FullName)
& (Join-Path $jdk 'bin/javac.exe') '-J-Duser.language=en' '-J-Duser.country=US' --release 8 -Xlint:-options -encoding UTF-8 -classpath $platform -d $classes @sources
if ($LASTEXITCODE -ne 0) { throw 'Update instrumentation Java failed' }
$classFiles = @(Get-ChildItem -LiteralPath $classes -Recurse -Filter '*.class' -File | Select-Object -ExpandProperty FullName)
& (Join-Path $jdk 'bin/java.exe') -cp (Join-Path $tools 'lib/d8.jar') com.android.tools.r8.D8 --release --min-api 24 --lib $platform --output $dex @classFiles
if ($LASTEXITCODE -ne 0) { throw 'Update instrumentation DEX failed' }
$raw = Join-Path $output 'raw.apk'
& (Join-Path $tools 'aapt2.exe') link -o $raw --manifest (Join-Path $PSScriptRoot 'UpdateTestManifest.xml') -I $platform --min-sdk-version 24 --target-sdk-version 36 --version-code 1 --version-name 0.1.0
if ($LASTEXITCODE -ne 0) { throw 'Update instrumentation resources failed' }
Add-Type -AssemblyName System.IO.Compression.FileSystem
$archive = [IO.Compression.ZipFile]::Open($raw, [IO.Compression.ZipArchiveMode]::Update)
try {
    $entry = $archive.CreateEntry('classes.dex', [IO.Compression.CompressionLevel]::Optimal)
    $input = [IO.File]::OpenRead((Join-Path $dex 'classes.dex')); $stream = $entry.Open()
    try { $input.CopyTo($stream) } finally { $stream.Dispose(); $input.Dispose() }
} finally { $archive.Dispose() }
$aligned = Join-Path $output 'aligned.apk'; $signed = Join-Path $output 'seraph-update-tests.apk'
& (Join-Path $tools 'zipalign.exe') -P 16 4 $raw $aligned
if ($LASTEXITCODE -ne 0) { throw 'Update instrumentation alignment failed' }
& (Join-Path $jdk 'bin/java.exe') -jar (Join-Path $tools 'lib/apksigner.jar') sign --ks (Join-Path $KeyRoot 'seraph-android.p12') --ks-key-alias seraph-android --ks-pass ('file:' + (Join-Path $KeyRoot 'keystore-password.txt')) --v4-signing-enabled false --out $signed $aligned
if ($LASTEXITCODE -ne 0) { throw 'Update instrumentation signing failed' }
& (Join-Path $jdk 'bin/java.exe') -jar (Join-Path $tools 'lib/apksigner.jar') verify --print-certs $signed
if ($LASTEXITCODE -ne 0) { throw 'Update instrumentation signature verification failed' }
$signed
