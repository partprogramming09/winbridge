# Merges and validates job packages into the data that goes into manifest.json. Pure: it reads the packages, copies
# nothing and needs no administrator, so the tests can run it on any OS. Paths are checked as text (not with
# GetFullPath) so the rules are the same on Windows and on a Mac running the tests.

function Test-WinBridgeUnder {
    param([string]$Path, [string[]]$Roots)
    foreach ($t in @($Roots | Where-Object { $_ })) {
        if ($Path.StartsWith($t.TrimEnd('\') + '\', [StringComparison]::OrdinalIgnoreCase)) { return $true }
    }
    return $false
}

# Folders under a trusted root that a standard user (or the agent) can write to: a file there proves nothing, so it
# needs a sha256 like any other. A deny list cannot be complete; it covers the well-known ones.
$script:WinBridgeWritableUnderTrusted = @('Temp', 'Tasks', 'tracing', 'Debug', 'System32\Tasks', 'System32\spool', 'SysWOW64\Tasks', 'inbox', 'cancel',
    'Registration\CRMLog', 'System32\FxsTmp', 'System32\com\dmp', 'System32\Microsoft\Crypto\RSA\MachineKeys', 'System32\Tasks_Migrated',
    'System32\AppLocker', 'SysWOW64\FxsTmp', 'SysWOW64\com\dmp', 'Sysnative')

function Test-WinBridgeTrusted {
    param([string]$Path, [string[]]$TrustedRoots)
    if (-not (Test-WinBridgeUnder -Path $Path -Roots $TrustedRoots)) { return $false }
    # An 8.3 short name (APPLOC~1) reaches a writable folder without matching its long name in the list below.
    if ($Path.Contains('~')) { return $false }
    foreach ($t in @($TrustedRoots | Where-Object { $_ })) {
        $writable = @($script:WinBridgeWritableUnderTrusted | ForEach-Object { $t.TrimEnd('\') + '\' + $_ })
        if (Test-WinBridgeUnder -Path $Path -Roots $writable) { return $false }
    }
    return $true
}

# Names of the .ps1 files in the installed scripts folder that no package ships any more. Pure: the caller does the deleting.
function Get-WinBridgeStaleScripts {
    param([string[]]$Existing, [string[]]$Wanted)
    $keep = New-Object 'System.Collections.Generic.HashSet[string]' ([StringComparer]::OrdinalIgnoreCase)
    foreach ($w in @($Wanted | Where-Object { $_ })) { [void]$keep.Add($w) }
    return @($Existing | Where-Object { $_ -and $_.EndsWith('.ps1', [StringComparison]::OrdinalIgnoreCase) -and -not $keep.Contains($_) })
}

# Returns the normalized path, or $null when it is not a plain local path with a drive letter.
function ConvertTo-WinBridgeLocalPath {
    param([string]$Path)
    if ($Path -notmatch '^[A-Za-z]:\\') { return $null }
    if ($Path -match '[\x00-\x1f\x7f/]') { return $null }
    # Past the drive, a colon opens an alternate data stream and the rest are wildcards or quote/redirect characters
    # Windows refuses in names; a quote would also break the command line built from the path.
    if ($Path.Substring(2) -match '[:*?"<>|]') { return $null }
    $segments = $Path.Substring(3).TrimEnd('\').Split('\')
    foreach ($s in $segments) {
        if ($s -eq '..' -or $s -eq '.') { return $null }
        # Windows drops a trailing dot or space, so "cmd.exe." names cmd.exe while looking like something else.
        if ($s -match '[. ]\z') { return $null }
    }
    # An empty segment in the middle (a doubled backslash) is not a path anyone should write.
    if ($segments.Count -gt 1 -and @($segments | Where-Object { $_ -eq '' }).Count -gt 0) { return $null }
    return $Path.Substring(0, 3) + ($segments -join '\')
}

function Merge-WinBridgePackages {
    param(
        [Parameter(Mandatory = $true)][IO.DirectoryInfo[]]$PackageDirs,
        [Parameter(Mandatory = $true)][string]$Root,
        [string[]]$TrustedRoots = @()
    )
    # Manifest fields are optional by design (params, session, run_as...), so a missing one reads as $null.
    Set-StrictMode -Off
    $jobs = [ordered]@{}
    $apps = [ordered]@{}
    $projects = [ordered]@{}
    $tools = [ordered]@{}
    $envVars = [ordered]@{}
    $scripts = [ordered]@{}
    $scriptOwner = @{}
    $gated = @{}
    $hexSha = '\A[A-Fa-f0-9]{64}\z'

    foreach ($pkg in $PackageDirs) {
        $pm = Get-Content (Join-Path $pkg.FullName 'manifest.json') -Raw | ConvertFrom-Json
        foreach ($f in @(Get-ChildItem (Join-Path $pkg.FullName 'scripts') -File -ErrorAction SilentlyContinue)) {
            if ($scriptOwner.ContainsKey($f.Name)) { throw "script $($f.Name) is in both $($scriptOwner[$f.Name]) and $($pkg.Name)" }
            $scriptOwner[$f.Name] = $pkg.Name
            $scripts[$f.Name] = $f.FullName
        }
        if ($pm.jobs) {
            foreach ($prop in @($pm.jobs.PSObject.Properties)) {
                if ($jobs.Contains($prop.Name)) { throw "job $($prop.Name) is defined twice" }
                $j = $prop.Value
                if (-not $scripts.Contains([string]$j.script)) { throw "job $($prop.Name): script $($j.script) is not in the package" }
                if ($j.requires -ne $null) {
                    if ([string]$j.requires -cnotmatch '\A(projects|tools\.presentmon)\z') { throw "job $($prop.Name): requires is projects or tools.presentmon" }
                    $gated[$prop.Name] = [string]$j.requires
                }
                $params = [ordered]@{}
                if ($j.params) { foreach ($q in @($j.params.PSObject.Properties)) { $params[$q.Name] = $q.Value } }
                $jobs[$prop.Name] = [ordered]@{
                    script = $j.script; sha256 = (Get-FileHash $scripts[[string]$j.script] -Algorithm SHA256).Hash; params = $params
                    timeout_s = [int]$j.timeout_s; session = $(if ($j.session -ne $null) { [int]$j.session } else { 1 })
                    description = [string]$j.description; package = $pkg.Name
                }
            }
        }
        if ($pm.env) { foreach ($e in @($pm.env.PSObject.Properties)) { $envVars[$e.Name] = ([string]$e.Value).Replace('{root}', $Root) } }
        if ($pm.apps) {
            foreach ($prop in @($pm.apps.PSObject.Properties)) {
                # [ordered] looks keys up without regard to case, so exact and case-only duplicates are told apart by hand.
                if (@($apps.Keys | Where-Object { $_ -ceq $prop.Name }).Count -gt 0) { throw "app $($prop.Name) is defined twice" }
                if ($prop.Name -cnotmatch '\A[A-Za-z0-9_-]{1,40}\z') { throw "invalid app name: $($prop.Name)" }
                if (@($apps.Keys | Where-Object { $_ -ieq $prop.Name }).Count -gt 0) { throw "app $($prop.Name) differs from another app only by case" }
                $a = $prop.Value
                $appPath = ConvertTo-WinBridgeLocalPath -Path (([string]$a.path).Replace('{root}', $Root))
                if (-not $appPath) { throw "app $($prop.Name): the path must start with a drive letter (no UNC paths)" }
                # An executable the agent account could replace would run elevated: outside trusted folders it must be pinned by hash.
                if (-not (Test-WinBridgeTrusted -Path $appPath -TrustedRoots $TrustedRoots) -and -not $a.sha256) { throw "app $($prop.Name): outside Windows, Program Files and the jobs folder it needs a sha256" }
                if ([string]$a.args -match '\.[*+]|\\\\|//') { throw "app $($prop.Name): the args regex must list what is allowed (no .* or .+, no path or URL starts)" }
                $runAs = if ($a.run_as) { [string]$a.run_as } else { 'user' }
                if ($runAs -cnotmatch '\A(user|admin)\z') { throw "app $($prop.Name): run_as is user (default, not elevated) or admin" }
                $apps[$prop.Name] = [ordered]@{
                    path = $appPath; sha256 = [string]$a.sha256; args = [string]$a.args; run_as = $runAs
                    window_title = [string]$a.window_title; description = [string]$a.description; package = $pkg.Name
                }
            }
        }
        if ($pm.projects) {
            foreach ($prop in @($pm.projects.PSObject.Properties)) {
                $n = $prop.Name
                if (@($projects.Keys | Where-Object { $_ -ceq $n }).Count -gt 0) { throw "project $n is defined twice" }
                if ($n -cnotmatch '\A[A-Za-z0-9_-]{1,40}\z') { throw "invalid project name: $n" }
                if (@($projects.Keys | Where-Object { $_ -ieq $n }).Count -gt 0) { throw "project $n differs from another project only by case" }
                $p = $prop.Value
                $pPath = ConvertTo-WinBridgeLocalPath -Path ([string]$p.path)
                if (-not $pPath) { throw "project ${n}: the path must be a plain path that starts with a drive letter (no UNC paths, no .. or . parts)" }
                $timeout = 600
                if ($p.timeout_s -ne $null) {
                    if ($p.timeout_s -isnot [int] -and $p.timeout_s -isnot [long]) { throw "project ${n}: timeout_s must be a whole number from 1 to 3600" }
                    $timeout = [int]$p.timeout_s
                    if ($timeout -lt 1 -or $timeout -gt 3600) { throw "project ${n}: timeout_s must be a whole number from 1 to 3600" }
                }
                if (-not $p.build -and -not $p.test) { throw "project ${n}: it needs a build or test step" }
                $entry = [ordered]@{ path = $pPath; timeout_s = $timeout }
                foreach ($stepName in 'build', 'test') {
                    $step = $p.$stepName
                    if (-not $step) { continue }
                    $exe = ConvertTo-WinBridgeLocalPath -Path ([string]$step.exe)
                    if (-not $exe) { throw "project ${n}: $stepName exe must be an absolute path that starts with a drive letter" }
                    $sha = ''
                    if ($step.sha256 -ne $null) {
                        if ([string]$step.sha256 -notmatch $hexSha) { throw "project ${n}: $stepName sha256 must be 64 hex characters" }
                        $sha = [string]$step.sha256
                    }
                    if (-not $sha -and -not (Test-WinBridgeTrusted -Path $exe -TrustedRoots $TrustedRoots)) { throw "project ${n}: $stepName exe is outside Windows, Program Files and the jobs folder, so it needs a sha256" }
                    $argList = @()
                    if ($step.args -ne $null) {
                        if ($step.args -isnot [array]) { throw "project ${n}: $stepName args must be a list" }
                        foreach ($x in $step.args) {
                            if ($x -isnot [string]) { throw "project ${n}: $stepName args must be a list of strings" }
                            if ($x -match '[\x00-\x1f\x7f]') { throw "project ${n}: $stepName args must not hold control characters" }
                            $argList += $x
                        }
                    }
                    # Typed array so a single element or none still serializes as a JSON list.
                    $entry[$stepName] = [ordered]@{ exe = $exe; sha256 = $sha; args = [string[]]$argList }
                }
                $entry['package'] = $pkg.Name
                $projects[$n] = $entry
            }
        }
        if ($pm.tools) {
            foreach ($prop in @($pm.tools.PSObject.Properties)) {
                if ($prop.Name -cne 'presentmon') { throw "unknown tool: $($prop.Name) (only presentmon is supported)" }
                if ($tools.Contains('presentmon')) { throw 'tool presentmon is defined twice' }
                $t = $prop.Value
                $tPath = ConvertTo-WinBridgeLocalPath -Path ([string]$t.path)
                if (-not $tPath) { throw 'tool presentmon: the path must be a plain path that starts with a drive letter (no UNC paths)' }
                if ([string]$t.sha256 -notmatch $hexSha) { throw 'tool presentmon: it needs a sha256 of 64 hex characters' }
                $tools['presentmon'] = [ordered]@{ path = $tPath; sha256 = [string]$t.sha256; package = $pkg.Name }
            }
        }
    }

    # A gated job is offered only when its registry exists, whichever package defines it.
    foreach ($name in @($gated.Keys)) {
        $has = if ($gated[$name] -ceq 'projects') { $projects.Count -gt 0 } else { $tools.Contains('presentmon') }
        if (-not $has) {
            $gone = [string]$jobs[$name].script
            $jobs.Remove($name)
            # The script of a left-out job is not installed, unless a job that stays shares it.
            if (-not @($jobs.Values | Where-Object { [string]$_.script -eq $gone })) { $scripts.Remove($gone) }
        }
    }
    return [ordered]@{ jobs = $jobs; apps = $apps; env = $envVars; projects = $projects; tools = $tools; scripts = $scripts }
}
