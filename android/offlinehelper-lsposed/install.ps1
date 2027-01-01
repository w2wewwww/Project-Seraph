[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Apk,
    [string]$Serial,
    [string]$Adb = 'E:\seraph-build-cache\android-assessment\tools\platform-tools\adb.exe',
    [string]$ToolchainRoot = 'E:\seraph-build-cache\android-toolchain',
    [switch]$RootInstall
)
$ErrorActionPreference = 'Stop'
$modulePackage = 'org.seraph.offlinehelper'
$targetPackage = 'com.heavenburnsred.seraph'
$apkPath = (Resolve-Path -LiteralPath $Apk).Path
$reportPath = Join-Path (Split-Path -Parent $apkPath) 'build-report.json'
$report = Get-Content -LiteralPath $reportPath -Raw | ConvertFrom-Json
if ($report.module -ne $modulePackage -or @($report.scope).Count -ne 1 -or $report.scope[0] -ne $targetPackage -or
    (Get-FileHash -LiteralPath $apkPath -Algorithm SHA256).Hash.ToLowerInvariant() -ne $report.sha256) {
    throw 'APK 或构建报告不匹配，未执行安装。'
}
$aapt2 = Join-Path $ToolchainRoot 'sdk\build-tools\36.0.0\aapt2.exe'
$badging = @(& $aapt2 dump badging $apkPath)
if ($LASTEXITCODE -ne 0 -or ($badging -join "`n") -notmatch "package: name='org.seraph.offlinehelper'" -or
    ($badging -join "`n") -notmatch "native-code: 'arm64-v8a'") { throw '实际 APK 不是预期的独立 ARM64 模块。' }
$java = Join-Path $ToolchainRoot 'jdk\bin\java.exe'
$apksigner = Join-Path $ToolchainRoot 'sdk\build-tools\36.0.0\lib\apksigner.jar'
$signature = @(& $java -jar $apksigner verify --print-certs $apkPath)
if ($LASTEXITCODE -ne 0 -or ($signature -join "`n") -notmatch ('Signer #1 certificate SHA-256 digest: ' + [regex]::Escape($report.certificateSha256))) {
    throw 'APK 签名验证失败，未执行安装。'
}
$devices = @(& $Adb devices -l)
if ($LASTEXITCODE -ne 0) { throw 'ADB 设备查询失败。' }
$onlineDevices = @($devices | ForEach-Object { if ($_ -match '^(\S+)\s+device(?:\s|$)') { $Matches[1] } })
if ([string]::IsNullOrWhiteSpace($Serial)) {
    if ($onlineDevices.Count -ne 1) { throw '需要一台已授权的 USB/ADB 手机；多台设备时请传入 -Serial。' }
    $Serial = $onlineDevices[0]
} elseif ($onlineDevices -notcontains $Serial) { throw '指定手机当前未通过 ADB 授权连接。' }
$abi = @(& $Adb -s $Serial shell getprop ro.product.cpu.abilist)
if ($LASTEXITCODE -ne 0 -or ($abi -join '').Trim() -notmatch '(^|,)arm64-v8a(,|$)') { throw '设备不支持 ARM64。' }
$client = @(& $Adb -s $Serial shell pm path $targetPackage)
if ($LASTEXITCODE -ne 0 -or ($client -join '') -notmatch '^package:') { throw '手机未安装预期的 Seraph 共存客户端。' }
if ($RootInstall) {
    $rootIdentity = @(& $Adb -s $Serial shell "su -c 'id -u'")
    if ($LASTEXITCODE -ne 0 -or ($rootIdentity -join '').Trim() -ne '0') { throw '手机已有 root 权限未能使用，未执行安装。' }
    & $Adb -s $Serial push $apkPath /data/local/tmp/seraph-offlinehelper-install.apk
    if ($LASTEXITCODE -ne 0) { throw '独立模块传输失败。' }
    $deviceHash = @(& $Adb -s $Serial shell sha256sum /data/local/tmp/seraph-offlinehelper-install.apk)
    if ($LASTEXITCODE -ne 0 -or ($deviceHash -join '').Split(' ')[0].Trim() -ne $report.sha256) { throw '手机端模块 SHA-256 不匹配，未执行安装。' }
    $installed = @(& $Adb -s $Serial shell "su -c 'pm install -r /data/local/tmp/seraph-offlinehelper-install.apk'")
    if ($LASTEXITCODE -ne 0 -or ($installed -join "`n") -notmatch '(?m)^Success\s*$') { throw '手机标准包安装器未确认独立模块安装成功。' }
    Write-Output ($installed -join "`n")
} else {
    & $Adb -s $Serial install -r $apkPath
    if ($LASTEXITCODE -ne 0) { throw '独立模块安装失败。' }
}
[ordered]@{module=$modulePackage;device=$Serial;apk=$apkPath;sha256=$report.sha256;installed=$true;method=$(if ($RootInstall) {'root-package-installer'} else {'adb-streamed'});scopeActivationVerified=$false;deviceInjectionVerified=$false} | ConvertTo-Json
Write-Output '请在 LSPosed 中启用本模块，作用域只勾选 Seraph 共存客户端，然后完整重启游戏。点击游戏内透明悬浮球直接编辑和保存；悬浮球可拖动。'
