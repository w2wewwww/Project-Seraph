# Reusable updater primitives. No work is performed when this file is dot-sourced.
# Compatible with Windows PowerShell 5.1 and PowerShell 7.
function ConvertTo-UpdateUtcDateTime {
    param([Parameter(Mandatory=$true)]$Value)
    if ($Value -is [DateTimeOffset]) { return $Value.UtcDateTime }
    if ($Value -is [DateTime]) { return $Value.ToUniversalTime() }
    return [DateTimeOffset]::Parse([string]$Value, [Globalization.CultureInfo]::InvariantCulture).UtcDateTime
}
function Assert-UpdateProjectPath {
    param([Parameter(Mandatory=$true)][string]$Root, [Parameter(Mandatory=$true)][string]$Path, [switch]$Tree)
    $resolved = [IO.Path]::GetFullPath($Path)
    $prefix = [IO.Path]::GetFullPath($Root).TrimEnd('\','/') + [IO.Path]::DirectorySeparatorChar
    if (-not $resolved.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) { throw "Update path is outside the project: $resolved" }
    Assert-ClientPlainPath $resolved
    if ($Tree -and (Test-Path -LiteralPath $resolved -PathType Container)) {
        foreach ($item in Get-ChildItem -LiteralPath $resolved -Force) {
            Assert-ClientPlainPath $item.FullName
            if ($item.PSIsContainer) { Assert-UpdateProjectPath -Root $Root -Path $item.FullName -Tree | Out-Null }
        }
    }
    return $resolved
}

function Write-UpdateBytesAtomic {
    param([Parameter(Mandatory=$true)][string]$Path, [Parameter(Mandatory=$true)][byte[]]$Bytes)
    Assert-ClientPlainPath $Path
    $temporary = $Path + '.part-' + [Guid]::NewGuid().ToString('N')
    try {
        [IO.File]::WriteAllBytes($temporary, $Bytes)
        if ([IO.File]::Exists($Path)) { [IO.File]::Replace($temporary, $Path, [NullString]::Value) } else { [IO.File]::Move($temporary, $Path) }
    } finally { if ([IO.File]::Exists($temporary)) { [IO.File]::Delete($temporary) } }
}

function Get-UpdateBytesHash {
    param([Parameter(Mandatory=$true)][byte[]]$Bytes)
    $sha = [Security.Cryptography.SHA256]::Create()
    try { return [BitConverter]::ToString($sha.ComputeHash($Bytes)).Replace('-', '').ToLowerInvariant() } finally { $sha.Dispose() }
}

function Open-UpdateLock {
    param([Parameter(Mandatory=$true)][string]$Path)
    Assert-ClientPlainPath $Path
    [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName([IO.Path]::GetFullPath($Path))) | Out-Null
    try { return [IO.File]::Open($Path, 'OpenOrCreate', 'ReadWrite', 'None') } catch [IO.IOException] { throw 'Another update operation is active; this run made no changes.' }
}

function Get-UpdateBusyProcesses {
    param([Parameter(Mandatory=$true)][string]$GameDir)
    $prefix = [IO.Path]::GetFullPath($GameDir).TrimEnd('\','/') + '\'
    @(Get-Process HeavenBurnsRed,manager -ErrorAction SilentlyContinue | Where-Object {
        $_.ProcessName -eq 'HeavenBurnsRed' -or ([string]$_.Path).StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)
    })
}

function Assert-UpdateGameIdle {
    param([Parameter(Mandatory=$true)][string]$GameDir)
    $busy = @(Get-UpdateBusyProcesses -GameDir $GameDir)
    if ($busy.Count) { throw ('Please exit the game or its manager normally before updating: ' + (($busy | ForEach-Object { $_.ProcessName + '(' + $_.Id + ')' }) -join ', ')) }
    $managerLock = Join-Path $GameDir 'clientpatch/.manager-operation.lock'
    if (Test-Path -LiteralPath $managerLock) {
        $probe = Open-UpdateLock $managerLock
        $probe.Dispose()
    }
}

function Get-UpdateProcessIdentity {
    param([Parameter(Mandatory=$true)]$Process, [Parameter(Mandatory=$true)][string]$Executable)
    $owner = Get-Process -Id $PID
    return [pscustomobject]@{
        pid=[int]$Process.Id
        started_utc=$Process.StartTime.ToUniversalTime().ToString('o')
        executable=[IO.Path]::GetFullPath($Executable)
        owner_pid=$PID
        owner_started_utc=$owner.StartTime.ToUniversalTime().ToString('o')
    }
}

function Get-UpdateProcessExecutable {
    param([Parameter(Mandatory=$true)]$Process)
    try { if ([string]$Process.Path) { return [IO.Path]::GetFullPath([string]$Process.Path) } } catch { }
    # Unity's protection can block module enumeration while permitting a
    # limited-information query. This still reads the process's actual image.
    if (-not ('Seraph.Updater.ProcessImage' -as [type])) {
        Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Text;
namespace Seraph.Updater {
    public static class ProcessImage {
        [DllImport("kernel32.dll", SetLastError=true)]
        private static extern IntPtr OpenProcess(uint access, bool inherit, uint pid);
        [DllImport("kernel32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
        private static extern bool QueryFullProcessImageName(IntPtr handle, uint flags, StringBuilder path, ref uint size);
        [DllImport("kernel32.dll")]
        private static extern bool CloseHandle(IntPtr handle);
        public static string GetPath(int pid) {
            IntPtr handle = OpenProcess(0x1000, false, checked((uint)pid));
            if (handle == IntPtr.Zero) throw new Win32Exception(Marshal.GetLastWin32Error());
            try {
                StringBuilder path = new StringBuilder(32768);
                uint size = (uint)path.Capacity;
                if (!QueryFullProcessImageName(handle, 0, path, ref size))
                    throw new Win32Exception(Marshal.GetLastWin32Error());
                return path.ToString();
            } finally { CloseHandle(handle); }
        }
    }
}
'@
    }
    return [IO.Path]::GetFullPath([Seraph.Updater.ProcessImage]::GetPath([int]$Process.Id))
}

function Stop-OwnedUpdateProcess {
    param([Parameter(Mandatory=$true)]$Identity, [Parameter(Mandatory=$true)][string]$ExpectedExecutable)
    if ([string]$Identity.executable -ne [IO.Path]::GetFullPath($ExpectedExecutable) -or [int]$Identity.pid -le 0) { throw 'Invalid updater-owned process record.' }
    if ($Identity.PSObject.Properties['owner_pid'] -and [int]$Identity.owner_pid -ne $PID) {
        $owner = Get-Process -Id ([int]$Identity.owner_pid) -ErrorAction SilentlyContinue
        if ($owner -and $owner.StartTime.ToUniversalTime().Ticks -eq (ConvertTo-UpdateUtcDateTime $Identity.owner_started_utc).Ticks) { throw 'The recorded test is still owned by an active updater; wait for it to finish.' }
    }
    $process = Get-Process -Id ([int]$Identity.pid) -ErrorAction SilentlyContinue
    if (-not $process) { return }
    try {
        # A reused PID is never ownership evidence. Require both start time and
        # the OS-reported executable; never fall back to a process name.
        if ($process.StartTime.ToUniversalTime().Ticks -ne (ConvertTo-UpdateUtcDateTime $Identity.started_utc).Ticks) { return }
        if ($process.Id -eq $PID) { throw 'The updater cannot terminate itself.' }
        $actualExecutable = Get-UpdateProcessExecutable -Process $process
        if (-not $actualExecutable.Equals([IO.Path]::GetFullPath($ExpectedExecutable), [StringComparison]::OrdinalIgnoreCase)) { throw 'Cannot confirm ownership of the recorded test process; leave it running.' }
        [void]$process.CloseMainWindow()
        if (-not $process.WaitForExit(5000)) { $process.Kill(); [void]$process.WaitForExit(10000) }
        if (-not $process.HasExited) { throw 'The owned test process did not exit.' }
    } finally { $process.Dispose() }
}

function Complete-UpdateStartupReport {
    param(
        [Parameter(Mandatory=$true)][System.Collections.IDictionary]$State,
        [Parameter(Mandatory=$true)][string]$ResultFile,
        [Parameter(Mandatory=$true)][IDisposable]$Lock,
        [Parameter(Mandatory=$true)][scriptblock]$Cleanup
    )
    try {
        try { & $Cleanup | Out-Null } catch {
            $State['success'] = $false
            $State['cleanup_error'] = $_.Exception.Message
            if (-not $State.Contains('error')) { $State['error'] = 'The startup test could not clean up its owned process: ' + $_.Exception.Message }
        }
        $State['completed_at'] = [DateTime]::UtcNow.ToString('o')
        Write-ClientJsonAtomic -Path $ResultFile -Value $State
    } finally { $Lock.Dispose() }
}

function Get-UpdateStartupRedirectEvidence {
    param(
        [AllowEmptyString()][string]$Text,
        [Parameter(Mandatory=$true)][int]$ProcessId,
        [Parameter(Mandatory=$true)][Uri]$ApiUri,
        [Parameter(Mandatory=$true)][Uri]$PlatformUri
    )
    $evidence = [pscustomobject]@{ IsOwned=$false; Live=$false; PlatformLive=$false; Failure='' }
    $evidence.IsOwned = $Text -match ('\bpid=' + $ProcessId + '\)')
    if (-not $evidence.IsOwned) { return $evidence }
    $failure = [regex]::Match($Text, '(?m)^.*STATUS redirect FAIL[^\r\n]*')
    if ($failure.Success) { $evidence.Failure=$failure.Value; return $evidence }
    $evidence.Live = $Text.Contains('STATUS redirect LIVE') -and $Text.Contains('BaseUri set to ' + $ApiUri.AbsoluteUri.TrimEnd('/') + '/')
    $evidence.PlatformLive = $Text.Contains('REDIR PAYMENT_Initialize platform host verified: ' + $PlatformUri.GetLeftPart([UriPartial]::Authority))
    return $evidence
}

function Restore-UpdateCaptureConfig {
    param([Parameter(Mandatory=$true)][string]$Root, [Parameter(Mandatory=$true)][string]$GameDir, [Parameter(Mandatory=$true)]$Record)
    $expectedPath = [IO.Path]::GetFullPath((Join-Path $GameDir 'clientpatch/clientpatch.toml'))
    if ([string]$Record.path -ne $expectedPath) { throw 'Capture recovery targets a different client configuration.' }
    Assert-ClientPlainPath $expectedPath
    $backup = Assert-UpdateProjectPath -Root $Root -Path ([string]$Record.backup)
    if (-not (Test-Path -LiteralPath $backup -PathType Leaf) -or (Get-FileHash -LiteralPath $backup -Algorithm SHA256).Hash -ne [string]$Record.original_sha256) { throw 'Capture configuration backup is missing or changed.' }
    $current = if (Test-Path -LiteralPath $expectedPath -PathType Leaf) { (Get-FileHash -LiteralPath $expectedPath -Algorithm SHA256).Hash } else { '' }
    if ($current -eq [string]$Record.original_sha256) { return }
    if ($current -ne [string]$Record.temporary_sha256) { throw 'The client configuration was edited after interruption; automatic recovery will not overwrite those edits.' }
    Write-UpdateBytesAtomic -Path $expectedPath -Bytes ([IO.File]::ReadAllBytes($backup))
}

function Get-UpdatePlan {
    param([bool]$DumpCurrent, [bool]$GeneratedCurrent, [bool]$DeployedCurrent, [switch]$Force, [switch]$SkipMasterData)
    $capture = -not $DumpCurrent
    $generate = $capture -or $Force -or -not $GeneratedCurrent
    return [pscustomobject]@{
        Capture=$capture
        Generate=$generate
        Deploy=($generate -or -not $DeployedCurrent)
        MasterData=(-not $SkipMasterData)
        UpdateType=$(if ($capture -or $generate) { 'major' } elseif (-not $DeployedCurrent) { 'repair' } else { 'resources' })
    }
}

function Get-UpdateDeploymentStatus {
    param([Parameter(Mandatory=$true)][string]$GameDir, [Parameter(Mandatory=$true)][string]$BepInExSource, [switch]$RequireInventory)
    $status = [ordered]@{ Compatible=$false; Reason=''; BuildId=''; InventoryMissing=$false }
    try {
        $directory = Join-Path $GameDir 'BepInEx/interop'
        $latest = Assert-CurrentClientInterop -GameDir $GameDir -InteropDirectory $directory -MarkerName 'clientpatch-interop.json' -RequireInventory:$RequireInventory
        $status.BuildId = $latest.build_id
        $marker = Get-Content -LiteralPath (Join-Path $directory 'clientpatch-interop.json') -Raw -Encoding UTF8 | ConvertFrom-Json
        $status.InventoryMissing = -not [bool]$marker.PSObject.Properties['files']
        $unity = Get-ClientUnityVersion -GameDir $GameDir
        $sourceCore = Join-Path $BepInExSource 'BepInEx/core'
        $manifestPath = Join-Path $sourceCore 'clientpatch-runtime.json'
        Assert-BepInExRuntime -CoreDirectory $sourceCore -UnityVersion $unity | Out-Null
        Assert-BepInExRuntime -CoreDirectory (Join-Path $GameDir 'BepInEx/core') -ManifestPath $manifestPath -UnityVersion $unity | Out-Null
        $loadingMode = Get-BepInExLoadingMode -GameDir $GameDir
        $entry = if ($loadingMode -eq 'proxy') { 'winhttp.dll' } else { 'doorstop.dll' }
        $pairs = @(@($entry, 'winhttp.dll'), @('doorstop_config.ini','doorstop_config.ini'))
        foreach ($file in Get-ChildItem -LiteralPath $sourceCore -Filter '*.dll' -File) { $relative='BepInEx/core/' + $file.Name; $pairs += ,@($relative,$relative) }
        $dotnetSource = Join-Path $BepInExSource 'dotnet'
        foreach ($file in Get-ChildItem -LiteralPath $dotnetSource -Recurse -File) {
            Assert-ClientPlainPath $file.FullName
            $relative = 'dotnet/' + $file.FullName.Substring($dotnetSource.TrimEnd('\','/').Length + 1)
            $pairs += ,@($relative, $relative)
        }
        foreach ($pair in $pairs) {
            $target = Join-Path $GameDir $pair[0]; $source = Join-Path $BepInExSource $pair[1]
            Assert-ClientPlainPath $target
            if (-not (Test-Path -LiteralPath $target -PathType Leaf) -or (Get-FileHash -LiteralPath $target -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath $source -Algorithm SHA256).Hash) { throw "Deployment payload mismatch: $($pair[0])" }
        }
        $helperSource = Split-Path -Parent (Split-Path -Parent $BepInExSource)
        foreach ($name in @('ClientBuild.ps1','interopgen.ps1')) {
            $target=Join-Path $GameDir ('clientpatch/' + $name); $source=Join-Path $helperSource $name
            Assert-ClientPlainPath $target
            if (-not (Test-Path -LiteralPath $target -PathType Leaf) -or (Get-FileHash -LiteralPath $target -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath $source -Algorithm SHA256).Hash) { throw "Deployment helper needs updating: $name" }
        }
        $status.Compatible = $true
        $status.Reason = 'Current Interop and runtime payload are deployed.'
    } catch { $status.Reason = $_.Exception.Message }
    return [pscustomobject]$status
}

function Assert-UpdatePrivateConfig {
    param([Parameter(Mandatory=$true)][string]$GameDir)
    $path = Join-Path $GameDir 'clientpatch/clientpatch.toml'
    $text = [IO.File]::ReadAllText($path)
    if (-not (Get-TomlBooleanText -Text $text -Section 'lilypad' -Key 'enable') -or -not (Get-TomlBooleanText -Text $text -Section 'isolation' -Key 'enable')) { throw 'The updater requires the isolated local-client profile.' }
    $section = [regex]::Match($text, '(?ms)^[ \t]*\[lilypad\][ \t]*\r?\n(?<body>.*?)(?=^[ \t]*\[|\z)').Groups['body'].Value
    foreach ($key in @('api_base','platform_base')) {
        $endpoint = [regex]::Match($section, '(?m)^[ \t]*' + $key + '[ \t]*=[ \t]*"(?<uri>[^"]+)"')
        $uri = $null
        if (-not $endpoint.Success -or -not [Uri]::TryCreate($endpoint.Groups['uri'].Value, [UriKind]::Absolute, [ref]$uri) -or -not $uri.IsLoopback -or $uri.Scheme -ne 'http' -or $uri.Port -ne 8443) { throw ('The updater requires local ' + $key + ' on port 8443.') }
    }
    if (-not (Test-Path -LiteralPath (Join-Path $GameDir 'version.dll') -PathType Leaf)) { throw 'The private client loader is missing.' }
}
