[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)] [string] $Declarations,
    [string] $SteamShim = (Join-Path $PSScriptRoot '..\..\..\upstream\lilypad-lilypad-v0.2.0\internal\portal\shim.go'),
    [string] $GatewaySource = (Join-Path $PSScriptRoot '..\internal\sdkgateway\gateway.go'),
    [string] $WindowsPaymentAssembly,
    [string[]] $LogPath = @(),
    [string] $JsonOut,
    [string] $MarkdownOut
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Resolve-Existing([string] $Path, [string] $Label) {
    $resolved = (Resolve-Path -LiteralPath $Path -ErrorAction Stop).Path
    if (-not (Test-Path -LiteralPath $resolved -PathType Leaf)) { throw "$Label is not a file: $resolved" }
    return $resolved
}
function Canonical([string] $Path) {
    if ([string]::IsNullOrWhiteSpace($Path)) { return $null }
    $p = $Path.Trim()
    if ($p -eq '/') { return $p }
    if (-not $p.StartsWith('/')) { $p = '/' + $p }
    if ($p.StartsWith('/v1.0/')) { return $p }
    if ($p.StartsWith('/v1.0')) { return $p }
    return '/v1.0' + $p
}
function Add-Route([hashtable] $Map, [string] $Path, [string] $Source, [string] $Method = '') {
    $c = Canonical $Path
    if ($null -eq $c -or $c -eq '/') { return }
    if (-not $Map.ContainsKey($c)) { $Map[$c] = [ordered]@{ path=$c; sources=@(); methods=@(); windowsMethods=@(); observed=@(); risk='unknown'; status='candidate' } }
    $row = $Map[$c]
    if ($Source -and $row.sources -notcontains $Source) { $row.sources += $Source }
    if ($Method -and $row.methods -notcontains $Method) { $row.methods += $Method }
}
function Risk([string] $Path) {
    if ($Path -match '/payment/(purchase$|purchase/commit|subscription/purchase|subscription/purchase/commit|purchase/alert/setting/update)') { return 'side-effect' }
    if ($Path -match '/payment/(ageverification)') { return 'identity-or-migration' }
    if ($Path -match '/migration|/auth/(initialize|authorize|x_uid|captcha|sns|password|delete-session)|/client/app/config') { return 'identity-or-migration' }
    if ($Path -match '/moderate/filtering/commit|/linked/active/update|/purchase/alert/setting/update') { return 'side-effect' }
    if ($Path -match '/moderate/keywordlist|/auth/now|/payment/(balance|history|productlist|subscription/(history|productlist|status)|balance/unit/(list|history)|refund/balance|ticket/status|purchase/alert|purchase/alert/setting)|/linked/active/info') { return 'read-only' }
    if ($Path -match '/auth/clientlog') { return 'unknown' }
    return 'unknown'
}

$declPath = Resolve-Existing $Declarations 'Android declaration file'
$steamPath = Resolve-Existing $SteamShim 'Steam shim source'
$gatewayPath = Resolve-Existing $GatewaySource 'Android gateway source'
$windowsPath = $null
if ($WindowsPaymentAssembly) { $windowsPath = Resolve-Existing $WindowsPaymentAssembly 'Windows Steam payment assembly' }
$decl = Get-Content -LiteralPath $declPath -Raw -Encoding UTF8 | ConvertFrom-Json
$routes = @{}
$androidDeclarations = @{}

foreach ($class in @($decl.classes)) {
    foreach ($method in @($class.methods)) {
        foreach ($fragment in @($method.routeFragments)) {
            if ($fragment.pathFragment) {
                $path = Canonical ([string]$fragment.pathFragment)
                Add-Route $routes $path 'android-static'
                if (-not $androidDeclarations.ContainsKey($path)) { $androidDeclarations[$path] = @() }
                $keys = @($method.jsonConfigKeys | ForEach-Object { [string]$_.key } | Where-Object { $_ } | Sort-Object -Unique)
                $androidDeclarations[$path] += [ordered]@{
                    class=[string]$class.type
                    method=[string]$method.name
                    descriptor=[string]$method.descriptor
                    bodyKeys=$keys
                }
            }
        }
    }
}

# The static declaration only records the URL fragment. These are the verbs
# supported by the inspected SDK call sites and are deliberately conservative.
$verbMap = @{
    '/v1.0/auth/x_uid'=@('GET','POST'); '/v1.0/linked/active/info'=@('GET'); '/v1.0/linked/active/update'=@('POST')
    '/v1.0/payment/purchase/alert'=@('GET'); '/v1.0/payment/purchase/alert/setting'=@('GET'); '/v1.0/auth/clientlog'=@('POST')
}
foreach ($row in @($routes.Values)) {
    if ($verbMap.ContainsKey($row.path)) { foreach ($m in $verbMap[$row.path]) { $row.methods += $m } }
    elseif ($row.path -match '/(authorize|initialize|migration|purchase$|ageverification|update|commit|register|verify|captcha|sns|password|delete-session)') { $row.methods += 'POST' }
    else { $row.methods += 'GET' }
    $row.risk = Risk $row.path
}

