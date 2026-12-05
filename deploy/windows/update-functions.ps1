# Offline per-user update helpers. No download, elevation, or transaction phase writes.
function Get-LinkgateInnoKey {
    return 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{A50359EB-9D85-4AFA-9113-A36D12C825EC}_is1'
}

function Assert-LinkgateUpdateTask([string]$InstallDir, [string]$Config) {
    $task = Get-LinkgateTask $InstallDir
    if ($null -ne $task) {
        if ([string]$task.Actions[0].Arguments -cne ('-config "' + $Config + '"')) {
            throw '旧任务配置归属不一致，未做修改。'
        }
    }
}

function Assert-LinkgateUpdateFiles([string]$InstallDir) {
    foreach ($name in @('linkgate.exe', 'linkgate-tray.exe', 'install-state.json', 'common.ps1', 'transaction.ps1', 'setup-helper.ps1', 'unins000.exe', 'unins000.dat')) {
        $item = Get-Item -LiteralPath (Join-Path $InstallDir $name) -Force
        if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw '安装文件类型无法核验，未做修改。'
        }
    }
    if (@(Get-ChildItem -LiteralPath $InstallDir -Filter 'unins*.exe' -File).Count -ne 1) {
        throw 'Inno 卸载元数据归属不明确，未做修改。'
    }
}

function Get-LinkgateUpdateProcesses([string]$InstallDir) {
    $sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    $result = @()
    foreach ($name in @('linkgate.exe', 'linkgate-tray.exe')) {
        foreach ($p in @(Get-CimInstance Win32_Process -Filter ("Name='" + $name + "'"))) {
            if (-not $p.ExecutablePath -or $p.ExecutablePath -ne (Join-Path $InstallDir $name)) {
                throw '发现其他目录或无法核验的 Linkgate 实例，未做修改。'
            }
            $owner = Invoke-CimMethod -InputObject $p -MethodName GetOwnerSid
            if ($owner.ReturnValue -ne 0 -or $owner.Sid -ne $sid -or -not $p.CommandLine) {
                throw '无法核验实例的 SID 或配置参数，未做修改。'
            }
            $result += @{ PID = [int]$p.ProcessId; CommandLine = [string]$p.CommandLine }
        }
    }
    return $result
}

function Get-LinkgateUpdateInspection([string]$InstallDir, [string]$Config) {
    Assert-LinkgateUpdateFiles $InstallDir
    Assert-LinkgateUpdateTask $InstallDir $Config
    Test-LinkgateOwnedShortcut $InstallDir
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey((Get-LinkgateInnoKey))
    if ($null -eq $key) { throw '缺少当前用户 Inno 登记，未做修改。' }
    try {
        $location = [string]$key.GetValue('InstallLocation')
        $version = [string]$key.GetValue('DisplayVersion')
        $uninstaller = [string]$key.GetValue('UninstallString')
        if ($location.TrimEnd('\') -ne $InstallDir.TrimEnd('\') -or
            $uninstaller -cne ('"' + (Join-Path $InstallDir 'unins000.exe') + '"')) {
            throw 'Inno 登记目录或卸载程序不匹配，未做修改。'
        }
    } finally { $key.Dispose() }
    $state = Get-LinkgateInstalledState $InstallDir
    if ($null -eq $state -or -not $state.PSObject.Properties['Tray'] -or -not $state.Tray -or
        $state.Tray -isnot [bool] -or $state.Autostart -isnot [bool] -or $state.Config -ne $Config) {
        throw '便携版、无托盘安装或配置归属不一致，未做修改。'
    }
    $shortcut = Get-LinkgateStartupShortcut
    if ((Test-Path -LiteralPath $shortcut) -ne [bool]$state.Autostart) { throw '启动项与原安装选项不一致。' }
    if ($state.Autostart) {
        $link = (New-Object -ComObject WScript.Shell).CreateShortcut($shortcut)
        if ($link.Arguments -cne ('-config "' + $Config + '"')) { throw '启动项使用其他配置，未做修改。' }
    }
    return @{ InnoDir = $location; InnoVersion = $version; Config = $state.Config; HasTray = $state.Tray; Processes = @(Get-LinkgateUpdateProcesses $InstallDir) }
}

function New-LinkgateUpdateSnapshot([string]$InstallDir, [string]$SnapshotDir, [string]$Config, [string]$TokenFile) {
    $null = Get-LinkgateUpdateInspection $InstallDir $Config
    $state = New-LinkgateSnapshot $InstallDir $SnapshotDir $Config
    if (-not $state.KernelRunning -or -not $state.TrayRunning) { throw '自动更新要求原托盘与内核都在运行。' }
    foreach ($entry in @(@{ Source = $Config; Name = 'config.original' }, @{ Source = $TokenFile; Name = 'token.original' })) {
        $item = Get-Item -LiteralPath $entry.Source -Force
        if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw '配置或令牌文件类型不安全。' }
        Copy-Item -LiteralPath $entry.Source -Destination (Join-Path $SnapshotDir $entry.Name)
    }
    if (Test-Path -LiteralPath ($Config + '.bak')) { Copy-Item -LiteralPath ($Config + '.bak') -Destination (Join-Path $SnapshotDir 'config-backup.original') }
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey((Get-LinkgateInnoKey))
    try {
        $values = foreach ($name in $key.GetValueNames()) {
            @{ Name = $name; Kind = [int]$key.GetValueKind($name); Value = $key.GetValue($name, $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames) }
        }
        @{ Values = @($values); TokenFile = $TokenFile } | ConvertTo-Json -Depth 8 |
            Set-Content -LiteralPath (Join-Path $SnapshotDir 'inno.json') -Encoding UTF8
    } finally { $key.Dispose() }
    $programs = Join-Path ([Environment]::GetFolderPath('Programs')) 'Linkgate'
    foreach ($entry in @(@{ Name = 'Linkgate 托盘.lnk'; Backup = 'menu-tray.lnk' }, @{ Name = '卸载 Linkgate.lnk'; Backup = 'menu-uninstall.lnk' })) {
        $source = Join-Path $programs $entry.Name
        if (Test-Path -LiteralPath $source) { Copy-Item -LiteralPath $source -Destination (Join-Path $SnapshotDir $entry.Backup) }
    }
}

