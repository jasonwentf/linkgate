# Inno 隐藏执行桥：Prepare 只读预检；Configure 快照并提交；Launch 不回滚。
param(
    [ValidateSet('Discover', 'Preview', 'Prepare', 'Reserve', 'Configure', 'Rollback', 'Launch', 'Uninstall')][string]$Phase,
    [Parameter(Mandatory = $true)][string]$InstallDir,
    [string]$SnapshotDir,
    [string]$SourceDir = $PSScriptRoot,
    [string]$OptionsFile,
    [switch]$UpdateTransaction,
    [switch]$AllowCustomRoot,
    [string]$RootTicket,
    [string]$BoundRoot,
    [ValidateSet('true', 'false', 'keep')][string]$Autostart = 'keep',
    [ValidateSet('true', 'false')][string]$OpenPanel = 'false',
    [Parameter(Mandatory = $true)][string]$ErrorFile
)
function ConvertTo-InstallerArgument {
    param([string]$Value)
    if ($Value -and $Value -notmatch '[\s"]') { return $Value }
    $escaped = [regex]::Replace($Value, '(\\*)"', '$1$1\"')
    $escaped = [regex]::Replace($escaped, '(\\+)$', '$1$1')
    return '"' + $escaped + '"'
}

function Invoke-LinkgateInstallerCommand {
    param([string]$Binary, [string[]]$Arguments)
    # 不用 & exe 2>&1：PS5.1 + ErrorActionPreference=Stop 会把 stderr 当终止错误截断。
    $info = New-Object System.Diagnostics.ProcessStartInfo
    $info.FileName = $Binary
    $info.Arguments = ($Arguments | ForEach-Object { ConvertTo-InstallerArgument $_ }) -join ' '
    $info.UseShellExecute = $false
    $info.CreateNoWindow = $true
    $info.RedirectStandardOutput = $true
    $info.RedirectStandardError = $true
    $info.StandardOutputEncoding = [Text.Encoding]::UTF8
    $info.StandardErrorEncoding = [Text.Encoding]::UTF8
    $process = New-Object System.Diagnostics.Process
    $process.StartInfo = $info
    try {
        if (-not $process.Start()) { throw '无法启动 Linkgate 安装命令。' }
        $stdout = $process.StandardOutput.ReadToEndAsync()
        $stderr = $process.StandardError.ReadToEndAsync()
        $process.WaitForExit()
        $output = $stdout.GetAwaiter().GetResult() + $stderr.GetAwaiter().GetResult()
        if ($process.ExitCode -ne 0) { throw "Linkgate 退出码 $($process.ExitCode)：`n$output" }
        return $output
    } finally { $process.Dispose() }
}

function Save-InstallerError {
    param([string]$Message, [string]$TemporaryFile, [string]$InstallDir, [switch]$OutsideInstallDir)
    foreach ($entry in @(@{ Path = $env:LOCALAPPDATA; Label = '%LOCALAPPDATA%' }, @{ Path = $env:USERPROFILE; Label = '%USERPROFILE%' })) {
        if ($entry.Path) { $Message = [regex]::Replace($Message, [regex]::Escape($entry.Path), [string]$entry.Label, [Text.RegularExpressions.RegexOptions]::IgnoreCase) }
    }
    $name = [IO.Path]::GetFileName($TemporaryFile)
    $session = [IO.Path]::GetFileName([IO.Path]::GetDirectoryName($TemporaryFile))
    if ($session) { $name = $session + '-' + $name }
    $destinations = @(Join-Path (Join-Path $env:USERPROFILE '.linkgate\install-errors') $name)
    if (-not $OutsideInstallDir) { $destinations += Join-Path (Join-Path $InstallDir 'logs') $name }
    $written = $false
    foreach ($destination in $destinations) {
        try {
            New-Item -ItemType Directory -Path ([IO.Path]::GetDirectoryName($destination)) -Force | Out-Null
            $Message | Set-Content -LiteralPath $destination -Encoding UTF8
            $written = $true
        } catch { }
    }
    try { $Message | Set-Content -LiteralPath $TemporaryFile -Encoding UTF8 } catch { }
    if (-not $written) { [Console]::Error.WriteLine("持久诊断日志无法写入：`n$Message") }
}

