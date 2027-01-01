param([Parameter(Mandatory = $true)][string]$Instance)
$ErrorActionPreference = 'Stop'
$instanceRoot = (Resolve-Path -LiteralPath $Instance).Path.TrimEnd('\', '/')
$marker = Get-Content -LiteralPath (Join-Path $instanceRoot 'instance.json') -Raw -Encoding UTF8 | ConvertFrom-Json
$recordPath = Join-Path $instanceRoot 'run\pc-processes.json'
$state = Get-Content -LiteralPath $recordPath -Raw -Encoding UTF8 | ConvertFrom-Json
if ($marker.kind -ne 'seraph-android-test' -or $state.kind -ne 'seraph-android-pc-test-runtime' -or $state.instanceId -ne $marker.instanceId -or $state.instanceRoot -ne $instanceRoot) { throw 'Runtime record does not belong to this test instance' }
foreach ($role in @('admin', 'game')) {
    $record = $state.processes.$role
    if (-not $record) { continue }
    $live = Get-CimInstance Win32_Process -Filter "ProcessId = $($record.pid)" -ErrorAction SilentlyContinue
    if (-not $live) { continue }
    if (-not $live.ExecutablePath.Equals($record.executable, [StringComparison]::OrdinalIgnoreCase) -or ([string]$live.CommandLine).Replace('/', '\').IndexOf($record.argument.Replace('/', '\'), [StringComparison]::OrdinalIgnoreCase) -lt 0 -or -not $record.executable.StartsWith($instanceRoot + '\bin\', [StringComparison]::OrdinalIgnoreCase)) { throw 'PID changed ownership; no unrelated process was stopped' }
    # Windows console workers have no shutdown endpoint. Stop only these verified
    # disposable-test processes, then use PostgreSQL fast/transaction-safe stop.
    Stop-Process -Id $record.pid -ErrorAction Stop
}
$pgRecord = $state.processes.postgres
if ($pgRecord) {
    $live = Get-CimInstance Win32_Process -Filter "ProcessId = $($pgRecord.pid)" -ErrorAction SilentlyContinue
    if ($live) {
        $dataRoot = Join-Path $instanceRoot 'pgdata'
        if (-not $live.ExecutablePath.Equals($pgRecord.executable, [StringComparison]::OrdinalIgnoreCase) -or ([string]$live.CommandLine).Replace('/', '\').IndexOf($dataRoot, [StringComparison]::OrdinalIgnoreCase) -lt 0) { throw 'PostgreSQL PID does not belong to this test cluster' }
        $pgCtl = Join-Path $state.postgresBin 'pg_ctl.exe'
        $arguments = '-D "' + $dataRoot + '" -m fast -w -t 30 stop'
        $process = Start-Process -FilePath $pgCtl -ArgumentList $arguments -WorkingDirectory $instanceRoot -WindowStyle Hidden -PassThru -RedirectStandardOutput (Join-Path $instanceRoot 'log\pg-stop.stdout.log') -RedirectStandardError (Join-Path $instanceRoot 'log\pg-stop.stderr.log')
        $process.WaitForExit()
        $process.Refresh()
        if ($process.ExitCode -ne 0) { throw 'Test PostgreSQL stop failed; inspect instance logs' }
    }
}
$state | Add-Member -NotePropertyName stoppedAt -NotePropertyValue ((Get-Date).ToUniversalTime().ToString('o')) -Force
[System.IO.File]::WriteAllText($recordPath, ($state | ConvertTo-Json -Depth 8), (New-Object System.Text.UTF8Encoding($false)))
Write-Output 'Only the recorded PC test instance was stopped.'