# Extract the real Steam shim registrations. The router is mounted under /v1.0;
# canonicalization makes Steam and Android paths directly comparable.
$steamText = Get-Content -LiteralPath $steamPath -Raw -Encoding UTF8
foreach ($m in [regex]::Matches($steamText, '(?m)^\s*r\.(Get|Post|Put|Delete)\("([^"]+)"')) {
    Add-Route $routes ([string]$m.Groups[2].Value) 'steam-shim' $m.Groups[1].Value.ToUpperInvariant()
}

# Extract path literals from the Android gateway switch and observer list. This
# is source inspection only; it never probes or changes the running gateway.
$gatewayText = Get-Content -LiteralPath $gatewayPath -Raw -Encoding UTF8
foreach ($m in [regex]::Matches($gatewayText, '"(/(?:v1\.0/|moderate/)[^"]+)"')) {
    Add-Route $routes ([string]$m.Groups[1].Value) 'android-gateway'
}

# Optional Windows Steam managed assembly evidence.  The assembly exposes the
# client operation names even when its route strings are hidden in native code;
# map only operations whose URL is already established by the shared SDK
# surface. Unknown operations stay unclassified until a capture proves them.
$windowsRouteMap = @{
    authorize=@('/v1.0/auth/authorize')
    queryXuid=@('/v1.0/auth/x_uid')
    registerXuid=@('/v1.0/auth/x_uid')
    sendLogOnce=@('/v1.0/auth/clientlog')
    registerMigrationPasswordByWeb=@('/v1.0/auth/password-setup')
    verifyMigrationCodeByWeb=@('/v1.0/auth/password-verify')
    login3rdPartyUserAccountByWeb=@('/v1.0/auth/sns')
    manage3rdPartyAccountLinks=@('/v1.0/auth/sns-link')
    revoke3rdPartyAccessToken=@('/v1.0/auth/sns-revoke')
    verifyMigration3rdPartyUserAccountByWeb=@('/v1.0/auth/sns-verify')
    requestMigrationCode=@('/v1.0/migration/code')
    registerMigrationPassword=@('/v1.0/migration/password/register')
    verifyMigrationCode=@('/v1.0/migration/code/verify')
    registerMigrationUserAccount=@('/v1.0/migration/user/register')
    verifyMigrationUserAccount=@('/v1.0/migration/user/verify')
    requestMigration3rdPartyUserAccount=@('/v1.0/migration/3rd/user')
    registerMigration3rdPartyUserAccount=@('/v1.0/migration/3rd/user/register')
    unregisterMigration3rdPartyUserAccount=@('/v1.0/migration/3rd/user/unregister')
    clearMigration3rdPartyUserAccount=@('/v1.0/migration/3rd/user/clear')
    verifyMigration3rdPartyUserAccount=@('/v1.0/migration/3rd/user/verify')
    requestMigration=@('/v1.0/migration')
    queryForProductList=@('/v1.0/payment/productlist')
    purchase=@('/v1.0/payment/purchase')
    confirmPurchaseTransaction=@('/v1.0/payment/purchase/commit')
    queryPurchaseAlert=@('/v1.0/payment/purchase/alert')
    queryPurchaseAlertSetting=@('/v1.0/payment/purchase/alert/setting')
    updatePurchaseAlertSetting=@('/v1.0/payment/purchase/alert/setting/update')
    queryBalance=@('/v1.0/payment/balance')
    queryTransactionHistory=@('/v1.0/payment/history')
    queryRefundBalance=@('/v1.0/payment/refund/balance')
    queryBalanceUnitList=@('/v1.0/payment/balance/unit/list')
    queryBalanceUnitHistory=@('/v1.0/payment/balance/unit/history')
    querySubscriptionProductList=@('/v1.0/payment/subscription/productlist')
    querySubscriptionHistory=@('/v1.0/payment/subscription/history')
    querySubscriptionStatus=@('/v1.0/payment/subscription/status')
    queryTicketStatus=@('/v1.0/payment/ticket/status')
    queryClientAppConfigWithKey=@('/v1.0/client/app/config')
    requestActiveDeviceInfo=@('/v1.0/linked/active/info')
    updateActiveDevice=@('/v1.0/linked/active/update')
    registerAge=@('/v1.0/payment/ageverification')
    verifyAge=@('/v1.0/payment/ageverification')
    initializeMigration=@('/v1.0/migration/auth/initialize')
    requestQrMigrationAccessToken=@('/v1.0/migration/qr/accesstoken')
    generateQrMigrationToken=@('/v1.0/migration/qr/token/generate')
    queryQrMigrationToken=@('/v1.0/migration/qr/token')
    requestQrMigrationApproval=@('/v1.0/migration/qr/approval')
    requestSimpleQrMigrationSubmit=@('/v1.0/migration/qr/simple/submit')
    requestQrMigration=@('/v1.0/migration/qr/submit')
    requestQrMigrationCancel=@('/v1.0/migration/qr/cancel')
    requestQrMigrationTimeout=@('/v1.0/migration/qr/timeout')
    tryCaptchaAuth=@('/v1.0/auth/captcha')
}
$windowsSdkUnmappedOperations = @()
# These names are present in the Windows Payment/IL2CPP surface, but the
# inspected managed assembly does not expose a verified URL mapping for them.
# Keep them as capability evidence instead of inventing a route or enabling a
# purchase/device/security endpoint from a method name alone.
$windowsUnmappedCandidates = @(
    'queryForOrder','queryForProduct','queryUnfinishedOrder','queryUnfinishedOrders',
    'queryRestoreOrderResults','querySubmittedOrder','submit','restoreOrder',
    'forceCommit','restoreSubscriptionTransaction','verifyDevice','updateDeviceStatus',
    'updateUserToken','requestSecurebridgeJwt','validateSecurebridgeJwt',
    'requestSecurebridgeJwtForWebUI','validateSecurebridgeJwtForWebUI',
    'startSsoLogin','queryStoreCountryCode','requestMigrationUserAccount',
    'verifyMigrationUserAccount'
)
if ($windowsPath) {
    try {
        $assembly = [Reflection.Assembly]::LoadFrom($windowsPath)
        $methodNames = @($assembly.GetTypes() | ForEach-Object { $_.GetMethods([Reflection.BindingFlags]'Public,NonPublic,Static,Instance,DeclaredOnly') } | Select-Object -ExpandProperty Name -Unique)
        foreach ($methodName in $methodNames) {
            if ($windowsRouteMap.ContainsKey($methodName)) {
                foreach ($route in @($windowsRouteMap[$methodName])) {
                    Add-Route $routes $route 'windows-steam-sdk'
                    if ($routes[$route].windowsMethods -notcontains $methodName) { $routes[$route].windowsMethods += $methodName }
                }
            } elseif ($windowsUnmappedCandidates -contains $methodName -and $windowsSdkUnmappedOperations -notcontains $methodName) {
                $windowsSdkUnmappedOperations += $methodName
            }
        }
    } catch {
        Write-Warning "Could not inspect Windows Steam payment assembly: $($_.Exception.Message)"
    }
}

