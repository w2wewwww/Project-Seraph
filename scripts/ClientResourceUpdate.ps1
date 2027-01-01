# Discover hot updates independently of the Steam install and synchronize resource metadata.
# Compatible with Windows PowerShell 5.1. Dot-sourcing performs no work.
function Read-UpdateResourceText {
    param([Parameter(Mandatory=$true)][string]$Path)
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return '' }
    Assert-ClientPlainPath $Path
    $stream=$null; $reader=$null
    try {
        $stream=[IO.File]::Open($Path,[IO.FileMode]::Open,[IO.FileAccess]::Read,([IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete))
        $reader=New-Object IO.StreamReader -ArgumentList $stream
        return $reader.ReadToEnd()
    } finally { if ($reader) { $reader.Dispose() } elseif ($stream) { $stream.Dispose() } }
}

function Get-UpdateResourceVersionFromText {
    param([AllowEmptyString()][string]$Text)
    $hash=''; $latest=$null
    foreach ($entry in [regex]::Matches($Text,'(?m)^[ \t]*UpdateAsset(?<kind>Hash|Version):[ \t]*\S+[ \t]*->[ \t]*(?<value>\S+)[ \t]*\r?$')) {
        $value=$entry.Groups['value'].Value
        if ($entry.Groups['kind'].Value -eq 'Hash') {
            if ($value -cnotmatch '^[a-fA-F0-9]{40}$') { throw 'The client log contains an invalid updated catalog identity.' }
            $hash=$value.ToLowerInvariant()
        } else {
            if ($value -notmatch '^\d+\.\d+\.\d+$') { throw 'The client log contains an invalid updated asset version.' }
            [void][version]$value
            $latest=[pscustomobject]@{ AssetVersion=$value; CatalogId=$hash }
        }
    }
    return $latest
}

