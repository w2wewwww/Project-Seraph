function Assert-SeraphClientTemplate {
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$Root)
    $templateRoot = [IO.Path]::GetFullPath($Root)
    $rootItem = Get-Item -LiteralPath $templateRoot -Force
    if (-not $rootItem.PSIsContainer -or ($rootItem.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Client template must be a normal directory' }
    $items = @(Get-ChildItem -LiteralPath $templateRoot -Force -Recurse)
    if (@($items | Where-Object { $_.PSIsContainer -or ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) }).Count) { throw 'Client template cannot contain directories or links' }
    $indexPath = Join-Path $templateRoot 'index.json'
    if (-not (Test-Path -LiteralPath $indexPath -PathType Leaf) -or (Get-Item -LiteralPath $indexPath).Length -gt 16384) { throw 'Client template index missing or oversized' }
    $index = Get-Content -LiteralPath $indexPath -Raw -Encoding UTF8 | ConvertFrom-Json
    $required = @('profile.json','launcher.dex','THIRD_PARTY_NOTICES.md','libseraph_bootstrap.so','libshadowhook.so','libshadowhook_nothing.so')
    $names = New-Object 'Collections.Generic.HashSet[string]'
    if ($index.schemaVersion -ne 1 -or $index.kind -ne 'seraph-client-template' -or $index.entries.Count -ne $required.Count) { throw 'Client template schema invalid' }
    foreach ($entry in $index.entries) {
        if ([string]$entry.path -cnotin $required -or -not $names.Add([string]$entry.path) -or
            [string]$entry.sha256 -cnotmatch '^[a-f0-9]{64}$' -or $entry.bytes -lt 1 -or $entry.bytes -gt 67108864) { throw 'Client template payload description invalid' }
        $path = Join-Path $templateRoot $entry.path
        if (-not (Test-Path -LiteralPath $path -PathType Leaf) -or (Get-Item -LiteralPath $path).Length -ne $entry.bytes -or
            (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant() -ne $entry.sha256) { throw 'Client template payload size or hash mismatch' }
    }
    if ($items.Count -ne 7 -or @($items | Where-Object { $_.Name -cne 'index.json' -and -not $names.Contains($_.Name) }).Count) { throw 'Client template contains unreferenced files' }
    return @{ root=$templateRoot; sha256=(Get-FileHash -LiteralPath $indexPath -Algorithm SHA256).Hash.ToLowerInvariant() }
}
