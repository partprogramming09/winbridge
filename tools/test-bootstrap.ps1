#requires -Version 5.1
# Read-only contract tests for the WinBridge bootstrap.
#
# This never installs anything, never touches services, firewall rules,
# Credential Manager, Tailscale or SSH. It dot-sources the libraries with a
# throwaway LOCALAPPDATA and checks pure functions and repository contracts.
#
# Usage:
#   powershell -NoProfile -ExecutionPolicy Bypass -File tools\test-bootstrap.ps1
#   pwsh -NoProfile -File tools/test-bootstrap.ps1

[CmdletBinding()]
param()

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'

$repoRoot = Split-Path -Parent $PSScriptRoot
$bootstrapRoot = Join-Path $repoRoot 'bootstrap'
$passes = 0
$failures = New-Object System.Collections.Generic.List[string]

function Assert-True {
    param(
        [Parameter(Mandatory = $true)][bool]$Condition,
        [Parameter(Mandatory = $true)][string]$Name,
        [string]$Detail = ''
    )
    if (-not $Condition) {
        if ($Detail) { throw ($Name + ': ' + $Detail) }
        throw $Name
    }
}

function Assert-Equal {
    param(
        [AllowNull()]$Expected,
        [AllowNull()]$Actual,
        [Parameter(Mandatory = $true)][string]$Name
    )
    $expectedText = if ($null -eq $Expected) { '<null>' } else { [string]$Expected }
    $actualText = if ($null -eq $Actual) { '<null>' } else { [string]$Actual }
    if ($expectedText -cne $actualText) {
        throw ($Name + ': expected [' + $expectedText + '] but found [' + $actualText + ']')
    }
}

function Assert-Throws {
    param(
        [Parameter(Mandatory = $true)][scriptblock]$Body,
        [Parameter(Mandatory = $true)][string]$Name
    )
    $threw = $false
    try {
        & $Body | Out-Null
    } catch {
        $threw = $true
    }
    if (-not $threw) {
        throw ($Name + ': expected an exception, but none was thrown')
    }
}

function Test-Case {
    param(
        [Parameter(Mandatory = $true)][string]$Name,
        [Parameter(Mandatory = $true)][scriptblock]$Body
    )
    try {
        & $Body
        $script:passes++
        Write-Host ('[ OK ] ' + $Name) -ForegroundColor Green
    } catch {
        $script:failures.Add($Name + ' :: ' + $_.Exception.Message)
        Write-Host ('[FAIL] ' + $Name + ' :: ' + $_.Exception.Message) -ForegroundColor Red
    }
}

