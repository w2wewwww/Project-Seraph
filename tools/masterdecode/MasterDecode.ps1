# Validate the complete catalog coverage produced by masterdecode. PS 5.1 compatible.
function Assert-MasterTypesEvidence {
    param([string]$Directory, [string[]]$JsonNames, [string]$SchemaPath)
    $path = Join-Path $Directory '.save-sync-master-types'
    if (-not (Test-Path -LiteralPath $path)) { return '' }
    Assert-ClientPlainPath $path
    if (-not (Test-Path -LiteralPath $path -PathType Leaf) -or (Get-Item -LiteralPath $path).Length -gt 2MB) { throw 'Master type evidence exceeds its file boundary.' }
    $proof = Get-Content -LiteralPath $path -Raw -Encoding UTF8 | ConvertFrom-Json
    if ([string]$proof.format -cne 'lilypad-master-types/1' -or [string]$proof.sourceKind -cne 'dump-cs' -or
        [string]$proof.sourceSha256 -cnotmatch '^[a-f0-9]{64}$' -or $null -eq $proof.schema.classes -or $null -eq $proof.files) { throw 'Master type evidence identity is invalid.' }
    if (-not (Test-Path -LiteralPath $SchemaPath -PathType Leaf) -or (Get-FileHash -LiteralPath $SchemaPath -Algorithm SHA256).Hash -ne [string]$proof.sourceSha256) { throw 'Master type evidence belongs to a changed schema.' }
    $expected = @($JsonNames | ForEach-Object { $_ + '.json' })
    $actual = @($proof.files.PSObject.Properties | ForEach-Object { $_.Name })
    if ($expected.Count -ne $actual.Count -or (Compare-Object @($expected | Sort-Object) @($actual | Sort-Object))) { throw 'Master type evidence game-table coverage differs.' }
    foreach ($name in $expected) {
        $digest = [string]$proof.files.PSObject.Properties[$name].Value
        if ($digest -cnotmatch '^[a-f0-9]{64}$' -or (Get-FileHash -LiteralPath (Join-Path $Directory $name) -Algorithm SHA256).Hash -ne $digest) { throw "Master type evidence file binding differs: $name" }
    }
    return (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
}

function Get-MasterDecodeSourceFingerprint {
    $workspaceRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
    $files = @(
        (Join-Path $workspaceRoot 'tools/masterdecode/masterdecode.py'),
        (Join-Path $workspaceRoot 'tools/masterdecode/masterdecode.spec'),
        (Join-Path $workspaceRoot 'tools/masterdecode/vendor/gen_schema_from_dumpcs.py'),
        (Join-Path $workspaceRoot 'tools/masterdecode/vendor/masterbin.py')
    )
    $parts = foreach ($path in $files) {
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { throw "Master decoder source is missing: $path" }
        (Split-Path -Leaf $path) + '=' + (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
    }
    $sha = [Security.Cryptography.SHA256]::Create()
    try { return ([BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes(($parts -join "`n") + "`n")))).Replace('-', '').ToLowerInvariant() }
    finally { $sha.Dispose() }
}

function Assert-MasterDecoderBuild {
    param([Parameter(Mandatory=$true)][string]$Executable)
    Assert-ClientPlainPath $Executable
    $manifestPath = Join-Path ([IO.Path]::GetDirectoryName([IO.Path]::GetFullPath($Executable))) 'masterdecode-build.json'
    if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) { throw 'Master decoder build manifest is missing; rebuild tools/masterdecode before syncing.' }
    $manifest = Get-Content -LiteralPath $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
    $sourceHash = Get-MasterDecodeSourceFingerprint
    $binaryHash = (Get-FileHash -LiteralPath $Executable -Algorithm SHA256).Hash.ToLowerInvariant()
    if ([string]$manifest.source_sha256 -ne $sourceHash -or [string]$manifest.binary_sha256 -ne $binaryHash) { throw 'Master decoder executable does not match the current decoder source.' }
    return $manifest
}

