# Parser and pure-helper tests. No installation, user config or Windows state is touched.
param()
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$asts = @{}
foreach ($file in @(Get-ChildItem -LiteralPath $PSScriptRoot -Filter '*.ps1')) {
    $tokens = $null
    $errors = $null
    $asts[$file.Name] = [Management.Automation.Language.Parser]::ParseFile($file.FullName, [ref]$tokens, [ref]$errors)
    if ($errors.Count -gt 0) { throw ($errors | Out-String) }
}
. (Join-Path $PSScriptRoot 'common.ps1')
$helper = $asts['setup-helper.ps1']
foreach ($name in @('Resolve-InstallerAutostart', 'Assert-LinkgateRegistration', 'Invoke-InstallerRoot', 'Assert-InstallerSnapshotPath', 'Test-InstallerPreflight', 'Invoke-InstallerRollbackOnce')) {
    $nodes = @($helper.FindAll({ param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq $name }, $false))
    if ($nodes.Count -ne 1) { throw "Expected exactly one installer helper function: $name." }
    # Import only the declaration, including inline parameters, never the script entry point.
    . ([scriptblock]::Create($nodes[0].Extent.Text))
}

$testSid = 'S-1-5-21-test-only'
$install = [IO.Path]::Combine([IO.Path]::GetTempPath(), 'linkgate-script-test')
$script:state = $null
$script:task = $null
$script:hasShortcut = $false
$script:hasKernel = $false
function Get-Content { return ($script:state | ConvertTo-Json) }
function Get-ScheduledTask { return $script:task }
function Get-LinkgateStartupShortcut { return (Join-Path $install 'mock-startup.lnk') }
function Test-Path {
    param($LiteralPath)
    if ($LiteralPath -eq (Join-Path $install 'install-state.json')) { return $null -ne $script:state }
    if ($LiteralPath -eq (Join-Path $install 'linkgate.exe')) { return $script:hasKernel }
    if ($LiteralPath -eq (Get-LinkgateStartupShortcut)) { return $script:hasShortcut }
    throw 'Unexpected path in test.'
}
$identity = '[System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value'
$nodes = @($asts['common.ps1'].FindAll({ param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq 'Get-LinkgateTask' }, $false))
if ($nodes.Count -ne 1 -or -not $nodes[0].Extent.Text.Contains($identity)) { throw 'Cannot mock the SID for Get-LinkgateTask.' }
. ([scriptblock]::Create($nodes[0].Extent.Text.Replace($identity, '$testSid')))

if ((Resolve-InstallerAutostart $install 'keep') -ne 'true') { throw 'Fresh silent install should default to login startup.' }
$script:hasKernel = $true
if ((Resolve-InstallerAutostart $install 'keep') -ne 'false') { throw 'Unknown existing installation must not acquire auto-start.' }
$script:task = [PSCustomObject]@{
    State = 'Ready'
    Principal = [PSCustomObject]@{ UserId = $testSid }
    Actions = @([PSCustomObject]@{ Execute = (Join-Path $install 'linkgate.exe'); Arguments = '-config "old custom config.yaml"' })
    Triggers = @([PSCustomObject]@{ Enabled = $true; CimClass = [PSCustomObject]@{ CimClassName = 'MSFT_TaskLogonTrigger' } })
}
if ((Get-LinkgateConfig $install) -ne 'old custom config.yaml') { throw 'Legacy task config path not recovered.' }
$rejected = $false
try { $null = Resolve-InstallerAutostart $install 'keep' } catch { $rejected = $_.Exception.Message -like '*不支持无托盘登录自启*' }
if (-not $rejected) { throw 'Legacy task without a tray must not be silently translated.' }
$script:hasShortcut = $true
if ((Resolve-InstallerAutostart $install 'keep') -ne 'true') { throw 'Existing shortcut should preserve login startup.' }
$script:hasShortcut = $false
$script:task.Actions[0].Execute = 'another-installation.exe'
$rejected = $false
try { $null = Get-LinkgateTask $install } catch {
    if ($_.Exception.Message -cne 'The Linkgate task belongs to another installation/user; no changes made.') { throw }
    $rejected = $true
}
if (-not $rejected) { throw 'Accepted a task targeting another installation.' }
$script:task = $null

