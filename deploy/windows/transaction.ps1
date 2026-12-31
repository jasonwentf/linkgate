# Windows 安装器事务快照。所有恢复入口先核验 SID 和精确目录。
function Get-LinkgateStartupShortcut {
    return Join-Path ([Environment]::GetFolderPath('Startup')) 'Linkgate Tray.lnk'
}

function Test-LinkgateOwnedShortcut([string]$InstallDir, [string]$Config = '') {
    $shortcut = Get-LinkgateStartupShortcut
    if (Test-Path -LiteralPath $shortcut) {
        $ws = New-Object -ComObject WScript.Shell
        if ($Config) {
            $item = Get-Item -LiteralPath $shortcut -Force
            if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
                throw '托盘启动项不是普通快捷方式，未做修改。'
            }
        }
        $link = $ws.CreateShortcut($shortcut)
        if ($link.TargetPath -ne (Join-Path $InstallDir 'linkgate-tray.exe') -or
            ($Config -and $link.Arguments -cne ('-config "' + $Config + '"'))) {
            throw '托盘启动项属于其他安装目录，未做修改。'
        }
    }
}

function Get-LinkgateRetiredScripts {
    return @('update.ps1', 'update.bat', 'check-update.bat')
}

function Get-LinkgateSnapshotFiles([string]$UninstallerBase = 'unins000') {
    if ($UninstallerBase -cnotmatch '^unins[0-9]{3}$') { throw '安装快照的卸载文件名无效。' }
    return @('linkgate.exe', 'linkgate-tray.exe', 'install-state.json', 'common.ps1', 'transaction.ps1', 'setup-helper.ps1', 'update-functions.ps1',
        ($UninstallerBase + '.exe'), ($UninstallerBase + '.dat'), ($UninstallerBase + '.msg')) + @(Get-LinkgateRetiredScripts)
}

function Move-LinkgateRetiredScripts([string]$InstallDir, [string]$SnapshotDir) {
    foreach ($name in Get-LinkgateRetiredScripts) {
        $path = Join-Path $InstallDir $name
        if (Test-Path -LiteralPath $path -PathType Leaf) {
            Move-Item -LiteralPath $path -Destination (Join-Path $SnapshotDir ('retired-' + $name))
        }
    }
}

function Suspend-LinkgateStartupShortcut([string]$InstallDir, [string]$SnapshotDir, [string]$Name = 'paused-tray.lnk', [string]$Config = '') {
    Test-LinkgateOwnedShortcut $InstallDir $Config
    $shortcut = Get-LinkgateStartupShortcut
    if (Test-Path -LiteralPath $shortcut) {
        Move-Item -LiteralPath $shortcut -Destination (Join-Path $SnapshotDir $Name)
    }
}

function New-LinkgateSnapshot([string]$InstallDir, [string]$SnapshotDir, [string]$Config, [string]$RootStamp = '', [string]$UninstallerBase = 'unins000') {
    $task = Get-LinkgateTask $InstallDir
    Test-LinkgateOwnedShortcut $InstallDir
    $sid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    $shortcut = Get-LinkgateStartupShortcut
    $files = @(Get-LinkgateSnapshotFiles $UninstallerBase)
    $present = @()
    $installedState = Get-LinkgateInstalledState $InstallDir
    $traySupervised = $null -ne $installedState -and $installedState.PSObject.Properties['RegistrationMethod'] -and
        $installedState.RegistrationMethod -ceq 'tray-supervised'
    $taskEnabled = $null -ne $task -and $task.State -ne 'Disabled'
    $taskRunning = $null -ne $task -and (Get-LinkgateRegisteredTask).GetInstances(0).Count -gt 0
    if ($taskRunning -and -not $taskEnabled) {
        throw '旧任务已禁用但仍在运行，无法原样恢复；请先停止旧任务再尝试升级。'
    }
    $trays = @(Get-LinkgateProcesses $InstallDir 'linkgate-tray')
    $kernels = @(Get-LinkgateProcesses $InstallDir 'linkgate')
    if ($traySupervised -and ($null -ne $task -or ($trays.Count -gt 0 -and $kernels.Count -eq 0))) {
        throw '旧版托盘与内核状态无法无损恢复。请先退出托盘，并从原安装清理残留任务后再尝试升级。'
    }
    if (Test-Path -LiteralPath $SnapshotDir) {
        if (@(Get-ChildItem -LiteralPath $SnapshotDir -Force).Count -ne 0) { throw '快照目录必须为空，拒绝覆盖。' }
    } else {
        New-Item -ItemType Directory -Path $SnapshotDir -ErrorAction Stop | Out-Null
    }
    foreach ($name in $files) {
        $source = Join-Path $InstallDir $name
        if (Test-Path -LiteralPath $source) {
            Copy-Item -LiteralPath $source -Destination (Join-Path $SnapshotDir $name)
            $present += $name
        }
    }
    $hadShortcut = Test-Path -LiteralPath $shortcut
    if ($hadShortcut) { Copy-Item -LiteralPath $shortcut -Destination (Join-Path $SnapshotDir 'tray.lnk') }
    if ($null -ne $task) {
        Export-ScheduledTask -TaskName 'Linkgate' -TaskPath '\' | Set-Content -LiteralPath (Join-Path $SnapshotDir 'task.xml') -Encoding Unicode
    }
    $state = @{
        SID = $sid; InstallDir = [IO.Path]::GetFullPath($InstallDir); Config = $Config
        RootStamp = $(if ($RootStamp -ne 'default') { $RootStamp } else { '' })
        UninstallerBase = $UninstallerBase
        Files = $files; Present = $present; HadTask = ($null -ne $task); HadShortcut = $hadShortcut
        TaskEnabled = $taskEnabled; TaskRunning = $taskRunning
        KernelRunning = ($kernels.Count -gt 0); TrayRunning = ($trays.Count -gt 0); TraySupervised = $traySupervised
    }
    $state | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $SnapshotDir 'snapshot.json') -Encoding UTF8
    return [PSCustomObject]$state
}