$originalLocalAppData = $env:LOCALAPPDATA
$tempRoot = Join-Path ([IO.Path]::GetTempPath()) ('winbridge-tests-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tempRoot -Force | Out-Null
$env:LOCALAPPDATA = $tempRoot

try {
    $lib = Join-Path $bootstrapRoot 'lib'
    . (Join-Path $lib 'Common.ps1')
    . (Join-Path $lib 'CredentialManager.ps1')
    . (Join-Path $lib 'Tailscale.ps1')
    . (Join-Path $lib 'WinBridgeConfig.ps1')
    . (Join-Path $lib 'OpenSsh.ps1')
    . (Join-Path $lib 'Firewall.ps1')
    . (Join-Path $lib 'PythonRuntime.ps1')
    . (Join-Path $lib 'ScheduledTask.ps1')
    . (Join-Path $lib 'Doctor.ps1')

    $expectedTools = @(
        'Snapshot', 'Click', 'Type', 'Move', 'Scroll',
        'Shortcut', 'FocusWindow', 'Wait', 'GetSystemInfo'
    )

    # ---- Parser ---------------------------------------------------------
    Test-Case 'all PowerShell files parse' {
        $files = @(
            Get-ChildItem -LiteralPath $repoRoot -Recurse -Filter '*.ps1' -File |
                Where-Object { $_.FullName -notmatch '[\\/](\.git|build|dist|node_modules)[\\/]' }
        )
        Assert-True -Condition ($files.Count -ge 20) -Name 'expected at least 20 PowerShell files' -Detail ([string]$files.Count)
        foreach ($file in $files) {
            $tokens = $null
            $errors = $null
            [System.Management.Automation.Language.Parser]::ParseFile($file.FullName, [ref]$tokens, [ref]$errors) | Out-Null
            if ($null -ne $errors -and $errors.Count -gt 0) {
                throw ($file.FullName + ': ' + $errors[0].Message)
            }
        }
    }

    # ---- Firewall audit -------------------------------------------------
    function New-FakeFirewallRule {
        param([string]$Name, [string]$DisplayName, [string]$Protocol = 'TCP', [string[]]$LocalPort = @('22'),
            [string]$Program = 'Any', [string]$Service = 'Any', [string[]]$Remote = @('Any'))
        [pscustomobject]@{
            Rule = [pscustomobject]@{ Name = $Name; DisplayName = $DisplayName; InstanceID = $Name }
            Port = [pscustomobject]@{ InstanceID = $Name; Protocol = $Protocol; LocalPort = $LocalPort }
            Application = [pscustomobject]@{ InstanceID = $Name; Program = $Program }
            Service = [pscustomobject]@{ InstanceID = $Name; Service = $Service }
            Address = [pscustomobject]@{ InstanceID = $Name; RemoteAddress = $Remote }
        }
    }

    function Invoke-FakeFirewallAudit {
        param([object[]]$Fakes, [int]$Port = 22)
        $script:filterReads = @{ Calls = 0 }
        $reads = $script:filterReads
        $ruleReader = { $Fakes | ForEach-Object { $_.Rule } }.GetNewClosure()
        $filterReader = {
            $reads.Calls++
            $index = @{ Port = @{}; Application = @{}; Service = @{}; Address = @{} }
            foreach ($fake in $Fakes) {
                foreach ($kind in $index.Keys) { $index[$kind][[string]$fake.Rule.InstanceID] = $fake.$kind }
            }
            $index
        }.GetNewClosure()
        @(Get-WinBridgeBroadPortRules -Port $Port -RuleReader $ruleReader -FilterReader $filterReader)
    }

    Test-Case 'firewall audit flags only broad TCP rules that can reach the port' {
        $fakes = @(
            (New-FakeFirewallRule -Name 'r1' -DisplayName 'broad ssh' -Remote @('Any')),
            (New-FakeFirewallRule -Name 'r2' -DisplayName $script:WinBridgeSshRule -Remote @('Any')),
            (New-FakeFirewallRule -Name 'r3' -DisplayName 'tailscale only' -Remote @('100.64.0.0/10')),
            (New-FakeFirewallRule -Name 'r4' -DisplayName 'udp' -Protocol 'UDP' -Remote @('Any')),
            (New-FakeFirewallRule -Name 'r5' -DisplayName 'other program' -Program 'C:\Tools\other.exe' -Remote @('Any')),
            (New-FakeFirewallRule -Name 'r6' -DisplayName 'other port' -LocalPort @('80') -Remote @('Any')),
            (New-FakeFirewallRule -Name 'r7' -DisplayName 'any port' -LocalPort @('Any') -Remote @('0.0.0.0/0')),
            (New-FakeFirewallRule -Name 'OpenSSH-Server-In-TCP' -DisplayName 'builtin' -Remote @('Any')),
            (New-FakeFirewallRule -Name 'r9' -DisplayName 'other service' -Service 'Spooler' -Remote @('Any')),
            (New-FakeFirewallRule -Name 'r10' -DisplayName 'sshd program' -Program 'C:\Windows\System32\OpenSSH\sshd.exe' -Remote @('Any'))
        )
        $found = Invoke-FakeFirewallAudit -Fakes $fakes
        Assert-Equal -Expected 'r1,r7,r10' -Actual (($found | ForEach-Object { $_.Name }) -join ',') -Name 'broad rules found'
    }

    Test-Case 'firewall audit reads the four filter sets once, not once per rule' {
        $fakes = 1..30 | ForEach-Object { New-FakeFirewallRule -Name ('r' + $_) -DisplayName ('rule ' + $_) -Remote @('100.64.0.0/10') }
        $null = Invoke-FakeFirewallAudit -Fakes $fakes
        Assert-Equal -Expected 1 -Actual $script:filterReads.Calls -Name 'filter reader calls'
    }

    Test-Case 'firewall audit skips one rule whose filters are missing and still checks the others' {
        $fakes = @(
            (New-FakeFirewallRule -Name 'r1' -DisplayName 'vanished' -Remote @('Any')),
            (New-FakeFirewallRule -Name 'r2' -DisplayName 'broad' -Remote @('Any'))
        )
        $ruleReader = { $Fakes | ForEach-Object { $_.Rule } }.GetNewClosure()
        $partialReader = {
            $index = @{ Port = @{}; Application = @{}; Service = @{}; Address = @{} }
            foreach ($kind in $index.Keys) { $index[$kind]['r2'] = $Fakes[1].$kind }
            $index
        }.GetNewClosure()
        $found = @(Get-WinBridgeBroadPortRules -Port 22 -RuleReader $ruleReader -FilterReader $partialReader -WarningAction SilentlyContinue)
        Assert-Equal -Expected 'r2' -Actual (($found | ForEach-Object { $_.Name }) -join ',') -Name 'rules reported'
    }

    Test-Case 'firewall audit fails when the filters cannot be read, never reporting a clean result' {
        $fakes = @((New-FakeFirewallRule -Name 'r1' -DisplayName 'broad' -Remote @('Any')))
        $ruleReader = { $Fakes | ForEach-Object { $_.Rule } }.GetNewClosure()
        Assert-Throws -Name 'filter reader that throws' -Body {
            Get-WinBridgeBroadPortRules -Port 22 -RuleReader $ruleReader -FilterReader { throw 'cim down' } -WarningAction SilentlyContinue
        }
    }

    Test-Case 'firewall audit fails when the filter index comes back empty although rules exist' {
        $fakes = @((New-FakeFirewallRule -Name 'r1' -DisplayName 'broad' -Remote @('Any')))
        $ruleReader = { $Fakes | ForEach-Object { $_.Rule } }.GetNewClosure()
        $emptyReader = { @{ Port = @{}; Application = @{}; Service = @{}; Address = @{} } }
        Assert-Throws -Name 'empty filter index' -Body {
            Get-WinBridgeBroadPortRules -Port 22 -RuleReader $ruleReader -FilterReader $emptyReader -WarningAction SilentlyContinue
        }
    }

    # ---- Tool profile ---------------------------------------------------
    Test-Case 'doctor expects the exact nine tools' {
        Assert-Equal -Expected 9 -Actual @($script:WinBridgeExpectedTools).Count -Name 'doctor tool count'
        foreach ($name in $expectedTools) {
            Assert-True -Condition ($script:WinBridgeExpectedTools -contains $name) -Name ('doctor is missing ' + $name)
        }
    }

    Test-Case 'UTF-8 output helper encodes accents without a BOM' {
        $previous = [Console]::OutputEncoding
        try {
            Set-WinBridgeUtf8Output
            $text = 'Excepci' + [char]0x00F3 + 'n sesi' + [char]0x00F3 + 'n'
            $bytes = [Console]::OutputEncoding.GetBytes($text)
            Assert-Equal -Expected 65001 -Actual ([Console]::OutputEncoding.CodePage) -Name 'console code page'
            Assert-Equal -Expected 0 -Actual ([Console]::OutputEncoding.GetPreamble().Length) -Name 'console BOM'
            Assert-True -Condition (($bytes -join ',') -eq '69,120,99,101,112,99,105,195,179,110,32,115,101,115,105,195,179,110') -Name 'UTF-8 bytes of the accented text'
        } finally {
            [Console]::OutputEncoding = $previous
        }
    }

    # ---- sshd review (read-only) ---------------------------------------
    Test-Case 'sshd -T output is parsed into lowercase keys' {
        $settings = ConvertFrom-WinBridgeSshdOutput -Lines @('maxstartups 10:30:100', 'MaxAuthTries 3', 'noise', '')
        Assert-Equal -Expected '10:30:100' -Actual $settings['maxstartups'] -Name 'maxstartups'
        Assert-Equal -Expected '3' -Actual $settings['maxauthtries'] -Name 'maxauthtries'
    }

    Test-Case 'sshd_settings shows the three effective limits or SKIPs with the cause' {
        $ok = New-WinBridgeSshdSettingsCheck -Settings @{ maxstartups = '10:30:100'; maxauthtries = '3'; logingracetime = '30' } -Failure ''
        Assert-Equal -Expected 'sshd_settings' -Actual $ok.name -Name 'name'
        Assert-Equal -Expected 'OK' -Actual $ok.status -Name 'status'
        Assert-Equal -Expected 'maxstartups=10:30:100 maxauthtries=3 logingracetime=30' -Actual $ok.detail -Name 'detail'
        $partial = New-WinBridgeSshdSettingsCheck -Settings @{ maxauthtries = '3' } -Failure ''
        Assert-Equal -Expected 'maxstartups=not reported maxauthtries=3 logingracetime=not reported' -Actual $partial.detail -Name 'partial detail'
        $skip = New-WinBridgeSshdSettingsCheck -Settings $null -Failure 'access denied'
        Assert-Equal -Expected 'SKIP' -Actual $skip.status -Name 'skip status'
        Assert-True -Condition ($skip.detail -like '*access denied*') -Name 'skip detail names the cause'
    }

    Test-Case 'sshd failures count pre-auth closes and invalid users separately' {
        $messages = @(
            'sshd: Accepted publickey for alice from 100.64.0.2 port 1 ssh2: ED25519 SHA256:abc',
            'sshd: Connection closed by invalid user bob 100.64.0.2 port 2 [preauth]',
            'sshd: Invalid user bob from 100.64.0.2 port 2',
            'sshd: Connection closed by 100.64.0.2 port 3',
            'sshd: Failed password for invalid user dave from 100.64.0.2 port 5 ssh2',
            'sshd-session: Invalid user erin from 100.64.0.2 port 6'
        )
        $counts = Measure-WinBridgeSshdFailures -Messages $messages
        Assert-Equal -Expected 1 -Actual $counts.PreauthClosed -Name 'pre-auth closes'
        Assert-Equal -Expected 2 -Actual $counts.InvalidUsers -Name 'invalid users, whichever process prefix the log uses'
        $none = Measure-WinBridgeSshdFailures -Messages @()
        Assert-Equal -Expected 0 -Actual ($none.PreauthClosed + $none.InvalidUsers) -Name 'no messages'
    }

    Test-Case 'sshd_failures: no events is zero, an unreadable log is SKIP with the cause' {
        $since = (Get-Date).AddHours(-1)
        $messages = @('sshd: Invalid user bob from 100.64.0.2 port 2')
        $found = New-WinBridgeSshdFailuresCheck -Result (Get-WinBridgeSshdFailureCounts -Since $since -Reader { param($s) $messages })
        Assert-Equal -Expected 'sshd_failures' -Actual $found.name -Name 'name'
        Assert-Equal -Expected 'OK' -Actual $found.status -Name 'status'
        Assert-Equal -Expected 'last hour: preauth_closed=0 invalid_user=1' -Actual $found.detail -Name 'detail'

        $empty = New-WinBridgeSshdFailuresCheck -Result (Get-WinBridgeSshdFailureCounts -Since $since -Reader {
            param($s)
            throw ([System.Management.Automation.ErrorRecord]::new(
                (New-Object System.Exception 'No events were found'),
                'NoMatchingEventsFound,Microsoft.PowerShell.Commands.GetWinEventCommand',
                [System.Management.Automation.ErrorCategory]::ObjectNotFound, $null))
        })
        Assert-Equal -Expected 'OK' -Actual $empty.status -Name 'zero events status'
        Assert-Equal -Expected 'last hour: preauth_closed=0 invalid_user=0' -Actual $empty.detail -Name 'zero events detail'

        $denied = New-WinBridgeSshdFailuresCheck -Result (Get-WinBridgeSshdFailureCounts -Since $since -Reader {
            param($s) throw 'Attempted to perform an unauthorized operation.'
        })
        Assert-Equal -Expected 'SKIP' -Actual $denied.status -Name 'denied status'
        Assert-True -Condition ($denied.detail -like '*unauthorized operation*') -Name 'denied detail names the cause'
    }

    Test-Case 'sshd_failures says when the event cap was reached' {
        $three = @('sshd: Invalid user a from 100.64.0.2 port 1', 'sshd: Invalid user b from 100.64.0.2 port 2', 'sshd: Invalid user c from 100.64.0.2 port 3')
        $capped = New-WinBridgeSshdFailuresCheck -Result (Get-WinBridgeSshdFailureCounts -Since (Get-Date).AddHours(-1) -MaxEvents 3 -Reader { param($s, $max) $three })
        Assert-True -Condition ($capped.detail -like '*invalid_user=3*capped at 3 events*') -Name ('capped detail: ' + $capped.detail)
        $under = New-WinBridgeSshdFailuresCheck -Result (Get-WinBridgeSshdFailureCounts -Since (Get-Date).AddHours(-1) -MaxEvents 4 -Reader { param($s, $max) $three })
        Assert-True -Condition ($under.detail -notlike '*capped*') -Name 'not capped under the limit'
    }

    Test-Case 'sshd -T failure returns null with the cause and keeps the error preference' {
        $original = ${function:Get-WinBridgeSshdExe}
        $isWindowsHost = ($env:OS -eq 'Windows_NT')
        $fake = Join-Path $tempRoot $(if ($isWindowsHost) { 'fake-sshd.cmd' } else { 'fake-sshd.sh' })
        if ($isWindowsHost) {
            [IO.File]::WriteAllText($fake, "@echo unable to load host key 1>&2`r`n@exit /b 1`r`n")
        } else {
            [IO.File]::WriteAllText($fake, "#!/bin/sh`necho 'unable to load host key' >&2`nexit 1`n")
            & chmod +x $fake
        }
        $before = $ErrorActionPreference
        try {
            $ErrorActionPreference = 'Stop'
            Set-Item -Path function:Get-WinBridgeSshdExe -Value { $fake }.GetNewClosure()
            $failure = ''
            $result = Get-WinBridgeSshdSettings -Failure ([ref]$failure)
            Assert-True -Condition ($null -eq $result) -Name 'settings are null when sshd -T fails'
            Assert-True -Condition ($failure -like '*unable to load host key*') -Name ('failure names the cause: ' + $failure)
            Assert-Equal -Expected 'Stop' -Actual ([string]$ErrorActionPreference) -Name 'error preference restored'
        } finally {
            $ErrorActionPreference = $before
            Set-Item -Path function:Get-WinBridgeSshdExe -Value $original
        }
    }

    Test-Case 'TOML template uses the exact nine tools and one placeholder each' {
        $templatePath = Join-Path $bootstrapRoot 'config\winbridge.toml.template'
        $template = Get-Content -LiteralPath $templatePath -Raw
        foreach ($token in @('{{TAILSCALE_IP}}', '{{PORT}}', '{{ALLOWED_CLIENTS}}')) {
            $count = ([regex]::Matches($template, [regex]::Escape($token))).Count
            Assert-Equal -Expected 1 -Actual $count -Name ($token + ' occurrences')
        }
        $enableBlock = [regex]::Match($template, '(?s)enable\s*=\s*\[(.*?)\]').Groups[1].Value
        $toolNames = @([regex]::Matches($enableBlock, '"([^"]+)"') | ForEach-Object { $_.Groups[1].Value })
        Assert-Equal -Expected 9 -Actual $toolNames.Count -Name 'template tool count'
        foreach ($name in $expectedTools) {
            Assert-True -Condition ($toolNames -contains $name) -Name ('template is missing ' + $name)
        }
        Assert-True -Condition ($template -notmatch '(?i)auth[_-]?key\s*=') -Name 'template must not contain an auth key'
        Assert-True -Condition ($template -match '(?m)^\s*enable_tier3\s*=\s*false\s*$') -Name 'template must disable tier 3'
        Assert-True -Condition ($template -match '(?m)^\s*host\s*=\s*"\{\{TAILSCALE_IP\}\}"\s*$') -Name 'template host must be the placeholder'
    }

    # ---- Address validation --------------------------------------------
    Test-Case 'Tailscale address validation' {
        foreach ($address in @('100.64.0.1', '100.127.255.254', 'fd7a:115c:a1e0::1', '[fd7a:115c:a1e0::1]')) {
            Assert-True -Condition (Test-WinBridgeTailscaleAddress -Address $address) -Name ('should accept ' + $address)
        }
        foreach ($address in @('100.63.255.255', '100.128.0.0', '0.0.0.0', '::', '127.0.0.1', '192.168.1.2', '8.8.8.8', 'foo', '')) {
            Assert-True -Condition (-not (Test-WinBridgeTailscaleAddress -Address $address)) -Name ('should reject ' + $address)
        }
    }

    Test-Case 'client allowlist accepts only Tailscale IPs and safe CIDRs' {
        Assert-Equal -Expected '100.64.1.2/32' -Actual (Test-WinBridgeClientCidr -Value '100.64.1.2') -Name 'IPv4 host'
        Assert-Equal -Expected '100.64.0.0/10' -Actual (Test-WinBridgeClientCidr -Value '100.64.0.0/10') -Name 'IPv4 tailnet'
        Assert-Equal -Expected 'fd7a:115c:a1e0::1/128' -Actual (Test-WinBridgeClientCidr -Value 'fd7a:115c:a1e0::1') -Name 'IPv6 host'
        foreach ($value in @('0.0.0.0', '127.0.0.1', '192.168.1.2', '8.8.8.8', '100.64.0.0/8', '100.64.0.1/33', 'fd7a:115c:a1e0::/32', 'nonsense', '')) {
            Assert-True -Condition ($null -eq (Test-WinBridgeClientCidr -Value $value)) -Name ('should reject ' + $value)
        }
    }

    Test-Case 'HTTP host formatting handles IPv6' {
        Assert-Equal -Expected '100.64.1.2' -Actual (Format-WinBridgeHttpHost -Address '100.64.1.2') -Name 'IPv4'
        Assert-Equal -Expected '[fd7a:115c:a1e0::1]' -Actual (Format-WinBridgeHttpHost -Address 'fd7a:115c:a1e0::1') -Name 'IPv6'
        Assert-Equal -Expected '[fd7a:115c:a1e0::1]' -Actual (Format-WinBridgeHttpHost -Address '[fd7a:115c:a1e0::1]') -Name 'bracketed IPv6'
    }

    # ---- Auth key handling ---------------------------------------------
    Test-Case 'auth key validation is strict' {
        $valid = 'A' * 32
        Assert-Equal -Expected $valid -Actual (Assert-WinBridgeKey -Key $valid) -Name 'valid key'
        foreach ($invalid in @('', 'short', ('A' * 31), ('A' * 513), ('A' * 30 + ' ' + 'B'), ('A' * 30 + "`n" + 'B'))) {
            Assert-Throws -Body { Assert-WinBridgeKey -Key $invalid } -Name 'invalid key'
        }
    }

    Test-Case 'key fingerprint is stable and non-reversible' {
        $key = 'test-key-0123456789abcdef0123456789abcdef'
        $first = Get-WinBridgeKeyFingerprint -Secret $key
        $second = Get-WinBridgeKeyFingerprint -Secret $key
        $other = Get-WinBridgeKeyFingerprint -Secret ($key + 'x')
        Assert-Equal -Expected $first -Actual $second -Name 'stable fingerprint'
        Assert-True -Condition ($first -match '^[0-9a-f]{16}$') -Name 'fingerprint shape'
        Assert-True -Condition ($first -ne $other) -Name 'different keys must differ'
        Assert-True -Condition ($first -notlike ('*' + $key + '*')) -Name 'fingerprint must not contain the key'
    }

    Test-Case 'SSH public key fingerprint matches ssh-keygen format' {
        $blob = [byte[]](1..48)
        $line = 'ssh-ed25519 ' + [Convert]::ToBase64String($blob) + ' test@example'
        $sha = [Security.Cryptography.SHA256]::Create()
        try {
            $expected = 'SHA256:' + [Convert]::ToBase64String($sha.ComputeHash($blob)).TrimEnd('=')
        } finally {
            $sha.Dispose()
        }
        Assert-Equal -Expected $expected -Actual (Get-WinBridgePublicKeyFingerprint -Line $line) -Name 'key fingerprint'
        Assert-True -Condition (Test-WinBridgePublicKeyLine -Line $line) -Name 'public key line accepted'
        Assert-True -Condition (-not (Test-WinBridgePublicKeyLine -Line 'ssh-ed25519 not-base64 key')) -Name 'garbage rejected'
    }

    # ---- Config rendering ----------------------------------------------
    Test-Case 'config rendering writes only Tailscale hosts and nine tools' {
        $state = Get-WinBridgeDefaultState
        Set-WinBridgeProperty -Object $state -Name 'tailscale_ip' -Value '100.64.1.2'
        Set-WinBridgeProperty -Object $state -Name 'port' -Value 8090
        Add-WinBridgeClient -State $state -Client '100.64.1.3' | Out-Null
        $configPath = Join-Path $tempRoot 'render\winbridge.toml'
        $templatePath = Join-Path $bootstrapRoot 'config\winbridge.toml.template'
        Write-WinBridgeConfig -State $state -TemplatePath $templatePath -ConfigPath $configPath | Out-Null

        $rendered = Get-Content -LiteralPath $configPath -Raw
        Assert-True -Condition ($rendered -match '(?m)^host = "100\.64\.1\.2"\r?$') -Name 'host rendered'
        Assert-True -Condition ($rendered -match '(?m)^port = 8090\r?$') -Name 'port rendered'
        Assert-True -Condition ($rendered.Contains('"100.64.1.2"')) -Name 'self IP in allowlist'
        Assert-True -Condition ($rendered.Contains('"100.64.1.3/32"')) -Name 'client IP in allowlist'
        Assert-True -Condition ($rendered -notmatch '\{\{') -Name 'no placeholders left'
        Assert-True -Condition ($rendered -notmatch '(?im)^\s*auth[_-]?key\s*=') -Name 'no auth key assignment in config'
        Assert-True -Condition ($rendered -notmatch 'WINREMOTE_AUTH_KEY\s*=') -Name 'no auth key environment assignment in config'
        Assert-True -Condition ($rendered -notmatch '(?m)^\s*enable_tier3\s*=\s*true') -Name 'tier 3 must stay disabled'
        $enableBlock = [regex]::Match($rendered, '(?s)enable\s*=\s*\[(.*?)\]').Groups[1].Value
        $toolNames = @([regex]::Matches($enableBlock, '"([^"]+)"') | ForEach-Object { $_.Groups[1].Value })
        Assert-Equal -Expected 9 -Actual $toolNames.Count -Name 'rendered tool count'
    }

    Test-Case 'local.toml guard accepts the files table and refuses any other table' {
        Assert-WinBridgeLocalConfig -Text ("[files]`r`nread_roots = ['C:\\Users\\alice\\Shared']`r`n")
        Assert-WinBridgeLocalConfig -Text ("[jobs]`r`nroot = 'C:\\ProgramData\\WinBridgeJobs'`r`n[files]`r`nread_roots = ['D:\\data']`r`n")
        foreach ($bad in @('[security]', '[server]', '[tools]', '[files.extra]', '[filesystem]')) {
            Assert-Throws -Body { Assert-WinBridgeLocalConfig -Text ($bad + "`r`nx = 1`r`n") } -Name ('guard must refuse ' + $bad)
        }
    }

    Test-Case 'local.toml guard accepts write_roots in the files table' {
        Assert-WinBridgeLocalConfig -Text ("[files]`r`nread_roots = ['C:\\in']`r`nwrite_roots = ['C:\\out']`r`n")
    }

    Test-Case 'doctor files_write check is silent without write folders, warns while they exist and fails when one is missing' {
        $none = New-WinBridgeFilesWriteCheck -WriteRoots @()
        Assert-True -Condition ($null -eq $none) -Name 'no write folders, no check'
        $present = Join-Path ([IO.Path]::GetTempPath()) ('wb-write-' + [Guid]::NewGuid().ToString('N'))
        New-Item -ItemType Directory -Path $present | Out-Null
        try {
            $warn = New-WinBridgeFilesWriteCheck -WriteRoots @($present)
            Assert-Equal -Expected 'files_write' -Actual $warn.name -Name 'check name'
            Assert-Equal -Expected 'WARN' -Actual $warn.status -Name 'an active write folder is a warning, not a failure'
            Assert-True -Condition ($warn.detail -eq ('write access is enabled for: ' + $present)) -Name 'detail names the folder'
            $missing = Join-Path $present 'gone'
            $fail = New-WinBridgeFilesWriteCheck -WriteRoots @($present, $missing)
            Assert-Equal -Expected 'FAIL' -Actual $fail.status -Name 'a missing write folder fails'
            Assert-True -Condition ($fail.detail.Contains($missing)) -Name 'the missing folder is named'
        } finally {
            Remove-Item -LiteralPath $present -Recurse -Force -ErrorAction SilentlyContinue
        }
    }

    Test-Case 'the Go agent is selected by state\agent.txt, or when no Python venv is left' {
        $goExe = Get-WinBridgePath 'app\go\winbridge-agent.exe'
        $venvPython = Get-WinBridgePath 'app\venv\Scripts\python.exe'
        $flag = Get-WinBridgePath 'state\agent.txt'
        $made = @($goExe, $venvPython, $flag)
        try {
            $cases = @(
                @{ Go = $true; Venv = $true; Flag = 'go'; Expected = $true; Name = 'go flag with a leftover venv' },
                @{ Go = $true; Venv = $true; Flag = 'python'; Expected = $false; Name = 'python flag' },
                @{ Go = $true; Venv = $false; Flag = $null; Expected = $true; Name = 'Go-only install without a flag' },
                @{ Go = $false; Venv = $true; Flag = 'go'; Expected = $false; Name = 'go flag without the executable' }
            )
            foreach ($case in $cases) {
                foreach ($path in $made) { Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue }
                if ($case.Go) { New-Item -ItemType File -Path $goExe -Force | Out-Null }
                if ($case.Venv) { New-Item -ItemType File -Path $venvPython -Force | Out-Null }
                if ($case.Flag) { New-Item -ItemType File -Path $flag -Force -Value $case.Flag | Out-Null }
                Assert-Equal -Expected $case.Expected -Actual (Test-WinBridgeGoSelected) -Name $case.Name
            }
        } finally {
            foreach ($path in $made) { Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue }
        }
    }

    Test-Case 'a native command that writes to stderr is captured, not thrown, under ErrorActionPreference Stop' {
        $self = (Get-Process -Id $PID).Path
        $previous = $ErrorActionPreference
        $ErrorActionPreference = 'Stop'
        try {
            $r = Invoke-WinBridgeNative -FilePath $self -Arguments @('-NoProfile', '-Command', '[Console]::Error.WriteLine(''agent-says-no''); exit 3')
        } finally {
            $ErrorActionPreference = $previous
        }
        Assert-Equal -Expected 3 -Actual $r.ExitCode -Name 'exit code survives'
        Assert-True -Condition ($r.Output -match 'agent-says-no') -Name 'stderr text is returned'
    }

    Test-Case 'config rendering refuses a non-Tailscale host' {
        $state = Get-WinBridgeDefaultState
        Set-WinBridgeProperty -Object $state -Name 'tailscale_ip' -Value '192.168.1.5'
        $configPath = Join-Path $tempRoot 'render-bad\winbridge.toml'
        Assert-Throws -Body {
            Write-WinBridgeConfig -State $state -ConfigPath $configPath
        } -Name 'LAN bind must be refused'
        Assert-True -Condition (-not (Test-Path -LiteralPath $configPath)) -Name 'bad config must not be written'
    }

    Test-Case 'allowlist does not accept public or loopback clients' {
        $state = Get-WinBridgeDefaultState
        foreach ($value in @('0.0.0.0', '127.0.0.1', '192.168.1.10', '8.8.8.8')) {
            Assert-Throws -Body {
                Add-WinBridgeClient -State $state -Client $value | Out-Null
            } -Name ('client ' + $value + ' must be refused')
        }
    }

    # ---- Manifest -------------------------------------------------------
    Test-Case 'bundle manifest detects modification' {
        $root = Join-Path $tempRoot 'manifest'
        New-Item -ItemType Directory -Path $root -Force | Out-Null
        $file = Join-Path $root 'file.txt'
        [IO.File]::WriteAllText($file, 'hello', (New-Object System.Text.UTF8Encoding($false)))
        $hash = Get-WinBridgeFileSha256 -Path $file
        $manifest = [pscustomobject]@{
            schema = 1
            version = '0.1.0'
            files = @([pscustomobject]@{ path = 'file.txt'; size = 5; sha256 = $hash })
        }
        $manifestJson = $manifest | ConvertTo-Json -Depth 5
        [IO.File]::WriteAllText((Join-Path $root 'manifest.json'), $manifestJson, (New-Object System.Text.UTF8Encoding($false)))
        $loaded = Test-WinBridgeBundleManifest -Root $root
        Assert-Equal -Expected '0.1.0' -Actual ([string]$loaded.version) -Name 'manifest version'
        [IO.File]::WriteAllText($file, 'tampered', (New-Object System.Text.UTF8Encoding($false)))
        Assert-Throws -Body { Test-WinBridgeBundleManifest -Root $root } -Name 'modified file must fail verification'
    }

    # ---- Repository contracts ------------------------------------------
    Test-Case 'scripts dot-source the shared library and keep JSON stdout quiet' {
        $scripts = @(Get-ChildItem -LiteralPath (Join-Path $bootstrapRoot 'scripts') -Filter '*.ps1' -File)
        Assert-True -Condition ($scripts.Count -ge 8) -Name 'expected management scripts'
        foreach ($script in $scripts) {
            $text = Get-Content -LiteralPath $script.FullName -Raw
            Assert-True -Condition ($text -match "lib\\Common\.ps1") -Name ($script.Name + ' must dot-source Common.ps1')
            if ($text -match '\[switch\]\$Json') {
                Assert-True -Condition ($text -match 'Set-WinBridgeConsoleQuiet') -Name ($script.Name + ' must quiet console output in JSON mode')
            }
        }
    }

    Test-Case 'supervisor keeps the key out of argv and enforces strict mode' {
        $text = Get-Content -LiteralPath (Join-Path $bootstrapRoot 'scripts\supervisor.ps1') -Raw
        Assert-True -Condition ($text -match "'--transport',\s*'streamable-http'") -Name 'streamable-http transport'
        Assert-True -Condition ($text -match "'--host'") -Name 'explicit host'
        Assert-True -Condition ($text -match "'--config'") -Name 'explicit config'
        Assert-True -Condition ($text -notmatch "--auth-key") -Name 'auth key must not be in argv'
        Assert-True -Condition ($text -match 'WINREMOTE_AUTH_KEY') -Name 'key comes from the environment'
        Assert-True -Condition ($text -match "WINBRIDGE_STRICT\s*=\s*'1'") -Name 'strict mode is set'
    }

    Test-Case 'bootstrap and config enforce the reviewed invariants' {
        $bootstrap = Get-Content -LiteralPath (Join-Path $bootstrapRoot 'bootstrap.ps1') -Raw
        foreach ($forbidden in @('--enable-all', '--enable-tier3', '0.0.0.0')) {
            Assert-True -Condition ($bootstrap -notmatch [regex]::Escape($forbidden)) -Name ('bootstrap must not contain ' + $forbidden)
        }
        Assert-True -Condition ($bootstrap -match 'Assert-WinBridgeNoBroadPortRules') -Name 'broad firewall rules must be audited'
        Assert-True -Condition ($bootstrap -match 'Install-WinBridgeAuthorizedKey') -Name 'SSH key installation'
        Assert-True -Condition ($bootstrap -match 'Install-WinBridgePythonPackages') -Name 'hash-locked install'
        Assert-True -Condition ($bootstrap -match 'manifest\.json') -Name 'manifest required'
        Assert-True -Condition ($bootstrap -notmatch 'AutoAdminLogon|DefaultPassword|AutoLogonCount') -Name 'no autologon registry settings'
        $common = Get-Content -LiteralPath (Join-Path $bootstrapRoot 'lib\Common.ps1') -Raw
        Assert-True -Condition ($common.Contains('100.64.0.0/10')) -Name 'IPv4 Tailscale range'
        Assert-True -Condition ($common.Contains('fd7a:115c:a1e0::/48')) -Name 'IPv6 Tailscale range'
    }

    Test-Case 'lock and upstream metadata are pinned' {
        $lockPath = Join-Path $bootstrapRoot 'requirements\windows-py312.lock.txt'
        $lines = @(Get-Content -LiteralPath $lockPath)
        $pins = @($lines | Where-Object { $_ -match '^[A-Za-z0-9_.-]+==' })
        Assert-Equal -Expected 87 -Actual $pins.Count -Name 'locked package count'
        Assert-True -Condition (@($pins | Where-Object { $_ -match '^fastmcp==3\.' }).Count -eq 1) -Name 'fastmcp 3.x pin'
        $text = $lines -join "`n"
        Assert-True -Condition ($text -notmatch '(?i)winbridge|winremote-mcp') -Name 'lock must not contain the project'
        Assert-True -Condition ($text -match '--hash=sha256:') -Name 'hashes present'
        $upstream = Get-Content -LiteralPath (Join-Path $repoRoot 'upstream.json') -Raw | ConvertFrom-Json
        Assert-Equal -Expected '0.4.24' -Actual ([string]$upstream.base_version) -Name 'upstream base version'
        Assert-True -Condition ([string]$upstream.base_commit -match '^[0-9a-f]{40}$') -Name 'upstream commit shape'
        foreach ($artifact in @($upstream.artifacts.PSObject.Properties)) {
            Assert-True -Condition ([string]$artifact.Value.sha256 -match '^[0-9a-f]{64}$') -Name ('artifact hash ' + $artifact.Name)
        }
    }

    # The jobs installer copies the runner that then runs elevated: it must match the hash from the verified bundle.
    $jobsInstaller = Join-Path $bootstrapRoot 'jobs\Install-WinBridgeJobs.ps1'
    function Invoke-JobsInstallerWithRunner {
        param([string]$Name, [string]$RunnerText, [string]$ExpectedSha256)
        $dir = Join-Path $tempRoot ('jobs-install-' + $Name)
        New-Item -ItemType Directory -Path (Join-Path $dir 'packages') -Force | Out-Null
        Copy-Item -LiteralPath $jobsInstaller -Destination $dir
        Copy-Item -LiteralPath (Join-Path (Split-Path -Parent $jobsInstaller) 'lib') -Destination $dir -Recurse
        Set-Content -LiteralPath (Join-Path $dir 'runner.ps1') -Value $RunnerText -Encoding ASCII
        $root = Join-Path $dir 'root'
        $message = ''
        try {
            & (Join-Path $dir 'Install-WinBridgeJobs.ps1') -Packages (Join-Path $dir 'packages') -Root $root -RunnerSha256 $ExpectedSha256 | Out-Null
        } catch { $message = $_.Exception.Message }
        return [pscustomobject]@{ Message = $message; RootCreated = (Test-Path -LiteralPath $root) }
    }

    Test-Case 'jobs install refuses a runner whose hash differs from the bundle' {
        $expected = (Get-FileHash -LiteralPath (Join-Path $bootstrapRoot 'jobs\runner.ps1') -Algorithm SHA256).Hash
        $r = Invoke-JobsInstallerWithRunner -Name 'bad' -RunnerText 'Write-Output tampered' -ExpectedSha256 $expected
        Assert-True ($r.Message -match 'runner hash mismatch') -Name 'error names the hash mismatch' -Detail $r.Message
        Assert-True (-not $r.RootCreated) -Name 'nothing is installed after a mismatch'
    }

    Test-Case 'jobs install compares the runner hash without regard to letter case' {
        $text = 'Write-Output genuine'
        $tmp = Join-Path $tempRoot 'genuine-runner-lc.ps1'
        Set-Content -LiteralPath $tmp -Value $text -Encoding ASCII
        $expected = (Get-FileHash -LiteralPath $tmp -Algorithm SHA256).Hash.ToLowerInvariant()
        $r = Invoke-JobsInstallerWithRunner -Name 'lower' -RunnerText $text -ExpectedSha256 $expected
        Assert-True ($r.Message -notmatch 'hash mismatch|parameter cannot be found|Cannot validate') -Name 'a lowercase hash is accepted' -Detail $r.Message
    }

    Test-Case 'jobs install accepts a runner whose hash matches' {
        $text = 'Write-Output genuine'
        $tmp = Join-Path $tempRoot 'genuine-runner.ps1'
        Set-Content -LiteralPath $tmp -Value $text -Encoding ASCII
        $expected = (Get-FileHash -LiteralPath $tmp -Algorithm SHA256).Hash
        $r = Invoke-JobsInstallerWithRunner -Name 'good' -RunnerText $text -ExpectedSha256 $expected
        Assert-True ($r.Message -notmatch 'hash mismatch|parameter cannot be found|Cannot validate') -Name 'a matching hash gets past the check' -Detail $r.Message
    }

    # Merge-WinBridgePackages and the command-line builder are pure: they run on any OS with fixed Windows-style roots.
    . (Join-Path $bootstrapRoot 'jobs\lib\JobsManifest.ps1')
    . (Join-Path $bootstrapRoot 'jobs\lib\WinBridgeLauncher.ps1')
    $mergeRoot = 'C:\ProgramData\WinBridgeJobs'
    $mergeTrusted = @('C:\Windows', 'C:\Program Files', $mergeRoot)
    $shaA = 'A' * 64

    # Each entry of Packages is @{ Json = '<manifest.json text>'; Scripts = @('a.ps1') }; returns the merged manifest.
    function Invoke-TestMerge {
        param([object[]]$Packages)
        $base = Join-Path $tempRoot ('merge-' + [guid]::NewGuid().ToString('N'))
        $n = 0
        foreach ($p in $Packages) {
            $n++
            $dir = Join-Path $base ('pkg' + $n)
            New-Item -ItemType Directory -Path (Join-Path $dir 'scripts') -Force | Out-Null
            Set-Content -LiteralPath (Join-Path $dir 'manifest.json') -Value $p.Json -Encoding ASCII
            $scriptNames = if ($p.ContainsKey('Scripts')) { @($p.Scripts) } else { @() }
            foreach ($s in $scriptNames) { if ($s) { Set-Content -LiteralPath (Join-Path $dir "scripts\$s") -Value ('# ' + $s) -Encoding ASCII } }
        }
        $dirs = [IO.DirectoryInfo[]]@(Get-ChildItem -LiteralPath $base -Directory | Sort-Object Name)
        return (Merge-WinBridgePackages -PackageDirs $dirs -Root $mergeRoot -TrustedRoots $mergeTrusted)
    }
    function Get-TestMergeError {
        param([object[]]$Packages)
        try { Invoke-TestMerge -Packages $Packages | Out-Null } catch { return $_.Exception.Message }
        return ''
    }
    function New-ProjectsJson {
        param([string]$Name = 'demo', [string]$Body)
        return '{"jobs":{},"projects":{"' + $Name + '":' + $Body + '}}'
    }
    $okStep = '{"exe":"C:\\Windows\\System32\\cmd.exe","args":["/c","exit"]}'

    Test-Case 'merge: a valid project keeps args as lists after JSON, and sha256 is of the package file' {
        $json = '{"jobs":{"j":{"script":"j.ps1","timeout_s":9}},"env":{"X":"{root}\\x"},"projects":{' +
            '"p0":{"path":"C:\\src\\demo","build":{"exe":"C:\\Windows\\System32\\cmd.exe","args":[]}},' +
            '"p1":{"path":"C:\\src\\demo","timeout_s":30,"test":{"exe":"C:\\Windows\\System32\\cmd.exe","args":["x"]}},' +
            '"p2":{"path":"C:\\src\\demo\\","build":{"exe":"D:\\tools\\b.exe","sha256":"' + $shaA + '","args":["a","b c"]}}}}'
        $m = Invoke-TestMerge -Packages @(@{ Json = $json; Scripts = @('j.ps1') })
        Assert-True ($m.projects.p1.test.args -is [array]) -Name 'args is an array before JSON'
        $rt = $m | ConvertTo-Json -Depth 6 | ConvertFrom-Json
        Assert-Equal -Expected 0 -Actual @($rt.projects.p0.build.args).Count -Name 'empty args stay empty'
        Assert-Equal -Expected 1 -Actual @($rt.projects.p1.test.args).Count -Name 'one arg stays one'
        Assert-True ($rt.projects.p1.test.args -is [array]) -Name 'one arg is still a list after JSON'
        Assert-Equal -Expected 2 -Actual @($rt.projects.p2.build.args).Count -Name 'two args stay two'
        Assert-Equal -Expected 'b c' -Actual $rt.projects.p2.build.args[1] -Name 'an arg with a space is one element'
        Assert-Equal -Expected 600 -Actual $rt.projects.p0.timeout_s -Name 'default timeout'
        Assert-Equal -Expected 30 -Actual $rt.projects.p1.timeout_s -Name 'given timeout'
        Assert-Equal -Expected 'C:\src\demo' -Actual $rt.projects.p2.path -Name 'trailing backslash is dropped'
        Assert-Equal -Expected 'pkg1' -Actual $rt.projects.p0.package -Name 'package name is recorded'
        Assert-Equal -Expected 'C:\ProgramData\WinBridgeJobs\x' -Actual $rt.env.X -Name '{root} in env'
        Assert-Equal -Expected (Get-FileHash -LiteralPath $m.scripts['j.ps1'] -Algorithm SHA256).Hash -Actual $m.jobs.j.sha256 -Name 'job hash comes from the package file'
    }

    $mergeErrors = @(
        @{ N = 'names that differ only by case'; Pk = @(@{ Json = (New-ProjectsJson -Name 'Demo' -Body ('{"path":"C:\\s","build":' + $okStep + '}')) }, @{ Json = (New-ProjectsJson -Name 'demo' -Body ('{"path":"C:\\s","build":' + $okStep + '}')) }); Re = 'only by case' }
        @{ N = 'a project name with a space'; Pk = @(@{ Json = (New-ProjectsJson -Name 'a b' -Body ('{"path":"C:\\s","build":' + $okStep + '}')) }); Re = 'invalid project name' }
        @{ N = 'the same project in two packages'; Pk = @(@{ Json = (New-ProjectsJson -Body ('{"path":"C:\\s","build":' + $okStep + '}')) }, @{ Json = (New-ProjectsJson -Body ('{"path":"C:\\s","build":' + $okStep + '}')) }); Re = 'defined twice' }
        @{ N = 'a UNC path'; Pk = @(@{ Json = (New-ProjectsJson -Body ('{"path":"\\\\srv\\share\\x","build":' + $okStep + '}')) }); Re = 'drive letter' }
        @{ N = 'a path with ..'; Pk = @(@{ Json = (New-ProjectsJson -Body ('{"path":"C:\\src\\..\\Windows","build":' + $okStep + '}')) }); Re = '\.\.' }
        @{ N = 'a path with a forward slash'; Pk = @(@{ Json = (New-ProjectsJson -Body ('{"path":"C:/src","build":' + $okStep + '}')) }); Re = 'path' }
        @{ N = 'an exe outside trusted folders without sha256'; Pk = @(@{ Json = (New-ProjectsJson -Body '{"path":"C:\\s","build":{"exe":"D:\\tools\\b.exe","args":[]}}') }); Re = 'sha256' }
        @{ N = 'an exe with a malformed sha256'; Pk = @(@{ Json = (New-ProjectsJson -Body '{"path":"C:\\s","build":{"exe":"D:\\tools\\b.exe","sha256":"abc","args":[]}}') }); Re = 'sha256' }
        @{ N = 'a relative exe'; Pk = @(@{ Json = (New-ProjectsJson -Body '{"path":"C:\\s","build":{"exe":"dotnet.exe","args":[]}}') }); Re = 'exe' }
        @{ N = 'args as a single string'; Pk = @(@{ Json = (New-ProjectsJson -Body '{"path":"C:\\s","build":{"exe":"C:\\Windows\\System32\\cmd.exe","args":"/c exit"}}') }); Re = 'args must be a list' }
        @{ N = 'an arg with a control character'; Pk = @(@{ Json = (New-ProjectsJson -Body '{"path":"C:\\s","build":{"exe":"C:\\Windows\\System32\\cmd.exe","args":["a\u0001"]}}') }); Re = 'control' }
        @{ N = 'neither build nor test'; Pk = @(@{ Json = (New-ProjectsJson -Body '{"path":"C:\\s"}') }); Re = 'build or test' }
        @{ N = 'a timeout of 0'; Pk = @(@{ Json = (New-ProjectsJson -Body ('{"path":"C:\\s","timeout_s":0,"build":' + $okStep + '}')) }); Re = 'timeout_s' }
        @{ N = 'a timeout of 3601'; Pk = @(@{ Json = (New-ProjectsJson -Body ('{"path":"C:\\s","timeout_s":3601,"build":' + $okStep + '}')) }); Re = 'timeout_s' }
        @{ N = 'a timeout given as text'; Pk = @(@{ Json = (New-ProjectsJson -Body ('{"path":"C:\\s","timeout_s":"5","build":' + $okStep + '}')) }); Re = 'timeout_s' }
        @{ N = 'presentmon without sha256'; Pk = @(@{ Json = '{"jobs":{},"tools":{"presentmon":{"path":"D:\\pm\\PresentMon.exe"}}}' }); Re = 'sha256' }
        @{ N = 'presentmon with a UNC path'; Pk = @(@{ Json = '{"jobs":{},"tools":{"presentmon":{"path":"\\\\srv\\pm.exe","sha256":"' + $shaA + '"}}}' }); Re = 'drive letter' }
        @{ N = 'an unknown tool'; Pk = @(@{ Json = '{"jobs":{},"tools":{"mimikatz":{"path":"D:\\x.exe","sha256":"' + $shaA + '"}}}' }); Re = 'unknown tool' }
        @{ N = 'presentmon in two packages'; Pk = @(@{ Json = '{"jobs":{},"tools":{"presentmon":{"path":"D:\\pm.exe","sha256":"' + $shaA + '"}}}' }, @{ Json = '{"jobs":{},"tools":{"presentmon":{"path":"D:\\pm.exe","sha256":"' + $shaA + '"}}}' }); Re = 'defined twice' }
        @{ N = 'an unknown requires value'; Pk = @(@{ Json = '{"jobs":{"j":{"script":"j.ps1","requires":"gpu"}}}'; Scripts = @('j.ps1') }); Re = 'requires' }
        @{ N = 'an app outside trusted folders without sha256'; Pk = @(@{ Json = '{"jobs":{},"apps":{"x":{"path":"D:\\apps\\x.exe"}}}' }); Re = 'outside Windows' }
        @{ N = 'an app with a UNC path'; Pk = @(@{ Json = '{"jobs":{},"apps":{"x":{"path":"\\\\srv\\x.exe"}}}' }); Re = 'drive letter' }
        @{ N = 'an exe in the agent-writable inbox without sha256'; Pk = @(@{ Json = (New-ProjectsJson -Body '{"path":"C:\\s","build":{"exe":"C:\\ProgramData\\WinBridgeJobs\\inbox\\b.exe","args":[]}}') }); Re = 'sha256' }
        @{ N = 'an app in the agent-writable cancel folder without sha256'; Pk = @(@{ Json = '{"jobs":{},"apps":{"x":{"path":"{root}\\cancel\\x.exe"}}}' }); Re = 'outside Windows' }
        @{ N = 'an exe with an alternate data stream'; Pk = @(@{ Json = (New-ProjectsJson -Body '{"path":"C:\\s","build":{"exe":"C:\\Windows\\System32\\cmd.exe:evil","args":[]}}') }); Re = 'exe' }
        @{ N = 'a path with a wildcard'; Pk = @(@{ Json = (New-ProjectsJson -Body ('{"path":"C:\\sr*","build":' + $okStep + '}')) }); Re = 'path' }
        @{ N = 'a path with a question mark'; Pk = @(@{ Json = (New-ProjectsJson -Body ('{"path":"C:\\s?c","build":' + $okStep + '}')) }); Re = 'path' }
        @{ N = 'a path ending in a dot'; Pk = @(@{ Json = (New-ProjectsJson -Body '{"path":"C:\\s","build":{"exe":"C:\\Windows\\System32\\cmd.exe.","args":[]}}') }); Re = 'exe' }
        @{ N = 'a path with a quote'; Pk = @(@{ Json = (New-ProjectsJson -Body '{"path":"C:\\s","build":{"exe":"C:\\a\"b\\x.exe","args":[]}}') }); Re = 'exe' }
        @{ N = 'a path segment of three dots'; Pk = @(@{ Json = (New-ProjectsJson -Body ('{"path":"C:\\s\\...","build":' + $okStep + '}')) }); Re = 'path' }
        @{ N = 'an exe in Windows\\Temp without sha256'; Pk = @(@{ Json = (New-ProjectsJson -Body '{"path":"C:\\s","build":{"exe":"C:\\Windows\\Temp\\b.exe","args":[]}}') }); Re = 'sha256' }
        @{ N = 'a path segment ending in a space'; Pk = @(@{ Json = (New-ProjectsJson -Body ('{"path":"C:\\src \\demo","build":' + $okStep + '}')) }); Re = 'path' }
        @{ N = 'a job whose script is missing'; Pk = @(@{ Json = '{"jobs":{"j":{"script":"nope.ps1"}}}' }); Re = 'not in the package' }
    )
    foreach ($c in $mergeErrors) {
        Test-Case ('merge rejects ' + $c.N) {
            $msg = Get-TestMergeError -Packages $c.Pk
            Assert-True ($msg -ne '') -Name 'it throws'
            Assert-True ($msg -match $c.Re) -Name 'the message names the problem' -Detail $msg
            Assert-True ($msg -notmatch 'C:\\s\b|D:\\|srv') -Name 'the message does not show the path' -Detail $msg
        }
    }

    $writableFolders = @('Registration\\CRMLog', 'System32\\FxsTmp', 'System32\\com\\dmp', 'System32\\Microsoft\\Crypto\\RSA\\MachineKeys', 'System32\\Tasks_Migrated', 'System32\\AppLocker', 'SysWOW64\\FxsTmp', 'SysWOW64\\com\\dmp')
    foreach ($folder in $writableFolders) {
        Test-Case ('merge rejects an exe in Windows\' + $folder.Replace('\\', '\') + ' without sha256') {
            $json = New-ProjectsJson -Body ('{"path":"C:\\s","build":{"exe":"C:\\Windows\\' + $folder + '\\b.exe","args":[]}}')
            $msg = Get-TestMergeError -Packages @(@{ Json = $json })
            Assert-True ($msg -match 'sha256') -Name 'it asks for a sha256' -Detail $msg
        }
    }

    # An 8.3 short name (APPLOC~1) or the Sysnative alias names a writable folder without matching its long name.
    foreach ($alias in @('System32\\APPLOC~1', 'System32\\TASKS_~1', 'REGIST~1\\CRMLog', 'Sysnative\\FxsTmp', 'SYSNATIVE\\com\\dmp')) {
        Test-Case ('merge rejects an exe in Windows\' + $alias.Replace('\\', '\') + ' without sha256') {
            $json = New-ProjectsJson -Body ('{"path":"C:\\s","build":{"exe":"C:\\Windows\\' + $alias + '\\b.exe","args":[]}}')
            $msg = Get-TestMergeError -Packages @(@{ Json = $json })
            Assert-True ($msg -match 'sha256') -Name 'it asks for a sha256' -Detail $msg
        }
    }

    Test-Case 'merge: a job that requires a registry appears only when the registry exists' {
        $jobP = '{"jobs":{"bt":{"script":"bt.ps1","requires":"projects"},"gb":{"script":"gb.ps1","requires":"tools.presentmon"},"plain":{"script":"plain.ps1"}}}'
        $none = Invoke-TestMerge -Packages @(@{ Json = $jobP; Scripts = @('bt.ps1', 'gb.ps1', 'plain.ps1') })
        Assert-Equal -Expected 'plain' -Actual (@($none.jobs.Keys) -join ',') -Name 'gated jobs are left out without registries'
        Assert-Equal -Expected 'plain.ps1' -Actual (@($none.scripts.Keys) -join ',') -Name 'the scripts of left-out jobs are not installed'
        $projects = New-ProjectsJson -Body ('{"path":"C:\\s","build":' + $okStep + '}')
        $withP = Invoke-TestMerge -Packages @(@{ Json = $jobP; Scripts = @('bt.ps1', 'gb.ps1', 'plain.ps1') }, @{ Json = $projects })
        Assert-Equal -Expected 'bt,plain' -Actual ((@($withP.jobs.Keys) | Sort-Object) -join ',') -Name 'projects in another package opens build-test only'
        Assert-Equal -Expected 'bt.ps1,plain.ps1' -Actual ((@($withP.scripts.Keys) | Sort-Object) -join ',') -Name 'only the script of the opened job stays'
        $tools = '{"jobs":{},"tools":{"presentmon":{"path":"D:\\pm\\PresentMon.exe","sha256":"' + $shaA + '"}}}'
        $withT = Invoke-TestMerge -Packages @(@{ Json = $jobP; Scripts = @('bt.ps1', 'gb.ps1', 'plain.ps1') }, @{ Json = $tools })
        Assert-Equal -Expected 'gb,plain' -Actual ((@($withT.jobs.Keys) | Sort-Object) -join ',') -Name 'presentmon opens gpu-bench only'
        Assert-Equal -Expected 'D:\pm\PresentMon.exe' -Actual $withT.tools.presentmon.path -Name 'tool path is kept'
    }

    Test-Case 'merge: a script shared with a job that stays is kept' {
        $jobP = '{"jobs":{"a":{"script":"s.ps1","requires":"projects"},"b":{"script":"s.ps1"}}}'
        $m = Invoke-TestMerge -Packages @(@{ Json = $jobP; Scripts = @('s.ps1') })
        Assert-Equal -Expected 's.ps1' -Actual (@($m.scripts.Keys) -join ',') -Name 'the shared script stays'
        $mixed = '{"jobs":{"a":{"script":"S.ps1","requires":"projects"},"b":{"script":"s.ps1"}}}'
        $m2 = Invoke-TestMerge -Packages @(@{ Json = $mixed; Scripts = @('s.ps1') })
        Assert-Equal -Expected 1 -Actual @($m2.scripts.Keys).Count -Name 'a shared script in another case stays too'
    }

    $staleCases = @(
        @{ N = 'a leftover script'; Ex = @('a.ps1', 'old.ps1'); Wa = @('a.ps1'); Want = 'old.ps1' }
        @{ N = 'nothing stale'; Ex = @('a.ps1'); Wa = @('a.ps1'); Want = '' }
        @{ N = 'a different case is the same script'; Ex = @('A.PS1'); Wa = @('a.ps1'); Want = '' }
        @{ N = 'only .ps1 files are candidates'; Ex = @('keep.txt', 'x.PS1'); Wa = @(); Want = 'x.PS1' }
        @{ N = 'nothing wanted removes every script'; Ex = @('a.ps1', 'b.ps1'); Wa = @(); Want = 'a.ps1,b.ps1' }
        @{ N = 'nothing existing'; Ex = @(); Wa = @('a.ps1'); Want = '' }
    )
    foreach ($c in $staleCases) {
        Test-Case ('stale scripts: ' + $c.N) {
            $got = @(Get-WinBridgeStaleScripts -Existing $c.Ex -Wanted $c.Wa)
            Assert-Equal -Expected $c.Want -Actual (($got | Sort-Object) -join ',') -Name 'names to delete'
        }
    }

    Test-Case 'installer deletes stale scripts only from the top of scripts\ and tolerates a file in use' {
        $src = Get-Content -LiteralPath (Join-Path $bootstrapRoot 'jobs\Install-WinBridgeJobs.ps1') -Raw
        Assert-True ($src -match 'Get-WinBridgeStaleScripts') -Name 'the installer asks the pure function'
        Assert-True ($src -match 'Get-ChildItem -LiteralPath \(Join-Path \$Root ''scripts''\) -Filter ''\*\.ps1'' -File') -Name 'top-level .ps1 files only'
        Assert-True ($src -notmatch 'scripts[^\r\n]*-Recurse') -Name 'no -Recurse over scripts'
        Assert-True ($src -match 'Write-Warning') -Name 'a failed delete warns'
    }

    Test-Case 'merge: apps still validate and merge as before' {
        $json = '{"jobs":{},"apps":{"calc":{"path":"C:\\Windows\\System32\\calc.exe","args":"^[a-z]+$"},"tool":{"path":"D:\\apps\\t.exe","sha256":"' + $shaA + '","run_as":"admin"}}}'
        $m = Invoke-TestMerge -Packages @(@{ Json = $json })
        Assert-Equal -Expected 'user' -Actual $m.apps.calc.run_as -Name 'default run_as'
        Assert-Equal -Expected 'admin' -Actual $m.apps.tool.run_as -Name 'given run_as'
        Assert-Equal -Expected 0 -Actual $m.projects.Count -Name 'no projects without the key'
        $bad = Get-TestMergeError -Packages @(@{ Json = '{"jobs":{},"apps":{"x":{"path":"C:\\Windows\\x.exe","args":".*"}}}' })
        Assert-True ($bad -match 'args regex') -Name 'the args regex rule is kept' -Detail $bad
    }

    # events job: the filters, the formatter and the reader wrapper are pure; Get-WinEvent only runs in events.ps1.
    . (Join-Path $bootstrapRoot 'jobs\lib\WinBridgeEvents.ps1')
    $evNow = [datetime]'2026-12-12T12:00:00'
    function Get-EvRules {
        param([string]$Kind)
        return @(Get-WinBridgeEventFilter -Kind $Kind -Hours 24 -Now $evNow)
    }
    function New-FakeEvent {
        param([datetime]$Time = $evNow, [string]$Provider = 'Application Error', [int]$Id = 1000, [string]$Message = 'm', [object[]]$Props = @())
        return [pscustomobject]@{ TimeCreated = $Time; ProviderName = $Provider; Id = $Id; Message = $Message; Properties = @($Props | ForEach-Object { [pscustomobject]@{ Value = $_ } }) }
    }
    function Get-EvError {
        param([scriptblock]$Body)
        try { & $Body | Out-Null } catch { return $_.Exception.Message }
        return ''
    }
    $noEventsReader = {
        param($f, $m)
        $rec = New-Object Management.Automation.ErrorRecord ([Exception]'No events were found'), 'NoMatchingEventsFound,Microsoft.PowerShell.Commands.GetWinEventCommand', ([Management.Automation.ErrorCategory]::ObjectNotFound), $null
        throw $rec
    }

    Test-Case 'events filter crash: one sub-rule per provider, each with its own ids' {
        $r = Get-EvRules 'crash'
        Assert-Equal -Expected 3 -Actual $r.Count -Name 'three sub-rules'
        Assert-True ($r[0] -is [hashtable]) -Name 'each rule is a hashtable'
        $byProv = @{}
        foreach ($x in $r) { $byProv[[string]$x.ProviderName] = $x }
        Assert-Equal -Expected 'Application' -Actual $byProv['Application Error'].LogName -Name 'log'
        Assert-Equal -Expected '1000' -Actual (@($byProv['Application Error'].Id) -join ',') -Name 'Application Error id'
        Assert-Equal -Expected '1002' -Actual (@($byProv['Application Hang'].Id) -join ',') -Name 'Application Hang id'
        Assert-Equal -Expected '1001' -Actual (@($byProv['Windows Error Reporting'].Id) -join ',') -Name 'WER id'
        Assert-True (-not $byProv['Application Error'].ContainsKey('Level')) -Name 'crash has no level filter'
    }

    Test-Case 'events filter gpu: Display 4101 has no level, vendor drivers are level 1-2' {
        $r = Get-EvRules 'gpu'
        Assert-Equal -Expected 2 -Actual $r.Count -Name 'two sub-rules'
        $display = @($r | Where-Object { @($_.ProviderName) -contains 'Display' })
        Assert-Equal -Expected 1 -Actual $display.Count -Name 'one Display rule'
        Assert-Equal -Expected '4101' -Actual (@($display[0].Id) -join ',') -Name 'Display id'
        Assert-True (-not $display[0].ContainsKey('Level')) -Name '4101 is a warning, so it carries no level'
        $vendor = @($r | Where-Object { @($_.ProviderName) -contains 'nvlddmkm' })
        Assert-Equal -Expected 1 -Actual $vendor.Count -Name 'one vendor rule'
        Assert-Equal -Expected 'amdkmdag,amdwddmg,igfx,nvlddmkm' -Actual ((@($vendor[0].ProviderName) | Sort-Object) -join ',') -Name 'vendor providers'
        Assert-Equal -Expected '1,2' -Actual (@($vendor[0].Level) -join ',') -Name 'vendor level'
        Assert-Equal -Expected 'System' -Actual $vendor[0].LogName -Name 'log'
    }

    Test-Case 'events filter system: service, power, shutdown and hardware sub-rules' {
        $r = Get-EvRules 'system'
        Assert-Equal -Expected 4 -Actual $r.Count -Name 'four sub-rules'
        $scm = @($r | Where-Object { @($_.ProviderName) -contains 'Service Control Manager' })
        Assert-Equal -Expected '7000,7009,7023,7024,7031,7034' -Actual ((@($scm[0].Id) | Sort-Object) -join ',') -Name 'SCM ids'
        $kp = @($r | Where-Object { @($_.ProviderName) -contains 'Microsoft-Windows-Kernel-Power' })
        Assert-Equal -Expected '41' -Actual (@($kp[0].Id) -join ',') -Name 'Kernel-Power id'
        $el = @($r | Where-Object { @($_.ProviderName) -contains 'EventLog' })
        Assert-Equal -Expected '6008' -Actual (@($el[0].Id) -join ',') -Name 'EventLog id'
        $hw = @($r | Where-Object { @($_.ProviderName) -contains 'Ntfs' })
        Assert-Equal -Expected 'disk,Microsoft-Windows-WHEA-Logger,Ntfs' -Actual ((@($hw[0].ProviderName) | Sort-Object) -join ',') -Name 'hardware providers'
        Assert-Equal -Expected '1,2' -Actual (@($hw[0].Level) -join ',') -Name 'hardware level'
        Assert-True (-not $hw[0].ContainsKey('Id')) -Name 'hardware rule has no id filter'
    }

    Test-Case 'events filter all: the union of the three kinds, StartTime from Hours' {
        $all = Get-EvRules 'all'
        Assert-Equal -Expected 9 -Actual $all.Count -Name '3 + 2 + 4 sub-rules'
        foreach ($x in $all) { Assert-Equal -Expected ($evNow.AddHours(-24)) -Actual $x.StartTime -Name 'StartTime' }
        $one = @(Get-WinBridgeEventFilter -Kind 'gpu' -Hours 168 -Now $evNow)
        Assert-Equal -Expected ($evNow.AddHours(-168)) -Actual $one[0].StartTime -Name 'StartTime for 168 hours'
    }

    Test-Case 'events filter never names the Security log' {
        foreach ($x in (Get-EvRules 'all')) {
            Assert-True (@('Application', 'System') -ccontains $x.LogName) -Name 'only Application or System' -Detail $x.LogName
            foreach ($k in $x.Keys) { Assert-True (([string]($x[$k] -join ',')) -notmatch 'Security') -Name 'no value mentions Security' }
        }
        $src = Get-Content -LiteralPath (Join-Path $bootstrapRoot 'jobs\lib\WinBridgeEvents.ps1') -Raw
        Assert-True ($src -notmatch "LogName\s*=\s*'Security'") -Name 'the library never asks for the Security log'
    }

    $evFilterErrors = @(
        @{ N = 'Hours 0'; Kind = 'all'; Hours = 0 }
        @{ N = 'Hours 169'; Kind = 'all'; Hours = 169 }
        @{ N = 'Hours -5'; Kind = 'gpu'; Hours = -5 }
        @{ N = 'an unknown Kind'; Kind = 'security'; Hours = 24 }
        @{ N = 'Kind in another letter case'; Kind = 'GPU'; Hours = 24 }
        @{ N = 'an empty Kind'; Kind = ''; Hours = 24 }
    )
    foreach ($c in $evFilterErrors) {
        Test-Case ('events filter rejects ' + $c.N) {
            $k = $c.Kind; $h = $c.Hours
            Assert-Throws -Body { Get-WinBridgeEventFilter -Kind $k -Hours $h -Now $evNow } -Name 'it throws'
        }
    }

    Test-Case 'events format: one line with time, type, provider and id, subject and message' {
        $e = New-FakeEvent -Time ([datetime]'2026-12-12T09:05:07') -Provider 'Application Error' -Id 1000 -Message 'Faulting application' -Props @('game.exe', '1.0', '0', 'ntdll.dll')
        $line = Format-WinBridgeEvent -Event $e -Kind 'crash'
        Assert-Equal -Expected '2026-12-12 09:05:07 | crash | Application Error 1000 | game.exe (ntdll.dll) | Faulting application' -Actual $line -Name 'line'
    }

    Test-Case 'events format: a multi-line message becomes one line of at most 300 characters' {
        $long = 'first line' + "`r`n" + ('x' * 900) + "`n" + 'last'
        $line = Format-WinBridgeEvent -Event (New-FakeEvent -Message $long) -Kind 'crash'
        Assert-True ($line -notmatch '[\x00-\x1f\x7f]') -Name 'no line break or control character' -Detail $line
        $msg = ($line -split ' \| ', 5)[4]
        Assert-Equal -Expected 'first line' -Actual $msg -Name 'only the first line of the message'
        $big = Format-WinBridgeEvent -Event (New-FakeEvent -Message ('y' * 900)) -Kind 'crash'
        Assert-Equal -Expected 300 -Actual (($big -split ' \| ', 5)[4]).Length -Name 'truncated to 300'
        $ctl = Format-WinBridgeEvent -Event (New-FakeEvent -Message ("a" + [char]7 + "b" + [char]9 + "c" + [char]0x2028 + "d")) -Kind 'crash'
        Assert-True ($ctl -notmatch '[\x00-\x1f\x7f\u0085\u2028\u2029]') -Name 'control characters are gone' -Detail $ctl
    }

    Test-Case 'events format: the user profile folder becomes %USERPROFILE%' {
        $msg = 'Faulting module path: C:\Users\alice\AppData\Local\Game\x.dll and c:\users\bob\Desktop\y.exe'
        $line = Format-WinBridgeEvent -Event (New-FakeEvent -Message $msg -Props @('C:\Users\alice\g.exe', '1', '0', 'C:\Users\alice\x.dll')) -Kind 'crash'
        Assert-True ($line -notmatch 'alice|bob') -Name 'no user name left' -Detail $line
        Assert-True ($line.Contains('%USERPROFILE%\AppData\Local\Game\x.dll')) -Name 'replaced in the message' -Detail $line
        Assert-True ($line.Contains('%USERPROFILE%\Desktop\y.exe')) -Name 'replaced in the second path' -Detail $line
    }

    $evProfileCases = @(
        @{ N = 'two paths in one text'; In = 'profile C:\Users\alice and D:\Users\alice;'; Want = 'profile %USERPROFILE% and %USERPROFILE%;' }
        @{ N = 'a path at the end'; In = 'at C:\Users\alice'; Want = 'at %USERPROFILE%' }
        @{ N = 'a path with forward slashes'; In = 'at C:/Users/alice/x/y.dll ok'; Want = 'at %USERPROFILE%/x/y.dll ok' }
        @{ N = 'a quoted path'; In = 'open "C:\Users\alice\a.txt" now'; Want = 'open "%USERPROFILE%\a.txt" now' }
        @{ N = 'a path with a trailing backslash'; In = 'C:\Users\alice\'; Want = '%USERPROFILE%\' }
        @{ N = 'a name with a space before a separator'; In = 'C:\Users\alice doe\AppData\x.exe'; Want = '%USERPROFILE%\AppData\x.exe' }
        @{ N = 'a name with a space and forward slashes'; In = 'C:/Users/alice doe/x'; Want = '%USERPROFILE%/x' }
        @{ N = 'a UNC path is left alone'; In = '\\server\share\Users\alice\x'; Want = '\\server\share\Users\alice\x' }
    )
    foreach ($c in $evProfileCases) {
        Test-Case ('events format: profile redaction, ' + $c.N) {
            Assert-Equal -Expected $c.Want -Actual (ConvertTo-WinBridgeEventText $c.In) -Name 'text'
        }
    }

    Test-Case 'events name filter looks at the redacted text, not at the user name' {
        $e = New-FakeEvent -Message 'Faulting path C:\Users\alice\y\game.exe'
        Assert-True (-not (Test-WinBridgeEventName -Event $e -Name 'alice')) -Name 'the user name is not searchable'
        Assert-True (Test-WinBridgeEventName -Event $e -Name 'game.exe') -Name 'the rest still is'
    }

    Test-Case 'events format: a very long subject is cut to 100 and the line has a fixed ceiling' {
        $e = New-FakeEvent -Message ('m' * 900) -Props @(('p' * 500), '1', '0', ('q' * 500))
        $line = Format-WinBridgeEvent -Event $e -Kind 'crash'
        $parts = $line -split ' \| ', 5
        Assert-Equal -Expected 100 -Actual $parts[3].Length -Name 'subject length'
        # 19 time + 3 + 5 kind + 3 + 'Application Error 1000' (22) + 3 + 100 subject + 3 + 300 message
        Assert-Equal -Expected 458 -Actual $line.Length -Name 'the longest possible line'
    }

    Test-Case 'events format: an event without a time shows a dash and sorts last' {
        $e = New-FakeEvent -Message 'no time'
        $e.TimeCreated = $null
        $line = Format-WinBridgeEvent -Event $e -Kind 'crash'
        Assert-True ($line.StartsWith('- | crash | ')) -Name 'dash as the time' -Detail $line
        $reader = {
            param($f, $m)
            if ([string]@($f.ProviderName)[0] -ne 'Application Error') { return @() }
            $n = New-FakeEvent -Message 'no time'; $n.TimeCreated = $null
            return @($n, (New-FakeEvent -Time $evNow.AddMinutes(-3) -Message 'dated'))
        }
        $r = Invoke-WinBridgeEvents -Kind 'crash' -Hours 24 -Max 5 -Name '' -Reader $reader -Now $evNow
        $lines = @($r.Lines | Where-Object { $_ -match ' \| ' })
        Assert-Equal -Expected 2 -Actual $lines.Count -Name 'both events are listed'
        Assert-True ($lines[0].EndsWith('dated')) -Name 'the dated one first' -Detail $lines[0]
        Assert-True ($lines[1].StartsWith('- |')) -Name 'the undated one last' -Detail $lines[1]
    }

    Test-Case 'events format: C1, bidi and zero-width characters become spaces' {
        $raw = 'a' + [char]0x9b + '31mB' + [char]0x202e + 'C' + [char]0x200b + 'D' + [char]0xfeff + 'E' + [char]0x2066
        $t = ConvertTo-WinBridgeEventText $raw
        Assert-True ($t -notmatch ('[' + [char]0x80 + '-' + [char]0x9f + [char]0x200b + '-' + [char]0x200f + [char]0x202a + '-' + [char]0x202e + [char]0x2060 + '-' + [char]0x2064 + [char]0x2066 + '-' + [char]0x2069 + [char]0xfeff + ']')) -Name 'none left' -Detail $t
        Assert-True ($t.Contains('31mB') -and $t.Contains('C') -and $t.Contains('E')) -Name 'the letters stay' -Detail $t
    }

    Test-Case 'events format: null entries in Properties do not throw and give a dash subject' {
        $e = New-FakeEvent -Provider 'Application Error' -Id 1000
        $e.Properties = @($null, $null, $null, $null)
        $line = Format-WinBridgeEvent -Event $e -Kind 'crash'
        Assert-Equal -Expected '-' -Actual (Get-WinBridgeEventSubject $e) -Name 'subject'
        Assert-True ($line.Contains('| Application Error 1000 | - |')) -Name 'line' -Detail $line
    }

    Test-Case 'events: with a name, each rule keeps at most Max events before merging' {
        $reader = {
            param($f, $m)
            if ([string]@($f.ProviderName)[0] -ne 'Application Error') { return @() }
            return @(1..1000 | ForEach-Object { New-FakeEvent -Time $evNow.AddMinutes(-$_) -Message 'game.exe crashed' })
        }
        $r = Invoke-WinBridgeEvents -Kind 'crash' -Hours 24 -Max 1 -Name 'game' -Reader $reader -Now $evNow
        Assert-Equal -Expected 1 -Actual $r.Total -Name 'total'
        Assert-True ((@($r.KeptPerRule | Measure-Object -Maximum).Maximum) -le 1) -Name 'kept per rule' -Detail ($r.KeptPerRule -join ',')
    }

    Test-Case 'events format: subject by provider, and a dash when the event has none' {
        $hang = Format-WinBridgeEvent -Event (New-FakeEvent -Provider 'Application Hang' -Id 1002 -Props @('game.exe')) -Kind 'crash'
        Assert-True ($hang.Contains('| game.exe |')) -Name 'hang subject' -Detail $hang
        $scm = Format-WinBridgeEvent -Event (New-FakeEvent -Provider 'Service Control Manager' -Id 7034 -Props @('Spooler')) -Kind 'system'
        Assert-True ($scm.Contains('| Spooler |')) -Name 'service name' -Detail $scm
        $none = Format-WinBridgeEvent -Event (New-FakeEvent -Provider 'disk' -Id 7) -Kind 'system'
        Assert-True ($none.Contains('| disk 7 | - |')) -Name 'dash' -Detail $none
    }

    $evNameCases = @(
        @{ N = 'a dot is literal'; Name = 'a.b'; Msg = 'axb.exe crashed'; Want = $false }
        @{ N = 'a dot matches itself'; Name = 'a.b'; Msg = 'a.b crashed'; Want = $true }
        @{ N = 'letter case is ignored'; Name = 'GAME.EXE'; Msg = 'game.exe crashed'; Want = $true }
        @{ N = 'regex characters are text'; Name = 'a-b_c'; Msg = 'aXb_c'; Want = $false }
        @{ N = 'an empty name does not filter'; Name = ''; Msg = 'anything'; Want = $true }
        @{ N = 'a name that is absent'; Name = 'other.exe'; Msg = 'game.exe'; Want = $false }
    )
    foreach ($c in $evNameCases) {
        Test-Case ('events name filter: ' + $c.N) {
            Assert-Equal -Expected $c.Want -Actual (Test-WinBridgeEventName -Event (New-FakeEvent -Message $c.Msg) -Name $c.Name) -Name 'match'
        }
    }
    Test-Case 'events name filter also looks at the program of the event' {
        $e = New-FakeEvent -Message 'generic text' -Props @('game.exe', '1', '0', 'ntdll.dll')
        Assert-True (Test-WinBridgeEventName -Event $e -Name 'game.exe') -Name 'program name'
    }

    Test-Case 'events run: no matching events gives 0 events and no error' {
        $r = Invoke-WinBridgeEvents -Kind 'all' -Hours 24 -Max 10 -Name '' -Reader $noEventsReader -Now $evNow
        Assert-Equal -Expected 0 -Actual @($r.Lines | Where-Object { $_ -match ' \| ' }).Count -Name 'no event lines'
        Assert-Equal -Expected '0 eventos' -Actual (@($r.Lines) -join '') -Name 'text'
        Assert-Equal -Expected 0 -Actual $r.Total -Name 'total'
    }

    Test-Case 'events run: a provider missing on this PC counts as zero and does not hide the others' {
        # Get-WinEvent fails the whole query when any listed provider is not installed (seen on a PC without AMD/NVIDIA/Intel drivers).
        $reader = {
            param($f, $m)
            $missing = @('amdkmdag', 'nvlddmkm', 'igfx')
            if (@($f.ProviderName | Where-Object { $missing -contains $_ }).Count -gt 0) {
                throw (New-Object Management.Automation.ErrorRecord ([Exception]'no provider'), 'NoMatchingProvidersFound,Microsoft.PowerShell.Commands.GetWinEventCommand', ([Management.Automation.ErrorCategory]::ObjectNotFound), $null)
            }
            if (@($f.ProviderName) -contains 'amdwddmg') { return @(New-FakeEvent -Time $evNow.AddMinutes(-2) -Provider 'amdwddmg' -Id 1 -Message 'gpu fault') }
            return @()
        }
        $r = Invoke-WinBridgeEvents -Kind 'gpu' -Hours 24 -Max 10 -Name '' -Reader $reader -Now $evNow
        Assert-Equal -Expected 1 -Actual $r.Total -Name 'the installed provider still reports'
        Assert-True ((@($r.Lines) -join "`n") -match 'gpu fault') -Name 'its event is listed'
    }

    Test-Case 'events run: events of several providers in one rule are merged newest first and cut to Max' {
        $reader = {
            param($f, $m)
            switch ($f.ProviderName) {
                'amdkmdag' { return @((New-FakeEvent -Time $evNow.AddMinutes(-1) -Provider 'amdkmdag' -Id 1 -Message 'amd newest'), (New-FakeEvent -Time $evNow.AddMinutes(-9) -Provider 'amdkmdag' -Id 1 -Message 'amd oldest')) }
                'nvlddmkm' { return @(New-FakeEvent -Time $evNow.AddMinutes(-5) -Provider 'nvlddmkm' -Id 1 -Message 'nv middle') }
            }
            return @()
        }
        $r = Invoke-WinBridgeEvents -Kind 'gpu' -Hours 24 -Max 2 -Name '' -Reader $reader -Now $evNow
        $text = (@($r.Lines) -join "`n")
        Assert-Equal -Expected 2 -Actual $r.Total -Name 'cut to Max across providers'
        Assert-True ($text -match '(?s)amd newest.*nv middle') -Name 'newest first across providers' -Detail $text
        Assert-True ($text -notmatch 'amd oldest') -Name 'the oldest is the one dropped' -Detail $text
    }

    Test-Case 'events run: any other reader error is not swallowed' {
        $reader = { param($f, $m) throw 'The RPC server is unavailable' }
        $msg = Get-EvError { Invoke-WinBridgeEvents -Kind 'crash' -Hours 24 -Max 10 -Name '' -Reader $reader -Now $evNow }
        Assert-True ($msg -match 'RPC server') -Name 'the error comes out' -Detail $msg
        $acc = { param($f, $m) throw (New-Object Management.Automation.ErrorRecord ([Exception]'denied'), 'AccessDenied,Microsoft.PowerShell.Commands.GetWinEventCommand', ([Management.Automation.ErrorCategory]::PermissionDenied), $null) }
        $msg2 = Get-EvError { Invoke-WinBridgeEvents -Kind 'crash' -Hours 24 -Max 10 -Name '' -Reader $acc -Now $evNow }
        Assert-True ($msg2 -match 'denied') -Name 'an error id that is not NoMatchingEventsFound still fails' -Detail $msg2
    }

    Test-Case 'events run: merges the sub-rules, newest first, cut to Max, with a total per type' {
        $reader = {
            param($f, $m)
            $p = [string]@($f.ProviderName)[0]
            if ($p -eq 'Application Error') {
                return @((New-FakeEvent -Time $evNow.AddMinutes(-10) -Provider 'Application Error' -Id 1000 -Message 'old crash'), (New-FakeEvent -Time $evNow.AddMinutes(-1) -Provider 'Application Error' -Id 1000 -Message 'new crash'))
            }
            if ($p -eq 'Display') { return @(New-FakeEvent -Time $evNow.AddMinutes(-5) -Provider 'Display' -Id 4101 -Message 'driver recovered') }
            return @()
        }
        $r = Invoke-WinBridgeEvents -Kind 'all' -Hours 24 -Max 10 -Name '' -Reader $reader -Now $evNow
        $lines = @($r.Lines | Where-Object { $_ -match ' \| ' })
        Assert-Equal -Expected 3 -Actual $lines.Count -Name 'three events'
        Assert-True ($lines[0].EndsWith('new crash')) -Name 'newest first' -Detail $lines[0]
        Assert-True ($lines[1].EndsWith('driver recovered')) -Name 'then the display event' -Detail $lines[1]
        Assert-True ($lines[2].EndsWith('old crash')) -Name 'oldest last' -Detail $lines[2]
        Assert-Equal -Expected 3 -Actual $r.Total -Name 'total'
        Assert-Equal -Expected 2 -Actual $r.Counts['crash'] -Name 'crash count'
        Assert-Equal -Expected 1 -Actual $r.Counts['gpu'] -Name 'gpu count'
        Assert-Equal -Expected 0 -Actual $r.Counts['system'] -Name 'system count'
        $cut = Invoke-WinBridgeEvents -Kind 'all' -Hours 24 -Max 2 -Name '' -Reader $reader -Now $evNow
        Assert-Equal -Expected 2 -Actual @($cut.Lines | Where-Object { $_ -match ' \| ' }).Count -Name 'cut to Max'
        Assert-True (-not (@($cut.Lines) -join "`n").Contains('old crash')) -Name 'the oldest is the one dropped'
    }

    Test-Case 'events run: Name filters literally and the reader is asked for more than Max' {
        $script:evAsked = @()
        $reader = {
            param($f, $m)
            $script:evAsked += $m
            if ([string]@($f.ProviderName)[0] -ne 'Application Error') { return @() }
            return @((New-FakeEvent -Time $evNow.AddMinutes(-1) -Message 'axb.exe crashed'), (New-FakeEvent -Time $evNow.AddMinutes(-2) -Message 'a.b crashed'))
        }
        $r = Invoke-WinBridgeEvents -Kind 'crash' -Hours 24 -Max 5 -Name 'a.b' -Reader $reader -Now $evNow
        $lines = @($r.Lines | Where-Object { $_ -match ' \| ' })
        Assert-Equal -Expected 1 -Actual $lines.Count -Name 'only the literal match'
        Assert-True ($lines[0].EndsWith('a.b crashed')) -Name 'the right one' -Detail $lines[0]
        Assert-True ($script:evAsked[0] -gt 5) -Name 'with a Name the reader reads more than Max' -Detail ([string]$script:evAsked[0])
    }

    $evRunErrors = @(
        @{ N = 'Max 0'; A = @{ Kind = 'crash'; Hours = 24; Max = 0; Name = '' } }
        @{ N = 'Max 201'; A = @{ Kind = 'crash'; Hours = 24; Max = 201; Name = '' } }
        @{ N = 'a Name with a space'; A = @{ Kind = 'crash'; Hours = 24; Max = 5; Name = 'a b' } }
        @{ N = 'a Name over 60 characters'; A = @{ Kind = 'crash'; Hours = 24; Max = 5; Name = ('n' * 61) } }
        @{ N = 'Hours 169'; A = @{ Kind = 'crash'; Hours = 169; Max = 5; Name = '' } }
        @{ N = 'an unknown Kind'; A = @{ Kind = 'security'; Hours = 24; Max = 5; Name = '' } }
    )
    foreach ($c in $evRunErrors) {
        Test-Case ('events run rejects ' + $c.N + ' before reading anything') {
            $a = $c.A
            $script:evCalled = $false
            $reader = { param($f, $m) $script:evCalled = $true; return @() }
            Assert-Throws -Body { Invoke-WinBridgeEvents -Kind $a.Kind -Hours $a.Hours -Max $a.Max -Name $a.Name -Reader $reader -Now $evNow } -Name 'it throws'
            Assert-True (-not $script:evCalled) -Name 'the reader was not called'
        }
    }

    Test-Case 'events package: the manifest merges with the other packages and its params are the contract' {
        $pkgRoot = Join-Path $bootstrapRoot 'jobs\packages'
        $dirs = [IO.DirectoryInfo[]]@(Get-ChildItem -LiteralPath $pkgRoot -Directory | Sort-Object Name)
        Assert-True (@($dirs | Where-Object { $_.Name -eq 'events' }).Count -eq 1) -Name 'the events package exists'
        $m = Merge-WinBridgePackages -PackageDirs $dirs -Root $mergeRoot -TrustedRoots $mergeTrusted
        Assert-True ($m.jobs.Contains('events')) -Name 'the events job is in the merged manifest'
        $j = $m.jobs['events']
        Assert-Equal -Expected 'events.ps1' -Actual $j.script -Name 'script'
        Assert-Equal -Expected 1 -Actual $j.session -Name 'session'
        Assert-Equal -Expected 60 -Actual $j.timeout_s -Name 'timeout'
        Assert-Equal -Expected 'Hours,Kind,Max,Name' -Actual ((@($j.params.Keys) | Sort-Object) -join ',') -Name 'params'
        $ok = @{ Kind = @('crash', 'gpu', 'system', 'all'); Hours = @('1', '9', '10', '99', '100', '159', '160', '168'); Max = @('1', '9', '10', '99', '100', '199', '200'); Name = @('', 'a', 'game.exe', 'A_b-1.x', ('n' * 60)) }
        $bad = @{ Kind = @('', 'GPU', 'security', 'all ', 'crash|gpu'); Hours = @('', '0', '00', '01', '169', '170', '1000', '-1', '1.5', '24 '); Max = @('', '0', '201', '300', '1000', '05'); Name = @('a b', ('n' * 61), 'a*', 'a"b', 'a\b', ('a' + [char]10)) }
        foreach ($k in @('Kind', 'Hours', 'Max', 'Name')) {
            $re = '\A(?:' + [string]$j.params[$k] + ')\z'
            foreach ($v in $ok[$k]) { Assert-True ($v -cmatch $re) -Name ($k + ' accepts [' + $v + ']') }
            foreach ($v in $bad[$k]) { Assert-True ($v -cnotmatch $re) -Name ($k + ' rejects [' + $v + ']') }
        }
    }

    Test-Case 'events script: read-only, ASCII, loads its library and never touches Security' {
        $evScript = Get-Content -LiteralPath (Join-Path $bootstrapRoot 'jobs\packages\events\scripts\events.ps1') -Raw
        Assert-True ($evScript -match "lib\\WinBridgeEvents\.ps1") -Name 'it loads the library from lib'
        Assert-True ($evScript -match 'Get-WinEvent') -Name 'it reads with Get-WinEvent'
        foreach ($f in @('jobs\packages\events\scripts\events.ps1', 'jobs\lib\WinBridgeEvents.ps1')) {
            $text = Get-Content -LiteralPath (Join-Path $bootstrapRoot $f) -Raw
            Assert-True ($text -notmatch 'Invoke-Expression|\biex\b') -Name ($f + ' has no Invoke-Expression')
            Assert-True ($text -notmatch '(?i)Security') -Name ($f + ' does not mention Security')
            $mut = [regex]::Match($text, '(?i)\b(Set|New|Remove|Clear|Stop|Start|Restart)-(?!WinBridge)\w+')
            Assert-True (-not $mut.Success) -Name ($f + ' calls no mutating cmdlet') -Detail ('matched [' + $mut.Value + '] on line: ' + (($text -split "\r?\n" | Where-Object { $_.Contains($mut.Value) } | Select-Object -First 1)))
            Assert-True ($text -cnotmatch '[^\x00-\x7F]') -Name ($f + ' is ASCII')
        }
    }

    $cmdLineCases = @(
        @{ Args = @('simple'); Want = '"C:\a b\x.exe" simple' }
        @{ Args = @('a b'); Want = '"C:\a b\x.exe" "a b"' }
        @{ Args = @('x"y'); Want = '"C:\a b\x.exe" "x\"y"' }
        @{ Args = @('c:\my dir\'); Want = '"C:\a b\x.exe" "c:\my dir\\"' }
        @{ Args = @('c:\dir\'); Want = '"C:\a b\x.exe" c:\dir\' }
        @{ Args = @('a\"b c'); Want = '"C:\a b\x.exe" "a\\\"b c"' }
        @{ Args = @(''); Want = '"C:\a b\x.exe" ""' }
        @{ Args = @(); Want = '"C:\a b\x.exe"' }
        @{ Args = @(('t' + [char]9 + 'x'), 'y'); Want = '"C:\a b\x.exe" "t' + [char]9 + 'x" y' }
    )
    foreach ($c in $cmdLineCases) {
        Test-Case ('command line for [' + ($c.Args -join '|') + ']') {
            Assert-Equal -Expected $c.Want -Actual (ConvertTo-WinBridgeCommandLine -Exe 'C:\a b\x.exe' -Arguments $c.Args) -Name 'command line'
        }
    }

    Test-Case 'the launcher library defines nothing Windows-only until Initialize-WinBridgeLauncher runs' {
        Assert-True ($null -ne (Get-Command Initialize-WinBridgeLauncher -ErrorAction SilentlyContinue)) -Name 'initializer exists'
        Assert-True ($null -ne (Get-Command Get-WinBridgeShellPid -ErrorAction SilentlyContinue)) -Name 'shell pid function exists'
        $src = Get-Content -LiteralPath (Join-Path $bootstrapRoot 'jobs\packages\apps\scripts\app-run.ps1') -Raw
        Assert-True ($src -notmatch 'class ShellLauncher|ShellLauncher\]') -Name 'app-run no longer carries its own launcher'
        Assert-True ($src -match '\[WinBridgeLauncher\]::Start') -Name 'app-run uses the shared launcher'
    }

    Test-Case 'app-run: a process that exited without a window gets the launcher note, and the contract lines stay' {
        $src = Get-Content -LiteralPath (Join-Path $bootstrapRoot 'jobs\packages\apps\scripts\app-run.ps1') -Raw
        Assert-True ($src -match 'note: the process exited before showing a window: a launcher may have opened the app in another process \(look for it with Processes\), or the app closed at start') -Name 'the exited note is there'
        Assert-True ($src -match '\$p\.HasExited\)\s*\{\s*Write-Output ''note: the process exited') -Name 'the note is chosen by HasExited'
        Assert-True ($src -match "warning: no window matching") -Name 'the no-window warning stays for a live process'
        foreach ($line in "'pid={0}'", "'window={0}'", "'exited={0}'") { Assert-True ($src.Contains($line)) -Name ('contract line ' + $line) }
    }

    # build-test.ps1 only defines its pure functions when dot-sourced; the body needs Windows.
    $btScript = Join-Path $bootstrapRoot 'jobs\packages\build-test\scripts\build-test.ps1'
    . $btScript -Project 'x'
    $btManifest = '{"projects":{"demo":{"path":"C:\\src\\demo","timeout_s":600,' +
        '"build":{"exe":"C:\\Go\\go.exe","args":["build","./..."]},"test":{"exe":"C:\\Go\\go.exe","args":["test"]}},' +
        '"buildonly":{"path":"C:\\src\\b","timeout_s":30,"build":{"exe":"C:\\Go\\go.exe","args":[]}}}}' | ConvertFrom-Json
    $btSink = { param($t) }

    $btPlanErrors = @(
        @{ N = 'an unknown project'; P = 'nope'; S = 'all'; Re = 'project not allowed: nope' }
        @{ N = 'a name that differs only by case'; P = 'Demo'; S = 'all'; Re = 'project not allowed: Demo' }
        @{ N = 'an intrinsic member name'; P = 'Count'; S = 'all'; Re = 'project not allowed' }
        @{ N = 'a test step the project lacks'; P = 'buildonly'; S = 'test'; Re = 'project buildonly has no test step' }
    )
    foreach ($c in $btPlanErrors) {
        Test-Case ('build-test plan rejects ' + $c.N) {
            $msg = ''
            try { Get-WinBridgeBuildPlan -Manifest $btManifest -Project $c.P -Step $c.S | Out-Null } catch { $msg = $_.Exception.Message }
            Assert-True ($msg -match $c.Re) -Name 'the message names the problem' -Detail $msg
        }
    }

    Test-Case 'build-test plan: all means build then test, the ones that exist' {
        $p = @(Get-WinBridgeBuildPlan -Manifest $btManifest -Project 'demo' -Step 'all')
        Assert-Equal -Expected 'build,test' -Actual (($p | ForEach-Object { $_.name }) -join ',') -Name 'order'
        Assert-Equal -Expected 'C:\src\demo' -Actual $p[0].dir -Name 'dir'
        Assert-Equal -Expected 600 -Actual $p[0].timeout_s -Name 'timeout'
        Assert-Equal -Expected 'build|./...' -Actual ($p[0].args -join '|') -Name 'args'
        $b = @(Get-WinBridgeBuildPlan -Manifest $btManifest -Project 'buildonly' -Step 'all')
        Assert-Equal -Expected 1 -Actual $b.Count -Name 'a project without test runs build only'
    }

    Test-Case 'build-test run: a failing build stops the plan and reports its exit code' {
        $script:btCalls = @()
        $runner = { param($s) $script:btCalls += $s.name; @{ code = 3; timedout = $false; stdout = 'boom'; stderr = '' } }
        $plan = Get-WinBridgeBuildPlan -Manifest $btManifest -Project 'demo' -Step 'all'
        $r = Invoke-WinBridgeBuildPlan -Plan $plan -Runner $runner -Project 'demo' -Step 'all' -Writer $btSink
        Assert-Equal -Expected 1 -Actual $script:btCalls.Count -Name 'runner calls'
        Assert-Equal -Expected 3 -Actual $r.exit_code -Name 'exit code of the build'
    }

    Test-Case 'build-test run: two passing steps give exit code 0 and a header per step' {
        $script:btCalls = @(); $script:btOut = @()
        $runner = { param($s) $script:btCalls += $s.name; @{ code = 0; timedout = $false; stdout = ('out ' + $s.name); stderr = '' } }
        $writer = { param($t) $script:btOut += $t }
        $plan = Get-WinBridgeBuildPlan -Manifest $btManifest -Project 'demo' -Step 'all'
        $r = Invoke-WinBridgeBuildPlan -Plan $plan -Runner $runner -Project 'demo' -Step 'all' -Writer $writer
        Assert-Equal -Expected 'build,test' -Actual ($script:btCalls -join ',') -Name 'steps run in order'
        Assert-Equal -Expected 0 -Actual $r.exit_code -Name 'exit code'
        Assert-Equal -Expected '== build ==|out build|== test ==|out test' -Actual ($script:btOut -join '|') -Name 'output'
        Assert-Equal -Expected '{"project":"demo","step":"all","exit_code":0' -Actual ((($r | ConvertTo-Json -Compress) -split ',"seconds"')[0]) -Name 'result shape'
    }

    $btTimeouts = @(
        @{ N = 'a killed process that reports 0'; Code = 0 }
        @{ N = 'a killed process that reports 1'; Code = 1 }
    )
    foreach ($c in $btTimeouts) {
        Test-Case ('build-test run: a timeout is never success (' + $c.N + ')') {
            $script:btOut = @()
            $code = $c.Code
            $runner = { param($s) @{ code = $code; timedout = $true; stdout = ''; stderr = '' } }
            $writer = { param($t) $script:btOut += $t }
            $plan = Get-WinBridgeBuildPlan -Manifest $btManifest -Project 'demo' -Step 'all'
            $r = Invoke-WinBridgeBuildPlan -Plan $plan -Runner $runner -Project 'demo' -Step 'all' -Writer $writer
            Assert-True ($r.exit_code -ne 0) -Name 'exit code is not 0'
            Assert-True (($script:btOut -join '|') -match 'timed out after 600 s') -Name 'the warning is printed'
        }
    }

    Test-Case 'build-test package: the job appears only with a projects registry (example)' {
        $pkg = Get-Content -LiteralPath (Join-Path $bootstrapRoot 'jobs\packages\build-test\manifest.json') -Raw
        $example = Get-Content -LiteralPath (Join-Path $bootstrapRoot 'jobs\examples\build-test\manifest.json') -Raw
        $without = Invoke-TestMerge -Packages @(@{ Json = $pkg; Scripts = @('build-test.ps1') })
        Assert-Equal -Expected 0 -Actual @($without.jobs.Keys).Count -Name 'no job without projects'
        $with = Invoke-TestMerge -Packages @(@{ Json = $pkg; Scripts = @('build-test.ps1') }, @{ Json = $example })
        Assert-Equal -Expected 'build-test' -Actual (@($with.jobs.Keys) -join ',') -Name 'job with the example'
        Assert-Equal -Expected 7260 -Actual $with.jobs['build-test'].timeout_s -Name 'timeout'
        Assert-Equal -Expected 'C:\src\demo' -Actual $with.projects.demo.path -Name 'example project'
    }

    # gpu-bench.ps1 only defines its pure functions when dot-sourced; the body needs Windows.
    . (Join-Path $bootstrapRoot 'jobs\packages\gpu-bench\scripts\gpu-bench.ps1') -App 'x'
    $pmHeader = 'Application,ProcessID,SwapChainAddress,PresentRuntime,SyncInterval,PresentFlags,AllowsTearing,PresentMode,TimeInMs,MsBetweenSimulationStart,MsBetweenPresents,MsBetweenDisplayChange,MsInPresentAPI,MsRenderPresentLatency,MsUntilDisplayed,CPUStartTimeInMs,MsBetweenAppStart,MsCPUBusy,MsCPUWait,MsGPULatency,MsGPUTime,MsGPUBusy,MsGPUWait,MsAnimationError,AnimationTime,MsFlipDelay,MsAllInputToPhotonLatency,MsClickToPhotonLatency'
    function New-PmRow {
        param([string]$Ms)
        return ('demo.exe,4242,0x155F37562B0,DXGI,0,512,1,Hardware: Independent Flip,15.1087,NA,' + $Ms + ',10.8647,0.1090,3.0361,3.1436,4.7142,10.5035,10.3945,0.1090,2.7080,10.7226,2.5764,8.1462,NA,4.7142,NA,NA,NA')
    }
    # 90 frames of 10 ms, 9 of 20 ms, 1 of 100 ms: mean 11.8 ms, p99 is the 99th of 100 sorted values, worst 1 % is one frame.
    function Join-Inv { param($v) return (@($v | ForEach-Object { $_.ToString([Globalization.CultureInfo]::InvariantCulture) }) -join ',') }
    $pmMs = @(@('10') * 90) + @(@('20.0000') * 9) + @('100')
    $pmCsv = ((@($pmHeader) + @($pmMs | ForEach-Object { New-PmRow -Ms $_ })) -join "`r`n") + "`r`n"

    Test-Case 'gpu-bench csv: the PresentMon 2.x sample gives exact frame times and stats' {
        $t = @(ConvertFrom-WinBridgePresentMonCsv -Text $pmCsv)
        Assert-Equal -Expected 100 -Actual $t.Count -Name 'frames'
        $s = Get-WinBridgeFrameStats -FrameTimesMs $t
        Assert-Equal -Expected 100 -Actual $s.frames -Name 'frames in stats'
        Assert-Equal -Expected 84.7 -Actual $s.avg_fps -Name 'avg_fps = 1000 / 11.8'
        Assert-Equal -Expected 10 -Actual $s.low1_fps -Name 'low1_fps = 1000 / 100'
        Assert-Equal -Expected 20 -Actual $s.p99_ms -Name 'p99_ms'
    }

    Test-Case 'gpu-bench csv: a 1.x style file with only MsBetweenPresents works, FrameTime is the fallback' {
        $t = @(ConvertFrom-WinBridgePresentMonCsv -Text "Application,MsBetweenPresents`r`ndemo.exe,16.5`r`ndemo.exe,17.5`r`n")
        Assert-Equal -Expected '16.5,17.5' -Actual (Join-Inv $t) -Name 'MsBetweenPresents'
        $f = @(ConvertFrom-WinBridgePresentMonCsv -Text "Application,FrameTime`r`ndemo.exe,8`r`n")
        Assert-Equal -Expected '8' -Actual (Join-Inv $f) -Name 'FrameTime fallback'
    }

    Test-Case 'gpu-bench csv: NA, empty and non-positive rows are ignored' {
        $text = "Application,MsBetweenPresents`r`ndemo.exe,NA`r`ndemo.exe,`r`ndemo.exe,0`r`ndemo.exe,-3`r`ndemo.exe,12.5`r`n"
        $t = @(ConvertFrom-WinBridgePresentMonCsv -Text $text)
        Assert-Equal -Expected '12.5' -Actual (Join-Inv $t) -Name 'only the valid row stays'
    }

    Test-Case 'gpu-bench csv: a header with no frame time column is an error' {
        $msg = ''
        try { ConvertFrom-WinBridgePresentMonCsv -Text "Application,ProcessID`r`ndemo.exe,1`r`n" | Out-Null } catch { $msg = $_.Exception.Message }
        Assert-Equal -Expected 'presentmon output has no frame time column' -Actual $msg -Name 'message'
    }

    Test-Case 'gpu-bench stats: zero frames is a clear error' {
        $msg = ''
        try { Get-WinBridgeFrameStats -FrameTimesMs @() | Out-Null } catch { $msg = $_.Exception.Message }
        Assert-True ($msg -match '^no frames were captured: the app did not present any frame') -Name 'message' -Detail $msg
    }

    Test-Case 'gpu-bench user TEMP: only a plain local folder is accepted' {
        $cases = @(
            @('C:\Users\alice\AppData\Local\Temp', $true),
            @('D:\Temp\with space', $true),
            @('\\server\share\tmp', $false),
            @('\\?\C:\Temp', $false),
            @('Temp', $false),
            @('', $false),
            @('C:\Users\alice\..\..\Windows', $false),
            @('C:\Temp\a&b', $false),
            @('C:\Temp\%OTHER%', $false),
            @('C:\Temp\file.txt:stream', $false),
            @('C:/Temp', $false)
        )
        foreach ($c in $cases) { Assert-Equal -Expected $c[1] -Actual (Test-WinBridgeUserTemp -Path $c[0]) -Name ('[' + $c[0] + ']') }
    }

    Test-Case 'gpu-bench stats: a single frame and a 250-frame series' {
        $one = Get-WinBridgeFrameStats -FrameTimesMs ([double[]]@(8))
        Assert-Equal -Expected '125|125|8' -Actual ($one.avg_fps, $one.low1_fps, $one.p99_ms -join '|') -Name 'one frame'
        # 250 frames: p99 index ceil(247.5)-1 = 247 (the 248th value: 40), worst 1 % = ceil(2.5) = 3 frames.
        $series = [double[]]@(@(10.0) * 245 + @(20.0, 30.0, 40.0, 50.0, 60.0))
        $s = Get-WinBridgeFrameStats -FrameTimesMs $series
        Assert-Equal -Expected 40 -Actual $s.p99_ms -Name 'p99 of 250 (the 248th value)'
        Assert-Equal -Expected 20 -Actual $s.low1_fps -Name 'low1 of 250: 1000 / mean(40,50,60)'
    }

    Test-Case 'gpu-bench package: the job appears only with tools.presentmon (example)' {
        $pkg = Get-Content -LiteralPath (Join-Path $bootstrapRoot 'jobs\packages\gpu-bench\manifest.json') -Raw
        $example = Get-Content -LiteralPath (Join-Path $bootstrapRoot 'jobs\examples\gpu-bench\manifest.json') -Raw
        $without = Invoke-TestMerge -Packages @(@{ Json = $pkg; Scripts = @('gpu-bench.ps1') })
        Assert-Equal -Expected 0 -Actual @($without.jobs.Keys).Count -Name 'no job without the tool'
        $with = Invoke-TestMerge -Packages @(@{ Json = $pkg; Scripts = @('gpu-bench.ps1') }, @{ Json = $example })
        Assert-Equal -Expected 'gpu-bench' -Actual (@($with.jobs.Keys) -join ',') -Name 'job with the example'
        Assert-Equal -Expected 240 -Actual $with.jobs['gpu-bench'].timeout_s -Name 'timeout'
        Assert-Equal -Expected 'C:\Tools\PresentMon\PresentMon.exe' -Actual $with.tools.presentmon.path -Name 'example tool'
    }

    $pmFile = Join-Path $tempRoot 'PresentMon-fake.exe'
    Set-Content -LiteralPath $pmFile -Value 'x' -Encoding ASCII
    $pmGood = [pscustomobject]@{ path = $pmFile; sha256 = ('B' * 64) }
    $pmCases = @(
        @{ N = 'no tool means no check'; Tool = $null; G = $true; H = ('B' * 64); Status = $null; Re = '' }
        @{ N = 'a missing file fails'; Tool = [pscustomobject]@{ path = (Join-Path $tempRoot 'gone.exe'); sha256 = ('B' * 64) }; G = $true; H = ('B' * 64); Status = 'FAIL'; Re = 'presentmon is missing' }
        @{ N = 'a different hash fails'; Tool = $pmGood; G = $true; H = ('C' * 64); Status = 'FAIL'; Re = 'presentmon hash does not match the jobs manifest' }
        @{ N = 'no Performance Log Users membership warns'; Tool = $pmGood; G = $false; H = ('B' * 64); Status = 'WARN'; Re = 'Performance Log Users' }
        @{ N = 'everything fine is OK, hash compared without regard to case'; Tool = $pmGood; G = $true; H = ('b' * 64); Status = 'OK'; Re = '' }
    )
    foreach ($c in $pmCases) {
        Test-Case ('doctor presentmon check: ' + $c.N) {
            $r = New-WinBridgePresentMonCheck -Tool $c.Tool -InPerfLogUsers $c.G -ActualHash $c.H
            if ($null -eq $c.Status) { Assert-True ($null -eq $r) -Name 'returns nothing'; return }
            Assert-Equal -Expected 'presentmon' -Actual $r.name -Name 'name'
            Assert-Equal -Expected $c.Status -Actual $r.status -Name 'status'
            Assert-True ($r.detail -match $c.Re) -Name 'detail' -Detail $r.detail
        }
    }

    $pwCases = @(
        @{ N = 'inside'; P = @('C:\data\out\demo'); W = @('C:\data\out'); Hit = $true }
        @{ N = 'equal, other case and trailing slash'; P = @('c:\DATA\out\'); W = @('C:\data\out'); Hit = $true }
        @{ N = 'sibling with the same prefix'; P = @('C:\src\demo2'); W = @('C:\src\demo'); Hit = $false }
        @{ N = 'outside'; P = @('D:\work\demo'); W = @('C:\data\out'); Hit = $false }
        @{ N = 'no write roots'; P = @('C:\src\demo'); W = @(); Hit = $false }
    )
    foreach ($c in $pwCases) {
        Test-Case ('doctor projects_write check: ' + $c.N) {
            $r = New-WinBridgeProjectsWriteCheck -ProjectPaths $c.P -WriteRoots $c.W
            if (-not $c.Hit) { Assert-True ($null -eq $r) -Name 'returns nothing'; return }
            Assert-Equal -Expected 'projects_write' -Actual $r.name -Name 'name'
            Assert-Equal -Expected 'WARN' -Actual $r.status -Name 'status'
            Assert-Equal -Expected ('project folder is inside a [files] write folder: ' + $c.P[0]) -Actual $r.detail -Name 'detail'
        }
    }

    Test-Case 'no private key is committed with the bootstrap' {
        $forbidden = @(Get-ChildItem -LiteralPath $bootstrapRoot -Recurse -File | Where-Object {
            $_.Name -eq 'authorized_keys' -or
            $_.Extension -in @('.pem', '.key', '.pfx', '.p12')
        })
        Assert-Equal -Expected 0 -Actual $forbidden.Count -Name 'committed key files'
    }
} finally {
    $env:LOCALAPPDATA = $originalLocalAppData
    if (Test-Path -LiteralPath $tempRoot) {
        Remove-Item -LiteralPath $tempRoot -Recurse -Force -ErrorAction SilentlyContinue
    }
}

Write-Host ''
if ($failures.Count -gt 0) {
    Write-Host ('[test-bootstrap] ' + $passes + ' passed, ' + $failures.Count + ' failed.') -ForegroundColor Red
    foreach ($failure in $failures) {
        Write-Host ('  - ' + $failure) -ForegroundColor Red
    }
    exit 1
}

Write-Host ('[test-bootstrap] ' + $passes + ' checks passed.') -ForegroundColor Green
exit 0
