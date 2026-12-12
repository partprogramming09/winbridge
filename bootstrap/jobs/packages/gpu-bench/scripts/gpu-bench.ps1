param(
    [Parameter(Mandatory = $true)][string]$App,
    [int]$Seconds = 10
)

# Measures the frame rate of one app from the "apps" registry with PresentMon, without elevation, and prints one JSON line.
$ErrorActionPreference = 'Stop'
# The runner redirects the output to a file; without this it is written in the OEM code page and accents are lost.
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

# Frame times in ms. MsBetweenPresents exists in PresentMon 1.x and 2.x; FrameTime is the fallback.
function ConvertFrom-WinBridgePresentMonCsv {
    param([Parameter(Mandatory = $true)][AllowEmptyString()][string]$Text)
    $rows = @($Text | ConvertFrom-Csv)
    $names = if ($rows.Count -gt 0) { @($rows[0].PSObject.Properties.Name) } else { @(($Text -split "`r?`n" | Select-Object -First 1) -split ',') }
    $column = $null
    foreach ($candidate in @('MsBetweenPresents', 'FrameTime')) {
        if ($names -contains $candidate) { $column = $candidate; break }
    }
    if (-not $column) { throw 'presentmon output has no frame time column' }
    $times = New-Object 'System.Collections.Generic.List[double]'
    foreach ($row in $rows) {
        $raw = [string]$row.$column
        $value = 0.0
        if ([double]::TryParse($raw.Trim(), [Globalization.NumberStyles]::Float, [Globalization.CultureInfo]::InvariantCulture, [ref]$value) -and $value -gt 0) {
            $times.Add($value)
        }
    }
    return $times.ToArray()
}

function Get-WinBridgeFrameStats {
    param([Parameter(Mandatory = $true)][AllowNull()][AllowEmptyCollection()][double[]]$FrameTimesMs)
    $n = @($FrameTimesMs).Count
    if ($n -eq 0) { throw 'no frames were captured: the app did not present any frame (is it a 3D app and is its window visible?)' }
    $sorted = @($FrameTimesMs | Sort-Object)
    # Integer ceilings: 0.99 * n in floating point can land just above a whole number.
    $p99Index = [int][math]::Floor((99 * $n + 99) / 100) - 1
    $worstCount = [int][math]::Floor(($n + 99) / 100)
    $mean = ($sorted | Measure-Object -Average).Average
    $worstMean = (@($sorted | Select-Object -Last $worstCount) | Measure-Object -Average).Average
    return [pscustomobject]@{
        frames = $n
        avg_fps = [math]::Round(1000 / $mean, 1)
        low1_fps = [math]::Round(1000 / $worstMean, 1)
        p99_ms = [math]::Round([double]$sorted[$p99Index], 2)
    }
}