function Resolve-InstallerAutostart {
    param([string]$InstallDir, [string]$Autostart)
    if ($Autostart -ne 'keep') { return $Autostart }

    $state = Get-LinkgateInstalledState $InstallDir
    if ($null -ne $state) {
        if (-not $state.PSObject.Properties['Autostart'] -or $state.Autostart -isnot [bool] -or
            -not $state.PSObject.Properties['Tray'] -or $state.Tray -isnot [bool]) {
            throw '无法读取旧版自启选项；请用交互向导重新选择。'
        }
        $oldAutostart = $state.Autostart
        $oldTray = $state.Tray
    } else {
        $task = Get-LinkgateTask $InstallDir
        $oldTray = Test-Path -LiteralPath (Get-LinkgateStartupShortcut)
        $oldAutostart = $oldTray -or ($null -ne $task -and $task.State -ne 'Disabled' -and @($task.Triggers | Where-Object {
            $null -ne $_ -and $_.Enabled -and $_.CimClass.CimClassName -eq 'MSFT_TaskLogonTrigger'
        }).Count -gt 0)
        if (-not $oldTray -and $null -eq $task -and -not (Test-Path -LiteralPath (Join-Path $InstallDir 'linkgate.exe'))) {
            return 'true' # 首次安装
        }
    }
    if ($oldAutostart -and -not $oldTray) {
        throw '登录自启需要托盘启动内核，不支持无托盘登录自启。请用交互向导重新选择，未修改旧安装。'
    }
    return $oldAutostart.ToString().ToLowerInvariant()
}

function Read-InstallerOptions([string]$Path) {
    $options = @{}
    foreach ($line in Get-Content -LiteralPath $Path) {
        if ($line -match '^(Config|Autostart|RootTicket|BoundRoot)=(.*)$') { $options[$Matches[1]] = $Matches[2] }
    }
    if (-not $options.Config -or $options.Autostart -notin @('true', 'false')) {
        throw '预检的安装选项无效，未继续安装。'
    }
    return $options
}

function Assert-LinkgateRegistration {
    param([string]$InstallDir, [hashtable]$Options)
    $state = Get-LinkgateInstalledState $InstallDir
    if ($null -eq $state -or $state.RegistrationMethod -cne 'tray-supervised' -or $state.Config -ne $Options.Config -or
        $state.Autostart -isnot [bool] -or $state.Autostart -ne ($Options.Autostart -eq 'true') -or
        $state.Tray -isnot [bool] -or -not $state.Tray -or
        $state.PSObject.Properties['LogonType'] -or $state.PSObject.Properties['RegistrationDiagnostic']) {
        throw '安装状态不符合托盘启动模型。'
    }
    if ($null -ne (Get-LinkgateTask $InstallDir)) { throw '旧 Linkgate 计划任务未清除。' }
    $shortcut = Get-LinkgateStartupShortcut
    if ((Test-Path -LiteralPath $shortcut) -ne ($Options.Autostart -eq 'true')) {
        throw '托盘启动快捷方式与登录自启设置不一致。'
    }
    if ($Options.Autostart -eq 'true') {
        $link = (New-Object -ComObject WScript.Shell).CreateShortcut($shortcut)
        if ($link.TargetPath -ne (Join-Path $InstallDir 'linkgate-tray.exe') -or
            $link.Arguments -cne ('-config "' + $Options.Config + '"')) {
            throw '托盘启动快捷方式的程序或配置路径错误。'
        }
    }
}

