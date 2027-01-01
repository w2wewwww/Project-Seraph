# Regression checks for incomplete coverage, changed schema and client provenance.
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
. (Join-Path $PSScriptRoot 'MasterDecode.ps1')
. (Join-Path $PSScriptRoot '..\interopgen\ClientBuild.ps1')
. (Join-Path $PSScriptRoot '..\..\scripts\MasterCdn.ps1')
$parent = [IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\','/')
$fixture = Join-Path $parent ('seraph-masterdecode-test-' + [Guid]::NewGuid().ToString('N'))
$checks = 0
function Check([bool]$Condition, [string]$Name) {
    if (-not $Condition) { throw "FAIL: $Name" }
    $script:checks++
    Write-Output "PASS: $Name"
}
function Check-Throws([scriptblock]$Action, [string]$Name) {
    $threw = $false
    try { & $Action | Out-Null } catch { $threw = $true }
    Check $threw $Name
}
try {
    $game = Join-Path $fixture 'game'
    $master = Join-Path $fixture 'master'
    $buildId = '0123456789abcdef'
    $dumpRoot = Join-Path $game 'clientpatch\interop'
    $dumpDir = Join-Path $dumpRoot $buildId
    New-Item -ItemType Directory -Path $master,$dumpDir -Force | Out-Null
    [IO.File]::WriteAllBytes((Join-Path $game 'GameAssembly.dll'), [byte[]](1,2,3))
    foreach ($name in @('GameAssembly.dll','global-metadata.dat')) { [IO.File]::WriteAllBytes((Join-Path $dumpDir $name), [byte[]](4,5,6)) }
    [IO.File]::WriteAllText((Join-Path $dumpDir 'DONE'), $buildId)
    $fingerprint = Get-GameAssemblyFileFingerprint (Join-Path $game 'GameAssembly.dll')
    @{build_id=$buildId; game_assembly_file_fingerprint=$fingerprint} | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $dumpRoot 'latest.json') -Encoding UTF8
    $dump = Join-Path $dumpDir 'dump.cs'
    [IO.File]::WriteAllText($dump, '// current schema fixture')
    [IO.File]::WriteAllText((Join-Path $master 'MasterOne.json'), '{"items":[{"id":1,"added_field":2}]}')
    [IO.File]::WriteAllText((Join-Path $master 'MasterEmpty.json'), '{"items":[]}')
    [IO.File]::WriteAllBytes((Join-Path $master 'MasterLegacy.bin'), [byte[]](7,8,9))
    $report = @{source_dump=$dump; unity_version='6000.0.65f1'; total_tables=3; json_tables=2; row_counts=@{MasterOne=1;MasterEmpty=0}; legacy_binary_tables=@(@{name='MasterLegacy'; rows=1; reason='legacy row schema unavailable'})}
    $reportPath = Join-Path $master '_decode-report.json'
    $report | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath $reportPath -Encoding UTF8
    Check ((Assert-MasterDecodeDirectory -Directory $master -ExpectedTables @('MasterOne','MasterEmpty','MasterLegacy') -ExpectedDump $dump).total_tables -eq 3) 'JSON and retained legacy binary cover the complete catalog'
    Check-Throws { Assert-MasterDecodeDirectory -Directory $master -ExpectedTables @('MasterOne','MasterEmpty','MasterMissing') } 'missing catalog table is rejected'
    Check-Throws { Assert-MasterDecodeDirectory -Directory $master -ExpectedDump (Join-Path $fixture 'old-dump.cs') } 'older schema source is rejected'
    Check-Throws { Assert-MasterDecodeDirectory -Directory $master -ExpectedUnityVersion '2022.3.0f1' } 'wrong Unity version is rejected'
    $duplicate = Join-Path $master 'MasterOne.bin'
    [IO.File]::WriteAllBytes($duplicate, [byte[]](1))
    Check-Throws { Assert-MasterDecodeDirectory -Directory $master } 'duplicate JSON and binary representation is rejected'
    [IO.File]::Delete($duplicate)
    $report.row_counts.MasterOne = 2
    $report | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath $reportPath -Encoding UTF8
    Check-Throws { Assert-MasterDecodeDirectory -Directory $master } 'incorrect decoded row count is rejected'
    $report.row_counts.MasterOne = 1
    $report | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath $reportPath -Encoding UTF8
    $marker = @{asset_version='6.13.0'; catalog_hash='fixture'; game_assembly_file_fingerprint=$fingerprint; interop_build=$buildId; master_count=3; json_count=2}
    $markerPath = Join-Path $master '_master-ready.json'
    $marker | ConvertTo-Json | Set-Content -LiteralPath $markerPath -Encoding UTF8
    Check ((Assert-CurrentClientMasterData -GameDir $game -Directory $master).interop_build -eq $buildId) 'master data tied to the current client is accepted'
    $marker.game_assembly_file_fingerprint = 'old-client'
    $marker | ConvertTo-Json | Set-Content -LiteralPath $markerPath -Encoding UTF8
    Check-Throws { Assert-CurrentClientMasterData -GameDir $game -Directory $master } 'master data for a different client is rejected'
    $marker.game_assembly_file_fingerprint=$fingerprint
    Write-ClientJsonAtomic -Path $markerPath -Value $marker
    $typesPath=Join-Path $master '.save-sync-master-types'
    $types=@{format='lilypad-master-types/1';sourceKind='dump-cs';sourceSha256=(Get-FileHash -LiteralPath $dump).Hash.ToLowerInvariant();
        files=@{'MasterOne.json'=(Get-FileHash -LiteralPath (Join-Path $master 'MasterOne.json')).Hash.ToLowerInvariant();'MasterEmpty.json'=(Get-FileHash -LiteralPath (Join-Path $master 'MasterEmpty.json')).Hash.ToLowerInvariant()};
        schema=@{classes=@{MasterOneList=@{gen='Object';fields=@(@('items','MasterOne[]'))}};enums=@()}}
    Write-ClientJsonAtomic -Path $typesPath -Value $types
    Check ((Assert-MasterDecodeDirectory -Directory $master).total_tables -eq 3) 'verified types bind every game JSON without entering payload coverage'
    $types.files.'MasterOne.json'='b'*64;Write-ClientJsonAtomic -Path $typesPath -Value $types
    Check-Throws { Assert-MasterDecodeDirectory -Directory $master } 'stale type evidence file binding is rejected'
    $types.files.'MasterOne.json'=(Get-FileHash -LiteralPath (Join-Path $master 'MasterOne.json')).Hash.ToLowerInvariant()
    $types.files.'MasterExtra.json'='b'*64;Write-ClientJsonAtomic -Path $typesPath -Value $types
    Check-Throws { Assert-MasterDecodeDirectory -Directory $master } 'extra type evidence table coverage is rejected'
    $types.files.Remove('MasterExtra.json');Write-ClientJsonAtomic -Path $typesPath -Value $types
    $decoderHash='a'*64
    Save-MasterDecodeInventory -Directory $master -DecoderSha256 $decoderHash
    $cacheParameters=@{ Directory=$master; GameDir=$game; AssetVersion='6.13.0'; CatalogHash='fixture'; ExpectedTables=@('MasterOne','MasterEmpty','MasterLegacy'); DecoderSha256=$decoderHash }
    Check (Test-MasterCacheMatch @cacheParameters) 'fully hashed Master cache is reusable without parsing all rows again'
    $wrongCatalog=$cacheParameters.Clone(); $wrongCatalog.CatalogHash='another-revision'
    Check (-not (Test-MasterCacheMatch @wrongCatalog)) 'same asset version with another catalog cannot reuse old tables'
    $wrongDecoder=$cacheParameters.Clone(); $wrongDecoder.DecoderSha256='b'*64
    Check (-not (Test-MasterCacheMatch @wrongDecoder)) 'a changed decoder requires a new decoded cache'
    $tablePath=Join-Path $master 'MasterOne.json'; $tableBytes=[IO.File]::ReadAllBytes($tablePath)
    [IO.File]::WriteAllText($tablePath,'{"items":[{"id":1,"added_field":3}]}')
    Check (-not (Test-MasterCacheMatch @cacheParameters)) 'same-size JSON changes invalidate cached row validation'
    [IO.File]::WriteAllBytes($tablePath,$tableBytes)
    $dumpBytes=[IO.File]::ReadAllBytes($dump)
    [IO.File]::WriteAllText($dump,'// changed schema content')
    Check (-not (Test-MasterCacheMatch @cacheParameters)) 'schema content changes invalidate decoded cache even at the same path'
    [IO.File]::WriteAllBytes($dump,$dumpBytes)
    $reportBytes=[IO.File]::ReadAllBytes($reportPath)
    $report.row_counts.MasterOne=2
    Write-ClientJsonAtomic -Path $reportPath -Value $report
    Check (-not (Test-MasterCacheMatch @cacheParameters)) 'changed decode reports cannot bypass cached row validation'
    [IO.File]::WriteAllBytes($reportPath,$reportBytes)
    Check (Test-MasterCacheMatch @cacheParameters) 'restoring unchanged bytes makes the original cache reusable'
    $typesBytes=[IO.File]::ReadAllBytes($typesPath)
    [IO.File]::WriteAllText($typesPath,([Text.Encoding]::UTF8.GetString($typesBytes)+"`n"),(New-Object Text.UTF8Encoding $false))
    Check (-not (Test-MasterCacheMatch @cacheParameters)) 'type evidence changes invalidate completed cache validation'
    [IO.File]::WriteAllBytes($typesPath,$typesBytes)
    Check (Test-MasterCacheMatch @cacheParameters) 'restoring exact type evidence restores completed cache validation'
    Write-Output "Completed $checks regression checks on PowerShell $($PSVersionTable.PSVersion)."
} finally {
    $resolved = [IO.Path]::GetFullPath($fixture)
    if (-not $resolved.StartsWith($parent + [IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase) -or [IO.Path]::GetFileName($resolved) -notmatch '^seraph-masterdecode-test-[a-f0-9]{32}$') { throw 'Test cleanup escaped its dedicated fixture.' }
    if (Test-Path -LiteralPath $resolved) { Remove-Item -LiteralPath $resolved -Recurse -Force }
}