function Get-UpdateClientResourceInfo {
    param(
        [Parameter(Mandatory=$true)][string]$GameDir,
        [string]$AssetVersion='', [string]$CatalogId='',
        [string]$OfficialDataDirectory=(Join-Path $env:USERPROFILE 'AppData/LocalLow/wfs/HeavenBurnsRed')
    )
    $installed=Get-ClientAssetInfo -GameDir $GameDir
    if ($AssetVersion -and $AssetVersion -notmatch '^\d+\.\d+\.\d+$') { throw 'Invalid explicit asset version.' }
    if ($CatalogId -and $CatalogId -cnotmatch '^[a-fA-F0-9]{40}$') { throw 'Invalid explicit catalog identity.' }
    $evidence=@([pscustomobject]@{ AssetVersion=$installed.AssetVersion; CatalogId=$installed.CatalogId; Source='install'; Path=$installed.SettingsPath; ObservedUtc=[DateTime]::MinValue })
    # A committed resource record survives log rotation, but never a different client file.
    $recordPath=Join-Path $GameDir 'clientpatch/resource-version.json'
    if (Test-Path -LiteralPath $recordPath -PathType Leaf) {
        try {
            Assert-ClientPlainPath $recordPath
            $record=Get-Content -LiteralPath $recordPath -Raw -Encoding UTF8 | ConvertFrom-Json
            if ($record.format_version -ne 1 -or [string]$record.asset_version -notmatch '^\d+\.\d+\.\d+$' -or [string]$record.catalog_id -cnotmatch '^[a-f0-9]{40}$' -or [string]$record.catalog_sha256 -cnotmatch '^[a-f0-9]{64}$') { throw 'Invalid committed resource record.' }
            if ($record.settings_sha256 -ne $installed.SettingsSha256 -or $record.game_assembly_sha256 -ne (Get-FileHash -LiteralPath (Join-Path $GameDir 'GameAssembly.dll')).Hash) { throw 'Resource record belongs to another installed client.' }
            $catalog=Join-Path $GameDir ('clientpatch/resources/catalog_'+$record.catalog_id+'_'+$record.catalog_sha256+'.bin')
            Assert-ClientPlainPath $catalog
            if ((Get-FileHash -LiteralPath $catalog).Hash -ne $record.catalog_sha256) { throw 'Committed resource catalog changed.' }
            $evidence+=[pscustomobject]@{ AssetVersion=[string]$record.asset_version; CatalogId=[string]$record.catalog_id; Source='committed'; Path=$recordPath; ObservedUtc=(ConvertTo-UpdateUtcDateTime $record.completed_at) }
        } catch { Write-Verbose ('Ignoring stale resource provenance: '+$_.Exception.Message) }
    }
    # Read only the official profile. A local test launch reports the private server's version.
    foreach ($name in @('Player.log','Player-prev.log')) {
        $path=Join-Path $OfficialDataDirectory $name
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { continue }
        $observed=Get-UpdateResourceVersionFromText -Text (Read-UpdateResourceText $path)
        if ($observed) { $evidence+=[pscustomobject]@{ AssetVersion=$observed.AssetVersion; CatalogId=$observed.CatalogId; Source='official-log'; Path=$path; ObservedUtc=(Get-Item -LiteralPath $path).LastWriteTimeUtc } }
    }
    $known=$evidence | Sort-Object @{Expression={[version]$_.AssetVersion};Descending=$true},@{Expression={$_.ObservedUtc};Descending=$true} | Select-Object -First 1
    if ($AssetVersion -and [version]$AssetVersion -lt [version]$known.AssetVersion) { throw ('Requested assets '+$AssetVersion+' are older than the observed client resources '+$known.AssetVersion+'.') }
    $resolved=if ($AssetVersion) { $AssetVersion } else { $known.AssetVersion }
    $id=if ($CatalogId) { $CatalogId.ToLowerInvariant() } elseif ($resolved -eq $known.AssetVersion) { $known.CatalogId } else { '' }
    $source=if ($AssetVersion -or $CatalogId) { 'explicit' } else { $known.Source }
    return [pscustomobject]@{
        AssetVersion=$resolved; CatalogId=$id; Source=$source; EvidencePath=$known.Path
        CatalogRequired=([bool]$CatalogId -or ($resolved -eq $known.AssetVersion -and $known.Source -ne 'install' -and [bool]$id))
        InstalledAssetVersion=$installed.AssetVersion; InstalledCatalogId=$installed.CatalogId
        SettingsSha256=$installed.SettingsSha256
    }
}

function Get-UpdatePrivateResourceProfile {
    param([Parameter(Mandatory=$true)][string]$GameDir, [string]$LocalLowRoot=(Join-Path $env:USERPROFILE 'AppData/LocalLow'))
    $text=Read-UpdateResourceText (Join-Path $GameDir 'clientpatch/clientpatch.toml')
    if (-not (Get-TomlBooleanText -Text $text -Section 'isolation' -Key 'enable')) { throw 'Client resource synchronization requires an isolated profile.' }
    $section=[regex]::Match($text,'(?ms)^[ \t]*\[isolation\][ \t]*(?:#[^\r\n]*)?\r?\n(?<body>.*?)(?=^[ \t]*\[|\z)').Groups['body'].Value
    $match=[regex]::Match($section,'(?m)^[ \t]*suffix[ \t]*=[ \t]*"(?<suffix>[^"]+)"[ \t]*(?:#[^\r\n]*)?\r?$')
    $suffix=if ($match.Success) { $match.Groups['suffix'].Value } else { 'clientpatch' }
    if ($suffix -notmatch '^[A-Za-z0-9_-](?:[A-Za-z0-9_.-]{0,62}[A-Za-z0-9_-])?$' -or $suffix.Contains('..')) { throw 'Invalid isolated resource profile suffix.' }
    $directory=Join-Path $LocalLowRoot ('wfs/HeavenBurnsRed.'+$suffix+'.isolated')
    Assert-ClientPlainPath $directory
    return [pscustomobject]@{ Suffix=$suffix; Directory=$directory; CatalogDirectory=(Join-Path $directory 'com.unity.addressables') }
}