function Test-InstallerPreflight {
    param([string]$SourceDir, [string]$InstallDir, [string]$Config, [string]$Autostart, [string]$Identity, [switch]$Reserved)
    # 候选程序在临时目录运行；归属核验必须使用最终安装目录，不是候选程序路径。
    $preflightArgs = @(
        '-install', '-install-preflight', '-install-dir', $InstallDir, '-config', $Config,
        '-install-start=false', "-install-autostart=$Autostart", '-install-tray=true'
    )
    if ($Identity -and $Identity -ne 'default') {
        if ($Reserved) { $preflightArgs += @('-install-root-binding', $Identity) }
        else { $preflightArgs += @('-install-allow-custom-root', '-install-root-ticket', $Identity) }
    }
    $null = Invoke-LinkgateInstallerCommand (Join-Path $SourceDir 'linkgate.exe') $preflightArgs
}

function Test-InstallerFallbackUninstall([string]$InstallDir) {
    $task = Get-LinkgateTask $InstallDir
    Test-LinkgateOwnedShortcut $InstallDir
    if ($null -ne $task) {
        # 没有内核可执行核验：仅接受旧版发行物生成的、可无歧义识别的绝对配置路径。
        $config = Get-LinkgateConfig $InstallDir
        $arguments = [string]$task.Actions[0].Arguments
        $match = [regex]::Match($arguments, '^-config "((?:[A-Za-z]:[\\/]|[\\/]{2})[^"]+)"$')
        if (-not $match.Success -or $config -notmatch '^(?:[A-Za-z]:[\\/]|[\\/]{2})' -or
            [IO.Path]::GetFullPath($match.Groups[1].Value) -ne [IO.Path]::GetFullPath($config)) {
            throw '缺少 Linkgate 内核，无法核验旧任务的配置归属；未修改启动项或进程。'
        }
    }
    $names = "Name='linkgate.exe' OR Name='linkgate-tray.exe'"
    foreach ($process in Get-CimInstance Win32_Process -Filter $names) {
        if (-not $process.ExecutablePath -or $process.ExecutablePath -eq (Join-Path $InstallDir $process.Name)) {
            throw '缺少 Linkgate 内核，无法核验仍在运行的实例；请先手动退出，再卸载。'
        }
    }
}

function Invoke-InstallerRoot {
    param([string]$Action, [string]$Ticket = '')
    $rootArgs = @('-install', '-install-preflight', '-install-dir', $InstallDir, '-install-root-phase', $Action)
    if ($AllowCustomRoot -and -not $UpdateTransaction) { $rootArgs += '-install-allow-custom-root' }
    if ($Ticket) { $rootArgs += @('-install-root-ticket', $Ticket) }
    return (Invoke-LinkgateInstallerCommand (Join-Path $SourceDir 'linkgate.exe') $rootArgs).Trim()
}

function Assert-InstallerSnapshotPath([string]$InstallDir, [string]$SnapshotDir, [switch]$Existing) {
    # Only a direct child of the validated backups directory may be used.
    $parent = Join-Path $InstallDir 'backups'
    if ([IO.Path]::GetDirectoryName($SnapshotDir) -ne $parent -or (Split-Path -Leaf $SnapshotDir) -notmatch '^setup-[0-9-]+(?:-next)*$') {
        throw '快照路径与本次安装不匹配。'
    }
    foreach ($path in @($parent, $SnapshotDir)) {
        if (Test-Path -LiteralPath $path) {
            $item = Get-Item -LiteralPath $path -Force
            if (-not $item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
                throw '安装快照包含重解析点或类型冲突，未做修改。'
            }
        } elseif ($Existing) { throw '安装快照缺失，未做修改。' }
    }
    if ($Existing) {
        # Restoration only reads files produced by this transaction, never a link.
        foreach ($item in @(Get-ChildItem -LiteralPath $SnapshotDir -Force)) {
            if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw '安装快照包含重解析点，未恢复。' }
        }
    } elseif (Test-Path -LiteralPath $SnapshotDir) { throw '安装快照已存在，不会覆盖。' }
}