$script:state = @{ Config = 'custom-config.yaml'; Autostart = $false; Tray = $true; RegistrationMethod = 'tray-supervised' }
if ((Get-LinkgateConfig $install) -ne 'custom-config.yaml') { throw 'Install state config path not retained.' }
if ((Resolve-InstallerAutostart $install 'keep') -ne 'false') { throw 'Silent reinstall should preserve disabled login startup.' }
Assert-LinkgateRegistration $install @{ Config = 'custom-config.yaml'; Autostart = 'false' }
$script:state.RegistrationDiagnostic = 'retired-field'
$rejected = $false
try { Assert-LinkgateRegistration $install @{ Config = 'custom-config.yaml'; Autostart = 'false' } } catch {
    if ($_.Exception.Message -cne '安装状态不符合托盘启动模型。') { throw }
    $rejected = $true
}
if (-not $rejected) { throw 'Accepted retired registration metadata.' }
$script:state = @{ Config = 'custom-config.yaml'; Autostart = $true; Tray = $false }
$rejected = $false
try { $null = Resolve-InstallerAutostart $install 'keep' } catch { $rejected = $_.Exception.Message -like '*不支持无托盘登录自启*' }
if (-not $rejected) { throw 'Accepted unmappable prior metadata without a user selection.' }
if ((Resolve-InstallerAutostart $install 'false') -ne 'false' -or (Resolve-InstallerAutostart $install 'true') -ne 'true') {
    throw 'An explicit user choice should resolve incompatible legacy metadata.'
}
Write-Host 'PASS: PowerShell parser, config recovery, task ownership, startup migration, and tray registration validation.'

# Assert argument flow without invoking candidate binaries or touching Windows state.
function Invoke-LinkgateInstallerCommand {
    param([string]$Binary, [string[]]$Arguments)
    $script:recorded = $Arguments
    if ($Binary -ne (Join-Path $SourceDir 'linkgate.exe')) { throw 'Root check must run the temporary candidate.' }
    return "fixture-stamp`r`n"
}
$InstallDir = Join-Path $install '测试 with space'
$SourceDir = Join-Path $install 'signed-payload-fixture'
$AllowCustomRoot = $true
$UpdateTransaction = $false
if ((Invoke-InstallerRoot 'reserve' 'missing;volume-id') -ne 'fixture-stamp' -or
    $script:recorded -notcontains '-install-allow-custom-root' -or
    $script:recorded -notcontains 'missing;volume-id' -or $script:recorded -notcontains $InstallDir) {
    throw 'The explicit test gate, root or identity ticket did not reach the candidate.'
}
$UpdateTransaction = $true
$null = Invoke-InstallerRoot 'inspect'
if ($script:recorded -contains '-install-allow-custom-root') { throw 'A one-click update acquired the opt-in root gate.' }
$UpdateTransaction = $false
$AllowCustomRoot = $false
$null = Invoke-InstallerRoot 'inspect'
if ($script:recorded -contains '-install-allow-custom-root') { throw 'The release accepted a non-default root.' }

$script:items = @{}
function Test-Path { param($LiteralPath) return $script:items.ContainsKey($LiteralPath) }
function Get-Item { param($LiteralPath, [switch]$Force) return $script:items[$LiteralPath] }
$backup = Join-Path $InstallDir 'backups'
$snapshot = Join-Path $backup 'setup-20261231-120000-000'
Assert-InstallerSnapshotPath $InstallDir $snapshot
function Assert-RejectedSnapshot([string]$Path, [string]$ExpectedMessage) {
    $accepted = $false
    try { Assert-InstallerSnapshotPath $InstallDir $Path; $accepted = $true } catch {
        if ($_.Exception.Message -cne $ExpectedMessage) { throw }
    }
    if ($accepted) { throw 'Accepted an unsafe snapshot path.' }
}
Assert-RejectedSnapshot (Join-Path $install 'setup-123') '快照路径与本次安装不匹配。'
$script:items[$backup] = @{ PSIsContainer = $true; Attributes = [IO.FileAttributes]::ReparsePoint }
Assert-RejectedSnapshot $snapshot '安装快照包含重解析点或类型冲突，未做修改。'
$script:items[$backup].Attributes = [IO.FileAttributes]::Directory
$script:items[$snapshot] = @{ PSIsContainer = $true; Attributes = [IO.FileAttributes]::Directory }
Assert-RejectedSnapshot $snapshot '安装快照已存在，不会覆盖。'
Write-Host 'PASS: custom root gate, update deny, ticket forwarding and snapshot path rejection.'

