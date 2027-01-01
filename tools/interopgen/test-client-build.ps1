# Regression checks for stale-dump rejection and capture configuration. PS 5.1.
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
. (Join-Path $PSScriptRoot 'ClientBuild.ps1')
$fixtureParent = [IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\','/')
$fixture = Join-Path $fixtureParent ('seraph-client-build-test-' + [Guid]::NewGuid().ToString('N'))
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
    [IO.Directory]::CreateDirectory($fixture) | Out-Null
    $assemblyPath = Join-Path $fixture 'GameAssembly.dll'
    [IO.File]::WriteAllBytes($assemblyPath, [byte[]](1,2,3,4,5))
    $fingerprint = Get-GameAssemblyFileFingerprint $assemblyPath
    # SHA256 of LE64(5) followed by the exact five input bytes.
    $sha = [Security.Cryptography.SHA256]::Create()
    try { $expected = [BitConverter]::ToString($sha.ComputeHash([byte[]](5,0,0,0,0,0,0,0,1,2,3,4,5))).Replace('-', '').ToLowerInvariant() } finally { $sha.Dispose() }
    Check ($fingerprint -eq $expected) 'file fingerprint uses clientpatch size + prefix format'
    $dumpRoot = Join-Path $fixture 'clientpatch/interop'
    $buildId = '0123456789abcdef'
    $buildDir = Join-Path $dumpRoot $buildId
    [IO.Directory]::CreateDirectory($buildDir) | Out-Null
    [IO.File]::WriteAllBytes((Join-Path $buildDir 'GameAssembly.dll'), [byte[]](10,11))
    [IO.File]::WriteAllBytes((Join-Path $buildDir 'global-metadata.dat'), [byte[]](12,13))
    [IO.File]::WriteAllText((Join-Path $buildDir 'DONE'), $buildId)
    $latestPath = Join-Path $dumpRoot 'latest.json'
    @{ build_id=$buildId; game_assembly_file_fingerprint=$fingerprint } | ConvertTo-Json | Set-Content -LiteralPath $latestPath -Encoding UTF8
    Check ((Get-ClientDumpStatus -GameDir $fixture).Compatible) 'complete matching dump is accepted'
    [IO.File]::WriteAllBytes($assemblyPath, [byte[]](1,2,3,4,6))
    Check (-not (Get-ClientDumpStatus -GameDir $fixture).Compatible) 'old DONE cannot complete capture for a changed client'
    Check-Throws { Assert-CurrentClientDump -GameDir $fixture } 'generator guard rejects a stale dump'
    [IO.File]::WriteAllBytes($assemblyPath, [byte[]](1,2,3,4,5))
    [IO.File]::Delete((Join-Path $buildDir 'DONE'))
    Check (-not (Get-ClientDumpStatus -GameDir $fixture).Compatible) 'unfinished dump is rejected'
    [IO.File]::WriteAllText((Join-Path $buildDir 'DONE'), 'ffffffffffffffff')
    Check (-not (Get-ClientDumpStatus -GameDir $fixture).Compatible) 'incorrect DONE build is rejected'
    [IO.File]::WriteAllText((Join-Path $buildDir 'DONE'), $buildId)
    @{ build_id='../escape'; game_assembly_file_fingerprint=$fingerprint } | ConvertTo-Json | Set-Content -LiteralPath $latestPath -Encoding UTF8
    Check (-not (Get-ClientDumpStatus -GameDir $fixture).Compatible) 'invalid build path is rejected'
    @{ build_id=$buildId; game_assembly_file_fingerprint=$fingerprint } | ConvertTo-Json | Set-Content -LiteralPath $latestPath -Encoding UTF8
    $interop = Join-Path $buildDir 'interop'
    [IO.Directory]::CreateDirectory($interop) | Out-Null
    foreach ($name in @('Assembly-CSharp.dll','UnityEngine.CoreModule.dll')) { [IO.File]::WriteAllBytes((Join-Path $interop $name), [byte[]](14,15)) }
    @{ build_id=$buildId } | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $interop 'DONE') -Encoding UTF8
    Check-Throws { Assert-CurrentClientInterop -GameDir $fixture -InteropDirectory $interop } 'Interop without a client fingerprint is rejected'
    @{ build_id=$buildId; game_assembly_file_fingerprint=$fingerprint } | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $interop 'DONE') -Encoding UTF8
    Check ((Assert-CurrentClientInterop -GameDir $fixture -InteropDirectory $interop).build_id -eq $buildId) 'Interop with matching provenance is accepted'
    Check-Throws { Assert-CurrentClientInterop -GameDir $fixture -InteropDirectory $interop -RequireInventory } 'strict reuse requires a full DLL inventory'
    $schema = Join-Path $buildDir 'dump.cs'
    [IO.File]::WriteAllText($schema, '// current schema')
    $tailBytes=New-Object byte[] (4MB+8)
    $tailBytes[$tailBytes.Length-1]=1
    [IO.File]::WriteAllBytes($assemblyPath,$tailBytes)
    $tailFingerprint=Get-GameAssemblyFileFingerprint $assemblyPath
    $tailHash=(Get-FileHash -LiteralPath $assemblyPath).Hash.ToLowerInvariant()
    $tailLatest=@{build_id=$buildId;game_assembly_file_fingerprint=$tailFingerprint;game_assembly_file_sha256=$tailHash}
    Write-ClientJsonAtomic -Path $latestPath -Value $tailLatest
    $tailInterop=@{build_id=$buildId;game_assembly_file_fingerprint=$tailFingerprint;game_assembly_file_sha256=$tailHash;files=@(Get-ClientFileInventory -Directory $interop);schema_sha256=(Get-FileHash -LiteralPath $schema).Hash.ToLowerInvariant()}
    Write-ClientJsonAtomic -Path (Join-Path $interop 'DONE') -Value $tailInterop
    Check ((Get-ClientDumpStatus -GameDir $fixture).Compatible) 'a dump pinned to the complete client file is accepted'
    Check ((Assert-CurrentClientInterop -GameDir $fixture -InteropDirectory $interop -RequireInventory).build_id -eq $buildId) 'Interop pinned to the complete client file is accepted'
    $tailBytes[$tailBytes.Length-1]=2
    [IO.File]::WriteAllBytes($assemblyPath,$tailBytes)
    Check ((Get-GameAssemblyFileFingerprint $assemblyPath) -eq $tailFingerprint) 'a tail-only patch can leave the native prefix fingerprint unchanged'
    $tailStatus=Get-ClientDumpStatus -GameDir $fixture
    Check (-not $tailStatus.Compatible -and $tailStatus.Reason.Contains('complete GameAssembly')) 'complete-file SHA rejects a patch beyond the first four MiB'
    $tailLatest.game_assembly_file_sha256=(Get-FileHash -LiteralPath $assemblyPath).Hash.ToLowerInvariant()
    Write-ClientJsonAtomic -Path $latestPath -Value $tailLatest
    Check-Throws { Assert-CurrentClientInterop -GameDir $fixture -InteropDirectory $interop -RequireInventory } 'old Interop cannot follow a tail-only patch even when a new dump is accepted'
    [IO.File]::WriteAllBytes($assemblyPath,[byte[]](1,2,3,4,5))
    Write-ClientJsonAtomic -Path $latestPath -Value @{build_id=$buildId;game_assembly_file_fingerprint=$fingerprint}
    $interopMarker = @{ build_id=$buildId; game_assembly_file_fingerprint=$fingerprint; files=@(Get-ClientFileInventory -Directory $interop); schema_sha256=(Get-FileHash -LiteralPath $schema).Hash.ToLowerInvariant() }
    Write-ClientJsonAtomic -Path (Join-Path $interop 'DONE') -Value $interopMarker
    Check ((Assert-CurrentClientInterop -GameDir $fixture -InteropDirectory $interop -RequireInventory).build_id -eq $buildId) 'strict reuse accepts a matching schema and full inventory'
    [IO.File]::WriteAllText($schema, '// modified schema')
    Check-Throws { Assert-CurrentClientInterop -GameDir $fixture -InteropDirectory $interop -RequireInventory } 'Interop cannot reuse a schema changed after generation'
    [IO.File]::WriteAllText($schema, '// current schema')
    foreach ($valueText in @('false','"false"')) {
        $text = "[other]`r`nenable = false`r`n[interopdump] # capture`r`nenable = $valueText # keep comment`r`nforce = false`r`nrestore_handles = false`r`n[next]`r`nenable = false`r`n"
        $changed = Set-TomlBooleanText -Text $text -Section 'interopdump' -Key 'enable' -Value $true
        Check ($changed -eq $text.Replace("enable = $valueText # keep comment",'enable = true # keep comment')) "capture enables $valueText and preserves other sections"
    }
    Check-Throws { Set-TomlBooleanText -Text "[interopdump]`nenable = false`nenable = 0`n" -Section 'interopdump' -Key 'enable' -Value $true } 'duplicate keys are rejected even if one value is invalid'
    Check-Throws { Set-TomlBooleanText -Text "[interopdump]`nenable = false`n[interopdump]`nenable = false`n" -Section 'interopdump' -Key 'enable' -Value $true } 'duplicate sections are rejected'
    Check-Throws { Set-TomlBooleanText -Text "[interopdump]`nforce = false`n" -Section 'interopdump' -Key 'enable' -Value $true } 'missing capture key is rejected'
    $configPath = Join-Path $fixture 'clientpatch\clientpatch.toml'
    [IO.File]::WriteAllText($configPath, "[bepinex]`nenable = false`n")
    Check ((Get-BepInExLoadingMode -GameDir $fixture) -eq 'proxy') 'disabled module preserves proxy plugin loading'
    [IO.File]::WriteAllText($configPath, "[bepinex]`nenable = true`n")
    Check ((Get-BepInExLoadingMode -GameDir $fixture) -eq 'clientpatch') 'enabled module uses the single native loading path'
    Check-Throws { Get-TomlBooleanText -Text "[bepinex]`nenable = true`nenable = false`n" -Section 'bepinex' -Key 'enable' } 'ambiguous loading configuration is rejected'
    Write-Output "Completed $checks regression checks on PowerShell $($PSVersionTable.PSVersion)."
} finally {
    $resolved = [IO.Path]::GetFullPath($fixture)
    if (-not $resolved.StartsWith($fixtureParent + [IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase) -or [IO.Path]::GetFileName($resolved) -notmatch '^seraph-client-build-test-[a-f0-9]{32}$') { throw 'Test cleanup escaped its dedicated fixture.' }
    if (Test-Path -LiteralPath $resolved) { Remove-Item -LiteralPath $resolved -Recurse -Force }
}