function Start-InstallerRollbackAttempt([string]$Path) {
    # CreateNew is also the cross-entry lock. Flush the marker before ANY
    # restore step can suspend startup, stop processes or copy back files.
    $marker = [IO.File]::Open($Path, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::Read)
    try {
        $marker.WriteByte(1)
        $marker.Flush($true)
    } finally { $marker.Dispose() }
}

function Invoke-InstallerRollbackOnce([string]$InstallDir, [string]$SnapshotDir, [string]$BoundRoot) {
    $done = Join-Path $SnapshotDir 'restored.txt'
    if (Test-Path -LiteralPath $done) { return }
    $attempt = Join-Path $SnapshotDir 'restore-attempted.txt'
    if (Test-Path -LiteralPath $attempt) { throw '自动恢复已尝试，禁止再次停机；请保留快照并手工修复。' }
    if ($BoundRoot -ne 'default') {
        $null = Invoke-InstallerRoot 'guard' $BoundRoot
        Assert-InstallerSnapshotPath $InstallDir $SnapshotDir -Existing
        $snapshot = Read-LinkgateSnapshot $InstallDir $SnapshotDir
        if (-not $snapshot.PSObject.Properties['RootStamp'] -or $snapshot.RootStamp -ne $BoundRoot) {
            throw '快照的卷或目录身份不一致，请保留快照并手工修复。'
        }
    }
    Start-InstallerRollbackAttempt $attempt
    Restore-LinkgateSnapshot $InstallDir $SnapshotDir
    'restored' | Set-Content -LiteralPath $done
}