$observed = @{}
foreach ($log in @($LogPath)) {
    if ([string]::IsNullOrWhiteSpace($log) -or -not (Test-Path -LiteralPath $log -PathType Leaf)) { continue }
    foreach ($line in Get-Content -LiteralPath $log -Encoding UTF8) {
        $m = [regex]::Match($line, 'Android SDK:\s+method=(\w+)\s+path=(\S+)\s+algorithm=([^ ]*)\s+accepted=(true|false)\s+reason=(\S+)')
        if (-not $m.Success) { continue }
        $key = "$($m.Groups[1].Value) $($m.Groups[2].Value)"
        if (-not $observed.ContainsKey($key)) { $observed[$key] = [ordered]@{ method=$m.Groups[1].Value; path=Canonical $m.Groups[2].Value; accepted=($m.Groups[4].Value -eq 'true'); reason=$m.Groups[5].Value; logs=@() } }
        $observed[$key].logs += $log
    }
}
foreach ($event in @($observed.Values)) {
    Add-Route $routes $event.path 'runtime-observed' $event.method
    $routes[$event.path].observed += $event
}

$rows = @($routes.Values | Sort-Object path | ForEach-Object {
    $status = if ($_.sources -contains 'android-gateway') { 'implemented' } elseif ($_.sources -contains 'runtime-observed') { 'observed-only' } else { 'candidate' }
    $evidence = if (@($_.observed | Where-Object { $_.accepted }).Count -gt 0) { 'runtime-confirmed' } elseif ($_.sources -contains 'android-gateway') { 'gateway-source' } elseif ($_.sources -contains 'android-static' -and $_.sources -contains 'windows-steam-sdk') { 'android-static+windows-sdk' } elseif ($_.sources -contains 'android-static') { 'android-static-only' } elseif ($_.sources -contains 'windows-steam-sdk') { 'windows-sdk-operation-only' } elseif ($_.sources -contains 'steam-shim') { 'steam-shim-only' } else { 'unknown' }
    [ordered]@{
        path=$_.path
        methods=@($_.methods | Sort-Object -Unique)
        sources=@($_.sources | Sort-Object -Unique)
        androidDeclarations=@($androidDeclarations[$_.path])
        windowsMethods=@($_.windowsMethods | Sort-Object -Unique)
        risk=$_.risk
        evidence=$evidence
        status=$status
        observed=@($_.observed)
    }
})
$summary = [ordered]@{
    androidStatic=(@($rows | Where-Object {$_.sources -contains 'android-static'})).Count
    steamShim=(@($rows | Where-Object {$_.sources -contains 'steam-shim'})).Count
    gateway=(@($rows | Where-Object {$_.sources -contains 'android-gateway'})).Count
    windowsSteamSdk=(@($rows | Where-Object {$_.sources -contains 'windows-steam-sdk'})).Count
    observed=(@($rows | Where-Object {$_.sources -contains 'runtime-observed'})).Count
    androidStaticMissingGateway=(@($rows | Where-Object {($_.sources -contains 'android-static') -and -not ($_.sources -contains 'android-gateway')})).Count
    steamOnly=(@($rows | Where-Object {($_.sources -contains 'steam-shim') -and -not ($_.sources -contains 'android-static')})).Count
    readOnlyCandidates=(@($rows | Where-Object {$_.risk -eq 'read-only' -and -not ($_.sources -contains 'android-gateway')})).Count
    sideEffectCandidates=(@($rows | Where-Object {$_.risk -eq 'side-effect' -and -not ($_.sources -contains 'android-gateway')})).Count
    androidDeclarationMethods=(@($rows | ForEach-Object { $_.androidDeclarations } | Where-Object { $_ })).Count
    runtimeConfirmed=(@($rows | Where-Object { $_.evidence -eq 'runtime-confirmed' })).Count
    windowsOperationBacked=(@($rows | Where-Object { $_.sources -contains 'windows-steam-sdk' })).Count
}
$summary.windowsSdkUnmappedOperations = @($windowsSdkUnmappedOperations).Count
$report = [ordered]@{ schemaVersion=2; kind='seraph-sdk-route-audit'; generatedAtUtc=[DateTime]::UtcNow.ToString('o'); inputs=[ordered]@{ declarations=$declPath; steamShim=$steamPath; gatewaySource=$gatewayPath; windowsPaymentAssembly=$windowsPath; logs=@($LogPath) }; summary=$summary; windowsSdkUnmappedOperations=@($windowsSdkUnmappedOperations | Sort-Object); routes=$rows }

