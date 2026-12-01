# Parser and pure-helper tests. No installation, user config or Windows state is touched.
param()
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
foreach ($file in @(Get-ChildItem -LiteralPath $PSScriptRoot -Filter '*.ps1')) {
    $tokens = $null
    $errors = $null
    $null = [Management.Automation.Language.Parser]::ParseFile($file.FullName, [ref]$tokens, [ref]$errors)
    if ($errors.Count -gt 0) { throw ($errors | Out-String) }
}
. (Join-Path $PSScriptRoot 'common.ps1')
$helper = [Management.Automation.Language.Parser]::ParseFile((Join-Path $PSScriptRoot 'setup-helper.ps1'), [ref]$tokens, [ref]$errors)
foreach ($name in @('Resolve-InstallerAutostart', 'Assert-LinkgateRegistration')) {
    $node = $helper.Find({ param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq $name }, $false)
    $body = $node.Body.Extent.Text
    Set-Item -Path "Function:$name" -Value ([scriptblock]::Create($body.Substring(1, $body.Length - 2)))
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
$taskBody = (Get-Command Get-LinkgateTask).ScriptBlock.ToString().Replace('[System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value', '$testSid')
Set-Item -Path Function:Get-LinkgateTask -Value ([scriptblock]::Create($taskBody))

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
try { $null = Get-LinkgateTask $install } catch { $rejected = $true }
if (-not $rejected) { throw 'Accepted a task targeting another installation.' }
$script:task = $null

$script:state = @{ Config = 'custom-config.yaml'; Autostart = $false; Tray = $true; RegistrationMethod = 'tray-supervised' }
if ((Get-LinkgateConfig $install) -ne 'custom-config.yaml') { throw 'Install state config path not retained.' }
if ((Resolve-InstallerAutostart $install 'keep') -ne 'false') { throw 'Silent reinstall should preserve disabled login startup.' }
Assert-LinkgateRegistration $install @{ Config = 'custom-config.yaml'; Autostart = 'false' }
$script:state.RegistrationDiagnostic = 'retired-field'
$rejected = $false
try { Assert-LinkgateRegistration $install @{ Config = 'custom-config.yaml'; Autostart = 'false' } } catch { $rejected = $true }
if (-not $rejected) { throw 'Accepted retired registration metadata.' }
$script:state = @{ Config = 'custom-config.yaml'; Autostart = $true; Tray = $false }
$rejected = $false
try { $null = Resolve-InstallerAutostart $install 'keep' } catch { $rejected = $_.Exception.Message -like '*不支持无托盘登录自启*' }
if (-not $rejected) { throw 'Accepted unmappable prior metadata without a user selection.' }
if ((Resolve-InstallerAutostart $install 'false') -ne 'false' -or (Resolve-InstallerAutostart $install 'true') -ne 'true') {
    throw 'An explicit user choice should resolve incompatible legacy metadata.'
}
Write-Host 'PASS: PowerShell parser, config recovery, task ownership, startup migration, and tray registration validation.'