function Assert-LinkgateUpdateSnapshot([string]$InstallDir, [string]$SnapshotDir, [string]$Config) {
    $state = Read-LinkgateSnapshot $InstallDir $SnapshotDir
    if ($state.Config -ne $Config -or -not $state.KernelRunning -or -not $state.TrayRunning) { throw '更新快照与原配置或运行选项不一致。' }
    Assert-LinkgateUpdateTask $InstallDir $Config
    foreach ($name in @('linkgate.exe', 'linkgate-tray.exe', 'install-state.json')) {
        if ((Get-FileHash -LiteralPath (Join-Path $InstallDir $name)).Hash -cne (Get-FileHash -LiteralPath (Join-Path $SnapshotDir $name)).Hash) {
            throw '快照后安装文件已变化，未继续切换。'
        }
    }
    if ((Get-FileHash -LiteralPath $Config).Hash -cne (Get-FileHash -LiteralPath (Join-Path $SnapshotDir 'config.original')).Hash) {
        throw '快照后配置已变化，未继续切换。'
    }
    if (@(Get-LinkgateProcesses $InstallDir 'linkgate').Count -ne 1 -or @(Get-LinkgateProcesses $InstallDir 'linkgate-tray').Count -ne 1) {
        throw '快照后原进程状态已变化，未继续切换。'
    }
}

function Wait-LinkgateUpdateHandles([string]$InstallDir, [switch]$AllowMissing) {
    foreach ($name in @('linkgate.exe', 'linkgate-tray.exe', 'unins000.exe', 'unins000.dat')) {
        $path = Join-Path $InstallDir $name
        if ($AllowMissing -and -not (Test-Path -LiteralPath $path)) { continue }
        $file = $null
        try { $file = [IO.File]::Open($path, [IO.FileMode]::Open, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None) }
        catch { throw '安装文件仍被占用，拒绝覆盖。' }
        finally { if ($null -ne $file) { $file.Dispose() } }
    }
}

function Start-LinkgateUpdateRuntime([string]$InstallDir, [string]$SnapshotDir) {
    $state = Read-LinkgateSnapshot $InstallDir $SnapshotDir
    # One starter only; a tray-supervised kernel is never started twice.
    if ($state.TrayRunning) {
        if (@(Get-LinkgateProcesses $InstallDir 'linkgate-tray').Count -eq 0) {
            Start-Process -FilePath (Join-Path $InstallDir 'linkgate-tray.exe') -ArgumentList ('-config "' + $state.Config + '"') -WorkingDirectory $InstallDir
        }
    } elseif ($state.KernelRunning -and @(Get-LinkgateProcesses $InstallDir 'linkgate').Count -eq 0) {
        Start-LinkgateSnapshotKernel $InstallDir $state.Config
    }
}

