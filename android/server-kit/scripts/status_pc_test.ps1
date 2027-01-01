param([Parameter(Mandatory = $true)][string]$Instance)
$ErrorActionPreference = 'Stop'
$instanceRoot = (Resolve-Path -LiteralPath $Instance).Path.TrimEnd('\', '/')
if (Test-Path -LiteralPath (Join-Path $instanceRoot 'run\autostart-installation.json')) {
    & (Join-Path $PSScriptRoot 'manage_pc_test_autostart.ps1') -Instance $instanceRoot -Action Status
    exit 0
}
$marker = Get-Content -LiteralPath (Join-Path $instanceRoot 'instance.json') -Raw -Encoding UTF8 | ConvertFrom-Json
$state = Get-Content -LiteralPath (Join-Path $instanceRoot 'run\pc-processes.json') -Raw -Encoding UTF8 | ConvertFrom-Json
if ($marker.kind -ne 'seraph-android-test' -or $state.instanceId -ne $marker.instanceId) { throw 'Expected a matching independent PC test runtime' }
$results = @{}
foreach ($role in @('postgres', 'game', 'admin')) {
    $record = $state.processes.$role
    $port = @{ postgres = 15432; game = 18443; admin = 18767 }[$role]
    $live = Get-CimInstance Win32_Process -Filter "ProcessId = $($record.pid)" -ErrorAction SilentlyContinue
    $matching = $live -and $live.ExecutablePath.Equals($record.executable, [StringComparison]::OrdinalIgnoreCase) -and ([string]$live.CommandLine).Replace('/', '\').IndexOf($record.argument.Replace('/', '\'), [StringComparison]::OrdinalIgnoreCase) -ge 0
    $listeners = @(Get-NetTCPConnection -State Listen -LocalPort $port -ErrorAction SilentlyContinue)
    $owned = $matching -and $listeners.Count -gt 0 -and @($listeners | Where-Object { $_.OwningProcess -ne $record.pid -or $_.LocalAddress -ne '127.0.0.1' }).Count -eq 0
    $results[$role] = @{ pid = $record.pid; port = $port; running = [bool]$matching; listenerOwned = [bool]$owned }
}
@{ instance = $instanceRoot; instanceId = $marker.instanceId; processes = $results; phoneDeployment = $false } | ConvertTo-Json -Depth 5
