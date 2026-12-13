<#
.SYNOPSIS
    Installs or updates the WinBridge job runner folder and its scheduled task. Needs an elevated session.
.DESCRIPTION
    Creates the protected folder (SYSTEM and Administrators full control, Users read; the agent account may write only
    inbox\ and cancel\), copies runner.ps1, the job packages and the shared lib\*.ps1 (next to this script), and writes
    manifest.json with the SHA-256 of every job script. Without -Update it also registers the task WinBridgeJobs-Run (interactive, highest privileges, starts at
    logon, restarts on failure) and starts it. Permissions are set by SID so they work on any Windows language.
    A package is a folder under -Packages with manifest.json ({"jobs":{name:{script,params,timeout_s,session,description}},
    "env":{NAME:"value with {root}"}}) and a scripts\ folder. A package may also register "apps", "projects" (build/test
    steps, used by build-test) and "tools" (only presentmon); a job with "requires":"projects" or
    "requires":"tools.presentmon" is installed only when that registry exists. manifest.json is
    {installed, jobs, apps, projects, tools, env}; the rules are in lib\JobsManifest.ps1 and docs/adr/0006. To remove: Unregister-ScheduledTask WinBridgeJobs-Run and
    delete the folder.
.PARAMETER Packages
    Folder whose subfolders are job packages.
.PARAMETER AgentUser
    Account the WinBridge agent runs as; it gets write access to inbox\ and cancel\ only.
.PARAMETER RunnerSha256
    SHA-256 of runner.ps1 as recorded in the verified bundle (manifest.json, file bootstrap/jobs/runner.ps1; also printed
    as runner_sha256 by the update). The runner runs elevated and this script sits in a folder the agent account can
    write, so the runner is read once, compared with this value and only then written to the protected folder.
.PARAMETER Update
    Copy files and rebuild the manifest without touching the task or its permissions.
#>
param(
    [Parameter(Mandatory = $true)][string]$Packages,
    [string]$Root = 'C:\ProgramData\WinBridgeJobs',
    [string]$AgentUser = $env:USERNAME,
    [Parameter(Mandatory = $true)][ValidatePattern('^[A-Fa-f0-9]{64}$')][string]$RunnerSha256,
    [switch]$Update
)

$ErrorActionPreference = 'Stop'

# Read the runner once and hash those same bytes: a file swapped after the check cannot be the one that gets installed.
$runnerBytes = [IO.File]::ReadAllBytes((Join-Path $PSScriptRoot 'runner.ps1'))
$runnerActual = ([BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($runnerBytes))).Replace('-', '')
if ($runnerActual -ne $RunnerSha256.ToUpperInvariant()) { throw 'runner hash mismatch: runner.ps1 is not the one in the verified bundle; nothing was installed.' }

$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdmin) { throw 'Needs an administrator.' }

# Runs icacls and fails loudly: a silent permission error would leave the folder writable.
function Invoke-Icacls {
    & icacls @args | Out-Null
    if ($LASTEXITCODE -ne 0) { throw ('icacls failed: ' + ($args -join ' ')) }
}

# A folder another user created first would keep its owner and permissions, so a fresh install refuses an existing one.
if (-not $Update -and (Test-Path -LiteralPath $Root) -and @(Get-ChildItem -LiteralPath $Root -Force).Count -gt 0) {
    throw "$Root already exists and is not empty. Remove it first, or use -Update to refresh an install you made."
}
foreach ($d in 'inbox', 'out', 'cancel', 'scripts', 'tmp') { New-Item -ItemType Directory -Force -Path (Join-Path $Root $d) | Out-Null }

if ($Update) {
    $owner = (Get-Acl -LiteralPath $Root).GetOwner([Security.Principal.SecurityIdentifier]).Value
    if ($owner -notin 'S-1-5-32-544', 'S-1-5-18') { throw "$Root is owned by $owner, not by Administrators or SYSTEM; reinstall it." }
}

if (-not $Update) {
    $agentSid = (New-Object Security.Principal.NTAccount($AgentUser)).Translate([Security.Principal.SecurityIdentifier]).Value
    Invoke-Icacls $Root '/setowner' '*S-1-5-32-544' '/T'
    Invoke-Icacls $Root '/inheritance:r'
    # The agent account reads manifest and results; other local users get nothing.
    Invoke-Icacls $Root '/grant:r' '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' "*${agentSid}:(OI)(CI)RX"
    foreach ($d in 'inbox', 'cancel') { Invoke-Icacls (Join-Path $Root $d) '/grant' "*${agentSid}:(OI)(CI)M" }
}