if ($JsonOut) { $jsonPath = [IO.Path]::GetFullPath($JsonOut); New-Item -ItemType Directory -Force -Path (Split-Path $jsonPath) | Out-Null; $report | ConvertTo-Json -Depth 12 | Set-Content -LiteralPath $jsonPath -Encoding UTF8 }
if ($MarkdownOut) {
    $mdPath = [IO.Path]::GetFullPath($MarkdownOut); New-Item -ItemType Directory -Force -Path (Split-Path $mdPath) | Out-Null
    $lines = [System.Collections.Generic.List[string]]::new(); $lines.Add('# Seraph SDK route audit'); $lines.Add(''); $lines.Add("Generated: $($report.generatedAtUtc)"); $lines.Add(''); $lines.Add('| Metric | Count |'); $lines.Add('|---|---:|'); foreach($p in $summary.GetEnumerator()) { $lines.Add("| $($p.Key) | $($p.Value) |") }; $lines.Add(''); $lines.Add('## Windows SDK operations without a verified URL'); $lines.Add(''); $lines.Add('These are capability hints only; no route is inferred from the method name:'); $lines.Add(''); foreach($name in @($windowsSdkUnmappedOperations | Sort-Object)) { $lines.Add("* ``$name``") }; $lines.Add(''); $lines.Add('| Path | Methods | Android SDK methods | Sources | Windows SDK methods | Risk | Evidence | Status |'); $lines.Add('|---|---|---|---|---|---|---|---|'); foreach($r in $rows) { $androidMethods = @($r.androidDeclarations | Where-Object { $null -ne $_ } | ForEach-Object { if ($_.PSObject.Properties.Name -contains 'class' -and $_.class) { "$($_.class)::$($_.method)" } else { [string]$_.method } } | Sort-Object -Unique); $lines.Add("| ``$($r.path)`` | $([string]::Join(', ',[string[]]$r.methods)) | $([string]::Join('<br>',[string[]]$androidMethods)) | $([string]::Join(', ',[string[]]$r.sources)) | $([string]::Join(', ',[string[]]$r.windowsMethods)) | $($r.risk) | $($r.evidence) | $($r.status) |") }; $lines -join "`n" | Set-Content -LiteralPath $mdPath -Encoding UTF8
}
$report | ConvertTo-Json -Depth 4