function Read-LinkgateSnapshot([string]$InstallDir, [string]$SnapshotDir) {
    $state = Get-Content -LiteralPath (Join-Path $SnapshotDir 'snapshot.json') -Raw | ConvertFrom-Json
    $sid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    if ($state.SID -ne $sid -or $state.InstallDir -ne [IO.Path]::GetFullPath($InstallDir)) {
        throw '快照用户或安装目录不匹配，拒绝恢复。'
    }
    $uninstallerBase = if ($state.PSObject.Properties['UninstallerBase']) { [string]$state.UninstallerBase } else { 'unins000' }
    $allowed = @(Get-LinkgateSnapshotFiles $uninstallerBase)
    foreach ($name in @($state.Files) + @($state.Present)) {
        if ($name -notin $allowed) { throw '快照包含未知文件，拒绝恢复。' }
    }
    if ($state.HadTask) {
        $xml = [xml](Get-Content -LiteralPath (Join-Path $SnapshotDir 'task.xml') -Raw)
        $owner = [string]$xml.Task.Principals.Principal.UserId
        if ($owner -ne $sid) { $owner = (New-Object Security.Principal.NTAccount($owner)).Translate([Security.Principal.SecurityIdentifier]).Value }
        if ($owner -ne $sid -or @($xml.Task.Actions.Exec).Count -ne 1 -or ($xml.Task.Actions.Exec.Command -ne (Join-Path $InstallDir 'linkgate.exe'))) {
            throw '快照任务的 SID 或执行路径不匹配，拒绝恢复。'
        }
    }
    return $state
}

