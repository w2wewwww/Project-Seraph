# Public-CDN helpers. No authenticated API is used.
function Invoke-MasterCdnFile {
    param([Parameter(Mandatory=$true)][string[]]$Urls, [Parameter(Mandatory=$true)][string]$Destination, [string]$Proxy = '', [int]$Attempts = 2, [long]$ExpectedSize = 0, [string]$ExpectedMd5 = '')
    Assert-ClientPlainPath $Destination
    [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName([IO.Path]::GetFullPath($Destination))) | Out-Null
    $temporary = $Destination + '.part-' + [Guid]::NewGuid().ToString('N')
    $headers = $temporary + '.headers'
    $errors = $temporary + '.errors'
    $routes = if ($Proxy) { @($Proxy, '') } else { @('') }
    $PSNativeCommandUseErrorActionPreference = $false
    try {
        for ($attempt = 1; $attempt -le $Attempts; $attempt++) {
            foreach ($url in $Urls) {
                $uri = [Uri]$url
                if ($uri.Scheme -ne 'https') { throw 'CDN downloads require HTTPS.' }
                foreach ($route in $routes) {
                    $arguments = @('-sS','--fail','--location','--proto','=https','--proto-redir','=https','--connect-timeout','8','--max-time','60','--header','Cache-Control: no-cache','--dump-header',$headers,'--output',$temporary)
                    if ($route) { $arguments += @('--proxy',$route,'--noproxy','invalid.local') } else { $arguments += @('--noproxy','*') }
                    & curl.exe @arguments $url 2>$errors
                    if ($LASTEXITCODE -ne 0 -or -not [IO.File]::Exists($temporary)) { continue }
                    $length = (Get-Item -LiteralPath $temporary).Length
                    if ($length -le 0 -or ($ExpectedSize -gt 0 -and $length -ne $ExpectedSize)) { continue }
                    if ($ExpectedMd5 -and (Get-FileHash -LiteralPath $temporary -Algorithm MD5).Hash -ne $ExpectedMd5) { continue }
                    $headerText = [IO.File]::ReadAllText($headers)
                    $modified = [regex]::Matches($headerText, '(?im)^Last-Modified:\s*([^\r\n]+)')
                    $modifiedUtc = $null
                    if ($modified.Count) { $modifiedUtc = [DateTimeOffset]::Parse($modified[$modified.Count-1].Groups[1].Value, [Globalization.CultureInfo]::InvariantCulture).UtcDateTime }
                    if ([IO.File]::Exists($Destination)) { [IO.File]::Replace($temporary, $Destination, [NullString]::Value) } else { [IO.File]::Move($temporary, $Destination) }
                    return [pscustomobject]@{ Url=$url; LastModifiedUtc=$modifiedUtc; Bytes=$length; Route=$(if ($route) { 'proxy' } else { 'direct' }) }
                }
            }
        }
        throw ('Public CDN download failed after proxy/direct fallback: ' + ([Uri]$Urls[0]).AbsolutePath)
    } finally {
        foreach ($path in @($temporary,$headers,$errors)) { if ([IO.File]::Exists($path)) { [IO.File]::Delete($path) } }
    }
}

function Select-MasterCatalogRevision {
    param([Parameter(Mandatory=$true)][object[]]$Candidates, [Parameter(Mandatory=$true)][scriptblock]$Probe, $MinimumModifiedUtc = '')
    $available = @()
    foreach ($candidate in $Candidates) {
        if ([string]$candidate.Id -notmatch '^[a-f0-9]{40}$') { throw 'Invalid catalog identity.' }
        try {
            $remote = & $Probe $candidate
            if ([string]$remote.Hash -notmatch '^[a-f0-9]{32}$') { throw 'Published catalog content hash is invalid.' }
            $available += [pscustomobject]@{ Id=$candidate.Id; Hash=$remote.Hash; LastModifiedUtc=$remote.LastModifiedUtc; Url=$remote.Url; LocalPaths=@($candidate.LocalPaths); Required=[bool]$candidate.Required }
        } catch {
            if ($candidate.Required) { throw ('Cannot verify a required client catalog; refusing a downgrade: ' + $_.Exception.Message) }
            Write-Verbose ('Ignoring an unavailable catalog candidate: ' + $candidate.Id)
        }
    }
    if (-not $available.Count) { throw 'No catalog was verified for this asset version on the public CDN.' }
    if ($available.Count -gt 1 -and @($available | Where-Object { -not $_.LastModifiedUtc }).Count) { throw 'Multiple catalog revisions lack timestamps; selection would be ambiguous.' }
    $selected = $available | Sort-Object LastModifiedUtc -Descending | Select-Object -First 1
    $ties = @($available | Where-Object { $_.LastModifiedUtc -eq $selected.LastModifiedUtc -and $_.Hash -ne $selected.Hash })
    if ($ties.Count) { throw 'Different catalog revisions have the same timestamp; pass an explicit catalog identity.' }
    if ($MinimumModifiedUtc -and (-not $selected.LastModifiedUtc -or $selected.LastModifiedUtc -lt (ConvertTo-UpdateUtcDateTime $MinimumModifiedUtc))) { throw 'The selected catalog is older than the installed revision.' }
    return $selected
}

function Test-MasterCacheMatch {
    param([Parameter(Mandatory=$true)][string]$Directory, [Parameter(Mandatory=$true)][string]$GameDir, [Parameter(Mandatory=$true)][string]$AssetVersion, [Parameter(Mandatory=$true)][string]$CatalogHash, [Parameter(Mandatory=$true)][string[]]$ExpectedTables, [Parameter(Mandatory=$true)][string]$DecoderSha256)
    try {
        Assert-CurrentClientMasterData -GameDir $GameDir -Directory $Directory -ExpectedAssetVersion $AssetVersion -ExpectedCatalogHash $CatalogHash | Out-Null
        Assert-MasterDecodeDirectory -Directory $Directory -ExpectedTables $ExpectedTables | Out-Null
        $inventoryPath = Join-Path $Directory '_master-files.json'
        if (Test-Path -LiteralPath $inventoryPath) {
            $inventory = Get-Content -LiteralPath $inventoryPath -Raw -Encoding UTF8 | ConvertFrom-Json
            if ([string]$inventory.decoder_sha256 -ne $DecoderSha256) { return $false }
        }
        return $true
    } catch { return $false }
}
