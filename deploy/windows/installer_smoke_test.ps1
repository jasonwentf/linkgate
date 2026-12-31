# 真安装 E2E：仅在临时 GitHub Windows runner 运行；登录触发、标准账号和无黑框另需真机验证。
param([Parameter(Mandatory = $true)][string]$Installer)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if ($env:GITHUB_ACTIONS -ne 'true' -or $env:RUNNER_OS -ne 'Windows') {
    throw '此测试只能在临时 GitHub Windows runner 上执行。'
}
. (Join-Path $PSScriptRoot 'common.ps1')
$Installer = (Resolve-Path -LiteralPath $Installer).Path
$installDir = Get-LinkgateInstallDir
$configDir = Join-Path $env:USERPROFILE '.linkgate'
$config = Join-Path $configDir 'config.yaml'
$tokenPath = Join-Path $configDir 'admin.token'
$stateFile = Join-Path $installDir 'install-state.json'
$kernel = Join-Path $installDir 'linkgate.exe'
$tray = Join-Path $installDir 'linkgate-tray.exe'
$startup = Join-Path ([Environment]::GetFolderPath('Startup')) 'Linkgate Tray.lnk'
if ((Test-Path -LiteralPath $installDir) -or (Test-Path -LiteralPath $configDir) -or
    (Test-Path -LiteralPath $startup) -or $null -ne (Get-LinkgateTask $installDir) -or
    @(Get-Process -Name 'linkgate', 'linkgate-tray' -ErrorAction SilentlyContinue).Count -gt 0) {
    throw 'Runner 存在旧 Linkgate 状态，拒绝覆盖或清理未知安装。'
}
$listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 8766)
try { $listener.Start() } finally { $listener.Stop() }
$logDir = Join-Path $env:RUNNER_TEMP ('linkgate-installer-smoke-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $logDir | Out-Null
if ($env:GITHUB_OUTPUT) { "logs=$logDir" >> $env:GITHUB_OUTPUT }

function Invoke-TestSetup([string]$Name, [string]$Tasks = '', [bool]$ExpectFailure = $false) {
    $log = Join-Path $logDir ($Name + '.log')
    $arguments = '/VERYSILENT /NORESTART /SUPPRESSMSGBOXES /LOG="' + $log + '"'
    if ($Tasks) { $arguments += ' ' + $Tasks }
    $process = Start-Process -FilePath $Installer -ArgumentList $arguments -PassThru
    if (-not $process.WaitForExit(180000)) { throw "静默安装超时。Inno 日志：$log" }
    if (($process.ExitCode -ne 0) -ne $ExpectFailure) {
        throw "静默安装退出码 $($process.ExitCode)，期望失败=$ExpectFailure。Inno 日志：$log"
    }
    return $log
}

function Assert-PrepareRejection([string]$Log, [string]$Pattern) {
    if (Select-String -LiteralPath $Log -Pattern $Pattern -Quiet) { return }
    $persistent = Get-ChildItem -LiteralPath (Join-Path $configDir 'install-errors') -Filter '*-linkgate-prepare-error.log' -File |
        Sort-Object LastWriteTimeUtc -Descending | Select-Object -First 1
    if ($null -eq $persistent -or -not (Select-String -LiteralPath $persistent.FullName -Pattern $Pattern -Quiet)) {
        throw "未在只读预检中找到预期的拒绝原因。Inno 日志：$Log"
    }
}

function Get-TestInstallationFingerprint([string]$OtherConfig) {
    $task = Get-LinkgateTask $installDir
    if ($null -eq $task) { throw '冲突测试的旧任务消失。' }
    $files = @(Get-ChildItem -LiteralPath $installDir -File | Sort-Object Name | ForEach-Object FullName) +
        @($startup, $config, $OtherConfig, $tokenPath)
    $fileState = foreach ($path in $files) {
        $file = Get-Item -LiteralPath $path
        "$($file.Name):$($file.LastWriteTimeUtc.Ticks):$((Get-FileHash -LiteralPath $path).Hash)"
    }
    $processState = foreach ($name in @('linkgate', 'linkgate-tray')) {
        foreach ($p in @(Get-LinkgateProcesses $installDir $name | Sort-Object Id)) {
            "${name}:$($p.Id):$($p.StartTime.ToUniversalTime().Ticks)"
        }
    }
    $snapshots = @(Get-ChildItem -LiteralPath (Join-Path $installDir 'backups') -Directory | Sort-Object Name | ForEach-Object Name)
    return (@{
        TaskState = [string]$task.State; TaskXml = (Export-ScheduledTask -TaskName 'Linkgate' -TaskPath '\')
        Processes = @($processState); Files = @($fileState); Snapshots = $snapshots
    } | ConvertTo-Json -Compress)
}

function Assert-InstallationUntouched([string]$Original, [string]$OtherConfig) {
    # JSON key order is not part of the contract. PID + start time also detects a restart.
    $before = $Original | ConvertFrom-Json
    $after = Get-TestInstallationFingerprint $OtherConfig | ConvertFrom-Json
    foreach ($name in @('TaskState', 'TaskXml', 'Processes', 'Files', 'Snapshots')) {
        if (($before.$name -join "`n") -cne ($after.$name -join "`n")) {
            throw "预检拒绝前已改变安装状态：$name。"
        }
    }
}

function Assert-DirectUninstallRejected([string]$Name, [string]$Original, [string]$OtherConfig, [string]$Pattern) {
    $stderr = Join-Path $logDir ($Name + '-stderr.log')
    $stdout = Join-Path $logDir ($Name + '-stdout.log')
    $p = Start-Process -FilePath $kernel -ArgumentList '-uninstall' -PassThru -RedirectStandardError $stderr -RedirectStandardOutput $stdout
    if (-not $p.WaitForExit(60000) -or $p.ExitCode -eq 0 -or
        -not (Select-String -LiteralPath $stderr, $stdout -Pattern $Pattern -Quiet)) {
        throw "卸载未以预期原因拒绝冲突实例：$Name。"
    }
    Assert-InstallationUntouched $Original $OtherConfig
}

function Stop-TestInstallation {
    if (Test-Path -LiteralPath $installDir) {
        $uninstallers = @(Get-ChildItem -LiteralPath $installDir -Filter 'unins*.exe' -File)
        if ($uninstallers.Count -eq 1) {
            $p = Start-Process -FilePath $uninstallers[0].FullName -ArgumentList '/VERYSILENT /NORESTART /SUPPRESSMSGBOXES' -PassThru
            if (-not $p.WaitForExit(60000) -or $p.ExitCode -ne 0) { throw 'Inno 卸载失败。' }
        } elseif (Test-Path -LiteralPath $kernel) {
            $output = & $kernel -uninstall 2>&1
            if ($LASTEXITCODE -ne 0) { throw ('测试安装清理失败：' + ($output -join "`n")) }
        }
    }
    if ($null -ne (Get-LinkgateTask $installDir) -or (Test-Path -LiteralPath $startup) -or
        @(Get-LinkgateProcesses $installDir 'linkgate').Count -gt 0 -or
        @(Get-LinkgateProcesses $installDir 'linkgate-tray').Count -gt 0 -or (Test-Path -LiteralPath $kernel)) {
        throw '卸载后仍有计划任务、托盘启动项、程序文件或进程。'
    }
}

function Assert-SilentInstallation([bool]$Autostart) {
    $state = Get-Content -LiteralPath $stateFile -Raw | ConvertFrom-Json
    $fields = @($state.PSObject.Properties.Name | Sort-Object)
    if (($fields -join ',') -cne 'Autostart,Config,RegistrationMethod,Tray' -or
        $state.RegistrationMethod -cne 'tray-supervised' -or $state.Autostart -isnot [bool] -or
        $state.Autostart -ne $Autostart -or $state.Tray -isnot [bool] -or -not $state.Tray) {
        throw '静默任务选择与托盘安装元数据不一致。'
    }
    if ($state.Config -ne $config -or -not (Test-Path -LiteralPath $config)) { throw '未保留当前用户的默认配置。' }
    if ($null -ne (Get-LinkgateTask $installDir)) { throw '新安装不得注册或保留 Linkgate 计划任务。' }
    if ((Test-Path -LiteralPath $startup) -ne $Autostart) { throw '托盘 Startup 快捷方式不符合登录自启设置。' }
    if ($Autostart) {
        $ws = New-Object -ComObject WScript.Shell
        $shortcut = $ws.CreateShortcut($startup)
        if ($shortcut.TargetPath -ne $tray -or $shortcut.Arguments -ne ('-config "' + $config + '"')) { throw '托盘启动项的路径或配置参数错误。' }
    }
    # 取消登录自启不取消静默安装后首次启动；两种选择都应只有一个托盘/内核。
    $deadline = [DateTime]::UtcNow.AddSeconds(30)
    do {
        $kernels = @(Get-LinkgateProcesses $installDir 'linkgate')
        $trays = @(Get-LinkgateProcesses $installDir 'linkgate-tray')
        $healthy = $false
        try {
            $response = Invoke-WebRequest -UseBasicParsing -Uri 'http://127.0.0.1:8766/__linkgate/v1/health' -TimeoutSec 2
            $healthy = $response.StatusCode -eq 200
        } catch { }
        if ($kernels.Count -eq 1 -and $trays.Count -eq 1 -and $healthy) {
            if ($kernels[0].SessionId -ne $trays[0].SessionId -or $kernels[0].MainWindowHandle -ne [IntPtr]::Zero) {
                throw '内核和托盘不在同一会话，或内核存在主窗口。'
            }
            return
        }
        Start-Sleep -Milliseconds 200
    } while ([DateTime]::UtcNow -lt $deadline)
    throw '静默安装后未达到单内核、单托盘且健康的状态。'
}

$cleanupNeeded = $true
try {
    $otherRoot = Join-Path $logDir '非默认 Programs'
    $log = Invoke-TestSetup 'reject-explicit-nondefault-silent' ('/DIR="' + $otherRoot + '"') $true
    if (-not (Select-String -LiteralPath $log -Pattern '不适用静默或一键安装' -Quiet) -or
        (Test-Path -LiteralPath $otherRoot) -or (Test-Path -LiteralPath $installDir) -or (Test-Path -LiteralPath $startup)) {
        throw '静默 /DIR 被回退或修改了安装文件及启动项。'
    }
    $null = Invoke-TestSetup 'defaults'
    Assert-SilentInstallation $true
    '# installer-smoke-preserve-config' | Add-Content -LiteralPath $config -Encoding UTF8
    $configHash = (Get-FileHash -LiteralPath $config).Hash
    $tokenHash = (Get-FileHash -LiteralPath $tokenPath).Hash

    foreach ($case in @(
        @{ Name = 'no-tasks'; Tasks = '/TASKS=""'; Autostart = $false },
        @{ Name = 'preserve-disabled-on-reinstall'; Tasks = ''; Autostart = $false },
        @{ Name = 'ignore-old-tray-token'; Tasks = '/TASKS=tray'; Autostart = $false },
        @{ Name = 'autostart-only-now-includes-tray'; Tasks = '/TASKS=autostart'; Autostart = $true },
        @{ Name = 'ignore-old-no-tray-token'; Tasks = '/MERGETASKS=!tray'; Autostart = $true },
        @{ Name = 'merge-no-autostart'; Tasks = '/MERGETASKS=!autostart'; Autostart = $false }
    )) {
        $null = Invoke-TestSetup $case.Name $case.Tasks
        Assert-SilentInstallation $case.Autostart
        Write-Host "PASS: $($case.Name)"
    }

    # 造一个本 SID、同路径、同配置的旧版迁移场景；不可映射的选项不得静默改写。
    @{ Config = $config; Autostart = $true; Tray = $false } | ConvertTo-Json | Set-Content -LiteralPath $stateFile -Encoding UTF8
    $stateHash = (Get-FileHash -LiteralPath $stateFile).Hash
    $oldKernelId = @(Get-LinkgateProcesses $installDir 'linkgate')[0].Id
    $oldTrayId = @(Get-LinkgateProcesses $installDir 'linkgate-tray')[0].Id
    $sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    $action = New-ScheduledTaskAction -Execute $kernel -Argument ('-config "' + $config + '"') -WorkingDirectory $installDir
    $trigger = New-ScheduledTaskTrigger -AtLogOn
    $principal = New-ScheduledTaskPrincipal -UserId $sid -LogonType Interactive
    Register-ScheduledTask -TaskName 'Linkgate' -TaskPath '\' -Action $action -Trigger $trigger -Principal $principal | Out-Null
    $log = Invoke-TestSetup 'reject-unmappable-legacy-autostart' '' $true
    Assert-PrepareRejection $log '不支持无托盘登录自启'
    if ((Get-FileHash -LiteralPath $stateFile).Hash -ne $stateHash -or (Test-Path -LiteralPath $startup) -or
        (Get-LinkgateTask $installDir).State -ne 'Ready' -or
        @(Get-LinkgateProcesses $installDir 'linkgate')[0].Id -ne $oldKernelId -or
        @(Get-LinkgateProcesses $installDir 'linkgate-tray')[0].Id -ne $oldTrayId) {
        throw '拒绝迁移前修改了旧安装或运行状态。'
    }
    $null = Invoke-TestSetup 'explicit-legacy-migration' '/TASKS=autostart'
    Assert-SilentInstallation $true

    # Task mismatch alone: metadata and live process still use A, only the owned legacy task points to B.
    $otherConfig = Join-Path $logDir 'alternate 配置 B.yaml'
    Copy-Item -LiteralPath $config -Destination $otherConfig
    $otherAction = New-ScheduledTaskAction -Execute $kernel -Argument ('-config "' + $otherConfig + '"') -WorkingDirectory $installDir
    Register-ScheduledTask -TaskName 'Linkgate' -TaskPath '\' -Action $otherAction -Trigger $trigger -Principal $principal | Out-Null
    $before = Get-TestInstallationFingerprint $otherConfig
    $log = Invoke-TestSetup 'reject-owned-task-config-mismatch' '/TASKS=autostart' $true
    Assert-PrepareRejection $log '计划任务.*配置'
    Assert-InstallationUntouched $before $otherConfig
    Assert-DirectUninstallRejected 'uninstall-owned-task-config-mismatch' $before $otherConfig '计划任务.*配置'

    # Process mismatch alone: metadata and the task use A, but the same SID and installed EXE now run B.
    $null = Set-ScheduledTask -TaskName 'Linkgate' -TaskPath '\' -Action $action
    Stop-LinkgateProcess (@(Get-LinkgateProcesses $installDir 'linkgate')[0])
    $alternate = Start-Process -FilePath $kernel -ArgumentList ('-config "' + $otherConfig + '"') -WorkingDirectory $installDir -WindowStyle Hidden -PassThru
    try {
        $deadline = [DateTime]::UtcNow.AddSeconds(20)
        $healthy = $false
        do {
            if ($alternate.HasExited) { throw '配置 B 的测试内核提前退出。' }
            try {
                $response = Invoke-WebRequest -UseBasicParsing -Uri 'http://127.0.0.1:8766/__linkgate/v1/health' -TimeoutSec 2
                $healthy = $response.StatusCode -eq 200
            } catch { Start-Sleep -Milliseconds 200 }
        } until ($healthy -or [DateTime]::UtcNow -ge $deadline)
        $live = @(Get-LinkgateProcesses $installDir 'linkgate')
        $cim = Get-CimInstance Win32_Process -Filter ('ProcessId=' + $alternate.Id)
        $owner = Invoke-CimMethod -InputObject $cim -MethodName GetOwnerSid
        if (-not $healthy -or $live.Count -ne 1 -or $live[0].Id -ne $alternate.Id -or
            $owner.ReturnValue -ne 0 -or $owner.Sid -ne $sid) {
            throw '未能建立同 SID、同程序、不同配置的健康活实例。'
        }
        $before = Get-TestInstallationFingerprint $otherConfig
        $log = Invoke-TestSetup 'reject-live-instance-config-mismatch' '/TASKS=autostart' $true
        Assert-PrepareRejection $log '内核.*配置'
        Assert-InstallationUntouched $before $otherConfig

        # Bypass Prepare to simulate a conflict appearing between wizard preflight and Configure.
        $options = Join-Path $logDir 'configure-options.ini'
        @('[Install]', "Config=$config", 'Autostart=true') | Set-Content -LiteralPath $options -Encoding Unicode
        $candidateDir = Join-Path $logDir 'candidate'
        New-Item -ItemType Directory -Path $candidateDir | Out-Null
        Copy-Item -LiteralPath $kernel -Destination $candidateDir
        $snapshot = Join-Path (Join-Path $installDir 'backups') 'must-not-be-created'
        $configureError = Join-Path $logDir 'configure-ownership-error.log'
        $helper = Join-Path $installDir 'setup-helper.ps1'
        $powershell51 = (Get-Command powershell.exe).Source
        $arguments = '-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "' + $helper +
            '" -Phase Configure -InstallDir "' + $installDir + '" -SourceDir "' + $candidateDir +
            '" -OptionsFile "' + $options + '" -SnapshotDir "' + $snapshot + '" -ErrorFile "' + $configureError + '"'
        $configure = Start-Process -FilePath $powershell51 -ArgumentList $arguments -PassThru
        if (-not $configure.WaitForExit(60000) -or $configure.ExitCode -eq 0 -or (Test-Path -LiteralPath $snapshot) -or
            -not (Select-String -LiteralPath $configureError -Pattern '内核.*配置' -Quiet)) {
            throw 'Configure 未在快照与停机前独立拒绝配置冲突。'
        }
        Assert-InstallationUntouched $before $otherConfig
        Assert-DirectUninstallRejected 'uninstall-live-instance-config-mismatch' $before $otherConfig '内核.*配置'
    } finally {
        if (-not $alternate.HasExited) { Stop-LinkgateProcess $alternate }
        $alternate.Dispose()
    }

    Stop-TestInstallation
    $cleanupNeeded = $false
    if ((Get-FileHash -LiteralPath $config).Hash -ne $configHash -or (Get-FileHash -LiteralPath $tokenPath).Hash -ne $tokenHash) {
        throw '覆盖安装、迁移或卸载改写了配置或令牌。'
    }
} finally {
    if ($cleanupNeeded) {
        try { Stop-TestInstallation } catch { Write-Warning $_.Exception.Message }
    }
}
Write-Host 'PASS: fresh install, task overrides, reinstall, guarded legacy migration, health, and uninstall. Configuration and logs retained on the disposable runner.'