function Get-LinkgateRegisteredTask {
    $scheduler = New-Object -ComObject 'Schedule.Service'
    $scheduler.Connect()
    return $scheduler.GetFolder('\').GetTask('Linkgate')
}

function Start-LinkgateSnapshotKernel([string]$InstallDir, [string]$Config) {
    $info = New-Object System.Diagnostics.ProcessStartInfo
    $info.FileName = Join-Path $InstallDir 'linkgate.exe'
    $info.WorkingDirectory = $InstallDir
    $info.Arguments = '-config "' + $Config + '"'
    $info.UseShellExecute = $false
    $info.CreateNoWindow = $true
    $process = [Diagnostics.Process]::Start($info)
    if ($null -eq $process) { throw '未能恢复原内核进程。' }
    $process.Dispose()
}

function Stop-LinkgateInstallation([string]$InstallDir, [switch]$RemoveTask) {
    $task = Get-LinkgateTask $InstallDir
    if ($null -ne $task -and $task.State -ne 'Disabled') { Disable-ScheduledTask -InputObject $task | Out-Null }
    # Stop the tray before either the task instance or a standalone kernel.
    foreach ($p in @(Get-LinkgateProcesses $InstallDir 'linkgate-tray')) { Stop-LinkgateProcess $p }
    if ($null -ne $task) {
        # Disabled can mask running instances; wait for Task Scheduler before replacing the binaries.
        $registered = Get-LinkgateRegisteredTask
        if ($registered.GetInstances(0).Count -gt 0) {
            Stop-ScheduledTask -InputObject $task
            $deadline = [DateTime]::UtcNow.AddSeconds(10)
            while ($registered.GetInstances(0).Count -gt 0) {
                if ([DateTime]::UtcNow -ge $deadline) { throw '旧 Linkgate 计划任务未停止，停止安装。' }
                Start-Sleep -Milliseconds 100
            }
        }
    }
    # 托盘先停，再停内核，避免把内核重新拉起。
    foreach ($p in @(Get-LinkgateProcesses $InstallDir 'linkgate')) { Stop-LinkgateProcess $p }
    if ($RemoveTask -and $null -ne $task) {
        Unregister-ScheduledTask -InputObject $task -Confirm:$false
    }
}

function Get-LinkgateComparableTaskXml([xml]$Xml) {
    # Disabling the trigger is our only allowed mutation to a task still present at rollback.
    $enabled = $Xml.SelectSingleNode('/*[local-name()="Task"]/*[local-name()="Settings"]/*[local-name()="Enabled"]')
    if ($null -ne $enabled) { $null = $enabled.ParentNode.RemoveChild($enabled) }
    return $Xml.OuterXml
}

function Restore-LinkgateSnapshot([string]$InstallDir, [string]$SnapshotDir) {
    $state = Read-LinkgateSnapshot $InstallDir $SnapshotDir
    $liveTask = Get-LinkgateTask $InstallDir
    if ($state.HadTask -and $null -ne $liveTask) {
        $originalXml = Get-Content -LiteralPath (Join-Path $SnapshotDir 'task.xml') -Raw
        $liveXml = Export-ScheduledTask -TaskName 'Linkgate' -TaskPath '\'
        if ((Get-LinkgateComparableTaskXml $originalXml) -cne (Get-LinkgateComparableTaskXml $liveXml)) {
            throw '快照后旧任务已变化，拒绝覆盖；请保留快照。'
        }
    }
    $strictConfig = if ($state.PSObject.Properties['RootStamp'] -and $state.RootStamp) { $state.Config } else { '' }
    Suspend-LinkgateStartupShortcut $InstallDir $SnapshotDir ('replaced-tray-' + [guid]::NewGuid().ToString('N') + '.lnk') -Config $strictConfig
    Stop-LinkgateInstallation $InstallDir -RemoveTask:(-not $state.HadTask)
    # 本轮新增文件归档到快照中，不删除用户配置、日志或令牌。
    $replaced = Join-Path $SnapshotDir ('replaced-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $replaced | Out-Null
    foreach ($name in $state.Files) {
        $destination = Join-Path $InstallDir $name
        if ($name -in $state.Present) {
            Copy-Item -LiteralPath (Join-Path $SnapshotDir $name) -Destination $destination -Force
        } elseif (Test-Path -LiteralPath $destination) {
            Move-Item -LiteralPath $destination -Destination (Join-Path $replaced $name)
        }
    }
    $shortcut = Get-LinkgateStartupShortcut
    if ($state.HadTask) {
        if ($null -eq $liveTask) {
            & schtasks.exe /Create /TN Linkgate /XML (Join-Path $SnapshotDir 'task.xml') /F | Out-Null
            if ($LASTEXITCODE -ne 0) { throw '旧任务 XML 恢复失败，快照已保留。' }
        }
        if ($state.TaskEnabled) { Enable-ScheduledTask -TaskName 'Linkgate' -TaskPath '\' | Out-Null }
        else { Disable-ScheduledTask -TaskName 'Linkgate' -TaskPath '\' | Out-Null }
        if ($state.TaskRunning) { Start-ScheduledTask -TaskName 'Linkgate' -TaskPath '\' }
    }
    $restoreViaTray = $state.PSObject.Properties['TraySupervised'] -and $state.TraySupervised -and $state.TrayRunning
    if ($state.KernelRunning -and -not $state.TaskRunning -and -not $restoreViaTray) {
        # 原来只有内核运行（或旧托盘不负责启动内核），不要额外启动一个托盘。
        Start-LinkgateSnapshotKernel $InstallDir $state.Config
    }
    if ($state.TrayRunning) {
        Start-Process -FilePath (Join-Path $InstallDir 'linkgate-tray.exe') -ArgumentList ('-config "' + $state.Config + '"') -WorkingDirectory $InstallDir
    }
    if ($state.HadShortcut) {
        Copy-Item -LiteralPath (Join-Path $SnapshotDir 'tray.lnk') -Destination $shortcut -Force
    }
    $deadline = [DateTime]::UtcNow.AddSeconds(10)
    do {
        $kernelRunning = (@(Get-LinkgateProcesses $InstallDir 'linkgate').Count -gt 0)
        $trayRunning = (@(Get-LinkgateProcesses $InstallDir 'linkgate-tray').Count -gt 0)
        if ($kernelRunning -eq [bool]$state.KernelRunning -and $trayRunning -eq [bool]$state.TrayRunning) { return }
        Start-Sleep -Milliseconds 200
    } while ([DateTime]::UtcNow -lt $deadline)
    throw '文件与启动项已恢复，但原进程运行状态未恢复；快照已保留。'
}
