# 更新客户端后自动恢复本地可玩环境；桌面入口仅转发到此文件。
param(
    [string]$GameDir = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed',
    [switch]$CheckOnly,
    [switch]$PrepareOnly,
    [switch]$SkipMasterData,
    [string]$MasterDataDirectory = '',
    [string]$AssetVersion = '',
    [string]$CatalogId = '',
    [string]$Proxy = 'socks5h://127.0.0.1:10808',
    [ValidateRange(0,3600)][int]$WaitForExitSeconds = 0,
    [switch]$Force
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
. (Join-Path $root 'tools/interopgen/ClientBuild.ps1')
. (Join-Path $root 'tools/masterdecode/MasterDecode.ps1')
. (Join-Path $PSScriptRoot 'UpdateSupport.ps1')
. (Join-Path $PSScriptRoot 'MasterUpdateTransaction.ps1')
. (Join-Path $PSScriptRoot 'ClientResourceUpdate.ps1')
$GameDir = [IO.Path]::GetFullPath($GameDir)
Assert-ClientPlainPath $GameDir
$gaPath = Join-Path $GameDir 'GameAssembly.dll'
$tomlPath = Join-Path $GameDir 'clientpatch/clientpatch.toml'
$stateFile = Join-Path $root 'state/update-private.json'
$runFile = Join-Path $root 'state/update-private-run.json'
$pwsh = Join-Path $root 'tools/pwsh7/pwsh.exe'
$payload = Join-Path $root 'tools/interopgen/tools/BepInEx'
$installedMaster = Join-Path $root 'masterdata/gamedata/master'
$run = $null; $lock=$null; $transcript=$false; $exitCode=1
$masterResult=$null; $startupResult=$null; $build=''
if ($SkipMasterData -and $MasterDataDirectory) { throw '-SkipMasterData 与 -MasterDataDirectory 不能同时使用。' }
if ($Force -and $MasterDataDirectory) { throw '-Force 会重新生成，不能与显式缓存目录同时使用。' }

function Get-LocalUpdateStatus {
    $dump = Get-ClientDumpStatus -GameDir $GameDir
    $legacyTrusted=$false
    if ($dump.Compatible -and -not $dump.Latest.PSObject.Properties['game_assembly_file_sha256']) {
        try {
            $previousSuccess=Get-Content -LiteralPath $stateFile -Raw -Encoding UTF8 | ConvertFrom-Json
            $legacyTrusted=$previousSuccess.gameAssembly -eq $gaHash -and $previousSuccess.interopBuild -eq $dump.BuildId
        } catch {}
        if (-not $legacyTrusted) {
            try {
                $previousMarker=Get-Content -LiteralPath (Join-Path $dump.Directory 'interop/DONE') -Raw -Encoding UTF8 | ConvertFrom-Json
                $legacyTrusted=$previousMarker.PSObject.Properties['game_assembly_file_sha256'] -and $previousMarker.game_assembly_file_sha256 -eq $gaHash -and $previousMarker.build_id -eq $dump.BuildId
            } catch {}
        }
        if (-not $legacyTrusted) { $dump.Compatible=$false; $dump.Reason='旧格式 dump 缺少完整文件哈希，且无当前文件的可信成功记录，需要重新采集。' }
    }
    $generated=$false; $generatedReason='没有匹配的客户端 dump'; $inventoryMissing=$false
    if ($dump.Compatible) {
        $source = Join-Path $dump.Directory 'interop'
        try {
            Assert-CurrentClientInterop -GameDir $GameDir -InteropDirectory $source | Out-Null
            $generated=$true; $generatedReason='当前客户端生成物已核实'
            $marker = Get-Content -LiteralPath (Join-Path $source 'DONE') -Raw -Encoding UTF8 | ConvertFrom-Json
            $inventoryMissing = -not [bool]$marker.PSObject.Properties['files']
        } catch { $generatedReason=$_.Exception.Message }
    }
    $deployed=Get-UpdateDeploymentStatus -GameDir $GameDir -BepInExSource $payload
    [pscustomobject]@{ Dump=$dump; LegacyTrusted=$legacyTrusted; Generated=$generated; GeneratedReason=$generatedReason; GeneratedInventoryMissing=$inventoryMissing; Deployment=$deployed; Plan=(Get-UpdatePlan -DumpCurrent $dump.Compatible -GeneratedCurrent $generated -DeployedCurrent $deployed.Compatible -Force:$Force -SkipMasterData:$SkipMasterData) }
}

function Save-UpdateRun { Write-ClientJsonAtomic -Path $runFile -Value $script:run }
function Invoke-UpdateStage([string]$Name, [scriptblock]$Action) {
    $script:run.phase=$Name
    $script:run.stages[$Name]=[ordered]@{ status='running'; started_at=[DateTime]::UtcNow.ToString('o') }
    Save-UpdateRun
    Write-Host "`n[$Name]" -ForegroundColor Cyan
    & $Action
    $script:run.stages[$Name].status='complete'
    $script:run.stages[$Name]['completed_at']=[DateTime]::UtcNow.ToString('o')
    Save-UpdateRun
}
function Invoke-UpdateChild([string]$Executable, [string]$Script, [string[]]$Arguments) {
    & $Executable -NoProfile -ExecutionPolicy Bypass -File $Script @Arguments
    if ($LASTEXITCODE -ne 0) { throw ('更新步骤失败：' + [IO.Path]::GetFileName($Script) + '，退出码 ' + $LASTEXITCODE) }
}
function Ensure-LocalPostgres {
    $exe=Join-Path $root 'postgres/pgsql/bin/postgres.exe'
    if (-not (Get-Process postgres -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe })) {
        Invoke-UpdateChild 'powershell.exe' (Join-Path $PSScriptRoot 'start-postgres.ps1') @()
    }
}
function Ensure-LocalServices {
    Ensure-LocalPostgres
    & (Join-Path $PSScriptRoot 'update-server.ps1') | Out-Host
}
function Ensure-UpdatePrivateMode {
    $local=$false
    try { Assert-UpdatePrivateConfig -GameDir $GameDir; $local=$true } catch {}
    $loader=Join-Path $GameDir 'version.dll'; $source=Join-Path $root 'clientpatch/version.dll'
    $loaderCurrent=$local -and (Get-FileHash -LiteralPath $loader -Algorithm SHA256).Hash -eq (Get-FileHash -LiteralPath $source -Algorithm SHA256).Hash
    $mode='unknown'
    try { $mode=(Get-Content -LiteralPath (Join-Path $root 'state/server-mode.json') -Raw -Encoding UTF8 | ConvertFrom-Json).mode } catch {}
    if (-not $loaderCurrent -or $mode -ne 'private') {
        Invoke-UpdateChild 'powershell.exe' (Join-Path $PSScriptRoot 'switch-server.ps1') @('-GameDir',$GameDir,'-To','private','-NoBackup')
    }
    # Plugin entry files are repaired by deployment, after this local profile check.
    Assert-UpdatePrivateConfig -GameDir $GameDir
    if ((Get-FileHash -LiteralPath $loader -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath $source -Algorithm SHA256).Hash) { throw '私服模式恢复了旧加载器；当前文件与项目安装源不一致，不能继续适配。' }
}
function Invoke-CurrentDumpCapture {
    Assert-UpdateGameIdle -GameDir $GameDir
    Assert-UpdatePrivateConfig -GameDir $GameDir
    $original=[IO.File]::ReadAllBytes($tomlPath)
    $text=[Text.Encoding]::UTF8.GetString($original).TrimStart([char]0xfeff)
    $temporary=Set-TomlBooleanText -Text $text -Section 'interopdump' -Key 'enable' -Value $true
    $temporary=Set-TomlBooleanText -Text $temporary -Section 'interopdump' -Key 'force' -Value $true
    $temporary=Set-TomlBooleanText -Text $temporary -Section 'interopdump' -Key 'restore_handles' -Value $false
    $temporaryBytes=[Text.UTF8Encoding]::new($false).GetBytes($temporary)
    $backup=Join-Path $script:run.log_directory 'capture-before.toml'
    [IO.File]::WriteAllBytes($backup,$original)
    $script:run.capture_config=[ordered]@{ path=[IO.Path]::GetFullPath($tomlPath); backup=$backup; original_sha256=Get-UpdateBytesHash $original; temporary_sha256=Get-UpdateBytesHash $temporaryBytes }
    Save-UpdateRun
    $process=$null
    try {
        Write-UpdateBytesAtomic -Path $tomlPath -Bytes $temporaryBytes
        $startInfo=New-Object Diagnostics.ProcessStartInfo
        $startInfo.FileName=Join-Path $GameDir 'HeavenBurnsRed.exe'; $startInfo.WorkingDirectory=$GameDir
        $startInfo.UseShellExecute=$false; $startInfo.CreateNoWindow=$true; $startInfo.WindowStyle=[Diagnostics.ProcessWindowStyle]::Hidden
        $startInfo.EnvironmentVariables['DOORSTOP_DISABLE']='1'
        $captureStarted=[DateTime]::UtcNow
        $process=[Diagnostics.Process]::Start($startInfo)
        $script:run.owned_process=Get-UpdateProcessIdentity -Process $process -Executable $startInfo.FileName
        Save-UpdateRun
        $deadline=[DateTime]::UtcNow.AddMinutes(12); $nextMessage=[DateTime]::UtcNow.AddSeconds(30)
        while ([DateTime]::UtcNow -lt $deadline) {
            Start-Sleep -Seconds 3
            $status=Get-ClientDumpStatus -GameDir $GameDir -ExpectedFingerprint $script:run.game_assembly_fingerprint
            if ($status.Compatible -and (Get-Item -LiteralPath (Join-Path $status.Directory 'DONE')).LastWriteTimeUtc -ge $captureStarted.AddSeconds(-1)) {
                if ((Get-FileHash -LiteralPath $gaPath -Algorithm SHA256).Hash -ne $script:run.game_assembly_sha256) { throw '采集过程中客户端文件被替换，未接受该 dump。' }
                $status.Latest | Add-Member -NotePropertyName game_assembly_file_sha256 -NotePropertyValue $script:run.game_assembly_sha256 -Force
                Write-ClientJsonAtomic -Path (Join-Path $GameDir 'clientpatch/interop/latest.json') -Value $status.Latest
                $script:build=$status.BuildId; return
            }
            if ($process.HasExited) { throw ('采集游戏提前退出：' + $status.Reason) }
            if ([DateTime]::UtcNow -gt $nextMessage) { Write-Host '正在等待当前构建的完整 dump，旧 DONE 不会被接受。'; $nextMessage=[DateTime]::UtcNow.AddSeconds(30) }
        }
        throw '12 分钟内未捕获匹配当前客户端的完整 dump。'
    } finally {
        if ($process) {
            Stop-OwnedUpdateProcess -Identity $script:run.owned_process -ExpectedExecutable (Join-Path $GameDir 'HeavenBurnsRed.exe')
            $process.Dispose(); $script:run.owned_process=$null; Save-UpdateRun
        }
        Restore-UpdateCaptureConfig -Root $root -GameDir $GameDir -Record $script:run.capture_config
        $script:run.capture_config=$null; Save-UpdateRun
    }
}

