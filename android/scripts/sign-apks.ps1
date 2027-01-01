[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$ToolchainRoot,
    [Parameter(Mandatory)][string]$InputRoot,
    [Parameter(Mandatory)][string]$OutputRoot,
    [Parameter(Mandatory)][string]$KeyRoot,
    [string[]]$ApkNames = @()
)
$ErrorActionPreference = 'Stop'
$androidSourceRoot = Split-Path -Parent $PSScriptRoot
$lock = Get-Content -LiteralPath (Join-Path $androidSourceRoot 'toolchain.lock.json') -Raw | ConvertFrom-Json
$buildToolsPackage = $lock.components | Where-Object name -eq 'build-tools'
$buildTools = Join-Path $ToolchainRoot $buildToolsPackage.destination
$jdkRoot = Join-Path $ToolchainRoot 'jdk'
$keytool = Join-Path $jdkRoot 'bin\keytool.exe'
$zipalign = Join-Path $buildTools 'zipalign.exe'
$apksigner = Join-Path $buildTools 'apksigner.bat'
foreach ($requiredToolPath in @($keytool,$zipalign,$apksigner)) {
    if (-not (Test-Path -LiteralPath $requiredToolPath)) { throw "Missing signing tool: $requiredToolPath" }
}
$discoveredNames = @(Get-ChildItem -LiteralPath $InputRoot -Filter '*.apk' -File | Select-Object -ExpandProperty Name | Sort-Object)
if ($ApkNames.Count -eq 0) { $ApkNames = $discoveredNames }
if ($discoveredNames.Count -lt 1 -or $discoveredNames.Count -gt 64 -or 'base.apk' -notin $discoveredNames -or
    $ApkNames.Count -lt 1 -or @($ApkNames | Select-Object -Unique).Count -ne $ApkNames.Count) { throw 'Select a bounded, distinct APK split set with a source base APK' }
foreach ($apkName in $apkNames) {
    if ($apkName -notmatch '^(base|split_[A-Za-z0-9_.-]+)\.apk$' -or $apkName.Contains('..') -or $apkName -notin $discoveredNames) { throw 'Invalid or missing APK split filename' }
    if (-not (Test-Path -LiteralPath (Join-Path $InputRoot $apkName))) { throw "Missing unsigned split: $apkName" }
    if ((Get-Item -LiteralPath (Join-Path $InputRoot $apkName)).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'APK source cannot be a filesystem link' }
}
$outputAbsolute = [IO.Path]::GetFullPath($OutputRoot)
$alignedRoot = Join-Path $outputAbsolute 'aligned'
$signedRoot = Join-Path $outputAbsolute 'signed'
if ((Test-Path -LiteralPath $alignedRoot) -or (Test-Path -LiteralPath $signedRoot)) { throw 'Use a new signing output directory' }
New-Item -ItemType Directory -Path $alignedRoot,$signedRoot -Force | Out-Null
$keyAbsolute = [IO.Path]::GetFullPath($KeyRoot)
New-Item -ItemType Directory -Path $keyAbsolute -Force | Out-Null
$keystore = Join-Path $keyAbsolute 'seraph-android.p12'
$passwordFile = Join-Path $keyAbsolute 'keystore-password.txt'
function Protect-CredentialFile([string]$CredentialPath) {
    $credentialAcl = [Security.AccessControl.FileSecurity]::new()
    $userSid = [Security.Principal.WindowsIdentity]::GetCurrent().User
    $systemSid = [Security.Principal.SecurityIdentifier]::new('S-1-5-18')
    $credentialAcl.SetOwner($userSid)
    $credentialAcl.SetAccessRuleProtection($true,$false)
    $credentialAcl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new($userSid,'FullControl','Allow'))
    $credentialAcl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new($systemSid,'FullControl','Allow'))
    Set-Acl -LiteralPath $CredentialPath -AclObject $credentialAcl
}
if ((Test-Path -LiteralPath $keystore) -and -not (Test-Path -LiteralPath $passwordFile)) {
    throw 'Existing signing key has no password file; preserve the key and restore its credential'
}
if (-not (Test-Path -LiteralPath $keystore)) {
    if (-not (Test-Path -LiteralPath $passwordFile)) {
        $password = [Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(32)).ToLowerInvariant()
        [IO.File]::WriteAllText($passwordFile, $password, [Text.UTF8Encoding]::new($false))
        $password = $null
    }
    Protect-CredentialFile $passwordFile
    & $keytool -genkeypair -alias seraph-android -keyalg RSA -keysize 3072 -sigalg SHA256withRSA -validity 3650 `
        -dname 'CN=Seraph Android Development,O=Local Offline' -storetype PKCS12 -keystore $keystore `
        -storepass:file $passwordFile -keypass:file $passwordFile
    if ($LASTEXITCODE -ne 0) { throw 'Android signing key generation failed' }
    Protect-CredentialFile $keystore
}
$savedJavaHome = $env:JAVA_HOME
$results = @()
try {
    $env:JAVA_HOME = $jdkRoot
    foreach ($apkName in $apkNames) {
        $aligned = Join-Path $alignedRoot $apkName
        $signed = Join-Path $signedRoot $apkName
        & $zipalign -P 16 4 (Join-Path $InputRoot $apkName) $aligned
        if ($LASTEXITCODE -ne 0) { throw "APK alignment failed: $apkName" }
        & $apksigner sign --ks $keystore --ks-key-alias seraph-android --ks-pass ("file:" + $passwordFile) `
            --v4-signing-enabled false --out $signed $aligned
        if ($LASTEXITCODE -ne 0) { throw "APK signing failed: $apkName" }
        & $zipalign -c -P 16 4 $signed
        if ($LASTEXITCODE -ne 0) { throw "Signed APK alignment verification failed: $apkName" }
        $verification = & $apksigner verify --print-certs $signed 2>&1
        if ($LASTEXITCODE -ne 0) { throw "APK signature verification failed: $apkName" }
        $certificate = @($verification | Where-Object { $_ -match '^Signer #1 certificate SHA-256 digest:' })
        if ($certificate.Count -ne 1) { throw "Cannot determine signer certificate: $apkName" }
        $certificateDigest = ([string]$certificate[0]).Split(':',2)[1].Trim()
        $results += [ordered]@{apk=$apkName;path=$signed;bytes=(Get-Item -LiteralPath $signed).Length;sha256=(Get-FileHash -LiteralPath $signed -Algorithm SHA256).Hash.ToLowerInvariant();certificateSha256=$certificateDigest;nativeAlignmentBytes=16384}
        Write-Output "Signed and verified: $apkName"
    }
} finally { $env:JAVA_HOME = $savedJavaHome }
if (@($results.certificateSha256 | Select-Object -Unique).Count -ne 1) { throw 'Split signer certificates differ' }
[ordered]@{schemaVersion=1;package='com.heavenburnsred.seraph';completeSplitSet=(@(Compare-Object $ApkNames $discoveredNames).Count -eq 0);sourceSplits=$discoveredNames;apks=$results;installedOnDevice=$false} | ConvertTo-Json -Depth 6 |
    Set-Content -LiteralPath (Join-Path $outputAbsolute 'signed-set.json') -Encoding utf8
Write-Output (Join-Path $outputAbsolute 'signed-set.json')