function Assert-MasterDecodeDirectory {
    param(
        [Parameter(Mandatory=$true)][string]$Directory,
        [string[]]$ExpectedTables = @(),
        [string]$ExpectedDump = '',
        [string]$ExpectedUnityVersion = '',
        [switch]$FullValidation
    )
    $directoryPath = [IO.Path]::GetFullPath($Directory)
    $current = $directoryPath
    while ($current) {
        if ((Test-Path -LiteralPath $current) -and ((Get-Item -LiteralPath $current -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Linked master path: $current" }
        $current = [IO.Path]::GetDirectoryName($current)
    }
    $reportPath = Join-Path $directoryPath '_decode-report.json'
    if (-not (Test-Path -LiteralPath $reportPath -PathType Leaf)) { throw 'Master decode report is missing.' }
    if ((Get-Item -LiteralPath $reportPath -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Linked master decode report.' }
    $report = Get-Content -LiteralPath $reportPath -Raw -Encoding UTF8 | ConvertFrom-Json
    foreach ($key in @('source_dump','total_tables','json_tables','legacy_binary_tables','row_counts')) {
        if ($null -eq $report.PSObject.Properties[$key]) { throw "Master decode report lacks $key." }
    }
    if ($ExpectedDump -and -not [IO.Path]::GetFullPath([string]$report.source_dump).Equals([IO.Path]::GetFullPath($ExpectedDump), [StringComparison]::OrdinalIgnoreCase)) { throw 'Master schema belongs to a different dump.' }
    if ($ExpectedUnityVersion -and [string]$report.unity_version -ne $ExpectedUnityVersion) { throw 'Master decode Unity version differs from the current client.' }
    $jsonNames = @($report.row_counts.PSObject.Properties | ForEach-Object { $_.Name })
    $binaryRows = @($report.legacy_binary_tables)
    $binaryNames = @($binaryRows | ForEach-Object { [string]$_.name })
    $names = @($jsonNames) + @($binaryNames)
    if ($names.Count -eq 0 -or @($names | Sort-Object -Unique).Count -ne $names.Count) { throw 'Master report contains empty or duplicate coverage.' }
    if ([int]$report.total_tables -ne $names.Count -or [int]$report.json_tables -ne $jsonNames.Count) { throw 'Master report counts do not match its table coverage.' }
    foreach ($name in $names) { if ($name -cnotmatch '^Master[A-Za-z0-9_]+$') { throw "Invalid master table name: $name" } }
    if ($ExpectedTables.Count -gt 0 -and (Compare-Object ($ExpectedTables | Sort-Object -Unique) ($names | Sort-Object -Unique))) { throw 'Decoded master coverage does not match the catalog.' }
    $files = @(Get-ChildItem -LiteralPath $directoryPath -File -Force | Where-Object { $_.Name -imatch '^Master.*\.(json|bin)$' })
    $expectedFiles = @($jsonNames | ForEach-Object { $_ + '.json' }) + @($binaryNames | ForEach-Object { $_ + '.bin' })
    if (Compare-Object ($expectedFiles | Sort-Object) ($files.Name | Sort-Object)) { throw 'Decoded master files differ from the report (missing, extra, or duplicate formats).' }
    foreach ($file in $files) {
        if ($file.Length -eq 0 -or ($file.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Empty or linked master file: $($file.Name)" }
    }
    $schemaPath = if ($ExpectedDump) { $ExpectedDump } else { [string]$report.source_dump }
    $typesSHA256 = Assert-MasterTypesEvidence -Directory $directoryPath -JsonNames $jsonNames -SchemaPath $schemaPath
    $inventoryPath = Join-Path $directoryPath '_master-files.json'
    if (-not $FullValidation -and (Test-Path -LiteralPath $inventoryPath -PathType Leaf)) {
        Assert-ClientPlainPath $inventoryPath
        $inventory = Get-Content -LiteralPath $inventoryPath -Raw -Encoding UTF8 | ConvertFrom-Json
        if ([int]$inventory.validation_version -ne 1 -or (Get-FileHash -LiteralPath $reportPath -Algorithm SHA256).Hash -ne [string]$inventory.report_sha256) { throw 'Master validation inventory does not match its report.' }
        if ($inventory.PSObject.Properties['master_types_sha256'] -and [string]$inventory.master_types_sha256 -ne $typesSHA256) { throw 'Master validation inventory type evidence changed.' }
        Assert-ClientFileInventory -Directory $directoryPath -Files @($inventory.files) -RequiredNames $expectedFiles
        if (Compare-Object @($expectedFiles | Sort-Object) @($inventory.files.name | Sort-Object)) { throw 'Master validation inventory coverage is incomplete.' }
        $schemaPath = if ($ExpectedDump) { $ExpectedDump } else { [string]$report.source_dump }
        if (-not (Test-Path -LiteralPath $schemaPath -PathType Leaf) -or (Get-FileHash -LiteralPath $schemaPath -Algorithm SHA256).Hash -ne [string]$inventory.schema_sha256) { throw 'Master validation inventory belongs to a changed schema.' }
        # Every byte, report and schema still match the completed row validation.
        return $report
    }
    foreach ($name in $jsonNames) {
        $table = Get-Content -LiteralPath (Join-Path $directoryPath ($name + '.json')) -Raw -Encoding UTF8 | ConvertFrom-Json
        $items = $table.PSObject.Properties['items']
        if ($null -eq $items -or $items.Value -isnot [array] -or $items.Value.Count -ne [int]$report.row_counts.PSObject.Properties[$name].Value) { throw "Master JSON rows do not match the report: $name" }
    }
    foreach ($row in $binaryRows) {
        if ([int]$row.rows -le 0 -or -not [string]$row.reason) { throw 'Unresolved binary master must have a row count and an explicit reason.' }
    }
    return $report
}

function Assert-CurrentClientMasterData {
    param(
        [Parameter(Mandatory=$true)][string]$GameDir,
        [Parameter(Mandatory=$true)][string]$Directory,
        [string]$ExpectedAssetVersion = '',
        [string]$ExpectedCatalogHash = ''
    )
    $latest = Assert-CurrentClientDump -GameDir $GameDir
    $dump = Join-Path (Join-Path $GameDir ('clientpatch\interop\' + $latest.build_id)) 'dump.cs'
    $report = Assert-MasterDecodeDirectory -Directory $Directory -ExpectedDump $dump
    $markerPath = Join-Path $Directory '_master-ready.json'
    if (-not (Test-Path -LiteralPath $markerPath -PathType Leaf)) { throw 'Master client provenance is missing.' }
    if ((Get-Item -LiteralPath $markerPath -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Linked master provenance marker.' }
    $marker = Get-Content -LiteralPath $markerPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ([string]$marker.game_assembly_file_fingerprint -ne [string]$latest.game_assembly_file_fingerprint -or [string]$marker.interop_build -ne [string]$latest.build_id) { throw 'Master data was decoded for a different client.' }
    if (-not [string]$marker.asset_version -or -not [string]$marker.catalog_hash -or [int]$marker.master_count -ne [int]$report.total_tables -or [int]$marker.json_count -ne [int]$report.json_tables) { throw 'Master client provenance is incomplete.' }
    if ($ExpectedAssetVersion -and [string]$marker.asset_version -ne $ExpectedAssetVersion) { throw 'Master resources belong to a different asset version.' }
    if ($ExpectedCatalogHash -and [string]$marker.catalog_hash -ne $ExpectedCatalogHash) { throw 'Master resources belong to a different catalog revision.' }
    if ($marker.PSObject.Properties['unity_version'] -and [string]$marker.unity_version -ne [string]$report.unity_version) { throw 'Master provenance and decode Unity versions differ.' }
    return $marker
}

function Save-MasterDecodeInventory {
    param([Parameter(Mandatory=$true)][string]$Directory, [string[]]$ExpectedTables = @(), [string]$DecoderSha256 = '')
    $inventoryPath = Join-Path $Directory '_master-files.json'
    if (Test-Path -LiteralPath $inventoryPath -PathType Leaf) {
        Assert-MasterDecodeDirectory -Directory $Directory -ExpectedTables $ExpectedTables | Out-Null
        $existing = Get-Content -LiteralPath $inventoryPath -Raw -Encoding UTF8 | ConvertFrom-Json
        if (-not $DecoderSha256 -or [string]$existing.decoder_sha256 -eq $DecoderSha256) { return }
        throw 'The decoder changed; regenerate this cache before registering it.'
    }
    $report = Assert-MasterDecodeDirectory -Directory $Directory -ExpectedTables $ExpectedTables -FullValidation
    $names = @($report.row_counts.PSObject.Properties | ForEach-Object { $_.Name + '.json' }) + @($report.legacy_binary_tables | ForEach-Object { $_.name + '.bin' })
    $value = [ordered]@{
        validation_version=1
        report_sha256=(Get-FileHash -LiteralPath (Join-Path $Directory '_decode-report.json') -Algorithm SHA256).Hash.ToLowerInvariant()
        schema_sha256=(Get-FileHash -LiteralPath ([string]$report.source_dump) -Algorithm SHA256).Hash.ToLowerInvariant()
        master_types_sha256=(Assert-MasterTypesEvidence -Directory $Directory -JsonNames @($report.row_counts.PSObject.Properties | ForEach-Object { $_.Name }) -SchemaPath ([string]$report.source_dump))
        decoder_sha256=$DecoderSha256
        files=@(Get-ClientFileInventory -Directory $Directory -Names $names)
        validated_at=[DateTime]::UtcNow.ToString('o')
    }
    Write-ClientJsonAtomic -Path $inventoryPath -Value $value
}