[IO.File]::WriteAllBytes((Join-Path $Root 'runner.ps1'), $runnerBytes)

# The merge rules live in lib\JobsManifest.ps1 so the tests can run them without an administrator.
. (Join-Path $PSScriptRoot 'lib\JobsManifest.ps1')
$packageDirs = @(Get-ChildItem -LiteralPath $Packages -Directory -ErrorAction Stop | Where-Object { Test-Path -LiteralPath (Join-Path $_.FullName 'manifest.json') })
if ($packageDirs.Count -eq 0) { throw "$Packages holds no package (a folder with manifest.json); -Packages is the folder that contains the packages" }
$trusted = @($env:SystemRoot, $env:ProgramFiles, ${env:ProgramFiles(x86)}, $Root) | Where-Object { $_ }
$merged = Merge-WinBridgePackages -PackageDirs $packageDirs -Root $Root -TrustedRoots $trusted
foreach ($name in @($merged.scripts.Keys)) {
    $dest = Join-Path $Root "scripts\$name"
    Copy-Item -LiteralPath $merged.scripts[$name] -Destination $dest -Force
}
# The package folder is writable by the agent account: what was hashed must be what was copied.
foreach ($j in @($merged.jobs.Values)) {
    if ((Get-FileHash (Join-Path $Root "scripts\$($j.script)") -Algorithm SHA256).Hash -ne $j.sha256) { throw "script $($j.script) changed while it was being installed; nothing more was done." }
}
# A script a package no longer ships (or a job now left out) must not stay in a folder the runner trusts.
$onDisk = @(Get-ChildItem -LiteralPath (Join-Path $Root 'scripts') -Filter '*.ps1' -File | ForEach-Object { $_.Name })
foreach ($stale in @(Get-WinBridgeStaleScripts -Existing $onDisk -Wanted @($merged.scripts.Keys))) {
    try { Remove-Item -LiteralPath (Join-Path $Root "scripts\$stale") -Force -ErrorAction Stop }
    catch { Write-Warning "could not remove the old script $stale (in use?); the next -Update tries again" }
}
New-Item -ItemType Directory -Force -Path (Join-Path $Root 'lib') | Out-Null
# Same rule as the scripts: read the bytes once, write those bytes, and check the copy against their hash.
$sha = [Security.Cryptography.SHA256]::Create()
foreach ($f in @(Get-ChildItem -LiteralPath (Join-Path $PSScriptRoot 'lib') -Filter '*.ps1' -File)) {
    $bytes = [IO.File]::ReadAllBytes($f.FullName)
    $want = -join ($sha.ComputeHash($bytes) | ForEach-Object { $_.ToString('X2') })
    $dest = Join-Path $Root "lib\$($f.Name)"
    [IO.File]::WriteAllBytes($dest, $bytes)
    if ((Get-FileHash $dest -Algorithm SHA256).Hash -ne $want) { throw "lib\$($f.Name) changed while it was being installed; nothing more was done." }
}
$manifestJobs = $merged.jobs
$manifestJson = [ordered]@{
    installed = (Get-Date -Format o); jobs = $merged.jobs; apps = $merged.apps; projects = $merged.projects; tools = $merged.tools; env = $merged.env
} | ConvertTo-Json -Depth 6
[IO.File]::WriteAllText((Join-Path $Root 'manifest.json'), $manifestJson, (New-Object Text.UTF8Encoding $false))

if (-not $Update) {
    $runner = Join-Path $Root 'runner.ps1'
    $principal = New-ScheduledTaskPrincipal -UserId $AgentUser -RunLevel Highest -LogonType Interactive
    $settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew `
        -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
    $action = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument ('-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "{0}" -Root "{1}"' -f $runner, $Root)
    $trigger = New-ScheduledTaskTrigger -AtLogOn -User $AgentUser
    Register-ScheduledTask -TaskName 'WinBridgeJobs-Run' -Action $action -Principal $principal -Settings $settings -Trigger $trigger -Force | Out-Null
    Start-ScheduledTask -TaskName 'WinBridgeJobs-Run'
}

[pscustomobject]@{
    root = $Root; jobs = @($manifestJobs.Keys); update = [bool]$Update
    runner_sha256 = (Get-FileHash (Join-Path $Root 'runner.ps1') -Algorithm SHA256).Hash
}