function Restore-LinkgateUpdateSnapshot([string]$InstallDir, [string]$SnapshotDir) {
    $state = Read-LinkgateSnapshot $InstallDir $SnapshotDir
    Assert-LinkgateUpdateTask $InstallDir $state.Config
    $null = Get-LinkgateUpdateProcesses $InstallDir
    Test-LinkgateOwnedShortcut $InstallDir
    Stop-LinkgateInstallation $InstallDir
    Wait-LinkgateUpdateHandles $InstallDir -AllowMissing
    # Restore data and Inno metadata before Restore-LinkgateSnapshot starts any process.
    $metadata = Get-Content -LiteralPath (Join-Path $SnapshotDir 'inno.json') -Raw | ConvertFrom-Json
    Copy-Item -LiteralPath (Join-Path $SnapshotDir 'config.original') -Destination $state.Config -Force
    Copy-Item -LiteralPath (Join-Path $SnapshotDir 'token.original') -Destination $metadata.TokenFile -Force
    if (Test-Path -LiteralPath (Join-Path $SnapshotDir 'config-backup.original')) {
        Copy-Item -LiteralPath (Join-Path $SnapshotDir 'config-backup.original') -Destination ($state.Config + '.bak') -Force
    }
    $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey((Get-LinkgateInnoKey))
    try {
        foreach ($value in $metadata.Values) {
            $kind = [Microsoft.Win32.RegistryValueKind][int]$value.Kind
            $data = $value.Value
            if ($kind -eq [Microsoft.Win32.RegistryValueKind]::Binary) { $data = [byte[]]$data }
            if ($kind -eq [Microsoft.Win32.RegistryValueKind]::MultiString) { $data = [string[]]$data }
            if ($kind -eq [Microsoft.Win32.RegistryValueKind]::DWord) { $data = [int]$data }
            if ($kind -eq [Microsoft.Win32.RegistryValueKind]::QWord) { $data = [long]$data }
            $key.SetValue([string]$value.Name, $data, $kind)
        }
        $key.Flush()
    } finally { $key.Dispose() }
    foreach ($name in @('unins000.exe', 'unins000.dat', 'unins000.msg', 'update-functions.ps1')) {
        if (Test-Path -LiteralPath (Join-Path $SnapshotDir $name)) {
            Copy-Item -LiteralPath (Join-Path $SnapshotDir $name) -Destination (Join-Path $InstallDir $name) -Force
        }
    }
    $programs = Join-Path ([Environment]::GetFolderPath('Programs')) 'Linkgate'
    foreach ($entry in @(@{ Name = 'Linkgate 托盘.lnk'; Backup = 'menu-tray.lnk' }, @{ Name = '卸载 Linkgate.lnk'; Backup = 'menu-uninstall.lnk' })) {
        if (Test-Path -LiteralPath (Join-Path $SnapshotDir $entry.Backup)) {
            New-Item -ItemType Directory -Path $programs -Force | Out-Null
            Copy-Item -LiteralPath (Join-Path $SnapshotDir $entry.Backup) -Destination (Join-Path $programs $entry.Name) -Force
        }
    }
    Restore-LinkgateSnapshot $InstallDir $SnapshotDir
}

function Test-LinkgateOriginalRegistration([string]$InstallDir, [string]$SnapshotDir) {
    $state = Read-LinkgateSnapshot $InstallDir $SnapshotDir
    $saved = Get-Content -LiteralPath (Join-Path $SnapshotDir 'inno.json') -Raw | ConvertFrom-Json
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey((Get-LinkgateInnoKey))
    if ($null -eq $key) { return $false }
    try {
        foreach ($value in $saved.Values) {
            if ([int]$key.GetValueKind($value.Name) -ne [int]$value.Kind) { return $false }
            $current = $key.GetValue($value.Name, $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
            if (($current | ConvertTo-Json -Compress) -cne ($value.Value | ConvertTo-Json -Compress)) { return $false }
        }
    } finally { $key.Dispose() }
    $task = Get-LinkgateTask $InstallDir
    if (($null -ne $task) -ne [bool]$state.HadTask) { return $false }
    if ($state.HadTask) {
        if ((Get-LinkgateComparableTaskXml (Export-ScheduledTask -TaskName 'Linkgate' -TaskPath '\')) -cne
            (Get-LinkgateComparableTaskXml (Get-Content -LiteralPath (Join-Path $SnapshotDir 'task.xml') -Raw)) -or
            ($task.State -ne 'Disabled') -ne [bool]$state.TaskEnabled -or
            ((Get-LinkgateRegisteredTask).GetInstances(0).Count -gt 0) -ne [bool]$state.TaskRunning) { return $false }
    }
    $shortcut = Get-LinkgateStartupShortcut
    if ((Test-Path -LiteralPath $shortcut) -ne [bool]$state.HadShortcut) { return $false }
    if ($state.HadShortcut -and (Get-FileHash -LiteralPath $shortcut).Hash -cne
        (Get-FileHash -LiteralPath (Join-Path $SnapshotDir 'tray.lnk')).Hash) { return $false }
    return $true
}
