#Requires -Version 7.0
# Resolve the current client catalog, resume bundles, and decode with its verified schema.
param(
    [string]$OutDir = '',
    [string]$GameDir = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed',
    [string]$AssetVersion = '',
    [string]$CatalogId = '',
    [string]$Proxy = 'socks5h://127.0.0.1:10808',
    [ValidateRange(1,16)][int]$DownloadParallelism = 6,
    [ValidateRange(1,5)][int]$DownloadAttempts = 3,
    [string]$ReuseMasterDirectory = '',
    [string]$ResultFile = '',
    [switch]$Force
)
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false
$root = Split-Path -Parent $PSScriptRoot
. (Join-Path $root 'tools/interopgen/ClientBuild.ps1')
. (Join-Path $root 'tools/masterdecode/MasterDecode.ps1')
. (Join-Path $PSScriptRoot 'UpdateSupport.ps1')
. (Join-Path $PSScriptRoot 'MasterCdn.ps1')
. (Join-Path $PSScriptRoot 'ClientResourceUpdate.ps1')
if (-not $OutDir) { $OutDir = Join-Path $root 'staging/master-cdn' }
$OutDir = Assert-UpdateProjectPath -Root $root -Path $OutDir -Tree
if (-not $ResultFile) { $ResultFile = Join-Path $OutDir 'master-ready.json' }
$ResultFile = Assert-UpdateProjectPath -Root $root -Path $ResultFile
$decoder = Join-Path $root 'tools/masterdecode/dist/masterdecode.exe'
$hbrip = Join-Path $root 'tools/hbrip/hbrip.exe'
foreach ($tool in @($decoder,$hbrip)) { if (-not (Test-Path -LiteralPath $tool -PathType Leaf)) { throw "Missing master-data tool: $tool" } }
Assert-MasterDecoderBuild -Executable $decoder | Out-Null
$dumpStatus = Get-ClientDumpStatus -GameDir $GameDir
if (-not $dumpStatus.Compatible) { throw $dumpStatus.Reason }
$dumpPath = Join-Path $dumpStatus.Directory 'dump.cs'
if (-not (Test-Path -LiteralPath $dumpPath -PathType Leaf)) { throw 'Capture the complete current-client schema before downloading Master data.' }
$assetInfo = Get-ClientAssetInfo -GameDir $GameDir
$resourceInfo = Get-UpdateClientResourceInfo -GameDir $GameDir -AssetVersion $AssetVersion -CatalogId $CatalogId
$AssetVersion = $resourceInfo.AssetVersion
if ($CatalogId) { $CatalogId = $CatalogId.ToLowerInvariant() }
if ($AssetVersion -notmatch '^\d+\.\d+\.\d+$' -or [version]$AssetVersion -lt [version]$assetInfo.AssetVersion) { throw 'The requested asset version is invalid or older than the installed client.' }
if ($CatalogId -and $CatalogId -notmatch '^[a-f0-9]{40}$') { throw 'Invalid explicit catalog identity.' }
$unityVersion = Get-ClientUnityVersion -GameDir $GameDir
$decoderHash = (Get-FileHash -LiteralPath $decoder -Algorithm SHA256).Hash.ToLowerInvariant()
$schemaHash = (Get-FileHash -LiteralPath $dumpPath -Algorithm SHA256).Hash.ToLowerInvariant()
$cdns = @('https://heaven-burns-red-assets-ap.akamaized.net/prod/assets','https://heaven-burns-red-assets.akamaized.net/prod/assets','https://heaven-burns-red-assets-kr.akamaized.net/prod/assets')
$work = Join-Path $OutDir 'work'
[IO.Directory]::CreateDirectory($work) | Out-Null
$lock = Open-UpdateLock (Join-Path $OutDir '.fetch.lock')
try {
    $installed = Join-Path $root 'masterdata/gamedata/master'
    $installedMarker = $null
    try {
        $installedMarker = Get-Content -LiteralPath (Join-Path $installed '_master-ready.json') -Raw -Encoding UTF8 | ConvertFrom-Json
        if ([string]$installedMarker.asset_version -ne $AssetVersion) { $installedMarker = $null }
    } catch {}
    $candidateMap = @{}
    function Add-CatalogCandidate([string]$Id, [string]$LocalPath = '', [string]$HashHint = '') {
        if ($Id -notmatch '^[a-f0-9]{40}$' -or ($CatalogId -and $Id -ne $CatalogId)) { return }
        if (-not $candidateMap.ContainsKey($Id)) { $candidateMap[$Id] = [pscustomobject]@{ Id=$Id; LocalPaths=@(); Required=$false } }
        if ($LocalPath) { $candidateMap[$Id].LocalPaths += $LocalPath }
        if ($installedMarker -and (($HashHint -and [string]$installedMarker.catalog_hash -eq $HashHint) -or ($installedMarker.PSObject.Properties['catalog_id'] -and [string]$installedMarker.catalog_id -eq $Id))) { $candidateMap[$Id].Required = $true }
    }
    if ($AssetVersion -eq $assetInfo.AssetVersion) { Add-CatalogCandidate $assetInfo.CatalogId (Join-Path $GameDir 'HeavenBurnsRed_Data/StreamingAssets/aa/catalog.bin') }
    if ($CatalogId) { Add-CatalogCandidate $CatalogId }
    if ($resourceInfo.CatalogId) {
        Add-CatalogCandidate $resourceInfo.CatalogId
        if ($resourceInfo.CatalogRequired) { $candidateMap[$resourceInfo.CatalogId].Required = $true }
    }
    if ($installedMarker -and $installedMarker.PSObject.Properties['catalog_id']) { Add-CatalogCandidate ([string]$installedMarker.catalog_id) }
    $wfs = Join-Path $env:USERPROFILE 'AppData/LocalLow/wfs'
    foreach ($data in @(Get-ChildItem -LiteralPath $wfs -Directory -Filter 'HeavenBurnsRed*' -ErrorAction SilentlyContinue)) {
        $cache = Join-Path $data.FullName 'com.unity.addressables'
        foreach ($file in @(Get-ChildItem -LiteralPath $cache -File -Filter 'catalog_*.bin' -ErrorAction SilentlyContinue)) {
            if ($file.Name -cmatch '^catalog_([a-f0-9]{40})\.bin$') {
                $id = $Matches[1]; $hashFile = [IO.Path]::ChangeExtension($file.FullName, '.hash')
                $hint = if (Test-Path -LiteralPath $hashFile -PathType Leaf) { [IO.File]::ReadAllText($hashFile).Trim() } else { '' }
                Add-CatalogCandidate $id $file.FullName $hint
            }
        }
    }
    $selectionPath = Join-Path $work 'catalog-selected.json'
    $previousSelection = $null
    try {
        $previousSelection = Get-Content -LiteralPath $selectionPath -Raw -Encoding UTF8 | ConvertFrom-Json
        if ($previousSelection.asset_version -eq $AssetVersion) { Add-CatalogCandidate ([string]$previousSelection.catalog_id) (Join-Path $work 'aa/catalog.bin') }
    } catch {}
    $minimum = if ($installedMarker -and $installedMarker.PSObject.Properties['catalog_last_modified_utc']) { $installedMarker.catalog_last_modified_utc } else { '' }
    $selected = Select-MasterCatalogRevision -Candidates @($candidateMap.Values) -MinimumModifiedUtc $minimum -Probe {
        param($candidate)
        $hashTarget = Join-Path $work ('catalog_' + $candidate.Id + '.hash')
        $urls = @($cdns | ForEach-Object { "$_/$AssetVersion/StandaloneWindows64/catalog_$($candidate.Id).hash" })
        $response = Invoke-MasterCdnFile -Urls $urls -Destination $hashTarget -Proxy $Proxy -Attempts $DownloadAttempts
        [pscustomobject]@{ Hash=[IO.File]::ReadAllText($hashTarget).Trim().ToLowerInvariant(); LastModifiedUtc=$response.LastModifiedUtc; Url=$response.Url }
    }
    Write-Host "[1/5] client assets $AssetVersion (install $($assetInfo.AssetVersion), source $($resourceInfo.Source)); verified catalog $($selected.Id) ($($selected.LastModifiedUtc))"
    $aa = Join-Path $work 'aa'
    [IO.Directory]::CreateDirectory($aa) | Out-Null
    $catalogPath = Join-Path $aa 'catalog.bin'
    $haveCatalog = (Test-Path -LiteralPath $catalogPath -PathType Leaf) -and (Get-FileHash -LiteralPath $catalogPath -Algorithm MD5).Hash -eq $selected.Hash
    if (-not $haveCatalog) {
        foreach ($source in $selected.LocalPaths) {
            Assert-ClientPlainPath $source
            if ((Test-Path -LiteralPath $source -PathType Leaf) -and (Get-FileHash -LiteralPath $source -Algorithm MD5).Hash -eq $selected.Hash) {
                [IO.File]::Copy($source, $catalogPath, $true); $haveCatalog=$true; break
            }
        }
    }
    if (-not $haveCatalog) {
        $urls = @($cdns | ForEach-Object { "$_/$AssetVersion/StandaloneWindows64/catalog_$($selected.Id).bin" })
        Invoke-MasterCdnFile -Urls $urls -Destination $catalogPath -Proxy $Proxy -Attempts $DownloadAttempts -ExpectedMd5 $selected.Hash | Out-Null
    }
    [IO.File]::WriteAllText((Join-Path $aa 'catalog.hash'), $selected.Hash, [Text.UTF8Encoding]::new($false))
    $catOut = Join-Path $work 'catalog_out'
    $tsv = Join-Path $catOut 'catalog/addresses.tsv'
    $catalogJsonPath = Join-Path $catOut 'catalog/catalog.json'
    $indexCurrent = $false
    try {
        $indexCurrent = $previousSelection.catalog_hash -eq $selected.Hash -and (Get-FileHash -LiteralPath $tsv -Algorithm SHA256).Hash -eq $previousSelection.addresses_sha256 -and (Get-FileHash -LiteralPath $catalogJsonPath -Algorithm SHA256).Hash -eq $previousSelection.index_sha256
    } catch {}
    if (-not $indexCurrent) {
        & $hbrip catalog --aa $aa --out $catOut *> (Join-Path $work 'catalog-export.log')
        if ($LASTEXITCODE -ne 0) { throw "Catalog export failed; see $work/catalog-export.log" }
    }
    $selection = [ordered]@{
        asset_version=$AssetVersion; catalog_id=$selected.Id; catalog_hash=$selected.Hash
        catalog_last_modified_utc=$(if ($selected.LastModifiedUtc) { $selected.LastModifiedUtc.ToString('o') } else { $null })
        addresses_sha256=(Get-FileHash -LiteralPath $tsv -Algorithm SHA256).Hash.ToLowerInvariant()
        index_sha256=(Get-FileHash -LiteralPath $catalogJsonPath -Algorithm SHA256).Hash.ToLowerInvariant()
    }
    Write-ClientJsonAtomic -Path $selectionPath -Value $selection
    $masterLines = @(Get-Content -LiteralPath $tsv -Encoding UTF8 | Where-Object { $_ -cmatch '^Master[A-Za-z0-9_]+\t' })
    $expectedTables = @($masterLines | ForEach-Object { ($_ -split "`t")[0] } | Sort-Object -Unique)
    $wanted = @($masterLines | ForEach-Object { ($_ -split "`t")[2] } | Sort-Object -Unique)
    if (-not $expectedTables.Count -or $wanted.Count -ne $expectedTables.Count) { throw 'Catalog Master addresses are empty or ambiguous.' }
    Write-Host "[2/5] complete catalog coverage: $($expectedTables.Count) Master resources"
    $cacheDirectories = @((Join-Path $OutDir 'master'), $installed)
    foreach ($update in Get-ChildItem -LiteralPath (Join-Path $root '_updates') -Directory -ErrorAction SilentlyContinue) { $cacheDirectories += Join-Path $update.FullName 'master-cdn/master' }
    if ($ReuseMasterDirectory) { $cacheDirectories = @((Assert-UpdateProjectPath -Root $root -Path $ReuseMasterDirectory -Tree)) }
    $reused = $false; $masterDirectory = ''
    if (-not $Force) {
        foreach ($cache in $cacheDirectories | Select-Object -Unique) {
            if (-not (Test-Path -LiteralPath $cache -PathType Container)) { continue }
            if (Test-MasterCacheMatch -Directory $cache -GameDir $GameDir -AssetVersion $AssetVersion -CatalogHash $selected.Hash -ExpectedTables $expectedTables -DecoderSha256 $decoderHash) {
                Save-MasterDecodeInventory -Directory $cache -ExpectedTables $expectedTables -DecoderSha256 $decoderHash
                $masterDirectory=$cache; $reused=$true; break
            }
        }
        if ($ReuseMasterDirectory -and -not $reused) { throw 'The explicit Master cache is incomplete or differs from the verified current catalog/schema/decoder.' }
    }
    if (-not $reused) {
        $bundles = Join-Path $work 'bundles'; [IO.Directory]::CreateDirectory($bundles) | Out-Null
        $meta = (Get-Content -LiteralPath $catalogJsonPath -Raw -Encoding UTF8 | ConvertFrom-Json).bundles
        $bundleInventoryPath = Join-Path $work 'bundle-inventory.json'
        $oldFiles = @{}
        try { foreach ($row in (Get-Content -LiteralPath $bundleInventoryPath -Raw -Encoding UTF8 | ConvertFrom-Json).files) { $oldFiles[[string]$row.name]=$row } } catch {}
        $plan = @(foreach ($name in $wanted) {
            if ($name -cnotmatch '^[a-f0-9]{32}\.bundle$' -or -not $meta.PSObject.Properties[$name] -or [long]$meta.PSObject.Properties[$name].Value.size -le 0) { throw 'Catalog contains an invalid Master bundle.' }
            $size = [long]$meta.PSObject.Properties[$name].Value.size; $path=Join-Path $bundles $name
            Assert-ClientPlainPath $path
            $valid = (Test-Path -LiteralPath $path -PathType Leaf) -and (Get-Item -LiteralPath $path).Length -eq $size
            if ($valid -and $oldFiles.ContainsKey($name)) { $valid = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -eq $oldFiles[$name].sha256 }
            if (-not $valid) { [pscustomobject]@{ Name=$name; Size=$size } }
        })
        Write-Host "[3/5] bundles to download $($plan.Count), reusable $($wanted.Count-$plan.Count), parallel $DownloadParallelism"
        $helper = Join-Path $PSScriptRoot 'MasterCdn.ps1'; $buildHelper=Join-Path $root 'tools/interopgen/ClientBuild.ps1'
        $downloads = @($plan | ForEach-Object -Parallel {
            $ErrorActionPreference='Stop'
            . $using:buildHelper
            . $using:helper
            $name=$_.Name; $size=$_.Size; $version=$using:AssetVersion; $hosts=$using:cdns
            try {
                $urls=@($hosts | ForEach-Object { "$_/$version/StandaloneWindows64/$name" })
                Invoke-MasterCdnFile -Urls $urls -Destination (Join-Path $using:bundles $name) -Proxy $using:Proxy -Attempts $using:DownloadAttempts -ExpectedSize $size | Out-Null
                [pscustomobject]@{ Name=$name; Success=$true }
            } catch { [pscustomobject]@{ Name=$name; Success=$false; Error=$_.Exception.Message } }
        } -ThrottleLimit $DownloadParallelism)
        if ($downloads.Count -ne $plan.Count -or @($downloads | Where-Object { -not $_.Success }).Count) { throw 'Some bundles failed; completed downloads remain reusable on the next run.' }
        foreach ($name in $wanted) { if ((Get-Item -LiteralPath (Join-Path $bundles $name)).Length -ne [long]$meta.PSObject.Properties[$name].Value.size) { throw "Bundle completeness check failed: $name" } }
        Write-ClientJsonAtomic -Path $bundleInventoryPath -Value @{ files=@(Get-ClientFileInventory -Directory $bundles -Names $wanted) }
        $extract = Join-Path $work ('extract-' + [Guid]::NewGuid().ToString('N'))
        Write-Host "[4/5] decoding with verified build $($dumpStatus.BuildId), Unity $unityVersion"
        & $decoder --dump $dumpPath --addresses $tsv --bundles $bundles --out $extract --unity-version $unityVersion
        if ($LASTEXITCODE -ne 0) { throw "Master decoding failed; output retained in $extract" }
        $report=Assert-MasterDecodeDirectory -Directory $extract -ExpectedTables $expectedTables -ExpectedDump $dumpPath -ExpectedUnityVersion $unityVersion
        $provenance=[ordered]@{
            asset_version=$AssetVersion; catalog_hash=$selected.Hash; catalog_id=$selected.Id
            catalog_last_modified_utc=$selection.catalog_last_modified_utc
            game_assembly_file_fingerprint=$dumpStatus.Fingerprint; interop_build=$dumpStatus.BuildId
            unity_version=$unityVersion; master_count=[int]$report.total_tables; json_count=[int]$report.json_tables
            legacy_binary_tables=@($report.legacy_binary_tables); completed_at=[DateTime]::UtcNow.ToString('o')
        }
        Write-ClientJsonAtomic -Path (Join-Path $extract '_master-ready.json') -Value $provenance
        Save-MasterDecodeInventory -Directory $extract -ExpectedTables $expectedTables -DecoderSha256 $decoderHash
        $masterDirectory=Assert-UpdateProjectPath -Root $root -Path (Join-Path $OutDir 'master') -Tree
        $previous=Join-Path $work ('master-previous-' + [Guid]::NewGuid().ToString('N'))
        if (Test-Path -LiteralPath $masterDirectory) { Move-Item -LiteralPath $masterDirectory -Destination $previous }
        try { Move-Item -LiteralPath $extract -Destination $masterDirectory } catch { if (Test-Path -LiteralPath $previous) { Move-Item -LiteralPath $previous -Destination $masterDirectory }; throw }
        # Keep a previous complete product. Repeated unchanged runs create none.
    } else { Write-Host '[3/5] verified complete cache reused; no bundle downloads or decoding' }
    $current=Assert-CurrentClientDump -GameDir $GameDir
    if ($current.build_id -ne $dumpStatus.BuildId -or (Get-FileHash -LiteralPath $dumpPath -Algorithm SHA256).Hash -ne $schemaHash -or (Get-ClientAssetInfo -GameDir $GameDir).SettingsSha256 -ne $assetInfo.SettingsSha256) { throw 'Client settings/schema changed during this fetch; output was not accepted.' }
    $marker=Assert-CurrentClientMasterData -GameDir $GameDir -Directory $masterDirectory -ExpectedAssetVersion $AssetVersion -ExpectedCatalogHash $selected.Hash
    $marker | Add-Member -NotePropertyName catalog_id -NotePropertyValue $selected.Id -Force
    $marker | Add-Member -NotePropertyName catalog_last_modified_utc -NotePropertyValue $selection.catalog_last_modified_utc -Force
    Write-ClientJsonAtomic -Path (Join-Path $masterDirectory '_master-ready.json') -Value $marker
    $result=[ordered]@{ success=$true; asset_version=$AssetVersion; catalog_id=$selected.Id; catalog_hash=$selected.Hash; catalog_path=$catalogPath; catalog_sha256=(Get-FileHash -LiteralPath $catalogPath).Hash.ToLowerInvariant(); resource_source=$resourceInfo.Source; resource_evidence_path=$resourceInfo.EvidencePath; catalog_last_modified_utc=$selection.catalog_last_modified_utc; master_directory=[IO.Path]::GetFullPath($masterDirectory); master_count=$marker.master_count; json_count=$marker.json_count; cache_reused=$reused; interop_build=$current.build_id; completed_at=[DateTime]::UtcNow.ToString('o') }
    Write-ClientJsonAtomic -Path $ResultFile -Value $result
    Write-Host "[5/5] ready: $($marker.master_count) resources ($($marker.json_count) JSON, $($marker.master_count-$marker.json_count) retained legacy binaries) -> $masterDirectory"
} finally { $lock.Dispose() }
