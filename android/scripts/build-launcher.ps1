[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$ToolchainRoot,
    [Parameter(Mandatory)][string]$OutputRoot
)
$ErrorActionPreference = 'Stop'
$androidSourceRoot = Split-Path -Parent $PSScriptRoot
$toolLock = Get-Content -LiteralPath (Join-Path $androidSourceRoot 'toolchain.lock.json') -Raw | ConvertFrom-Json
$buildTools = $toolLock.components | Where-Object name -eq 'build-tools'
$platform = $toolLock.components | Where-Object name -eq 'platform'
$jdkRoot = Join-Path $ToolchainRoot 'jdk'
$androidJar = Join-Path (Join-Path $ToolchainRoot $platform.destination) 'android.jar'
$javac = Join-Path $jdkRoot 'bin\javac.exe'
$jar = Join-Path $jdkRoot 'bin\jar.exe'
$d8 = Join-Path (Join-Path $ToolchainRoot $buildTools.destination) 'd8.bat'
foreach ($requiredToolPath in @($javac, $jar, $d8, $androidJar)) {
    if (-not (Test-Path -LiteralPath $requiredToolPath)) { throw "Missing Android build input: $requiredToolPath" }
}
$outputAbsolute = [IO.Path]::GetFullPath($OutputRoot)
New-Item -ItemType Directory -Path $outputAbsolute -Force | Out-Null
$stagePath = Join-Path $outputAbsolute ('launcher-' + [Guid]::NewGuid().ToString('N'))
$stubClasses = Join-Path $stagePath 'stub-classes'
$launcherClasses = Join-Path $stagePath 'launcher-classes'
$dexPath = Join-Path $stagePath 'dex'
New-Item -ItemType Directory -Path $stubClasses,$launcherClasses,$dexPath -Force | Out-Null
$stubSources = @(Get-ChildItem -LiteralPath (Join-Path $androidSourceRoot 'launcher\compile-stubs') -Filter '*.java' -Recurse -File | Select-Object -ExpandProperty FullName)
$launcherSources = @(Get-ChildItem -LiteralPath (Join-Path $androidSourceRoot 'launcher\src') -Filter '*.java' -Recurse -File | Select-Object -ExpandProperty FullName)
$launcherSources += @(Get-ChildItem -LiteralPath (Join-Path $androidSourceRoot 'update-core\src') -Filter '*.java' -Recurse -File | Select-Object -ExpandProperty FullName)
& $javac '-J-Duser.language=en' '-J-Duser.country=US' --release 8 '-Xlint:-options' -encoding UTF-8 -classpath $androidJar -d $stubClasses @stubSources
if ($LASTEXITCODE -ne 0) { throw 'Unity compile stub failed' }
& $javac '-J-Duser.language=en' '-J-Duser.country=US' --release 8 '-Xlint:-options' -encoding UTF-8 -classpath ($androidJar + ';' + $stubClasses) -d $launcherClasses @launcherSources
if ($LASTEXITCODE -ne 0) { throw 'Android launcher compilation failed' }
$classFiles = @(Get-ChildItem -LiteralPath $launcherClasses -Filter '*.class' -Recurse -File | Select-Object -ExpandProperty FullName)
if ($classFiles.Count -eq 0 -or @($classFiles | Where-Object { $_ -match '[\\/]com[\\/]unity3d[\\/]' }).Count -gt 0) { throw 'Invalid launcher classes: compile stub would be packaged' }
# D8's Windows batch wrapper cannot accept a long list of absolute class paths.
# The archive contains only this build's verified launcher/update classes.
$launcherArchive = Join-Path $stagePath 'launcher-classes.jar'
& $jar cf $launcherArchive -C $launcherClasses .
if ($LASTEXITCODE -ne 0) { throw 'Launcher class archive failed' }
$savedJavaHome = $env:JAVA_HOME
try {
    $env:JAVA_HOME = $jdkRoot
    & $d8 --release --min-api 24 --lib $androidJar --classpath $stubClasses --output $dexPath $launcherArchive
    if ($LASTEXITCODE -ne 0) { throw 'DEX compilation failed' }
} finally { $env:JAVA_HOME = $savedJavaHome }
$result = [ordered]@{dex=(Join-Path $dexPath 'classes.dex');classCount=$classFiles.Count;compileStubsPackaged=$false;stage=$stagePath}
$result | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $outputAbsolute 'launcher-result.json') -Encoding utf8
$result | ConvertTo-Json -Depth 4
