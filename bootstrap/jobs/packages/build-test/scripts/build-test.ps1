param(
    [Parameter(Mandatory = $true)][string]$Project,
    [string]$Step = 'all'
)

# Builds and/or tests one project from the "projects" registry of manifest.json, without elevation, and prints the captured output.
$ErrorActionPreference = 'Stop'
# The runner redirects the output to a file; without this it is written in the OEM code page and accents are lost.
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

function Get-WinBridgeBuildPlan {
    param($Manifest, [string]$Project, [string]$Step)
    # Exact, case-sensitive lookup: dotted member access would also answer to intrinsic members such as Count.
    $prop = if ($Manifest.projects) { $Manifest.projects.PSObject.Properties[$Project] } else { $null }
    if (-not $prop -or $prop.Name -cne $Project) { throw "project not allowed: $Project" }
    $entry = $prop.Value
    $names = switch ($Step) {
        'build' { @('build') }
        'test' { @('test') }
        'all' { @('build', 'test') }
        default { throw "invalid step: $Step" }
    }
    $plan = @()
    foreach ($n in $names) {
        $s = $entry.PSObject.Properties[$n]
        if (-not $s -or -not $s.Value) {
            if ($Step -eq 'all') { continue }
            throw "project $Project has no $n step"
        }
        $sha = $s.Value.PSObject.Properties['sha256']
        $stepArgs = $s.Value.PSObject.Properties['args']
        $plan += [pscustomobject]@{
            name = $n; exe = [string]$s.Value.exe; sha256 = $(if ($sha) { [string]$sha.Value } else { '' })
            args = @($(if ($stepArgs) { $stepArgs.Value }) | ForEach-Object { [string]$_ }); dir = [string]$entry.path; timeout_s = [int]$entry.timeout_s
        }
    }
    return $plan
}

function Invoke-WinBridgeBuildPlan {
    param(
        [Parameter(Mandatory = $true)]$Plan,
        [Parameter(Mandatory = $true)][scriptblock]$Runner,
        [string]$Project = '',
        [string]$Step = '',
        [scriptblock]$Writer = { param($text) [Console]::Out.WriteLine($text) }
    )
    $watch = [Diagnostics.Stopwatch]::StartNew()
    $exit = 0
    foreach ($s in @($Plan)) {
        & $Writer "== $($s.name) =="
        $r = & $Runner $s
        if ($r.stdout) { & $Writer ([string]$r.stdout) }
        if ($r.stderr) { & $Writer ([string]$r.stderr) }
        if ($r.timedout) {
            & $Writer "timed out after $($s.timeout_s) s"
            # A killed process can report 0; a timeout must never look like success.
            $exit = if ([int]$r.code -ne 0) { [int]$r.code } else { 124 }
            break
        }
        if ([int]$r.code -ne 0) { $exit = [int]$r.code; break }
    }
    return [pscustomobject]@{ project = $Project; step = $Step; exit_code = $exit; seconds = [math]::Round($watch.Elapsed.TotalSeconds, 1) }
}

if ($MyInvocation.InvocationName -ne '.') {
    $root = Split-Path -Parent $PSScriptRoot
    $manifest = Get-Content (Join-Path $root 'manifest.json') -Raw | ConvertFrom-Json
    $plan = Get-WinBridgeBuildPlan -Manifest $manifest -Project $Project -Step $Step

    foreach ($s in $plan) {
        if (-not (Test-Path -LiteralPath $s.dir -PathType Container)) { throw "the folder of $Project is missing" }
        if (-not (Test-Path -LiteralPath $s.exe -PathType Leaf)) { throw "the executable of the $($s.name) step of $Project is missing" }
        if ($s.sha256 -and (Get-FileHash -LiteralPath $s.exe -Algorithm SHA256).Hash -ne $s.sha256) { throw "the hash of the executable of the $($s.name) step of $Project does not match the manifest" }
    }

    # Not elevated: the build gets the token of the user's own desktop shell, like app-run.
    . (Join-Path (Split-Path -Parent $PSScriptRoot) 'lib\WinBridgeLauncher.ps1')
    Initialize-WinBridgeLauncher
    $shellPid = Get-WinBridgeShellPid
    $runner = {
        param($s)
        $cmd = ConvertTo-WinBridgeCommandLine -Exe $s.exe -Arguments $s.args
        $code = [WinBridgeLauncher]::RunCapture($shellPid, $cmd, $s.dir, $s.timeout_s * 1000)
        return @{ code = $code; timedout = [WinBridgeLauncher]::TimedOut; stdout = [WinBridgeLauncher]::Stdout; stderr = [WinBridgeLauncher]::Stderr }
    }
    $result = Invoke-WinBridgeBuildPlan -Plan $plan -Runner $runner -Project $Project -Step $Step
    Write-Output ($result | ConvertTo-Json -Compress)
    exit $result.exit_code
}
