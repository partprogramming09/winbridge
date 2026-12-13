param(
    [Parameter(Mandatory = $true)][string]$App,
    [string]$AppArgs = ''
)

# Starts one application from the "apps" registry of manifest.json, visible in this session, and prints its pid and window.
$ErrorActionPreference = 'Stop'
# The runner redirects the output to a file; without this it is written in the OEM code page and accents are lost.
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
$root = Split-Path -Parent $PSScriptRoot
$manifest = Get-Content (Join-Path $root 'manifest.json') -Raw | ConvertFrom-Json

# Exact, case-sensitive lookup: dotted member access would also answer to intrinsic members such as Count.
$prop = if ($manifest.apps) { $manifest.apps.PSObject.Properties[$App] } else { $null }
if (-not $prop -or $prop.Name -cne $App) { throw "app not allowed: $App" }
$entry = $prop.Value

if (-not (Test-Path -LiteralPath $entry.path -PathType Leaf)) { throw "the executable of $App is missing" }
if ($entry.sha256 -and (Get-FileHash $entry.path -Algorithm SHA256).Hash -ne $entry.sha256) { throw "the hash of the executable of $App does not match the manifest" }

if ($AppArgs) {
    if (-not $entry.args) { throw "$App takes no arguments" }
    if ($AppArgs -cnotmatch ('\A(?:' + [string]$entry.args + ')\z')) { throw "invalid arguments for $App" }
    if ($AppArgs -match '[\x00-\x1f]') { throw 'control characters in the arguments' }
}

$stateDir = Join-Path $root 'state\apps'
New-Item -ItemType Directory -Force -Path $stateDir | Out-Null
$record = Join-Path $stateDir "$App.json"
if (Test-Path -LiteralPath $record) {
    $old = Get-Content $record -Raw | ConvertFrom-Json
    $alive = Get-Process -Id $old.pid -ErrorAction SilentlyContinue
    if ($alive -and $alive.StartTime.ToUniversalTime().ToString('o') -eq $old.started) { throw "$App is already running (pid $($old.pid)); stop it with app-stop" }
}

$runAs = if ($entry.run_as) { [string]$entry.run_as } else { 'user' }
try {
    if ($runAs -eq 'admin') {
        $startArgs = @{ FilePath = $entry.path; PassThru = $true; WorkingDirectory = (Split-Path -Parent $entry.path) }
        if ($AppArgs) { $startArgs.ArgumentList = $AppArgs }
        $p = Start-Process @startArgs
    } else {
        # Not elevated: the application gets the token of the user's own desktop shell (explorer), so it runs at the same
        # integrity level as the agent. An elevated window would block the agent's Click, Type and Move (measured).
        . (Join-Path (Split-Path -Parent $PSScriptRoot) 'lib\WinBridgeLauncher.ps1')
        Initialize-WinBridgeLauncher
        $shellPid = Get-WinBridgeShellPid
        $cmd = '"' + $entry.path + '"' + $(if ($AppArgs) { ' ' + $AppArgs } else { '' })
        $newPid = [WinBridgeLauncher]::Start($shellPid, $cmd, (Split-Path -Parent $entry.path))
        $p = Get-Process -Id $newPid
    }
} catch { throw "could not start $App" }  # the original error would show the executable path
$started = $p.StartTime.ToUniversalTime().ToString('o')
[IO.File]::WriteAllText($record, (@{ pid = $p.Id; started = $started; path = $entry.path } | ConvertTo-Json), (New-Object Text.UTF8Encoding $false))

# Wait for the window so the next Snapshot finds it; an app without a window_title just gets a short pause.
$title = ''
$deadline = (Get-Date).AddSeconds(20)
if ($entry.window_title) {
    while ((Get-Date) -lt $deadline -and -not $p.HasExited) {
        $p.Refresh()
        $title = $p.MainWindowTitle
        if ($title -and $title -cmatch [string]$entry.window_title) { break }
        Start-Sleep -Milliseconds 300
    }
    if (-not ($title -cmatch [string]$entry.window_title)) {
        # A launcher stub exits at once after handing the app to another process: that is not a failure to report as one.
        if ($p.HasExited) { Write-Output 'note: the process exited before showing a window: a launcher may have opened the app in another process (look for it with Processes), or the app closed at start' }
        else { Write-Output "warning: no window matching '$($entry.window_title)' appeared in 20 s" }
    }
} else {
    Start-Sleep -Seconds 1
}
Write-Output ('pid={0}' -f $p.Id)
Write-Output ('window={0}' -f $title)
Write-Output ('exited={0}' -f $p.HasExited)
