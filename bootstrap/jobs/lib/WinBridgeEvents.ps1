# Pure pieces of the read-only "events" job: the closed catalog of Windows Event Viewer filters, the one-line formatter
# and the wrapper that reads through an injectable reader. Only events.ps1 passes the real Get-WinEvent.

$script:WinBridgeEventKinds = @('crash', 'gpu', 'system')

# One entry per sub-rule: in a FilterHashtable, Id and Level apply to every provider of the hashtable, so providers
# with different ids or levels need their own hashtable.
function Get-WinBridgeEventRule {
    param([string]$Kind, [int]$Hours, [datetime]$Now)
    if ($Kind -cnotmatch '\A(crash|gpu|system|all)\z') { throw 'Kind must be crash, gpu, system or all' }
    if ($Hours -lt 1 -or $Hours -gt 168) { throw 'Hours must be from 1 to 168' }
    $start = $Now.AddHours(-$Hours)
    $rules = [System.Collections.Generic.List[object]]::new()
    $add = {
        param([string]$Type, [hashtable]$Filter)
        $Filter['StartTime'] = $start
        $rules.Add([pscustomobject]@{ Kind = $Type; Filter = $Filter })
    }
    if ($Kind -ceq 'crash' -or $Kind -ceq 'all') {
        & $add 'crash' @{ LogName = 'Application'; ProviderName = 'Application Error'; Id = 1000 }
        & $add 'crash' @{ LogName = 'Application'; ProviderName = 'Application Hang'; Id = 1002 }
        & $add 'crash' @{ LogName = 'Application'; ProviderName = 'Windows Error Reporting'; Id = 1001 }
    }
    if ($Kind -ceq 'gpu' -or $Kind -ceq 'all') {
        # 4101 (the driver stopped responding and recovered) is a warning, level 3, so it has no level filter.
        & $add 'gpu' @{ LogName = 'System'; ProviderName = 'Display'; Id = 4101 }
        & $add 'gpu' @{ LogName = 'System'; ProviderName = @('amdkmdag', 'amdwddmg', 'nvlddmkm', 'igfx'); Level = @(1, 2) }
    }
    if ($Kind -ceq 'system' -or $Kind -ceq 'all') {
        & $add 'system' @{ LogName = 'System'; ProviderName = 'Service Control Manager'; Id = @(7000, 7009, 7023, 7024, 7031, 7034) }
        & $add 'system' @{ LogName = 'System'; ProviderName = 'Microsoft-Windows-Kernel-Power'; Id = 41 }
        & $add 'system' @{ LogName = 'System'; ProviderName = 'EventLog'; Id = 6008 }
        & $add 'system' @{ LogName = 'System'; ProviderName = @('Microsoft-Windows-WHEA-Logger', 'disk', 'Ntfs'); Level = @(1, 2) }
    }
    return @($rules)
}

function Get-WinBridgeEventFilter {
    param([string]$Kind, [int]$Hours, [datetime]$Now = (Get-Date))
    $rules = @(Get-WinBridgeEventRule -Kind $Kind -Hours $Hours -Now $Now)
    return @($rules | ForEach-Object { $_.Filter })
}

# Text of the event with every line break and control character turned into a space, so the output stays one line.
function ConvertTo-WinBridgeEventText {
    param([string]$Text)
    if ($null -eq $Text) { return '' }
    $ctl = '[\x00-\x1f\x7f-\x9f' + [char]0x2028 + [char]0x2029 + [char]0x200B + '-' + [char]0x200F + [char]0x202A + '-' + [char]0x202E +
        [char]0x2060 + '-' + [char]0x2064 + [char]0x2066 + '-' + [char]0x2069 + [char]0xFEFF + ']+'
    $t = [regex]::Replace($Text, $ctl, ' ')
    # The events 1000 and 1001 carry the profile folder, which has the user name in it. A name may hold spaces only when
    # a separator follows, otherwise it ends at the space; UNC paths have no drive letter and are not redacted.
    $t = [regex]::Replace($t, '(?i)\b[A-Za-z]:[\\/]Users[\\/](?:[^\\/:"''\x00-\x1f]{1,64}([\\/])|[^\\/\s"'']*[^\\/\s"''.,;:]([\\/])?)', '%USERPROFILE%$1$2')
    return $t.Trim()
}

function Get-WinBridgeEventProp {
    param($Event, [int]$Index)
    $props = @($Event.Properties)
    if ($Index -ge $props.Count) { return '' }
    $p = $props[$Index]
    if ($null -eq $p) { return '' }
    $v = $p.PSObject.Properties['Value']
    if ($v) { return [string]$v.Value }
    return [string]$p
}