# The user's TEMP comes from an environment the user controls: only a plain local folder, so the elevated runner never
# reaches a share (it would send the machine's credentials) and cmd.exe, which receives it, sees no metacharacters.
function Test-WinBridgeUserTemp {
    param([AllowEmptyString()][string]$Path)
    if ($Path -notmatch '^[A-Za-z]:\\') { return $false }
    if ($Path -match '[\x00-\x1f\x7f/"*?<>|&^%!]') { return $false }
    if ($Path.Substring(2) -match ':') { return $false }
    foreach ($segment in $Path.Substring(3).Split('\')) { if ($segment -eq '..' -or $segment -eq '.') { return $false } }
    return $true
}

if ($MyInvocation.InvocationName -ne '.') {
    if ($App -cnotmatch '^[A-Za-z0-9_-]{1,40}$') { throw 'invalid app name' }
    $root = Split-Path -Parent $PSScriptRoot
    $manifest = Get-Content (Join-Path $root 'manifest.json') -Raw | ConvertFrom-Json
    $tool = if ($manifest.tools) { $manifest.tools.presentmon } else { $null }
    if (-not $tool) { throw 'presentmon is not configured' }
    if (-not (Test-Path -LiteralPath $tool.path -PathType Leaf)) { throw 'the presentmon executable is missing' }
    if ((Get-FileHash -LiteralPath $tool.path -Algorithm SHA256).Hash -ne [string]$tool.sha256) { throw 'the hash of presentmon does not match the manifest' }

    . (Join-Path (Split-Path -Parent $PSScriptRoot) 'lib\WinBridgeLauncher.ps1')
    Initialize-WinBridgeLauncher
    $shellPid = Get-WinBridgeShellPid
    $session = (Get-Process -Id $shellPid).SessionId
    # A locked desktop presents no frames of the app; fail early instead of reporting an empty capture.
    if (Get-Process LogonUI -ErrorAction SilentlyContinue | Where-Object { $_.SessionId -eq $session }) { throw 'the session is locked: unlock it before measuring' }

    # Same exact, case-sensitive lookup and pid-plus-start-time check as app-run.
    $record = Join-Path $root "state\apps\$App.json"
    $targetPid = 0
    $weStarted = $false
    if (Test-Path -LiteralPath $record) {
        # A broken or half-written record reads as absent: the job starts the app instead of failing until it is deleted.
        try {
            $old = Get-Content $record -Raw | ConvertFrom-Json
            $alive = Get-Process -Id ([int]$old.pid) -ErrorAction SilentlyContinue
            if ($alive -and $alive.StartTime.ToUniversalTime().ToString('o') -eq $old.started) { $targetPid = [int]$old.pid }
        } catch { $targetPid = 0 }
    }

    # The runner's TEMP is admin-only and the unelevated PresentMon cannot write there: ask the user's own environment for its TEMP.
    $cmdExe = Join-Path $env:SystemRoot 'System32\cmd.exe'
    [void][WinBridgeLauncher]::RunCapture($shellPid, (ConvertTo-WinBridgeCommandLine -Exe $cmdExe -Arguments @('/d', '/c', 'echo %TEMP%')), $env:SystemRoot, 10000)
    $userTemp = ([string][WinBridgeLauncher]::Stdout).Trim()
    if (-not (Test-WinBridgeUserTemp -Path $userTemp)) { throw 'the TEMP folder of the signed-in user is not a plain local path' }
    $tempItem = Get-Item -LiteralPath $userTemp -Force -ErrorAction SilentlyContinue
    if (-not $tempItem -or -not $tempItem.PSIsContainer -or ($tempItem.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'could not find the TEMP folder of the signed-in user' }
    $work = Join-Path $userTemp ('wb-gpubench-' + [guid]::NewGuid().ToString('N'))
    try {
        if ($targetPid -eq 0) {
            $weStarted = $true
            $started = & (Join-Path $PSScriptRoot 'app-run.ps1') -App $App
            $pidLine = @($started) | Where-Object { [string]$_ -match '^pid=\d+$' } | Select-Object -First 1
            if (-not $pidLine) { throw "could not start $App" }
            $targetPid = [int](([string]$pidLine) -replace '^pid=', '')
            Start-Sleep -Seconds 3
        }
        # The user creates and deletes the folder: the elevated runner only reads the CSV, after checking it is no link.
        [void][WinBridgeLauncher]::RunCapture($shellPid, (ConvertTo-WinBridgeCommandLine -Exe $cmdExe -Arguments @('/d', '/c', 'mkdir', $work)), $env:SystemRoot, 10000)
        if (-not (Test-Path -LiteralPath $work -PathType Container)) { throw 'could not create the capture folder in the TEMP of the signed-in user' }
        $csv = Join-Path $work 'capture.csv'
        $cmd = ConvertTo-WinBridgeCommandLine -Exe ([string]$tool.path) -Arguments @(
            '--process_id', [string]$targetPid, '--output_file', $csv, '--timed', [string]$Seconds, '--terminate_after_timed',
            '--stop_existing_session', '--session_name', 'WinBridgeGpuBench', '--no_console_stats')
        [void][WinBridgeLauncher]::RunCapture($shellPid, $cmd, $work, ($Seconds + 30) * 1000)
        if ([WinBridgeLauncher]::TimedOut) { throw "presentmon did not finish within $($Seconds + 30) s" }
        if (-not (Test-Path -LiteralPath $csv -PathType Leaf)) {
            $err = ([string][WinBridgeLauncher]::Stderr).Trim()
            if ($err.Length -gt 500) { $err = $err.Substring(0, 500) }
            throw ('presentmon wrote no data; without elevation the user must be in the "Performance Log Users" group (sign out and in after adding it). ' + $err)
        }
        foreach ($item in @((Get-Item -LiteralPath $work -Force), (Get-Item -LiteralPath $csv -Force))) {
            if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'the capture folder was replaced by a link' }
        }
        $times = @(ConvertFrom-WinBridgePresentMonCsv -Text ([IO.File]::ReadAllText($csv)))
        $stats = Get-WinBridgeFrameStats -FrameTimesMs $times
    } finally {
        if ($weStarted) { try { & (Join-Path $PSScriptRoot 'app-stop.ps1') -App $App | Out-Null } catch { } }
        # rd /s does not follow junctions, and with the user's token it can only delete what the user could.
        try { [void][WinBridgeLauncher]::RunCapture($shellPid, (ConvertTo-WinBridgeCommandLine -Exe $cmdExe -Arguments @('/d', '/c', 'rd', '/s', '/q', $work)), $env:SystemRoot, 30000) } catch { }
    }
    Write-Output ([ordered]@{ app = $App; seconds = $Seconds; frames = $stats.frames; avg_fps = $stats.avg_fps; low1_fps = $stats.low1_fps; p99_ms = $stats.p99_ms } | ConvertTo-Json -Compress)
    exit 0
}
