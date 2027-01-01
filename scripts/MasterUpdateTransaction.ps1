# Directory promotion with persistent rollback. Service callbacks permit isolated tests.
function Get-MasterDirectoryIdentity {
    param([Parameter(Mandatory=$true)][string]$Directory)
    $rows = @(Get-ClientFileInventory -Directory $Directory -Extensions @('.json','.bin') | Where-Object { $_.name -cmatch '^Master[A-Za-z0-9_]+\.(json|bin)$' })
    if (-not $rows.Count) { throw 'Cannot identify an empty Master directory.' }
    $text = ($rows | ForEach-Object { $_.name + ':' + $_.bytes + ':' + $_.sha256 }) -join "`n"
    return Get-UpdateBytesHash -Bytes ([Text.Encoding]::UTF8.GetBytes($text))
}

function Get-MasterPromotionJournal {
    param([string]$Root, [string]$MasterDirectory, [string]$IncomingDirectory, [string]$BackupRoot, [string]$JournalPath)
    Assert-UpdateProjectPath -Root $Root -Path $JournalPath | Out-Null
    if (-not (Test-Path -LiteralPath $JournalPath -PathType Leaf)) { return $null }
    $record = Get-Content -LiteralPath $JournalPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ([string]$record.master_directory -ne [IO.Path]::GetFullPath($MasterDirectory) -or [string]$record.incoming_directory -ne [IO.Path]::GetFullPath($IncomingDirectory)) { throw 'Master rollback journal targets different directories.' }
    $backup = Assert-UpdateProjectPath -Root $Root -Path ([string]$record.backup_directory) -Tree
    $prefix = [IO.Path]::GetFullPath($BackupRoot).TrimEnd('\','/') + [IO.Path]::DirectorySeparatorChar
    if (-not $backup.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase) -or [IO.Path]::GetFileName($backup) -notmatch '^master-[a-zA-Z0-9-]+$' -or [string]$record.before_identity -notmatch '^[a-f0-9]{64}$') { throw 'Invalid Master rollback backup location or identity.' }
    Assert-UpdateProjectPath -Root $Root -Path $MasterDirectory -Tree | Out-Null
    Assert-UpdateProjectPath -Root $Root -Path $IncomingDirectory -Tree | Out-Null
    return $record
}

function Restore-MasterPromotion {
    param([string]$Root, [string]$MasterDirectory, [string]$IncomingDirectory, [string]$BackupRoot, [string]$JournalPath, [scriptblock]$StopService, [scriptblock]$StartService)
    $record = Get-MasterPromotionJournal -Root $Root -MasterDirectory $MasterDirectory -IncomingDirectory $IncomingDirectory -BackupRoot $BackupRoot -JournalPath $JournalPath
    if (-not $record) { return }
    $original = Join-Path $record.backup_directory 'master'
    if (Test-Path -LiteralPath $original -PathType Container) {
        if ((Get-MasterDirectoryIdentity $original) -ne $record.before_identity) { throw 'Master rollback backup bytes changed; recovery was not attempted.' }
        & $StopService
        if (Test-Path -LiteralPath $MasterDirectory) {
            $failed = Join-Path $record.backup_directory ('master.failed-' + [Guid]::NewGuid().ToString('N'))
            Move-Item -LiteralPath $MasterDirectory -Destination $failed
        }
        Move-Item -LiteralPath $original -Destination $MasterDirectory
    } elseif ((Test-Path -LiteralPath $MasterDirectory -PathType Container) -and (Get-MasterDirectoryIdentity $MasterDirectory) -eq $record.before_identity) {
        & $StopService
    } else { throw 'The old Master directory and its verified backup are missing; rollback was not guessed.' }
    $record | Add-Member -NotePropertyName phase -NotePropertyValue 'rolled_back_unready' -Force
    Write-ClientJsonAtomic -Path $JournalPath -Value $record
    & $StartService
    $record | Add-Member -NotePropertyName phase -NotePropertyValue 'rolled_back' -Force
    $record | Add-Member -NotePropertyName recovered_at -NotePropertyValue ([DateTime]::UtcNow.ToString('o')) -Force
    Write-ClientJsonAtomic -Path ($JournalPath + '.last.json') -Value $record
    [IO.File]::Delete($JournalPath)
    Write-Host 'The previous Master directory and local service were restored automatically.'
}

function Invoke-MasterPromotion {
    param([string]$Root, [string]$MasterDirectory, [string]$IncomingDirectory, [string]$BackupRoot, [string]$BackupDirectory, [string]$JournalPath, [scriptblock]$StopService, [scriptblock]$StartService)
    foreach ($path in @($MasterDirectory,$IncomingDirectory,$BackupDirectory)) { Assert-UpdateProjectPath -Root $Root -Path $path -Tree | Out-Null }
    if (Test-Path -LiteralPath $JournalPath) { throw 'Recover the interrupted Master promotion before preparing another one.' }
    if (Test-Path -LiteralPath $BackupDirectory) { throw 'The selected Master backup already exists.' }
    $record = [ordered]@{
        phase='prepared'
        master_directory=[IO.Path]::GetFullPath($MasterDirectory)
        incoming_directory=[IO.Path]::GetFullPath($IncomingDirectory)
        backup_directory=[IO.Path]::GetFullPath($BackupDirectory)
        before_identity=Get-MasterDirectoryIdentity $MasterDirectory
        incoming_identity=Get-MasterDirectoryIdentity $IncomingDirectory
        started_at=[DateTime]::UtcNow.ToString('o')
    }
    [IO.Directory]::CreateDirectory($BackupDirectory) | Out-Null
    Write-ClientJsonAtomic -Path $JournalPath -Value $record
    Get-MasterPromotionJournal -Root $Root -MasterDirectory $MasterDirectory -IncomingDirectory $IncomingDirectory -BackupRoot $BackupRoot -JournalPath $JournalPath | Out-Null
    try {
        & $StopService
        $record.phase='saving_original'; Write-ClientJsonAtomic -Path $JournalPath -Value $record
        Move-Item -LiteralPath $MasterDirectory -Destination (Join-Path $BackupDirectory 'master')
        $record.phase='promoting'; Write-ClientJsonAtomic -Path $JournalPath -Value $record
        Move-Item -LiteralPath $IncomingDirectory -Destination $MasterDirectory
        $record.phase='starting_service'; Write-ClientJsonAtomic -Path $JournalPath -Value $record
        & $StartService
        if ((Get-MasterDirectoryIdentity $MasterDirectory) -ne $record.incoming_identity) { throw 'Master bytes changed during deployment.' }
        $record.phase='complete'; $record['completed_at']=[DateTime]::UtcNow.ToString('o')
        Write-ClientJsonAtomic -Path ($JournalPath + '.last.json') -Value $record
        [IO.File]::Delete($JournalPath)
    } catch {
        $problem = $_.Exception.Message
        $record['error']=$problem
        Write-ClientJsonAtomic -Path $JournalPath -Value $record
        try {
            Restore-MasterPromotion -Root $Root -MasterDirectory $MasterDirectory -IncomingDirectory $IncomingDirectory -BackupRoot $BackupRoot -JournalPath $JournalPath -StopService $StopService -StartService $StartService
        } catch { throw ("Master promotion failed: $problem. Automatic recovery also failed: " + $_.Exception.Message + ". Recovery journal: $JournalPath") }
        throw "Master promotion failed and was rolled back: $problem"
    }
}