function Sync-UpdateClientResources {
    param([Parameter(Mandatory=$true)][string]$GameDir, [Parameter(Mandatory=$true)]$FetchResult, [string]$LocalLowRoot=(Join-Path $env:USERPROFILE 'AppData/LocalLow'))
    if (-not $FetchResult.success -or [string]$FetchResult.asset_version -notmatch '^\d+\.\d+\.\d+$' -or [string]$FetchResult.catalog_id -cnotmatch '^[a-f0-9]{40}$' -or [string]$FetchResult.catalog_hash -cnotmatch '^[a-f0-9]{32}$' -or [string]$FetchResult.catalog_sha256 -cnotmatch '^[a-f0-9]{64}$') { throw 'A verified resource fetch is required before client synchronization.' }
    $installed=Get-ClientAssetInfo -GameDir $GameDir
    if ([version]$FetchResult.asset_version -lt [version]$installed.AssetVersion) { throw 'Client resource synchronization would downgrade the installed assets.' }
    $catalog=[IO.Path]::GetFullPath([string]$FetchResult.catalog_path)
    Assert-ClientPlainPath $catalog
    if ((Get-FileHash -LiteralPath $catalog -Algorithm MD5).Hash -ne $FetchResult.catalog_hash -or (Get-FileHash -LiteralPath $catalog).Hash -ne $FetchResult.catalog_sha256) { throw 'The verified resource catalog changed before synchronization.' }
    $profile=Get-UpdatePrivateResourceProfile -GameDir $GameDir -LocalLowRoot $LocalLowRoot
    $resourceDirectory=Join-Path $GameDir 'clientpatch/resources'
    foreach ($directory in @($resourceDirectory,$profile.CatalogDirectory)) { Assert-ClientPlainPath $directory; [IO.Directory]::CreateDirectory($directory) | Out-Null }
    $resourcePath=Join-Path $resourceDirectory ('catalog_'+$FetchResult.catalog_id+'_'+$FetchResult.catalog_sha256+'.bin')
    $cachePath=Join-Path $profile.CatalogDirectory ('catalog_'+$FetchResult.catalog_id+'.bin')
    $bytes=[IO.File]::ReadAllBytes($catalog)
    foreach ($path in @($resourcePath,$cachePath)) {
        Assert-ClientPlainPath $path
        if (-not (Test-Path -LiteralPath $path -PathType Leaf) -or (Get-FileHash -LiteralPath $path).Hash -ne $FetchResult.catalog_sha256) { Write-UpdateBytesAtomic -Path $path -Bytes $bytes }
    }
    $hashPath=[IO.Path]::ChangeExtension($cachePath,'.hash')
    if ((Read-UpdateResourceText $hashPath).Trim() -ne $FetchResult.catalog_hash) { Write-UpdateBytesAtomic -Path $hashPath -Bytes ([Text.UTF8Encoding]::new($false).GetBytes([string]$FetchResult.catalog_hash)) }
    $record=[ordered]@{
        format_version=1; profile_suffix=$profile.Suffix; asset_version=[string]$FetchResult.asset_version
        catalog_id=[string]$FetchResult.catalog_id; catalog_md5=[string]$FetchResult.catalog_hash; catalog_sha256=[string]$FetchResult.catalog_sha256
        game_assembly_sha256=(Get-FileHash -LiteralPath (Join-Path $GameDir 'GameAssembly.dll')).Hash.ToLowerInvariant()
        settings_sha256=$installed.SettingsSha256; completed_at=[DateTime]::UtcNow.ToString('o')
    }
    # The immutable catalog is written first; the version record commits the resource selection.
    Write-ClientJsonAtomic -Path (Join-Path $GameDir 'clientpatch/resource-version.json') -Value $record
    return [pscustomobject]$record
}
