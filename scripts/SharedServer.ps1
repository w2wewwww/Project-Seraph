# Shared backend identity and platform bundle validation. Runtime data is excluded.
function Resolve-SeraphSharedServerSource {
    param([string]$RequestedSource = '')
    $workspace = Split-Path -Parent $PSScriptRoot
    $canonical = [IO.Path]::GetFullPath((Join-Path $workspace 'upstream/lilypad-lilypad-v0.2.0'))
    if ($RequestedSource) {
        $requested = (Resolve-Path -LiteralPath $RequestedSource -ErrorAction Stop).Path
        if (-not $requested.Equals($canonical, [StringComparison]::OrdinalIgnoreCase)) {
            throw 'Both platforms must build the canonical shared backend; historical source copies are not accepted.'
        }
    }
    foreach ($required in @('go.mod', 'go.sum', 'cmd/lilypad/main.go', 'internal/httpapi/rpc.go')) {
        if (-not (Test-Path -LiteralPath (Join-Path $canonical $required) -PathType Leaf)) {
            throw ('Shared backend source is incomplete: ' + $required)
        }
    }
    return $canonical
}

function Get-SeraphSourceIdentity {
    param(
        [Parameter(Mandatory)][string]$Root,
        [ValidateSet('lilypad', 'server-kit', 'manager', 'resource-bridge')][string]$Module = 'lilypad'
    )
    $resolved = (Resolve-Path -LiteralPath $Root -ErrorAction Stop).Path.TrimEnd('\', '/')
    switch ($Module) {
        'lilypad' { $directories = @('cmd', 'internal', 'testdata', 'docs', 'deploy', '.github') }
        'server-kit' { $directories = @('cmd', 'internal', 'web', 'config', 'scripts', 'termux', 'docs', 'tools', 'licenses') }
        'manager' { $directories = @('src', 'native', 'ksu-host') }
        'resource-bridge' { $directories = @('cmd', 'internal', 'native', 'src', 'docs') }
    }
    $extensions = @('.go', '.sql', '.html', '.json', '.js', '.css', '.py', '.ps1', '.sh', '.in', '.md', '.yaml', '.yml', '.java', '.c', '.h', '.cpp', '.hpp', '.xml', '.prop')
    if ($Module -eq 'server-kit') { $extensions += '.txt' }
    $rootNames = @('go.mod', 'go.sum', 'README.md', 'LICENSE', 'AGENTS.md', 'build.py', 'check_source.py', 'build.ps1', 'verify-build.ps1', 'ClientTemplate.ps1', 'config.example.yaml', 'AndroidManifest.xml', '.gitignore', '.gitattributes', '.dockerignore', 'Makefile')
    $files = New-Object 'System.Collections.Generic.Dictionary[string,string]' ([StringComparer]::Ordinal)
    $candidates = @()
    foreach ($name in $rootNames) {
        $path = Join-Path $resolved $name
        if (Test-Path -LiteralPath $path -PathType Leaf) { $candidates += Get-Item -LiteralPath $path }
    }
    foreach ($directory in $directories) {
        $path = Join-Path $resolved $directory
        if (-not (Test-Path -LiteralPath $path -PathType Container)) { continue }
        if ((Get-Item -LiteralPath $path).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Source directories cannot be filesystem links.' }
        $candidates += Get-ChildItem -LiteralPath $path -Recurse -File | Where-Object {
            $_.Extension -in $extensions -and $_.Name -notmatch '\.(bak|corrupted|orig|bk)(-|\.|$)' -and
            $_.FullName.Substring($resolved.Length + 1) -notmatch '(^|[\\/])(_external|dist|build|bin|node_modules|__pycache__|private|captures|logs|\.git)([\\/]|$)'
        }
    }
    foreach ($file in $candidates) {
        if ($file.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Source files cannot be filesystem links.' }
        $relative = $file.FullName.Substring($resolved.Length + 1).Replace('\', '/')
        $files[$relative] = (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    }
    if ($files.Count -eq 0) { throw 'No source inputs were found.' }
    $paths = [string[]]@($files.Keys)
    [Array]::Sort($paths, [StringComparer]::Ordinal)
    $lines = foreach ($path in $paths) { $path + ':' + $files[$path] }
    $bytes = [Text.Encoding]::UTF8.GetBytes(($lines -join "`n") + "`n")
    $sha = [Security.Cryptography.SHA256]::Create()
    try { $fingerprint = ([BitConverter]::ToString($sha.ComputeHash($bytes))).Replace('-', '').ToLowerInvariant() }
    finally { $sha.Dispose() }
    $goVersion = ''
    $goMod = Join-Path $resolved 'go.mod'
    if (Test-Path -LiteralPath $goMod) {
        $versionMatch = [regex]::Match([IO.File]::ReadAllText($goMod), '(?m)^go\s+(\d+\.\d+\.\d+)\s*$')
        if (-not $versionMatch.Success) { throw 'Module must declare its exact Go toolchain version.' }
        $goVersion = $versionMatch.Groups[1].Value
    }
    return [pscustomobject][ordered]@{
        module = $Module; algorithm = 'sha256-path-content-v1'; fingerprint = $fingerprint
        fileCount = $files.Count; goVersion = $goVersion
    }
}

function Assert-SeraphServerBundle {
    param(
        [Parameter(Mandatory)][string]$Bundle,
        [ValidateSet('android-arm64', 'windows-amd64')][string]$Target,
        [string]$SharedSource = ''
    )
    $source = Resolve-SeraphSharedServerSource $SharedSource
    $directory = (Resolve-Path -LiteralPath $Bundle -ErrorAction Stop).Path
    $manifestPath = Join-Path $directory 'manifest.json'
    if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) { throw 'Server bundle manifest is missing.' }
    $manifest = Get-Content -LiteralPath $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($manifest.schemaVersion -ne 2 -or $manifest.kind -ne 'seraph-android-server-kit' -or $manifest.target -ne $Target) {
        throw 'Server bundle is not a unified build for the requested platform.'
    }
    $identity = Get-SeraphSourceIdentity -Root $source
    if ($manifest.sharedBackend.algorithm -ne $identity.algorithm -or $manifest.sharedBackend.fingerprint -ne $identity.fingerprint -or
        $manifest.sharedBackend.goVersion -ne $identity.goVersion -or $manifest.sourceFingerprints.lilypad -ne $identity.fingerprint) {
        throw 'Server bundle does not match the current shared backend; rebuild both platforms first.'
    }
    $workspace = Split-Path -Parent $PSScriptRoot
    $adapter = Get-SeraphSourceIdentity -Root (Join-Path $workspace 'android/server-kit') -Module 'server-kit'
    if ($manifest.sourceFingerprints.admin -ne $adapter.fingerprint) { throw 'Server bundle has an outdated platform adapter; rebuild before packaging or deployment.' }
    $suffix = ''; if ($Target -eq 'windows-amd64') { $suffix = '.exe' }
    foreach ($role in @('lilypad', 'seraph-admin', 'seraph-supervisor', 'seraph-master')) {
        $name = $role + '-' + $Target + $suffix
        $metadata = $manifest.artifacts.PSObject.Properties[$name]
        $path = Join-Path $directory ('bin/' + $name)
        if (-not $metadata -or -not (Test-Path -LiteralPath $path -PathType Leaf)) { throw ('Server bundle artifact is missing: ' + $name) }
        if ((Get-Item -LiteralPath $path).Attributes -band [IO.FileAttributes]::ReparsePoint -or
            $metadata.Value.sha256 -notmatch '^[a-f0-9]{64}$' -or
            (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant() -ne $metadata.Value.sha256) {
            throw ('Server bundle artifact hash mismatch: ' + $name)
        }
    }
    return $manifest
}

function Write-SeraphJsonAtomic {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)]$Value)
    $full = [IO.Path]::GetFullPath($Path)
    New-Item -ItemType Directory -Path (Split-Path -Parent $full) -Force | Out-Null
    $temporary = $full + '.' + [Guid]::NewGuid().ToString('N') + '.tmp'
    try {
        [IO.File]::WriteAllText($temporary, ($Value | ConvertTo-Json -Depth 12) + "`n", (New-Object Text.UTF8Encoding($false)))
        if (Test-Path -LiteralPath $full) { [IO.File]::Replace($temporary, $full, [System.Management.Automation.Language.NullString]::Value) }
        else { [IO.File]::Move($temporary, $full) }
    } finally { if (Test-Path -LiteralPath $temporary) { Remove-Item -LiteralPath $temporary -Force } }
}
