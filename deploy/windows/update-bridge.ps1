# All paths arrive as environment values, never as PowerShell source code.
param([ValidateSet('Inspect', 'Ownership', 'Registration', 'Snapshot', 'Start', 'Restore')][string]$Action)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
try {
    [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
    . (Join-Path $PSScriptRoot 'common.ps1')
    . (Join-Path $PSScriptRoot 'transaction.ps1')
    . (Join-Path $PSScriptRoot 'update-functions.ps1')
    $request = Get-Content -LiteralPath $env:LINKGATE_UPDATE_REQUEST -Raw | ConvertFrom-Json
    $installDir = [IO.Path]::GetFullPath((Get-LinkgateInstallDir))
    if ($Action -eq 'Inspect') {
        [Console]::WriteLine(((Get-LinkgateUpdateInspection $installDir $request.Config) | ConvertTo-Json -Depth 6 -Compress))
    } elseif ($Action -eq 'Ownership') {
        Assert-LinkgateUpdateTask $installDir $request.Config
        [Console]::WriteLine((@{ Processes = @(Get-LinkgateUpdateProcesses $installDir) } | ConvertTo-Json -Depth 6 -Compress))
    } elseif ($Action -eq 'Registration') {
        [Console]::WriteLine(((Test-LinkgateOriginalRegistration $installDir $env:LINKGATE_UPDATE_SNAPSHOT) | ConvertTo-Json -Compress))
    } elseif ($Action -eq 'Snapshot') {
        New-LinkgateUpdateSnapshot $installDir $env:LINKGATE_UPDATE_SNAPSHOT $request.Config $request.TokenFile
    } elseif ($Action -eq 'Start') {
        $env:LINKGATE_UPDATE_START = $request.Selection.transaction_id
        Start-LinkgateUpdateRuntime $installDir $env:LINKGATE_UPDATE_SNAPSHOT
    } else {
        $env:LINKGATE_UPDATE_START = $request.Selection.transaction_id
        Restore-LinkgateUpdateSnapshot $installDir $env:LINKGATE_UPDATE_SNAPSHOT
    }
    exit 0
} catch {
    # Native exceptions often contain a username, config path, or command line.
    # The caller exposes only this fixed classifier; private snapshots are evidence.
    [Console]::Error.WriteLine('Windows update operation failed; snapshot retained.')
    exit 1
}
