[CmdletBinding()]
param(
    [ValidateSet('Install','Start','Stop','Status','Remove','Run')][string]$Action='Status',
    [string]$Serial='',
    [string]$AdbPath='E:\seraph-build-cache\android-assessment\tools\platform-tools\adb.exe',
    [string]$PythonPath='',
    [ValidateRange(1024,65535)][int]$ForwardPort=28443,
    [ValidateRange(5,300)][int]$IntervalSeconds=30
)
$ErrorActionPreference='Stop'
$syncWorkspace=Split-Path -Parent $PSScriptRoot
$syncState=Join-Path $syncWorkspace 'state'
$syncConfiguration=Join-Path $syncState 'save-sync-worker.json'
$syncWorker=Join-Path $PSScriptRoot 'save-sync-worker.py'
$syncTaskName='Seraph Save Sync'
$syncTask=Get-ScheduledTask -TaskName $syncTaskName -ErrorAction SilentlyContinue
if($syncTask){
    $syncArguments=$syncTask.Actions.Arguments -join ' '
    if(-not $syncArguments.Contains($PSCommandPath)){throw 'Existing save-sync task belongs to another installation.'}
}
if(-not $PythonPath){$PythonPath=Join-Path $env:USERPROFILE '.cache/codex-runtimes/codex-primary-runtime/dependencies/python/python.exe'}
switch($Action){
    'Install' {
        foreach($syncRequired in @($AdbPath,$PythonPath,$syncWorker,(Join-Path $syncWorkspace 'lilypad/config.local.yaml'))){if(-not(Test-Path -LiteralPath $syncRequired -PathType Leaf)){throw ('Missing coordinator input: '+$syncRequired)}}
        if(-not $Serial){$syncDevices=@(& $AdbPath devices | ForEach-Object {if($_ -match '^([A-Za-z0-9._:-]+)\s+device$'){$Matches[1]}});if($syncDevices.Count-ne 1){throw 'Specify the connected phone serial.'};$Serial=$syncDevices[0]}
        if($Serial -notmatch '^[A-Za-z0-9._:-]+$'){throw 'Invalid phone serial.'}
        New-Item -ItemType Directory -Path $syncState -Force | Out-Null
        $syncValue=[ordered]@{schemaVersion=1;adb=[IO.Path]::GetFullPath($AdbPath);serial=$Serial;forwardPort=$ForwardPort;intervalSeconds=$IntervalSeconds;python=[IO.Path]::GetFullPath($PythonPath);pcConfiguration=(Join-Path $syncWorkspace 'lilypad/config.local.yaml');localUrl='http://127.0.0.1:8443';pcGameExecutable='HeavenBurnsRed.exe';phonePackage='com.heavenburnsred.seraph';statusFile=(Join-Path $syncState 'save-sync-worker-status.json')}
        [IO.File]::WriteAllText($syncConfiguration,($syncValue|ConvertTo-Json),[Text.UTF8Encoding]::new($false))
        $syncPowerShell=Join-Path $env:SystemRoot 'System32/WindowsPowerShell/v1.0/powershell.exe'
        $syncTaskArguments='-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "'+$PSCommandPath+'" -Action Run'
        $syncTaskAction=New-ScheduledTaskAction -Execute $syncPowerShell -Argument $syncTaskArguments -WorkingDirectory $syncWorkspace
        $syncIdentity=[Security.Principal.WindowsIdentity]::GetCurrent().Name
        $syncTrigger=New-ScheduledTaskTrigger -AtLogOn -User $syncIdentity
        $syncPrincipal=New-ScheduledTaskPrincipal -UserId $syncIdentity -LogonType Interactive -RunLevel Limited
        $syncSettings=New-ScheduledTaskSettingsSet -MultipleInstances IgnoreNew -ExecutionTimeLimit ([TimeSpan]::Zero) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
        Register-ScheduledTask -TaskName $syncTaskName -Action $syncTaskAction -Trigger $syncTrigger -Principal $syncPrincipal -Settings $syncSettings -Description 'Synchronize compatible paired Steam and phone saves while both games are stopped and the USB phone is connected.' -Force | Out-Null
        Start-ScheduledTask -TaskName $syncTaskName
        Write-Output 'USB save-sync coordinator installed and started.'
    }
    'Run' {if(-not(Test-Path -LiteralPath $syncConfiguration)){throw 'Coordinator is not installed.'};$syncValue=Get-Content -LiteralPath $syncConfiguration -Raw|ConvertFrom-Json;& $syncValue.python -B $syncWorker --config $syncConfiguration;exit $LASTEXITCODE}
    'Start' {if(-not $syncTask){throw 'Coordinator is not installed.'};Start-ScheduledTask -TaskName $syncTaskName}
    'Stop' {if($syncTask){Stop-ScheduledTask -TaskName $syncTaskName}}
    'Remove' {if($syncTask){Stop-ScheduledTask -TaskName $syncTaskName;Unregister-ScheduledTask -TaskName $syncTaskName -Confirm:$false};Write-Output 'Coordinator task removed; paired saves and recovery snapshots retained.'}
    'Status' {$syncStatus=Join-Path $syncState 'save-sync-worker-status.json';[ordered]@{installed=[bool]$syncTask;state=if($syncTask){$syncTask.State.ToString()}else{'NotInstalled'};result=if(Test-Path -LiteralPath $syncStatus){Get-Content -LiteralPath $syncStatus -Raw|ConvertFrom-Json}else{$null}}|ConvertTo-Json -Depth 5}
}