Test-InstallerPreflight $SourceDir $InstallDir 'C:\Fixture\config.yaml' 'true' 'missing;parent'
if ($script:recorded -notcontains '-install-root-ticket' -or $script:recorded -notcontains 'missing;parent' -or
    $script:recorded -notcontains '-install-allow-custom-root') { throw 'Preflight lost the fresh-root ticket.' }
Test-InstallerPreflight $SourceDir $InstallDir 'C:\Fixture\config.yaml' 'true' 'reserved;root' -Reserved
if ($script:recorded -notcontains '-install-root-binding' -or $script:recorded -notcontains 'reserved;root' -or
    $script:recorded -contains '-install-root-ticket') { throw 'Configure preflight lost the reserved-root binding.' }

$script:items = @{}
$script:restoreCalls = 0
$script:failRestore = $true
function Start-InstallerRollbackAttempt([string]$Path) {
    if ($script:items.ContainsKey($Path)) { throw 'Duplicate marker.' }
    $script:items[$Path] = $true
}
function Restore-LinkgateSnapshot([string]$Path, [string]$SnapshotDir) {
    if (-not $script:items.ContainsKey((Join-Path $SnapshotDir 'restore-attempted.txt'))) { throw 'Attempt not persisted before restore.' }
    $script:restoreCalls++
    if ($script:failRestore) { throw 'Injected restore failure.' }
}
function Set-Content { param([Parameter(ValueFromPipeline = $true)]$Value, $LiteralPath) process { $script:items[$LiteralPath] = $true } }
try { Invoke-InstallerRollbackOnce $InstallDir $snapshot 'default' } catch {
    if ($_.Exception.Message -ne 'Injected restore failure.') { throw }
}
$rejected = $false
try { Invoke-InstallerRollbackOnce $InstallDir $snapshot 'default' } catch { $rejected = $_.Exception.Message -like '*禁止再次停机*' }
if (-not $rejected -or $script:restoreCalls -ne 1) { throw 'Restore retried after a partial failure.' }
$second = Join-Path $backup 'setup-20261231-120001-000'
$script:failRestore = $false
Invoke-InstallerRollbackOnce $InstallDir $second 'default'
Invoke-InstallerRollbackOnce $InstallDir $second 'default'
if ($script:restoreCalls -ne 2 -or -not $script:items.ContainsKey((Join-Path $second 'restored.txt'))) {
    throw 'An already restored install was restored again.'
}
Write-Host 'PASS: initial/reserved identity and one-shot rollback with injected failure.'

# Validate the manifest allowlist through pure helpers; no setup is launched.
. (Join-Path $PSScriptRoot 'transaction.ps1')
$registeredFiles = @(Get-LinkgateSnapshotFiles 'unins007')
if ($registeredFiles -notcontains 'unins007.exe' -or $registeredFiles -notcontains 'unins007.dat' -or
    $registeredFiles -notcontains 'unins007.msg' -or $registeredFiles -contains 'unins000.exe') {
    throw 'Snapshots did not use the validated nonzero uninstaller pair.'
}
$rejected = $false
try { $null = Get-LinkgateSnapshotFiles '..\unins007' } catch {
    if ($_.Exception.Message -cne '安装快照的卸载文件名无效。') { throw }
    $rejected = $true
}
if (-not $rejected) { throw 'Snapshot accepted an uninstaller path instead of a basename.' }