# The program or module the event is about; the positions are those of the Windows event templates.
function Get-WinBridgeEventSubject {
    param($Event)
    $subject = ''
    switch -CaseSensitive ([string]$Event.ProviderName) {
        'Application Error' {
            $app = Get-WinBridgeEventProp $Event 0
            $mod = Get-WinBridgeEventProp $Event 3
            $subject = if ($app -and $mod) { $app + ' (' + $mod + ')' } else { $app }
        }
        'Application Hang' { $subject = Get-WinBridgeEventProp $Event 0 }
        'Windows Error Reporting' { $subject = Get-WinBridgeEventProp $Event 5 }
        'Service Control Manager' { $subject = Get-WinBridgeEventProp $Event 0 }
    }
    $subject = ConvertTo-WinBridgeEventText $subject
    if (-not $subject) { return '-' }
    if ($subject.Length -gt 100) { $subject = $subject.Substring(0, 100) }
    return $subject
}

function Format-WinBridgeEvent {
    param($Event, [string]$Kind)
    $first = ''
    foreach ($l in ([string]$Event.Message) -split ('\r?\n|\r|' + [char]0x2028 + '|' + [char]0x2029)) {
        if ($l.Trim()) { $first = $l; break }
    }
    $msg = ConvertTo-WinBridgeEventText $first
    if ($msg.Length -gt 300) { $msg = $msg.Substring(0, 300) }
    $time = if ($null -eq $Event.TimeCreated) { '-' } else { ([datetime]$Event.TimeCreated).ToString('yyyy-MM-dd HH:mm:ss', [Globalization.CultureInfo]::InvariantCulture) }
    $provider = ConvertTo-WinBridgeEventText ([string]$Event.ProviderName)
    return ('{0} | {1} | {2} {3} | {4} | {5}' -f $time, $Kind, $provider, [int]$Event.Id, (Get-WinBridgeEventSubject $Event), $msg)
}

# Literal, case-insensitive search: the name is never a pattern, so a dot is only a dot.
function Test-WinBridgeEventName {
    param($Event, [string]$Name)
    if (-not $Name) { return $true }
    $hay = (ConvertTo-WinBridgeEventText ([string]$Event.Message)) + ' ' + (Get-WinBridgeEventSubject $Event)
    return ($hay.IndexOf($Name, [StringComparison]::OrdinalIgnoreCase) -ge 0)
}

# The reader is called as & $Reader $filter $maxEvents with one provider per call and returns events. Only "no matching events" or "no such provider" means zero.
function Invoke-WinBridgeEvents {
    param([string]$Kind, [int]$Hours, [int]$Max, [string]$Name = '', [scriptblock]$Reader, [datetime]$Now = (Get-Date))
    if ($Max -lt 1 -or $Max -gt 200) { throw 'Max must be from 1 to 200' }
    if ($Name -cnotmatch '\A[A-Za-z0-9_.-]{0,60}\z') { throw 'Name may have up to 60 letters, digits, dot, dash or underscore' }
    $rules = @(Get-WinBridgeEventRule -Kind $Kind -Hours $Hours -Now $Now)
    # The name is applied after reading, so with a name the reader looks further back than Max events.
    $ask = if ($Name) { 1000 } else { $Max }
    $found = [System.Collections.Generic.List[object]]::new()
    $keptPerRule = @()
    $byTime = { if ($null -eq $_.Event.TimeCreated) { [datetime]::MinValue } else { [datetime]$_.Event.TimeCreated } }
    foreach ($rule in $rules) {
        # Get-WinEvent fails the whole query if any listed provider is not installed (a GPU vendor's driver, say),
        # so each provider is asked on its own and a missing one counts as zero.
        $events = @()
        foreach ($provider in @($rule.Filter.ProviderName)) {
            $one = $rule.Filter.Clone()
            $one.ProviderName = $provider
            try {
                $events += @(& $Reader $one $ask)
            } catch {
                $id = [string]$_.FullyQualifiedErrorId
                if (-not ($id.StartsWith('NoMatchingEventsFound', [StringComparison]::Ordinal) -or $id.StartsWith('NoMatchingProvidersFound', [StringComparison]::Ordinal))) { throw }
            }
        }
        $own = [System.Collections.Generic.List[object]]::new()
        foreach ($e in $events) {
            if (Test-WinBridgeEventName -Event $e -Name $Name) { $own.Add([pscustomobject]@{ Kind = $rule.Kind; Event = $e }) }
        }
        # Only the newest Max of each rule can reach the final list, so the rest is dropped now to bound memory.
        $newest = @($own | Sort-Object $byTime -Descending | Select-Object -First $Max)
        $keptPerRule += $newest.Count
        foreach ($n in $newest) { $found.Add($n) }
    }
    $kept = @($found | Sort-Object $byTime -Descending | Select-Object -First $Max)
    $counts = [ordered]@{}
    foreach ($k in $script:WinBridgeEventKinds) { $counts[$k] = 0 }
    $lines = @()
    foreach ($r in $kept) {
        $counts[$r.Kind]++
        $lines += Format-WinBridgeEvent -Event $r.Event -Kind $r.Kind
    }
    if ($kept.Count -eq 0) {
        $lines = @('0 eventos')
    } else {
        $lines += ('total: {0} eventos ({1})' -f $kept.Count, ((@($counts.Keys | ForEach-Object { $_ + '=' + $counts[$_] })) -join ', '))
    }
    return [pscustomobject]@{ Lines = $lines; Total = $kept.Count; Counts = $counts; KeptPerRule = $keptPerRule }
}
