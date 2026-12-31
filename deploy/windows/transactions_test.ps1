# 纯快照/恢复测试：仅写随机临时目录，所有计划任务/进程/SID/启动目录均为 mock。
param()
. (Join-Path $PSScriptRoot 'common.ps1')
. (Join-Path $PSScriptRoot 'transaction.ps1')
$testSid = 'S-1-5-21-test-only'
$identity = '[System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value'
foreach ($file in @('common.ps1', 'transaction.ps1')) {
    $tokens = $null
    $errors = $null
    $ast = [Management.Automation.Language.Parser]::ParseFile((Join-Path $PSScriptRoot $file), [ref]$tokens, [ref]$errors)
    if ($errors.Count -gt 0) { throw ($errors | Out-String) }
    $names = if ($file -eq 'common.ps1') { 'Get-LinkgateTask' } else { 'New-LinkgateSnapshot', 'Read-LinkgateSnapshot' }
    foreach ($name in $names) {
        $nodes = @($ast.FindAll({ param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq $name }, $false))
        if ($nodes.Count -ne 1 -or -not $nodes[0].Extent.Text.Contains($identity)) { throw "Cannot mock the SID for $name." }
        # Preserve signature/defaults; replace only Windows identity lookup.
        . ([scriptblock]::Create($nodes[0].Extent.Text.Replace($identity, '$testSid')))
    }
}
$root = Join-Path ([IO.Path]::GetTempPath()) ('linkgate-transaction-test-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $root | Out-Null
$script:events = [Collections.Generic.List[string]]::new()
function Get-ScheduledTask { return $script:task }
function Get-LinkgateStartupShortcut { return $script:shortcut }
function Test-LinkgateOwnedShortcut { param($InstallDir); if ($script:foreignShortcut) { throw 'foreign shortcut' } }
function Get-LinkgateProcesses {
    param($InstallDir, $Name)
    $running = if ($Name -eq 'linkgate') { $script:kernelRunning } else { $script:trayRunning }
    if ($running) { return @([PSCustomObject]@{ Name = $Name; Id = 123 }) }
    return @()
}
function Stop-LinkgateProcess {
    param($Process)
    $script:events.Add('stop:' + $Process.Name)
    if ($Process.Name -eq 'linkgate') { $script:kernelRunning = $false } else { $script:trayRunning = $false }
}
function Enable-ScheduledTask { $script:events.Add('enable'); $script:task.State = 'Ready' }
function Disable-ScheduledTask { $script:events.Add('disable'); $script:task.State = 'Disabled' }
function Stop-ScheduledTask { $script:events.Add('stop-task'); $script:kernelRunning = $false; $script:taskRunning = $false }
function Unregister-ScheduledTask { $script:events.Add('unregister'); $script:task = $null }
function Start-ScheduledTask { $script:events.Add('start-task'); $script:task.State = 'Running'; $script:kernelRunning = $true; $script:taskRunning = $true }
function Get-LinkgateRegisteredTask {
    return [PSCustomObject]@{} | Add-Member -MemberType ScriptMethod -Name GetInstances -Value {
        return @{ Count = [int]$script:taskRunning }
    } -PassThru
}
function Start-LinkgateSnapshotKernel { $script:events.Add('start:linkgate.exe'); $script:kernelRunning = $true }
function Start-Process {
    param($FilePath, $ArgumentList, $WorkingDirectory)
    if ([IO.Path]::GetFileName($FilePath) -ne 'linkgate-tray.exe') { throw 'Expected a tray startup.' }
    $script:events.Add('start:linkgate-tray.exe')
    $script:trayRunning = $true
    if ($script:trayStartsKernel) { $script:kernelRunning = $true }
}
function Export-ScheduledTask {
    $command = [Security.SecurityElement]::Escape((Join-Path $script:install 'linkgate.exe'))
    return "<Task><Principals><Principal><UserId>$testSid</UserId><LogonType>$($script:task.LogonType)</LogonType></Principal></Principals><Actions><Exec><Command>$command</Command></Exec></Actions></Task>"
}
function schtasks.exe {
    $index = [array]::IndexOf($args, '/XML')
    $xml = [xml](Get-Content -LiteralPath $args[$index + 1] -Raw)
    $script:events.Add('register:' + $xml.Task.Principals.Principal.LogonType)
    $script:task = [PSCustomObject]@{ State = 'Ready'; LogonType = [string]$xml.Task.Principals.Principal.LogonType; Principal = [PSCustomObject]@{ UserId = $testSid }; Actions = @([PSCustomObject]@{ Execute = [string]$xml.Task.Actions.Exec.Command }) }
    $global:LASTEXITCODE = 0
}
function Set-Fixture([string]$Name, [string]$TaskState, [bool]$WithShortcut) {
    $script:install = Join-Path $root $Name
    New-Item -ItemType Directory -Path $script:install | Out-Null
    $script:shortcut = Join-Path $root ($Name + '-startup.lnk')
    $script:foreignShortcut = $false
    $script:events.Clear()
    $script:taskRunning = $TaskState -eq 'Running'
    $script:kernelRunning = $script:taskRunning
    $script:trayStartsKernel = $false
    $script:trayRunning = $TaskState -eq 'Running'
    $script:task = $null
    if ($TaskState) {
        $script:task = [PSCustomObject]@{ State = $TaskState; LogonType = 'Interactive'; Principal = [PSCustomObject]@{ UserId = $testSid }; Actions = @([PSCustomObject]@{ Execute = (Join-Path $script:install 'linkgate.exe') }) }
        foreach ($file in @('linkgate.exe', 'linkgate-tray.exe', 'update.bat')) { 'original-' + $file | Set-Content -LiteralPath (Join-Path $script:install $file) }
        '{"Config":"old.yaml","Autostart":true,"Tray":true}' | Set-Content -LiteralPath (Join-Path $script:install 'install-state.json')
    }
    if ($WithShortcut) { 'original-shortcut' | Set-Content -LiteralPath $script:shortcut }
}
foreach ($taskState in @('Running', 'Disabled', 'Ready')) {
    Set-Fixture $taskState $taskState ($taskState -eq 'Running')
    $snapshot = Join-Path $root ($taskState + '-snapshot')
    $config = Join-Path $root 'custom config.yaml'
    $null = New-LinkgateSnapshot $script:install $snapshot $config
    if ($script:events.Count -ne 0) { throw 'Snapshot changed running state.' }
    Suspend-LinkgateStartupShortcut $script:install $snapshot
    Stop-LinkgateInstallation $script:install
    if ($null -eq $script:task -or $script:task.State -ne 'Disabled' -or (Test-Path -LiteralPath $script:shortcut)) {
        throw 'Configure did not suspend the legacy triggers while preserving the task for -install.'
    }
    if ($taskState -eq 'Running' -and ($script:events -join ',') -ne 'disable,stop:linkgate-tray,stop-task') {
        throw 'Scheduled task/worker shutdown order is incorrect.'
    }
    Move-LinkgateRetiredScripts $script:install $snapshot
    if ((Test-Path -LiteralPath (Join-Path $script:install 'update.bat')) -or
        -not (Test-Path -LiteralPath (Join-Path $snapshot 'retired-update.bat'))) { throw 'Retired update wrapper was not archived.' }
    $before = [IO.File]::ReadAllBytes((Join-Path $script:install 'install-state.json'))
    foreach ($file in @('linkgate.exe', 'linkgate-tray.exe', 'install-state.json')) { 'new-' + $file | Set-Content -LiteralPath (Join-Path $script:install $file) }
    'new-shortcut' | Set-Content -LiteralPath $script:shortcut
    # Some failures occur before -install unregisters the task; avoid re-registering it then.
    if ($taskState -ne 'Ready') { $script:task = $null }
    $script:events.Clear()
    $script:kernelRunning = $true
    $script:trayRunning = $true
    Restore-LinkgateSnapshot $script:install $snapshot
    if ($taskState -eq 'Ready' -and $script:events -contains 'register:Interactive') { throw 'Rollback unnecessarily recreated an existing task.' }
    if ($script:task.LogonType -ne 'Interactive') { throw 'Original legacy task XML not restored.' }
    if ((Get-Content -LiteralPath (Join-Path $script:install 'update.bat') -Raw).Trim() -ne 'original-update.bat') { throw 'Old update wrapper not restored.' }
    if ($script:task.State -ne $taskState) { throw 'Original task enabled/running state not restored.' }
    if ($script:kernelRunning -ne ($taskState -eq 'Running') -or $script:trayRunning -ne ($taskState -eq 'Running')) { throw 'Original processes not restored.' }
    $after = [IO.File]::ReadAllBytes((Join-Path $script:install 'install-state.json'))
    if ([Convert]::ToBase64String($before) -ne [Convert]::ToBase64String($after)) { throw 'Metadata bytes not restored.' }
    if ((Get-Content -LiteralPath (Join-Path $script:install 'linkgate.exe') -Raw).Trim() -ne 'original-linkgate.exe') { throw 'EXE not restored.' }
    if ($taskState -eq 'Running') {
        if ((Get-Content -LiteralPath $script:shortcut -Raw).Trim() -ne 'original-shortcut') { throw 'Shortcut not restored.' }
    } elseif (Test-Path -LiteralPath $script:shortcut) { throw 'New shortcut not removed from Startup.' }
    $script:events.Clear()
    $state = Get-Content -LiteralPath (Join-Path $snapshot 'snapshot.json') -Raw | ConvertFrom-Json
    $state.SID = 'foreign-sid'
    $state | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $snapshot 'snapshot.json') -Encoding UTF8
    $rejected = $false
    try { Restore-LinkgateSnapshot $script:install $snapshot } catch {
        if ($_.Exception.Message -cne '快照用户或安装目录不匹配，拒绝恢复。') { throw }
        $rejected = $true
    }
    if (-not $rejected -or $script:events.Count -ne 0) { throw 'Foreign snapshot mutated the installation.' }
}
Set-Fixture 'fresh' '' $false
$freshSnapshot = Join-Path $root 'fresh-snapshot'
$null = New-LinkgateSnapshot $script:install $freshSnapshot (Join-Path $root 'fresh.yaml')
'new-exe' | Set-Content -LiteralPath (Join-Path $script:install 'linkgate.exe')
'new-shortcut' | Set-Content -LiteralPath $script:shortcut
Restore-LinkgateSnapshot $script:install $freshSnapshot
if (Test-Path -LiteralPath (Join-Path $script:install 'linkgate.exe')) { throw 'Fresh install EXE was not archived on rollback.' }
if (Test-Path -LiteralPath $script:shortcut) { throw 'Fresh startup item survived rollback.' }
foreach ($wasTrayRunning in @($true, $false)) {
    Set-Fixture "tray-supervised-$wasTrayRunning" '' $true
    $snapshot = Join-Path $root "tray-supervised-$wasTrayRunning-snapshot"
    $config = Join-Path $root 'custom config.yaml'
    foreach ($file in @('linkgate.exe', 'linkgate-tray.exe')) { 'installed' | Set-Content -LiteralPath (Join-Path $script:install $file) }
    '{"Config":"old.yaml","Autostart":true,"Tray":true,"RegistrationMethod":"tray-supervised"}' |
        Set-Content -LiteralPath (Join-Path $script:install 'install-state.json')
    $script:kernelRunning = $true
    $script:trayRunning = $wasTrayRunning
    $script:trayStartsKernel = $true
    $saved = New-LinkgateSnapshot $script:install $snapshot $config
    if (-not $saved.TraySupervised -or $saved.TrayRunning -ne $wasTrayRunning) { throw 'Snapshot missed the actual tray model/runtime.' }
    Restore-LinkgateSnapshot $script:install $snapshot
    $expected = if ($wasTrayRunning) { 'stop:linkgate-tray,stop:linkgate,start:linkgate-tray.exe' } else { 'stop:linkgate,start:linkgate.exe' }
    if (($script:events -join ',') -ne $expected -or $null -ne $script:task) {
        throw 'Rollback must restore one starter and must not register a task for a tray-supervised snapshot.'
    }
    if ($wasTrayRunning) {
        $script:kernelRunning = $false
        $script:events.Clear()
        $rejected = $false
        try { $null = New-LinkgateSnapshot $script:install (Join-Path $root 'unrestorable-snapshot') $config } catch {
            if ($_.Exception.Message -cne '旧版托盘与内核状态无法无损恢复。请先退出托盘，并从原安装清理残留任务后再尝试升级。') { throw }
            $rejected = $true
        }
        if (-not $rejected -or $script:events.Count -ne 0) { throw 'Snapshot allowed upgrade to revive a stopped kernel on rollback.' }
    }
}
Write-Host 'PASS: legacy task XML rollback, retired wrapper recovery, fresh rollback and single-starter tray-supervised recovery. No real tasks/processes were changed.'