try {
    $asset=Get-ClientAssetInfo -GameDir $GameDir
    $resources=Get-UpdateClientResourceInfo -GameDir $GameDir -AssetVersion $AssetVersion -CatalogId $CatalogId
    $unity=Get-ClientUnityVersion -GameDir $GameDir
    $gaHash=(Get-FileHash -LiteralPath $gaPath -Algorithm SHA256).Hash.ToLowerInvariant()
    $status=Get-LocalUpdateStatus
    Write-Host "安装包资源 $($asset.AssetVersion)，实际资源 $($resources.AssetVersion)（$($resources.Source)），Unity $unity；计划 $($status.Plan.UpdateType)"
    Write-Host "dump: $($status.Dump.Reason)"
    Write-Host "生成物: $($status.GeneratedReason)"
    Write-Host "部署: $($status.Deployment.Reason)"
    if ($CheckOnly) {
        $report=[ordered]@{
            asset_version=$resources.AssetVersion; settings_asset_version=$asset.AssetVersion; settings_catalog_id=$asset.CatalogId; discovered_catalog_id=$resources.CatalogId; resource_source=$resources.Source; resource_evidence_path=$resources.EvidencePath; unity_version=$unity
            capture_required=$status.Plan.Capture; generation_required=$status.Plan.Generate; deployment_required=$status.Plan.Deploy
            inventory_registration_required=($status.GeneratedInventoryMissing -or $status.Deployment.InventoryMissing)
            master_cdn_check_required=$status.Plan.MasterData; running_game=@(Get-UpdateBusyProcesses -GameDir $GameDir).Count -gt 0
            pending_recovery=(Test-Path -LiteralPath (Join-Path $root 'state/masterdata-promotion.json'))
        }
        Write-Host ($report | ConvertTo-Json)
        $exitCode=0
    } else {
        if (-not (Test-Path -LiteralPath $pwsh -PathType Leaf)) { throw '缺少便携 PowerShell 7。' }
        $lock=Open-UpdateLock (Join-Path $root 'state/update-private.lock')
        # Recover only recorded self-launched processes and unchanged temporary config.
        if (Test-Path -LiteralPath $runFile) {
            $previous=Get-Content -LiteralPath $runFile -Raw -Encoding UTF8 | ConvertFrom-Json
            if ($previous.PSObject.Properties['owned_process'] -and $previous.owned_process) { Stop-OwnedUpdateProcess -Identity $previous.owned_process -ExpectedExecutable (Join-Path $GameDir 'HeavenBurnsRed.exe') }
            if ($previous.PSObject.Properties['capture_config'] -and $previous.capture_config) { Restore-UpdateCaptureConfig -Root $root -GameDir $GameDir -Record $previous.capture_config }
        }
        $startupOwnerPath=Join-Path $root 'state/client-startup-owner.json'
        if (Test-Path -LiteralPath $startupOwnerPath) {
            $owner=Get-Content -LiteralPath $startupOwnerPath -Raw -Encoding UTF8 | ConvertFrom-Json
            Stop-OwnedUpdateProcess -Identity $owner -ExpectedExecutable (Join-Path $GameDir 'HeavenBurnsRed.exe')
            [IO.File]::Delete($startupOwnerPath)
        }
        $id=(Get-Date -Format 'yyyyMMdd-HHmmss') + '-' + [Guid]::NewGuid().ToString('N').Substring(0,8)
        $logDirectory=Join-Path $root ('logs/update-private/' + $id)
        [IO.Directory]::CreateDirectory($logDirectory) | Out-Null
        Start-Transcript -Path (Join-Path $logDirectory 'workflow.log') | Out-Null; $transcript=$true
        $run=[ordered]@{ run_id=$id; status='running'; phase='environment'; started_at=[DateTime]::UtcNow.ToString('o'); pid=$PID; game_directory=$GameDir; game_assembly_sha256=$gaHash; game_assembly_fingerprint=Get-GameAssemblyFileFingerprint $gaPath; settings_sha256=$asset.SettingsSha256; log_directory=$logDirectory; stages=[ordered]@{}; owned_process=$null; capture_config=$null; prepare_only=[bool]$PrepareOnly }
        Save-UpdateRun
        if (-not $PrepareOnly) {
            $deadline=[DateTime]::UtcNow.AddSeconds($WaitForExitSeconds)
            while (@(Get-UpdateBusyProcesses -GameDir $GameDir).Count -and [DateTime]::UtcNow -lt $deadline) {
                $run.status='waiting_for_exit'; Save-UpdateRun
                Start-Sleep -Seconds 3
            }
            try { Assert-UpdateGameIdle -GameDir $GameDir } catch { $run.status='needs_exit'; $exitCode=4; throw }
            $run.status='running'; Save-UpdateRun
            Invoke-UpdateStage '本地模式与中断恢复' {
                Ensure-UpdatePrivateMode
                Ensure-LocalPostgres
                if (Test-Path -LiteralPath (Join-Path $root 'state/masterdata-promotion.json')) { Invoke-UpdateChild 'powershell.exe' (Join-Path $PSScriptRoot 'update-masterdata.ps1') @('-GameDir',$GameDir,'-RecoverOnly') }
                Ensure-LocalServices
            }
        } elseif (-not $status.Dump.Compatible) { throw '准备模式需要当前客户端 dump；请正常退出游戏后运行完整更新以采集。' }
        if ($status.LegacyTrusted) {
            $status.Dump.Latest | Add-Member -NotePropertyName game_assembly_file_sha256 -NotePropertyValue $gaHash -Force
            Write-ClientJsonAtomic -Path (Join-Path $GameDir 'clientpatch/interop/latest.json') -Value $status.Dump.Latest
        }
        if ($status.Plan.Capture) { Invoke-UpdateStage '采集当前客户端' { Invoke-CurrentDumpCapture } } else { $build=$status.Dump.BuildId }
        Invoke-UpdateStage '校验并生成 Interop' {
            $dump=Assert-CurrentClientDump -GameDir $GameDir
            $source=Join-Path $GameDir ('clientpatch/interop/' + $dump.build_id + '/interop')
            if ($status.Plan.Generate) {
                $arguments=@('-GameDir',$GameDir)
                if ($Force) { $arguments+='-Force' }
                Invoke-UpdateChild $pwsh (Join-Path $root 'tools/interopgen/interopgen.ps1') $arguments
            } elseif (-not (Test-Path -LiteralPath (Join-Path (Split-Path $source -Parent) 'dump.cs'))) {
                Invoke-UpdateChild $pwsh (Join-Path $root 'tools/interopgen/capture-schema.ps1') @('-GameDir',$GameDir)
            }
            Save-ClientInteropInventory -GameDir $GameDir -InteropDirectory $source
            Assert-CurrentClientInterop -GameDir $GameDir -InteropDirectory $source -RequireInventory | Out-Null
            $script:build=$dump.build_id
        }
        if (-not $PrepareOnly) {
            Invoke-UpdateStage '修复客户端部署' {
                Assert-UpdateGameIdle -GameDir $GameDir
                $source=Join-Path $GameDir ('clientpatch/interop/' + $build + '/interop')
                $sourceMarker=Get-Content -LiteralPath (Join-Path $source 'DONE') -Raw -Encoding UTF8 | ConvertFrom-Json
                $deployment=Get-UpdateDeploymentStatus -GameDir $GameDir -BepInExSource $payload
                if ($deployment.Compatible -and $deployment.InventoryMissing) {
                    Assert-ClientFileInventory -Directory (Join-Path $GameDir 'BepInEx/interop') -Files @($sourceMarker.files) -Extensions @('.dll')
                    Write-ClientJsonAtomic -Path (Join-Path $GameDir 'BepInEx/interop/clientpatch-interop.json') -Value $sourceMarker
                } elseif ($status.Plan.Deploy -or -not $deployment.Compatible) {
                    Invoke-UpdateChild $pwsh (Join-Path $root 'tools/interopgen/deploy_bepinex.ps1') @('-GameDir',$GameDir,'-BepInExSource',$payload,'-Update')
                }
                $verified=Get-UpdateDeploymentStatus -GameDir $GameDir -BepInExSource $payload -RequireInventory
                if (-not $verified.Compatible) { throw $verified.Reason }
            }
        }
        if (-not $SkipMasterData) {
            Invoke-UpdateStage '核对 CDN 并准备主数据' {
                $fetchResult=Join-Path $logDirectory 'master-fetch.json'
                $arguments=@('-GameDir',$GameDir,'-ResultFile',$fetchResult,'-Proxy',$Proxy)
                if ($AssetVersion) { $arguments+=@('-AssetVersion',$AssetVersion) }
                if ($CatalogId) { $arguments+=@('-CatalogId',$CatalogId) }
                if ($MasterDataDirectory) { $arguments+=@('-ReuseMasterDirectory',$MasterDataDirectory) }
                if ($Force) { $arguments+='-Force' }
                Invoke-UpdateChild $pwsh (Join-Path $PSScriptRoot 'fetch-master-cdn.ps1') $arguments
                $script:masterResult=Get-Content -LiteralPath $fetchResult -Raw -Encoding UTF8 | ConvertFrom-Json
                if (-not $masterResult.success -or $masterResult.interop_build -ne $build) { throw '没有匹配本次客户端的完整主数据产物。' }
            }
            if (-not $PrepareOnly) {
                Invoke-UpdateStage '体检并部署主数据' {
                    Assert-UpdateGameIdle -GameDir $GameDir
                    if ($masterResult.master_directory -ne [IO.Path]::GetFullPath($installedMaster)) {
                        Invoke-UpdateChild 'powershell.exe' (Join-Path $PSScriptRoot 'update-masterdata.ps1') @('-GameDir',$GameDir,'-IncomingMasterDirectory',$masterResult.master_directory)
                    } else { Write-Host '当前部署就是逐表核实的完整缓存，无需快照或重启。' }
                    Assert-CurrentClientMasterData -GameDir $GameDir -Directory $installedMaster -ExpectedAssetVersion $masterResult.asset_version -ExpectedCatalogHash $masterResult.catalog_hash | Out-Null
                    Ensure-LocalServices
                }
                Invoke-UpdateStage '同步客户端热更新资源' {
                    Assert-UpdateGameIdle -GameDir $GameDir
                    $clientResources=Sync-UpdateClientResources -GameDir $GameDir -FetchResult $masterResult
                    Write-Host "私服客户端资源 $($clientResources.asset_version)，catalog $($clientResources.catalog_id)；版本记录与隔离目录已同步。"
                }
            }
        }
        if ($PrepareOnly) {
            $run.status='prepared'; $run['completed_at']=[DateTime]::UtcNow.ToString('o'); Save-UpdateRun
            Write-Host '准备完成；未验证客户端启动，原成功记录未改动。正常退出游戏后运行完整更新即可。' -ForegroundColor Green
            $exitCode=0
        } else {
            Invoke-UpdateStage '真实启动验证' {
                Assert-UpdateGameIdle -GameDir $GameDir
                Assert-UpdatePrivateConfig -GameDir $GameDir
                $startupFile=Join-Path $logDirectory 'client-startup.json'
                $startupArguments=@('-GameDir',$GameDir,'-ResultFile',$startupFile)
                if ($masterResult) { $startupArguments+=@('-ExpectedAssetVersion',$masterResult.asset_version,'-ExpectedCatalogId',$masterResult.catalog_id) }
                try { Invoke-UpdateChild 'powershell.exe' (Join-Path $PSScriptRoot 'test-client-startup.ps1') $startupArguments }
                finally {
                    if (Test-Path -LiteralPath $startupFile) { Write-ClientJsonAtomic -Path (Join-Path $root 'logs/client-startup-latest.json') -Value (Get-Content -LiteralPath $startupFile -Raw -Encoding UTF8 | ConvertFrom-Json) }
                }
                $script:startupResult=Get-Content -LiteralPath $startupFile -Raw -Encoding UTF8 | ConvertFrom-Json
                if (-not $startupResult.success -or $startupResult.interop_build -ne $build -or (ConvertTo-UpdateUtcDateTime $startupResult.started_at) -lt (ConvertTo-UpdateUtcDateTime $run.started_at)) { throw '未获得本次新启动成功的证据。' }
                if ((Get-FileHash -LiteralPath $gaPath -Algorithm SHA256).Hash -ne $gaHash -or (Get-ClientAssetInfo -GameDir $GameDir).SettingsSha256 -ne $asset.SettingsSha256) { throw '验证过程中客户端被更新，本次未记为成功。' }
                if ((Get-FileHash -LiteralPath (Join-Path $GameDir 'version.dll')).Hash.ToLowerInvariant() -ne $startupResult.native_loader_sha256) { throw '验证后本地加载器发生变化，本次未记为成功。' }
                $final=Get-UpdateDeploymentStatus -GameDir $GameDir -BepInExSource $payload -RequireInventory
                if (-not $final.Compatible) { throw $final.Reason }
                if (-not $SkipMasterData) { Assert-CurrentClientMasterData -GameDir $GameDir -Directory $installedMaster -ExpectedAssetVersion $masterResult.asset_version -ExpectedCatalogHash $masterResult.catalog_hash | Out-Null }
            }
            $success=[ordered]@{
                lastRun=(Get-Date).ToString('yyyy-MM-dd HH:mm:ss'); gameAssembly=$gaHash; gameAssemblyFingerprint=$run.game_assembly_fingerprint
                lastUpdateType=$status.Plan.UpdateType; interopBuild=$build
                assetVersion=$(if ($masterResult) { $masterResult.asset_version } else { $null })
                catalogId=$(if ($masterResult) { $masterResult.catalog_id } else { $null }); catalogHash=$(if ($masterResult) { $masterResult.catalog_hash } else { $null })
                masterTables=$(if ($masterResult) { $masterResult.master_count } else { $null }); masterJsonTables=$(if ($masterResult) { $masterResult.json_count } else { $null })
                masterDataSkipped=[bool]$SkipMasterData; startupVerifiedAt=$startupResult.completed_at; runtimeSha256=$startupResult.runtime_sha256
                nativeLoaderSha256=$startupResult.native_loader_sha256
                resourceSource=$(if ($masterResult) { $masterResult.resource_source } else { $null }); clientResourceVersionVerified=$(if ($masterResult) { $startupResult.resource_version_verified } else { $null })
                offlineHelperCompatible=$startupResult.offline_helper_compatible; settingsSha256=$asset.SettingsSha256; runId=$run.run_id; logDirectory=$logDirectory
            }
            Write-ClientJsonAtomic -Path $stateFile -Value $success
            $run.status='complete'; $run['completed_at']=[DateTime]::UtcNow.ToString('o'); Save-UpdateRun
            Write-Host '更新完成：当前 Interop、主数据、本地服务和本次真实启动均已核实。' -ForegroundColor Green
            $exitCode=0
        }
    }
} catch {
    if ($run) {
        if ($run.status -ne 'needs_exit') { $run.status='failed' }
        $run['error']=$_.Exception.Message; $run['failed_at']=[DateTime]::UtcNow.ToString('o')
        if ($run.stages.Contains($run.phase)) { $run.stages[$run.phase].status='failed' }
        Save-UpdateRun
    }
    Write-Host ('更新未完成：' + $_.Exception.Message) -ForegroundColor Red
    if ($run) { Write-Host ('阶段与日志：' + $run.log_directory) }
} finally {
    if ($transcript) { Stop-Transcript | Out-Null }
    if ($lock) { $lock.Dispose() }
}
exit $exitCode
