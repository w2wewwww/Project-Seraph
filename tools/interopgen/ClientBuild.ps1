# Shared validation for updater, generator and deployment. Compatible with PS 5.1.
# Windows PowerShell autoload can lose Get-FileHash in a nested .ps1 wrapper.
# Import its scripted export in the scope that dot-sources this helper.
$clientUtilityModule = Join-Path $PSHOME 'Modules/Microsoft.PowerShell.Utility/Microsoft.PowerShell.Utility.psd1'
Import-Module -Name $clientUtilityModule -Scope Local -ErrorAction Stop

function Get-GameAssemblyFileFingerprint {
    param([Parameter(Mandatory=$true)][string]$Path)
    $file = [IO.File]::OpenRead($Path)
    $sha = [Security.Cryptography.SHA256]::Create()
    try {
        $size = [BitConverter]::GetBytes([long]$file.Length)
        if (-not [BitConverter]::IsLittleEndian) { [Array]::Reverse($size) }
        [void]$sha.TransformBlock($size, 0, $size.Length, $size, 0)
        $prefix = New-Object byte[] ([int][Math]::Min(4MB, $file.Length))
        $offset = 0
        while ($offset -lt $prefix.Length) {
            $read = $file.Read($prefix, $offset, $prefix.Length - $offset)
            if ($read -eq 0) { throw 'GameAssembly ended during fingerprint calculation.' }
            $offset += $read
        }
        [void]$sha.TransformFinalBlock($prefix, 0, $prefix.Length)
        return [BitConverter]::ToString($sha.Hash).Replace('-', '').ToLowerInvariant()
    } finally { $sha.Dispose(); $file.Dispose() }
}

