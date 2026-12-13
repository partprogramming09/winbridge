param(
    [string]$Kind = 'all',
    [int]$Hours = 24,
    [int]$Max = 50,
    [string]$Name = ''
)

# Lists crashes, hangs, video driver resets and system failures from the Application and System event logs. Read-only.
$ErrorActionPreference = 'Stop'
# The runner redirects the output to a file; without this it is written in the OEM code page and accents are lost.
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)

. (Join-Path (Split-Path -Parent $PSScriptRoot) 'lib\WinBridgeEvents.ps1')

try {
    # Only Get-WinEvent touches the system; the catalog of filters is closed and lives in the library.
    $reader = { param($filter, $maxEvents) Get-WinEvent -FilterHashtable $filter -MaxEvents $maxEvents -ErrorAction Stop }
    $result = Invoke-WinBridgeEvents -Kind $Kind -Hours $Hours -Max $Max -Name $Name -Reader $reader
    $result.Lines | ForEach-Object { Write-Output $_ }
    exit 0
} catch {
    Write-Output ('error: ' + $_.Exception.Message)
    exit 1
}
