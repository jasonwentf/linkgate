# Shared by the Windows installer. PowerShell 5.1+, current user only.
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Get-LinkgateInstallDir {
    if (-not $env:LOCALAPPDATA) { throw 'LOCALAPPDATA is not set. Run this on Windows as your normal user.' }
    return Join-Path $env:LOCALAPPDATA 'Linkgate'
}

function Get-LinkgateInstalledState([string]$InstallDir) {
    $statePath = Join-Path $InstallDir 'install-state.json'
    if (Test-Path -LiteralPath $statePath) {
        return Get-Content -LiteralPath $statePath -Raw | ConvertFrom-Json
    }
    return $null
}

function Get-LinkgateConfig([string]$InstallDir) {
    $state = Get-LinkgateInstalledState $InstallDir
    if ($null -ne $state) {
        if (-not $state.PSObject.Properties['Config'] -or -not $state.Config) {
            throw '安装元数据缺少配置路径；请修复旧安装后重试。'
        }
        return [string]$state.Config
    }
    $task = Get-LinkgateTask $InstallDir
    if ($null -ne $task) {
        $args = $task.Actions[0].Arguments
        if ($args -match '^-config "([^"]+)"$') { return $Matches[1] }
        throw 'Cannot recover the config path from the existing task. Keep the task unchanged and repair the installation manually.'
    }
    return Join-Path $env:USERPROFILE '.linkgate\config.yaml'
}

function Get-LinkgateTask([string]$InstallDir) {
    try { $task = Get-ScheduledTask -TaskName 'Linkgate' -TaskPath '\' -ErrorAction Stop }
    catch {
        if ($_.CategoryInfo.Category -eq 'ObjectNotFound') { return $null }
        throw
    }
    if ($null -eq $task) { return $null }
    $expected = Join-Path $InstallDir 'linkgate.exe'
    $sid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    $owner = $task.Principal.UserId
    if ($owner -ne $sid) {
        try {
            $account = New-Object System.Security.Principal.NTAccount($owner)
            $owner = $account.Translate([System.Security.Principal.SecurityIdentifier]).Value
        } catch { throw 'Cannot verify the existing Linkgate task owner; no changes made.' }
    }
    if ($owner -ne $sid -or @($task.Actions).Count -ne 1 -or $task.Actions[0].Execute -ne $expected) {
        throw 'The Linkgate task belongs to another installation/user; no changes made.'
    }
    return $task
}

function Get-LinkgateProcesses([string]$InstallDir, [string]$Name) {
    $expected = Join-Path $InstallDir "$Name.exe"
    return @(Get-Process -Name $Name -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $expected })
}

function Stop-LinkgateProcess([System.Diagnostics.Process]$Process) {
    Stop-Process -Id $Process.Id -Force
    if (-not $Process.WaitForExit(10000)) { throw "Process $($Process.Id) did not exit; refusing to replace binaries." }
}