function Get-ClientDumpStatus {
    param(
        [Parameter(Mandatory=$true)][string]$GameDir,
        [string]$DumpRoot = '',
        [string]$ExpectedFingerprint = ''
    )
    $status = [ordered]@{ Compatible=$false; BuildId=''; Directory=''; Fingerprint=''; Reason=''; Latest=$null }
    try {
        if (-not $DumpRoot) { $DumpRoot = Join-Path $GameDir 'clientpatch\interop' }
        if (-not $ExpectedFingerprint) {
            $ExpectedFingerprint = Get-GameAssemblyFileFingerprint (Join-Path $GameDir 'GameAssembly.dll')
        }
        $latestPath = Join-Path $DumpRoot 'latest.json'
        if (-not (Test-Path -LiteralPath $latestPath -PathType Leaf)) { throw 'No runtime dump exists for the current client.' }
        $latest = Get-Content -LiteralPath $latestPath -Raw -Encoding UTF8 | ConvertFrom-Json
        $buildProperty = $latest.PSObject.Properties['build_id']
        $fingerprintProperty = $latest.PSObject.Properties['game_assembly_file_fingerprint']
        if ($null -eq $buildProperty -or [string]$buildProperty.Value -notmatch '^[0-9a-f]{16}$') { throw 'Invalid runtime dump build id.' }
        $status.BuildId = [string]$buildProperty.Value
        if ($null -eq $fingerprintProperty) { throw 'Runtime dump does not record its client fingerprint.' }
        $status.Fingerprint = [string]$fingerprintProperty.Value
        if (-not $status.Fingerprint.Equals($ExpectedFingerprint, [StringComparison]::OrdinalIgnoreCase)) {
            throw 'Runtime dump belongs to a different GameAssembly; capture the current client before generation or deployment.'
        }
        if ($latest.PSObject.Properties['game_assembly_file_sha256']) {
            $fullHash = (Get-FileHash -LiteralPath (Join-Path $GameDir 'GameAssembly.dll') -Algorithm SHA256).Hash
            if ([string]$latest.game_assembly_file_sha256 -ne $fullHash) { throw 'Runtime dump belongs to a different complete GameAssembly file.' }
        }
        $directory = [IO.Path]::GetFullPath((Join-Path $DumpRoot $status.BuildId))
        $rootPrefix = [IO.Path]::GetFullPath($DumpRoot).TrimEnd('\','/') + [IO.Path]::DirectorySeparatorChar
        if (-not $directory.StartsWith($rootPrefix, [StringComparison]::OrdinalIgnoreCase)) { throw 'Runtime dump escaped its root.' }
        foreach ($name in @('GameAssembly.dll', 'global-metadata.dat', 'DONE')) {
            $path = Join-Path $directory $name
            if (-not (Test-Path -LiteralPath $path -PathType Leaf) -or (Get-Item -LiteralPath $path).Length -eq 0) { throw "Incomplete runtime dump: $name" }
        }
        if ([IO.File]::ReadAllText((Join-Path $directory 'DONE')).Trim() -ne $status.BuildId) { throw 'Runtime dump DONE marker does not match its build id.' }
        $status.Directory = $directory
        $status.Latest = $latest
        $status.Compatible = $true
        $status.Reason = 'Runtime dump matches the current client.'
    } catch { $status.Reason = $_.Exception.Message }
    return [pscustomobject]$status
}

function Assert-CurrentClientDump {
    param([Parameter(Mandatory=$true)][string]$GameDir, [string]$DumpRoot = '')
    $status = Get-ClientDumpStatus -GameDir $GameDir -DumpRoot $DumpRoot
    if (-not $status.Compatible) { throw $status.Reason }
    return $status.Latest
}

function Assert-CurrentClientInterop {
    param(
        [Parameter(Mandatory=$true)][string]$GameDir,
        [Parameter(Mandatory=$true)][string]$InteropDirectory,
        [string]$DumpRoot = '',
        [string]$MarkerName = 'DONE',
        [switch]$RequireInventory
    )
    $latest = Assert-CurrentClientDump -GameDir $GameDir -DumpRoot $DumpRoot
    $markerPath = Join-Path $InteropDirectory $MarkerName
    if (-not (Test-Path -LiteralPath $markerPath -PathType Leaf)) { throw 'Interop provenance marker is missing.' }
    $marker = Get-Content -LiteralPath $markerPath -Raw -Encoding UTF8 | ConvertFrom-Json
    $buildProperty = $marker.PSObject.Properties['build_id']
    $fingerprintProperty = $marker.PSObject.Properties['game_assembly_file_fingerprint']
    if ($null -eq $buildProperty -or [string]$buildProperty.Value -ne [string]$latest.build_id) { throw 'Interop was generated for a different runtime dump.' }
    if ($null -eq $fingerprintProperty -or [string]$fingerprintProperty.Value -ne [string]$latest.game_assembly_file_fingerprint) { throw 'Interop provenance does not match the current client fingerprint.' }
    if ($marker.PSObject.Properties['game_assembly_file_sha256'] -and [string]$marker.game_assembly_file_sha256 -ne (Get-FileHash -LiteralPath (Join-Path $GameDir 'GameAssembly.dll') -Algorithm SHA256).Hash) { throw 'Interop belongs to a different complete GameAssembly file.' }
    foreach ($name in @('Assembly-CSharp.dll', 'UnityEngine.CoreModule.dll')) {
        $path = Join-Path $InteropDirectory $name
        if (-not (Test-Path -LiteralPath $path -PathType Leaf) -or (Get-Item -LiteralPath $path).Length -eq 0) { throw "Incomplete Interop: $name" }
    }
    if ($marker.PSObject.Properties['files']) {
        Assert-ClientFileInventory -Directory $InteropDirectory -Files @($marker.files) -Extensions @('.dll') | Out-Null
        if ($marker.PSObject.Properties['schema_sha256']) {
            $dumpRootPath = if ($DumpRoot) { $DumpRoot } else { Join-Path $GameDir 'clientpatch/interop' }
            $schema = Join-Path (Join-Path $dumpRootPath $latest.build_id) 'dump.cs'
            if (-not (Test-Path -LiteralPath $schema -PathType Leaf) -or (Get-FileHash -LiteralPath $schema -Algorithm SHA256).Hash -ne $marker.schema_sha256) { throw 'Interop schema changed after generation.' }
        }
    } elseif ($RequireInventory) { throw 'Interop file inventory is missing; verify and register the existing set before reuse.' }
    return $latest
}

function Set-TomlBooleanText {
    param(
        [Parameter(Mandatory=$true)][string]$Text,
        [Parameter(Mandatory=$true)][string]$Section,
        [Parameter(Mandatory=$true)][string]$Key,
        [Parameter(Mandatory=$true)][bool]$Value
    )
    $sectionPattern = '(?ms)^[ \t]*\[' + [regex]::Escape($Section) + '\][ \t]*(?:#[^\r\n]*)?\r?\n(?<body>.*?)(?=^[ \t]*\[|\z)'
    $sections = [regex]::Matches($Text, $sectionPattern)
    if ($sections.Count -ne 1) { throw "Expected exactly one TOML section [$Section]." }
    $body = $sections[0].Groups['body']
    $allKeysPattern = '(?m)^[ \t]*' + [regex]::Escape($Key) + '[ \t]*='
    if ([regex]::Matches($body.Value, $allKeysPattern).Count -ne 1) { throw "Expected exactly one TOML key $Section.$Key." }
    $keyPattern = '(?m)^([ \t]*' + [regex]::Escape($Key) + '[ \t]*=[ \t]*)(?:"(?:true|false)"|true|false)([ \t]*(?:#[^\r\n]*)?\r?)$'
    if ([regex]::Matches($body.Value, $keyPattern).Count -ne 1) { throw "Expected exactly one boolean $Section.$Key." }
    $replacement = '${1}' + $Value.ToString().ToLowerInvariant() + '${2}'
    $changed = [regex]::Replace($body.Value, $keyPattern, $replacement)
    return $Text.Substring(0, $body.Index) + $changed + $Text.Substring($body.Index + $body.Length)
}

function Get-TomlBooleanText {
    param(
        [Parameter(Mandatory=$true)][string]$Text,
        [Parameter(Mandatory=$true)][string]$Section,
        [Parameter(Mandatory=$true)][string]$Key
    )
    $pattern = '(?ms)^[ \t]*\[' + [regex]::Escape($Section) + '\][ \t]*(?:#[^\r\n]*)?\r?\n(?<body>.*?)(?=^[ \t]*\[|\z)'
    $sections = [regex]::Matches($Text, $pattern)
    if ($sections.Count -ne 1) { throw "Expected exactly one TOML section [$Section]." }
    $body = $sections[0].Groups['body'].Value
    $keyPrefix = '(?m)^[ \t]*' + [regex]::Escape($Key) + '[ \t]*='
    if ([regex]::Matches($body, $keyPrefix).Count -ne 1) { throw "Expected exactly one TOML key $Section.$Key." }
    $keys = [regex]::Matches($body, $keyPrefix + '[ \t]*(?:"(?<value>true|false)"|(?<value>true|false))[ \t]*(?:#[^\r\n]*)?\r?$')
    if ($keys.Count -ne 1) { throw "Expected a boolean $Section.$Key." }
    return $keys[0].Groups['value'].Value -eq 'true'
}

function Get-BepInExLoadingMode {
    param([Parameter(Mandatory=$true)][string]$GameDir)
    $path = Join-Path $GameDir 'clientpatch\clientpatch.toml'
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { return 'proxy' }
    $text = [IO.File]::ReadAllText($path)
    if ($text -notmatch '(?m)^[ \t]*\[bepinex\]') { return 'proxy' }
    if (Get-TomlBooleanText -Text $text -Section 'bepinex' -Key 'enable') { return 'clientpatch' }
    return 'proxy'
}

function Assert-ClientPlainPath {
    param([Parameter(Mandatory=$true)][string]$Path)
    $current = [IO.Path]::GetFullPath($Path)
    while ($current) {
        if ((Test-Path -LiteralPath $current) -and ((Get-Item -LiteralPath $current -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Linked update path: $current" }
        $current = [IO.Path]::GetDirectoryName($current)
    }
}

function Write-ClientJsonAtomic {
    param([Parameter(Mandatory=$true)][string]$Path, [Parameter(Mandatory=$true)]$Value)
    Assert-ClientPlainPath $Path
    [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName([IO.Path]::GetFullPath($Path))) | Out-Null
    $temporary = $Path + '.part-' + [Guid]::NewGuid().ToString('N')
    try {
        $bytes = [Text.UTF8Encoding]::new($false).GetBytes(($Value | ConvertTo-Json -Depth 12))
        $stream = [IO.File]::Open($temporary, 'CreateNew', 'Write', 'None')
        try { $stream.Write($bytes, 0, $bytes.Length); $stream.Flush($true) } finally { $stream.Dispose() }
        if ([IO.File]::Exists($Path)) { [IO.File]::Replace($temporary, $Path, [NullString]::Value) } else { [IO.File]::Move($temporary, $Path) }
    } finally { if ([IO.File]::Exists($temporary)) { [IO.File]::Delete($temporary) } }
}

function Get-ClientFileInventory {
    param([Parameter(Mandatory=$true)][string]$Directory, [string[]]$Extensions = @('.dll'), [string[]]$Names = @())
    Assert-ClientPlainPath $Directory
    $files = @(Get-ChildItem -LiteralPath $Directory -File -Force | Where-Object { if ($Names.Count) { $_.Name -in $Names } else { $_.Extension -in $Extensions } } | Sort-Object Name)
    if ($Names.Count -and (Compare-Object @($Names | Sort-Object) @($files.Name | Sort-Object))) { throw 'Inventory input files are incomplete.' }
    foreach ($file in $files) {
        Assert-ClientPlainPath $file.FullName
        [pscustomobject]@{ name=$file.Name; bytes=[long]$file.Length; sha256=(Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash.ToLowerInvariant() }
    }
}

function Assert-ClientFileInventory {
    param([Parameter(Mandatory=$true)][string]$Directory, [Parameter(Mandatory=$true)][object[]]$Files, [string[]]$Extensions = @(), [string[]]$RequiredNames = @())
    Assert-ClientPlainPath $Directory
    if ($Files.Count -eq 0) { throw 'Empty file inventory.' }
    $seen = @{}
    foreach ($row in $Files) {
        $name = [string]$row.name
        if (-not $name -or $name -in @('.', '..') -or [IO.Path]::GetFileName($name) -cne $name -or $name.Contains(':') -or $name.Contains('/') -or $name.Contains('\') -or $seen.ContainsKey($name) -or [string]$row.sha256 -notmatch '^[0-9a-fA-F]{64}$' -or [long]$row.bytes -le 0) { throw 'Invalid or duplicate file inventory entry.' }
        $seen[$name] = $true
        $path = Join-Path $Directory $name
        Assert-ClientPlainPath $path
        if (-not (Test-Path -LiteralPath $path -PathType Leaf) -or (Get-Item -LiteralPath $path).Length -ne [long]$row.bytes -or (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ne [string]$row.sha256) { throw "File inventory mismatch: $name" }
    }
    foreach ($name in $RequiredNames) { if (-not $seen.ContainsKey($name)) { throw "Inventory lacks required file: $name" } }
    if ($Extensions.Count) {
        $actual = @(Get-ChildItem -LiteralPath $Directory -File -Force | Where-Object { $_.Extension -in $Extensions } | ForEach-Object { $_.Name })
        if (Compare-Object @($seen.Keys | Sort-Object) @($actual | Sort-Object)) { throw 'Files differ from the complete inventory.' }
    }
}

function Save-ClientInteropInventory {
    param([Parameter(Mandatory=$true)][string]$GameDir, [Parameter(Mandatory=$true)][string]$InteropDirectory, [string]$MarkerName = 'DONE')
    $latest = Assert-CurrentClientInterop -GameDir $GameDir -InteropDirectory $InteropDirectory -MarkerName $MarkerName
    $markerPath = Join-Path $InteropDirectory $MarkerName
    $marker = Get-Content -LiteralPath $markerPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($marker.PSObject.Properties['files'] -and $marker.PSObject.Properties['game_assembly_file_sha256']) { return }
    # Upgrade previously verified products without recapturing or regenerating.
    if (-not $marker.PSObject.Properties['files']) {
        foreach ($file in Get-ChildItem -LiteralPath $InteropDirectory -Filter '*.dll' -File) {
            Assert-ClientPlainPath $file.FullName
            [Reflection.AssemblyName]::GetAssemblyName($file.FullName) | Out-Null
        }
    }
    $files = @(Get-ClientFileInventory -Directory $InteropDirectory)
    $schema = Join-Path $GameDir ('clientpatch/interop/' + $latest.build_id + '/dump.cs')
    if (-not (Test-Path -LiteralPath $schema -PathType Leaf)) { throw 'Cannot register Interop without its complete schema.' }
    $marker | Add-Member -NotePropertyName files -NotePropertyValue $files -Force
    $marker | Add-Member -NotePropertyName inventory_version -NotePropertyValue 1 -Force
    $marker | Add-Member -NotePropertyName game_assembly_file_sha256 -NotePropertyValue (Get-FileHash -LiteralPath (Join-Path $GameDir 'GameAssembly.dll') -Algorithm SHA256).Hash.ToLowerInvariant() -Force
    $marker | Add-Member -NotePropertyName schema_sha256 -NotePropertyValue (Get-FileHash -LiteralPath $schema -Algorithm SHA256).Hash.ToLowerInvariant() -Force
    Write-ClientJsonAtomic -Path $markerPath -Value $marker
}

function Get-ClientUnityVersion {
    param([Parameter(Mandatory=$true)][string]$GameDir)
    $product = (Get-Item -LiteralPath (Join-Path $GameDir 'UnityPlayer.dll')).VersionInfo.ProductVersion
    $match = [regex]::Match([string]$product, '^\d+\.\d+\.\d+[abfp]\d+')
    if (-not $match.Success) { throw "Cannot identify client Unity version: $product" }
    return $match.Value
}

function Get-ClientAssetInfo {
    param([Parameter(Mandatory=$true)][string]$GameDir)
    $settingsPath = Join-Path $GameDir 'HeavenBurnsRed_Data/StreamingAssets/aa/settings.json'
    Assert-ClientPlainPath $settingsPath
    $settings = Get-Content -LiteralPath $settingsPath -Raw -Encoding UTF8 | ConvertFrom-Json
    $locations = @($settings.m_CatalogLocations | Where-Object { @($_.m_Keys) -contains 'AddressablesMainContentCatalogRemoteHash' })
    if ($locations.Count -ne 1) { throw 'Expected one remote catalog location in client settings.' }
    $match = [regex]::Match([string]$locations[0].m_InternalId, '^https://assets/(?<version>\d+\.\d+\.\d+)/StandaloneWindows64/catalog_(?<id>[a-fA-F0-9]{40})\.hash$')
    if (-not $match.Success) { throw 'Client settings contain an unsupported remote catalog location.' }
    return [pscustomobject]@{
        AssetVersion=$match.Groups['version'].Value
        CatalogId=$match.Groups['id'].Value.ToLowerInvariant()
        SettingsPath=$settingsPath
        SettingsSha256=(Get-FileHash -LiteralPath $settingsPath -Algorithm SHA256).Hash.ToLowerInvariant()
    }
}

function Assert-BepInExRuntime {
    param([Parameter(Mandatory=$true)][string]$CoreDirectory, [string]$ManifestPath = '', [string]$UnityVersion = '')
    if (-not $ManifestPath) { $ManifestPath = Join-Path $CoreDirectory 'clientpatch-runtime.json' }
    Assert-ClientPlainPath $ManifestPath
    $manifest = Get-Content -LiteralPath $ManifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not [string]$manifest.source_commit -or -not [string]$manifest.tested_unity_version) { throw 'Runtime compatibility provenance is incomplete.' }
    if ($UnityVersion -and ($UnityVersion -split '\.')[0] -ne ([string]$manifest.tested_unity_version -split '\.')[0]) { throw 'This Unity major version needs a verified runtime payload before automatic deployment.' }
    Assert-ClientFileInventory -Directory $CoreDirectory -Files @($manifest.files) -RequiredNames @('Il2CppInterop.Runtime.dll','Il2CppInterop.Common.dll','TerraFX.Interop.Windows.dll')
    return $manifest
}