$allowInstallDiagnostic = $false
try {
    [Console]::OutputEncoding = [Text.Encoding]::UTF8
    . (Join-Path $PSScriptRoot 'common.ps1')
    . (Join-Path $PSScriptRoot 'transaction.ps1')
    if ($UpdateTransaction) { . (Join-Path $PSScriptRoot 'update-functions.ps1') }
    $kernel = Join-Path $InstallDir 'linkgate.exe'
    if ($Phase -eq 'Discover') {
        $discovery = Invoke-InstallerRoot 'discover'
        if ($discovery -notmatch '^(fresh|registered)\|(.+)$') { throw '无法核验安装位置。' }
        @('[Discovery]', "State=$($Matches[1])", "Root=$($Matches[2])") | Set-Content -LiteralPath $OptionsFile -Encoding Unicode
        exit 0
    }
    if ($Phase -eq 'Uninstall') {
        # 唯一卸载入口：EXE 存在则检查返回码；缺失时按 SID/目录清启动项。
        if (Test-Path -LiteralPath $kernel) {
            $output = Invoke-LinkgateInstallerCommand $kernel @('-uninstall')
        } else {
            Test-InstallerFallbackUninstall $InstallDir
            Stop-LinkgateInstallation $InstallDir -RemoveTask
            $shortcut = Get-LinkgateStartupShortcut
            if (Test-Path -LiteralPath $shortcut) { Remove-Item -LiteralPath $shortcut }
        }
        exit 0
    }
    if ($Phase -eq 'Preview') {
        $ticket = Invoke-InstallerRoot 'inspect'
        $config = [IO.Path]::GetFullPath((Get-LinkgateConfig $InstallDir))
        @('[Install]', "Config=$config", "RootTicket=$ticket") | Set-Content -LiteralPath $OptionsFile -Encoding Unicode
        exit 0
    }
    if ($Phase -eq 'Prepare') {
        $ticket = Invoke-InstallerRoot 'inspect'
        if ($RootTicket -and $RootTicket -ne $ticket) { throw '选择后目录身份已变化，请取消并重新核验；不会换盘。' }
        $autostartChoice = Resolve-InstallerAutostart $InstallDir $Autostart
        $config = [IO.Path]::GetFullPath((Get-LinkgateConfig $InstallDir))
        if ($ticket -ne 'default' -and (Test-Path -LiteralPath (Join-Path $InstallDir 'install-state.json')) -and
            -not (Test-Path -LiteralPath $config -PathType Leaf)) { throw '已登记的配置文件缺失，不会重新生成配置或令牌。' }
        Test-InstallerPreflight $SourceDir $InstallDir $config $autostartChoice $ticket
        @('[Install]', "Config=$config", "Autostart=$autostartChoice", "RootTicket=$ticket") |
            Set-Content -LiteralPath $OptionsFile -Encoding Unicode
    } elseif ($Phase -eq 'Reserve') {
        $options = Read-InstallerOptions $OptionsFile
        if ($options.ContainsKey('RootTicket')) {
            $bound = Invoke-InstallerRoot 'reserve' $options.RootTicket
        } elseif ($InstallDir -ne (Get-LinkgateInstallDir) -or $AllowCustomRoot) {
            throw '缺少预检目录身份；未继续安装。'
        } else {
            # Legacy default-root callers still receive a fresh read-only check.
            $bound = Invoke-InstallerRoot 'inspect'
        }
        @('[Install]', "Config=$($options.Config)", "Autostart=$($options.Autostart)", "BoundRoot=$bound") |
            Set-Content -LiteralPath $OptionsFile -Encoding Unicode
    } elseif ($Phase -eq 'Rollback') {
        if (-not $BoundRoot) { throw '缺少本次提交身份，未执行恢复。' }
        Invoke-InstallerRollbackOnce $InstallDir $SnapshotDir $BoundRoot
    } elseif ($Phase -eq 'Configure') {
        $options = Read-InstallerOptions $OptionsFile
        if ($options.ContainsKey('BoundRoot') -and $options.BoundRoot -ne 'default') {
            $null = Invoke-InstallerRoot 'reserved' $options.BoundRoot
        }
        if ([IO.Path]::GetFullPath((Get-LinkgateConfig $InstallDir)) -ne $options.Config) {
            throw '预检后配置路径已变化，请重新运行安装器。'
        }
        # 在快照和回滚作用域之外复核。拒绝时不得触发任何停机或回滚动作。
        # Recheck even when called outside the wizard. The normal path was
        # reserved by ssInstall, which holds all custom path handles until exit.
        if ($options.ContainsKey('BoundRoot')) {
            $bound = $options.BoundRoot
        } elseif ($InstallDir -ne (Get-LinkgateInstallDir) -or $AllowCustomRoot) {
            throw '缺少预检目录身份；未继续安装。'
        } else {
            $bound = Invoke-InstallerRoot 'inspect'
        }
        Test-InstallerPreflight $SourceDir $InstallDir $options.Config $options.Autostart $bound -Reserved
        if ($bound -ne 'default') {
            Assert-InstallerSnapshotPath $InstallDir $SnapshotDir
            if ((Test-Path -LiteralPath (Join-Path $InstallDir 'install-state.json')) -and
                -not (Test-Path -LiteralPath $options.Config -PathType Leaf)) { throw '已登记配置缺失，未停止旧进程。' }
        }
        # 停机前采样原运行状态；安装器不由旧托盘发起或要求它提前退出。
        if ($UpdateTransaction) {
            Assert-LinkgateUpdateSnapshot $InstallDir $SnapshotDir $options.Config
        } else {
            $uninstallerBase = Invoke-InstallerRoot 'uninstaller' $bound
            $null = New-LinkgateSnapshot $InstallDir $SnapshotDir $options.Config -RootStamp $bound -UninstallerBase $uninstallerBase
        }
        $allowInstallDiagnostic = $bound -eq 'default'
        # ssInstall 在 Inno 自动复制前触发；此处显式复制 EXE，再交给 Inno 记录文件。
        $null = Invoke-InstallerRoot 'guard' $bound
        $strictShortcutConfig = if ($bound -ne 'default') { $options.Config } else { '' }
        Test-LinkgateOwnedShortcut $InstallDir $strictShortcutConfig
        if (-not $UpdateTransaction) { 'started' | Set-Content -LiteralPath (Join-Path $SnapshotDir 'mutation.txt') }
        try {
            Suspend-LinkgateStartupShortcut $InstallDir $SnapshotDir -Config $strictShortcutConfig
            Stop-LinkgateInstallation $InstallDir
            if ($UpdateTransaction) { Wait-LinkgateUpdateHandles $InstallDir }
            New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
            foreach ($name in @('linkgate.exe', 'linkgate-tray.exe')) {
                Copy-Item -LiteralPath (Join-Path $SourceDir $name) -Destination (Join-Path $InstallDir $name) -Force
            }
            # 旧任务只由 helper 停用，配置/端口通过校验后由内核安装命令注销。
            $installArgs = @('-install', '-config', $options.Config, '-install-start=false', "-install-autostart=$($options.Autostart)", '-install-tray=true')
            if ($bound -ne 'default') { $installArgs += @('-install-root-binding', $bound) }
            $output = Invoke-LinkgateInstallerCommand $kernel $installArgs
            Assert-LinkgateRegistration $InstallDir $options
            Move-LinkgateRetiredScripts $InstallDir $SnapshotDir
            if ($UpdateTransaction) {
                $targets = foreach ($name in @('linkgate.exe', 'linkgate-tray.exe')) {
                    $source = Join-Path $SourceDir $name
                    $installed = Join-Path $InstallDir $name
                    $hash = (Get-FileHash -LiteralPath $source -Algorithm SHA256).Hash.ToLowerInvariant()
                    if ((Get-FileHash -LiteralPath $installed -Algorithm SHA256).Hash.ToLowerInvariant() -cne $hash) {
                        throw '安装文件与候选包不一致。'
                    }
                    @{ name = $name; size = (Get-Item -LiteralPath $source).Length; sha256 = $hash }
                }
                $targets | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $SnapshotDir 'target.json') -Encoding UTF8
            }
        } catch {
            $failure = $_.Exception.Message
            if ($UpdateTransaction) { throw '更新安装失败；独立执行器将从离线快照核验并恢复。' }
            try { Invoke-InstallerRollbackOnce $InstallDir $SnapshotDir $bound } catch { throw "安装提交失败：$failure；恢复失败：$($_.Exception.Message)。快照：$SnapshotDir" }
            throw "安装提交失败，原任务、快捷方式、EXE、元数据及运行状态已恢复：$failure。快照：$SnapshotDir"
        }
    } else {
        $options = Read-InstallerOptions $OptionsFile
        if ($options.ContainsKey('BoundRoot') -and $options.BoundRoot -ne 'default') {
            $null = Invoke-InstallerRoot 'guard' $options.BoundRoot
        } else { $allowInstallDiagnostic = $true }
        $output = Invoke-LinkgateInstallerCommand $kernel @('-install', '-config', $options.Config, '-install-start=true', "-install-open-panel=$OpenPanel", "-install-autostart=$($options.Autostart)", '-install-tray=true')
        Assert-LinkgateRegistration $InstallDir $options
        if (@(Get-LinkgateProcesses $InstallDir 'linkgate-tray').Count -ne 1 -or
            @(Get-LinkgateProcesses $InstallDir 'linkgate').Count -gt 1) {
            throw '托盘首启后进程数量不正确，请查看托盘与内核日志。'
        }
    }
    exit 0
} catch {
    $message = $_.Exception.Message
    if ($Phase -in @('Discover', 'Preview')) {
        try { @('[Diagnostic]', ('Message=' + (($message -split '\r?\n' | Select-Object -Last 1).Trim()))) | Set-Content -LiteralPath $ErrorFile -Encoding Unicode } catch { }
    } else {
        Save-InstallerError $message $ErrorFile $InstallDir -OutsideInstallDir:(-not $allowInstallDiagnostic)
    }
    [Console]::Error.WriteLine($message)
    exit 1
}
